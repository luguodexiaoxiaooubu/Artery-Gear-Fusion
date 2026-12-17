package handler

// ============================================================================
// t6 战斗四域（M13 PVP / M21 世界 Boss / M25 RTA / M28 肉鸽）统一分发入口。
//
// 【为什么需要这个文件】
// server/network/http_gateway.go 与 tcp_server.go 是巨型 switch，且属于
// 「公共网络路由」串行任务范围（本任务明令不得修改）。为了让四域业务能被
// **一行接入**，这里提供一个单点域分发函数：网络层只需在 switch 中加
//   if reply, ok := d.Combat.Handle(uid, cmd, body); ok { …回 reply.Rsp／
//     下发 reply.Pushes／发 10011 增量 reply.Sync… }
// 即可，无需了解 PVP / 世界 Boss / RTA / 肉鸽的任何细节。
//
// 【未命中约定】不在下表登记的 msgID 一律返回 handled=false，网络层保持原行为
//（含其原有的 Unhandled 日志），绝不返回空成功包。
//
// 已登记的命令（与 docs/analysis/protocol_matrix_20261103.md 一致）：
//
//	M13 PVP  13000 13001 13002 13003 13004 13005 13007 13008 13012
//	         （13006 为 dead_enum 豁免；13009/13010/13011 是 S2C 推送，见 Build 方法）
//	M21 WB   220001 220002 220003 220004 220005 220006 220007 220008 220009
//	         （220010 是 S2C 推送）
//	M25 RTA  300000 300019 300020（300004/300005/300015 是 S2C 推送）
//	M28 Rogue 350000 350001 350002 350003 350004 350005 350006 350007 350010
//	         350011 350012 350013 350014 350015 350016 350017 350018 350019
//	         （350009 是 S2C 推送；350008 为 dead_enum 豁免）
// ============================================================================

import (
	"server/config"
	"server/game"
	"server/pb"
	"server/storage"
)

// CombatDomain 聚合 M13/M21/M25/M28 四个战斗域的 handler。
type CombatDomain struct {
	PVP       *PVPHandler
	WorldBoss *WorldBossHandler
	RTA       *RTAHandler
	Rogue     *RogueHandler
}

// NewCombatDomain 构造战斗域分发器。
func NewCombatDomain(store *storage.Store, cfg *config.ConfigManager) *CombatDomain {
	return &CombatDomain{
		PVP:       NewPVPHandler(store, cfg),
		WorldBoss: NewWorldBossHandler(store, cfg),
		RTA:       NewRTAHandler(store, cfg),
		Rogue:     NewRogueHandler(store, cfg),
	}
}

// Handle 处理一条战斗四域请求。handled=false 表示该 msgID 不属于本域。
//
// 路由按 msgID 号段分派到四个域方法：M13 13000-13012 / M21 220001-220009 /
// M25 300000-300020 / M28 350000-350019。号段内但未在本域登记的命令（如
// 13006 dead_enum、13009-13011 / 220010 / 300004-300005 等 S2C 推送号）仍由
// 对应域方法返回 handled=false，与改造前的大 switch 落 default 的行为一致。
func (d *CombatDomain) Handle(uid int32, cmd pb.CmdEnum, body []byte) (reply DomainReply, handled bool) {
	switch {
	case cmd >= pb.CmdEnum_CmdEnum_PvPMain && cmd <= pb.CmdEnum_CmdEnum_SetAttackArmorGirlFormation:
		return d.handlePvP(uid, cmd, body)
	case cmd >= pb.CmdEnum_CmdEnum_WorldBossMain && cmd <= pb.CmdEnum_CmdEnum_WorldBossSweep:
		return d.handleWorldBoss(uid, cmd, body)
	case cmd >= pb.CmdEnum_CmdEnum_GetRTAServerInfo && cmd <= pb.CmdEnum_CmdEnum_GetIntDatas:
		return d.handleRTA(uid, cmd, body)
	case cmd >= pb.CmdEnum_CmdEnum_GetChapterInfo && cmd <= pb.CmdEnum_CmdEnum_SetRogueAuto:
		return d.handleRogue(uid, cmd, body)
	}
	return DomainReply{}, false
}

// BuildLoginPushes 返回登录时应当下发的战斗四域推送（目前为空）。
//
// 13009/13010/13011、220010、300004/300005/300015、350009 六类推送都带有
// 明确的业务触发点（段位变化、赛季结束、匹配成功、红点变化），登录时无条件
// 下发会给出与存档不符的状态，因此这里返回空切片；需要时由对应 handler 的
// Build*Push 方法在业务路径上生成。
func (d *CombatDomain) BuildLoginPushes(uid int32) []DomainPush {
	return nil
}

// appendGrantResultToSync 将 GrantResult 中非货币/非普通道具域（装备/战姬/头像/头像框）追加到 HandlerSync。
func appendGrantResultToSync(store *storage.Store, uid int32, sync *HandlerSync, res *storage.GrantResult) {
	if sync == nil || res == nil {
		return
	}
	for _, eq := range res.Equips {
		if eq == nil {
			continue
		}
		sync.Equips = append(sync.Equips, equipToPb(eq))
	}
	for _, ag := range res.ArmorGirls {
		if ag == nil {
			continue
		}
		if store != nil && ag.GetId() > 0 {
			if full, ok := store.ArmorGirlInfoByGUID(uid, ag.GetId()); ok && full != nil {
				sync.ArmorGirls = append(sync.ArmorGirls, full)
				continue
			}
		}
		sync.ArmorGirls = append(sync.ArmorGirls, ag)
	}
	if len(res.HeadFrames) > 0 {
		sync.HeadFrames = append(sync.HeadFrames, res.HeadFrames...)
	}
	if len(res.HeadIcons) > 0 {
		sync.HeadIcons = append(sync.HeadIcons, res.HeadIcons...)
	}
}

// grantRoutedRewardsSync 通过 storage 14-domain 路由（item_reward_router + prestige_store）
// 原子发放任意奖励，并构造包含货币、背包物品与实体实例/装扮增量的 10011 HandlerSync 增量载荷。
func grantRoutedRewardsSync(store *storage.Store, cfg *config.ConfigManager, uid int32, rewards []*pb.Reward) (*HandlerSync, *storage.GrantResult) {
	if len(rewards) == 0 || store == nil {
		return &HandlerSync{}, nil
	}
	before := takeSyncSnapshot(store, uid)
	res := store.GrantRoutedRewards(uid, cfg, rewards)
	sync := before.diff(store, uid)
	appendGrantResultToSync(store, uid, sync, res)
	return sync, res
}

// SnapshotFunctionOpenIDs 计算玩家当前全部已开启功能 ID（含 function_open_override.json）。
func SnapshotFunctionOpenIDs(store *storage.Store, uid int32) []int32 {
	if store == nil {
		return nil
	}
	p, ok := store.GetPlayer(uid)
	if !ok || p == nil {
		return nil
	}
	openIDs := game.FunctionOpenIDs(p.Level, game.CompletedSectionIDs(store.PeekPlayerPveState(uid)))
	return game.ApplyFunctionOpenOverride(openIDs, config.FunctionOpenOverrideIDs())
}

// DiffFunctionOpenPush 对比操作前后功能开放列表，有新增功能时返回 Cmd 10023 FunctionPush 载荷。
func DiffFunctionOpenPush(beforeIDs []int32, store *storage.Store, uid int32) ([]byte, []int32) {
	afterIDs := SnapshotFunctionOpenIDs(store, uid)
	if len(afterIDs) == 0 {
		return nil, nil
	}
	seen := make(map[int32]bool, len(beforeIDs))
	for _, id := range beforeIDs {
		seen[id] = true
	}
	var added []int32
	for _, id := range afterIDs {
		if !seen[id] {
			added = append(added, id)
		}
	}
	if len(added) == 0 {
		return nil, nil
	}
	// 客户端 FunctionOpenDataManager.UpdateFunctionOpenData_IsOpen(msg.id) 是增量合并置 true，
	// 仅下发新增 ID 即可触发解锁弹窗与引导。
	return pb.MarshalFunctionPush(added), added
}
