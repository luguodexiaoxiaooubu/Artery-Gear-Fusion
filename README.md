# Artery Gear: Fusion

<p align="left">
  <strong>简体中文</strong> | <a href="README_EN.md">English</a>
</p>

<p align="left">
  <a href="https://github.com/luguodexiaoxiaooubu/Artery-Gear-Fusion/actions/workflows/ci.yml"><img src="https://github.com/luguodexiaoxiaooubu/Artery-Gear-Fusion/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/luguodexiaoxiaooubu/Artery-Gear-Fusion/releases/latest"><img src="https://img.shields.io/github/v/release/luguodexiaoxiaooubu/Artery-Gear-Fusion?label=Release" alt="Latest Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-GPL--3.0-blue.svg" alt="License: GPL-3.0"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27+-00ADD8.svg?logo=go&logoColor=white" alt="Go 1.27+"></a>
  <img src="https://img.shields.io/badge/Source-Pure--Source%20%2F%20BYOD-2ea44f.svg" alt="Pure-Source BYOD">
</p>

> **免责声明 / Disclaimer**
>
> 本项目为**非官方开源社区服务端重实现**（Unofficial Open-Source Community Server），与《机动战姬：聚变》（Artery Gear: Fusion）原版开发商及发行商无任何关联。
>
> 本仓库仅包含个人学习与研究用途的 Go 服务端源代码及开发/部署工具链。**本仓库不包含任何原版游戏客户端、APK、美术/音频资源、热更数据包（CDN）、游戏数值配表（JSON/Lua）或玩家存档数据**。运行与维护完整社区服务器请使用您合法自备的游戏数据包（BYOD）。

基于 Go 编写的《机动战姬：聚变》（Artery Gear: Fusion）社区服务端重实现源码，采用 **GNU General Public License v3.0 (GPL-3.0)** 开源协议。

只要你拥有配套的游戏数据包（**客户端 APK + 完整热更数据包 `files/ag_game/`**），即可通过本仓库完全独立地**部署社区服务器、二次开发服务端/客户端功能、制作热更补丁并长期维护**。

---

## 目录与工具一览

- **服务端核心**：`main.go` / `apprun/` / `network/` / `handler/` / `combat/` / `game/` / `storage/` / `config/` / `pb/` / `proto/` / `gm/` / `logging/`
- **桌面控制台与运维**：`cmd/desktop/`（Windows 图形化控制台）、`cmd/dbmaintain/`（存档维护工具）、`updatepkg/`（可选 Ed25519 签名更新客户端）
- **自备数据与开发工具链**：
  - `tools/extract_apk_data.py`：从数据包（APK + `files/ag_game/`）一键提取全部服务端 JSON/Lua 配表并生成 10 份外置衍生表（`data/config/generated/*.json.gz`）
  - `tools/patch_client_apk.py` & `tools/wireless_apk_src/`：将原版 APK 修补重签名为支持自定义服务器地址（模拟器 / 局域网 / 公网）的社区客户端
  - `tools/android_server_src/`：Android 独立运行服务端的控制面板 APP 外壳源码（配合 `android_jni.go` / `libagfserver.so`）
  - `tools/lua_crypt.py`：客户端热更 Lua 脚本 XOR 加解密、全量批量解包索引（`dump-all`）与 `files`/`version` 清单同步工具
  - `tools/generate_proto.ps1` / `tools/generate_proto.sh`：从 `proto/*.proto` 重新生成 `pb/*.pb.go`
  - `tools/update_signer/`：自建 Ed25519 增量更新签名的密钥生成与签名工具
- **完整二次开发与维护手册**：见 [docs/DEV_GUIDE.md](docs/DEV_GUIDE.md)

---

## 快速上手：基于已有数据包部署与接手开发

### 0. 环境准备

- **Go**（版本见 [go.mod](go.mod)，纯 Go 依赖，`modernc.org/sqlite` 无需 CGO，Windows / Linux / macOS 均可直接编译）
- **Python 3.10+**（提取配表仅需标准库；如需额外提取 GM 网页图标包，可选 `pip install UnityPy Pillow`）
- **修补/定制客户端 APK 时（可选）**：JDK 11+、Android SDK Build-Tools（`d8` / `zipalign` / `apksigner`）、任意版本 `android.jar` 及 [apktool](https://apktool.org/)

### 1. 准备数据包目录并生成服务端配表

将你的完整数据包放到服务端根目录（或任意目录），保持以下目录结构：

```text
<服务端根目录>/
├── cdn/
│   └── go.OtakuGames.ArteryGear.bilibili/
│       └── files/
│           └── ag_game/           # 完整客户端热更数据包（含 Data/、Resources/、files、version）
└── data/                          # 下一步由脚本自动生成 config/ 与 config/generated/
```

运行提取脚本，从数据包中的客户端 APK 与热更目录提取/生成服务端所需的全部配表与 **10 份外置衍生表**：

```bash
# 完整提取（推荐：从 APK + 热更数据包生成完整 data/config/ 与 data/config/generated/）
python tools/extract_apk_data.py \
  --apk /path/to/client.apk \
  --hotfix-dir ./cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game \
  --out .
```

> **兼容已有服务端数据包**：如果你的数据包里**已经包含** `data/config/*.json` 和 `data/gm/icons.zip`，只需补齐本开源版外置的 10 份 `data/config/generated/*.json.gz`（不覆盖你现有的 JSON），可追加 `--generated-only` 参数。
>
> **仅基础 APK 模式（实验性）**：若手里暂时只有原版基础 APK 而无后期热更数据包，可省略 `--hotfix-dir`；服务端对后期热更表做了缺失降级，但后期新增角色、剧情与玩法（肉鸽/猫球难题/RTA/誓约/新通行证/专武等）仍依赖完整热更数据包。

### 2. 编译并启动服务端

> 如果不想手动配置 Go 编译环境，也可以直接前往 [Releases](https://github.com/luguodexiaoxiaooubu/Artery-Gear-Fusion/releases/latest) 下载多平台预编译的纯源码程序（含 Windows 桌面控制台与 SHA256SUMS.txt）。

```bash
# 1. 编译检查全部包
CGO_ENABLED=0 go build ./...

# 2. 编译独立可执行文件
CGO_ENABLED=0 go build -o agf-server .
# Windows: CGO_ENABLED=0 go build -o agf-server.exe .

# 3. 启动服务端
./agf-server
```

**Windows 图形化桌面控制台（可选）**：

```bash
cd cmd/desktop
go build -o ../../agf-desktop.exe .
```

**运行内置零数据单元测试**：

```bash
CGO_ENABLED=0 go test -count=1 ./config ./storage ./gm ./pb
```

### 3. 连接客户端（或从原版 APK 重新生成社区客户端）

- 如果你的数据包里已经带有配套的通用客户端 APK，直接安装并在启动弹窗中填入社区服务器地址即可连接。
- 如果你需要从**原版未修改 APK** 生成社区客户端，或修改了 `tools/wireless_apk_src/` 中的代理/界面代码：

```bash
python tools/patch_client_apk.py \
  --apk /path/to/original_jdzjjb.apk \
  --apktool /path/to/apktool.jar \
  --out ./agf_community_client.apk
```

---

## 常用环境变量配置

可参考 [server.env.example](server.env.example) 在环境变量或启动脚本中配置：

| 变量名 | 默认值 | 说明 |
|---|---|---|
| `AGF_HTTP_ADDR` | `:40080` | HTTP 业务与热更网关监听地址 |
| `AGF_TCP_ADDR` | `:40007` | TCP 战斗 / 聊天 / RTA 监听地址 |
| `AGF_PUBLIC_HOST` | `10.0.2.2:40080` | 对外通告的 HTTP 主机与端口（局域网/公网请改为实际地址） |
| `AGF_TCP_HOST` | 跟随 HTTP 请求或 `10.0.2.2` | 对外通告的 TCP 主机 |
| `AGF_TCP_PORT` | 跟随 `AGF_TCP_ADDR` | 对外通告的 TCP 端口 |
| `AGF_DATA_DIR` | `./data` | 运行时存档与数据根目录 |
| `AGF_CONFIG_DIR` | `<AGF_DATA_DIR>/config` | 配表目录（覆盖默认探测路径） |
| `AGF_CDN_DIR` | `./cdn` | 客户端热更静态资源目录 |
| `AGF_GM_ADDR` | `127.0.0.1:40090` | GM Web 控制台监听地址 |
| `AGF_ONLINE_STRICT` | `0` | 公网联机严苛模式（`1` 启用白名单强校验与防滥用限制） |
| `AGF_ENABLE_ADB_BRIDGE` | `0` | 是否启用 ADB logcat 桥接（`1` 开启） |

> **安全提示**：GM 控制台默认仅绑定本机回环地址 `127.0.0.1:40090`，首次登录会要求设置管理密码。请勿在未配置反向代理鉴权的情况下将 GM 端口直接暴露到公网（`AGF_GM_ALLOW_LAN=1`）。

---

## 二次开发、社区与安全

- **完整二次开发与维护指南**（双通道架构、Protobuf、业务 Handler、客户端 Lua 热更、Android JNI `.so`、Ed25519 更新源、存档维护）：[docs/DEV_GUIDE.md](docs/DEV_GUIDE.md)
- **参与贡献**：提交 PR 或反馈前请先阅读 [CONTRIBUTING.md](CONTRIBUTING.md)（严禁上传游戏原版资源、配表、APK 或玩家存档）
- **问题交流**：部署互助与使用讨论请前往 [GitHub Discussions](https://github.com/luguodexiaoxiaooubu/Artery-Gear-Fusion/discussions)；明确的代码缺陷请提交 [Issues](https://github.com/luguodexiaoxiaooubu/Artery-Gear-Fusion/issues)
- **安全规范与漏洞反馈**：见 [SECURITY.md](SECURITY.md)

---

## 开源协议

本项目依据 [GNU General Public License v3.0 (GPL-3.0)](LICENSE) 发布。若您分发基于本项目的修改版源代码或编译产物，必须同样在 GPL-3.0 协议下公开对应的完整源代码。
