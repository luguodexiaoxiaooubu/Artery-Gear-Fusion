## 改动说明 / Summary

<!-- 请简述本次 PR 的改动目的、涉及模块以及关联的 Issue -->

## 验证方式 / Verification

- [ ] `CGO_ENABLED=0 go build ./...` 通过
- [ ] `CGO_ENABLED=0 go test -count=1 ./config ./storage ./gm ./pb` 通过
- [ ] `gofmt` 无新增格式问题
- [ ] 如涉及 `cmd/desktop/` 或 `tools/`，已完成对应构建/语法检查

## 合规与兼容性检查 / Compliance & Compatibility

- [ ] 确认未提交任何游戏原版 APK、配表、CDN 热更资源、密钥或玩家存档
- [ ] 如涉及存档结构变更，已确认兼容已有存档（幂等迁移）
- [ ] 同意本贡献按项目 [GPL-3.0 协议](LICENSE) 发布
