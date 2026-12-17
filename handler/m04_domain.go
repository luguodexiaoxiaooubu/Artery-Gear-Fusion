// M04 战姬装备/图鉴域统一分发入口（4018-4022、4052、4053）与 4025/4037/4048
// 三条 S2C 推送的构造器。
//
// 【为什么需要这个文件】与 m08_domain.go 同构：server/network 的巨型 switch 属
// 「公共网络路由」串行任务范围（本任务不得修改），因此这里提供单点域分发，
// 网络层只需一行 case 接入：
//
//	case <本域 Cmd>:
//	    reply, handled := d.M04.Handle(uid, cmd, body)
//
// handled=false 时网络层保持原逻辑（未实现日志），绝不空成功。
//
// 【不重复接管】4026 ArmorGirlChangeFashion、4047/4049/4050 洗练族、4051
// EquipAwake、4033/4035/4036/4038 科技树与升星已由既有 handler/switch 覆盖，
// 本文件只新增缺失的 4018-4022/4052/4053 分发，以及 4025/4037/4048 推送构造。
package handler

import (
	"server/config"
	"server/pb"
	"server/storage"
)

// M04Domain 聚合 M04 装备与图鉴域的 handler。
type M04Domain struct {
	Social      *AgSocialHandler
	EquipChange *EquipChangeHandler
	ArmorGirl   *ArmorGirlHandler
	store       *storage.Store
}

// NewM04Domain 构造 M04 域分发器。
func NewM04Domain(store *storage.Store, cfg *config.ConfigManager) *M04Domain {
	return &M04Domain{
		Social:      NewAgSocialHandlerWithConfig(store, cfg),
		EquipChange: NewEquipChangeHandler(store),
		ArmorGirl:   NewArmorGirlHandler(store),
		store:       store,
	}
}

// Handle 处理一条 M04 请求。handled=false 表示该 cmd 不属于本域。
func (d *M04Domain) Handle(uid int32, cmd pb.CmdEnum, body []byte) (reply DomainReply, handled bool) {
	switch cmd {
	case pb.CmdEnum_CmdEnum_ArmorGirlCommentGet:
		return DomainReply{Rsp: d.Social.HandleCommentGet(uid, body)}, true
	case pb.CmdEnum_CmdEnum_ArmorGirlCommentAdd:
		return DomainReply{Rsp: d.Social.HandleCommentAdd(uid, body)}, true
	case pb.CmdEnum_CmdEnum_ArmorGirlCommentZan:
		return DomainReply{Rsp: d.Social.HandleCommentZan(uid, body)}, true
	case pb.CmdEnum_CmdEnum_ArmorGirlZanAdd:
		return DomainReply{Rsp: d.Social.HandleZanAdd(uid, body)}, true
	case pb.CmdEnum_CmdEnum_ArmorGirlZanGet:
		return DomainReply{Rsp: d.Social.HandleZanGet(uid, body)}, true
	case pb.CmdEnum_CmdEnum_ChangeElementAndCareer:
		rsp, sync := d.EquipChange.HandleChangeElementAndCareer(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync}, true
	case pb.CmdEnum_CmdEnum_ChangeAwakeAttr:
		rsp, sync := d.EquipChange.HandleChangeAwakeAttr(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync}, true
	}
	return DomainReply{}, false
}

// BuildM04LoginPushes 返回登录时需要补发的 M04 推送（4037 图鉴展示 + 4048 未决重塑恢复）。
//
//   - 4037 HandBookShowPush 是纯 S2C（客户端零发送点，见 DataManager.lua:286 的回调注册），
//     合并下发原版已实装的 open==0 战姬基线与单账号持久化的图鉴展示覆写；载荷为空时不发空包。
//   - 4048 EquipRemouldPush 是纯 S2C（DataManager.lua:6648-6655），仅当存在未决重塑结果
//     （PendingRemouldEquip）时下发，供客户端恢复科研舰重塑页签红点与保留/应用弹窗。
func (d *M04Domain) BuildM04LoginPushes(uid int32) []DomainPush {
	if d == nil {
		return nil
	}
	out := make([]DomainPush, 0, 2)
	if d.Social != nil {
		if body := d.Social.BuildHandBookShowPush(uid); len(body) > 0 {
			out = append(out, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_HandBookShowPush), Body: body})
		}
	}
	if d.EquipChange != nil {
		if body := d.EquipChange.BuildEquipRemouldPush(uid, 0); len(body) > 0 {
			out = append(out, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_EquipRemouldPush), Body: body})
		}
	}
	return out
}

// BuildFashionChangePush 构造 4025 ArmorGirlFashionChangePush（整对象 ARMORGIRLINFO）。
//
// 供 4026 ArmorGirlChangeFashion 的既有 handler 在换装成功后调用：客户端
// DataManager.lua:3523 按整对象重建战姬，所以载荷必须是 buildInfo 的完整快照。
// ok=false 表示这些战姬一个都不存在（不发空包）。
func (d *M04Domain) BuildFashionChangePush(uid int32, agGUIDs []int32) (DomainPush, bool) {
	infos := make([]*pb.ArmorGirlInfo, 0, len(agGUIDs))
	for _, guid := range agGUIDs {
		if guid <= 0 {
			continue
		}
		ag, ok := d.store.GetArmorGirl(uid, guid)
		if !ok || ag == nil {
			continue
		}
		info := d.ArmorGirl.buildInfo(uid, ag)
		if info == nil {
			continue
		}
		infos = append(infos, info)
	}
	if len(infos) == 0 {
		return DomainPush{}, false
	}
	body, err := pb.MarshalArmorGirlFashionChangePush(infos)
	if err != nil || len(body) == 0 {
		return DomainPush{}, false
	}
	return DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_ArmorGirlFashionChangePush), Body: body}, true
}

// BuildEquipRemouldPush 构造 4048 EquipRemould_S2C_Push（未决重塑登录恢复推送）。
//
// 传 equipID==0 读取玩家当前未决重塑装备；传 equipID>0 仅当未决重塑恰好为该装备时返回。
func (d *M04Domain) BuildEquipRemouldPush(uid, equipID int32) (DomainPush, bool) {
	if d == nil || d.EquipChange == nil {
		return DomainPush{}, false
	}
	body := d.EquipChange.BuildEquipRemouldPush(uid, equipID)
	if len(body) == 0 {
		return DomainPush{}, false
	}
	return DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_EquipRemouldPush), Body: body}, true
}
