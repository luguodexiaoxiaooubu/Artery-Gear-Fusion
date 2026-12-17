package network

// http_push.go：推送 / 增量同步域（由 http_gateway.go 机械切分而来，纯搬运、零语义变更）。
//
// 承载：marshalSupportArmorGirlPush、PlayerDelta、appendPvePush、snapshotPlayerDelta、
// homeOK、appendSyncEquips、appendPlayerDelta。

import (
	"log"
	"server/game"
	"server/handler"
	"server/model"
	"server/pb"
	"server/storage"
	"sort"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// marshalSupportArmorGirlPush 手工编码 4034 SupportArmorGirl_S2C_Push（t3）。
//
// server/pb 无此生成类型（client_dump/protos 仅有引用、无 message 声明，
// 与 t24 P0 批同类缺失），与 10118/10125 手工推送同一口径（pb.WireBuf）。
// 体格式：field 1 = repeated support（LEN），每条 support 为
// SupportGirl{id=1, showId=2, favorability=3}（与 pb.SupportGirl 生成类型同号，
// 见 Msg.proto message SupportGirl）。三字段恒写（proto2 required，pblua 无缺省）。
func marshalSupportArmorGirlPush(supports []*pb.SupportGirl) []byte {
	b := pb.NewWireBuf(64)
	for _, sp := range supports {
		if sp == nil || sp.GetId() <= 0 {
			continue
		}
		e := pb.NewWireBuf(16)
		e.Varint(1, int64(sp.GetId()))
		e.Varint(2, int64(sp.GetShowId()))
		e.Varint(3, int64(sp.GetFavorability()))
		b.Msg(1, e.Bytes())
	}
	return b.Bytes()
}

// PlayerDelta 是一次请求前后的「货币 + 道具」快照，用于生成 10011 增量。
//
// 为什么按快照差值而不是让每个 handler 自己上报：t24 的三条协议（8002/3002/
// 10022）都可能同时改动货币与背包，handler 里逐条拼增量极易漏发（客户端表现
// 为「数字不刷新」）。统一在分发层比对前后快照，是唯一不会漏的写法。
type PlayerDelta struct {
	Curr  CurrencyState
	Items map[int32]int32
	// Level/CurExp 是指挥官等级与经验（t228）：10011 的 levelInfo 段数据源。
	// 客户端 playerLevelExp 只由登录与 10011 更新（PlayerDataManager.lua:140 /
	// DataManager.lua:1048），不比对这一段，等级就永远停在登录值。
	Level  int32
	CurExp int32
	MaxExp int32
	// ArmorGirls 是战姬指纹表（t107）：养成类回包（4001/4004/4013/4015/4036）
	// 的 Rsp 里不带 ArmorGirlInfo，客户端只能靠 10011 的 armorGirlInfo 段刷战力；
	// 4006 强化成功后穿戴中的装备变强，同样要落在这段。
	ArmorGirls      map[int32]storage.ArmorGirlSignature
	PlayerStat      map[int32]int32
	EquipIDs        map[int32]bool
	SuperCatBallIDs map[int32]bool
	Handbook        map[int32]int32
	Fashions        []int32
	HeadIcons       []int32
	HeadFrames      []int32
	NameCards       []int32
	CommanderBGs    []int32
	TrackGuild      bool
	GuildPlayer     handler.GuildPlayerSnapshot
	GuildBuffs      map[int32]int32
}

// appendPvePush 在 2005 PVE 子系统相关的状态变更后追加一帧 2006 PvePush。
//
// 为什么需要：客户端 320000~320007 这一族 CmdID 在
// client_dump/lua/Data/DataManager.lua:92-500 的 allCallBackFun 表里**没有任何
// 注册**，OnServerDataCallBack 对未注册 id 只 logError 后丢弃，不派发
// EventDispatcher 事件。也就是说猫球/塔的状态刷新不能依赖 3200xx 回包被 UI 消费，
// 必须走客户端真正注册过的通道（PvePush=2006 在 DataManager.lua:243 有注册，
// 回调 OnPve_S2CPuchCallBack -> PveDataManager.UpdateInfo）。
//
// 载荷带的都是与 2005 同源的 PVE 状态块：热熔裂缝 / 属性塔 / 猫球难题 /
// 资源本章节 / 目标歼灭。目标歼灭（t231）必须在场：客户端
// PveDataManager.lua:141-148 是按 group.id 合并 counterfeitGroup 的，
// 缺这一段时讨伐面板的「已通关 / 下一阶段解锁」只能等下次重发 2005 才刷新。
func (g *HTTPGateway) appendPvePush(pushes *pb.PushMsg2Client, uid int32) {
	if pushes == nil || uid <= 0 {
		return
	}
	// 2006 是猫球/塔/资源本/航点共用的整块状态通道，可能早于 2005 到达（冷启动、
	// 异常回包顺序、断线重连）。先取一次 PVE 状态触发 ensureT5PveLocked 迁移兜底，
	// 否则 BuildCatBallGroupPB 会落到「pve.CatBall == nil」早退分支——虽然该分支
	// 现在也带 CurProblemId，但只有迁移后才会下发真实进度（winCount/关卡网格）。
	g.store.GetPlayerPveState(uid)
	// t2：eventGroup 必须一起推。资源本通关/买次数后客户端靠
	// PveDataManager.lua:155-167 的整组替换更新章节卡片，缺这一段时
	// 关掉面板再打开才会变（实机表现为「打完还停在原来那一关」）。
	push := &pb.Pve_S2C_Push{
		AwakeningMateria:  g.store.BuildAwakeningMateria(uid),
		ClimbingTowers:    g.store.BuildClimbingTowers(uid),
		ColorTowerGroup:   g.store.BuildColorTowerGroup(uid),
		CatBallGroup:      g.store.BuildCatBallGroupPB(uid),
		EventGroup:        &pb.EventQuests{Chapters: g.store.BuildEventQuestGroups(uid)},
		CounterfeitCopies: g.store.BuildCounterfeitCopies(uid),
		// 异化航点（weeklyBoss）必须在场：客户端 PveDataManager.lua:169-171
		// 只在收到非空 weeklyBoss 时整块覆盖缓存，WeeklyCurrentIndex
		// (:297-320) 取「第一个 clear==false 的下标」定位当前关，
		// UIWeekBossCtrl.lua:169-177 又只在周刷新时刻才补拉 2005。
		// 缺这一段时：2003 结算虽然已经记账（清掉第 1 关并落盘），客户端
		// 缓存里 clear 仍全 false ⇒ 界面停在航点 1-1、2~5 仍上锁，实机就是
		// 「打完不推进」（2026-11-06 20:02:04 现场，见
		// docs/analysis/task7_waypoint_settle_20261106_200204_logs.txt）。
		//
		// 用无副作用的只读视图：2006 是状态同步通道，不能顺手把「本周刷新
		// 提示」记成已播报（那样玩家永远收不到那次提示），也不能为此落盘。
		WeeklyBoss:    g.store.BuildWeeklyBossView(uid),
		DarkAreaGroup: g.store.BuildDarkAreaGroup(uid),
	}
	body, err := proto.Marshal(push)
	if err != nil {
		log.Printf("[HTTP] appendPvePush marshal failed uid=%d: %v", uid, err)
		return
	}
	pushes.PushBodys = append(pushes.PushBodys, &pb.PushBody{
		Header:    proto.Int32(int32(pb.Cmd_PvePush)),
		BodyBytes: body,
	})
}

func (g *HTTPGateway) snapshotPlayerDelta(uid int32) PlayerDelta {
	out := PlayerDelta{Items: map[int32]int32{}}
	if g.store == nil || uid <= 0 {
		return out
	}
	if curr, ok := snapshotFullCurrency(g.store, uid); ok {
		out.Curr = curr
	}
	if items, ok := g.store.PlayerItemSnapshot(uid); ok {
		for _, it := range items {
			out.Items[it.ID] = it.Count
		}
	}
	out.ArmorGirls = g.store.ArmorGirlSignatures(uid)
	out.PlayerStat = g.store.PlayerStatMap(uid)
	out.EquipIDs = g.store.PlayerEquipIDSet(uid)
	out.SuperCatBallIDs = g.store.PlayerSuperCatBallIDSet(uid)
	out.Handbook = g.store.HandbookIDSet(uid)
	if fas, ico, frm, nms, bgs, ok := g.store.PlayerProfileUnlockSnapshot(uid); ok {
		out.Fashions, out.HeadIcons, out.HeadFrames, out.NameCards, out.CommanderBGs = fas, ico, frm, nms, bgs
	}
	if lv, cur, max, ok := g.store.PlayerLevelExpSnapshot(uid); ok {
		out.Level, out.CurExp, out.MaxExp = lv, cur, max
	}
	out.GuildBuffs = g.store.GuildBuffMapSnapshot(uid)
	return out
}

// homeOK 报告一段家园回包是否代表成功（errorCode = 1 号字段 == Err_Success）。
// t101：家园族 14003/14006/14012/14013/14019 的成功路径必须下发 10011 Delta，
// 失败路径只回错误码、不动玩家数据。
func homeOK(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	v, _, n := protowire.ConsumeTag(body)
	if n < 0 || v != 1 {
		return false
	}
	code, m := protowire.ConsumeVarint(body[n:])
	if m < 0 {
		return false
	}
	return int32(code) == int32(pb.Err_Success)
}

// appendPlayerDelta 把 before→now 的变化拼成一条 10011 追加推送。
//
// 货币走 CurrencyDelta（含体力 powerInfo），道具走 items=4 段：
// 客户端 ItemDataManager.SetItemFromPushData 要求 updateTime 严格递增，
// 因此道具侧直接取存档里的 UpdateTime（由 Store 侧统一发号）。
// appendSyncEquips 把 handler 侧 HandlerSync 里的装备条目补推成 10011。
//
// 为什么只补 Equips：HTTP 侧 appendPlayerDelta 只比较货币与道具（PlayerDelta，
// http_gateway.go:4156 只有 Curr + Items 两个字段），不会推 Equips。而 TCP 端
// 4016/4044/4045/4046 走的是 pushHandlerSync(tcp_server.go:652)，它把
// Currency/Items/Equips 三样一起推。HTTP 端若照抄会把货币与道具推两遍（delta 一
// 遍 + sync 一遍），客户端累加两次直接错账，所以这里只取 Equips 这一层，其余交给 delta。
// appendHandlerSync 把 HandlerSync 的 Currency/Items/Equips 合并成一条 10011。
// HTTP 通用 delta 只比较货币/道具；肉鸽 350005/350006 的 handler 直接返回 Sync，
// 没有 before/after 快照，故在 serveGroup39PvPMain 用本函数显式补推。
func (g *HTTPGateway) appendHandlerSync(pushes *pb.PushMsg2Client, uid int32, sync *handler.HandlerSync) {
	if pushes == nil || sync == nil || sync.Empty() {
		return
	}
	pc := buildPlayerChangeFromSync(g.store, uid, sync, nil)
	if pc == nil {
		return
	}
	payload, err := pb.MarshalPlayerChangeInfo(pc)
	if err != nil || len(payload) == 0 {
		log.Printf("[HTTP] skip 10011 handler sync uid=%d: %v", uid, err)
		return
	}
	pushes.PushBodys = append(pushes.PushBodys, &pb.PushBody{
		Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_PlayerChangeInfo)),
		BodyBytes: payload,
	})
}

func (g *HTTPGateway) appendSyncEquips(pushes *pb.PushMsg2Client, sync *handler.HandlerSync, tag string) {
	if pushes == nil || sync == nil || len(sync.Equips) == 0 {
		return
	}
	payload, err := pb.MarshalPlayerChangeInfo(&pb.PlayerChangeInfo{Equips: sync.Equips})
	if err != nil || len(payload) == 0 {
		log.Printf("[HTTP] skip 10011 equips push (%s): %v", tag, err)
		return
	}
	pushes.PushBodys = append(pushes.PushBodys, &pb.PushBody{
		Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_PlayerChangeInfo)),
		BodyBytes: payload,
	})
}

// armorGirlGUIDsInPushes 收集本帧已排队的 10011 里出现过的战姬 GUID。
// 用于避免「接口自己推一份 + 通用 delta 又推一份」的重复条目。
func armorGirlGUIDsInPushes(pushes *pb.PushMsg2Client) map[int32]bool {
	return msgSubIDsInPushes(pushes, 3)
}

func msgSubIDsInPushes(pushes *pb.PushMsg2Client, fieldNum int32) map[int32]bool {
	out := make(map[int32]bool)
	if pushes == nil {
		return out
	}
	for _, b := range pushes.GetPushBodys() {
		if b == nil || b.GetHeader() != int32(pb.CmdPlayerChangeInfo) {
			continue
		}
		f, err := pb.ParseFields(b.GetBodyBytes())
		if err != nil {
			continue
		}
		for _, raw := range f.Msgs(fieldNum) {
			sub, err := pb.ParseFields(raw)
			if err != nil {
				continue
			}
			if id := sub.Int32Or(1, 0); id > 0 {
				out[id] = true
			}
		}
	}
	return out
}

func diffAddedInt32s(before, after []int32) []int32 {
	if len(after) == 0 {
		return nil
	}
	prev := make(map[int32]bool, len(before))
	for _, v := range before {
		prev[v] = true
	}
	var added []int32
	for _, v := range after {
		if v > 0 && !prev[v] {
			added = append(added, v)
		}
	}
	return added
}

func diffAddedIDSet(before, after, alreadyQueued map[int32]bool) []int32 {
	if len(after) == 0 {
		return nil
	}
	var added []int32
	for id := range after {
		if id > 0 && !before[id] && !alreadyQueued[id] {
			added = append(added, id)
		}
	}
	sort.Slice(added, func(i, j int) bool { return added[i] < added[j] })
	return added
}

func (g *HTTPGateway) appendPlayerDelta(pushes *pb.PushMsg2Client, uid int32, before PlayerDelta) {
	if pushes == nil || g.store == nil || uid <= 0 {
		return
	}
	after := g.snapshotPlayerDelta(uid)

	pc := &pb.PlayerChangeInfo{Currency: CurrencyDelta(before.Curr, after.Curr)}
	for _, r := range pc.Currency {
		if r.DefID == pb.CoinStrength {
			if _, pt, ok := g.store.PowerSnapshot(uid); ok {
				pc.Power = game.BuildPowerInfo(after.Curr.Power, pt)
			}
			break
		}
	}
	// t228：等级/经验变化（2013 扫荡、剧情关结算、1004 任务领奖等）补 levelInfo，并成对补带 powerInfo。
	if after.Level != before.Level || after.CurExp != before.CurExp || after.MaxExp != before.MaxExp {
		if lv, cur, max, ok := g.store.PlayerLevelExpSnapshot(uid); ok {
			pc.LevelInfo = &pb.LevelExp{
				Level:  proto.Int32(lv),
				CurExp: proto.Int32(cur),
				MaxExp: proto.Int32(max),
			}
			if pc.Power == nil {
				if pwCur, pt, pok := g.store.PowerSnapshot(uid); pok {
					pc.Power = game.BuildPowerInfo(pwCur, pt)
				}
			}
		}
	}

	// 归零补发（F1）：PlayerItemSnapshot 会过滤 Count<=0 的条目，若只遍历
	// 操作后的快照，道具被扣到 0 时这一条增量就永远发不出去 —— 客户端背包
	// 会一直显示旧数量（handler/sync.go:122-131 的 TCP 通道早已按同样口径
	// 遍历 before∪after，这里补上同一份语义）。
	afterItems := map[int32]*model.PlayerItem{}
	if items, ok := g.store.PlayerItemSnapshot(uid); ok {
		for _, it := range items {
			if it == nil {
				continue
			}
			afterItems[it.ID] = it
		}
	}
	ids := make([]int32, 0, len(afterItems)+len(before.Items))
	for id := range afterItems {
		ids = append(ids, id)
	}
	for id := range before.Items {
		if _, ok := afterItems[id]; !ok {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		now := int32(0)
		updateTime := ""
		if it, ok := afterItems[id]; ok && it != nil {
			now = it.Count
			updateTime = it.UpdateTime
		}
		prev, hadPrev := before.Items[id]
		if !hadPrev {
			prev = 0
		}
		if now == prev {
			continue
		}
		if updateTime == "" {
			// 归零条目在快照里不存在，没有存档侧的 updateTime 可用：
			// 客户端要求严格递增，统一向 Store 发号。
			updateTime = pb.NextSyncUpdateTimeMS()
		}
		pc.Items = append(pc.Items, pb.PlayerChangeItem{
			ID:         id,
			Count:      now,
			UpdateTime: updateTime,
		})
	}

	// 战姬段（armorGirlInfo = field 3）：只推指纹变化的那些，且必须是完整快照
	// （客户端 ArmorGirlDataManager 直接整对象替换）。
	//
	// 去重（t29 契约：同一帧内 field3 条目数 == S2C 里 IsNew 的条数）：抽卡/掉落
	// 这类接口自己已经推了一份 armorGirlInfo，通用 delta 再推一次会让客户端把同一只
	// 战姬当成两条「新战姬」。本帧已排队的不再重复。
	queued := armorGirlGUIDsInPushes(pushes)
	for _, guid := range storage.ChangedArmorGirlGUIDs(before.ArmorGirls, after.ArmorGirls) {
		if queued[guid] {
			continue
		}
		if info, ok := g.store.ArmorGirlInfoByGUID(uid, guid); ok && info != nil {
			pc.ArmorGirls = append(pc.ArmorGirls, info)
		}
	}

	if newEquipIDs := diffAddedIDSet(before.EquipIDs, after.EquipIDs, msgSubIDsInPushes(pushes, 5)); len(newEquipIDs) > 0 {
		pc.Equips = append(pc.Equips, g.store.PlayerEquipsByIDs(uid, newEquipIDs)...)
	}
	if newSCBIDs := diffAddedIDSet(before.SuperCatBallIDs, after.SuperCatBallIDs, msgSubIDsInPushes(pushes, 24)); len(newSCBIDs) > 0 {
		pc.SuperCatBalls = append(pc.SuperCatBalls, game.SuperCatBallsToWire(g.store.PlayerSuperCatBallsByIDs(uid, newSCBIDs))...)
	}
	for _, fid := range diffAddedInt32s(before.Fashions, after.Fashions) {
		appendArmorGirlFashionDelta(pc, fid)
	}
	pc.HeadIcons = diffAddedInt32s(before.HeadIcons, after.HeadIcons)
	pc.HeadIconFrames = diffAddedInt32s(before.HeadFrames, after.HeadFrames)
	pc.NameCards = diffAddedInt32s(before.NameCards, after.NameCards)
	pc.CommanderBGs = diffAddedInt32s(before.CommanderBGs, after.CommanderBGs)

	alreadyHB := msgSubIDsInPushes(pushes, 18)
	for _, hb := range handler.DiffHandbookGroups(before.Handbook, after.Handbook) {
		if alreadyHB[hb.ID] {
			continue
		}
		pc.Handbook = append(pc.Handbook, hb)
	}

	statBytes := marshalPlayerStatDeltaBytes(before.PlayerStat, after.PlayerStat)
	var guildBytes []byte
	if before.TrackGuild && g.mGuildHandler != nil {
		afterGuild := g.mGuildHandler.SnapshotGuildPlayer(uid)
		if !before.GuildPlayer.Equal(afterGuild) {
			guildBytes = g.mGuildHandler.MarshalGuildPlayerChangeInfoFromSnapshot(afterGuild)
		}
	}

	if len(after.GuildBuffs) > 0 || len(before.GuildBuffs) > 0 {
		gbIDs := make([]int32, 0, len(after.GuildBuffs))
		seenGB := make(map[int32]bool, len(after.GuildBuffs)+len(before.GuildBuffs))
		for id := range after.GuildBuffs {
			seenGB[id] = true
			gbIDs = append(gbIDs, id)
		}
		for id := range before.GuildBuffs {
			if !seenGB[id] {
				gbIDs = append(gbIDs, id)
			}
		}
		sort.Slice(gbIDs, func(i, j int) bool { return gbIDs[i] < gbIDs[j] })
		for _, id := range gbIDs {
			if after.GuildBuffs[id] != before.GuildBuffs[id] {
				pc.GuildBuff = append(pc.GuildBuff, &pb.GuildBuff{
					BuffId:  proto.Int32(id),
					BuffNum: proto.Int32(after.GuildBuffs[id]),
				})
			}
		}
	}

	hasPCFields := len(pc.Currency) > 0 || len(pc.Items) > 0 || len(pc.ArmorGirls) > 0 ||
		len(pc.Equips) > 0 || len(pc.SuperCatBalls) > 0 || len(pc.ArmorGirlFashions) > 0 ||
		len(pc.HeadIcons) > 0 || len(pc.HeadIconFrames) > 0 ||
		len(pc.NameCards) > 0 || len(pc.CommanderBGs) > 0 ||
		len(pc.Handbook) > 0 || len(pc.GuildBuff) > 0 || pc.Power != nil || pc.LevelInfo != nil

	if !hasPCFields && len(statBytes) == 0 && len(guildBytes) == 0 {
		return
	}
	var pcBytes []byte
	if hasPCFields {
		var err error
		pcBytes, err = pb.MarshalPlayerChangeInfo(pc)
		if err != nil {
			log.Printf("[HTTP] 10011 增量编码失败 uid=%d: %v", uid, err)
			pcBytes = nil
		}
	}
	if len(statBytes) > 0 {
		pcBytes = append(pcBytes, statBytes...)
	}
	if len(guildBytes) > 0 {
		pcBytes = append(pcBytes, guildBytes...)
	}
	if len(pcBytes) == 0 {
		return
	}
	pushes.PushBodys = append(pushes.PushBodys, &pb.PushBody{
		Header:    proto.Int32(int32(pb.CmdPlayerChangeInfo)),
		BodyBytes: pcBytes,
	})
}

// marshalPlayerStatDeltaBytes 将 before -> after 上升的 maxStar 编码为 10011 PlayerStat 段字节。
func marshalPlayerStatDeltaBytes(before, after map[int32]int32) []byte {
	if len(after) == 0 {
		return nil
	}
	var changedStats []*pb.ArmorGirlStat
	for tid, star := range after {
		if star > before[tid] {
			changedStats = append(changedStats, &pb.ArmorGirlStat{
				TableId: proto.Int32(tid),
				MaxStar: proto.Int32(star),
			})
		}
	}
	if len(changedStats) == 0 {
		return nil
	}
	sort.Slice(changedStats, func(i, j int) bool { return changedStats[i].GetTableId() < changedStats[j].GetTableId() })
	raw, err := proto.Marshal(&pb.PlayerChangeInfo_S2C{
		PlayerStat: &pb.PlayerStat{ArmorGirlStat: changedStats},
	})
	if err != nil {
		log.Printf("[NET] 10011 PlayerStat 编码失败: %v", err)
		return nil
	}
	return raw
}
