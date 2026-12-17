package handler

import (
	"errors"
	"fmt"
	"log"
	"time"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

// enableSectionExpansion 控制 2008/2003 是否把「配表里的全部未隐藏关卡」
// 补进 info.Sections。
//
// 默认 false（最小回退）：只下发存档进度关卡，避免载荷从 594B 膨胀到
// 5944B 并污染客户端章节 open/lastSectionId 逻辑。
const enableSectionExpansion = false

var (
	// ErrSettleWinNotVerified 表示客户端显式声称胜利（IsWin=true）但服务端胜利账本
	// 未命中该关终战 battleID（无胜场或仅赢了前序波次/非终战），拒绝发奖结算。
	ErrSettleWinNotVerified = errors.New("settle accounts win not verified by server battle ledger")
	// ErrSettleSectionMismatch 表示客户端显式传入的 sectionId 与当前活跃战斗会话关卡不符，
	// 防止串关借用他关会话类型或绕过同关收据幂等刷奖。
	ErrSettleSectionMismatch = errors.New("settle accounts section mismatch with active battle session")

	pvePublicBattleEndpointForUID   = config.PublicBattleEndpointForUID
	pveCreateBattleSessionForChoice = func(s *storage.Store, uid, sectionID, squadID, battleType int32, host string, port int32, acceptedMultipleReward ...int32) *model.BattleSession {
		if s == nil {
			return nil
		}
		return s.CreateBattleSessionForChoice(uid, sectionID, squadID, battleType, host, port, acceptedMultipleReward...)
	}
)

// PveHandler handles PVE stages, battles, chests and sweeps
type PveHandler struct {
	store *storage.Store
}

// NewPveHandler creates a new PveHandler
func NewPveHandler(store *storage.Store) *PveHandler {
	return &PveHandler{store: store}
}

// HandlePve (MsgID: 2005) - Return PVE subsystem mirror with 100% deep nil-safety
func (h *PveHandler) HandlePve(uid int32, req *pb.Pve) (*pb.Pve_S2C, error) {
	pve := h.store.GetPlayerPveState(uid)
	if pve == nil {
		log.Printf("[PVE] Initializing default PVE state for uid %d", uid)
	}

	resp := &pb.Pve_S2C{
		ErrorCode:   proto.Int32(int32(pb.Err_Success)), // 9 (Success)
		BranchStory: &pb.BranchStory{},
		// 觉醒材料：真源表缺失（见文件下部 awakenMateriaSkeleton 的证据注释），
		// 只下发配表 id 列给出的 3 个组骨架，成员保留已核实的首个真实 id。
		// 旧实现只发 group 1，客户端 UIAwakenCtrl.lua:258 对
		// AwakenChapter(bigchapterid).materia 无 nil 守卫，打开「属性2/属性3」
		// 材料页必崩。
		AwakeningMateria: h.store.BuildAwakeningMateria(uid),
		// 热熔裂缝：按 SpiregroupData[2].leves（102 层）与存档进度真实装配。
		// 旧实现写死单层 {1001,false,1,false} + Time=0，客户端 UITowerCtrl.Start
		// 因 Towertime()==0 显示测试文案，且塔面只有 1 层可点。
		ClimbingTowers: h.store.BuildClimbingTowers(uid),
		// 目标歼灭（讨伐）：按存档进度真实装配（t231）。
		// 下发形态 = 「已通关的连续前缀 + 当前这一关」，每条 clear 与存档
		// PlayerPveState.Counterfeits 一一对应：客户端
		// client_dump/lua/Data/PveDataManager.lua:488-521 直接读成员 .clear，
		// client_dump/lua/UI/UICrusade/UICrusadeCtrl.lua:151/477 用
		// #serverData.counterfeit 当「解锁到第几阶」，成员多一条/少一条都会错位。
		// 旧实现发的是 t9 骨架（每组写死 1 条、clear 恒 false），于是无论打多少遍
		// 客户端都显示「第一阶段可打、第二阶段起上锁」，通关也不留痕。
		CounterfeitCopies: h.store.BuildCounterfeitCopies(uid),
		// 区域探索：MazegroupData_Xls 只有 2 行有损导出（leves 被截断），
		// MazeData_Xls 6 行且无 server 副本 ⇒ 不下发任何迷宫组（fail-closed）。
		// 客户端对此安全：UIMazeChapterCtrl.lua:151-176 ShowCell 用
		// #m_AllMazeData.mazaGroup 控制循环，空表只是让 2 个格子的 lock 图标
		// 保持锁定态，不会 nil 崩，也不会伪造任何「已解锁/已通关」状态。
		RegionalExploration: h.store.BuildRegionalExploration(uid),
		// eventGroup.chapters 是「日常作战 / 资源」页签的数据源：
		// 客户端 UICopyMainCtrl.lua:860/892/923/950 对 EventChapter(4..7) 是
		// 无守卫调用（.remainingTime），空数组时整块列表空白、点开页签必 nil 索引。
		EventGroup: &pb.EventQuests{
			Chapters: h.buildEventGroupChapters(uid),
		},
		// 世界BOSS：WeeklybossgroupData/WeeklybossData 同样只有有损客户端导出
		// （15 组 / 100 行），且「本周是哪一组」属于运营数据，工作区内无真源，
		// 因此不发任何关卡（fail-closed，不伪造关卡与奖励）。
		// 但 id 必须是配表里真实存在的组 key：Systemconfig 99900200.data1==1
		// 时主城「世界BOSS」页签可见（UICopyMainCtrl.lua:354），点开走
		// UIWeekBossCtrl.lua:84 group=WeeklybossgroupData.GetExcelData(id)，
		// id=0 时 group 为 nil，:144 group.audioId 直接崩。取 1 与客户端自身的
		// 兜底一致（UICopyMainCtrl.lua:989 wb and wb.id or 1），且 1 是配表
		// 真实存在的组（WeeklybossgroupData_Xls id 1..15）。
		//
		// t244：Time 不能发 0。客户端把它当周 BOSS 刷新计时器
		// （UICopyMainCtrl.lua:288 m_nextRefreshTime_weeklyBoss，:186
		// Now() >= time 就 SendMsg_GetPveData），0 会恒真 ⇒ 每秒一次 2005，
		// 而 RequestCenter.WriteBuffer 默认 _dialog=true ⇒ 每秒弹「通讯中…」。
		// 发真实的「下周一 05:00」后客户端只在到点时刷新一次。
		//
		// t12 起不再发空骨架：BuildWeeklyBoss 按 WeeklybossgroupData/Data/
		// recommendData 三张真源表（server/data/config/Weeklyboss*_Xls.json，
		// 由 client_dump/lua/Game/Excel/*_Xls.lua 完整转换）真实装配本周一组，
		// 含 waypointLevel（id/clear + 注入的 buffId/buffTarget/lId）与
		// ≥3 条 recommendAG（agId + 注入的 buffId）。
		//
		// 配表缺失（部署故障）时 BuildWeeklyBoss 回 nil：此时**必须**退回
		// 非空骨架 —— weeklyBoss 是 opt 字段，nil 会被整体省略，客户端
		// PveDataManager.lua:169-170 只在不为空时覆盖，保留旧值即安全；
		// 但 Systemconfig 99900200.data1==1 时主城「世界BOSS」页签可见
		// （UICopyMainCtrl.lua:354），点开 UIWeekBossCtrl.lua:84 用 id 查
		// WeeklybossgroupData_Xls，id 必须是真实存在的组号（配表 1..15），
		// 少于 1 会让 group=nil 并在 :143 group.audioId 崩。
		WeeklyBoss: h.buildWeeklyBossPayload(uid),
		// 压制暗区：DarkareagroupData_Xls 全表只有 1 组 8 层（battleId
		// 28810001..28810008），旧实现恒发空数组 ⇒ 即使 FunctionOpen 36 放行，
		// 客户端 UICopyMainCtrl.lua:78-82 的 #PveDataManager.darkAreaGroupData()==1
		// 也对 nil/空表取长度崩。state 只发 0（未通关）/2（已通关），
		// 且保证至少一层为 0（见 storage.BuildDarkAreaGroup 的地雷 B 守护）。
		DarkAreaGroup: h.store.BuildDarkAreaGroup(uid),
		// 属性塔 / 猫球争霸：SpiregroupData 里 spireType=2、difficulty=1 的
		// 普通组（1001/1002/1003），每层带 0=锁定/1=可挑战/2=已通关 状态。
		ColorTowerGroup: h.store.BuildColorTowerGroup(uid),
		// 猫球难题：curProblemId 必须存在，否则客户端
		// PveDataManager.lua:204-208 会把整块 catBallGroup 丢弃，
		// 日常作战页 UICopyMainCtrl.InitCatBallProblem 直接 SetActive(false) 隐藏入口。
		CatBallGroup:     h.store.BuildCatBallGroupPB(uid),
		MultiRewardTimes: proto.Int32(0),
	}

	return resp, nil
}

// HandleChoiceSection (MsgID: 2002) - Validate section, allocate BattleSession, return battle host/port
func (h *PveHandler) HandleChoiceSection(uid int32, req *pb.ChoiceSection) (*pb.ChoiceSection_S2C, error) {
	return h.handleChoiceSectionAt(uid, req, time.Now().Unix())
}

// cstBusinessWeekday 返回以北京时间 05:00 为日切线的星期几（1=周一…7=周日），
// 严格对齐客户端 TimeCenter.Week()（work/device_lua_all/TimeCenter.lua:128-140）。
func cstBusinessWeekday(now int64) int32 {
	t := config.UnixCST(now).Add(-5 * time.Hour)
	w := int32(t.Weekday())
	if w == 0 {
		return 7
	}
	return w
}

// validateSpireEntryAt 校验热熔裂缝 / 三色塔（bType=5）的开放状态、周开放日（unlockDay）与三色塔每日次数（Times）。
func validateSpireEntryAt(store *storage.Store, cfg *config.ConfigManager, uid, sectionID int32, now int64) int32 {
	if cfg == nil || sectionID <= 0 {
		return 0
	}
	spireCfg, ok := cfg.GetSpireData(sectionID)
	if !ok || spireCfg == nil {
		return 0
	}
	grp, gok := cfg.GetSpireGroup(spireCfg.Group)
	if !gok || grp == nil {
		return 0
	}
	if grp.SpireType != config.SpireTypeThreeColor && grp.FloorLimit <= 0 {
		return 0
	}
	if grp.Open == 0 {
		return int32(pb.ErrorEnum_ErrorEnum_NotOpenTime)
	}
	if len(grp.UnlockDay) > 0 {
		weekday := cstBusinessWeekday(now)
		openToday := false
		for _, d := range grp.UnlockDay {
			if d == weekday {
				openToday = true
				break
			}
		}
		if !openToday {
			return int32(pb.ErrorEnum_ErrorEnum_NotOpenTime)
		}
	}
	if grp.FloorLimit > 0 && store != nil {
		store.EnsureT5PveAt(uid, now)
		pve := store.PeekPlayerPveState(uid)
		var tw *model.PlayerThreeColorTower
		if pve != nil && pve.ThreeColorTowers != nil {
			tw = pve.ThreeColorTowers[grp.ID]
		}
		if tw == nil || tw.Times <= 0 {
			return int32(pb.ErrorEnum_ErrorEnum_InsufficientTimes)
		}
	}
	return 0
}

// validateSpireStimulantCost 校验热熔裂缝刺激剂档位（ChoiceSection.power）并返回所需金币（SpireData.strengthenCost[power-1]）。
func validateSpireStimulantCost(cfg *config.ConfigManager, sectionID, power int32) (int32, int32) {
	if power < 0 {
		return 0, int32(pb.Err_ParamError)
	}
	if power == 0 {
		return 0, 0
	}
	if cfg == nil {
		return 0, int32(pb.Err_ParamError)
	}
	spireCfg, ok := cfg.GetSpireData(sectionID)
	if !ok || spireCfg == nil || int(power) > len(spireCfg.StrengthenCost) {
		return 0, int32(pb.Err_ParamError)
	}
	cost := spireCfg.StrengthenCost[power-1]
	if cost < 0 {
		return 0, int32(pb.Err_ParamError)
	}
	return cost, 0
}

func (h *PveHandler) handleChoiceSectionAt(uid int32, req *pb.ChoiceSection, now int64) (*pb.ChoiceSection_S2C, error) {
	sectionID := req.GetSectionId()
	squadID := req.GetSquadId()
	bType := req.GetType()
	type1 := req.GetType1()
	type2 := req.GetType2()
	type3 := req.GetType3()

	rejectChoice := func(errCode int32) (*pb.ChoiceSection_S2C, error) {
		if h.store != nil && req.GetIsOfflineBattle() {
			h.store.AbortPendingMOHOnChoiceReject(uid, req.IsOfflineBattle)
		}
		return &pb.ChoiceSection_S2C{
			ErrorCode: proto.Int32(errCode),
			SectionId: proto.Int32(sectionID),
		}, nil
	}
	if sectionID == 0 || (sectionID < 0 && bType != 6) {
		log.Printf("[PVE] 2002 rejected: uid=%d invalid sectionId=%d bType=%d", uid, sectionID, bType)
		return rejectChoice(int32(pb.Err_ParamError))
	}

	cfg := config.GetConfigManager()
	isNonActivityType := bType == storage.WeeklyBossBattleType || bType == 2 || bType == 3 || bType == 4 || bType == storage.BattleTypeSpire || bType == 6 || bType == 7 || bType == 12 || bType == 13 || bType == 15 || bType == 19 || bType == 20
	var actMeta *config.ActivitySectionMeta
	var hasActMeta bool
	if cfg != nil && !isNonActivityType {
		actMeta, hasActMeta = cfg.ResolveActivitySectionMeta(sectionID, type2)
	}
	reqType1 := type1
	isActivity := bType == 9 || (hasActMeta && actMeta != nil && actMeta.SourceTable != "SectionData") || (cfg != nil && !isNonActivityType && func() bool { _, ok := cfg.ActivityChapterOfSection(sectionID); return ok }())
	if isActivity && cfg != nil {
		type1, type2 = resolveActivityTypes(cfg, sectionID, type1, type2, type3)
		if reqType1 == 0 && !cfg.ActivityOpenAt(type1, now) {
			for _, openEventID := range storage.ActivityIDsForSection(cfg, sectionID) {
				if cfg.ActivityOpenAt(openEventID, now) {
					type1, type2 = resolveActivityTypes(cfg, sectionID, openEventID, req.GetType2(), type3)
					break
				}
			}
		}
	}

	if bType != 6 && bType != 13 {
		if known, open := storage.ActivitySectionAccessAt(
			cfg,
			sectionID,
			reqType1,
			now,
		); known && !open {
			log.Printf("[PVE] 2002 rejected: uid=%d section=%d 所属活动已关闭", uid, sectionID)
			return rejectChoice(int32(pb.ErrorEnum_ErrorEnum_NotOpenTime))
		}
	}

	if h.store != nil {
		if err := h.store.HardChapterSectionEntryError(uid, sectionID); errors.Is(err, storage.ErrHardChapterSectionLocked) {
			log.Printf("[PVE] 2002 rejected: uid=%d section=%d 困难章节关卡仍锁定", uid, sectionID)
			return rejectChoice(int32(pb.Err_Locked)) // 1006
		}
		if err := h.store.NormalMainStoryPlotLockEntryError(uid, sectionID); errors.Is(err, storage.ErrNormalMainStoryPlotLocked) {
			log.Printf("[PVE] 2002 rejected: uid=%d section=%d 前置剧情未真实通关", uid, sectionID)
			return rejectChoice(int32(pb.Err_Locked))
		}
		if err := h.store.NormalMainStoryBranchEntryError(uid, sectionID); errors.Is(err, storage.ErrNormalMainStoryBranchLocked) {
			log.Printf("[PVE] 2002 rejected: uid=%d section=%d 普通主线支线前置未达成", uid, sectionID)
			return rejectChoice(int32(pb.Err_Locked))
		}
		if err := h.store.NormalMainStorySectionEntryError(uid, sectionID); errors.Is(err, storage.ErrNormalMainStorySectionLocked) {
			log.Printf("[PVE] 2002 rejected: uid=%d section=%d 普通主线关卡尚未解锁", uid, sectionID)
			return rejectChoice(int32(pb.Err_Locked))
		}
		if bType == storage.BattleTypeDarkArea && !h.store.IsDarkAreaFloorUnlocked(uid, sectionID) {
			log.Printf("[PVE] 2002 rejected: uid=%d section=%d 压制暗区前置层未通关", uid, sectionID)
			return rejectChoice(int32(pb.Err_Locked))
		}
		if bType == storage.BattleTypeSpire {
			if errCode := validateSpireEntryAt(h.store, cfg, uid, sectionID, now); errCode != 0 {
				log.Printf("[PVE] 2002 rejected: uid=%d section=%d 塔/三色塔入口门控未通过 err=%d", uid, sectionID, errCode)
				return rejectChoice(errCode)
			}
		}
		if bType == 6 {
			if errCode := validateArenaChoiceSection(h.store, uid, sectionID, req.GetRevenge(), req.GetBattleHistoryId()); errCode != 0 {
				log.Printf("[PVE] 2002 rejected Arena: uid=%d target=%d revenge=%v hist=%q err=%d", uid, sectionID, req.GetRevenge(), req.GetBattleHistoryId(), errCode)
				return rejectChoice(errCode)
			}
		}
		if bType == 13 {
			if errCode := validateGuildBossSimulateChoiceSection(h.store, uid, sectionID); errCode != 0 {
				log.Printf("[PVE] 2002 rejected GuildBossSimulate: uid=%d section=%d err=%d", uid, sectionID, errCode)
				return rejectChoice(errCode)
			}
		}
		if isActivity {
			if errCode := h.store.CheckActivityModeEntry(uid, sectionID, type2, bType); errCode != 0 {
				log.Printf("[PVE] 2002 rejected: uid=%d section=%d 活动关卡门槛/次数校验失败 err=%d", uid, sectionID, errCode)
				return rejectChoice(errCode)
			}
		}
		if bType != storage.BattleTypeMaterial && !isActivity && bType != 6 && bType != 12 && bType != 13 && bType != 15 && bType != 19 && bType != 20 && bType != storage.BattleTypeDarkArea && bType != storage.BattleTypeSpire && bType != storage.WeeklyBossBattleType {
			if reqLv, curLv, ok := h.store.CheckCounterfeitUnlockLevel(uid, sectionID); !ok {
				log.Printf("[PVE] 2002 rejected: uid=%d section=%d bType=%d 目标歼灭指挥官等级不足 need=%d have=%d",
					uid, sectionID, bType, reqLv, curLv)
				return rejectChoice(int32(pb.ErrorEnum_ErrorEnum_InsufficientLevel)) // 5021
			}
		}
	}

	var acceptedSpirePower, spireStimulantCost int32
	if bType == storage.BattleTypeSpire && req.GetPower() != 0 {
		cost, errCode := validateSpireStimulantCost(cfg, sectionID, req.GetPower())
		if errCode != 0 {
			log.Printf("[PVE] 2002 rejected: uid=%d section=%d 非法热熔刺激剂档位 power=%d err=%d", uid, sectionID, req.GetPower(), errCode)
			return rejectChoice(errCode)
		}
		acceptedSpirePower = req.GetPower()
		spireStimulantCost = cost
	}

	var trialCustomIDs []int32
	isTrial := false
	if cfg != nil && bType != 7 {
		if cfg.IsTrialSection(sectionID) {
			isTrial = true
			trialCustomIDs, _ = cfg.SectionTrialCustomIDs(sectionID)
		} else if sec, sok := cfg.GetSection(sectionID); sok && sec != nil && sec.SectionType == 4 && len(sec.ExConfigure) > 0 {
			isTrial = true
			for _, id := range sec.ExConfigure {
				if id > 0 {
					trialCustomIDs = append(trialCustomIDs, id)
				}
			}
		}
	}
	if bType == 20 && h.store != nil && cfg != nil {
		cs, hasCS := h.store.CombatSnapshot(uid)
		if !hasCS || cs == nil || cs.Rogue == nil {
			return rejectChoice(int32(pb.Err_ParamError))
		}
		evID, battleID, ok := game.RogueActiveBattleEventID(cfg, cs.Rogue)
		if !ok || evID != sectionID || battleID <= 0 {
			log.Printf("[PVE] 2002 rejected Rogue: uid=%d reqSection=%d activeEv=%d battle=%d ok=%v", uid, sectionID, evID, battleID, ok)
			return rejectChoice(int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist))
		}
		squadID = game.RogueDefaultSquadID
		f71, ok71 := h.store.GetFormation(uid, squadID)
		if !ok71 || f71 == nil || len(f71.Slots) == 0 {
			return rejectChoice(int32(pb.Err_ParamError))
		}
		hpByAG := make(map[int32]int32, len(cs.Rogue.Ags))
		for _, a := range cs.Rogue.Ags {
			if a != nil {
				hpByAG[a.AgID] = a.HP
			}
		}
		aliveCount := 0
		for _, sl := range f71.Slots {
			if sl == nil || sl.ArmorGirlGUID <= 0 {
				continue
			}
			hp, recorded := hpByAG[sl.ArmorGirlGUID]
			if !recorded || hp > 0 {
				aliveCount++
			}
		}
		if aliveCount == 0 {
			log.Printf("[PVE] 2002 rejected Rogue: uid=%d 71号编队全员已阵亡", uid)
			return rejectChoice(int32(pb.Err_ParamError))
		}
	}
	if !isTrial && req.GetIsOfflineBattle() && h.store != nil && !h.store.IsMOHSectionUnlocked(uid, sectionID, bType) {
		log.Printf("[PVE] 2002 rejected MOH: uid=%d section=%d bType=%d 未达成代理作战三星/通关门槛", uid, sectionID, bType)
		return rejectChoice(int32(pb.ErrorEnum_ErrorEnum_SectionNotCompleted))
	}
	if !isTrial && bType != 7 && h.store != nil {
		resolvedSquadID, squadErr := h.store.ResolveChoiceSquadForEntry(uid, squadID, bType, type2)
		if squadErr != 0 {
			log.Printf("[PVE] 2002 rejected: uid=%d section=%d bType=%d squad=%d 无可用出战编队 (err=%d)",
				uid, sectionID, bType, squadID, squadErr)
			return rejectChoice(squadErr)
		}
		if resolvedSquadID != squadID {
			log.Printf("[PVE] 2002 squad fallback: uid=%d section=%d bType=%d reqSquad=%d -> resolvedSquad=%d",
				uid, sectionID, bType, squadID, resolvedSquadID)
			squadID = resolvedSquadID
		}
	}
	if isActivity && h.store != nil && hasActMeta && actMeta != nil && actMeta.EnterCostID > 0 {
		if costErr := h.store.CheckSectionEntryCost(uid, actMeta.EnterCostID); costErr != 0 {
			log.Printf("[PVE] 2002 rejected: uid=%d section=%d enterCost=%d 消耗不足 err=%d",
				uid, sectionID, actMeta.EnterCostID, costErr)
			return rejectChoice(costErr)
		}
	}

	// 资源本进图只读校验当日剩余次数，不在此预扣（2003 胜利分支扣次，失败/撤退不亏次数）。
	// type==1（猫球/赏金/晶片）在次数为 0 时仍放行并随后按 NoTime 口径预检体力；type==2（专武本）在 0 次拦截 5022。
	var eventQuestRemain int32
	var isEventQuest bool
	var eventQuestEntryOK = true
	if h.store != nil {
		eventQuestRemain, isEventQuest, eventQuestEntryOK = h.store.HasEventQuestRemainTimes(uid, sectionID)
		if isEventQuest && !eventQuestEntryOK {
			log.Printf("[PVE] 2002 rejected: uid=%d section=%d 资源本当日次数已用尽", uid, sectionID)
			return rejectChoice(int32(pb.ErrorEnum_ErrorEnum_InsufficientTimes)) // 5022
		}
	}

	// multiple_reward=12 已同时承载离线挂机选项。只有普通在线专武副本 group 7
	// 才把它解释为一次结算的奖励倍数；旧客户端缺字段/填 0 继续按单倍，离线请求
	// 与其它玩法保持既有语义。次数和体力上限都按当前账号状态校验，最终在 2003
	// 同一存储锁内再次校验，避免战斗期间被其他请求消耗。
	acceptedMultipleReward := int32(1)
	if h.store != nil && cfg != nil && bType == storage.BattleTypeEventQuest && !req.GetIsOfflineBattle() {
		if eq, ok := cfg.GetEventQuest(sectionID); ok && eq != nil && eq.EventQuestGroup == storage.EventQuestMultipleRewardGroupID {
			if group, ok := cfg.GetEventQuestGroup(eq.EventQuestGroup); ok && group != nil && group.Type == 2 {
				requested := req.GetMultipleReward()
				if req.MultipleReward != nil && requested < 0 {
					return rejectChoice(int32(pb.Err_ParamError))
				}
				if requested > 1 {
					if !isEventQuest || !eventQuestEntryOK || requested > eventQuestRemain {
						log.Printf("[PVE] 2002 rejected: uid=%d section=%d group=%d multiple=%d remain=%d",
							uid, sectionID, eq.EventQuestGroup, requested, eventQuestRemain)
						return rejectChoice(int32(pb.ErrorEnum_ErrorEnum_InsufficientTimes))
					}
					unitCost := h.store.BattleEnergyCost(uid, sectionID, bType)
					totalCost := int64(unitCost) * int64(requested)
					havePower := h.store.CurrencyBalance(uid, pb.CoinStrength)
					if unitCost < 0 || totalCost > int64(havePower) {
						log.Printf("[PVE] 2002 rejected: uid=%d section=%d multiple=%d powerNeed=%d powerHave=%d",
							uid, sectionID, requested, totalCost, havePower)
						return rejectChoice(int32(pb.ErrorEnum_ErrorEnum_NoPower))
					}
					acceptedMultipleReward = requested
				}
			}
		}
	}

	// Check stamina for non-activity/non-trial/non-boss modes using the same uid-aware resolver as 2003 settlement.
	acceptedUsePowerItem := false
	isSpireSection := false
	if bType == storage.BattleTypeSpire && cfg != nil {
		if sp, okSp := cfg.GetSpireData(sectionID); okSp && sp != nil {
			isSpireSection = true
		}
	}
	if bType == storage.BattleTypeDarkArea || isSpireSection {
		if cost := storage.BaseEnergyCost(sectionID, bType); cost > 0 && h.store != nil && h.store.CurrencyBalance(uid, pb.CoinStrength) < cost {
			log.Printf("[PVE] 2002 rejected: uid=%d section=%d bType=%d 体力不足 need=%d have=%d",
				uid, sectionID, bType, cost, h.store.CurrencyBalance(uid, pb.CoinStrength))
			return rejectChoice(int32(pb.ErrorEnum_ErrorEnum_NoPower)) // 5013
		}
	} else if !isTrial && !isActivity && bType != storage.WeeklyBossBattleType && bType != 6 && bType != 7 && bType != 12 && bType != 13 && bType != 15 && bType != 19 && bType != 20 && h.store != nil {
		zeroCost := false
		if cfg != nil {
			if sec, sok := cfg.GetSection(sectionID); sok && sec != nil && sec.MapCost == 0 {
				zeroCost = true
			}
		}
		if !zeroCost {
			energyCharge := h.store.ResolveChoiceEnergyCharge(uid, sectionID, bType, req.GetIsUseCoupon(), acceptedMultipleReward)
			acceptedUsePowerItem = energyCharge.UseVoucher
			cost := energyCharge.PowerCost
			totalCost := int64(cost)
			if acceptedMultipleReward > 1 {
				totalCost *= int64(acceptedMultipleReward)
			}
			if cost > 0 && totalCost > int64(h.store.CurrencyBalance(uid, pb.CoinStrength)) {
				log.Printf("[PVE] 2002 rejected: uid=%d section=%d bType=%d usePowerItem=%v 体力不足 need=%d have=%d",
					uid, sectionID, bType, acceptedUsePowerItem, totalCost, h.store.CurrencyBalance(uid, pb.CoinStrength))
				return rejectChoice(int32(pb.ErrorEnum_ErrorEnum_NoPower)) // 5013
			}
		}
	}

	// Host and port for battle TCP server — 提前到扣金币之前校验，避免端点不可用时白扣热熔刺激剂金币。
	host, port := pvePublicBattleEndpointForUID(uid)
	if host == "" || port <= 0 {
		log.Printf("[PVE] 2002 rejected: uid=%d section=%d battle endpoint unavailable host=%q port=%d",
			uid, sectionID, host, port)
		return rejectChoice(int32(pb.Err_ParamError))
	}

	// 热熔裂缝刺激剂（PVE-4）：所有门控均通过后再原子扣除金币，确保拒绝分支零扣费；
	// 依据 Help_content_100802 desc4/desc5：单次作战生效，通关或战败退出均消耗资金且效果消失。
	stimulantCharged := false
	if bType == storage.BattleTypeSpire && acceptedSpirePower > 0 && spireStimulantCost > 0 && h.store != nil {
		if !h.store.DeductCurrency(uid, pb.CoinGold, spireStimulantCost) {
			log.Printf("[PVE] 2002 rejected: uid=%d section=%d 热熔刺激剂资金不足 power=%d cost=%d have=%d",
				uid, sectionID, acceptedSpirePower, spireStimulantCost, h.store.CurrencyBalance(uid, pb.CoinGold))
			return rejectChoice(int32(pb.ErrorEnum_ErrorEnum_NoGold)) // 7005
		}
		stimulantCharged = true
	}

	sess := pveCreateBattleSessionForChoice(h.store, uid, sectionID, squadID, bType, host, port, acceptedMultipleReward)
	if sess == nil {
		if stimulantCharged && h.store != nil {
			h.store.GrantRoutedRewards(uid, cfg, []*pb.Reward{{
				DefId: proto.Int32(pb.CoinGold),
				Count: proto.Int32(spireStimulantCost),
				Type:  proto.Int32(2),
			}})
		}
		log.Printf("[PVE] 2002 rejected: uid=%d section=%d failed to create battle session (stimulantRefunded=%v)",
			uid, sectionID, stimulantCharged)
		return rejectChoice(int32(pb.Err_ParamError))
	}
	if h.store != nil {
		h.store.ClearBattleSessionSpirePowerForUID(uid)
		if bType == storage.BattleTypeSpire && acceptedSpirePower > 0 {
			h.store.SetBattleSessionSpirePower(uid, sess.SessionID, acceptedSpirePower)
		}
		if bType == 6 {
			setArenaChoiceRevenge(h.store, uid, sectionID, req.GetRevenge(), req.GetBattleHistoryId())
			SetArenaChoiceAuto(h.store, uid, req.GetPower() != 0)
		}
	}
	if acceptedUsePowerItem {
		h.store.SetBattleSessionUsePowerItem(uid, sess.SessionID, true)
	}
	if type1 != 0 || type2 != 0 || type3 != 0 {
		h.store.SetBattleSessionTypes(uid, sess.SessionID, type1, type2, type3)
	}
	if isTrial {
		h.store.SetBattleSessionTrial(uid, sess.SessionID, true, trialCustomIDs)
	}
	log.Printf("[PVE] Allocated BattleSession %s for uid %d, section %d, squad %d type=%d types=(%d,%d,%d) isTrial=%v usePowerItem=%v",
		sess.SessionID, uid, sectionID, squadID, bType, type1, type2, type3, isTrial, acceptedUsePowerItem)
	// 新建合法 PVE 会话后解除该玩家的「刚结算 RTA 防误发 2003」守卫，确保 RTA 结束后立刻转打 PVE 不受影响。
	rtaClearSettleGuardUID(uid)
	// 2002 ChoiceSection 按 req.IsOfflineBattle 三态原子对齐代理作战会话与 Options[3008]。
	if h.store != nil {
		h.store.ReconcileMOHOnChoiceSection(
			uid,
			req.IsOfflineBattle,
			sectionID,
			squadID,
			bType,
			type1,
			type2,
			type3,
			sess.SessionID,
			isTrial,
			acceptedUsePowerItem,
		)
	}

	return &pb.ChoiceSection_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
		Host:      proto.String(host),
		Port:      proto.Int32(port),
		SectionId: proto.Int32(sectionID),
	}, nil
}

// resolveRequiredFinalBattleID 按玩法类型与配表解析某关卡权威通关所需的最终战斗 battleID，
// 以及是否必须命中服务端战斗胜利账本（LastWonBattle(uid, sectionID) == finalBattleID）。
//
// 返回值语义（严格 fail-closed）：
//   - finalBattleID > 0, requiresCombatWin == true：该关存在战斗终战 ID。
//     真实客户端空包 2003（isWin=false）凭 LastWonBattle == finalBattleID 权威提升为 isWin=true；
//     显式 IsWin=true 同样必须命中 LastWonBattle == finalBattleID（含 SkipBattle==1 关：
//     配表 SkipBattle==1 语义为满星后走 2013 SkipReward 消耗跳过券扫荡，而非 2003 免战白嫖）。
//   - finalBattleID == 0, requiresCombatWin == true：未解析到任何合法 2003 战斗终战
//     （未知/非法关卡、归属 2010 SettleSpecialSection 的纯剧情节点、伪造 req.Type 或非 2003 玩法），
//     一律 fail-closed 拦截任何 IsWin=true，杜绝零体力刷任务与绕过 2010 剧情锁。
func resolveRequiredFinalBattleID(cfg *config.ConfigManager, sectionID, settleBattleType, settleType2 int32) (finalBattleID int32, requiresCombatWin bool) {
	if cfg == nil || sectionID <= 0 {
		return 0, true
	}

	switch settleBattleType {
	case storage.BattleTypeMaterial: // 3: 数据采集 / 觉醒材料本
		if row, ok := cfg.GetMaterialCopy(sectionID); ok && row != nil && row.BattleID > 0 {
			return row.BattleID, true
		}
		return 0, true
	case storage.BattleTypeCounterfeit: // 4: 目标歼灭 / 讨伐本
		if row, ok := cfg.GetCounterfeitCopy(sectionID); ok && row != nil && row.BattleID > 0 {
			return row.BattleID, true
		}
		return 0, true
	case storage.BattleTypeSpire: // 5: 热熔裂缝 / 三色塔
		if row, ok := cfg.GetSpireData(sectionID); ok && row != nil && row.BattleID > 0 {
			return row.BattleID, true
		}
		return 0, true
	case storage.BattleTypeEventQuest: // 8: 资源本 / 专武本
		if row, ok := cfg.GetEventQuest(sectionID); ok && row != nil && row.BattleID > 0 {
			return row.BattleID, true
		}
		return 0, true
	case storage.BattleTypeDarkArea: // 11: 压制暗区
		if row, ok := cfg.GetDarkArea(sectionID); ok && row != nil && row.BattleID > 0 {
			return row.BattleID, true
		}
		return 0, true
	case storage.WeeklyBossBattleType: // 10: 异化航点 / 周 Boss
		if wlv, ok := cfg.GetWeeklyBossLevel(sectionID); ok && wlv != nil && wlv.BattleID > 0 {
			return wlv.BattleID, true
		}
		return 0, true
	case storage.BattleTypeMain, storage.BattleTypeMaze: // 1: 主线/困难/支线, 2: 区域探索迷宫
		if final, ok := cfg.FinalBattleForSection(sectionID); ok && final > 0 {
			return final, true
		}
		// 未命中任何地图战斗链（包括纯剧情节点 sectionType==2、未知关或伪造 type=1 的非主线关）：
		// 纯剧情关原版客户端统一走 2010 SettleSpecialSection，2003 一律 fail-closed。
		return 0, true
	case storage.BattleTypeTimeMain: // 9: 限时活动 / 常驻活动
		// 与 tcp_section_content.go buildTimeMainSectionContent 保持同序：
		// 单战活动子玩法表（TicketBoss / Unchained / ActivityBoss / ActivitySpire）优先，
		// 其余走 MapData 战斗链（SectionData / TimeeventsectionData）。
		if actMeta, aok := cfg.ResolveActivitySectionMeta(sectionID, settleType2); aok && actMeta != nil && actMeta.BattleID > 0 {
			return actMeta.BattleID, true
		}
		if final, fok := cfg.FinalBattleForSection(sectionID); fok && final > 0 {
			return final, true
		}
		return 0, true
	case 0:
		// 未指定玩法类型（序章 / 旧直连 / 测试），按权威查表序覆盖全部战斗玩法表；未命中一律 fail-closed。
		if final, fok := cfg.FinalBattleForSection(sectionID); fok && final > 0 {
			return final, true
		}
		if spire, sok := cfg.GetSpireData(sectionID); sok && spire != nil && spire.BattleID > 0 {
			return spire.BattleID, true
		}
		if allowDarkAreaFallback(settleBattleType) {
			if dark, dok := cfg.GetDarkArea(sectionID); dok && dark != nil && dark.BattleID > 0 {
				return dark.BattleID, true
			}
		}
		if eq, eok := cfg.GetEventQuest(sectionID); eok && eq != nil && eq.BattleID > 0 {
			return eq.BattleID, true
		}
		if mat, mok := cfg.GetMaterialCopy(sectionID); mok && mat != nil && mat.BattleID > 0 {
			return mat.BattleID, true
		}
		if cf, cok := cfg.GetCounterfeitCopy(sectionID); cok && cf != nil && cf.BattleID > 0 {
			return cf.BattleID, true
		}
		if actMeta, aok := cfg.ResolveActivitySectionMeta(sectionID, settleType2); aok && actMeta != nil && actMeta.BattleID > 0 {
			return actMeta.BattleID, true
		}
		if wlv, wok := cfg.GetWeeklyBossLevel(sectionID); wok && wlv != nil && wlv.BattleID > 0 {
			return wlv.BattleID, true
		}
		return 0, true
	default:
		// 非 2003 玩法（如 6=PVP、12..17=公会/世界/全服Boss、18=RTA、19=猫球、20=肉鸽，或客户端伪造的
		// 无服务端试用会话 type=7 / 未知 type）一律 fail-closed，绝不放行免战发奖。
		return 0, true
	}
}

// HandleSettleAccounts (MsgID: 2003) - Settle battle outcome, update section/chapter, deduct stamina
// granted 透出本次实际入包的道具/装备快照（网关拼 10011 用）；失败时为 nil。
func (h *PveHandler) HandleSettleAccounts(uid int32, req *pb.SettleAccounts) (*pb.SettleAccounts_S2C, *pb.ChapterListPush_S2C, *storage.SettleGrantDetail, error) {
	reqSectionID := req.GetSectionId()
	sectionID := reqSectionID
	isWin := req.GetIsWin()
	tasks := req.GetTasks()
	agExp := req.GetAgExp()
	log.Printf("[PVE] 2003 settle uid=%d section=%d isWin=%v tasks=%d", uid, sectionID, isWin, len(tasks))

	// 纵深防御（RTA 撤退误发空体 2003 事故）：
	// 若玩家当前处于 live RTA 或 60s 内刚结算过 RTA（且未通过 2002 ChoiceSection 开启新 PVE 会话），
	// 收到空体 section=0 的 2003 一律拒绝回放旧 PVE 收据。
	// 已精读客户端 DataManager.OnSettleAccountsCallBack:1549-1574、MapUIControl.OnSettleAccountsCallBack:157-195
	// 与 EventDispatcher.lua:112-116：errorCode=ErrorEnum_DEFAULT(-9999) 时两侧均跳过结算弹窗与断连且静默不弹提示。
	if sectionID == 0 {
		if blocked, reason := rtaSettleGuardReason(uid, time.Now()); blocked {
			log.Printf("[PVE] 2003 settle blocked by RTA defense-in-depth: uid=%d reason=%s", uid, reason)
			return &pb.SettleAccounts_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_DEFAULT)),
				SectionId: proto.Int32(0),
				IsWin:     proto.Bool(false),
			}, nil, nil, nil
		}
	}

	// ★服务端权威判胜与会话绑定（HD-07 彻底封堵客户端伪造 SectionId!=0 && IsWin=true 刷通关奖励）
	//
	// 真实客户端 RequestCenter.SendMsg_SettleAccounts 发送的是**空 protobuf**
	// （client_dump/protos/PveAndTask.proto:117 `message SettleAccounts {}`，sectionId=0, isWin=false）。
	// 服务端唯一权威来源是 BattleSession + 6021 胜利账本 LastWonBattle(uid, sectionID)：
	//   - 若存在活跃会话且客户端显式传入与活跃会话不符的 req.SectionId != 0，一律拒绝（防止串关伪造与跨关复用旧账本）；
	//   - 战姬试用（autSess.BattleType == 7）走独立零写档短路；
	//   - 同一活跃会话已结算过的幂等重放（HasSettledReceiptForActiveSession）直接交给 SettleBattleWithReceipt 回放原收据；
	//   - 其余所有 requiresCombatWin==true 的战斗关卡，无论客户端是否传 SectionId!=0 / IsWin=true，
	//     都必须命中 LastWonBattle(uid, sectionID) == finalBattleID 才允许胜利结算；未赢终战伪造 IsWin=true 一律拒绝。
	autSess, hasAutSess := h.store.GetActiveBattleSessionByUID(uid)
	if !hasAutSess {
		autSess = nil
	}
	if autSess != nil {
		if reqSectionID == 0 {
			if autSess.SectionID != 0 {
				log.Printf("[PVE] 2003 settle: request carried section=0 (empty body), using authoritative session section=%d", autSess.SectionID)
				sectionID = autSess.SectionID
			}
		} else if reqSectionID != autSess.SectionID {
			log.Printf("[PVE] 2003 cross-section rejected uid=%d reqSection=%d activeSession=%s activeSection=%d activeState=%d",
				uid, reqSectionID, autSess.SessionID, autSess.SectionID, autSess.State)
			return nil, nil, nil, fmt.Errorf("%w: req section %d != active session section %d",
				ErrSettleSectionMismatch, reqSectionID, autSess.SectionID)
		}
	}

	var settleBattleType, settleType1, settleType2, settleType3, settleSquadID int32
	if autSess != nil && autSess.SectionID != 0 {
		settleBattleType = autSess.BattleType
		settleType1 = autSess.Type1
		settleType2 = autSess.Type2
		settleType3 = autSess.Type3
		settleSquadID = autSess.SquadID
	}
	if settleBattleType == 0 && req.GetType() != 0 {
		settleBattleType = req.GetType()
	}
	// 20261130：10110 双表同号且会话未定类型（旧直连/冷启动）时，先按服务端
	// 6019 胜利账本的 battleId 归属定类型，再判断胜与记账；没有可信归属就保留
	// type=0 的历史兜底，绝不按表序猜（否则材料/讨伐会同时记账）。
	if settleBattleType == 0 && sectionID > 0 {
		if resolved := h.store.LedgerResolvedDualBattleType(uid, sectionID); resolved != 0 {
			log.Printf("[PVE] 2003 settle: section=%d 双表同号，按胜利账本判定 battleType=%d", sectionID, resolved)
			settleBattleType = resolved
		}
	}

	// t3 战姬试用（trail=7）结算短路：仅认服务端活跃会话 BattleType==7，试用战斗不写任何存档
	// （pve_states/章节/掉落/支援解锁/任务计数），防止 section(1..8) 污染暗区。
	if autSess != nil && autSess.BattleType == 7 {
		log.Printf("[PVE] 2003 trail settle short-circuit: uid=%d section=%d isWin=%v (no SettleBattle)", uid, sectionID, isWin)
		h.store.UpdateBattleSessionState(autSess.SessionID, model.BattleSessionSettled)
		resp := &pb.SettleAccounts_S2C{
			ErrorCode: proto.Int32(int32(pb.Err_Success)),
			SectionId: proto.Int32(sectionID),
			IsWin:     proto.Bool(isWin),
			Type:      proto.Int32(req.GetType()),
		}
		return resp, nil, nil, nil
	}

	hasSettledReceipt := h.store.HasSettledReceiptForActiveSession(uid, sectionID)
	var verifiedFinalBattleID int32
	if !hasSettledReceipt {
		cfg := config.GetConfigManager()
		finalBattleID, requiresCombatWin := resolveRequiredFinalBattleID(cfg, sectionID, settleBattleType, settleType2)
		lastWon, hasWon := h.store.LastWonBattle(uid, sectionID)
		ledgerVerifiedWin := finalBattleID > 0 && hasWon && lastWon == finalBattleID

		if !isWin {
			// 真实客户端 2003 为空包（isWin=false）；活跃会话 + 服务端胜利账本命中终战时权威提升为胜利。
			if autSess != nil && autSess.SectionID != 0 && ledgerVerifiedWin {
				log.Printf("[PVE] 2003 settle: uid=%d section=%d type=%d cleared by server ledger battle=%d -> treat as WIN",
					uid, sectionID, settleBattleType, lastWon)
				isWin = true
				verifiedFinalBattleID = finalBattleID
			}
		} else {
			if sectionID <= 0 {
				log.Printf("[PVE] 2003 forged win rejected (invalid section): uid=%d section=%d", uid, sectionID)
				return nil, nil, nil, fmt.Errorf("%w: invalid section %d", ErrSettleWinNotVerified, sectionID)
			}
			if requiresCombatWin && !ledgerVerifiedWin {
				log.Printf("[PVE] 2003 unverified win rejected uid=%d section=%d type=%d hasWon=%v lastWon=%d final=%d",
					uid, sectionID, settleBattleType, hasWon, lastWon, finalBattleID)
				return nil, nil, nil, fmt.Errorf("%w: section %d not cleared (type=%d, hasWon=%v, lastWon=%d, final=%d)",
					ErrSettleWinNotVerified, sectionID, settleBattleType, hasWon, lastWon, finalBattleID)
			}
			if ledgerVerifiedWin {
				verifiedFinalBattleID = finalBattleID
			}
		}
	}

	if isWin && !hasSettledReceipt {
		if _, isEQ, ok := h.store.HasEventQuestRemainTimes(uid, sectionID); isEQ && !ok {
			log.Printf("[PVE] 2003 rejected: uid=%d section=%d 资源本当日次数已用尽", uid, sectionID)
			return &pb.SettleAccounts_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_InsufficientTimes)),
				SectionId: proto.Int32(sectionID),
				IsWin:     proto.Bool(false),
			}, nil, nil, nil
		}
	}

	outcome, err := h.store.SettleBattleWithReceipt(uid, sectionID, isWin, tasks, agExp, settleBattleType)
	if err != nil {
		if errors.Is(err, storage.ErrNoPower) {
			log.Printf("[PVE] 2003 rejected: uid=%d section=%d 零体力不可白嫖结算", uid, sectionID)
			return &pb.SettleAccounts_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoPower)), // 5013
				SectionId: proto.Int32(sectionID),
				IsWin:     proto.Bool(false),
			}, nil, nil, nil
		}
		if errors.Is(err, storage.ErrSettlementBattleTypeUnknown) {
			log.Printf("[PVE] 2003 rejected: uid=%d section=%d 无可信玩法类型且无胜利账本归属", uid, sectionID)
			return &pb.SettleAccounts_S2C{
				ErrorCode: proto.Int32(int32(pb.Err_ParamError)),
				SectionId: proto.Int32(sectionID),
				IsWin:     proto.Bool(false),
			}, nil, nil, nil
		}
		if errors.Is(err, storage.ErrEventQuestMultipleTimes) {
			return &pb.SettleAccounts_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_InsufficientTimes)),
				SectionId: proto.Int32(sectionID),
				IsWin:     proto.Bool(false),
			}, nil, nil, nil
		}
		if errors.Is(err, storage.ErrHardChapterSectionLocked) ||
			errors.Is(err, storage.ErrNormalMainStoryPlotLocked) ||
			errors.Is(err, storage.ErrNormalMainStoryBranchLocked) ||
			errors.Is(err, storage.ErrNormalMainStorySectionLocked) {
			log.Printf("[PVE] 2003 rejected: uid=%d section=%d 入口门槛未满足", uid, sectionID)
			return &pb.SettleAccounts_S2C{
				ErrorCode: proto.Int32(int32(pb.Err_Locked)),
				SectionId: proto.Int32(sectionID),
				IsWin:     proto.Bool(false),
			}, nil, nil, nil
		}
		log.Printf("[PVE] SettleBattle error: %v", err)
		return nil, nil, nil, err
	}
	if outcome == nil {
		return nil, nil, nil, errors.New("SettleBattleWithReceipt returned nil outcome")
	}
	// 首次真实胜利结算提交完成后原子核销单次胜场账本，防止脱离活跃会话/切换会话后重复复用旧胜场刷奖；
	// 同会话幂等重放由 HasSettledReceiptForActiveSession 短路返回收据，不受核销影响。
	if !outcome.Replayed && outcome.IsWin && verifiedFinalBattleID > 0 {
		h.store.ConsumeLastWonBattleIf(uid, sectionID, func(bid int32) bool {
			return bid == verifiedFinalBattleID
		})
	}
	ch := outcome.Chapter
	rewards := outcome.Rewards
	achievedTasks := outcome.AchievedTasks
	agExpList := outcome.AgExp
	granted := outcome.Granted
	// The storage outcome is the authoritative source for the actual charged
	// amount, including the low-power cap and a replayed receipt value.
	settlePowerCost := outcome.PowerCost
	if outcome.Replayed {
		sectionID = outcome.SectionID
		isWin = outcome.IsWin
		if outcome.Receipt != nil {
			log.Printf(
				"[PVE] 2003 receipt replay uid=%d session=%s section=%d isWin=%t",
				uid,
				outcome.Receipt.SessionID,
				sectionID,
				isWin,
			)
		} else if outcome.LegacySettledNoReceipt {
			log.Printf(
				"[PVE] 2003 legacy settled replay without receipt uid=%d session=%s section=%d isWin=%t",
				uid,
				outcome.SessionID,
				sectionID,
				isWin,
			)
		} else {
			return nil, nil, nil, errors.New("replayed settle outcome has no receipt or legacy marker")
		}
	}

	if isWin && !outcome.Replayed && outcome.EventQuestTimesConsumed == 0 {
		if _, isEQ, ok := h.store.TryTakeEventQuestTimes(uid, sectionID); isEQ && !ok {
			log.Printf("[PVE] 2003 warning: uid=%d section=%d EventQuest times exhausted on settle", uid, sectionID)
		}
	}

	// t209：挂机（代理作战）期间逐场记账。The storage outcome carries the
	// exact BattleSessionID captured under the same lock as settlement. Never
	// re-read ActiveSession here: it may already point at a replacement.
	if !outcome.Replayed && outcome.SessionID != "" {
		// 热熔刺激剂仅维持单场作战，胜负结算后立即清除。
		h.store.ClearBattleSessionSpirePower(uid, outcome.SessionID)
		var mohCurrency []*pb.PlayerChangeReward
		var mohExtraCosts []*pb.Reward
		if granted != nil {
			mohCurrency = granted.Currency
			mohExtraCosts = granted.ConsumedCosts
		}
		supportList := outcome.SupportIDs
		if len(supportList) == 0 && h.store.SupportsEnabledForBattle(uid, sectionID, settleBattleType) {
			supportList = h.store.SupportIDsForSquad(uid, settleSquadID)
		}
		_ = h.store.RecordMOHSettle(
			uid, outcome.SessionID, sectionID, isWin,
			storage.PlayerExpForSection(sectionID), outcome.Heart,
			storage.BuildMOHSettleCosts(settlePowerCost, mohExtraCosts),
			storage.BuildMOHSettleRewardList(rewards, mohCurrency),
			agExpList, supportList,
		)
	}

	// 章节回包用「配表 + 进度」的章节树（t92 提炼与 2010 共用，见 pve_special.go）。
	// t12：异化航点不属于任何章节，settleWeeklyBossLocked 只回只读章节视图
	// （不打标记、不算星、不解锁下一关），这里照旧透传即可；客户端
	// UIBattleSettlement 对 weeklyBoss（BattleType=10）不消费 chapters。
	pbChapters := buildSettleChapters(config.GetConfigManager(), h.store.PeekPlayerPveState(uid), ch, sectionID)

	// Replay uses the legal empty fallback and never consumes telemetry for a
	// different gameplay instance.
	var demageInfo []*pb.DemageInfo
	if outcome.Replayed {
		demageInfo = settleDemageInfo()
	} else {
		demageRecords := h.store.ConsumeBattleDamageRecords(uid, sectionID)
		demageInfo = settleDemageInfo(demageRecords...)
	}
	if len(demageInfo) == 0 {
		// 主线/日常 2003 结算客户端 UIBattlePaperCtrl / UIBattleSettlementCtrl 会直接访问
		// demageInfo[1]；当遥测为空或重放回包时补 1 条合法零值占位行，2010 非战斗分支仍保持空切片。
		demageInfo = []*pb.DemageInfo{{
			Id:     proto.Int32(0),
			Demage: proto.Int32(0),
			Suffer: proto.Int32(0),
			Resume: proto.Int32(0),
			Type:   proto.Int32(1),
			Pos:    proto.Int32(1),
			Die:    proto.Int32(0),
		}}
	}

	outType := req.GetType()
	if outType == 0 {
		outType = settleBattleType
	}
	if outType == 0 {
		if cfg := config.GetConfigManager(); cfg != nil {
			if _, ok := cfg.ActivityChapterOfSection(sectionID); ok {
				outType = 9
			} else if meta, ok := cfg.ResolveActivitySectionMeta(sectionID, settleType2); ok && meta != nil && meta.SourceTable != "SectionData" {
				outType = 9
			}
		}
	}
	outType1, outType2 := settleType1, settleType2
	if outType == 9 {
		if cfg := config.GetConfigManager(); cfg != nil {
			outType1, outType2 = resolveActivityTypes(cfg, sectionID, outType1, outType2, settleType3)
		}
	}
	outSquadID := settleSquadID
	if outSquadID <= 0 {
		outSquadID = 1
	}

	outSupport := outcome.SupportIDs
	if outSupport == nil {
		outSupport = []int32{}
	}
	resp := &pb.SettleAccounts_S2C{
		ErrorCode:        proto.Int32(int32(pb.Err_Success)), // 9
		Chapters:         pbChapters,
		SectionId:        proto.Int32(sectionID),
		AgExp:            agExpList,
		Exp:              proto.Int32(outcome.Exp),
		Rewards:          rewards,
		Tasks:            achievedTasks,
		UnlockDictionary: []int32{},
		DemageInfo:       demageInfo,
		Heart:            proto.Int32(outcome.Heart),
		Type:             proto.Int32(outType),
		IsWin:            proto.Bool(isWin),
		Support:          outSupport,
		SquadId:          proto.Int32(outSquadID),
		Power:            proto.Int32(settlePowerCost),
		PromotionReward:  []*pb.Reward{},
	}
	if outType1 > 0 || outType == 9 {
		resp.Type1 = proto.Int32(outType1)
	}
	if outType2 > 0 || outType == 9 {
		resp.Type2 = proto.Int32(outType2)
	}

	var chapterPush *pb.ChapterListPush_S2C
	if len(pbChapters) > 0 || !isDarkAreaSettlement(config.GetConfigManager(), sectionID, outType) {
		chapterPush = h.chapterListPush(uid, pbChapters)
	}
	return resp, chapterPush, granted, nil
}

func isDarkAreaSettlement(cfg *config.ConfigManager, sectionID, battleType int32) bool {
	if battleType == storage.BattleTypeDarkArea {
		return true
	}
	if cfg == nil || !allowDarkAreaFallback(battleType) {
		return false
	}
	da, ok := cfg.GetDarkArea(sectionID)
	return ok && da != nil && da.BattleID > 0
}

func allowDarkAreaFallback(battleType int32) bool {
	switch battleType {
	case 3, storage.BattleTypeCounterfeit, storage.BattleTypeSpire, 6, 7, 8, 9, storage.WeeklyBossBattleType, 12, 13, 15, 19, 20:
		return false
	default:
		return true
	}
}

func resolveActivityTypes(cfg *config.ConfigManager, sectionID, type1, type2, type3 int32) (int32, int32) {
	if cfg == nil || sectionID <= 0 {
		return type1, type2
	}
	r1, r2, _ := cfg.ResolveActivitySectionTypes(sectionID, type1, type2, type3)
	return r1, r2
}

// chapterListPush 组装 2008 推送体：优先用调用方给的（已发生的）章节，
// 否则退回整棵章节树。
//
// t69 契约：**2008 的 body 永不为空**。旧实现在两条路都空时返回 nil，网关就
// 不发推送（客户端仍是旧章节树）；配表异常时更会静默丢更新。现在保证至少带
// 一个合法章节条目（章节 id 取 ChapterData 首章，绝不发脏 id）。
func filterValidChapterInfos(cfg *config.ConfigManager, info []*pb.ChapterInfo) []*pb.ChapterInfo {
	if cfg == nil || len(info) == 0 {
		return nil
	}
	chapterIDs := cfg.ChapterIDs()
	if len(chapterIDs) == 0 {
		return nil
	}
	allowed := make(map[int32]struct{}, len(chapterIDs))
	for _, id := range chapterIDs {
		allowed[id] = struct{}{}
	}
	filtered := make([]*pb.ChapterInfo, 0, len(info))
	for _, item := range info {
		if item == nil {
			continue
		}
		if _, ok := allowed[item.GetChapterId()]; ok {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func (h *PveHandler) chapterListPush(uid int32, info []*pb.ChapterInfo) *pb.ChapterListPush_S2C {
	if filtered := filterValidChapterInfos(config.GetConfigManager(), info); len(filtered) > 0 {
		return &pb.ChapterListPush_S2C{Info: filtered}
	}
	if full := h.BuildChapterListInfo(uid); len(full) > 0 {
		return &pb.ChapterListPush_S2C{Info: full}
	}
	log.Printf("[PVE] WARN 章节配表为空，2008 退回最小非空体（部署故障，请检查 ChapterData_Xls）")
	return &pb.ChapterListPush_S2C{Info: []*pb.ChapterInfo{{
		ChapterId:     proto.Int32(30010001),
		Sections:      []*pb.SectionInfo{},
		Chests:        []*pb.ChestInfo{},
		LastSectionId: proto.Int32(0),
		IsNew:         proto.Int32(0),
		Display:       proto.Int32(1),
	}}}
}

// HandleGetChestReward (MsgID: 2007) - Claim chapter star chest
func (h *PveHandler) HandleGetChestReward(uid int32, req *pb.GetChestReward) (*pb.GetChestReward_S2C, *pb.ChapterListPush_S2C, error) {
	chapterID := req.GetChapterId()
	chestID := req.GetChestId()

	rewards, chests, err := h.store.ClaimChapterChest(uid, chapterID, chestID)
	if err != nil {
		// 错误码口径：仓库暂无「宝箱」专用枚举，客户端
		// DataManager.OnGetChestRewardCallBack 也只判 errorCode==Success，
		// 因此统一回 SysError(1001)；具体分支靠服务端日志与错误串区分
		// （ErrChestNotFound / ErrChestAlreadyClaimed / ErrChestStarNotEnough）。
		code := int32(pb.ErrorEnum_ErrorEnum_SysError)
		switch {
		case errors.Is(err, storage.ErrChestStarNotEnough):
			log.Printf("[PVE] 2007 拒绝：星数不足 chapter=%d chest=%d err=%v", chapterID, chestID, err)
		case errors.Is(err, storage.ErrChestAlreadyClaimed):
			log.Printf("[PVE] 2007 拒绝：重复领取 chapter=%d chest=%d err=%v", chapterID, chestID, err)
		case errors.Is(err, storage.ErrChestNotFound):
			log.Printf("[PVE] 2007 拒绝：宝箱不属于该章 chapter=%d chest=%d err=%v", chapterID, chestID, err)
		default:
			log.Printf("[PVE] 2007 拒绝：%v", err)
		}
		return &pb.GetChestReward_S2C{
			ErrorCode: proto.Int32(code),
			ChapterId: proto.Int32(chapterID),
			ChestId:   proto.Int32(chestID),
			Rewards:   []*pb.Reward{},
			Chests:    []*pb.ChestInfo{},
		}, nil, nil
	}

	resp := &pb.GetChestReward_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
		ChapterId: proto.Int32(chapterID),
		ChestId:   proto.Int32(chestID),
		Rewards:   rewards,
		Chests:    chests,
	}

	ch, _ := h.store.GetPlayerChapter(uid, chapterID)
	var pushInfo []*pb.ChapterInfo
	if ch != nil {
		cfg := config.GetConfigManager()
		if _, ok := cfg.GetChapter(ch.ChapterID); ok {
			pushInfo = append(pushInfo, buildChapterInfo(cfg, h.store.PeekPlayerPveState(uid), ch.ChapterID))
		} else if info := storage.BuildChapterInfoPB(ch); info != nil {
			pushInfo = append(pushInfo, info)
		}
	}

	return resp, h.chapterListPush(uid, pushInfo), nil
}

// HandleRaidSpire (MsgID: 2011) - Sweep climbing tower floor
func (h *PveHandler) HandleRaidSpire(uid int32, req *pb.RaidSpire) (*pb.RaidSpire_S2C, error) {
	rewards, getRewards, lastId, err := h.store.RaidSpire(uid, req.GetId())
	if err != nil {
		return &pb.RaidSpire_S2C{
			ErrorCode:   proto.Int32(9998),
			Rewards:     []*pb.Reward{},
			GetRewards_: []int32{},
			LastId:      proto.Int32(req.GetId()),
		}, nil
	}

	return &pb.RaidSpire_S2C{
		ErrorCode:   proto.Int32(int32(pb.Err_Success)), // 9
		Rewards:     rewards,
		GetRewards_: getRewards,
		LastId:      proto.Int32(lastId),
	}, nil
}

// HandleSkipReward (MsgID: 2013) - Skip/sweep regular battle
func (h *PveHandler) HandleSkipReward(uid int32, req *pb.SkipReward) (*pb.SkipReward_S2C, error) {
	if req != nil {
		if known, open := storage.ActivitySectionAccessAt(
			config.GetConfigManager(),
			req.GetSectionId(),
			req.GetType1(),
			time.Now().Unix(),
		); known && !open {
			log.Printf("[PVE] 2013 rejected: uid=%d section=%d 所属活动已关闭", uid, req.GetSectionId())
			return &pb.SkipReward_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NotOpenTime)),
				History:   []*pb.OfflineBattleHistory{},
			}, nil
		}
	}

	// 仅在 Times 字段未传（nil，旧版/空包兼容）时缺省按 1 处理；
	// 客户端显式传 Times<=0（如 0 或负数）必须透传给 storage 严格拒绝，不得改写成 1。
	eff := req
	if eff == nil {
		eff = &pb.SkipReward{}
	}
	if eff.Times == nil {
		clone := proto.Clone(eff).(*pb.SkipReward)
		clone.Times = proto.Int32(1)
		eff = clone
	}
	history, offHistory, offReport, equips, err := h.store.SkipReward(uid, eff)
	if err != nil {
		return &pb.SkipReward_S2C{
			ErrorCode: proto.Int32(mapSkipRewardErrorCode(err)),
			History:   []*pb.OfflineBattleHistory{},
		}, nil
	}

	// 新铸装备（equips）由网关侧按存档差分拼 10011 field 5 推送；
	// handler 只负责回包，不在此处另开推送通道。
	_ = equips

	return &pb.SkipReward_S2C{
		ErrorCode:      proto.Int32(int32(pb.Err_Success)), // 9
		History:        history,
		OfflineHistory: offHistory,
		OfflineReport:  offReport,
		PromotionId:    proto.Int32(0),
	}, nil
}

func mapSkipRewardErrorCode(err error) int32 {
	switch {
	case errors.Is(err, storage.ErrCounterfeitLevelLow):
		return int32(pb.ErrorEnum_ErrorEnum_InsufficientLevel) // 5021
	case errors.Is(err, storage.ErrSkipNoPower), errors.Is(err, storage.ErrNoPower):
		return int32(pb.ErrorEnum_ErrorEnum_NoPower) // 5013
	case errors.Is(err, storage.ErrSkipInsufficientCost):
		return int32(pb.ErrorEnum_ErrorEnum_InsufficientToConsume) // 1008
	case errors.Is(err, storage.ErrSkipNotCleared):
		return int32(pb.ErrorEnum_ErrorEnum_SectionNotCompleted) // 5014
	case errors.Is(err, storage.ErrSkipNotSkippable):
		return int32(pb.ErrorEnum_ErrorEnum_Locked) // 1006
	case errors.Is(err, storage.ErrSkipInvalidParam):
		return int32(pb.Err_ParamError)
	default:
		return 9998
	}
}

// HandleGetMopUpReward (MsgID: 16001) - 异化航点自动扫荡（t12）。
//
// 客户端契约（已精读）：
//   - 触发：UIWeekBossCtrl.lua:257-261，2005 里 mopup>0 时 Start() 立刻发 16001；
//     领完 PveDataManager.ResetTempWeeklyBossMopUp()（PveDataManager.lua:338-340）
//     把本地 mopup 置 -1，服务端下一次 2005 也因 MopupClaimed 命中而发 0。
//   - 消费：DataManager.lua:4403-4413，errorCode==Success 才 ResetTempWeeklyBossMopUp，
//     否则 ErrorMessageHandler(errorCode) 弹错误；rewards 由
//     UIWeekBossCtrl.lua:189-213 ShowMopUpReward 直接展示（#rewards==0 则静默返回）。
//
// 真实语义：把「本周历史最高关」WeeklybossData_Xls.mopupReward 里配的奖池
// 逐池 RollRewardPool 抽取并真实入账（storage.BuildWeeklyBossMopupRewards
// 内部走 GrantRewardsLocked 并落盘），同一关只发一次。
//
// 【t16 D1：拒绝分支回真实错误码，不再一律 Success】
//
// 旧实现在所有拒绝分支都回 Err_Success + 空 rewards，把「配表没配奖池」
// 「本周没进度」「已经领过」这三种完全不同的结果压成同一个「成功但什么都没给」，
// 玩家与日志都无法区分，也无法据此收敛客户端状态。
//
// 现在按真实语义回**非 Success**，每个码在客户端都有现成通路与 i18n 文案：
//   - UIWeekBossCtrl.lua:189-194 OnGetMopUpRewardCallBack 只在 Success 时
//     调 ShowMopUpReward 并 ResetTempWeeklyBossMopUp；非 Success 不开面板
//     （所以不会出现「弹了空奖励面板」）。
//   - DataManager.lua:4403-4413 非 Success 走 ErrorMessageHandler
//     -> NetErrorMsgManager.lua:4-14 ShowErrorMsg -> 弹
//     "Neterrormsg_msg_<code>"，文案见
//     client_dump/lua/Game/Excel/I18nData_Xls.lua:13816(11000 奖励已领取)、
//     :13828(13003 该等级没有奖励)、:13841(14001 数据异常，请重启游戏)。
//
// 本客户端**没有 16001 专用**文案，所以只能用这三个通用码（不发明新码）。
//
// 映射（与 storage 侧哨兵注释一一对应）：
//
//	ErrWeeklyBossNoConfig / NoProgress / NothingToMopup -> 14001 数据异常
//	ErrWeeklyBossMopupClaimed                            -> 11000 奖励已领取
//	ErrWeeklyBossNoMopupPool                             -> 13003 该等级没有奖励
//	    （配表事实：group11-15 的 50 个关卡没配 mopupReward；
//	     是「该组没配奖池」，不是「玩法禁止扫荡」）
//
// 拒绝时**不消耗任何状态**：storage 侧所有 error 分支都在写 MopupClaimed 与
// saveLocked 之前，玩家修正/下周重置后可重试。
func (h *PveHandler) HandleGetMopUpReward(uid int32, req *pb.GetMopUpReward) (*pb.GetMopUpReward_S2C, error) {
	rewards, granted, err := h.store.BuildWeeklyBossMopupRewards(uid)
	if err != nil {
		code := int32(pb.ErrorEnum_ErrorEnum_WeeklyBossNotFind) // 14001 默认：数据异常
		switch {
		case errors.Is(err, storage.ErrWeeklyBossMopupClaimed):
			code = int32(pb.ErrorEnum_ErrorEnum_GetRepeat) // 11000 奖励已领取
			log.Printf("[WEEKLYBOSS] 16001 uid=%d 本周扫荡奖励已领取，回 %d（不重复发放）", uid, code)
		case errors.Is(err, storage.ErrWeeklyBossNoMopupPool):
			code = int32(pb.ErrorEnum_ErrorEnum_NoReward) // 13003 该等级没有奖励
			log.Printf("[WEEKLYBOSS] 16001 uid=%d 历史最高关所在组未配 mopupReward 奖池，回 %d（配表缺池）", uid, code)
		case errors.Is(err, storage.ErrWeeklyBossNoConfig):
			log.Printf("[WEEKLYBOSS] 16001 uid=%d 配表未加载，回 %d（部署故障）", uid, code)
		case errors.Is(err, storage.ErrWeeklyBossNoProgress), errors.Is(err, storage.ErrWeeklyBossNothingToMopup):
			log.Printf("[WEEKLYBOSS] 16001 uid=%d 无历史最高关，回 %d（无进度可扫荡）", uid, code)
		default:
			log.Printf("[WEEKLYBOSS] 16001 uid=%d 扫荡失败，回 %d: %v", uid, code, err)
		}
		return &pb.GetMopUpReward_S2C{
			ErrorCode: proto.Int32(code),
			Rewards:   []*pb.Reward{},
		}, nil
	}

	if len(rewards) == 0 && granted == nil {
		log.Printf("[WEEKLYBOSS] 16001 uid=%d 奖池全为空奖行，零发放", uid)
	}
	return &pb.GetMopUpReward_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
		Rewards:   rewards,
	}, nil
}
