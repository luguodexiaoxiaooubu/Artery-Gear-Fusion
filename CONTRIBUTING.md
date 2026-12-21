# 参与贡献 / Contributing Guide

感谢关注并参与 **Artery Gear: Fusion** 社区服务端的开发与维护！提交 Issue 或 Pull Request 前请阅读以下约定。

Thank you for your interest in contributing to the **Artery Gear: Fusion** community server! Please review the guidelines below before submitting an issue or pull request.

---

## 1. 纯源码合规红线 / Strict Pure-Source Policy

> **严禁向本仓库、Pull Request 或 Issue 附件提交任何受版权保护的游戏资产或个人隐私数据。**
> **NEVER commit or attach any copyrighted game assets or private user data.**

禁止提交的内容包括但不限于 / Strictly forbidden:
- 原版或已修补的客户端安装包（`*.apk`）、签名密钥（`*.keystore` / `*.jks`）
- 客户端美术、音频、视频、Unity AssetBundle 资源及 CDN 热更目录（`cdn/`、`files/ag_game/`）
- 从客户端提取的游戏数值配表（`data/config/*.json`、`*.lua`、`data/config/generated/*.json.gz`）
- 玩家存档数据库（`*.db`、`agf_save*`）、真实运行日志或服务器密钥/白名单配置

包含上述文件的 PR 将被直接关闭，以维护纯源码 GPL-3.0 仓库的合规性。

---

## 2. 开发与验证流程 / Development & Verification

1. 从 `main` 分支创建功能或修复分支（如 `fix/battle-buff`、`feat/rta-observer`）。
2. 修改 Go 代码后，请确保通过格式化、编译与零数据单元测试：

```bash
gofmt -l .
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test -count=1 ./config ./storage ./gm ./pb
```

3. 如修改了 `cmd/desktop/`，请在 Windows 环境验证桌面端构建：

```bash
cd cmd/desktop && go build ./...
```

4. 如修改了 `tools/*.py`，请至少验证 Python 语法检查：

```bash
python -m py_compile tools/extract_apk_data.py tools/lua_crypt.py tools/patch_client_apk.py
```

5. **Protobuf 约定**：
   - 仅编辑 `proto/*.proto`，随后通过 `./tools/generate_proto.ps1`（Windows）或 `./tools/generate_proto.sh`（Linux/macOS）重新生成 `pb/*.pb.go`。
   - 请勿手改生成的 `*.pb.go`；手写辅助方法请放在独立的 `pb/*.go` 文件中。

6. 详细架构与模块分工请参考 [docs/DEV_GUIDE.md](docs/DEV_GUIDE.md)。

---

## 3. 提交规范与开源协议 / Pull Requests & License

- 保持 PR 范围聚焦、描述清晰，说明改动背景、验证方式及对已有存档的兼容性（如有数据结构变更，需确保对旧存档幂等兼容）。
- 本项目采用 **GPL-3.0** 协议，向本仓库提交贡献即表示您同意您的代码按 [LICENSE](LICENSE) 中的 GPL-3.0 条款发布。
