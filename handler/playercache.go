package handler

import (
	"log"

	"server/pb"
	"server/storage"
)

// PlayerCacheHandler 处理 CmdID 10031 GetPlayerCache。
//
// 与其它 handler 不同，这条协议查的是**目标 uid**的存档而不是 token 会话：
// 公会/排行/深渊面板会传别人的 uid 来渲染对方阵容。因此越权面只放行公开的
// 战姬缓存信息（tableId/level/star/awake），不返回任何私密字段。
type PlayerCacheHandler struct {
	store *storage.Store
}

// NewPlayerCacheHandler 构造 10031 handler。
func NewPlayerCacheHandler(s *storage.Store) *PlayerCacheHandler {
	return &PlayerCacheHandler{store: s}
}

// HandleGetPlayerCache 返回目标玩家的战姬缓存（CmdID 10031）。
//
// uid 为 0 时回落到调用者自己；目标不存在时回 Success + 空 girls —— 客户端
// 主回调只判 errorCode，空列表面板自己会显示「暂无」，回错误反而弹提示。
func (h *PlayerCacheHandler) HandleGetPlayerCache(uid int32, req *pb.GetPlayerCacheReq) (*pb.GetPlayerCacheRsp, error) {
	rsp := &pb.GetPlayerCacheRsp{ErrorCode: int32(pb.Err_Success)}
	target := req.GetUID()
	if target <= 0 {
		target = uid
	}
	girls := h.store.SnapshotPlayerArmorGirls(target)
	if len(girls) == 0 {
		log.Printf("[CACHE] uid=%d 查询 target=%d 战姬缓存为空", uid, target)
		return rsp, nil
	}
	out := make([]*pb.ArmorGirlSmaple, 0, len(girls))
	for _, ag := range girls {
		if ag == nil {
			continue
		}
		out = append(out, &pb.ArmorGirlSmaple{
			TableID: ag.TableID,
			Level:   ag.Level,
			Star:    ag.Star,
			Awake:   ag.AwakeLevel,
		})
	}
	rsp.Girls = out
	log.Printf("[CACHE] uid=%d 查询 target=%d 返回 %d 只战姬", uid, target, len(out))
	return rsp, nil
}
