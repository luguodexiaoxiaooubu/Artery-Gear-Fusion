(() => {
  "use strict";

  const API_BASE = "/_desktop/api";
  const GM_PAGES = new Set(["overview", "players", "equip-grant", "mail", "operations", "events"]);
  const OPS_MODE_KEY = "agf_desktop_ops_mode";

  const state = {
    app: null,
    opsMode: false,
    consoleExpanded: false,
    activeDesktopPage: "launch", // "launch" | "settings" | null (when viewing a GM page)
    pendingGMPage: null,         // GM page user clicked while server was stopped/starting
    gmSessionSynced: false,
    gmAuthInFlight: false,
    selectedMode: "local",
    logs: [],
    latestLogSeq: 0,
    logFilter: "all",
    logSearch: "",
    logPaused: false,
    envLoadedOnce: false,
    frpLoadedOnce: false,
    lanLoadedOnce: false,
    updateUrlLoadedOnce: false,
    update: null,
    busyAction: false,
  };

  const $ = (id) => document.getElementById(id);

  async function api(path, options = {}) {
    const opts = { method: options.method || "GET", headers: {} };
    if (options.body !== undefined) {
      opts.headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(options.body);
    }
    const resp = await fetch(`${API_BASE}${path}`, opts);
    let data = {};
    try {
      data = await resp.json();
    } catch (_) {}
    if (!resp.ok || data.ok === false) {
      throw new Error(data.error || `请求失败 (${resp.status})`);
    }
    return data;
  }

  function showToast(message, kind = "info") {
    let root = $("desk-toast-root");
    if (!root) {
      root = document.createElement("div");
      root.id = "desk-toast-root";
      root.className = "desk-toast-root";
      document.body.appendChild(root);
    }
    const el = document.createElement("div");
    el.className = `desk-toast ${kind === "ok" ? "is-ok" : kind === "error" ? "is-error" : ""}`;
    el.textContent = message;
    root.appendChild(el);
    setTimeout(() => el.remove(), 3200);
  }

  function syncNativeTheme() {
    const theme = document.documentElement.dataset.theme === "light" ? "light" : "dark";
    api("/theme", { method: "POST", body: { theme } }).catch(() => {});
  }

  function formatUptime(sec) {
    if (!sec || sec < 0) return "00:00";
    const h = Math.floor(sec / 3600);
    const m = Math.floor((sec % 3600) / 60);
    const s = sec % 60;
    const pad = (n) => String(n).padStart(2, "0");
    return h > 0 ? `${pad(h)}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`;
  }

  function formatBytes(n) {
    if (!n || n <= 0) return "0 B";
    if (n < 1024) return `${n} B`;
    if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
    return `${(n / (1024 * 1024)).toFixed(2)} MB`;
  }

  function modeName(mode) {
    if (mode === "lan") return "无线手机联机";
    if (mode === "frp") return "远程联机";
    return "单机 / 模拟器";
  }

  function readStoredOpsMode() {
    try {
      return window.localStorage.getItem(OPS_MODE_KEY) === "1";
    } catch (_) {
      return false;
    }
  }

  function applyDesktopMode(isOps, options = {}) {
    state.opsMode = Boolean(isOps);
    if (state.opsMode) {
      delete document.documentElement.dataset.playerMode;
    } else {
      document.documentElement.dataset.playerMode = "1";
    }
    if (options.persist !== false) {
      try {
        window.localStorage.setItem(OPS_MODE_KEY, state.opsMode ? "1" : "0");
      } catch (_) {}
    }

    const opsChk = $("d-pref-ops");
    if (opsChk) opsChk.checked = state.opsMode;

    const settingsLabel = document.querySelector('.nav-button[data-desktop-page="settings"] .nav-label');
    if (settingsLabel) settingsLabel.textContent = state.opsMode ? "环境与设置" : "更新与设置";

    const gmGroupLabel = $("desk-gm-group-label");
    if (gmGroupLabel) gmGroupLabel.textContent = state.opsMode ? "GM 管理" : "GM 功能";

    const gmLabelMap = state.opsMode
      ? {
          overview: "总览与运维",
          players: "玩家",
          "equip-grant": "装备发放",
          mail: "邮件与补偿",
          operations: "卡池与活动",
          events: "日志与审计",
        }
      : {
          overview: "总览与运维",
          players: "角色与资源",
          "equip-grant": "装备定制",
          mail: "邮件补给",
          operations: "卡池与活动",
          events: "日志与审计",
        };
    Object.entries(gmLabelMap).forEach(([page, label]) => {
      const span = document.querySelector(`.page-nav .nav-button[data-page="${page}"] .nav-label`);
      if (span) span.textContent = label;
    });

    const quickGmBtn = $("d-quick-gm");
    if (quickGmBtn) quickGmBtn.textContent = state.opsMode ? "GM 总览" : "角色与资源";

    const localFold = $("desk-local-advanced");
    if (localFold) {
      localFold.open = state.opsMode;
    }

    setConsoleExpanded(state.opsMode ? true : state.consoleExpanded);

    if (state.activeDesktopPage === "settings") {
      const titleEl = $("page-title");
      if (titleEl) titleEl.textContent = state.opsMode ? "环境与设置" : "更新与设置";
    } else if (!state.opsMode && state.activeDesktopPage === null) {
      const h = location.hash.replace(/^#/, "");
      if (h === "overview" || h === "events") {
        showGMPage("players");
      }
    }

    window.dispatchEvent(new CustomEvent("agf:player-mode-change", { detail: { playerMode: !state.opsMode } }));
  }

  function setConsoleExpanded(expanded) {
    state.consoleExpanded = Boolean(expanded);
    const card = $("desk-console-card");
    const toggleBtn = $("d-log-toggle");
    if (card) {
      card.classList.toggle("is-collapsed", !state.consoleExpanded);
    }
    if (toggleBtn) {
      toggleBtn.textContent = state.consoleExpanded ? "收起" : "展开";
      toggleBtn.setAttribute("aria-expanded", String(state.consoleExpanded));
    }
    if (state.consoleExpanded) {
      renderLogs(true);
    }
  }

  // =========================================================================
  // 1. Mount unified desktop controls into GM's native single-window DOM
  // =========================================================================
  function mountUnifiedShell() {
    const appView = $("app-view");
    const sidebar = appView?.querySelector(".sidebar");
    const pageNav = appView?.querySelector(".page-nav");
    const footer = appView?.querySelector(".sidebar-footer");
    const topbar = appView?.querySelector(".topbar");
    const topbarTitleGroup = appView?.querySelector(".topbar-title-group");
    const topbarActions = appView?.querySelector(".topbar-actions");
    const mainContent = $("main-content");
    if (!sidebar || !pageNav || !footer || !topbar || !topbarActions || !mainContent) {
      return;
    }

    // Update brand subtitle
    const brandSub = sidebar.querySelector(".sidebar-brand > div > span");
    if (brandSub) brandSub.textContent = "桌面控制台";

    // 1.1 Live status card right below brand
    const statusCard = document.createElement("div");
    statusCard.id = "desk-status-card";
    statusCard.className = "desk-status-card is-stopped";
    statusCard.innerHTML = `
      <div class="desk-status-row">
        <span class="desk-status-dot" aria-hidden="true"></span>
        <strong id="desk-status-label">已停止</strong>
      </div>
      <div id="desk-status-sub" class="desk-status-sub">待启动</div>
    `;
    const brand = sidebar.querySelector(".sidebar-brand");
    brand.insertAdjacentElement("afterend", statusCard);

    // 1.2 Group desktop nav items above GM's native 6 nav items in the SAME .page-nav
    const serverGroupHead = document.createElement("div");
    serverGroupHead.className = "desk-nav-group";
    serverGroupHead.innerHTML = `<span>服务端</span>`;

    const launchBtn = document.createElement("button");
    launchBtn.type = "button";
    launchBtn.className = "nav-button is-active";
    launchBtn.dataset.desktopPage = "launch";
    launchBtn.innerHTML = `
      <svg class="nav-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
        <polygon points="6 3 20 12 6 21 6 3"></polygon>
      </svg>
      <span class="nav-label">启动与联机</span>
      <span class="nav-label-short" aria-hidden="true">启动</span>
    `;

    const settingsBtn = document.createElement("button");
    settingsBtn.type = "button";
    settingsBtn.className = "nav-button";
    settingsBtn.dataset.desktopPage = "settings";
    settingsBtn.innerHTML = `
      <svg class="nav-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
        <circle cx="12" cy="12" r="3"></circle>
        <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.6.85 1 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"></path>
      </svg>
      <span class="nav-label">更新与设置</span>
      <span id="desk-check-badge" class="desk-nav-badge" hidden>!</span>
    `;

    const gmGroupHead = document.createElement("div");
    gmGroupHead.className = "desk-nav-group";
    gmGroupHead.innerHTML = `<span id="desk-gm-group-label">GM 功能</span><span id="desk-gm-state-tag" class="desk-gm-state-tag">未启动</span>`;

    const firstGMNav = pageNav.firstChild;
    pageNav.insertBefore(serverGroupHead, firstGMNav);
    pageNav.insertBefore(launchBtn, firstGMNav);
    pageNav.insertBefore(settingsBtn, firstGMNav);
    pageNav.insertBefore(gmGroupHead, firstGMNav);

    // 1.3 Sidebar footer safe quit
    const quitBtn = document.createElement("button");
    quitBtn.id = "desk-safe-quit";
    quitBtn.type = "button";
    quitBtn.className = "button button-sidebar desk-quit-btn";
    quitBtn.textContent = "安全保存并退出";
    footer.appendChild(quitBtn);

    // 1.4 Topbar desktop meta + persistent Start/Stop controls
    const topbarMeta = document.createElement("div");
    topbarMeta.id = "desk-topbar-meta";
    topbarMeta.className = "desk-topbar-meta";
    topbarMeta.innerHTML = `
      <button id="desk-workdir-pill" class="desk-workdir-pill" type="button" title="点击打开服务端根目录">
        <span id="desk-workdir-text" class="mono">定位目录中...</span>
      </button>
      <div id="desk-metrics-strip" class="desk-metrics-strip" hidden>
        <span class="desk-metric-chip">在线 <strong id="dm-online">0</strong></span>
        <span class="desk-metric-chip">账号 <strong id="dm-players">0</strong></span>
        <span class="desk-metric-chip">战斗 <strong id="dm-battles">0</strong></span>
        <span class="desk-metric-chip">内存 <strong id="dm-mem">0 MB</strong></span>
      </div>
    `;
    topbarTitleGroup.insertAdjacentElement("afterend", topbarMeta);

    const powerCluster = document.createElement("div");
    powerCluster.className = "desk-power-cluster";
    powerCluster.innerHTML = `
      <button id="desk-restart-btn" class="button button-quiet button-small" type="button" hidden>应用并重启</button>
      <button id="desk-power-btn" class="button button-primary button-small" type="button">启动服务端</button>
    `;
    topbarActions.appendChild(powerCluster);

    // 1.5 Desktop Panel 1: Launch & Connect + Live Console
    const launchPanel = document.createElement("section");
    launchPanel.id = "desk-panel-launch";
    launchPanel.className = "desk-panel";
    launchPanel.innerHTML = `
      <div id="desk-alert-banner" class="desk-alert" hidden>
        <div class="desk-alert-body">
          <strong id="desk-alert-title">环境提示</strong>
          <span id="desk-alert-desc"></span>
        </div>
        <button id="desk-alert-jump" class="button button-quiet button-small" type="button">查看体检</button>
      </div>

      <div id="desk-update-banner" class="desk-update-banner" hidden>
        <div class="desk-update-banner-main">
          <div class="desk-update-banner-head">
            <span id="d-upd-banner-badge" class="desk-pill is-brand">在线更新</span>
            <strong id="d-upd-banner-title">发现新版本</strong>
            <span id="d-upd-banner-sig" class="desk-pill is-ok desk-ops-only" hidden>Ed25519 已验签</span>
          </div>
          <p id="d-upd-banner-desc" class="desk-hint"></p>
          <p id="d-upd-banner-notes" class="desk-update-notes" hidden></p>
          <div id="d-upd-banner-prog-wrap" class="desk-progress-wrap" hidden>
            <div class="desk-progress-track"><div id="d-upd-banner-prog-bar" class="desk-progress-bar"></div></div>
            <span id="d-upd-banner-prog-text" class="desk-hint mono"></span>
          </div>
        </div>
        <div class="desk-inline">
          <button id="d-upd-banner-apply" class="button button-primary button-small" type="button">一键更新</button>
          <button id="d-upd-banner-cancel" class="button button-quiet button-small" type="button" hidden>取消</button>
        </div>
      </div>

      <div class="desk-mode-grid" role="radiogroup" aria-label="选择启动模式">
        <button class="desk-mode-card lg-glint is-selected" type="button" data-mode="local">
          <div class="desk-mode-top">
            <span class="t-kicker">01 LOCAL</span>
            <span class="desk-mode-badge">默认</span>
          </div>
          <strong>单机 / 模拟器</strong>
          <p>本机游玩，开箱即用</p>
        </button>

        <button class="desk-mode-card lg-glint" type="button" data-mode="lan">
          <div class="desk-mode-top">
            <span class="t-kicker">02 LAN</span>
            <span class="desk-mode-badge">同 Wi-Fi</span>
          </div>
          <strong>无线手机联机</strong>
          <p>局域网手机直连</p>
        </button>

        <button class="desk-mode-card lg-glint" type="button" data-mode="frp">
          <div class="desk-mode-top">
            <span class="t-kicker">03 TUNNEL</span>
            <span class="desk-mode-badge">远程联机</span>
          </div>
          <strong>远程联机</strong>
          <p>穿透地址，自动记忆</p>
        </button>
      </div>

      <div class="desk-two-col">
        <div class="desk-card lg-glint">
          <div class="desk-card-head">
            <div>
              <span class="t-kicker">PLAY MODE</span>
              <h2 id="desk-cfg-title">单机 / 模拟器</h2>
            </div>
            <span id="desk-dirty-hint" class="desk-pill is-warn" hidden>参数已变更，重启生效</span>
          </div>

          <div id="desk-mode-local" class="desk-field">
            <div class="desk-local-ready-box">
              <p class="desk-local-ready-copy">无需额外配置。点击右上角「启动服务端」后，直接打开模拟器或客户端即可进入游戏。</p>
              <div class="desk-quick-row">
                <button id="d-local-check-upd" class="button button-quiet button-small" type="button">检查更新</button>
              </div>
            </div>
            <details id="desk-local-advanced" class="desk-advanced-fold">
              <summary>自定义地址与端口</summary>
              <div class="desk-advanced-body">
                <label for="d-local-pubhost">对外通告地址</label>
                <input id="d-local-pubhost" class="mono" type="text" placeholder="10.0.2.2:40080" spellcheck="false">
                <p class="desk-hint">留空自动适配模拟器</p>
                <div class="desk-kv-grid desk-mt-sm">
                  <div class="desk-kv-box"><span>HTTP / 热更</span><strong id="d-local-http" class="mono">:40080</strong></div>
                  <div class="desk-kv-box"><span>TCP 战斗 / 聊天</span><strong id="d-local-tcp" class="mono">:40007</strong></div>
                  <div class="desk-kv-box"><span>GM 管理</span><strong id="d-local-gm" class="mono">内置免密</strong></div>
                </div>
              </div>
            </details>
          </div>

          <div id="desk-mode-lan" class="desk-field" hidden>
            <div class="desk-label-row">
              <label for="d-lan-select">本机局域网 IP</label>
              <button id="d-refresh-lan" class="button button-quiet button-small" type="button">刷新</button>
            </div>
            <select id="d-lan-select" class="mono"></select>
            <div class="desk-fw-box desk-mt-xs">
              <div class="desk-fw-left">
                <span id="d-fw-dot" class="desk-mini-dot"></span>
                <div>
                  <strong>Windows 防火墙</strong>
                  <p id="d-fw-desc" class="desk-hint">检测中...</p>
                </div>
              </div>
              <button id="d-allow-fw" class="button button-quiet button-small" type="button">一键放行</button>
            </div>
            <details class="desk-advanced-fold">
              <summary>手动指定 IP（可选）</summary>
              <div class="desk-advanced-body">
                <label for="d-lan-custom" class="sr-only">手动 IP</label>
                <input id="d-lan-custom" class="mono" type="text" placeholder="如 192.168.1.50" spellcheck="false">
              </div>
            </details>
          </div>

          <div id="desk-mode-frp" class="desk-field" hidden>
            <label for="d-frp-http">40080 隧道地址</label>
            <div class="desk-inline">
              <input id="d-frp-http" class="mono" type="text" placeholder="如 cn-xx.sakurafrp.com:31720" spellcheck="false">
              <button id="d-resolve-frp" class="button button-quiet button-small" type="button">解析</button>
            </div>
            <p id="d-frp-msg" class="desk-hint">同节点双 TCP 隧道（40080 / 40007）</p>
            <label for="d-frp-tcp" class="desk-mt-xs">40007 远程端口</label>
            <input id="d-frp-tcp" class="mono" type="number" min="1" max="65535" value="51264">
            <p class="desk-hint desk-ops-only">保存至 <code class="mono">rta_frp.env</code></p>
          </div>
        </div>

        <div id="desk-connect-card" class="desk-card desk-connect-card lg-card-accent lg-glint">
          <div class="desk-card-head">
            <div>
              <span class="t-kicker">ENDPOINT</span>
              <h2>连接地址</h2>
            </div>
            <span id="d-connect-badge" class="desk-pill">待启动</span>
          </div>

          <div class="desk-connect-hero">
            <span class="desk-connect-label">客户端地址</span>
            <div class="desk-connect-row">
              <code id="d-connect-addr" class="desk-connect-addr mono">10.0.2.2:40080</code>
              <button id="d-copy-addr" class="button button-primary button-small" type="button">复制地址</button>
            </div>
          </div>

          <div class="desk-ep-list">
            <div class="desk-ep-row"><span class="muted-text">HTTP / 热更</span><span id="d-ep-http" class="mono">http://10.0.2.2:40080</span></div>
            <div class="desk-ep-row"><span class="muted-text">TCP 战斗 / 聊天</span><span id="d-ep-tcp" class="mono">:40007</span></div>
            <div class="desk-ep-row"><span class="muted-text">GM 管理</span><span id="d-ep-gm" class="mono">内置免密</span></div>
          </div>

          <div class="desk-quick-row">
            <button id="d-quick-gm" class="button button-quiet button-small" type="button">角色与资源</button>
            <button id="d-open-data" class="button button-quiet button-small" type="button">存档目录</button>
            <button id="d-open-logs" class="button button-quiet button-small desk-ops-only" type="button">日志目录</button>
          </div>
        </div>
      </div>

      <div id="desk-console-card" class="desk-card lg-glint is-collapsed">
        <div class="desk-card-head">
          <div class="desk-console-title-row">
            <div>
              <span class="t-kicker desk-ops-only">LIVE CONSOLE</span>
              <h2>运行日志</h2>
            </div>
            <span id="desk-console-collapsed-hint" class="desk-hint">异常时可展开查看</span>
          </div>
          <div class="desk-inline">
            <button id="d-log-pause" class="button button-quiet button-small desk-console-body-ctrl" type="button">暂停</button>
            <button id="d-log-copy" class="button button-quiet button-small desk-console-body-ctrl" type="button">复制</button>
            <button id="d-log-clear" class="button button-quiet button-small desk-console-body-ctrl" type="button">清空</button>
            <button id="d-log-toggle" class="button button-quiet button-small" type="button" aria-expanded="false">展开</button>
          </div>
        </div>
        <div class="desk-console-body">
          <div class="desk-log-toolbar">
            <input id="d-log-search" type="search" placeholder="过滤日志关键词…">
            <div class="desk-filter-group">
              <button class="desk-filter-btn is-active" type="button" data-lv="all">全部</button>
              <button class="desk-filter-btn" type="button" data-lv="error">错误</button>
              <button class="desk-filter-btn" type="button" data-lv="warn">警告</button>
              <button class="desk-filter-btn" type="button" data-lv="http">HTTP</button>
              <button class="desk-filter-btn" type="button" data-lv="tcp">TCP</button>
              <button class="desk-filter-btn" type="button" data-lv="gm">GM</button>
              <button class="desk-filter-btn" type="button" data-lv="store">存档</button>
            </div>
          </div>
          <div id="d-log-terminal" class="desk-terminal"></div>
        </div>
      </div>
    `;

    // 1.6 Desktop Panel 2: Updates + Preferences (+ Ops Diagnostics & server.env)
    const settingsPanel = document.createElement("section");
    settingsPanel.id = "desk-panel-settings";
    settingsPanel.className = "desk-panel";
    settingsPanel.hidden = true;
    settingsPanel.innerHTML = `
      <div class="desk-card lg-glint">
        <div class="desk-card-head">
          <div>
            <span class="t-kicker">UPDATES</span>
            <h2>检查更新</h2>
            <p class="desk-hint desk-ops-only">Ed25519 + SHA256 校验，不改存档</p>
          </div>
          <div class="desk-inline">
            <span id="d-upd-sig-pill" class="desk-pill is-ok desk-ops-only">Ed25519 已验签</span>
            <button id="d-upd-check-btn" class="button button-quiet button-small" type="button">检查更新</button>
            <button id="d-upd-apply-btn" class="button button-primary button-small" type="button" hidden>一键更新</button>
            <button id="d-upd-cancel-btn" class="button button-danger button-small" type="button" hidden>取消</button>
          </div>
        </div>

        <div class="desk-kv-grid desk-upd-kv-grid">
          <div class="desk-kv-box"><span>当前版本</span><strong id="d-upd-cur-ver" class="mono">dev</strong></div>
          <div class="desk-kv-box desk-ops-only"><span>本地 CDN</span><strong id="d-upd-cur-cdn" class="mono">-</strong></div>
          <div class="desk-kv-box"><span>更新状态</span><strong id="d-upd-status-text">尚未检查</strong></div>
        </div>

        <p id="d-upd-detail" class="desk-hint">离线可单机</p>
        <p id="d-upd-notes" class="desk-update-notes" hidden></p>

        <div id="d-upd-prog-wrap" class="desk-progress-wrap" hidden>
          <div class="desk-progress-track"><div id="d-upd-prog-bar" class="desk-progress-bar"></div></div>
          <span id="d-upd-prog-text" class="desk-hint mono"></span>
        </div>

        <div class="desk-field desk-ops-only">
          <label for="d-upd-url">更新源地址</label>
          <div class="desk-inline">
            <input id="d-upd-url" class="mono" type="text" placeholder="https://your-update-host/__agf_update" spellcheck="false">
            <button id="d-upd-save-url" class="button button-quiet button-small" type="button">保存</button>
          </div>
        </div>

        <label class="desk-switch-row">
          <div>
            <strong>启动自动检查更新</strong>
            <p class="desk-hint">离线自动跳过，不影响单机游玩</p>
          </div>
          <input id="d-upd-autocheck" type="checkbox" checked>
        </label>
      </div>

      <div class="desk-card lg-glint">
        <div class="desk-card-head">
          <div>
            <span class="t-kicker">PREFERENCES</span>
            <h2>常用设置</h2>
          </div>
        </div>
        <div class="desk-switch-list">
          <label class="desk-switch-row">
            <div>
              <strong>关闭窗口时最小化到托盘</strong>
              <p class="desk-hint">彻底退出请点左下角或托盘图标</p>
            </div>
            <input id="d-pref-tray" type="checkbox" checked>
          </label>
          <label class="desk-switch-row">
            <div>
              <strong>允许浏览器 / 手机访问 GM（:40090）</strong>
              <p class="desk-hint">需要用外部浏览器开 GM 时打开，重启生效</p>
            </div>
            <input id="d-pref-webgm" type="checkbox">
          </label>
          <label class="desk-switch-row">
            <div>
              <strong>运维 / 高级模式</strong>
              <p class="desk-hint">显示运行日志、环境体检、端口配置与 GM 监控</p>
            </div>
            <input id="d-pref-ops" type="checkbox">
          </label>
        </div>
        <div class="desk-quick-row">
          <button class="button button-quiet button-small" type="button" data-open-folder="data">打开存档目录</button>
          <button class="button button-quiet button-small desk-ops-only" type="button" data-open-folder="root">根目录</button>
          <button class="button button-quiet button-small desk-ops-only" type="button" data-open-folder="logs">日志目录</button>
          <button class="button button-quiet button-small desk-ops-only" type="button" data-open-folder="cdn">cdn 底包</button>
        </div>
      </div>

      <div id="desk-diagnostics-card" class="desk-card lg-glint desk-ops-only">
        <div class="desk-card-head">
          <div>
            <span class="t-kicker">DIAGNOSTICS</span>
            <h2>环境体检</h2>
          </div>
          <div class="desk-inline">
            <button id="d-recheck" class="button button-quiet button-small" type="button">重新检测</button>
          </div>
        </div>
        <div id="d-checks-grid" class="desk-checks-grid"></div>
      </div>

      <form id="d-env-form" class="desk-card lg-glint desk-ops-only">
        <div class="desk-card-head">
          <div>
            <h2>服务端配置（server.env）</h2>
            <p id="d-env-path" class="desk-hint mono"></p>
          </div>
          <button class="button button-primary button-small" type="submit">保存</button>
        </div>
        <div class="desk-grid-3">
          <div class="desk-field">
            <label for="d-env-http">HTTP / 热更端口</label>
            <input id="d-env-http" class="mono" type="number" min="1" max="65535" value="40080">
          </div>
          <div class="desk-field">
            <label for="d-env-tcp">TCP 战斗 / 聊天端口</label>
            <input id="d-env-tcp" class="mono" type="number" min="1" max="65535" value="40007">
          </div>
          <div class="desk-field">
            <label for="d-env-gm">外部网页 GM 端口</label>
            <input id="d-env-gm" class="mono" type="number" min="1" max="65535" value="40090">
          </div>
        </div>
        <div class="desk-grid-2">
          <div class="desk-field">
            <label for="d-env-mock-pay">10116 模拟充值</label>
            <select id="d-env-mock-pay">
              <option value="">默认（随严苛模式）</option>
              <option value="1">允许（1）</option>
              <option value="0">关闭（0）</option>
            </select>
          </div>
          <div class="desk-field">
            <label for="d-env-mock-sdk">/api/* 模拟 SDK</label>
            <select id="d-env-mock-sdk">
              <option value="">默认（随严苛模式）</option>
              <option value="1">允许（1）</option>
              <option value="0">关闭（0）</option>
            </select>
          </div>
        </div>
        <div class="desk-switch-list">
          <label class="desk-switch-row">
            <div>
              <strong>公网严苛模式（AGF_ONLINE_STRICT）</strong>
              <p class="desk-hint">强制白名单并禁模拟充值/SDK</p>
            </div>
            <input id="d-env-strict" type="checkbox">
          </label>
          <label class="desk-switch-row">
            <div>
              <strong>合法装备校准（AGF_STRICT_LEGAL_EQUIP）</strong>
              <p class="desk-hint">启动时校准超模装备</p>
            </div>
            <input id="d-env-equip" type="checkbox">
          </label>
          <label class="desk-switch-row">
            <div>
              <strong>ADB 日志桥（AGF_ENABLE_ADB_BRIDGE）</strong>
              <p class="desk-hint">仅开发联调</p>
            </div>
            <input id="d-env-adb" type="checkbox">
          </label>
        </div>
      </form>
    `;

    // 1.7 Offline GM placeholder (shown when user clicks a GM page before starting server)
    const gmOffline = document.createElement("section");
    gmOffline.id = "desk-panel-gm-offline";
    gmOffline.className = "desk-panel";
    gmOffline.hidden = true;
    gmOffline.innerHTML = `
      <div class="desk-gm-offline-wrap">
        <div class="desk-gm-offline-card">
          <span class="brand-mark desk-offline-mark" aria-hidden="true">GM</span>
          <h2>请先启动服务端</h2>
          <p>启动后自动免密开启内置 GM</p>
          <div class="desk-inline">
            <button id="d-offline-start" class="button button-primary" type="button">启动服务端</button>
            <button id="d-offline-back" class="button button-quiet" type="button">返回配置</button>
          </div>
        </div>
      </div>
    `;

    mainContent.prepend(gmOffline);
    mainContent.prepend(settingsPanel);
    mainContent.prepend(launchPanel);
  }

  // =========================================================================
  // 2. Unified Navigation between Desktop pages & Native GM pages
  // =========================================================================
  function showDesktopPage(page) {
    state.activeDesktopPage = page;
    state.pendingGMPage = null;

    document.body.classList.add("desk-mode");
    document.body.classList.remove("desk-gm-offline");

    $("desk-panel-launch").hidden = page !== "launch";
    $("desk-panel-settings").hidden = page !== "settings";
    $("desk-panel-gm-offline").hidden = true;

    const titleMap = {
      launch: "启动与联机",
      settings: state.opsMode ? "环境与设置" : "更新与设置",
    };
    const titleEl = $("page-title");
    if (titleEl) titleEl.textContent = titleMap[page] || "启动与联机";
    document.title = `${titleMap[page] || "启动与联机"} · AGFNEW 服务端控制台`;

    document.querySelectorAll(".page-nav .nav-button").forEach((btn) => {
      const active = btn.dataset.desktopPage === page;
      btn.classList.toggle("is-active", active);
      if (active) btn.setAttribute("aria-current", "page");
      else btn.removeAttribute("aria-current");
    });

    const mainContent = $("main-content");
    if (mainContent) mainContent.scrollTop = 0;
  }

  function showGMPage(gmPage) {
    const defaultPage = state.opsMode ? "overview" : "players";
    if (!GM_PAGES.has(gmPage)) gmPage = defaultPage;
    if (!state.opsMode && (gmPage === "overview" || gmPage === "events")) {
      gmPage = "players";
    }
    state.activeDesktopPage = null;

    document.body.classList.remove("desk-mode");
    $("desk-panel-launch").hidden = true;
    $("desk-panel-settings").hidden = true;

    document.querySelectorAll(".page-nav .nav-button[data-desktop-page]").forEach((btn) => {
      btn.classList.remove("is-active");
      btn.removeAttribute("aria-current");
    });

    const isReady = !!(state.app && state.app.status === "running" && state.app.gmReady);
    if (!isReady) {
      state.pendingGMPage = gmPage;
      document.body.classList.add("desk-gm-offline");
      $("desk-panel-gm-offline").hidden = false;
      const titleEl = $("page-title");
      if (titleEl) titleEl.textContent = "GM 管理（等待服务端启动）";
      document.querySelectorAll(".page-nav .nav-button[data-page]").forEach((btn) => {
        const active = btn.dataset.page === gmPage;
        btn.classList.toggle("is-active", active);
      });
      return;
    }

    state.pendingGMPage = null;
    document.body.classList.remove("desk-gm-offline");
    $("desk-panel-gm-offline").hidden = true;

    // Trigger GM's native navigation if session is already synced, otherwise sync first.
    if (!state.gmSessionSynced) {
      state.pendingGMPage = gmPage;
      syncGMSessionNow();
      return;
    }

    const gmBtn = document.querySelector(`.page-nav .nav-button[data-page="${gmPage}"]`);
    if (gmBtn) {
      // Ensure GM's own showPage runs even if hash already matches
      if (location.hash !== `#${gmPage}`) {
        location.hash = gmPage;
      } else {
        window.dispatchEvent(new HashChangeEvent("hashchange"));
      }
    }
  }

  window.__agfSelectGM = (gmPage) => showGMPage(gmPage || (state.opsMode ? "overview" : "players"));

  // =========================================================================
  // 3. Seamless In-Process GM Session Activation (no password prompt ever)
  // =========================================================================
  function syncGMSessionNow() {
    if (state.gmAuthInFlight || state.gmSessionSynced) return;
    const form = $("login-form");
    const pwdInput = $("password-input");
    const appView = $("app-view");
    if (!form || !pwdInput || !appView) return;

    state.gmAuthInFlight = true;
    const keepDesktopPage = state.activeDesktopPage;
    const targetGMPage = state.pendingGMPage;

    if (targetGMPage) {
      history.replaceState(null, "", `#${targetGMPage}`);
    }

    pwdInput.value = "desktop-inprocess-local";
    form.dispatchEvent(new Event("submit", { cancelable: true, bubbles: true }));

    let attempts = 0;
    const finishSync = () => {
      attempts++;
      if (appView.hidden && attempts < 60) {
        setTimeout(finishSync, 35);
        return;
      }
      state.gmAuthInFlight = false;
      if (!appView.hidden) {
        state.gmSessionSynced = true;
      }
      if (state.pendingGMPage) {
        showGMPage(state.pendingGMPage);
      } else if (keepDesktopPage && state.activeDesktopPage === keepDesktopPage) {
        // Restore desktop header & nav active state after GM's loginSuccess()
        showDesktopPage(keepDesktopPage);
      }
    };
    setTimeout(finishSync, 35);
  }

  function clearGMSessionNow() {
    if (!state.gmSessionSynced) return;
    state.gmSessionSynced = false;
    const logoutBtn = $("logout-button");
    if (logoutBtn) {
      logoutBtn.click();
    }
    if (state.activeDesktopPage === null) {
      showGMPage(location.hash.replace(/^#/, "") || "overview");
    }
  }

  // =========================================================================
  // 4. Mode / Connect / Logs / State Rendering
  // =========================================================================
  function selectMode(mode) {
    state.selectedMode = mode;
    const launchPanel = $("desk-panel-launch");
    if (launchPanel) launchPanel.dataset.selectedMode = mode;
    document.querySelectorAll(".desk-mode-card").forEach((c) => {
      c.classList.toggle("is-selected", c.dataset.mode === mode);
    });
    $("desk-mode-local").hidden = mode !== "local";
    $("desk-mode-lan").hidden = mode !== "lan";
    $("desk-mode-frp").hidden = mode !== "frp";
    const titles = {
      local: "单机 / 模拟器",
      lan: "无线手机联机（同 Wi-Fi）",
      frp: "远程联机（穿透地址）",
    };
    $("desk-cfg-title").textContent = titles[mode] || titles.local;
    updateConnectPreview();
  }

  function getConfiguredPorts() {
    const env = state.app?.envSettings;
    return {
      httpPort: Number($("d-env-http").value) || env?.httpPort || 40080,
      tcpPort: Number($("d-env-tcp").value) || env?.tcpPort || 40007,
      gmPort: Number($("d-env-gm").value) || env?.gmPort || 40090,
    };
  }

  function getSelectedLANIP() {
    const custom = $("d-lan-custom").value.trim();
    return custom || $("d-lan-select").value.trim();
  }

  function buildStartPayload() {
    const p = getConfiguredPorts();
    return {
      mode: state.selectedMode,
      httpPort: p.httpPort,
      tcpPort: p.tcpPort,
      gmPort: p.gmPort,
      customPubHost: $("d-local-pubhost").value.trim(),
      lanIp: getSelectedLANIP(),
      frpHostInput: $("d-frp-http").value.trim(),
      frpTcpPort: Number($("d-frp-tcp").value) || 0,
    };
  }

  function updateConnectPreview() {
    const app = state.app;
    const p = getConfiguredPorts();
    const isRunning = app && app.status === "running";
    const sameMode = isRunning && app.mode === state.selectedMode;

    $("d-local-http").textContent = `:${p.httpPort}`;
    $("d-local-tcp").textContent = `:${p.tcpPort}`;
    $("d-local-gm").textContent = app?.enableWebGm ? `内置 + :${p.gmPort}` : "内置免密";
    $("desk-dirty-hint").hidden = !(isRunning && !sameMode);

    const card = $("desk-connect-card");
    const badge = $("d-connect-badge");

    if (sameMode) {
      card.classList.add("is-live");
      badge.className = "desk-pill is-ok";
      badge.textContent = "已就绪 · 可连接";
      $("d-connect-addr").textContent = app.clientConnect || `10.0.2.2:${p.httpPort}`;
      $("d-ep-http").textContent = app.httpDisplay || `http://10.0.2.2:${p.httpPort}`;
      $("d-ep-tcp").textContent = app.tcpDisplay || `:${p.tcpPort}`;
      $("d-ep-gm").textContent = app.gmUrl ? `内置 + ${app.gmUrl}` : "内置免密";
      return;
    }

    card.classList.remove("is-live");
    badge.className = isRunning ? "desk-pill is-warn" : "desk-pill";
    badge.textContent = isRunning ? "切换预览" : "待启动";

    if (state.selectedMode === "local") {
      const pub = $("d-local-pubhost").value.trim() || `10.0.2.2:${p.httpPort}`;
      $("d-connect-addr").textContent = pub;
      $("d-ep-http").textContent = `http://${pub}（:${p.httpPort}）`;
      $("d-ep-tcp").textContent = `:${p.tcpPort}`;
    } else if (state.selectedMode === "lan") {
      const ip = getSelectedLANIP() || "<待选局域网 IP>";
      $("d-connect-addr").textContent = `${ip}:${p.httpPort}`;
      $("d-ep-http").textContent = `http://${ip}:${p.httpPort}`;
      $("d-ep-tcp").textContent = `${ip}:${p.tcpPort}`;
    } else {
      const raw = $("d-frp-http").value.trim() || "<填写 40080 地址>";
      const tcpP = $("d-frp-tcp").value.trim() || "51264";
      const hostOnly = raw.includes(":") ? raw.slice(0, raw.lastIndexOf(":")) : raw;
      $("d-connect-addr").textContent = raw;
      $("d-ep-http").textContent = `http://${raw} → :${p.httpPort}`;
      $("d-ep-tcp").textContent = `${hostOnly}:${tcpP} → :${p.tcpPort}`;
    }
    $("d-ep-gm").textContent = app?.enableWebGm ? `内置 + http://127.0.0.1:${p.gmPort}` : "内置免密";
  }

  function renderState(app) {
    state.app = app;

    if (!state.envLoadedOnce && app.envSettings) {
      state.envLoadedOnce = true;
      const e = app.envSettings;
      $("d-env-http").value = e.httpPort || 40080;
      $("d-env-tcp").value = e.tcpPort || 40007;
      $("d-env-gm").value = e.gmPort || 40090;
      $("d-env-mock-pay").value = e.allowMockRecharge || "";
      $("d-env-mock-sdk").value = e.allowMockSdk || "";
      $("d-env-strict").checked = !!e.onlineStrict;
      $("d-env-equip").checked = !!e.strictLegalEquip;
      $("d-env-adb").checked = !!e.enableAdbBridge;
      $("d-local-pubhost").value = e.publicHost || "";
      $("d-env-path").textContent = e.exists ? `已加载：${e.path}` : `尚未创建（保存后生成：${e.path}）`;
    }
    $("d-pref-tray").checked = !!app.minimizeToTray;
    $("d-pref-webgm").checked = !!app.enableWebGm;

    if (!state.frpLoadedOnce && app.savedFrp) {
      state.frpLoadedOnce = true;
      if (app.savedFrp.host && app.savedFrp.httpPort) {
        $("d-frp-http").value = `${app.savedFrp.host}:${app.savedFrp.httpPort}`;
      }
      if (app.savedFrp.tcpPort) {
        $("d-frp-tcp").value = app.savedFrp.tcpPort;
      }
    }

    renderLANSelect(app.lanInterfaces || []);

    $("desk-workdir-text").textContent = app.workDir || "未定位";
    $("desk-workdir-text").title = app.workDir || "";

    const gameEp = $("sidebar-endpoints-game");
    if (gameEp) {
      gameEp.textContent = `HTTP :${app.activeHttpPort || 40080} · TCP :${app.activeTcpPort || 40007}`;
    }

    // Status card & server online class
    const isRunning = app.status === "running";
    document.body.classList.toggle("desk-server-offline", !isRunning);

    const sc = $("desk-status-card");
    sc.className = `desk-status-card is-${app.status}`;
    const map = {
      stopped: ["已停止", "待启动"],
      starting: ["启动中...", "加载配表与存档"],
      running: ["运行中", `${formatUptime(app.uptimeSeconds)} · ${modeName(app.mode)}`],
      stopping: ["保存中...", "写入 SQLite 存档"],
      error: ["启动失败", app.lastError || "请查看日志"],
    };
    const [lbl, sub] = map[app.status] || map.stopped;
    $("desk-status-label").textContent = lbl;
    $("desk-status-sub").textContent = sub;

    const gmTag = $("desk-gm-state-tag");
    gmTag.textContent = isRunning && app.gmReady ? (state.opsMode ? "免密已就绪" : "已就绪") : "未启动";
    gmTag.classList.toggle("is-live", isRunning && app.gmReady);

    const powerBtn = $("desk-power-btn");
    const restartBtn = $("desk-restart-btn");
    const busy = state.busyAction || app.status === "starting" || app.status === "stopping";
    powerBtn.disabled = busy;
    restartBtn.disabled = busy;
    $("d-offline-start").disabled = busy;

    if (isRunning) {
      powerBtn.className = "button button-danger button-small";
      powerBtn.textContent = "停止并保存";
      restartBtn.hidden = false;
    } else if (app.status === "starting") {
      powerBtn.className = "button button-primary button-small";
      powerBtn.textContent = "启动中...";
      restartBtn.hidden = true;
    } else if (app.status === "stopping") {
      powerBtn.className = "button button-danger button-small";
      powerBtn.textContent = "保存中...";
      restartBtn.hidden = true;
    } else {
      powerBtn.className = "button button-primary button-small";
      powerBtn.textContent = "启动服务端";
      restartBtn.hidden = true;
    }

    const metricsStrip = $("desk-metrics-strip");
    if (isRunning && app.metrics) {
      metricsStrip.hidden = false;
      $("dm-online").textContent = String(app.metrics.onlineCount ?? 0);
      $("dm-players").textContent = String(app.metrics.playerCount ?? 0);
      $("dm-battles").textContent = String(app.metrics.activeBattles ?? 0);
      $("dm-mem").textContent = `${(app.metrics.heapAllocMb ?? 0).toFixed(1)} MB`;
    } else {
      metricsStrip.hidden = true;
    }

    const fw = app.preflight?.firewall;
    if (fw) {
      $("d-fw-dot").className = `desk-mini-dot ${fw.allReady ? "is-ok" : ""}`;
      $("d-fw-desc").textContent = fw.message || "";
      $("d-allow-fw").textContent = fw.allReady ? "重新校验放行" : "一键放行 (UAC)";
    }

    // Sync GM session lifecycle automatically
    if (isRunning && app.gmReady) {
      if (!state.gmSessionSynced) {
        syncGMSessionNow();
      }
    } else if (state.gmSessionSynced) {
      clearGMSessionNow();
    }

    renderPreflight(app.preflight, app.lastError, app.status);
    updateConnectPreview();
  }

  function renderLANSelect(ifaces) {
    const sel = $("d-lan-select");
    const prev = sel.value;
    sel.innerHTML = "";
    if (!ifaces.length) {
      const opt = document.createElement("option");
      opt.value = "";
      opt.textContent = "未检测到可用局域网 IPv4（可在下方手动输入）";
      sel.appendChild(opt);
      return;
    }
    ifaces.forEach((item) => {
      const opt = document.createElement("option");
      opt.value = item.ip;
      const tag = item.recommended ? `★ 推荐 · ${item.category}` : item.category;
      opt.textContent = `${item.ip}  [${tag}]  (${item.name})`;
      sel.appendChild(opt);
    });
    if (prev && ifaces.some((i) => i.ip === prev)) {
      sel.value = prev;
    } else if (!state.lanLoadedOnce) {
      state.lanLoadedOnce = true;
      sel.value = ifaces[0].ip;
    }
  }

  function renderPreflight(preflight, lastError, status) {
    if (!preflight) return;
    const checks = preflight.checks || [];
    const errs = checks.filter((c) => c.status === "error");
    const warns = checks.filter((c) => c.status === "warn");

    const badge = $("desk-check-badge");
    if (errs.length > 0) {
      badge.hidden = false;
      badge.className = "desk-nav-badge is-err";
      badge.textContent = String(errs.length);
    } else if (warns.length > 0) {
      badge.hidden = false;
      badge.className = "desk-nav-badge";
      badge.textContent = String(warns.length);
    } else {
      badge.hidden = true;
    }

    const updStatus = state.update?.status || "";
    const coldInitBannerActive =
      errs.length === 1 &&
      errs[0].id === "config" &&
      ((updStatus === "available" && !!state.update?.needsUpdate) ||
        updStatus === "downloading" ||
        updStatus === "applying" ||
        updStatus === "restarting");

    const banner = $("desk-alert-banner");
    if (status === "error" && lastError) {
      banner.hidden = false;
      banner.className = "desk-alert is-error";
      $("desk-alert-title").textContent = "启动失败";
      $("desk-alert-desc").textContent = lastError;
    } else if (errs.length > 0 && !coldInitBannerActive) {
      banner.hidden = false;
      banner.className = "desk-alert is-error";
      $("desk-alert-title").textContent = `检测到 ${errs.length} 项环境阻断问题`;
      $("desk-alert-desc").textContent = errs.map((c) => c.detail).join("；");
    } else if (warns.length > 0 && !coldInitBannerActive) {
      banner.hidden = false;
      banner.className = "desk-alert";
      $("desk-alert-title").textContent = "环境提示";
      $("desk-alert-desc").textContent = warns[0].detail;
    } else {
      banner.hidden = true;
    }

    const diagCard = $("desk-diagnostics-card");
    if (diagCard) {
      diagCard.dataset.hasIssue = errs.length > 0 || warns.length > 0 ? "1" : "0";
    }
    const grid = $("d-checks-grid");
    grid.innerHTML = "";
    const statusText = { ok: "正常", warn: "提示", error: "阻断", info: "待配置" };
    checks.forEach((c) => {
      const card = document.createElement("div");
      card.className = `desk-check-item st-${c.status}`;
      card.innerHTML = `
        <span class="desk-check-tag">${statusText[c.status] || "信息"}</span>
        <div class="desk-check-body">
          <strong></strong>
          <p class="mono"></p>
        </div>
      `;
      card.querySelector("strong").textContent = c.label;
      card.querySelector("p").textContent = c.detail;
      grid.appendChild(card);
    });
  }

  function getFilteredLogs() {
    const q = state.logSearch.trim().toLowerCase();
    return state.logs.filter((e) => {
      if (state.logFilter !== "all" && e.level !== state.logFilter) return false;
      if (q && !e.text.toLowerCase().includes(q)) return false;
      return true;
    });
  }

  function renderLogs(forceScroll = false) {
    const box = $("d-log-terminal");
    if (!box) return;
    const filtered = getFilteredLogs();
    box.innerHTML = "";
    if (!filtered.length) {
      box.innerHTML = `<div class="desk-log-empty">暂无日志</div>`;
      return;
    }
    const frag = document.createDocumentFragment();
    filtered.slice(-350).forEach((entry) => {
      const row = document.createElement("div");
      row.className = `desk-log-line lv-${entry.level || "info"}`;
      const t = document.createElement("span");
      t.className = "desk-log-time";
      t.textContent = entry.time || "";
      const msg = document.createElement("span");
      msg.className = "desk-log-text";
      msg.textContent = entry.text || "";
      row.appendChild(t);
      row.appendChild(msg);
      frag.appendChild(row);
    });
    box.appendChild(frag);
    if (!state.logPaused || forceScroll) {
      box.scrollTop = box.scrollHeight;
    }
  }

  async function pollLogs() {
    try {
      const batch = await api(`/logs?since=${state.latestLogSeq}&limit=400`);
      if (batch.lines && batch.lines.length > 0) {
        state.logs.push(...batch.lines);
        if (state.logs.length > 2500) {
          state.logs = state.logs.slice(-2000);
        }
        state.latestLogSeq = batch.latestSeq;
        renderLogs(false);
      }
    } catch (_) {}
  }

  function renderUpdateStatus(upd) {
    if (!upd) return;
    const prevStatus = state.update?.status || "";
    state.update = upd;
    const isColdInit = !!(state.app && !state.app.workDirOk);

    if (!state.updateUrlLoadedOnce && upd.updateUrl) {
      state.updateUrlLoadedOnce = true;
      $("d-upd-url").value = upd.updateUrl;
    }
    $("d-upd-autocheck").checked = !!upd.autoCheck;
    $("d-upd-cur-ver").textContent = upd.currentVersion || "dev";
    $("d-upd-cur-cdn").textContent = upd.currentCdnVersion || "未检测";

    const statusLabelMap = {
      idle: "尚未检查",
      checking: "检查中...",
      up_to_date: "已是最新",
      available: `可更新 (${upd.latestVersion || ""})`,
      downloading: "下载中...",
      applying: "安全应用中...",
      restarting: "正在重启新版...",
      updated: "更新完成",
      offline: "离线（单机可用）",
      error: "检查/更新失败",
    };
    $("d-upd-status-text").textContent = statusLabelMap[upd.status] || upd.status;

    const sigPill = $("d-upd-sig-pill");
    if (upd.signatureVerified) {
      sigPill.className = "desk-pill is-ok desk-ops-only";
      sigPill.textContent = "Ed25519 验签通过";
    } else if (upd.signaturePinned) {
      sigPill.className = "desk-pill desk-ops-only";
      sigPill.textContent = "Ed25519 公钥已锁定";
    } else {
      sigPill.className = "desk-pill is-warn desk-ops-only";
      sigPill.textContent = "未配置签名公钥";
    }

    const activeTransfer = upd.status === "downloading" || upd.status === "applying" || upd.status === "restarting";
    const canApply = upd.status === "available" && !!upd.needsUpdate;
    const isBusy = activeTransfer || upd.status === "checking";

    $("d-upd-check-btn").disabled = isBusy;
    $("d-upd-apply-btn").hidden = !canApply;
    $("d-upd-apply-btn").disabled = isBusy;
    $("d-upd-apply-btn").textContent = isColdInit ? "一键初始化并下载" : "一键增量更新";
    $("d-upd-cancel-btn").hidden = upd.status !== "downloading";

    const detail = upd.message || "";
    $("d-upd-detail").textContent = upd.lastCheckedAt ? `${detail}（上次检查：${upd.lastCheckedAt}）` : detail;

    const notesEl = $("d-upd-notes");
    if (upd.notes && (upd.status === "available" || upd.status === "up_to_date" || upd.status === "updated")) {
      notesEl.hidden = false;
      notesEl.textContent = `更新说明：${upd.notes}`;
    } else {
      notesEl.hidden = true;
    }

    // Progress bar (settings panel + launch banner)
    const prog = upd.progress || {};
    const pct = prog.totalBytes > 0 ? Math.min(100, Math.round((prog.doneBytes * 100) / prog.totalBytes)) : (activeTransfer ? 100 : 0);
    const progText = prog.totalBytes > 0
      ? `${pct}% · ${formatBytes(prog.doneBytes)} / ${formatBytes(prog.totalBytes)} (${prog.doneFiles || 0}/${prog.totalFiles || 0})`
      : (upd.message || "");

    $("d-upd-prog-wrap").hidden = !activeTransfer;
    $("d-upd-prog-bar").style.width = `${pct}%`;
    $("d-upd-prog-text").textContent = progText;

    // Launch page update banner
    const banner = $("desk-update-banner");
    const showBanner = canApply || activeTransfer || upd.status === "updated";
    banner.hidden = !showBanner;
    if (showBanner) {
      const badgeEl = $("d-upd-banner-badge");
      if (badgeEl) {
        badgeEl.textContent = isColdInit ? "首次初始化" : "在线增量更新";
      }
      $("d-upd-banner-sig").hidden = !upd.signatureVerified;
      if (canApply) {
        if (isColdInit) {
          $("d-upd-banner-title").textContent = `首次运行 · 下载运行数据 (${upd.latestVersion || ""})`;
          $("d-upd-banner-desc").textContent = `需下载 ${upd.pendingFiles} 项（约 ${formatBytes(upd.downloadBytes)}），完成后即可启动。`;
        } else {
          const exeTag = upd.needsExeUpdate ? " · 含客户端（自动重启）" : " · 仅资源热更";
          $("d-upd-banner-title").textContent = `发现新版本 ${upd.latestVersion || ""}`;
          $("d-upd-banner-desc").textContent = `需下载 ${upd.pendingFiles} 项（约 ${formatBytes(upd.downloadBytes)}，跳过 ${upd.skippedFiles} 项）${exeTag}`;
        }
      } else if (activeTransfer) {
        if (isColdInit) {
          $("d-upd-banner-title").textContent = upd.status === "restarting" ? "初始化完成，正在自动重启..." : "正在初始化运行数据...";
        } else {
          $("d-upd-banner-title").textContent = upd.status === "restarting" ? "更新完成，正在自动重启..." : `正在更新至 ${upd.latestVersion || ""}...`;
        }
        $("d-upd-banner-desc").textContent = upd.message || "";
      } else if (upd.status === "updated") {
        $("d-upd-banner-title").textContent = `已就绪 · ${upd.latestVersion || upd.currentVersion}`;
        $("d-upd-banner-desc").textContent = upd.message || "增量更新已完成";
      }
      const bNotes = $("d-upd-banner-notes");
      if (upd.notes && canApply && !isColdInit) {
        bNotes.hidden = false;
        bNotes.textContent = upd.notes;
      } else {
        bNotes.hidden = true;
      }
      $("d-upd-banner-prog-wrap").hidden = !activeTransfer;
      $("d-upd-banner-prog-bar").style.width = `${pct}%`;
      $("d-upd-banner-prog-text").textContent = progText;
      $("d-upd-banner-apply").hidden = !canApply;
      $("d-upd-banner-apply").disabled = isBusy;
      $("d-upd-banner-apply").textContent = isColdInit ? "一键初始化并下载" : "一键增量更新";
      $("d-upd-banner-cancel").hidden = upd.status !== "downloading";
    }

    if (state.app?.preflight) {
      renderPreflight(state.app.preflight, state.app.lastError, state.app.status);
    }
    if ((upd.status === "updated" || upd.status === "up_to_date") && prevStatus !== upd.status && state.app && !state.app.workDirOk) {
      pollState(false);
    }
  }

  async function pollUpdateStatus() {
    try {
      const data = await api("/update/status");
      renderUpdateStatus(data);
    } catch (_) {}
  }

  async function triggerCheckUpdate() {
    $("d-upd-check-btn").disabled = true;
    try {
      const urlVal = $("d-upd-url").value.trim();
      const res = await api("/update/check", { method: "POST", body: { updateUrl: urlVal } });
      if (res.update) renderUpdateStatus(res.update);
      if (res.update?.needsUpdate) {
        showToast(`发现新版本 ${res.update.latestVersion}（需下载 ${formatBytes(res.update.downloadBytes)}）`, "ok");
      } else {
        showToast(res.update?.message || "当前已是最新版本", "ok");
      }
    } catch (err) {
      showToast(err.message, "error");
      pollUpdateStatus();
    } finally {
      $("d-upd-check-btn").disabled = false;
    }
  }

  async function triggerApplyUpdate() {
    try {
      clearGMSessionNow();
      const res = await api("/update/apply", { method: "POST" });
      if (res.update) renderUpdateStatus(res.update);
      showToast("已开始在线增量更新（下载并校验完成后自动安全停服替换）...", "ok");
    } catch (err) {
      showToast(err.message, "error");
      pollUpdateStatus();
    }
  }

  async function pollState(forceFW = false) {
    try {
      const data = await api(`/state${forceFW ? "?fw=1" : ""}`);
      renderState(data);
    } catch (_) {}
  }

  async function triggerStartServer() {
    if (state.busyAction) return;
    state.busyAction = true;
    try {
      const res = await api("/start", { method: "POST", body: buildStartPayload() });
      if (res.state) renderState(res.state);
      showToast("正在启动服务端，就绪后自动开放内置 GM 功能...", "ok");
    } catch (err) {
      showToast(err.message, "error");
    } finally {
      state.busyAction = false;
      pollState(false);
      pollLogs();
    }
  }

  // =========================================================================
  // 5. Event Binding
  // =========================================================================
  function bindEvents() {
    // Desktop sidebar nav buttons
    document.querySelectorAll(".page-nav .nav-button[data-desktop-page]").forEach((btn) => {
      btn.addEventListener("click", () => showDesktopPage(btn.dataset.desktopPage));
    });

    // Intercept GM sidebar nav buttons so clicking them exits desktop mode cleanly
    document.querySelectorAll(".page-nav .nav-button[data-page]").forEach((btn) => {
      btn.addEventListener("click", (e) => {
        const gmPage = btn.dataset.page;
        if (!state.app || state.app.status !== "running" || !state.app.gmReady) {
          e.stopImmediatePropagation();
          showGMPage(gmPage);
          return;
        }
        if (state.activeDesktopPage !== null) {
          showGMPage(gmPage);
        }
      }, true);
    });

    // If GM keyboard shortcut (1-6) or quick search changes hash to a GM page, exit desktop mode
    window.addEventListener("hashchange", () => {
      const h = location.hash.replace(/^#/, "");
      if (GM_PAGES.has(h) && state.activeDesktopPage !== null && state.gmSessionSynced) {
        state.activeDesktopPage = null;
        document.body.classList.remove("desk-mode", "desk-gm-offline");
        $("desk-panel-launch").hidden = true;
        $("desk-panel-settings").hidden = true;
        $("desk-panel-gm-offline").hidden = true;
        document.querySelectorAll(".page-nav .nav-button[data-desktop-page]").forEach((btn) => {
          btn.classList.remove("is-active");
          btn.removeAttribute("aria-current");
        });
      }
    });

    // Sync Windows native dark/light titlebar whenever GM or user toggles theme
    new MutationObserver(() => syncNativeTheme()).observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["data-theme"],
    });
    syncNativeTheme();

    // Mode cards
    document.querySelectorAll(".desk-mode-card").forEach((card) => {
      card.addEventListener("click", () => selectMode(card.dataset.mode));
    });

    ["d-local-pubhost", "d-lan-select", "d-lan-custom", "d-frp-http", "d-frp-tcp", "d-env-http", "d-env-tcp", "d-env-gm"].forEach((id) => {
      $(id).addEventListener("input", updateConnectPreview);
      $(id).addEventListener("change", updateConnectPreview);
    });

    // Main Start/Stop button
    $("desk-power-btn").addEventListener("click", async () => {
      if (state.busyAction) return;
      if (state.app?.status === "running") {
        state.busyAction = true;
        try {
          showToast("正在安全停服并保存 SQLite 存档...", "info");
          clearGMSessionNow();
          const res = await api("/stop", { method: "POST" });
          if (res.state) renderState(res.state);
          showToast("服务端已安全保存并停止", "ok");
        } catch (err) {
          showToast(err.message, "error");
        } finally {
          state.busyAction = false;
          pollState(false);
          pollLogs();
        }
      } else {
        await triggerStartServer();
      }
    });

    $("desk-restart-btn").addEventListener("click", async () => {
      if (state.busyAction) return;
      state.busyAction = true;
      try {
        showToast("正在安全保存存档并应用配置重启...", "info");
        clearGMSessionNow();
        const res = await api("/restart", { method: "POST", body: buildStartPayload() });
        if (res.state) renderState(res.state);
        showToast("已重新启动服务端", "ok");
      } catch (err) {
        showToast(err.message, "error");
      } finally {
        state.busyAction = false;
        pollState(false);
        pollLogs();
      }
    });

    $("d-offline-start").addEventListener("click", () => triggerStartServer());
    $("d-offline-back").addEventListener("click", () => showDesktopPage("launch"));
    $("d-quick-gm").addEventListener("click", () => showGMPage());
    $("d-local-check-upd").addEventListener("click", () => {
      showDesktopPage("settings");
      triggerCheckUpdate();
    });
    $("desk-alert-jump").addEventListener("click", () => showDesktopPage("settings"));
    $("d-log-toggle").addEventListener("click", () => setConsoleExpanded(!state.consoleExpanded));
    $("d-pref-ops").addEventListener("change", (e) => {
      applyDesktopMode(e.target.checked);
      showToast(e.target.checked ? "已开启运维 / 高级模式" : "已切回玩家简洁模式", "ok");
    });

    $("d-copy-addr").addEventListener("click", async () => {
      const text = $("d-connect-addr").textContent.trim();
      if (!text || text.startsWith("<")) {
        showToast("请先完善连接地址后再复制", "error");
        return;
      }
      await api("/copy", { method: "POST", body: { text } }).catch(() => {});
      showToast(`已复制：${text}`, "ok");
    });

    $("d-refresh-lan").addEventListener("click", async () => {
      await pollState(true);
      showToast("已刷新本机局域网网卡", "ok");
    });

    $("d-allow-fw").addEventListener("click", async () => {
      const p = getConfiguredPorts();
      $("d-allow-fw").disabled = true;
      try {
        const res = await api("/firewall/allow", { method: "POST", body: { httpPort: p.httpPort, tcpPort: p.tcpPort } });
        showToast(res.firewall?.message || "防火墙规则已生效", "ok");
      } catch (err) {
        showToast(err.message, "error");
      } finally {
        $("d-allow-fw").disabled = false;
        pollState(true);
      }
    });

    $("d-resolve-frp").addEventListener("click", async () => {
      const raw = $("d-frp-http").value.trim();
      if (!raw) {
        showToast("请先输入 40080 隧道节点地址", "error");
        return;
      }
      $("d-resolve-frp").disabled = true;
      try {
        const res = await api("/resolve-frp", { method: "POST", body: { input: raw } });
        $("d-frp-msg").textContent = res.message || "";
        if (res.status === "ok") {
          $("d-frp-http").value = `${res.resolvedIp}:${res.port}`;
          updateConnectPreview();
          showToast(res.message, "ok");
        } else {
          showToast(res.message || "解析未完成", "error");
        }
      } catch (err) {
        showToast(err.message, "error");
      } finally {
        $("d-resolve-frp").disabled = false;
      }
    });

    const openFolder = async (target) => {
      try {
        await api("/open-folder", { method: "POST", body: { target } });
      } catch (err) {
        showToast(err.message, "error");
      }
    };
    $("desk-workdir-pill").addEventListener("click", () => openFolder("root"));
    $("d-open-data").addEventListener("click", () => openFolder("data"));
    $("d-open-logs").addEventListener("click", () => openFolder("logs"));
    document.querySelectorAll("[data-open-folder]").forEach((btn) => {
      btn.addEventListener("click", () => openFolder(btn.dataset.openFolder));
    });

    $("d-recheck").addEventListener("click", async () => {
      await pollState(true);
      showToast("环境体检已刷新", "ok");
    });

    // Live logs toolbar
    $("d-log-search").addEventListener("input", (e) => {
      state.logSearch = e.target.value;
      renderLogs(false);
    });
    document.querySelectorAll(".desk-filter-btn").forEach((btn) => {
      btn.addEventListener("click", () => {
        state.logFilter = btn.dataset.lv;
        document.querySelectorAll(".desk-filter-btn").forEach((b) => b.classList.toggle("is-active", b === btn));
        renderLogs(true);
      });
    });
    $("d-log-pause").addEventListener("click", () => {
      state.logPaused = !state.logPaused;
      $("d-log-pause").textContent = state.logPaused ? "继续" : "暂停";
    });
    $("d-log-copy").addEventListener("click", async () => {
      const text = getFilteredLogs().map((e) => `${e.time} ${e.text}`).join("\n");
      if (!text) {
        showToast("当前没有可复制的日志", "error");
        return;
      }
      await api("/copy", { method: "POST", body: { text } }).catch(() => {});
      showToast(`已复制 ${getFilteredLogs().length} 行日志`, "ok");
    });
    $("d-log-clear").addEventListener("click", async () => {
      await api("/logs/clear", { method: "POST" }).catch(() => {});
      state.logs = [];
      renderLogs(false);
      showToast("已清空日志视图", "ok");
    });

    // Desktop prefs
    $("d-pref-tray").addEventListener("change", async (e) => {
      try {
        await api("/prefs", { method: "POST", body: { minimizeToTray: e.target.checked } });
        showToast(e.target.checked ? "关闭窗口时将收起到系统托盘" : "关闭窗口时将直接安全保存退出", "ok");
      } catch (err) {
        showToast(err.message, "error");
      }
    });
    $("d-pref-webgm").addEventListener("change", async (e) => {
      try {
        const res = await api("/prefs", { method: "POST", body: { enableWebGm: e.target.checked } });
        if (res.state) renderState(res.state);
        showToast(e.target.checked ? "已启用可选浏览器 GM 端口（重启服务端生效）" : "已关闭独立网页 GM 端口（仅保留内置桌面 GM）", "ok");
      } catch (err) {
        showToast(err.message, "error");
      }
    });

    // Save server.env
    $("d-env-form").addEventListener("submit", async (e) => {
      e.preventDefault();
      try {
        const res = await api("/env/save", {
          method: "POST",
          body: {
            httpPort: Number($("d-env-http").value) || 40080,
            tcpPort: Number($("d-env-tcp").value) || 40007,
            gmPort: Number($("d-env-gm").value) || 40090,
            publicHost: $("d-local-pubhost").value.trim(),
            onlineStrict: $("d-env-strict").checked,
            allowMockRecharge: $("d-env-mock-pay").value,
            allowMockSdk: $("d-env-mock-sdk").value,
            strictLegalEquip: $("d-env-equip").checked,
            enableAdbBridge: $("d-env-adb").checked,
          },
        });
        if (res.state) {
          state.envLoadedOnce = false;
          renderState(res.state);
        }
        showToast("server.env 已保存（重启服务端后生效）", "ok");
      } catch (err) {
        showToast(err.message, "error");
      }
    });

    // Online incremental updater events
    $("d-upd-check-btn").addEventListener("click", () => triggerCheckUpdate());
    $("d-upd-apply-btn").addEventListener("click", () => triggerApplyUpdate());
    $("d-upd-banner-apply").addEventListener("click", () => triggerApplyUpdate());
    const cancelUpdate = async () => {
      await api("/update/cancel", { method: "POST" }).catch(() => {});
      showToast("已请求取消更新下载", "info");
      pollUpdateStatus();
    };
    $("d-upd-cancel-btn").addEventListener("click", cancelUpdate);
    $("d-upd-banner-cancel").addEventListener("click", cancelUpdate);

    $("d-upd-save-url").addEventListener("click", async () => {
      try {
        const res = await api("/update/config", { method: "POST", body: { updateUrl: $("d-upd-url").value.trim() } });
        if (res.update) {
          state.updateUrlLoadedOnce = false;
          renderUpdateStatus(res.update);
        }
        showToast("更新源地址已保存", "ok");
      } catch (err) {
        showToast(err.message, "error");
      }
    });

    $("d-upd-autocheck").addEventListener("change", async (e) => {
      try {
        const res = await api("/update/config", { method: "POST", body: { autoCheck: e.target.checked } });
        if (res.update) renderUpdateStatus(res.update);
        showToast(e.target.checked ? "已开启启动时自动检查增量更新" : "已关闭启动时自动检查更新", "ok");
      } catch (err) {
        showToast(err.message, "error");
      }
    });

    $("desk-safe-quit").addEventListener("click", async () => {
      showToast("正在安全保存 SQLite 存档并退出...", "info");
      clearGMSessionNow();
      await api("/quit", { method: "POST" }).catch(() => {});
    });
  }

  function initDesktop() {
    mountUnifiedShell();
    bindEvents();
    applyDesktopMode(readStoredOpsMode(), { persist: false });
    selectMode("local");
    showDesktopPage("launch");
    pollState(true);
    pollLogs();
    pollUpdateStatus();
    setInterval(() => pollState(false), 1800);
    setInterval(() => pollLogs(), 900);
    setInterval(() => {
      const st = state.update?.status;
      if (st === "downloading" || st === "applying" || st === "restarting" || st === "checking") {
        pollUpdateStatus();
      }
    }, 650);
    setInterval(() => pollUpdateStatus(), 4500);
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", initDesktop);
  } else {
    initDesktop();
  }
})();
