(() => {
  "use strict";

  const ALL_MAIL_CONFIRM = "全服发信";
  const MAX_EVENT_ROWS = 500;
  const REQUEST_TIMEOUT_MS = 20000;
  const NATIVE_SAVE_FILES = new URLSearchParams(window.location.search).get("nativeFiles") === "1";
  const SAVE_TRANSFER_FILE_LIMIT = 16 * 1024 * 1024;
  const OVERVIEW_POLL_INTERVAL_MS = 5000;
  const BEIJING_OFFSET_MS = 8 * 60 * 60 * 1000;
  const MAX_OPERATION_EPOCH_SECONDS = 2147483647;
  const CATALOG_PAGE_SIZE = 40;
  const MOBILE_CATALOG_PAGE_SIZE = 12;
  const PLAYER_PAGE_SIZE = 50;
  const PLAYER_FILTER_DELAY_MS = 280;
  const CATALOG_FACETS = Object.freeze([
    Object.freeze({ key: "quality", responseKey: "qualities", label: "品质" }),
    Object.freeze({ key: "slot", responseKey: "slots", label: "部位" }),
    Object.freeze({ key: "element", responseKey: "elements", label: "属性" }),
    Object.freeze({ key: "career", responseKey: "careers", label: "职业" }),
    Object.freeze({ key: "suit", responseKey: "suits", label: "套装" })
  ]);
  const PAGE_META = {
    overview: {
      title: "总览与运维",
      kicker: "运行",
      subtitle: "每 5 秒同步快照"
    },
    players: {
      title: "玩家",
      kicker: "玩家",
      subtitle: "查看玩家资产并定向操作"
    },
    "equip-grant": {
      title: "装备发放",
      kicker: "发装",
      subtitle: "定制装备属性并实时推送"
    },
    mail: {
      title: "邮件与补偿",
      kicker: "邮件",
      subtitle: "单人发信或全服补偿"
    },
    operations: {
      title: "卡池与活动",
      kicker: "排期",
      subtitle: "实时调整排期并推送在线会话"
    },
    events: {
      title: "日志与审计",
      kicker: "日志",
      subtitle: "分类日志、审计与实时事件"
    }
  };

  const state = {
    authenticated: false,
    setupRequired: false,
    passwordless: false,
    currentPage: "overview",
    overviewTimer: null,
    overviewPollIntervalMs: OVERVIEW_POLL_INTERVAL_MS,
    overviewLoading: false,
    overviewLastSuccessAt: null,
    runtimeMetrics: null,
    runtimeCmdSort: "latency",
    overviewHistory: {
      online: [],
      heapBytes: [],
      goroutines: []
    },
    playersSubView: "directory",
    playerOnlineOnly: false,
    playerOnlineMap: new Map(),
    selectedPlayerMeta: null,
    allowlist: {
      data: null,
      loading: false,
      saving: false,
      query: ""
    },
    onlinePlayers: {
      list: [],
      totalOnline: 0,
      inBattleCount: 0,
      kickSupported: false,
      query: "",
      stateFilter: "all",
      loading: false,
      timer: null,
      autoRefresh: true
    },
    kickTarget: null,
    playerSearchSequence: 0,
    playerFilterTimer: null,
    playerDirectory: {
      query: "",
      offset: 0,
      limit: PLAYER_PAGE_SIZE,
      total: 0,
      onlineCount: 0,
      players: [],
      loading: false,
      loaded: false
    },
    selectedPlayer: null,
    selectedPlayerUid: null,
    playerLoadingUid: null,
    playerDetailTab: "items",
    playerDetailFilter: "",
    playerDetailData: null,
    playerSort: {
      items: { key: "id", dir: "asc" },
      equips: { key: "id", dir: "desc" },
      girls: { key: "level", dir: "desc" },
      gacha: { key: "draws", dir: "desc" }
    },
    reclaimSelection: {
      uid: null,
      items: new Set(),
      equips: new Set(),
      girls: new Set()
    },
    reclaimDialogContext: null,
    theme: "dark",
    receipts: [],
    operationsLoading: false,
    operations: {
      pools: [],
      activities: [],
      worldBosses: []
    },
    activeWorldBoss: null,
    fleetPlanCatalog: null,
    fleetPlanSearch: "",
    fleetPlanTierFilter: "all",
    rtaCatalog: null,
    rtaDraftBanIds: [],
    rtaHeroSearch: "",
    rtaHeroFilter: "all",
    operationsView: "pools",
    operationsSearch: "",
    operationsStatus: "all",
    operationsSort: "status",
    operationsClockOffsetMs: 0,
    operationsClockTimer: null,
    operationsCountdownRefreshedAt: 0,
    operationsSavingKey: null,
    operationsUpdatedAt: null,
    operationsRowFeedback: new Map(),
    operationScheduleContext: null,
    poolNames: new Map(),
    itemCache: new Map(),
    itemIconCache: new Map(),
    pickers: new Map(),
    presetSaveContext: null,
    rewardPending: null,
    rewardSubmitting: false,
    equipGrant: {
      optionsLoaded: false,
      optionsLoading: false,
      options: null,
      filters: {
        q: "",
        slot: "",
        star: "",
        quality: "",
        suit: ""
      },
      page: 0,
      pageSize: 30,
      concreteEntries: [],
      filteredEntries: [],
      filteredTemplates: [],
      pendingSelectFirst: false,
      selectedTemplate: null,
      selectedSuitId: 0,
      level: 0,
      count: 1,
      locked: false,
      mainAuto: true,
      mainAttrType: 0,
      mainAttrDisplayValue: "",
      subAttrCount: 4,
      subAttrs: [
        { propEnum: 5, displayValue: "20.0" },
        { propEnum: 6, displayValue: "28.0" },
        { propEnum: 14, displayValue: "30.0" },
        { propEnum: 4, displayValue: "18.0" }
      ],
      playerResults: [],
      submitting: false
    },
    equipGrantPending: null,
    mailPending: null,
    mailSubmitting: false,
    mailDialogRequest: null,
    mailCampaigns: {
      list: [],
      statusFilter: "all",
      loading: false,
      supported: true
    },
    revokeTarget: null,
    saveTransfer: {
      pickingPlayer: false,
      target: null,
      exporting: false,
      previewing: false,
      importing: false,
      nativePort: null,
      nativeRequestId: 0,
      nativeRequest: null,
      fileBase64: "",
      previewRevision: 0,
      previewValid: false,
      previewPayload: null
    },
    logsTab: "categories",
    logCategories: [],
    logTail: {
      category: "",
      lines: 200,
      keyword: "",
      autoRefreshMs: 0,
      timer: null,
      loading: false,
      data: []
    },
    userLogs: [],
    userLogsEnabled: true,
    userLogsTotalAll: 0,
    userLogTail: {
      uid: 0,
      playerName: "",
      lines: 200,
      keyword: "",
      query: "",
      onlineOnly: false,
      autoRefreshMs: 0,
      timer: null,
      loading: false,
      data: []
    },
    auditHistory: {
      entries: [],
      actions: [],
      loading: false
    },
    eventSource: null,
    eventsCount: 0,
    eventsPaused: false,
    eventsBuffer: [],
    eventsKeyword: "",
    eventEntries: [],
    sessionExpiring: false
  };

  const byId = (id) => document.getElementById(id);

  function clearNode(node) {
    node.replaceChildren();
  }

  function isMobileMode() {
    return document.documentElement.dataset.mobileMode === "1";
  }

  function isCoarsePointer() {
    return isMobileMode() || window.innerWidth <= 1023;
  }

  function focusQuietly(node, options = {}) {
    if (!node || typeof node.focus !== "function") {
      return;
    }
    if (options.skipOnTouch && isCoarsePointer()) {
      return;
    }
    try {
      node.focus({ preventScroll: true });
    } catch (_error) {
      node.focus();
    }
  }

  function preserveScrollState(fn, extraNodes = []) {
    const scrollers = [];
    const main = document.querySelector(".main-content");
    if (main) {
      scrollers.push(main);
    }
    extraNodes.forEach((node) => {
      if (node && !scrollers.includes(node)) {
        scrollers.push(node);
      }
    });
    const snapshots = scrollers.map((el) => ({
      el,
      top: el.scrollTop,
      left: el.scrollLeft
    }));
    const winX = window.scrollX;
    const winY = window.scrollY;
    const result = fn();
    const restore = () => {
      snapshots.forEach((item) => {
        if (item.el.scrollTop !== item.top) {
          item.el.scrollTop = item.top;
        }
        if (item.el.scrollLeft !== item.left) {
          item.el.scrollLeft = item.left;
        }
      });
      if (window.scrollX !== winX || window.scrollY !== winY) {
        window.scrollTo(winX, winY);
      }
    };
    restore();
    if (typeof window.requestAnimationFrame === "function") {
      window.requestAnimationFrame(restore);
    }
    return result;
  }

  function formatAttrOptionLabel(attr, includeFineSpeedHint = false) {
    if (!attr) {
      return "";
    }
    const name = String(attr.name || "");
    const unit = String(attr.unit || "");
    if (unit) {
      if (name.includes(`(${unit})`) || name.endsWith(unit)) {
        return name;
      }
      return `${name} (${unit})`;
    }
    if (includeFineSpeedHint && attr.propEnum === 4) {
      return `${name} (精确0.1)`;
    }
    return name;
  }

  function createNode(tagName, className, text) {
    const node = document.createElement(tagName);
    if (className) {
      node.className = className;
    }
    if (text !== undefined && text !== null) {
      node.textContent = String(text);
    }
    return node;
  }

  function setHidden(id, hidden) {
    const node = typeof id === "string" ? byId(id) : id;
    if (node) {
      node.hidden = hidden;
    }
  }

  function sanitizeIconUrl(value) {
    if (typeof value !== "string") {
      return "";
    }
    const trimmed = value.trim();
    if (!trimmed || !trimmed.startsWith("/") || trimmed.startsWith("//")) {
      return "";
    }
    return trimmed;
  }

  function normalizeItemQuality(value) {
    const n = Math.round(Number(value));
    if (!Number.isFinite(n) || n < 1) {
      return 1;
    }
    return Math.min(6, n);
  }

  function normalizeIconCategory(category, kind, id) {
    const raw = String(category || kind || "").trim().toLowerCase();
    const numId = Number(id);
    if (raw === "currency" || (Number.isSafeInteger(numId) && numId >= 1001 && numId <= 1099)) {
      return "currency";
    }
    if (raw === "girl" || raw === "armorgirl" || raw === "character") {
      return "girl";
    }
    if (raw === "equipment" || raw === "equip") {
      return "equipment";
    }
    if (raw === "furniture") {
      return "furniture";
    }
    if (raw === "ticket" || raw === "card" || raw === "voucher") {
      return "ticket";
    }
    return "item";
  }

  function resolveIconSrc(opts = {}) {
    const explicit = sanitizeIconUrl(opts.iconUrl);
    if (explicit) {
      return explicit;
    }
    const numericId = normalizeItemId(opts.id);
    if (numericId !== null) {
      return `/icons/by-id/${numericId}`;
    }
    return "";
  }

  function createSvgNode(tag, attrs = {}) {
    const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
    Object.entries(attrs).forEach(([k, v]) => {
      node.setAttribute(k, String(v));
    });
    return node;
  }

  function createCategoryFallbackSvg(category) {
    const svg = createSvgNode("svg", {
      viewBox: "0 0 24 24",
      fill: "none",
      stroke: "currentColor",
      "stroke-width": "1.75",
      "stroke-linecap": "round",
      "stroke-linejoin": "round",
      "aria-hidden": "true"
    });
    if (category === "currency") {
      svg.appendChild(createSvgNode("polygon", { points: "12 2 19 8 12 22 5 8 12 2" }));
      svg.appendChild(createSvgNode("path", { d: "M5 8h14" }));
      svg.appendChild(createSvgNode("path", { d: "M12 2v20" }));
      return svg;
    }
    if (category === "girl") {
      svg.appendChild(createSvgNode("circle", { cx: "12", cy: "8", r: "3.5" }));
      svg.appendChild(createSvgNode("path", { d: "M5.5 20a6.5 6.5 0 0 1 13 0" }));
      svg.appendChild(createSvgNode("path", { d: "m18 4 1 2 2 1-2 1-1 2-1-2-2-1 2-1z" }));
      return svg;
    }
    if (category === "equipment") {
      svg.appendChild(createSvgNode("path", { d: "M12 3 4.5 6.2v5.4c0 4.6 3.2 8.7 7.5 9.9 4.3-1.2 7.5-5.3 7.5-9.9V6.2L12 3z" }));
      svg.appendChild(createSvgNode("path", { d: "m9.5 12 2 2 3.5-4" }));
      return svg;
    }
    if (category === "furniture") {
      svg.appendChild(createSvgNode("path", { d: "M4 11V7a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2v4" }));
      svg.appendChild(createSvgNode("path", { d: "M3 13a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2v4H3v-4z" }));
      svg.appendChild(createSvgNode("path", { d: "M5 17v2M19 17v2" }));
      return svg;
    }
    if (category === "ticket") {
      svg.appendChild(createSvgNode("path", { d: "M3 8a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2v2.2a1.8 1.8 0 0 0 0 3.6V16a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-2.2a1.8 1.8 0 0 0 0-3.6V8z" }));
      svg.appendChild(createSvgNode("path", { d: "M9 9v6" }));
      return svg;
    }
    svg.appendChild(createSvgNode("path", { d: "M12 3 4 7.5v9L12 21l8-4.5v-9L12 3z" }));
    svg.appendChild(createSvgNode("path", { d: "M4 7.5 12 12l8-4.5" }));
    svg.appendChild(createSvgNode("path", { d: "M12 12v9" }));
    return svg;
  }

  function renderItemIcon(opts = {}) {
    const allowedSizes = ["sm", "md", "lg", "xl"];
    const size = allowedSizes.includes(opts.size) ? opts.size : "md";
    const quality = normalizeItemQuality(opts.quality);
    const category = normalizeIconCategory(opts.category, opts.kind, opts.id);
    const modClass = opts.modClass ? ` ${opts.modClass}` : "";
    const wrap = createNode(
      "span",
      `gm-item-icon gm-icon-${size} gm-q-${quality}${modClass}`
    );
    const src = resolveIconSrc(opts);
    if (src) {
      const img = document.createElement("img");
      img.className = "gm-item-icon-img";
      img.src = src;
      img.alt = "";
      img.loading = "lazy";
      img.decoding = "async";
      wrap.appendChild(img);
    } else {
      wrap.classList.add("is-fallback");
    }
    const fallback = createNode("span", "gm-item-icon-fallback");
    fallback.setAttribute("aria-hidden", "true");
    fallback.appendChild(createCategoryFallbackSvg(category));
    wrap.appendChild(fallback);
    return wrap;
  }

  function cacheItemMetadata(entry, explicitCategory = "") {
    if (!entry) {
      return;
    }
    const id = normalizeItemId(entry.id !== undefined ? entry.id : entry.tableId);
    if (id === null) {
      return;
    }
    if (hasDisplayValue(entry.name)) {
      state.itemCache.set(String(id), String(entry.name));
    }
    const prev = state.itemIconCache.get(String(id)) || {};
    const iconUrl = sanitizeIconUrl(entry.iconUrl) || prev.iconUrl || "";
    const quality = hasDisplayValue(entry.quality)
      ? normalizeItemQuality(entry.quality)
      : prev.quality || 1;
    const category = explicitCategory || entry.category || entry.kind || prev.category || "";
    state.itemIconCache.set(String(id), { iconUrl, quality, category });
  }

  function bindGlobalImageFallbackListener() {
    document.addEventListener(
      "error",
      (event) => {
        const target = event.target;
        if (
          target instanceof HTMLImageElement &&
          target.classList.contains("gm-item-icon-img")
        ) {
          const container = target.closest(".gm-item-icon");
          if (container) {
            container.classList.add("is-fallback");
          }
        }
      },
      true
    );
  }

  function hasDisplayValue(value) {
    return value !== undefined && value !== null && value !== "";
  }

  function displayValue(value) {
    if (!hasDisplayValue(value)) {
      return "—";
    }
    if (typeof value === "boolean") {
      return value ? "是" : "否";
    }
    if (typeof value === "object") {
      try {
        return JSON.stringify(value);
      } catch (_error) {
        return String(value);
      }
    }
    return String(value);
  }

  function formatNumber(value) {
    if (value === undefined || value === null || value === "") {
      return "—";
    }
    const number = Number(value);
    if (!Number.isFinite(number)) {
      return displayValue(value);
    }
    return new Intl.NumberFormat("zh-CN").format(number);
  }

  function formatBytes(value) {
    if (value === undefined || value === null || value === "") {
      return "—";
    }
    const bytes = Number(value);
    if (!Number.isFinite(bytes) || bytes < 0) {
      return displayValue(value);
    }
    if (bytes === 0) {
      return "0 B";
    }
    const units = ["B", "KiB", "MiB", "GiB", "TiB"];
    const unitIndex = Math.min(
      Math.floor(Math.log(bytes) / Math.log(1024)),
      units.length - 1
    );
    const scaled = bytes / Math.pow(1024, unitIndex);
    const digits = scaled >= 100 || unitIndex === 0 ? 0 : scaled >= 10 ? 1 : 2;
    return `${scaled.toFixed(digits)} ${units[unitIndex]}`;
  }

  const dateTimeFormatter = new Intl.DateTimeFormat("zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false
  });

  function toDate(value) {
    if (!hasDisplayValue(value)) {
      return null;
    }
    if (value instanceof Date) {
      return Number.isNaN(value.getTime()) ? null : value;
    }
    if (typeof value === "number") {
      const milliseconds = Math.abs(value) < 100000000000 ? value * 1000 : value;
      const date = new Date(milliseconds);
      return Number.isNaN(date.getTime()) ? null : date;
    }
    const text = String(value);
    const numeric = Number(text);
    if (/^-?\d+(\.\d+)?$/.test(text) && Number.isFinite(numeric)) {
      const milliseconds = Math.abs(numeric) < 100000000000 ? numeric * 1000 : numeric;
      const date = new Date(milliseconds);
      return Number.isNaN(date.getTime()) ? null : date;
    }
    const date = new Date(text);
    return Number.isNaN(date.getTime()) ? null : date;
  }

  function formatDateTime(value) {
    if (!hasDisplayValue(value)) {
      return "—";
    }
    const date = toDate(value);
    return date ? dateTimeFormatter.format(date) : displayValue(value);
  }

  function formatEventTime(value) {
    if (!hasDisplayValue(value)) {
      return "—";
    }
    if (typeof value === "string" && !/^\d+(\.\d+)?$/.test(value)) {
      const parsed = Date.parse(value);
      return Number.isNaN(parsed) ? value : dateTimeFormatter.format(new Date(parsed));
    }
    return formatDateTime(value);
  }

  function shortClock(date = new Date()) {
    return new Intl.DateTimeFormat("zh-CN", {
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hour12: false
    }).format(date);
  }

  function setFeedback(nodeOrId, message, tone = "info") {
    const node = typeof nodeOrId === "string" ? byId(nodeOrId) : nodeOrId;
    if (!node) {
      return;
    }
    node.classList.remove("feedback-info", "feedback-success", "feedback-error");
    if (!message) {
      node.hidden = true;
      node.textContent = "";
      return;
    }
    node.textContent = message;
    node.classList.add(`feedback-${tone}`);
    node.hidden = false;
  }

  function setStatus(nodeOrId, text, tone = "neutral") {
    const node = typeof nodeOrId === "string" ? byId(nodeOrId) : nodeOrId;
    if (!node) {
      return;
    }
    node.textContent = text;
    node.classList.remove(
      "status-neutral",
      "status-positive",
      "status-warning",
      "status-negative"
    );
    node.classList.add(`status-${tone}`);
  }

  function setButtonBusy(button, busy, busyText) {
    if (!button) {
      return;
    }
    if (busy) {
      if (!button.dataset.idleText) {
        button.dataset.idleText = button.textContent;
      }
      button.disabled = true;
      button.setAttribute("aria-busy", "true");
      if (busyText) {
        button.textContent = busyText;
      }
      return;
    }
    button.disabled = false;
    button.removeAttribute("aria-busy");
    if (button.dataset.idleText) {
      button.textContent = button.dataset.idleText;
      delete button.dataset.idleText;
    }
  }

  function setCompositeButtonBusy(button, busy) {
    if (!button) {
      return;
    }
    button.disabled = busy;
    button.classList.toggle("is-busy", busy);
    if (busy) {
      button.setAttribute("aria-busy", "true");
    } else {
      button.removeAttribute("aria-busy");
    }
  }

  function showToast(message, tone = "info") {
    const region = byId("toast-region");
    if (!region) {
      return;
    }
    const toast = createNode("div", `toast toast-${tone}`, message);
    region.appendChild(toast);
    while (region.childElementCount > 3) {
      region.firstElementChild.remove();
    }
    window.setTimeout(() => {
      toast.remove();
    }, tone === "error" ? 7000 : 4800);
  }

  function apiErrorMessage(error) {
    if (error instanceof Error && error.message) {
      return error.message;
    }
    return "请求失败，请稍后重试。";
  }

  async function requestRaw(path, options = {}) {
    if (typeof path !== "string" || !path.startsWith("/api/")) {
      throw new Error("拒绝访问非本站 API 地址。");
    }

    const method = (options.method || "GET").toUpperCase();
    const headers = new Headers();
    if (options.accept !== null) {
      headers.set("Accept", options.accept || "application/json");
    }
    if (method !== "GET" && method !== "HEAD") {
      headers.set("X-GM-Request", "1");
    }
    if (options.body !== undefined) {
      headers.set("Content-Type", "application/json");
    }

    const controller = new AbortController();
    const timeout = window.setTimeout(() => controller.abort(), REQUEST_TIMEOUT_MS);
    const fetchOptions = {
      method,
      credentials: "same-origin",
      cache: "no-store",
      headers,
      signal: controller.signal
    };
    if (options.body !== undefined) {
      fetchOptions.body = JSON.stringify(options.body);
    }

    let response;
    const reqStartedAt = typeof performance !== "undefined" ? performance.now() : Date.now();
    try {
      response = await fetch(path, fetchOptions);
    } catch (error) {
      const elapsedMs = Math.max(
        1,
        Math.round((typeof performance !== "undefined" ? performance.now() : Date.now()) - reqStartedAt)
      );
      if (error && error.name === "AbortError") {
        recordApiReceipt(method, path, 408, elapsedMs, false, "请求超时");
        throw new Error(options.timeoutMessage || "请求超时，请检查服务端状态后重试。");
      }
      recordApiReceipt(method, path, 0, elapsedMs, false, "网络连接失败");
      throw new Error("无法连接 GM 服务，请确认回环端口正在运行。");
    } finally {
      window.clearTimeout(timeout);
    }

    const elapsedMs = Math.max(
      1,
      Math.round((typeof performance !== "undefined" ? performance.now() : Date.now()) - reqStartedAt)
    );
    return { response, elapsedMs, method };
  }

  async function requestJSON(path, options = {}) {
    const { response, elapsedMs, method } = await requestRaw(path, options);
    const responseText = await response.text();
    let payload = null;
    if (responseText) {
      try {
        payload = JSON.parse(responseText);
      } catch (_error) {
        payload = null;
      }
    }

    if (!response.ok) {
      const fallback =
        response.status === 401
          ? "会话已失效，请重新登录。"
          : response.status === 403
            ? "请求来源或安全标记校验失败。"
            : `请求失败（HTTP ${response.status}）。`;
      const message =
        payload && typeof payload.error === "string" && payload.error
          ? payload.error
          : fallback;
      recordApiReceipt(method, path, response.status, elapsedMs, false, message, payload || responseText);
      if (response.status === 401 && options.handleAuth !== false) {
        expireSession(message);
      }
      const error = new Error(message);
      error.status = response.status;
      error.payload = payload;
      throw error;
    }

    if (response.status === 204 || !responseText) {
      recordApiReceipt(method, path, response.status, elapsedMs, true, "204 No Content", null);
      return null;
    }
    if (payload === null) {
      recordApiReceipt(method, path, response.status, elapsedMs, false, "JSON 解析失败", responseText);
      throw new Error("服务端返回了无法解析的 JSON。");
    }
    recordApiReceipt(method, path, response.status, elapsedMs, true, "OK", payload);
    return payload;
  }

  function applyViewportEnvironment() {
    const params = new URLSearchParams(window.location.search);
    const overlay =
      params.get("overlay") === "1" || typeof window.__agfOverlay !== "undefined";
    if (overlay) {
      document.documentElement.dataset.overlayMode = "1";
    }
    if (overlay || params.get("mobile") === "1" || window.matchMedia("(pointer: coarse)").matches) {
      document.documentElement.dataset.mobileMode = "1";
    }
    const playerParam = params.get("player");
    if (playerParam === "1") {
      document.documentElement.dataset.playerMode = "1";
    } else if (playerParam === "0") {
      delete document.documentElement.dataset.playerMode;
    }
  }

  function bindMobileViewport() {
    const viewport = window.visualViewport;
    if (!viewport) {
      return;
    }

    let previousHeight = 0;
    const update = () => {
      const height = Math.floor(viewport.height);
      if (viewport.scale !== 1 || height <= 0 || height === previousHeight) {
        return;
      }
      const shrank = height < previousHeight;
      previousHeight = height;
      document.documentElement.style.setProperty("--gm-viewport-height", `${height}px`);

      const field = document.activeElement;
      if (!shrank || !field?.matches("input, textarea")) {
        return;
      }
      window.requestAnimationFrame(() => {
        if (document.activeElement !== field || previousHeight !== height) {
          return;
        }
        const rect = field.getBoundingClientRect();
        const pane = field.closest(".main-content, .save-transfer-grid")?.getBoundingClientRect();
        const top = Math.max(pane?.top ?? 0, viewport.offsetTop);
        const bottom = Math.min(pane?.bottom ?? Infinity, viewport.offsetTop + height);
        if (rect.top < top || rect.bottom > bottom) {
          field.scrollIntoView({ block: "nearest", inline: "nearest" });
        }
      });
    };
    viewport.addEventListener("resize", update);
    update();
  }

  function init() {
    applyViewportEnvironment();
    if (isMobileMode()) {
      bindMobileViewport();
      state.equipGrant.pageSize = MOBILE_CATALOG_PAGE_SIZE;
    }
    initTheme();
    initLiquidGlassOptics();
    bindGlobalImageFallbackListener();
    bindThemeEvents();
    bindWin10WorkspaceControls();
    bindQuickFillChips();
    bindSessionEvents();
    bindNavigationEvents();
    bindKeyboardShortcuts();
    bindOverviewEvents();
    bindOnlinePlayersEvents();
    bindAllowlistEvents();
    bindPlayerEvents();
    bindSaveTransferEvents();
    bindItemPickers();
    bindRewardEvents();
    bindEquipGrantEvents();
    bindMailEvents();
    bindMailCampaignEvents();
    bindOperationsEvents();
    bindLogsCenterEvents();
    bindEventStreamEvents();
    renderPlayerCurrencyIcons();
    syncPlayerModeLayout();
    window.addEventListener("agf:player-mode-change", syncPlayerModeLayout);
    window.__agfSetTheme = (nextTheme) => {
      if (nextTheme === "dark" || nextTheme === "light") {
        applyTheme(nextTheme, { persist: true });
      }
    };
    window.__agfSetPlayerMode = (enabled) => {
      if (enabled) {
        document.documentElement.dataset.playerMode = "1";
      } else {
        delete document.documentElement.dataset.playerMode;
      }
      syncPlayerModeLayout();
    };
    void restoreSession();
  }

  function initTheme() {
    const urlTheme = new URLSearchParams(window.location.search).get("theme");
    let saved = "light";
    if (urlTheme === "dark" || urlTheme === "light") {
      saved = urlTheme;
    } else {
      try {
        const candidate = window.localStorage.getItem("agf_gm_theme");
        if (candidate === "dark" || candidate === "light") {
          saved = candidate;
        }
      } catch (_error) {
        saved = "light";
      }
    }
    applyTheme(saved, { persist: urlTheme === "dark" || urlTheme === "light" });
  }

  function applyTheme(theme, options = {}) {
    const next = theme === "dark" ? "dark" : "light";
    state.theme = next;
    document.documentElement.dataset.theme = next;
    const meta = document.querySelector('meta[name="theme-color"]');
    if (meta) {
      meta.setAttribute("content", next === "dark" ? "#0c0b17" : "#e7e7f4");
    }
    document.querySelectorAll("[data-theme-toggle]").forEach((button) => {
      const isDark = next === "dark";
      button.setAttribute("aria-pressed", String(isDark));
      button.setAttribute("aria-label", isDark ? "切换浅色模式" : "切换深色模式");
      const label = button.querySelector("[data-theme-label]");
      if (label) {
        label.textContent = isDark ? "浅色" : "深色";
      }
    });
    if (options.persist !== false) {
      try {
        window.localStorage.setItem("agf_gm_theme", next);
      } catch (_error) {
        // Ignore storage quota / privacy mode failures.
      }
    }
  }

  const RING_SECTORS = [
    { page: "overview", cn: "总览", en: "OVERVIEW" },
    { page: "players", cn: "玩家", en: "PLAYERS" },
    { page: "equip-grant", cn: "发装", en: "EQUIP" },
    { page: "mail", cn: "邮件", en: "MAIL" },
    { page: "operations", cn: "排期", en: "EVENTS" },
    { page: "events", cn: "日志", en: "AUDIT" }
  ];

  function initLiquidGlassOptics() {
    // 1. Pre-bake radial spherical displacement map on offscreen canvas for #lg-refract-ring
    const feImg = byId("lg-img-ring");
    if (feImg && typeof document.createElement === "function") {
      try {
        const size = 96;
        const cv = document.createElement("canvas");
        cv.width = size;
        cv.height = size;
        const ctx = cv.getContext("2d");
        if (ctx) {
          const img = ctx.createImageData(size, size);
          const d = img.data;
          const c = (size - 1) / 2;
          for (let y = 0; y < size; y += 1) {
            for (let x = 0; x < size; x += 1) {
              const nx = (x - c) / c;
              const ny = (y - c) / c;
              const r = Math.hypot(nx, ny);
              const idx = (y * size + x) * 4;
              if (r > 1 || r < 0.001) {
                d[idx] = 128;
                d[idx + 1] = 128;
                d[idx + 2] = 128;
                d[idx + 3] = 255;
              } else {
                const mag = Math.pow(r, 2.5);
                d[idx] = Math.round(128 + (nx / r) * mag * 127);
                d[idx + 1] = Math.round(128 + (ny / r) * mag * 127);
                d[idx + 2] = 128;
                d[idx + 3] = 255;
              }
            }
          }
          ctx.putImageData(img, 0, 0);
          feImg.setAttribute("href", cv.toDataURL("image/png"));
        }
      } catch (_err) {
        // Fallback silently if canvas unavailable
      }
    }

    // 2. Interactive pointer-following liquid specular glint
    document.addEventListener(
      "pointermove",
      (event) => {
        if (event.pointerType && event.pointerType !== "mouse") {
          return;
        }
        const target =
          event.target && typeof event.target.closest === "function"
            ? event.target.closest(".lg-glint")
            : null;
        if (!target) {
          return;
        }
        const rect = target.getBoundingClientRect();
        if (rect.width <= 0 || rect.height <= 0) {
          return;
        }
        target.style.setProperty("--mx", `${(((event.clientX - rect.left) / rect.width) * 100).toFixed(1)}%`);
        target.style.setProperty("--my", `${(((event.clientY - rect.top) / rect.height) * 100).toFixed(1)}%`);
      },
      { passive: true }
    );

    // 3. Build 6 interactive glass sector petals in the spherical telemetry hub
    renderTelemetryRingSectors("overview");
  }

  function renderTelemetryRingSectors(activePage) {
    const group = byId("lg-ring-sectors");
    if (!group) {
      return;
    }
    const NS = "http://www.w3.org/2000/svg";
    clearNode(group);
    const cx = 140;
    const cy = 140;
    const rOut = 124;
    const rIn = 91;
    const gap = 3.6;
    const polar = (r, deg) => {
      const rad = ((deg - 90) * Math.PI) / 180;
      return [cx + r * Math.cos(rad), cy + r * Math.sin(rad)];
    };

    RING_SECTORS.forEach((item, idx) => {
      const a0 = idx * 60 - 30 + gap / 2;
      const a1 = (idx + 1) * 60 - 30 - gap / 2;
      const mid = (a0 + a1) / 2;
      const [x1, y1] = polar(rOut, a0);
      const [x2, y2] = polar(rOut, a1);
      const [x3, y3] = polar(rIn, a1);
      const [x4, y4] = polar(rIn, a0);
      const [tx, ty] = polar((rOut + rIn) / 2, mid);

      const g = document.createElementNS(NS, "g");
      const path = document.createElementNS(NS, "path");
      path.setAttribute(
        "d",
        `M ${x1.toFixed(1)} ${y1.toFixed(1)} A ${rOut} ${rOut} 0 0 1 ${x2.toFixed(1)} ${y2.toFixed(1)} L ${x3.toFixed(1)} ${y3.toFixed(1)} A ${rIn} ${rIn} 0 0 0 ${x4.toFixed(1)} ${y4.toFixed(1)} Z`
      );
      path.setAttribute("class", item.page === activePage ? "r-sector is-active" : "r-sector");
      path.addEventListener("click", () => {
        navigateTo(item.page);
      });

      const txt = document.createElementNS(NS, "text");
      txt.setAttribute("class", "r-txt");
      txt.setAttribute("x", tx.toFixed(1));
      txt.setAttribute("y", (ty - 1).toFixed(1));
      txt.textContent = item.cn;

      const sub = document.createElementNS(NS, "text");
      sub.setAttribute("class", "r-sub");
      sub.setAttribute("x", tx.toFixed(1));
      sub.setAttribute("y", (ty + 9).toFixed(1));
      sub.textContent = item.en;

      g.append(path, txt, sub);
      group.appendChild(g);
    });
  }

  function updateTelemetryRing(data) {
    const tagNode = byId("lg-ring-tag");
    const uptimeNode = byId("lg-ring-uptime");
    const subNode = byId("lg-ring-sub");
    const arcOnline = byId("lg-ring-arc-online");
    const arcHeap = byId("lg-ring-arc-heap");
    const arcGo = byId("lg-ring-arc-go");
    if (!uptimeNode || !subNode) {
      return;
    }
    if (tagNode) {
      tagNode.textContent = "ONLINE";
    }
    const secs = Number(data && data.uptimeSeconds);
    clearNode(uptimeNode);
    if (Number.isFinite(secs) && secs >= 0) {
      if (secs >= 3600) {
        const hrs = Math.floor(secs / 3600);
        uptimeNode.append(document.createTextNode(String(hrs)), createNode("small", "", "小时"));
      } else if (secs >= 60) {
        const mins = Math.floor(secs / 60);
        uptimeNode.append(document.createTextNode(String(mins)), createNode("small", "", "分钟"));
      } else {
        uptimeNode.append(document.createTextNode(String(Math.floor(secs))), createNode("small", "", "秒"));
      }
    } else {
      uptimeNode.textContent = "—";
    }
    const heapLabel = data && hasDisplayValue(data.heapBytes) ? formatBytes(data.heapBytes) : "—";
    const goLabel = data && hasDisplayValue(data.goroutines) ? `${formatNumber(data.goroutines)} GO` : "— GO";
    subNode.textContent = `${heapLabel} · ${goLabel}`;

    const players = Math.max(1, Number(data && data.playerCount) || 1);
    const online = Math.max(0, Number(data && data.onlineCount) || 0);
    const onlineRatio = Math.max(0.18, Math.min(0.92, online / players + 0.16));
    const heapRatio = Math.max(0.22, Math.min(0.92, (Number(data && data.heapBytes) || 0) / (256 * 1024 * 1024) + 0.22));
    const goRatio = Math.max(0.26, Math.min(0.92, (Number(data && data.goroutines) || 0) / 220 + 0.26));
    if (arcOnline) {
      arcOnline.setAttribute("stroke-dasharray", `${(490 * onlineRatio).toFixed(0)} 490`);
    }
    if (arcHeap) {
      arcHeap.setAttribute("stroke-dasharray", `${(434 * heapRatio).toFixed(0)} 434`);
    }
    if (arcGo) {
      arcGo.setAttribute("stroke-dasharray", `${(377 * goRatio).toFixed(0)} 377`);
    }
  }

  function bindThemeEvents() {
    document.querySelectorAll("[data-theme-toggle]").forEach((button) => {
      button.addEventListener("click", () => {
        applyTheme(state.theme === "dark" ? "light" : "dark");
      });
    });
  }

  function updateGlobalTargetBar() {
    const chip = byId("global-target-chip");
    const text = byId("global-target-text");
    if (!chip || !text) {
      return;
    }
    const uid = selectedPlayerUid();
    const isCompactViewport =
      document.documentElement.dataset.overlayMode === "1" ||
      window.innerWidth <= 680 ||
      window.innerHeight <= 520;
    if (!isValidUid(uid)) {
      chip.classList.remove("is-locked");
      text.textContent = isCompactViewport ? "未锁定" : "未锁定 UID";
      return;
    }
    chip.classList.add("is-locked");
    const player = state.selectedPlayer;
    const nick =
      player && hasDisplayValue(player.nickname) ? String(player.nickname) : "";
    if (isCompactViewport) {
      text.textContent = nick ? `${uid}·${nick}` : `UID:${uid}`;
    } else if (nick) {
      text.textContent = `UID ${uid} · ${nick}`;
    } else {
      text.textContent = `UID ${uid}`;
    }
  }

  function setReceiptDrawerOpen(open) {
    const drawer = byId("receipt-drawer");
    const toggleBtn = byId("receipt-drawer-toggle");
    if (!drawer) {
      return;
    }
    drawer.classList.toggle("is-collapsed", !open);
    if (toggleBtn) {
      toggleBtn.setAttribute("aria-expanded", String(Boolean(open)));
    }
  }

  function renderReceiptDrawer() {
    const countNode = byId("receipt-count");
    const badgeNode = byId("receipt-badge-count");
    const listNode = byId("receipt-list");
    const emptyNode = byId("receipt-empty");
    const total = state.receipts.length;
    if (countNode) {
      countNode.textContent = `${total} 条`;
    }
    if (badgeNode) {
      badgeNode.textContent = String(total);
    }
    if (!listNode) {
      return;
    }
    listNode.querySelectorAll(".receipt-row").forEach((row) => row.remove());
    if (!total) {
      if (emptyNode) {
        emptyNode.hidden = false;
      }
      return;
    }
    if (emptyNode) {
      emptyNode.hidden = true;
    }
    state.receipts.forEach((entry) => {
      const row = createNode("div", "receipt-row");
      const codeEl = createNode(
        "span",
        `receipt-code ${entry.ok ? "is-ok" : "is-err"}`,
        entry.code ? String(entry.code) : "ERR"
      );
      const timeEl = createNode("span", "muted-text mono", entry.time);
      const cmdEl = createNode("span", "receipt-cmd", `${entry.method} ${entry.path}`);
      const msEl = createNode("span", "muted-text mono", `${entry.ms}ms`);
      const copyBtn = createNode("button", "button button-quiet button-xs", "复制");
      copyBtn.type = "button";
      copyBtn.addEventListener("click", () => {
        if (navigator.clipboard && navigator.clipboard.writeText) {
          void navigator.clipboard
            .writeText(entry.raw)
            .then(() => showToast("已复制接口回执", "success"))
            .catch(() => showToast("复制失败，请手动查看控制台", "error"));
        }
      });
      row.append(codeEl, timeEl, cmdEl, msEl, copyBtn);
      listNode.appendChild(row);
    });
  }

  function recordApiReceipt(method, path, code, ms, ok, summary, payload = null) {
    // Keep background 5s polling quiet unless it failed.
    if (
      ok &&
      method === "GET" &&
      (path === "/api/overview" || path === "/api/session" || path === "/api/runtime/metrics")
    ) {
      return;
    }
    let rawText = "";
    try {
      rawText = JSON.stringify(
        {
          time: new Date().toISOString(),
          method,
          path,
          code,
          ms,
          ok,
          summary,
          payload
        },
        null,
        2
      );
    } catch (_error) {
      rawText = `${method} ${path} -> ${code} (${ms}ms) ${summary}`;
    }
    state.receipts.unshift({
      ok: Boolean(ok),
      code,
      ms,
      method,
      path,
      time: shortClock(),
      summary,
      raw: rawText
    });
    if (state.receipts.length > 50) {
      state.receipts.length = 50;
    }
    renderReceiptDrawer();
  }

  function bindWin10WorkspaceControls() {
    const chip = byId("global-target-chip");
    if (chip) {
      chip.addEventListener("click", () => {
        navigateTo("players");
      });
    }

    const quickSearch = byId("global-quick-search");
    if (quickSearch) {
      quickSearch.addEventListener("keydown", (event) => {
        if (event.key !== "Enter") {
          return;
        }
        event.preventDefault();
        const q = quickSearch.value.trim();
        if (!q) {
          return;
        }
        if (/^\d+$/.test(q)) {
          const uid = Number(q);
          navigateTo("players");
          if (isValidUid(uid)) {
            void loadPlayer(uid);
          }
          return;
        }
        if (state.currentPage === "equip-grant") {
          const eqInput = byId("equip-template-search");
          if (eqInput) {
            eqInput.value = q;
            eqInput.dispatchEvent(new Event("input", { bubbles: true }));
            eqInput.focus();
          }
          return;
        }
        if (state.currentPage === "operations") {
          const opInput = byId("operations-search");
          if (opInput) {
            opInput.value = q;
            opInput.dispatchEvent(new Event("input", { bubbles: true }));
            opInput.focus();
          }
          return;
        }
        if (state.currentPage === "mail") {
          const mailInput = byId("mail-item-search");
          if (mailInput) {
            mailInput.value = q;
            mailInput.dispatchEvent(new Event("input", { bubbles: true }));
            mailInput.focus();
          }
          return;
        }
        navigateTo("players");
        const playerQuery = byId("player-query");
        if (playerQuery) {
          playerQuery.value = q;
          void loadPlayerDirectory({ query: q, offset: 0 });
        }
      });
    }

    const alphaBtn = byId("overlay-alpha-toggle");
    if (alphaBtn) {
      alphaBtn.addEventListener("click", () => {
        const next =
          document.documentElement.dataset.overlayAlpha === "translucent"
            ? ""
            : "translucent";
        if (next) {
          document.documentElement.dataset.overlayAlpha = next;
        } else {
          delete document.documentElement.dataset.overlayAlpha;
        }
        const isTrans = Boolean(next);
        alphaBtn.setAttribute("aria-pressed", String(isTrans));
        alphaBtn.textContent = isTrans ? "实底" : "透视";
      });
    }

    const collapseBtn = byId("overlay-collapse-toggle");
    if (collapseBtn && document.documentElement.dataset.overlayMode !== "1") {
      collapseBtn.addEventListener("click", () => {
        const collapsed = document.documentElement.dataset.overlayCollapsed !== "1";
        if (collapsed) {
          document.documentElement.dataset.overlayCollapsed = "1";
        } else {
          delete document.documentElement.dataset.overlayCollapsed;
        }
        collapseBtn.setAttribute("aria-expanded", String(!collapsed));
        collapseBtn.textContent = collapsed ? "展开" : "收起";
      });
    }

    const receiptToggle = byId("receipt-drawer-toggle");
    if (receiptToggle) {
      receiptToggle.addEventListener("click", () => {
        const drawer = byId("receipt-drawer");
        setReceiptDrawerOpen(drawer ? drawer.classList.contains("is-collapsed") : true);
      });
    }

    const receiptClose = byId("receipt-close-button");
    if (receiptClose) {
      receiptClose.addEventListener("click", () => setReceiptDrawerOpen(false));
    }

    const receiptClear = byId("receipt-clear-button");
    if (receiptClear) {
      receiptClear.addEventListener("click", () => {
        state.receipts = [];
        renderReceiptDrawer();
      });
    }

    window.addEventListener("resize", () => updateGlobalTargetBar());
  }

  function bindQuickFillChips() {
    document.querySelectorAll("[data-fill-target][data-fill-value]").forEach((button) => {
      button.addEventListener("click", () => {
        const target = byId(button.dataset.fillTarget);
        if (!target) {
          return;
        }
        target.value = button.dataset.fillValue;
        target.dispatchEvent(new Event("input", { bubbles: true }));
        focusQuietly(target, { skipOnTouch: true });
      });
    });
  }

  function isEditableTarget(target) {
    if (!target || !(target instanceof Element)) {
      return false;
    }
    const tag = target.tagName;
    if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") {
      return true;
    }
    return Boolean(target.isContentEditable);
  }

  function isPlayerMode() {
    return document.documentElement.dataset.playerMode === "1";
  }

  function defaultPage() {
    return isPlayerMode() ? "players" : "overview";
  }

  function playerModeTitle(page) {
    if (!isPlayerMode()) {
      return PAGE_META[page] ? PAGE_META[page].title : "";
    }
    const map = {
      players: "角色与资源",
      "equip-grant": "装备定制",
      mail: "邮件补给",
      operations: "卡池与活动"
    };
    return map[page] || (PAGE_META[page] ? PAGE_META[page].title : "");
  }

  function syncPlayerModeLayout() {
    const simple = isPlayerMode();
    document.querySelectorAll("details.catalog-extra").forEach((el) => {
      el.open = !simple;
    });
    if (state.authenticated) {
      if (simple && (state.currentPage === "overview" || state.currentPage === "events")) {
        navigateTo("players");
        return;
      }
      const meta = PAGE_META[state.currentPage];
      if (meta && !document.body.classList.contains("desk-mode") && !document.body.classList.contains("desk-gm-offline")) {
        const t = state.currentPage === "players" && state.saveTransfer.pickingPlayer
          ? "选择要迁移的玩家"
          : playerModeTitle(state.currentPage);
        byId("page-title").textContent = t;
      }
    }
  }

  function bindKeyboardShortcuts() {
    document.addEventListener("keydown", (event) => {
      if (!state.authenticated) {
        return;
      }
      const pageOrder = isPlayerMode()
        ? ["players", "equip-grant", "mail", "operations"]
        : ["overview", "players", "equip-grant", "mail", "operations", "events"];
      if ((event.ctrlKey || event.metaKey) && !event.altKey && event.key.toLowerCase() === "k") {
        event.preventDefault();
        const quickSearch = byId("global-quick-search");
        if (quickSearch && quickSearch.offsetParent !== null) {
          quickSearch.focus();
          quickSearch.select();
          return;
        }
      }
      if (event.key === "Escape") {
        const openDialog = document.querySelector("dialog[open]");
        if (openDialog && typeof openDialog.close === "function") {
          event.preventDefault();
          openDialog.close("cancel");
          return;
        }
        const drawer = byId("receipt-drawer");
        if (drawer && !drawer.classList.contains("is-collapsed")) {
          event.preventDefault();
          setReceiptDrawerOpen(false);
          return;
        }
        if (isEditableTarget(event.target) && typeof event.target.blur === "function") {
          event.target.blur();
          return;
        }
      }
      if (event.ctrlKey || event.metaKey || event.altKey) {
        return;
      }
      if (document.querySelector("dialog[open]") || isEditableTarget(event.target)) {
        return;
      }
      if (event.key >= "1" && event.key <= "6") {
        const page = pageOrder[Number(event.key) - 1];
        if (page) {
          event.preventDefault();
          navigateTo(page);
        }
        return;
      }
      if (event.key === "/") {
        let inputId = "";
        if (state.currentPage === "overview") {
          inputId = "global-quick-search";
        } else if (state.currentPage === "players") {
          inputId =
            state.playersSubView === "online"
              ? "online-players-search"
              : state.playersSubView === "allowlist"
                ? "allowlist-search"
                : "player-query";
        } else if (state.currentPage === "equip-grant") {
          inputId = "equip-template-search";
        } else if (state.currentPage === "mail") {
          inputId = "mail-item-search";
        } else if (state.currentPage === "operations") {
          inputId = "operations-search";
        } else if (state.currentPage === "events") {
          if (state.logsTab === "categories") {
            inputId = "log-tail-keyword";
          } else if (state.logsTab === "users") {
            inputId = "user-log-tail-keyword";
          } else if (state.logsTab === "audit") {
            inputId = "audit-keyword-filter";
          } else {
            inputId = "event-keyword-filter";
          }
        }
        const input = inputId ? byId(inputId) : null;
        if (input && !input.disabled) {
          event.preventDefault();
          input.focus();
          input.select();
        }
        return;
      }
      if (event.key === "r" || event.key === "R") {
        event.preventDefault();
        void refreshCurrentPage();
      }
    });
  }

  function bindSessionEvents() {
    byId("login-form").addEventListener("submit", async (event) => {
      event.preventDefault();
      if (state.setupRequired) {
        await submitPasswordSetup();
        return;
      }
      await submitLogin();
    });

    bindPasswordVisibility("password-input", "toggle-password-button");
    bindPasswordVisibility("confirm-password-input", "toggle-confirm-password-button");

    byId("logout-button").addEventListener("click", async () => {
      const button = byId("logout-button");
      setButtonBusy(button, true, "正在退出…");
      try {
        await requestJSON("/api/session", {
          method: "DELETE",
          handleAuth: false
        });
        showLogin("会话已安全退出。", "success");
      } catch (error) {
        if (error.status === 401) {
          showLogin("会话已退出。", "success");
        } else {
          showToast(apiErrorMessage(error), "error");
        }
      } finally {
        setButtonBusy(button, false);
      }
    });
  }

  function bindPasswordVisibility(inputId, buttonId) {
    byId(buttonId).addEventListener("click", () => {
      const input = byId(inputId);
      const button = byId(buttonId);
      const show = input.type === "password";
      input.type = show ? "text" : "password";
      button.textContent = show ? "隐藏" : "显示";
      button.setAttribute("aria-pressed", String(show));
      input.focus();
    });
  }

  async function submitLogin() {
    const input = byId("password-input");
    const button = byId("login-button");
    const password = input.value;
    setFeedback("login-feedback", "");
    if (!password) {
      setFeedback("login-feedback", "请输入 GM 密码。", "error");
      input.focus();
      return;
    }

    setButtonBusy(button, true, "正在验证…");
    try {
      const response = await requestJSON("/api/session", {
        method: "POST",
        body: { token: password },
        handleAuth: false
      });
      if (!response || response.authenticated !== true) {
        throw new Error("服务端未确认登录成功。");
      }
      input.value = "";
      loginSuccess();
    } catch (error) {
      setFeedback("login-feedback", apiErrorMessage(error), "error");
      input.focus();
      input.select();
    } finally {
      setButtonBusy(button, false);
    }
  }

  async function submitPasswordSetup() {
    const input = byId("password-input");
    const confirmationInput = byId("confirm-password-input");
    const button = byId("login-button");
    const password = input.value;
    const confirmation = confirmationInput.value;
    setFeedback("login-feedback", "");

    if (Array.from(password).length < 8) {
      setFeedback("login-feedback", "GM 密码至少需要 8 个 Unicode 字符。", "error");
      input.focus();
      return;
    }
    if (new TextEncoder().encode(password).length > 256) {
      setFeedback("login-feedback", "GM 密码最多允许 256 个 UTF-8 字节。", "error");
      input.focus();
      input.select();
      return;
    }
    if (password !== confirmation) {
      setFeedback("login-feedback", "两次输入的密码不一致。", "error");
      confirmationInput.focus();
      confirmationInput.select();
      return;
    }

    let setupConflict = false;
    setButtonBusy(button, true, "正在设置…");
    try {
      const response = await requestJSON("/api/setup", {
        method: "POST",
        body: { password, confirmPassword: confirmation },
        handleAuth: false
      });
      if (
        !response ||
        response.authenticated !== true ||
        response.setupRequired !== false
      ) {
        throw new Error("服务端未确认 GM 密码设置成功。");
      }
      input.value = "";
      confirmationInput.value = "";
      state.setupRequired = false;
      loginSuccess();
    } catch (error) {
      if (error.status === 409) {
        setupConflict = true;
      } else {
        setFeedback("login-feedback", apiErrorMessage(error), "error");
        input.focus();
        input.select();
      }
    } finally {
      setButtonBusy(button, false);
    }

    if (setupConflict) {
      await handleSetupConflict();
    }
  }

  async function restoreSession() {
    try {
      const response = await requestJSON("/api/session", {
        handleAuth: false
      });
      applySessionResponse(response);
    } catch (error) {
      if (error.status === 401) {
        showLogin("");
        return;
      }
      showLogin(apiErrorMessage(error), "error");
    }
  }

  async function handleSetupConflict() {
    const message = "GM 密码已在另一页面设置，请直接登录。";
    try {
      const response = await requestJSON("/api/session", {
        handleAuth: false
      });
      applySessionResponse(response, message);
    } catch (error) {
      if (error.status === 401 || error.status === 409) {
        showLogin(message, "info");
      } else {
        showLogin(apiErrorMessage(error), "error");
      }
    }
  }

  function updateServerVersionBadge(payload) {
    if (!payload || typeof payload !== "object") {
      return;
    }
    const summary = typeof payload.versionSummary === "string" ? payload.versionSummary.trim() : "";
    if (!summary) {
      return;
    }
    const titleParts = [`版本: ${summary}`];
    if (typeof payload.buildVersion === "string" && payload.buildVersion.trim()) {
      titleParts.push(`Build: ${payload.buildVersion.trim()}`);
    }
    if (typeof payload.buildCommit === "string" && payload.buildCommit.trim()) {
      titleParts.push(`Commit: ${payload.buildCommit.trim()}`);
    }
    const tooltip = titleParts.join(" · ");
    for (const id of ["server-version-badge", "login-version-badge"]) {
      const node = byId(id);
      if (!node) {
        continue;
      }
      node.textContent = summary;
      node.title = tooltip;
      node.hidden = false;
    }
  }

  function applySessionResponse(response, message = "") {
    updateServerVersionBadge(response);
    state.passwordless = Boolean(response && response.passwordless === true);
    setHidden("logout-button", state.passwordless);
    if (response && response.authenticated === true) {
      loginSuccess();
      return;
    }
    if (response && response.setupRequired === true) {
      showSetup(message);
      return;
    }
    showLogin(message);
  }

  function loginSuccess() {
    state.authenticated = true;
    state.setupRequired = false;
    state.sessionExpiring = false;
    byId("password-input").value = "";
    byId("confirm-password-input").value = "";
    setHidden("login-view", true);
    setHidden("app-view", false);
    setHidden("logout-button", state.passwordless);
    setStatus("session-state", state.passwordless ? "本机免密已连接" : "会话已连接", "positive");
    setFeedback("login-feedback", "");

    const page = pageFromHash();
    if (!location.hash || !PAGE_META[location.hash.slice(1)]) {
      history.replaceState(null, "", `#${page}`);
    }
    showPage(page, { focusPage: false });
    if (state.selectedPlayerUid === null) {
      try {
        const savedUid = Number(window.localStorage.getItem("agf_gm_last_uid"));
        if (isValidUid(savedUid)) {
          state.selectedPlayerUid = savedUid;
          updateGlobalTargetBar();
          void loadPlayer(savedUid, { quiet: true });
        }
      } catch (_error) {
        // Ignore storage restrictions.
      }
    } else {
      updateGlobalTargetBar();
    }
  }

  function showLogin(message = "", tone = "info") {
    state.authenticated = false;
    state.setupRequired = false;
    state.passwordless = false;
    state.sessionExpiring = false;
    setHidden("logout-button", false);
    state.eventsPaused = false;
    state.eventsBuffer = [];
    stopOverviewPolling();
    stopOnlinePlayersPolling();
    stopLogTailPolling();
    stopUserLogTailPolling();
    stopOperationsClock();
    disconnectEventStream();
    setSaveTransferPlayerPicking(false);
    byId("save-transfer-dialog").close();
    const kickDlg = byId("kick-player-dialog");
    if (kickDlg && kickDlg.open) {
      kickDlg.close();
    }
    const revokeDlg = byId("revoke-campaign-dialog");
    if (revokeDlg && revokeDlg.open) {
      revokeDlg.close();
    }
    setHidden("app-view", true);
    setHidden("login-view", false);
    setCredentialMode(false);
    byId("login-title").textContent = "AGFNEW GM";
    byId("login-copy").textContent =
      "本机 GM 后台。凭据不会写入浏览器存储。";
    byId("login-button").textContent = "登录控制台";
    setFeedback("login-feedback", message, tone);
    window.setTimeout(() => byId("password-input").focus(), 0);
  }

  function showSetup(message = "", tone = "info") {
    state.authenticated = false;
    state.setupRequired = true;
    state.passwordless = false;
    state.sessionExpiring = false;
    setHidden("logout-button", false);
    stopOverviewPolling();
    stopOnlinePlayersPolling();
    stopLogTailPolling();
    stopUserLogTailPolling();
    stopOperationsClock();
    disconnectEventStream();
    setHidden("app-view", true);
    setHidden("login-view", false);
    setCredentialMode(true);
    byId("login-title").textContent = "设置 GM 密码";
    byId("login-copy").textContent =
      "首次启用需要设置本机访问密码。密码不会写入浏览器存储。";
    byId("login-button").textContent = "设置并登录";
    setFeedback("login-feedback", message, tone);
    window.setTimeout(() => byId("password-input").focus(), 0);
  }

  function setCredentialMode(setupMode) {
    const passwordInput = byId("password-input");
    const confirmationInput = byId("confirm-password-input");
    passwordInput.value = "";
    confirmationInput.value = "";
    passwordInput.autocomplete = setupMode ? "new-password" : "current-password";
    passwordInput.type = "password";
    confirmationInput.type = "password";
    setHidden("confirm-password-label", !setupMode);
    setHidden("confirm-password-field", !setupMode);
    setHidden("password-requirements", !setupMode);
    byId("toggle-password-button").textContent = "显示";
    byId("toggle-password-button").setAttribute("aria-pressed", "false");
    byId("toggle-confirm-password-button").textContent = "显示";
    byId("toggle-confirm-password-button").setAttribute("aria-pressed", "false");
  }

  function expireSession(message) {
    if (state.sessionExpiring) {
      return;
    }
    state.sessionExpiring = true;
    showLogin(message || "会话已失效，请重新登录。", "error");
    showToast("GM 会话已失效，请重新登录。", "error");
  }

  function bindNavigationEvents() {
    document.querySelectorAll(".nav-button").forEach((button) => {
      button.addEventListener("click", () => {
        navigateTo(button.dataset.page);
      });
    });

    window.addEventListener("hashchange", () => {
      if (state.authenticated) {
        showPage(pageFromHash(), { focusPage: true });
      }
    });

    byId("refresh-page-button").addEventListener("click", () => {
      void refreshCurrentPage();
    });

    document.addEventListener("visibilitychange", () => {
      if (!state.authenticated) {
        return;
      }
      if (document.hidden) {
        stopOverviewPolling();
        stopOnlinePlayersPolling();
        stopLogTailPolling();
        stopUserLogTailPolling();
        return;
      }
      if (state.currentPage === "overview") {
        startOverviewPolling();
        if (!state.overviewLoading) {
          void loadOverview({ quiet: true });
        }
      } else if (state.currentPage === "players" && state.playersSubView === "online") {
        startOnlinePlayersPolling();
        void loadOnlinePlayers({ quiet: true });
      } else if (state.currentPage === "events" && state.logsTab === "categories") {
        startLogTailPolling();
      } else if (state.currentPage === "events" && state.logsTab === "users") {
        startUserLogTailPolling();
      }
    });
  }

  function pageFromHash() {
    const candidate = location.hash.startsWith("#") ? location.hash.slice(1) : "";
    if (isPlayerMode() && (candidate === "overview" || candidate === "events")) {
      return "players";
    }
    return PAGE_META[candidate] ? candidate : defaultPage();
  }

  function navigateTo(page) {
    if (isPlayerMode() && (page === "overview" || page === "events")) {
      page = "players";
    }
    if (!PAGE_META[page] || !state.authenticated) {
      return;
    }
    if (location.hash === `#${page}`) {
      showPage(page, { focusPage: true });
      return;
    }
    location.hash = page;
  }

  function showPage(page, options = {}) {
    if (isPlayerMode() && (page === "overview" || page === "events")) {
      page = "players";
    }
    if (!state.authenticated || !PAGE_META[page]) {
      return;
    }

    if (state.currentPage === "events" && page !== "events") {
      disconnectEventStream();
      stopLogTailPolling();
      stopUserLogTailPolling();
    }
    if (state.currentPage === "overview" && page !== "overview") {
      stopOverviewPolling();
    }
    if (state.currentPage === "operations" && page !== "operations") {
      stopOperationsClock();
    }
    if (state.currentPage === "players" && page !== "players") {
      cancelPlayerFilterTimer();
      stopOnlinePlayersPolling();
      setSaveTransferPlayerPicking(false);
    }

    state.currentPage = page;
    const meta = PAGE_META[page];
    const displayTitle = playerModeTitle(page);
    byId("page-title").textContent = page === "players" && state.saveTransfer.pickingPlayer
      ? "选择要迁移的玩家"
      : displayTitle;
    byId("page-kicker").textContent = meta.kicker;
    const subtitle = byId("page-subtitle");
    if (subtitle) {
      subtitle.textContent = meta.subtitle || "";
    }
    document.title = `${displayTitle} · AGFNEW GM`;

    document.querySelectorAll(".nav-button").forEach((button) => {
      const active = button.dataset.page === page;
      button.classList.toggle("is-active", active);
      if (active) {
        button.setAttribute("aria-current", "page");
        if (typeof button.scrollIntoView === "function") {
          button.scrollIntoView({ block: "nearest", inline: "center" });
        }
      } else {
        button.removeAttribute("aria-current");
      }
    });

    document.querySelectorAll("[data-page-panel]").forEach((panel) => {
      panel.hidden = panel.dataset.pagePanel !== page;
    });

    if (options.focusPage !== false) {
      byId("page-title").focus({ preventScroll: true });
      const mainContent = document.querySelector(".main-content");
      if (mainContent) {
        mainContent.scrollTop = 0;
      }
      window.scrollTo({ top: 0, behavior: "instant" });
    }

    if (page === "overview") {
      void loadOverview();
      startOverviewPolling();
    } else if (page === "players") {
      cancelPlayerFilterTimer();
      ensurePickerCatalog(state.pickers.get("reward"));
      if (isPlayerMode() && state.playersSubView !== "directory") {
        setPlayersSubView("directory", { load: false });
      }
      if (state.playersSubView === "online") {
        void loadOnlinePlayers();
        startOnlinePlayersPolling();
      } else if (state.playersSubView === "allowlist") {
        void loadAllowlist();
      } else if (!state.playerDirectory.loaded && !state.playerDirectory.loading) {
        byId("player-query").value = "";
        void loadPlayerDirectory({ query: "", offset: 0 });
      }
    } else if (page === "equip-grant") {
      updateEquipGrantTarget();
      void ensureEquipOptionsLoaded();
      if (!state.equipGrant.playerResults.length) {
        void searchEquipPlayers("");
      }
    } else if (page === "mail") {
      ensurePickerCatalog(state.pickers.get("mail"));
      updateMailTargetUi();
      void loadMailCampaigns({ quiet: true });
    } else if (page === "operations") {
      void loadOperations();
      startOperationsClock();
    } else if (page === "events") {
      if (state.logsTab === "categories") {
        void loadLogCategories({ autoLoadTail: true });
        startLogTailPolling();
      } else if (state.logsTab === "users") {
        void loadUserLogs({ autoLoadTail: true });
        startUserLogTailPolling();
      } else if (state.logsTab === "audit") {
        void loadAuditHistory();
      } else {
        syncEventLevelPills();
        connectEventStream();
      }
    }
  }

  async function refreshCurrentPage() {
    const button = byId("refresh-page-button");
    setButtonBusy(button, true, "刷新中…");
    try {
      if (state.currentPage === "overview") {
        await loadOverview();
      } else if (state.currentPage === "players") {
        if (state.playersSubView === "online") {
          await loadOnlinePlayers();
        } else if (state.playersSubView === "allowlist") {
          await loadAllowlist();
        } else {
          cancelPlayerFilterTimer();
          await loadPlayerDirectory();
          if (state.selectedPlayer) {
            await loadPlayer(state.selectedPlayer.uid, { quiet: true });
          }
        }
      } else if (state.currentPage === "equip-grant") {
        await loadEquipOptions({ force: true });
        if (state.selectedPlayer) {
          await loadPlayer(state.selectedPlayer.uid, { quiet: true });
        }
      } else if (state.currentPage === "operations") {
        await loadOperations();
      } else if (state.currentPage === "events") {
        if (state.logsTab === "categories") {
          await loadLogCategories({ autoLoadTail: true });
        } else if (state.logsTab === "users") {
          await loadUserLogs({ autoLoadTail: true });
        } else if (state.logsTab === "audit") {
          await loadAuditHistory();
        } else {
          connectEventStream();
        }
      } else if (state.currentPage === "mail") {
        await loadMailCampaigns();
      }
    } finally {
      setButtonBusy(button, false);
    }
  }

  function bindOverviewEvents() {
    byId("refresh-overview-button").addEventListener("click", () => {
      void loadOverview();
    });
    byId("save-button").addEventListener("click", () => {
      void runOpsAction("save");
    });
    byId("backup-button").addEventListener("click", () => {
      void runOpsAction("backup");
    });
    const openEventsBtn = byId("overview-open-events-button");
    if (openEventsBtn) {
      openEventsBtn.addEventListener("click", () => {
        setLogsTab("categories", { load: false });
        navigateTo("events");
      });
    }
    const jumpOnline = () => {
      setPlayersSubView("online", { load: false });
      navigateTo("players");
    };
    const metricOnlineJump = byId("overview-metric-online-jump");
    if (metricOnlineJump) {
      metricOnlineJump.addEventListener("click", jumpOnline);
    }
    const openOnlineBtn = byId("overview-open-online-button");
    if (openOnlineBtn) {
      openOnlineBtn.addEventListener("click", jumpOnline);
    }
    const pollSelect = byId("overview-poll-interval");
    if (pollSelect) {
      try {
        const savedMs = Number(window.localStorage.getItem("agf_gm_overview_poll_ms"));
        if ([0, 5000, 15000, 30000].includes(savedMs)) {
          state.overviewPollIntervalMs = savedMs;
          pollSelect.value = String(savedMs);
        }
      } catch (_err) {
        // Ignore storage restrictions.
      }
      pollSelect.addEventListener("change", () => {
        const nextMs = Number(pollSelect.value);
        state.overviewPollIntervalMs = [0, 5000, 15000, 30000].includes(nextMs)
          ? nextMs
          : OVERVIEW_POLL_INTERVAL_MS;
        try {
          window.localStorage.setItem("agf_gm_overview_poll_ms", String(state.overviewPollIntervalMs));
        } catch (_err) {
          // Ignore storage restrictions.
        }
        startOverviewPolling();
        showToast(
          state.overviewPollIntervalMs === 0
            ? "总览自动刷新已暂停"
            : `总览自动刷新已设为每 ${state.overviewPollIntervalMs / 1000} 秒`,
          "info"
        );
      });
    }
    const sortLatencyBtn = byId("rt-cmd-sort-latency");
    const sortCountBtn = byId("rt-cmd-sort-count");
    if (sortLatencyBtn && sortCountBtn) {
      const setCmdSort = (mode) => {
        state.runtimeCmdSort = mode === "count" ? "count" : "latency";
        sortLatencyBtn.classList.toggle("is-active", state.runtimeCmdSort === "latency");
        sortLatencyBtn.setAttribute("aria-pressed", String(state.runtimeCmdSort === "latency"));
        sortCountBtn.classList.toggle("is-active", state.runtimeCmdSort === "count");
        sortCountBtn.setAttribute("aria-pressed", String(state.runtimeCmdSort === "count"));
        if (state.runtimeMetrics) {
          renderRuntimeMetrics(state.runtimeMetrics);
        }
      };
      sortLatencyBtn.addEventListener("click", () => setCmdSort("latency"));
      sortCountBtn.addEventListener("click", () => setCmdSort("count"));
    }
  }

  function formatDurationShort(totalSeconds) {
    const secs = Math.max(0, Math.floor(Number(totalSeconds) || 0));
    const days = Math.floor(secs / 86400);
    const hours = Math.floor((secs % 86400) / 3600);
    const minutes = Math.floor((secs % 3600) / 60);
    const rem = secs % 60;
    if (days > 0) {
      return `${days} 天 ${hours} 小时`;
    }
    if (hours > 0) {
      return `${hours} 小时 ${minutes} 分`;
    }
    if (minutes > 0) {
      return `${minutes} 分 ${rem} 秒`;
    }
    return `${rem} 秒`;
  }

  function pushMetricPoint(bucket, rawValue) {
    const value = Number(rawValue);
    if (!Number.isFinite(value)) {
      return;
    }
    bucket.push(value);
    if (bucket.length > 30) {
      bucket.shift();
    }
  }

  function renderSparkline(containerId, points) {
    const container = byId(containerId);
    if (!container) {
      return;
    }
    clearNode(container);
    if (!Array.isArray(points) || points.length === 0) {
      return;
    }
    const ns = "http://www.w3.org/2000/svg";
    const width = 120;
    const height = 24;
    const svg = document.createElementNS(ns, "svg");
    svg.setAttribute("viewBox", `0 0 ${width} ${height}`);
    svg.setAttribute("preserveAspectRatio", "none");
    svg.setAttribute("class", "sparkline-svg");

    if (points.length === 1) {
      const midY = (height / 2).toFixed(1);
      const endX = (width - 3).toFixed(1);

      const area = document.createElementNS(ns, "polygon");
      area.setAttribute(
        "points",
        `0,${height} 0,${midY} ${endX},${midY} ${endX},${height}`
      );
      area.setAttribute("class", "sparkline-area");

      const line = document.createElementNS(ns, "polyline");
      line.setAttribute("points", `0,${midY} ${endX},${midY}`);
      line.setAttribute("class", "sparkline-line");

      const dot = document.createElementNS(ns, "circle");
      dot.setAttribute("cx", endX);
      dot.setAttribute("cy", midY);
      dot.setAttribute("r", "2.6");
      dot.setAttribute("class", "sparkline-dot");

      svg.appendChild(area);
      svg.appendChild(line);
      svg.appendChild(dot);
      container.appendChild(svg);
      return;
    }

    const minVal = Math.min(...points);
    const maxVal = Math.max(...points);
    const span = maxVal - minVal;
    const coords = points.map((value, index) => {
      const x = (index / (points.length - 1)) * width;
      const ratio = span === 0 ? 0.5 : (value - minVal) / span;
      const y = height - 3 - ratio * (height - 6);
      return [x.toFixed(1), y.toFixed(1)];
    });

    const areaPoints = `0,${height} ${coords.map((c) => `${c[0]},${c[1]}`).join(" ")} ${width},${height}`;
    const area = document.createElementNS(ns, "polygon");
    area.setAttribute("points", areaPoints);
    area.setAttribute("class", "sparkline-area");

    const line = document.createElementNS(ns, "polyline");
    line.setAttribute("points", coords.map((c) => `${c[0]},${c[1]}`).join(" "));
    line.setAttribute("class", "sparkline-line");

    svg.appendChild(area);
    svg.appendChild(line);
    container.appendChild(svg);
  }

  function renderOverviewRecentEvents(events) {
    const list = byId("overview-recent-events-list");
    const empty = byId("overview-recent-events-empty");
    if (!list || !empty) {
      return;
    }
    clearNode(list);
    const rows = Array.isArray(events) ? events : [];
    empty.hidden = rows.length > 0;
    rows.forEach((event) => {
      const row = createNode("div", "recent-event-row");
      const levelText = hasDisplayValue(event && event.level)
        ? String(event.level)
        : "info";
      row.appendChild(createEventLevelBadge(levelText));
      const summary = [
        hasDisplayValue(event && event.action) ? String(event.action) : "",
        hasDisplayValue(event && event.uid) && Number(event.uid) > 0
          ? `UID ${event.uid}`
          : "",
        hasDisplayValue(event && event.message) ? String(event.message) : ""
      ]
        .filter(Boolean)
        .join(" · ");
      const msgNode = createNode("span", "recent-event-msg", summary || "—");
      msgNode.title = summary;
      row.appendChild(msgNode);
      row.appendChild(
        createNode(
          "span",
          "recent-event-meta mono",
          formatEventTime(event && event.time)
        )
      );
      list.appendChild(row);
    });
  }

  function startOverviewPolling() {
    stopOverviewPolling();
    if (document.hidden || !state.overviewPollIntervalMs || state.overviewPollIntervalMs <= 0) {
      return;
    }
    state.overviewTimer = window.setInterval(() => {
      if (
        state.authenticated &&
        state.currentPage === "overview" &&
        !document.hidden
      ) {
        void loadOverview({ quiet: true });
      }
    }, state.overviewPollIntervalMs);
  }

  function stopOverviewPolling() {
    if (state.overviewTimer !== null) {
      window.clearInterval(state.overviewTimer);
      state.overviewTimer = null;
    }
  }

  function formatRuntimeMs(value) {
    const num = Number(value);
    if (!Number.isFinite(num) || num < 0) {
      return "—";
    }
    return num >= 100 ? num.toFixed(0) : num.toFixed(2);
  }

  function formatRuntimeExtraValue(val) {
    if (val === null || val === undefined) {
      return "—";
    }
    if (typeof val === "object") {
      try {
        return JSON.stringify(val);
      } catch (_err) {
        return String(val);
      }
    }
    return String(val);
  }

  function renderRuntimeMetrics(metrics) {
    state.runtimeMetrics = metrics || null;
    const metaNode = byId("runtime-metrics-meta");
    const memSummary = byId("rt-mem-summary");
    const memDetail = byId("rt-mem-detail");
    const gcSummary = byId("rt-gc-summary");
    const gcDetail = byId("rt-gc-detail");
    const httpSummary = byId("rt-http-summary");
    const httpDetail = byId("rt-http-detail");
    const tcpSummary = byId("rt-tcp-summary");
    const tcpDetail = byId("rt-tcp-detail");
    const extraStrip = byId("rt-extra-strip");
    const tbody = byId("rt-top-cmds-body");
    const empty = byId("rt-top-cmds-empty");
    if (!metaNode || !tbody || !empty) {
      return;
    }
    if (!metrics || typeof metrics !== "object") {
      metaNode.textContent = "等待运行监控快照";
      return;
    }
    const mem = metrics.memory && typeof metrics.memory === "object" ? metrics.memory : {};
    const net = metrics.network && typeof metrics.network === "object" ? metrics.network : {};

    const goVer = metrics.goVersion || "go";
    const platform = [metrics.goos, metrics.goarch].filter(Boolean).join("/");
    const cpuPart = Number.isFinite(Number(metrics.numCPU)) ? `${metrics.numCPU} CPU` : "";
    metaNode.textContent = [goVer, platform, cpuPart].filter(Boolean).join(" · ") || "—";

    const limitLabel = Number(mem.goMemLimitBytes) > 0 ? formatBytes(mem.goMemLimitBytes) : "不限";
    memSummary.textContent = `${formatBytes(mem.heapAllocBytes)} / ${limitLabel}`;
    const heapSysText = Number(mem.heapSysBytes) > 0 ? `HeapSys ${formatBytes(mem.heapSysBytes)} · ` : "";
    memDetail.textContent = `${heapSysText}Sys ${formatBytes(mem.sysBytes)} · Inuse ${formatBytes(mem.heapInuseBytes)} · Idle ${formatBytes(mem.heapIdleBytes)}`;

    const lastPauseMs = Number(mem.lastGCPauseNs) > 0 ? (Number(mem.lastGCPauseNs) / 1e6).toFixed(2) : "0.00";
    const totalPauseMs = Number(mem.totalGCPauseNs) > 0 ? (Number(mem.totalGCPauseNs) / 1e6).toFixed(1) : "0.0";
    gcSummary.textContent = `${formatNumber(mem.numGC)} 次 · 最近 ${lastPauseMs} ms`;
    gcDetail.textContent = `累计停顿 ${totalPauseMs} ms · 协程 ${formatNumber(metrics.numGoroutine)}`;

    httpSummary.textContent = `${formatNumber(net.httpTotal)} 次 · 慢 ${formatNumber(net.httpSlow)}`;
    httpDetail.textContent = `错误 ${formatNumber(net.httpErrors)} · 限流 ${formatNumber(net.httpRateLimited)} · 阈值 ${formatNumber(net.slowHttpThresholdMs)}ms`;

    tcpSummary.textContent = `${formatNumber(net.tcpTotal)} 次 · 连接 ${formatNumber(net.tcpActiveConns)}`;
    tcpDetail.textContent = `错误 ${formatNumber(net.tcpErrors)} · 慢 ${formatNumber(net.tcpSlow)} · 拒连 ${formatNumber(net.tcpRejectedConns)} · 空闲断开 ${formatNumber(net.tcpIdleTimeouts)} · 阈值 ${formatNumber(net.slowTcpThresholdMs)}ms`;

    if (metrics.endpoints && typeof metrics.endpoints === "object") {
      const tcpAddr = metrics.endpoints.tcpAddr || ":40007";
      const httpAddr = metrics.endpoints.httpAddr || ":40080";
      const gmAddr = metrics.endpoints.gmAddr || "127.0.0.1:40090";
      const epText = byId("overview-endpoints-text");
      if (epText) {
        epText.textContent = `${httpAddr} / ${tcpAddr}`;
      }
      const sideGame = byId("sidebar-endpoints-game");
      if (sideGame) {
        sideGame.textContent = `TCP ${tcpAddr} · HTTP ${httpAddr}`;
      }
      const sideGM = byId("sidebar-endpoints-gm");
      if (sideGM) {
        sideGM.textContent = `GM ${gmAddr}`;
      }
    }

    if (metrics.battleBreakdown && typeof metrics.battleBreakdown === "object") {
      const bd = metrics.battleBreakdown;
      const pveNode = byId("metric-battle-pve");
      const rtaNode = byId("metric-battle-rta");
      const mohNode = byId("metric-battle-moh");
      if (pveNode) {
        pveNode.textContent = formatNumber(bd.pve || 0);
      }
      if (rtaNode) {
        rtaNode.textContent = formatNumber(bd.rta || 0);
      }
      if (mohNode) {
        mohNode.textContent = formatNumber(bd.moh || 0);
      }
      const bdNode = byId("metric-battles-breakdown");
      if (bdNode) {
        const parts = [
          `PVE ${formatNumber(bd.pve || 0)}`,
          `RTA ${formatNumber(bd.rta || 0)}`,
          `代理 ${formatNumber(bd.moh || 0)}`
        ];
        if (Number(bd.other) > 0) {
          parts.push(`其它 ${formatNumber(bd.other)}`);
        }
        bdNode.textContent = parts.join(" · ");
      }
    }

    if (metrics.storageDisk && typeof metrics.storageDisk === "object") {
      const disk = metrics.storageDisk;
      const globalNode = byId("storage-global-db");
      const globalName = byId("storage-global-db-name");
      const shardsNode = byId("storage-shards-summary");
      const shardsBytes = byId("storage-shards-bytes");
      const totalNode = byId("storage-disk-total");
      const backupsNode = byId("storage-backups-summary");
      if (globalNode) {
        globalNode.textContent = formatBytes(disk.globalDbBytes || 0);
      }
      if (globalName) {
        globalName.textContent = disk.globalDbName || "agf_save.db";
      }
      if (shardsNode) {
        shardsNode.textContent = `${formatNumber(disk.shardCount || 0)} 份`;
      }
      if (shardsBytes) {
        shardsBytes.textContent = formatBytes(disk.shardTotalBytes || 0);
      }
      if (totalNode) {
        totalNode.textContent = formatBytes(disk.totalSaveBytes || 0);
      }
      if (backupsNode) {
        backupsNode.textContent = `${formatNumber(disk.backupCount || 0)} 份 · ${formatBytes(disk.backupTotalBytes || 0)}`;
      }
    }

    clearNode(extraStrip);
    const extraEntries =
      metrics.extra && typeof metrics.extra === "object" ? Object.entries(metrics.extra) : [];
    if (extraEntries.length > 0) {
      extraEntries.forEach(([key, val]) => {
        const pill = createNode("span", "meta-pill runtime-extra-pill");
        pill.append(
          createNode("span", "runtime-extra-key", key),
          createNode("strong", "mono", formatRuntimeExtraValue(val))
        );
        extraStrip.appendChild(pill);
      });
      extraStrip.hidden = false;
    } else {
      extraStrip.hidden = true;
    }

    const byLatency = Array.isArray(net.topByLatency) ? net.topByLatency : [];
    const byCount = Array.isArray(net.topByCount) ? net.topByCount : [];
    const rows =
      state.runtimeCmdSort === "count"
        ? byCount.length > 0
          ? byCount
          : byLatency
        : byLatency.length > 0
          ? byLatency
          : byCount;
    clearNode(tbody);
    if (rows.length === 0) {
      empty.hidden = false;
      return;
    }
    empty.hidden = true;
    rows.forEach((item) => {
      const tr = document.createElement("tr");
      const transport = String(item.transport || "").toUpperCase() || "—";
      const tdTransport = document.createElement("td");
      tdTransport.appendChild(
        createNode(
          "span",
          `runtime-transport-badge ${transport === "TCP" ? "is-tcp" : "is-http"}`,
          transport
        )
      );
      tr.append(
        tdTransport,
        createNode("td", "mono", item.cmdId !== undefined ? String(item.cmdId) : "—"),
        createNode("td", "mono", formatNumber(item.count)),
        createNode("td", "mono", formatNumber(item.errors)),
        createNode("td", "mono", formatNumber(item.slowCount)),
        createNode("td", "mono", formatRuntimeMs(item.avgMs)),
        createNode("td", "mono", formatRuntimeMs(item.p95Ms)),
        createNode("td", "mono", formatRuntimeMs(item.maxMs))
      );
      tbody.appendChild(tr);
    });
  }

  function renderOverviewOnlinePreview(onlineResp) {
    const tbody = byId("overview-online-body");
    const empty = byId("overview-online-empty");
    const badge = byId("overview-online-badge");
    const battleBadge = byId("overview-online-battle-badge");
    if (!tbody || !empty) {
      return;
    }
    const list = onlineResp && Array.isArray(onlineResp.players) ? onlineResp.players : [];
    const totalOnline = Number(onlineResp && onlineResp.totalOnline) || list.length;
    const inBattle = Number(onlineResp && onlineResp.inBattleCount) || 0;
    if (badge) {
      badge.textContent = `${formatNumber(totalOnline)} 在线`;
    }
    if (battleBadge) {
      battleBadge.textContent = `${formatNumber(inBattle)} 战斗中`;
    }
    const tabCount = byId("players-online-tab-count");
    if (tabCount) {
      tabCount.textContent = formatNumber(totalOnline);
    }
    clearNode(tbody);
    if (list.length === 0) {
      empty.hidden = false;
      return;
    }
    empty.hidden = true;
    list.slice(0, 8).forEach((p) => {
      const tr = document.createElement("tr");
      const nick = hasDisplayValue(p.nickname) ? String(p.nickname) : "未命名指挥官";
      const statusCell = document.createElement("td");
      statusCell.appendChild(
        createNode(
          "span",
          `status-pill ${p.inBattle ? "status-warning" : "status-positive"} status-with-dot`,
          p.statusLabel || (p.inBattle ? "战斗中" : "大厅")
        )
      );
      const actionsCell = document.createElement("td");
      const actionsWrap = createNode("div", "online-row-actions");
      const inspectBtn = createNode("button", "button button-quiet button-xs", "查看");
      inspectBtn.type = "button";
      inspectBtn.addEventListener("click", () => {
        jumpToInspectPlayer(p.uid);
      });
      const mailBtn = createNode("button", "button button-quiet button-xs", "发信");
      mailBtn.type = "button";
      mailBtn.addEventListener("click", () => {
        jumpToMailPlayer(p.uid);
      });
      actionsWrap.append(inspectBtn, mailBtn);
      actionsCell.appendChild(actionsWrap);

      tr.append(
        createNode("td", "mono", String(p.uid)),
        createNode("td", "", nick),
        createNode("td", "mono", `Lv.${displayValue(p.level)}`),
        createNode("td", "mono", p.remoteAddr || "—"),
        createNode("td", "mono", formatDurationShort(p.onlineSeconds)),
        statusCell,
        actionsCell
      );
      tbody.appendChild(tr);
    });
  }

  async function loadOverview(options = {}) {
    if (state.overviewLoading || !state.authenticated) {
      return;
    }
    state.overviewLoading = true;
    const refreshButton = byId("refresh-overview-button");
    refreshButton.disabled = true;
    refreshButton.setAttribute("aria-busy", "true");
    try {
      const [overview, runtimeMetrics, onlineResp] = await Promise.all([
        requestJSON("/api/overview"),
        requestJSON("/api/runtime/metrics").catch(() => null),
        requestJSON("/api/online-players").catch(() => null)
      ]);
      const data = overview && typeof overview === "object" ? overview : {};
      updateServerVersionBadge(data);
      byId("metric-player-count").textContent = formatNumber(data.playerCount);
      byId("metric-online-count").textContent = formatNumber(data.onlineCount);
      byId("metric-active-battles").textContent = formatNumber(data.activeBattles);
      byId("metric-heap-bytes").textContent = formatBytes(data.heapBytes);
      byId("metric-goroutines").textContent = formatNumber(data.goroutines);
      byId("metric-last-save").textContent = formatDateTime(data.lastSaveAt);
      byId("metric-last-backup").textContent = formatDateTime(data.lastBackupAt);
      const uptimeNode = byId("metric-uptime");
      if (uptimeNode) {
        uptimeNode.textContent = hasDisplayValue(data.uptimeSeconds)
          ? formatDurationShort(data.uptimeSeconds)
          : "—";
      }
      const serverTimeNode = byId("overview-server-time");
      if (serverTimeNode) {
        serverTimeNode.textContent = hasDisplayValue(data.serverTime)
          ? formatOperationDateTime(data.serverTime)
          : "—";
      }
      pushMetricPoint(state.overviewHistory.online, data.onlineCount);
      pushMetricPoint(state.overviewHistory.heapBytes, data.heapBytes);
      pushMetricPoint(state.overviewHistory.goroutines, data.goroutines);
      renderSparkline("spark-online", state.overviewHistory.online);
      renderSparkline("spark-heap", state.overviewHistory.heapBytes);
      renderSparkline("spark-goroutines", state.overviewHistory.goroutines);
      updateTelemetryRing(data);
      renderTelemetryRingSectors(state.currentPage);
      renderOverviewRecentEvents(data.recentEvents);
      if (runtimeMetrics) {
        renderRuntimeMetrics(runtimeMetrics);
      }
      if (onlineResp) {
        renderOverviewOnlinePreview(onlineResp);
      }
      setStatus("overview-health-pill", "服务正常", "positive");
      state.overviewLastSuccessAt = new Date();
      const updated = byId("overview-updated");
      updated.classList.remove("freshness-stale");
      updated.textContent = shortClock(state.overviewLastSuccessAt);
    } catch (error) {
      setStatus("overview-health-pill", "连接异常", "danger");
      const updated = byId("overview-updated");
      updated.classList.add("freshness-stale");
      updated.textContent = state.overviewLastSuccessAt
        ? `失败 · ${shortClock(state.overviewLastSuccessAt)}`
        : "读取失败";
      if (!options.quiet) {
        showToast(apiErrorMessage(error), "error");
      }
    } finally {
      state.overviewLoading = false;
      refreshButton.disabled = false;
      refreshButton.removeAttribute("aria-busy");
    }
  }

  async function runOpsAction(action) {
    const saveButton = byId("save-button");
    const backupButton = byId("backup-button");
    if (saveButton.disabled || backupButton.disabled) {
      return;
    }

    const isBackup = action === "backup";
    setCompositeButtonBusy(saveButton, true);
    setCompositeButtonBusy(backupButton, true);
    setFeedback(
      "ops-feedback",
      isBackup ? "正在请求在线备份…" : "正在请求立即刷盘…",
      "info"
    );

    try {
      const response = await requestJSON(
        isBackup ? "/api/ops/backup" : "/api/ops/save",
        {
          method: "POST",
          body: {}
        }
      );
      if (isBackup) {
        const name = response && hasDisplayValue(response.name) ? response.name : "未命名备份";
        const createdAt =
          response && hasDisplayValue(response.createdAt)
            ? formatDateTime(response.createdAt)
            : "未提供时间";
        setFeedback(
          "ops-feedback",
          `在线备份完成：${name}，创建时间 ${createdAt}。`,
          "success"
        );
        showToast("在线备份请求成功。", "success");
      } else {
        setFeedback("ops-feedback", "立即刷盘请求已成功返回。", "success");
        showToast("立即刷盘请求成功。", "success");
      }
      await loadOverview({ quiet: true });
    } catch (error) {
      setFeedback("ops-feedback", apiErrorMessage(error), "error");
      showToast(apiErrorMessage(error), "error");
    } finally {
      setCompositeButtonBusy(saveButton, false);
      setCompositeButtonBusy(backupButton, false);
    }
  }

  function bindPlayerEvents() {
    const input = byId("player-query");
    input.addEventListener("input", () => {
      cancelPlayerFilterTimer();
      state.playerFilterTimer = window.setTimeout(() => {
        state.playerFilterTimer = null;
        if (state.currentPage !== "players") {
          return;
        }
        const query = input.value.trim();
        const directory = state.playerDirectory;
        if (
          directory.loaded &&
          directory.query === query &&
          directory.offset === 0
        ) {
          return;
        }
        void loadPlayerDirectory({ query, offset: 0 });
      }, PLAYER_FILTER_DELAY_MS);
    });
    byId("player-search-form").addEventListener("submit", (event) => {
      event.preventDefault();
      void searchPlayers();
    });
    byId("player-clear-filter-button").addEventListener("click", () => {
      cancelPlayerFilterTimer();
      input.value = "";
      void loadPlayerDirectory({ query: "", offset: 0 });
      input.focus();
    });
    byId("player-prev-button").addEventListener("click", () => {
      cancelPlayerFilterTimer();
      const directory = state.playerDirectory;
      if (directory.loading || directory.offset <= 0) {
        return;
      }
      void loadPlayerDirectory({
        offset: Math.max(0, directory.offset - PLAYER_PAGE_SIZE)
      });
    });
    byId("player-next-button").addEventListener("click", () => {
      cancelPlayerFilterTimer();
      const directory = state.playerDirectory;
      const nextOffset = directory.offset + PLAYER_PAGE_SIZE;
      if (directory.loading || nextOffset >= directory.total) {
        return;
      }
      void loadPlayerDirectory({ offset: nextOffset });
    });

    document.querySelectorAll("[data-player-tab]").forEach((button) => {
      button.addEventListener("click", () => {
        setPlayerDetailTab(button.dataset.playerTab);
      });
    });

    document.querySelectorAll("[data-sort-table][data-sort-key]").forEach((button) => {
      button.addEventListener("click", () => {
        const table = button.dataset.sortTable;
        const key = button.dataset.sortKey;
        const current = state.playerSort[table];
        if (!current) {
          return;
        }
        if (current.key === key) {
          current.dir = current.dir === "asc" ? "desc" : "asc";
        } else {
          current.key = key;
          current.dir = key === "id" || key === "guid" || key === "tableId" || key === "poolId" ? "asc" : "desc";
        }
        updatePlayerSortIndicators();
        renderPlayerDetailTables();
      });
    });
    updatePlayerSortIndicators();

    const detailFilter = byId("player-detail-filter");
    if (detailFilter) {
      detailFilter.addEventListener("input", (event) => {
        state.playerDetailFilter = event.currentTarget.value;
        renderPlayerDetailTables();
      });
    }

    const copyUidBtn = byId("player-copy-uid-button");
    if (copyUidBtn) {
      copyUidBtn.addEventListener("click", async () => {
        const uid = selectedPlayerUid();
        if (uid === null) {
          return;
        }
        const text = String(uid);
        const ok = await copyTextWithFallback(text);
        showToast(ok ? `已复制 UID ${text}` : `当前玩家 UID：${text}`, ok ? "success" : "info");
      });
    }

    const copyAccountBtn = byId("player-copy-account-button");
    if (copyAccountBtn) {
      copyAccountBtn.addEventListener("click", async () => {
        const player = state.selectedPlayer;
        const account = player && hasDisplayValue(player.account) ? String(player.account) : "";
        if (!account) {
          showToast("当前玩家暂无登录账号", "info");
          return;
        }
        const ok = await copyTextWithFallback(account);
        showToast(
          ok ? `已复制登录账号 ${account}` : `当前玩家登录账号：${account}`,
          ok ? "success" : "info"
        );
      });
    }

    const jumpRewardBtn = byId("player-jump-reward-button");
    if (jumpRewardBtn) {
      jumpRewardBtn.addEventListener("click", () => {
        const panel = byId("reward-panel");
        if (panel) {
          panel.scrollIntoView({ behavior: isMobileMode() ? "auto" : "smooth", block: "start" });
        }
        if (isMobileMode()) {
          focusQuietly(byId("reward-heading"));
          return;
        }
        window.setTimeout(() => {
          const search = byId("reward-item-search");
          if (search) {
            search.focus({ preventScroll: true });
          }
        }, 180);
      });
    }

    const jumpEquipBtn = byId("player-jump-equip-button");
    if (jumpEquipBtn) {
      jumpEquipBtn.addEventListener("click", () => {
        navigateTo("equip-grant");
      });
    }

    const jumpMailBtn = byId("player-jump-mail-button");
    if (jumpMailBtn) {
      jumpMailBtn.addEventListener("click", () => {
        const uid = selectedPlayerUid();
        if (uid === null) {
          return;
        }
        byId("mail-target-single").checked = true;
        byId("mail-uid").value = String(uid);
        navigateTo("mail");
        updateMailTargetUi();
        window.setTimeout(() => {
          const title = byId("mail-title");
          if (title) {
            title.focus();
          }
        }, 60);
        showToast(`已切换至邮件页并填入 UID ${uid}`, "info");
      });
    }

    const jumpLogsBtn = byId("player-jump-logs-button");
    if (jumpLogsBtn) {
      jumpLogsBtn.addEventListener("click", () => {
        const uid = selectedPlayerUid();
        if (uid === null) {
          return;
        }
        openUserLogViewer(uid);
      });
    }

    const openTransferBtn = byId("player-open-transfer-button");
    if (openTransferBtn) {
      openTransferBtn.addEventListener("click", () => {
        openSaveTransferDialog(state.selectedPlayer);
      });
    }

    const onlineOnlyBtn = byId("player-online-only-toggle");
    if (onlineOnlyBtn) {
      onlineOnlyBtn.addEventListener("click", () => {
        state.playerOnlineOnly = !state.playerOnlineOnly;
        onlineOnlyBtn.setAttribute("aria-pressed", String(state.playerOnlineOnly));
        void loadPlayerDirectory({ offset: 0 });
      });
    }

    const copyJsonBtn = byId("player-copy-json-button");
    if (copyJsonBtn) {
      copyJsonBtn.addEventListener("click", async () => {
        const player = state.selectedPlayer;
        if (!player) {
          return;
        }
        const meta = state.selectedPlayerMeta || {};
        const detail = state.playerDetailData || {};
        const summary = {
          uid: player.uid,
          nickname: player.nickname,
          account: player.account,
          level: player.level,
          power: player.power,
          gold: player.gold,
          diamond: player.diamond,
          vDiamond: player.vDiamond,
          guildId: meta.guildId || 0,
          guildName: meta.guildName || "",
          online: Boolean(meta.online),
          statusLabel: meta.statusLabel || "离线",
          armorGirlCount: Array.isArray(detail.armorGirls) ? detail.armorGirls.length : 0,
          itemCount: Array.isArray(detail.items) ? detail.items.length : 0,
          mailCount: meta.mailCount || 0
        };
        const ok = await copyTextWithFallback(JSON.stringify(summary, null, 2));
        showToast(ok ? `已复制 UID ${player.uid} 摘要 JSON` : "复制受限，请重试", ok ? "success" : "info");
      });
    }

    const playerKickBtn = byId("player-kick-button");
    if (playerKickBtn) {
      playerKickBtn.addEventListener("click", () => {
        const player = state.selectedPlayer;
        const meta = state.selectedPlayerMeta;
        if (!player || !meta || !meta.online) {
          showToast("当前玩家未在线", "info");
          return;
        }
        openKickPlayerDialog({
          uid: player.uid,
          nickname: player.nickname,
          remoteAddr: meta.onlineSession ? meta.onlineSession.remoteAddr : "",
          statusLabel: meta.statusLabel || "在线"
        });
      });
    }

    document.querySelectorAll("[data-quick-grant-id][data-quick-grant-count]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const itemId = Number(btn.dataset.quickGrantId);
        const count = Number(btn.dataset.quickGrantCount);
        const label = btn.dataset.quickGrantLabel || `ID ${itemId}`;
        void executeQuickResourceGrant(itemId, count, label, btn);
      });
    });

    const quickAmountInput = byId("player-quick-grant-amount");
    const quickSelect = byId("player-quick-grant-select");
    const quickStepForId = (id) => {
      if (id === 1001) return 10000;
      if (id === 1002 || id === 1003) return 100;
      if (id === 1009) return 50;
      return 10;
    };
    const adjustQuickAmount = (deltaDir) => {
      if (!quickAmountInput) return;
      const itemId = Number(quickSelect ? quickSelect.value : 1001);
      const step = quickStepForId(itemId);
      const current = Math.max(1, Math.floor(Number(quickAmountInput.value) || 0));
      const next = Math.max(1, Math.min(1000000, current + deltaDir * step));
      quickAmountInput.value = String(next);
    };
    const decBtn = byId("player-quick-grant-dec");
    if (decBtn) {
      decBtn.addEventListener("click", () => adjustQuickAmount(-1));
    }
    const incBtn = byId("player-quick-grant-inc");
    if (incBtn) {
      incBtn.addEventListener("click", () => adjustQuickAmount(1));
    }
    const quickSubmitBtn = byId("player-quick-grant-submit");
    if (quickSubmitBtn) {
      quickSubmitBtn.addEventListener("click", () => {
        const itemId = Number(quickSelect ? quickSelect.value : 0);
        const count = Math.floor(Number(quickAmountInput ? quickAmountInput.value : 0));
        const label =
          quickSelect && quickSelect.selectedOptions && quickSelect.selectedOptions[0]
            ? quickSelect.selectedOptions[0].textContent
            : `ID ${itemId}`;
        void executeQuickResourceGrant(itemId, count, label, quickSubmitBtn);
      });
    }
    bindPlayerReclaimEvents();
  }

  async function executeQuickResourceGrant(itemId, count, label, triggerBtn) {
    const uid = selectedPlayerUid();
    if (uid === null) {
      showToast("请先选择一位玩家", "error");
      return;
    }
    if (!Number.isSafeInteger(itemId) || itemId <= 0 || !Number.isSafeInteger(count) || count <= 0 || count > 1000000) {
      showToast("补给数量必须是 1 至 1,000,000 的整数", "error");
      return;
    }
    if (triggerBtn) {
      triggerBtn.disabled = true;
    }
    try {
      const requestId = `qg-${generateRequestId()}`;
      const res = await requestJSON("/api/rewards/grant", {
        method: "POST",
        body: {
          uid,
          items: [{ id: itemId, count }],
          reason: `GM 玩家详情快捷补给（${label} × ${count}）`,
          requestId
        }
      });
      const deliveryText = describeRewardDelivery(res && res.delivery);
      showToast(`已向 UID ${uid} 发放 ${label} × ${formatNumber(count)}（${deliveryText}）`, "success");
      await loadPlayer(uid, { quiet: true });
    } catch (error) {
      showToast(`快捷补给失败：${apiErrorMessage(error)}`, "error");
    } finally {
      if (triggerBtn) {
        triggerBtn.disabled = false;
      }
    }
  }

  function setPlayerDetailTab(tab) {
    const allowed = ["all", "items", "equips", "girls", "gacha", "chapters"];
    const next = allowed.includes(tab) ? tab : "all";
    state.playerDetailTab = next;
    document.querySelectorAll("[data-player-tab]").forEach((button) => {
      const active = button.dataset.playerTab === next;
      button.classList.toggle("is-active", active);
      button.setAttribute("aria-selected", String(active));
    });
    const sections = byId("player-detail-sections");
    if (sections) {
      sections.classList.toggle("is-single-tab", next !== "all");
    }
    document.querySelectorAll("[data-player-section]").forEach((section) => {
      section.hidden = next !== "all" && section.dataset.playerSection !== next;
    });
  }

  function cancelPlayerFilterTimer() {
    if (state.playerFilterTimer === null) {
      return;
    }
    window.clearTimeout(state.playerFilterTimer);
    state.playerFilterTimer = null;
  }

  function searchPlayers() {
    cancelPlayerFilterTimer();
    const input = byId("player-query");
    return loadPlayerDirectory({ query: input.value.trim(), offset: 0 });
  }

  async function loadPlayerDirectory(options = {}) {
    const directory = state.playerDirectory;
    const query =
      options.query === undefined ? directory.query : String(options.query).trim();
    const requestedOffset =
      options.offset === undefined ? directory.offset : Number(options.offset);
    const offset = Number.isSafeInteger(requestedOffset)
      ? Math.max(0, requestedOffset)
      : 0;
    const sequence = ++state.playerSearchSequence;
    const button = byId("player-search-button");
    const results = byId("player-results");
    directory.loading = true;
    results.setAttribute("aria-busy", "true");
    setButtonBusy(button, true, "载入中…");
    if (!directory.loaded) {
      updatePlayerDirectoryEmptyState("loading");
    }
    setFeedback(
      "player-search-feedback",
      query ? `正在搜索“${query}”…` : "正在载入玩家目录…",
      "info"
    );
    updatePlayerDirectoryControls();

    const params = new URLSearchParams({
      q: query,
      offset: String(offset),
      limit: String(PLAYER_PAGE_SIZE)
    });
    if (state.playerOnlineOnly) {
      params.set("onlineOnly", "1");
    }

    try {
      const response = await requestJSON(`/api/players?${params.toString()}`);
      if (sequence !== state.playerSearchSequence) {
        return false;
      }
      if (!response || typeof response !== "object" || !Array.isArray(response.players)) {
        throw new Error("玩家目录响应缺少 players 数组。");
      }

      const responseOffset = Number(response.offset);
      const appliedOffset = Number.isSafeInteger(responseOffset)
        ? Math.max(0, responseOffset)
        : offset;
      const responseTotal = Number(response.total);
      const total = Number.isSafeInteger(responseTotal) && responseTotal >= 0
        ? responseTotal
        : response.players.length;
      const onlineCount = Number(response.onlineCount);

      directory.query = query;
      directory.offset = appliedOffset;
      directory.limit = PLAYER_PAGE_SIZE;
      directory.total = total;
      directory.onlineCount = Number.isSafeInteger(onlineCount) && onlineCount >= 0 ? onlineCount : 0;
      directory.players = response.players;
      directory.loaded = true;
      const totalBadge = byId("player-directory-total");
      if (totalBadge) {
        totalBadge.textContent = formatNumber(total);
      }
      const onlineOnlyCount = byId("player-online-only-count");
      if (onlineOnlyCount) {
        onlineOnlyCount.textContent = formatNumber(directory.onlineCount);
      }
      const tabCount = byId("players-online-tab-count");
      if (tabCount && Number.isSafeInteger(onlineCount) && onlineCount >= 0) {
        tabCount.textContent = formatNumber(onlineCount);
      }
      renderPlayerResults(response.players, { query, total });
      if (!query && !state.playerOnlineOnly) {
        document.documentElement.dataset.singlePlayer = total === 1 ? "1" : "0";
      }
      if (!state.saveTransfer.pickingPlayer && state.selectedPlayerUid === null && response.players.length > 0 && !query) {
        let autoUid = null;
        if (response.players.length === 1) {
          autoUid = Number(response.players[0].uid);
        } else {
          try {
            const savedUid = Number(window.localStorage.getItem("agf_gm_last_uid"));
            if (isValidUid(savedUid) && response.players.some((p) => Number(p.uid) === savedUid)) {
              autoUid = savedUid;
            }
          } catch (_error) {
            autoUid = null;
          }
          if (!isValidUid(autoUid) && isPlayerMode()) {
            autoUid = Number(response.players[0].uid);
          }
        }
        if (isValidUid(autoUid)) {
          void loadPlayer(autoUid, { quiet: true });
        }
      }
      if (query) {
        setFeedback(
          "player-search-feedback",
          total ? `匹配 ${formatNumber(total)} 名玩家。` : "没有匹配玩家。",
          total ? "success" : "info"
        );
      } else if (!total) {
        setFeedback("player-search-feedback", "暂无玩家。", "info");
      } else {
        setFeedback("player-search-feedback", "");
      }
      return true;
    } catch (error) {
      if (sequence !== state.playerSearchSequence) {
        return false;
      }
      if (!directory.loaded) {
        updatePlayerDirectoryEmptyState("error");
      }
      setFeedback("player-search-feedback", apiErrorMessage(error), "error");
      showToast(apiErrorMessage(error), "error");
      return false;
    } finally {
      if (sequence === state.playerSearchSequence) {
        directory.loading = false;
        results.setAttribute("aria-busy", "false");
        setButtonBusy(button, false);
        updatePlayerDirectoryControls();
      }
    }
  }

  function updatePlayerDirectoryControls() {
    const directory = state.playerDirectory;
    const total = Math.max(0, Number(directory.total) || 0);
    const offset = Math.max(0, Number(directory.offset) || 0);
    const pageCount = Math.max(1, Math.ceil(total / PLAYER_PAGE_SIZE));
    const page = Math.min(pageCount, Math.floor(offset / PLAYER_PAGE_SIZE) + 1);
    const start = total ? Math.min(total, offset + 1) : 0;
    const end = total
      ? Math.min(total, offset + Math.max(0, directory.players.length))
      : 0;

    byId("player-page-status").textContent = directory.loaded
      ? total
        ? `第 ${formatNumber(start)}–${formatNumber(end)} 名 · 共 ${formatNumber(total)} 名 · 第 ${page} / ${pageCount} 页`
        : "共 0 名玩家"
      : directory.loading
        ? "正在载入玩家目录…"
        : "玩家目录尚未载入";
    byId("player-prev-button").disabled = directory.loading || offset <= 0;
    byId("player-next-button").disabled =
      directory.loading || offset + PLAYER_PAGE_SIZE >= total;
  }

  function updatePlayerDirectoryEmptyState(kind, query = "") {
    const empty = byId("player-results-empty");
    empty.hidden = false;
    if (kind === "loading") {
      empty.textContent = "正在载入玩家目录…";
      return;
    }
    if (kind === "error") {
      empty.textContent = "玩家目录载入失败，请稍后重试。";
      return;
    }
    empty.textContent = query ? "没有匹配玩家。" : "暂无玩家。";
  }

  function selectedPlayerUid() {
    const candidate =
      state.selectedPlayer && state.selectedPlayer.uid !== undefined
        ? state.selectedPlayer.uid
        : state.selectedPlayerUid;
    const uid = Number(candidate);
    return isValidUid(uid) ? uid : null;
  }

  function renderPlayerResults(players, options = {}) {
    const container = byId("player-results");
    clearNode(container);
    const empty = byId("player-results-empty");
    const currentSelectedUid = selectedPlayerUid();

    if (!players.length) {
      updatePlayerDirectoryEmptyState("empty", options.query || "");
      return;
    }

    players.forEach((player) => {
      const uid = Number(player && player.uid);
      if (!Number.isSafeInteger(uid) || uid <= 0) {
        return;
      }
      const button = createNode("button", "player-result");
      button.type = "button";
      button.dataset.uid = String(uid);
      button.setAttribute(
        "aria-pressed",
        currentSelectedUid === uid ? "true" : "false"
      );

      const main = createNode("span", "player-result-main");
      const nickname = hasDisplayValue(player.nickname)
        ? String(player.nickname)
        : "未命名玩家";
      const account = hasDisplayValue(player.account) ? String(player.account) : "—";
      const headRow = createNode("span", "player-result-head-row");
      headRow.appendChild(createNode("strong", "", nickname));
      if (player.online) {
        const badge = createNode(
          "span",
          `player-result-online-badge${player.inBattle ? " is-battle" : ""}`,
          player.inBattle ? "战斗中" : "在线"
        );
        badge.title = player.statusLabel || "在线";
        headRow.appendChild(badge);
      }
      main.appendChild(headRow);
      main.appendChild(createNode("span", "", `UID ${uid}`));
      const accountLine = createNode("span", "player-result-account", `账号: ${account}`);
      accountLine.title = `账号: ${account}`;
      main.appendChild(accountLine);
      const level = createNode(
        "span",
        "player-result-level",
        `Lv.${displayValue(player.level)}`
      );
      button.appendChild(main);
      button.appendChild(level);
      button.addEventListener("click", () => {
        if (state.saveTransfer.pickingPlayer) {
          openSaveTransferDialog(player);
          return;
        }
        void loadPlayer(uid);
      });
      container.appendChild(button);
    });

    if (!container.childElementCount) {
      empty.textContent = "玩家记录缺少有效 UID。";
      empty.hidden = false;
      return;
    }
    empty.hidden = true;
    updateSelectedPlayerRows();
  }

  async function loadPlayer(uidValue, options = {}) {
    const uid = Number(uidValue);
    if (!isValidUid(uid)) {
      setFeedback("player-search-feedback", "玩家 UID 必须是有效正整数。", "error");
      return;
    }
    if (state.playerLoadingUid !== null) {
      return;
    }

    state.playerLoadingUid = uid;
    const detail = byId("player-detail");
    detail.setAttribute("aria-busy", "true");
    if (!options.quiet) {
      setFeedback("player-search-feedback", `正在读取 UID ${uid} 的玩家资料…`, "info");
    }
    try {
      const response = await requestJSON(`/api/players/${encodeURIComponent(String(uid))}`);
      if (!response || !response.player || typeof response.player !== "object") {
        throw new Error("玩家详情响应缺少 player 数据。");
      }
      state.selectedPlayer = response.player;
      const responseUid = Number(response.player.uid);
      state.selectedPlayerUid = isValidUid(responseUid) ? responseUid : uid;
      try {
        window.localStorage.setItem("agf_gm_last_uid", String(state.selectedPlayerUid));
      } catch (_error) {
        // Ignore storage restrictions.
      }
      renderPlayerDetail(response);
      detail.hidden = false;
      setHidden("player-detail-empty", true);
      updateSelectedPlayerRows();
      updateRewardTarget();
      updateEquipGrantTarget();
      updateMailFillSelectedButton();
      updateGlobalTargetBar();
      if (!options.quiet && !byId("player-query").value.trim()) {
        setFeedback("player-search-feedback", "");
      }
    } catch (error) {
      if (!options.quiet) {
        setFeedback("player-search-feedback", apiErrorMessage(error), "error");
        showToast(apiErrorMessage(error), "error");
      }
    } finally {
      state.playerLoadingUid = null;
      detail.removeAttribute("aria-busy");
    }
  }

  function updateSelectedPlayerRows() {
    const currentSelectedUid = selectedPlayerUid();
    const selectedUid =
      currentSelectedUid === null ? "" : String(currentSelectedUid);
    document.querySelectorAll(".player-result").forEach((button) => {
      const selected = button.dataset.uid === selectedUid;
      button.classList.toggle("is-selected", selected);
      button.setAttribute("aria-pressed", String(selected));
    });
  }

  function renderPlayerCurrencyIcons() {
    document.querySelectorAll("[data-currency-icon]").forEach((slot) => {
      const id = normalizeItemId(slot.dataset.currencyIcon);
      if (id === null) {
        return;
      }
      const quality = normalizeItemQuality(slot.dataset.currencyQuality || 3);
      clearNode(slot);
      slot.appendChild(
        renderItemIcon({
          id,
          quality,
          category: "currency",
          size: "sm"
        })
      );
    });
  }

  function renderPlayerDetail(response) {
    const player = response.player;
    const nickname = hasDisplayValue(player.nickname) ? player.nickname : "未命名玩家";
    const items = Array.isArray(response.items) ? response.items : [];
    const equips = Array.isArray(response.equips) ? response.equips : [];
    const armorGirls = Array.isArray(response.armorGirls) ? response.armorGirls : [];
    const currentUid = Number(player.uid);
    if (state.reclaimSelection.uid !== currentUid) {
      state.reclaimSelection.uid = currentUid;
      state.reclaimSelection.items.clear();
      state.reclaimSelection.equips.clear();
      state.reclaimSelection.girls.clear();
    } else {
      const validItems = new Set(items.map((it) => Number(it && it.id)));
      const validEquips = new Set(equips.map((eq) => Number(eq && eq.id)));
      const validGirls = new Set(armorGirls.map((g) => Number(g && g.guid)));
      state.reclaimSelection.items.forEach((id) => { if (!validItems.has(id)) state.reclaimSelection.items.delete(id); });
      state.reclaimSelection.equips.forEach((id) => { if (!validEquips.has(id)) state.reclaimSelection.equips.delete(id); });
      state.reclaimSelection.girls.forEach((id) => { if (!validGirls.has(id)) state.reclaimSelection.girls.delete(id); });
    }
    const energyItem = items.find((item) => Number(item && item.id) === 1009);
    const energyValue = hasDisplayValue(player.energy)
      ? player.energy
      : energyItem
        ? energyItem.count
        : 0;

    const account = hasDisplayValue(player.account) ? String(player.account) : "—";
    byId("player-detail-heading").textContent = String(nickname);
    const identityParts = [
      `UID ${displayValue(player.uid)}`,
      `登录账号: ${account}`,
      `Lv.${displayValue(player.level)}`
    ];
    if (response.guildName) {
      identityParts.push(`公会: ${response.guildName}`);
    }
    byId("player-identity").textContent = identityParts.join(" · ");

    const isOnline = Boolean(response.online);
    const statusLabel = response.statusLabel || (isOnline ? "在线" : "离线");
    const onlineBadge = byId("player-online-badge");
    if (onlineBadge) {
      const tone = isOnline
        ? response.onlineSession && response.onlineSession.inBattle
          ? "warning"
          : "positive"
        : "neutral";
      setStatus(onlineBadge, isOnline ? `在线 · ${statusLabel}` : "离线", tone);
      onlineBadge.title =
        isOnline && response.onlineSession && response.onlineSession.remoteAddr
          ? `连接 IP: ${response.onlineSession.remoteAddr}`
          : "当前未连接 TCP 会话";
    }
    const kickBtn = byId("player-kick-button");
    if (kickBtn) {
      kickBtn.hidden = !(isOnline && response.kickSupported);
    }
    state.selectedPlayerMeta = {
      online: isOnline,
      statusLabel,
      onlineSession: response.onlineSession || null,
      guildId: response.guildId || 0,
      guildName: response.guildName || "",
      kickSupported: Boolean(response.kickSupported),
      mailCount: response.mailCount || 0
    };
    byId("player-gold").textContent = formatNumber(player.gold);
    byId("player-diamond").textContent = formatNumber(player.diamond);
    byId("player-vdiamond").textContent = formatNumber(player.vDiamond);
    byId("player-energy").textContent = formatNumber(energyValue);
    byId("player-power").textContent = formatNumber(player.power);
    byId("player-mail-count").textContent = formatNumber(response.mailCount);
    renderPlayerCurrencyIcons();

    state.playerDetailData = {
      items,
      equips,
      armorGirls,
      gacha: Array.isArray(response.gacha) ? response.gacha : [],
      chapters: Array.isArray(response.chapters) ? response.chapters : []
    };
    setPlayerDetailTab(state.playerDetailTab);
    renderPlayerDetailTables();
  }

  function renderPlayerDetailTables() {
    const data = state.playerDetailData;
    if (!data) {
      return;
    }
    const query = state.playerDetailFilter.trim().toLocaleLowerCase("zh-CN");
    renderPlayerItems(data.items, query);
    renderPlayerEquips(data.equips || [], query);
    renderPlayerGirls(data.armorGirls, query);
    renderPlayerGacha(data.gacha, query);
    renderPlayerChapters(data.chapters, query);
    updateReclaimSelectionBadges();
  }

  function prepareTableBody(tableBodyId, emptyId, hasRows) {
    const body = byId(tableBodyId);
    clearNode(body);
    const tableScroll = body.closest(".table-scroll");
    if (tableScroll) {
      tableScroll.hidden = !hasRows;
    }
    const empty = byId(emptyId);
    if (empty) {
      empty.hidden = hasRows;
    }
    return body;
  }

  function appendCells(row, values) {
    values.forEach((value) => {
      const cell = document.createElement("td");
      if (value instanceof Node) {
        cell.appendChild(value);
      } else {
        cell.textContent = displayValue(value);
      }
      row.appendChild(cell);
    });
  }

  function updatePlayerSortIndicators() {
    document.querySelectorAll("[data-sort-table][data-sort-key]").forEach((button) => {
      const current = state.playerSort[button.dataset.sortTable];
      const active = current && current.key === button.dataset.sortKey;
      button.classList.toggle("is-sorted", Boolean(active));
      const arrow = button.querySelector("span");
      if (arrow) {
        arrow.textContent = active ? (current.dir === "asc" ? "↑" : "↓") : "↕";
      }
    });
  }

  function sortPlayerRows(rows, sortSpec, getter) {
    if (!sortSpec) {
      return rows;
    }
    const mult = sortSpec.dir === "asc" ? 1 : -1;
    return rows.slice().sort((a, b) => {
      const av = Number(getter(a, sortSpec.key)) || 0;
      const bv = Number(getter(b, sortSpec.key)) || 0;
      if (av !== bv) {
        return (av - bv) * mult;
      }
      return 0;
    });
  }

  function buildNamedCell(name, idText, extraTags = []) {
    const wrap = createNode("div");
    if (name) {
      wrap.appendChild(createNode("span", "entity-cell-main", name));
      const sub = createNode("span", "entity-cell-sub mono");
      sub.appendChild(document.createTextNode(idText));
      extraTags.forEach((tag) => {
        if (tag) {
          sub.appendChild(createNode("span", "entity-meta-tag", tag));
        }
      });
      wrap.appendChild(sub);
    } else {
      wrap.appendChild(createNode("span", "entity-cell-main mono", idText));
      if (extraTags.length) {
        const sub = createNode("span", "entity-cell-sub");
        extraTags.forEach((tag) => {
          if (tag) {
            sub.appendChild(createNode("span", "entity-meta-tag", tag));
          }
        });
        wrap.appendChild(sub);
      }
    }
    return wrap;
  }

  function buildIconNamedCell(name, idText, extraTags = [], iconOpts = null) {
    const textWrap = buildNamedCell(name, idText, extraTags);
    if (!iconOpts) {
      return textWrap;
    }
    const q = normalizeItemQuality(iconOpts.quality);
    const wrap = createNode("div", `entity-cell-with-icon entity-q-${q}`);
    wrap.appendChild(renderItemIcon(iconOpts));
    wrap.appendChild(textWrap);
    return wrap;
  }

  function renderPlayerItems(items, query = "") {
    items.forEach((item) => {
      cacheItemMetadata(item, "item");
    });
    const filtered = query
      ? items.filter((item) => {
          const itemId = item && item.id;
          const name = (item && item.name) || state.itemCache.get(String(itemId)) || "";
          return `${displayValue(itemId)} ${name} ${displayValue(item && item.count)}`
            .toLocaleLowerCase("zh-CN")
            .includes(query);
        })
      : items;
    const sorted = sortPlayerRows(filtered, state.playerSort.items, (row, key) =>
      key === "count" ? row && row.count : row && row.id
    );
    const body = prepareTableBody(
      "player-items-body",
      "player-items-empty",
      sorted.length > 0
    );
    byId("player-items-empty").textContent =
      query && items.length > 0 ? "没有匹配的背包物品。" : "暂无背包数据。";
    byId("player-items-count").textContent = query
      ? `${sorted.length} / ${items.length} 项`
      : `${items.length} 项`;
    const itemSelectAll = byId("player-items-select-all");
    if (itemSelectAll) {
      itemSelectAll.checked =
        sorted.length > 0 &&
        sorted.every((it) => state.reclaimSelection.items.has(Number(it && it.id)));
      itemSelectAll.disabled = sorted.length === 0;
    }
    sorted.forEach((item) => {
      const row = document.createElement("tr");
      const itemId = normalizeItemId(item && item.id);
      const cachedMeta = itemId !== null ? state.itemIconCache.get(String(itemId)) : null;
      const name =
        (item && hasDisplayValue(item.name) && String(item.name)) ||
        (itemId !== null ? state.itemCache.get(String(itemId)) || "" : "");
      const quality = normalizeItemQuality(
        (item && item.quality) || (cachedMeta && cachedMeta.quality) || 1
      );
      const iconUrl = sanitizeIconUrl(
        (item && item.iconUrl) || (cachedMeta && cachedMeta.iconUrl) || ""
      );
      const chk = document.createElement("input");
      chk.type = "checkbox";
      chk.className = "reclaim-row-check";
      chk.checked = itemId !== null && state.reclaimSelection.items.has(itemId);
      chk.disabled = itemId === null;
      chk.setAttribute("aria-label", `选择回收 ${name || `ID ${itemId}`}`);
      chk.addEventListener("change", () => {
        if (itemId === null) return;
        if (chk.checked) state.reclaimSelection.items.add(itemId);
        else state.reclaimSelection.items.delete(itemId);
        updateReclaimSelectionBadges();
      });

      const nameCell = buildIconNamedCell(
        name,
        itemId !== null ? `ID ${itemId}` : displayValue(item && item.id),
        [],
        {
          iconUrl,
          id: itemId,
          quality,
          category: (cachedMeta && cachedMeta.category) || "item",
          size: "md"
        }
      );
      const countNode = createNode(
        "span",
        "player-item-count-badge mono",
        formatNumber(item && item.count)
      );
      const actionWrap = createNode("div", "reclaim-inline-actions");
      const grantBtn = createNode(
        "button",
        "button button-quiet inline-grant-btn",
        "+ 发同款"
      );
      grantBtn.type = "button";
      grantBtn.disabled = itemId === null;
      grantBtn.addEventListener("click", () => {
        if (itemId === null) {
          return;
        }
        const picker = state.pickers.get("reward");
        if (!picker) {
          return;
        }
        addCatalogItem(
          picker,
          { id: itemId, name: name || `ID ${itemId}`, iconUrl, quality },
          itemId
        );
        showToast(`已将 ${name || `ID ${itemId}`} 加入发奖清单`, "success");
      });
      const reclaimBtn = createNode(
        "button",
        "button button-danger-quiet inline-grant-btn",
        "回收"
      );
      reclaimBtn.type = "button";
      reclaimBtn.disabled = itemId === null;
      reclaimBtn.addEventListener("click", () => {
        if (itemId === null) return;
        openReclaimDialog({
          items: [
            {
              id: itemId,
              name: name || `ID ${itemId}`,
              current: Number(item && item.count) || 0,
              count: Number(item && item.count) || 0,
              clearAll: true
            }
          ]
        });
      });
      actionWrap.appendChild(grantBtn);
      actionWrap.appendChild(reclaimBtn);
      appendCells(row, [chk, nameCell, countNode, actionWrap]);
      body.appendChild(row);
    });
  }

  function renderPlayerEquips(equips, query = "") {
    const filtered = query
      ? equips.filter((eq) => {
          const statusTxt = [
            eq && eq.isLock ? "已锁定 锁" : "未锁定",
            eq && eq.agId > 0 ? `穿戴中 ${eq.ownerName || ""} ${eq.agId}` : "未穿戴 空闲"
          ].join(" ");
          return `${displayValue(eq && eq.id)} ${displayValue(eq && eq.tableId)} ${(eq && eq.name) || ""} ${(eq && eq.suitName) || ""} ${(eq && eq.slotName) || ""} +${displayValue(eq && eq.enhanced)} ${displayValue(eq && eq.star)}星 ${statusTxt}`
            .toLocaleLowerCase("zh-CN")
            .includes(query);
        })
      : equips;
    const sorted = sortPlayerRows(filtered, state.playerSort.equips, (row, key) => {
      if (key === "tableId") return row && row.tableId;
      if (key === "enhanced") return ((Number(row && row.star) || 0) * 1000) + (Number(row && row.enhanced) || 0);
      return row && row.id;
    });
    const body = prepareTableBody(
      "player-equips-body",
      "player-equips-empty",
      sorted.length > 0
    );
    byId("player-equips-empty").textContent =
      query && equips.length > 0 ? "没有匹配的装备。" : "暂无装备数据。";
    byId("player-equips-count").textContent = query
      ? `${sorted.length} / ${equips.length} 件`
      : `${equips.length} 件`;

    const eqSelectAll = byId("player-equips-select-all");
    if (eqSelectAll) {
      eqSelectAll.checked =
        sorted.length > 0 &&
        sorted.every((eq) => state.reclaimSelection.equips.has(Number(eq && eq.id)));
      eqSelectAll.disabled = sorted.length === 0;
    }

    sorted.forEach((eq) => {
      const row = document.createElement("tr");
      const eqId = Number(eq && eq.id) || 0;
      const chk = document.createElement("input");
      chk.type = "checkbox";
      chk.className = "reclaim-row-check";
      chk.checked = eqId > 0 && state.reclaimSelection.equips.has(eqId);
      chk.disabled = eqId <= 0;
      chk.addEventListener("change", () => {
        if (eqId <= 0) return;
        if (chk.checked) state.reclaimSelection.equips.add(eqId);
        else state.reclaimSelection.equips.delete(eqId);
        updateReclaimSelectionBadges();
      });

      const tags = [eq && eq.slotName, eq && eq.suitName].filter(Boolean);
      const q = normalizeItemQuality((eq && eq.quality) || 3);
      const eqCell = buildIconNamedCell(
        (eq && eq.name) || `装备 ${displayValue(eq && eq.tableId)}`,
        `模板 ${displayValue(eq && eq.tableId)}`,
        tags,
        {
          iconUrl: sanitizeIconUrl((eq && eq.iconUrl) || ""),
          id: Number(eq && eq.tableId) || 0,
          quality: q,
          category: "equipment",
          size: "md"
        }
      );
      const lvNode = createNode(
        "span",
        "mono",
        `${displayValue(eq && eq.star)}★ ${eq && eq.qualityName ? `${eq.qualityName} ` : ""}+${displayValue(eq && eq.enhanced)}`
      );

      const statusWrap = createNode("div", "reclaim-status-tags");
      if (eq && eq.agId > 0) {
        statusWrap.appendChild(
          createNode(
            "span",
            "reclaim-tag is-warn",
            `穿戴：${eq.ownerName || `GUID ${eq.agId}`}`
          )
        );
      } else {
        statusWrap.appendChild(createNode("span", "reclaim-tag is-idle", "未穿戴"));
      }
      if (eq && eq.isLock) {
        statusWrap.appendChild(createNode("span", "reclaim-tag is-lock", "已锁定"));
      }

      const guidNode = createNode("span", "mono", displayValue(eqId));
      const reclaimBtn = createNode(
        "button",
        "button button-danger-quiet inline-grant-btn",
        "回收"
      );
      reclaimBtn.type = "button";
      reclaimBtn.disabled = eqId <= 0;
      reclaimBtn.addEventListener("click", () => {
        openReclaimDialog({ equips: [eq] });
      });

      appendCells(row, [chk, eqCell, lvNode, statusWrap, guidNode, reclaimBtn]);
      body.appendChild(row);
    });
  }

  function renderPlayerGirls(girls, query = "") {
    const dupCounts = new Map();
    girls.forEach((girl) => {
      const tid = Number(girl && girl.tableId) || 0;
      if (tid > 0) {
        dupCounts.set(tid, (dupCounts.get(tid) || 0) + 1);
      }
      cacheItemMetadata(
        {
          id: girl && girl.tableId,
          name: girl && girl.name,
          iconUrl: girl && girl.iconUrl,
          quality: girl && Number(girl.star) >= 5 ? 5 : Number(girl && girl.star) >= 4 ? 4 : 3
        },
        "girl"
      );
    });
    const filtered = query
      ? girls.filter((girl) => {
          const tableId = girl && girl.tableId;
          const name = (girl && girl.name) || state.itemCache.get(String(tableId)) || "";
          const element = (girl && girl.elementName) || "";
          const career = (girl && girl.careerName) || "";
          const statusWords = [
            girl && girl.isLock ? "锁定" : "未锁",
            girl && girl.wornEquipCount > 0 ? "穿装" : "",
            girl && girl.inFormation ? "编队" : "",
            girl && girl.inHome ? "母舰" : "",
            girl && girl.inExpedition ? "远征" : "",
            girl && girl.inPvp ? "演习" : "",
            (dupCounts.get(Number(tableId)) || 0) > 1 ? "重复" : ""
          ].join(" ");
          return `${displayValue(girl && girl.guid)} ${displayValue(tableId)} ${name} ${element} ${career} Lv.${displayValue(girl && girl.level)} ${displayValue(girl && girl.star)}星 ${statusWords}`
            .toLocaleLowerCase("zh-CN")
            .includes(query);
        })
      : girls;
    const sorted = sortPlayerRows(filtered, state.playerSort.girls, (row, key) => {
      if (key === "guid") return row && row.guid;
      if (key === "tableId") return row && row.tableId;
      if (key === "star") return row && row.star;
      return row && row.level;
    });
    const body = prepareTableBody(
      "player-girls-body",
      "player-girls-empty",
      sorted.length > 0
    );
    byId("player-girls-empty").textContent =
      query && girls.length > 0 ? "没有匹配的战姬。" : "暂无战姬数据。";
    byId("player-girls-count").textContent = query
      ? `${sorted.length} / ${girls.length} 名`
      : `${girls.length} 名`;

    const girlSelectAll = byId("player-girls-select-all");
    if (girlSelectAll) {
      girlSelectAll.checked =
        sorted.length > 0 &&
        sorted.every((g) => state.reclaimSelection.girls.has(Number(g && g.guid)));
      girlSelectAll.disabled = sorted.length === 0;
    }

    sorted.forEach((girl) => {
      const row = document.createElement("tr");
      const guid = Number(girl && girl.guid) || 0;
      const tableId = normalizeItemId(girl && girl.tableId);
      const cachedMeta = tableId !== null ? state.itemIconCache.get(String(tableId)) : null;
      const name =
        (girl && hasDisplayValue(girl.name) && String(girl.name)) ||
        state.itemCache.get(String(girl && girl.tableId)) ||
        "";
      const dupNum = dupCounts.get(Number(girl && girl.tableId)) || 0;
      const extraTags = [
        girl && girl.elementName,
        girl && girl.careerName,
        dupNum > 1 ? `重复×${dupNum}` : ""
      ].filter(Boolean);
      const starNum = Number(girl && girl.star) || 0;
      const girlQuality = starNum >= 5 ? 5 : starNum >= 4 ? 4 : 3;

      const chk = document.createElement("input");
      chk.type = "checkbox";
      chk.className = "reclaim-row-check";
      chk.checked = guid > 0 && state.reclaimSelection.girls.has(guid);
      chk.disabled = guid <= 0 || Boolean(girl && girl.inExpedition);
      chk.title = girl && girl.inExpedition ? "正在执行远征任务，无法直接回收" : "";
      chk.addEventListener("change", () => {
        if (guid <= 0) return;
        if (chk.checked) state.reclaimSelection.girls.add(guid);
        else state.reclaimSelection.girls.delete(guid);
        updateReclaimSelectionBadges();
      });

      const girlCell = buildIconNamedCell(
        name,
        `ID ${displayValue(girl && girl.tableId)}`,
        extraTags,
        {
          iconUrl: (girl && girl.iconUrl) || (cachedMeta && cachedMeta.iconUrl) || "",
          id: tableId,
          quality: girlQuality,
          category: "girl",
          size: "lg",
          modClass: "gm-icon-44"
        }
      );
      const guidNode = createNode("span", "mono", displayValue(guid));
      const lvNode = createNode("span", "player-girl-lv mono", `Lv.${displayValue(girl && girl.level)}`);
      const starNode = createNode("span", "player-girl-star mono", `${displayValue(girl && girl.star)}★`);

      const statusWrap = createNode("div", "reclaim-status-tags");
      if (girl && girl.isLock) statusWrap.appendChild(createNode("span", "reclaim-tag is-lock", "锁定"));
      if (girl && girl.wornEquipCount > 0) statusWrap.appendChild(createNode("span", "reclaim-tag is-warn", `穿装×${girl.wornEquipCount}`));
      if (girl && girl.inFormation) statusWrap.appendChild(createNode("span", "reclaim-tag is-info", "编队"));
      if (girl && girl.inHome) statusWrap.appendChild(createNode("span", "reclaim-tag is-warn", "母舰"));
      if (girl && girl.inExpedition) statusWrap.appendChild(createNode("span", "reclaim-tag is-danger", "远征中"));
      if (girl && girl.inPvp) statusWrap.appendChild(createNode("span", "reclaim-tag is-warn", "演习防"));
      if (!statusWrap.childNodes.length) statusWrap.appendChild(createNode("span", "reclaim-tag is-idle", "空闲"));

      const reclaimBtn = createNode(
        "button",
        "button button-danger-quiet inline-grant-btn",
        "回收"
      );
      reclaimBtn.type = "button";
      reclaimBtn.disabled = guid <= 0 || Boolean(girl && girl.inExpedition);
      reclaimBtn.addEventListener("click", () => {
        openReclaimDialog({ girls: [girl] });
      });

      appendCells(row, [chk, girlCell, guidNode, lvNode, starNode, statusWrap, reclaimBtn]);
      body.appendChild(row);
    });
  }

  function updateReclaimSelectionBadges() {
    const ic = state.reclaimSelection.items.size;
    const ec = state.reclaimSelection.equips.size;
    const gc = state.reclaimSelection.girls.size;

    const itemBtn = byId("player-items-reclaim-btn");
    const itemClr = byId("player-items-clear-sel");
    if (itemBtn) {
      itemBtn.textContent = `回收已选 (${ic})`;
      itemBtn.disabled = ic === 0;
    }
    if (itemClr) itemClr.hidden = ic === 0;

    const eqBtn = byId("player-equips-reclaim-btn");
    const eqClr = byId("player-equips-clear-sel");
    if (eqBtn) {
      eqBtn.textContent = `回收已选装备 (${ec})`;
      eqBtn.disabled = ec === 0;
    }
    if (eqClr) eqClr.hidden = ec === 0;

    const gBtn = byId("player-girls-reclaim-btn");
    const gClr = byId("player-girls-clear-sel");
    if (gBtn) {
      gBtn.textContent = `回收已选战姬 (${gc})`;
      gBtn.disabled = gc === 0;
    }
    if (gClr) gClr.hidden = gc === 0;
  }

  function bindPlayerReclaimEvents() {
    // Quick currency reclaim button next to quick grant bar
    const quickReclaimCurrencyBtn = byId("player-quick-reclaim-currency");
    if (quickReclaimCurrencyBtn) {
      quickReclaimCurrencyBtn.addEventListener("click", () => {
        const player = state.selectedPlayer;
        if (!player) {
          showToast("请先选择一位玩家", "error");
          return;
        }
        const quickSelect = byId("player-quick-grant-select");
        const quickAmount = byId("player-quick-grant-amount");
        const selId = Number(quickSelect ? quickSelect.value : 1001);
        const selCount = Math.max(1, Math.floor(Number(quickAmount ? quickAmount.value : 1000)));
        const bagItems = (state.playerDetailData && state.playerDetailData.items) || [];
        const bagCount = (id) => {
          const hit = bagItems.find((it) => Number(it && it.id) === id);
          return hit ? Number(hit.count) || 0 : 0;
        };
        const currencies = [
          { id: 1001, name: "资金", current: Number(player.gold) || 0 },
          { id: 1002, name: "锻素结晶", current: Number(player.diamond) || 0 },
          { id: 1003, name: "锻素纯体", current: Number(player.vDiamond) || 0 },
          { id: 1009, name: "能源", current: Number(player.power) || 0 },
          { id: 1018, name: "常规任用许可", current: bagCount(1018) },
          { id: 1020, name: "特殊任用许可", current: bagCount(1020) }
        ];
        const chosen = currencies.find((c) => c.id === selId) || currencies[0];
        if (chosen.current <= 0) {
          showToast(`该玩家当前「${chosen.name}」余额为 0，无需回收`, "info");
          return;
        }
        openReclaimDialog({
          items: [
            {
              id: chosen.id,
              name: chosen.name,
              current: chosen.current,
              count: Math.min(selCount, chosen.current),
              clearAll: false
            }
          ]
        });
      });
    }

    // Items select-all / huge-stack / clear / batch reclaim
    const itemSelectAll = byId("player-items-select-all");
    if (itemSelectAll) {
      itemSelectAll.addEventListener("change", () => {
        const items = (state.playerDetailData && state.playerDetailData.items) || [];
        const q = state.playerDetailFilter.trim().toLocaleLowerCase("zh-CN");
        items.forEach((it) => {
          const id = Number(it && it.id);
          if (!id) return;
          const name = (it && it.name) || state.itemCache.get(String(id)) || "";
          if (q && !`${id} ${name} ${it.count}`.toLocaleLowerCase("zh-CN").includes(q)) return;
          if (itemSelectAll.checked) state.reclaimSelection.items.add(id);
          else state.reclaimSelection.items.delete(id);
        });
        renderPlayerDetailTables();
      });
    }
    const itemHugeBtn = byId("player-items-select-huge");
    if (itemHugeBtn) {
      itemHugeBtn.addEventListener("click", () => {
        const items = (state.playerDetailData && state.playerDetailData.items) || [];
        let added = 0;
        items.forEach((it) => {
          const id = Number(it && it.id);
          const cnt = Number(it && it.count) || 0;
          if (id > 0 && cnt > 9999) {
            state.reclaimSelection.items.add(id);
            added++;
          }
        });
        renderPlayerDetailTables();
        showToast(added > 0 ? `已勾选 ${added} 项堆叠超过 9,999 的物品` : "当前背包中没有堆叠超过 9,999 的物品", added > 0 ? "success" : "info");
      });
    }
    const itemClearBtn = byId("player-items-clear-sel");
    if (itemClearBtn) {
      itemClearBtn.addEventListener("click", () => {
        state.reclaimSelection.items.clear();
        renderPlayerDetailTables();
      });
    }
    const itemBatchBtn = byId("player-items-reclaim-btn");
    if (itemBatchBtn) {
      itemBatchBtn.addEventListener("click", () => {
        const items = (state.playerDetailData && state.playerDetailData.items) || [];
        const picked = items
          .filter((it) => state.reclaimSelection.items.has(Number(it && it.id)))
          .map((it) => ({
            id: Number(it.id),
            name: it.name || state.itemCache.get(String(it.id)) || `ID ${it.id}`,
            current: Number(it.count) || 0,
            count: Number(it.count) || 0,
            clearAll: true
          }));
        if (!picked.length) return;
        openReclaimDialog({ items: picked });
      });
    }

    // Equips select-all / idle / clear / batch reclaim
    const eqSelectAll = byId("player-equips-select-all");
    if (eqSelectAll) {
      eqSelectAll.addEventListener("change", () => {
        const equips = (state.playerDetailData && state.playerDetailData.equips) || [];
        const q = state.playerDetailFilter.trim().toLocaleLowerCase("zh-CN");
        equips.forEach((eq) => {
          const id = Number(eq && eq.id);
          if (!id) return;
          if (q && !`${id} ${eq.tableId} ${eq.name || ""} ${eq.suitName || ""} ${eq.slotName || ""}`.toLocaleLowerCase("zh-CN").includes(q)) return;
          if (eqSelectAll.checked) state.reclaimSelection.equips.add(id);
          else state.reclaimSelection.equips.delete(id);
        });
        renderPlayerDetailTables();
      });
    }
    const eqIdleBtn = byId("player-equips-select-idle");
    if (eqIdleBtn) {
      eqIdleBtn.addEventListener("click", () => {
        const equips = (state.playerDetailData && state.playerDetailData.equips) || [];
        const q = state.playerDetailFilter.trim().toLocaleLowerCase("zh-CN");
        let added = 0;
        equips.forEach((eq) => {
          const id = Number(eq && eq.id);
          if (!id || eq.isLock || (eq.agId && eq.agId > 0)) return;
          if (q && !`${id} ${eq.tableId} ${eq.name || ""} ${eq.suitName || ""} ${eq.slotName || ""}`.toLocaleLowerCase("zh-CN").includes(q)) return;
          state.reclaimSelection.equips.add(id);
          added++;
        });
        renderPlayerDetailTables();
        showToast(added > 0 ? `已勾选 ${added} 件未穿戴且未锁定的装备` : "没有符合条件的未穿戴未锁定装备", added > 0 ? "success" : "info");
      });
    }
    const eqClearBtn = byId("player-equips-clear-sel");
    if (eqClearBtn) {
      eqClearBtn.addEventListener("click", () => {
        state.reclaimSelection.equips.clear();
        renderPlayerDetailTables();
      });
    }
    const eqBatchBtn = byId("player-equips-reclaim-btn");
    if (eqBatchBtn) {
      eqBatchBtn.addEventListener("click", () => {
        const equips = (state.playerDetailData && state.playerDetailData.equips) || [];
        const picked = equips.filter((eq) => state.reclaimSelection.equips.has(Number(eq && eq.id)));
        if (!picked.length) return;
        openReclaimDialog({ equips: picked });
      });
    }

    // ArmorGirls select-all / smart duplicate Lv.1 / clear / batch reclaim
    const girlSelectAll = byId("player-girls-select-all");
    if (girlSelectAll) {
      girlSelectAll.addEventListener("change", () => {
        const girls = (state.playerDetailData && state.playerDetailData.armorGirls) || [];
        const q = state.playerDetailFilter.trim().toLocaleLowerCase("zh-CN");
        girls.forEach((g) => {
          const guid = Number(g && g.guid);
          if (!guid || g.inExpedition) return;
          const name = (g && g.name) || state.itemCache.get(String(g.tableId)) || "";
          if (q && !`${guid} ${g.tableId} ${name} ${g.elementName || ""} ${g.careerName || ""}`.toLocaleLowerCase("zh-CN").includes(q)) return;
          if (girlSelectAll.checked) state.reclaimSelection.girls.add(guid);
          else state.reclaimSelection.girls.delete(guid);
        });
        renderPlayerDetailTables();
      });
    }
    const girlDupsBtn = byId("player-girls-select-dups");
    if (girlDupsBtn) {
      girlDupsBtn.addEventListener("click", () => {
        const girls = (state.playerDetailData && state.playerDetailData.armorGirls) || [];
        const groups = new Map();
        girls.forEach((g) => {
          const tid = Number(g && g.tableId) || 0;
          if (!tid) return;
          if (!groups.has(tid)) groups.set(tid, []);
          groups.get(tid).push(g);
        });
        let added = 0;
        groups.forEach((list) => {
          if (list.length <= 1) return;
          // Sort best-to-keep first: locked/busy/worn/higher level/higher star/higher rank/lower GUID.
          const ranked = list.slice().sort((a, b) => {
            const score = (x) =>
              (x.isLock ? 100000 : 0) +
              (x.inExpedition ? 50000 : 0) +
              (x.wornEquipCount > 0 ? 20000 : 0) +
              (x.inFormation ? 10000 : 0) +
              (x.inHome || x.inPvp ? 5000 : 0) +
              (Number(x.level) || 0) * 100 +
              (Number(x.star) || 0) * 20 +
              (Number(x.rank) || 0) * 10;
            const diff = score(b) - score(a);
            if (diff !== 0) return diff;
            return (Number(a.guid) || 0) - (Number(b.guid) || 0);
          });
          // Always keep ranked[0], only auto-pick idle Lv.1 unlocked unequipped extras.
          for (let i = 1; i < ranked.length; i++) {
            const g = ranked[i];
            if (
              !g.isLock &&
              !g.inExpedition &&
              !g.inHome &&
              !g.inPvp &&
              !g.inFormation &&
              !(g.wornEquipCount > 0) &&
              (Number(g.level) || 0) <= 1
            ) {
              state.reclaimSelection.girls.add(Number(g.guid));
              added++;
            }
          }
        });
        renderPlayerDetailTables();
        showToast(
          added > 0
            ? `已自动勾选 ${added} 名多余的 Lv.1 空闲重复战姬（每种战姬均已保留最高练度个体）`
            : "未发现多余的 Lv.1 未锁未穿装重复战姬",
          added > 0 ? "success" : "info"
        );
      });
    }
    const girlClearBtn = byId("player-girls-clear-sel");
    if (girlClearBtn) {
      girlClearBtn.addEventListener("click", () => {
        state.reclaimSelection.girls.clear();
        renderPlayerDetailTables();
      });
    }
    const girlBatchBtn = byId("player-girls-reclaim-btn");
    if (girlBatchBtn) {
      girlBatchBtn.addEventListener("click", () => {
        const girls = (state.playerDetailData && state.playerDetailData.armorGirls) || [];
        const picked = girls.filter((g) => state.reclaimSelection.girls.has(Number(g && g.guid)));
        if (!picked.length) return;
        openReclaimDialog({ girls: picked });
      });
    }

    // Reclaim dialog events
    const dialog = byId("reclaim-assets-dialog");
    const cancelBtn = byId("reclaim-dialog-cancel");
    const allZeroBtn = byId("reclaim-items-all-zero");
    const form = byId("reclaim-dialog-form");
    if (cancelBtn && dialog) {
      cancelBtn.addEventListener("click", () => dialog.close("cancel"));
    }
    if (dialog) {
      dialog.addEventListener("close", () => {
        state.reclaimDialogContext = null;
        setFeedback("reclaim-dialog-feedback", "");
      });
    }
    if (allZeroBtn) {
      allZeroBtn.addEventListener("click", () => {
        const ctx = state.reclaimDialogContext;
        if (!ctx || !Array.isArray(ctx.items)) return;
        ctx.items.forEach((it) => {
          it.clearAll = true;
          it.count = it.current;
        });
        renderReclaimDialogItems(ctx.items);
      });
    }
    if (form) {
      form.addEventListener("submit", (event) => {
        event.preventDefault();
        void submitReclaimDialog();
      });
    }
  }

  function renderReclaimDialogItems(items) {
    const rowsBox = byId("reclaim-items-rows");
    if (!rowsBox) return;
    clearNode(rowsBox);
    items.forEach((item) => {
      const row = createNode("div", "reclaim-item-row");
      const info = createNode("div", "reclaim-item-info");
      info.appendChild(createNode("strong", "", `${item.name}`));
      info.appendChild(createNode("span", "muted-text mono", `ID ${item.id} · 当前 ${formatNumber(item.current)}`));

      const ctrl = createNode("div", "reclaim-item-ctrl");
      const numInput = document.createElement("input");
      numInput.type = "number";
      numInput.className = "compact-number-input mono";
      numInput.min = "1";
      numInput.max = String(Math.max(1, item.current));
      numInput.value = String(item.clearAll ? item.current : Math.max(1, Math.min(item.count || 1, item.current)));
      numInput.disabled = Boolean(item.clearAll);
      numInput.addEventListener("input", () => {
        item.count = Math.max(0, Math.floor(Number(numInput.value) || 0));
      });

      const zeroLabel = createNode("label", "reclaim-zero-toggle");
      const zeroChk = document.createElement("input");
      zeroChk.type = "checkbox";
      zeroChk.checked = Boolean(item.clearAll);
      zeroChk.addEventListener("change", () => {
        item.clearAll = zeroChk.checked;
        numInput.disabled = item.clearAll;
        if (item.clearAll) {
          numInput.value = String(item.current);
          item.count = item.current;
        }
      });
      zeroLabel.appendChild(zeroChk);
      zeroLabel.appendChild(document.createTextNode("清零"));

      ctrl.appendChild(numInput);
      ctrl.appendChild(zeroLabel);
      row.appendChild(info);
      row.appendChild(ctrl);
      rowsBox.appendChild(row);
    });
  }

  function openReclaimDialog({ items = [], equips = [], girls = [] }) {
    const uid = selectedPlayerUid();
    const player = state.selectedPlayer;
    const dialog = byId("reclaim-assets-dialog");
    if (uid === null || !player || !dialog) {
      showToast("请先选择一位玩家", "error");
      return;
    }

    const clonedItems = items.map((it) => ({ ...it }));
    state.reclaimDialogContext = { uid, items: clonedItems, equips, girls };

    const isOnline = Boolean(state.selectedPlayerMeta && state.selectedPlayerMeta.online);
    const kickSupported = Boolean(state.selectedPlayerMeta && state.selectedPlayerMeta.kickSupported);
    const nick = hasDisplayValue(player.nickname) ? player.nickname : "未命名玩家";
    const summaryParts = [];
    if (clonedItems.length) summaryParts.push(`${clonedItems.length} 种物品/货币`);
    if (equips.length) summaryParts.push(`${equips.length} 件装备`);
    if (girls.length) summaryParts.push(`${girls.length} 名战姬`);

    byId("reclaim-dialog-target").textContent =
      `目标玩家：${nick}（UID ${uid}，当前${isOnline ? "在线" : "离线"}）· 即将回收 ${summaryParts.join(" + ")}。此操作会立即写入 SQLite 存档并记录审计日志。`;

    // Items editor
    const itemsBox = byId("reclaim-items-editor");
    itemsBox.hidden = clonedItems.length === 0;
    if (clonedItems.length > 0) {
      renderReclaimDialogItems(clonedItems);
    }

    // Equips / Girls preview
    const entBox = byId("reclaim-entities-preview");
    const entList = byId("reclaim-entities-list");
    clearNode(entList);
    const totalEntities = equips.length + girls.length;
    entBox.hidden = totalEntities === 0;
    if (totalEntities > 0) {
      byId("reclaim-entities-label").textContent =
        equips.length && girls.length ? "待回收装备与战姬" : equips.length ? "待回收装备" : "待回收战姬";
      byId("reclaim-entities-count").textContent = `${totalEntities} 项`;
      const previewLimit = 14;
      let shown = 0;
      equips.forEach((eq) => {
        if (shown >= previewLimit) return;
        shown++;
        const li = createNode(
          "li",
          "",
          `[装备] ${eq.name || `模板 ${eq.tableId}`} +${eq.enhanced || 0} (GUID ${eq.id}${eq.isLock ? " · 已锁" : ""}${eq.agId > 0 ? " · 穿戴中" : ""})`
        );
        entList.appendChild(li);
      });
      girls.forEach((g) => {
        if (shown >= previewLimit) return;
        shown++;
        const li = createNode(
          "li",
          "",
          `[战姬] ${g.name || `ID ${g.tableId}`} Lv.${g.level} ${g.star}★ (GUID ${g.guid}${g.isLock ? " · 已锁" : ""}${g.wornEquipCount > 0 ? ` · 穿装×${g.wornEquipCount}` : ""})`
        );
        entList.appendChild(li);
      });
      if (totalEntities > previewLimit) {
        entList.appendChild(createNode("li", "muted-text", `……以及其余 ${totalEntities - previewLimit} 项`));
      }
    }

    // Dynamic safety switches
    const hasLocked =
      equips.some((e) => e && e.isLock) || girls.some((g) => g && g.isLock);
    const hasBusy =
      equips.some((e) => e && e.agId > 0) ||
      girls.some((g) => g && (g.wornEquipCount > 0 || g.inHome || g.inPvp));
    const showKick = totalEntities > 0 && isOnline && kickSupported;

    byId("reclaim-opt-locked").checked = false;
    byId("reclaim-opt-busy").checked = false;
    byId("reclaim-opt-kick").checked = showKick;
    byId("reclaim-opt-locked-row").hidden = !hasLocked;
    byId("reclaim-opt-busy-row").hidden = !hasBusy;
    byId("reclaim-opt-kick-row").hidden = !showKick;
    byId("reclaim-options-box").hidden = !(hasLocked || hasBusy || showKick);

    const reasonInput = byId("reclaim-reason-input");
    if (reasonInput && !reasonInput.value.trim()) {
      reasonInput.value = "GM 回收异常发放资产";
    }
    setFeedback("reclaim-dialog-feedback", "");
    byId("reclaim-dialog-confirm").disabled = false;
    dialog.showModal();
  }

  async function submitReclaimDialog() {
    const ctx = state.reclaimDialogContext;
    const dialog = byId("reclaim-assets-dialog");
    if (!ctx || !dialog) return;

    const reason = (byId("reclaim-reason-input").value || "").trim();
    if (!reason) {
      setFeedback("reclaim-dialog-feedback", "请填写回收原因。", "error");
      return;
    }

    const reqItems = [];
    for (const it of ctx.items) {
      if (!it.clearAll && (!Number.isFinite(it.count) || it.count <= 0)) {
        setFeedback("reclaim-dialog-feedback", `${it.name} 的回收数量必须大于 0（或勾选清零）。`, "error");
        return;
      }
      reqItems.push({
        id: it.id,
        count: it.clearAll ? 0 : Math.floor(it.count),
        clearAll: Boolean(it.clearAll)
      });
    }

    const confirmBtn = byId("reclaim-dialog-confirm");
    confirmBtn.disabled = true;
    setFeedback("reclaim-dialog-feedback", "正在提交回收请求并落盘存档…", "info");

    try {
      const res = await requestJSON("/api/players/reclaim", {
        method: "POST",
        body: {
          uid: ctx.uid,
          items: reqItems,
          equipIds: ctx.equips.map((e) => Number(e.id)),
          armorGirlGuids: ctx.girls.map((g) => Number(g.guid)),
          forceLocked: Boolean(byId("reclaim-opt-locked").checked),
          forceBusy: Boolean(byId("reclaim-opt-busy").checked),
          kickAfter: Boolean(!byId("reclaim-opt-kick-row").hidden && byId("reclaim-opt-kick").checked),
          reason,
          requestId: `rc-${generateRequestId()}`
        }
      });

      // Clear reclaimed selections
      reqItems.forEach((it) => state.reclaimSelection.items.delete(it.id));
      ctx.equips.forEach((e) => state.reclaimSelection.equips.delete(Number(e.id)));
      ctx.girls.forEach((g) => state.reclaimSelection.girls.delete(Number(g.guid)));

      dialog.close("confirmed");

      const doneParts = [];
      if (res.items && res.items.length) doneParts.push(`${res.items.length} 种物品/货币`);
      if (res.equips && res.equips.length) doneParts.push(`${res.equips.length} 件装备`);
      if (res.armorGirls && res.armorGirls.length) doneParts.push(`${res.armorGirls.length} 名战姬`);
      let tail = "";
      if (res.kicked) {
        tail = "（已踢下线，玩家重登即同步）";
      } else if (res.requiresRelogin) {
        tail = "（装备/战姬删除需玩家重登刷新）";
      } else if (res.delivery && res.delivery.state) {
        tail = `（${describeRewardDelivery(res.delivery)}）`;
      }
      showToast(`已回收 UID ${ctx.uid}：${doneParts.join("、")}${tail}`, "success");
      await loadPlayer(ctx.uid, { quiet: true });
    } catch (error) {
      setFeedback("reclaim-dialog-feedback", apiErrorMessage(error), "error");
      confirmBtn.disabled = false;
    }
  }

  function renderPlayerGacha(gacha, query = "") {
    gacha.forEach((entry) => {
      if (entry && hasDisplayValue(entry.poolId) && hasDisplayValue(entry.name)) {
        state.poolNames.set(String(entry.poolId), String(entry.name));
      }
    });
    const filtered = query
      ? gacha.filter((entry) => {
          const poolId = entry && entry.poolId;
          const poolName =
            (entry && entry.name) || state.poolNames.get(String(poolId)) || "";
          return `${poolName} ${displayValue(poolId)}`
            .toLocaleLowerCase("zh-CN")
            .includes(query);
        })
      : gacha;
    const sorted = sortPlayerRows(filtered, state.playerSort.gacha, (row, key) => {
      if (key === "poolId") return row && row.poolId;
      if (key === "pity") return row && row.pity;
      return row && row.draws;
    });
    const body = prepareTableBody(
      "player-gacha-body",
      "player-gacha-empty",
      sorted.length > 0
    );
    byId("player-gacha-empty").textContent =
      query && gacha.length > 0 ? "没有匹配的卡池记录。" : "暂无卡池保底数据。";
    byId("player-gacha-count").textContent = query
      ? `${sorted.length} / ${gacha.length} 个卡池`
      : `${gacha.length} 个卡池`;
    sorted.forEach((entry) => {
      const row = document.createElement("tr");
      const poolId = entry && entry.poolId;
      const poolName =
        (entry && hasDisplayValue(entry.name) && String(entry.name)) ||
        state.poolNames.get(String(poolId)) ||
        "";
      const poolCell = buildNamedCell(poolName, `卡池 ${displayValue(poolId)}`);
      appendCells(row, [
        poolCell,
        createNode("span", "mono", formatNumber(entry && entry.draws)),
        createNode("span", "mono", formatNumber(entry && entry.pity))
      ]);
      body.appendChild(row);
    });
  }

  function renderPlayerChapters(chapters, query = "") {
    const filtered = query
      ? chapters.filter((chapter) => {
          const cleared = chapter && chapter.cleared;
          const statusLabel = cleared === true ? "已通关" : cleared === false ? "未通关" : "未知";
          const name = (chapter && chapter.name) || "";
          return `${displayValue(chapter && chapter.id)} ${name} ${statusLabel}`
            .toLocaleLowerCase("zh-CN")
            .includes(query);
        })
      : chapters;
    const body = prepareTableBody(
      "player-chapters-body",
      "player-chapters-empty",
      filtered.length > 0
    );
    byId("player-chapters-empty").textContent =
      query && chapters.length > 0 ? "没有匹配的章节记录。" : "暂无章节进度数据。";
    byId("player-chapters-count").textContent = query
      ? `${filtered.length} / ${chapters.length} 章`
      : `${chapters.length} 章`;
    filtered.forEach((chapter) => {
      const row = document.createElement("tr");
      const name = chapter && hasDisplayValue(chapter.name) ? String(chapter.name) : "";
      const idCell = document.createElement("td");
      idCell.appendChild(buildNamedCell(name, `章节 ${displayValue(chapter && chapter.id)}`));
      const statusCell = document.createElement("td");
      const cleared = chapter && chapter.cleared;
      const badge = createNode(
        "span",
        cleared === true
          ? "event-level event-level-info"
          : "event-level",
        cleared === true ? "已通关" : cleared === false ? "未通关" : "未知"
      );
      statusCell.appendChild(badge);
      row.appendChild(idCell);
      row.appendChild(statusCell);
      body.appendChild(row);
    });
  }

  function isValidUid(uid) {
    return Number.isSafeInteger(uid) && uid > 0 && uid <= 2147483647;
  }

  function bindItemPickers() {
    const rewardPicker = createItemPicker("reward");
    const mailPicker = createItemPicker("mail");
    rewardPicker.onChange = () => {
      updateRewardSubmitState();
    };
    mailPicker.onChange = () => {};
    state.pickers.set("reward", rewardPicker);
    state.pickers.set("mail", mailPicker);
  }

  function placeMobileCatalogPagination(results) {
    const pagination = results.nextElementSibling;
    if (isMobileMode() && pagination?.matches(".catalog-pagination")) {
      const pages = createNode("div", "mobile-catalog-pages");
      results.before(pages);
      pages.append(pagination, results);
    }
    return pagination;
  }

  function renderCatalogPage(results, render, scrollToStart) {
    if (scrollToStart && isMobileMode()) {
      render();
      results.parentElement.scrollIntoView({ block: "start", inline: "nearest" });
    } else {
      preserveScrollState(render, [results]);
    }
  }

  function createItemPicker(prefix) {
    const picker = {
      prefix,
      catalog: byId(`${prefix}-item-catalog`),
      search: byId(`${prefix}-item-search`),
      searchButton: byId(`${prefix}-item-search-button`),
      categories: byId(`${prefix}-item-categories`),
      facets: byId(`${prefix}-item-facets`),
      results: byId(`${prefix}-item-results`),
      browserStatus: byId(`${prefix}-item-browser-status`),
      pageStatus: byId(`${prefix}-item-page-status`),
      previousButton: byId(`${prefix}-item-prev`),
      nextButton: byId(`${prefix}-item-next`),
      reviewButton: byId(`${prefix}-item-review-button`),
      continueButton: byId(`${prefix}-item-continue`),
      selected: byId(`${prefix}-items-selected`),
      items: [],
      category: "",
      filters: {
        quality: "",
        slot: "",
        element: "",
        career: "",
        suit: ""
      },
      categoryOptions: [],
      facetOptions: {
        qualities: [],
        slots: [],
        elements: [],
        careers: [],
        suits: []
      },
      offset: 0,
      limit: isMobileMode() ? MOBILE_CATALOG_PAGE_SIZE : CATALOG_PAGE_SIZE,
      total: 0,
      loaded: false,
      loading: false,
      resultQuery: "",
      loadError: null,
      searchSequence: 0,
      debounceTimer: null,
      onChange: () => {}
    };

    placeMobileCatalogPagination(picker.results);
    if (isMobileMode()) {
      picker.catalog.querySelector(".catalog-extra").open = false;
      picker.search.placeholder = "搜索名称或编号";
      picker.searchButton.textContent = "搜索";

      const main = byId("main-content");
      const review = byId(`${prefix}-item-review`);
      let browseScrollTop = null;
      picker.reviewButton.addEventListener("click", () => {
        browseScrollTop = main.scrollTop;
        review.scrollIntoView({ block: "start", inline: "nearest" });
        focusQuietly(review);
      });
      picker.continueButton.addEventListener("click", () => {
        if (browseScrollTop === null) {
          picker.results.parentElement.scrollIntoView({ block: "start", inline: "nearest" });
        } else {
          main.scrollTop = browseScrollTop;
          browseScrollTop = null;
        }
        focusQuietly(picker.reviewButton.disabled ? picker.results : picker.reviewButton);
      });
    }

    const submitSearch = () => {
      if (isMobileMode()) {
        picker.search.blur();
      }
      void searchCatalogItems(picker, { scrollToStart: true });
    };
    picker.search.addEventListener("input", () => {
      window.clearTimeout(picker.debounceTimer);
      picker.searchSequence += 1;
      picker.debounceTimer = window.setTimeout(() => {
        void searchCatalogItems(picker);
      }, 320);
      renderPickerPagination(picker);
    });

    picker.search.addEventListener("keydown", (event) => {
      if (event.isComposing) {
        return;
      }
      if (event.key === "Enter") {
        event.preventDefault();
        submitSearch();
      } else if (event.key === "Escape") {
        picker.search.value = "";
        void searchCatalogItems(picker);
      }
    });

    picker.searchButton.addEventListener("click", submitSearch);
    picker.previousButton.addEventListener("click", () => {
      if (picker.offset <= 0) {
        return;
      }
      void searchCatalogItems(picker, {
        offset: Math.max(0, picker.offset - picker.limit),
        scrollToStart: true
      });
    });
    picker.nextButton.addEventListener("click", () => {
      if (picker.offset + picker.limit >= picker.total) {
        return;
      }
      void searchCatalogItems(picker, {
        offset: picker.offset + picker.limit,
        scrollToStart: true
      });
    });

    renderPickerCategories(picker);
    renderPickerFacets(picker);
    renderPickerPagination(picker);
    renderSelectedItems(picker);
    return picker;
  }

  function ensurePickerCatalog(picker) {
    if (!picker || picker.loading || picker.loaded) {
      return;
    }
    void searchCatalogItems(picker);
  }

  function renderCatalogStatus(picker, message, tone = "info") {
    clearNode(picker.results);
    const status = createNode("div", "catalog-status", message);
    if (tone === "error") {
      status.classList.add("danger-text");
    }
    picker.results.appendChild(status);
  }

  function catalogNoticeWithAction(message, actionLabel, action) {
    const notice = createNode("div", "catalog-status catalog-status-action");
    notice.appendChild(createNode("span", "", message));
    const button = createNode("button", "button button-quiet button-small", actionLabel);
    button.type = "button";
    button.addEventListener("click", action);
    notice.appendChild(button);
    return notice;
  }

  function countPickerFilters(picker) {
    return Number(Boolean(picker.category)) +
      Object.values(picker.filters).filter((value) => value !== "").length;
  }

  function emptyCatalogNotice(picker) {
    if (!picker.loaded) {
      return createNode("div", "catalog-status", "等待读取目录。");
    }
    if (countPickerFilters(picker) > 0) {
      return catalogNoticeWithAction("筛选下无匹配项", "清除筛选", () => {
        picker.category = "";
        Object.keys(picker.filters).forEach((key) => {
          picker.filters[key] = "";
        });
        renderPickerCategories(picker);
        renderPickerFacets(picker);
        void searchCatalogItems(picker, { scrollToStart: true });
      });
    }
    if (picker.search.value.trim()) {
      return catalogNoticeWithAction("未找到匹配物品", "清空搜索", () => {
        picker.search.value = "";
        void searchCatalogItems(picker, { scrollToStart: true });
      });
    }
    return createNode("div", "catalog-status", "目录暂无可选物品。");
  }

  function hasCatalogMetadataValue(value) {
    if (!hasDisplayValue(value)) {
      return false;
    }
    if (typeof value === "number") {
      return Number.isFinite(value) && value !== 0;
    }
    const text = String(value).trim();
    return text !== "" && text !== "0";
  }

  function catalogFacetName(picker, responseKey, value) {
    if (!hasCatalogMetadataValue(value)) {
      return "";
    }
    const match = (picker.facetOptions[responseKey] || []).find(
      (option) => String(option.id) === String(value)
    );
    if (match && hasDisplayValue(match.name)) {
      return String(match.name);
    }
    return String(value);
  }

  function catalogItemCategoryText(item) {
    const parts = [];
    if (hasDisplayValue(item.categoryName)) {
      parts.push(String(item.categoryName));
    } else if (hasDisplayValue(item.kind)) {
      parts.push(String(item.kind));
    }
    if (hasDisplayValue(item.subcategoryName)) {
      parts.push(String(item.subcategoryName));
    } else if (hasDisplayValue(item.subcategory)) {
      parts.push(String(item.subcategory));
    }
    return parts.join(" / ");
  }

  function catalogItemMetaLabels(picker, item) {
    const labels = [];
    const qualityName = catalogFacetName(picker, "qualities", item.quality);
    if (qualityName) {
      labels.push(qualityName);
    }
    if (isEntityCatalogItem(item)) {
      if (item.category === "girl" || item.kind === "girl") {
        if (hasDisplayValue(item.careerName)) {
          labels.push(String(item.careerName));
        }
        if (hasDisplayValue(item.elementName)) {
          labels.push(String(item.elementName));
        }
      } else {
        if (hasDisplayValue(item.slotName)) {
          labels.push(String(item.slotName));
        }
        if (hasDisplayValue(item.suitName)) {
          labels.push(String(item.suitName));
        }
        if (hasDisplayValue(item.elementName)) {
          labels.push(String(item.elementName));
        }
      }
    } else {
      if (hasDisplayValue(item.slotName) && item.category === "equipment") {
        labels.push(String(item.slotName));
      }
      if (hasDisplayValue(item.suitName) && item.category === "equipment") {
        labels.push(String(item.suitName));
      }
      if (hasDisplayValue(item.elementName)) {
        labels.push(String(item.elementName));
      }
      if (hasDisplayValue(item.careerName)) {
        labels.push(String(item.careerName));
      }
    }
    return Array.from(new Set(labels.filter(hasDisplayValue)));
  }

  function isEntityCatalogItem(item) {
    return (
      item.category === "girl" ||
      item.category === "equipment" ||
      item.kind === "girl" ||
      item.kind === "equipment"
    );
  }

  function normalizeCatalogItem(rawItem, itemId) {
    return {
      id: itemId,
      name: hasDisplayValue(rawItem.name) ? String(rawItem.name) : "",
      iconUrl: hasDisplayValue(rawItem.iconUrl) ? sanitizeIconUrl(rawItem.iconUrl) : "",
      kind: hasDisplayValue(rawItem.kind) ? String(rawItem.kind) : "",
      quality: rawItem.quality,
      category: hasDisplayValue(rawItem.category) ? String(rawItem.category) : "",
      categoryName: hasDisplayValue(rawItem.categoryName)
        ? String(rawItem.categoryName)
        : "",
      subcategory: hasDisplayValue(rawItem.subcategory)
        ? String(rawItem.subcategory)
        : "",
      subcategoryName: hasDisplayValue(rawItem.subcategoryName)
        ? String(rawItem.subcategoryName)
        : "",
      description: hasDisplayValue(rawItem.description)
        ? String(rawItem.description)
        : "",
      slot: rawItem.slot,
      slotName: hasDisplayValue(rawItem.slotName) ? String(rawItem.slotName) : "",
      element: rawItem.element,
      elementName: hasDisplayValue(rawItem.elementName)
        ? String(rawItem.elementName)
        : "",
      career: rawItem.career,
      careerName: hasDisplayValue(rawItem.careerName)
        ? String(rawItem.careerName)
        : "",
      suit: rawItem.suit,
      suitName: hasDisplayValue(rawItem.suitName) ? String(rawItem.suitName) : "",
      mailAllowed: rawItem.mailAllowed !== false
    };
  }

  function renderPickerCategories(picker) {
    clearNode(picker.categories);
    const options = [
      { id: "", name: "全部", count: null },
      ...picker.categoryOptions.filter(
        (category) => category && category.id !== "" && category.id !== undefined
      )
    ];
    options.forEach((category) => {
      const button = createNode("button", "catalog-category-button");
      button.type = "button";
      button.setAttribute("role", "tab");
      button.setAttribute(
        "aria-selected",
        String(String(category.id || "") === picker.category)
      );
      button.classList.toggle(
        "is-active",
        String(category.id || "") === picker.category
      );
      button.appendChild(
        createNode(
          "span",
          "",
          hasDisplayValue(category.name) ? category.name : category.id
        )
      );
      if (Number.isFinite(Number(category.count)) && category.count !== null) {
        button.appendChild(
          createNode("strong", "", formatNumber(category.count))
        );
      }
      button.addEventListener("click", () => {
        const nextCategory = String(category.id || "");
        if (picker.category === nextCategory) {
          return;
        }
        picker.category = nextCategory;
        renderPickerCategories(picker);
        void searchCatalogItems(picker);
      });
      picker.categories.appendChild(button);
    });
  }

  function renderPickerFacets(picker) {
    clearNode(picker.facets);
    const definitions = CATALOG_FACETS.filter(
      (definition) =>
        Array.isArray(picker.facetOptions[definition.responseKey]) &&
        picker.facetOptions[definition.responseKey].length > 0
    );
    if (!definitions.length) {
      return;
    }

    definitions.forEach((definition) => {
      const field = createNode("label", "catalog-facet-field");
      field.appendChild(createNode("span", "", definition.label));
      const select = document.createElement("select");
      select.setAttribute(
        "aria-label",
        `${picker.prefix === "mail" ? "邮件附件" : "奖励"}${definition.label}筛选`
      );
      const allOption = document.createElement("option");
      allOption.value = "";
      allOption.textContent = `全部${definition.label}`;
      select.appendChild(allOption);
      picker.facetOptions[definition.responseKey].forEach((option) => {
        const element = document.createElement("option");
        element.value = String(option.id);
        element.textContent = `${option.name || option.id}（${formatNumber(
          option.count
        )}）`;
        select.appendChild(element);
      });
      select.value = picker.filters[definition.key];
      select.addEventListener("change", () => {
        picker.filters[definition.key] = select.value;
        void searchCatalogItems(picker);
      });
      field.appendChild(select);
      picker.facets.appendChild(field);
    });

    const filtersActive = Object.values(picker.filters).some(
      (value) => String(value) !== ""
    );
    if (filtersActive) {
      const clearButton = createNode(
        "button",
        "button button-quiet button-small catalog-filter-clear",
        "清空分面"
      );
      clearButton.type = "button";
      clearButton.addEventListener("click", () => {
        Object.keys(picker.filters).forEach((key) => {
          picker.filters[key] = "";
        });
        void searchCatalogItems(picker);
      });
      picker.facets.appendChild(clearButton);
    }
  }

  function renderPickerPagination(picker) {
    const pageCount = Math.max(1, Math.ceil(picker.total / picker.limit));
    const page = Math.min(
      pageCount,
      Math.floor(picker.offset / picker.limit) + 1
    );
    const busy = picker.loading || picker.debounceTimer !== null;
    picker.previousButton.disabled = busy || picker.offset <= 0;
    picker.nextButton.disabled = busy || picker.offset + picker.limit >= picker.total;
    const label =
      picker.loaded && picker.total > 0
        ? `第 ${page} / ${pageCount} 页 · 共 ${formatNumber(picker.total)} 项`
        : busy
          ? "正在读取…"
          : "第 1 页 · 共 0 项";
    const shortLabel = picker.total > 0 ? `${page} / ${pageCount}` : "0 项";
    picker.pageStatus.textContent = isMobileMode() && picker.loaded ? shortLabel : label;
    picker.pageStatus.title = label;
  }

  function renderCatalogItems(picker, items, scrollToStart = false) {
    renderCatalogPage(picker.results, () => {
      let errorNotice = null;
      if (picker.loadError) {
        const { detail, options, retainedPage } = picker.loadError;
        errorNotice = catalogNoticeWithAction(
          retainedPage && options.offset !== undefined ? "翻页失败" : "目录读取失败",
          "重试",
          () => {
            if (!picker.loading && picker.debounceTimer === null) {
              void searchCatalogItems(picker, options);
            }
          }
        );
        errorNotice.classList.add("danger-text");
        errorNotice.title = detail;
      }
      if (!items.length) {
        picker.results.replaceChildren(errorNotice || emptyCatalogNotice(picker));
        return;
      }

      const frag = document.createDocumentFragment();
      items.forEach((rawItem) => {
        const itemId = normalizeItemId(rawItem && rawItem.id);
        if (itemId === null) {
          return;
        }
        const item = normalizeCatalogItem(rawItem, itemId);
        cacheItemMetadata(item);
        const result = createNode("article", "catalog-result");
        const iconNode = renderItemIcon({
          iconUrl: item.iconUrl,
          id: itemId,
          quality: item.quality,
          category: item.category || item.kind,
          size: "lg"
        });
        const copy = createNode("div", "catalog-result-name");
        const head = createNode("div", "catalog-result-head");
        head.appendChild(
          createNode("strong", "catalog-result-title", item.name || `未命名 #${itemId}`)
        );
        head.appendChild(createNode("code", "catalog-id-badge mono", `#${itemId}`));
        copy.appendChild(head);

        const categoryText = catalogItemCategoryText(item);
        const labels = catalogItemMetaLabels(picker, item);
        if (categoryText || labels.length) {
          const tags = createNode("div", "catalog-tag-list");
          if (categoryText) {
            tags.appendChild(createNode("span", "catalog-tag catalog-tag-category", categoryText));
          }
          labels.forEach((label) => {
            tags.appendChild(createNode("span", "catalog-tag", label));
          });
          copy.appendChild(tags);
        }

        if (item.description) {
          const descNode = createNode("div", "catalog-description", item.description);
          descNode.title = item.description;
          copy.appendChild(descNode);
        }
        if (picker.prefix === "mail" && !item.mailAllowed) {
          copy.appendChild(
            createNode(
              "div",
              "catalog-unavailable",
              "不能作为邮件附件，请使用定向发奖创建或发放。"
            )
          );
        }

        const selected = picker.items.find((candidate) => candidate.id === itemId);
        if (selected) {
          result.classList.add("is-selected");
        }
        const addButton = createNode(
          "button",
          "button button-quiet button-small catalog-add-button",
          selected && isEntityCatalogItem(item)
            ? "已选"
            : selected
              ? `+1 · 已有 ${selected.count}`
              : "+ 添加"
        );
        addButton.type = "button";
        addButton.disabled =
          (picker.prefix === "mail" && !item.mailAllowed) ||
          Boolean(selected && isEntityCatalogItem(item));
        addButton.addEventListener("click", () => {
          if (picker.prefix === "mail" && !item.mailAllowed) {
            showToast("该内容不能作为邮件附件，请使用定向发奖。", "error");
            return;
          }
          addCatalogItem(picker, item, itemId);
        });
        const actions = createNode("div", "catalog-result-actions");
        actions.appendChild(addButton);
        if (
          picker.prefix === "reward" &&
          (item.category === "equipment" || item.kind === "equipment")
        ) {
          const suitJumpButton = createNode(
            "button",
            "button button-quiet button-xs catalog-suit-jump-button",
            "自选套装"
          );
          suitJumpButton.type = "button";
          suitJumpButton.title = "跳转到装备发放页，按具体套装单独定制发放";
          suitJumpButton.addEventListener("click", () => {
            jumpToEquipGrantForCatalogItem(item, itemId);
          });
          actions.appendChild(suitJumpButton);
        }
        result.appendChild(iconNode);
        result.appendChild(copy);
        result.appendChild(actions);
        frag.appendChild(result);
      });

      if (!frag.childElementCount) {
        renderCatalogStatus(picker, "目录结果缺少有效编号，暂不可选择。", "error");
        return;
      }
      if (errorNotice) {
        frag.prepend(errorNotice);
      }
      picker.results.replaceChildren(frag);
    }, scrollToStart);
  }

  function buildCatalogQuery(picker) {
    const params = new URLSearchParams();
    const query = picker.search.value.trim();
    if (query) {
      params.set("q", query);
    }
    if (picker.category) {
      params.set("category", picker.category);
    }
    CATALOG_FACETS.forEach((definition) => {
      const value = picker.filters[definition.key];
      if (hasCatalogMetadataValue(value)) {
        params.set(definition.key, String(value));
      }
    });
    return params;
  }

  function normalizeCatalogOptions(values) {
    if (!Array.isArray(values)) {
      return [];
    }
    return values
      .filter(
        (value) =>
          value &&
          typeof value === "object" &&
          hasDisplayValue(value.id) &&
          hasCatalogMetadataValue(value.id)
      )
      .map((value) => ({
        id: value.id,
        name: hasDisplayValue(value.name) ? String(value.name) : String(value.id),
        count: Number.isFinite(Number(value.count)) ? Number(value.count) : 0
      }));
  }

  async function searchCatalogItems(picker, options = {}) {
    window.clearTimeout(picker.debounceTimer);
    picker.debounceTimer = null;
    const offset = options.offset ?? 0;
    const params = buildCatalogQuery(picker);
    const queryKey = params.toString();
    params.set("offset", String(offset));
    params.set("limit", String(picker.limit));
    const filterCount = countPickerFilters(picker);
    picker.catalog.querySelector(".catalog-extra > summary").textContent =
      filterCount ? `筛选与编号添加 · ${filterCount} 项筛选` : "筛选与编号添加";
    const sequence = ++picker.searchSequence;
    picker.searchButton.disabled = true;
    picker.loading = true;
    renderPickerPagination(picker);
    picker.browserStatus.textContent = "正在读取物品目录…";
    if (!picker.loaded) {
      renderCatalogStatus(picker, "正在读取物品目录…");
    }
    try {
      const response = await requestJSON(`/api/catalog/items?${params}`);
      if (sequence !== picker.searchSequence) {
        return;
      }
      const items = Array.isArray(response && response.items) ? response.items : [];
      picker.total = Number.isFinite(Number(response && response.total))
        ? Math.max(0, Number(response.total))
        : items.length;
      picker.offset = Number.isFinite(Number(response && response.offset))
        ? Math.max(0, Number(response.offset))
        : offset;
      picker.limit = Number.isFinite(Number(response && response.limit))
        ? Math.max(1, Number(response.limit))
        : picker.limit;
      picker.categoryOptions = Array.isArray(response && response.categories)
        ? response.categories
            .filter(
              (category) =>
                category &&
                typeof category === "object" &&
                hasDisplayValue(category.id)
            )
            .map((category) => ({
              id: String(category.id),
              name: hasDisplayValue(category.name)
                ? String(category.name)
                : String(category.id),
              count: Number.isFinite(Number(category.count))
                ? Number(category.count)
                : 0
            }))
        : picker.categoryOptions;
      const responseFacets =
        response && response.facets && typeof response.facets === "object"
          ? response.facets
          : {};
      CATALOG_FACETS.forEach((definition) => {
        picker.facetOptions[definition.responseKey] = normalizeCatalogOptions(
          responseFacets[definition.responseKey]
        );
      });
      picker.loaded = true;
      picker.resultQuery = queryKey;
      picker.loadError = null;
      picker.lastItems = items;
      renderPickerCategories(picker);
      renderPickerFacets(picker);
      picker.browserStatus.textContent =
        `已显示 ${formatNumber(items.length)} 项` +
        (picker.category
          ? ` · ${
              picker.categoryOptions.find(
                (category) => category.id === picker.category
              )?.name || picker.category
            }`
          : " · 全部分类");
      renderCatalogItems(picker, items, options.scrollToStart);
      renderPickerPagination(picker);
    } catch (error) {
      if (sequence === picker.searchSequence) {
        const retainedPage = picker.loaded && picker.resultQuery === queryKey;
        if (!retainedPage) {
          picker.loaded = false;
          picker.total = 0;
          picker.offset = 0;
          picker.lastItems = [];
        }
        picker.loadError = { detail: apiErrorMessage(error), options, retainedPage };
        picker.browserStatus.textContent = "目录读取失败";
        renderCatalogItems(picker, picker.lastItems || [], options.scrollToStart);
      }
    } finally {
      if (sequence === picker.searchSequence) {
        picker.loading = false;
        picker.searchButton.disabled = false;
        renderPickerPagination(picker);
      }
    }
  }

  function normalizeItemId(value) {
    if (typeof value === "number" && Number.isSafeInteger(value) && value > 0) {
      return value;
    }
    const text = String(value === undefined || value === null ? "" : value).trim();
    if (!/^\d+$/.test(text)) {
      return null;
    }
    const number = Number(text);
    return Number.isSafeInteger(number) && number > 0 ? number : null;
  }

  function addCatalogItem(picker, rawItem, itemId) {
    const existing = picker.items.find((item) => item.id === itemId);
    if (existing) {
      existing.count = Math.min(Number.MAX_SAFE_INTEGER, existing.count + 1);
    } else {
      picker.items.push({
        ...normalizeCatalogItem(rawItem, itemId),
        count: 1,
      });
    }
    renderSelectedItems(picker);
    focusQuietly(picker.search, { skipOnTouch: true });
    picker.onChange();
    renderCatalogItems(picker, picker.lastItems || []);
  }

  function renderSelectedItems(picker) {
    const mobile = isMobileMode();
    picker.reviewButton.textContent = `已选 ${picker.items.length}`;
    picker.reviewButton.disabled = picker.items.length === 0;
    preserveScrollState(() => {
      if (!picker.items.length) {
        if (mobile) {
          picker.selected.before(picker.continueButton);
        }
        picker.selected.replaceChildren(
          createNode("div", "empty-selected", "尚未添加道具。")
        );
        return;
      }

      const frag = document.createDocumentFragment();
      const header = createNode("div", "selected-items-header");
      const summaryText = createNode("span");
      const totalLabel = createNode("strong");
      const updateTotal = () => {
        const totalCount = picker.items.reduce(
          (sum, entry) => sum + (Number.isSafeInteger(entry.count) && entry.count > 0 ? entry.count : 0),
          0
        );
        totalLabel.textContent = formatNumber(totalCount);
      };
      updateTotal();
      summaryText.append("已选 ");
      summaryText.appendChild(createNode("strong", "", String(picker.items.length)));
      summaryText.append(" 项 · 合计 ");
      summaryText.appendChild(totalLabel);
      summaryText.append(" 件");
      const clearAllButton = createNode("button", "chip-button selected-clear-action", "清空已选");
      clearAllButton.type = "button";
      clearAllButton.addEventListener("click", () => {
        clearPicker(picker);
        focusQuietly(picker.search, { skipOnTouch: true });
      });
      header.appendChild(summaryText);
      header.appendChild(mobile ? picker.continueButton : clearAllButton);
      frag.appendChild(header);

      picker.items.forEach((item) => {
        const entity = isEntityCatalogItem(item);
        const cachedMeta = state.itemIconCache.get(String(item.id));
        const row = createNode(
          "div",
          entity ? "selected-item is-entity" : "selected-item"
        );
        const iconNode = renderItemIcon({
          iconUrl: item.iconUrl || (cachedMeta && cachedMeta.iconUrl) || "",
          id: item.id,
          quality: item.quality || (cachedMeta && cachedMeta.quality) || 1,
          category: item.category || item.kind || (cachedMeta && cachedMeta.category) || "item",
          size: "sm"
        });
        const copy = createNode("span", "selected-item-copy");
        copy.appendChild(
          createNode(
            "strong",
            "",
            item.name ? item.name : "未命名道具"
          )
        );
        const meta = [`ID ${item.id}`];
        const categoryText = catalogItemCategoryText(item);
        if (categoryText) {
          meta.push(categoryText);
        }
        const detailLabels = catalogItemMetaLabels(picker, item);
        if (detailLabels.length) {
          meta.push(detailLabels.join(" · "));
        }
        copy.appendChild(createNode("span", "", meta.join(" · ")));
        if (entity) {
          copy.appendChild(
            createNode("span", "selected-entity-note", "后端按模板创建独立实例")
          );
        }

        const qtyGroup = createNode("div", "selected-qty-group");
        const countInput = document.createElement("input");
        countInput.type = "number";
        countInput.min = "1";
        countInput.step = "1";
        countInput.inputMode = "numeric";
        countInput.value = String(item.count);
        countInput.setAttribute(
          "aria-label",
          `${item.name || "内容"}${entity ? "创建数量" : "数量"}`
        );
        const decrease = mobile ? createNode("button", "button button-quiet", "−1") : null;
        const increase = mobile ? createNode("button", "button button-quiet", "+1") : null;
        const updateQuantity = () => {
          if (mobile) {
            decrease.disabled = !(item.count > 1);
            increase.disabled = item.count === Number.MAX_SAFE_INTEGER;
          }
          picker.onChange();
          updateTotal();
        };
        const setQuantity = (value) => {
          item.count = value;
          countInput.value = String(value);
          countInput.setAttribute("aria-invalid", "false");
          updateQuantity();
        };
        const changeQuantity = (delta) => {
          const base = Number.isSafeInteger(item.count) && item.count > 0 ? item.count : 0;
          setQuantity(Math.max(1, Math.min(Number.MAX_SAFE_INTEGER, base + delta)));
        };
        countInput.addEventListener("input", () => {
          const value = Number(countInput.value);
          item.count =
            Number.isSafeInteger(value) && value > 0 ? value : Number.NaN;
          countInput.setAttribute(
            "aria-invalid",
            String(!Number.isSafeInteger(value) || value <= 0)
          );
          updateQuantity();
        });
        countInput.addEventListener("blur", () => {
          if (!Number.isSafeInteger(item.count) || item.count <= 0) {
            setQuantity(1);
          }
        });
        if (mobile) {
          const stepper = createNode("div", "selected-qty-stepper");
          decrease.type = "button";
          increase.type = "button";
          decrease.setAttribute("aria-label", `${item.name || "物品"}数量减 1`);
          increase.setAttribute("aria-label", `${item.name || "物品"}数量加 1`);
          decrease.disabled = !(item.count > 1);
          increase.disabled = item.count === Number.MAX_SAFE_INTEGER;
          decrease.addEventListener("click", () => changeQuantity(-1));
          increase.addEventListener("click", () => changeQuantity(1));
          stepper.append(decrease, countInput, increase);
          qtyGroup.appendChild(stepper);
        } else {
          qtyGroup.appendChild(countInput);
        }

        const deltas = entity ? [1] : [10, 100, 1000];
        if (!mobile || !entity) {
          const chips = createNode("div", "selected-qty-chips");
          deltas.forEach((delta) => {
            const chip = createNode("button", "qty-chip", `+${delta}`);
            chip.type = "button";
            chip.setAttribute("aria-label", `${item.name || "道具"}数量加 ${delta}`);
            chip.addEventListener("click", () => changeQuantity(delta));
            chips.appendChild(chip);
          });
          qtyGroup.appendChild(chips);
        }

        const removeButton = createNode(
          "button",
          "button button-quiet remove-item-button",
          "移除"
        );
        removeButton.type = "button";
        removeButton.setAttribute("aria-label", `移除${item.name || "道具"}`);
        removeButton.addEventListener("click", () => {
          picker.items = picker.items.filter((candidate) => candidate.id !== item.id);
          renderSelectedItems(picker);
          picker.onChange();
          if (picker.lastItems) {
            renderCatalogItems(picker, picker.lastItems);
          }
          focusQuietly(picker.search, { skipOnTouch: true });
        });

        row.appendChild(iconNode);
        row.appendChild(copy);
        row.appendChild(qtyGroup);
        row.appendChild(removeButton);
        frag.appendChild(row);
      });
      if (mobile) {
        frag.appendChild(clearAllButton);
      }
      picker.selected.replaceChildren(frag);
    });
  }

  function pickerPayload(picker) {
    if (!picker.items.length) {
      throw new Error("请至少添加一项内容。");
    }
    return picker.items.map((item) => {
      if (!Number.isSafeInteger(item.count) || item.count <= 0) {
        throw new Error("发放数量必须是大于 0 的整数。");
      }
      if (picker.prefix === "mail" && item.mailAllowed === false) {
        throw new Error(`“${item.name || item.id}”不能作为邮件附件。`);
      }
      return { id: item.id, count: item.count };
    });
  }

  function clearPicker(picker) {
    picker.items = [];
    picker.search.value = "";
    renderSelectedItems(picker);
    picker.onChange();
    if (picker.lastItems) {
      renderCatalogItems(picker, picker.lastItems);
    }
  }

  function readStoredJSON(key, fallback) {
    try {
      const raw = window.localStorage.getItem(key);
      if (!raw) {
        return fallback;
      }
      const parsed = JSON.parse(raw);
      return parsed !== null && parsed !== undefined ? parsed : fallback;
    } catch (_error) {
      return fallback;
    }
  }

  function writeStoredJSON(key, value) {
    try {
      window.localStorage.setItem(key, JSON.stringify(value));
    } catch (_error) {
      // Ignore restricted storage environments.
    }
  }

  function bindPickerDirectAdd(prefix) {
    const idInput = byId(`${prefix}-direct-id`);
    const countInput = byId(`${prefix}-direct-count`);
    const addButton = byId(`${prefix}-direct-add-button`);
    if (!idInput || !countInput || !addButton) {
      return;
    }
    const handleAdd = async () => {
      const picker = state.pickers.get(prefix);
      if (!picker) {
        return;
      }
      const itemId = normalizeItemId(idInput.value);
      const count = Number(countInput.value);
      if (itemId === null) {
        showToast("请输入有效的正整数物品/角色编号。", "error");
        idInput.focus();
        return;
      }
      if (!Number.isSafeInteger(count) || count <= 0) {
        showToast("数量必须是大于 0 的整数。", "error");
        countInput.focus();
        return;
      }
      setButtonBusy(addButton, true, "查找中…");
      try {
        const res = await requestJSON(`/api/catalog/items?q=${encodeURIComponent(String(itemId))}&limit=20`);
        const list = Array.isArray(res && res.items) ? res.items : [];
        const exact = list.find((entry) => normalizeItemId(entry && entry.id) === itemId);
        if (!exact) {
          showToast(`目录中未找到可发放编号 ${itemId}。`, "error");
          return;
        }
        const item = normalizeCatalogItem(exact, itemId);
        if (prefix === "mail" && !item.mailAllowed) {
          showToast(`“${item.name || itemId}”不能作为邮件附件，请用定向发奖。`, "error");
          return;
        }
        cacheItemMetadata(item);
        const existing = picker.items.find((entry) => entry.id === itemId);
        if (existing) {
          existing.count = Math.min(Number.MAX_SAFE_INTEGER, existing.count + count);
        } else {
          picker.items.push({ ...item, count });
        }
        renderSelectedItems(picker);
        picker.onChange();
        if (picker.lastItems) {
          renderCatalogItems(picker, picker.lastItems);
        }
        idInput.value = "";
        countInput.value = "1";
        focusQuietly(idInput, { skipOnTouch: true });
        showToast(`已加入 ${item.name || `ID ${itemId}`} × ${formatNumber(count)}`, "success");
      } catch (error) {
        showToast(apiErrorMessage(error), "error");
      } finally {
        setButtonBusy(addButton, false);
      }
    };
    addButton.addEventListener("click", () => {
      void handleAdd();
    });
    [idInput, countInput].forEach((input) => {
      input.addEventListener("keydown", (event) => {
        if (event.key === "Enter") {
          event.preventDefault();
          void handleAdd();
        }
      });
    });
  }

  function loadRewardPresets() {
    const raw = readStoredJSON("agf_gm_reward_presets", []);
    return Array.isArray(raw)
      ? raw.filter((entry) => entry && typeof entry.name === "string" && Array.isArray(entry.items) && entry.items.length > 0)
      : [];
  }

  function applyBundleToPicker(prefix, items, label) {
    const picker = state.pickers.get(prefix);
    if (!picker || !Array.isArray(items) || !items.length) {
      return;
    }
    let added = 0;
    let skipped = 0;
    items.forEach((raw) => {
      const id = normalizeItemId(raw && raw.id);
      const count = Number(raw && raw.count);
      if (id === null || !Number.isSafeInteger(count) || count <= 0) {
        return;
      }
      if (prefix === "mail" && raw.mailAllowed === false) {
        skipped += 1;
        return;
      }
      const existing = picker.items.find((entry) => entry.id === id);
      if (existing) {
        existing.count = Math.min(Number.MAX_SAFE_INTEGER, existing.count + count);
      } else {
        picker.items.push({
          ...normalizeCatalogItem(raw, id),
          count
        });
      }
      added += 1;
    });
    renderSelectedItems(picker);
    picker.onChange();
    if (picker.lastItems) {
      renderCatalogItems(picker, picker.lastItems);
    }
    const suffix = skipped > 0 ? `（跳过 ${skipped} 项不可作邮件附件的内容）` : "";
    showToast(`已载入“${label}”共 ${added} 项${suffix}`, "success");
  }

  function renderAllPresetBars() {
    const presets = loadRewardPresets();
    ["reward", "mail"].forEach((prefix) => {
      const bar = byId(`${prefix}-preset-chips`);
      if (!bar) {
        return;
      }
      clearNode(bar);
      bar.hidden = presets.length === 0;
      presets.forEach((preset, index) => {
        const pill = createNode("span", "preset-pill");
        const applyBtn = createNode(
          "button",
          "preset-pill-apply",
          `${preset.name} (${preset.items.length})`
        );
        applyBtn.type = "button";
        applyBtn.addEventListener("click", () => {
          applyBundleToPicker(prefix, preset.items, preset.name);
        });
        const delBtn = createNode("button", "preset-pill-del", "×");
        delBtn.type = "button";
        delBtn.setAttribute("aria-label", `删除常用包 ${preset.name}`);
        delBtn.addEventListener("click", () => {
          const next = loadRewardPresets().filter((_entry, i) => i !== index);
          writeStoredJSON("agf_gm_reward_presets", next);
          renderAllPresetBars();
          showToast(`已删除常用包“${preset.name}”`, "info");
        });
        pill.appendChild(applyBtn);
        pill.appendChild(delBtn);
        bar.appendChild(pill);
      });
    });
  }

  function updatePresetSaveFeedback() {
    const input = byId("preset-save-name-input");
    if (!input) {
      return false;
    }
    const name = input.value.trim().slice(0, 24);
    if (!name) {
      setFeedback("preset-save-feedback", "请输入常用包名称。", "error");
      return false;
    }
    const presets = loadRewardPresets();
    const isOverwrite = presets.some((entry) => entry.name === name);
    if (isOverwrite) {
      setFeedback(
        "preset-save-feedback",
        `已存在同名常用包“${name}”，保存将覆盖原有条目。`,
        "info"
      );
      return true;
    }
    if (presets.length >= 8) {
      setFeedback(
        "preset-save-feedback",
        "常用包最多保存 8 组；可输入已有名称覆盖，或先删除旧的常用包。",
        "error"
      );
      return false;
    }
    setFeedback("preset-save-feedback", "");
    return true;
  }

  function saveCurrentPickerAsPreset(prefix) {
    const picker = state.pickers.get(prefix);
    if (!picker || !picker.items.length) {
      showToast("请先在清单中添加至少一项道具，再保存为常用包。", "error");
      return;
    }
    const presets = loadRewardPresets();
    const items = picker.items.map((entry) => ({
      id: entry.id,
      name: entry.name || "",
      iconUrl: entry.iconUrl || "",
      quality: entry.quality || 1,
      category: entry.category || "",
      categoryName: entry.categoryName || "",
      subcategory: entry.subcategory || "",
      subcategoryName: entry.subcategoryName || "",
      mailAllowed: entry.mailAllowed !== false,
      count: Number.isSafeInteger(entry.count) && entry.count > 0 ? entry.count : 1
    }));
    state.presetSaveContext = { prefix, items };

    const titleNode = byId("preset-save-dialog-title");
    if (titleNode) {
      titleNode.textContent =
        prefix === "mail" ? "存为常用包（邮件附件）" : "存为常用包（定向发奖）";
    }
    const countNode = byId("preset-save-count");
    if (countNode) {
      countNode.textContent = `${items.length} 项`;
    }
    const summaryList = byId("preset-save-summary");
    if (summaryList) {
      clearNode(summaryList);
      items.forEach((entry) => {
        const cachedMeta = state.itemIconCache.get(String(entry.id));
        const li = createNode("li", "preset-preview-item");
        li.appendChild(
          renderItemIcon({
            iconUrl: entry.iconUrl || (cachedMeta && cachedMeta.iconUrl) || "",
            id: entry.id,
            quality: entry.quality || (cachedMeta && cachedMeta.quality) || 1,
            category: entry.category || (cachedMeta && cachedMeta.category) || "item",
            size: "sm"
          })
        );
        const main = createNode("span", "preset-preview-main");
        main.appendChild(
          createNode(
            "span",
            "preset-preview-name",
            entry.name || `道具 #${entry.id}`
          )
        );
        main.appendChild(
          createNode("span", "preset-preview-id mono", `ID ${entry.id}`)
        );
        li.appendChild(main);
        li.appendChild(
          createNode(
            "span",
            "preset-preview-count mono",
            `×${formatNumber(entry.count)}`
          )
        );
        summaryList.appendChild(li);
      });
    }

    const defaultName = (
      items.length === 1
        ? `${items[0].name || `ID ${items[0].id}`}×${items[0].count}`
        : `测试包 ${presets.length + 1}`
    )
      .trim()
      .slice(0, 24);
    const input = byId("preset-save-name-input");
    input.value = defaultName;
    updatePresetSaveFeedback();

    const dialog = byId("preset-save-dialog");
    if (!dialog.open) {
      dialog.showModal();
    }
    window.setTimeout(() => {
      input.focus();
      input.select();
    }, 0);
  }

  function confirmPresetSaveDialog() {
    const input = byId("preset-save-name-input");
    const name = input.value.trim().slice(0, 24);
    if (!name) {
      setFeedback("preset-save-feedback", "请输入常用包名称（不能为空白）。", "error");
      input.focus();
      return;
    }
    const context = state.presetSaveContext;
    if (!context || !Array.isArray(context.items) || !context.items.length) {
      byId("preset-save-dialog").close("cancel");
      return;
    }
    const presets = loadRewardPresets();
    const isOverwrite = presets.some((entry) => entry.name === name);
    if (!isOverwrite && presets.length >= 8) {
      setFeedback(
        "preset-save-feedback",
        "常用包最多保存 8 组；可输入已有名称覆盖，或先删除旧的常用包。",
        "error"
      );
      input.focus();
      return;
    }
    const next = presets.filter((entry) => entry.name !== name);
    next.push({ name, items: context.items });
    writeStoredJSON("agf_gm_reward_presets", next);
    renderAllPresetBars();
    byId("preset-save-dialog").close("confirmed");
    showToast(
      isOverwrite ? `已覆盖更新常用包“${name}”` : `已保存常用包“${name}”`,
      "success"
    );
  }

  function bindPresetSaveDialogEvents() {
    const form = byId("preset-save-form");
    const input = byId("preset-save-name-input");
    const cancelBtn = byId("preset-save-cancel");
    const confirmBtn = byId("preset-save-confirm");
    const dialog = byId("preset-save-dialog");
    if (!form || !input || !cancelBtn || !confirmBtn || !dialog) {
      return;
    }
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      confirmPresetSaveDialog();
    });
    input.addEventListener("input", updatePresetSaveFeedback);
    cancelBtn.addEventListener("click", () => {
      dialog.close("cancel");
    });
    dialog.addEventListener("close", () => {
      state.presetSaveContext = null;
      input.value = "";
      const countNode = byId("preset-save-count");
      if (countNode) {
        countNode.textContent = "0 项";
      }
      const summaryList = byId("preset-save-summary");
      if (summaryList) {
        clearNode(summaryList);
      }
      setFeedback("preset-save-feedback", "");
    });
  }

  function updateReuseLastRewardButton() {
    const btn = byId("reward-reuse-last-button");
    if (!btn) {
      return;
    }
    const last = readStoredJSON("agf_gm_last_reward", null);
    const hasItems = Boolean(last && Array.isArray(last.items) && last.items.length > 0);
    btn.hidden = !hasItems;
    if (hasItems) {
      btn.textContent = `复用上次发放 (${last.items.length} 项)`;
    }
  }

  function bindRewardEvents() {
    byId("reward-form").addEventListener("submit", (event) => {
      event.preventDefault();
      void startRewardSubmission();
    });
    byId("retry-reward-button").addEventListener("click", () => {
      if (state.rewardPending) {
        void submitRewardRequest(state.rewardPending);
      }
    });
    bindPickerDirectAdd("reward");
    bindPickerDirectAdd("mail");
    bindPresetSaveDialogEvents();
    const saveRewardPreset = byId("reward-save-preset-button");
    if (saveRewardPreset) {
      saveRewardPreset.addEventListener("click", () => saveCurrentPickerAsPreset("reward"));
    }
    const saveMailPreset = byId("mail-save-preset-button");
    if (saveMailPreset) {
      saveMailPreset.addEventListener("click", () => saveCurrentPickerAsPreset("mail"));
    }
    const reuseBtn = byId("reward-reuse-last-button");
    if (reuseBtn) {
      reuseBtn.addEventListener("click", () => {
        const last = readStoredJSON("agf_gm_last_reward", null);
        if (!last || !Array.isArray(last.items) || !last.items.length) {
          return;
        }
        applyBundleToPicker("reward", last.items, "上次发放");
        if (last.reason && !byId("reward-reason").value.trim()) {
          byId("reward-reason").value = String(last.reason);
        }
      });
    }
    renderAllPresetBars();
    updateReuseLastRewardButton();
    updateRewardTarget();
  }

  function updateRewardTarget() {
    const target = byId("reward-target");
    const player = state.selectedPlayer;
    if (player && isValidUid(Number(player.uid))) {
      target.textContent = `UID ${player.uid} · ${
        hasDisplayValue(player.nickname) ? player.nickname : "未命名玩家"
      }`;
    } else {
      target.textContent = "尚未选择玩家";
    }
    updateRewardSubmitState();
  }

  function updateRewardSubmitState() {
    const button = byId("reward-submit-button");
    if (!button) {
      return;
    }
    button.disabled =
      state.rewardSubmitting ||
      !state.selectedPlayer ||
      !isValidUid(Number(state.selectedPlayer.uid));
    byId("retry-reward-button").disabled = state.rewardSubmitting;
  }

  async function startRewardSubmission() {
    if (!state.selectedPlayer) {
      setFeedback("reward-feedback", "请先从玩家列表选择玩家。", "error");
      return;
    }

    let reason = byId("reward-reason").value.trim();
    if (!reason && isPlayerMode()) {
      reason = "桌面端发奖";
    }
    if (!reason) {
      setFeedback("reward-feedback", "请填写发奖原因。", "error");
      byId("reward-reason").focus();
      return;
    }

    let items;
    try {
      items = pickerPayload(state.pickers.get("reward"));
    } catch (error) {
      setFeedback("reward-feedback", apiErrorMessage(error), "error");
      return;
    }

    const basePayload = {
      uid: Number(state.selectedPlayer.uid),
      items,
      reason
    };
    await submitRewardPayload(basePayload);
  }

  async function submitRewardPayload(basePayload) {
    let request;
    try {
      request = prepareIdempotentRequest("reward", basePayload);
    } catch (error) {
      setFeedback("reward-feedback", apiErrorMessage(error), "error");
      return;
    }
    await submitRewardRequest(request);
  }

  async function submitRewardRequest(request) {
    if (state.rewardSubmitting) {
      return;
    }
    const picker = state.pickers.get("reward");
    const selectedItems = picker.items.map((item) => ({ ...item }));
    state.rewardSubmitting = true;
    updateRewardSubmitState();
    setFeedback(
      "reward-feedback",
      isPlayerMode() ? "正在发放奖励…" : `正在提交奖励请求，requestId ${request.requestId}。`,
      "info"
    );
    try {
      const response = await requestJSON("/api/rewards/grant", {
        method: "POST",
        body: request.body
      });
      const entityFeedback = describeRewardEntities(
        selectedItems,
        response && response.entities
      );
      const deliveryFeedback = describeRewardDelivery(response && response.delivery);
      if (response && response.accepted === false) {
        throw new Error("后台未接受奖励请求。");
      }
      const accepted = response && response.accepted;
      const acceptanceText =
        accepted === true
          ? (isPlayerMode() ? "奖励已发放" : "后台已接受奖励请求")
          : hasDisplayValue(accepted)
            ? `后台回执状态：${displayValue(accepted)}`
            : "后台已返回奖励请求结果";
      state.rewardPending = null;
      setHidden("reward-pending", true);
      setFeedback(
        "reward-feedback",
        [
          isPlayerMode() ? `${acceptanceText}。` : `${acceptanceText}，requestId ${request.requestId}。`,
          entityFeedback,
          deliveryFeedback
        ]
          .filter(Boolean)
          .join(" "),
        "success"
      );
      showToast(`${acceptanceText}。`, "success");
      if (picker && picker.items.length > 0) {
        writeStoredJSON("agf_gm_last_reward", {
          reason: request.body && request.body.reason ? String(request.body.reason) : "",
          items: picker.items.map((entry) => ({
            id: entry.id,
            name: entry.name || "",
            iconUrl: entry.iconUrl || "",
            quality: entry.quality || 1,
            category: entry.category || "",
            categoryName: entry.categoryName || "",
            subcategory: entry.subcategory || "",
            subcategoryName: entry.subcategoryName || "",
            mailAllowed: entry.mailAllowed !== false,
            count: Number.isSafeInteger(entry.count) && entry.count > 0 ? entry.count : 1
          }))
        });
        updateReuseLastRewardButton();
      }
      clearPicker(picker);
      byId("reward-reason").value = "";
      if (state.selectedPlayer) {
        await loadPlayer(state.selectedPlayer.uid, { quiet: true });
      }
    } catch (error) {
      state.rewardPending = request;
      renderRewardPending();
      setFeedback(
        "reward-feedback",
        `${apiErrorMessage(error)} 失败请求号已保留，重试会沿用同一 requestId。`,
        "error"
      );
      showToast(apiErrorMessage(error), "error");
    } finally {
      state.rewardSubmitting = false;
      updateRewardSubmitState();
    }
  }

  function describeRewardDelivery(delivery) {
    if (!delivery || typeof delivery !== "object") {
      return "";
    }
    const messages = {
      sent: `已向 ${formatNumber(delivery.sent)} 个在线连接发送资产更新。`,
      partial: `在线更新已发送 ${formatNumber(delivery.sent)} 路，排队 ${formatNumber(delivery.pending)} 路，失败 ${formatNumber(delivery.failed)} 路。`,
      pending: "在线更新已排队，正在等待连接发送。",
      failed: "奖励请求已完成，在线更新发送失败。",
      skipped: "当前在线连接无需重复发送更新。",
      offline: "当前没有可用在线连接，下次登录时读取已发放奖励。",
      unavailable: "在线更新通道暂不可用。"
    };
    return messages[delivery.state] || "在线更新状态未知。";
  }

  function describeRewardEntities(selectedItems, rawEntities) {
    const selectedEntityKinds = new Set(
      selectedItems
        .filter(isEntityCatalogItem)
        .map((item) =>
          item.category === "girl" || item.kind === "girl"
            ? "girl"
            : "equipment"
        )
    );
    if (!selectedEntityKinds.size) {
      return "";
    }
    if (!Array.isArray(rawEntities)) {
      return "服务端未返回战姬/装备实例明细，请核对玩家资产。";
    }

    const namesByTemplate = new Map();
    selectedItems.forEach((item) => {
      namesByTemplate.set(String(item.id), item.name || `模板 ${item.id}`);
    });
    const totals = {
      girl: 0,
      equipment: 0
    };
    const instancesByTemplate = {
      girl: new Map(),
      equipment: new Map()
    };
    rawEntities.forEach((entity) => {
      if (!entity || (entity.kind !== "girl" && entity.kind !== "equipment")) {
        return;
      }
      const kind = entity.kind;
      totals[kind] += 1;
      const templateId = String(entity.templateId);
      instancesByTemplate[kind].set(
        templateId,
        (instancesByTemplate[kind].get(templateId) || 0) + 1
      );
    });

    const parts = [];
    [
      ["girl", "战姬", "名"],
      ["equipment", "装备", "件"]
    ].forEach(([kind, label, unit]) => {
      if (!selectedEntityKinds.has(kind) && totals[kind] === 0) {
        return;
      }
      const items = Array.from(instancesByTemplate[kind].entries())
        .map(([templateId, count]) => {
          const name =
            namesByTemplate.get(templateId) || `模板 ${templateId}`;
          return `${name} ×${count}`;
        })
        .join("、");
      parts.push(
        `${label} ${totals[kind]} ${unit}${items ? `（${items}）` : ""}`
      );
    });
    return `实际创建 ${parts.join("；")}。`;
  }

  function renderRewardPending() {
    const pending = state.rewardPending;
    if (!pending) {
      setHidden("reward-pending", true);
      return;
    }
    byId("reward-pending-text").textContent =
      `上次奖励请求失败 · UID ${pending.body.uid} · requestId ${pending.requestId}`;
    setHidden("reward-pending", false);
  }

  function bindMailEvents() {
    byId("mail-jump-catalog-button").addEventListener("click", () => {
      const catalog = byId("mail-item-catalog");
      catalog.scrollIntoView({ block: "start", inline: "nearest" });
      focusQuietly(catalog);
    });
    byId("mail-target-single").addEventListener("change", updateMailTargetUi);
    byId("mail-target-all").addEventListener("change", updateMailTargetUi);
    byId("mail-form").addEventListener("submit", (event) => {
      event.preventDefault();
      void startMailSubmission();
    });
    byId("retry-mail-button").addEventListener("click", () => {
      const pending = state.mailPending;
      if (!pending) {
        return;
      }
      if (pending.body.all) {
        openAllMailDialog(pending);
      } else {
        void submitMailRequest(pending);
      }
    });

    byId("all-mail-confirm-input").addEventListener("input", () => {
      const valid =
        byId("all-mail-confirm-input").value === ALL_MAIL_CONFIRM;
      byId("all-mail-confirm-button").disabled = !valid;
      setFeedback(
        "all-mail-confirm-feedback",
        valid ? "" : "确认词必须完全匹配。"
      );
    });
    byId("all-mail-confirm-input").addEventListener("keydown", (event) => {
      if (
        event.key === "Enter" &&
        !byId("all-mail-confirm-button").disabled
      ) {
        event.preventDefault();
        confirmAllMailDialog();
      }
    });
    byId("all-mail-confirm-button").addEventListener("click", confirmAllMailDialog);
    byId("all-mail-cancel-button").addEventListener("click", () => {
      byId("all-mail-dialog").close("cancel");
    });
    byId("all-mail-dialog").addEventListener("close", () => {
      state.mailDialogRequest = null;
      byId("all-mail-confirm-input").value = "";
      byId("all-mail-confirm-button").disabled = true;
      setFeedback("all-mail-confirm-feedback", "");
    });
    const fillSelectedUidBtn = byId("mail-fill-selected-uid");
    if (fillSelectedUidBtn) {
      fillSelectedUidBtn.addEventListener("click", () => {
        const uid = selectedPlayerUid();
        if (uid === null) {
          return;
        }
        byId("mail-target-single").checked = true;
        updateMailTargetUi();
        byId("mail-uid").value = String(uid);
        byId("mail-uid").focus();
      });
    }
    const retroModeSelect = byId("mail-retroactive-mode");
    if (retroModeSelect) {
      retroModeSelect.addEventListener("change", updateMailRetroactiveUi);
    }
    document.querySelectorAll("[data-mail-template]").forEach((btn) => {
      btn.addEventListener("click", () => {
        applyBuiltInMailTemplate(btn.dataset.mailTemplate);
      });
    });
    updateMailTargetUi();
  }

  function updateMailRetroactiveUi() {
    const modeNode = byId("mail-retroactive-mode");
    const customWrap = byId("mail-retroactive-days-wrap");
    if (!modeNode || !customWrap) {
      return;
    }
    customWrap.hidden = modeNode.value !== "custom";
  }

  function applyBuiltInMailTemplate(key) {
    const templates = {
      stamina: {
        name: "体力补给包",
        title: "能源补给礼包",
        body: "指挥官您好，感谢您的持续作战！请查收本份能源与资金补给物资。",
        reason: "体力补给包",
        items: [
          { id: 1009, count: 300, name: "能源", category: "currency", mailAllowed: true },
          { id: 1001, count: 50000, name: "资金", category: "currency", mailAllowed: true }
        ]
      },
      maintenance: {
        name: "常规维护补偿",
        title: "服务器维护补偿",
        body: "指挥官您好，本次服务器维护已完成。感谢您的耐心等待，请查收以下维护补偿。",
        reason: "常规维护补偿",
        items: [
          { id: 1002, count: 600, name: "锻素结晶", category: "currency", mailAllowed: true },
          { id: 1009, count: 120, name: "能源", category: "currency", mailAllowed: true },
          { id: 1001, count: 100000, name: "资金", category: "currency", mailAllowed: true }
        ]
      },
      recruit: {
        name: "招募测试包",
        title: "招募测试补给包",
        body: "指挥官您好，请查收本次招募测试资源包，祝您招募顺利！",
        reason: "招募测试包",
        items: [
          { id: 1020, count: 10, name: "特殊任用许可", category: "currency", mailAllowed: true },
          { id: 1018, count: 10, name: "常规任用许可", category: "currency", mailAllowed: true },
          { id: 1002, count: 1800, name: "锻素结晶", category: "currency", mailAllowed: true }
        ]
      }
    };
    const tpl = templates[key];
    if (!tpl) {
      return;
    }
    byId("mail-title").value = tpl.title;
    byId("mail-body").value = tpl.body;
    byId("mail-reason").value = tpl.reason;
    const picker = state.pickers.get("mail");
    if (picker) {
      clearPicker(picker);
    }
    applyBundleToPicker("mail", tpl.items, tpl.name);
  }

  function updateMailFillSelectedButton() {
    const button = byId("mail-fill-selected-uid");
    if (!button) {
      return;
    }
    const uid = selectedPlayerUid();
    if (uid === null) {
      button.hidden = true;
      return;
    }
    button.hidden = false;
    button.textContent = `填入当前玩家（UID ${uid}）`;
  }

  function updateMailTargetUi() {
    const all = byId("mail-target-all").checked;
    setHidden("mail-uid-field", all);
    setHidden("mail-retroactive-group", !all);
    byId("mail-uid").disabled = all;
    byId("mail-submit-button").textContent = all ? "准备全服发送" : "准备发送";
    updateMailFillSelectedButton();
    updateMailRetroactiveUi();

    if (!all && !byId("mail-uid").value && state.selectedPlayer) {
      byId("mail-uid").value = String(state.selectedPlayer.uid);
    }
  }

  async function startMailSubmission() {
    let basePayload;
    try {
      basePayload = buildMailPayload();
    } catch (error) {
      setFeedback("mail-feedback", apiErrorMessage(error), "error");
      return;
    }

    let request;
    try {
      request = prepareIdempotentRequest("mail", basePayload);
    } catch (error) {
      setFeedback("mail-feedback", apiErrorMessage(error), "error");
      return;
    }

    if (request.body.all) {
      openAllMailDialog(request);
    } else {
      await submitMailRequest(request);
    }
  }

  function buildMailPayload() {
    const all = byId("mail-target-all").checked;
    let uid = 0;
    if (!all) {
      uid = Number(byId("mail-uid").value);
      if (!isValidUid(uid)) {
        throw new Error("单人邮件需要有效玩家 UID。");
      }
    }

    const title = byId("mail-title").value.trim();
    const body = byId("mail-body").value.trim();
    let reason = byId("mail-reason").value.trim();
    if (!reason && isPlayerMode()) {
      reason = "桌面端发信";
    }
    const expiresDays = Number(byId("mail-expires-days").value);
    if (!title) {
      throw new Error("请填写邮件标题。");
    }
    if (!body) {
      throw new Error("请填写邮件正文。");
    }
    if (!Number.isSafeInteger(expiresDays) || expiresDays < 1) {
      throw new Error("邮件有效期必须是大于 0 的整数天数。");
    }
    if (!reason) {
      throw new Error("请填写操作原因。");
    }

    const picker = state.pickers.get("mail");
    let items = [];
    if (picker.items.length) {
      items = pickerPayload(picker);
    }

    const payload = {
      uid,
      all,
      title,
      body,
      items,
      reason,
      expiresDays,
      confirm: all ? ALL_MAIL_CONFIRM : ""
    };
    if (all) {
      const modeNode = byId("mail-retroactive-mode");
      const mode = modeNode ? modeNode.value : "default";
      if (mode === "none") {
        payload.disableRetroactive = true;
      } else if (mode === "match_expire") {
        payload.retroactiveDays = expiresDays;
      } else if (mode === "custom") {
        const customDays = Number(byId("mail-retroactive-days").value);
        if (!Number.isSafeInteger(customDays) || customDays < 1 || customDays > 3650) {
          throw new Error("自定义追溯天数必须是 1 至 3650 之间的整数。");
        }
        payload.retroactiveDays = Math.min(customDays, expiresDays);
      }
      const noteNode = byId("mail-campaign-note");
      const note = noteNode ? noteNode.value.trim() : "";
      if (note) {
        payload.campaignNote = note;
      }
    }
    return payload;
  }

  function describeMailRetroactivePolicy(body) {
    if (!body || !body.all) {
      return "—";
    }
    if (body.disableRetroactive) {
      return "仅当前玩家（不向新玩家补发）";
    }
    if (Number.isSafeInteger(body.retroactiveDays) && body.retroactiveDays > 0) {
      return `${body.retroactiveDays} 天内新玩家自动补发`;
    }
    const capped = Math.min(30, Number(body.expiresDays) || 30);
    return `默认 ${capped} 天内新玩家自动补发`;
  }

  function openAllMailDialog(request) {
    state.mailDialogRequest = request;
    byId("confirm-mail-title").textContent = displayValue(request.body.title);
    byId("confirm-mail-items").textContent = String(request.body.items.length);
    byId("confirm-mail-expires").textContent = `${request.body.expiresDays} 天`;
    const retroNode = byId("confirm-mail-retroactive");
    if (retroNode) {
      retroNode.textContent = describeMailRetroactivePolicy(request.body);
    }
    byId("confirm-mail-reason").textContent = displayValue(request.body.reason);
    byId("all-mail-confirm-input").value = "";
    byId("all-mail-confirm-button").disabled = true;
    setFeedback("all-mail-confirm-feedback", "");
    const dialog = byId("all-mail-dialog");
    if (!dialog.open) {
      dialog.showModal();
    }
    window.setTimeout(() => byId("all-mail-confirm-input").focus(), 0);
  }

  function confirmAllMailDialog() {
    const input = byId("all-mail-confirm-input");
    if (input.value !== ALL_MAIL_CONFIRM) {
      setFeedback(
        "all-mail-confirm-feedback",
        `请输入完整确认词“${ALL_MAIL_CONFIRM}”。`,
        "error"
      );
      input.focus();
      return;
    }

    const request = state.mailDialogRequest;
    if (!request || !request.body.all || request.body.confirm !== ALL_MAIL_CONFIRM) {
      setFeedback(
        "all-mail-confirm-feedback",
        "全服邮件确认数据无效，请返回表单重新准备。",
        "error"
      );
      return;
    }
    byId("all-mail-dialog").close("confirmed");
    void submitMailRequest(request);
  }

  async function submitMailRequest(request) {
    if (state.mailSubmitting) {
      return;
    }
    state.mailSubmitting = true;
    byId("mail-submit-button").disabled = true;
    byId("retry-mail-button").disabled = true;
    setFeedback(
      "mail-feedback",
      isPlayerMode()
        ? "正在发送邮件…"
        : `正在提交${request.body.all ? "全服" : "单人"}邮件，requestId ${request.requestId}。`,
      "info"
    );
    try {
      const res = await requestJSON("/api/mail/send", {
        method: "POST",
        body: request.body
      });
      state.mailPending = null;
      setHidden("mail-pending", true);
      const campaignPart = res && res.campaignId ? ` · 活动ID ${res.campaignId}` : "";
      setFeedback(
        "mail-feedback",
        isPlayerMode()
          ? `邮件已发送（${formatNumber(res && res.recipients)} 人）。`
          : `${request.body.all ? "全服" : "单人"}邮件已投递（收件人数 ${formatNumber(res && res.recipients)}）${campaignPart}，requestId ${request.requestId}。`,
        "success"
      );
      showToast(
        request.body.all ? "全服邮件发送成功。" : "单人邮件发送成功。",
        "success"
      );
      byId("mail-form").reset();
      clearPicker(state.pickers.get("mail"));
      updateMailTargetUi();
      if (request.body.all) {
        void loadMailCampaigns({ quiet: true });
      }
    } catch (error) {
      state.mailPending = request;
      renderMailPending();
      setFeedback(
        "mail-feedback",
        `${apiErrorMessage(error)} 失败请求号已保留，重试会沿用同一 requestId。`,
        "error"
      );
      showToast(apiErrorMessage(error), "error");
    } finally {
      state.mailSubmitting = false;
      byId("mail-submit-button").disabled = false;
      byId("retry-mail-button").disabled = false;
    }
  }

  function renderMailPending() {
    const pending = state.mailPending;
    if (!pending) {
      setHidden("mail-pending", true);
      return;
    }
    byId("mail-pending-text").textContent =
      `上次${pending.body.all ? "全服" : "单人"}邮件请求失败 · requestId ${pending.requestId}`;
    setHidden("mail-pending", false);
  }

  function prepareIdempotentRequest(kind, basePayload) {
    const pending =
      kind === "reward"
        ? state.rewardPending
        : kind === "equip"
          ? state.equipGrantPending
          : state.mailPending;
    const fingerprint = JSON.stringify(basePayload);
    const requestId =
      pending && pending.fingerprint === fingerprint
        ? pending.requestId
        : generateRequestId();
    return {
      fingerprint,
      requestId,
      body: {
        ...basePayload,
        requestId
      }
    };
  }

  function generateRequestId() {
    if (
      !globalThis.crypto ||
      typeof globalThis.crypto.randomUUID !== "function"
    ) {
      throw new Error("当前浏览器不支持安全 requestId 生成。");
    }
    return globalThis.crypto.randomUUID();
  }

  function bindOperationsEvents() {
    byId("refresh-operations-button").addEventListener("click", () => {
      void loadOperations();
    });
    byId("open-all-pools-button").addEventListener("click", () => {
      void openAllOperations("pools");
    });
    byId("close-all-pools-button").addEventListener("click", () => {
      void closeAllOperations("pools");
    });
    byId("open-all-activities-button").addEventListener("click", () => {
      void openAllOperations("activities");
    });
    byId("close-all-activities-button").addEventListener("click", () => {
      void closeAllOperations("activities");
    });

    document.querySelectorAll("[data-operations-view]").forEach((button) => {
      button.addEventListener("click", () => {
        setOperationsView(button.dataset.operationsView);
      });
    });

    byId("operations-search").addEventListener("input", (event) => {
      state.operationsSearch = event.currentTarget.value;
      renderOperations();
    });

    byId("operations-status-filter").addEventListener("change", (event) => {
      state.operationsStatus = event.currentTarget.value;
      renderOperations();
    });

    const sortSelect = byId("operations-sort");
    if (sortSelect) {
      sortSelect.addEventListener("change", (event) => {
        state.operationsSort = event.currentTarget.value || "status";
        renderOperations();
      });
    }

    byId("operations-clear-filters").addEventListener("click", () => {
      state.operationsSearch = "";
      state.operationsStatus = "all";
      state.operationsSort = "status";
      byId("operations-search").value = "";
      byId("operations-status-filter").value = "all";
      if (sortSelect) {
        sortSelect.value = "status";
      }
      renderOperations();
      byId("operations-search").focus();
    });
    byId("operation-schedule-cancel").addEventListener("click", () => {
      byId("operation-schedule-dialog").close("cancel");
    });
    byId("operation-schedule-save").addEventListener("click", () => {
      void saveOperationScheduleDialog();
    });
    byId("worldboss-restore-auto-button").addEventListener("click", () => {
      void restoreWorldBossAutoRotation();
    });
    const fpSyncBtn = byId("fleetplan-sync-supply-button");
    if (fpSyncBtn) {
      fpSyncBtn.addEventListener("click", () => {
        void submitFleetPlanOperation(
          { action: "sync_supply", reason: "GM 一键同步限时补给为自动跟随" },
          "fleetplan:sync-supply",
          "已将限时补给同步为自动跟随当前舰队计划奖励货币。"
        );
      });
    }
    const fpRestoreBtn = byId("fleetplan-restore-auto-button");
    if (fpRestoreBtn) {
      fpRestoreBtn.addEventListener("click", () => {
        void submitFleetPlanOperation(
          { action: "restore_auto", reason: "GM 恢复舰队计划与限时补给默认配置" },
          "fleetplan:restore-auto",
          "已恢复舰队计划与限时补给默认配置。"
        );
      });
    }
    const fpCloseBtn = byId("fleetplan-close-plan-button");
    if (fpCloseBtn) {
      fpCloseBtn.addEventListener("click", () => {
        void submitFleetPlanOperation(
          { action: "close_plan", reason: "GM 手动关闭舰队计划" },
          "fleetplan:close-plan",
          "已关闭舰队计划。"
        );
      });
    }
    const fpSupplyApplyBtn = byId("fleetplan-supply-apply-button");
    if (fpSupplyApplyBtn) {
      fpSupplyApplyBtn.addEventListener("click", () => {
        const select = byId("fleetplan-supply-select");
        const cid = Number(select && select.value) || 0;
        void submitFleetPlanOperation(
          {
            updateSupply: true,
            supplyCurrencyId: cid,
            reason: cid === 0 ? "GM 将限时补给设为自动跟随" : `GM 切换限时补给货币期至 ${cid}`
          },
          "fleetplan:supply-save",
          cid === 0 ? "已将限时补给设为自动跟随。" : `已切换限时补给货币期至 #${cid}。`
        );
      });
    }
    const fpSearchInput = byId("fleetplan-search-input");
    if (fpSearchInput) {
      fpSearchInput.addEventListener("input", (event) => {
        state.fleetPlanSearch = event.currentTarget.value || "";
        renderFleetPlanConsole();
      });
    }
    const fpTierFilter = byId("fleetplan-tier-filter");
    if (fpTierFilter) {
      fpTierFilter.addEventListener("change", (event) => {
        state.fleetPlanTierFilter = event.currentTarget.value || "all";
        renderFleetPlanConsole();
      });
    }
    const rtaRestoreBtn = byId("rta-restore-auto-button");
    if (rtaRestoreBtn) {
      rtaRestoreBtn.addEventListener("click", () => {
        void submitRTAOperation(
          { action: "restore_auto", reason: "GM 恢复 RTA 默认自动模式" },
          "rta:restore-auto",
          "已恢复 RTA 默认自动模式（最新赛季、长期开放、无全局禁选）。"
        );
      });
    }
    const rtaCloseBtn = byId("rta-close-button");
    if (rtaCloseBtn) {
      rtaCloseBtn.addEventListener("click", () => {
        void submitRTAOperation(
          { action: "close_rta", reason: "GM 手动关闭 RTA 匹配" },
          "rta:close",
          "已关闭 RTA 匹配入口。"
        );
      });
    }
    const rtaClearBansBtn = byId("rta-clear-bans-button");
    if (rtaClearBansBtn) {
      rtaClearBansBtn.addEventListener("click", () => {
        void submitRTAOperation(
          { action: "clear_bans", reason: "GM 清空 RTA 全局禁用战姬" },
          "rta:clear-bans",
          "已清空 RTA 全局禁用战姬列表。"
        );
      });
    }
    const rtaPresetForever = byId("rta-preset-forever");
    if (rtaPresetForever) {
      rtaPresetForever.addEventListener("click", () => {
        applyRTADurationPreset(0);
      });
    }
    const rtaPreset7d = byId("rta-preset-7d");
    if (rtaPreset7d) {
      rtaPreset7d.addEventListener("click", () => {
        applyRTADurationPreset(7);
      });
    }
    const rtaPreset14d = byId("rta-preset-14d");
    if (rtaPreset14d) {
      rtaPreset14d.addEventListener("click", () => {
        applyRTADurationPreset(14);
      });
    }
    const rtaPreset30d = byId("rta-preset-30d");
    if (rtaPreset30d) {
      rtaPreset30d.addEventListener("click", () => {
        applyRTADurationPreset(30);
      });
    }
    const rtaSaveScheduleBtn = byId("rta-save-schedule-button");
    if (rtaSaveScheduleBtn) {
      rtaSaveScheduleBtn.addEventListener("click", () => {
        let startAt = null;
        let endAt = null;
        try {
          const rawStart = byId("rta-start-input") ? byId("rta-start-input").value : "";
          const rawEnd = byId("rta-end-input") ? byId("rta-end-input").value : "";
          startAt = beijingLocalToISOString(rawStart);
          endAt = beijingLocalToISOString(rawEnd);
        } catch (error) {
          const msg = apiErrorMessage(error);
          setFeedback("operations-feedback", msg, "error");
          showToast(msg, "error");
          return;
        }
        if (startAt && endAt && Date.parse(endAt) <= Date.parse(startAt)) {
          setFeedback("operations-feedback", "RTA 结束时间必须晚于开始时间。", "error");
          showToast("RTA 结束时间必须晚于开始时间。", "error");
          return;
        }
        const seasonSelect = byId("rta-season-select");
        const seasonId = Number(seasonSelect && seasonSelect.value) || 0;
        const resetScore = Boolean(
          byId("rta-reset-score-checkbox") && byId("rta-reset-score-checkbox").checked
        );
        void submitRTAOperation(
          {
            action: "save",
            updateSchedule: true,
            seasonId,
            enabled: true,
            startAt,
            endAt,
            resetScore,
            reason:
              seasonId > 0
                ? `GM 配置 RTA 第 ${seasonId} 赛季及开放排期`
                : "GM 配置 RTA 开放排期（自动赛季）"
          },
          "rta:save-schedule",
          "已保存 RTA 赛季与开放排期。"
        );
      });
    }
    const rtaBanResetDraftBtn = byId("rta-ban-reset-draft-button");
    if (rtaBanResetDraftBtn) {
      rtaBanResetDraftBtn.addEventListener("click", () => {
        const saved =
          state.rtaCatalog &&
          state.rtaCatalog.active &&
          Array.isArray(state.rtaCatalog.active.banList)
            ? state.rtaCatalog.active.banList.slice()
            : [];
        state.rtaDraftBanIds = saved;
        renderRTABanEditor();
      });
    }
    const rtaBanClearDraftBtn = byId("rta-ban-clear-draft-button");
    if (rtaBanClearDraftBtn) {
      rtaBanClearDraftBtn.addEventListener("click", () => {
        state.rtaDraftBanIds = [];
        renderRTABanEditor();
      });
    }
    const rtaSaveBansBtn = byId("rta-save-bans-button");
    if (rtaSaveBansBtn) {
      rtaSaveBansBtn.addEventListener("click", () => {
        const banList = state.rtaDraftBanIds.slice().sort((a, b) => a - b);
        void submitRTAOperation(
          {
            action: "save",
            updateBanList: true,
            banList,
            reason:
              banList.length > 0
                ? `GM 保存 RTA 全局禁用战姬（共 ${banList.length} 名）`
                : "GM 清空 RTA 全局禁用战姬"
          },
          "rta:save-bans",
          banList.length > 0
            ? `已保存 RTA 全局禁用战姬（共 ${banList.length} 名），新匹配对局立即生效。`
            : "已清空 RTA 全局禁用战姬。"
        );
      });
    }
    const rtaHeroSearch = byId("rta-hero-search");
    if (rtaHeroSearch) {
      rtaHeroSearch.addEventListener("input", (event) => {
        state.rtaHeroSearch = event.currentTarget.value || "";
        renderRTABanEditor();
      });
    }
    const rtaHeroFilter = byId("rta-hero-filter");
    if (rtaHeroFilter) {
      rtaHeroFilter.addEventListener("change", (event) => {
        state.rtaHeroFilter = event.currentTarget.value || "all";
        renderRTABanEditor();
      });
    }
    byId("operation-schedule-open-forever").addEventListener("click", () => {
      byId("operation-schedule-enabled").checked = true;
      byId("operation-schedule-start").value = "";
      byId("operation-schedule-end").value = "";
      setFeedback(
        "operation-schedule-feedback",
        "将清空开始和结束边界；点击“保存排期”后生效。",
        "info"
      );
    });
    byId("operation-schedule-disable").addEventListener("click", () => {
      const context = state.operationScheduleContext;
      if (!context) {
        return;
      }
      byId("operation-schedule-enabled").checked = false;
      byId("operation-schedule-start").value =
        beijingDateTimeLocalValue(context.item.startAt);
      byId("operation-schedule-end").value =
        beijingDateTimeLocalValue(context.item.endAt);
      setFeedback(
        "operation-schedule-feedback",
        "排期将停用，并保留当前开始和结束时间。",
        "info"
      );
    });
    byId("operation-schedule-reason").addEventListener("input", updateOperationReasonMeta);
    document.querySelectorAll("[data-schedule-preset]").forEach((button) => {
      button.addEventListener("click", () => {
        applyScheduleDurationPreset(button.dataset.schedulePreset);
      });
    });
    byId("operation-schedule-dialog").addEventListener("close", () => {
      if (state.operationsSavingKey === null) {
        state.operationScheduleContext = null;
      }
      setFeedback("operation-schedule-feedback", "");
    });
  }

  function applyScheduleDurationPreset(preset) {
    const nowMs = Date.now();
    const startInput = byId("operation-schedule-start");
    const endInput = byId("operation-schedule-end");
    byId("operation-schedule-enabled").checked = true;
    if (preset === "now") {
      startInput.value = beijingDateTimeLocalValue(new Date(nowMs));
      setFeedback(
        "operation-schedule-feedback",
        "已填入当前北京时间作为开始时间；点击“保存排期”后生效。",
        "info"
      );
      return;
    }
    const dayMatch = /^(\d+)d$/.exec(String(preset || ""));
    if (!dayMatch) {
      return;
    }
    const days = Number(dayMatch[1]);
    const endMs = Math.min(
      nowMs + days * 24 * 60 * 60 * 1000,
      MAX_OPERATION_EPOCH_SECONDS * 1000
    );
    startInput.value = beijingDateTimeLocalValue(new Date(nowMs));
    endInput.value = beijingDateTimeLocalValue(new Date(endMs));
    setFeedback(
      "operation-schedule-feedback",
      `已填入从现在起 ${days} 天排期；点击“保存排期”后生效。`,
      "info"
    );
  }

  const operationDateTimeFormatter = new Intl.DateTimeFormat("zh-CN", {
    timeZone: "Asia/Shanghai",
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false
  });

  function operationsServerNowMs() {
    return Date.now() + (Number.isFinite(state.operationsClockOffsetMs) ? state.operationsClockOffsetMs : 0);
  }

  function updateOperationsServerClock() {
    const node = byId("operations-server-clock");
    if (!node) {
      return;
    }
    node.textContent = operationDateTimeFormatter.format(new Date(operationsServerNowMs()));
  }

  function startOperationsClock() {
    stopOperationsClock();
    updateOperationsServerClock();
    refreshOperationCountdowns();
    state.operationsCountdownRefreshedAt = Date.now();
    state.operationsClockTimer = window.setInterval(() => {
      if (state.authenticated && state.currentPage === "operations" && !document.hidden) {
        updateOperationsServerClock();
        const nowTick = Date.now();
        if (nowTick - state.operationsCountdownRefreshedAt >= 30000) {
          refreshOperationCountdowns();
          state.operationsCountdownRefreshedAt = nowTick;
        }
      }
    }, 1000);
  }

  function stopOperationsClock() {
    if (state.operationsClockTimer !== null) {
      window.clearInterval(state.operationsClockTimer);
      state.operationsClockTimer = null;
    }
  }

  async function loadOperations(options = {}) {
    if (
      state.operationsLoading ||
      !state.authenticated ||
      (state.operationsSavingKey !== null && options.fromSave !== true)
    ) {
      return false;
    }
    state.operationsLoading = true;
    const button = byId("refresh-operations-button");
    setButtonBusy(button, true, "读取中…");
    if (!options.quiet) {
      setFeedback("operations-feedback", "正在读取服务端 GM 排期…", "info");
    }
    try {
      const response = await requestJSON("/api/catalog/operations");
      if (response && hasDisplayValue(response.serverTime)) {
        const parsedServerMs = Date.parse(String(response.serverTime));
        if (Number.isFinite(parsedServerMs)) {
          state.operationsClockOffsetMs = parsedServerMs - Date.now();
        }
      }
      updateOperationsServerClock();
      const pools = Array.isArray(response && response.pools) ? response.pools : [];
      const activities = Array.isArray(response && response.activities)
        ? response.activities
        : [];
      const worldBosses = Array.isArray(response && response.worldBosses)
        ? response.worldBosses
        : [];
      state.operations = {
        pools: pools.filter((item) => item && typeof item === "object"),
        activities: activities.filter((item) => item && typeof item === "object"),
        worldBosses: worldBosses.filter((item) => item && typeof item === "object")
      };
      state.activeWorldBoss =
        response && response.activeWorldBoss && typeof response.activeWorldBoss === "object"
          ? response.activeWorldBoss
          : null;
      state.fleetPlanCatalog =
        response && response.fleetPlan && typeof response.fleetPlan === "object"
          ? response.fleetPlan
          : null;
      state.rtaCatalog =
        response && response.rta && typeof response.rta === "object"
          ? response.rta
          : null;
      syncRTAFormFromCatalog();
      state.poolNames.clear();
      state.operations.pools.forEach((pool) => {
        if (pool && hasDisplayValue(pool.id)) {
          state.poolNames.set(String(pool.id), String(pool.name || ""));
        }
        if (pool && pool.upNames && typeof pool.upNames === "object") {
          Object.entries(pool.upNames).forEach(([upId, upName]) => {
            if (upId && upName) {
              state.itemCache.set(String(upId), String(upName));
            }
          });
        }
      });
      state.operationsUpdatedAt = new Date();
      setStatus("operations-authority-state", "排期已刷新", "positive");
      byId("operations-updated").textContent =
        `更新于 ${shortClock(state.operationsUpdatedAt)}`;
      byId("operations-updated").classList.remove("freshness-stale");
      renderOperations();
      if (!options.quiet) {
        setFeedback(
          "operations-feedback",
          `已刷新 ${state.operations.pools.length} 个卡池、${state.operations.activities.length} 项活动和 ${state.operations.worldBosses.length} 期总力赛季。`,
          "success"
        );
      }
      return true;
    } catch (error) {
      setStatus(
        "operations-authority-state",
        state.operationsUpdatedAt ? "同步失败" : "读取失败",
        "negative"
      );
      const updated = byId("operations-updated");
      updated.textContent = state.operationsUpdatedAt
        ? `读取失败 · 数据停留于 ${shortClock(state.operationsUpdatedAt)}`
        : "读取失败 · 尚无有效数据";
      updated.classList.add("freshness-stale");
      setFeedback("operations-feedback", apiErrorMessage(error), "error");
      if (!options.quiet) {
        showToast(apiErrorMessage(error), "error");
      }
      return false;
    } finally {
      state.operationsLoading = false;
      setButtonBusy(button, false);
    }
  }

  function setOperationsView(view) {
    if (
      view !== "pools" &&
      view !== "activities" &&
      view !== "worldBosses" &&
      view !== "fleetPlan" &&
      view !== "rta"
    ) {
      return;
    }
    state.operationsView = view;
    renderOperations();
  }

  function renderWorldBossBanner(view) {
    const banner = byId("worldboss-active-banner");
    if (!banner) {
      return;
    }
    const isWB = view === "worldBosses";
    banner.hidden = !isWB;
    if (!isWB) {
      return;
    }
    const active = state.activeWorldBoss;
    const badge = byId("worldboss-active-badge");
    const seasonNode = byId("worldboss-active-season");
    const bossNode = byId("worldboss-active-boss");
    const windowNode = byId("worldboss-active-window");
    const restoreBtn = byId("worldboss-restore-auto-button");

    if (!active) {
      setStatus(badge, "待同步", "neutral");
      seasonNode.textContent = "—";
      bossNode.textContent = "—";
      windowNode.textContent = "—";
      restoreBtn.disabled = true;
      return;
    }

    function formatActiveBossBannerText(activeItem) {
      if (!activeItem || !activeItem.bossId) {
        return "—";
      }
      const base = `#${activeItem.bossId} ${activeItem.bossName || ""}`.trim();
      const extras = [];
      if (activeItem.bossElementName) {
        extras.push(`${activeItem.bossElementName}有利`);
      }
      if (Number(activeItem.bossTotal) > 1) {
        const idx = Number(activeItem.bossIdx) || 0;
        extras.push(`第 ${idx + 1}/${activeItem.bossTotal} 期`);
      }
      return extras.length ? `${base}（${extras.join(" · ")}）` : base;
    }

    if (!active.open || active.source === "closed") {
      setStatus(badge, "GM 已关闭", "negative");
      seasonNode.textContent = active.seasonId ? `#${active.seasonId} ${active.seasonName || ""}`.trim() : "已停用";
      bossNode.textContent = "未开放";
      windowNode.textContent = "等待手动开启或恢复自动轮换";
    } else if (active.source === "gm") {
      setStatus(badge, "GM 人工接管", "positive");
      seasonNode.textContent = active.seasonName ? `${active.seasonName}` : (active.seasonId ? `#${active.seasonId}` : "—");
      bossNode.textContent = formatActiveBossBannerText(active);
      const sText = active.startAt ? formatOperationDateTime(active.startAt) : "立即生效";
      const eText = active.endAt ? formatOperationDateTime(active.endAt) : "长期有效";
      windowNode.textContent = `${sText} ~ ${eText}`;
    } else {
      setStatus(badge, "默认自动轮换", "positive");
      seasonNode.textContent = active.seasonName ? `${active.seasonName}` : (active.seasonId ? `#${active.seasonId}` : "—");
      bossNode.textContent = formatActiveBossBannerText(active);
      const sText = active.startAt ? formatOperationDateTime(active.startAt) : "自动周期";
      const eText = active.endAt ? formatOperationDateTime(active.endAt) : "自动周期";
      windowNode.textContent = `${sText} ~ ${eText}`;
    }

    const hasOverride = state.operations.worldBosses.some(
      (item) => item && (item.enabled === true || (item.mode && item.mode !== "auto"))
    );
    restoreBtn.disabled = !hasOverride || state.operationsSavingKey !== null;
  }

  function renderOperations() {
    const view = state.operationsView;
    const isFleetPlan = view === "fleetPlan";
    const isRTA = view === "rta";
    const isCustomConsole = isFleetPlan || isRTA;
    const fpCatalog = state.fleetPlanCatalog;
    const fpPlanCount = fpCatalog && Array.isArray(fpCatalog.plans) ? fpCatalog.plans.length : 0;
    const rtaCatalog = state.rtaCatalog;
    const rtaSeasonCount =
      rtaCatalog && Array.isArray(rtaCatalog.seasons) ? rtaCatalog.seasons.length : 0;

    byId("pools-count").textContent = String(state.operations.pools.length);
    byId("activities-count").textContent = String(state.operations.activities.length);
    byId("worldbosses-count").textContent = String(state.operations.worldBosses.length);
    const fpCountNode = byId("fleetplan-count");
    if (fpCountNode) {
      fpCountNode.textContent = String(fpPlanCount);
    }
    const rtaCountNode = byId("rta-count");
    if (rtaCountNode) {
      rtaCountNode.textContent = String(rtaSeasonCount);
    }

    document.querySelectorAll("[data-operations-view]").forEach((button) => {
      const active = button.dataset.operationsView === view;
      button.classList.toggle("is-active", active);
      button.setAttribute("aria-selected", String(active));
    });

    const listPanel = byId("operations-list-panel");
    const fpConsole = byId("fleetplan-console");
    const rtaConsole = byId("rta-console");
    const matchBar = document.querySelector(".operations-match-bar");
    const statusPills = byId("operations-status-pills");
    const filtersBox = document.querySelector(".operations-filters");
    if (listPanel) {
      listPanel.hidden = isCustomConsole;
    }
    if (fpConsole) {
      fpConsole.hidden = !isFleetPlan;
    }
    if (rtaConsole) {
      rtaConsole.hidden = !isRTA;
    }
    if (matchBar) {
      matchBar.hidden = isCustomConsole;
    }
    if (statusPills) {
      statusPills.hidden = isCustomConsole;
    }
    if (filtersBox) {
      filtersBox.hidden = isCustomConsole;
    }

    const syncBulkButtons = (kind, openBtnId, closeBtnId, label) => {
      const items = Array.isArray(state.operations[kind]) ? state.operations[kind] : [];
      const openBtn = byId(openBtnId);
      const closeBtn = byId(closeBtnId);
      const isCurrentView = view === kind;
      if (openBtn) {
        const notAlwaysOpenCount = items.filter(
          (item) => item && !(item.enabled === true && !item.startAt && !item.endAt)
        ).length;
        const notOpenCount = items.filter((item) => item && item.open !== true).length;
        openBtn.hidden = !isCurrentView;
        openBtn.disabled =
          state.operationsSavingKey !== null || notAlwaysOpenCount === 0;
        if (state.operationsSavingKey !== `${kind}:open-all`) {
          if (notAlwaysOpenCount === 0) {
            openBtn.textContent = `${label}已全部常开`;
          } else if (notOpenCount > 0) {
            openBtn.textContent = `一键开启全部${label} (${notOpenCount})`;
          } else {
            openBtn.textContent = `一键常开全部${label} (${notAlwaysOpenCount})`;
          }
        }
      }
      if (closeBtn) {
        const enabledCount = items.filter(
          (item) => item && item.enabled === true
        ).length;
        closeBtn.hidden = !isCurrentView;
        closeBtn.disabled =
          state.operationsSavingKey !== null || enabledCount === 0;
        if (state.operationsSavingKey !== `${kind}:close-all`) {
          closeBtn.textContent =
            enabledCount > 0
              ? `一键关闭全部${label} (${enabledCount})`
              : `${label}已全部关闭`;
        }
      }
    };
    syncBulkButtons("pools", "open-all-pools-button", "close-all-pools-button", "卡池");
    syncBulkButtons("activities", "open-all-activities-button", "close-all-activities-button", "活动");

    renderWorldBossBanner(view);
    if (isFleetPlan) {
      renderFleetPlanConsole();
      return;
    }
    if (isRTA) {
      renderRTAConsole();
      return;
    }

    const allItems = state.operations[view] || [];
    const filteredItems = filterOperations(allItems, view);
    const unitLabel =
      view === "pools" ? "个卡池" : view === "worldBosses" ? "期总力赛季" : "项活动";
    byId("operations-match-count").textContent =
      `显示 ${filteredItems.length} / ${allItems.length} ${unitLabel}`;

    const query = state.operationsSearch.trim();
    const statusText = {
      all: "全部状态",
      open: "当前开放",
      upcoming: "未来开始",
      ended: "已结束",
      disabled: "GM 已关闭",
      inconsistent: "待核对"
    }[state.operationsStatus] || "全部状态";
    const filterParts = [statusText];
    if (query) {
      filterParts.push(`搜索“${query}”`);
    }
    byId("operations-filter-summary").textContent = filterParts.join(" · ");

    const activeViewButtonId =
      view === "pools"
        ? "operations-view-pools"
        : view === "worldBosses"
          ? "operations-view-worldBosses"
          : "operations-view-activities";
    const activeViewButton = byId(activeViewButtonId);
    byId("operations-list-panel").setAttribute("aria-labelledby", activeViewButton.id);
    byId("operations-search").placeholder =
      view === "pools"
        ? "名称、ID 或 UP 编号"
        : view === "worldBosses"
          ? "赛季名称、赛季 ID 或 Boss ID"
          : "名称或 ID";

    renderOperationsStatusPills(allItems);
    renderOperationsHeader(view);
    const body = prepareTableBody(
      "operations-body",
      "operations-empty",
      filteredItems.length > 0
    );
    clearNode(body);
    filteredItems.forEach((item) => {
      body.appendChild(createOperationRow(item, view));
    });
    state.operationsCountdownRefreshedAt = Date.now();
  }

  function renderFleetPlanConsole() {
    const catalog = state.fleetPlanCatalog;
    const planBadge = byId("fleetplan-plan-badge");
    const activePlanNode = byId("fleetplan-active-plan");
    const activeRewardNode = byId("fleetplan-active-reward");
    const activeWindowNode = byId("fleetplan-active-window");
    const supplyBadge = byId("fleetplan-supply-badge");
    const activeSupplyNode = byId("fleetplan-active-supply");
    const matchBadge = byId("fleetplan-match-badge");
    const warnBanner = byId("fleetplan-warning-banner");
    const supplySelect = byId("fleetplan-supply-select");
    const supplyGrid = byId("fleetplan-supply-grid");
    const plansBody = byId("fleetplan-plans-body");
    const busy = state.operationsSavingKey !== null;

    if (!catalog || !catalog.activePlan || !catalog.activeSupply) {
      if (planBadge) setStatus(planBadge, "等待读取", "neutral");
      if (activePlanNode) activePlanNode.textContent = "—";
      if (activeRewardNode) activeRewardNode.textContent = "—";
      if (activeWindowNode) activeWindowNode.textContent = "—";
      if (supplyBadge) setStatus(supplyBadge, "等待读取", "neutral");
      if (activeSupplyNode) activeSupplyNode.textContent = "—";
      if (matchBadge) setStatus(matchBadge, "待核对", "neutral");
      if (warnBanner) warnBanner.hidden = true;
      if (supplyGrid) clearNode(supplyGrid);
      if (plansBody) clearNode(plansBody);
      return;
    }

    const ap = catalog.activePlan;
    const as = catalog.activeSupply;

    if (!ap.open || ap.source === "closed") {
      setStatus(planBadge, ap.source === "closed" ? "GM 已关闭" : "当前未在窗口内", "negative");
    } else if (ap.source === "gm") {
      setStatus(planBadge, "GM 指定开放", "positive");
    } else {
      setStatus(planBadge, "默认自动（币种匹配）", "positive");
    }
    activePlanNode.textContent = ap.groupId
      ? `#${ap.groupId} ${ap.groupName || ""}`.trim()
      : "未配置";
    activeRewardNode.textContent = ap.rewardCurrencyId
      ? `${ap.rewardCurrencyId} ${ap.rewardCurrencyName || ""}`.trim()
      : "—";
    if (ap.source === "closed") {
      activeWindowNode.textContent = "已停用";
    } else {
      const sText = ap.startAt ? formatOperationDateTime(ap.startAt) : "立即生效";
      const eText = ap.endAt ? formatOperationDateTime(ap.endAt) : "长期有效";
      activeWindowNode.textContent = `${sText} ~ ${eText}`;
    }

    if (as.source === "gm") {
      setStatus(supplyBadge, "GM 指定补给期", "info");
    } else {
      setStatus(supplyBadge, "自动跟随计划奖励", "positive");
    }
    activeSupplyNode.textContent = as.currencyId
      ? `${as.currencyId} ${as.currencyName || ""}（${as.goodsCount || 0} 件）`.trim()
      : "—";

    if (as.currencyMatched) {
      setStatus(matchBadge, "货币一致 · 可正常兑换", "positive");
      warnBanner.hidden = true;
      warnBanner.textContent = "";
    } else {
      setStatus(matchBadge, "货币不匹配", "negative");
      warnBanner.hidden = false;
      warnBanner.textContent =
        as.warning ||
        `警告：舰队计划产出 ${as.activePassRewardCurrencyId}，限时补给(63000021)需要 ${as.currencyId}，玩家将无法直接消费。`;
    }

    const syncBtn = byId("fleetplan-sync-supply-button");
    const restoreBtn = byId("fleetplan-restore-auto-button");
    const closeBtn = byId("fleetplan-close-plan-button");
    const supplyApplyBtn = byId("fleetplan-supply-apply-button");
    if (syncBtn) {
      syncBtn.disabled = busy || as.source === "auto";
    }
    if (restoreBtn) {
      restoreBtn.disabled = busy || (ap.source === "default" && as.source === "auto");
    }
    if (closeBtn) {
      closeBtn.disabled = busy || ap.source === "closed";
    }
    if (supplyApplyBtn) {
      supplyApplyBtn.disabled = busy;
    }

    const supplies = Array.isArray(catalog.supplies) ? catalog.supplies : [];
    if (supplySelect) {
      clearNode(supplySelect);
      const autoOpt = document.createElement("option");
      autoOpt.value = "0";
      autoOpt.textContent = `自动跟随当前舰队计划奖励（当前：${as.activePassRewardCurrencyId || "—"} ${as.activePassRewardCurrencyName || ""}）`;
      supplySelect.appendChild(autoOpt);
      supplies.forEach((sp) => {
        const opt = document.createElement("option");
        opt.value = String(sp.currencyId);
        const matchTag = sp.matchesActivePass ? " [匹配当前计划]" : "";
        opt.textContent = `第 ${sp.periodIndex} 期 · ${sp.currencyId} ${sp.currencyName}（${sp.goodsCount} 件）${matchTag}`;
        supplySelect.appendChild(opt);
      });
      supplySelect.value = as.source === "gm" && as.overrideCurrencyId ? String(as.overrideCurrencyId) : "0";
    }

    if (supplyGrid) {
      clearNode(supplyGrid);
      supplies.forEach((sp) => {
        const card = document.createElement("div");
        card.className = "fleetplan-supply-card" + (sp.active ? " is-active" : "");

        const head = document.createElement("div");
        head.className = "fleetplan-supply-card-head";
        const title = document.createElement("strong");
        title.textContent = `第 ${sp.periodIndex} 期 · ${sp.currencyId} ${sp.currencyName || ""}`;
        head.appendChild(title);

        const pill = document.createElement("span");
        pill.className = "status-pill " + (sp.active ? "status-positive" : sp.matchesActivePass ? "status-info" : "status-neutral");
        pill.textContent = sp.active ? "当前上架" : sp.matchesActivePass ? "匹配当前计划" : `${sp.goodsCount} 件`;
        head.appendChild(pill);
        card.appendChild(head);

        const meta = document.createElement("div");
        meta.className = "fleetplan-supply-card-meta muted-text";
        const feats = Array.isArray(sp.featuredItems) && sp.featuredItems.length > 0
          ? `SP碎片：${sp.featuredItems.join(" / ")}`
          : `货架范围：${sp.goodsIdRange || "—"}`;
        meta.textContent = `${sp.goodsCount} 件商品 · ${feats}`;
        card.appendChild(meta);

        const foot = document.createElement("div");
        foot.className = "fleetplan-supply-card-foot";
        const groupsText = document.createElement("span");
        groupsText.className = "muted-text mono";
        const gIds = Array.isArray(sp.matchingGroupIds) ? sp.matchingGroupIds : [];
        groupsText.textContent = gIds.length > 0 ? `对应计划：${gIds[0]}..${gIds[gIds.length - 1]}` : "";
        foot.appendChild(groupsText);

        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = sp.active && as.source === "gm" ? "button button-quiet button-small" : "button button-primary button-small";
        btn.disabled = busy || (sp.active && as.source === "gm");
        btn.textContent = sp.active && as.source === "gm" ? "已指定" : "切换至此补给期";
        btn.addEventListener("click", () => {
          void submitFleetPlanOperation(
            {
              updateSupply: true,
              supplyCurrencyId: sp.currencyId,
              reason: `GM 切换限时补给至第 ${sp.periodIndex} 期 (${sp.currencyId})`
            },
            `fleetplan:supply:${sp.currencyId}`,
            `已切换限时补给(63000021)至 ${sp.currencyId} ${sp.currencyName}（${sp.goodsCount} 件）。`
          );
        });
        foot.appendChild(btn);
        card.appendChild(foot);

        supplyGrid.appendChild(card);
      });
    }

    if (plansBody) {
      clearNode(plansBody);
      const q = (state.fleetPlanSearch || "").trim().toLowerCase();
      const tierFilter = state.fleetPlanTierFilter || "all";
      const plans = (Array.isArray(catalog.plans) ? catalog.plans : []).filter((p) => {
        if (tierFilter === "matched" && p.topBarMismatch) {
          return false;
        }
        if (tierFilter === "1709" && p.rewardCurrencyId !== 1709) {
          return false;
        }
        if (tierFilter === "1710" && p.rewardCurrencyId !== 1710) {
          return false;
        }
        if (!q) {
          return true;
        }
        const hay = [
          p.id,
          p.name,
          p.superRewardName,
          p.rewardCurrencyId,
          p.rewardCurrencyName,
          ...(Array.isArray(p.topPanelCurrencyIds) ? p.topPanelCurrencyIds : [])
        ]
          .join(" ")
          .toLowerCase();
        return hay.includes(q);
      });

      plans.forEach((plan) => {
        const tr = document.createElement("tr");
        if (plan.active) {
          tr.className = "fleetplan-row-active";
        }

        const tdName = document.createElement("td");
        const strong = document.createElement("strong");
        strong.textContent = plan.name || `第 ${plan.index} 期`;
        tdName.appendChild(strong);
        const sub = document.createElement("div");
        sub.className = "muted-text mono";
        sub.textContent = `ID ${plan.id}${plan.theme ? " · " + plan.theme : ""}`;
        tdName.appendChild(sub);
        tr.appendChild(tdName);

        const tdPass = document.createElement("td");
        tdPass.className = "mono";
        tdPass.textContent = Array.isArray(plan.containPass) ? plan.containPass.join(" / ") : "—";
        tr.appendChild(tdPass);

        const tdReward = document.createElement("td");
        tdReward.textContent = plan.rewardCurrencyId
          ? `${plan.rewardCurrencyId} ${plan.rewardCurrencyName || ""}`.trim()
          : "—";
        tr.appendChild(tdReward);

        const tdTop = document.createElement("td");
        const topIds = Array.isArray(plan.topPanelCurrencyIds) ? plan.topPanelCurrencyIds : [];
        const topNames = Array.isArray(plan.topPanelCurrencyNames) ? plan.topPanelCurrencyNames : [];
        const topLabels = topIds.map((cid, idx) => `${cid} ${topNames[idx] || ""}`.trim());
        tdTop.textContent = topLabels.join(" / ") || "—";
        if (plan.topBarMismatch) {
          const hint = document.createElement("div");
          hint.className = "fleetplan-mismatch-hint";
          hint.textContent = "历史期顶栏与原表发奖币(1709)不同";
          tdTop.appendChild(hint);
        }
        tr.appendChild(tdTop);

        const tdStatus = document.createElement("td");
        const stPill = document.createElement("span");
        if (plan.active) {
          stPill.className = "status-pill status-positive";
          stPill.textContent = ap.source === "gm" ? "GM 开放中" : "默认开放中";
        } else if (plan.selected && ap.source === "closed") {
          stPill.className = "status-pill status-negative";
          stPill.textContent = "GM 已关闭";
        } else if (plan.selected) {
          stPill.className = "status-pill status-info";
          stPill.textContent = "GM 已选（未在窗口）";
        } else {
          stPill.className = "status-pill status-neutral";
          stPill.textContent = "未开放";
        }
        tdStatus.appendChild(stPill);
        tr.appendChild(tdStatus);

        const tdAct = document.createElement("td");
        const openBtn = document.createElement("button");
        openBtn.type = "button";
        openBtn.className = plan.active ? "button button-quiet button-small" : "button button-primary button-small";
        openBtn.disabled = busy;
        openBtn.textContent = plan.active ? "重新应用此期" : "开放此期";
        openBtn.addEventListener("click", () => {
          let startAt = null;
          let endAt = null;
          try {
            const rawStart = byId("fleetplan-start-input") ? byId("fleetplan-start-input").value : "";
            const rawEnd = byId("fleetplan-end-input") ? byId("fleetplan-end-input").value : "";
            startAt = beijingLocalToISOString(rawStart);
            endAt = beijingLocalToISOString(rawEnd);
          } catch (error) {
            setFeedback("operations-feedback", apiErrorMessage(error), "error");
            showToast(apiErrorMessage(error), "error");
            return;
          }
          if (startAt && endAt && Date.parse(endAt) <= Date.parse(startAt)) {
            setFeedback("operations-feedback", "结束时间必须晚于开始时间。", "error");
            showToast("结束时间必须晚于开始时间。", "error");
            return;
          }
          const syncOnSwitch = Boolean(byId("fleetplan-sync-on-switch") && byId("fleetplan-sync-on-switch").checked);
          const payload = {
            updatePlan: true,
            groupId: plan.id,
            enabled: true,
            startAt,
            endAt,
            reason: `GM 开放舰队计划 ${plan.id} (${plan.name})`
          };
          if (syncOnSwitch) {
            payload.updateSupply = true;
            payload.syncSupplyToPlan = true;
          }
          void submitFleetPlanOperation(
            payload,
            `fleetplan:plan:${plan.id}`,
            `已开放舰队计划 #${plan.id}（奖励 ${plan.rewardCurrencyId} ${plan.rewardCurrencyName}）${syncOnSwitch ? "，限时补给已自动匹配" : ""}。`
          );
        });
        tdAct.appendChild(openBtn);
        tr.appendChild(tdAct);

        plansBody.appendChild(tr);
      });
    }
  }

  async function submitFleetPlanOperation(payload, savingKey, successMsg) {
    if (state.operationsSavingKey !== null) {
      return;
    }
    state.operationsSavingKey = savingKey;
    renderFleetPlanConsole();
    setFeedback("operations-feedback", "正在保存舰队计划/补给配置并通知在线玩家…", "info");
    try {
      const response = await requestJSON("/api/operations/fleet-plan", {
        method: "POST",
        body: payload
      });
      if (response && response.fleetPlan) {
        state.fleetPlanCatalog = response.fleetPlan;
      }
      const deliverySummary = response && response.delivery
        ? `（在线推送：${response.delivery.state || "unknown"}，${response.delivery.framesSent || 0} 帧）`
        : "";
      setFeedback("operations-feedback", `${successMsg}${deliverySummary}`, "success");
      showToast(successMsg, "success");
    } catch (error) {
      const msg = apiErrorMessage(error);
      setFeedback("operations-feedback", msg, "error");
      showToast(msg, "error");
    } finally {
      state.operationsSavingKey = null;
      renderOperations();
    }
  }

  function syncRTAFormFromCatalog() {
    const catalog = state.rtaCatalog;
    if (!catalog || !catalog.active) {
      state.rtaDraftBanIds = [];
      return;
    }
    const active = catalog.active;
    const seasons = Array.isArray(catalog.seasons) ? catalog.seasons : [];
    const selectedSeason = seasons.find((s) => s && s.selected);
    const seasonSelect = byId("rta-season-select");
    if (seasonSelect) {
      clearNode(seasonSelect);
      const autoOpt = document.createElement("option");
      autoOpt.value = "0";
      autoOpt.textContent = `自动跟随最新赛季（当前 #${active.latestSeasonId || active.seasonId || "—"}）`;
      seasonSelect.appendChild(autoOpt);
      seasons.forEach((sc) => {
        const opt = document.createElement("option");
        opt.value = String(sc.id);
        const frenzyTag = sc.battleFrenzy ? `狂暴 ${sc.battleFrenzy}` : "";
        const extra = [frenzyTag, sc.rewardSummary].filter(Boolean).join(" · ");
        opt.textContent = `${sc.name || "第 " + sc.id + " 赛季"}（ID ${sc.id}${extra ? " · " + extra : ""}）`;
        seasonSelect.appendChild(opt);
      });
      seasonSelect.value = selectedSeason ? String(selectedSeason.id) : "0";
    }
    const startInput = byId("rta-start-input");
    if (startInput) {
      startInput.value = beijingDateTimeLocalValue(active.overrideStartAt || "");
    }
    const endInput = byId("rta-end-input");
    if (endInput) {
      endInput.value = beijingDateTimeLocalValue(active.overrideEndAt || "");
    }
    const resetCheckbox = byId("rta-reset-score-checkbox");
    if (resetCheckbox) {
      resetCheckbox.checked = Boolean(active.resetScore);
    }
    state.rtaDraftBanIds = Array.isArray(active.banList)
      ? active.banList.map((id) => Number(id)).filter((id) => Number.isFinite(id) && id > 0)
      : [];
  }

  function applyRTADurationPreset(days) {
    const startInput = byId("rta-start-input");
    const endInput = byId("rta-end-input");
    if (!startInput || !endInput) {
      return;
    }
    if (!days || days <= 0) {
      startInput.value = "";
      endInput.value = "";
      setFeedback("operations-feedback", "已清空起止时间（长期开放）；点击“保存赛季与排期”后生效。", "info");
      return;
    }
    const nowMs = Date.now() + (Number(state.operationsClockOffsetMs) || 0);
    const endMs = nowMs + days * 24 * 3600 * 1000;
    startInput.value = beijingDateTimeLocalValue(new Date(nowMs).toISOString());
    endInput.value = beijingDateTimeLocalValue(new Date(endMs).toISOString());
    setFeedback(
      "operations-feedback",
      `已填充现在起 +${days} 天的北京时间排期；点击“保存赛季与排期”后生效。`,
      "info"
    );
  }

  function rtaDraftDiffersFromSaved() {
    const saved =
      state.rtaCatalog &&
      state.rtaCatalog.active &&
      Array.isArray(state.rtaCatalog.active.banList)
        ? state.rtaCatalog.active.banList.slice().sort((a, b) => a - b)
        : [];
    const draft = state.rtaDraftBanIds.slice().sort((a, b) => a - b);
    if (saved.length !== draft.length) {
      return true;
    }
    for (let i = 0; i < saved.length; i += 1) {
      if (saved[i] !== draft[i]) {
        return true;
      }
    }
    return false;
  }

  function renderRTABanEditor() {
    const catalog = state.rtaCatalog;
    const chipsBox = byId("rta-ban-chips");
    const grid = byId("rta-hero-grid");
    const draftCountNode = byId("rta-ban-draft-count");
    const dirtyBadge = byId("rta-ban-dirty-badge");
    const resetDraftBtn = byId("rta-ban-reset-draft-button");
    const clearDraftBtn = byId("rta-ban-clear-draft-button");
    const saveBansBtn = byId("rta-save-bans-button");
    const matchCountNode = byId("rta-hero-match-count");
    const busy = state.operationsSavingKey !== null;

    if (!catalog || !catalog.active) {
      if (chipsBox) clearNode(chipsBox);
      if (grid) clearNode(grid);
      if (draftCountNode) draftCountNode.textContent = "已选 0 / 30";
      if (dirtyBadge) dirtyBadge.hidden = true;
      if (matchCountNode) matchCountNode.textContent = "显示 0 名战姬";
      return;
    }

    const maxBan = Number(catalog.active.maxBanCount) || 30;
    const heroes = Array.isArray(catalog.heroes) ? catalog.heroes : [];
    const heroById = new Map();
    heroes.forEach((h) => {
      if (h && Number.isFinite(Number(h.id))) {
        heroById.set(Number(h.id), h);
      }
    });
    const draftSet = new Set(state.rtaDraftBanIds);
    const dirty = rtaDraftDiffersFromSaved();

    if (draftCountNode) {
      draftCountNode.textContent = `已选 ${draftSet.size} / ${maxBan}`;
    }
    if (dirtyBadge) {
      dirtyBadge.hidden = !dirty;
    }
    if (resetDraftBtn) {
      resetDraftBtn.disabled = busy || !dirty;
    }
    if (clearDraftBtn) {
      clearDraftBtn.disabled = busy || draftSet.size === 0;
    }
    if (saveBansBtn) {
      saveBansBtn.disabled = busy;
    }

    if (chipsBox) {
      clearNode(chipsBox);
      if (draftSet.size === 0) {
        const empty = document.createElement("span");
        empty.className = "muted-text rta-ban-chips-empty";
        empty.textContent = "当前未勾选任何全局禁用战姬（全员可出场）。";
        chipsBox.appendChild(empty);
      } else {
        const sortedIds = Array.from(draftSet).sort((a, b) => a - b);
        sortedIds.forEach((id) => {
          const hero = heroById.get(id) || { id, name: `战姬 #${id}`, rare: 5, spAg: false };
          const chip = document.createElement("span");
          chip.className = "rta-ban-chip";
          chip.appendChild(
            renderItemIcon({
              id: hero.id,
              iconUrl: hero.iconUrl,
              quality: hero.spAg ? 6 : hero.rare || 5,
              category: "girl",
              size: "sm"
            })
          );
          const label = document.createElement("span");
          label.className = "rta-ban-chip-name";
          label.textContent = `${hero.name} (${hero.id})`;
          chip.appendChild(label);

          const removeBtn = document.createElement("button");
          removeBtn.type = "button";
          removeBtn.className = "rta-ban-chip-remove";
          removeBtn.setAttribute("aria-label", `移除禁用 ${hero.name}`);
          removeBtn.disabled = busy;
          removeBtn.textContent = "×";
          removeBtn.addEventListener("click", () => {
            state.rtaDraftBanIds = state.rtaDraftBanIds.filter((x) => x !== id);
            renderRTABanEditor();
          });
          chip.appendChild(removeBtn);
          chipsBox.appendChild(chip);
        });
      }
    }

    if (grid) {
      clearNode(grid);
      const q = (state.rtaHeroSearch || "").trim().toLowerCase();
      const filter = state.rtaHeroFilter || "all";
      const filtered = heroes.filter((h) => {
        if (!h) {
          return false;
        }
        const isBanned = draftSet.has(Number(h.id));
        if (filter === "banned" && !isBanned) {
          return false;
        }
        if (filter === "sp" && !h.spAg) {
          return false;
        }
        if ((filter === "5" || filter === "4" || filter === "3") && String(h.rare) !== filter) {
          return false;
        }
        if (q) {
          const hay = `${h.id} ${h.name || ""}`.toLowerCase();
          if (!hay.includes(q)) {
            return false;
          }
        }
        return true;
      });

      if (matchCountNode) {
        matchCountNode.textContent = `显示 ${filtered.length} / ${heroes.length} 名战姬`;
      }

      filtered.forEach((hero) => {
        const hid = Number(hero.id);
        const isBanned = draftSet.has(hid);
        const card = document.createElement("button");
        card.type = "button";
        card.className = "rta-hero-card" + (isBanned ? " is-banned" : "");
        card.setAttribute("role", "listitem");
        card.setAttribute("aria-pressed", String(isBanned));
        card.disabled = busy;

        card.appendChild(
          renderItemIcon({
            id: hid,
            iconUrl: hero.iconUrl,
            quality: hero.spAg ? 6 : hero.rare || 3,
            category: "girl",
            size: "md"
          })
        );

        const body = document.createElement("div");
        body.className = "rta-hero-card-body";
        const top = document.createElement("div");
        top.className = "rta-hero-card-top";
        const nameNode = document.createElement("strong");
        nameNode.className = "rta-hero-card-name";
        nameNode.textContent = hero.name || `战姬 #${hid}`;
        top.appendChild(nameNode);

        const rareBadge = document.createElement("span");
        rareBadge.className =
          "rta-rare-badge " + (hero.spAg ? "is-sp" : `is-r${hero.rare || 3}`);
        rareBadge.textContent = hero.spAg ? "SP" : `${hero.rare || 3}★`;
        top.appendChild(rareBadge);
        body.appendChild(top);

        const meta = document.createElement("div");
        meta.className = "rta-hero-card-meta mono";
        meta.textContent = isBanned ? `${hid} · 已禁选` : String(hid);
        body.appendChild(meta);
        card.appendChild(body);

        card.addEventListener("click", () => {
          if (draftSet.has(hid)) {
            state.rtaDraftBanIds = state.rtaDraftBanIds.filter((x) => x !== hid);
          } else {
            if (draftSet.size >= maxBan) {
              const msg = `全局禁用战姬最多允许 ${maxBan} 名，请先移除部分后再添加。`;
              setFeedback("operations-feedback", msg, "error");
              showToast(msg, "error");
              return;
            }
            state.rtaDraftBanIds = [...state.rtaDraftBanIds, hid];
          }
          renderRTABanEditor();
        });
        grid.appendChild(card);
      });
    }
  }

  function renderRTAConsole() {
    const catalog = state.rtaCatalog;
    const statusBadge = byId("rta-status-badge");
    const activeSeasonNode = byId("rta-active-season");
    const activeRulesNode = byId("rta-active-rules");
    const activeWindowNode = byId("rta-active-window");
    const activeBansNode = byId("rta-active-bans");
    const restoreBtn = byId("rta-restore-auto-button");
    const closeBtn = byId("rta-close-button");
    const clearBansBtn = byId("rta-clear-bans-button");
    const saveScheduleBtn = byId("rta-save-schedule-button");
    const busy = state.operationsSavingKey !== null;

    if (!catalog || !catalog.active) {
      if (statusBadge) setStatus(statusBadge, "等待读取", "neutral");
      if (activeSeasonNode) activeSeasonNode.textContent = "—";
      if (activeRulesNode) activeRulesNode.textContent = "—";
      if (activeWindowNode) activeWindowNode.textContent = "—";
      if (activeBansNode) activeBansNode.textContent = "0 / 30";
      renderRTABanEditor();
      return;
    }

    const active = catalog.active;
    const statusMap = {
      default_open: ["默认长期开放", "positive"],
      gm_open: ["GM 指定开放", "positive"],
      upcoming: ["未到开赛时间", "info"],
      ended: ["赛季已结束", "warning"],
      closed: ["GM 已关闭", "negative"]
    };
    const [badgeText, badgeTone] = statusMap[active.status] || ["未知状态", "neutral"];
    setStatus(statusBadge, badgeText, badgeTone);

    if (activeSeasonNode) {
      activeSeasonNode.textContent = active.seasonId
        ? `${active.seasonName || "第 " + active.seasonId + " 赛季"} (#${active.seasonId})`
        : "未配置";
    }
    if (activeRulesNode) {
      const parts = [];
      if (active.battleFrenzy) {
        parts.push(`狂暴 ${active.battleFrenzy}`);
      }
      parts.push(`预禁 ${active.preBanNum || 0}`);
      if (active.resetScore) {
        parts.push("换季重置积分");
      }
      activeRulesNode.textContent = parts.join(" · ");
    }
    if (activeWindowNode) {
      if (active.source === "closed") {
        activeWindowNode.textContent = "GM 已手动关闭匹配";
      } else {
        const sText = active.startAt ? formatOperationDateTime(active.startAt) : "立即生效";
        const eText = active.endAt ? formatOperationDateTime(active.endAt) : "长期开放";
        activeWindowNode.textContent = `${sText} ~ ${eText}`;
      }
    }
    const savedBanCount = Array.isArray(active.banList) ? active.banList.length : 0;
    if (activeBansNode) {
      activeBansNode.textContent = `${savedBanCount} / ${active.maxBanCount || 30} 名`;
    }

    if (restoreBtn) {
      restoreBtn.disabled = busy || active.source === "default";
    }
    if (closeBtn) {
      closeBtn.disabled = busy || active.source === "closed";
    }
    if (clearBansBtn) {
      clearBansBtn.disabled = busy || savedBanCount === 0;
    }
    if (saveScheduleBtn) {
      saveScheduleBtn.disabled = busy;
    }

    renderRTABanEditor();
  }

  async function submitRTAOperation(payload, savingKey, successMsg) {
    if (state.operationsSavingKey !== null) {
      return;
    }
    state.operationsSavingKey = savingKey;
    renderRTAConsole();
    setFeedback("operations-feedback", "正在保存 RTA 运营配置…", "info");
    try {
      const response = await requestJSON("/api/operations/rta", {
        method: "POST",
        body: payload
      });
      if (response && response.rta) {
        state.rtaCatalog = response.rta;
        syncRTAFormFromCatalog();
      }
      setFeedback("operations-feedback", successMsg, "success");
      showToast(successMsg, "success");
    } catch (error) {
      const msg = apiErrorMessage(error);
      setFeedback("operations-feedback", msg, "error");
      showToast(msg, "error");
    } finally {
      state.operationsSavingKey = null;
      renderOperations();
    }
  }

  function renderOperationsStatusPills(allItems) {
    const container = byId("operations-status-pills");
    if (!container) {
      return;
    }
    const counts = {
      all: allItems.length,
      open: 0,
      upcoming: 0,
      ended: 0,
      disabled: 0,
      inconsistent: 0
    };
    const now = operationsServerNowMs();
    allItems.forEach((item) => {
      const key = operationEffectiveState(item, now).key;
      if (Object.prototype.hasOwnProperty.call(counts, key)) {
        counts[key] += 1;
      }
    });
    const defs = [
      { key: "all", label: "全部" },
      { key: "open", label: "当前开放" },
      { key: "upcoming", label: "未来开始" },
      { key: "ended", label: "已结束" },
      { key: "disabled", label: "GM 已关闭" },
      { key: "inconsistent", label: "待核对", onlyIfNonZero: true }
    ];
    clearNode(container);
    defs.forEach((def) => {
      if (def.onlyIfNonZero && counts[def.key] === 0 && state.operationsStatus !== def.key) {
        return;
      }
      const active = state.operationsStatus === def.key;
      const button = createNode(
        "button",
        active ? "status-filter-pill is-active" : "status-filter-pill"
      );
      button.type = "button";
      button.setAttribute("aria-pressed", String(active));
      button.appendChild(createNode("span", "", def.label));
      button.appendChild(createNode("strong", "", String(counts[def.key])));
      button.addEventListener("click", () => {
        state.operationsStatus = def.key;
        const select = byId("operations-status-filter");
        if (select) {
          select.value = def.key;
        }
        renderOperations();
      });
      container.appendChild(button);
    });
  }

  function filterOperations(items, view) {
    const query = state.operationsSearch.trim().toLocaleLowerCase("zh-CN");
    const now = operationsServerNowMs();
    const filtered = items.filter((item) => {
      const effectiveState = operationEffectiveState(item, now);
      if (
        state.operationsStatus !== "all" &&
        effectiveState.key !== state.operationsStatus
      ) {
        return false;
      }
      if (!query) {
        return true;
      }
      const fields = [
        displayValue(item.name),
        displayValue(item.id),
        effectiveState.label,
        item.enabled === true ? "启用" : "停用"
      ];
      if (hasDisplayValue(item.alias)) {
        fields.push(String(item.alias));
      }
      if (view === "activities") {
        fields.push(item.isResident === true ? "常驻" : "限时");
      }
      if (view === "pools" && Array.isArray(item.upIds)) {
        item.upIds.forEach((upId) => {
          fields.push(displayValue(upId));
          const cachedName = state.itemCache.get(String(upId));
          if (cachedName) {
            fields.push(cachedName);
          }
        });
      }
      if (view === "worldBosses") {
        if (Array.isArray(item.bossIds)) {
          item.bossIds.forEach((bid) => fields.push(displayValue(bid)));
        }
        if (Array.isArray(item.bossNames)) {
          item.bossNames.forEach((bn) => fields.push(displayValue(bn)));
        }
        if (item.activeBossId) {
          fields.push(displayValue(item.activeBossId));
        }
        if (item.activeBossName) {
          fields.push(displayValue(item.activeBossName));
        }
        if (item.officialSeasonMark === 1) {
          fields.push("正式赛季");
        }
      }
      return fields.join(" ").toLocaleLowerCase("zh-CN").includes(query);
    });

    const sortMode = state.operationsSort || "status";
    const statusRank = {
      open: 0,
      upcoming: 1,
      inconsistent: 2,
      disabled: 3,
      ended: 4
    };
    return filtered.slice().sort((a, b) => {
      if (sortMode === "status") {
        const ra = statusRank[operationEffectiveState(a, now).key] ?? 9;
        const rb = statusRank[operationEffectiveState(b, now).key] ?? 9;
        if (ra !== rb) {
          return ra - rb;
        }
      } else if (sortMode === "end") {
        const ea = a && a.endAt ? (toDate(a.endAt)?.getTime() ?? Number.MAX_SAFE_INTEGER) : Number.MAX_SAFE_INTEGER;
        const eb = b && b.endAt ? (toDate(b.endAt)?.getTime() ?? Number.MAX_SAFE_INTEGER) : Number.MAX_SAFE_INTEGER;
        if (ea !== eb) {
          return ea - eb;
        }
      }
      return (Number(a && a.id) || 0) - (Number(b && b.id) || 0);
    });
  }

  function renderOperationsHeader(view) {
    const head = byId("operations-table-head");
    clearNode(head);
    const row = createNode("tr");
    const labels =
      view === "pools"
        ? ["项目", "UP", "有效状态", "GM 排期", "启用", "操作"]
        : view === "worldBosses"
          ? ["赛季", "官方/Boss 队列", "有效状态", "GM 排期", "启用", "操作"]
          : ["项目", "有效状态", "GM 排期", "启用", "操作"];
    labels.forEach((label) => {
      const cell = createNode("th", null, label);
      cell.scope = "col";
      row.appendChild(cell);
    });
    head.appendChild(row);
  }

  function createOperationRow(item, kind) {
    const id = validOperationId(item.id);
    const key = operationKey(kind, item.id);
    const row = document.createElement("tr");
    row.className = "operation-row";
    row.dataset.operationKey = key;
    if (state.operationsSavingKey === key) {
      row.classList.add("is-saving");
    }

    row.appendChild(createOperationIdentityCell(item, kind));
    if (kind === "pools") {
      row.appendChild(createOperationUpCell(item.upIds));
    } else if (kind === "worldBosses") {
      row.appendChild(createOperationWorldBossCell(item, kind, id, key));
    }
    row.appendChild(createOperationStatusCell(item));
    row.appendChild(createOperationScheduleCell(item));
    row.appendChild(createOperationEnabledCell(item, kind, id, key));
    row.appendChild(createOperationActionsCell(item, kind, id, key));
    return row;
  }

  function createOperationWorldBossCell(item, kind, id, key) {
    const cell = createNode("td", "operation-up");
    const list = createNode("span", "up-list");
    const isOfficial = Number(item.officialSeasonMark) === 1;
    list.appendChild(
      createNode(
        "span",
        isOfficial ? "wb-official-badge is-official" : "wb-official-badge",
        isOfficial ? "正式赛季" : "扩展/测试"
      )
    );
    const active = state.activeWorldBoss;
    let activeBossId = Number(item.activeBossId) || 0;
    let activeBossName = item.activeBossName || "";
    if (!activeBossId && item.open && active && active.open && Number(active.seasonId) === Number(item.id)) {
      activeBossId = Number(active.bossId) || 0;
      activeBossName = active.bossName || "";
    }
    const bossIds = Array.isArray(item.bossIds) ? item.bossIds : [];
    const bossNames = Array.isArray(item.bossNames) ? item.bossNames : [];
    const pinnedBossId = Number(item.bossId) || 0;
    const seenBoss = new Set();
    for (let i = 0; i < bossIds.length; i += 1) {
      const bid = Number(bossIds[i]) || 0;
      if (bid <= 0 || seenBoss.has(bid)) {
        continue;
      }
      seenBoss.add(bid);
      const isCurrent = item.open && bid === activeBossId;
      const bName = bossNames[i] || (isCurrent ? activeBossName : "");
      const label = isCurrent
        ? `当期 #${bid} ${bName}`.trim()
        : (bName ? `#${bid} ${bName}` : `#${bid}`);
      const chip = createNode(
        "button",
        isCurrent ? "up-chip boss-switch-chip is-current-boss" : "up-chip boss-switch-chip",
        label
      );
      chip.type = "button";
      chip.setAttribute("aria-pressed", String(isCurrent));
      chip.title = isCurrent
        ? `当前生效 Boss：#${bid}${pinnedBossId === bid ? "（GM 指定）" : ""}`
        : `点击切换当期 Boss 为 #${bid}${bName ? " " + bName : ""}`;
      chip.disabled = id === null || state.operationsSavingKey !== null || isCurrent;
      chip.addEventListener("click", () => {
        void saveOperationState({
          kind,
          id,
          key,
          enabled: true,
          startAt: item.startAt || null,
          endAt: item.endAt || null,
          bossId: bid,
          reason: `切换当期 Boss 为 #${bid}`
        });
      });
      list.appendChild(chip);
    }
    if (pinnedBossId > 0 && item.enabled === true) {
      const unpinBtn = createNode("button", "up-chip boss-switch-chip is-unpin", "按周轮换");
      unpinBtn.type = "button";
      unpinBtn.title = "取消固定当前 Boss，改回按周自动步进";
      unpinBtn.disabled = id === null || state.operationsSavingKey !== null;
      unpinBtn.addEventListener("click", () => {
        void saveOperationState({
          kind,
          id,
          key,
          enabled: true,
          startAt: item.startAt || null,
          endAt: item.endAt || null,
          bossId: 0,
          reason: "取消固定 Boss，恢复排期内按周轮换"
        });
      });
      list.appendChild(unpinBtn);
    }
    cell.appendChild(list);
    return cell;
  }

  function createOperationIdentityCell(item, kind) {
    const cell = createNode("td", "operation-identity");
    const nameNode = createNode(
      "strong",
      "operation-name",
      hasDisplayValue(item.name) ? item.name : "未命名项目"
    );
    if (hasDisplayValue(item.alias)) {
      nameNode.title = `原表备注：${item.alias}`;
    }
    cell.appendChild(nameNode);
    const metaRow = createNode("span", "operation-meta-row");
    metaRow.appendChild(
      createNode("span", "operation-id mono", `ID ${displayValue(item.id)}`)
    );
    if (kind === "activities") {
      const isResident = item.isResident === true;
      metaRow.appendChild(
        createNode(
          "span",
          `operation-kind-badge ${isResident ? "is-resident" : "is-timed"}`,
          isResident ? "常驻" : "限时"
        )
      );
    }
    cell.appendChild(metaRow);
    return cell;
  }

  function createOperationUpCell(upIdsValue) {
    const cell = createNode("td", "operation-up");
    const upIds = Array.isArray(upIdsValue) ? upIdsValue : [];
    if (!upIds.length) {
      cell.textContent = "—";
      return cell;
    }
    const list = createNode("span", "up-list");
    upIds.forEach((upId) => {
      const cachedName = state.itemCache.get(String(upId));
      const label = cachedName ? `${cachedName}（${upId}）` : displayValue(upId);
      list.appendChild(createNode("span", "up-chip", label));
    });
    cell.appendChild(list);
    return cell;
  }

  function operationEffectiveState(item, now = operationsServerNowMs()) {
    const isWorldBoss = Array.isArray(item.bossIds);
    if (item.enabled !== true) {
      if (isWorldBoss) {
        if (item.mode === "closed") {
          return { key: "disabled", label: "GM 已关闭", tone: "closed" };
        }
        if (item.open === true) {
          return { key: "open", label: "自动轮换中", tone: "open" };
        }
        return { key: "ended", label: "自动待命", tone: "closed" };
      }
      return { key: "disabled", label: "GM 已关闭", tone: "closed" };
    }
    const start = item.startAt ? toDate(item.startAt) : null;
    const end = item.endAt ? toDate(item.endAt) : null;
    if ((item.startAt && !start) || (item.endAt && !end)) {
      return { key: "inconsistent", label: "时间待核对", tone: "unknown" };
    }
    if (start && start.getTime() > now) {
      return { key: "upcoming", label: "未开始", tone: "upcoming" };
    }
    if (end && end.getTime() <= now) {
      return { key: "ended", label: "已结束", tone: "closed" };
    }
    if (item.open === true) {
      return { key: "open", label: "当前开放", tone: "open" };
    }
    if (item.open === false) {
      return { key: "inconsistent", label: "待核对", tone: "unknown" };
    }
    return { key: "inconsistent", label: "状态未知", tone: "unknown" };
  }

  function createOperationStatusCell(item) {
    const cell = createNode("td", "operation-status-cell");
    const status = createNode("div", "operation-status-stack");
    const effective = createNode("div", "effective-status-row");
    effective.appendChild(createNode("span", "operation-field-label", "GM 排期"));
    const effectiveState = operationEffectiveState(item);
    effective.appendChild(
      createNode(
        "span",
        `operation-state operation-state-effective-${effectiveState.tone}`,
        effectiveState.label
      )
    );
    status.appendChild(effective);
    const serverRow = createNode("div", "effective-status-row");
    serverRow.appendChild(createNode("span", "operation-field-label", "服务端"));
    serverRow.appendChild(openStatusBadge(item.open));
    status.appendChild(serverRow);
    cell.appendChild(status);
    return cell;
  }

  function describeOperationCountdown(startMs, endMs, now) {
    if (startMs !== null && startMs > now) {
      return {
        className: "operation-countdown operation-countdown-upcoming",
        text: `距开始 ${formatDurationShort((startMs - now) / 1000)}`
      };
    }
    if (endMs !== null && endMs <= now) {
      return {
        className: "operation-countdown operation-countdown-ended",
        text: "已到结束时间"
      };
    }
    if (endMs !== null && endMs > now) {
      return {
        className: "operation-countdown operation-countdown-open",
        text: `剩余 ${formatDurationShort((endMs - now) / 1000)}`
      };
    }
    return {
      className: "operation-countdown operation-countdown-open",
      text: "常驻开放中"
    };
  }

  function refreshOperationCountdowns() {
    const body = byId("operations-body");
    if (!body) {
      return;
    }
    const now = operationsServerNowMs();
    body.querySelectorAll(".operation-countdown").forEach((node) => {
      const rawStart = node.dataset.startMs;
      const rawEnd = node.dataset.endMs;
      const startMs = rawStart ? Number(rawStart) : null;
      const endMs = rawEnd ? Number(rawEnd) : null;
      const next = describeOperationCountdown(
        Number.isFinite(startMs) ? startMs : null,
        Number.isFinite(endMs) ? endMs : null,
        now
      );
      node.className = next.className;
      node.textContent = next.text;
    });
  }

  function createOperationScheduleCell(item) {
    const cell = createNode("td", "operation-schedule");
    cell.appendChild(
      createTimeEntry(
        "开始",
        item.startAt ? formatOperationDateTime(item.startAt) : "立即开始"
      )
    );
    cell.appendChild(
      createTimeEntry(
        "结束",
        item.endAt ? formatOperationDateTime(item.endAt) : "不限结束"
      )
    );
    const now = operationsServerNowMs();
    const effective = operationEffectiveState(item, now);
    const start = item.startAt ? toDate(item.startAt) : null;
    const end = item.endAt ? toDate(item.endAt) : null;
    if (effective.key === "open" || effective.key === "upcoming") {
      const startMs = start ? start.getTime() : null;
      const endMs = end ? end.getTime() : null;
      const info = describeOperationCountdown(startMs, endMs, now);
      const countdown = createNode("span", info.className, info.text);
      if (startMs !== null) {
        countdown.dataset.startMs = String(startMs);
      }
      if (endMs !== null) {
        countdown.dataset.endMs = String(endMs);
      }
      cell.appendChild(countdown);
    }
    cell.appendChild(createNode("span", "operation-timezone-hint", "北京时间 UTC+8"));
    return cell;
  }

  function formatOperationDateTime(value) {
    const date = toDate(value);
    return date ? operationDateTimeFormatter.format(date) : displayValue(value);
  }

  function createTimeEntry(label, value) {
    const entry = createNode("span", "operation-time");
    entry.appendChild(createNode("span", "operation-field-label", label));
    entry.appendChild(createNode("span", null, value));
    return entry;
  }

  function createOperationEnabledCell(item, kind, id, key) {
    const cell = createNode("td", "operation-enabled-cell");
    const label = createNode("label", "operation-enabled-switch");
    const input = document.createElement("input");
    input.type = "checkbox";
    input.className = "operation-enabled-input";
    input.checked = item.enabled === true;
    input.setAttribute("role", "switch");
    input.setAttribute(
      "aria-label",
      `${hasDisplayValue(item.name) ? item.name : "项目"} GM 排期启用开关`
    );
    input.disabled =
      id === null || state.operationsSavingKey !== null;
    const track = createNode("span", "operation-switch-track");
    const copy = createNode(
      "span",
      "operation-switch-copy",
      item.enabled === true ? "已启用" : "已停用"
    );
    input.addEventListener("change", () => {
      void saveOperationState({
        kind,
        id,
        key,
        enabled: input.checked,
        startAt: item.startAt || null,
        endAt: item.endAt || null,
        bossId: kind === "worldBosses" ? (Number(item.bossId) || 0) : 0,
        reason: ""
      });
    });
    label.appendChild(input);
    label.appendChild(track);
    label.appendChild(copy);
    cell.appendChild(label);
    return cell;
  }

  function createOperationActionsCell(item, kind, id, key) {
    const cell = createNode("td", "operation-controls");
    const actions = createNode("div", "operation-action-grid");
    const scheduleButton = createNode(
      "button",
      "button button-primary button-small",
      "设置时间"
    );
    scheduleButton.type = "button";
    scheduleButton.disabled = id === null || state.operationsSavingKey !== null;
    scheduleButton.addEventListener("click", () => {
      openOperationScheduleDialog(kind, item, key);
    });

    const openForeverButton = createNode(
      "button",
      "button button-quiet button-small",
      "常开"
    );
    openForeverButton.type = "button";
    openForeverButton.disabled =
      id === null ||
      state.operationsSavingKey !== null ||
      (item.enabled === true && !item.startAt && !item.endAt);
    openForeverButton.addEventListener("click", () => {
      void saveOperationState({
        kind,
        id,
        key,
        enabled: true,
        startAt: null,
        endAt: null,
        reason: ""
      });
    });

    const disableButton = createNode(
      "button",
      "button button-quiet button-small",
      "关闭"
    );
    disableButton.type = "button";
    disableButton.disabled =
      id === null ||
      state.operationsSavingKey !== null ||
      item.enabled !== true;
    disableButton.addEventListener("click", () => {
      void saveOperationState({
        kind,
        id,
        key,
        enabled: false,
        startAt: item.startAt || null,
        endAt: item.endAt || null,
        bossId: kind === "worldBosses" ? (Number(item.bossId) || 0) : 0,
        reason: ""
      });
    });

    actions.appendChild(scheduleButton);
    actions.appendChild(openForeverButton);
    actions.appendChild(disableButton);
    if (kind === "worldBosses") {
      const autoButton = createNode(
        "button",
        "button button-quiet button-small",
        "自动轮换"
      );
      autoButton.type = "button";
      autoButton.disabled =
        id === null ||
        state.operationsSavingKey !== null ||
        (item.enabled !== true && (!item.mode || item.mode === "auto"));
      autoButton.addEventListener("click", () => {
        void saveOperationState({
          kind,
          id,
          key,
          mode: "auto",
          reason: "恢复默认自动轮换"
        });
      });
      actions.appendChild(autoButton);
    }
    cell.appendChild(actions);

    const feedback = createNode("p", "feedback operation-row-feedback");
    feedback.setAttribute("role", "status");
    feedback.setAttribute("aria-live", "polite");
    feedback.hidden = true;
    const savedFeedback = state.operationsRowFeedback.get(key);
    if (savedFeedback) {
      setFeedback(feedback, savedFeedback.message, savedFeedback.tone);
    }
    cell.appendChild(feedback);
    return cell;
  }

  function openOperationScheduleDialog(kind, item, key) {
    const id = validOperationId(item.id);
    if (id === null || state.operationsSavingKey !== null) {
      return;
    }
    state.operationScheduleContext = { kind, id, key, item };
    const kindLabel =
      kind === "pools" ? "卡池" : kind === "worldBosses" ? "总力赛季" : "活动";
    byId("operation-schedule-dialog-title").textContent =
      `设置${kindLabel}排期`;
    byId("operation-schedule-target").textContent =
      `${kindLabel} · ${hasDisplayValue(item.name) ? item.name : "未命名项目"} · ID ${id}`;
    byId("operation-schedule-enabled").checked = item.enabled === true;
    byId("operation-schedule-start").value = beijingDateTimeLocalValue(item.startAt);
    byId("operation-schedule-end").value = beijingDateTimeLocalValue(item.endAt);
    byId("operation-schedule-reason").value = "";
    setFeedback("operation-schedule-feedback", "");
    setFeedback("operations-feedback", "");
    updateOperationReasonMeta();
    const dialog = byId("operation-schedule-dialog");
    if (!dialog.open) {
      dialog.showModal();
    }
    window.setTimeout(() => byId("operation-schedule-start").focus(), 0);
  }

  function beijingDateTimeLocalValue(value) {
    if (!hasDisplayValue(value)) {
      return "";
    }
    const date = toDate(value);
    if (!date) {
      return "";
    }
    const beijing = new Date(date.getTime() + BEIJING_OFFSET_MS);
    return beijing.toISOString().slice(0, 19);
  }

  function beijingLocalToISOString(value) {
    if (!value) {
      return null;
    }
    const match =
      /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d{1,3}))?)?$/.exec(
        String(value)
      );
    if (!match) {
      throw new Error("排期时间格式无效，请使用北京时间选择器。");
    }
    const milliseconds = Number(`${match[7] || ""}000`.slice(0, 3));
    const utcMilliseconds =
      Date.UTC(
        Number(match[1]),
        Number(match[2]) - 1,
        Number(match[3]),
        Number(match[4]),
        Number(match[5]),
        Number(match[6] || "0"),
        Number(milliseconds)
      ) - BEIJING_OFFSET_MS;
    if (!Number.isFinite(utcMilliseconds)) {
      throw new Error("排期时间无法转换。");
    }
    const epochSeconds = utcMilliseconds / 1000;
    if (epochSeconds > MAX_OPERATION_EPOCH_SECONDS) {
      throw new Error("排期时间最晚可设置至北京时间2038年1月19日11:14:07。");
    }
    return new Date(utcMilliseconds).toISOString();
  }

  function updateOperationReasonMeta() {
    const input = byId("operation-schedule-reason");
    const meta = byId("operation-schedule-reason-meta");
    if (!input || !meta) {
      return;
    }
    const bytes = utf8ByteLength(input.value);
    meta.textContent = `${bytes}/256 UTF-8 字节`;
    meta.classList.toggle("is-over-limit", bytes > 256);
    input.setAttribute("aria-invalid", String(bytes > 256));
  }

  async function saveOperationScheduleDialog() {
    const context = state.operationScheduleContext;
    if (!context) {
      return;
    }
    let startAt;
    let endAt;
    try {
      startAt = beijingLocalToISOString(
        byId("operation-schedule-start").value
      );
      endAt = beijingLocalToISOString(
        byId("operation-schedule-end").value
      );
    } catch (error) {
      setFeedback(
        "operation-schedule-feedback",
        apiErrorMessage(error),
        "error"
      );
      return;
    }
    if (startAt && endAt && Date.parse(endAt) <= Date.parse(startAt)) {
      setFeedback(
        "operation-schedule-feedback",
        "结束时间必须晚于开始时间；留空结束表示不限结束。",
        "error"
      );
      byId("operation-schedule-end").focus();
      return;
    }
    const reason = byId("operation-schedule-reason").value.trim();
    if (utf8ByteLength(reason) > 256) {
      setFeedback(
        "operation-schedule-feedback",
        "操作备注不能超过 256 UTF-8 字节。",
        "error"
      );
      byId("operation-schedule-reason").focus();
      return;
    }
    const saved = await saveOperationState({
      kind: context.kind,
      id: context.id,
      key: context.key,
      enabled: byId("operation-schedule-enabled").checked,
      startAt,
      endAt,
      bossId: context.kind === "worldBosses" ? (Number(context.item && context.item.bossId) || 0) : 0,
      reason,
      dialogFeedback: byId("operation-schedule-feedback")
    });
    if (saved) {
      byId("operation-schedule-dialog").close("saved");
    }
  }

  function validOperationId(value) {
    const id = Number(value);
    return Number.isInteger(id) && id > 0 && id <= 2147483647 ? id : null;
  }

  function utf8ByteLength(value) {
    return new TextEncoder().encode(String(value)).length;
  }

  function operationKey(kind, id) {
    return `${kind}:${String(id)}`;
  }

  function getOperation(kind, id) {
    return state.operations[kind].find(
      (item) => String(item.id) === String(id)
    );
  }

  function markOperationsUnverified() {
    setStatus("operations-authority-state", "待核对 · 未同步", "negative");
    const updated = byId("operations-updated");
    updated.textContent = state.operationsUpdatedAt
      ? `待核对 · 数据停留于 ${shortClock(state.operationsUpdatedAt)}`
      : "待核对 · 尚无已确认数据";
    updated.classList.add("freshness-stale");
  }

  function normalizeOperationBoundary(value) {
    if (!hasDisplayValue(value)) {
      return null;
    }
    const date = toDate(value);
    if (!date) {
      throw new Error("存在无法解析的排期时间。");
    }
    return date.toISOString();
  }

  function operationBoundaryMatches(left, right) {
    if (!left && !right) {
      return true;
    }
    if (!left || !right) {
      return false;
    }
    const leftDate = toDate(left);
    const rightDate = toDate(right);
    return Boolean(
      leftDate &&
      rightDate &&
      leftDate.getTime() === rightDate.getTime()
    );
  }

  async function openAllOperations(kind) {
    if (state.operationsSavingKey !== null) {
      return;
    }
    const isPool = kind === "pools";
    const label = isPool ? "卡池" : "活动";
    const unit = isPool ? "个" : "项";
    const endpoint = isPool
      ? "/api/operations/pools/open-all"
      : "/api/operations/activities/open-all";
    const buttonId = isPool ? "open-all-pools-button" : "open-all-activities-button";
    const items = Array.isArray(state.operations[kind]) ? state.operations[kind] : [];
    const notAlwaysOpen = items.filter(
      (item) => item && !(item.enabled === true && !item.startAt && !item.endAt)
    );
    if (!notAlwaysOpen.length) {
      setFeedback("operations-feedback", `全部${label}当前已处于常开状态。`, "info");
      return;
    }
    const notOpenCount = items.filter((item) => item && item.open !== true).length;
    const scopeHint = isPool ? "" : "（含限时活动与常驻活动）";
    const confirmed = window.confirm(
      `确认一键开启全部${label}？\n\n全部 ${items.length} ${unit}${label}${scopeHint}中，当前有 ${notOpenCount} ${unit}未开放；本次将全部设为「常开」（启用并清空起止时间），立即生效。`
    );
    if (!confirmed) {
      return;
    }

    const button = byId(buttonId);
    state.operationsSavingKey = `${kind}:open-all`;
    setButtonBusy(button, true, "正在开启…");
    setButtonBusy(byId("refresh-operations-button"), true, "保存中…");
    renderOperations();
    setFeedback("operations-feedback", `正在一键开启全部${label}并同步排期…`, "info");

    try {
      const response = await requestJSON(endpoint, {
        method: "POST",
        body: { reason: `GM 一键开启全部${label}` }
      });
      if (!response || response.accepted !== true) {
        throw new Error(`服务端未确认一键开启${label}操作。`);
      }
      const reloaded = await loadOperations({ quiet: true, fromSave: true });
      if (!reloaded) {
        markOperationsUnverified();
        setFeedback(
          "operations-feedback",
          `已提交一键开启全部${label}，但自动刷新失败，请手动点击“刷新排期”确认。`,
          "error"
        );
        return;
      }
      const delivery = describeOperationDelivery(response.delivery);
      setFeedback(
        "operations-feedback",
        `已一键开启 ${formatNumber(response.changed)} ${unit}${label}（共 ${formatNumber(response.total)} ${unit}）。${delivery.message}`,
        delivery.tone
      );
    } catch (error) {
      markOperationsUnverified();
      setFeedback(
        "operations-feedback",
        `${apiErrorMessage(error)} 批量开启结果待核对，请刷新实际排期。`,
        "error"
      );
    } finally {
      state.operationsSavingKey = null;
      setButtonBusy(button, false);
      setButtonBusy(byId("refresh-operations-button"), false);
      renderOperations();
    }
  }

  async function closeAllOperations(kind) {
    if (state.operationsSavingKey !== null) {
      return;
    }
    const isPool = kind === "pools";
    const label = isPool ? "卡池" : "活动";
    const unit = isPool ? "个" : "项";
    const endpoint = isPool
      ? "/api/operations/pools/close-all"
      : "/api/operations/activities/close-all";
    const buttonId = isPool ? "close-all-pools-button" : "close-all-activities-button";
    const items = Array.isArray(state.operations[kind]) ? state.operations[kind] : [];
    const enabledItems = items.filter((item) => item && item.enabled === true);
    if (!enabledItems.length) {
      setFeedback("operations-feedback", `全部${label}当前已处于关闭状态。`, "info");
      return;
    }
    const openCount = enabledItems.filter((item) => item && item.open === true).length;
    const scopeHint = isPool ? "" : "（含限时活动与常驻活动）";
    const confirmed = window.confirm(
      `确认一键关闭全部${label}？\n\n当前有 ${openCount} ${unit}开放中、${enabledItems.length} ${unit}已启用${label}${scopeHint}将被设为停用（原有排期时间会保留，随时可在列表中重新开启任意${label}）。`
    );
    if (!confirmed) {
      return;
    }

    const button = byId(buttonId);
    state.operationsSavingKey = `${kind}:close-all`;
    setButtonBusy(button, true, "正在关闭…");
    setButtonBusy(byId("refresh-operations-button"), true, "保存中…");
    renderOperations();
    setFeedback("operations-feedback", `正在一键关闭全部${label}并同步排期…`, "info");

    try {
      const response = await requestJSON(endpoint, {
        method: "POST",
        body: { reason: `GM 一键关闭全部${label}` }
      });
      if (!response || response.accepted !== true) {
        throw new Error(`服务端未确认一键关闭${label}操作。`);
      }
      const reloaded = await loadOperations({ quiet: true, fromSave: true });
      if (!reloaded) {
        markOperationsUnverified();
        setFeedback(
          "operations-feedback",
          `已提交一键关闭全部${label}，但自动刷新失败，请手动点击“刷新排期”确认。`,
          "error"
        );
        return;
      }
      const delivery = describeOperationDelivery(response.delivery);
      setFeedback(
        "operations-feedback",
        `已一键关闭 ${formatNumber(response.changed)} ${unit}${label}（共 ${formatNumber(response.total)} ${unit}）。${delivery.message}`,
        delivery.tone
      );
    } catch (error) {
      markOperationsUnverified();
      setFeedback(
        "operations-feedback",
        `${apiErrorMessage(error)} 批量关闭结果待核对，请刷新实际排期。`,
        "error"
      );
    } finally {
      state.operationsSavingKey = null;
      setButtonBusy(button, false);
      setButtonBusy(byId("refresh-operations-button"), false);
      renderOperations();
    }
  }

  async function restoreWorldBossAutoRotation() {
    if (state.operationsSavingKey !== null) {
      return;
    }
    const overridden = state.operations.worldBosses.filter(
      (item) => item && (item.enabled === true || (item.mode && item.mode !== "auto"))
    );
    if (!overridden.length) {
      setFeedback("operations-feedback", "总力挑战当前已处于默认自动轮换状态。", "info");
      return;
    }
    for (const item of overridden) {
      const id = validOperationId(item.id);
      if (id === null) {
        continue;
      }
      const ok = await saveOperationState({
        kind: "worldBosses",
        id,
        key: operationKey("worldBosses", id),
        mode: "auto",
        reason: "恢复默认自动轮换"
      });
      if (!ok) {
        return;
      }
    }
  }

  async function saveOperationState(context) {
    if (state.operationsSavingKey !== null) {
      return false;
    }
    const { kind, id, key, enabled, mode = "", bossId = 0, reason = "", dialogFeedback } = context;
    const apiKind =
      kind === "pools" ? "pool" : kind === "worldBosses" ? "worldboss" : "activity";
    const targetBossId = apiKind === "worldboss" ? (Number(bossId) || 0) : 0;
    const isModeUpdate = typeof mode === "string" && mode !== "";
    let startAt = null;
    let endAt = null;
    if (!isModeUpdate) {
      try {
        startAt = normalizeOperationBoundary(context.startAt);
        endAt = normalizeOperationBoundary(context.endAt);
      } catch (error) {
        setFeedback(dialogFeedback || "operations-feedback", apiErrorMessage(error), "error");
        return false;
      }
    }
    if (id === null) {
      setFeedback(dialogFeedback || "operations-feedback", "当前项目缺少有效 ID，无法保存。", "error");
      return false;
    }
    if (!isModeUpdate && typeof enabled !== "boolean") {
      setFeedback(dialogFeedback || "operations-feedback", "启用状态无效，无法保存。", "error");
      return false;
    }
    if (!isModeUpdate && startAt && endAt && Date.parse(endAt) <= Date.parse(startAt)) {
      setFeedback(
        dialogFeedback || "operations-feedback",
        "结束时间必须晚于开始时间；留空结束表示不限结束。",
        "error"
      );
      return false;
    }
    if (utf8ByteLength(reason) > 256) {
      setFeedback(
        dialogFeedback || "operations-feedback",
        "操作备注不能超过 256 UTF-8 字节。",
        "error"
      );
      return false;
    }

    const current = getOperation(kind, id);
    if (
      !isModeUpdate &&
      current &&
      current.enabled === enabled &&
      operationBoundaryMatches(current.startAt, startAt) &&
      operationBoundaryMatches(current.endAt, endAt) &&
      (apiKind !== "worldboss" || (Number(current.bossId) || 0) === targetBossId) &&
      !reason
    ) {
      setFeedback(
        dialogFeedback || "operations-feedback",
        "排期设置未发生变化。",
        "info"
      );
      return false;
    }

    state.operationsSavingKey = key;
    state.operationsRowFeedback.set(key, {
      message: "正在保存排期…",
      tone: "info"
    });
    setButtonBusy(byId("refresh-operations-button"), true, "保存中…");
    const saveButton = byId("operation-schedule-save");
    const scheduleControls = [
      "operation-schedule-enabled",
      "operation-schedule-start",
      "operation-schedule-end",
      "operation-schedule-reason",
      "operation-schedule-open-forever",
      "operation-schedule-disable",
      "operation-schedule-cancel"
    ].map((controlId) => byId(controlId));
    scheduleControls.forEach((control) => {
      control.disabled = true;
    });
    setCompositeButtonBusy(saveButton, true);
    setFeedback(
      dialogFeedback || "operations-feedback",
      "正在保存排期，完成后刷新实际排期…",
      "info"
    );

    const requestBody = isModeUpdate
      ? { kind: apiKind, id, mode, reason }
      : apiKind === "worldboss"
        ? { kind: apiKind, id, enabled, startAt, endAt, bossId: targetBossId, reason }
        : { kind: apiKind, id, enabled, startAt, endAt, reason };

    try {
      const response = await requestJSON("/api/operations/state", {
        method: "POST",
        body: requestBody
      });
      if (
        !response ||
        response.accepted !== true ||
        response.kind !== apiKind ||
        Number(response.id) !== id ||
        (isModeUpdate ? response.mode !== mode : response.enabled !== enabled) ||
        (apiKind === "worldboss" && !isModeUpdate && (Number(response.bossId) || 0) !== targetBossId)
      ) {
        throw new Error("服务端未确认本次 GM 排期保存。");
      }

      const readBackOk = await loadOperations({
        quiet: true,
        fromSave: true
      });
      if (!readBackOk) {
        markOperationsUnverified();
        state.operationsRowFeedback.set(key, {
          message: "保存请求已返回，但刷新实际排期失败；结果待核对，请手动刷新。",
          tone: "error"
        });
        setFeedback(
          dialogFeedback || "operations-feedback",
          "保存请求已返回，但刷新实际排期失败。结果待核对，请手动刷新确认。",
          "error"
        );
        return false;
      }

      const authoritative = getOperation(kind, id);
      if (
        !authoritative ||
        (isModeUpdate
          ? authoritative.mode !== mode
          : authoritative.enabled !== enabled ||
            !operationBoundaryMatches(authoritative.startAt, startAt) ||
            !operationBoundaryMatches(authoritative.endAt, endAt) ||
            (apiKind === "worldboss" && (Number(authoritative.bossId) || 0) !== targetBossId))
      ) {
        markOperationsUnverified();
        state.operationsRowFeedback.set(key, {
          message: "刷新到的排期与保存设置不一致；结果待核对，请手动刷新。",
          tone: "error"
        });
        setFeedback(
          dialogFeedback || "operations-feedback",
          "保存后刷新到的启用状态或时间边界不一致。结果待核对，请手动刷新。",
          "error"
        );
        return false;
      }

      const delivery = describeOperationDelivery(response.delivery);
      state.operationsRowFeedback.set(key, {
        message: `排期已保存并回读。${delivery.message}`,
        tone: delivery.tone
      });
      const apiKindLabel =
        apiKind === "pool" ? "卡池" : apiKind === "worldboss" ? "总力赛季" : "活动";
      setFeedback(
        dialogFeedback || "operations-feedback",
        `${apiKindLabel} ${id} 的 GM 排期已保存并回读。${delivery.message}`,
        delivery.tone
      );
      return true;
    } catch (error) {
      markOperationsUnverified();
      state.operationsRowFeedback.set(key, {
        message: "保存失败，结果待核对；请刷新读取实际排期。",
        tone: "error"
      });
      setFeedback(
        dialogFeedback || "operations-feedback",
        `${apiErrorMessage(error)} 保存结果待核对，请刷新实际排期。`,
        "error"
      );
      return false;
    } finally {
      state.operationsSavingKey = null;
      scheduleControls.forEach((control) => {
        control.disabled = false;
      });
      setCompositeButtonBusy(saveButton, false);
      setButtonBusy(byId("refresh-operations-button"), false);
      renderOperations();
    }
  }

  function describeOperationDelivery(delivery) {
    if (!delivery || typeof delivery !== "object") {
      return { message: "尚未返回在线推送结果。", tone: "info" };
    }
    const messages = {
      sent: `已向 ${formatNumber(delivery.sent)} 个在线连接发送运营更新。`,
      partial: `运营更新已发送 ${formatNumber(delivery.sent)} 路，排队 ${formatNumber(delivery.pending)} 路，失败 ${formatNumber(delivery.failed)} 路。`,
      pending: "运营更新已排队，等待在线连接发送。",
      failed: "运营配置在线发送失败。",
      skipped: "本轮运营通知已跳过。",
      offline: "当前没有可用在线连接，登录时将读取此排期。",
      unavailable: "在线推送通道暂不可用。"
    };
    const tone = delivery.state === "failed" || delivery.state === "partial"
      ? "error"
      : delivery.state === "sent" || delivery.state === "skipped"
        ? "success"
        : "info";
    return {
      message: messages[delivery.state] || "在线推送状态未知。",
      tone
    };
  }

  function openStatusBadge(open) {
    if (open === true) {
      return createNode(
        "span",
        "operation-state operation-state-open",
        "开放"
      );
    }
    if (open === false) {
      return createNode("span", "operation-state operation-state-closed", "关闭");
    }
    return createNode("span", "operation-state operation-state-unknown", "未知");
  }

  function syncEventLevelPills() {
    const current = (byId("event-level-filter").value || "").trim().toLowerCase();
    document.querySelectorAll("#event-level-pills [data-event-level]").forEach((button) => {
      const active = button.dataset.eventLevel === current;
      button.classList.toggle("is-active", active);
      button.setAttribute("aria-pressed", String(active));
    });
  }

  function bindEventStreamEvents() {
    byId("event-filter-form").addEventListener("submit", (event) => {
      event.preventDefault();
      if (validateEventFilters()) {
        syncEventLevelPills();
        setFeedback("events-feedback", "筛选条件已应用。", "success");
        connectEventStream();
      }
    });
    byId("event-level-filter").addEventListener("input", syncEventLevelPills);
    document.querySelectorAll("#event-level-pills [data-event-level]").forEach((button) => {
      button.addEventListener("click", () => {
        byId("event-level-filter").value = button.dataset.eventLevel;
        syncEventLevelPills();
        if (validateEventFilters()) {
          connectEventStream();
        }
      });
    });
    byId("event-filter-clear").addEventListener("click", () => {
      byId("event-uid-filter").value = "";
      byId("event-cmd-filter").value = "";
      byId("event-level-filter").value = "";
      const keywordInput = byId("event-keyword-filter");
      if (keywordInput) {
        keywordInput.value = "";
      }
      state.eventsKeyword = "";
      syncEventLevelPills();
      setFeedback("events-feedback", "筛选条件已清空。", "info");
      connectEventStream();
    });
    const keywordInput = byId("event-keyword-filter");
    if (keywordInput) {
      keywordInput.addEventListener("input", (event) => {
        state.eventsKeyword = event.currentTarget.value;
        applyEventKeywordFilter();
      });
    }
    const pauseButton = byId("event-pause-button");
    if (pauseButton) {
      pauseButton.addEventListener("click", toggleEventStreamPause);
    }
    const exportButton = byId("event-export-button");
    if (exportButton) {
      exportButton.addEventListener("click", exportVisibleEvents);
    }
    const clearButton = byId("event-clear-button");
    if (clearButton) {
      clearButton.addEventListener("click", () => {
        resetEventTable();
        showToast("已清空当前显示日志", "info");
      });
    }
  }

  function exportVisibleEvents() {
    const body = byId("events-body");
    if (!body) {
      return;
    }
    const lines = [];
    Array.from(body.querySelectorAll("tr.event-row-main")).forEach((row) => {
      if (!row.hidden && row.dataset.exportLine) {
        lines.push(row.dataset.exportLine);
      }
    });
    if (!lines.length) {
      showToast("当前没有可导出的日志记录。", "info");
      return;
    }
    const blob = new Blob([`\uFEFF${lines.join("\n")}\n`], {
      type: "text/plain;charset=utf-8"
    });
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    const stamp = new Date().toISOString().replace(/[-:]/g, "").slice(0, 15);
    link.href = url;
    link.download = `agf_gm_events_${stamp}.txt`;
    document.body.appendChild(link);
    link.click();
    link.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    showToast(`已导出 ${lines.length} 条日志`, "success");
  }

  function updateEventPauseButton() {
    const button = byId("event-pause-button");
    if (!button) {
      return;
    }
    button.classList.toggle("is-paused", state.eventsPaused);
    button.setAttribute("aria-pressed", String(state.eventsPaused));
    if (!state.eventsPaused) {
      button.textContent = "暂停滚动";
      return;
    }
    button.textContent =
      state.eventsBuffer.length > 0
        ? `继续接收 (+${state.eventsBuffer.length})`
        : "继续接收";
  }

  function toggleEventStreamPause() {
    state.eventsPaused = !state.eventsPaused;
    if (!state.eventsPaused && state.eventsBuffer.length > 0) {
      const pending = state.eventsBuffer.splice(0, state.eventsBuffer.length);
      pending.forEach((bufferedEvent) => {
        appendEvent(bufferedEvent);
      });
    }
    updateEventPauseButton();
    updateEventCountsDisplay();
  }

  function applyEventKeywordFilter() {
    const keyword = state.eventsKeyword.trim().toLocaleLowerCase("zh-CN");
    const body = byId("events-body");
    if (!body) {
      return;
    }
    let visibleCount = 0;
    Array.from(body.querySelectorAll("tr.event-row-main")).forEach((row) => {
      const matches = !keyword || (row.dataset.searchText || "").includes(keyword);
      row.hidden = !matches;
      const next = row.nextElementSibling;
      if (next && next.classList.contains("event-detail-row")) {
        if (!matches) {
          next.hidden = true;
        } else {
          next.hidden = !row.classList.contains("is-expanded");
        }
      }
      if (matches) {
        visibleCount += 1;
      }
    });
    const empty = byId("events-empty");
    if (empty) {
      if (state.eventsCount === 0) {
        empty.textContent = "尚无实时事件。连接成功后，新事件会自动显示。";
        empty.hidden = false;
      } else if (visibleCount === 0) {
        empty.textContent = `当前已收 ${state.eventsCount} 条日志，没有匹配“${state.eventsKeyword.trim()}”的记录。`;
        empty.hidden = false;
      } else {
        empty.hidden = true;
      }
    }
    updateEventCountsDisplay(visibleCount);
  }

  function updateEventCountsDisplay(visibleOverride) {
    const countNode = byId("events-count");
    if (!countNode) {
      return;
    }
    const keyword = state.eventsKeyword.trim();
    const visible =
      typeof visibleOverride === "number"
        ? visibleOverride
        : Array.from(byId("events-body").querySelectorAll("tr.event-row-main")).filter(
            (row) => !row.hidden
          ).length;
    const baseText = keyword
      ? `匹配 ${visible} / ${state.eventsCount} 条`
      : `${state.eventsCount} 条`;
    countNode.textContent =
      state.eventsPaused && state.eventsBuffer.length > 0
        ? `${baseText}（暂存 ${state.eventsBuffer.length}）`
        : baseText;
  }

  function validateEventFilters() {
    const uidText = byId("event-uid-filter").value.trim();
    const cmdText = byId("event-cmd-filter").value.trim();
    if (uidText) {
      const uid = Number(uidText);
      if (!Number.isSafeInteger(uid) || uid < 0 || uid > 2147483647) {
        setFeedback("events-feedback", "UID 筛选必须是非负整数。", "error");
        byId("event-uid-filter").focus();
        return false;
      }
    }
    if (cmdText) {
      const cmd = Number(cmdText);
      if (!Number.isSafeInteger(cmd) || cmd < 0) {
        setFeedback("events-feedback", "协议号筛选必须是非负整数。", "error");
        byId("event-cmd-filter").focus();
        return false;
      }
    }
    setFeedback("events-feedback", "");
    return true;
  }

  function connectEventStream() {
    disconnectEventStream();
    if (!state.authenticated || state.currentPage !== "events") {
      return;
    }

    resetEventTable();
    const params = new URLSearchParams();
    const uid = byId("event-uid-filter").value.trim();
    const cmd = byId("event-cmd-filter").value.trim();
    const level = byId("event-level-filter").value.trim();
    if (uid) {
      params.set("uid", uid);
    }
    if (cmd) {
      params.set("cmd", cmd);
    }
    if (level) {
      params.set("level", level);
    }

    const suffix = params.toString() ? `?${params.toString()}` : "";
    setStatus("event-connection-state", "正在连接", "warning");
    const source = new EventSource(`/api/events${suffix}`);
    state.eventSource = source;

    const handleEvent = (messageEvent) => {
      if (state.eventSource !== source || state.currentPage !== "events") {
        return;
      }
      parseAndAppendEvent(messageEvent.data);
    };

    source.addEventListener("open", () => {
      if (state.eventSource === source) {
        setStatus("event-connection-state", "实时连接", "positive");
      }
    });
    source.addEventListener("event", handleEvent);
    source.addEventListener("message", handleEvent);
    source.addEventListener("error", () => {
      if (state.eventSource === source) {
        setStatus("event-connection-state", "连接中断，正在重试", "warning");
      }
    });
  }

  function disconnectEventStream() {
    if (state.eventSource) {
      state.eventSource.close();
      state.eventSource = null;
    }
    state.eventsPaused = false;
    state.eventsBuffer = [];
    updateEventPauseButton();
    const status = byId("event-connection-state");
    if (status && state.currentPage !== "events") {
      setStatus(status, "尚未连接", "neutral");
    }
  }

  function resetEventTable() {
    state.eventsCount = 0;
    state.eventsBuffer = [];
    clearNode(byId("events-body"));
    const empty = byId("events-empty");
    if (empty) {
      empty.textContent = "尚无实时事件。连接成功后，新事件会自动显示。";
      empty.hidden = false;
    }
    updateEventPauseButton();
    updateEventCountsDisplay(0);
  }

  function parseAndAppendEvent(rawData) {
    if (!rawData) {
      return;
    }
    let event;
    try {
      event = JSON.parse(rawData);
    } catch (_error) {
      setFeedback("events-feedback", "收到无法解析的 SSE 事件。", "error");
      return;
    }
    if (!event || typeof event !== "object") {
      setFeedback("events-feedback", "收到空的 SSE 事件。", "error");
      return;
    }
    if (state.eventsPaused) {
      state.eventsBuffer.push(event);
      if (state.eventsBuffer.length > MAX_EVENT_ROWS) {
        state.eventsBuffer.shift();
      }
      updateEventPauseButton();
      updateEventCountsDisplay();
      return;
    }
    appendEvent(event);
  }

  function appendEvent(event) {
    const body = byId("events-body");
    const row = document.createElement("tr");
    row.className = "event-row-main";

    const timeText = formatEventTime(event.time);
    const timeCell = document.createElement("td");
    timeCell.className = "mono";
    timeCell.textContent = timeText;

    const levelCell = document.createElement("td");
    const levelText = hasDisplayValue(event.level) ? String(event.level) : "—";
    const normalizedLevel = levelText.toLowerCase();
    if (normalizedLevel === "warn" || normalizedLevel === "warning") {
      row.classList.add("event-row-warn");
    } else if (normalizedLevel === "error" || normalizedLevel === "fatal") {
      row.classList.add("event-row-error");
    }
    levelCell.appendChild(createEventLevelBadge(levelText));

    const actionText = displayValue(event.action);
    const actionCell = document.createElement("td");
    actionCell.textContent = actionText;

    const uidNum = Number(event.uid);
    const uidText = displayValue(event.uid);
    const uidCell = document.createElement("td");
    uidCell.className = "mono";
    uidCell.textContent = uidText;
    if (Number.isSafeInteger(uidNum) && uidNum > 0) {
      uidCell.classList.add("event-clickable-cell");
      uidCell.title = `点击按 UID ${uidNum} 筛选`;
      uidCell.addEventListener("click", (e) => {
        e.stopPropagation();
        byId("event-uid-filter").value = String(uidNum);
        if (validateEventFilters()) {
          showToast(`已按 UID ${uidNum} 筛选日志`, "info");
          connectEventStream();
        }
      });
    }

    const cmdNum = Number(event.cmd);
    const cmdText = displayValue(event.cmd);
    const cmdCell = document.createElement("td");
    cmdCell.className = "mono";
    cmdCell.textContent = cmdText;
    if (Number.isSafeInteger(cmdNum) && cmdNum > 0) {
      cmdCell.classList.add("event-clickable-cell");
      cmdCell.title = `点击按协议号 ${cmdNum} 筛选`;
      cmdCell.addEventListener("click", (e) => {
        e.stopPropagation();
        byId("event-cmd-filter").value = String(cmdNum);
        if (validateEventFilters()) {
          showToast(`已按协议号 ${cmdNum} 筛选日志`, "info");
          connectEventStream();
        }
      });
    }

    const messageText = displayValue(event.message);
    const messageCell = document.createElement("td");
    messageCell.className = "event-message";
    messageCell.textContent = messageText;

    const exportLine = `[${timeText}] [${levelText}] action=${actionText} uid=${uidText} cmd=${cmdText} ${messageText}`;
    row.dataset.exportLine = exportLine;
    row.dataset.searchText = `${timeText} ${levelText} ${actionText} ${uidText} ${cmdText} ${messageText}`.toLocaleLowerCase("zh-CN");
    const keyword = state.eventsKeyword.trim().toLocaleLowerCase("zh-CN");
    if (keyword && !row.dataset.searchText.includes(keyword)) {
      row.hidden = true;
    }

    row.addEventListener("click", () => {
      if (window.getSelection()?.toString()) {
        return;
      }
      const existing = row.nextElementSibling;
      if (existing && existing.classList.contains("event-detail-row")) {
        const willExpand = !row.classList.contains("is-expanded");
        row.classList.toggle("is-expanded", willExpand);
        existing.hidden = !willExpand;
        return;
      }
      const detailRow = createNode("tr", "event-detail-row");
      const detailCell = document.createElement("td");
      detailCell.colSpan = 6;
      const box = createNode("div", "event-detail-box");
      const head = createNode("div", "event-detail-head");
      head.appendChild(
        createNode(
          "span",
          "mono",
          `时间 ${timeText} · 级别 ${levelText} · 动作 ${actionText} · UID ${uidText} · CMD ${cmdText}`
        )
      );
      const copyBtn = createNode("button", "button button-quiet button-xs", "复制此条");
      copyBtn.type = "button";
      copyBtn.addEventListener("click", (e) => {
        e.stopPropagation();
        if (navigator.clipboard && navigator.clipboard.writeText) {
          navigator.clipboard
            .writeText(exportLine)
            .then(() => showToast("已复制该条日志", "success"))
            .catch(() => showToast("复制失败，请手动选中文本", "error"));
        }
      });
      head.appendChild(copyBtn);
      const pre = createNode("pre", "event-detail-pre", messageText);
      box.appendChild(head);
      box.appendChild(pre);
      detailCell.appendChild(box);
      detailRow.appendChild(detailCell);
      row.classList.add("is-expanded");
      row.insertAdjacentElement("afterend", detailRow);
    });

    row.appendChild(timeCell);
    row.appendChild(levelCell);
    row.appendChild(actionCell);
    row.appendChild(uidCell);
    row.appendChild(cmdCell);
    row.appendChild(messageCell);
    body.insertBefore(row, body.firstChild);

    state.eventsCount += 1;
    while (state.eventsCount > MAX_EVENT_ROWS) {
      const mainRows = body.querySelectorAll("tr.event-row-main");
      const oldest = mainRows[mainRows.length - 1];
      if (!oldest) {
        break;
      }
      const next = oldest.nextElementSibling;
      if (next && next.classList.contains("event-detail-row")) {
        next.remove();
      }
      oldest.remove();
      state.eventsCount -= 1;
    }
    applyEventKeywordFilter();
    if (hasDisplayValue(event.level)) {
      addEventLevelOption(String(event.level));
    }
  }

  function createEventLevelBadge(levelText) {
    const normalized = levelText.toLowerCase();
    const levelClass = normalized === "warning" ? "warn" : normalized;
    const badge = createNode(
      "span",
      "event-level",
      levelText
    );
    if (["info", "warn", "error", "fatal"].includes(levelClass)) {
      badge.classList.add(`event-level-${levelClass}`);
    }
    return badge;
  }

  function addEventLevelOption(level) {
    const options = byId("event-level-options");
    const exists = Array.from(options.options).some(
      (option) => option.value === level
    );
    if (!exists) {
      const option = document.createElement("option");
      option.value = level;
      options.appendChild(option);
    }
  }

  function bindEquipGrantEvents() {
    const results = byId("equip-template-results").closest(".equip-template-scroll");
    const pagination = placeMobileCatalogPagination(results);
    const searchForm = byId("equip-player-search-form");
    if (searchForm) {
      searchForm.addEventListener("submit", (event) => {
        event.preventDefault();
        void searchEquipPlayers(byId("equip-player-query").value.trim());
      });
    }

    const templateSearch = byId("equip-template-search");
    if (templateSearch) {
      templateSearch.addEventListener("input", (event) => {
        state.equipGrant.filters.q = event.currentTarget.value;
        state.equipGrant.page = 0;
        renderEquipTemplates();
      });
    }

    byId("equip-star-filter").addEventListener("change", (event) => {
      state.equipGrant.filters.star = event.currentTarget.value;
      state.equipGrant.page = 0;
      renderEquipTemplates();
    });

    byId("equip-quality-filter").addEventListener("change", (event) => {
      state.equipGrant.filters.quality = event.currentTarget.value;
      state.equipGrant.page = 0;
      renderEquipTemplates();
    });

    byId("equip-suit-filter").addEventListener("change", (event) => {
      state.equipGrant.filters.suit = event.currentTarget.value;
      state.equipGrant.page = 0;
      renderEquipTemplates();
    });

    byId("equip-template-reset").addEventListener("click", () => {
      state.equipGrant.filters = { q: "", slot: "", star: "", quality: "", suit: "" };
      state.equipGrant.page = 0;
      byId("equip-template-search").value = "";
      byId("equip-star-filter").value = "";
      byId("equip-quality-filter").value = "";
      byId("equip-suit-filter").value = "";
      renderEquipSlotPills();
      renderEquipTemplates();
    });

    byId("equip-template-prev").addEventListener("click", () => {
      if (state.equipGrant.page > 0) {
        state.equipGrant.page -= 1;
        renderEquipTemplates(true);
      }
    });

    byId("equip-template-next").addEventListener("click", () => {
      const totalPages = Math.max(
        1,
        Math.ceil(state.equipGrant.filteredEntries.length / state.equipGrant.pageSize)
      );
      if (state.equipGrant.page + 1 < totalPages) {
        state.equipGrant.page += 1;
        renderEquipTemplates(true);
      }
    });

    byId("equip-suit-select").addEventListener("change", (event) => {
      state.equipGrant.selectedSuitId = Number(event.currentTarget.value) || 0;
      const tpl = state.equipGrant.selectedTemplate;
      if (tpl) {
        const idx = state.equipGrant.filteredEntries.findIndex(
          (entry) =>
            entry.tpl.id === tpl.id &&
            entry.suitId === state.equipGrant.selectedSuitId
        );
        if (idx >= 0) {
          state.equipGrant.page = Math.floor(idx / state.equipGrant.pageSize);
        }
      }
      renderEquipTemplates();
      renderEquipPreviewAndForm();
    });

    const syncLevel = (rawValue) => {
      let lv = Math.round(Number(rawValue));
      if (!Number.isFinite(lv)) {
        lv = 0;
      }
      lv = Math.max(0, Math.min(15, lv));
      state.equipGrant.level = lv;
      byId("equip-level-range").value = String(lv);
      byId("equip-level-input").value = String(lv);
      if (state.equipGrant.mainAuto) {
        syncAutoMainDisplayValue();
      }
      renderEquipPreviewAndForm();
    };

    byId("equip-level-range").addEventListener("input", (event) => {
      syncLevel(event.currentTarget.value);
    });
    byId("equip-level-input").addEventListener("input", (event) => {
      if (event.currentTarget.value === "") {
        return;
      }
      syncLevel(event.currentTarget.value);
    });
    byId("equip-level-input").addEventListener("blur", (event) => {
      syncLevel(event.currentTarget.value);
    });

    document.querySelectorAll("[data-equip-level]").forEach((button) => {
      button.addEventListener("click", () => {
        syncLevel(button.dataset.equipLevel);
      });
    });

    byId("equip-count-input").addEventListener("input", (event) => {
      if (event.currentTarget.value === "") {
        return;
      }
      let count = Math.round(Number(event.currentTarget.value));
      if (!Number.isFinite(count) || count < 1) {
        count = 1;
      }
      if (count > 20) {
        count = 20;
      }
      state.equipGrant.count = count;
    });
    byId("equip-count-input").addEventListener("blur", (event) => {
      let count = Math.round(Number(event.currentTarget.value));
      if (!Number.isFinite(count) || count < 1) {
        count = 1;
      }
      if (count > 20) {
        count = 20;
      }
      state.equipGrant.count = count;
      event.currentTarget.value = String(count);
    });

    const jumpFormBtn = byId("equip-jump-form-btn");
    const main = byId("main-content");
    let catalogScrollTop = null;
    if (jumpFormBtn) {
      if (isMobileMode()) {
        pagination.appendChild(jumpFormBtn);
        jumpFormBtn.disabled = true;
      }
      jumpFormBtn.addEventListener("click", () => {
        if (isMobileMode()) {
          catalogScrollTop = main.scrollTop;
          const heading = byId("equip-form-heading");
          heading.closest(".equip-form-panel").scrollIntoView({ block: "start" });
          focusQuietly(heading);
          return;
        }
        const target = document.querySelector(".equip-editor-column");
        if (target && typeof target.scrollIntoView === "function") {
          target.scrollIntoView({ behavior: "smooth", block: "start" });
        }
      });
    }

    const jumpCatalogBtn = byId("equip-jump-catalog-btn");
    if (jumpCatalogBtn) {
      jumpCatalogBtn.addEventListener("click", () => {
        if (isMobileMode()) {
          if (catalogScrollTop === null) {
            results.parentElement.scrollIntoView({ block: "start" });
          } else {
            main.scrollTop = catalogScrollTop;
            catalogScrollTop = null;
          }
          focusQuietly(jumpFormBtn);
          return;
        }
        const target = document.querySelector(".equip-catalog-panel");
        if (target && typeof target.scrollIntoView === "function") {
          target.scrollIntoView({ behavior: "smooth", block: "start" });
        }
      });
    }

    byId("equip-locked-checkbox").addEventListener("change", (event) => {
      state.equipGrant.locked = Boolean(event.currentTarget.checked);
      renderEquipPreviewAndForm();
    });

    byId("equip-main-auto").addEventListener("change", (event) => {
      state.equipGrant.mainAuto = Boolean(event.currentTarget.checked);
      if (state.equipGrant.mainAuto) {
        syncAutoMainDisplayValue();
      } else {
        ensureCustomMainInitialized();
      }
      renderEquipMainControls();
      renderEquipSubRows();
      renderEquipPreviewAndForm();
    });

    byId("equip-main-type").addEventListener("change", (event) => {
      state.equipGrant.mainAttrType = Number(event.currentTarget.value) || 0;
      fillStandardMainValueForSelection();
      renderEquipMainControls();
      renderEquipSubRows();
      renderEquipPreviewAndForm();
    });

    byId("equip-main-value").addEventListener("input", (event) => {
      state.equipGrant.mainAttrDisplayValue = event.currentTarget.value;
      renderEquipMainRawHint();
      renderEquipPreviewAndForm();
    });

    byId("equip-main-fill-std").addEventListener("click", () => {
      fillStandardMainValueForSelection();
      renderEquipMainControls();
      renderEquipPreviewAndForm();
    });

    document.querySelectorAll("#equip-sub-count-group [data-sub-count]").forEach((button) => {
      button.addEventListener("click", () => {
        const count = Math.max(0, Math.min(4, Number(button.dataset.subCount) || 0));
        state.equipGrant.subAttrCount = count;
        ensureSubAttrRowCount(count);
        renderEquipSubCountButtons();
        renderEquipSubRows();
        renderEquipPreviewAndForm();
      });
    });

    byId("equip-sub-roll-high").addEventListener("click", () => {
      rollEquipHighSubAttrs();
    });

    byId("equip-preset-dps").addEventListener("click", () => {
      applyEquipSubPreset("dps");
    });
    byId("equip-preset-speed").addEventListener("click", () => {
      applyEquipSubPreset("speed");
    });
    byId("equip-preset-tank").addEventListener("click", () => {
      applyEquipSubPreset("tank");
    });

    byId("equip-grant-form").addEventListener("submit", (event) => {
      event.preventDefault();
      void startEquipGrantSubmission();
    });

    byId("retry-equip-button").addEventListener("click", () => {
      if (state.equipGrantPending) {
        void submitEquipGrantRequest(state.equipGrantPending);
      }
    });

    updateEquipGrantTarget();
    renderEquipSubCountButtons();
  }

  function updateEquipGrantTarget() {
    const chip = byId("equip-target-chip");
    if (!chip) {
      return;
    }
    const player = state.selectedPlayer;
    if (player && isValidUid(Number(player.uid))) {
      chip.textContent = `UID ${player.uid} · ${
        hasDisplayValue(player.nickname) ? player.nickname : "未命名玩家"
      } (Lv.${displayValue(player.level)})`;
    } else {
      chip.textContent = "尚未选择玩家";
    }
    renderEquipPlayerChips();
    updateEquipGrantSubmitState();
  }

  async function searchEquipPlayers(query) {
    const btn = byId("equip-player-search-button");
    setButtonBusy(btn, true, "查找中…");
    try {
      const params = new URLSearchParams();
      if (query) {
        params.set("q", query);
      }
      params.set("limit", "12");
      const res = await requestJSON(`/api/players?${params.toString()}`);
      state.equipGrant.playerResults = Array.isArray(res && res.players) ? res.players : [];
      if (!query) {
        const total = Number(res && res.total);
        if (Number.isSafeInteger(total) && total >= 0) {
          document.documentElement.dataset.singlePlayer = total === 1 ? "1" : "0";
        }
        if (selectedPlayerUid() === null && state.equipGrant.playerResults.length > 0 && (state.equipGrant.playerResults.length === 1 || isPlayerMode())) {
          const firstUid = Number(state.equipGrant.playerResults[0].uid);
          if (isValidUid(firstUid)) {
            void loadPlayer(firstUid, { quiet: true });
          }
        }
      }
      renderEquipPlayerChips();
    } catch (error) {
      showToast(apiErrorMessage(error), "error");
    } finally {
      setButtonBusy(btn, false);
    }
  }

  function renderEquipPlayerChips() {
    const container = byId("equip-player-results");
    if (!container) {
      return;
    }
    clearNode(container);
    const currentUid = selectedPlayerUid();
    state.equipGrant.playerResults.forEach((player) => {
      const uid = Number(player && player.uid);
      if (!isValidUid(uid)) {
        return;
      }
      const btn = createNode("button", "equip-player-chip");
      btn.type = "button";
      if (uid === currentUid) {
        btn.classList.add("is-selected");
      }
      const name = hasDisplayValue(player.nickname) ? String(player.nickname) : "未命名";
      btn.textContent = `${name} · UID ${uid} · Lv.${displayValue(player.level)}`;
      btn.addEventListener("click", () => {
        void loadPlayer(uid, { quiet: true });
      });
      container.appendChild(btn);
    });
  }

  function jumpToEquipGrantForCatalogItem(item, itemId) {
    const queryText = String(itemId);
    state.equipGrant.filters = { q: queryText, slot: "", star: "", quality: "", suit: "" };
    state.equipGrant.page = 0;
    state.equipGrant.pendingSelectFirst = true;

    const searchInput = byId("equip-template-search");
    if (searchInput) {
      searchInput.value = queryText;
    }
    const starFilter = byId("equip-star-filter");
    if (starFilter) {
      starFilter.value = "";
    }
    const qualityFilter = byId("equip-quality-filter");
    if (qualityFilter) {
      qualityFilter.value = "";
    }
    const suitFilter = byId("equip-suit-filter");
    if (suitFilter) {
      suitFilter.value = "";
    }
    renderEquipSlotPills();
    navigateTo("equip-grant");

    if (state.equipGrant.optionsLoaded) {
      renderEquipTemplates();
      if (state.equipGrant.filteredEntries.length > 0) {
        state.equipGrant.pendingSelectFirst = false;
        selectEquipEntry(state.equipGrant.filteredEntries[0]);
      }
    }

    const label = (item && item.name) || `#${itemId}`;
    showToast(`已切换至装备发放：${label}，请点选具体套装后发放`, "info");
  }

  async function ensureEquipOptionsLoaded() {
    if (state.equipGrant.optionsLoaded || state.equipGrant.optionsLoading) {
      return;
    }
    await loadEquipOptions();
  }

  async function loadEquipOptions(options = {}) {
    if (state.equipGrant.optionsLoading) {
      return;
    }
    if (state.equipGrant.optionsLoaded && !options.force) {
      return;
    }
    state.equipGrant.optionsLoading = true;
    const status = byId("equip-catalog-status");
    if (status) {
      status.textContent = "正在读取装备配表与属性字典…";
    }
    try {
      const data = await requestJSON("/api/catalog/equip-options");
      state.equipGrant.options = data;
      state.equipGrant.optionsLoaded = true;
      state.equipGrant.concreteEntries = buildEquipConcreteEntries(data);
      populateEquipFilterControls();
      populateEquipMainTypeSelect();
      renderEquipSlotPills();
      renderEquipTemplates();

      if (state.equipGrant.pendingSelectFirst && state.equipGrant.filteredEntries.length > 0) {
        state.equipGrant.pendingSelectFirst = false;
        selectEquipEntry(state.equipGrant.filteredEntries[0]);
      } else if (state.equipGrant.selectedTemplate) {
        const prevId = state.equipGrant.selectedTemplate.id;
        const prevSuit = state.equipGrant.selectedSuitId;
        const matched =
          state.equipGrant.concreteEntries.find(
            (e) => e.tpl.id === prevId && e.suitId === prevSuit
          ) || state.equipGrant.concreteEntries.find((e) => e.tpl.id === prevId);
        if (matched) {
          selectEquipEntry(matched);
        } else if (state.equipGrant.filteredEntries.length > 0) {
          selectEquipEntry(state.equipGrant.filteredEntries[0]);
        } else {
          renderEquipSubRows();
          renderEquipPreviewAndForm();
        }
      } else if (state.equipGrant.filteredEntries.length > 0) {
        selectEquipEntry(state.equipGrant.filteredEntries[0]);
      } else {
        renderEquipSubRows();
        renderEquipPreviewAndForm();
      }
    } catch (error) {
      if (status) {
        status.textContent = `加载失败：${apiErrorMessage(error)}`;
      }
      showToast(apiErrorMessage(error), "error");
    } finally {
      state.equipGrant.optionsLoading = false;
    }
  }

  function equipAttrMeta(propEnum) {
    const list = state.equipGrant.options && state.equipGrant.options.attrTypes;
    if (!Array.isArray(list)) {
      return null;
    }
    return list.find((a) => Number(a.propEnum) === Number(propEnum)) || null;
  }

  function equipSuitMeta(suitId) {
    const list = state.equipGrant.options && state.equipGrant.options.suits;
    if (!Array.isArray(list)) {
      return null;
    }
    return list.find((s) => Number(s.id) === Number(suitId)) || null;
  }

  function formatEquipRawValue(propEnum, rawVal) {
    const meta = equipAttrMeta(propEnum);
    const num = Number(rawVal);
    if (!Number.isFinite(num) || num <= 0) {
      return "—";
    }
    if (!meta) {
      return String(Math.round(num));
    }
    if (meta.scale === 10) {
      return `${(num / 10).toFixed(1)}%`;
    }
    if (meta.scale === 1000) {
      const scaled = num / 1000;
      return Number.isInteger(scaled * 10) ? scaled.toFixed(1) : Number(scaled.toFixed(3)).toString();
    }
    return String(Math.round(num));
  }

  function rawToDisplayString(propEnum, rawVal) {
    const meta = equipAttrMeta(propEnum);
    const num = Number(rawVal);
    if (!Number.isFinite(num) || num <= 0) {
      return "";
    }
    if (!meta || meta.scale === 1) {
      return String(Math.round(num));
    }
    if (meta.scale === 10) {
      return (num / 10).toFixed(1);
    }
    const scaled = num / meta.scale;
    return Number.isInteger(scaled * 10) ? scaled.toFixed(1) : Number(scaled.toFixed(3)).toString();
  }

  function displayToRawInt(displayStr, propEnum) {
    const meta = equipAttrMeta(propEnum);
    if (!meta) {
      return null;
    }
    const trimmed = String(displayStr === undefined || displayStr === null ? "" : displayStr).trim();
    if (!trimmed) {
      return null;
    }
    const num = Number(trimmed);
    if (!Number.isFinite(num) || num <= 0) {
      return null;
    }
    const raw = Math.round(num * meta.scale);
    if (!Number.isSafeInteger(raw) || raw < 1 || raw > meta.maxAllowed) {
      return null;
    }
    return raw;
  }

  function equipSubAttrTier(propEnum, rawVal) {
    const meta = equipAttrMeta(propEnum);
    if (!meta || !Array.isArray(meta.tiers) || !meta.tiers.length || !Number.isFinite(rawVal) || rawVal <= 0) {
      return { intensify: 5, label: "自定义" };
    }
    for (let i = meta.tiers.length - 1; i >= 0; i--) {
      const t = meta.tiers[i];
      if (rawVal >= t.min && rawVal <= t.max) {
        return { intensify: t.intensify, label: t.label };
      }
    }
    const maxTier = meta.tiers[meta.tiers.length - 1];
    if (rawVal > maxTier.max) {
      return { intensify: 5, label: "超限金" };
    }
    return { intensify: 2, label: "绿" };
  }

  function populateEquipFilterControls() {
    const opts = state.equipGrant.options;
    if (!opts) {
      return;
    }
    const starSelect = byId("equip-star-filter");
    clearNode(starSelect);
    const allStar = document.createElement("option");
    allStar.value = "";
    allStar.textContent = "全部星级";
    starSelect.appendChild(allStar);
    (opts.stars || []).forEach((star) => {
      const opt = document.createElement("option");
      opt.value = String(star);
      opt.textContent = Number(star) >= 7 ? `${star}★（未实装星级）` : `${star}★`;
      starSelect.appendChild(opt);
    });
    starSelect.value = state.equipGrant.filters.star;

    const qualitySelect = byId("equip-quality-filter");
    clearNode(qualitySelect);
    const allQual = document.createElement("option");
    allQual.value = "";
    allQual.textContent = "全部品质";
    qualitySelect.appendChild(allQual);
    (opts.qualities || []).forEach((q) => {
      const opt = document.createElement("option");
      opt.value = String(q.id);
      opt.textContent = `${q.name || q.id}（${formatNumber(q.count)}）`;
      qualitySelect.appendChild(opt);
    });
    qualitySelect.value = state.equipGrant.filters.quality;

    const suitSelect = byId("equip-suit-filter");
    clearNode(suitSelect);
    const allSuit = document.createElement("option");
    allSuit.value = "";
    allSuit.textContent = "全部套装";
    suitSelect.appendChild(allSuit);
    (opts.suits || []).forEach((s) => {
      const opt = document.createElement("option");
      opt.value = String(s.id);
      opt.textContent = `${s.name || s.id} (#${s.id})`;
      suitSelect.appendChild(opt);
    });
    suitSelect.value = state.equipGrant.filters.suit;
  }

  function renderEquipSlotPills() {
    const container = byId("equip-slot-pills");
    const opts = state.equipGrant.options;
    if (!container || !opts) {
      return;
    }
    preserveScrollState(() => {
      const frag = document.createDocumentFragment();
      const allBtn = createNode("button", "chip-button", "全部部位");
      allBtn.type = "button";
      allBtn.classList.toggle("is-active", !state.equipGrant.filters.slot);
      allBtn.addEventListener("click", () => {
        state.equipGrant.filters.slot = "";
        state.equipGrant.page = 0;
        renderEquipSlotPills();
        renderEquipTemplates();
      });
      frag.appendChild(allBtn);

      (opts.slots || []).forEach((slot) => {
        const btn = createNode("button", "chip-button", `${slot.id} ${slot.name}`);
        btn.type = "button";
        btn.classList.toggle("is-active", state.equipGrant.filters.slot === String(slot.id));
        btn.addEventListener("click", () => {
          state.equipGrant.filters.slot = String(slot.id);
          state.equipGrant.page = 0;
          renderEquipSlotPills();
          renderEquipTemplates();
        });
        frag.appendChild(btn);
      });
      container.replaceChildren(frag);
    });
  }

  function isUnknownEquipIconUrl(url) {
    return typeof url === "string" && url.includes("equip_unknown_type");
  }

  function resolveConcreteEquipName(tpl, suitOpt) {
    const slotLabel = (tpl && tpl.slotName) || "装备";
    if (suitOpt) {
      const rawItem = String(suitOpt.itemName || "").trim();
      if (rawItem && !/^需要解析/.test(rawItem)) {
        return rawItem;
      }
      return `${slotLabel} #${tpl ? tpl.id : ""}`.trim();
    }
    const rawTpl = String((tpl && (tpl.name || tpl.baseName)) || "").trim();
    if (rawTpl && !/^需要解析/.test(rawTpl)) {
      return rawTpl;
    }
    return `${slotLabel} #${tpl ? tpl.id : ""}`.trim();
  }

  function resolveConcreteEquipIconUrl(_tpl, suitOpt) {
    const suitUrl = sanitizeIconUrl(suitOpt && suitOpt.iconUrl);
    if (suitUrl && !isUnknownEquipIconUrl(suitUrl)) {
      return suitUrl;
    }
    return "";
  }

  function buildEquipConcreteEntries(opts) {
    const templates = Array.isArray(opts && opts.templates) ? opts.templates : [];
    const entries = [];
    templates.forEach((tpl) => {
      if (!tpl) {
        return;
      }
      const suitOpts = Array.isArray(tpl.suitOptions) ? tpl.suitOptions : [];
      if (suitOpts.length > 0) {
        suitOpts.forEach((suitOpt) => {
          if (!suitOpt) {
            return;
          }
          const suitId = Number(suitOpt.suitId) || 0;
          const suitMeta = equipSuitMeta(suitId);
          entries.push({
            key: `${tpl.id}:${suitId}`,
            tpl,
            suitOpt,
            suitId,
            suitName: suitOpt.suitName || (suitMeta && suitMeta.name) || "",
            showId: Number(suitOpt.showId) || 0,
            concreteName: resolveConcreteEquipName(tpl, suitOpt),
            iconUrl: resolveConcreteEquipIconUrl(tpl, suitOpt)
          });
        });
      } else {
        entries.push({
          key: `${tpl.id}:0`,
          tpl,
          suitOpt: null,
          suitId: 0,
          suitName: "",
          showId: 0,
          concreteName: resolveConcreteEquipName(tpl, null),
          iconUrl: resolveConcreteEquipIconUrl(tpl, null)
        });
      }
    });
    return entries;
  }

  function renderEquipTemplates(scrollToStart = false) {
    const opts = state.equipGrant.options;
    const container = byId("equip-template-results");
    if (!opts || !container) {
      return;
    }
    const allEntries = Array.isArray(state.equipGrant.concreteEntries)
      ? state.equipGrant.concreteEntries
      : [];
    const f = state.equipGrant.filters;
    const needle = f.q.trim().toLowerCase();
    const filtered = allEntries.filter((entry) => {
      const tpl = entry.tpl;
      if (f.slot && String(tpl.slot) !== f.slot) {
        return false;
      }
      if (f.star && String(tpl.star) !== f.star) {
        return false;
      }
      if (f.quality && String(tpl.quality) !== f.quality) {
        return false;
      }
      if (f.suit && String(entry.suitId) !== f.suit) {
        return false;
      }
      if (needle) {
        const hit =
          String(tpl.id).includes(needle) ||
          (entry.showId > 0 && String(entry.showId).includes(needle)) ||
          entry.concreteName.toLowerCase().includes(needle) ||
          (entry.suitName || "").toLowerCase().includes(needle) ||
          ((entry.suitOpt && entry.suitOpt.itemName) || "").toLowerCase().includes(needle) ||
          (tpl.name || "").toLowerCase().includes(needle) ||
          (tpl.baseName || "").toLowerCase().includes(needle);
        if (!hit) {
          return false;
        }
      }
      return true;
    });

    state.equipGrant.filteredEntries = filtered;
    state.equipGrant.filteredTemplates = filtered;
    const pageSize = state.equipGrant.pageSize;
    const totalPages = Math.max(1, Math.ceil(filtered.length / pageSize));
    if (state.equipGrant.page >= totalPages) {
      state.equipGrant.page = totalPages - 1;
    }
    const start = state.equipGrant.page * pageSize;
    const pageItems = filtered.slice(start, start + pageSize);

    byId("equip-catalog-status").textContent = `共匹配 ${formatNumber(filtered.length)} 件装备（全库 ${formatNumber(allEntries.length)} 件独立装备 / ${formatNumber((opts.templates || []).length)} 个模板）`;
    const currentPage = state.equipGrant.page + 1;
    const pageStatus = byId("equip-template-page-status");
    pageStatus.title = `第 ${currentPage} / ${totalPages} 页`;
    pageStatus.textContent = isMobileMode() ? `${currentPage} / ${totalPages}` : pageStatus.title;
    byId("equip-template-prev").disabled = state.equipGrant.page <= 0;
    byId("equip-template-next").disabled = state.equipGrant.page + 1 >= totalPages;

    const scrollBox = container.closest(".equip-template-scroll");
    renderCatalogPage(scrollBox, () => {
      if (!pageItems.length) {
        container.replaceChildren(
          createNode("div", "catalog-status", "没有匹配的具体装备，请调整筛选条件。")
        );
        return;
      }

      const selectedTplId = state.equipGrant.selectedTemplate ? state.equipGrant.selectedTemplate.id : 0;
      const selectedSuitId = Number(state.equipGrant.selectedSuitId) || 0;
      const frag = document.createDocumentFragment();
      pageItems.forEach((entry) => {
        const tpl = entry.tpl;
        const isSelected = tpl.id === selectedTplId && entry.suitId === selectedSuitId;
        const card = createNode("button", "equip-template-card");
        card.type = "button";
        card.dataset.tplId = String(tpl.id);
        card.dataset.suitId = String(entry.suitId || 0);
        card.setAttribute("aria-pressed", String(isSelected));
        if (isSelected) {
          card.classList.add("is-selected");
        }
        const iconNode = renderItemIcon({
          iconUrl: entry.iconUrl,
          id: entry.showId || tpl.id,
          quality: tpl.quality,
          category: "equipment",
          size: "lg",
          modClass: "gm-icon-44"
        });
        const body = createNode("div", "equip-template-card-body");
        const head = createNode("div", "equip-template-card-head");
        head.appendChild(createNode("span", "equip-template-card-title", entry.concreteName));
        const idText =
          entry.showId > 0 && entry.showId !== tpl.id
            ? `#${entry.showId} / #${tpl.id}`
            : `#${tpl.id}`;
        head.appendChild(createNode("code", "catalog-id-badge mono", idText));
        body.appendChild(head);

        const tags = createNode("div", "equip-template-tags");
        if (entry.suitName) {
          tags.appendChild(createNode("span", "catalog-tag catalog-tag-suit", entry.suitName));
        }
        tags.appendChild(createNode("span", "catalog-tag catalog-tag-category", `${tpl.slot} ${tpl.slotName}`));
        tags.appendChild(createNode("span", "catalog-tag", `${tpl.star}★ ${tpl.qualityName || ""}`.trim()));
        body.appendChild(tags);

        card.appendChild(iconNode);
        card.appendChild(body);
        card.addEventListener("click", () => {
          selectEquipEntry(entry);
        });
        frag.appendChild(card);
      });
      container.replaceChildren(frag);
    }, scrollToStart);
  }

  function syncEquipTemplateSelectionClasses() {
    const container = byId("equip-template-results");
    if (!container) {
      return;
    }
    const selectedTplId = state.equipGrant.selectedTemplate ? state.equipGrant.selectedTemplate.id : 0;
    const selectedSuitId = Number(state.equipGrant.selectedSuitId) || 0;
    container.querySelectorAll(".equip-template-card").forEach((card) => {
      const isSelected =
        Number(card.dataset.tplId) === selectedTplId &&
        Number(card.dataset.suitId) === selectedSuitId;
      card.classList.toggle("is-selected", isSelected);
      card.setAttribute("aria-pressed", String(isSelected));
    });
  }

  function selectEquipEntry(entry) {
    if (!entry || !entry.tpl) {
      return;
    }
    selectEquipTemplate(entry.tpl, entry.suitId);
  }

  function selectEquipTemplate(tpl, explicitSuitId = 0) {
    preserveScrollState(() => {
      state.equipGrant.selectedTemplate = tpl;
      const fSuit = Number(state.equipGrant.filters.suit) || 0;
      const suitOpts = tpl.suitOptions || [];
      if (explicitSuitId > 0 && suitOpts.some((so) => Number(so.suitId) === Number(explicitSuitId))) {
        state.equipGrant.selectedSuitId = Number(explicitSuitId);
      } else if (fSuit && suitOpts.some((so) => Number(so.suitId) === fSuit)) {
        state.equipGrant.selectedSuitId = fSuit;
      } else if (suitOpts.length > 0) {
        state.equipGrant.selectedSuitId = Number(suitOpts[0].suitId) || 0;
      } else {
        state.equipGrant.selectedSuitId = 0;
      }

      const suitSelect = byId("equip-suit-select");
      clearNode(suitSelect);
      if (suitOpts.length > 0) {
        suitOpts.forEach((so) => {
          const opt = document.createElement("option");
          opt.value = String(so.suitId);
          opt.textContent = `${so.suitName || so.suitId} · ${resolveConcreteEquipName(tpl, so)}`;
          suitSelect.appendChild(opt);
        });
        suitSelect.value = String(state.equipGrant.selectedSuitId);
        setHidden("equip-suit-field", false);
      } else {
        setHidden("equip-suit-field", true);
      }

      populateEquipMainTypeSelect();
      if (state.equipGrant.mainAuto) {
        syncAutoMainDisplayValue();
      } else {
        fillStandardMainValueForSelection();
      }
      if (byId("equip-template-results")?.querySelector(".equip-template-card")) {
        syncEquipTemplateSelectionClasses();
      } else {
        renderEquipTemplates();
      }
      renderEquipMainControls();
      renderEquipSubRows();
      renderEquipPreviewAndForm();
    });
  }

  function resolvedEquipTemplateName() {
    const tpl = state.equipGrant.selectedTemplate;
    if (!tpl) {
      return "";
    }
    const suitOpt = (tpl.suitOptions || []).find((so) => Number(so.suitId) === Number(state.equipGrant.selectedSuitId));
    return resolveConcreteEquipName(tpl, suitOpt || null);
  }

  function populateEquipMainTypeSelect() {
    const select = byId("equip-main-type");
    const opts = state.equipGrant.options;
    if (!select || !opts) {
      return;
    }
    const tpl = state.equipGrant.selectedTemplate;
    const slotCandidates = tpl && opts.slotMainCandidates ? opts.slotMainCandidates[String(tpl.slot)] || [] : [];
    clearNode(select);

    const autoOpt = document.createElement("option");
    autoOpt.value = "0";
    autoOpt.textContent = tpl && tpl.slot >= 4 ? "自动随机（该部位主属性池）" : "按配表默认";
    select.appendChild(autoOpt);

    (opts.attrTypes || []).forEach((attr) => {
      const opt = document.createElement("option");
      opt.value = String(attr.propEnum);
      const isNative = slotCandidates.includes(attr.propEnum);
      const baseLabel = formatAttrOptionLabel(attr, true);
      opt.textContent = `${baseLabel}${isNative ? " · ★部位原生" : ""}`;
      select.appendChild(opt);
    });
    select.value = String(state.equipGrant.mainAttrType || 0);
  }

  function computeAutoMainAttrSpec() {
    const tpl = state.equipGrant.selectedTemplate;
    const opts = state.equipGrant.options;
    if (!tpl || !opts) {
      return { propEnum: 0, rawValue: 0, isRandomPool: false };
    }
    const level = state.equipGrant.level;
    const star = Math.max(1, Math.min(6, Number(tpl.star) || 1));

    // Fixed slot 1..3
    if (tpl.slot >= 1 && tpl.slot <= 3 && tpl.defaultMainProp > 0) {
      const propEnum = tpl.defaultMainProp;
      let rawValue = 0;
      const starGrowth = opts.mainGrowthTable && opts.mainGrowthTable[String(star)];
      const baseGrowth0 = starGrowth && starGrowth[String(propEnum)] ? starGrowth[String(propEnum)][0] : 0;
      if (tpl.star <= 6 && baseGrowth0 === tpl.defaultMainValue && starGrowth[String(propEnum)]) {
        rawValue = starGrowth[String(propEnum)][level] || tpl.defaultMainValue;
      } else {
        const base = tpl.defaultMainValue;
        rawValue = level >= 15 ? base * 5 : Math.floor((base * (4 + level)) / 4);
      }
      return { propEnum, rawValue, isRandomPool: false };
    }

    // Slot 4..6
    const chosenEnum = Number(state.equipGrant.mainAttrType) || 0;
    if (chosenEnum > 0) {
      const starGrowth = opts.mainGrowthTable && opts.mainGrowthTable[String(star)];
      const rawValue = starGrowth && starGrowth[String(chosenEnum)] ? starGrowth[String(chosenEnum)][level] || 0 : 0;
      return { propEnum: chosenEnum, rawValue, isRandomPool: false };
    }
    return { propEnum: 0, rawValue: 0, isRandomPool: true };
  }

  function syncAutoMainDisplayValue() {
    const tpl = state.equipGrant.selectedTemplate;
    if (!tpl) {
      return;
    }
    if (tpl.slot >= 1 && tpl.slot <= 3 && tpl.defaultMainProp > 0) {
      state.equipGrant.mainAttrType = tpl.defaultMainProp;
    } else if (tpl.slot >= 4) {
      state.equipGrant.mainAttrType = 0;
    }
    const spec = computeAutoMainAttrSpec();
    if (spec.propEnum > 0 && spec.rawValue > 0) {
      state.equipGrant.mainAttrDisplayValue = rawToDisplayString(spec.propEnum, spec.rawValue);
    } else {
      state.equipGrant.mainAttrDisplayValue = "";
    }
  }

  function ensureCustomMainInitialized() {
    const tpl = state.equipGrant.selectedTemplate;
    if (!tpl) {
      return;
    }
    if (!state.equipGrant.mainAttrType) {
      const opts = state.equipGrant.options;
      const pool = opts && opts.slotMainCandidates ? opts.slotMainCandidates[String(tpl.slot)] : null;
      state.equipGrant.mainAttrType = tpl.defaultMainProp || (pool && pool[0]) || 1;
    }
    if (!state.equipGrant.mainAttrDisplayValue) {
      fillStandardMainValueForSelection();
    }
  }

  function fillStandardMainValueForSelection() {
    const tpl = state.equipGrant.selectedTemplate;
    const opts = state.equipGrant.options;
    if (!tpl || !opts) {
      return;
    }
    let propEnum = Number(state.equipGrant.mainAttrType) || 0;
    if (propEnum <= 0) {
      if (tpl.defaultMainProp > 0) {
        propEnum = tpl.defaultMainProp;
        state.equipGrant.mainAttrType = propEnum;
      } else {
        const pool = opts.slotMainCandidates ? opts.slotMainCandidates[String(tpl.slot)] : null;
        propEnum = (pool && pool[0]) || 1;
        state.equipGrant.mainAttrType = propEnum;
      }
    }
    const star = Math.max(1, Math.min(6, Number(tpl.star) || 1));
    const starGrowth = opts.mainGrowthTable && opts.mainGrowthTable[String(star)];
    let rawValue = starGrowth && starGrowth[String(propEnum)] ? starGrowth[String(propEnum)][state.equipGrant.level] : 0;
    if (tpl.slot >= 1 && tpl.slot <= 3 && tpl.defaultMainProp === propEnum && tpl.defaultMainValue > 0) {
      const baseGrowth0 = starGrowth && starGrowth[String(propEnum)] ? starGrowth[String(propEnum)][0] : 0;
      if (tpl.star > 6 || baseGrowth0 !== tpl.defaultMainValue) {
        rawValue = state.equipGrant.level >= 15
          ? tpl.defaultMainValue * 5
          : Math.floor((tpl.defaultMainValue * (4 + state.equipGrant.level)) / 4);
      }
    }
    if (rawValue > 0) {
      state.equipGrant.mainAttrDisplayValue = rawToDisplayString(propEnum, rawValue);
    }
  }

  function effectiveMainPropEnumForCollision() {
    if (state.equipGrant.mainAuto) {
      const spec = computeAutoMainAttrSpec();
      return spec.propEnum;
    }
    return Number(state.equipGrant.mainAttrType) || 0;
  }

  function renderEquipMainControls() {
    const autoCheck = byId("equip-main-auto");
    const typeSelect = byId("equip-main-type");
    const valInput = byId("equip-main-value");
    const unitBadge = byId("equip-main-unit");
    const fillBtn = byId("equip-main-fill-std");
    const hint = byId("equip-main-hint");
    if (!autoCheck || !typeSelect || !valInput) {
      return;
    }
    autoCheck.checked = state.equipGrant.mainAuto;
    typeSelect.value = String(state.equipGrant.mainAttrType || 0);
    valInput.value = state.equipGrant.mainAttrDisplayValue || "";

    const tpl = state.equipGrant.selectedTemplate;
    const isAuto = state.equipGrant.mainAuto;
    typeSelect.disabled = isAuto;
    valInput.disabled = isAuto;
    fillBtn.disabled = isAuto || !tpl;

    const meta = equipAttrMeta(state.equipGrant.mainAttrType);
    unitBadge.textContent = meta ? (meta.unit || (meta.propEnum === 4 ? "速度" : "固定")) : "自动";
    valInput.step = meta && meta.scale > 1 ? "0.1" : "1";

    if (isAuto) {
      hint.textContent =
        tpl && tpl.slot >= 4
          ? "部位 4~6 勾选自动时将从本部位主属性池随机抽取并按强化等级成长"
          : "按装备配表与强化等级自动计算标准主属性";
    } else {
      hint.textContent = "已开启自定义主属性（展示单位将自动换算为游戏底层存值）";
    }
    renderEquipMainRawHint();
  }

  function renderEquipMainRawHint() {
    const hint = byId("equip-main-raw-hint");
    if (!hint) {
      return;
    }
    const propEnum = state.equipGrant.mainAttrType;
    if (!propEnum) {
      hint.textContent = state.equipGrant.mainAuto ? "底层存值：随部位池自动生成" : "请选择主属性类型";
      return;
    }
    const meta = equipAttrMeta(propEnum);
    const raw = displayToRawInt(state.equipGrant.mainAttrDisplayValue, propEnum);
    if (raw === null) {
      hint.textContent = "请输入有效正数";
      return;
    }
    hint.textContent = `底层存值: ${formatNumber(raw)}${meta && meta.scale > 1 ? ` (×${meta.scale})` : ""}`;
  }

  function ensureSubAttrRowCount(count) {
    const subs = state.equipGrant.subAttrs;
    const mainEnum = effectiveMainPropEnumForCollision();
    const opts = state.equipGrant.options;
    const allEnums = opts && opts.attrTypes ? opts.attrTypes.map((a) => a.propEnum) : [5, 6, 14, 4, 1, 3, 2, 7, 8, 15, 16];
    while (subs.length < count) {
      const used = new Set(subs.map((s) => Number(s.propEnum)));
      if (mainEnum > 0) {
        used.add(mainEnum);
      }
      const nextEnum = allEnums.find((e) => !used.has(e)) || allEnums[0] || 1;
      subs.push({
        propEnum: nextEnum,
        displayValue: defaultHighDisplayValueForEnum(nextEnum)
      });
    }
  }

  function defaultHighDisplayValueForEnum(propEnum) {
    const meta = equipAttrMeta(propEnum);
    if (!meta || !Array.isArray(meta.tiers) || !meta.tiers.length) {
      return propEnum === 4 ? "18.0" : propEnum >= 5 ? "20.0" : "150";
    }
    const top = meta.tiers[meta.tiers.length - 1];
    const midTop = Math.round((top.min + top.max) / 2);
    return rawToDisplayString(propEnum, midTop);
  }

  function renderEquipSubCountButtons() {
    document.querySelectorAll("#equip-sub-count-group [data-sub-count]").forEach((btn) => {
      const active = Number(btn.dataset.subCount) === state.equipGrant.subAttrCount;
      btn.classList.toggle("is-active", active);
      btn.setAttribute("aria-pressed", String(active));
    });
  }

  function validateEquipSubRows() {
    const count = state.equipGrant.subAttrCount;
    const rows = state.equipGrant.subAttrs.slice(0, count);
    const mainEnum = effectiveMainPropEnumForCollision();
    const seen = new Map();
    const rowErrors = new Array(count).fill("");

    rows.forEach((row, idx) => {
      const propEnum = Number(row.propEnum) || 0;
      const meta = equipAttrMeta(propEnum);
      if (!meta) {
        rowErrors[idx] = "属性类型非法";
        return;
      }
      if (mainEnum > 0 && propEnum === mainEnum) {
        rowErrors[idx] = `不能与主属性「${meta.name}」重复`;
      } else if (seen.has(propEnum)) {
        const firstIdx = seen.get(propEnum);
        rowErrors[idx] = `与第 ${firstIdx + 1} 条副属性「${meta.name}」重复`;
        if (!rowErrors[firstIdx]) {
          rowErrors[firstIdx] = `与第 ${idx + 1} 条副属性「${meta.name}」重复`;
        }
      } else {
        seen.set(propEnum, idx);
      }

      const raw = displayToRawInt(row.displayValue, propEnum);
      if (raw === null) {
        rowErrors[idx] = rowErrors[idx] || "数值须为有效正数且不超限";
      } else if (
        state.equipGrant.options &&
        state.equipGrant.options.strictLegalEquip &&
        meta.normalMax > 0 &&
        raw > meta.normalMax
      ) {
        rowErrors[idx] =
          rowErrors[idx] ||
          `严格模式副词条上限 ${rawToDisplayString(propEnum, meta.normalMax)}${meta.unit || ""}`;
      }
    });

    return rowErrors;
  }

  function updateSubAttrSelectOptions(select, attrTypes, row, rows, idx, mainEnum) {
    const usedElsewhere = new Set(
      rows.filter((_, j) => j !== idx).map((r) => Number(r.propEnum))
    );
    const list = attrTypes || [];
    if (select.options.length !== list.length) {
      const frag = document.createDocumentFragment();
      list.forEach((attr) => {
        const opt = document.createElement("option");
        opt.value = String(attr.propEnum);
        frag.appendChild(opt);
      });
      select.replaceChildren(frag);
    }
    list.forEach((attr, optIdx) => {
      const opt = select.options[optIdx];
      if (!opt) {
        return;
      }
      const conflict =
        (mainEnum > 0 && attr.propEnum === mainEnum) || usedElsewhere.has(attr.propEnum);
      const suffix =
        mainEnum > 0 && attr.propEnum === mainEnum
          ? " [主属性]"
          : usedElsewhere.has(attr.propEnum)
            ? " [已选]"
            : "";
      const nextText = `${formatAttrOptionLabel(attr, false)}${suffix}`;
      if (opt.textContent !== nextText) {
        opt.textContent = nextText;
      }
      const nextDisabled = Boolean(conflict && attr.propEnum !== Number(row.propEnum));
      if (opt.disabled !== nextDisabled) {
        opt.disabled = nextDisabled;
      }
    });
    const wantVal = String(row.propEnum);
    if (select.value !== wantVal) {
      select.value = wantVal;
    }
  }

  function updateSubAttrMetaNodes(row, tierBadge, rangeHint) {
    const curMeta = equipAttrMeta(row.propEnum);
    const raw = displayToRawInt(row.displayValue, row.propEnum);
    tierBadge.className = "equip-tier-badge";
    if (raw === null) {
      tierBadge.textContent = "无效";
      rangeHint.textContent = "请输入正数";
      return;
    }
    const tier = equipSubAttrTier(row.propEnum, raw);
    tierBadge.classList.add(`equip-tier-${tier.intensify}`);
    tierBadge.textContent = `${tier.label} · 存${raw}`;
    if (curMeta && curMeta.normalMin > 0 && curMeta.normalMax > 0) {
      rangeHint.textContent = `常规 ${rawToDisplayString(row.propEnum, curMeta.normalMin)}~${rawToDisplayString(row.propEnum, curMeta.normalMax)}${curMeta.unit || ""}`;
    } else {
      rangeHint.textContent = "";
    }
  }

  function syncExistingEquipSubRows(container, hintNode) {
    const opts = state.equipGrant.options;
    const count = state.equipGrant.subAttrCount;
    const rowEls = Array.from(container.children).filter((el) =>
      el.classList.contains("equip-sub-row")
    );
    if (rowEls.length !== count || count === 0) {
      return false;
    }
    const rowErrors = validateEquipSubRows();
    const mainEnum = effectiveMainPropEnumForCollision();
    const rows = state.equipGrant.subAttrs.slice(0, count);
    const attrTypes = (opts && opts.attrTypes) || [];

    rowEls.forEach((rowEl, idx) => {
      const row = rows[idx];
      const select = rowEl.querySelector("select");
      const input = rowEl.querySelector("input");
      const unitSpan = rowEl.querySelector(".equip-unit-badge");
      const tierBadge = rowEl.querySelector(".equip-tier-badge");
      const rangeHint = rowEl.querySelector(".equip-sub-range-hint");
      if (!select || !input || !unitSpan || !tierBadge || !rangeHint) {
        return;
      }
      rowEl.classList.toggle("has-conflict", Boolean(rowErrors[idx]));
      updateSubAttrSelectOptions(select, attrTypes, row, rows, idx, mainEnum);

      const meta = equipAttrMeta(row.propEnum);
      input.min = meta && meta.scale > 1 ? "0.1" : "1";
      input.step = meta && meta.scale > 1 ? "0.1" : "1";
      if (document.activeElement !== input && input.value !== row.displayValue) {
        input.value = row.displayValue;
      }
      unitSpan.textContent = meta
        ? meta.unit || (meta.propEnum === 4 ? "速度" : "点")
        : "";
      updateSubAttrMetaNodes(row, tierBadge, rangeHint);
    });

    const firstErr = rowErrors.find(Boolean) || "";
    setFeedback(hintNode, firstErr, firstErr ? "error" : "info");
    updateEquipGrantSubmitState();
    return true;
  }

  function renderEquipSubRows() {
    const container = byId("equip-sub-rows");
    const hintNode = byId("equip-sub-validation-hint");
    const opts = state.equipGrant.options;
    if (!container) {
      return;
    }
    const count = state.equipGrant.subAttrCount;
    ensureSubAttrRowCount(count);

    preserveScrollState(() => {
      if (count === 0) {
        container.replaceChildren(
          createNode("div", "muted-text", "当前设置为 0 条副属性（白板装备）。")
        );
        setFeedback(hintNode, "");
        updateEquipGrantSubmitState();
        return;
      }

      if (syncExistingEquipSubRows(container, hintNode)) {
        return;
      }

      const rowErrors = validateEquipSubRows();
      const mainEnum = effectiveMainPropEnumForCollision();
      const rows = state.equipGrant.subAttrs.slice(0, count);
      const attrTypes = (opts && opts.attrTypes) || [];
      const frag = document.createDocumentFragment();

      rows.forEach((row, idx) => {
        const rowEl = createNode("div", "equip-sub-row");
        if (rowErrors[idx]) {
          rowEl.classList.add("has-conflict");
        }

        rowEl.appendChild(createNode("span", "equip-sub-index mono", `#${idx + 1}`));

        const select = document.createElement("select");
        select.setAttribute("aria-label", `第 ${idx + 1} 条副属性类型`);
        updateSubAttrSelectOptions(select, attrTypes, row, rows, idx, mainEnum);

        const meta = equipAttrMeta(row.propEnum);
        const valueWrap = createNode("div", "equip-value-input-wrap");
        const input = document.createElement("input");
        input.type = "number";
        input.min = meta && meta.scale > 1 ? "0.1" : "1";
        input.step = meta && meta.scale > 1 ? "0.1" : "1";
        input.inputMode = "decimal";
        input.value = row.displayValue;
        input.setAttribute("aria-label", `第 ${idx + 1} 条副属性数值`);
        const unitSpan = createNode(
          "span",
          "equip-unit-badge",
          meta ? meta.unit || (meta.propEnum === 4 ? "速度" : "点") : ""
        );
        valueWrap.appendChild(input);
        valueWrap.appendChild(unitSpan);

        const metaBox = createNode("div", "equip-sub-meta");
        const tierBadge = createNode("span", "equip-tier-badge", "—");
        const rangeHint = createNode("span", "equip-sub-range-hint mono", "");
        updateSubAttrMetaNodes(row, tierBadge, rangeHint);

        select.addEventListener("change", (event) => {
          const nextEnum = Number(event.currentTarget.value) || 1;
          const targetRow = state.equipGrant.subAttrs[idx];
          if (!targetRow) {
            return;
          }
          targetRow.propEnum = nextEnum;
          targetRow.displayValue = defaultHighDisplayValueForEnum(nextEnum);
          preserveScrollState(() => {
            if (!syncExistingEquipSubRows(container, hintNode)) {
              renderEquipSubRows();
            }
            renderEquipPreviewAndForm();
          });
        });

        input.addEventListener("input", (event) => {
          const targetRow = state.equipGrant.subAttrs[idx];
          if (!targetRow) {
            return;
          }
          targetRow.displayValue = event.currentTarget.value;
          const nextErrors = validateEquipSubRows();
          rowEl.classList.toggle("has-conflict", Boolean(nextErrors[idx]));
          const firstErr = nextErrors.find(Boolean) || "";
          setFeedback(hintNode, firstErr, firstErr ? "error" : "info");
          updateSubAttrMetaNodes(targetRow, tierBadge, rangeHint);
          renderEquipPreviewAndForm();
        });

        metaBox.appendChild(tierBadge);
        metaBox.appendChild(rangeHint);

        rowEl.appendChild(select);
        rowEl.appendChild(valueWrap);
        rowEl.appendChild(metaBox);
        frag.appendChild(rowEl);
      });

      container.replaceChildren(frag);
      const firstErr = rowErrors.find(Boolean) || "";
      setFeedback(hintNode, firstErr, firstErr ? "error" : "info");
      updateEquipGrantSubmitState();
    });
  }

  function randomHighRollForEnum(propEnum) {
    const meta = equipAttrMeta(propEnum);
    if (!meta || !Array.isArray(meta.tiers) || !meta.tiers.length) {
      return defaultHighDisplayValueForEnum(propEnum);
    }
    const useTop = Math.random() < 0.78 || meta.tiers.length < 2;
    const tier = useTop ? meta.tiers[meta.tiers.length - 1] : meta.tiers[meta.tiers.length - 2];
    const lo = tier.min + Math.floor((tier.max - tier.min) * 0.45);
    let raw = lo + Math.floor(Math.random() * (tier.max - lo + 1));
    if (propEnum === 4) {
      raw = Math.round(raw / 100) * 100;
      raw = Math.max(tier.min, Math.min(tier.max, raw));
    }
    return rawToDisplayString(propEnum, raw);
  }

  function rollEquipHighSubAttrs() {
    const count = state.equipGrant.subAttrCount;
    if (count === 0) {
      state.equipGrant.subAttrCount = 4;
      renderEquipSubCountButtons();
    }
    const targetCount = state.equipGrant.subAttrCount;
    const mainEnum = effectiveMainPropEnumForCollision();
    const opts = state.equipGrant.options;
    const pool = ((opts && opts.attrTypes) || [])
      .map((a) => a.propEnum)
      .filter((e) => e !== mainEnum);
    for (let i = pool.length - 1; i > 0; i--) {
      const j = Math.floor(Math.random() * (i + 1));
      [pool[i], pool[j]] = [pool[j], pool[i]];
    }
    for (let i = 0; i < targetCount && i < pool.length; i++) {
      state.equipGrant.subAttrs[i] = {
        propEnum: pool[i],
        displayValue: randomHighRollForEnum(pool[i])
      };
    }
    renderEquipSubRows();
    renderEquipPreviewAndForm();
    showToast(`已生成 ${targetCount} 条合法高 roll 副词条`, "success");
  }

  function applyEquipSubPreset(presetName) {
    const presetMap = {
      dps: [5, 6, 14, 4],    // 暴击, 暴伤, 攻击%, 速度
      speed: [4, 7, 16, 15], // 速度, 命中, 生命%, 防御%
      tank: [16, 15, 8, 4]   // 生命%, 防御%, 抵抗, 速度
    };
    const fallbacks = [1, 3, 2, 14, 16, 15, 7, 8, 5, 6, 4];
    const desired = [...(presetMap[presetName] || presetMap.dps)];
    const mainEnum = effectiveMainPropEnumForCollision();
    const chosen = [];
    const used = new Set();
    if (mainEnum > 0) {
      used.add(mainEnum);
    }
    desired.forEach((e) => {
      if (!used.has(e)) {
        chosen.push(e);
        used.add(e);
      }
    });
    for (const fb of fallbacks) {
      if (chosen.length >= 4) {
        break;
      }
      if (!used.has(fb)) {
        chosen.push(fb);
        used.add(fb);
      }
    }
    state.equipGrant.subAttrCount = 4;
    chosen.slice(0, 4).forEach((e, idx) => {
      state.equipGrant.subAttrs[idx] = {
        propEnum: e,
        displayValue: randomHighRollForEnum(e)
      };
    });
    renderEquipSubCountButtons();
    renderEquipSubRows();
    renderEquipPreviewAndForm();
  }

  function renderEquipPreviewAndForm() {
    if (isMobileMode()) {
      byId("equip-jump-form-btn").disabled = !state.equipGrant.selectedTemplate;
    }
    const tpl = state.equipGrant.selectedTemplate;
    const summaryNode = byId("equip-selected-summary");
    if (!tpl) {
      setHidden("equip-preview-empty", false);
      setHidden("equip-preview-card", true);
      if (summaryNode) {
        summaryNode.textContent = "尚未选择装备模板";
      }
      updateEquipGrantSubmitState();
      return;
    }

    setHidden("equip-preview-empty", true);
    setHidden("equip-preview-card", false);

    const itemName = resolvedEquipTemplateName();
    const suitOpt = (tpl.suitOptions || []).find((so) => Number(so.suitId) === Number(state.equipGrant.selectedSuitId));
    const suitMeta = equipSuitMeta(state.equipGrant.selectedSuitId);
    const suitName = (suitOpt && suitOpt.suitName) || (suitMeta ? suitMeta.name : "");
    const showId = Number(suitOpt && suitOpt.showId) || 0;
    const idLabel = showId > 0 && showId !== tpl.id ? `#${showId} / #${tpl.id}` : `#${tpl.id}`;
    if (summaryNode) {
      summaryNode.textContent = `${itemName} · ${idLabel} · ${tpl.star}★ ${tpl.slotName}${suitName ? ` · ${suitName}` : ""}`;
    }

    const previewCard = byId("equip-preview-card");
    if (previewCard) {
      previewCard.dataset.quality = String(normalizeItemQuality(tpl.quality));
    }
    const previewIconSlot = byId("equip-preview-icon");
    if (previewIconSlot) {
      clearNode(previewIconSlot);
      previewIconSlot.appendChild(
        renderItemIcon({
          iconUrl: resolveConcreteEquipIconUrl(tpl, suitOpt || null),
          id: showId || tpl.id,
          quality: tpl.quality,
          category: "equipment",
          size: "xl"
        })
      );
    }

    const qBadge = byId("equip-preview-quality");
    qBadge.className = `equip-quality-badge equip-quality-${tpl.quality || 1}`;
    qBadge.textContent = tpl.qualityName || `品质${tpl.quality}`;
    byId("equip-preview-stars").textContent = "★".repeat(Math.max(1, Math.min(8, Number(tpl.star) || 1)));
    byId("equip-preview-level").textContent = `+${state.equipGrant.level}`;
    setHidden("equip-preview-lock-tag", !state.equipGrant.locked);
    byId("equip-preview-id").textContent = idLabel;
    byId("equip-preview-name").textContent = itemName;
    byId("equip-preview-meta").textContent = `${tpl.slot}号位 · ${tpl.slotName} · 初始词条配置 ${tpl.extraMin}~${tpl.extraMax} 条`;
    byId("equip-preview-suit").textContent = suitMeta
      ? `${suitMeta.name}：${suitMeta.desc || `${suitMeta.baseNum}件套生效`}`
      : "无套装信息";

    let mainName = "随机主属性";
    let mainText = "发放时按部位池抽取";
    if (state.equipGrant.mainAuto) {
      const autoSpec = computeAutoMainAttrSpec();
      if (autoSpec.propEnum > 0) {
        const mMeta = equipAttrMeta(autoSpec.propEnum);
        mainName = mMeta ? mMeta.name : `属性#${autoSpec.propEnum}`;
        mainText = `+${formatEquipRawValue(autoSpec.propEnum, autoSpec.rawValue)}`;
      }
    } else if (state.equipGrant.mainAttrType > 0) {
      const mMeta = equipAttrMeta(state.equipGrant.mainAttrType);
      mainName = mMeta ? mMeta.name : `属性#${state.equipGrant.mainAttrType}`;
      const raw = displayToRawInt(state.equipGrant.mainAttrDisplayValue, state.equipGrant.mainAttrType);
      mainText = raw !== null ? `+${formatEquipRawValue(state.equipGrant.mainAttrType, raw)}` : "数值无效";
    }
    byId("equip-preview-main-name").textContent = mainName;
    byId("equip-preview-main-value").textContent = mainText;

    const subsBox = byId("equip-preview-subs");
    clearNode(subsBox);
    const count = state.equipGrant.subAttrCount;
    if (count === 0) {
      subsBox.appendChild(createNode("div", "muted-text", "无副属性词条"));
    } else {
      state.equipGrant.subAttrs.slice(0, count).forEach((sub) => {
        const sMeta = equipAttrMeta(sub.propEnum);
        const raw = displayToRawInt(sub.displayValue, sub.propEnum);
        const tier = raw !== null ? equipSubAttrTier(sub.propEnum, raw) : { intensify: 2, label: "无效" };
        const row = createNode("div", "equip-preview-sub-row");
        const left = createNode("div", "equip-preview-sub-left");
        left.appendChild(createNode("span", `equip-tier-dot equip-tier-${tier.intensify}`));
        left.appendChild(createNode("span", "", sMeta ? sMeta.name : `属性#${sub.propEnum}`));
        row.appendChild(left);
        row.appendChild(
          createNode(
            "strong",
            "mono",
            raw !== null ? `+${formatEquipRawValue(sub.propEnum, raw)}` : "无效数值"
          )
        );
        subsBox.appendChild(row);
      });
    }

    updateEquipGrantSubmitState();
  }

  function updateEquipGrantSubmitState() {
    const btn = byId("equip-submit-button");
    if (!btn) {
      return;
    }
    const uid = selectedPlayerUid();
    const hasTemplate = Boolean(state.equipGrant.selectedTemplate);
    const subErrors = validateEquipSubRows();
    const hasSubError = subErrors.some(Boolean);
    btn.disabled = state.equipGrant.submitting || uid === null || !hasTemplate || hasSubError;
    const retryBtn = byId("retry-equip-button");
    if (retryBtn) {
      retryBtn.disabled = state.equipGrant.submitting;
    }
  }

  async function startEquipGrantSubmission() {
    const uid = selectedPlayerUid();
    if (uid === null) {
      setFeedback("equip-feedback", "请先选择目标玩家。", "error");
      return;
    }
    const tpl = state.equipGrant.selectedTemplate;
    if (!tpl) {
      setFeedback("equip-feedback", "请先选择一件装备模板。", "error");
      return;
    }
    let reason = byId("equip-reason").value.trim();
    if (!reason && isPlayerMode()) {
      reason = "桌面端发装";
    }
    if (!reason) {
      setFeedback("equip-feedback", "请填写发装原因。", "error");
      byId("equip-reason").focus();
      return;
    }

    const level = Math.max(0, Math.min(15, Math.round(Number(state.equipGrant.level) || 0)));
    const count = Math.max(1, Math.min(20, Math.round(Number(byId("equip-count-input").value) || 1)));

    let mainAttrType = 0;
    let mainAttrValue = 0;
    if (!state.equipGrant.mainAuto) {
      mainAttrType = Number(state.equipGrant.mainAttrType) || 0;
      if (mainAttrType <= 0) {
        setFeedback("equip-feedback", "请选择自定义主属性类型。", "error");
        return;
      }
      const rawMain = displayToRawInt(state.equipGrant.mainAttrDisplayValue, mainAttrType);
      if (rawMain === null) {
        setFeedback("equip-feedback", "自定义主属性数值无效。", "error");
        byId("equip-main-value").focus();
        return;
      }
      mainAttrValue = rawMain;
    }

    const subErrors = validateEquipSubRows();
    const firstSubErr = subErrors.find(Boolean);
    if (firstSubErr) {
      setFeedback("equip-feedback", firstSubErr, "error");
      return;
    }

    const subAttrCount = state.equipGrant.subAttrCount;
    const subAttrs = [];
    for (let i = 0; i < subAttrCount; i++) {
      const sub = state.equipGrant.subAttrs[i];
      const rawSub = displayToRawInt(sub.displayValue, sub.propEnum);
      if (rawSub === null) {
        setFeedback("equip-feedback", `第 ${i + 1} 条副属性数值无效。`, "error");
        return;
      }
      subAttrs.push({
        propType: Number(sub.propEnum),
        value: rawSub
      });
    }

    const basePayload = {
      uid,
      tableId: tpl.id,
      suitId: state.equipGrant.selectedSuitId || 0,
      level,
      mainAttrType,
      mainAttrValue,
      subAttrCount,
      subAttrs,
      count,
      locked: Boolean(state.equipGrant.locked),
      reason
    };

    const request = prepareIdempotentRequest("equip", basePayload);
    await submitEquipGrantRequest({ uid, ...request });
  }

  async function submitEquipGrantRequest(request) {
    if (state.equipGrant.submitting) {
      return;
    }
    state.equipGrant.submitting = true;
    updateEquipGrantSubmitState();
    setFeedback(
      "equip-feedback",
      isPlayerMode()
        ? "正在发放装备…"
        : `正在向 UID ${request.uid} 发放定制装备，requestId ${request.requestId}…`,
      "info"
    );

    try {
      const response = await requestJSON(
        `/api/players/${encodeURIComponent(String(request.uid))}/equip-grant`,
        {
          method: "POST",
          body: request.body
        }
      );
      state.equipGrantPending = null;
      setHidden("equip-pending", true);

      const equips = Array.isArray(response && response.equips) ? response.equips : [];
      const deliveryText = describeRewardDelivery(response && response.delivery);
      setFeedback(
        "equip-feedback",
        isPlayerMode()
          ? `已发放 ${equips.length} 件装备。${deliveryText}`
          : `已成功发放 ${equips.length} 件定制装备（requestId ${request.requestId}）。${deliveryText}`,
        "success"
      );
      showToast(`已成功发放 ${equips.length} 件定制装备`, "success");
      renderEquipGrantResult(equips, deliveryText, Boolean(response && response.replayed));
      if (state.selectedPlayer && Number(state.selectedPlayer.uid) === Number(request.uid)) {
        await loadPlayer(request.uid, { quiet: true });
      }
    } catch (error) {
      state.equipGrantPending = request;
      byId("equip-pending-text").textContent = `上次发装请求失败 · UID ${request.uid} · requestId ${request.requestId}`;
      setHidden("equip-pending", false);
      setFeedback(
        "equip-feedback",
        `${apiErrorMessage(error)} 失败请求号已保留，重试会沿用同一 requestId。`,
        "error"
      );
      showToast(apiErrorMessage(error), "error");
    } finally {
      state.equipGrant.submitting = false;
      updateEquipGrantSubmitState();
    }
  }

  function renderEquipGrantResult(equips, deliveryText, replayed) {
    const card = byId("equip-result-card");
    const summary = byId("equip-result-summary");
    const list = byId("equip-result-list");
    if (!card || !summary || !list) {
      return;
    }
    clearNode(list);
    if (!equips.length) {
      setHidden(card, true);
      return;
    }
    summary.textContent = `${replayed ? "幂等重放 · " : ""}共 ${equips.length} 件 · ${deliveryText}`;
    equips.forEach((eq) => {
      const item = createNode("div", "equip-result-item");
      const mainMeta = equipAttrMeta(eq.mainAttrType);
      const mainName = mainMeta ? mainMeta.name : `属性#${eq.mainAttrType}`;
      const mainFormatted = formatEquipRawValue(eq.mainAttrType, eq.mainAttrValue);
      const subsText = (eq.subAttrs || [])
        .map((sub) => {
          const sMeta = equipAttrMeta(sub.propEnum);
          const sName = sMeta ? sMeta.name : sub.propType || `#${sub.propEnum}`;
          return `${sName} +${formatEquipRawValue(sub.propEnum, sub.value)}`;
        })
        .join(" / ");
      item.textContent = `EquipUID ${eq.equipUid} · ${eq.name || `#${eq.tableId}`} +${eq.level} (${eq.suitName || eq.suitId}) · 主属性: ${mainName} +${mainFormatted}${
        subsText ? ` · 副词条: ${subsText}` : ""
      }`;
      list.appendChild(item);
    });
    setHidden(card, false);
  }

  function arrayBufferToBase64(buffer) {
    const bytes = new Uint8Array(buffer);
    const chunkSize = 0x8000;
    const parts = [];
    for (let i = 0; i < bytes.length; i += chunkSize) {
      parts.push(String.fromCharCode.apply(null, bytes.subarray(i, i + chunkSize)));
    }
    return btoa(parts.join(""));
  }

  async function copyTextWithFallback(text) {
    if (!text) {
      return false;
    }
    if (navigator.clipboard && typeof navigator.clipboard.writeText === "function") {
      try {
        await navigator.clipboard.writeText(text);
        return true;
      } catch (_error) {
        // Fallback below for non-HTTPS or restricted WebViews.
      }
    }
    const codeBox = byId("save-transfer-export-code");
    if (codeBox && codeBox.value === text && document.body) {
      try {
        codeBox.focus();
        codeBox.select();
        codeBox.setSelectionRange(0, codeBox.value.length);
        if (document.execCommand && document.execCommand("copy")) {
          return true;
        }
      } catch (_error) {
        // Continue to temporary textarea fallback.
      }
    }
    const temp = document.createElement("textarea");
    temp.value = text;
    temp.setAttribute("readonly", "");
    temp.className = "sr-only";
    document.body.appendChild(temp);
    try {
      temp.select();
      temp.setSelectionRange(0, temp.value.length);
      return Boolean(document.execCommand && document.execCommand("copy"));
    } catch (_error) {
      return false;
    } finally {
      temp.remove();
    }
  }

  function formatTransferCarrierLabel(format) {
    switch (String(format || "").toLowerCase()) {
      case "file":
        return "二进制文件 (.agfsave)";
      case "ascii":
        return "纯英文存档码 (AGF2:)";
      default:
        return displayValue(format);
    }
  }

  function updateSaveTransferImportConfirmState() {
    const check = byId("save-transfer-import-confirm-check");
    const submitBtn = byId("save-transfer-import-submit-btn");
    if (!submitBtn) {
      return;
    }
    const checked = Boolean(check && check.checked);
    submitBtn.disabled =
      !state.saveTransfer.target ||
      !state.saveTransfer.previewValid ||
      !state.saveTransfer.previewPayload ||
      !checked ||
      state.saveTransfer.importing;
  }

  function resetSaveTransferPreviewState() {
    state.saveTransfer.previewRevision += 1;
    state.saveTransfer.previewValid = false;
    state.saveTransfer.previewPayload = null;
    setHidden("save-transfer-preview-box", true);
    const check = byId("save-transfer-import-confirm-check");
    if (check) {
      check.checked = false;
    }
    updateSaveTransferImportConfirmState();
  }

  function setSaveTransferPlayerPicking(picking) {
    state.saveTransfer.pickingPlayer = picking;
    byId("app-view").toggleAttribute("data-save-transfer-picking", picking);
    setHidden("save-transfer-cancel-pick", !picking);
    if (state.currentPage === "players") {
      byId("page-title").textContent = picking ? "选择要迁移的玩家" : PAGE_META.players.title;
    }
  }

  function setSaveTransferMode(mode) {
    byId("save-transfer-dialog").dataset.saveTransferMode = mode;
    document.querySelectorAll("[data-save-transfer-tab]").forEach((button) => {
      button.setAttribute("aria-pressed", String(button.dataset.saveTransferTab === mode));
    });
    byId("save-transfer-content").scrollTop = 0;
  }

  function isCurrentSaveTransferTarget(target) {
    return state.saveTransfer.target === target && byId("save-transfer-dialog").open;
  }

  function openSaveTransferDialog(player) {
    const dialog = byId("save-transfer-dialog");
    if (!state.authenticated || dialog.open) {
      return;
    }
    const uid = Number(player?.uid);
    if (!isValidUid(uid)) {
      showToast("请先选择一位玩家，再打开存档迁移。", "error");
      return;
    }
    const nickname = hasDisplayValue(player.nickname) ? String(player.nickname) : "未命名玩家";
    const account = hasDisplayValue(player.account) ? String(player.account) : "—";
    state.saveTransfer.target = { uid, account };
    const targetLabel = `UID ${uid} · ${nickname}`;
    byId("save-transfer-target").textContent = targetLabel;
    byId("save-transfer-target").title = `${targetLabel} · 登录账号 ${account}`;
    byId("save-transfer-import-warning").textContent =
      `将覆盖 ${targetLabel}（登录账号 ${account}）的游戏数据。系统会先备份原存档，并保留目标账号的登录凭据。`;
    setFeedback("save-transfer-export-feedback", "");
    setFeedback("save-transfer-import-feedback", "");
    setHidden("save-transfer-export-result", true);
    setHidden("save-transfer-import-result", true);
    resetSaveTransferPreviewState();
    dialog.showModal();
    dialog.scrollTop = 0;
    dialog.querySelector(".save-transfer-dialog-body").scrollTop = 0;
    setSaveTransferMode("export");
  }

  function buildSaveTransferPayloadFromInputs() {
    const codeInput = byId("save-transfer-import-code");
    const rawCode = codeInput ? codeInput.value.trim() : "";
    if (state.saveTransfer.fileBase64) {
      return { fileBase64: state.saveTransfer.fileBase64 };
    }
    if (rawCode) {
      return { code: rawCode };
    }
    return null;
  }

  function renderSaveTransferExportResult(response) {
    const resultWrap = byId("save-transfer-export-result");
    const statsNode = byId("save-transfer-export-stats");
    const codeBox = byId("save-transfer-export-code");
    if (!resultWrap || !statsNode || !codeBox) {
      return;
    }
    const summary = (response && response.summary) || {};
    const code = String((response && response.code) || "");
    const charCount = Number(summary.encodedChars) || Array.from(code).length;
    const rawBytes = Number(summary.rawBytes) || 0;
    const encodedBytes = Number(summary.encodedBytes) || 0;
    const ratio =
      rawBytes > 0 && encodedBytes > 0
        ? `${((encodedBytes / rawBytes) * 100).toFixed(1)}%`
        : summary.compressionRatio
          ? `${(Number(summary.compressionRatio) * 100).toFixed(1)}%`
          : "—";

    clearNode(statsNode);
    const pills = [
      `格式：${formatTransferCarrierLabel(response.format || summary.format)}`,
      `字符数：${formatNumber(charCount)}`,
      `原始→压缩：${formatBytes(rawBytes)} → ${formatBytes(summary.compressedBytes)}`,
      `体积占比：${ratio}`,
      `战姬：${formatNumber(summary.armorGirlCount)} 名`,
      `装备：${formatNumber(summary.equipCount)} 件`
    ];
    pills.forEach((text) => {
      statsNode.appendChild(createNode("span", "save-transfer-stat-pill mono", text));
    });
    codeBox.value = code;
    setHidden(resultWrap, false);
  }

  async function handleSaveTransferExportCode() {
    const target = state.saveTransfer.target;
    if (!target || state.saveTransfer.exporting) {
      return;
    }
    const { uid } = target;
    const btn = byId("save-transfer-export-btn");
    state.saveTransfer.exporting = true;
    setButtonBusy(btn, true, "正在生成…");
    setFeedback("save-transfer-export-feedback", "");
    try {
      const response = await requestJSON(
        `/api/v2/players/${encodeURIComponent(String(uid))}/transfer/export`,
        {
          method: "POST",
          body: { format: "ascii" }
        }
      );
      if (!isCurrentSaveTransferTarget(target)) {
        return;
      }
      renderSaveTransferExportResult(response);
      setFeedback("save-transfer-export-feedback", "已生成可离线迁移的存档码。", "success");
      if (isMobileMode()) {
        byId("save-transfer-copy-btn").scrollIntoView({ block: "nearest", inline: "nearest" });
      }
      showToast("存档码生成成功", "success");
    } catch (error) {
      if (isCurrentSaveTransferTarget(target)) {
        setFeedback("save-transfer-export-feedback", apiErrorMessage(error), "error");
        showToast(apiErrorMessage(error), "error");
      }
    } finally {
      state.saveTransfer.exporting = false;
      setButtonBusy(btn, false);
    }
  }

  function bindNativeSaveFiles() {
    if (!NATIVE_SAVE_FILES) {
      return;
    }
    byId("save-transfer-download-btn").textContent = "保存文件";
    byId("save-transfer-export-hint").textContent = "文件会保存到手机的 AGFServer 目录。";
    window.addEventListener("message", (event) => {
      if (event.data !== "agf-save-files" || event.ports.length !== 1 ||
          (event.source && event.source !== window)) {
        return;
      }
      const transfer = state.saveTransfer;
      const port = event.ports[0];
      if (transfer.nativePort) {
        transfer.nativePort.close();
      }
      if (transfer.nativeRequest) {
        transfer.nativeRequest.finish(null, new Error("安卓文件保存已重新连接，请重试。"));
      }
      transfer.nativePort = port;
      port.onmessage = (message) => {
        try {
          const reply = JSON.parse(message.data);
          const pending = transfer.nativeRequest;
          if (transfer.nativePort === port && pending && reply?.id === pending.id) {
            pending.finish(reply);
          }
        } catch (_error) {
          // Ignore malformed messages.
        }
      };
      port.start();
    });
  }

  function requestNativeSaveFile(uid) {
    const transfer = state.saveTransfer;
    if (!transfer.nativePort) {
      return Promise.reject(new Error("安卓文件保存尚未连接，请稍候再试。"));
    }
    return new Promise((resolve, reject) => {
      const request = {
        id: ++transfer.nativeRequestId,
        finish(result, error) {
          window.clearTimeout(timeout);
          transfer.nativeRequest = null;
          if (error) {
            reject(error);
          } else {
            resolve(result);
          }
        }
      };
      const timeout = window.setTimeout(() => {
        request.finish(null, new Error("等待安卓保存结果超时，请检查 AGFServer 目录后再试。"));
      }, 45000);
      transfer.nativeRequest = request;
      try {
        transfer.nativePort.postMessage(JSON.stringify({ id: request.id, uid: String(uid) }));
      } catch (_error) {
        request.finish(null, new Error("安卓文件保存已断开，请刷新 GM 页面后再试。"));
      }
    });
  }

  function showSaveTransferFileFeedback(message, tone) {
    setFeedback("save-transfer-export-feedback", message, tone);
    if (isMobileMode()) {
      byId("save-transfer-export-feedback").scrollIntoView({ block: "nearest", inline: "nearest" });
    }
  }

  async function handleSaveTransferDownloadFile() {
    const target = state.saveTransfer.target;
    if (!target || state.saveTransfer.exporting) {
      return;
    }
    const { uid } = target;
    const btn = byId("save-transfer-download-btn");
    const path = `/api/v2/players/${encodeURIComponent(String(uid))}/transfer/export`;
    state.saveTransfer.exporting = true;
    setButtonBusy(btn, true, NATIVE_SAVE_FILES ? "正在保存…" : "正在打包…");
    setFeedback("save-transfer-export-feedback", "");

    const startedAt = typeof performance !== "undefined" ? performance.now() : Date.now();
    try {
      if (NATIVE_SAVE_FILES) {
        const reply = await requestNativeSaveFile(uid);
        const elapsedMs = Math.max(1, Math.round(performance.now() - startedAt));
        if (!reply.path || reply.error) {
          const message = reply.error || "安卓未返回保存路径。";
          recordApiReceipt("POST", path, reply.status, elapsedMs, false, message);
          if (reply.status === 401) {
            expireSession(message);
          }
          throw new Error(message);
        }
        const message = `已保存到 ${reply.path}（${formatBytes(reply.bytes)}）。`;
        recordApiReceipt("POST", path, reply.status, elapsedMs, true, message);
        if (isCurrentSaveTransferTarget(target)) {
          showSaveTransferFileFeedback(message, "success");
          showToast("存档文件已保存", "success");
        }
        return;
      }
      const { response, elapsedMs } = await requestRaw(path, {
        method: "POST",
        accept: null,
        body: { format: "file" },
        timeoutMessage: "下载请求超时，请检查服务端状态。"
      });
      if (!response.ok) {
        let message = `下载失败（HTTP ${response.status}）。`;
        try {
          const errPayload = await response.json();
          if (errPayload && typeof errPayload.error === "string" && errPayload.error) {
            message = errPayload.error;
          }
        } catch (_err) {
          // Ignore non-JSON error body.
        }
        recordApiReceipt("POST", path, response.status, elapsedMs, false, message);
        if (response.status === 401) {
          expireSession(message);
        }
        throw new Error(message);
      }

      const blob = await response.blob();
      if (!isCurrentSaveTransferTarget(target)) {
        return;
      }
      const disposition = response.headers.get("Content-Disposition") || "";
      const match = /filename="?([^";]+)"?/i.exec(disposition);
      const filename = match && match[1] ? match[1] : `agf_save_${uid}.agfsave`;
      recordApiReceipt("POST", path, response.status, elapsedMs, true, `下载 ${filename} (${blob.size} B)`);

      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = filename;
      document.body.appendChild(link);
      link.click();
      link.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
      showSaveTransferFileFeedback(
        `已交给浏览器下载 ${filename}（${formatBytes(blob.size)}）。`,
        "success"
      );
      showToast("请在浏览器下载列表查看存档文件", "success");
    } catch (error) {
      const message = apiErrorMessage(error);
      if (isCurrentSaveTransferTarget(target)) {
        showSaveTransferFileFeedback(message, "error");
        showToast(message, "error");
      }
    } finally {
      state.saveTransfer.exporting = false;
      setButtonBusy(btn, false);
    }
  }

  function renderSaveTransferPreview(response) {
    const summary = (response && response.summary) || {};
    byId("save-transfer-preview-uid").textContent = displayValue(summary.sourceUid);
    byId("save-transfer-preview-nickname").textContent = hasDisplayValue(summary.nickname)
      ? String(summary.nickname)
      : "未命名玩家";
    byId("save-transfer-preview-level").textContent = `Lv.${displayValue(summary.level)} · ${formatTransferCarrierLabel(summary.format)}`;
    byId("save-transfer-preview-counts").textContent = `战姬 ${formatNumber(summary.armorGirlCount)} 名 · 装备 ${formatNumber(summary.equipCount)} 件`;
    byId("save-transfer-preview-modules").textContent = `背包 ${formatNumber(summary.itemCount)} 项 · 扩展模块 ${formatNumber(summary.moduleCount)} 个`;
    byId("save-transfer-preview-assets").textContent = `金币 ${formatNumber(summary.gold)} · 钻石 ${formatNumber(summary.diamond)} · 付费钻 ${formatNumber(summary.vDiamond)}`;

    const warningsNode = byId("save-transfer-preview-warnings");
    const warnings = Array.isArray(response && response.warnings) ? response.warnings : [];
    clearNode(warningsNode);
    if (warnings.length) {
      warnings.forEach((msg) => {
        warningsNode.appendChild(createNode("div", "", `注意：${msg}`));
      });
      setHidden(warningsNode, false);
    } else {
      setHidden(warningsNode, true);
    }
    setHidden("save-transfer-preview-box", false);
  }

  async function handleSaveTransferPreview() {
    const target = state.saveTransfer.target;
    if (!target || state.saveTransfer.previewing) {
      return;
    }
    if (byId("save-transfer-import-file").files.length && !state.saveTransfer.fileBase64) {
      setFeedback("save-transfer-import-feedback", "正在读取所选文件…", "info");
      return;
    }
    const payload = buildSaveTransferPayloadFromInputs();
    if (!payload) {
      setFeedback("save-transfer-import-feedback", "请先粘贴存档码或选择 .agfsave 文件。", "error");
      return;
    }
    const btn = byId("save-transfer-preview-btn");
    state.saveTransfer.previewing = true;
    setButtonBusy(btn, true, "正在解析…");
    setFeedback("save-transfer-import-feedback", "");
    setHidden("save-transfer-import-result", true);
    resetSaveTransferPreviewState();
    const revision = state.saveTransfer.previewRevision;
    try {
      const response = await requestJSON("/api/v2/players/transfer/preview", {
        method: "POST",
        body: payload
      });
      if (!isCurrentSaveTransferTarget(target) || state.saveTransfer.previewRevision !== revision) {
        return;
      }
      if (!response || response.valid !== true) {
        throw new Error("存档校验未通过。");
      }
      state.saveTransfer.previewValid = true;
      state.saveTransfer.previewPayload = payload;
      renderSaveTransferPreview(response);
      updateSaveTransferImportConfirmState();
      setFeedback("save-transfer-import-feedback", "解析校验通过，请核对摘要并勾选确认后执行覆盖。", "success");
      if (isMobileMode()) {
        byId("save-transfer-preview-box").scrollIntoView({ block: "start", inline: "nearest" });
      }
    } catch (error) {
      if (isCurrentSaveTransferTarget(target) && state.saveTransfer.previewRevision === revision) {
        resetSaveTransferPreviewState();
        setFeedback("save-transfer-import-feedback", apiErrorMessage(error), "error");
        showToast(apiErrorMessage(error), "error");
      }
    } finally {
      state.saveTransfer.previewing = false;
      setButtonBusy(btn, false);
    }
  }

  async function handleSaveTransferImport() {
    const target = state.saveTransfer.target;
    const check = byId("save-transfer-import-confirm-check");
    if (!target || !state.saveTransfer.previewValid || !state.saveTransfer.previewPayload) {
      return;
    }
    const { uid } = target;
    if (!check || !check.checked) {
      setFeedback("save-transfer-import-feedback", "请先勾选确认复选框。", "error");
      return;
    }
    if (state.saveTransfer.importing) {
      return;
    }
    const btn = byId("save-transfer-import-submit-btn");
    const reasonInput = byId("save-transfer-import-reason");
    const reason = reasonInput && reasonInput.value.trim() ? reasonInput.value.trim() : "GM 存档迁移导入";
    const body = {
      ...state.saveTransfer.previewPayload,
      confirm: true,
      reason
    };

    state.saveTransfer.importing = true;
    updateSaveTransferImportConfirmState();
    setButtonBusy(btn, true, "正在导入覆盖…");
    setFeedback("save-transfer-import-feedback", "");
    try {
      const response = await requestJSON(
        `/api/v2/players/${encodeURIComponent(String(uid))}/transfer/import`,
        {
          method: "POST",
          body
        }
      );
      if (state.authenticated) {
        if (selectedPlayerUid() === uid) {
          void loadPlayer(uid, { quiet: true });
        }
        void loadPlayerDirectory({
          query: state.playerDirectory.query,
          offset: state.playerDirectory.offset,
          quiet: true
        });
      }
      if (!isCurrentSaveTransferTarget(target)) {
        return;
      }
      const summary = (response && response.summary) || {};
      const targetAccount =
        (response && hasDisplayValue(response.targetAccount) && String(response.targetAccount)) || target.account;
      const backupLabel = (response && (response.backupName || response.backupPath)) || "已自动备份";
      const successMsg = `导入覆盖完成，请使用登录账号「${targetAccount}」进入游戏（原密码与登录方式保持不变）。`;
      const resultBox = byId("save-transfer-import-result");
      if (resultBox) {
        clearNode(resultBox);
        resultBox.appendChild(createNode("strong", "", successMsg));
        resultBox.appendChild(
          createNode(
            "div",
            "muted-text mono",
            `目标：UID ${uid}（${summary.nickname || "未命名玩家"} · Lv.${displayValue(summary.level)}） · 自动备份：${backupLabel} · 战姬 ${formatNumber(summary.armorGirlCount)} / 装备 ${formatNumber(summary.equipCount)}`
          )
        );
        setHidden(resultBox, false);
      }
      resetSaveTransferPreviewState();
      setFeedback("save-transfer-import-feedback", successMsg, "success");
      showToast(`UID ${uid} 导入完成，请使用登录账号「${targetAccount}」进入游戏`, "success");
    } catch (error) {
      if (isCurrentSaveTransferTarget(target)) {
        setFeedback("save-transfer-import-feedback", apiErrorMessage(error), "error");
        showToast(apiErrorMessage(error), "error");
      }
    } finally {
      state.saveTransfer.importing = false;
      setButtonBusy(btn, false);
      updateSaveTransferImportConfirmState();
    }
  }

  function clearSaveTransferSelectedFile() {
    const fileInput = byId("save-transfer-import-file");
    const fileLabel = byId("save-transfer-import-file-name");
    state.saveTransfer.fileBase64 = "";
    fileInput.value = "";
    fileLabel.textContent = "";
    setHidden("save-transfer-file-selection", true);
    try {
      state.saveTransfer.nativePort?.postMessage("discard-picker-cache");
    } catch (_error) {
      // Closing the Android page also clears this cache.
    }
    resetSaveTransferPreviewState();
  }

  function bindSaveTransferEvents() {
    const dialog = byId("save-transfer-dialog");
    const closeTop = byId("save-transfer-close-top");
    const closeBottom = byId("save-transfer-close-bottom");
    const exportBtn = byId("save-transfer-export-btn");
    const downloadBtn = byId("save-transfer-download-btn");
    const copyBtn = byId("save-transfer-copy-btn");
    const previewBtn = byId("save-transfer-preview-btn");
    const submitBtn = byId("save-transfer-import-submit-btn");
    const confirmCheck = byId("save-transfer-import-confirm-check");
    const importCode = byId("save-transfer-import-code");
    const importFile = byId("save-transfer-import-file");
    const clearFileBtn = byId("save-transfer-import-file-clear");

    bindNativeSaveFiles();
    byId("save-transfer-choose-file").addEventListener("click", () => importFile.click());
    const quickButton = byId("save-transfer-quick-button");
    quickButton.addEventListener("click", () => {
      setSaveTransferPlayerPicking(true);
      navigateTo("players");
    });
    byId("save-transfer-cancel-pick").addEventListener("click", () => {
      setSaveTransferPlayerPicking(false);
      byId("main-content").scrollTop = 0;
      focusQuietly(quickButton);
    });
    document.querySelectorAll("[data-save-transfer-tab]").forEach((button) => {
      button.addEventListener("click", () => setSaveTransferMode(button.dataset.saveTransferTab));
    });
    dialog.addEventListener("close", () => {
      if (dialog.open) {
        return;
      }
      state.saveTransfer.target = null;
      byId("save-transfer-export-code").value = "";
      byId("save-transfer-import-code").value = "";
      const reason = byId("save-transfer-import-reason");
      reason.value = reason.defaultValue;
      clearSaveTransferSelectedFile();
    });

    const closeDialog = () => {
      if (dialog && dialog.open) {
        dialog.close("close");
      }
    };
    if (closeTop) {
      closeTop.addEventListener("click", closeDialog);
    }
    if (closeBottom) {
      closeBottom.addEventListener("click", closeDialog);
    }
    if (exportBtn) {
      exportBtn.addEventListener("click", () => {
        void handleSaveTransferExportCode();
      });
    }
    if (downloadBtn) {
      downloadBtn.addEventListener("click", () => {
        void handleSaveTransferDownloadFile();
      });
    }
    if (copyBtn) {
      copyBtn.addEventListener("click", async () => {
        const codeBox = byId("save-transfer-export-code");
        const text = codeBox ? codeBox.value : "";
        const ok = await copyTextWithFallback(text);
        showToast(
          ok ? "已复制存档码到剪贴板" : "自动复制受限，请全选上方文本框手动复制",
          ok ? "success" : "info"
        );
      });
    }
    if (previewBtn) {
      previewBtn.addEventListener("click", () => {
        void handleSaveTransferPreview();
      });
    }
    if (submitBtn) {
      submitBtn.addEventListener("click", () => {
        void handleSaveTransferImport();
      });
    }
    if (confirmCheck) {
      confirmCheck.addEventListener("change", updateSaveTransferImportConfirmState);
    }
    if (importCode) {
      importCode.addEventListener("input", () => {
        resetSaveTransferPreviewState();
      });
    }
    if (clearFileBtn) {
      clearFileBtn.addEventListener("click", clearSaveTransferSelectedFile);
    }
    importFile.addEventListener("change", async () => {
      const file = importFile.files[0];
      if (!file) {
        clearSaveTransferSelectedFile();
        return;
      }
      if (!file.size || file.size > SAVE_TRANSFER_FILE_LIMIT) {
        clearSaveTransferSelectedFile();
        setFeedback("save-transfer-import-feedback", file.size ? "存档文件超过 16 MiB。" : "存档文件为空。", "error");
        return;
      }
      state.saveTransfer.fileBase64 = "";
      resetSaveTransferPreviewState();
      setHidden("save-transfer-file-selection", true);
      setFeedback("save-transfer-import-feedback", "正在读取所选文件…", "info");
      const target = state.saveTransfer.target;
      const isCurrentFile = () => isCurrentSaveTransferTarget(target) && importFile.files[0] === file;
      try {
        const buffer = await file.arrayBuffer();
        if (!isCurrentFile()) {
          return;
        }
        state.saveTransfer.fileBase64 = arrayBufferToBase64(buffer);
        byId("save-transfer-import-file-name").textContent = `已选 ${file.name}（${formatBytes(file.size)}）。`;
        const selection = byId("save-transfer-file-selection");
        setHidden(selection, false);
        setFeedback("save-transfer-import-feedback", "");
        if (isMobileMode()) {
          selection.scrollIntoView({ block: "nearest", inline: "nearest" });
        }
      } catch (_error) {
        if (isCurrentFile()) {
          clearSaveTransferSelectedFile();
          setFeedback("save-transfer-import-feedback", "读取所选文件失败，请重试。", "error");
        }
      }
    });
  }

  /* ==========================================================================
     Online Players Monitoring & Safe Kick
     ========================================================================== */

  function jumpToInspectPlayer(uidValue) {
    const uid = Number(uidValue);
    if (!isValidUid(uid)) {
      return;
    }
    state.selectedPlayerUid = uid;
    setPlayersSubView("directory", { load: false });
    if (state.currentPage !== "players") {
      navigateTo("players");
    }
    if (!state.playerDirectory.loaded && !state.playerDirectory.loading) {
      void loadPlayerDirectory({ query: "", offset: 0 });
    }
    void loadPlayer(uid);
  }

  function jumpToMailPlayer(uidValue) {
    const uid = Number(uidValue);
    if (!isValidUid(uid)) {
      return;
    }
    byId("mail-target-single").checked = true;
    byId("mail-uid").value = String(uid);
    navigateTo("mail");
    updateMailTargetUi();
    window.setTimeout(() => {
      const title = byId("mail-title");
      if (title) {
        title.focus();
      }
    }, 60);
    showToast(`已切换至邮件页并预填 UID ${uid}`, "info");
  }

  function setPlayersSubView(view, options = {}) {
    const next = view === "online" ? "online" : view === "allowlist" ? "allowlist" : "directory";
    state.playersSubView = next;
    const dirBtn = byId("players-view-directory");
    const onlineBtn = byId("players-view-online");
    const allowBtn = byId("players-view-allowlist");
    const dirPanel = byId("players-directory-view");
    const onlinePanel = byId("online-players-panel");
    const allowPanel = byId("allowlist-panel");
    if (dirBtn) {
      dirBtn.classList.toggle("is-active", next === "directory");
      dirBtn.setAttribute("aria-selected", String(next === "directory"));
    }
    if (onlineBtn) {
      onlineBtn.classList.toggle("is-active", next === "online");
      onlineBtn.setAttribute("aria-selected", String(next === "online"));
    }
    if (allowBtn) {
      allowBtn.classList.toggle("is-active", next === "allowlist");
      allowBtn.setAttribute("aria-selected", String(next === "allowlist"));
    }
    if (dirPanel) {
      dirPanel.hidden = next !== "directory";
    }
    if (onlinePanel) {
      onlinePanel.hidden = next !== "online";
    }
    if (allowPanel) {
      allowPanel.hidden = next !== "allowlist";
    }
    if (next === "online") {
      if (options.load !== false && state.authenticated && state.currentPage === "players") {
        void loadOnlinePlayers();
        startOnlinePlayersPolling();
      }
    } else if (next === "allowlist") {
      stopOnlinePlayersPolling();
      if (options.load !== false && state.authenticated && state.currentPage === "players") {
        void loadAllowlist();
      }
    } else {
      stopOnlinePlayersPolling();
      if (options.load !== false && state.authenticated && state.currentPage === "players" && !state.playerDirectory.loaded) {
        void loadPlayerDirectory({ query: "", offset: 0 });
      }
    }
  }

  function startOnlinePlayersPolling() {
    stopOnlinePlayersPolling();
    if (document.hidden || !state.onlinePlayers.autoRefresh) {
      return;
    }
    state.onlinePlayers.timer = window.setInterval(() => {
      if (
        state.authenticated &&
        state.currentPage === "players" &&
        state.playersSubView === "online" &&
        state.onlinePlayers.autoRefresh &&
        !document.hidden
      ) {
        void loadOnlinePlayers({ quiet: true });
      }
    }, 5000);
  }

  function stopOnlinePlayersPolling() {
    if (state.onlinePlayers.timer !== null) {
      window.clearInterval(state.onlinePlayers.timer);
      state.onlinePlayers.timer = null;
    }
  }

  function bindOnlinePlayersEvents() {
    const dirBtn = byId("players-view-directory");
    if (dirBtn) {
      dirBtn.addEventListener("click", () => setPlayersSubView("directory"));
    }
    const onlineBtn = byId("players-view-online");
    if (onlineBtn) {
      onlineBtn.addEventListener("click", () => setPlayersSubView("online"));
    }
    const allowBtn = byId("players-view-allowlist");
    if (allowBtn) {
      allowBtn.addEventListener("click", () => setPlayersSubView("allowlist"));
    }
    const refreshBtn = byId("online-players-refresh-btn");
    if (refreshBtn) {
      refreshBtn.addEventListener("click", () => {
        void loadOnlinePlayers();
      });
    }
    const autoCheck = byId("online-players-autorefresh");
    if (autoCheck) {
      autoCheck.addEventListener("change", () => {
        state.onlinePlayers.autoRefresh = autoCheck.checked;
        if (autoCheck.checked) {
          startOnlinePlayersPolling();
        } else {
          stopOnlinePlayersPolling();
        }
      });
    }
    const searchInput = byId("online-players-search");
    if (searchInput) {
      searchInput.addEventListener("input", () => {
        state.onlinePlayers.query = searchInput.value.trim();
        renderOnlinePlayersTable();
      });
    }
    const clearBtn = byId("online-players-clear-btn");
    if (clearBtn) {
      clearBtn.addEventListener("click", () => {
        if (searchInput) {
          searchInput.value = "";
        }
        state.onlinePlayers.query = "";
        state.onlinePlayers.stateFilter = "all";
        document.querySelectorAll("[data-online-state]").forEach((pill) => {
          pill.classList.toggle("is-active", pill.dataset.onlineState === "all");
        });
        renderOnlinePlayersTable();
        if (searchInput) {
          searchInput.focus();
        }
      });
    }
    document.querySelectorAll("[data-online-state]").forEach((pill) => {
      pill.addEventListener("click", () => {
        const nextState = pill.dataset.onlineState || "all";
        state.onlinePlayers.stateFilter = nextState;
        document.querySelectorAll("[data-online-state]").forEach((btn) => {
          btn.classList.toggle("is-active", btn.dataset.onlineState === nextState);
        });
        renderOnlinePlayersTable();
      });
    });

    const kickForm = byId("kick-player-form");
    if (kickForm) {
      kickForm.addEventListener("submit", (event) => {
        event.preventDefault();
        void submitKickPlayer();
      });
    }
    const kickCancel = byId("kick-player-cancel-btn");
    if (kickCancel) {
      kickCancel.addEventListener("click", () => {
        const dlg = byId("kick-player-dialog");
        if (dlg && dlg.open) {
          dlg.close("cancel");
        }
      });
    }
    const kickDlg = byId("kick-player-dialog");
    if (kickDlg) {
      kickDlg.addEventListener("close", () => {
        state.kickTarget = null;
        const reasonInput = byId("kick-player-reason-input");
        if (reasonInput) {
          reasonInput.value = "";
        }
        setFeedback("kick-player-feedback", "");
      });
    }
  }

  async function loadOnlinePlayers(options = {}) {
    if (state.onlinePlayers.loading || !state.authenticated) {
      return;
    }
    state.onlinePlayers.loading = true;
    const refreshBtn = byId("online-players-refresh-btn");
    if (refreshBtn && !options.quiet) {
      setButtonBusy(refreshBtn, true, "刷新中…");
    }
    try {
      const resp = await requestJSON("/api/online-players");
      const list = resp && Array.isArray(resp.players) ? resp.players : [];
      state.onlinePlayers.list = list;
      state.onlinePlayers.totalOnline = Number(resp && resp.totalOnline) || list.length;
      state.onlinePlayers.inBattleCount = Number(resp && resp.inBattleCount) || 0;
      state.onlinePlayers.kickSupported = Boolean(resp && resp.kickSupported);

      const tabCount = byId("players-online-tab-count");
      if (tabCount) {
        tabCount.textContent = formatNumber(state.onlinePlayers.totalOnline);
      }
      const onlineOnlyCount = byId("player-online-only-count");
      if (onlineOnlyCount) {
        onlineOnlyCount.textContent = formatNumber(state.onlinePlayers.totalOnline);
      }
      const summary = byId("online-players-summary");
      if (summary) {
        const bd = resp && resp.battleBreakdown ? resp.battleBreakdown : {};
        summary.textContent =
          `在线 ${formatNumber(state.onlinePlayers.totalOnline)} · 战斗 ${formatNumber(state.onlinePlayers.inBattleCount)}` +
          `（PVE ${formatNumber(bd.pve || 0)} / RTA ${formatNumber(bd.rta || 0)} / 代理 ${formatNumber(bd.moh || 0)}）` +
          ` · ${shortClock()}`;
      }
      setFeedback("online-players-feedback", "");
      renderOnlinePlayersTable();
    } catch (error) {
      setFeedback("online-players-feedback", apiErrorMessage(error), "error");
      if (!options.quiet) {
        showToast(apiErrorMessage(error), "error");
      }
    } finally {
      state.onlinePlayers.loading = false;
      if (refreshBtn && !options.quiet) {
        setButtonBusy(refreshBtn, false);
      }
    }
  }

  function renderOnlinePlayersTable() {
    const tbody = byId("online-players-body");
    const empty = byId("online-players-empty");
    if (!tbody || !empty) {
      return;
    }
    const q = (state.onlinePlayers.query || "").toLowerCase();
    const filter = state.onlinePlayers.stateFilter || "all";
    const filtered = state.onlinePlayers.list.filter((p) => {
      if (filter === "battle" && !p.inBattle) {
        return false;
      }
      if (filter === "lobby" && p.inBattle) {
        return false;
      }
      if (!q) {
        return true;
      }
      const hay = [
        p.uid,
        p.nickname,
        p.account,
        p.remoteAddr,
        p.guildName,
        p.statusLabel,
        p.battleKind
      ]
        .filter((v) => v !== null && v !== undefined)
        .join(" ")
        .toLowerCase();
      return hay.includes(q);
    });

    clearNode(tbody);
    if (filtered.length === 0) {
      empty.hidden = false;
      empty.textContent =
        state.onlinePlayers.list.length === 0
          ? "当前暂无在线玩家。"
          : "没有符合当前筛选条件的在线玩家。";
      return;
    }
    empty.hidden = true;

    filtered.forEach((p) => {
      const tr = document.createElement("tr");

      const nickCell = document.createElement("td");
      const nickWrap = createNode("div", "online-nick-cell");
      nickWrap.appendChild(
        createNode("strong", "", hasDisplayValue(p.nickname) ? String(p.nickname) : "未命名指挥官")
      );
      const subParts = [];
      if (p.guildName) {
        subParts.push(`公会: ${p.guildName}`);
      }
      if (p.account) {
        subParts.push(String(p.account));
      }
      if (subParts.length > 0) {
        nickWrap.appendChild(createNode("span", "online-nick-sub", subParts.join(" · ")));
      }
      nickCell.appendChild(nickWrap);

      const lastActiveText =
        Number(p.lastActiveUnix) > 0 ? formatEventTime(Number(p.lastActiveUnix) * 1000) : "—";
      const lastCmdText = Number(p.lastCmdId) > 0 ? String(p.lastCmdId) : "—";

      const statusCell = document.createElement("td");
      statusCell.appendChild(
        createNode(
          "span",
          `status-pill ${p.inBattle ? "status-warning" : "status-positive"} status-with-dot`,
          p.statusLabel || (p.inBattle ? "战斗中" : "大厅")
        )
      );

      const actionsCell = document.createElement("td");
      const actionsWrap = createNode("div", "online-row-actions");

      const inspectBtn = createNode("button", "button button-quiet button-xs", "查看/编辑");
      inspectBtn.type = "button";
      inspectBtn.addEventListener("click", () => jumpToInspectPlayer(p.uid));

      const mailBtn = createNode("button", "button button-quiet button-xs", "快捷发信");
      mailBtn.type = "button";
      mailBtn.addEventListener("click", () => jumpToMailPlayer(p.uid));

      const copyBtn = createNode("button", "button button-quiet button-xs", "复制 UID");
      copyBtn.type = "button";
      copyBtn.addEventListener("click", async () => {
        const ok = await copyTextWithFallback(String(p.uid));
        showToast(ok ? `已复制 UID ${p.uid}` : `UID: ${p.uid}`, ok ? "success" : "info");
      });

      const kickBtn = createNode("button", "button button-danger-quiet button-xs", "踢下线");
      kickBtn.type = "button";
      kickBtn.disabled = !state.onlinePlayers.kickSupported;
      kickBtn.title = state.onlinePlayers.kickSupported
        ? "安全断开此玩家当前 TCP 会话"
        : "当前运行模式未挂载踢下线接口";
      kickBtn.addEventListener("click", () => openKickPlayerDialog(p));

      actionsWrap.append(inspectBtn, mailBtn, copyBtn, kickBtn);
      actionsCell.appendChild(actionsWrap);

      tr.append(
        createNode("td", "mono", String(p.uid)),
        nickCell,
        createNode("td", "mono", `Lv.${displayValue(p.level)}`),
        createNode("td", "mono", p.remoteAddr || "—"),
        createNode("td", "mono", formatDurationShort(p.onlineSeconds)),
        createNode("td", "mono", lastActiveText),
        createNode("td", "mono", lastCmdText),
        statusCell,
        actionsCell
      );
      tbody.appendChild(tr);
    });
  }

  function openKickPlayerDialog(player) {
    if (!player || !isValidUid(Number(player.uid))) {
      return;
    }
    state.kickTarget = player;
    byId("kick-player-uid-text").textContent = String(player.uid);
    byId("kick-player-name-text").textContent = hasDisplayValue(player.nickname)
      ? String(player.nickname)
      : "未命名指挥官";
    byId("kick-player-ip-text").textContent = player.remoteAddr || "—";
    byId("kick-player-state-text").textContent = player.statusLabel || (player.inBattle ? "战斗中" : "大厅");
    const reasonInput = byId("kick-player-reason-input");
    reasonInput.value = "";
    setFeedback("kick-player-feedback", "");
    const dlg = byId("kick-player-dialog");
    if (dlg && !dlg.open) {
      dlg.showModal();
    }
    window.setTimeout(() => reasonInput.focus(), 0);
  }

  async function submitKickPlayer() {
    const target = state.kickTarget;
    if (!target) {
      return;
    }
    const reason = byId("kick-player-reason-input").value.trim();
    if (!reason) {
      setFeedback("kick-player-feedback", "请填写踢下线原因。", "error");
      byId("kick-player-reason-input").focus();
      return;
    }
    const confirmBtn = byId("kick-player-confirm-btn");
    setButtonBusy(confirmBtn, true, "执行中…");
    try {
      const res = await requestJSON("/api/online-players/kick", {
        method: "POST",
        body: {
          uid: Number(target.uid),
          reason
        }
      });
      const dlg = byId("kick-player-dialog");
      if (dlg && dlg.open) {
        dlg.close("confirmed");
      }
      if (res && res.kicked) {
        showToast(`已将 UID ${target.uid} 安全踢下线并写入审计日志。`, "success");
      } else {
        showToast(`UID ${target.uid} 当前已离线，无需断开连接。`, "info");
      }
      void loadOnlinePlayers({ quiet: true });
      if (selectedPlayerUid() === Number(target.uid)) {
        void loadPlayer(target.uid, { quiet: true });
      }
    } catch (error) {
      setFeedback("kick-player-feedback", apiErrorMessage(error), "error");
    } finally {
      setButtonBusy(confirmBtn, false);
    }
  }

  /* ==========================================================================
     Broadcast Mail Campaigns Management
     ========================================================================== */

  function bindMailCampaignEvents() {
    const refreshBtn = byId("mail-campaigns-refresh-btn");
    if (refreshBtn) {
      refreshBtn.addEventListener("click", () => {
        void loadMailCampaigns();
      });
    }
    document.querySelectorAll("[data-campaign-status]").forEach((pill) => {
      pill.addEventListener("click", () => {
        const nextStatus = pill.dataset.campaignStatus || "all";
        state.mailCampaigns.statusFilter = nextStatus;
        document.querySelectorAll("[data-campaign-status]").forEach((btn) => {
          btn.classList.toggle("is-active", btn.dataset.campaignStatus === nextStatus);
        });
        renderMailCampaigns();
      });
    });

    const revokeForm = byId("revoke-campaign-form");
    if (revokeForm) {
      revokeForm.addEventListener("submit", (event) => {
        event.preventDefault();
        void submitRevokeCampaign();
      });
    }
    const revokeCancel = byId("revoke-campaign-cancel-btn");
    if (revokeCancel) {
      revokeCancel.addEventListener("click", () => {
        const dlg = byId("revoke-campaign-dialog");
        if (dlg && dlg.open) {
          dlg.close("cancel");
        }
      });
    }
    const revokeDlg = byId("revoke-campaign-dialog");
    if (revokeDlg) {
      revokeDlg.addEventListener("close", () => {
        state.revokeTarget = null;
        const input = byId("revoke-campaign-reason-input");
        if (input) {
          input.value = "";
        }
        setFeedback("revoke-campaign-feedback", "");
      });
    }
  }

  async function loadMailCampaigns(options = {}) {
    if (state.mailCampaigns.loading || !state.authenticated) {
      return;
    }
    state.mailCampaigns.loading = true;
    const refreshBtn = byId("mail-campaigns-refresh-btn");
    if (refreshBtn && !options.quiet) {
      setButtonBusy(refreshBtn, true, "刷新中…");
    }
    try {
      const resp = await requestJSON("/api/mail/campaigns");
      state.mailCampaigns.list = resp && Array.isArray(resp.campaigns) ? resp.campaigns : [];
      state.mailCampaigns.supported = resp ? resp.supported !== false : false;
      const countNode = byId("mail-campaigns-count");
      if (countNode) {
        countNode.textContent = `${formatNumber(state.mailCampaigns.list.length)} 项活动`;
      }
      setFeedback("mail-campaigns-feedback", "");
      renderMailCampaigns();
    } catch (error) {
      setFeedback("mail-campaigns-feedback", apiErrorMessage(error), "error");
      if (!options.quiet) {
        showToast(apiErrorMessage(error), "error");
      }
    } finally {
      state.mailCampaigns.loading = false;
      if (refreshBtn && !options.quiet) {
        setButtonBusy(refreshBtn, false);
      }
    }
  }

  function campaignStatusTone(status) {
    if (status === "active") return "positive";
    if (status === "revoked") return "danger";
    return "neutral";
  }

  function formatUnixDateTime(sec) {
    const num = Number(sec);
    if (!Number.isFinite(num) || num <= 0) {
      return "—";
    }
    return formatDateTime(new Date(num * 1000).toISOString());
  }

  function renderMailCampaigns() {
    const tbody = byId("mail-campaigns-body");
    const empty = byId("mail-campaigns-empty");
    if (!tbody || !empty) {
      return;
    }
    const filter = state.mailCampaigns.statusFilter || "all";
    const rows = state.mailCampaigns.list.filter((c) => {
      if (filter === "all") return true;
      if (filter === "active") return c.status === "active";
      if (filter === "revoked") return c.status === "revoked";
      if (filter === "expired") {
        return c.status === "expired" || c.status === "retroactive_ended" || c.status === "current_only";
      }
      return true;
    });

    clearNode(tbody);
    if (rows.length === 0) {
      empty.hidden = false;
      empty.textContent =
        state.mailCampaigns.list.length === 0
          ? "暂无全服群发邮件活动记录。发送全服补偿后将在此展示。"
          : "当前筛选状态下暂无群发活动。";
      return;
    }
    empty.hidden = true;

    rows.forEach((c) => {
      const tr = document.createElement("tr");

      const titleCell = document.createElement("td");
      const titleWrap = createNode("div", "online-nick-cell");
      titleWrap.appendChild(createNode("strong", "", c.title || "—"));
      const subText = c.note || c.reason || "";
      if (subText) {
        titleWrap.appendChild(createNode("span", "online-nick-sub", subText));
      }
      titleCell.appendChild(titleWrap);

      const itemsCell = document.createElement("td");
      const itemsWrap = createNode("div", "campaign-items-summary");
      const items = Array.isArray(c.items) ? c.items : [];
      if (items.length === 0) {
        itemsWrap.appendChild(createNode("span", "muted-text", "纯文本通知"));
      } else {
        items.slice(0, 4).forEach((it) => {
          const name = it.name || `道具#${it.id}`;
          itemsWrap.appendChild(
            createNode("span", "campaign-item-chip mono", `${name} ×${formatNumber(it.count)}`)
          );
        });
        if (items.length > 4) {
          itemsWrap.appendChild(createNode("span", "campaign-item-chip", `+${items.length - 4} 项`));
        }
      }
      itemsCell.appendChild(itemsWrap);

      const retroText =
        c.disableRetroactive || Number(c.retroactiveUntil) <= 0
          ? "仅当期（不补发）"
          : formatUnixDateTime(c.retroactiveUntil);

      const statusCell = document.createElement("td");
      statusCell.appendChild(
        createNode(
          "span",
          `status-pill status-${campaignStatusTone(c.status)} status-with-dot`,
          c.statusLabel || c.status || "—"
        )
      );

      const actionsCell = document.createElement("td");
      if (!c.revoked && c.status === "active") {
        const revokeBtn = createNode("button", "button button-danger-quiet button-xs", "停止补发");
        revokeBtn.type = "button";
        revokeBtn.addEventListener("click", () => openRevokeCampaignDialog(c));
        actionsCell.appendChild(revokeBtn);
      } else {
        actionsCell.appendChild(createNode("span", "muted-text", c.revoked ? "已撤回" : "已结束"));
      }

      tr.append(
        createNode("td", "mono", c.campaignId || "—"),
        titleCell,
        itemsCell,
        createNode("td", "mono", formatUnixDateTime(c.createdAt)),
        createNode("td", "mono", retroText),
        createNode("td", "mono", formatUnixDateTime(c.expireAt)),
        createNode("td", "mono", `${formatNumber(c.deliveredCount)} 人`),
        statusCell,
        actionsCell
      );
      tbody.appendChild(tr);
    });
  }

  function openRevokeCampaignDialog(campaign) {
    if (!campaign || !campaign.campaignId) {
      return;
    }
    state.revokeTarget = campaign;
    byId("revoke-campaign-id-text").textContent = campaign.campaignId;
    byId("revoke-campaign-title-text").textContent = campaign.title || "—";
    byId("revoke-campaign-delivered-text").textContent = `${formatNumber(campaign.deliveredCount)} 人`;
    const input = byId("revoke-campaign-reason-input");
    input.value = "";
    setFeedback("revoke-campaign-feedback", "");
    const dlg = byId("revoke-campaign-dialog");
    if (dlg && !dlg.open) {
      dlg.showModal();
    }
    window.setTimeout(() => input.focus(), 0);
  }

  async function submitRevokeCampaign() {
    const target = state.revokeTarget;
    if (!target || !target.campaignId) {
      return;
    }
    const reason = byId("revoke-campaign-reason-input").value.trim();
    if (!reason) {
      setFeedback("revoke-campaign-feedback", "请填写撤回原因。", "error");
      byId("revoke-campaign-reason-input").focus();
      return;
    }
    const confirmBtn = byId("revoke-campaign-confirm-btn");
    setButtonBusy(confirmBtn, true, "提交中…");
    try {
      await requestJSON("/api/mail/campaigns/revoke", {
        method: "POST",
        body: {
          campaignId: target.campaignId,
          reason
        }
      });
      const dlg = byId("revoke-campaign-dialog");
      if (dlg && dlg.open) {
        dlg.close("confirmed");
      }
      showToast(`群发活动 ${target.campaignId} 已停止新玩家补发。`, "success");
      await loadMailCampaigns({ quiet: true });
    } catch (error) {
      setFeedback("revoke-campaign-feedback", apiErrorMessage(error), "error");
    } finally {
      setButtonBusy(confirmBtn, false);
    }
  }

  /* ==========================================================================
     Categorized Log Center & Persisted GM Audit History
     ========================================================================== */

  function setLogsTab(tab, options = {}) {
    const allowed = ["categories", "users", "audit", "stream"];
    const next = allowed.includes(tab) ? tab : "categories";
    state.logsTab = next;
    const mapping = [
      { key: "categories", btn: "logs-tab-categories", view: "logs-categories-view" },
      { key: "users", btn: "logs-tab-users", view: "logs-users-view" },
      { key: "audit", btn: "logs-tab-audit", view: "logs-audit-view" },
      { key: "stream", btn: "logs-tab-stream", view: "logs-stream-view" }
    ];
    mapping.forEach((entry) => {
      const active = entry.key === next;
      const btn = byId(entry.btn);
      const view = byId(entry.view);
      if (btn) {
        btn.classList.toggle("is-active", active);
        btn.setAttribute("aria-selected", String(active));
      }
      if (view) {
        view.hidden = !active;
      }
    });

    if (next !== "stream") {
      disconnectEventStream();
    }
    if (next !== "categories") {
      stopLogTailPolling();
    }
    if (next !== "users") {
      stopUserLogTailPolling();
    }
    if (options.load === false || !state.authenticated || state.currentPage !== "events") {
      return;
    }
    if (next === "categories") {
      void loadLogCategories({ autoLoadTail: true });
      startLogTailPolling();
    } else if (next === "users") {
      void loadUserLogs({ autoLoadTail: true });
      startUserLogTailPolling();
    } else if (next === "audit") {
      void loadAuditHistory();
    } else {
      syncEventLevelPills();
      connectEventStream();
    }
  }

  function openUserLogViewer(uid) {
    const parsed = Number(uid);
    if (!Number.isInteger(parsed) || parsed <= 0) {
      return;
    }
    state.userLogTail.uid = parsed;
    const uidInput = byId("user-log-tail-uid");
    if (uidInput) {
      uidInput.value = String(parsed);
    }
    setLogsTab("users", { load: false });
    if (state.currentPage === "events") {
      void loadUserLogs({ autoLoadTail: true });
      startUserLogTailPolling();
    } else {
      navigateTo("events");
    }
    showToast(`已切换至玩家 UID ${parsed} 专属日志`, "info");
  }

  function startUserLogTailPolling() {
    stopUserLogTailPolling();
    if (document.hidden || !state.userLogTail.autoRefreshMs || state.userLogTail.autoRefreshMs <= 0) {
      return;
    }
    state.userLogTail.timer = window.setInterval(() => {
      if (
        state.authenticated &&
        state.currentPage === "events" &&
        state.logsTab === "users" &&
        state.userLogTail.uid > 0 &&
        !document.hidden
      ) {
        void loadUserLogTail({ quiet: true });
      }
    }, state.userLogTail.autoRefreshMs);
  }

  function stopUserLogTailPolling() {
    if (state.userLogTail.timer !== null) {
      window.clearInterval(state.userLogTail.timer);
      state.userLogTail.timer = null;
    }
  }

  function startLogTailPolling() {
    stopLogTailPolling();
    if (document.hidden || !state.logTail.autoRefreshMs || state.logTail.autoRefreshMs <= 0) {
      return;
    }
    state.logTail.timer = window.setInterval(() => {
      if (
        state.authenticated &&
        state.currentPage === "events" &&
        state.logsTab === "categories" &&
        state.logTail.category &&
        !document.hidden
      ) {
        void loadLogTail({ quiet: true });
      }
    }, state.logTail.autoRefreshMs);
  }

  function stopLogTailPolling() {
    if (state.logTail.timer !== null) {
      window.clearInterval(state.logTail.timer);
      state.logTail.timer = null;
    }
  }

  function bindLogsCenterEvents() {
    const catTab = byId("logs-tab-categories");
    if (catTab) catTab.addEventListener("click", () => setLogsTab("categories"));
    const usersTab = byId("logs-tab-users");
    if (usersTab) usersTab.addEventListener("click", () => setLogsTab("users"));
    const auditTab = byId("logs-tab-audit");
    if (auditTab) auditTab.addEventListener("click", () => setLogsTab("audit"));
    const streamTab = byId("logs-tab-stream");
    if (streamTab) streamTab.addEventListener("click", () => setLogsTab("stream"));

    const userLogsRefreshBtn = byId("user-logs-refresh-btn");
    if (userLogsRefreshBtn) {
      userLogsRefreshBtn.addEventListener("click", () => {
        void loadUserLogs({ autoLoadTail: true });
      });
    }
    const userLogsFilterForm = byId("user-logs-filter-form");
    if (userLogsFilterForm) {
      userLogsFilterForm.addEventListener("submit", (event) => {
        event.preventDefault();
        state.userLogTail.query = byId("user-logs-search").value.trim();
        state.userLogTail.onlineOnly = Boolean(byId("user-logs-online-only").checked);
        void loadUserLogs({ autoLoadTail: false });
      });
    }
    const userLogsOnlineOnly = byId("user-logs-online-only");
    if (userLogsOnlineOnly) {
      userLogsOnlineOnly.addEventListener("change", () => {
        state.userLogTail.onlineOnly = Boolean(userLogsOnlineOnly.checked);
        void loadUserLogs({ autoLoadTail: false });
      });
    }
    const userTailForm = byId("user-log-tail-form");
    if (userTailForm) {
      userTailForm.addEventListener("submit", (event) => {
        event.preventDefault();
        const uidVal = Number(byId("user-log-tail-uid").value);
        if (!Number.isInteger(uidVal) || uidVal <= 0) {
          setFeedback("user-log-tail-feedback", "请输入有效的正整数玩家 UID", "error");
          return;
        }
        state.userLogTail.uid = uidVal;
        state.userLogTail.lines = Number(byId("user-log-tail-lines").value) || 200;
        state.userLogTail.keyword = byId("user-log-tail-keyword").value.trim();
        renderUserLogCards();
        void loadUserLogTail();
      });
    }
    const userLinesSelect = byId("user-log-tail-lines");
    if (userLinesSelect) {
      userLinesSelect.addEventListener("change", () => {
        state.userLogTail.lines = Number(userLinesSelect.value) || 200;
        if (state.userLogTail.uid > 0) {
          void loadUserLogTail();
        }
      });
    }
    const userAutoSelect = byId("user-log-tail-autorefresh");
    if (userAutoSelect) {
      userAutoSelect.addEventListener("change", () => {
        state.userLogTail.autoRefreshMs = Number(userAutoSelect.value) || 0;
        startUserLogTailPolling();
      });
    }
    const userTailRefreshBtn = byId("user-log-tail-refresh-btn");
    if (userTailRefreshBtn) {
      userTailRefreshBtn.addEventListener("click", () => {
        const uidVal = Number(byId("user-log-tail-uid").value);
        if (Number.isInteger(uidVal) && uidVal > 0) {
          state.userLogTail.uid = uidVal;
        }
        state.userLogTail.keyword = byId("user-log-tail-keyword").value.trim();
        void loadUserLogTail();
      });
    }
    const userCopyBtn = byId("user-log-tail-copy-btn");
    if (userCopyBtn) {
      userCopyBtn.addEventListener("click", () => {
        void copyUserLogTail();
      });
    }
    const userDownloadBtn = byId("user-log-tail-download-btn");
    if (userDownloadBtn) {
      userDownloadBtn.addEventListener("click", downloadUserLogTail);
    }

    const refreshCatsBtn = byId("log-categories-refresh-btn");
    if (refreshCatsBtn) {
      refreshCatsBtn.addEventListener("click", () => {
        void loadLogCategories({ autoLoadTail: true });
      });
    }
    const tailForm = byId("log-tail-form");
    if (tailForm) {
      tailForm.addEventListener("submit", (event) => {
        event.preventDefault();
        state.logTail.category = byId("log-tail-category").value;
        state.logTail.lines = Number(byId("log-tail-lines").value) || 200;
        state.logTail.keyword = byId("log-tail-keyword").value.trim();
        void loadLogTail();
      });
    }
    const catSelect = byId("log-tail-category");
    if (catSelect) {
      catSelect.addEventListener("change", () => {
        state.logTail.category = catSelect.value;
        renderLogCategoryCards();
        void loadLogTail();
      });
    }
    const linesSelect = byId("log-tail-lines");
    if (linesSelect) {
      linesSelect.addEventListener("change", () => {
        state.logTail.lines = Number(linesSelect.value) || 200;
        if (state.logTail.category) {
          void loadLogTail();
        }
      });
    }
    const autoSelect = byId("log-tail-autorefresh");
    if (autoSelect) {
      autoSelect.addEventListener("change", () => {
        state.logTail.autoRefreshMs = Number(autoSelect.value) || 0;
        startLogTailPolling();
      });
    }
    const tailRefreshBtn = byId("log-tail-refresh-btn");
    if (tailRefreshBtn) {
      tailRefreshBtn.addEventListener("click", () => {
        state.logTail.keyword = byId("log-tail-keyword").value.trim();
        void loadLogTail();
      });
    }
    const copyBtn = byId("log-tail-copy-btn");
    if (copyBtn) {
      copyBtn.addEventListener("click", () => {
        void copyLogTail();
      });
    }
    const downloadBtn = byId("log-tail-download-btn");
    if (downloadBtn) {
      downloadBtn.addEventListener("click", downloadLogTail);
    }

    const auditForm = byId("audit-filter-form");
    if (auditForm) {
      auditForm.addEventListener("submit", (event) => {
        event.preventDefault();
        void loadAuditHistory();
      });
    }
    const auditClearBtn = byId("audit-clear-btn");
    if (auditClearBtn) {
      auditClearBtn.addEventListener("click", () => {
        byId("audit-action-filter").value = "";
        byId("audit-uid-filter").value = "";
        byId("audit-outcome-filter").value = "";
        byId("audit-keyword-filter").value = "";
        byId("audit-limit-select").value = "100";
        void loadAuditHistory();
      });
    }
    const auditExportBtn = byId("audit-export-btn");
    if (auditExportBtn) {
      auditExportBtn.addEventListener("click", exportAuditHistory);
    }
  }

  async function loadLogCategories(options = {}) {
    if (!state.authenticated) {
      return;
    }
    const refreshBtn = byId("log-categories-refresh-btn");
    if (refreshBtn && !options.quiet) {
      setButtonBusy(refreshBtn, true, "读取中…");
    }
    try {
      const resp = await requestJSON("/api/logs/categories");
      const list = resp && Array.isArray(resp.categories) ? resp.categories : [];
      state.logCategories = list;

      const select = byId("log-tail-category");
      if (select) {
        clearNode(select);
        list.forEach((cat) => {
          const opt = document.createElement("option");
          opt.value = cat.name;
          opt.textContent = `${cat.name} (${cat.filename || `${cat.name}.log`})`;
          select.appendChild(opt);
        });
        if (!state.logTail.category || !list.some((c) => c.name === state.logTail.category)) {
          state.logTail.category = list.length > 0 ? list[0].name : "";
        }
        if (state.logTail.category) {
          select.value = state.logTail.category;
        }
      }
      renderLogCategoryCards();
      if (options.autoLoadTail && state.logTail.category) {
        await loadLogTail({ quiet: true });
      }
    } catch (error) {
      setFeedback("log-tail-feedback", apiErrorMessage(error), "error");
    } finally {
      if (refreshBtn && !options.quiet) {
        setButtonBusy(refreshBtn, false);
      }
    }
  }

  function renderLogCategoryCards() {
    const grid = byId("log-category-cards");
    const empty = byId("log-category-empty");
    if (!grid || !empty) {
      return;
    }
    clearNode(grid);
    if (state.logCategories.length === 0) {
      empty.hidden = false;
      empty.textContent = "未发现可用分类日志。";
      return;
    }
    empty.hidden = true;
    state.logCategories.forEach((cat) => {
      const card = createNode(
        "button",
        `log-category-card${state.logTail.category === cat.name ? " is-selected" : ""}`
      );
      card.type = "button";
      card.setAttribute("role", "listitem");

      const head = createNode("div", "log-category-card-head");
      head.appendChild(createNode("span", "log-category-name mono", cat.name));
      head.appendChild(
        createNode(
          "span",
          `status-pill ${cat.active ? "status-positive" : "status-neutral"}`,
          cat.active ? "运行中" : "空闲"
        )
      );

      const desc = createNode("span", "log-category-desc", cat.description || cat.filename || "—");
      const meta = createNode("div", "log-category-meta mono");
      meta.appendChild(createNode("span", "", formatBytes(cat.sizeBytes || 0)));
      const modText = cat.modTime ? formatEventTime(cat.modTime) : "—";
      const bakPart = Number(cat.backupCount) > 0 ? ` · ${cat.backupCount} 份归档` : "";
      meta.appendChild(createNode("span", "", `${modText}${bakPart}`));

      card.append(head, desc, meta);
      card.addEventListener("click", () => {
        state.logTail.category = cat.name;
        const sel = byId("log-tail-category");
        if (sel) {
          sel.value = cat.name;
        }
        renderLogCategoryCards();
        void loadLogTail();
      });
      grid.appendChild(card);
    });
  }

  function classifyLogLineTone(line) {
    const upper = String(line || "").toUpperCase();
    if (upper.includes("[ERROR]") || upper.includes("[FATAL]") || upper.includes("[PANIC]") || upper.includes("LEVEL=ERROR")) {
      return "is-error";
    }
    if (upper.includes("[WARN]") || upper.includes("[SLOW]") || upper.includes("LEVEL=WARN")) {
      return "is-warn";
    }
    if (upper.includes("[GM") || upper.includes("[MAIL]") || upper.includes("[ECONOMY]")) {
      return "is-audit";
    }
    if (upper.includes("[BATTLE") || upper.includes("[DMG]") || upper.includes("[COMBAT]") || upper.includes("[RTA")) {
      return "is-combat";
    }
    return "";
  }

  async function loadLogTail(options = {}) {
    if (state.logTail.loading || !state.authenticated) {
      return;
    }
    const category = state.logTail.category || (byId("log-tail-category") ? byId("log-tail-category").value : "");
    if (!category) {
      return;
    }
    state.logTail.loading = true;
    const refreshBtn = byId("log-tail-refresh-btn");
    if (refreshBtn && !options.quiet) {
      setButtonBusy(refreshBtn, true, "读取中…");
    }
    try {
      const params = new URLSearchParams({
        category,
        lines: String(state.logTail.lines || 200)
      });
      if (state.logTail.keyword) {
        params.set("keyword", state.logTail.keyword);
      }
      const resp = await requestJSON(`/api/logs/tail?${params.toString()}`);
      const lines = resp && Array.isArray(resp.lines) ? resp.lines : [];
      state.logTail.data = lines;
      renderLogTail(category, lines);
      setFeedback("log-tail-feedback", "");
    } catch (error) {
      setFeedback("log-tail-feedback", apiErrorMessage(error), "error");
      if (!options.quiet) {
        showToast(apiErrorMessage(error), "error");
      }
    } finally {
      state.logTail.loading = false;
      if (refreshBtn && !options.quiet) {
        setButtonBusy(refreshBtn, false);
      }
    }
  }

  function renderLogTail(category, lines) {
    const viewer = byId("log-tail-viewer");
    const empty = byId("log-tail-empty");
    const meta = byId("log-tail-meta");
    if (!viewer || !empty) {
      return;
    }
    const kwNote = state.logTail.keyword ? ` · 关键词 "${state.logTail.keyword}"` : "";
    if (meta) {
      meta.textContent = `${category}.log · 返回 ${formatNumber(lines.length)} 行${kwNote} · 更新于 ${shortClock()}`;
    }
    clearNode(viewer);
    if (lines.length === 0) {
      viewer.hidden = true;
      empty.hidden = false;
      empty.textContent = state.logTail.keyword
        ? `在 ${category}.log 中未匹配到包含 “${state.logTail.keyword}” 的记录。`
        : `${category}.log 当前为空。`;
      return;
    }
    viewer.hidden = false;
    empty.hidden = true;
    const frag = document.createDocumentFragment();
    lines.forEach((line, idx) => {
      const tone = classifyLogLineTone(line);
      const row = createNode("div", tone ? `log-tail-line ${tone}` : "log-tail-line");
      row.appendChild(createNode("span", "log-line-num", String(idx + 1)));
      row.appendChild(createNode("span", "log-line-text", String(line)));
      frag.appendChild(row);
    });
    viewer.appendChild(frag);
    viewer.scrollTop = viewer.scrollHeight;
  }

  async function copyLogTail() {
    const lines = state.logTail.data || [];
    if (lines.length === 0) {
      showToast("当前没有可复制的日志行", "info");
      return;
    }
    const ok = await copyTextWithFallback(lines.join("\n"));
    showToast(ok ? `已复制 ${lines.length} 行日志` : "自动复制受限，请手动选择复制", ok ? "success" : "info");
  }

  function downloadLogTail() {
    const lines = state.logTail.data || [];
    if (lines.length === 0) {
      showToast("当前没有可下载的日志内容", "info");
      return;
    }
    const cat = state.logTail.category || "server";
    const stamp = new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19);
    const blob = new Blob(["\uFEFF" + lines.join("\n") + "\n"], { type: "text/plain;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = `${cat}_tail_${stamp}.log`;
    document.body.appendChild(link);
    link.click();
    link.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    showToast(`已下载 ${cat} 日志（${lines.length} 行）`, "success");
  }

  async function loadUserLogs(options = {}) {
    if (!state.authenticated) {
      return;
    }
    const refreshBtn = byId("user-logs-refresh-btn");
    if (refreshBtn && !options.quiet) {
      setButtonBusy(refreshBtn, true, "读取中…");
    }
    try {
      const params = new URLSearchParams({ limit: "200" });
      if (state.userLogTail.query) {
        params.set("q", state.userLogTail.query);
      }
      if (state.userLogTail.onlineOnly) {
        params.set("onlineOnly", "1");
      }
      const resp = await requestJSON(`/api/logs/users?${params.toString()}`);
      const list = resp && Array.isArray(resp.users) ? resp.users : [];
      state.userLogs = list;
      state.userLogsEnabled = resp ? resp.enabled !== false : true;
      state.userLogsTotalAll = resp && Number.isFinite(Number(resp.totalAll)) ? Number(resp.totalAll) : list.length;

      const countNode = byId("user-logs-count");
      if (countNode) {
        const totalMatched = resp && Number.isFinite(Number(resp.total)) ? Number(resp.total) : list.length;
        countNode.textContent =
          totalMatched === state.userLogsTotalAll
            ? `${formatNumber(totalMatched)} 位玩家`
            : `命中 ${formatNumber(totalMatched)} / 共 ${formatNumber(state.userLogsTotalAll)} 位`;
      }

      if (state.userLogTail.uid <= 0 && list.length > 0) {
        state.userLogTail.uid = Number(list[0].uid) || 0;
        const uidInput = byId("user-log-tail-uid");
        if (uidInput && state.userLogTail.uid > 0) {
          uidInput.value = String(state.userLogTail.uid);
        }
      }
      renderUserLogCards();
      if (options.autoLoadTail && state.userLogTail.uid > 0) {
        await loadUserLogTail({ quiet: true });
      }
    } catch (error) {
      setFeedback("user-log-tail-feedback", apiErrorMessage(error), "error");
    } finally {
      if (refreshBtn && !options.quiet) {
        setButtonBusy(refreshBtn, false);
      }
    }
  }

  function renderUserLogCards() {
    const grid = byId("user-log-cards");
    const empty = byId("user-log-empty");
    if (!grid || !empty) {
      return;
    }
    clearNode(grid);
    if (state.userLogs.length === 0) {
      empty.hidden = false;
      if (!state.userLogsEnabled) {
        empty.textContent = "按玩家分流日志已被环境变量 AGF_USER_LOG_ENABLED 关闭。";
      } else if (state.userLogTail.query || state.userLogTail.onlineOnly) {
        empty.textContent = "当前筛选条件下没有匹配的玩家日志文件。";
      } else {
        empty.textContent = "暂未产生玩家日志文件（玩家登录或进行对局后将自动生成 logs/users/<uid>.log）。";
      }
      return;
    }
    empty.hidden = true;
    state.userLogs.forEach((entry) => {
      const uid = Number(entry.uid) || 0;
      const card = createNode(
        "button",
        `log-category-card${state.userLogTail.uid === uid ? " is-selected" : ""}`
      );
      card.type = "button";
      card.setAttribute("role", "listitem");

      const head = createNode("div", "log-category-card-head");
      head.appendChild(createNode("span", "log-category-name mono", `UID ${uid}`));
      const badges = createNode("span", "user-log-card-badges");
      if (entry.online) {
        badges.appendChild(createNode("span", "status-pill status-positive", "在线"));
      } else if (entry.active) {
        badges.appendChild(createNode("span", "status-pill status-info", "活跃句柄"));
      } else {
        badges.appendChild(createNode("span", "status-pill status-neutral", "离线"));
      }
      head.appendChild(badges);

      const labelText = entry.playerName
        ? `${entry.playerName}${entry.account ? ` · ${entry.account}` : ""}`
        : entry.account || entry.filename || `${uid}.log`;
      const desc = createNode("span", "log-category-desc", labelText);
      const meta = createNode("div", "log-category-meta mono");
      meta.appendChild(createNode("span", "", formatBytes(entry.sizeBytes || 0)));
      const modText = entry.modTime ? formatEventTime(entry.modTime) : "—";
      const bakPart = Number(entry.backupCount) > 0 ? ` · ${entry.backupCount} 份归档` : "";
      meta.appendChild(createNode("span", "", `${modText}${bakPart}`));

      card.append(head, desc, meta);
      card.addEventListener("click", () => {
        state.userLogTail.uid = uid;
        state.userLogTail.playerName = entry.playerName || "";
        const uidInput = byId("user-log-tail-uid");
        if (uidInput) {
          uidInput.value = String(uid);
        }
        renderUserLogCards();
        void loadUserLogTail();
      });
      grid.appendChild(card);
    });
  }

  async function loadUserLogTail(options = {}) {
    if (state.userLogTail.loading || !state.authenticated) {
      return;
    }
    const uid = state.userLogTail.uid || Number(byId("user-log-tail-uid") ? byId("user-log-tail-uid").value : 0);
    if (!Number.isInteger(uid) || uid <= 0) {
      return;
    }
    state.userLogTail.uid = uid;
    state.userLogTail.loading = true;
    const refreshBtn = byId("user-log-tail-refresh-btn");
    if (refreshBtn && !options.quiet) {
      setButtonBusy(refreshBtn, true, "读取中…");
    }
    try {
      const params = new URLSearchParams({
        uid: String(uid),
        lines: String(state.userLogTail.lines || 200)
      });
      if (state.userLogTail.keyword) {
        params.set("keyword", state.userLogTail.keyword);
      }
      const resp = await requestJSON(`/api/logs/users/tail?${params.toString()}`);
      const lines = resp && Array.isArray(resp.lines) ? resp.lines : [];
      state.userLogTail.data = lines;
      state.userLogTail.playerName = (resp && resp.playerName) || "";
      renderUserLogTail(uid, state.userLogTail.playerName, lines);
      setFeedback("user-log-tail-feedback", "");
    } catch (error) {
      setFeedback("user-log-tail-feedback", apiErrorMessage(error), "error");
      if (!options.quiet) {
        showToast(apiErrorMessage(error), "error");
      }
    } finally {
      state.userLogTail.loading = false;
      if (refreshBtn && !options.quiet) {
        setButtonBusy(refreshBtn, false);
      }
    }
  }

  function renderUserLogTail(uid, playerName, lines) {
    const viewer = byId("user-log-tail-viewer");
    const empty = byId("user-log-tail-empty");
    const meta = byId("user-log-tail-meta");
    if (!viewer || !empty) {
      return;
    }
    const nameNote = playerName ? ` (${playerName})` : "";
    const kwNote = state.userLogTail.keyword ? ` · 关键词 "${state.userLogTail.keyword}"` : "";
    if (meta) {
      meta.textContent = `users/${uid}.log${nameNote} · 返回 ${formatNumber(lines.length)} 行${kwNote} · 更新于 ${shortClock()}`;
    }
    clearNode(viewer);
    if (lines.length === 0) {
      viewer.hidden = true;
      empty.hidden = false;
      empty.textContent = state.userLogTail.keyword
        ? `在 users/${uid}.log 中未匹配到包含 “${state.userLogTail.keyword}” 的记录。`
        : `users/${uid}.log 当前为空或尚未生成。`;
      return;
    }
    viewer.hidden = false;
    empty.hidden = true;
    const frag = document.createDocumentFragment();
    lines.forEach((line, idx) => {
      const tone = classifyLogLineTone(line);
      const row = createNode("div", tone ? `log-tail-line ${tone}` : "log-tail-line");
      row.appendChild(createNode("span", "log-line-num", String(idx + 1)));
      row.appendChild(createNode("span", "log-line-text", String(line)));
      frag.appendChild(row);
    });
    viewer.appendChild(frag);
    viewer.scrollTop = viewer.scrollHeight;
  }

  async function copyUserLogTail() {
    const lines = state.userLogTail.data || [];
    if (lines.length === 0) {
      showToast("当前没有可复制的玩家日志行", "info");
      return;
    }
    const ok = await copyTextWithFallback(lines.join("\n"));
    showToast(ok ? `已复制 ${lines.length} 行玩家日志` : "自动复制受限，请手动选择复制", ok ? "success" : "info");
  }

  function downloadUserLogTail() {
    const lines = state.userLogTail.data || [];
    if (lines.length === 0) {
      showToast("当前没有可下载的玩家日志内容", "info");
      return;
    }
    const uid = state.userLogTail.uid || "unknown";
    const stamp = new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19);
    const blob = new Blob(["\uFEFF" + lines.join("\n") + "\n"], { type: "text/plain;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = `user_${uid}_tail_${stamp}.log`;
    document.body.appendChild(link);
    link.click();
    link.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    showToast(`已下载 UID ${uid} 日志（${lines.length} 行）`, "success");
  }

  async function loadAuditHistory(options = {}) {
    if (state.auditHistory.loading || !state.authenticated) {
      return;
    }
    state.auditHistory.loading = true;
    const searchBtn = byId("audit-search-btn");
    if (searchBtn && !options.quiet) {
      setButtonBusy(searchBtn, true, "查询中…");
    }
    try {
      const params = new URLSearchParams();
      const action = byId("audit-action-filter").value.trim();
      const uid = byId("audit-uid-filter").value.trim();
      const outcome = byId("audit-outcome-filter").value.trim();
      const keyword = byId("audit-keyword-filter").value.trim();
      const limit = byId("audit-limit-select").value || "100";
      if (action) params.set("action", action);
      if (uid) params.set("uid", uid);
      if (outcome) params.set("outcome", outcome);
      if (keyword) params.set("q", keyword);
      params.set("limit", limit);

      const resp = await requestJSON(`/api/audit?${params.toString()}`);
      const entries = resp && Array.isArray(resp.entries) ? resp.entries : [];
      const actions = resp && Array.isArray(resp.actions) ? resp.actions : [];
      state.auditHistory.entries = entries;
      state.auditHistory.actions = actions;

      const datalist = byId("audit-action-options");
      if (datalist) {
        clearNode(datalist);
        actions.forEach((a) => {
          const opt = document.createElement("option");
          opt.value = a;
          datalist.appendChild(opt);
        });
      }
      const countNode = byId("audit-count");
      if (countNode) {
        countNode.textContent = `显示 ${formatNumber(entries.length)} / 匹配 ${formatNumber(resp && resp.totalMatched)} 条`;
      }
      setFeedback("audit-feedback", "");
      renderAuditHistory(entries);
    } catch (error) {
      setFeedback("audit-feedback", apiErrorMessage(error), "error");
      if (!options.quiet) {
        showToast(apiErrorMessage(error), "error");
      }
    } finally {
      state.auditHistory.loading = false;
      if (searchBtn && !options.quiet) {
        setButtonBusy(searchBtn, false);
      }
    }
  }

  function renderAuditHistory(entries) {
    const tbody = byId("audit-body");
    const empty = byId("audit-empty");
    if (!tbody || !empty) {
      return;
    }
    clearNode(tbody);
    if (!entries.length) {
      empty.hidden = false;
      return;
    }
    empty.hidden = true;
    entries.forEach((entry) => {
      const tr = document.createElement("tr");

      const uidCell = document.createElement("td");
      if (Number(entry.uid) > 0) {
        const uidBtn = createNode("button", "audit-uid-link", String(entry.uid));
        uidBtn.type = "button";
        uidBtn.title = `跳转到 UID ${entry.uid} 玩家详情`;
        uidBtn.addEventListener("click", () => jumpToInspectPlayer(entry.uid));
        uidCell.appendChild(uidBtn);
      } else {
        uidCell.textContent = "—";
      }

      const outcome = String(entry.outcome || "—");
      const outcomeTone =
        outcome === "success" ? "positive" : outcome === "failure" ? "danger" : outcome === "attempt" ? "info" : "neutral";
      const outcomeCell = document.createElement("td");
      outcomeCell.appendChild(createNode("span", `status-pill status-${outcomeTone}`, outcome));

      const detailsCell = document.createElement("td");
      if (entry.details && typeof entry.details === "object" && Object.keys(entry.details).length > 0) {
        const detailsBox = createNode("details", "audit-details-box");
        const summaryText = Object.entries(entry.details)
          .slice(0, 3)
          .map(([k, v]) => `${k}=${typeof v === "object" ? JSON.stringify(v) : String(v)}`)
          .join(" · ");
        detailsBox.appendChild(createNode("summary", "mono", summaryText || "查看详情"));
        detailsBox.appendChild(createNode("pre", "audit-details-pre", JSON.stringify(entry.details, null, 2)));
        detailsCell.appendChild(detailsBox);
      } else {
        detailsCell.textContent = "—";
      }

      tr.append(
        createNode("td", "mono", formatDateTime(entry.time)),
        createNode("td", "mono", entry.action || "—"),
        uidCell,
        outcomeCell,
        detailsCell
      );
      tbody.appendChild(tr);
    });
  }

  function exportAuditHistory() {
    const entries = state.auditHistory.entries || [];
    if (entries.length === 0) {
      showToast("当前没有可导出的审计记录", "info");
      return;
    }
    const stamp = new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19);
    const blob = new Blob(["\uFEFF" + JSON.stringify(entries, null, 2) + "\n"], {
      type: "application/json;charset=utf-8"
    });
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = `gm_audit_${stamp}.json`;
    document.body.appendChild(link);
    link.click();
    link.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    showToast(`已导出 ${entries.length} 条审计记录`, "success");
  }

  function bindAllowlistEvents() {
    const refreshBtn = byId("allowlist-refresh-btn");
    if (refreshBtn) {
      refreshBtn.addEventListener("click", () => {
        void loadAllowlist();
      });
    }
    const settingsForm = byId("allowlist-settings-form");
    if (settingsForm) {
      settingsForm.addEventListener("submit", (event) => {
        event.preventDefault();
        void saveAllowlistSettings();
      });
    }
    const accountForm = byId("allowlist-account-form");
    if (accountForm) {
      accountForm.addEventListener("submit", (event) => {
        event.preventDefault();
        void saveAllowlistAccount();
      });
    }
    const resetBtn = byId("allowlist-account-reset-btn");
    if (resetBtn) {
      resetBtn.addEventListener("click", () => resetAllowlistAccountForm());
    }
    const searchInput = byId("allowlist-search");
    if (searchInput) {
      searchInput.addEventListener("input", () => {
        state.allowlist.query = searchInput.value.trim();
        renderAllowlistAccountsTable();
      });
    }
    const clearBtn = byId("allowlist-search-clear");
    if (clearBtn) {
      clearBtn.addEventListener("click", () => {
        state.allowlist.query = "";
        const input = byId("allowlist-search");
        if (input) input.value = "";
        renderAllowlistAccountsTable();
      });
    }
  }

  function resetAllowlistAccountForm() {
    const title = byId("allowlist-account-form-title");
    if (title) title.textContent = "添加 / 编辑白名单账号";
    const acct = byId("allowlist-acct-input");
    const note = byId("allowlist-note-input");
    const maxDev = byId("allowlist-acct-maxdev-input");
    const dis = byId("allowlist-acct-disabled");
    const pinned = byId("allowlist-acct-pinned-input");
    if (acct) acct.value = "";
    if (note) note.value = "";
    if (maxDev) maxDev.value = "";
    if (dis) dis.checked = false;
    if (pinned) pinned.value = "";
  }

  function fillAllowlistAccountForm(entry) {
    if (!entry) return;
    const title = byId("allowlist-account-form-title");
    if (title) title.textContent = `编辑白名单账号：${entry.account}`;
    const acct = byId("allowlist-acct-input");
    const note = byId("allowlist-note-input");
    const maxDev = byId("allowlist-acct-maxdev-input");
    const dis = byId("allowlist-acct-disabled");
    const pinned = byId("allowlist-acct-pinned-input");
    if (acct) {
      acct.value = entry.account || "";
      acct.focus();
    }
    if (note) note.value = entry.note || "";
    if (maxDev) maxDev.value = entry.maxDevices !== undefined && entry.maxDevices !== null ? String(entry.maxDevices) : "";
    if (dis) dis.checked = !!entry.disabled;
    if (pinned) pinned.value = Array.isArray(entry.allowedDevices) ? entry.allowedDevices.join(", ") : "";
  }

  async function loadAllowlist(options = {}) {
    if (state.allowlist.loading) {
      return;
    }
    state.allowlist.loading = true;
    const refreshBtn = byId("allowlist-refresh-btn");
    if (refreshBtn && !options.quiet) {
      setButtonBusy(refreshBtn, true);
    }
    try {
      const data = await requestJSON("/api/allowlist");
      state.allowlist.data = data;
      renderAllowlist(data);
      if (data && data.error) {
        setFeedback("allowlist-feedback", data.error, "error");
      } else {
        setFeedback("allowlist-feedback", "");
      }
    } catch (error) {
      setFeedback("allowlist-feedback", apiErrorMessage(error), "error");
      if (!options.quiet) {
        showToast(apiErrorMessage(error), "error");
      }
    } finally {
      state.allowlist.loading = false;
      if (refreshBtn && !options.quiet) {
        setButtonBusy(refreshBtn, false);
      }
    }
  }

  function renderAllowlist(data) {
    const snap = data || { configured: false, posture: "disabled", accounts: [] };
    const accounts = Array.isArray(snap.accounts) ? snap.accounts : [];
    const tabCount = byId("players-allowlist-tab-count");
    if (tabCount) {
      tabCount.textContent = String(accounts.length);
    }

    const postureMap = {
      strict: ["严苛白名单", "positive"],
      open_register: ["开放自动注册", "info"],
      disabled: ["未启用", "neutral"],
      config_error: ["配置异常", "danger"]
    };
    const [postureText, postureTone] = postureMap[snap.posture] || ["未知", "neutral"];
    const postureBadge = byId("allowlist-posture-badge");
    if (postureBadge) {
      postureBadge.className = `status-pill status-${postureTone}`;
      postureBadge.textContent = postureText;
    }

    const strictBadge = byId("allowlist-strict-badge");
    if (strictBadge) {
      strictBadge.hidden = !snap.onlineStrict;
    }

    const pathSummary = byId("allowlist-path-summary");
    if (pathSummary) {
      if (snap.configured && snap.filePath) {
        pathSummary.textContent = `${snap.filePath} · 实时生效`;
      } else {
        pathSummary.textContent = "未配置 AGF_LOGIN_ALLOWLIST_FILE（单机模式）";
      }
    }

    const unconfigured = byId("allowlist-unconfigured");
    const bodyWrap = byId("allowlist-body-wrap");
    if (unconfigured) unconfigured.hidden = !!snap.configured;
    if (bodyWrap) bodyWrap.hidden = !snap.configured;
    if (!snap.configured) {
      return;
    }

    const enabledEl = byId("allowlist-opt-enabled");
    const openRegEl = byId("allowlist-opt-open-reg");
    const reqDevEl = byId("allowlist-opt-require-dev");
    const maxDevEl = byId("allowlist-opt-max-devices");
    if (enabledEl) {
      enabledEl.checked = !!snap.enabled;
      enabledEl.disabled = !!snap.onlineStrict;
    }
    if (openRegEl) {
      openRegEl.checked = !!snap.allowOpenRegister;
      openRegEl.disabled = !!snap.onlineStrict;
    }
    if (reqDevEl) {
      reqDevEl.checked = !!snap.requireDeviceId;
    }
    if (maxDevEl) {
      maxDevEl.value = String(Number.isFinite(Number(snap.defaultMaxDevices)) ? Number(snap.defaultMaxDevices) : 2);
    }

    renderAllowlistAccountsTable();
  }

  function renderAllowlistAccountsTable() {
    const tbody = byId("allowlist-accounts-body");
    const empty = byId("allowlist-accounts-empty");
    if (!tbody || !empty) {
      return;
    }
    clearNode(tbody);
    const snap = state.allowlist.data;
    const all = snap && Array.isArray(snap.accounts) ? snap.accounts : [];
    const q = (state.allowlist.query || "").trim().toLowerCase();
    const filtered = all.filter((item) => {
      if (!q) return true;
      if (String(item.account || "").toLowerCase().includes(q)) return true;
      if (String(item.note || "").toLowerCase().includes(q)) return true;
      const devs = Array.isArray(item.boundDevices) ? item.boundDevices : [];
      return devs.some(
        (d) =>
          String(d.deviceId || "").toLowerCase().includes(q) ||
          String(d.deviceModel || "").toLowerCase().includes(q) ||
          String(d.lastIp || "").toLowerCase().includes(q)
      );
    });

    if (!filtered.length) {
      empty.hidden = false;
      empty.textContent = q ? `未找到匹配「${state.allowlist.query}」的白名单账号。` : "暂无白名单账号。可在上方表单直接添加。";
      return;
    }
    empty.hidden = true;

    filtered.forEach((item) => {
      const tr = document.createElement("tr");

      const acctTd = createNode("td", "mono", item.account || "—");
      const noteTd = createNode("td", "", item.note || "—");

      const statusTd = document.createElement("td");
      statusTd.appendChild(
        createNode(
          "span",
          `status-pill status-${item.disabled ? "danger" : "positive"}`,
          item.disabled ? "已禁用" : "允许登录"
        )
      );

      const boundList = Array.isArray(item.boundDevices) ? item.boundDevices : [];
      const effMax = Number(item.effectiveMaxDevices || 0);
      const quotaText = effMax <= 0 ? `${boundList.length} / 不限` : `${boundList.length} / ${effMax}`;
      const quotaTd = createNode("td", "mono", item.maxDevices !== undefined && item.maxDevices !== null ? `${quotaText} (定制)` : quotaText);

      const devTd = document.createElement("td");
      if (!boundList.length) {
        devTd.appendChild(createNode("span", "muted-text", "尚未绑定设备"));
      } else {
        const listEl = createNode("div", "allowlist-device-list");
        boundList.forEach((dev) => {
          const chip = createNode("div", "allowlist-device-chip");
          const meta = createNode("div", "allowlist-device-meta");
          const headText = [dev.deviceModel || "未知机型", dev.lastIp || ""].filter(Boolean).join(" · ");
          meta.appendChild(createNode("strong", "", headText));
          meta.appendChild(
            createNode(
              "span",
              "allowlist-device-id mono",
              `${dev.deviceId || ""}${dev.lastSeenAt ? ` · 最近 ${formatDateTime(dev.lastSeenAt)}` : ""}`
            )
          );
          const unbindBtn = createNode("button", "button button-quiet button-xs", "解绑");
          unbindBtn.type = "button";
          unbindBtn.addEventListener("click", () => {
            void clearAllowlistDevices(item.account, dev.deviceId || "");
          });
          chip.append(meta, unbindBtn);
          listEl.appendChild(chip);
        });
        devTd.appendChild(listEl);
      }

      const actionsTd = document.createElement("td");
      const actWrap = createNode("div", "allowlist-row-actions");

      const editBtn = createNode("button", "button button-quiet button-xs", "编辑");
      editBtn.type = "button";
      editBtn.addEventListener("click", () => fillAllowlistAccountForm(item));

      const toggleBtn = createNode(
        "button",
        `button ${item.disabled ? "button-primary" : "button-quiet"} button-xs`,
        item.disabled ? "解禁" : "禁用"
      );
      toggleBtn.type = "button";
      toggleBtn.addEventListener("click", () => {
        void toggleAllowlistAccountDisabled(item);
      });

      actWrap.append(editBtn, toggleBtn);

      if (boundList.length > 0) {
        const clearDevBtn = createNode("button", "button button-quiet button-xs", "清空设备");
        clearDevBtn.type = "button";
        clearDevBtn.addEventListener("click", () => {
          void clearAllowlistDevices(item.account, "");
        });
        actWrap.appendChild(clearDevBtn);
      }

      const delBtn = createNode("button", "button button-danger button-xs", "移除");
      delBtn.type = "button";
      delBtn.addEventListener("click", () => {
        void deleteAllowlistAccount(item.account);
      });
      actWrap.appendChild(delBtn);

      actionsTd.appendChild(actWrap);
      tr.append(acctTd, noteTd, statusTd, quotaTd, devTd, actionsTd);
      tbody.appendChild(tr);
    });
  }

  async function saveAllowlistSettings() {
    if (state.allowlist.saving) return;
    const btn = byId("allowlist-save-settings-btn");
    const enabledEl = byId("allowlist-opt-enabled");
    const openRegEl = byId("allowlist-opt-open-reg");
    const reqDevEl = byId("allowlist-opt-require-dev");
    const maxDevEl = byId("allowlist-opt-max-devices");

    const maxDev = Number.parseInt(maxDevEl ? maxDevEl.value : "1", 10);
    if (!Number.isFinite(maxDev) || maxDev < 0 || maxDev > 100) {
      setFeedback("allowlist-feedback", "默认最大设备数必须在 0~100 之间。", "error");
      return;
    }

    state.allowlist.saving = true;
    if (btn) setButtonBusy(btn, true);
    try {
      const data = await requestJSON("/api/allowlist/settings", {
        method: "POST",
        body: {
          enabled: enabledEl ? enabledEl.checked : true,
          allowOpenRegister: openRegEl ? openRegEl.checked : false,
          requireDeviceId: reqDevEl ? reqDevEl.checked : true,
          defaultMaxDevices: maxDev
        }
      });
      state.allowlist.data = data;
      renderAllowlist(data);
      setFeedback("allowlist-feedback", "白名单全局策略已保存并即时生效。", "success");
      showToast("白名单全局策略已保存", "success");
    } catch (error) {
      setFeedback("allowlist-feedback", apiErrorMessage(error), "error");
      showToast(apiErrorMessage(error), "error");
    } finally {
      state.allowlist.saving = false;
      if (btn) setButtonBusy(btn, false);
    }
  }

  async function saveAllowlistAccount() {
    if (state.allowlist.saving) return;
    const acctInput = byId("allowlist-acct-input");
    const noteInput = byId("allowlist-note-input");
    const maxDevInput = byId("allowlist-acct-maxdev-input");
    const disInput = byId("allowlist-acct-disabled");
    const pinnedInput = byId("allowlist-acct-pinned-input");
    const btn = byId("allowlist-account-save-btn");

    const account = acctInput ? acctInput.value.trim() : "";
    if (!account) {
      setFeedback("allowlist-feedback", "请输入要添加或编辑的登录账号。", "error");
      if (acctInput) acctInput.focus();
      return;
    }

    let maxDevices = null;
    const rawMax = maxDevInput ? maxDevInput.value.trim() : "";
    if (rawMax !== "") {
      const parsed = Number.parseInt(rawMax, 10);
      if (!Number.isFinite(parsed) || parsed < 0 || parsed > 100) {
        setFeedback("allowlist-feedback", "单账号最大设备数必须在 0~100 之间，或留空跟随默认。", "error");
        return;
      }
      maxDevices = parsed;
    }

    const allowedDevices = pinnedInput && pinnedInput.value.trim()
      ? pinnedInput.value.split(/[\n,;]+/).map((s) => s.trim()).filter(Boolean)
      : [];

    state.allowlist.saving = true;
    if (btn) setButtonBusy(btn, true);
    try {
      const data = await requestJSON("/api/allowlist/account", {
        method: "POST",
        body: {
          account,
          note: noteInput ? noteInput.value.trim() : "",
          disabled: disInput ? disInput.checked : false,
          maxDevices,
          allowedDevices
        }
      });
      state.allowlist.data = data;
      renderAllowlist(data);
      resetAllowlistAccountForm();
      setFeedback("allowlist-feedback", `白名单账号 ${account} 已保存并实时生效。`, "success");
      showToast(`已保存白名单账号 ${account}`, "success");
    } catch (error) {
      setFeedback("allowlist-feedback", apiErrorMessage(error), "error");
      showToast(apiErrorMessage(error), "error");
    } finally {
      state.allowlist.saving = false;
      if (btn) setButtonBusy(btn, false);
    }
  }

  async function toggleAllowlistAccountDisabled(item) {
    if (!item || !item.account || state.allowlist.saving) return;
    const nextDisabled = !item.disabled;
    state.allowlist.saving = true;
    try {
      const data = await requestJSON("/api/allowlist/account", {
        method: "POST",
        body: {
          account: item.account,
          note: item.note || "",
          disabled: nextDisabled,
          maxDevices: item.maxDevices !== undefined ? item.maxDevices : null,
          allowedDevices: Array.isArray(item.allowedDevices) ? item.allowedDevices : []
        }
      });
      state.allowlist.data = data;
      renderAllowlist(data);
      showToast(`账号 ${item.account} 已${nextDisabled ? "禁用" : "解禁"}`, "success");
    } catch (error) {
      setFeedback("allowlist-feedback", apiErrorMessage(error), "error");
      showToast(apiErrorMessage(error), "error");
    } finally {
      state.allowlist.saving = false;
    }
  }

  async function deleteAllowlistAccount(account) {
    if (!account || state.allowlist.saving) return;
    if (!window.confirm(`确定从白名单移除账号「${account}」？移除后同时清空其已绑定设备记录。`)) {
      return;
    }
    state.allowlist.saving = true;
    try {
      const data = await requestJSON("/api/allowlist/account/delete", {
        method: "POST",
        body: { account, clearBindings: true }
      });
      state.allowlist.data = data;
      renderAllowlist(data);
      showToast(`已从白名单移除 ${account}`, "success");
    } catch (error) {
      setFeedback("allowlist-feedback", apiErrorMessage(error), "error");
      showToast(apiErrorMessage(error), "error");
    } finally {
      state.allowlist.saving = false;
    }
  }

  async function clearAllowlistDevices(account, deviceId) {
    if (!account || state.allowlist.saving) return;
    const tip = deviceId
      ? `确定解绑账号「${account}」的设备 ${deviceId}？`
      : `确定清空账号「${account}」的全部已绑定设备？`;
    if (!window.confirm(tip)) {
      return;
    }
    state.allowlist.saving = true;
    try {
      const data = await requestJSON("/api/allowlist/devices/clear", {
        method: "POST",
        body: { account, deviceId }
      });
      state.allowlist.data = data;
      renderAllowlist(data);
      showToast(deviceId ? `已解绑设备 ${deviceId}` : `已清空 ${account} 的绑定设备`, "success");
    } catch (error) {
      setFeedback("allowlist-feedback", apiErrorMessage(error), "error");
      showToast(apiErrorMessage(error), "error");
    } finally {
      state.allowlist.saving = false;
    }
  }

  document.addEventListener("DOMContentLoaded", init, { once: true });
})();
