package handler

// 14017 HomeEventTrigger：母舰剧场互动事件触发。
//
// 客户端 106052 双树里只有 CmdDefine/Proto 定义，没有发送函数（locator 已核）；
// 本处理器是**服务端权威入口**：校验 HomeeventData_Xls 真源条件后把 eventNum
// 追加到 MasterShip.TriggeredEventID（幂等），并返回本次新增 eventNum，网关据此
// 拼一帧 10011 handbook 增量（组 id = eventNum，见 buildHandbookGroupsFor）。
//
// 条件不满足整批拒绝、零副作用；已触发过的 id 幂等成功。老存档回填走
// storage.BackfillEligibleHomeEvents（登录/10017 组装图鉴时调用），口径与这里完全一致。

import (
	"errors"
	"log"

	"google.golang.org/protobuf/proto"

	"server/pb"
	"server/storage"
)

// HandleHomeEventTrigger 处理 CmdID 14017。返回 S2C body 与本次新增 eventNum。
func (h *HomeHandler) HandleHomeEventTrigger(uid int32, body []byte) ([]byte, []int32) {
	req := &pb.HomeEventTrigger{}
	if len(body) > 0 {
		if err := proto.Unmarshal(body, req); err != nil {
			log.Printf("[HOME] 14017 uid=%d 解析失败: %v", uid, err)
			return homeEventTriggerRsp(pb.Err_ParamError), nil
		}
	}
	if len(req.GetEventId()) == 0 {
		log.Printf("[HOME] 14017 uid=%d 空 eventId 列表", uid)
		return homeEventTriggerRsp(pb.Err_ParamError), nil
	}
	newly, err := h.store.TriggerHomeEvents(uid, req.GetEventId(), h.cfg)
	if err != nil {
		code := pb.Err_ParamError
		if errors.Is(err, storage.ErrHomeEventNotEligible) {
			code = pb.Err_Locked
		}
		log.Printf("[HOME] 14017 uid=%d eventIds=%v 拒绝: %v", uid, req.GetEventId(), err)
		return homeEventTriggerRsp(code), nil
	}
	log.Printf("[HOME][FLEET] 14017 uid=%d 触发母舰事件 %v（本次新增 %v）", uid, req.GetEventId(), newly)
	return homeEventTriggerRsp(pb.Err_Success), newly
}

func homeEventTriggerRsp(code pb.ErrorEnum) []byte {
	out, err := proto.Marshal(&pb.HomeEventTrigger_S2C{ErrorCode: proto.Int32(int32(code))})
	if err != nil {
		return nil
	}
	return out
}
