package network

import (
	"errors"
	"fmt"
	"log"

	"google.golang.org/protobuf/proto"

	"server/combat"
	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

// 本文件由 tcp_cmd_section.go 机械切分而来（零语义变更），承载 MOH 终战恢复、地图事件应答游标与 CatBall 编队构建辅助函数。

// buildMOHFinalReportEnterSection 构造终战断线恢复的完整 6001 回包。
//
// 客户端即使看到 needSettle=true，仍会在 DataManager.HandleEnterSection 中
// 读取 info.squad、info.energy、offline.num 与 history[]。因此这里下发一份
// 完整但不可开战的收线上下文，并把连接锁在 enterRejected 状态。
func (s *TCPServer) buildMOHFinalReportEnterSection(
	uid int32,
	final *model.MOHFinalReport,
	flag int32,
	state *tcpConnState,
) (*pb.EnterSection_S2C, error) {
	if s == nil || s.store == nil || final == nil || state == nil {
		return nil, errors.New("nil MOH final recovery context")
	}
	frozen := &pb.OfflineSettleAccounts_S2C{}
	if err := proto.Unmarshal(final.RspBytes, frozen); err != nil {
		return nil, fmt.Errorf("unmarshal frozen MOH final report: %w", err)
	}
	if frozen.GetOfflineHistory() == nil || frozen.GetOfflineReport() == nil {
		return nil, errors.New("frozen MOH final report misses required offline fields")
	}
	sectionID := final.SectionID
	if got := frozen.GetOfflineReport().GetSectionId(); got != 0 && got != sectionID {
		return nil, fmt.Errorf("frozen MOH section=%d differs from report section=%d", got, sectionID)
	}
	battleType := final.BattleType
	if battleType == 0 {
		battleType = frozen.GetOfflineReport().GetType()
	}
	squadID := final.SquadID
	if squadID <= 0 {
		squadID = frozen.GetOfflineReport().GetSquadId()
	}
	if squadID <= 0 {
		squadID = 1
	}

	rejectionEnabled := config.GetConfigManager().RejectionAvailableForBattleType(battleType)
	var (
		snap  *combat.SquadInput
		squad *pb.BattleSquad
	)
	if trialIDs, isTrialSec := config.GetConfigManager().SectionTrialCustomIDs(sectionID); isTrialSec {
		snap, squad = buildSectionTrialSquad(uid, sectionID, trialIDs, rejectionEnabled)
	} else {
		snap, squad = game.BuildSquadSnapshotWithSquad(s.store, uid, sectionID, squadID, rejectionEnabled)
	}
	if squad == nil || len(squad.GetArmorGirls()) == 0 {
		return nil, errors.New("frozen MOH final report cannot rebuild the combat squad")
	}
	if squad != nil {
		if config.GetConfigManager().IsTrialSection(sectionID) || battleType == battleTypeTrail {
			squad.SupportType = proto.Int32(0)
			squad.SupportEnergy = proto.Int32(0)
		} else {
			prefType, prefEnergy := s.store.GetSupportPrefs(uid)
			squad.SupportType = proto.Int32(prefType)
			squad.SupportEnergy = proto.Int32(prefEnergy)
		}
	}

	history := frozen.GetHistory()
	if history == nil {
		history = []*pb.OfflineBattleHistory{}
	}
	offlineNum := final.OfflineNum
	if offlineNum <= 0 {
		offlineNum = int32(len(history) + 1)
	}
	wawe := int32(0)
	if len(history) > 0 {
		wawe = int32(len(history) - 1)
	}
	info := &pb.BattleSectionInfo{
		SectionId:    proto.Int32(sectionID),
		CurXy:        proto.Int32(0),
		Points:       []*pb.BattleEvtPoint{},
		Power:        proto.Int32(0),
		Squad:        squad,
		EventRewards: []*pb.BattleEventReward{},
		Store: &pb.BattleStore{
			Id:        proto.Int32(0),
			GoodsList: []*pb.BattleGoods{},
		},
		Xys:          []int32{},
		AgExp:        proto.Int32(0),
		Rewards:      []*pb.Reward{},
		HistoryXys:   []int32{},
		SaveEventIds: []int32{},
		Hinders:      []int32{},
		Wawe:         proto.Int32(wawe),
		AllWawe:      proto.Int32(int32(len(history))),
		Type:         proto.Int32(battleType),
		Auto:         proto.Bool(false),
		Config: buildStoreAutoConfig(s.store,
			squad,
			uid,
			autoSkillPreferForBattle(s.store, uid, battleType, squad.GetId()),
		),
		ReviveTimes: proto.Int32(0),
		Energy:      buildSectionSupportEnergyForSquad(s.store, uid, battleType, squadID, sectionID),
		// optional battleId 由服务端明确留空：客户端恢复后不得再发一场 6004。
		BattleId:   proto.String(""),
		InBattle:   proto.Bool(false),
		BonusTimes: proto.Int32(0),
	}

	state.uid = uid
	state.sectionID = sectionID
	state.battleType = battleType
	state.playSessionID = final.PlaySessionID
	state.squadSnap = snap
	state.squadPb = squad
	state.lastSectionInfo = info
	state.currentEventID = 0
	state.contentBattleID = ""
	state.contentFromConfig = false
	state.curXY = 0
	state.fightingBattleID = 0
	state.foughtBattles = nil
	state.enteredSection = false
	state.enterRejected = true

	mohType1, mohType2, mohType3 := final.Type1, final.Type2, final.Type3
	if battleType == battleTypeTimeMain {
		mohType1, mohType2, mohType3 = resolveTimeMainEnterTypes(sectionID, mohType1, mohType2, mohType3)
	}
	rsp := &pb.EnterSection_S2C{
		ErrorCode:     proto.Int32(int32(pb.Err_Success)),
		Info:          info,
		Flag:          proto.Int32(flag),
		HasMap:        proto.Bool(true),
		NeedSettle:    proto.Bool(true),
		Offline:       &pb.OfflineOption{Num: proto.Int32(offlineNum)},
		History:       history,
		PromotionId:   proto.Int32(frozen.GetPromotionId()),
		UsePowerItem:  proto.Bool(final.UsePowerItem),
		Power:         proto.Int32(0),
		RemainingTime: proto.Int32(0),
	}
	if mohType1 != 0 {
		rsp.Type1 = proto.Int32(mohType1)
	}
	if mohType2 != 0 {
		rsp.Type2 = proto.Int32(mohType2)
	}
	if mohType3 != 0 {
		rsp.Type3 = proto.Int32(mohType3)
	}
	return rsp, nil
}

const (
	// mapEventTypeExitInData 是 MapeventData_Xls.type 的"出口"取值。
	mapEventTypeExitInData int32 = 2

	mapEventAckWalkLimit = 64
)

// clearMapEventAckCursor 清空本连接当前地图的非战斗事件应答游标。
func clearMapEventAckCursor(state *tcpConnState) {
	if state == nil {
		return
	}
	state.mapEventAckCursorEventID = 0
	state.mapEventAckCursorBattleID = 0
}

// setMapEventAckCursor 记录本次 6003 已经应答的当前非战斗事件。
//
// 游标同时绑定当前 fightingBattleID。连续自动连战把 fightingBattleID 推到下一场
// 时，旧剧情游标自动失效，不会污染后续 COMBAT 之后的出口判定。
func setMapEventAckCursor(state *tcpConnState, eventID int32) {
	if state == nil || eventID <= 0 {
		return
	}
	state.mapEventAckCursorEventID = eventID
	state.mapEventAckCursorBattleID = state.fightingBattleID
}

// mapEventAckCursor 返回仍属于当前真实战斗前沿的非战斗事件游标。
func mapEventAckCursor(state *tcpConnState) int32 {
	if state == nil {
		return 0
	}
	eventID := state.mapEventAckCursorEventID
	if eventID <= 0 {
		return 0
	}
	if state.mapEventAckCursorBattleID != state.fightingBattleID {
		clearMapEventAckCursor(state)
		return 0
	}
	return eventID
}

// mapEventTypeAcknowledges6003 只包含 LocalInvokeEvent 中先发 6003 的当前事件。
func mapEventTypeAcknowledges6003(eventType int32) bool {
	switch eventType {
	case 1, // CHEST
		5,  // PLOT
		6,  // NPC
		11, // COMMUNICATION
		12, // NOVICEGUIDE
		14, // CLEAR_BLOCK
		16, // DOOR
		18: // CHANGESCENE
		return true
	default:
		return false
	}
}

// mapEventCombatAcknowledged 判断一个地图事件代表的 COMBAT 是否已由真实战斗链结清。
// 持久化 cleared 服务重连，本连接 settledBattles 证明刚发生的 6021，两者均来自真实
// 6004/6013/6019/6021 链路。6003 自身不会写入任一集合。
func mapEventCombatAcknowledged(
	state *tcpConnState,
	cfg *config.ConfigManager,
	cleared map[int32]bool,
	eventID int32,
) bool {
	if eventID == 0 {
		return false
	}
	if cleared[eventID] {
		return true
	}
	if state == nil || cfg == nil {
		return false
	}
	battleID, isCombat := cfg.BattleIDForMapEventResolved(eventID)
	return isCombat && battleID > 0 && state.isSettled(battleID)
}

// lastAcknowledgedMapCombatPoint 返回 evtGroup 顺序中最后一个真实已清战斗点。
func lastAcknowledgedMapCombatPoint(
	state *tcpConnState,
	cfg *config.ConfigManager,
	md *config.MapDataConfig,
	cleared map[int32]bool,
) int32 {
	if cfg == nil || md == nil {
		return 0
	}
	var last int32
	for _, point := range md.EvtGroup {
		battleID, isCombat := cfg.BattleIDForMapEventResolved(point.Event)
		if !isCombat || battleID <= 0 {
			continue
		}
		if mapEventCombatAcknowledged(state, cfg, cleared, point.Event) {
			last = point.Event
		}
	}
	return last
}

// mapEventAckStartingEvent 返回本次 6003 解释所依赖的上一个真实前沿。
func mapEventAckStartingEvent(
	state *tcpConnState,
	cfg *config.ConfigManager,
	md *config.MapDataConfig,
	cleared map[int32]bool,
) int32 {
	if state == nil {
		return 0
	}
	if cursor := mapEventAckCursor(state); cursor != 0 {
		return cursor
	}
	if state.currentEventID != 0 &&
		mapEventCombatAcknowledged(state, cfg, cleared, state.currentEventID) {
		return state.currentEventID
	}
	return lastAcknowledgedMapCombatPoint(state, cfg, md, cleared)
}

type mapEventAckLookup interface {
	GetMapEvent(int32) (*config.MapEventConfig, bool)
	BattleIDForMapEventResolved(int32) (int32, bool)
}

// nextMapEventForAck 沿 jumpId 找当前这次 6003 对应的客户端本地事件。
//
// 已由真实战斗结算证明完成的 COMBAT 会被跳过。遇到未清 COMBAT 立即返回该节点，
// 调用方回 0 并停在原地。非战斗节点只返回一个，由调用方决定是否写入连接游标。
func nextMapEventForAck(
	lookup mapEventAckLookup,
	startEventID int32,
	acknowledged func(int32) bool,
) (int32, *config.MapEventConfig, bool, bool) {
	if lookup == nil || startEventID == 0 {
		return 0, nil, false, false
	}
	current, ok := lookup.GetMapEvent(startEventID)
	if !ok || current == nil {
		return 0, nil, false, false
	}
	seen := map[int32]bool{startEventID: true}
	for steps := 0; steps < mapEventAckWalkLimit && current.JumpID > 0; steps++ {
		candidateID := current.JumpID
		if seen[candidateID] {
			return 0, nil, false, false
		}
		seen[candidateID] = true
		candidate, found := lookup.GetMapEvent(candidateID)
		if !found || candidate == nil {
			return 0, nil, false, false
		}
		if acknowledged != nil && acknowledged(candidateID) {
			current = candidate
			continue
		}
		battleID, isCombat := lookup.BattleIDForMapEventResolved(candidateID)
		if isCombat && battleID > 0 {
			return candidateID, candidate, true, true
		}
		return candidateID, candidate, false, true
	}
	return 0, nil, false, false
}

func allMapCombatCleared(
	cfg *config.ConfigManager,
	md *config.MapDataConfig,
	cleared map[int32]bool,
) bool {
	if cfg == nil || md == nil {
		return false
	}
	for _, point := range md.EvtGroup {
		battleID, isCombat := cfg.BattleIDForMapEventResolved(point.Event)
		if !isCombat || battleID <= 0 {
			continue
		}
		if !cleared[point.Event] {
			return false
		}
	}
	return true
}

// mapEventExitType 解释一次 6003 对应的客户端本地事件，并返回 eventType。
//
// 普通地图按客户端本地事件粒度推进：PLOT/NPC/宝箱等非战斗节点本次回 0 并写入
// 连接游标，下一次 6003 才允许看到它的 jumpId 后续。COMBAT 只能由真实战斗链路
// 结清，遇到未清 COMBAT 时游标停在原地。代理作战的 skipStory==1 仍走既有精确
// 会话快进分支，且继续受全部 COMBAT 已清和当前事件已清闸门约束。
func (s *TCPServer) mapEventExitType(state *tcpConnState) int32 {
	if s == nil || state == nil || s.store == nil {
		return 0
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return 0
	}
	if state.sectionID == 0 || state.sectionID == prologueSectionID {
		// 序章（16000000）走 Transmit_S2C 转场，出口判定保持旧行为：只认坐标。
		if md, ok := cfg.GetMapData(state.sectionID); ok && md != nil {
			for _, xy := range md.MapExit {
				if xy == state.curXY {
					log.Printf("[TCP] MapEvent at map exit xy=%d -> MapEvent_S2C eventType=EXIT", state.curXY)
					clearMapEventAckCursor(state)
					return mapEventTypeExitInData
				}
			}
		}
		return 0
	}
	md, ok := cfg.GetMapData(state.sectionID)
	if !ok || md == nil {
		return 0
	}

	// 坐标命中兼容路径保留既有行为。
	for _, xy := range md.MapExit {
		if xy == state.curXY {
			log.Printf("[TCP] MapEvent at map exit xy=%d -> MapEvent_S2C eventType=EXIT", state.curXY)
			clearMapEventAckCursor(state)
			return mapEventTypeExitInData
		}
	}

	cleared := s.clearedMapEventSet(state)
	allCombatCleared := allMapCombatCleared(cfg, md, cleared)
	proxyStorySkip := s.mapEventProxyActiveForStorySkip(state)
	if proxyStorySkip {
		// 既有代理精确闸门不可放宽。全部 COMBAT 已清且刚结束事件已清后，
		// 才允许客户端用 skipStory==1 快进到 EXIT。
		if !allCombatCleared || state.currentEventID == 0 ||
			!cleared[state.currentEventID] {
			return 0
		}
		proxyNext := clientNextMapEventID(cfg, cleared, state.currentEventID, true)
		if proxyCfg, found := cfg.GetMapEvent(proxyNext); found &&
			proxyCfg != nil && proxyCfg.Type == mapEventTypeExitInData {
			log.Printf("[TCP] MapEvent 代理剧情出口判定：section=%d curXY=%d 已结束事件=%d playSession=%s -> 下一事件=%d(type=2 出口) => eventType=EXIT",
				state.sectionID, state.curXY, state.currentEventID,
				state.playSessionID, proxyNext)
			clearMapEventAckCursor(state)
			return mapEventTypeExitInData
		}
	}

	startEventID := mapEventAckStartingEvent(state, cfg, md, cleared)
	if startEventID == 0 {
		return 0
	}
	nextEventID, nextCfg, isCombat, found := nextMapEventForAck(
		cfg,
		startEventID,
		func(eventID int32) bool {
			return mapEventCombatAcknowledged(state, cfg, cleared, eventID)
		},
	)
	if !found || nextCfg == nil {
		return 0
	}
	if isCombat {
		log.Printf("[TCP] MapEvent 普通链停在未清 COMBAT：section=%d curXY=%d start=%d next=%d => eventType=0",
			state.sectionID, state.curXY, startEventID, nextEventID)
		return 0
	}
	if nextCfg.Type == mapEventTypeExitInData {
		if !allCombatCleared {
			return 0
		}
		log.Printf("[TCP] MapEvent 普通链到达 EXIT：section=%d curXY=%d start=%d next=%d 全部 COMBAT 已清 => eventType=EXIT",
			state.sectionID, state.curXY, startEventID, nextEventID)
		clearMapEventAckCursor(state)
		return mapEventTypeExitInData
	}
	if mapEventTypeAcknowledges6003(nextCfg.Type) {
		setMapEventAckCursor(state, nextEventID)
		log.Printf("[TCP] MapEvent 普通非战斗事件应答：section=%d curXY=%d start=%d current=%d(type=%d) => eventType=0，连接游标已推进",
			state.sectionID, state.curXY, startEventID, nextEventID, nextCfg.Type)
	}
	return 0
}

// mapEventProxyActiveForStorySkip 报告客户端当前的代理作战设置是否可以在
// CreateNextEventWithCoord 中跨过 skipStory==1。服务端只复用同一真实会话，
// 不持久化剧情状态，也不把普通地图事件视为已完成。
func (s *TCPServer) mapEventProxyActiveForStorySkip(state *tcpConnState) bool {
	if s == nil || s.store == nil || state == nil || state.uid == 0 ||
		state.sectionID == 0 || state.sectionID == prologueSectionID {
		return false
	}
	// 上一游玩实例的人工停单回执优先于新会话。旧连接即使碰到同关新 MOH，
	// 也必须留在手动接管路径。
	if s.store.MOHManualStopBlocks(state.uid, state.playSessionID) {
		return false
	}
	if !s.store.IsMOHSessionActiveForSection(state.uid, state.sectionID) {
		return false
	}
	if state.playSessionID == "" {
		// 新连接在 6013 前没有可证明属于当前 MOH 的实例身份。6001 也不从
		// 存档恢复该身份，因此不能仅凭同 section 放开旧连接或重连后的尾链。
		return false
	}
	active, ok := s.store.GetActiveBattleSessionByUID(state.uid)
	if !ok || active == nil {
		return false
	}
	return active.SectionID == state.sectionID && active.SessionID == state.playSessionID
}

// clearedMapEventSet 取本连接本图"已清事件"集合（持久化在 store，t15）。
//
// 与客户端 MapDataManager.isRealTrigger 同源语义：服务端 6021 收口时
// 会 RecordSectionClearedEvent（tcp_cmd_battle.go 收口段），6001 显式进图时清空。
func (s *TCPServer) clearedMapEventSet(state *tcpConnState) map[int32]bool {
	out := make(map[int32]bool, 4)
	if s == nil || s.store == nil || state == nil || state.sectionID == 0 {
		return out
	}
	for _, ev := range s.store.SectionClearedEvents(state.uid, state.sectionID) {
		out[ev] = true
	}
	return out
}

// clientNextMapEventID 复刻客户端 MapEventControl.CreateNextEventWithCoord
// （work/effective_lua/MapEventControl.lua:279-303）的推进口径：
//
//	local _eventConfig = config(刚结束的事件)
//	while _eventConfig.jumpId > 0 do
//	    if 已触发过(jumpId) or (代理 active and jumpConfig.skipStory == 1) then
//	        _eventConfig = jumpConfig
//	    else break end
//	end
//	m_CurEvent = {xy = curXY, eventId = _eventConfig.jumpId}   -- 注意: 取 jumpId
//
// 最后一行是原版实现的自有口径（循环体推进了 _eventConfig 之后仍然取它的
// jumpId），这里**照抄**：链已经走完时返回 0（客户端也就不再触发任何事件）。
// 只加了一个 visited 集合防止配表 jumpId 成环（客户端自己也有 _defDict 防环）。
//
// allowProxyStorySkip 只能由 mapEventExitType 在所有既有清场闸门通过后，
// 根据真实会话身份传 true。
func clientNextMapEventID(
	cfg *config.ConfigManager,
	cleared map[int32]bool,
	eventID int32,
	allowProxyStorySkip bool,
) int32 {
	if cfg == nil || eventID == 0 {
		return 0
	}
	ec, ok := cfg.GetMapEvent(eventID)
	if !ok || ec == nil {
		return 0
	}
	seen := make(map[int32]bool, 4)
	for i := 0; i < 8 && ec != nil && ec.JumpID > 0; i++ {
		if seen[ec.JumpID] {
			break
		}
		seen[ec.JumpID] = true
		nextCfg, ok := cfg.GetMapEvent(ec.JumpID)
		if !ok || nextCfg == nil {
			break
		}
		if !cleared[ec.JumpID] && !(allowProxyStorySkip && nextCfg.SkipStory == 1) {
			break
		}
		ec = nextCfg
	}
	if ec == nil {
		return 0
	}
	return ec.JumpID
}
func isMainlineStoryMapSection(cfg *config.ConfigManager, sectionID int32) bool {
	if cfg == nil || sectionID == 0 || sectionID == prologueSectionID {
		return false
	}
	sec, ok := cfg.GetSection(sectionID)
	if !ok || sec == nil || sec.SectionType != 1 {
		return false
	}
	ch, ok := cfg.GetChapter(sec.Chapter)
	return ok && ch != nil && (ch.Type == 1 || ch.Type == 2)
}

func mapPointForResolvedEvent(cfg *config.ConfigManager, sectionID, targetEventID int32) (int32, bool) {
	if pt, ok := mapPointForEvent(cfg, sectionID, targetEventID); ok {
		return pt, true
	}
	if cfg == nil || sectionID == 0 || targetEventID == 0 {
		return 0, false
	}
	mapCfg, ok := cfg.GetMapData(sectionID)
	if !ok || mapCfg == nil {
		return 0, false
	}
	for _, pt := range mapCfg.EvtGroup {
		cur := pt.Event
		for step := 0; step < 32 && cur > 0; step++ {
			if cur == targetEventID {
				return pt.Point, true
			}
			ev, okEv := cfg.GetMapEvent(cur)
			if !okEv || ev == nil || ev.JumpID <= 0 || ev.JumpID == cur {
				break
			}
			cur = ev.JumpID
		}
	}
	return 0, false
}

func sameMapPointForEvents(cfg *config.ConfigManager, sectionID, evA, evB int32) bool {
	ptA, okA := mapPointForResolvedEvent(cfg, sectionID, evA)
	ptB, okB := mapPointForResolvedEvent(cfg, sectionID, evB)
	return okA && okB && ptA == ptB
}

func catballAttrFromLast(last []*pb.PropVal, enum int32) int32 {
	for _, p := range last {
		if p != nil && p.GetPropEnum() == enum {
			return p.GetValue()
		}
	}
	return 0
}

// buildCatballSquadFromSpecs 把猫球难题的预设阵容/敌方阵容规格装配成 combat.SquadInput 与 pb.BattleSquad。
func buildCatballSquadFromSpecs(uid int32, side combat.UnitSide, specs []*storage.CatBallBattleUnitSpec, rejectionEnabled bool) (*combat.SquadInput, *pb.BattleSquad) {
	if len(specs) == 0 {
		return nil, nil
	}
	cfgMgr := config.GetConfigManager()
	units := make([]*combat.SquadUnitInput, 0, len(specs))
	bags := make([]*pb.BattleArmorGirl, 0, len(specs))

	for idx, spec := range specs {
		if spec == nil || spec.AgInfo == nil || spec.AgInfo.GetTableId() == 0 {
			continue
		}
		base := spec.AgInfo
		tableID := base.GetTableId()
		pos := spec.Position
		if pos <= 0 {
			pos = int32(idx + 1)
		}
		lv := int32(60)
		if base.GetLevelExp() != nil && base.GetLevelExp().GetLevel() > 0 {
			lv = base.GetLevelExp().GetLevel()
		}
		rank := base.GetRank()
		last := base.GetLastAttrs()

		hp := catballAttrFromLast(last, 3)
		if hp <= 0 {
			hp = 1
		}
		atk := catballAttrFromLast(last, 1)
		def := catballAttrFromLast(last, 2)
		spd := catballAttrFromLast(last, 4)
		crit := catballAttrFromLast(last, 5)
		cmul := catballAttrFromLast(last, 6)
		acc := catballAttrFromLast(last, 7)
		res := catballAttrFromLast(last, 8)
		appVal := catballAttrFromLast(last, 9)
		ctrVal := catballAttrFromLast(last, 10)
		remould := catballAttrFromLast(last, 9999)

		var agCfg *config.ArmorGirlConfig
		if cfgMgr != nil {
			agCfg, _ = cfgMgr.GetArmorGirl(tableID)
		}
		showAG := base.GetFashionId()
		if showAG == 0 && agCfg != nil {
			showAG = agCfg.ShowAG
		}
		cpInit := int32(0)
		if agCfg != nil && agCfg.BaseCP > 0 {
			cpInit = agCfg.CP
			if cpInit < 0 {
				cpInit = 0
			} else if cpInit > agCfg.BaseCP {
				cpInit = agCfg.BaseCP
			}
		}

		ovIDs := make([]int32, 0, len(base.GetSkills()))
		skLevels := make([]int32, 0, len(base.GetSkills()))
		for _, sk := range base.GetSkills() {
			if sk == nil {
				continue
			}
			skLv := sk.GetLevel()
			if skLv <= 0 {
				skLv = 1
			}
			ovIDs = append(ovIDs, sk.GetId())
			skLevels = append(skLevels, skLv)
		}
		skillsMap := combat.BuildAGSkillsFromIDs(ovIDs, skLevels)
		if len(skillsMap) == 0 {
			skillsMap = combat.BuildAGSkills(tableID, skLevels)
		}
		weaponVersions := game.WeaponSkillVersion(tableID, spec.Weapon)
		if len(weaponVersions) > 0 {
			for slot, afterOv := range weaponVersions {
				skLv := int32(1)
				if old, ok := skillsMap[slot]; ok && old != nil && old.SkillLevel > 0 {
					skLv = old.SkillLevel
				}
				if ver := combat.SkillForOverview(afterOv, skLv); ver != nil {
					ver.Index = slot
					skillsMap[slot] = ver
				}
			}
		}

		skillListPb := make([]*pb.SkillInfoDataBag, 0, len(base.GetSkills()))
		for i, sk := range base.GetSkills() {
			if sk == nil {
				continue
			}
			slot := int32(i + 1)
			skOv := sk.GetId()
			if afterOv, ok := weaponVersions[slot]; ok && afterOv > 0 {
				skOv = afterOv
			}
			skLv := sk.GetLevel()
			if skLv <= 0 {
				skLv = 1
			}
			var sumID int32
			if csk, ok := skillsMap[slot]; ok && csk != nil {
				sumID = csk.SumID
				if csk.SkillLevel > 0 {
					skLv = csk.SkillLevel
				}
			}
			skillListPb = append(skillListPb, &pb.SkillInfoDataBag{
				Side:      proto.String(string(side)),
				Pos:       proto.Int32(slot),
				Skillovid: proto.Int32(skOv),
				Cd:        proto.Int32(0),
				Skilllv:   proto.Int32(skLv),
				Sumid:     proto.Int32(sumID),
			})
		}

		weary := combat.WearyInitial(remould, rejectionEnabled)
		combatUnit := &pb.CombatUnitDataBag{
			Side:       proto.String(string(side)),
			Id:         proto.Int32(tableID),
			Showid:     proto.Int32(showAG),
			Pos:        proto.Int32(pos),
			Hp:         proto.Int32(hp),
			Maxhp:      proto.Int32(hp),
			Cp:         proto.Int32(cpInit),
			Shield:     proto.Int32(0),
			Proceeding: proto.Float32(0),
			Skilllist:  skillListPb,
			Level:      proto.Int32(lv),
			Isag:       proto.Bool(true),
			Iselite:    proto.Bool(false),
			Mask:       proto.Int32(0),
			Weary:      proto.Int32(weary),
			Life:       proto.Int32(1),
		}
		bags = append(bags, &pb.BattleArmorGirl{
			Base:     base,
			Ag:       combatUnit,
			Act:      proto.Int32(atk),
			Def:      proto.Int32(def),
			Position: proto.Int32(pos),
			IsDied:   proto.Bool(false),
		})

		awakeLevel := spec.AwakeLevel
		if awakeLevel <= 0 && base != nil {
			awakeLevel = base.GetAwakeLevel()
		}
		rankAura := game.RankAuraSpecs(tableID, rank)
		if awakeAura := game.AwakeAuraSpecs(tableID, awakeLevel); len(awakeAura) > 0 {
			rankAura = append(rankAura, awakeAura...)
		}
		u := &combat.SquadUnitInput{
			Position:    pos,
			GUID:        base.GetId(),
			TableID:     tableID,
			ShowID:      showAG,
			Level:       lv,
			Rank:        rank,
			HP:          hp,
			MaxHP:       hp,
			Atk:         atk,
			Def:         def,
			Speed:       spd,
			Crit:        crit,
			CritMul:     cmul,
			Acc:         acc,
			Res:         res,
			Append:      appVal,
			AppendKnown: true,
			Counter:     ctrVal,
			SuitBuffs:   spec.SuitBuffs,
			Remould:     remould,
			Weary:       weary,
			Skills:      skillsMap,
			RankAura:    rankAura,
		}
		if spec.CatBall != nil && spec.CatBall.TableID > 0 {
			u.SuperCatBallID = spec.CatBall.TableID
			u.SuperCatSkillLv = config.CalcSuperCatSkillLevel(spec.CatBall.Enhanced)
		}
		if wid, tier, ok := game.WeaponTier(tableID, spec.Weapon); ok {
			u.WeaponID = wid
			u.WeaponTier = int32(tier)
		}
		if base.GetFavorTime() != 0 {
			u.OathRippleIDs = game.FavorRemouldActiveTableIDsFromPB(base.GetFavorRemouldAttrs())
		}
		units = append(units, u)
	}
	if len(units) == 0 {
		return nil, nil
	}
	// 猫球难题（battleType=19）不绑定玩家普通编队：Id 必须为 0（对齐 GVG，见 game/squad.go:610-652）。
	// 若发 Id=1，客户端 UIAutoCombatCtrl.initData（work/device_lua_all/UIAutoCombatCtrl.lua:232-240,288-299）
	// 会按 FormationDataManager.GetItem(1) 取普通 1 号编队，绕过 :235-236 提前返回，
	// 并在 :288-299 找不到猫球出战战姬导致 AgData 为 nil 崩溃，进而跳过 InitAgIcon 引发 6014 RefreshData 连锁崩溃。
	return &combat.SquadInput{Side: side, Units: units}, &pb.BattleSquad{
		Id:            proto.Int32(0),
		ArmorGirls:    bags,
		SupportType:   proto.Int32(0),
		SupportEnergy: proto.Int32(0),
	}
}
