# 安全策略 / Security Policy

## 支持的版本 / Supported Versions

目前仅维护 `main` 分支的最新代码，安全修复会直接合入 `main`。

Only the latest state of the `main` branch is actively maintained for security fixes.

---

## 漏洞上报 / Reporting a Vulnerability

如果您发现了安全漏洞（例如远程代码执行、未授权访问 GM 控制台、认证绕过、DoS 或存档破坏等）：

- **请勿在公开 Issue 或 Discussions 中直接披露可利用细节。**
- 请优先使用 GitHub 仓库的 **Security → Report a vulnerability**（Private Vulnerability Reporting）提交私密报告；如该入口不可用，请先开一个不含利用细节的简要联系说明。
- 报告中请尽量包含：受影响的模块/接口、复现步骤、影响范围以及（如有）修复建议。

If you discover a security vulnerability, please **do not disclose exploit details in public Issues or Discussions**. Use GitHub Private Vulnerability Reporting (if enabled) or contact the maintainer privately with affected endpoints, reproduction steps, and impact details.

---

## 公网部署安全基线 / Public Hosting Security Baseline

本服务端默认面向本机/局域网开箱即用；若用于**公网联机**，请务必对照 [server.env.example](server.env.example) 落实以下配置：

1. **开启严苛模式**：设置 `AGF_ONLINE_STRICT=1`，启用启动期 fail-closed 安全自检。
2. **启用白名单**：配置 `AGF_LOGIN_ALLOWLIST_FILE=data/login_allowlist.json` 并关闭开放注册（`allow_open_register=false`）。
3. **关闭开发/模拟开关**：确保 `AGF_ALLOW_MOCK_RECHARGE=0`、`AGF_ALLOW_MOCK_SDK=0`、`AGF_SEED_TEST_PLAYER=0`、`AGF_ALLOW_ACCOUNT_FALLBACK=0`。
4. **隔离 GM 控制台**：保持 `AGF_GM_ADDR=127.0.0.1:40090` 仅监听本机回环；切勿在未配置反向代理强鉴权或 SSH 隧道的情况下开启 `AGF_GM_ALLOW_LAN=1` 暴露公网。
5. **保护私钥**：若自建 Ed25519 更新源，请离线妥善保存签名私钥，切勿上传至公开仓库或 Web 目录。
