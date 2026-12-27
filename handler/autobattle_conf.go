package handler

// 6032 的两个独立选项一起保存。6001 回填和自动出手使用同一个存储实例。

import (
	"fmt"
	"log"

	"server/pb"
)

// HandleSetAutoConfBoss 处理 CmdID 6032（自动战斗目标偏好）。返回已编码 S2C。
func (h *PlayerHandler) HandleSetAutoConfBoss(uid int32, req *pb.SetAutoConfBossReq) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("nil SetAutoConfBossReq")
	}
	if !req.HasAutoConf {
		return pb.MarshalSetAutoConfBossRsp(int32(pb.Err_Success))
	}
	h.store.SetAutoBattleBossSettings(uid, req.AutoConf.BossFilter, req.AutoConf.BossOnly)
	log.Printf("[HANDLER] SetAutoConfBoss saved uid=%d bossFilter=%d bossOnly=%d",
		uid, req.AutoConf.BossFilter, req.AutoConf.BossOnly)
	return pb.MarshalSetAutoConfBossRsp(int32(pb.Err_Success))
}
