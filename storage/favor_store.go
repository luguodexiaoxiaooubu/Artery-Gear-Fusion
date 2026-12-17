package storage

import (
	"errors"
	"sort"
	"time"

	"server/config"
	"server/model"
)

var (
	ErrAGNotFound              = errors.New("armor girl not found")
	ErrSupportNotFound         = errors.New("support girl not found")
	ErrOathAlreadyUnlocked     = errors.New("oath already unlocked")
	ErrFavorNotMax             = errors.New("favorability not max for oath")
	ErrFavorMax                = errors.New("favorability at maximum")
	ErrOathItemInsufficient    = errors.New("oath item insufficient")
	ErrRemouldItemShort        = errors.New("remould item insufficient")
	ErrRemouldLockShort        = errors.New("remould lock item insufficient")
	ErrAllSlotsLocked          = errors.New("cannot lock all ripple slots")
	ErrRemouldSlotNotFound     = errors.New("remould slot not found")
	ErrFavorItemInvalid        = errors.New("invalid favor gift item")
	ErrFavorOathUnavailable    = errors.New("favor oath unavailable")
	ErrRemouldMaterialInvalid  = errors.New("invalid remould material")
	ErrRemouldCandidateMissing = errors.New("remould candidate not found")
)

func getFavorItemPoints(itemID int32) int32 {
	cfgManager := config.GetConfigManager()
	if cfgManager == nil {
		return 0
	}
	show, ok := cfgManager.GetItemShow(itemID)
	if !ok || show == nil || show.Type != 49 {
		return 0
	}
	if cfg, ok := cfgManager.GetItemList(itemID); ok && cfg != nil && len(cfg.Rewards) > 0 && cfg.Rewards[0] > 0 {
		return cfg.Rewards[0]
	}
	return 0
}

// AddSupportGirlForTest 辅助测试注入支援战姬。
func (s *Store) AddSupportGirlForTest(uid, id, showID int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.playerSupportGirls == nil {
		s.playerSupportGirls = make(map[int32][]*model.SupportGirl)
	}
	s.playerSupportGirls[uid] = append(s.playerSupportGirls[uid], &model.SupportGirl{
		ID:           id,
		ShowID:       showID,
		Favorability: 0,
		GetTime:      time.Now().UnixNano() / int64(time.Millisecond),
	})
	s.savePlayerLocked(uid)
}

// NormalizeSupportGirlShowIDs 把存量支援战姬的 ShowID 归一化为 SupportagData_Xls.showAG。
//
// 背景（P2-3）：客户端 AGDataManager.InitSupportAGList 对每个支援执行
// `showAgXls = ShowagData_Xls[showId]` 且**没有 nil 守卫**；老存档/旧测试数据若
// show_id=0 或写了不在 ShowagData 的 id，支援面板与母舰支援页签会直接索引 nil。
// 服务端在载入后按 SupportagData.showAG 补全（幂等；正常档零改动），并落盘一次。
//
// 返回被修正的支援行数。cfg=nil 或 SupportagData 缺失时不改动。
func (s *Store) NormalizeSupportGirlShowIDs(cfg *config.ConfigManager) int {
	if s == nil || cfg == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fixed := 0
	for uid, girls := range s.playerSupportGirls {
		changed := false
		for _, sg := range girls {
			if sg == nil || sg.ID <= 0 {
				continue
			}
			row, ok := cfg.GetSupportAG(sg.ID)
			if !ok || row == nil || row.ShowAG <= 0 {
				continue
			}
			// ShowID 合法时保持原值（不同支援变体可能显式映射到同一 showAG；
			// 只在 0/悬空 id 时补，绝不覆盖已经能解析的行）。
			if sg.ShowID > 0 && cfg.HasShowAG(sg.ShowID) {
				continue
			}
			sg.ShowID = row.ShowAG
			fixed++
			changed = true
		}
		if changed {
			s.savePlayerLocked(uid)
		}
	}
	return fixed
}

// SavePlayerArmorGirlForTest 辅助测试更新战姬状态。
func (s *Store) SavePlayerArmorGirlForTest(uid int32, ag *model.ArmorGirl) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, existing := range s.playerArmorGirls[uid] {
		if existing != nil && existing.GUID == ag.GUID {
			s.playerArmorGirls[uid][i] = ag
			s.savePlayerLocked(uid)
			return
		}
	}
}

// AddArmorGirlHeart 增加普通战姬好感度（扣除道具）并落库。
// 返回最新战姬快照、是否升级、增加前好感、增加后好感、剩余道具数、更新时间。
func (s *Store) AddArmorGirlHeart(uid, agGUID, itemID, itemNum int32) (*model.ArmorGirl, bool, int32, int32, int32, string, error) {
	if itemNum <= 0 {
		return nil, false, 0, 0, 0, "", errors.New("itemNum must be positive")
	}
	perPoint := getFavorItemPoints(itemID)
	if perPoint <= 0 {
		return nil, false, 0, 0, 0, "", ErrFavorItemInvalid
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var target *model.ArmorGirl
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && (ag.GUID == agGUID || ag.TableID == agGUID) {
			target = ag
			break
		}
	}
	if target == nil {
		return nil, false, 0, 0, 0, "", ErrAGNotFound
	}

	cfgManager := config.GetConfigManager()
	fm := config.GetFavorManager()
	maxHeart := fm.GetAgHeartMax(target.TableID)
	if maxHeart <= 0 {
		maxHeart = 54500
	}
	oathUnlocked := favorOathHeartUnlocked(cfgManager, fm, target)
	if oathUnlocked {
		if oathMax := oathHeartMax(fm, target.TableID); oathMax > maxHeart {
			maxHeart = oathMax
		}
	}

	oldHeart := target.Favorability
	if oldHeart >= maxHeart {
		return nil, false, 0, 0, 0, "", ErrFavorMax
	}

	bucket := s.playerItems[uid]
	if bucket == nil {
		return nil, false, 0, 0, 0, "", ErrOathItemInsufficient
	}
	item := bucket[itemID]
	if item == nil || item.Count < itemNum {
		return nil, false, 0, 0, 0, "", ErrOathItemInsufficient
	}

	heartValue := int64(oldHeart) + int64(perPoint)*int64(itemNum)
	if heartValue > int64(maxHeart) {
		heartValue = int64(maxHeart)
	}
	newHeart := int32(heartValue)
	oldLv, _ := fm.CalcFavorLevel(target.TableID, oldHeart)
	newLv, _ := fm.CalcFavorLevel(target.TableID, newHeart)
	if oathUnlocked {
		oldOathLv, _ := fm.CalcOathLevel(target.TableID, oldHeart)
		newOathLv, _ := fm.CalcOathLevel(target.TableID, newHeart)
		oldLv += oldOathLv
		newLv += newOathLv
	}
	isLevelUp := newLv > oldLv

	item.Count -= itemNum
	itemUpdateTime := s.nextItemUpdateTimeLocked()
	item.UpdateTime = itemUpdateTime
	remCount := item.Count
	if item.Count <= 0 {
		delete(bucket, itemID)
	}

	target.Favorability = newHeart
	s.ensureOathRippleSlotsLocked(target, cfgManager)
	target.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
	s.unlockFavorVoiceHandbookLocked(uid, target.TableID, target.TableID, newHeart, false)
	s.savePlayerLocked(uid)

	cp := *target
	return &cp, isLevelUp, oldHeart, newHeart, remCount, itemUpdateTime, nil
}

func oathHeartMax(fm *config.FavorManager, agID int32) int32 {
	if fm == nil {
		return 0
	}
	var maxHeart int32
	for _, row := range fm.GetOathLevelList(agID) {
		if row != nil && row.Value > maxHeart {
			maxHeart = row.Value
		}
	}
	return maxHeart
}

func favorOathHeartUnlocked(cfgManager *config.ConfigManager, fm *config.FavorManager, ag *model.ArmorGirl) bool {
	if cfgManager == nil || fm == nil || ag == nil || ag.FavorTime <= 0 || !cfgManager.FavorOathEnabled() {
		return false
	}
	agCfg, ok := cfgManager.GetArmorGirl(ag.TableID)
	return ok && agCfg != nil && agCfg.OathOpen == 1 && fm.HasOathLevels(ag.TableID)
}

// ensureOathRippleSlotsLocked 幂等校验并补齐已誓约战姬当前誓约等级应解锁的涟漪槽位（index=0）。
//
// 依据 OathlevelData.OathRippleNum（Lv1-2: 1，Lv3-4: 2，Lv5+: 3），在保留既有槽位及其锁定状态的
// 前提下，从 OathDefaultSkillpool 追加补齐新解锁槽位。调用方必须已持有 s.mu 写锁。
func (s *Store) ensureOathRippleSlotsLocked(ag *model.ArmorGirl, cfg *config.ConfigManager) bool {
	if s == nil || ag == nil || ag.FavorTime <= 0 {
		return false
	}
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	if cfg == nil || !cfg.FavorOathEnabled() {
		return false
	}
	fm := config.GetFavorManager()
	if fm == nil || !fm.HasOathLevels(ag.TableID) {
		return false
	}
	agCfg, ok := cfg.GetArmorGirl(ag.TableID)
	if !ok || agCfg == nil || agCfg.OathOpen != 1 || agCfg.OathDefaultSkillpool <= 0 {
		return false
	}
	oathLv, _ := fm.CalcOathLevel(ag.TableID, ag.Favorability)
	if oathLv <= 0 {
		return false
	}
	oathCfg := fm.GetOathLevel(ag.TableID, oathLv)
	if oathCfg == nil || oathCfg.OathRippleNum <= 0 {
		return false
	}
	targetSlots := int(oathCfg.OathRippleNum)

	var activeProp *model.FavorProp
	for _, p := range ag.FavorRemouldAttrs {
		if p != nil && p.Index == 0 {
			activeProp = p
			break
		}
	}
	if activeProp != nil && len(activeProp.TableID) >= targetSlots {
		return false
	}

	var existingIDs []int32
	var existingLocks []bool
	if activeProp != nil {
		existingIDs = append([]int32(nil), activeProp.TableID...)
		existingLocks = append([]bool(nil), activeProp.IsLock...)
	}
	preserveLocks := make([]bool, len(existingIDs))
	for i, tid := range existingIDs {
		if tid > 0 {
			preserveLocks[i] = true
		}
	}

	rolledIDs, _, err := fm.RollRippleSlots(agCfg.OathDefaultSkillpool, int32(targetSlots), existingIDs, preserveLocks)
	if err != nil || len(rolledIDs) < targetSlots {
		return false
	}

	newLocks := make([]bool, len(rolledIDs))
	for i := 0; i < len(existingIDs) && i < len(existingLocks) && i < len(newLocks); i++ {
		newLocks[i] = existingLocks[i]
	}

	if activeProp == nil {
		activeProp = &model.FavorProp{
			Index:   0,
			TableID: rolledIDs,
			IsLock:  newLocks,
		}
		ag.FavorRemouldAttrs = append([]*model.FavorProp{activeProp}, ag.FavorRemouldAttrs...)
	} else {
		activeProp.TableID = rolledIDs
		activeProp.IsLock = newLocks
	}
	return true
}

// NormalizeOathRippleSlots 幂等回填存量已誓约战姬缺失的涟漪槽位（Lv3+ 槽位2、Lv5+ 槽位3），返回修正的战姬数。
func (s *Store) NormalizeOathRippleSlots(cfg *config.ConfigManager) int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.normalizeOathRippleSlotsLocked(cfg)
}

func (s *Store) normalizeOathRippleSlotsLocked(cfg *config.ConfigManager) int {
	if s == nil {
		return 0
	}
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	if cfg == nil || !cfg.IsLoaded() {
		return 0
	}
	fixed := 0
	for uid, girls := range s.playerArmorGirls {
		changed := false
		for _, ag := range girls {
			if s.ensureOathRippleSlotsLocked(ag, cfg) {
				ag.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
				fixed++
				changed = true
			}
		}
		if changed {
			s.savePlayerLocked(uid)
		}
	}
	return fixed
}

func favorRemouldPoolForItem(agCfg *config.ArmorGirlConfig, itemID int32) (int32, bool) {
	if agCfg == nil || itemID <= 0 {
		return 0, false
	}
	switch {
	case agCfg.OathCostItem1 > 0 && itemID == agCfg.OathCostItem1 && agCfg.OathSkillpool1 > 0:
		return agCfg.OathSkillpool1, true
	case agCfg.OathCostItem2 > 0 && itemID == agCfg.OathCostItem2 && agCfg.OathSkillpool2 > 0:
		return agCfg.OathSkillpool2, true
	case agCfg.OathCostItem3 > 0 && itemID == agCfg.OathCostItem3 && agCfg.OathSkillpool3 > 0:
		return agCfg.OathSkillpool3, true
	default:
		return 0, false
	}
}

// AddSupportGirlHeart 增加支援战姬好感度（扣除道具）并落库。
func (s *Store) AddSupportGirlHeart(uid, supportID, itemID, itemNum int32) (*model.SupportGirl, bool, int32, int32, int32, string, error) {
	if itemNum <= 0 {
		return nil, false, 0, 0, 0, "", errors.New("itemNum must be positive")
	}
	perPoint := getFavorItemPoints(itemID)
	if perPoint <= 0 {
		return nil, false, 0, 0, 0, "", ErrFavorItemInvalid
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var target *model.SupportGirl
	for _, sg := range s.playerSupportGirls[uid] {
		if sg != nil && sg.ID == supportID {
			target = sg
			break
		}
	}
	if target == nil {
		return nil, false, 0, 0, 0, "", ErrSupportNotFound
	}

	fm := config.GetFavorManager()
	configAGID := target.ShowID
	if configAGID <= 0 {
		configAGID = target.ID
	}
	maxHeart := fm.GetAgHeartMax(configAGID)
	if maxHeart <= 0 {
		maxHeart = 54500
	}

	oldHeart := target.Favorability
	if oldHeart >= maxHeart {
		return nil, false, 0, 0, 0, "", ErrFavorMax
	}

	bucket := s.playerItems[uid]
	if bucket == nil {
		return nil, false, 0, 0, 0, "", ErrOathItemInsufficient
	}
	item := bucket[itemID]
	if item == nil || item.Count < itemNum {
		return nil, false, 0, 0, 0, "", ErrOathItemInsufficient
	}

	heartValue := int64(oldHeart) + int64(perPoint)*int64(itemNum)
	if heartValue > int64(maxHeart) {
		heartValue = int64(maxHeart)
	}
	newHeart := int32(heartValue)

	oldLv, _ := fm.CalcFavorLevel(configAGID, oldHeart)
	newLv, _ := fm.CalcFavorLevel(configAGID, newHeart)
	isLevelUp := newLv > oldLv

	item.Count -= itemNum
	updateTime := s.nextItemUpdateTimeLocked()
	item.UpdateTime = updateTime
	remCount := item.Count
	if item.Count <= 0 {
		delete(bucket, itemID)
	}

	target.Favorability = newHeart
	s.unlockFavorVoiceHandbookLocked(uid, target.ID, configAGID, newHeart, false)
	s.savePlayerLocked(uid)

	cp := *target
	return &cp, isLevelUp, oldHeart, newHeart, remCount, updateTime, nil
}

// UnlockFavor 解锁战姬誓约（扣除配置道具，生成初始 index=0 涟漪词条）。
func (s *Store) UnlockFavor(uid, agGUID int32) (*model.ArmorGirl, *model.PlayerItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var target *model.ArmorGirl
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && (ag.GUID == agGUID || ag.TableID == agGUID) {
			target = ag
			break
		}
	}
	if target == nil {
		return nil, nil, ErrAGNotFound
	}

	if target.FavorTime > 0 {
		return nil, nil, ErrOathAlreadyUnlocked
	}

	cfgManager := config.GetConfigManager()
	if cfgManager == nil || !cfgManager.FavorOathEnabled() {
		return nil, nil, ErrFavorOathUnavailable
	}
	agCfg, ok := cfgManager.GetArmorGirl(target.TableID)
	if !ok || agCfg == nil || agCfg.OathOpen != 1 || agCfg.OathDefaultSkillpool <= 0 {
		return nil, nil, ErrFavorOathUnavailable
	}
	fm := config.GetFavorManager()
	if fm == nil || !fm.HasOathLevels(target.TableID) {
		return nil, nil, ErrFavorOathUnavailable
	}
	if target.Favorability < fm.GetAgHeartMax(target.TableID) {
		return nil, nil, ErrFavorNotMax
	}

	oathItemID, ok := cfgManager.FavorOathUnlockItemID()
	if !ok {
		return nil, nil, ErrFavorOathUnavailable
	}
	bucket := s.playerItems[uid]
	if bucket == nil {
		return nil, nil, ErrOathItemInsufficient
	}
	oathItem := bucket[oathItemID]
	if oathItem == nil || oathItem.Count < 1 {
		return nil, nil, ErrOathItemInsufficient
	}

	initTIDs, initLocks, err := fm.RollRippleSlots(agCfg.OathDefaultSkillpool, 1, nil, nil)
	if err != nil || len(initTIDs) != 1 || len(initLocks) != 1 || initTIDs[0] <= 0 {
		return nil, nil, ErrFavorOathUnavailable
	}

	oathItem.Count--
	oathItem.UpdateTime = s.nextItemUpdateTimeLocked()
	deductedItem := *oathItem
	if oathItem.Count <= 0 {
		delete(bucket, oathItemID)
	}

	target.FavorTime = time.Now().Unix()
	target.FavorType = 0
	target.FavorRemouldAttrs = []*model.FavorProp{
		{
			Index:   0,
			TableID: append([]int32(nil), initTIDs...),
			IsLock:  append([]bool(nil), initLocks...),
		},
	}
	s.ensureOathRippleSlotsLocked(target, cfgManager)
	target.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
	s.unlockOathPlotHandbookLocked(uid, target.TableID, false)
	s.savePlayerLocked(uid)

	cp := *target
	return &cp, &deductedItem, nil
}

// FavorRemould 进行涟漪重铸（消耗材料与锁，生成 index=1 候选词条）。
func (s *Store) FavorRemould(uid, agGUID, remouldType int32) (*model.ArmorGirl, []*model.FavorProp, []*model.PlayerItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var target *model.ArmorGirl
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && (ag.GUID == agGUID || ag.TableID == agGUID) {
			target = ag
			break
		}
	}
	if target == nil {
		return nil, nil, nil, ErrAGNotFound
	}
	if target.FavorTime <= 0 {
		return nil, nil, nil, ErrFavorOathUnavailable
	}

	cfgManager := config.GetConfigManager()
	if cfgManager == nil || !cfgManager.FavorOathEnabled() {
		return nil, nil, nil, ErrFavorOathUnavailable
	}
	agCfg, ok := cfgManager.GetArmorGirl(target.TableID)
	if !ok || agCfg == nil || agCfg.OathOpen != 1 {
		return nil, nil, nil, ErrFavorOathUnavailable
	}
	fm := config.GetFavorManager()
	if fm == nil || !fm.HasOathLevels(target.TableID) {
		return nil, nil, nil, ErrFavorOathUnavailable
	}

	// 找到当前生效词条 (index == 0)
	var activeProp *model.FavorProp
	for _, p := range target.FavorRemouldAttrs {
		if p != nil && p.Index == 0 {
			activeProp = p
			break
		}
	}
	if activeProp == nil {
		return nil, nil, nil, ErrFavorOathUnavailable
	}

	oathLv, _ := fm.CalcOathLevel(target.TableID, target.Favorability)
	oathCfg := fm.GetOathLevel(target.TableID, oathLv)
	if oathCfg == nil || oathCfg.OathRippleNum <= 0 {
		return nil, nil, nil, ErrFavorOathUnavailable
	}
	totalSlots := int(oathCfg.OathRippleNum)
	if len(activeProp.TableID) > totalSlots {
		totalSlots = len(activeProp.TableID)
	}

	// 统计锁定槽位数
	lockCount := int32(0)
	for _, l := range activeProp.IsLock {
		if l {
			lockCount++
		}
	}
	if totalSlots == 0 || int(lockCount) >= totalSlots {
		return nil, nil, nil, ErrAllSlotsLocked
	}

	poolID, ok := favorRemouldPoolForItem(agCfg, remouldType)
	if !ok {
		return nil, nil, nil, ErrRemouldMaterialInvalid
	}

	costs := map[int32]int32{remouldType: 1}
	if lockCount > 0 {
		lockItemID, ok := cfgManager.FavorRemouldLockItemID()
		if !ok {
			return nil, nil, nil, ErrRemouldMaterialInvalid
		}
		costs[lockItemID] += lockCount
	}
	costIDs := make([]int32, 0, len(costs))
	for id := range costs {
		costIDs = append(costIDs, id)
	}
	sort.Slice(costIDs, func(i, j int) bool { return costIDs[i] < costIDs[j] })

	bucket := s.playerItems[uid]
	if bucket == nil {
		return nil, nil, nil, ErrRemouldItemShort
	}
	for _, id := range costIDs {
		item := bucket[id]
		if item == nil || item.Count < costs[id] {
			if id == remouldType {
				return nil, nil, nil, ErrRemouldItemShort
			}
			return nil, nil, nil, ErrRemouldLockShort
		}
	}

	candidateTableID, candidateIsLock, err := fm.RollRippleSlots(poolID, int32(totalSlots), activeProp.TableID, activeProp.IsLock)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(candidateTableID) != totalSlots || len(candidateIsLock) != totalSlots {
		return nil, nil, nil, ErrFavorOathUnavailable
	}

	changedItems := make([]*model.PlayerItem, 0, len(costIDs))
	for _, id := range costIDs {
		item := bucket[id]
		item.Count -= costs[id]
		item.UpdateTime = s.nextItemUpdateTimeLocked()
		copied := *item
		changedItems = append(changedItems, &copied)
		if item.Count <= 0 {
			delete(bucket, id)
		}
	}

	s.ensureOathRippleSlotsLocked(target, cfgManager)

	candidate := &model.FavorProp{
		Index:   1,
		TableID: candidateTableID,
		IsLock:  candidateIsLock,
	}

	// 存入 target.FavorRemouldAttrs
	newAttrs := make([]*model.FavorProp, 0, len(target.FavorRemouldAttrs)+1)
	for _, p := range target.FavorRemouldAttrs {
		if p != nil && p.Index != 1 {
			newAttrs = append(newAttrs, p)
		}
	}
	newAttrs = append(newAttrs, candidate)
	target.FavorRemouldAttrs = newAttrs
	target.FavorType = remouldType
	target.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
	s.savePlayerLocked(uid)

	cp := *target
	return &cp, []*model.FavorProp{candidate}, changedItems, nil
}

// FavorRemouldSelect 选择洗练结果（index=0 放弃并恢复原状，index>0 采纳候选词条）。
func (s *Store) FavorRemouldSelect(uid, agGUID, selectIndex int32) (*model.ArmorGirl, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var target *model.ArmorGirl
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && (ag.GUID == agGUID || ag.TableID == agGUID) {
			target = ag
			break
		}
	}
	if target == nil {
		return nil, ErrAGNotFound
	}
	if target.FavorTime <= 0 {
		return nil, ErrFavorOathUnavailable
	}

	hasCandidate := false
	var candidate *model.FavorProp
	for _, p := range target.FavorRemouldAttrs {
		if p == nil || p.Index == 0 {
			continue
		}
		hasCandidate = true
		if p.Index == selectIndex {
			candidate = p
		}
	}
	if !hasCandidate {
		return nil, ErrRemouldCandidateMissing
	}

	var activeProps []*model.FavorProp
	for _, p := range target.FavorRemouldAttrs {
		if p != nil && p.Index == 0 {
			activeProps = append(activeProps, p)
		}
	}
	if len(activeProps) == 0 {
		return nil, ErrFavorOathUnavailable
	}

	if selectIndex == 0 {
		// 放弃新词条：只保留 index == 0
		target.FavorRemouldAttrs = activeProps
		target.FavorType = 0
	} else {
		if candidate == nil {
			return nil, ErrRemouldCandidateMissing
		}
		newProp := &model.FavorProp{
			Index:   0,
			TableID: append([]int32(nil), candidate.TableID...),
			IsLock:  append([]bool(nil), candidate.IsLock...),
		}
		target.FavorRemouldAttrs = []*model.FavorProp{newProp}
		target.FavorType = 0
	}

	s.ensureOathRippleSlotsLocked(target, config.GetConfigManager())
	target.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
	s.savePlayerLocked(uid)

	cp := *target
	return &cp, nil
}

// LockFavorRemould 锁定/解锁涟漪槽位。
func (s *Store) LockFavorRemould(uid, agGUID, tableID int32, isLock bool) (*model.ArmorGirl, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var target *model.ArmorGirl
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && (ag.GUID == agGUID || ag.TableID == agGUID) {
			target = ag
			break
		}
	}
	if target == nil {
		return nil, false, ErrAGNotFound
	}
	if target.FavorTime <= 0 {
		return nil, false, ErrFavorOathUnavailable
	}
	cfgManager := config.GetConfigManager()
	if cfgManager == nil || !cfgManager.FavorOathEnabled() {
		return nil, false, ErrFavorOathUnavailable
	}

	var activeProp *model.FavorProp
	for _, p := range target.FavorRemouldAttrs {
		if p != nil && p.Index == 0 {
			activeProp = p
			break
		}
	}
	if activeProp == nil {
		return nil, false, ErrFavorOathUnavailable
	}
	if len(activeProp.TableID) == 0 {
		return nil, false, ErrRemouldSlotNotFound
	}

	foundIdx := -1
	for idx, tid := range activeProp.TableID {
		if tid == tableID {
			foundIdx = idx
			break
		}
	}
	if foundIdx < 0 {
		return nil, false, ErrRemouldSlotNotFound
	}

	// 补齐 isLock 数组
	for len(activeProp.IsLock) < len(activeProp.TableID) {
		activeProp.IsLock = append(activeProp.IsLock, false)
	}
	if activeProp.IsLock[foundIdx] == isLock {
		return cloneArmorGirlDeep(target), isLock, nil
	}

	// 检查是否全锁
	if isLock {
		lockedCount := 0
		for _, l := range activeProp.IsLock {
			if l {
				lockedCount++
			}
		}
		if lockedCount >= len(activeProp.TableID)-1 {
			return nil, false, ErrAllSlotsLocked
		}
	}

	activeProp.IsLock[foundIdx] = isLock
	target.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
	s.savePlayerLocked(uid)

	return cloneArmorGirlDeep(target), isLock, nil
}

// GetArmorGirl 获取单个战姬深拷贝快照。
func (s *Store) GetArmorGirl(uid, agGUID int32) (*model.ArmorGirl, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && (ag.GUID == agGUID || ag.TableID == agGUID) {
			return cloneArmorGirlDeep(ag), true
		}
	}
	return nil, false
}
