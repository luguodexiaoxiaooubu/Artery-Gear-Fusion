// M08 任务域 + 家园互动 + PVP 活动任务的 protobuf 线格式（手写）。
//
// 契约来源（client_dump/protos，字段号逐条核对）：
//
//	PveAndTask.proto:331 NINETASKINFO{taskId=1,curSchedule=2,maxSchedule=3,state=4}
//	PveAndTask.proto:338 NINEGROUPINFO{groupId=1,repeated NINETASKINFO taskList=2,state=3,unlockTime=4}
//	PveAndTask.proto:345 NINELIBRARYINFO{libraryId=1,NINEGROUPINFO groupInfo=2}
//	PveAndTask.proto:350 GetNineTaskList{} / :353 _S2C{errorCode=1,repeated NINELIBRARYINFO libraryList=2}
//	PveAndTask.proto:358 GetNineTaskReward{taskId=1} / :362 _S2C{errorCode=1,NINETASKINFO task=2,repeated REWARD rewards=3}
//	PveAndTask.proto:368 GetNineGroupReward{groupId=1} / :372 _S2C{errorCode=1,NINEGROUPINFO group=2,rewards=3,libraryId=4}
//	PveAndTask.proto:379 NineTaskListPush{repeated NINETASKINFO task=1}
//	PveAndTask.proto:383 HomeInteractiveNumUp{} / :386 _S2C{errorCode=1,bool send=2}
//	PveAndTask.proto:391 HomeInteractiveInitPush{bool send=1}
//	PveAndTask.proto:316 FinishTask_S2C_Push{repeated int32 ids=1}
//	PveAndTask.proto:209 RenownLevelUp_S2C_Push{repeated RENOWN renown=1}
//	PveAndTask.proto:556 ActivityTaskListPush{repeated TASKINFO task=1,optional bool isLogin=2}
//	PveAndTask.proto:561 GetActivityTaskListReward{taskId=1} / :565 _S2C{errorCode=1,TASKINFO taskInfo=2,rewards=3}
//	RTA.proto:272 RTATask{} / :275 RTATask_S2C{errorCode=1}
//
// 为什么手写：protoc 还原时这批 message 未进生成物（见 docs/analysis/server_handoff_20261103.md），
// 只有引用没有声明，Go 侧无法用 proto.Marshal。手写编码严格按上面的字段号，
// 未知字段由客户端 proto 解析器跳过，不会因服务端多写字段而崩。
package pb

import (
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// appendPBMsg 把一条生成物消息（*Reward / *Renown 等）编码为嵌套字段。
//
// proto.Marshal 失败或载荷为空时静默跳过：空 REWARD 对客户端是噪声，
// 不写比写一条全零记录更安全（客户端按 rewards 建图标，全零会显示空图标）。
func appendPBMsg(b []byte, num int32, m proto.Message) []byte {
	if m == nil {
		return b
	}
	payload, err := proto.Marshal(m)
	if err != nil || len(payload) == 0 {
		return b
	}
	return appendMessageField(b, protowire.Number(num), payload)
}

// MarshalNineTaskInfo 编码 NINETASKINFO（客户端 NineTasksDataManager 只读这 4 个字段）。
func MarshalNineTaskInfo(taskID, curSchedule, maxSchedule, state int32) []byte {
	b := NewWireBuf(16)
	b.Varint(1, int64(taskID))
	b.Varint(2, int64(curSchedule))
	b.Varint(3, int64(maxSchedule))
	b.Varint(4, int64(state))
	return b.Bytes()
}

// MarshalNineGroupInfo 编码 NINEGROUPINFO。taskPayloads 为已编码的 NINETASKINFO。
func MarshalNineGroupInfo(groupID, state int32, unlockTime int64, taskPayloads [][]byte) []byte {
	b := NewWireBuf(64)
	b.Varint(1, int64(groupID))
	for _, t := range taskPayloads {
		if len(t) == 0 {
			continue
		}
		b.Msg(2, t)
	}
	b.Varint(3, int64(state))
	if unlockTime > 0 {
		b.Varint(4, unlockTime)
	}
	return b.Bytes()
}

// MarshalNineLibraryInfo 编码 NINELIBRARYINFO（groupInfo 为单个 NINEGROUPINFO）。
func MarshalNineLibraryInfo(libraryID int32, groupPayload []byte) []byte {
	b := NewWireBuf(80)
	b.Varint(1, int64(libraryID))
	if len(groupPayload) > 0 {
		b.Msg(2, groupPayload)
	}
	return b.Bytes()
}

// MarshalGetNineTaskListS2C 编码 GetNineTaskList_S2C。
func MarshalGetNineTaskListS2C(errorCode int32, libraryPayloads [][]byte) []byte {
	b := NewWireBuf(256)
	b.Varint(1, int64(errorCode))
	for _, lib := range libraryPayloads {
		if len(lib) == 0 {
			continue
		}
		b.Msg(2, lib)
	}
	return b.Bytes()
}

// MarshalGetNineTaskRewardS2C 编码 GetNineTaskReward_S2C。
//
// task 是**单条** NINETASKINFO（客户端 RefreshNineTask(msg.task) 只吃一条）。
func MarshalGetNineTaskRewardS2C(errorCode int32, taskPayload []byte, rewards []*Reward) []byte {
	b := NewWireBuf(64)
	b.Varint(1, int64(errorCode))
	if len(taskPayload) > 0 {
		b.Msg(2, taskPayload)
	}
	for _, r := range rewards {
		buf := appendPBMsg(nil, 3, r)
		b.buf = append(b.buf, buf...)
	}
	return b.Bytes()
}

// MarshalGetNineGroupRewardS2C 编码 GetNineGroupReward_S2C。
func MarshalGetNineGroupRewardS2C(errorCode int32, groupPayload []byte, rewards []*Reward, libraryID int32) []byte {
	b := NewWireBuf(128)
	b.Varint(1, int64(errorCode))
	if len(groupPayload) > 0 {
		b.Msg(2, groupPayload)
	}
	for _, r := range rewards {
		buf := appendPBMsg(nil, 3, r)
		b.buf = append(b.buf, buf...)
	}
	if libraryID > 0 {
		b.Varint(4, int64(libraryID))
	}
	return b.Bytes()
}

// MarshalNineTaskListPush 编码 8010 NineTaskListPush。
func MarshalNineTaskListPush(taskPayloads [][]byte) []byte {
	b := NewWireBuf(128)
	for _, t := range taskPayloads {
		if len(t) == 0 {
			continue
		}
		b.Msg(1, t)
	}
	return b.Bytes()
}

// MarshalHomeInteractiveNumUpS2C 编码 8011 HomeInteractiveNumUp_S2C（send=是否继续上报）。
func MarshalHomeInteractiveNumUpS2C(errorCode int32, send bool) []byte {
	b := NewWireBuf(8)
	b.Varint(1, int64(errorCode))
	b.Bool(2, send)
	return b.Bytes()
}

// MarshalHomeInteractiveInitPush 编码 8012 HomeInteractiveInitPush。
func MarshalHomeInteractiveInitPush(send bool) []byte {
	b := NewWireBuf(4)
	b.Bool(1, send)
	return b.Bytes()
}

// MarshalRenownLevelUpPush 编码 8005 RenownLevelUp_S2C_Push（委托 PveAndTask.pb.go）。
func MarshalRenownLevelUpPush(renown []*Renown) []byte {
	filtered := make([]*Renown, 0, len(renown))
	for _, r := range renown {
		if r == nil {
			continue
		}
		if raw, err := proto.Marshal(r); err == nil && len(raw) > 0 {
			filtered = append(filtered, r)
		}
	}
	return marshalProtoPartialOrLog("MarshalRenownLevelUpPush", &RenownLevelUp_S2C_Push{Renown: filtered})
}

// MarshalFinishTaskPush 编码 8006 FinishTask_S2C_Push（repeated int32 ids=1，packed）。
func MarshalFinishTaskPush(ids []int32) []byte {
	b := NewWireBuf(16)
	b.Ints(1, ids)
	return b.Bytes()
}

// MarshalActivityPvpTaskListPush 编码 8013 ActivityTaskListPush。
//
// task 为 TASKINFO（7 字段），与 8001 的 TASKINFO 同构，复用 MarshalTaskInfo 的编码结果；
// isLogin=true 表示整表替换（登录全量），false 表示按 taskId 合并。
func MarshalActivityPvpTaskListPush(taskPayloads [][]byte, isLogin bool) []byte {
	b := NewWireBuf(256)
	for _, t := range taskPayloads {
		if len(t) == 0 {
			continue
		}
		b.Msg(1, t)
	}
	b.Bool(2, isLogin)
	return b.Bytes()
}

// MarshalGetActivityPvpTaskRewardS2C 编码 8014 GetActivityTaskListReward_S2C。
func MarshalGetActivityPvpTaskRewardS2C(errorCode int32, taskPayload []byte, rewards []*Reward) []byte {
	b := NewWireBuf(64)
	b.Varint(1, int64(errorCode))
	if len(taskPayload) > 0 {
		b.Msg(2, taskPayload)
	}
	for _, r := range rewards {
		buf := appendPBMsg(nil, 3, r)
		b.buf = append(b.buf, buf...)
	}
	return b.Bytes()
}

// MarshalRTATaskS2C 编码 8015 RTATask_S2C（委托 RTA.pb.go，纯 ack，客户端只读 errorCode）。
func MarshalRTATaskS2C(errorCode int32) []byte {
	return marshalProtoOrLog("MarshalRTATaskS2C", &RTATask_S2C{ErrorCode: proto.Int32(errorCode)})
}
