# AGFNEW Server

> **免责声明 / Disclaimer**
>
> 本仓库仅包含个人学习与研究用途的 Go 服务端源代码及自备数据提取 / 客户端修补脚本。**本仓库不包含任何原版游戏客户端、APK、美术/音频资源、热更资源（CDN）、游戏数值配表（JSON/Lua）或玩家存档数据**。运行完整私人服务器请使用您合法自备的原版游戏安装包（BYOD）。

基于 Go 编写的《机动战姬：聚变》（Artery Gear: Fusion）私人服务端重实现源码，采用 **GNU General Public License v3.0 (GPL-3.0)** 开源协议。

只要你手里有一份**原版游戏安装包（APK）**，就可以按本文步骤在 Windows / Linux / macOS 上零依赖商业分发包，独立搭建一套可玩的私人服务器（支持本机模拟器、局域网 Wi-Fi 真机、公网/内网穿透联机及本地 Web GM 后台）。

---

## 快速部署总览（只需原版 APK）

完整部署分为 **3 步**：

1. **提取服务端配表**：运行 `tools/extract_apk_data.py`，直接从你的原版 APK 解密提取全部服务端配表与外置衍生表。
2. **编译并启动服务端**：使用 Go 编译 `agf-server`（或 Windows 一体化桌面控制台 `cmd/desktop`）并启动。
3. **修补原版 APK 生成私服客户端**：运行 `tools/patch_client_apk.py`，直接将原版 APK 修补并重签名为支持自定义服务器地址的私服客户端，安装到模拟器或手机即可登录游玩。

---

## 0. 环境准备

| 步骤 | 所需环境 | 说明 |
|---|---|---|
| 提取服务端配表 | **Python 3.10+** | 仅使用 Python 标准库即可完成全部配表提取；如需同时提取 GM 网页图标包（可选），额外 `pip install UnityPy Pillow` |
| 编译运行服务端 | **Go**（版本见 [go.mod](go.mod)） | 纯 Go 依赖（`modernc.org/sqlite` 无需 CGO），Windows / Linux / macOS 均可直接编译 |
| 修补原版客户端 APK | **JDK 11+** + **Android SDK Build-Tools**（`d8` / `zipalign` / `apksigner`）+ 任意版本 `android.jar` + **[apktool](https://apktool.org/)** | 只需在生成私服 APK 时使用一次；支持自动生成本地自签名 keystore |

---

## 第一步：从原版安装包提取服务端数据（BYOD）

把你自备的原版安装包（例如官服/B服 `jdzjjb.apk`）放到任意路径，在仓库根目录执行：

```bash
# 模式 A：仅有原版安装包（基础 APK 模式，约 10~15 秒完成）
python tools/extract_apk_data.py --apk /path/to/jdzjjb.apk --out .
```

如果你**同时保留了已更新客户端的热更数据目录**（例如设备备份中的 `files/ag_game/`，包含后期热更新增的肉鸽、猫球难题、誓约、新通行证、专武与后期角色配表），可以叠加提取完整全版本数据：

```bash
# 模式 B：原版安装包 + 完整热更数据包（解锁全后期玩法与全量角色）
python tools/extract_apk_data.py \
  --apk /path/to/jdzjjb.apk \
  --hotfix-dir /path/to/files/ag_game \
  --out .
```

> 如需顺便提取 GM 网页控制台的角色/道具/装备图标包（`data/gm/icons.zip`，完全可选），在命令末尾加上 `--extract-icons`（需先 `pip install UnityPy Pillow`）。

脚本会自动生成以下目录结构：

```text
<服务端根目录>/
├── data/
│   ├── config/
│   │   ├── *_Xls.json                    # 由原版 Lua 配表无损转换的 JSON 配表
│   │   ├── *_Xls.lua                     # 服务端直读的运行时 Lua 配表
│   │   ├── ChapterData_chapterChest.json # 派生索引
│   │   ├── HandbookUnlockGroup_Xls.json  # 派生索引
│   │   ├── SupportHandbookGroup_Xls.json # 派生索引
│   │   └── generated/                    # 10 份外置衍生表（.json.gz）
│   │       ├── activity_full_tables.json.gz
│   │       ├── handbook_favor_voice.json.gz
│   │       ├── mothership_support_tables.json.gz
│   │       ├── shop_fashion_tables.json.gz
│   │       ├── story_drop_tables.json.gz
│   │       ├── systems_full_tables.json.gz
│   │       ├── item_domain_tables.json.gz
│   │       ├── profile_tables.json.gz
│   │       ├── currency_catalog.json.gz
│   │       └── gm_catalog_translations.json.gz
│   └── gm/
│       └── icons.zip                     # 可选：GM 控制台图标包
└── cdn/
    └── go.OtakuGames.ArteryGear.bilibili/
        └── files/ag_game/
            ├── version                   # 基础 APK 模式自动写入 "0"（免热更直进登录）
            └── files
```

### 关于「仅原版 APK 模式」与「完整热更模式」的区别

- **仅原版 APK 模式**：原版安装包自带游戏基础版本的 300+ 张配表，服务端已内置自动降级逻辑——缺失的后期热更专属表（如肉鸽、猫球难题、誓约、新通行证、专武、后期扩展角色等）会自动以空表跳过而不阻止启动，主线、抽卡、养成、装备、竞技场、家园、日常副本等核心玩法均可正常启动运行。
- **完整热更模式**：叠加 `--hotfix-dir` 后，服务端自动识别并全量加载全部后期玩法配表；若同时将你的 `files/ag_game/` 放入 `cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game/`（或通过 `AGF_CDN_DIR` 指定），客户端连接私服时也会自动拉取对应的热更资源。

---

## 第二步：编译并启动服务端

### 方式 1：命令行服务端（Windows / Linux / macOS 通用）

```bash
# 1. 编译检查全部包
CGO_ENABLED=0 go build ./...

# 2. 编译独立可执行文件
CGO_ENABLED=0 go build -o agf-server .
# Windows:
# CGO_ENABLED=0 go build -o agf-server.exe .

# 3. 启动服务端
./agf-server
```

默认监听端口：
- **HTTP 业务 & 热更网关**：`:40080`
- **TCP 战斗 / 聊天 / RTA 网关**：`:40007`
- **GM Web 管理控制台**：`http://127.0.0.1:40090`（首次访问需设置管理员密码）

常用环境变量（可参考 [server.env.example](server.env.example)）：

| 变量名 | 默认值 | 说明 |
|---|---|---|
| `AGF_HTTP_ADDR` | `:40080` | HTTP 业务与热更网关监听地址 |
| `AGF_TCP_ADDR` | `:40007` | TCP 战斗 / 聊天 / RTA 监听地址 |
| `AGF_PUBLIC_HOST` | `10.0.2.2:40080` | 对外通告的 HTTP 主机与端口（局域网/公网部署请改为实际 IP:端口） |
| `AGF_TCP_HOST` | 跟随 HTTP 请求或 `10.0.2.2` | 对外通告的 TCP 主机 |
| `AGF_TCP_PORT` | 跟随 `AGF_TCP_ADDR` | 对外通告的 TCP 端口 |
| `AGF_DATA_DIR` | `./data` | 运行时存档与数据根目录 |
| `AGF_CONFIG_DIR` | `<AGF_DATA_DIR>/config` | 配表目录（覆盖默认探测路径） |
| `AGF_CDN_DIR` | `./cdn` | 客户端热更静态资源目录 |
| `AGF_GM_ADDR` | `127.0.0.1:40090` | GM Web 控制台监听地址 |
| `AGF_ENABLE_ADB_BRIDGE` | `0` | 是否启用 ADB logcat 桥接（`1` 开启） |

> **安全提示**：GM 控制台默认仅绑定本机回环地址 `127.0.0.1:40090`。请勿在未配置反向代理鉴权的情况下将 GM 端口直接暴露到公网（`AGF_GM_ALLOW_LAN=1`）。

### 方式 2：Windows 一体化桌面控制台（可选）

仓库内包含基于 `mygo` 的 Windows 图形化桌面控制台（内嵌服务端启停、单机 / 局域网 / 内网穿透模式切换与内置 GM 面板）：

```bash
cd cmd/desktop
go build -o ../../agf-desktop.exe .
```

将生成的 `agf-desktop.exe` 放在已提取好 `data/` 的服务端根目录双击运行即可。

### 方式 3：运行内置零数据单元测试

```bash
CGO_ENABLED=0 go test ./config ./storage ./gm ./pb
```

---

## 第三步：一键修补原版 APK 生成私服客户端

将 [apktool](https://apktool.org/) JAR 放到 `tools/apktool.jar`（或通过 `--apktool` 指定），确保已配置 `JAVA_HOME` 与 `ANDROID_HOME`（含 `build-tools` 与任意平台的 `android.jar`），然后执行：

```bash
python tools/patch_client_apk.py \
  --apk /path/to/jdzjjb.apk \
  --out ./agf_private_client.apk
```

常用可选参数：
- `--apktool /path/to/apktool.jar`：手动指定 apktool 路径
- `--android-sdk /path/to/Android/Sdk`：手动指定 Android SDK 根目录
- `--android-jar /path/to/android.jar`：手动指定 `android.jar`
- `--keystore /path/to/my.keystore --ks-alias myalias --ks-pass mypass`：使用自定义签名证书（不传时会自动在输出目录生成本地自签名证书 `agf_local_signing.keystore`）

脚本会自动完成：
1. 仅反编译 `classes.dex` / `classes2.dex`（完整保留原版 `AndroidManifest.xml`、`resources.arsc`、`res/`、`lib/` 与原始对齐方式）；
2. 将原版 APK 中的官服/B站 SDK 接口域名重写为本地回环代理 `http://127.0.0.1:40080`；
3. 编译并注入开源的 `LanBridge` + `LocalHttpProxy`（源码位于 `tools/wireless_apk_src/`）；
4. 等长替换 `global-metadata.dat` 中的网关初始化地址，更新 `LuaServerConfig`、`assets/files` 校验清单与 `JigsawData.json`；
5. 自动执行 `zipalign -p -f 4`、`apksigner sign` 与签名校验。

### 安装与连接

将生成的 `agf_private_client.apk` 安装到 Android 模拟器或真机后打开：
- 首次启动会弹出 **LanBridge 服务器选择框**：
  - **本机电脑 Android 模拟器**：自动探测 `10.0.2.2:40080`
  - **局域网 Wi-Fi 手机**：填入运行服务端电脑的局域网 IP（如 `192.168.1.100:40080`），并确保电脑防火墙放行 `40080`（HTTP）与 `40007`（TCP）
  - **公网 VPS / 内网穿透**：填入公网 IP/域名与端口（服务端同步设置 `AGF_PUBLIC_HOST` / `AGF_TCP_HOST` / `AGF_TCP_PORT`）
- 登录界面任意输入账号密码即可自动注册并进入游戏（本地开发/私服模式下由服务端内置的登录网关直接签发会话）。

---

## 目录结构

- `main.go` / `server_runner.go` / `apprun/`：服务端主入口与可复用生命周期管理（TCP / HTTP / GM 启停与优雅保存）
- `cmd/desktop/`：Windows 一体化图形桌面控制台（内嵌服务端控制与 GM 运维界面）
- `cmd/dbmaintain/`：存档数据库维护命令行工具
- `network/`：TCP 长连接战斗/聊天/RTA 网关、HTTP `/AppInterface`、热更静态路由与登录限流门禁
- `handler/`：各业务协议处理器
- `combat/`：回合制战斗引擎与技能执行逻辑（内嵌纯自研规则 DSL）
- `storage/`：SQLite 全局库与分片玩家存档持久化
- `config/`：游戏配表结构、校验、基础 APK 兼容降级与外置衍生表加载器
- `game/`：PVE / PVP / RTA 等核心玩法规则与 AI 逻辑
- `gm/`：本地 Web GM 管理控制台（内嵌纯前端静态页面、在线玩家、邮件群发、资源回收与分用户日志查看）
- `pb/` & `proto/`：Protobuf 协议定义与编解码实现
- `skilltext/`：技能文本与 I18n 解析辅助
- `logging/`：按用户分片轮转日志与内存回收调度
- `updatepkg/`：可选的 Ed25519 签名增量更新客户端
- `android_jni.go` / `android_jni.c`：可选的 Android 进程内 JNI 封装
- `tools/extract_apk_data.py`：从原版 APK 提取全部服务端配表与 10 份衍生表的 BYOD 工具
- `tools/patch_client_apk.py` & `tools/wireless_apk_src/`：原版 APK 私服修补工具与 Android 本地桥接代理源码

---

## 开源协议

本项目依据 [GNU General Public License v3.0 (GPL-3.0)](LICENSE) 发布。若您分发基于本项目的修改版源代码或编译产物，必须同样在 GPL-3.0 协议下公开对应的完整源代码。
