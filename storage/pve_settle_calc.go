package storage

// PVE 结算数值计算与好感/经验/体力辅助（由 pve_settle.go 拆分）

import (
	"math"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

func isTrialStageForSettle(pve *model.PlayerPveState, sectionID int32) bool {
	cfgMgr := config.GetConfigManager()
	if cfgMgr != nil && cfgMgr.IsTrialSection(sectionID) {
		return true
	}
	if pve != nil && pve.ActiveSession != nil && pve.ActiveSession.SectionID == sectionID && pve.ActiveSession.IsTrial {
		return true
	}
	if cfgMgr != nil {
		if sec, sok := cfgMgr.GetSection(sectionID); sok && sec != nil && sec.SectionType == 4 {
			return true
		}
	}
	return false
}

func (s *Store) requiredPowerCostForBattleLocked(uid, sectionID, activitySubID, battleType int32, isTrial bool, now int64) int32 {
	if isTrial || battleType == weeklyBossBattleType || battleType == 7 || battleType == 19 || battleType == 20 {
		return 0
	}
	if battleType == BattleTypeSpire {
		if cost, ok := spireBaseEnergyCost(sectionID); ok {
			return cost
		}
	}
	cfg := config.GetConfigManager()
	if _, _, isActivity := activityModeInfo(sectionID, activitySubID, battleType); isActivity {
		if cfg != nil {
			if meta, ok := cfg.ResolveActivitySectionMeta(sectionID, activitySubID); ok && meta != nil {
				return activityStaminaCost(cfg, meta.EnterCostID)
			}
		}
	}
	if cfg != nil {
		if sec, ok := cfg.GetSection(sectionID); ok && sec != nil {
			if sec.MapCost == 0 {
				return 0
			}
			if battleType == 0 || battleType == BattleTypeMain || battleType == BattleTypeMaze || battleType == BattleTypeTimeMain {
				if cost, okCost := sectionBaseEnergyCost(sectionID); okCost {
					return cost
				}
			}
		}
	}
	if s != nil && uid > 0 {
		return s.battleEnergyCostLocked(uid, sectionID, battleType, now)
	}
	return BaseEnergyCost(sectionID, battleType)
}

func activityStaminaCost(cfg *config.ConfigManager, costID int32) int32 {
	if cfg == nil || costID <= 0 {
		return 0
	}
	ag, err := config.GetAGGrowth()
	if err != nil || ag == nil {
		return 0
	}
	costCfg, ok := ag.ItemCost(costID)
	if !ok || costCfg == nil {
		return 0
	}
	var stamina int32
	for _, mc := range costCfg.MoneyCost {
		if mc.ItemID == pb.CoinStrength && mc.CostNum > 0 {
			stamina += mc.CostNum
		}
	}
	return stamina
}

func (s *Store) deductActivityEntryNonStaminaCostsLocked(uid, sectionID, activitySubID int32, granted *SettleGrantDetail) {
	if s == nil || uid <= 0 || sectionID <= 0 {
		return
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return
	}
	meta, ok := cfg.ResolveActivitySectionMeta(sectionID, activitySubID)
	if !ok || meta == nil || meta.EnterCostID <= 0 {
		return
	}
	ag, err := config.GetAGGrowth()
	if err != nil || ag == nil {
		return
	}
	costCfg, ok := ag.ItemCost(meta.EnterCostID)
	if !ok || costCfg == nil {
		return
	}
	ts := pb.NextSyncUpdateTimeMS()
	for _, mc := range costCfg.MoneyCost {
		if mc.ItemID <= 0 || mc.ItemID == pb.CoinStrength || mc.CostNum <= 0 {
			continue
		}
		if s.currencyBalanceLocked(uid, mc.ItemID) >= mc.CostNum && s.deductCurrencyLocked(uid, mc.ItemID, mc.CostNum) {
			if granted != nil {
				// 扣费只记录到 ConsumedCosts（供 MOH history.cost 与 10011 终值查表同步），
				// 严禁把扣后剩余余额混入 granted.Currency（后者是纯正向奖励 delta，混入会导致
				// BuildMOHSettleRewardList 把剩余门票当成本轮战报奖励）。
				if !pb.AllowedCurrencyID(mc.ItemID) {
					rem := s.itemCountLocked(uid, mc.ItemID)
					granted.Items = append(granted.Items, &model.PlayerItem{
						ID:         mc.ItemID,
						Count:      rem,
						UpdateTime: ts,
					})
				}
				granted.ConsumedCosts = append(granted.ConsumedCosts, &pb.Reward{
					DefId: proto.Int32(mc.ItemID),
					Count: proto.Int32(mc.CostNum),
					Type:  proto.Int32(rewardTypeOf(mc.ItemID)),
				})
			}
		}
	}
	for _, ic := range costCfg.ItemCost {
		if ic.ItemID <= 0 || ic.CostNum <= 0 {
			continue
		}
		if s.itemCountLocked(uid, ic.ItemID) >= ic.CostNum {
			s.takeItemLocked(uid, ic.ItemID, ic.CostNum)
			if granted != nil {
				rem := s.itemCountLocked(uid, ic.ItemID)
				granted.Items = append(granted.Items, &model.PlayerItem{
					ID:         ic.ItemID,
					Count:      rem,
					UpdateTime: ts,
				})
				granted.ConsumedCosts = append(granted.ConsumedCosts, &pb.Reward{
					DefId: proto.Int32(ic.ItemID),
					Count: proto.Int32(ic.CostNum),
					Type:  proto.Int32(rewardTypeOf(ic.ItemID)),
				})
			}
		}
	}
}

// enemyKillsLocked 读本场战斗遥测的击杀数（无遥测返回 0）。
// Caller must hold s.mu.
func enemyKillsLocked(s *Store, uid int32) int32 {
	tel := s.battleTelemetry[uid]
	if tel == nil {
		return 0
	}
	return tel.EnemyKills
}

// bossKillsLocked 读本场战斗遥测的 Boss 击杀数（无遥测返回 0）。
// 读取侧同样按 EnemyKills 钳制：旧遥测没有 BossKills 字段时按 0 处理，
// 脏值也不会让「非 Boss 击杀」变成负数（t186:141-158）。
// Caller must hold s.mu.
func bossKillsLocked(s *Store, uid int32) int32 {
	tel := s.battleTelemetry[uid]
	if tel == nil {
		return 0
	}
	kills := tel.BossKills
	if kills < 0 {
		kills = 0
	}
	if kills > tel.EnemyKills {
		kills = tel.EnemyKills
	}
	return kills
}

// PlayerExpForSection 返回关卡配表的指挥官经验（SectionData_Xls.exp；
// 无 SectionData 行的正体力资源/数据采集/目标歼灭关按推荐战力梯度×体力换算）。
func PlayerExpForSection(sectionID int32) int32 {
	return (*Store)(nil).playerExpForBattleLocked(0, sectionID, 0, 0)
}

func (s *Store) playerExpForBattleLocked(uid, sectionID, activitySubID, battleType int32) int32 {
	if sectionID <= 0 || battleType == weeklyBossBattleType || battleType == 7 || battleType == BattleTypeDarkArea || battleType == BattleTypeCatBall || battleType == 20 {
		return 0
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return 0
	}
	if sec, ok := cfg.GetSection(sectionID); ok && sec != nil {
		if sec.SectionType == 4 || sec.Exp <= 0 {
			return 0
		}
		return sec.Exp
	}
	if cost, rec, ok := s.nonSectionStaminaRecommendLocked(uid, sectionID, battleType); ok && cost > 0 {
		return playerExpByStaminaAndRecommend(cost, rec)
	}
	return 0
}

func playerExpByStaminaAndRecommend(stamina, recommend int32) int32 {
	if stamina <= 0 {
		return 0
	}
	rate := int32(400)
	switch {
	case recommend < 1500:
		rate = 200
	case recommend < 2300:
		rate = 325
	}
	return stamina * rate
}

func agExpPerUnitByStaminaAndRecommend(stamina, recommend int32) int32 {
	if stamina <= 0 {
		return 0
	}
	rate := int32(180)
	if recommend < 2000 {
		rate = 100
	}
	return stamina * rate
}

// nonSectionStaminaRecommendLocked 解析无 SectionData 行且真实耗体的关卡（资源本/数据采集/目标歼灭）
// 的单场体力消耗与推荐战力。爬塔/暗区/迷宫/周BOSS/猫球/肉鸽/未知关卡一律返回 ok=false。
func (s *Store) nonSectionStaminaRecommendLocked(uid, sectionID, battleType int32) (cost, recommend int32, ok bool) {
	if sectionID <= 0 || battleType == 9 || battleType == weeklyBossBattleType || battleType == 7 || battleType == BattleTypeDarkArea || battleType == BattleTypeCatBall || battleType == 20 {
		return 0, 0, false
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return 0, 0, false
	}
	if sec, sok := cfg.GetSection(sectionID); sok && sec != nil {
		return 0, 0, false
	}
	if sp, sok := cfg.GetSpireData(sectionID); sok && sp != nil {
		return 0, 0, false
	}
	if spLua, sok := config.GetSpireLua(sectionID); sok && spLua != nil {
		return 0, 0, false
	}
	if da, dok := cfg.GetDarkArea(sectionID); dok && da != nil {
		return 0, 0, false
	}
	if mz, mok := cfg.GetMaze(sectionID); mok && mz != nil {
		return 0, 0, false
	}
	if eq, eok := cfg.GetEventQuest(sectionID); eok && eq != nil && eq.BattleID > 0 {
		if s != nil && uid > 0 {
			cost = s.battleEnergyCostLocked(uid, sectionID, battleType, time.Now().Unix())
		} else {
			cost = BaseEnergyCost(sectionID, battleType)
		}
		if cost <= 0 {
			return 0, 0, false
		}
		return cost, eq.RecommendStrength, true
	}
	// 10110 同号消歧：battleType==3 时只认 MaterialData，battleType==4 时只认
	// CounterfeitcopiesData；0（旧调用点/单测）保持「先材料后讨伐」的原兜底序。
	if battleType == BattleTypeCounterfeit {
		if cf, cok := cfg.GetCounterfeitCopy(sectionID); cok && cf != nil && cf.BattleID > 0 {
			cost = BaseEnergyCost(sectionID, battleType)
			if cost <= 0 {
				return 0, 0, false
			}
			return cost, cf.RecommendStrength, true
		}
		return 0, 0, false
	}
	if mat, mok := cfg.GetMaterialCopy(sectionID); mok && mat != nil && mat.BattleID > 0 {
		cost = BaseEnergyCost(sectionID, battleType)
		if cost <= 0 {
			return 0, 0, false
		}
		return cost, mat.RecommendStrength, true
	}
	if battleType == BattleTypeMaterial {
		return 0, 0, false
	}
	if cf, cok := cfg.GetCounterfeitCopy(sectionID); cok && cf != nil && cf.BattleID > 0 {
		cost = BaseEnergyCost(sectionID, battleType)
		if cost <= 0 {
			return 0, 0, false
		}
		return cost, cf.RecommendStrength, true
	}
	return 0, 0, false
}

// grantBattleAGExpLocked 结算编队战姬经验。
//
// 口径：
//   - 若调用方显式指定 agExp > 0（测试/特殊入参），对每位出战战姬按 agExp 结算；
//   - 真实客户端传 agExp == 0 时：
//   - SectionData.girlExp > 0：按原版小队总池均分给当前编队人数（4人满编恰为 Wiki 单人值）；
//   - 无 SectionData 行的正体力副本（资源本/数据采集/目标歼灭）：按推荐战力×体力算单人基准；
//   - 满级溢出折算（SystemconfigData 99900100 = 50%）：满级队友未吸收份额按比例均分给未满级队友。
//
// Caller must hold s.mu.Lock.
func (s *Store) grantBattleAGExpLocked(recipients []*model.ArmorGirl, uid, sectionID, battleType, suppliedAgExp int32) []*pb.AgExp {
	if len(recipients) == 0 {
		return nil
	}
	agExpList := make([]*pb.AgExp, 0, len(recipients))
	agExpBonusBps := s.prestigeBuffBpsLocked(uid, config.PrestigeItemAGBattleExp)
	if suppliedAgExp > 0 {
		effectiveSupplied := applyPrestigePercentBonus(suppliedAgExp, agExpBonusBps)
		for _, ag := range recipients {
			if ag == nil {
				continue
			}
			num := s.applyBattleExpLocked(ag, effectiveSupplied)
			agExpList = append(agExpList, &pb.AgExp{
				Id:  proto.Int32(ag.GUID),
				Num: proto.Int32(num),
				Now: proto.Int32(ag.CurExp),
			})
		}
		return agExpList
	}

	var baseEach int32
	if cfgMgr := config.GetConfigManager(); cfgMgr != nil {
		if sec, ok := cfgMgr.GetSection(sectionID); ok && sec != nil {
			if sec.GirlExp > 0 {
				baseEach = sec.GirlExp / int32(len(recipients))
			}
		} else if cost, rec, ok := s.nonSectionStaminaRecommendLocked(uid, sectionID, battleType); ok && cost > 0 {
			baseEach = agExpPerUnitByStaminaAndRecommend(cost, rec)
		}
	}
	baseEach = applyPrestigePercentBonus(baseEach, agExpBonusBps)

	growth, _ := config.GetAGGrowth()
	isMax := make([]bool, len(recipients))
	var maxCount, unmaxCount int32
	for i, ag := range recipients {
		if ag == nil {
			continue
		}
		capped := false
		if growth != nil {
			if maxLv := growth.MaxLevel(ag.Star); maxLv > 0 && ag.Level >= maxLv {
				capped = true
			}
		}
		isMax[i] = capped
		if capped {
			maxCount++
		} else {
			unmaxCount++
		}
	}

	bonusEach := int32(0)
	if baseEach > 0 && maxCount > 0 && unmaxCount > 0 && growth != nil {
		if share := growth.MaxLevelExpShareRatio(); share > 0 {
			sharedTotal := int32(math.Floor(float64(baseEach) * float64(maxCount) * share))
			bonusEach = sharedTotal / unmaxCount
		}
	}

	for i, ag := range recipients {
		if ag == nil {
			continue
		}
		grant := int32(0)
		if !isMax[i] {
			grant = baseEach + bonusEach
		}
		num := s.applyBattleExpLocked(ag, grant)
		agExpList = append(agExpList, &pb.AgExp{
			Id:  proto.Int32(ag.GUID),
			Num: proto.Int32(num),
			Now: proto.Int32(ag.CurExp),
		})
	}
	return agExpList
}

// BattleHeartItem represents an ArmorGirl or SupportGirl favorability update for 4017 ArmorGirlHeartPush.
type BattleHeartItem struct {
	ID      int32
	Value   int32
	LevelUp bool
}

// HasSettledReceiptForActiveSession reports whether the active BattleSession for sectionID already has a settled receipt or Settled marker.
func (s *Store) HasSettledReceiptForActiveSession(uid, sectionID int32) bool {
	if s == nil || uid <= 0 || sectionID <= 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	pve := s.playerPveStates[uid]
	if pve == nil || pve.ActiveSession == nil {
		return false
	}
	sess := pve.ActiveSession
	if sess.SessionID == "" || sess.SectionID != sectionID {
		return false
	}
	if r := pve.SettledReceipts[sectionID]; r != nil && r.SessionID == sess.SessionID && r.SectionID == sectionID {
		return true
	}
	return sess.State == model.BattleSessionSettled
}

func (s *Store) sectionHeartForBattleLocked(uid, sectionID, activitySubID, battleType int32) int32 {
	if sectionID <= 0 || battleType == weeklyBossBattleType || battleType == 7 || battleType == BattleTypeDarkArea || battleType == BattleTypeCatBall || battleType == 20 {
		return 0
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return 0
	}
	baseHeart := int32(0)
	if sec, ok := cfg.GetSection(sectionID); ok && sec != nil {
		if sec.SectionType == 4 {
			return 0
		}
		if sec.Heart > 0 {
			baseHeart = sec.Heart
		}
	} else if meta, ok := cfg.ResolveActivitySectionMeta(sectionID, activitySubID); ok && meta != nil && meta.Heart > 0 {
		baseHeart = meta.Heart
	} else if cost, _, ok := s.nonSectionStaminaRecommendLocked(uid, sectionID, battleType); ok && cost > 0 {
		// 非 SectionData 正体力副本（资源本/数据采集/目标歼灭）按原版主线 1:1 体力换算。
		baseHeart = cost
	}
	if baseHeart <= 0 {
		return 0
	}
	return baseHeart + s.homeComfortHeartBonusLocked(uid, cfg)
}

func (s *Store) homeComfortHeartBonusLocked(uid int32, cfg *config.ConfigManager) int32 {
	if s == nil || uid <= 0 || cfg == nil {
		return 0
	}
	st := s.homeStates[uid]
	if st == nil {
		return 0
	}
	comfort := st.MasterShip.Conformable
	if len(st.MasterShip.FurnishSuit) > 0 {
		comfort = RecalcHomeComfortLocked(st, cfg)
	}
	return cfg.GetHomeComfortableValue(comfort)
}

// SupportsEnabledForBattle reports whether support girls participate in and settle for (sectionID, battleType).
func (s *Store) SupportsEnabledForBattle(uid, sectionID, battleType int32) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.supportsEnabledForBattleLocked(s.playerPveStates[uid], sectionID, battleType)
}

func (s *Store) supportsEnabledForBattleLocked(pve *model.PlayerPveState, sectionID, battleType int32) bool {
	if sectionID == config.PrologueSectionID || battleType == 7 || isTrialStageForSettle(pve, sectionID) {
		return false
	}
	effType := battleType
	if effType == 0 && pve != nil {
		if pve.ActiveSession != nil && pve.ActiveSession.SectionID == sectionID && pve.ActiveSession.BattleType != 0 {
			effType = pve.ActiveSession.BattleType
		} else if pve.MOHSession != nil && pve.MOHSession.SectionID == sectionID && pve.MOHSession.BattleType != 0 {
			effType = pve.MOHSession.BattleType
		}
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return false
	}
	if effType == 0 && sectionID > 0 {
		switch {
		case func() bool { d, ok := cfg.GetDarkArea(sectionID); return ok && d != nil && d.BattleID > 0 }():
			effType = BattleTypeDarkArea
		case func() bool { c, ok := cfg.GetCounterfeitCopy(sectionID); return ok && c != nil && c.BattleID > 0 }():
			effType = BattleTypeCounterfeit
		case func() bool { m, ok := cfg.GetMaterialCopy(sectionID); return ok && m != nil && m.BattleID > 0 }():
			effType = 3
		case func() bool { eq, ok := cfg.GetEventQuest(sectionID); return ok && eq != nil && eq.BattleID > 0 }():
			effType = 8
		case func() bool { sp, ok := cfg.GetSpireData(sectionID); return ok && sp != nil && sp.BattleID > 0 }():
			effType = 5
		case func() bool { sec, ok := cfg.GetSection(sectionID); return ok && sec != nil }():
			effType = 1
		default:
			if _, ok := cfg.ResolveActivitySectionMeta(sectionID, 0); ok {
				effType = 9
			}
		}
	}
	if effType == 0 || effType == 7 {
		return false
	}
	return cfg.GetSectionSupportAvailable(effType, sectionID)
}

// supportIDsForSquadLocked returns owned & enabled SupportGirl IDs from the given squad (or fallback formation).
// Caller must hold at least s.mu.RLock.
func (s *Store) supportIDsForSquadLocked(uid, squadID int32) []int32 {
	if s == nil || uid <= 0 {
		return nil
	}
	var formation *model.Formation
	if squadID > 0 {
		formation = s.findFormationLocked(uid, squadID)
	}
	if formation == nil {
		formation = s.pickFormationLocked(uid)
	}
	if formation == nil || len(formation.Assist) == 0 {
		return nil
	}
	owned := make(map[int32]bool, len(s.playerSupportGirls[uid]))
	for _, sg := range s.playerSupportGirls[uid] {
		if sg != nil && sg.ID > 0 {
			owned[sg.ID] = true
		}
	}
	if len(owned) == 0 {
		return nil
	}
	cfg := config.GetConfigManager()
	ids := make([]int32, 0, len(formation.Assist))
	for _, id := range formation.Assist {
		if id <= 0 || !owned[id] {
			continue
		}
		if cfg != nil {
			if ag, ok := cfg.GetSupportAG(id); !ok || ag == nil || ag.Open == 0 {
				continue
			}
		}
		ids = append(ids, id)
	}
	return mohDedupeIDs(ids)
}

// grantBattleFavorabilityLocked adds SectionData.heart (or non-section stamina 1:1) + home comfort bonus
// to deployed formation AGs and participating support girls,
// clamped by AgheartData_Xls (and OathlevelData_Xls if oath unlocked). Caller must hold s.mu.Lock.
func (s *Store) grantBattleFavorabilityLocked(uid, sectionID, activeSubID, battleType, squadID int32) {
	heartAdd := s.sectionHeartForBattleLocked(uid, sectionID, activeSubID, battleType)
	if heartAdd <= 0 {
		return
	}
	cfg := config.GetConfigManager()
	fm := config.GetFavorManager()
	agGrowth, _ := config.GetAGGrowth()

	for _, ag := range s.battleExpRecipientsLocked(uid, squadID) {
		if ag == nil {
			continue
		}
		if agGrowth != nil {
			if meta, ok := agGrowth.Meta(ag.TableID); ok && meta != nil && meta.Type != 1 {
				continue
			}
		}
		maxHeart := int32(54500)
		if fm != nil {
			if m := fm.GetAgHeartMax(ag.TableID); m > 0 {
				maxHeart = m
			}
			if favorOathHeartUnlocked(cfg, fm, ag) {
				if om := oathHeartMax(fm, ag.TableID); om > maxHeart {
					maxHeart = om
				}
			}
		}
		if ag.Favorability >= maxHeart {
			continue
		}
		next := int64(ag.Favorability) + int64(heartAdd)
		if next > int64(maxHeart) {
			next = int64(maxHeart)
		}
		if int32(next) > ag.Favorability {
			ag.Favorability = int32(next)
			s.ensureOathRippleSlotsLocked(ag, cfg)
			ag.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
			s.unlockFavorVoiceHandbookLocked(uid, ag.TableID, ag.TableID, ag.Favorability, false)
		}
	}

	var supportIDs []int32
	if s.supportsEnabledForBattleLocked(s.playerPveStates[uid], sectionID, battleType) {
		supportIDs = s.supportIDsForSquadLocked(uid, squadID)
	}
	if len(supportIDs) > 0 {
		wanted := make(map[int32]bool, len(supportIDs))
		for _, id := range supportIDs {
			wanted[id] = true
		}
		for _, sg := range s.playerSupportGirls[uid] {
			if sg == nil || !wanted[sg.ID] {
				continue
			}
			configAGID := sg.ShowID
			if configAGID <= 0 {
				configAGID = sg.ID
			}
			maxHeart := int32(54500)
			if fm != nil {
				if m := fm.GetAgHeartMax(configAGID); m > 0 {
					maxHeart = m
				}
			}
			if sg.Favorability >= maxHeart {
				continue
			}
			next := int64(sg.Favorability) + int64(heartAdd)
			if next > int64(maxHeart) {
				next = int64(maxHeart)
			}
			if int32(next) > sg.Favorability {
				sg.Favorability = int32(next)
				s.unlockFavorVoiceHandbookLocked(uid, sg.ID, configAGID, sg.Favorability, false)
			}
		}
	}
}

// BuildBattleHeartPushData builds 4017 ArmorGirlHeartPush items for deployed AGs and participating support girls.
func (s *Store) BuildBattleHeartPushData(uid int32, agExp []*pb.AgExp, supportIDs []int32) ([]BattleHeartItem, []BattleHeartItem) {
	if s == nil || uid <= 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	byGUID := make(map[int32]*model.ArmorGirl, len(s.playerArmorGirls[uid]))
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil {
			byGUID[ag.GUID] = ag
		}
	}
	seenTable := make(map[int32]bool, len(agExp))
	var agItems []BattleHeartItem
	for _, e := range agExp {
		if e == nil || e.GetId() <= 0 {
			continue
		}
		ag := byGUID[e.GetId()]
		if ag == nil || ag.TableID <= 0 || seenTable[ag.TableID] {
			continue
		}
		seenTable[ag.TableID] = true
		agItems = append(agItems, BattleHeartItem{
			ID:    ag.TableID,
			Value: ag.Favorability,
		})
	}

	supByID := make(map[int32]*model.SupportGirl, len(s.playerSupportGirls[uid]))
	for _, sg := range s.playerSupportGirls[uid] {
		if sg != nil && sg.ID > 0 {
			supByID[sg.ID] = sg
		}
	}
	var supItems []BattleHeartItem
	seenSup := make(map[int32]bool, len(supportIDs))
	for _, sid := range supportIDs {
		if sid <= 0 || seenSup[sid] {
			continue
		}
		seenSup[sid] = true
		if sg := supByID[sid]; sg != nil {
			supItems = append(supItems, BattleHeartItem{
				ID:    sg.ID,
				Value: sg.Favorability,
			})
		}
	}
	return agItems, supItems
}
