// t3 M08 家园互动 handler（8011 HomeInteractiveNumUp / 8012 HomeInteractiveInitPush）。
//
// 契约（客户端 HomeDataManager.lua:108-145 + UIHomeRoleCtrl.lua:956-972）：
//   - 玩家把小人互动进度条累满后上报 8011；服务端累加互动次数；
//   - 回包 send 是「是否继续上报」开关，客户端初始态为 true；
//   - 8012 是登录时的初始开关推送。
//
// 【标注】配表里没有「家园互动次数上限」列（HomeData / Homeinteractive 查无此列），
// 因此 send 恒为 true —— 与客户端默认态一致的最小可运行口径，不是伪造业务数据；
// 上限语义待到实机/抓包确证后再收紧。
package handler

import (
	"log"

	"server/pb"
	"server/storage"
)

// HomeInteractiveHandler 处理家园互动协议。
type HomeInteractiveHandler struct {
	store *storage.Store
}

// NewHomeInteractiveHandler 构造家园互动 handler。
func NewHomeInteractiveHandler(s *storage.Store) *HomeInteractiveHandler {
	return &HomeInteractiveHandler{store: s}
}

// BuildHomeInteractiveInitPush 构造 8012 初始开关推送。
func (h *HomeInteractiveHandler) BuildHomeInteractiveInitPush() []byte {
	return pb.MarshalHomeInteractiveInitPush(true)
}

// HandleHomeInteractiveNumUp 处理 8011：累加互动次数并按需产生任务进度推送。
//
// 返回值：rsp、8010 NineTaskPush（无新可领任务时为 nil）、sync（本次无资源变更，恒 nil）。
func (h *HomeInteractiveHandler) HandleHomeInteractiveNumUp(uid int32) ([]byte, []byte) {
	total, newly := h.store.HomeInteractiveNumUp(uid)
	log.Printf("[HOME][FLEET] 8011 uid=%d interactive num=%d newlyTasks=%d", uid, total, len(newly))
	var push []byte
	if len(newly) > 0 {
		payloads := make([][]byte, 0, len(newly))
		for _, t := range newly {
			if p := nineTaskPayload(t); len(p) > 0 {
				payloads = append(payloads, p)
			}
		}
		push = pb.MarshalNineTaskListPush(payloads)
	}
	return pb.MarshalHomeInteractiveNumUpS2C(int32(pb.Err_Success), true), push
}
