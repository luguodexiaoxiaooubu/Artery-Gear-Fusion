package storage

import (
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

// t209：代理作战（多次挂机，MOH = MultipleOnHook）会话聚合。
//
// 语义边界：本文件不是收益计算器，而是 2003 已发放事实的流水账。
// 挂机期间客户端每打完一场都会发 2003（SettleAccounts），服务端
// SettleBattle 已经真实扣体力、发奖励、加战姬经验并升级；6029
// （OfflineSettleAccounts）只把这些已发生的事实聚合回放给结束面板
// （UIMultipleOnHookEndCtrl）。所以这里不需要挂机专用收益配表，也不得凭空造数。
//
// 生命周期：
//
//	3008="1"（SetOption，CONST.SETTING_TYPE.IS_MULTIPLE_ONHOOKING）
//	    → StartMOHSession：快照起点等级/编队战姬等级好感，开始记流水
//	每场 2003 成功 → RecordMOHSettle：追加一轮（按 SessionID 去重）
//	3008="0" → SealMOHSession：立即封存，当前战斗保留给玩家手动接管
//	当前战斗收口后 → 6029：只聚合停单前已提交轮次并消费会话
//
// 为什么 level 要「开始时快照」：offlineHistory.level 的语义是「挂机前等级」，
// 客户端拿它与当前等级比较决定是否显示「Lv.A ▶ B」箭头
// （client_dump/lua/UI/UIMap/UIMultipleOnHookEndCtrl.lua:596-599）。
const (
	// mohCoinStrength / mohCoinGold 见 client_dump/lua/Common/CONST.lua:574-577。
	mohCoinStrength = 1009
	mohCoinGold     = 1001
	// mohMaxRounds / mohMaxDurationSec 是防长会话撑爆存档的硬上限：
	// 超过后停止追加（面板仍回放已记录的回合）。
	mohMaxRounds      = 200
	mohMaxDurationSec = 12 * 3600
)

// MOH 人工停单由 10019 的两条固定通道共同表达。Transport 只用于服务端
// 幂等配对，不进入客户端协议。
const (
	MOHStopTransportTCP  = "tcp"
	MOHStopTransportHTTP = "http"
)

// MOHSessionStopRequest 是一次 10019 停单的服务端可见生命周期。
//
// PlaySessionID 只有 battle socket 能提供；HTTP 没有 10019 请求序号，
// 因此不能根据未证实的 HTTP 时钟去猜它属于哪场战斗。
type MOHSessionStopRequest struct {
	Transport     string
	PlaySessionID string
}

// MOHSessionStartRequest 是 10019(3008="1") 开启或更新代理作战的传输上下文。
//
// 客户端在 NO_INMAP 仅发 HTTP 10019（随后发 2002 isOfflineBattle=true），
// 在 INMAP 改设置时依次发 TCP 10019 + HTTP 10019（不发 2002）。
type MOHSessionStartRequest struct {
	Transport     string // MOHStopTransportTCP / MOHStopTransportHTTP / ""
	PlaySessionID string // TCP 当前 battle PlaySessionID；HTTP 为空
	SectionID     int32  // TCP 当前 state.sectionID；HTTP 为 0
}

var mohInstanceSeq atomic.Int64

func isBlankUnstartedMOHLocked(moh *model.MOHSession) bool {
	return moh != nil &&
		moh.SealedAt == 0 &&
		!moh.LegacyPendingStop &&
		moh.SectionID == 0 &&
		len(moh.Rounds) == 0 &&
		moh.PlaySessionID == ""
}

// isMOHEligibleBattleType 返回支持代理作战（MOH）的玩法类型白名单。
func isMOHEligibleBattleType(bType int32) bool {
	switch bType {
	case 0, 1, 2, 3, 4, 5, 8, 9, 10, 11:
		return true
	default:
		return false
	}
}

// IsMOHSectionUnlocked 检查指定关卡是否满足代理作战（MOH）的星级/通关解锁门槛：
//   - 真源：I18nData_Xls_1.lua:12350 NoviceGuideDialog_desc_28007 + UITeamInfoCtrl.lua:1734-1812
//   - 主线剧情（battleType==1，或 battleType==0 且属于主线普通/困难章）：需通关且达成满星（常规 3 星）；
//   - 其它支持挂机的玩法（材料/讨伐/资源本/活动关/迷宫/塔/周BOSS/暗区）：需曾通关该关卡。
func (s *Store) IsMOHSectionUnlocked(uid, sectionID, battleType int32) bool {
	if s == nil || uid <= 0 || sectionID <= 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.isMOHSectionUnlockedLocked(s.playerPveStates[uid], sectionID, battleType)
}

func (s *Store) isMOHSectionUnlockedLocked(pve *model.PlayerPveState, sectionID, battleType int32) bool {
	if pve == nil || sectionID <= 0 || !isMOHEligibleBattleType(battleType) {
		return false
	}
	cfg := config.GetConfigManager()

	findMainSection := func() *model.PlayerSection {
		if cfg != nil {
			if secCfg, ok := cfg.GetSection(sectionID); ok && secCfg != nil && secCfg.Chapter > 0 {
				if ch := pve.Chapters[secCfg.Chapter]; ch != nil {
					if sec := ch.Sections[sectionID]; sec != nil {
						return sec
					}
				}
			}
		}
		for _, ch := range pve.Chapters {
			if ch == nil {
				continue
			}
			if sec := ch.Sections[sectionID]; sec != nil {
				return sec
			}
		}
		return nil
	}

	isMainThreeStar := func(sec *model.PlayerSection) bool {
		if sec == nil {
			return false
		}
		if sec.State != model.SectionStatePass && sec.PassCount <= 0 {
			return false
		}
		wantStars := 3
		if cfg != nil {
			if secCfg, ok := cfg.GetSection(sectionID); ok && secCfg != nil {
				if len(secCfg.SectionStar) == 0 {
					return true
				}
				wantStars = len(secCfg.SectionStar)
			}
		}
		achieved := 0
		for _, st := range sec.Stars {
			if st != nil && st.Achieved {
				achieved++
			}
		}
		if achieved >= wantStars {
			return true
		}
		bitMask := int32((1 << uint(wantStars)) - 1)
		return bitMask > 0 && (sec.StarBits&bitMask) == bitMask
	}

	isMaterialCleared := func() bool {
		if pve.Materials == nil {
			return false
		}
		mat := pve.Materials[sectionID]
		return mat != nil && (mat.Cleared || mat.PassCount > 0)
	}

	isCounterfeitCleared := func() bool {
		if pve.Counterfeits == nil {
			return false
		}
		cf := pve.Counterfeits[sectionID]
		return cf != nil && (cf.ClearedToday || cf.DailyPassCount > 0)
	}

	isEventQuestCleared := func() bool {
		if pve.EventQuests == nil {
			return false
		}
		if cfg != nil {
			if eq, ok := cfg.GetEventQuest(sectionID); ok && eq != nil && eq.EventQuestGroup > 0 {
				if grp := pve.EventQuests[eq.EventQuestGroup]; grp != nil {
					for _, id := range grp.ClearedSections {
						if id == sectionID {
							return true
						}
					}
				}
				return false
			}
		}
		for _, grp := range pve.EventQuests {
			if grp == nil {
				continue
			}
			for _, id := range grp.ClearedSections {
				if id == sectionID {
					return true
				}
			}
		}
		return false
	}

	isActivityCleared := func() bool {
		if pve.ActivitySections != nil {
			if sec := pve.ActivitySections[sectionID]; sec != nil && (sec.State == model.SectionStatePass || sec.PassCount > 0) {
				return true
			}
		}
		if sec := findMainSection(); sec != nil && (sec.State == model.SectionStatePass || sec.PassCount > 0) {
			return true
		}
		return false
	}

	isMazeCleared := func() bool {
		if pve.Mazes == nil {
			return false
		}
		mz := pve.Mazes[sectionID]
		return mz != nil && mz.Completion >= 100
	}

	isSpireCleared := func() bool {
		if pve.Spire != nil {
			for _, id := range pve.Spire.ClearFloors {
				if id == sectionID {
					return true
				}
			}
		}
		for _, tw := range pve.ThreeColorTowers {
			if tw == nil {
				continue
			}
			for _, id := range tw.ClearFloors {
				if id == sectionID {
					return true
				}
			}
		}
		return false
	}

	isWeeklyBossCleared := func() bool {
		if pve.WeeklyBoss == nil {
			return false
		}
		for _, id := range pve.WeeklyBoss.ClearLevels {
			if id == sectionID {
				return true
			}
		}
		return false
	}

	isDarkAreaCleared := func() bool {
		for _, da := range pve.DarkAreas {
			if da == nil {
				continue
			}
			for _, id := range da.ClearFloors {
				if id == sectionID {
					return true
				}
			}
		}
		return false
	}

	switch battleType {
	case BattleTypeMain:
		return isMainThreeStar(findMainSection())
	case BattleTypeMaze:
		return isMazeCleared()
	case BattleTypeMaterial:
		return isMaterialCleared()
	case BattleTypeCounterfeit:
		return isCounterfeitCleared()
	case BattleTypeSpire:
		return isSpireCleared()
	case BattleTypeEventQuest:
		return isEventQuestCleared()
	case BattleTypeTimeMain:
		return isActivityCleared()
	case WeeklyBossBattleType:
		return isWeeklyBossCleared()
	case BattleTypeDarkArea:
		return isDarkAreaCleared()
	case 0:
		// 历史省略 type 兜底：若属于主线章节须满 3 星，否则命中任一已通关记录即放行。
		if cfg != nil {
			if secCfg, ok := cfg.GetSection(sectionID); ok && secCfg != nil {
				if chCfg, cok := cfg.GetChapter(secCfg.Chapter); cok && chCfg != nil && (chCfg.Type == 1 || chCfg.Type == 2) {
					return isMainThreeStar(findMainSection())
				}
			}
		}
		return isCounterfeitCleared() || isMaterialCleared() || isEventQuestCleared() ||
			isActivityCleared() || isMazeCleared() || isSpireCleared() ||
			isWeeklyBossCleared() || isDarkAreaCleared() || isMainThreeStar(findMainSection())
	default:
		return false
	}
}

func (s *Store) mohSetOnHookingOptionLocked(uid int32, val string) {
	p := s.players[uid]
	if p == nil {
		return
	}
	if p.Options == nil {
		p.Options = make(map[int32]string, 4)
	}
	p.Options[optKeyOnHooking] = val
}

func (s *Store) clearMOHStateLocked(uid int32, pve *model.PlayerPveState, reason string) {
	hadMOH := pve != nil && (pve.MOHSession != nil || pve.MOHFinalReport != nil)
	p := s.players[uid]
	hadOptOn := p != nil && p.Options != nil && p.Options[optKeyOnHooking] == "1"
	if !hadMOH && !hadOptOn {
		return
	}
	oldSection := int32(0)
	oldRounds := 0
	if pve != nil {
		if pve.MOHSession != nil {
			oldSection = pve.MOHSession.SectionID
			oldRounds = len(pve.MOHSession.Rounds)
			pve.MOHSession = nil
		}
		pve.MOHFinalReport = nil
	}
	s.mohClearOnHookingOptionLocked(uid)
	s.savePlayerLocked(uid)
	log.Printf("[MOH] cleared session uid=%d reason=%s old_section=%d old_rounds=%d",
		uid, reason, oldSection, oldRounds)
}

func (s *Store) newMOHSessionLocked(
	uid int32,
	pve *model.PlayerPveState,
	sectionID, squadID, battleType, type1, type2, type3 int32,
	playSessionID string,
) *model.MOHSession {
	now := time.Now().Unix()
	if pve.MOHFinalReport != nil {
		log.Printf("[MOH] discard stale final report on new MOH uid=%d instance=%s play_session=%s",
			uid, pve.MOHFinalReport.InstanceID, pve.MOHFinalReport.PlaySessionID)
		pve.MOHFinalReport = nil
	}
	moh := &model.MOHSession{
		InstanceID:    newMOHInstanceID(uid),
		StartedAt:     now,
		SectionID:     sectionID,
		SquadID:       squadID,
		BattleType:    battleType,
		Type1:         type1,
		Type2:         type2,
		Type3:         type3,
		PlaySessionID: playSessionID,
		AgStart:       s.mohSnapshotAgStartLocked(uid, squadID),
		SupStart:      s.mohSupportHeartStartLocked(uid),
		// t211：面板选项随 3008="1" 同包上传，此刻一次性快照，
		// 之后的每轮停止判定与自动处理都读这份快照（仅 INMAP 3002 允许中途更新）。
		Settings: s.mohSettingsLocked(uid),
	}
	if p := s.players[uid]; p != nil {
		moh.StartLevel = p.Level
		moh.StartExp = p.CurExp
	}
	return moh
}

// StartMOHSession 处理 3008="1"：开启（或复用）一次挂机会话。
func (s *Store) StartMOHSession(uid int32) error {
	return s.StartMOHSessionForTransport(uid, MOHSessionStartRequest{})
}

// StartMOHSessionForTransport 处理 3008="1"（HTTP + TCP 双通道）：
//   - 空白未开打会话（NO_INMAP 重复确认/网络重试）→ 复用并刷新设置快照；
//   - TCP INMAP 同关活跃会话 → 复用并刷新 AgainWhenFailed（保留 Rounds/StartLevel/AgStart/Count）；
//   - HTTP 且 ActiveSession 同关（INMAP 第二帧，含第 2 轮走路时 Settled 态）→ 同上复用；
//   - 跨关或已脱离旧关的残留会话 → 替换并新建全新会话，防止旧关轮次串到新关。
func (s *Store) StartMOHSessionForTransport(uid int32, req MOHSessionStartRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve, ok := s.playerPveStates[uid]
	if !ok || pve == nil {
		pve = s.initDefaultPveState(uid)
		s.playerPveStates[uid] = pve
	}

	sectionID, squadID, battleType := int32(0), int32(0), int32(0)
	type1, type2, type3 := int32(0), int32(0), int32(0)
	playSessionID := ""
	if sess := pve.ActiveSession; sess != nil && sess.State != model.BattleSessionSettled {
		if req.SectionID == 0 || sess.SectionID == req.SectionID {
			// 已结算（Settled）的 ActiveSession 只是上一场战斗的残影，绝不能继承它的
			// SectionID / SquadID / BattleType：切换编队后 10019(3008="1") 若先于 2002
			// 到达，旧队的 SquadID 与 AgStart 快照会让 PatchMOHSquad 误判为「已绑定旧队」
			// 而提前 return，进而把新队结算 agExp 全部滤空。
			sectionID, squadID, battleType = sess.SectionID, sess.SquadID, sess.BattleType
			type1, type2, type3 = sess.Type1, sess.Type2, sess.Type3
			playSessionID = sess.SessionID
		}
	}
	if sectionID == 0 && req.SectionID != 0 {
		sectionID = req.SectionID
	}
	if playSessionID == "" && req.PlaySessionID != "" {
		playSessionID = req.PlaySessionID
	}
	type1, type2, type3 = resolveMOHActivityTypes(sectionID, battleType, type1, type2, type3)

	if moh := pve.MOHSession; moh != nil && moh.SealedAt == 0 && !moh.LegacyPendingStop {
		blank := isBlankUnstartedMOHLocked(moh)
		canReuse := false
		if blank {
			canReuse = true
		} else if req.Transport == MOHStopTransportTCP {
			canReuse = true
			if req.SectionID != 0 && moh.SectionID != 0 && moh.SectionID != req.SectionID {
				canReuse = false
			} else if req.PlaySessionID != "" && moh.PlaySessionID != "" && moh.PlaySessionID != req.PlaySessionID &&
				pve.ActiveSession != nil && pve.ActiveSession.SessionID != moh.PlaySessionID {
				canReuse = false
			}
		} else if moh.SectionID != 0 && pve.ActiveSession != nil && pve.ActiveSession.SectionID == moh.SectionID {
			canReuse = true
		}

		if canReuse {
			if moh.InstanceID == "" {
				moh.InstanceID = newMOHInstanceID(uid)
			}
			if moh.SectionID == 0 {
				moh.SectionID = sectionID
			}
			prevSquadID := moh.SquadID
			if moh.SquadID == 0 {
				moh.SquadID = squadID
			}
			if moh.BattleType == 0 {
				moh.BattleType = battleType
			}
			moh.Type1, moh.Type2, moh.Type3 = resolveMOHReportTypesLocked(pve, moh.SectionID, moh.BattleType, moh.Type1, moh.Type2, moh.Type3)
			if len(moh.AgStart) == 0 || (prevSquadID == 0 && moh.SquadID > 0 && len(moh.Rounds) == 0) {
				moh.AgStart = s.mohSnapshotAgStartLocked(uid, moh.SquadID)
			}
			if len(moh.SupStart) == 0 {
				moh.SupStart = s.mohSupportHeartStartLocked(uid)
			}
			if blank || moh.Settings == nil {
				moh.Settings = s.mohSettingsLocked(uid)
			} else {
				moh.Settings.AgainWhenFailed = mohIntOption(s.players[uid], optKeyAgainWhenFailed) == 1
				moh.Settings.ContinueOffline = mohIntOption(s.players[uid], optKeyMultipleOffline) == 1
			}
			if moh.PlaySessionID == "" && playSessionID != "" {
				moh.PlaySessionID = playSessionID
			}
			s.savePlayerLocked(uid)
			return nil
		}

		activeSection := int32(0)
		if pve.ActiveSession != nil {
			activeSection = pve.ActiveSession.SectionID
		}
		log.Printf("[MOH] replace stale session uid=%d old_section=%d old_rounds=%d active_section=%d transport=%s",
			uid, moh.SectionID, len(moh.Rounds), activeSection, req.Transport)
	}

	moh := s.newMOHSessionLocked(uid, pve, sectionID, squadID, battleType, type1, type2, type3, playSessionID)
	pve.MOHSession = moh
	s.savePlayerLocked(uid)
	log.Printf("[MOH] start uid=%d section=%d squad=%d type=%d level=%d ags=%d sup=%d count=%d againFailed=%v stopMaxLv=%v sellEquip=%d/%d sellAG=%d buyPower=%d",
		uid, sectionID, squadID, battleType, moh.StartLevel, len(moh.AgStart), len(moh.SupStart),
		moh.Settings.Count, moh.Settings.AgainWhenFailed, moh.Settings.StopAtMaxLv,
		moh.Settings.AutoSellEquip, moh.Settings.AutoSellEquipQ, moh.Settings.AutoSellAG, moh.Settings.AutoBuyStrength)
	return nil
}

// ReconcileMOHOnChoiceSection 在 2002 ChoiceSection 校验全部通过并创建新 BattleSession 后原子对齐 MOH 状态。
func (s *Store) ReconcileMOHOnChoiceSection(
	uid int32,
	isOfflineBattle *bool,
	sectionID, squadID, battleType, type1, type2, type3 int32,
	playSessionID string,
	isTrial bool,
	usePowerItemOpt ...bool,
) {
	if s == nil || uid <= 0 {
		return
	}
	usePowerItem := len(usePowerItemOpt) > 0 && usePowerItemOpt[0]
	s.mu.Lock()
	defer s.mu.Unlock()

	pve, ok := s.playerPveStates[uid]
	if !ok || pve == nil {
		pve = s.initDefaultPveState(uid)
		s.playerPveStates[uid] = pve
	}

	bindBlank := func(moh *model.MOHSession) {
		if moh.InstanceID == "" {
			moh.InstanceID = newMOHInstanceID(uid)
		}
		moh.SectionID = sectionID
		if squadID > 0 {
			moh.SquadID = squadID
		}
		moh.BattleType = battleType
		moh.Type1, moh.Type2, moh.Type3 = resolveMOHReportTypesLocked(pve, sectionID, battleType, type1, type2, type3)
		moh.PlaySessionID = playSessionID
		moh.UsePowerItem = usePowerItem
		moh.AgStart = s.mohSnapshotAgStartLocked(uid, moh.SquadID)
		if len(moh.SupStart) == 0 {
			moh.SupStart = s.mohSupportHeartStartLocked(uid)
		}
		if moh.Settings == nil {
			moh.Settings = s.mohSettingsLocked(uid)
		}
		pve.MOHFinalReport = nil
	}

	eligible := !isTrial && isMOHEligibleBattleType(battleType) && s.isMOHSectionUnlockedLocked(pve, sectionID, battleType)

	// 1. 显式开启代理作战（2002 isOfflineBattle=true）且玩法支持 MOH：
	//    若已有空白未开打会话则绑定；否则一律强制重建全新会话（即使旧会话恰好也是同关）。
	if isOfflineBattle != nil && *isOfflineBattle && eligible {
		if isBlankUnstartedMOHLocked(pve.MOHSession) {
			bindBlank(pve.MOHSession)
		} else {
			if pve.MOHSession != nil {
				log.Printf("[MOH] 2002(isOfflineBattle=true) replacing prior session uid=%d old_section=%d old_rounds=%d old_sealed=%d -> new_section=%d squad=%d",
					uid, pve.MOHSession.SectionID, len(pve.MOHSession.Rounds), pve.MOHSession.SealedAt, sectionID, squadID)
			}
			repType1, repType2, repType3 := resolveMOHReportTypesLocked(pve, sectionID, battleType, type1, type2, type3)
			moh := s.newMOHSessionLocked(uid, pve, sectionID, squadID, battleType, repType1, repType2, repType3, playSessionID)
			moh.UsePowerItem = usePowerItem
			pve.MOHSession = moh
		}
		s.mohSetOnHookingOptionLocked(uid, "1")
		s.savePlayerLocked(uid)
		return
	}

	// 2. wire 省略 isOfflineBattle（nil），且玩法支持 MOH 且存在刚创建的空白未开打会话
	//    （兼容历史单测先 StartMOHSession 再调省略 field 10 的 2002）。
	if isOfflineBattle == nil && eligible && isBlankUnstartedMOHLocked(pve.MOHSession) {
		bindBlank(pve.MOHSession)
		s.savePlayerLocked(uid)
		return
	}

	// 3. 手动进战（isOfflineBattle=false）、试用/不支持挂机玩法、或省略 field 10 且无空白会话：
	//    清理残留 MOHSession / MOHFinalReport 并同步落盘 Options[3008]="0"。
	s.clearMOHStateLocked(uid, pve, "2002_non_moh")
}

// AbortPendingMOHOnChoiceReject 在 2002 拒绝（如体力不足/关卡锁定/次数用尽）时回收刚由 10019 创建的
// 空白未开打 MOH 会话，对齐客户端 DataManager.lua:2241 CheckOnHookEnd() 本地清 3008="0" 不发 10019 的语义。
func (s *Store) AbortPendingMOHOnChoiceReject(uid int32, isOfflineBattle *bool) {
	if s == nil || uid <= 0 || isOfflineBattle == nil || !*isOfflineBattle {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil || !isBlankUnstartedMOHLocked(pve.MOHSession) {
		return
	}
	pve.MOHSession = nil
	s.mohClearOnHookingOptionLocked(uid)
	s.savePlayerLocked(uid)
	log.Printf("[MOH] abort blank pending session on 2002 reject uid=%d", uid)
}

// ClearMOHSessionForNonMOHEntry 供非 2002 特殊进战入口（220005/320004/230020）原子清理残留
// MOH 会话、终战快照与 Options[3008]="0"。
func (s *Store) ClearMOHSessionForNonMOHEntry(uid int32, reason string) {
	if s == nil || uid <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	s.clearMOHStateLocked(uid, pve, reason)
}

func newMOHInstanceID(uid int32) string {
	return fmt.Sprintf("moh-%d-%d-%d", uid, time.Now().UnixNano(), mohInstanceSeq.Add(1))
}

// CreateBattleSessionForChoice 是 2002 铸造新游玩实例的原子入口。
//
// 新 SessionID 一旦落为 ActiveSession，任何属于旧游玩实例的终战快照都必须
// 在同一把锁内丢弃，避免玩家选新关或同关开新局后，旧终战战报仍劫持新局。
// 返回克隆，调用方不能借返回值绕过 store 锁修改当前实例。
func (s *Store) CreateBattleSessionForChoice(
	uid int32,
	sectionID, squadID, battleType int32,
	host string,
	port int32,
	acceptedMultipleReward ...int32,
) *model.BattleSession {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve, ok := s.playerPveStates[uid]
	if !ok || pve == nil {
		pve = s.initDefaultPveState(uid)
		s.playerPveStates[uid] = pve
	}
	// Batch 6B Wave2 round1：GVG 230020 开新局时，必须在同一把锁内丢弃
	// 上一局尚未结算的 6019 结果与伤害遥测。否则客户端未跑 6019 直接发
	// 230030 时，会读到上一局的胜利/伤害（BattleID 恒为 23999998，仅靠
	// BattleID 校验无法区分局次），白拿积分/奖章并误扣本局目标据点血量。
	if battleType == BattleTypeGuildGvg {
		s.discardGvgRoundStateLocked(uid)
	}
	sess := s.mintBattleSessionLocked(uid, sectionID, squadID, battleType, host, port)
	if len(acceptedMultipleReward) > 0 && acceptedMultipleReward[0] > 1 {
		sess.MultipleReward = acceptedMultipleReward[0]
	}
	pve.ActiveSession = sess
	s.ClearChatLoginPending(uid)
	if final := pve.MOHFinalReport; final != nil && final.PlaySessionID != sess.SessionID {
		log.Printf("[MOH] discard final report on 2002 new play uid=%d old_play_session=%s new_play_session=%s",
			uid, final.PlaySessionID, sess.SessionID)
		pve.MOHFinalReport = nil
	}
	s.savePlayerLocked(uid)
	return cloneBattleSession(sess)
}

// SetBattleSessionTypes 记录 2002 ChoiceSection 带入的 type1/type2/type3（限时活动主活动/子活动/章节 ID 等），
// 供 6001 EnterSection_S2C 原样回填，避免客户端 DataManager.HandleEnterSection(TimeMain)
// 查 TimeevntsubData_Xls.GetExcelData(msg.type2) 为 nil 崩溃并卡死在 32% 加载界面。
func (s *Store) SetBattleSessionTypes(uid int32, sessionID string, type1, type2, type3 int32) {
	if s == nil || uid <= 0 || sessionID == "" || (type1 == 0 && type2 == 0 && type3 == 0) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	changed := false
	if sess := s.battleSessions[sessionID]; sess != nil && sess.UID == uid {
		sess.Type1, sess.Type2, sess.Type3 = type1, type2, type3
		changed = true
	}
	if pve := s.playerPveStates[uid]; pve != nil && pve.ActiveSession != nil && pve.ActiveSession.SessionID == sessionID {
		pve.ActiveSession.Type1, pve.ActiveSession.Type2, pve.ActiveSession.Type3 = type1, type2, type3
		if moh := pve.MOHSession; moh != nil && moh.SealedAt == 0 && !moh.LegacyPendingStop &&
			(moh.SectionID == 0 || moh.SectionID == pve.ActiveSession.SectionID) {
			if moh.Type1 == 0 {
				moh.Type1 = type1
			}
			if moh.Type2 == 0 {
				moh.Type2 = type2
			}
			if moh.Type3 == 0 {
				moh.Type3 = type3
			}
		}
		changed = true
	}
	if changed {
		s.savePlayerLocked(uid)
	}
}

// SealMOHSession 是旧调用入口。没有跨通道路由信息时，它表示通用人工停单。
func (s *Store) SealMOHSession(uid int32) error {
	return s.SealMOHSessionForTransport(uid, MOHSessionStopRequest{})
}

// SealMOHSessionForTransport 处理 3008="0"。
//
// 人工停单的边界是调用本函数时的存档事务：
//   - 该事务先提交：立即封存，停单时仍在进行的战斗不再走 SettleOnHookRound；
//   - 某轮结算先提交：Rounds 里保留该轮，6029 正常回放。
//
// 客户端会对同一次点击交叉发送 TCP/HTTP 两份 10019。两份请求没有共同
// 请求序号；只有 TCP 携带的 PlaySessionID 能精确证明生命周期。HTTP 无法
// 精确归因时保留停单语义，不依据通道先后猜测陈旧请求。
func (s *Store) SealMOHSessionForTransport(uid int32, req MOHSessionStopRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		s.mohClearOnHookingOptionLocked(uid)
		s.savePlayerLocked(uid)
		return nil
	}
	moh := pve.MOHSession
	if moh.SealedAt != 0 {
		return nil
	}
	// 旧 TCP 副本若与当前会话绑定的游玩实例不同，不能封存新会话。HTTP
	// 没有实例字段，无法在这里做同类精确判断。
	if req.PlaySessionID != "" && moh.PlaySessionID != "" && req.PlaySessionID != moh.PlaySessionID {
		log.Printf("[MOH] stale TCP stop ignored uid=%d instance=%s request_play_session=%s current_play_session=%s",
			uid, moh.InstanceID, req.PlaySessionID, moh.PlaySessionID)
		return nil
	}
	if moh.InstanceID == "" {
		moh.InstanceID = newMOHInstanceID(uid)
	}
	now := time.Now().Unix()
	moh.SealedAt = now
	moh.ManualStoppedAt = now
	pve.MOHLastStop = &model.MOHStopReceipt{
		PlaySessionID: moh.PlaySessionID,
		StoppedAt:     now,
	}
	s.mohClearOnHookingOptionLocked(uid)
	s.savePlayerLocked(uid)
	log.Printf("[MOH] manual stop uid=%d rounds=%d transport=%s play_session=%s",
		uid, len(moh.Rounds), req.Transport, moh.PlaySessionID)
	return nil
}

// PatchMOHPlaySession 把服务端 6013 绑定的游玩实例补进当前 MOH 会话。
// 每轮新战斗都会得到新的 PlaySessionID；停单后或跨关实例不再更新。
func (s *Store) PatchMOHPlaySession(uid int32, playSessionID string) {
	s.PatchMOHPlaySessionForSection(uid, 0, playSessionID)
}

// PatchMOHPlaySessionForSection 在校验关卡一致后把游玩实例补进当前 MOH 会话。
func (s *Store) PatchMOHPlaySessionForSection(uid, sectionID int32, playSessionID string) {
	if playSessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil || pve.MOHSession.SealedAt != 0 || pve.MOHSession.LegacyPendingStop {
		return
	}
	moh := pve.MOHSession
	if moh.SectionID != 0 && sectionID != 0 && moh.SectionID != sectionID {
		log.Printf("[MOH] skip play session patch uid=%d: section mismatch (session=%d req=%d play=%s)",
			uid, moh.SectionID, sectionID, playSessionID)
		return
	}
	if sess := s.battleSessions[playSessionID]; sess != nil && moh.SectionID != 0 && sess.SectionID != 0 && moh.SectionID != sess.SectionID {
		log.Printf("[MOH] skip play session patch uid=%d: battleSession section mismatch (moh=%d battleSession=%d play=%s)",
			uid, moh.SectionID, sess.SectionID, playSessionID)
		return
	}
	moh.PlaySessionID = playSessionID
}

// MOHManualStopBlocks 只按真实 PlaySessionID 返回人工停单后的手动接管窗口。
// 没有实例 ID 时绝不按 section 常驻阻断，否则同关后续普通 6022 会被误伤。
// 上一停止回执优先于当前 MOH 会话：新 MOH 已开启但旧 battle 连接仍存活时，
// 旧连接继续被阻断，新连接使用新的 PlaySessionID 不受影响。
func (s *Store) MOHManualStopBlocks(uid int32, playSessionID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if playSessionID == "" {
		return false
	}
	pve := s.playerPveStates[uid]
	if pve == nil {
		return false
	}
	if last := pve.MOHLastStop; last != nil && last.PlaySessionID == playSessionID {
		return true
	}
	if moh := pve.MOHSession; moh != nil {
		return moh.PlaySessionID == playSessionID && (moh.ManualStoppedAt != 0 || moh.LegacyPendingStop)
	}
	return false
}

// MOHSessionRounds 返回当前挂机会话已完成的轮次（无会话 = 0）。
//
// 语义是「已完成场数」，与 MOHSessionRoundNo（「本场是第几场」，1 基）分工不同：
// 6001 回包的 offline.num 发的是后者（t227 起，见 network/tcp_cmd_section.go）；
// 本方法留给「战报/结束面板已完成 N 次」这类统计口径与测试断言。
// 服务端曾长期回 0（旧硬编码）会让面板永远 0/N，且 30 次上限永远触发不了。
func (s *Store) MOHSessionRounds(uid int32) int32 {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return 0
	}
	return int32(len(pve.MOHSession.Rounds))
}

// MOHSessionRoundNo 返回「本场是第几场」（1 基），无会话返回 0（t227）。
//
// 与 MOHSessionRounds 的分工：后者是**已完成**场数（战报编号、结束面板「完成战斗 N 次」
// 用它），而 6001 回包 offlineOption.num 的客户端语义是「第几场」：
//   - client_dump/lua/UI/UIMap/UIMapCtrl.lua:124 直接拿它套 I18n「moh_start_tip」
//     （I18nData_Xls_1.lua:12507 value="第%d场开始"）—— 发 0 就会显示「第0场开始」；
//   - client_dump/lua/Logic/MultipleOnHookControl.lua:118 与 :132 用
//     GetCurrentOnHookCount() >= ONHOOK_COUNT 判停：1 基时第 30 场收口正好停住，
//     0 基则要等第 31 场，多打一轮；
//   - client_dump/lua/UI/UIMap/UIMultipleOnHookCtrl.lua:80 悬浮窗显示「N/共 M 次」。
func (s *Store) MOHSessionRoundNo(uid int32) int32 {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return 0
	}
	return int32(len(pve.MOHSession.Rounds)) + 1
}

// MOHSessionRoundNoForSection 返回指定关卡下「本场是第几场」（1 基），
// 无会话、已封存、旧停单态或会话属于其他关卡时返回 0。
func (s *Store) MOHSessionRoundNoForSection(uid, sectionID int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return 0
	}
	moh := pve.MOHSession
	if moh.SealedAt != 0 || moh.LegacyPendingStop {
		return 0
	}
	if sectionID != 0 && moh.SectionID != sectionID {
		return 0
	}
	return int32(len(moh.Rounds)) + 1
}

// IsMOHSessionActive 返回是否存在未封存的代理作战（MOH）会话。
//
// t24：6019 清场分支靠它区分「普通主线连推 6014 切波」与「代理作战按地图事件逐场打」。
// 代理作战期间客户端不发 2003、由服务端逐轮结算（SettleOnHookRound），地图事件点
// 必须各自触发一次；若仍沿用 6014 跨事件连推，会把 301/501/701 三场并成一场、
// 客户端随后在 501/701 重复触发同一场已结算战斗（16:07:37 日志的 replay 环）。
func (s *Store) IsMOHSessionActive(uid int32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return false
	}
	return pve.MOHSession.SealedAt == 0 && !pve.MOHSession.LegacyPendingStop
}

// IsMOHSessionActiveForSection 返回「该玩家在**这一张图**上是否处于代理作战」。
//
// 与 IsMOHSessionActive 的唯一区别是多比一次 section。6019 清场分支必须用这一个：
//   - 会话所属 section 未绑定（moh.SectionID == 0）时按「未绑定/不生效」处理（返回 false），
//     避免进图前 3008="1" 提前设置导致 SectionID=0 误污染常规关卡；真实 SectionID 待 6001
//     EnterSection 触发 PatchMOHSection 精准回填后再绑定生效；
//   - 入参 sectionID == 0 时保留兼容判定（返回 true）；
//   - 会话 section 与当前 section 不同 ⇒ 玩家打的是另一张图，这次清场不是挂机轮次。
//
// 现场（2026-11-10 21:17:54–21:18:05）：会话绑 16110201（代理作战 2-1），玩家实际在
// 16100101（主线 1-1）打。tcp_cmd_battle.go 只按 uid 判定「代理作战中」，于是 1-1 打完
// 第一场（23010101）时 6014 切波被跳过、直接按收口推 6021，客户端在 21:18:05 补发
// 6004+6013 想打第二场（23010102），撞上「已有未结束战斗」门闩拿到 5017，此后
// 21:18:06–21:28:16 客户端 Unity 日志归零（卡死）。
func (s *Store) IsMOHSessionActiveForSection(uid, sectionID int32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return false
	}
	moh := pve.MOHSession
	if moh.SealedAt != 0 || moh.LegacyPendingStop {
		return false
	}
	if sectionID == 0 {
		return true
	}
	if moh.SectionID == 0 {
		return false
	}
	return moh.SectionID == sectionID
}

// GetMOHSamePlayReconnectSession 在同一次存档锁快照里证明“当前局仍可重连”。
//
// 调用方只能拿它决定 6001 是否恢复当前显式同关请求，不能据此复活旧局。
// 条件必须全部精确成立：
//   - ActiveSession 属于该 UID、正停在请求的同一关，且处理前 State=InBattle；
//   - MOH 未封存、未人工停单、未处于旧停单态，且绑定同一关；
//   - MOH.PlaySessionID 与 ActiveSession.SessionID 完全相等；
//   - 最近停单回执不属于这个游玩实例。
//
// 返回克隆，避免调用方在锁外改写存档里的可变会话对象。
func (s *Store) GetMOHSamePlayReconnectSession(uid, sectionID int32) (*model.BattleSession, bool) {
	if s == nil || uid == 0 || sectionID == 0 {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	pve := s.playerPveStates[uid]
	if pve == nil {
		return nil, false
	}
	sess := pve.ActiveSession
	if sess == nil ||
		sess.UID != uid ||
		sess.SectionID != sectionID ||
		sess.State != model.BattleSessionInBattle ||
		sess.SessionID == "" {
		return nil, false
	}
	moh := pve.MOHSession
	if moh == nil ||
		moh.SealedAt != 0 ||
		moh.ManualStoppedAt != 0 ||
		moh.LegacyPendingStop ||
		moh.SectionID != sectionID ||
		moh.PlaySessionID == "" ||
		moh.PlaySessionID != sess.SessionID {
		return nil, false
	}
	if last := pve.MOHLastStop; last != nil && last.PlaySessionID == sess.SessionID {
		return nil, false
	}
	return cloneBattleSession(sess), true
}

// GetMOHFinalReportReconnect 在单次读锁快照中证明“自动封单终战仍属于同一游玩实例”。
//
// 调用方必须先确认未封单同局续战不成立，再调用本方法。自动封单后胜利轮次的
// ActiveSession 已被真实结算置为 Settled，败北轮次仍为 InBattle，因此两者都
// 是合法的刚收口状态；Created/未知状态不接受。
func (s *Store) GetMOHFinalReportReconnect(uid, sectionID int32) (*model.MOHFinalReport, bool) {
	if s == nil || uid == 0 || sectionID == 0 {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	pve := s.playerPveStates[uid]
	if pve == nil {
		return nil, false
	}
	final := pve.MOHFinalReport
	if final == nil ||
		final.InstanceID == "" ||
		final.PlaySessionID == "" ||
		final.SectionID != sectionID ||
		final.SealedAt == 0 ||
		len(final.RspBytes) == 0 ||
		!mohAutomaticStopReason(final.Stopped) {
		return nil, false
	}

	sess := pve.ActiveSession
	if sess == nil ||
		sess.UID != uid ||
		sess.SectionID != sectionID ||
		sess.SessionID == "" ||
		sess.SessionID != final.PlaySessionID ||
		(sess.State != model.BattleSessionInBattle && sess.State != model.BattleSessionSettled) {
		return nil, false
	}

	if moh := pve.MOHSession; moh != nil {
		if moh.InstanceID != final.InstanceID ||
			moh.SealedAt == 0 ||
			moh.ManualStoppedAt != 0 ||
			moh.LegacyPendingStop ||
			moh.PlaySessionID != final.PlaySessionID {
			return nil, false
		}
	}
	if last := pve.MOHLastStop; last != nil && last.PlaySessionID == final.PlaySessionID {
		return nil, false
	}
	return cloneMOHFinalReport(final), true
}

// MOHSessionHistoryPb 返回当前挂机会话已完成轮次的战报列表（t212）。
//
// 消费点：6001 EnterSection 回包的 history 字段。客户端
// DataManager.lua:2382 SetMiddleReport(msg) 会把它转成「中间战报」
// （MultipleOnHookDataManager.lua:226-386），悬浮窗「战报」按钮打开的
// UIMultipleOnHookReportCtrl 直接读 GetMiddleReport()：列表为空即显示
// 「暂未有战报」。旧实现恒发空数组 ⇒ 挂机过程中永远看不到任何战报。
//
// 编号从 1 开始，与面板「第 N 回」一致（roundCount 取数组下标 i）。
func (s *Store) MOHSessionHistoryPb(uid int32) []*pb.OfflineBattleHistory {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return []*pb.OfflineBattleHistory{}
	}
	moh := pve.MOHSession
	out := make([]*pb.OfflineBattleHistory, 0, len(moh.Rounds))
	for i, r := range moh.Rounds {
		out = append(out, BuildMOHHistoryPb(int32(i+1), r))
	}
	return out
}

// MOHSessionHistoryPbForSection 返回指定关卡下当前活跃挂机会话已完成轮次的战报列表；
// 无会话、已封存、旧停单态或会话属于其他关卡时返回空列表，杜绝跨关/跨编队串历史。
func (s *Store) MOHSessionHistoryPbForSection(uid, sectionID int32) []*pb.OfflineBattleHistory {
	s.mu.RLock()
	defer s.mu.RUnlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return []*pb.OfflineBattleHistory{}
	}
	moh := pve.MOHSession
	if moh.SealedAt != 0 || moh.LegacyPendingStop {
		return []*pb.OfflineBattleHistory{}
	}
	if sectionID != 0 && moh.SectionID != sectionID {
		return []*pb.OfflineBattleHistory{}
	}
	out := make([]*pb.OfflineBattleHistory, 0, len(moh.Rounds))
	for i, r := range moh.Rounds {
		out = append(out, BuildMOHHistoryPb(int32(i+1), r))
	}
	return out
}

// MOHUsePowerItemForSection 返回指定关卡下当前活跃代理作战会话是否启用定向减能凭证（1060）。
func (s *Store) MOHUsePowerItemForSection(uid, sectionID int32) bool {
	if s == nil || uid <= 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return false
	}
	moh := pve.MOHSession
	if moh.SealedAt != 0 || moh.LegacyPendingStop {
		return false
	}
	if sectionID != 0 && moh.SectionID != 0 && moh.SectionID != sectionID {
		return false
	}
	return moh.UsePowerItem
}

// PatchMOHSection 用连接态补全会话的 section/battleType（T6）。
//
// 现场形态：3008="1" 在进图之前发出，那时 pve.ActiveSession 还是 nil，
// 会话的 section 只能留 0；6008（QuitSection）带回了真实 section，
// 这里补上，避免 offlineReport.sectionId=0 让面板查不到章节文案。
//
// 不落盘：紧接着的 6029（BuildOfflineSettleReply）会 saveLocked。
func (s *Store) PatchMOHSection(uid, sectionID, battleType int32) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil || pve.MOHSession.SealedAt != 0 || pve.MOHSession.LegacyPendingStop {
		return
	}
	moh := pve.MOHSession
	if sectionID != 0 && moh.SectionID != 0 && moh.SectionID != sectionID {
		return
	}
	if sectionID != 0 && moh.SectionID == 0 {
		moh.SectionID = sectionID
	}
	if battleType != 0 && moh.BattleType == 0 {
		moh.BattleType = battleType
	}
	moh.Type1, moh.Type2, moh.Type3 = resolveMOHReportTypesLocked(pve, moh.SectionID, moh.BattleType, moh.Type1, moh.Type2, moh.Type3)
}

func resolveMOHActivityTypes(sectionID, battleType, type1, type2, type3 int32) (int32, int32, int32) {
	if sectionID <= 0 || isNonActivityBattleType(battleType) {
		return type1, type2, type3
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return type1, type2, type3
	}
	isAct := battleType == 9
	if !isAct && battleType == 0 {
		if _, ok := cfg.ActivityChapterOfSection(sectionID); ok {
			isAct = true
		} else if meta, ok := cfg.ResolveActivitySectionMeta(sectionID, type2); ok && meta != nil && meta.SourceTable != "SectionData" {
			isAct = true
		}
	}
	if !isAct {
		return type1, type2, type3
	}
	return cfg.ResolveActivitySectionTypes(sectionID, type1, type2, type3)
}

func resolveMOHReportTypesLocked(pve *model.PlayerPveState, sectionID, battleType, type1, type2, type3 int32) (int32, int32, int32) {
	if pve != nil && pve.ActiveSession != nil && (sectionID == 0 || pve.ActiveSession.SectionID == sectionID) {
		if type1 == 0 {
			type1 = pve.ActiveSession.Type1
		}
		if type2 == 0 {
			type2 = pve.ActiveSession.Type2
		}
		if type3 == 0 {
			type3 = pve.ActiveSession.Type3
		}
	}
	return resolveMOHActivityTypes(sectionID, battleType, type1, type2, type3)
}

// PatchMOHSquad 用 2002 的真实出战编队补全挂机会话（t6）。
//
// 现场（18:56:45 [MOH] start uid=100004 section=10202 squad=0）：3008="1"
// 先于 2002 到达，StartMOHSession 读到的是上一场遗留的 squad=0 会话，
// moh.SquadID=0、AgStart 按 squadID<=0 快照（mohSquadGirlsLocked 取
// "第一个编队"，而 Go map 迭代序不保证是用户实际出战编队）。随后 2002
// 以真实编队建 BattleSession，这里把编队号补进 MOH 会话：
//   - moh.SquadID==0 → 记真实编队号；
//   - AgStart 为空，或与真实编队**零交集**（快照取错队）→ 按真实编队重快照。
//
// 有交集的快照保持不动（t209 幂等：网络重试/恢复挂机不得重置起点等级）；
// 试用等特殊编队号（findFormationLocked 查不到实体编队）一律忽略。
// 不落盘：6029（BuildOfflineSettleReply）聚合时 saveLocked。
func (s *Store) PatchMOHSquad(uid, squadID int32) {
	s.PatchMOHSquadForSection(uid, 0, squadID)
}

// PatchMOHSquadForSection 在校验关卡一致后用真实出战编队补全挂机会话。
func (s *Store) PatchMOHSquadForSection(uid, sectionID, squadID int32) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if squadID <= 0 || s.findFormationLocked(uid, squadID) == nil {
		return
	}
	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil || pve.MOHSession.SealedAt != 0 || pve.MOHSession.LegacyPendingStop {
		return
	}
	moh := pve.MOHSession
	if moh.SectionID != 0 && sectionID != 0 && moh.SectionID != sectionID {
		return
	}
	if moh.SquadID != 0 && moh.SquadID != squadID {
		return // 已有真实编队且不同：以先到的为准（同 PatchMOHSection 语义）
	}
	prevSquadID := moh.SquadID
	moh.SquadID = squadID
	// 之前尚未绑定真实编队（prevSquadID == 0）且尚未产生结算轮次时，
	// AgStart 只是 squad=0 退化快照（可能与新队偶有交集），必须按新出战编队重拍。
	if len(moh.AgStart) == 0 || (prevSquadID == 0 && len(moh.Rounds) == 0) {
		moh.AgStart = s.mohSnapshotAgStartLocked(uid, squadID)
		return
	}
	// 零交集 = 快照取错了编队（squad=0 退化快照）：重拍。此刻 6029 未到、
	// 回放未开始，重拍无损；放任错队快照会让 mohFilterAgExpToSquad 把真实编队
	// 战姬的经验全部滤光，客户端 SetReport 按 id 匹配 agExp=nil 崩溃。
	intersect := false
	for _, g := range s.mohSquadGirlsLocked(uid, squadID) {
		if g == nil {
			continue
		}
		if _, ok := moh.AgStart[g.GUID]; ok {
			intersect = true
			break
		}
	}
	if !intersect {
		moh.AgStart = s.mohSnapshotAgStartLocked(uid, squadID)
	}
}

// RecordMOHSettle 追加一轮已发放的战斗（2003 成功后调用）。
//
// sessionID 是幂等键：同一 BattleSession 重放 2003（网络重试）不会重复记。
// 无会话 / 已封存 / 超上限 → 静默跳过（记 [MOH] 日志），不产生回合。
func (s *Store) RecordMOHSettle(uid int32, sessionID string, sectionID int32, isWin bool,
	exp, heart int32, cost, reward []*pb.Reward, agExp []*pb.AgExp, support []int32) error {

	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return nil // 没开挂机会话：普通推图，不记流水
	}
	moh := pve.MOHSession
	if moh.SealedAt != 0 {
		log.Printf("[MOH] skip round uid=%d: session already sealed", uid)
		return nil
	}
	if moh.LegacyPendingStop {
		now := time.Now().Unix()
		moh.SealedAt = now
		moh.ManualStoppedAt = now
		moh.LegacyPendingStop = false
		s.mohClearOnHookingOptionLocked(uid)
		s.savePlayerLocked(uid)
		log.Printf("[MOH] legacy pending stop sealed uid=%d rounds=%d", uid, len(moh.Rounds))
		return nil
	}

	now := time.Now().Unix()
	if len(moh.Rounds) >= mohMaxRounds {
		log.Printf("[MOH] round cap reached uid=%d rounds=%d", uid, len(moh.Rounds))
		return nil
	}
	if now-moh.StartedAt > mohMaxDurationSec {
		log.Printf("[MOH] session too long uid=%d started=%d now=%d", uid, moh.StartedAt, now)
		return nil
	}
	if n := len(moh.Rounds); n > 0 && sessionID != "" && moh.Rounds[n-1].SessionID == sessionID {
		return nil // 同一场战斗的 2003 重放
	}
	if moh.SectionID != 0 && sectionID != 0 && moh.SectionID != sectionID {
		log.Printf("[MOH] skip 2003 record uid=%d: section mismatch (session=%d settle=%d)", uid, moh.SectionID, sectionID)
		return nil
	}
	if moh.SectionID == 0 && sectionID != 0 {
		moh.SectionID = sectionID
	}

	round := &model.MOHSessionRound{
		SessionID: sessionID,
		IsWin:     isWin,
		Exp:       exp,
		Heart:     heart,
		Cost:      mohRewardsToDelta(cost),
		Reward:    mohRewardsToDelta(reward),
		AgExp:     mohFilterAgExpToSquad(agExp, moh.AgStart),
		Support:   append([]int32{}, support...),
		At:        now,
	}
	// t6：2003 败北不发战姬经验（pve_settle.go 仅 isWin 授经验），空
	// history[].agExp 同样会让 SetReport :452 崩溃；补零经验条目。
	if !isWin && len(round.AgExp) == 0 {
		round.AgExp = s.mohDefeatAgExpLocked(uid, moh)
	}
	moh.Rounds = append(moh.Rounds, round)
	s.savePlayerLocked(uid)
	return nil
}

// BuildMOHSettleCosts 生成一轮的 cost 条目：把本轮真实扣除的体力（defId=1009）
// 与活动门票/入场道具等非体力消耗一并回放，供客户端 GetCostTotalCount 统计。
func BuildMOHSettleCosts(powerCost int32, extra []*pb.Reward) []*pb.Reward {
	out := make([]*pb.Reward, 0, 1+len(extra))
	if powerCost > 0 {
		out = append(out, &pb.Reward{
			DefId: proto.Int32(mohCoinStrength),
			Count: proto.Int32(powerCost),
			Type:  proto.Int32(rewardTypeOf(mohCoinStrength)),
		})
	}
	for _, rw := range extra {
		if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
			continue
		}
		typ := rw.GetType()
		if typ == 0 {
			typ = rewardTypeOf(rw.GetDefId())
		}
		out = append(out, &pb.Reward{
			DefId: proto.Int32(rw.GetDefId()),
			Count: proto.Int32(rw.GetCount()),
			Type:  proto.Int32(typ),
		})
	}
	return out
}

// BuildMOHSettleCost 生成一轮的体力 cost 条目（BuildMOHSettleCosts 的体力特化入口）。
func BuildMOHSettleCost(powerCost int32) []*pb.Reward {
	return BuildMOHSettleCosts(powerCost, nil)
}

// BuildMOHSettleRewardList 把 2003 的展示奖励与真实入包货币增量合成一份无重复列表。
//
// 面板「合计报酬」通过遍历 history[].reward 累加 defId==1001 统计金币
// （MultipleOnHookDataManager.lua:247-252 / 414-420）。当前结算掉落的金币等
// 货币已同时写入 rewards 与 granted.Currency（delta）；这里按 defId 核对已计入
// rewards 的总额，仅补齐 currency 中尚未出现在 rewards 里的差额，避免重复双算金币，
// 同时兼容旧调用方仅通过 currency 传入单轮货币增量的场景。
func BuildMOHSettleRewardList(rewards []*pb.Reward, currency []*pb.PlayerChangeReward) []*pb.Reward {
	out := make([]*pb.Reward, 0, len(rewards)+len(currency))
	existingByDef := make(map[int32]int64, len(rewards))
	for _, rw := range rewards {
		if rw == nil {
			continue
		}
		out = append(out, rw)
		if rw.GetDefId() > 0 && rw.GetCount() > 0 {
			existingByDef[rw.GetDefId()] += int64(rw.GetCount())
		}
	}
	currOrder := make([]int32, 0, len(currency))
	currSum := make(map[int32]int64, len(currency))
	for _, c := range currency {
		if c == nil || c.DefID <= 0 || c.Count <= 0 {
			continue
		}
		if _, seen := currSum[c.DefID]; !seen {
			currOrder = append(currOrder, c.DefID)
		}
		currSum[c.DefID] += int64(c.Count)
	}
	for _, defID := range currOrder {
		delta := currSum[defID] - existingByDef[defID]
		if delta <= 0 {
			continue
		}
		out = append(out, &pb.Reward{
			DefId: proto.Int32(defID),
			Count: proto.Int32(int32(delta)),
			Type:  proto.Int32(rewardTypeOf(defID)),
		})
	}
	return out
}

// BuildOfflineSettleReply 聚合 6029 回包并消费会话。
func (s *Store) BuildOfflineSettleReply(uid int32) (*pb.OfflineSettleAccounts_S2C, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil {
		return s.buildOfflineSettleFallbackLocked(uid), nil
	}

	clearedStaleFinal := false
	if final := pve.MOHFinalReport; final != nil {
		if mohFinalReportMatchesSessionLocked(pve, final) {
			rsp := &pb.OfflineSettleAccounts_S2C{}
			if err := proto.Unmarshal(final.RspBytes, rsp); err != nil {
				return nil, fmt.Errorf("unmarshal saved MOH final report: %w", err)
			}
			pve.MOHFinalReport = nil
			if moh := pve.MOHSession; moh != nil &&
				moh.InstanceID == final.InstanceID &&
				moh.SealedAt != 0 {
				pve.MOHSession = nil
			}
			if active := pve.ActiveSession; active != nil && active.SessionID == final.PlaySessionID {
				active.State = model.BattleSessionSettled
			}
			s.savePlayerLocked(uid)
			log.Printf("[OFFLINE] uid=%d frozen final report consumed instance=%s play_session=%s section=%d stopped=%s history=%d",
				uid, final.InstanceID, final.PlaySessionID, final.SectionID, final.Stopped, len(rsp.GetHistory()))
			return rsp, nil
		}
		log.Printf("[MOH] discard stale final report on 6029 uid=%d instance=%s play_session=%s",
			uid, final.InstanceID, final.PlaySessionID)
		pve.MOHFinalReport = nil
		clearedStaleFinal = true
	}

	if pve.MOHSession == nil {
		if clearedStaleFinal {
			s.savePlayerLocked(uid)
		}
		return s.buildOfflineSettleFallbackLocked(uid), nil
	}
	moh := pve.MOHSession
	rsp := s.buildMOHOfflineSettleReplyLocked(uid, moh)

	pve.MOHSession = nil // 消费：一次会话只回放一次
	if last := pve.MOHLastStop; last != nil && pve.ActiveSession != nil &&
		last.PlaySessionID != "" && pve.ActiveSession.SessionID == last.PlaySessionID {
		// 人工停单后的 6029 是本场离开代理作战的最终收线点。旧游玩实例
		// 从这里结案，下一次 EnsurePlayInstance 才会铸出新的 PlaySessionID，
		// 不会被上一停单的精确阻断误伤。
		pve.ActiveSession.State = model.BattleSessionSettled
	}
	s.savePlayerLocked(uid)
	log.Printf("[OFFLINE] uid=%d rounds=%d level=%d exp=%d section=%d squad=%d type=%d agExp=%d support=%d buyPower=%d",
		uid, len(moh.Rounds), rsp.GetOfflineHistory().GetLevel(), rsp.GetOfflineHistory().GetExp(),
		moh.SectionID, rsp.GetOfflineReport().GetSquadId(), moh.BattleType,
		len(rsp.GetOfflineHistory().GetAgExp()), len(rsp.GetOfflineHistory().GetSupportHeart()), moh.BuyPowerTimes)
	return rsp, nil
}

// buildMOHOfflineSettleReplyLocked 构造完整 6029 回包，但不消费任何状态。
//
// 自动封单和兼容路径共用这一个构造器，确保冻结前的客户端可见字段与旧路径
// 完全同源。Caller must hold s.mu.
func (s *Store) buildMOHOfflineSettleReplyLocked(uid int32, moh *model.MOHSession) *pb.OfflineSettleAccounts_S2C {
	history := make([]*pb.OfflineBattleHistory, 0, len(moh.Rounds))
	var expSum int32
	var roundSupport []int32
	for i, round := range moh.Rounds {
		history = append(history, BuildMOHHistoryPb(int32(i+1), round))
		expSum += round.Exp
		roundSupport = append(roundSupport, round.Support...)
	}

	playerLevel := int32(1)
	if p := s.players[uid]; p != nil && p.Level > 0 {
		playerLevel = p.Level
	}
	// 起点等级缺失（老存档 / 3008 早于建档）时退化为当前等级：
	// 显示 Lv.N ▶ N（箭头隐藏），绝不显示 0 级。
	startLevel := moh.StartLevel
	if startLevel <= 0 {
		startLevel = playerLevel
	}

	girls := s.mohSquadGirlsLocked(uid, moh.SquadID)
	agExp, agHeart := BuildMOHLevelExpPb(moh.AgStart, girls)
	// t211：支援战姬回填。id 取本轮实际出战的支援位（并集，保序去重），
	// 好感 num=会话起点、now=当前（客户端 SetEndSupportList 用它算 ♥+N 与好感等级）。
	supportHeart := BuildMOHSupportHeartPb(
		moh.SupStart,
		s.mohSupportHeartCurrentLocked(uid),
		mohDedupeIDs(roundSupport),
	)

	squadID := moh.SquadID
	if squadID <= 0 {
		squadID = 1
	}
	repType1, repType2, _ := resolveMOHReportTypesLocked(s.playerPveStates[uid], moh.SectionID, moh.BattleType, moh.Type1, moh.Type2, moh.Type3)

	return &pb.OfflineSettleAccounts_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)),
		History:   history,
		OfflineHistory: &pb.OfflineHistory{
			Level:        proto.Int32(startLevel),
			Exp:          proto.Int32(expSum),
			AgExp:        agExp,
			AgHeart:      agHeart,
			SupportHeart: supportHeart,
			AgAllExp:     []*pb.AgExp{}, // 客户端零消费点（SetEndAGList 只读 agExp/agHeart）
		},
		OfflineReport: &pb.OfflineReport{
			SectionId: proto.Int32(moh.SectionID),
			SquadId:   proto.Int32(squadID),
			Type:      proto.Int32(moh.BattleType),
			Type1:     proto.Int32(repType1),
			Type2:     proto.Int32(repType2),
			// 客户端把 itemId/itemNum/itemAdd 读成「自动补充能源」的展示字段
			// （MultipleOnHookDataManager.lua:790-806 SetBuyStrengthTotalCount /
			// SetItemTotalCount_BuyStrength）：itemAdd=购买次数、itemNum=消耗数量、
			// itemId=消耗的道具（60000030 或 1002）。金币合计不经这里，
			// 走 history[].reward（SetReport -> GetGoldTotalCount）。
			ItemId:  proto.Int32(moh.BuyPowerItemID),
			ItemNum: proto.Int32(moh.BuyPowerItemNum),
			ItemAdd: proto.Int32(moh.BuyPowerTimes),
			Time:    proto.Int32(int32(moh.StartedAt)),
		},
		PromotionId: proto.Int32(0),
	}
}

// captureMOHFinalReportLocked 冻结一次自动封单的完整 6029 回包。
// Caller must hold s.mu.
func (s *Store) captureMOHFinalReportLocked(uid int32, moh *model.MOHSession, stopped string) (*model.MOHFinalReport, error) {
	if moh == nil ||
		moh.SealedAt == 0 ||
		moh.ManualStoppedAt != 0 ||
		moh.LegacyPendingStop ||
		!mohAutomaticStopReason(stopped) {
		return nil, nil
	}
	playSessionID := moh.PlaySessionID
	if playSessionID == "" {
		if !moh.OfflineActive {
			return nil, nil
		}
		if moh.InstanceID == "" {
			moh.InstanceID = newMOHInstanceID(uid)
		}
		playSessionID = moh.InstanceID
	}
	if moh.InstanceID == "" {
		moh.InstanceID = newMOHInstanceID(uid)
	}
	rsp := s.buildMOHOfflineSettleReplyLocked(uid, moh)
	raw, err := proto.Marshal(rsp)
	if err != nil {
		return nil, fmt.Errorf("marshal MOH final report: %w", err)
	}
	repType1, repType2, repType3 := resolveMOHReportTypesLocked(s.playerPveStates[uid], moh.SectionID, moh.BattleType, moh.Type1, moh.Type2, moh.Type3)
	return &model.MOHFinalReport{
		InstanceID:       moh.InstanceID,
		PlaySessionID:    playSessionID,
		SectionID:        moh.SectionID,
		SquadID:          moh.SquadID,
		BattleType:       moh.BattleType,
		Type1:            repType1,
		Type2:            repType2,
		Type3:            repType3,
		SealedAt:         moh.SealedAt,
		Stopped:          stopped,
		OfflineNum:       int32(len(moh.Rounds) + 1),
		UsePowerItem:     moh.UsePowerItem,
		CompletedOffline: moh.OfflineActive,
		RspBytes:         append([]byte(nil), raw...),
	}, nil
}

func mohAutomaticStopReason(stopped string) bool {
	switch stopped {
	case "defeat", "max_lv", "count", "duration", "power":
		return true
	default:
		return false
	}
}

func mohFinalReportMatchesSessionLocked(pve *model.PlayerPveState, final *model.MOHFinalReport) bool {
	if pve == nil || final == nil ||
		final.InstanceID == "" ||
		final.PlaySessionID == "" ||
		final.SealedAt == 0 ||
		!mohAutomaticStopReason(final.Stopped) {
		return false
	}
	active := pve.ActiveSession
	if active == nil ||
		active.SectionID != final.SectionID ||
		active.SessionID != final.PlaySessionID ||
		(active.State != model.BattleSessionInBattle && active.State != model.BattleSessionSettled) {
		return false
	}
	moh := pve.MOHSession
	if moh == nil {
		return true
	}
	return moh.InstanceID == final.InstanceID &&
		moh.SealedAt != 0 &&
		moh.ManualStoppedAt == 0 &&
		!moh.LegacyPendingStop &&
		moh.PlaySessionID == final.PlaySessionID
}

func cloneMOHFinalReport(final *model.MOHFinalReport) *model.MOHFinalReport {
	if final == nil {
		return nil
	}
	cp := *final
	cp.RspBytes = append([]byte(nil), final.RspBytes...)
	return &cp
}

// BuildOfflineSettleFallback 无会话时的兜底回包。
func (s *Store) BuildOfflineSettleFallback(uid int32) (*pb.OfflineSettleAccounts_S2C, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.buildOfflineSettleFallbackLocked(uid), nil
}

// buildOfflineSettleFallbackLocked 是兜底回包的实装，**必须**在持锁下调用。
func (s *Store) buildOfflineSettleFallbackLocked(uid int32) *pb.OfflineSettleAccounts_S2C {
	level := int32(1)
	if p := s.players[uid]; p != nil && p.Level > 0 {
		level = p.Level
	}
	sectionID, squadID, battleType := int32(0), int32(1), int32(1)
	var type1, type2, type3 int32
	if pve := s.playerPveStates[uid]; pve != nil && pve.ActiveSession != nil {
		sectionID, battleType = pve.ActiveSession.SectionID, pve.ActiveSession.BattleType
		type1, type2, type3 = pve.ActiveSession.Type1, pve.ActiveSession.Type2, pve.ActiveSession.Type3
		if pve.ActiveSession.SquadID > 0 {
			squadID = pve.ActiveSession.SquadID
		}
	}
	type1, type2, _ = resolveMOHReportTypesLocked(s.playerPveStates[uid], sectionID, battleType, type1, type2, type3)
	// 关键：即便没有会话也必须给 agExp —— 客户端 SetEndAGList 用
	// agExp.num/.now 填 currentLv_exp，空数组会让 UIItemSlot.GetLvStr
	// 走到 AGDataManager.IsAGMaxLv 的 number<nil 比较而抛 LuaException
	// （现场 17:00:30.153 崩溃点）。
	girls := s.mohSquadGirlsLocked(uid, squadID)
	agExp, agHeart := BuildMOHLevelExpPb(nil, girls)
	// 无会话兜底不伪造支援战姬好感条目（与 pve_skip.go:460 一致）；
	// 客户端 SetEndSupportList/InitSupportList 对空数组安全渲染 0 行。
	supportHeart := []*pb.AgExp{}
	return &pb.OfflineSettleAccounts_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)),
		History:   []*pb.OfflineBattleHistory{},
		OfflineHistory: &pb.OfflineHistory{
			Level:        proto.Int32(level),
			Exp:          proto.Int32(0),
			AgExp:        agExp,
			AgHeart:      agHeart,
			SupportHeart: supportHeart,
			AgAllExp:     []*pb.AgExp{},
		},
		OfflineReport: &pb.OfflineReport{
			SectionId: proto.Int32(sectionID),
			SquadId:   proto.Int32(squadID),
			Type:      proto.Int32(battleType),
			Type1:     proto.Int32(type1),
			Type2:     proto.Int32(type2),
			ItemId:    proto.Int32(mohCoinGold),
			ItemNum:   proto.Int32(0),
			ItemAdd:   proto.Int32(0),
			Time:      proto.Int32(int32(time.Now().Unix())),
		},
		PromotionId: proto.Int32(0),
	}
}

// BuildMOHHistoryPb 把一轮流水转成 pb.OfflineBattleHistory（6029/2013 共用）。
func BuildMOHHistoryPb(num int32, r *model.MOHSessionRound) *pb.OfflineBattleHistory {
	if r == nil {
		return &pb.OfflineBattleHistory{
			Num:             proto.Int32(num),
			Cost:            []*pb.Reward{},
			Reward:          []*pb.Reward{},
			IsWin:           proto.Bool(true),
			AgExp:           []*pb.AgExp{},
			Exp:             proto.Int32(0),
			Support:         []int32{},
			Heart:           proto.Int32(0),
			PromotionReward: []*pb.Reward{},
		}
	}
	return &pb.OfflineBattleHistory{
		Num:             proto.Int32(num),
		Cost:            mohDeltaToRewards(r.Cost),
		Reward:          mohDeltaToRewards(r.Reward),
		IsWin:           proto.Bool(r.IsWin),
		AgExp:           mohDeltaToAgExp(r.AgExp),
		Exp:             proto.Int32(r.Exp),
		Support:         append([]int32{}, r.Support...),
		Heart:           proto.Int32(r.Heart),
		PromotionReward: []*pb.Reward{},
	}
}

// BuildMOHLevelExpPb 由「起点快照 + 现状」产出 offlineHistory.agExp / agHeart。
//
// 客户端语义（client_dump/lua/Data/MultipleOnHookDataManager.lua:660-676）：
//   - agExp.num = 挂机前等级（lastLv_exp），agExp.now = 当前等级（currentLv_exp）
//   - agHeart.num = 挂机前好感值，agHeart.now = 当前好感值（favorCount = now-num）
//
// start 为空（无会话兜底）时 num=now=当前值：箭头两端相等 → 客户端隐藏箭头。
func BuildMOHLevelExpPb(start map[int32]model.MOHAgStart, girls []*model.ArmorGirl) ([]*pb.AgExp, []*pb.AgExp) {
	agExp := make([]*pb.AgExp, 0, len(girls))
	agHeart := make([]*pb.AgExp, 0, len(girls))
	for _, ag := range girls {
		if ag == nil {
			continue
		}
		st, ok := start[ag.GUID]
		lastLv, lastFavor := ag.Level, ag.Favorability
		if ok {
			if st.Level > 0 {
				lastLv = st.Level
			}
			lastFavor = st.Favor
		}
		agExp = append(agExp, &pb.AgExp{
			Id:  proto.Int32(ag.GUID),
			Num: proto.Int32(lastLv),
			Now: proto.Int32(ag.Level),
		})
		agHeart = append(agHeart, &pb.AgExp{
			Id:  proto.Int32(ag.GUID),
			Num: proto.Int32(lastFavor),
			Now: proto.Int32(ag.Favorability),
		})
	}
	return agExp, agHeart
}

// mohSnapshotAgStartLocked 快照编队战姬的等级/好感；无编队时退化为前 5 个战姬。
//
// Caller must hold s.mu.
func (s *Store) mohSnapshotAgStartLocked(uid, squadID int32) map[int32]model.MOHAgStart {
	girls := s.mohSquadGirlsLocked(uid, squadID)
	if len(girls) == 0 {
		return nil
	}
	out := make(map[int32]model.MOHAgStart, len(girls))
	for _, ag := range girls {
		if ag == nil {
			continue
		}
		out[ag.GUID] = model.MOHAgStart{Level: ag.Level, Favor: ag.Favorability}
	}
	return out
}

// mohSquadGirlsLocked 取编队成员实体；squadID<=0 时取第一个编队；
// 编队为空则退化为该 uid 的前 5 个战姬（保证 6029 的 agExp 非空）。
//
// Caller must hold s.mu.
func (s *Store) mohSquadGirlsLocked(uid, squadID int32) []*model.ArmorGirl {
	mods := s.playerArmorGirls[uid]
	if len(mods) == 0 {
		return nil
	}
	byGUID := make(map[int32]*model.ArmorGirl, len(mods))
	for _, ag := range mods {
		if ag != nil {
			byGUID[ag.GUID] = ag
		}
	}

	var formation *model.Formation
	if squadID > 0 {
		formation = s.findFormationLocked(uid, squadID)
	}
	if formation == nil {
		formation = s.pickFormationLocked(uid)
	}
	out := make([]*model.ArmorGirl, 0, 5)
	if formation != nil {
		for _, slot := range formation.Slots {
			if slot == nil || slot.ArmorGirlGUID == 0 {
				continue
			}
			if ag := byGUID[slot.ArmorGirlGUID]; ag != nil {
				out = append(out, ag)
			}
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, ag := range mods {
		if ag == nil {
			continue
		}
		out = append(out, ag)
		if len(out) >= 5 {
			break
		}
	}
	return out
}

// mohRewardsToDelta / mohDeltaToRewards / mohAgExpToDelta / mohDeltaToAgExp
// 是 pb 与 model 之间的双向镜像（model 不得 import pb）。
func mohRewardsToDelta(rewards []*pb.Reward) []model.MOHRewardDelta {
	if len(rewards) == 0 {
		return nil
	}
	out := make([]model.MOHRewardDelta, 0, len(rewards))
	for _, rw := range rewards {
		if rw == nil || rw.GetDefId() <= 0 {
			continue
		}
		out = append(out, model.MOHRewardDelta{
			DefID:  rw.GetDefId(),
			Count:  rw.GetCount(),
			Type:   rw.GetType(),
			IsNew:  rw.GetIsNew(),
			Extral: rw.GetExtral(),
		})
	}
	return out
}

func mohDeltaToRewards(deltas []model.MOHRewardDelta) []*pb.Reward {
	out := make([]*pb.Reward, 0, len(deltas))
	for _, d := range deltas {
		out = append(out, &pb.Reward{
			DefId:  proto.Int32(d.DefID),
			Count:  proto.Int32(d.Count),
			Type:   proto.Int32(d.Type),
			IsNew:  proto.Bool(d.IsNew),
			Extral: proto.Int32(d.Extral),
		})
	}
	return out
}

// mohFilterAgExpToSquad 只保留编队成员的经验增量。
//
// SettleBattle 给**全队所有战姬**加经验（pve_settle.go 的 agExpList 遍历
// s.playerArmorGirls[uid]），而面板只有 5 个格子。不过滤会让 history[].agExp
// 里塞进玩家没派上场的战姬，面板「Exp +k」会显示成无关角色的数值。
func mohFilterAgExpToSquad(agExp []*pb.AgExp, start map[int32]model.MOHAgStart) []model.MOHAgExpDelta {
	if len(agExp) == 0 {
		return nil
	}
	out := make([]model.MOHAgExpDelta, 0, len(agExp))
	for _, e := range agExp {
		if e == nil || e.GetId() <= 0 {
			continue
		}
		if len(start) > 0 {
			if _, ok := start[e.GetId()]; !ok {
				continue
			}
		}
		out = append(out, model.MOHAgExpDelta{ID: e.GetId(), Num: e.GetNum(), Now: e.GetNow()})
	}
	return out
}

func mohFilterAgExpPbToSquad(agExp []*pb.AgExp, start map[int32]model.MOHAgStart) []*pb.AgExp {
	if len(agExp) == 0 {
		return nil
	}
	out := make([]*pb.AgExp, 0, len(agExp))
	for _, e := range agExp {
		if e == nil || e.GetId() <= 0 {
			continue
		}
		if len(start) > 0 {
			if _, ok := start[e.GetId()]; !ok {
				continue
			}
		}
		out = append(out, &pb.AgExp{
			Id:  proto.Int32(e.GetId()),
			Num: proto.Int32(e.GetNum()),
			Now: proto.Int32(e.GetNow()),
		})
	}
	return out
}

// mohDefeatAgExpLocked 给败北轮次补出战编队的零经验条目（t6）。
//
// 败北轮次不调 settleBattleLocked（moh_round.go:27 用户裁决），agExpList
// 天然为空；但客户端 SetReport 按 offlineReport.squadId 查编队出战位后逐位
// 用 id 匹配 history[].agExp，缺条目即 agExp=nil → :452 崩溃，与胜负无关。
// Num=0 诚实表达败北未发战姬经验（与 2013 扫荡 Num=0 同口径），Now=当前值。
//
// Caller must hold s.mu.
func (s *Store) mohDefeatAgExpLocked(uid int32, moh *model.MOHSession) []model.MOHAgExpDelta {
	girls := s.mohSquadGirlsLocked(uid, moh.SquadID)
	out := make([]model.MOHAgExpDelta, 0, len(girls))
	for _, ag := range girls {
		if ag == nil {
			continue
		}
		out = append(out, model.MOHAgExpDelta{ID: ag.GUID, Num: 0, Now: ag.CurExp})
	}
	return out
}

func mohDeltaToAgExp(deltas []model.MOHAgExpDelta) []*pb.AgExp {
	out := make([]*pb.AgExp, 0, len(deltas))
	for _, d := range deltas {
		out = append(out, &pb.AgExp{Id: proto.Int32(d.ID), Num: proto.Int32(d.Num), Now: proto.Int32(d.Now)})
	}
	return out
}

// ---------------------------------------------------------------------------
// 离线代理作战托管（3011 IS_MULTIPLE_OFFLINE / 2002 multiple_offline）存储接口
// ---------------------------------------------------------------------------

// OfflineMOHJobSpec 描述一次可由服务端后台托管继续执行的离线代理作战快照。
type OfflineMOHJobSpec struct {
	UID           int32
	InstanceID    string
	PlaySessionID string
	SectionID     int32
	SquadID       int32
	BattleType    int32
	Type1         int32
	Type2         int32
	Type3         int32
	AvgRoundSec   int32
	InitialRounds int32
	PlanCount     int32
	OfflineActive bool
}

// SetMOHContinueOffline 将 2002 ChoiceSection.multiple_offline 同步写入当前活跃 MOH 会话，
// 并一并同步到 player.Options[3011]，确保客户端与服务端口径完全一致。
func (s *Store) SetMOHContinueOffline(uid int32, enabled bool) {
	if s == nil || uid <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	changed := false
	if p := s.players[uid]; p != nil {
		if p.Options == nil {
			p.Options = make(map[int32]string, 4)
		}
		val := "0"
		if enabled {
			val = "1"
		}
		if p.Options[optKeyMultipleOffline] != val {
			p.Options[optKeyMultipleOffline] = val
			changed = true
		}
	}
	if pve := s.playerPveStates[uid]; pve != nil && pve.MOHSession != nil && pve.MOHSession.SealedAt == 0 && !pve.MOHSession.LegacyPendingStop {
		if pve.MOHSession.Settings == nil {
			pve.MOHSession.Settings = s.mohSettingsLocked(uid)
		}
		if pve.MOHSession.Settings.ContinueOffline != enabled {
			pve.MOHSession.Settings.ContinueOffline = enabled
			changed = true
		}
	}
	if changed {
		s.savePlayerLocked(uid)
	}
}

// CanContinueMOHOffline 判断 uid 当前是否存在可转入服务端离线后台继续推进的代理作战会话。
// 必须同时满足：未封存、未人工停单、非序章、玩法在可代理白名单内、且 ContinueOffline=true。
func (s *Store) CanContinueMOHOffline(uid int32) (*OfflineMOHJobSpec, bool) {
	if s == nil || uid <= 0 {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return nil, false
	}
	moh := pve.MOHSession
	if moh.SealedAt != 0 || moh.ManualStoppedAt != 0 || moh.LegacyPendingStop {
		return nil, false
	}
	if moh.SectionID <= 0 || moh.SectionID == 16000000 || !isMOHEligibleBattleType(moh.BattleType) {
		return nil, false
	}
	continueOffline := false
	if moh.Settings != nil {
		continueOffline = moh.Settings.ContinueOffline
	} else {
		continueOffline = mohIntOption(s.players[uid], optKeyMultipleOffline) == 1
	}
	if !continueOffline {
		return nil, false
	}
	planCount := int32(mohMaxRounds)
	if moh.Settings != nil && moh.Settings.Count > 0 && moh.Settings.Count <= mohMaxRounds {
		planCount = moh.Settings.Count
	}
	squadID := moh.SquadID
	if squadID <= 0 && pve.ActiveSession != nil && pve.ActiveSession.SectionID == moh.SectionID {
		squadID = pve.ActiveSession.SquadID
	}
	if squadID <= 0 {
		if p := s.players[uid]; p != nil && p.DefaultFormation > 0 {
			squadID = p.DefaultFormation
		} else {
			squadID = 1
		}
	}
	return &OfflineMOHJobSpec{
		UID:           uid,
		InstanceID:    moh.InstanceID,
		PlaySessionID: moh.PlaySessionID,
		SectionID:     moh.SectionID,
		SquadID:       squadID,
		BattleType:    moh.BattleType,
		Type1:         moh.Type1,
		Type2:         moh.Type2,
		Type3:         moh.Type3,
		AvgRoundSec:   moh.AvgRoundSec,
		InitialRounds: int32(len(moh.Rounds)),
		PlanCount:     planCount,
		OfflineActive: moh.OfflineActive,
	}, true
}

// MarkMOHOfflineActive 切换活跃 MOH 会话的离线托管标志并持久化。
// 若 instanceID 非空则严格校对会话代际，防止旧后台 worker 覆写新会话。
func (s *Store) MarkMOHOfflineActive(uid int32, instanceID string, active bool) bool {
	if s == nil || uid <= 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return false
	}
	moh := pve.MOHSession
	if moh.SealedAt != 0 || moh.ManualStoppedAt != 0 || moh.LegacyPendingStop {
		return false
	}
	if instanceID != "" && moh.InstanceID != instanceID {
		return false
	}
	if moh.OfflineActive == active {
		return true
	}
	moh.OfflineActive = active
	s.savePlayerLocked(uid)
	return true
}

// VerifyMOHOfflineInstanceActive 检查指定 instanceID 的离线代理会话是否依然未封存且处于离线托管状态。
func (s *Store) VerifyMOHOfflineInstanceActive(uid int32, instanceID string) bool {
	if s == nil || uid <= 0 || instanceID == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return false
	}
	moh := pve.MOHSession
	return moh.InstanceID == instanceID &&
		moh.OfflineActive &&
		moh.SealedAt == 0 &&
		moh.ManualStoppedAt == 0 &&
		!moh.LegacyPendingStop
}

// HasActiveOfflineMOHForLogin 判断玩家重登 10002 时是否仍有进行中的离线代理作战
// （用于决定 PlayerInfo.isBattle=true 及 battle host/port 下发）。
func (s *Store) HasActiveOfflineMOHForLogin(uid int32) (int32, bool) {
	if s == nil || uid <= 0 {
		return 0, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return 0, false
	}
	moh := pve.MOHSession
	if !moh.OfflineActive || moh.SealedAt != 0 || moh.ManualStoppedAt != 0 || moh.LegacyPendingStop {
		return 0, false
	}
	if moh.SectionID <= 0 {
		return 0, false
	}
	return moh.SectionID, true
}

// HasPendingCompletedOfflineMOHReport 判断是否存在离线期间自动封单、尚未向玩家投递的 6029 终战报告。
func (s *Store) HasPendingCompletedOfflineMOHReport(uid int32) bool {
	if s == nil || uid <= 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHFinalReport == nil {
		return false
	}
	final := pve.MOHFinalReport
	return final.CompletedOffline && final.SealedAt > 0 && len(final.RspBytes) > 0
}

// PrepareOfflineMOHForegroundResume 在玩家重连 6001 接管离线托管中的代理作战前，
// 原子清除 OfflineActive、复位可能已被离线胜利轮次置为 Settled 的 ActiveSession 为 InBattle、
// 并清空旧轮次残余地图事件与续战血量快照，使前台 TCP 从最新轮次（len(Rounds)+1）无缝继续。
func (s *Store) PrepareOfflineMOHForegroundResume(uid int32, requestedSection int32) (*model.BattleSession, bool) {
	if s == nil || uid <= 0 {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return nil, false
	}
	moh := pve.MOHSession
	if !moh.OfflineActive || moh.SealedAt != 0 || moh.ManualStoppedAt != 0 || moh.LegacyPendingStop {
		return nil, false
	}
	if requestedSection != 0 && moh.SectionID != 0 && requestedSection != moh.SectionID {
		return nil, false
	}
	if moh.SectionID <= 0 {
		return nil, false
	}

	moh.OfflineActive = false
	// 确保 3008="1"，让客户端 MapHelper.OnSocketCompleted 维持挂机态
	s.mohSetOnHookingOptionLocked(uid, "1")

	sess := pve.ActiveSession
	if sess == nil || sess.UID != uid || sess.SectionID != moh.SectionID {
		playID := moh.PlaySessionID
		if playID == "" {
			playID = fmt.Sprintf("offline_moh_%d_%d", uid, time.Now().UnixNano())
		}
		now := time.Now().Unix()
		sess = &model.BattleSession{
			SessionID:    playID,
			UID:          uid,
			SectionID:    moh.SectionID,
			SquadID:      moh.SquadID,
			BattleType:   moh.BattleType,
			Type1:        moh.Type1,
			Type2:        moh.Type2,
			Type3:        moh.Type3,
			UsePowerItem: moh.UsePowerItem,
			State:        model.BattleSessionInBattle,
			CreateTime:   now,
			EnterTime:    now,
			ExpireTime:   now + 1800,
		}
		pve.ActiveSession = sess
		if s.battleSessions == nil {
			s.battleSessions = make(map[string]*model.BattleSession)
		}
		s.battleSessions[sess.SessionID] = sess
	} else {
		sess.State = model.BattleSessionInBattle
		sess.MapCarryover = nil
		if sess.SquadID <= 0 && moh.SquadID > 0 {
			sess.SquadID = moh.SquadID
		}
		if sess.BattleType == 0 && moh.BattleType > 0 {
			sess.BattleType = moh.BattleType
		}
		if sess.Type1 == 0 {
			sess.Type1 = moh.Type1
		}
		if sess.Type2 == 0 {
			sess.Type2 = moh.Type2
		}
		if sess.Type3 == 0 {
			sess.Type3 = moh.Type3
		}
		sess.UsePowerItem = sess.UsePowerItem || moh.UsePowerItem
	}
	moh.PlaySessionID = sess.SessionID
	if p := s.players[uid]; p != nil && len(p.SectionClearedEvents) > 0 {
		delete(p.SectionClearedEvents, moh.SectionID)
	}
	s.savePlayerLocked(uid)
	log.Printf("[MOH][OFFLINE] foreground resume prepared uid=%d section=%d rounds=%d session=%s",
		uid, moh.SectionID, len(moh.Rounds), sess.SessionID)
	return cloneBattleSession(sess), true
}

// SealAndConsumeOfflineMOHForQuit 用于 2009 QuitButtle（玩家在登录重连弹窗点「取消」）：
// 若存在离线托管代理作战（进行中且已有已完成轮次，或离线已完成待领终战报告），
// 原子封存并构造 6029 OfflineSettleAccounts_S2C，同时清理 MOH 状态供客户端直接弹结算面板。
func (s *Store) SealAndConsumeOfflineMOHForQuit(uid int32) (*pb.OfflineSettleAccounts_S2C, bool) {
	if s == nil || uid <= 0 {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil {
		return nil, false
	}

	if final := pve.MOHFinalReport; final != nil && final.CompletedOffline && len(final.RspBytes) > 0 {
		rsp := &pb.OfflineSettleAccounts_S2C{}
		if err := proto.Unmarshal(final.RspBytes, rsp); err == nil && len(rsp.GetHistory()) > 0 {
			pve.MOHFinalReport = nil
			pve.MOHSession = nil
			s.mohClearOnHookingOptionLocked(uid)
			s.savePlayerLocked(uid)
			return rsp, true
		}
	}

	moh := pve.MOHSession
	if moh == nil || (!moh.OfflineActive && moh.SealedAt == 0) {
		return nil, false
	}
	if len(moh.Rounds) == 0 {
		moh.OfflineActive = false
		return nil, false
	}

	now := time.Now().Unix()
	if moh.SealedAt == 0 {
		moh.SealedAt = now
		moh.ManualStoppedAt = now
	}
	moh.OfflineActive = false
	rsp := s.buildMOHOfflineSettleReplyLocked(uid, moh)
	pve.MOHSession = nil
	pve.MOHFinalReport = nil
	s.mohClearOnHookingOptionLocked(uid)
	s.savePlayerLocked(uid)
	return rsp, true
}

// ListPersistedOfflineMOHUIDs 返回所有磁盘上仍处于 OfflineActive && 未封存状态的玩家 UID 列表，
// 供服务端重启后恢复离线代理托管或按超时规则封单。
func (s *Store) ListPersistedOfflineMOHUIDs() []int32 {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	var uids []int32
	for uid, pve := range s.playerPveStates {
		if pve == nil || pve.MOHSession == nil {
			continue
		}
		moh := pve.MOHSession
		if moh.OfflineActive && moh.SealedAt == 0 && moh.ManualStoppedAt == 0 && !moh.LegacyPendingStop {
			uids = append(uids, uid)
		}
	}
	return uids
}
