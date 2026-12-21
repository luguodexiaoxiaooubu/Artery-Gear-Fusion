# Artery Gear: Fusion 社区服务端二次开发与长期维护指南

本文面向**已持有游戏数据包（APK + `cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game/`）**、希望自主二次开发、修 Bug、加功能、发补丁并长期维护社区服务器的开发者。

---

## 1. 整体通信与模块架构

### 1.1 双通道网络模型

```text
+-------------------------------------------------------------------+
|                           Game Client                             |
+-------------------------------------------------------------------+
          |                                           |
          | HTTP POST /AppInterface?Z=1               | TCP Socket (:40007)
          | + HTTP GET /api/get, /path/get,           | 8-byte Big-Endian Header
          |   /hotfix/get, /files/ag_game/*           | [MsgID:4][BodyLen:4][PB]
          v                                           v
+---------------------------+               +---------------------------+
|   network/http_gateway    |               |    network/tcp_server     |
| - 业务 RPC (登录/养成/关卡) |               | - 聊天广播 / 在线状态      |
| - PushMsg2Client 聚合推送  |               | - 实时战斗 / RTA 匹配      |
| - CDN 热更静态资源服务     |               | - 心跳保活 (MsgID=9999)   |
+---------------------------+               +---------------------------+
          \                                           /
           \----------------> handler/ <-------------/
                             /   |    \
                            v    v     v
                     combat/  storage/  config/
```

### 1.2 核心目录职责

| 目录 / 文件 | 职责 |
|---|---|
| `main.go` / `server_runner.go` / `apprun/` | 启动入口与可复用生命周期管理（可被 CLI、桌面端 GUI、Android JNI 共同复用） |
| `network/` | HTTP 业务网关、`/files/` 静态 CDN 与热更版本通告、TCP 网关、登录限流与白名单门禁 |
| `handler/` | 按 CmdID 处理业务请求与响应组装 |
| `combat/` | 服务端权威回合制战斗引擎、Buff 内核、技能执行与内嵌纯自研规则 DSL |
| `game/` | PVE / PVP / RTA 玩法规则、AI 策略与匹配逻辑 |
| `storage/` | SQLite 全局库 (`data/agf_save.db`) + 玩家分片库 (`data/agf_save.shards/<uid>.db`) + 防抖快照落盘 |
| `config/` | 配表加载、跨表校验、外置衍生表加载器 (`embedded_gen_loader.go`)、运营活动时间覆写 |
| `pb/` & `proto/` | Protobuf 协议定义与 Go 编解码；手写补充逻辑放在非 `*.pb.go` 文件中 |
| `gm/` | 内嵌前端的本地 Web GM 控制台（玩家编辑、邮件群发、资源回收、活动排期、分用户日志查看） |
| `logging/` | 全局日志与按 UID 分片轮转日志（LRU 连接池）+ 空闲内存回收 |
| `cmd/desktop/` | Windows 图形化一体化控制台（`mygo` WebView + 托盘 + 内嵌服务端与 GM 面板） |
| `cmd/dbmaintain/` | 存档数据库清理与规范化维护工具 |
| `updatepkg/` | Ed25519 签名增量更新客户端（配合 `tools/update_signer` 自建更新源） |
| `tools/` | 数据提取、原版 APK 修补、客户端 Lua 加解密、Proto 生成、更新包签名等开发工具 |

---

## 2. 将开源代码接入已有数据包（必读）

> **重要区别**：本开源仓库遵循纯源码原则，已剥离全部静态游戏配表与衍生表数据。即使你的数据包里**已经自带** `data/config/*.json`，在用本仓库重新编译服务端之前，仍需生成 `data/config/generated/*.json.gz`（10 份外置衍生表），否则部分活动、图鉴、商店皮肤、家具、货币目录和 GM 翻译会按空表回退。

### 2.1 从完整数据包一键生成全部配置与衍生表

假设你的数据包放在服务端根目录（或任意目录 `/path/to/datapack`），包含：
- 客户端 APK（原版 `jdzjjb.apk` 或已修补的 `01_通用游戏客户端.apk` 均可）
- 热更数据包目录 `cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game/`

运行：

```bash
# 全量生成 data/config/*.json + *.lua + data/config/generated/*.json.gz
python tools/extract_apk_data.py \
  --apk /path/to/client.apk \
  --hotfix-dir /path/to/cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game \
  --out .
```

如果你的数据包里已经有现成的 `data/config/*.json` 且你只想补齐开源版必需的 10 份 `data/config/generated/*.json.gz`（不改动现有 JSON），可以加 `--generated-only`：

```bash
python tools/extract_apk_data.py \
  --apk /path/to/client.apk \
  --hotfix-dir /path/to/cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game \
  --out . \
  --generated-only
```

> **提示**：如果 `--out` 目录下已经存在 `cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game/Data`，脚本会自动探测并叠加它，无需手写 `--hotfix-dir`。

### 2.2 GM 图标包（可选）

若数据包里尚未包含 `data/gm/icons.zip`，可安装 `pip install UnityPy Pillow` 后追加 `--extract-icons` 直接从数据包 Unity 图集中提取。

---

## 3. 日常二次开发流程

### 3.1 修改服务端代码与编译验证

```bash
# 全包编译检查
CGO_ENABLED=0 go build ./...

# 编译命令行服务端（Windows / Linux / macOS 通用）
CGO_ENABLED=0 go build -o agf-server .

# 运行内置零数据单元测试
CGO_ENABLED=0 go test -count=1 ./config ./storage ./gm ./pb
```

### 3.2 修改 Protobuf 协议

1. 编辑 `proto/*.proto`；
2. 重新生成 `pb/*.pb.go`（需要 `protoc` 与 `protoc-gen-go`）：
   - Windows PowerShell：`./tools/generate_proto.ps1`（可用 `-Check` 校验是否同步）
   - Linux / macOS：`./tools/generate_proto.sh`
3. 注意不要手改 `*.pb.go`；辅助方法或扩展结构体请写在独立的 `pb/*.go` 文件中。

### 3.3 定位与新增协议处理器

- **HTTP 业务入口**：在 `network/http_gateway.go` 与 `network/http_cmd_*.go` 中按 `CmdID` 分发；同一请求中若有货币/道具/战姬变更，必须通过 `PushMsg2Client` 追加增量推送包（例如背包/货币/任务增量）。
- **TCP 入口**：在 `network/tcp_server.go` 中按 `MsgID` 分发（战斗、聊天、RTA）。
- **持久化**：玩家变更写入 `storage/` 对应的 `PlayerData` 结构并标记脏状态，由防抖快照器异步原子落盘至 `data/agf_save.shards/<uid>.db`；停服时会同步刷新全部未落盘分片。

### 3.4 修改客户端热更 Lua 脚本

客户端热更脚本位于 `cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game/Data/<md5_or_hash>`，采用 8 字节循环异或（key: `8967452301efcdab`）：

```bash
# 0. 批量解密全部 Lua 并自动生成 模块名 -> hash 索引（_index.json），方便检索定位
python tools/lua_crypt.py dump-all \
  cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game \
  ./work_lua_dump \
  --apk /path/to/client.apk

# 1. 解密单个目标 Lua 脚本
python tools/lua_crypt.py dec \
  cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game/Data/<hash> \
  ./tmp_script.lua

# 2. 编辑 ./tmp_script.lua ...

# 3. 重新加密写回，并自动更新 files 清单中的 MD5/字节数，同时将 version +1
python tools/lua_crypt.py enc \
  ./tmp_script.lua \
  cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game/Data/<hash> \
  --update-manifest cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game/files \
  --bump-version cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game/version
```

服务端 `/hotfix/get` 每次请求都会实时读取磁盘上的 `version` 文件，更新后**无需重启服务端**，客户端重启即可自动拉取新补丁。

### 3.5 定制或重打包 Android 客户端 APK

客户端的本地服务器选择器与代理源码位于 `tools/wireless_apk_src/`：
- `LanBridge.java`：启动弹窗、本机/模拟器/局域网自动探测与导入工具
- `LocalHttpProxy.java`：本地回环 HTTP Keep-Alive 转发代理

修改 Java 源码后，重新运行：

```bash
python tools/patch_client_apk.py \
  --apk /path/to/jdzjjb.apk \
  --apktool /path/to/apktool.jar \
  --out ./agf_community_client.apk
```

---

## 4. 多端构建与自建运维工具

### 4.1 Windows 桌面控制台 (`cmd/desktop`)

```bash
cd cmd/desktop
go build -o ../../agf-desktop.exe .
```

### 4.2 自建签名增量更新源（可选）

桌面端支持通过 `updatepkg/` 校验 Ed25519 签名后自动热更新。如需搭建自己的更新源：

```bash
# 1. 生成你自己的 Ed25519 密钥对（私钥务必离线保存，切勿提交到仓库）
go run ./tools/update_signer keygen -out ./my_update_key.json -key-id my-server-v1

# 2. 用公钥编译桌面端（或直接写入 cmd/desktop/updater_pubkey.go）
#    并在环境变量中配置 AGF_UPDATE_URL=https://your-host/__agf_update

# 3. 发布新版本时对 manifest.json 签名
go run ./tools/update_signer sign -key ./my_update_key.json -in ./manifest.json -out ./manifest.signed.json
```

### 4.3 Android 进程内共享库 (`libagfserver.so`) 与安卓服务端外壳

需配置 Android NDK（`CC` 指向 `aarch64-linux-android24-clang` 等）：

```bash
CGO_ENABLED=1 GOOS=android GOARCH=arm64 \
  CC=/path/to/aarch64-linux-android24-clang \
  go build -buildmode=c-shared -o libagfserver.so .
```

配套的 Android 独立服务端控制面板外壳源码（`MainActivity`、前台保活 `ServerService`、`NativeServer` JNI 绑定、内置 GM 悬浮窗与数据包解压器）位于 `tools/android_server_src/`，可与 `libagfserver.so` 及自备的 `server_bundle.zip` 一起用 Android SDK（`aapt2` / `javac` / `d8` / `zipalign` / `apksigner`）打包为手机端独立运行的社区服务端 APK。

### 4.4 存档数据库维护 (`cmd/dbmaintain`)

请在**停止服务端进程并先备份 `data/` 目录**后执行：

```bash
# 只读盘点（检查孤立账号与失效 token，不做任何写入）
go run ./cmd/dbmaintain

# 确认无误后执行清理并规范化重写分片库
go run ./cmd/dbmaintain -apply
```

---

## 5. 公网联机与安全配置建议

详细参数模板见仓库根目录 [server.env.example](../server.env.example)，公网部署强烈建议：
- 设置 `AGF_ONLINE_STRICT=1` 开启 fail-closed 严苛自检；
- 配置 `AGF_LOGIN_ALLOWLIST_FILE=data/login_allowlist.json` 白名单并关闭开放注册；
- 关闭模拟充值 `AGF_ALLOW_MOCK_RECHARGE=0` 与模拟 SDK `AGF_ALLOW_MOCK_SDK=0`；
- 保持 `AGF_GM_ADDR=127.0.0.1:40090` 仅限本机回环访问，或通过带鉴权的反向代理/SSH 隧道访问。
