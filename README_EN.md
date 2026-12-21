# Artery Gear: Fusion

<p align="left">
  <a href="README.md">简体中文</a> | <strong>English</strong>
</p>

<p align="left">
  <a href="https://github.com/luguodexiaoxiaooubu/Artery-Gear-Fusion/actions/workflows/ci.yml"><img src="https://github.com/luguodexiaoxiaooubu/Artery-Gear-Fusion/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/luguodexiaoxiaooubu/Artery-Gear-Fusion/releases/latest"><img src="https://img.shields.io/github/v/release/luguodexiaoxiaooubu/Artery-Gear-Fusion?label=Release" alt="Latest Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-GPL--3.0-blue.svg" alt="License: GPL-3.0"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27+-00ADD8.svg?logo=go&logoColor=white" alt="Go 1.27+"></a>
  <img src="https://img.shields.io/badge/Source-Pure--Source%20%2F%20BYOD-2ea44f.svg" alt="Pure-Source BYOD">
</p>

> **Disclaimer**
>
> This project is an **unofficial open-source community server reimplementation** for *Artery Gear: Fusion* (《机动战姬：聚变》) and is not affiliated with, endorsed by, or connected to the original developers or publishers.
>
> This repository contains only Go server source code and self-hosting/development tooling for personal learning and research. **It does NOT include any original game client, APK, art/audio assets, CDN hotfix data, game configuration tables (JSON/Lua), or player save databases.** You must supply your own legally obtained game data pack (BYOD — Bring Your Own Data) to run a complete community server.

An open-source Go server reimplementation for *Artery Gear: Fusion*, licensed under **GNU General Public License v3.0 (GPL-3.0)**.

With your own matching game data pack (**client APK + complete hotfix pack `files/ag_game/`**), you can independently **host a community server, develop server/client features, build hotfix patches, and maintain the project long-term**.

---

## Repository Layout & Tooling

- **Core Server**: `main.go` / `apprun/` / `network/` / `handler/` / `combat/` / `game/` / `storage/` / `config/` / `pb/` / `proto/` / `gm/` / `logging/`
- **Desktop Console & Maintenance**: `cmd/desktop/` (Windows GUI console), `cmd/dbmaintain/` (save DB maintenance tool), `updatepkg/` (optional Ed25519-signed incremental updater client)
- **BYOD & Development Toolchain**:
  - `tools/extract_apk_data.py`: Extracts server JSON/Lua configs from your APK + `files/ag_game/` hotfix pack and generates the 10 derived runtime tables (`data/config/generated/*.json.gz`)
  - `tools/patch_client_apk.py` & `tools/wireless_apk_src/`: Patches and re-signs an original APK to support custom server endpoints (emulator / LAN / public host)
  - `tools/android_server_src/`: Standalone Android server control panel app shell (pairs with `android_jni.go` / `libagfserver.so`)
  - `tools/lua_crypt.py`: Client hotfix Lua XOR encrypt/decrypt, batch dump & module index (`dump-all`), and `files`/`version` manifest sync
  - `tools/generate_proto.ps1` / `tools/generate_proto.sh`: Regenerates `pb/*.pb.go` from `proto/*.proto`
  - `tools/update_signer/`: Ed25519 keygen and manifest signing CLI for self-hosted update feeds
- **Developer & Maintenance Guide (Chinese)**: [docs/DEV_GUIDE.md](docs/DEV_GUIDE.md)

---

## Quick Start (BYOD Deployment)

### 0. Prerequisites

- **Go** (see [go.mod](go.mod); pure-Go dependencies via `modernc.org/sqlite`, no CGO required — builds cleanly on Windows / Linux / macOS)
- **Python 3.10+** (standard library only for config extraction; optional `pip install UnityPy Pillow` if you also want to extract GM web icons)
- **Optional (for APK patching/re-packaging)**: JDK 11+, Android SDK Build-Tools (`d8` / `zipalign` / `apksigner`), any `android.jar`, and [apktool](https://apktool.org/)

### 1. Prepare Your Data Pack & Extract Server Configs

Place your data pack in the server root directory (or any directory) using the following structure:

```text
<server-root>/
├── cdn/
│   └── go.OtakuGames.ArteryGear.bilibili/
│       └── files/
│           └── ag_game/           # Full client hotfix pack (Data/, Resources/, files, version)
└── data/                          # config/ and config/generated/ will be created below
```

Run the extraction script to generate all server config tables and the **10 derived runtime tables**:

```bash
python tools/extract_apk_data.py \
  --apk /path/to/client.apk \
  --hotfix-dir ./cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game \
  --out .
```

> **Already have `data/config/*.json`?** Pass `--generated-only` to generate only the 10 `data/config/generated/*.json.gz` files without overwriting your existing JSON tables.
>
> **Base APK only (experimental)**: Omitting `--hotfix-dir` enables fallback degradation for missing hotfix tables, though late-version characters, stories, and modes still require the full hotfix pack.

### 2. Build & Run the Server

> Prefer prebuilt binaries? Download pure-source builds for Windows (Desktop GUI & CLI), Linux, and macOS along with SHA256SUMS.txt from [Releases](https://github.com/luguodexiaoxiaooubu/Artery-Gear-Fusion/releases/latest).

```bash
# 1. Verify all packages compile
CGO_ENABLED=0 go build ./...

# 2. Build standalone binary
CGO_ENABLED=0 go build -o agf-server .
# Windows: CGO_ENABLED=0 go build -o agf-server.exe .

# 3. Run the server
./agf-server
```

**Windows Desktop GUI Console (optional)**:

```bash
cd cmd/desktop
go build -o ../../agf-desktop.exe .
```

**Run built-in zero-data unit tests**:

```bash
CGO_ENABLED=0 go test -count=1 ./config ./storage ./gm ./pb
```

### 3. Connect a Client (or Patch an Original APK)

- If your data pack already includes a patched community client APK, install it and enter your server address in the startup dialog.
- To build a community client from an **unmodified original APK** (or after editing `tools/wireless_apk_src/`):

```bash
python tools/patch_client_apk.py \
  --apk /path/to/original_jdzjjb.apk \
  --apktool /path/to/apktool.jar \
  --out ./agf_community_client.apk
```

---

## Common Environment Variables

See [server.env.example](server.env.example) for the complete template:

| Variable | Default | Description |
|---|---|---|
| `AGF_HTTP_ADDR` | `:40080` | HTTP gameplay & hotfix CDN listen address |
| `AGF_TCP_ADDR` | `:40007` | TCP battle / chat / RTA listen address |
| `AGF_PUBLIC_HOST` | `10.0.2.2:40080` | Advertised HTTP host:port (set to your LAN/public address when hosting remotely) |
| `AGF_TCP_HOST` | Follows HTTP host or `10.0.2.2` | Advertised TCP host |
| `AGF_TCP_PORT` | Follows `AGF_TCP_ADDR` | Advertised TCP port |
| `AGF_DATA_DIR` | `./data` | Runtime save & data root directory |
| `AGF_CONFIG_DIR` | `<AGF_DATA_DIR>/config` | Override path for extracted config tables |
| `AGF_CDN_DIR` | `./cdn` | Client hotfix static files root |
| `AGF_GM_ADDR` | `127.0.0.1:40090` | GM Web console listen address |
| `AGF_ONLINE_STRICT` | `0` | Public multiplayer fail-closed strict mode (`1` enforces allowlist and hardening) |
| `AGF_ENABLE_ADB_BRIDGE` | `0` | Enable optional ADB logcat bridge (`1` to enable) |

> **Security Note**: The GM Web console binds to loopback `127.0.0.1:40090` by default and prompts for an admin password on first login. Never expose the GM port directly to the public internet (`AGF_GM_ALLOW_LAN=1`) without an authenticated reverse proxy or SSH tunnel.

---

## Development, Community & Security

- **Developer & Maintenance Guide**: [docs/DEV_GUIDE.md](docs/DEV_GUIDE.md)
- **Contributing**: Please read [CONTRIBUTING.md](CONTRIBUTING.md) before opening a PR (strictly no copyrighted game assets, configs, APKs, or player saves).
- **Community & Support**: Use [GitHub Discussions](https://github.com/luguodexiaoxiaooubu/Artery-Gear-Fusion/discussions) for setup Q&A and [Issues](https://github.com/luguodexiaoxiaooubu/Artery-Gear-Fusion/issues) for reproducible bug reports.
- **Security Policy**: See [SECURITY.md](SECURITY.md).

---

## License

Released under the [GNU General Public License v3.0 (GPL-3.0)](LICENSE). Any distribution of modified source code or compiled binaries must also make the corresponding complete source code available under GPL-3.0.
