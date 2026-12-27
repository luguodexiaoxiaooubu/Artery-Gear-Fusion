package storage

import (
	"errors"
	"log"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

// ErrNoPower indicates a victory settlement was attempted with zero stamina on a stamina-costing stage.
var ErrNoPower = errors.New("insufficient power")

// ErrSettlementBattleTypeUnknown：双表同号关卡（10110）在结算时既没有可信
// 会话/请求类型，也没有能对应到任一侧配表的胜利账本。此时无法可靠决定
// 体力、活动归属、掉落、任务与记账，必须在产生任何玩法副作用前收口。
var ErrSettlementBattleTypeUnknown = errors.New("settlement: cannot determine play type for dual-table section")

// resolveSettlementBattleTypeLocked 是 2003 直接收据、SettleBattle 与 MOH 共用的
// 「本场有效玩法」解析（Caller must hold s.mu）。
//
// 判定顺序：
//  1. 同关活跃会话已绑定玩法类型 → 直接采用（最可信，6001/2002 已解析）。
//  2. 双表同号（MaterialData + CounterfeitcopiesData，目前 10110）：
//     a. 本进程 6019 胜利账本 battleId 归属 → 3/4；
//     b. 请求/调用方显式带了非零类型 → 采用（例如天刃塔 type=9）；
//     c. 都没有 → ErrSettlementBattleTypeUnknown（fail-closed，不猜表）。
//  3. 唯一材料/讨伐归属：仅当本关没有 SectionData/MapData 内容（真正的旧
//     直连兼容场景，如 10101）时，把旧 type=0/1 补成 3/4；已有地图/关卡
//     内容的 type=1 保持地图归属（10018 不得误记材料）。
//  4. 其余情况原样返回调用方类型（含 0 的历史兜底）。
func (s *Store) resolveSettlementBattleTypeLocked(uid, sectionID, supplied int32) (int32, error) {
	if sectionID <= 0 {
		return supplied, nil
	}
	if pve := s.playerPveStates[uid]; pve != nil && pve.ActiveSession != nil &&
		pve.ActiveSession.SectionID == sectionID && pve.ActiveSession.BattleType > 0 {
		return pve.ActiveSession.BattleType, nil
	}
	if hasMaterialConfig(sectionID) && hasCounterfeitConfig(sectionID) {
		if t := s.dualBattleTypeFromLedgerLocked(uid, sectionID); t != 0 {
			return t, nil
		}
		if supplied != 0 {
			return supplied, nil
		}
		return 0, ErrSettlementBattleTypeUnknown
	}
	if owner, ok := uniqueMaterialCounterfeitType(sectionID); ok {
		switch supplied {
		case owner:
			return owner, nil
		case 0, 1:
			if !sectionHasMapOrSectionContent(sectionID) {
				return owner, nil
			}
		}
	}
	return supplied, nil
}

// sectionHasMapOrSectionContent 判断关卡是否已有主线/地图内容归属。
// 用于防止「唯一材料/讨伐归属」的旧直连补分类覆盖已确认的地图会话。
func sectionHasMapOrSectionContent(sectionID int32) bool {
	cfg := config.GetConfigManager()
	if cfg == nil || sectionID <= 0 {
		return false
	}
	if _, ok := cfg.GetSection(sectionID); ok {
		return true
	}
	if cfg.FirstCombatPointInMap(sectionID) != 0 {
		return true
	}
	if _, ok := cfg.FinalBattleForSection(sectionID); ok {
		return true
	}
	return false
}

// SettleBattle handles stage settlement
//
// granted 返回本次实际入包的道具/装备快照（网关拼 10011 用）；失败时为 nil。
func (s *Store) SettleBattle(uid int32, sectionID int32, isWin bool, tasks []int32, agExp int32) (*model.PlayerChapter, []*pb.Reward, []int32, []*pb.AgExp, *SettleGrantDetail, error) {
	return s.SettleBattleWithType(uid, sectionID, isWin, tasks, agExp, 0)
}

// SettleBattleOutcome is the domain result used by the HTTP 2003 handler.
// Receipt-backed replays carry the original business result. Legacy settled
// sessions without a receipt carry no reconstructed reward payload. Neither
// exposes newly granted detail, so the gateway cannot synthesize a second
// 10011 delta.
type SettleBattleOutcome struct {
	Chapter       *model.PlayerChapter
	Rewards       []*pb.Reward
	AchievedTasks []int32
	AgExp         []*pb.AgExp
	Granted       *SettleGrantDetail
	Receipt       *model.SettleReceipt
	Replayed      bool
	// SessionID is the precise BattleSession identity captured under the same
	// Store lock. Callers use it instead of re-reading a potentially replaced
	// ActiveSession after settlement.
	SessionID  string
	SectionID  int32
	IsWin      bool
	PowerCost  int32
	Exp        int32
	Heart      int32
	SupportIDs []int32
	// EventQuestTimesConsumed is non-zero when a group-7 settlement
	// consumed attempts atomically under the same Store lock as its receipt.
	EventQuestTimesConsumed int32
	// LegacySettledNoReceipt marks an old save whose BattleSession was already
	// marked settled before receipts existed. The original rewards cannot be
	// reconstructed, but settlement must not run again.
	LegacySettledNoReceipt bool
}

type settleBattleOptions struct {
	multipleReward int32
	settledAt      int64
	// battleType 是本次结算的玩法类型（EnumBattle，客户端 2002 上报）。
	// 10110 同时存在于 MaterialData_Xls（数据采集热熔 11）与
	// CounterfeitcopiesData_Xls（人马讨伐 10），掉落必须按它互斥分流；
	// 0 表示调用方未提供（旧调用点/单测），buildSettleDropsRawLocked 保留
	// 原来的「先 target 后 data」兜底序。
	battleType int32
	// usePowerItem 表示本场是否在 2002/MOH 启用定向减能凭证（1060）。
	usePowerItem bool
}

// SettleBattleWithType 是带玩法类型的 SettleBattle（t12 新增）。
//
// battleType 是本次战斗的玩法类型（BattleSession.BattleType，客户端
// client_dump/lua/Common/Utility.lua:27-45 的枚举）。它决定「通关记账」走
// 哪一条分支 —— 异化航点（battleType=10）的关卡 id 与 SpireData_Xls 的塔层
// id **完全重叠**（1001-1005 两边都有），只靠 sectionID 查表必然串味。
//
// 0 表示调用方未提供（旧调用点、单测）：settleBattleLocked 内部按 0 走原本
// 的「全部记账器都试一遍」链路，与 t12 之前逐字一致。因此既有的 5 参数
// SettleBattle 语义不变，无需改动任何既有调用点。
func (s *Store) SettleBattleWithType(uid int32, sectionID int32, isWin bool, tasks []int32, agExp int32, battleType int32) (*model.PlayerChapter, []*pb.Reward, []int32, []*pb.AgExp, *SettleGrantDetail, error) {
	outcome, err := s.SettleBattleWithReceipt(uid, sectionID, isWin, tasks, agExp, battleType)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	return outcome.Chapter, outcome.Rewards, outcome.AchievedTasks, outcome.AgExp, outcome.Granted, nil
}

// SettleBattleWithReceipt settles one gameplay instance exactly once.
//
// The receipt check, settlement mutations, receipt write, ActiveSession state
// transition, and saveLocked call all execute under the same Store write lock.
// A replay therefore observes either the complete committed first settlement
// or the complete original receipt, never a partially written intermediate.
//
// The replay key is deliberately narrow:
//   - uid owns the PlayerPveState;
//   - ActiveSession.SessionID is non-empty and matches Receipt.SessionID;
//   - ActiveSession.SectionID and Receipt.SectionID both match sectionID.
//
// No reliable SessionID means no section-only dedupe. A genuinely new
// same-section BattleSession has a different SessionID and settles normally.
// A pre-receipt old save whose matching ActiveSession is already Settled is
// conservatively replayed without fabricating rewards.
func (s *Store) SettleBattleWithReceipt(uid int32, sectionID int32, isWin bool, tasks []int32, agExp int32, battleType int32) (*SettleBattleOutcome, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	sessionID := ""
	settlementAt := time.Now().Unix()
	multipleReward := s.eventQuestMultipleRewardLocked(uid, sectionID, battleType)
	isMultipleRewardGroup := eventQuestIsMultipleRewardGroup(config.GetConfigManager(), sectionID, battleType)
	if pve != nil && pve.ActiveSession != nil {
		session := pve.ActiveSession
		if session.SessionID != "" && session.SectionID == sectionID {
			sessionID = session.SessionID
			if receipt := pve.SettledReceipts[sectionID]; receipt != nil &&
				receipt.SessionID == session.SessionID &&
				receipt.SectionID == sectionID {
				var chapter *model.PlayerChapter
				if receipt.ChapterID > 0 {
					chapter = pve.Chapters[receipt.ChapterID]
				}
				var replayHeart int32
				var replaySupport []int32
				if receipt.IsWin && !isTrialStageForSettle(pve, sectionID) {
					replayHeart = s.sectionHeartForBattleLocked(uid, sectionID, session.Type2, battleType)
					if s.supportsEnabledForBattleLocked(pve, sectionID, battleType) {
						replaySupport = s.supportIDsForSquadLocked(uid, session.SquadID)
					}
				}
				return &SettleBattleOutcome{
					Chapter:       chapter,
					Rewards:       ReceiptRewardsToPb(receipt.Rewards),
					AchievedTasks: ReceiptTasksToPb(receipt.AchievedTasks),
					AgExp:         ReceiptAgExpToPb(receipt.AgExp),
					Receipt:       CloneSettleReceipt(receipt),
					Replayed:      true,
					SessionID:     session.SessionID,
					SectionID:     sectionID,
					IsWin:         receipt.IsWin,
					PowerCost:     receipt.PowerCost,
					Exp:           receipt.Exp,
					Heart:         replayHeart,
					SupportIDs:    replaySupport,
				}, nil
			}
			if session.State == model.BattleSessionSettled {
				var chapter *model.PlayerChapter
				if cfg := config.GetConfigManager(); cfg != nil {
					if sectionCfg, ok := cfg.GetSection(sectionID); ok && sectionCfg != nil {
						chapter = pve.Chapters[sectionCfg.Chapter]
					}
				}
				return &SettleBattleOutcome{
					Chapter:                chapter,
					Replayed:               true,
					SessionID:              session.SessionID,
					SectionID:              sectionID,
					IsWin:                  isWin,
					PowerCost:              0,
					Exp:                    s.playerExpForBattleLocked(uid, sectionID, session.Type2, battleType),
					LegacySettledNoReceipt: true,
				}, nil
			}
		}
	}

	// Receipt and legacy-settled replays above retain their original identity.
	// A new ordinary-mainline settlement must satisfy the immediate plotlock
	// prerequisite before any stamina, progress, reward, or receipt mutation.
	//
	// 20261130 round2：在产生任何玩法副作用（体力/活动归属/掉落/任务/推荐队/
	// 记账）之前先定本场有效玩法。2003 请求类型、直接收据与 MOH 共用这一入口，
	// 三处从此使用同一类型。双表同号且无会话/账本时在此收口（error），
	// 已匹配收据的复放在上面已提前返回，不受影响。
	resolvedBattleType, resolveErr := s.resolveSettlementBattleTypeLocked(uid, sectionID, battleType)
	if resolveErr != nil {
		log.Printf("[PVE] settle rejected uid=%d section=%d: %v (supplied type=%d)", uid, sectionID, resolveErr, battleType)
		return nil, resolveErr
	}
	battleType = resolvedBattleType
	if err := normalMainStoryPlotLockEntryErrorLocked(pve, sectionID); err != nil {
		log.Printf("[PVE] ordinary plotlock settlement rejected uid=%d section=%d: %v", uid, sectionID, err)
		return nil, err
	}
	if err := normalMainStoryBranchEntryErrorLocked(pve, sectionID); err != nil {
		log.Printf("[PVE] ordinary branch settlement rejected uid=%d section=%d: %v", uid, sectionID, err)
		return nil, err
	}
	if err := normalMainStorySectionEntryErrorLocked(pve, sectionID); err != nil {
		log.Printf("[PVE] ordinary locked section settlement rejected uid=%d section=%d: %v", uid, sectionID, err)
		return nil, err
	}
	if isWin && isMultipleRewardGroup {
		remain, isEventQuest, ok := s.eventQuestCanEnterLocked(uid, sectionID, settlementAt)
		if !isEventQuest || !ok || remain < multipleReward {
			return nil, ErrEventQuestMultipleTimes
		}
	}

	activeSubID := int32(0)
	squadID := int32(0)
	if pve != nil && pve.ActiveSession != nil && pve.ActiveSession.SectionID == sectionID {
		activeSubID = pve.ActiveSession.Type2
		squadID = pve.ActiveSession.SquadID
	} else if pve != nil && pve.ActiveSession != nil {
		squadID = pve.ActiveSession.SquadID
	}
	if squadID == 0 && pve != nil && pve.MOHSession != nil &&
		pve.MOHSession.SealedAt == 0 && !pve.MOHSession.LegacyPendingStop &&
		pve.MOHSession.SquadID > 0 &&
		(pve.MOHSession.SectionID == 0 || pve.MOHSession.SectionID == sectionID) {
		squadID = pve.MOHSession.SquadID
	}
	isTrialStage := isTrialStageForSettle(pve, sectionID)
	wantVoucher := false
	if pve != nil && pve.ActiveSession != nil && pve.ActiveSession.SectionID == sectionID {
		wantVoucher = pve.ActiveSession.UsePowerItem
	}
	powerCost := int32(0)
	if isWin {
		baseReqCost := s.requiredPowerCostForBattleLocked(uid, sectionID, activeSubID, battleType, isTrialStage, settlementAt)
		charge := s.resolveCounterfeitHalfEnergyLocked(uid, sectionID, battleType, baseReqCost, wantVoucher, multipleReward, settlementAt)
		reqCost := charge.PowerCost
		totalCost64 := int64(reqCost) * int64(multipleReward)
		if pl := s.players[uid]; pl != nil {
			settlePlayerPowerLocked(pl, settlementAt)
			if multipleReward > 1 && totalCost64 > int64(pl.Power) {
				log.Printf("[PVE] 2003 rejected: uid=%d section=%d multiple=%d powerNeed=%d have=%d",
					uid, sectionID, multipleReward, totalCost64, pl.Power)
				return nil, ErrNoPower
			}
			if reqCost > 0 && pl.Power <= 0 {
				log.Printf("[PVE] 2003 settle rejected: uid=%d section=%d zero power (cost=%d)", uid, sectionID, totalCost64)
				return nil, ErrNoPower
			}
		}
	}
	chapter, rewards, achieved, agExpList, granted, err := s.settleBattleLocked(
		uid, sectionID, isWin, tasks, agExp, battleType,
		settleBattleOptions{
			multipleReward: multipleReward,
			settledAt:      settlementAt,
			battleType:     battleType,
			usePowerItem:   wantVoucher,
		},
	)
	if err != nil {
		return nil, err
	}
	if isWin && granted != nil {
		powerCost = granted.PowerCost
	}
	var eventQuestTimesConsumed int32
	if isWin && isMultipleRewardGroup {
		if _, isEventQuest, ok := s.tryTakeEventQuestTimesCountLocked(uid, sectionID, multipleReward, settlementAt, false); !isEventQuest || !ok {
			// Same lock/timestamp and a prior count preflight make this unreachable unless
			// a storage invariant was broken; do not create a receipt without the charge.
			return nil, ErrEventQuestMultipleTimes
		}
		eventQuestTimesConsumed = multipleReward
	}

	var outcomeHeart int32
	var outcomeSupports []int32
	if isWin && !isTrialStage {
		outcomeHeart = s.sectionHeartForBattleLocked(uid, sectionID, activeSubID, battleType)
		if s.supportsEnabledForBattleLocked(pve, sectionID, battleType) {
			outcomeSupports = s.supportIDsForSquadLocked(uid, squadID)
		}
	}
	outcome := &SettleBattleOutcome{
		Chapter:                 chapter,
		Rewards:                 rewards,
		AchievedTasks:           achieved,
		AgExp:                   agExpList,
		Granted:                 granted,
		SessionID:               sessionID,
		SectionID:               sectionID,
		IsWin:                   isWin,
		PowerCost:               powerCost,
		Exp:                     s.playerExpForBattleLocked(uid, sectionID, activeSubID, battleType),
		Heart:                   outcomeHeart,
		SupportIDs:              outcomeSupports,
		EventQuestTimesConsumed: eventQuestTimesConsumed,
	}

	// A receipt is materialized only when this settlement is bound to a real,
	// non-empty BattleSession for the same section. This is the fail-closed
	// boundary for legacy direct calls and old saves with no reliable session.
	pve = s.playerPveStates[uid]
	if pve != nil && pve.ActiveSession != nil {
		session := pve.ActiveSession
		if session.SessionID != "" && session.SectionID == sectionID {
			chapterID := int32(0)
			var sectionSnapshot *model.PlayerSection
			if chapter != nil {
				chapterID = chapter.ChapterID
				sectionSnapshot = chapter.Sections[sectionID]
			}
			receipt := BuildSettleReceipt(
				session.SessionID,
				sectionID,
				isWin,
				chapterID,
				sectionSnapshot,
				rewards,
				achieved,
				agExpList,
				settlementAt,
			)
			receipt.PowerCost = powerCost
			receipt.Exp = outcome.Exp
			// Consume only a fresh report, in the same critical section as
			// receipt creation. A settled epoch belongs to an earlier session.
			if tel := s.battleTelemetry[uid]; tel != nil && tel.SectionID == sectionID && tel.DamageEpoch > tel.SettledEpoch {
				receipt.DamageRecords = s.consumeBattleDamageRecordsLocked(uid, sectionID)
			}
			if pve.SettledReceipts == nil {
				pve.SettledReceipts = make(map[int32]*model.SettleReceipt)
			}
			pve.SettledReceipts[sectionID] = receipt
			outcome.Receipt = CloneSettleReceipt(receipt)
		}
	}

	s.savePlayerLocked(uid)
	return outcome, nil
}

// settleBattleLocked 是 SettleBattle 的锁内主体（t211 抽出）。
//
// 抽出的原因：代理作战的「一场战斗链收口即结算」必须在**同一把锁**内完成
// 「结算 + 记 MOH 流水」，否则 6029 可能读到「奖励已发、流水未记」的中间态。
// 本函数不含加锁与落盘：Caller must hold s.mu，落盘时机由调用方决定
// （SettleBattle 结算完立刻落盘；SettleOnHookRound 记完流水后一次性落盘）。
func (s *Store) settleBattleLocked(uid int32, sectionID int32, isWin bool, tasks []int32, agExp int32, battleType int32, options ...settleBattleOptions) (*model.PlayerChapter, []*pb.Reward, []int32, []*pb.AgExp, *SettleGrantDetail, error) {
	multipleReward := int32(1)
	settlementAt := time.Now().Unix()
	// dropBattleType 是掉落/记账使用的玩法类型：优先取 options 显式值
	// （2003 直连路径），其次取函数参数（MOH 一场链收口只传 battleType、
	// 不构造 options）。两者都为 0 时保持旧兜底序。
	dropBattleType := battleType
	usePowerItem := false
	if len(options) > 0 {
		if options[0].multipleReward > 1 {
			multipleReward = options[0].multipleReward
		}
		if options[0].settledAt > 0 {
			settlementAt = options[0].settledAt
		}
		if options[0].battleType != 0 {
			dropBattleType = options[0].battleType
		}
		usePowerItem = options[0].usePowerItem
	}

	// 20261130：旧直连 2003（无会话、显式带主线 type=1）结算材料/讨伐关时，
	// 不能因为「类型不是 3/4」就跳过两张表各自的通关记账与任务事件。
	// 分类已在 SettleBattleWithReceipt / SettleOnHookRound 的锁内统一解析
	// （resolveSettlementBattleTypeLocked），这里不再二次改写：显式地图会话
	// 的 type=1 必须保持地图归属。

	pve, ok := s.playerPveStates[uid]
	if !ok || pve == nil {
		pve = s.initDefaultPveState(uid)
		s.playerPveStates[uid] = pve
	}
	if isWin && multipleReward > 1 {
		remain, isEventQuest, canEnter := s.eventQuestCanEnterLocked(uid, sectionID, settlementAt)
		if !isEventQuest || !canEnter || remain < multipleReward {
			return nil, nil, nil, nil, nil, ErrEventQuestMultipleTimes
		}
	}

	// ---- t12 异化航点：battleType==10 必须在**任何**主线记账之前分流 ----
	//
	// 判据只用 battleType（客户端 Common/Utility.lua:27-45 weeklyBoss=10），
	// 绝不按 sectionID 查表：周 BOSS 关卡 id（1001-1005 / 11001-15005）与
	// SpireData_Xls 塔层 id 完全重叠，查表两边都会命中错误玩法。
	//
	// 不在这里分流会发生什么（本任务修掉的真实缺陷）：
	//   1) 下面「Create dynamically in chapter 1 if not found」会把 1001 当成
	//      主线关塞进 Chapters[30010001]，客户端 ChapterSectionDataManager
	//      随即把它当主线关渲染（假关卡污染第一章面板）；
	//   2) targetSection.State 被置 Pass、PassCount++ 并触发章节星数重算与
	//      unlockNextSection —— 全是为 SectionData_Xls 里不存在的关卡编造进度；
	//   3) 末尾 recordSpireClearLocked 命中 SpireData[1001]（热熔裂缝 1 层），
	//      把周 BOSS 通关记成塔层通关。
	//
	// battleType==0 表示调用方未提供（单测与 t12 之前的旧路径）：继续走下面
	// 既有链路，语义逐字不变。
	if battleType == weeklyBossBattleType {
		return s.settleWeeklyBossLocked(uid, sectionID, isWin)
	}

	// Verified hard 1-17: reject stale/locked nodes and materialize only the
	// legitimate sectionRoad frontier. This runs before the generic chapter
	// lookup so a forged Pass can never create a hard chapter.
	if err := hardChapterSectionEntryErrorLocked(pve, sectionID); err != nil {
		log.Printf("[PVE] hard section entry rejected uid=%d section=%d: %v", uid, sectionID, err)
		return nil, nil, nil, nil, nil, err
	}
	s.repairHardChapterUnlockChainLocked(pve, time.Now().Unix())

	// Find section and chapter
	var targetChapter *model.PlayerChapter
	var targetSection *model.PlayerSection
	for _, ch := range pve.Chapters {
		if sec, exists := ch.Sections[sectionID]; exists {
			targetChapter = ch
			targetSection = sec
			break
		}
	}

	activeSubID := int32(0)
	if pve.ActiveSession != nil && pve.ActiveSession.SectionID == sectionID {
		activeSubID = pve.ActiveSession.Type2
	}
	actChapter, actSource, isActivity := activityModeInfo(sectionID, activeSubID, battleType)

	// t54：活动关进度存在独立容器 ActivitySections 里（不存在于任何主线章节）。
	if targetSection == nil {
		if sec, exists := pve.ActivitySections[sectionID]; exists && sec != nil {
			targetSection = sec
			if isActivity {
				targetChapter = activityChapterView(pve, actChapter, time.Now().Unix())
			}
		}
	}

	if targetChapter == nil || targetSection == nil {
		if isActivity {
			// 活动关（t54/全活动扩展）：进度进独立容器 ActivitySections，ChapterID 记活动章节/分组 id。
			nowSec := time.Now().Unix()
			if pve.ActivitySections == nil {
				pve.ActivitySections = make(map[int32]*model.PlayerSection)
			}
			if actSource == "SectionData" || actSource == "TimeeventsectionData" {
				ensureActivitySectionsLocked(pve, actChapter, sectionID, nowSec)
			}
			targetSection = pve.ActivitySections[sectionID]
			if targetSection == nil {
				targetSection = &model.PlayerSection{
					SectionID: sectionID,
					ChapterID: actChapter,
					State:     model.SectionStateUnlock,
					PassCount: 0,
					StarBits:  0,
					Stars:     initSectionStars(sectionID),
					UpdatedAt: nowSec,
				}
				if actSource == "TimeeventbossbattleData" {
					targetSection.BossHP = 100
					targetSection.HasBossHP = true
				}
				pve.ActivitySections[sectionID] = targetSection
			}
			// 视图共享 Sections 这张 map：recount/unlock 的写入即刻生效；
			// StarCount/LastSectionID 落在视图上（活动章无独立章节记录，丢弃无害）。
			targetChapter = activityChapterView(pve, actChapter, nowSec)
		} else {
			// full_game_20261118 修复 Ch1 污染：用配表 SectionData_Xls.chapter
			// 权威查找该关卡所属章节，不再无条件塞进 Chapters[30010001]。
			//
			// 旧代码把序章（16000000）、塔层（1001..）、暗区（1..8）、资源本
			// （11000100..）、目标歼灭（10101..）等非主线关卡全部创建为
			// Chapters[30010001].Sections[x]，污染第一章面板（假关卡出现在
			// 2008 下发、客户端章节列表乱序）。
			//
			// 修后逻辑：
			//   1. 配表查到 chapter>0：创建/复用对应的 PlayerChapter，关卡进度
			//      正确归属其真实章节。
			//   2. 配表查不到（chapter==0 或无行）：非主线关卡，各自的
			//      记账器（recordSpireClearLocked / recordDarkAreaClearLocked /
			//      recordEventQuestClearLocked / recordCounterfeitClearLocked /
			//      recordMaterialClearLocked）已经在下方 isWin 分支内独立处理；
			//      此处构造一个临时 chapter/section 只为让本函数后续逻辑不
			//      空指针，但 chapterID=0 的临时章节不写入 pve.Chapters
			//      ⇒ 不污染任何真实章节面板。
			realChapter := int32(0)
			if cfgMgr := config.GetConfigManager(); cfgMgr != nil {
				if secCfg, ok := cfgMgr.GetSection(sectionID); ok && secCfg != nil {
					realChapter = secCfg.Chapter
				}
			}
			if realChapter > 0 {
				cfgMgr := config.GetConfigManager()
				if cfgMgr != nil && isNormalMainStoryChapter(cfgMgr, realChapter) {
					// Defense-in-depth: never dynamically materialize a locked normal
					// mainline chapter or main section on spoofed 2003 settlement.
					// Rendered branch nodes whose chapter & prerequisites already passed
					// normalMainStoryBranchEntryErrorLocked may still materialize here.
					secCfg, _ := cfgMgr.GetSection(sectionID)
					if sectionID != 16100101 && (pve.Chapters[realChapter] == nil || secCfg == nil || secCfg.BranchType == 0) {
						return nil, nil, nil, nil, nil, ErrNormalMainStorySectionLocked
					}
				}
				// 配表权威章节：创建/复用真实 PlayerChapter。
				targetChapter = pve.Chapters[realChapter]
				if targetChapter == nil {
					targetChapter = &model.PlayerChapter{
						ChapterID: realChapter,
						Sections:  make(map[int32]*model.PlayerSection),
						UpdatedAt: time.Now().Unix(),
					}
					pve.Chapters[realChapter] = targetChapter
				}
				targetSection = &model.PlayerSection{
					SectionID: sectionID,
					ChapterID: realChapter,
					State:     model.SectionStateUnlock,
					PassCount: 0,
					StarBits:  0,
					Stars:     initSectionStars(sectionID),
					UpdatedAt: time.Now().Unix(),
				}
				targetChapter.Sections[sectionID] = targetSection
			} else {
				// 非主线关卡（序章 / 塔层 / 暗区 / 资源本等）：构造临时
				// 结构避免空指针，但不写入 pve.Chapters。各玩法的真实记账
				// 由下面 isWin 分支内的 recordXxxClearLocked 处理。
				log.Printf("[PVE] section %d 不属于任何主线章节（chapter=0），跳过 Chapter 记账", sectionID)
				targetChapter = &model.PlayerChapter{
					ChapterID: 0,
					Sections:  make(map[int32]*model.PlayerSection),
					UpdatedAt: time.Now().Unix(),
				}
				targetSection = &model.PlayerSection{
					SectionID: sectionID,
					ChapterID: 0,
					State:     model.SectionStateUnlock,
					PassCount: 0,
					StarBits:  0,
					Stars:     initSectionStars(sectionID),
					UpdatedAt: time.Now().Unix(),
				}
				targetChapter.Sections[sectionID] = targetSection
			}
		}
	}

	// 体力扣除与指挥官经验（t230 口径修正：只在胜利时发生）
	//
	// 旧代码无条件扣 8 点体力、按 SectionData_Xls.exp 加指挥官经验。但 2003 的
	// 请求体是客户端空 protobuf，判胜要靠上面的权威补正；真打输（或补正未命中）
	// 时关卡既不产出奖励也不推进进度，却仍要扣体力、涨经验甚至升级。
	// 失败零成本才是客户端面板的口径（失败面板不展示消耗，讨伐失败立刻重试）。
	//
	// 登记：进图（6001）不扣体力，体力只在胜利结算扣 ⇒ 失败完全免费。
	// 若将来把体力扣减前移到进图，这一处必须同步改。
	var settledPowerCost int32
	var consumedVoucher *pb.Reward
	if isWin {
		isTrialStage := isTrialStageForSettle(pve, sectionID)
		if player, exists := s.players[uid]; exists && !isTrialStage {
			nowSec := settlementAt
			settlePlayerPowerLocked(player, nowSec)
			// t60：目标歼灭/资源本按 ItemcostData 解析真实体力；其余玩法保持旧 8。
			// 目标歼灭启用定向减能凭证（1060）时按配表万分比折减，并与体力同锁原子扣券。
			baseReqCost := s.requiredPowerCostForBattleLocked(uid, sectionID, activeSubID, battleType, isTrialStage, nowSec)
			charge := s.resolveCounterfeitHalfEnergyLocked(uid, sectionID, battleType, baseReqCost, usePowerItem, multipleReward, nowSec)
			reqCost := charge.PowerCost
			totalCost := int64(reqCost) * int64(multipleReward)
			if multipleReward > 1 && totalCost > int64(player.Power) {
				return nil, nil, nil, nil, nil, ErrNoPower
			}
			if reqCost > 0 && player.Power <= 0 {
				return nil, nil, nil, nil, nil, ErrNoPower
			}
			cost := reqCost
			if multipleReward > 1 {
				cost = int32(totalCost)
			}
			settledPowerCost = deductPlayerPowerClampedLocked(player, cost, nowSec)
			if charge.UseVoucher && charge.VoucherID > 0 && charge.VoucherCount > 0 {
				if s.deductCurrencyAtLocked(uid, charge.VoucherID, int64(charge.VoucherCount), nowSec) {
					consumedVoucher = &pb.Reward{
						DefId: proto.Int32(charge.VoucherID),
						Count: proto.Int32(charge.VoucherCount),
						Type:  proto.Int32(rewardTypeOf(charge.VoucherID)),
					}
				}
			}
			// t4-amend：指挥官经验按 SectionData_Xls.exp 发放（非 SectionData 正体力关按体力×战力梯度换算），升级曲线与回体统一走 PlayerlevelData_Xls。
			s.addCommanderExpLocked(player, s.playerExpForBattleLocked(uid, sectionID, activeSubID, battleType))
		}
	}

	// Active session update
	if pve.ActiveSession != nil && pve.ActiveSession.SectionID == sectionID {
		pve.ActiveSession.State = model.BattleSessionSettled
	}

	now := settlementAt
	var achievedTasks []int32
	// starRewards 本次首次达成星条件的奖励（追加进 2003 回包 rewards）
	var starRewards []*pb.Reward

	if isWin {
		targetSection.State = model.SectionStatePass
		targetSection.PassCount++
		if targetSection.FirstPassTime == 0 {
			targetSection.FirstPassTime = now
		}
		targetSection.UpdatedAt = now
		if isActivity {
			switch actSource {
			case "TimeeventbossbattleData":
				targetSection.BossHP = 0
				targetSection.HasBossHP = true
			case "TimeeventticketbossbattleData":
				targetSection.UsedCount++
				targetSection.UsedResetAt = now
			}
		}

		// ---- 星级判定（真源驱动，替代旧的幻影 [100101,100102,100103] 三星）----
		//
		// 旧实现：len(tasks)==0（客户端 2003 请求体是空 protobuf，恒成立）就
		// 把 tasks 填成 [100101,100102,100103] 并据此置位三颗星。这三个 id
		// 在 SectionstarData_Xls 里不存在，于是**任何胜利都是三星**。
		//
		// 现在：星位对齐配表 sectionStar，逐条按 type 用服务端遥测判定
		// （见 section_star.go）。请求体里的 tasks 一律**忽略** —— 那是客户端
		// 上报，既不可信也不含任何判定依据；保留参数只为兼容既有调用方。
		s.ensureSectionStarsLocked(targetSection, sectionID)
		verdicts := make([]starVerdict, 0, len(targetSection.Stars))
		newly := make([]int32, 0, len(targetSection.Stars))
		for i, star := range targetSection.Stars {
			v := s.evaluateStarLocked(uid, sectionID, isWin, star.StarID)
			verdicts = append(verdicts, v)
			if v.Achieved {
				if !star.Achieved {
					newly = append(newly, star.StarID)
				}
				star.Achieved = true
				targetSection.StarBits |= (1 << i)
			}
		}
		// 回包 tasks = 本关**累计**已达成星条件 id（客户端 DataStar 直接对位亮星，
		// ChapterSectionDataManager.UpdateChapterInfo 用 #tasks 算关卡星数）。
		for _, star := range targetSection.Stars {
			if star.Achieved {
				achievedTasks = append(achievedTasks, star.StarID)
			}
		}
		// 星奖励：只对**本次首次达成**的星发放（防重复领取靠 Stars[].Achieved 持久化），
		// 同道具/同类型合并成单条下发（3 星 1002×90、2 星 1002×60、1 星 1002×30）。
		cfgMgr := config.GetConfigManager()
		for _, starID := range newly {
			def, ok := cfgMgr.GetSectionStar(starID)
			if !ok || def == nil {
				log.Printf("[STAR] uid=%d section=%d star=%d 首次达成但配表缺失奖励定义，跳过发放", uid, sectionID, starID)
				continue
			}
			if rw := starRewardFor(def); rw != nil {
				appendMergedStarReward(&starRewards, rw)
				s.creditStarRewardLocked(uid, def)
			}
		}
		if len(starRewards) > 0 {
			log.Printf("[STAR] uid=%d section=%d 星奖励首次发放 %d 星 -> 合并 %d 条（starRewardId=%v）", uid, sectionID, len(newly), len(starRewards), config.GetConfigManager().SectionStarRewardIDs(sectionID))
		}
		logStarVerdicts(uid, sectionID, verdicts, newly)

		// Recount total stars for chapter（t92 提炼共用，见 pve_settle_special.go）。
		recountChapterStars(targetChapter)

		// Unlock next section in chapter / activity group
		if isActivity && actSource != "SectionData" && actSource != "TimeeventsectionData" {
			unlockNextActivityModeSectionLocked(pve, config.GetConfigManager(), actSource, sectionID, now)
		} else {
			unlockNextSection(targetChapter, sectionID)
		}
		// t3：1-10 通关当刻播种第二章（幂等；store 写锁内，落盘由本函数末尾 saveLocked 覆盖）。
		s.ensureChapter2UnlockLocked(pve, now)
		// t217：2-10 通关当刻播种第三章（同口径，幂等）。
		s.ensureChapter3UnlockLocked(pve, now)
		// 第四章解锁：3-10 通关当刻播种第四章（同口径，幂等）。
		s.ensureChapter4UnlockLocked(pve, now)
		s.ensureMainStoryChapterUnlocksLocked(pve, now)
		// 困难章末战通关当刻播种下一困难章；章内下一格已由
		// unlockNextSection 按 sectionRoad 在同一存储事务内推进。
		s.repairHardChapterUnlockChainLocked(pve, now)
	}

	// Rewards: 配表驱动掉落（t2，见 pve_settle_drops.go）+ 本次新达成星奖励，
	// 只在胜利时发放（F1 fix: rewards array gated by isWin）。
	//
	// 旧实现在此写死 Gold 1001x1000 + 备用燃料 60000030x2 且每通关必发：
	// 60000030 根本不在多数关卡的掉落表里（如 1-1 首通表只有 {10000006,1001}），
	// 金币也不在任何通关列里——这正是「弹窗有物品、背包不对/内容不对」的根因。
	var rewards []*pb.Reward
	granted := &SettleGrantDetail{PowerCost: settledPowerCost}
	if isWin {
		if consumedVoucher != nil {
			granted.ConsumedCosts = append(granted.ConsumedCosts, consumedVoucher)
		}
		if isActivity {
			s.deductActivityEntryNonStaminaCostsLocked(uid, sectionID, activeSubID, granted)
		}
		drops := s.buildSettleDropsLocked(
			uid, sectionID, targetSection.PassCount == 1, newDropRand(),
			settleBattleOptions{multipleReward: multipleReward, settledAt: settlementAt, battleType: dropBattleType},
		)
		s.GrantDropsIntoDetailLocked(uid, granted, drops.itemIDs, newDropRand())
		granted.Equips = append(granted.Equips, drops.newEquips...)
		granted.ArmorGirls = append(granted.ArmorGirls, drops.newAGs...)
		granted.NewSupports = append(granted.NewSupports, drops.newSupports...)
		rewards = append(rewards, drops.rewards...)
		// 星奖励跟在通关奖励后面（客户端 UIBattleSettlement 按 rewards 全量展示）
		rewards = append(rewards, starRewards...)
	}

	var agExpList []*pb.AgExp
	if isWin {
		cfgMgr := config.GetConfigManager()
		isTrialStage := (cfgMgr != nil && cfgMgr.IsTrialSection(sectionID)) ||
			(pve.ActiveSession != nil && pve.ActiveSession.SectionID == sectionID && pve.ActiveSession.IsTrial)
		if !isTrialStage && cfgMgr != nil {
			if sec, sok := cfgMgr.GetSection(sectionID); sok && sec != nil && sec.SectionType == 4 {
				isTrialStage = true
			}
		}
		if !isTrialStage {
			// t254：只发本场出战编队成员的经验。
			squadID := int32(0)
			if pve.ActiveSession != nil {
				squadID = pve.ActiveSession.SquadID
			}
			if squadID == 0 && pve.MOHSession != nil &&
				pve.MOHSession.SealedAt == 0 && !pve.MOHSession.LegacyPendingStop &&
				pve.MOHSession.SquadID > 0 &&
				(pve.MOHSession.SectionID == 0 || pve.MOHSession.SectionID == sectionID) {
				squadID = pve.MOHSession.SquadID
			}
			recipients := s.battleExpRecipientsLocked(uid, squadID)
			agExpList = s.grantBattleAGExpLocked(recipients, uid, sectionID, battleType, agExp)
			if len(recipients) == 0 {
				// 编队不可解析（老档未补队 / 夹具）：零授予，不再回退成全量战姬。
				log.Printf("[PVE] 2003 战姬经验零授予 uid=%d section=%d squad=%d：出战编队不可解析",
					uid, sectionID, squadID)
			}
			s.grantBattleFavorabilityLocked(uid, sectionID, activeSubID, battleType, squadID)
		} else {
			log.Printf("[PVE] 2003 试用关零战姬经验授予 uid=%d section=%d (sectionType=3/trial)", uid, sectionID)
		}
	}

	// ---- t29 任务事件（真实生产调用点）----
	//
	// 战斗结算是最重要的任务事件来源：一次胜利同时喂 battle_win、
	// battle_win_main（或 challenge_stage）、enemy_kill 三类计数器，
	// 再由 recomputeTaskProgressLocked 反推到 funType=7/10/41/15/16/17/45。
	//
	// 用 recordTaskEventLocked（持锁版）而不是 RecordTaskEvents：本函数已持有
	// s.mu 写锁，再包一层会自锁死。落盘由本函数末尾的 saveLocked 统一覆盖，
	// 因此「战斗奖励入包」与「任务进度前进」在同一次事务里发生，不会分裂。
	if isWin {
		// ---- t5 日常作战：塔层通关记账 ----
		//
		// 热熔裂缝（SpiregroupData.spireType=1）与属性塔/三色塔（spireType=2）
		// 的层 id 都不在 MapData_Xls 里，走的是「SpireData_Xls 直接进战」的
		// 简化战斗链；因此它们的进度不能靠主线那套 Chapter/Section 记账，
		// 必须在这里写回 PlayerSpire.ClearFloors / PlayerThreeColorTower。
		// 客户端依赖「从前到后连续 clear=true」推塔层进度
		// （client_dump/lua/Data/PveDataManager.lua:726-739 GetTowerDisplayData），
		// 所以每次胜利都要落账。非塔关卡该函数直接返回 false，无副作用。
		s.recordSpireClearLocked(pve, sectionID, now)

		// ---- t72 日常作战：压制暗区通关记账 ----
		//
		// 暗区 8 层的 id（1..8）既不在 MapData_Xls 也不在 SpireData_Xls，
		// 主线那套 Chapter/Section 记账完全覆盖不到，必须在同一事务里写回
		// PlayerPveState.DarkAreas[1].ClearFloors。2005 的
		// DarkAreaBean.state 只能由它推导（命中发 2，未命中发 0）。
		// 非暗区 sectionID 该函数直接返回 false，零副作用。
		s.recordDarkAreaClearLocked(pve, sectionID, now)

		// ---- t2 日常作战：资源本通关记账 ----
		//
		// 资源本（11000100/22000100/33000100/44000100 等）既不在 MapData_Xls 也
		// 不在 SectionData_Xls，主线那套 Chapter/Section 记账覆盖不到；它们的解锁
		// 由 PlayerPveState.EventQuests[group].ClearedSections 推导（2005 只下发到
		// 当前可打关）。非资源本 sectionID 该函数直接返回 false，零副作用。
		s.recordEventQuestClearLocked(pve, sectionID, now)

		// ---- t6 目标歼灭通关记账 ----
		// 目标歼灭关卡（10101..10111 等）通关时，写入 PlayerPveState.Counterfeits[sectionID]
		// 并置 ClearedToday=true、DailyPassCount++ 与解锁下一阶段。
		// 非目标歼灭 sectionID 直接返回 false，零副作用。
		//
		// 20261129 同号隔离：10110 同时是 MaterialData 的热熔第 11 阶段与
		// CounterfeitcopiesData 的人马讨伐 10。旧实现无条件两边都记，打通
		// 热熔 11 会凭空解锁人马讨伐 10/11（反之亦然）。battleType 是唯一
		// 权威判据：3 只记数据采集、4 只记目标歼灭。
		//
		// 20261130：type=0（旧直连/冷启动）且本关双表同号时，只认本场胜利
		// 账本的 battleId 归属；账本缺失则两侧都不记（绝不按表序猜）。
		// 仅唯一归属的旧入口仍保留「查表自然命中」的兼容语义。
		recordCounterfeit := dropBattleType == 0 || dropBattleType == BattleTypeCounterfeit
		recordMaterial := dropBattleType == 0 || dropBattleType == BattleTypeMaterial
		if dropBattleType == 0 && hasMaterialConfig(sectionID) && hasCounterfeitConfig(sectionID) {
			recordCounterfeit = false
			recordMaterial = false
			switch s.dualBattleTypeFromLedgerLocked(uid, sectionID) {
			case BattleTypeCounterfeit:
				recordCounterfeit = true
			case BattleTypeMaterial:
				recordMaterial = true
			}
		}
		if recordCounterfeit {
			s.recordCounterfeitClearLocked(pve, sectionID, now)
		}

		// ---- t166 数据采集（觉醒材料本）通关记账 ----
		// 数据采集关卡（10010..10046）通关时，写入 PlayerPveState.Materials[sectionID]
		// 置 Clear=true、DailyChangeTime++、PassTime=now，并按 MaterialData.UnlockID
		// 解锁下一难度关卡。非数据采集 sectionID 直接返回 false，零副作用。
		if recordMaterial {
			s.recordMaterialClearLocked(pve, sectionID, now)
		}

		// 区域探索迷宫（MazeData_Xls 16200101..16200203）通关记账。
		s.recordMazeClearLocked(pve, sectionID, now)

		// 6034 关卡最近真实通关推荐编队记录（按 sectionID + battleType 保留最多 10 名不同玩家）。
		winSquadID := int32(0)
		if pve != nil && pve.ActiveSession != nil {
			winSquadID = pve.ActiveSession.SquadID
		}
		winBattleType := battleType
		if winBattleType == 0 && pve != nil && pve.ActiveSession != nil && pve.ActiveSession.SectionID == sectionID {
			winBattleType = pve.ActiveSession.BattleType
		}
		if winBattleType == 0 {
			if cfgMgr := config.GetConfigManager(); cfgMgr != nil {
				if d, ok := cfgMgr.GetDarkArea(sectionID); ok && d != nil && d.BattleID > 0 {
					winBattleType = BattleTypeDarkArea
				}
			}
		}
		var winStarBits int32
		if targetSection != nil {
			winStarBits = targetSection.StarBits
		}
		s.recordSectionRecommendTeamLocked(uid, sectionID, winBattleType, winSquadID, winStarBits, now)

		facts := BattleTaskFacts{
			SectionID:  sectionID,
			IsWin:      isWin,
			EnemyKills: enemyKillsLocked(s, uid),
			BossKills:  bossKillsLocked(s, uid),
			FirstPass:  targetSection.PassCount == 1,
			// 10110 双表同号：任务事件必须按 2003 的玩法类型分流，
			// 否则数据采集热熔 11 会点亮「目标歼灭」与讨伐 Boss 击杀。
			BattleType: dropBattleType,
		}
		for _, ev := range TaskEventsForBattle(facts) {
			s.recordTaskEventLocked(uid, ev.Key, ev.Delta)
		}
		// 章节通关数（funType=6 命运序曲）：通关可能让某章「全关卡 Pass」。
		// 章节数是**存量事实**，只能抬升不能累加，因此按差值补。
		if pve != nil {
			if cleared := int32(countClearedChapters(pve)); cleared > 0 {
				if cur := s.taskCounterValueLocked(uid, TaskCounterChapterClear); cur < cleared {
					s.recordTaskEventLocked(uid, TaskCounterChapterClear, cleared-cur)
				}
			}
		}
		// 战姬收集数同步（首次通关常伴随新战姬入手，funType=33）。
		s.observeTaskCountersLocked(uid)
		// 计数器变了就立即重算，让「打完这场就能领」在下一个 8003/8002 立刻可见。
		s.recomputeTaskProgressLocked(uid)
	}
	return targetChapter, rewards, achievedTasks, agExpList, granted, nil
}
