// t106 profile-family storage: S1 store+echo setters, S2 exchange/claim logic, B records.
//
// Wire shapes follow Msg_pb.lua (device tree); numeric tables come from
// profile_tables_gen.go (Lua-rebuilt, never truncated configs JSON).
package storage

import (
	"errors"
	"math"
	"sort"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

var (
	ErrProfileBadParam       = errors.New("profile: bad param")
	ErrProfileNotOwned       = errors.New("profile: id not owned")
	ErrProfileMissing        = errors.New("profile: entry not found")
	ErrProfileLocked         = errors.New("profile: slot locked")
	ErrProfileDuplicate      = errors.New("profile: already claimed")
	ErrProfileNoStock        = errors.New("profile: insufficient items")
	ErrProfileNoTable        = errors.New("profile: no table row")
	ErrProfileCapped         = errors.New("profile: buy limit reached")
	ErrProfileBirthdayRepeat = errors.New("profile: birthday already set")
)

// playerLocked returns the player row; caller must hold s.mu (any mode).
func (s *Store) profilePlayerLocked(uid int32) (*model.Player, error) {
	p := s.players[uid]
	if p == nil {
		return nil, ErrProfileMissing
	}
	return p, nil
}

// displayLen mirrors Utility.CountTextLength (UICommanderInfoCtrl.lua:551 cap 8):
// ASCII counts 0.5, any multibyte rune counts 1.
func profileDisplayLen(name string) float64 {
	n := 0.0
	for _, r := range name {
		if r < 128 {
			n += 0.5
		} else {
			n += 1
		}
	}
	return n
}
func profileRuneLen(s string) int { return utf8.RuneCountInString(s) }

// SetPlayerName implements 10013 (client cap: non-empty, display-length <= 8).
func (s *Store) SetPlayerName(uid int32, name string) error {
	if name == "" || profileRuneLen(name) > 64 {
		return ErrProfileBadParam
	}
	if profileDisplayLen(name) > 8 {
		return ErrProfileBadParam
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.profilePlayerLocked(uid)
	if err != nil {
		return err
	}
	p.Name = name
	s.savePlayerLocked(uid)
	return nil
}

// SetPlayerBirthday implements 10014 (MMDD int; when itemID>0 only 14001 生日变更券 is allowed).
// First-time setup requires unset Birthday (-1 or legacy 0) when itemID == 0; subsequent
// changes require itemID == 14001 (生日变更券).
func (s *Store) SetPlayerBirthday(uid int32, mmdd, itemID int32) error {
	if itemID < 0 || (itemID > 0 && itemID != 14001) {
		return ErrProfileBadParam
	}
	m, d := mmdd/100, mmdd%100
	if m < 1 || m > 12 || d < 1 || d > 31 {
		return ErrProfileBadParam
	}
	if dim := profileMonthDays(m); d > dim {
		return ErrProfileBadParam
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.profilePlayerLocked(uid)
	if err != nil {
		return err
	}
	if itemID == 0 && p.Birthday > 0 {
		return ErrProfileBirthdayRepeat
	}
	if itemID > 0 {
		if s.itemCountLocked(uid, itemID) < 1 {
			return ErrProfileNoStock
		}
		s.takeItemLocked(uid, itemID, 1)
	}
	p.Birthday = mmdd
	s.savePlayerLocked(uid)
	return nil
}
func profileMonthDays(m int32) int32 {
	switch m {
	case 2:
		return 29
	case 4, 6, 9, 11:
		return 30
	default:
		return 31
	}
}

// SetPlayerContent implements 10015.
func (s *Store) SetPlayerContent(uid int32, content string) error {
	if profileRuneLen(content) > 512 {
		return ErrProfileBadParam
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.profilePlayerLocked(uid)
	if err != nil {
		return err
	}
	p.Content = content
	s.savePlayerLocked(uid)
	return nil
}

// UnlockedShowSlotCount returns how many show AG slots (1..5) uid has unlocked
// based on SystemconfigData_Xls[99900089].data2 and passed sections.
func (s *Store) UnlockedShowSlotCount(uid int32) int {
	if s == nil || uid <= 0 {
		return 1
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.unlockedShowSlotsLocked(uid)
}

// ApplyShowIDs implements 10020 and returns the persisted normalized slot list (padded to unlocked slots).
func (s *Store) ApplyShowIDs(uid int32, ids []int32) ([]int32, error) {
	if len(ids) == 0 || len(ids) > 5 {
		return nil, ErrProfileBadParam
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.profilePlayerLocked(uid)
	if err != nil {
		return nil, err
	}
	unlocked := s.unlockedShowSlotsLocked(uid)
	if len(ids) > unlocked {
		return nil, ErrProfileBadParam
	}
	owned := make(map[int32]bool, len(s.playerArmorGirls[uid]))
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && ag.GUID > 0 {
			owned[ag.GUID] = true
		}
	}
	out := make([]int32, unlocked)
	seen := make(map[int32]bool, len(ids))
	for i, v := range ids {
		if v < 0 {
			return nil, ErrProfileBadParam
		}
		if v == 0 {
			out[i] = 0
			continue
		}
		if !owned[v] {
			return nil, ErrProfileNotOwned
		}
		if seen[v] {
			return nil, ErrProfileBadParam
		}
		seen[v] = true
		out[i] = v
	}
	p.ShowIDs = out
	s.savePlayerLocked(uid)
	return append([]int32(nil), out...), nil
}
func profileOwns(list []int32, id int32) bool {
	for _, v := range list {
		if v == id {
			return true
		}
	}
	return false
}

// SetPlayerIcon implements 10027 (ownership enforced against seed/grant lists).
func (s *Store) SetPlayerIcon(uid, icon, head int32) error {
	_, _, err := s.ApplyPlayerIcon(uid, icon, head)
	return err
}

// ApplyPlayerIcon implements 10027, preserving an unchanged side when icon==0 or head==0,
// and returning the final persisted (icon, head).
func (s *Store) ApplyPlayerIcon(uid, icon, head int32) (int32, int32, error) {
	if icon < 0 || head < 0 || (icon == 0 && head == 0) {
		return 0, 0, ErrProfileBadParam
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.profilePlayerLocked(uid)
	if err != nil {
		return 0, 0, err
	}
	nextIcon := p.Icon
	if icon > 0 {
		if !profileOwns(p.HeadIcons, icon) {
			return 0, 0, ErrProfileNotOwned
		}
		nextIcon = icon
	} else if nextIcon <= 0 || !profileOwns(p.HeadIcons, nextIcon) {
		return 0, 0, ErrProfileNotOwned
	}
	nextHead := p.HeadFrame
	if head > 0 {
		if !profileOwns(p.HeadIconFrames, head) {
			return 0, 0, ErrProfileNotOwned
		}
		nextHead = head
	} else if nextHead <= 0 || !profileOwns(p.HeadIconFrames, nextHead) {
		return 0, 0, ErrProfileNotOwned
	}
	p.Icon = nextIcon
	p.HeadFrame = nextHead
	s.savePlayerLocked(uid)
	return nextIcon, nextHead, nil
}

// UnlockHeadIcon idempotently unlocks a HeadIcon ID for uid (e.g. FashionData.ShowAvatar companion icon).
func (s *Store) UnlockHeadIcon(uid, iconID int32) bool {
	if s == nil || uid <= 0 || iconID <= 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.players[uid]
	if p == nil {
		return false
	}
	before := len(p.HeadIcons)
	p.HeadIcons = ensureOwnedID(p.HeadIcons, iconID)
	if len(p.HeadIcons) > before {
		s.savePlayerLocked(uid)
		return true
	}
	return false
}

// SetCommander implements 10120 (commanderId semantics untracked: accept >= 0, see OPEN).
func (s *Store) SetCommander(uid, commanderID int32) error {
	if commanderID < 0 {
		return ErrProfileBadParam
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.profilePlayerLocked(uid)
	if err != nil {
		return err
	}
	p.CommanderID = commanderID
	s.savePlayerLocked(uid)
	return nil
}

// SetNamecard implements 10122 (ownership enforced).
func (s *Store) SetNamecard(uid, nameCard, commanderBG int32) error {
	_, _, err := s.ApplyNamecard(uid, nameCard, commanderBG)
	return err
}

// ApplyNamecard implements 10122, preserving an unchanged side when nameCard==0 or commanderBG==0
// (UIChangeAvatarCtrl sends (id,0) for namecard and (0,id) for background), and returning final values.
func (s *Store) ApplyNamecard(uid, nameCard, commanderBG int32) (int32, int32, error) {
	if nameCard < 0 || commanderBG < 0 || (nameCard == 0 && commanderBG == 0) {
		return 0, 0, ErrProfileBadParam
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.profilePlayerLocked(uid)
	if err != nil {
		return 0, 0, err
	}
	nextNC := p.NameCard
	if nameCard > 0 {
		if !profileOwns(p.OwnNameCards, nameCard) {
			return 0, 0, ErrProfileNotOwned
		}
		nextNC = nameCard
	} else if nextNC <= 0 || !profileOwns(p.OwnNameCards, nextNC) {
		return 0, 0, ErrProfileNotOwned
	}
	nextBG := p.CommanderBG
	if commanderBG > 0 {
		if !profileOwns(p.OwnCommanderBGs, commanderBG) {
			return 0, 0, ErrProfileNotOwned
		}
		nextBG = commanderBG
	} else if nextBG <= 0 || !profileOwns(p.OwnCommanderBGs, nextBG) {
		return 0, 0, ErrProfileNotOwned
	}
	p.NameCard = nextNC
	p.CommanderBG = nextBG
	s.savePlayerLocked(uid)
	return nextNC, nextBG, nil
}

// SetSkinBG implements 10123 (no ownership list exists server-side: accept >= 0, see OPEN).
func (s *Store) SetSkinBG(uid, skinBG int32) error {
	if skinBG < 0 {
		return ErrProfileBadParam
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.profilePlayerLocked(uid)
	if err != nil {
		return err
	}
	p.SkinBGDIY = skinBG
	s.savePlayerLocked(uid)
	return nil
}

// diyToPb converts the stored group to the wire type.
func diyToPb(m *model.DIYGroup) *pb.DIYGroup {
	if m == nil {
		return nil
	}
	return &pb.DIYGroup{
		Id: proto.Int32(m.ID), Type: proto.Int32(m.Type),
		IsLock: proto.Bool(m.IsLock), Live2D: proto.Bool(m.Live2D),
		ArmorGirlId: proto.Int32(m.ArmorGirlID), FashionId: proto.Int32(m.FashionID),
		BackgroundId: proto.Int32(m.BackgroundID), CgId: proto.Int32(m.CGID),
		X: proto.Int32(m.X), Y: proto.Int32(m.Y),
	}
}
func findDIYLocked(s *Store, uid, id int32) *model.DIYGroup {
	for _, g := range s.playerDIYGroups[uid] {
		if g != nil && g.ID == id {
			return g
		}
	}
	return nil
}

// ensureDIYGroupsLocked idempotently lazy-seeds DIY groups 1..5 for legacy saves
// and synchronizes each group's authoritative IsLock against unlockedShowSlotsLocked.
// Caller must hold s.mu write lock.
func (s *Store) ensureDIYGroupsLocked(uid int32) bool {
	if s == nil || uid <= 0 {
		return false
	}
	if s.playerDIYGroups == nil {
		s.playerDIYGroups = make(map[int32][]*model.DIYGroup)
	}
	unlocked := int32(s.unlockedShowSlotsLocked(uid))
	existing := make(map[int32]*model.DIYGroup, len(s.playerDIYGroups[uid]))
	for _, g := range s.playerDIYGroups[uid] {
		if g != nil && g.ID >= 1 && g.ID <= 5 && existing[g.ID] == nil {
			existing[g.ID] = g
		}
	}
	changed := len(s.playerDIYGroups[uid]) != 5
	groups := make([]*model.DIYGroup, 0, 5)
	for i := int32(1); i <= 5; i++ {
		g := existing[i]
		wantLock := i > unlocked
		if g == nil {
			g = &model.DIYGroup{
				ID:     i,
				Type:   1,
				IsLock: wantLock,
			}
			if i == 1 {
				g.ArmorGirlID = 10000001
				g.FashionID = 100000010
			}
			changed = true
		} else {
			if g.IsLock != wantLock {
				g.IsLock = wantLock
				changed = true
			}
			if g.Type == 0 {
				g.Type = 1
				changed = true
			}
		}
		groups = append(groups, g)
	}
	if !changed {
		for idx, g := range s.playerDIYGroups[uid] {
			if g != groups[idx] {
				changed = true
				break
			}
		}
	}
	s.playerDIYGroups[uid] = groups
	return changed
}

// GetDIYGroup 返回玩家指定 DIY 展示组的浅拷贝（未找到返回 nil, false）。
func (s *Store) GetDIYGroup(uid, id int32) (*model.DIYGroup, bool) {
	if s == nil || uid <= 0 || id <= 0 {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if cur := findDIYLocked(s, uid, id); cur != nil {
		cp := *cur
		return &cp, true
	}
	return nil, false
}

// UpsertDIYGroup implements 10113 (groups are fixed 1-5; unknown id rejected).
// Lazy-seeds missing DIY groups on legacy saves, enforces unlockedShowSlotsLocked,
// and never trusts client-supplied g.GetIsLock().
func (s *Store) UpsertDIYGroup(uid int32, g *pb.DIYGroup) (*model.DIYGroup, error) {
	if g == nil || g.GetId() <= 0 {
		return nil, ErrProfileBadParam
	}
	if g.GetId() > 5 {
		return nil, ErrProfileMissing
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.profilePlayerLocked(uid); err != nil {
		return nil, err
	}
	s.ensureDIYGroupsLocked(uid)
	unlocked := int32(s.unlockedShowSlotsLocked(uid))
	if g.GetId() > unlocked {
		return nil, ErrProfileLocked
	}
	cur := findDIYLocked(s, uid, g.GetId())
	if cur == nil {
		return nil, ErrProfileMissing
	}
	typ := g.GetType()
	if typ == 0 {
		typ = 1
	}
	cur.Type = typ
	cur.IsLock = false
	if typ == 2 {
		cur.Live2D, cur.ArmorGirlID, cur.FashionID, cur.BackgroundID = false, 0, 0, 0
		cur.CGID, cur.X, cur.Y = g.GetCgId(), g.GetX(), g.GetY()
	} else {
		cur.Live2D = g.GetLive2D()
		cur.ArmorGirlID, cur.FashionID, cur.BackgroundID = g.GetArmorGirlId(), g.GetFashionId(), g.GetBackgroundId()
		cur.CGID, cur.X, cur.Y = 0, 0, 0
	}
	s.savePlayerLocked(uid)
	cp := *cur
	return &cp, nil
}

// SetShowDIYGroup implements 10114 (missing/locked group -> error; never nil-derefs).
func (s *Store) SetShowDIYGroup(uid, id int32) (*model.DIYGroup, error) {
	if id <= 0 || id > 5 {
		return nil, ErrProfileMissing
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.profilePlayerLocked(uid)
	if err != nil {
		return nil, err
	}
	s.ensureDIYGroupsLocked(uid)
	if id > int32(s.unlockedShowSlotsLocked(uid)) {
		return nil, ErrProfileLocked
	}
	g := findDIYLocked(s, uid, id)
	if g == nil {
		return nil, ErrProfileMissing
	}
	p.ShowDIYGroupID = id
	s.savePlayerLocked(uid)
	cp := *g
	return &cp, nil
}

// DIYToPb is the handler-level converter (exported for gateway/tests).
func DIYToPb(m *model.DIYGroup) *pb.DIYGroup { return diyToPb(m) }

// ClearPlayerDIYGroupsForTest clears uid's DIY group list to simulate a legacy save missing player_diy_groups.
func (s *Store) ClearPlayerDIYGroupsForTest(uid int32) {
	if s == nil || uid <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.playerDIYGroups, uid)
}

// powerBuyCountLocked reads the per-type purchase counter (caller holds lock).
func (s *Store) powerBuyCountLocked(uid, typeID int32) int32 {
	if m := s.powerBuyCounts[uid]; m != nil {
		return m[typeID]
	}
	return 0
}
func profileReward(defID, count int32) *pb.Reward {
	return &pb.Reward{DefId: proto.Int32(defID), Count: proto.Int32(count)}
}

// costBalanceLocked reports whether uid can pay count of itemID.
// Delegates to currency.go (authoritative account currencies + bag fallback).
func (s *Store) costBalanceLocked(uid, itemID, count int32) bool {
	if s.players[uid] == nil {
		return false
	}
	return s.hasCurrencyAtLocked(uid, itemID, int64(count), time.Now().Unix())
}

// debitCostLocked takes count of itemID; caller verified costBalanceLocked.
func (s *Store) debitCostLocked(uid, itemID, count int32) {
	s.deductCurrencyAtLocked(uid, itemID, int64(count), time.Now().Unix())
}

// BuyPower implements 10026 (Physicalconversion row; limit enforced; power granted).
func (s *Store) BuyPower(uid, typeID int32) (int32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	gained, _, err := s.buyPowerLocked(uid, typeID)
	if err != nil {
		return 0, err
	}
	s.savePlayerLocked(uid)
	return gained, nil
}

// buyPowerLocked 是 BuyPower 的锁内主体（t211 抽出）。
//
// 抽出的原因：代理作战「自动补充能源」（3006）在结算那一把锁内就要补体力，
// 复用同一段限次/扣费逻辑，避免出现两套口径。
// 返回 (获得体力, 消耗的道具 id)。Caller must hold s.mu；不落盘。
func (s *Store) buyPowerLocked(uid, typeID int32) (int32, int32, error) {
	row, ok := PhysicalconversionTable[typeID]
	if !ok {
		return 0, 0, ErrProfileNoTable
	}
	p, err := s.profilePlayerLocked(uid)
	if err != nil {
		return 0, 0, err
	}
	// 体力购买取消限制次数（t10）：typeID=2（钻石买体力）不再受 ExchangeLimit(20) 限制；真实计数依然累加。
	if row.ExchangeLimit >= 0 && typeID != 2 && s.powerBuyCountLocked(uid, typeID) >= row.ExchangeLimit {
		return 0, 0, ErrProfileCapped
	}
	if row.Cost > 0 && !s.costBalanceLocked(uid, row.ItemID, row.Cost) {
		return 0, 0, ErrProfileNoStock
	}
	now := time.Now().Unix()
	if row.Cost > 0 {
		s.debitCostLocked(uid, row.ItemID, row.Cost)
	}
	addPlayerPowerLocked(p, row.Specifi, now)
	if s.powerBuyCounts[uid] == nil {
		s.powerBuyCounts[uid] = make(map[int32]int32)
	}
	s.powerBuyCounts[uid][typeID]++
	return row.Specifi, row.ItemID, nil
}

// lookupItemCost resolves an ItemcostData row from the authoritative ConfigManager
// table when loaded, falling back to the embedded Itemcomposite fallback subset.
func lookupItemCost(costID int32) (ItemcostRow, bool) {
	if cfg := config.GetConfigManager(); cfg != nil {
		if row, ok := cfg.GetItemCostByID(costID); ok && row != nil {
			out := ItemcostRow{}
			if len(row.ItemCost) > 0 {
				out.ItemCost = make([]ItemCostPair, len(row.ItemCost))
				for i, e := range row.ItemCost {
					out.ItemCost[i] = ItemCostPair{ItemID: e.ItemID, CostNum: e.CostNum}
				}
			}
			if len(row.MoneyCost) > 0 {
				out.MoneyCost = make([]ItemCostPair, len(row.MoneyCost))
				for i, e := range row.MoneyCost {
					out.MoneyCost[i] = ItemCostPair{ItemID: e.ItemID, CostNum: e.CostNum}
				}
			}
			return out, true
		}
	}
	cost, ok := ItemcostTable[costID]
	return cost, ok
}

// SynthesizeItem implements 10033 (Itemcomposite -> Itemcost; all-or-nothing x num).
func (s *Store) SynthesizeItem(uid, itemID, num int32) (int32, error) {
	if num <= 0 || num > 999 {
		return 0, ErrProfileBadParam
	}
	costID, ok := ItemcompositeTable[itemID]
	if !ok {
		return 0, ErrProfileNoTable
	}
	cost, ok := lookupItemCost(costID)
	if !ok {
		return 0, ErrProfileNoTable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.profilePlayerLocked(uid); err != nil {
		return 0, err
	}
	for _, c := range cost.ItemCost {
		if need := c.CostNum * num; !s.costBalanceLocked(uid, c.ItemID, need) {
			return 0, ErrProfileNoStock
		}
	}
	for _, c := range cost.MoneyCost {
		if need := c.CostNum * num; !s.costBalanceLocked(uid, c.ItemID, need) {
			return 0, ErrProfileNoStock
		}
	}
	for _, c := range cost.ItemCost {
		s.debitCostLocked(uid, c.ItemID, c.CostNum*num)
	}
	for _, c := range cost.MoneyCost {
		s.debitCostLocked(uid, c.ItemID, c.CostNum*num)
	}
	// 产物入库（t106 修复 + 全量物品路由器收口）。
	s.grantSingleRewardLocked(uid, itemID, num, config.GetConfigManager(), nil, nil)
	s.savePlayerLocked(uid)
	return itemID, nil
}

// grantRewardsLockedNoSave grants rewards under the caller lock (single save by caller).
func (s *Store) grantRewardsLockedNoSave(uid int32, rewards []*pb.Reward) {
	s.GrantRewardsLocked(uid, rewards)
}

// ExchangeItem implements 10127 (row modelId; cost x count => target x exchangeNum*count).
func (s *Store) ExchangeItem(uid, modelID, count int32) ([]*pb.Reward, error) {
	if count <= 0 || count > 999 {
		return nil, ErrProfileBadParam
	}
	var itemID, targetItemID, costNum, exchangeNum int32
	if row, ok := ItemexchangeTable[modelID]; ok {
		itemID, targetItemID, costNum, exchangeNum = row.ItemID, row.TargetItemID, row.CostNum, row.ExchangeNum
	} else if row2, ok2 := config.GetItemExchangeData(modelID); ok2 && row2 != nil {
		itemID, targetItemID, costNum, exchangeNum = row2.ItemID, row2.TargetItemID, row2.CostNum, row2.ExchangeNum
	} else {
		return nil, ErrProfileNoTable
	}
	need64 := int64(costNum) * int64(count)
	out64 := int64(exchangeNum) * int64(count)
	if need64 <= 0 || need64 > math.MaxInt32 || out64 <= 0 || out64 > math.MaxInt32 {
		return nil, ErrProfileBadParam
	}
	need := int32(need64)
	gain := int32(out64)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.profilePlayerLocked(uid); err != nil {
		return nil, err
	}
	if !s.costBalanceLocked(uid, itemID, need) {
		return nil, ErrProfileNoStock
	}
	s.debitCostLocked(uid, itemID, need)
	var out GrantResult
	cfg := config.GetConfigManager()
	if !s.grantSingleRewardLocked(uid, targetItemID, gain, cfg, nil, &out) {
		rewards := []*pb.Reward{profileReward(targetItemID, gain)}
		s.grantRewardsLockedNoSave(uid, rewards)
		out.Rewards = rewards
	}
	if fd, isFash := config.GetFashionData(targetItemID); isFash && fd != nil && fd.ShowAvatar > 0 {
		if p := s.players[uid]; p != nil {
			prev := len(p.HeadIcons)
			p.HeadIcons = ensureOwnedID(p.HeadIcons, fd.ShowAvatar)
			if len(p.HeadIcons) > prev {
				out.HeadIcons = append(out.HeadIcons, fd.ShowAvatar)
			}
		}
	}
	s.savePlayerLocked(uid)
	return out.Rewards, nil
}

// matchOptionGiftPools 将玩家提交的 rewardIDs 与 OptiongiftData 的槽位奖励池列表做确定性匹配。
func (s *Store) matchOptionGiftPools(cfg *config.ConfigManager, poolIDs []int32, chosenIDs []int32) ([]*config.RewardPoolConfig, bool) {
	if cfg == nil || len(poolIDs) == 0 || len(poolIDs) != len(chosenIDs) {
		return nil, false
	}
	findInPool := func(poolID, targetID int32) *config.RewardPoolConfig {
		for _, r := range cfg.RewardPoolRows(poolID) {
			if r != nil && r.RewardID == targetID && r.RewardValue > 0 && s.IsDeliverableRewardID(r.RewardID, cfg) {
				return r
			}
		}
		return nil
	}
	// 1. 优先槽位同序快速路径
	direct := make([]*config.RewardPoolConfig, len(poolIDs))
	allDirect := true
	for i, pid := range poolIDs {
		r := findInPool(pid, chosenIDs[i])
		if r == nil {
			allDirect = false
			break
		}
		direct[i] = r
	}
	if allDirect {
		return direct, true
	}
	// 2. 允许请求切片重排，按二分匹配检查各槽位唯一覆盖
	used := make([]bool, len(chosenIDs))
	matched := make([]*config.RewardPoolConfig, len(poolIDs))
	var dfs func(slot int) bool
	dfs = func(slot int) bool {
		if slot == len(poolIDs) {
			return true
		}
		for i, cid := range chosenIDs {
			if used[i] {
				continue
			}
			r := findInPool(poolIDs[slot], cid)
			if r == nil {
				continue
			}
			used[i] = true
			matched[slot] = r
			if dfs(slot + 1) {
				return true
			}
			used[i] = false
		}
		return false
	}
	if dfs(0) {
		return matched, true
	}
	return nil, false
}

// UseOptionalItem implements 10119 (自选箱/自选礼包：先严格校验配表候选集合与防重规则，
// 再在写锁内一次性扣减 boxID x num 并按 RewardpoolData.rewardValue x num 权威发奖)。
func (s *Store) UseOptionalItem(uid, boxID int32, rewardIDs []int32, num int32) ([]*pb.Reward, error) {
	if boxID <= 0 || num <= 0 || num > 999 || len(rewardIDs) == 0 || len(rewardIDs) > 32 {
		return nil, ErrProfileBadParam
	}
	for _, v := range rewardIDs {
		if v <= 0 {
			return nil, ErrProfileBadParam
		}
	}
	cfg := config.GetConfigManager()

	// 分支 A：OptiongiftData_Xls 自选礼包（29 项）
	if opt, isOpt := config.GetOptionGift(boxID); isOpt {
		if len(rewardIDs) != len(opt.OptionReward) {
			return nil, ErrProfileBadParam
		}
		if opt.Type == 0 {
			seen := make(map[int32]bool, len(rewardIDs))
			for _, v := range rewardIDs {
				if seen[v] {
					return nil, ErrProfileBadParam
				}
				seen[v] = true
			}
		}
		matchedRows, ok := s.matchOptionGiftPools(cfg, opt.OptionReward, rewardIDs)
		if !ok {
			return nil, ErrProfileBadParam
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, err := s.profilePlayerLocked(uid); err != nil {
			return nil, err
		}
		if !s.costBalanceLocked(uid, boxID, num) {
			return nil, ErrProfileNoStock
		}
		s.debitCostLocked(uid, boxID, num)
		var res GrantResult
		if opt.BuyRewardID > 0 && opt.BuyRewardCount > 0 {
			s.grantSingleRewardLocked(uid, opt.BuyRewardID, opt.BuyRewardCount*num, cfg, nil, &res)
		}
		for _, r := range matchedRows {
			s.grantSingleRewardLocked(uid, r.RewardID, r.RewardValue*num, cfg, nil, &res)
		}
		s.savePlayerLocked(uid)
		return res.Rewards, nil
	}

	// 分支 B：ItemlistData_Xls.type == 3 自选箱（45 项，RewardpoolData.type == 5）
	list, ok := cfg.GetItemList(boxID)
	if !ok || list == nil || list.Type != 3 || len(list.Rewards) == 0 {
		return nil, ErrProfileNoTable
	}
	if len(rewardIDs) != 1 {
		return nil, ErrProfileBadParam
	}
	targetID := rewardIDs[0]
	var chosenRow *config.RewardPoolConfig
	for _, poolID := range []int32(list.Rewards) {
		for _, r := range cfg.RewardPoolRows(poolID) {
			if r != nil && r.RewardID == targetID && r.RewardValue > 0 && s.IsDeliverableRewardID(r.RewardID, cfg) {
				chosenRow = r
				break
			}
		}
		if chosenRow != nil {
			break
		}
	}
	if chosenRow == nil {
		return nil, ErrProfileBadParam
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.profilePlayerLocked(uid); err != nil {
		return nil, err
	}
	if !s.costBalanceLocked(uid, boxID, num) {
		return nil, ErrProfileNoStock
	}
	s.debitCostLocked(uid, boxID, num)
	var res GrantResult
	s.grantSingleRewardLocked(uid, chosenRow.RewardID, chosenRow.RewardValue*num, cfg, nil, &res)
	s.savePlayerLocked(uid)
	return res.Rewards, nil
}

// ClaimExpTask implements 10030 (atomic: unknown/already-claimed fails the whole req).
func (s *Store) ClaimExpTask(uid int32, taskIDs []int32) ([]*pb.Reward, []int32, error) {
	if len(taskIDs) == 0 || len(taskIDs) > 64 {
		return nil, nil, ErrProfileBadParam
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.profilePlayerLocked(uid); err != nil {
		return nil, nil, err
	}
	claimed := s.claimedExpTasks[uid]
	seen := make(map[int32]bool, len(taskIDs))
	for _, id := range taskIDs {
		if seen[id] {
			return nil, nil, ErrProfileDuplicate
		}
		seen[id] = true
		list, ok := ExperiencetaskRewards[id]
		if !ok || len(list) == 0 {
			return nil, nil, ErrProfileNoTable
		}
		if claimed != nil && claimed[id] {
			return nil, nil, ErrProfileDuplicate
		}
	}
	var rewards []*pb.Reward
	for _, id := range taskIDs {
		for _, r := range ExperiencetaskRewards[id] {
			rewards = append(rewards, profileReward(r.ItemID, r.CostNum))
		}
	}
	s.grantRewardsLockedNoSave(uid, rewards)
	if s.claimedExpTasks[uid] == nil {
		s.claimedExpTasks[uid] = make(map[int32]bool)
	}
	for _, id := range taskIDs {
		s.claimedExpTasks[uid][id] = true
	}
	s.savePlayerLocked(uid)
	return rewards, append([]int32(nil), taskIDs...), nil
}

// TrainingPointItemID 是历练训练点数（ExperiencetaskData 全部奖励的公共货币）。
//
// 74 条历练任务每条都发它（72 条 x2、2 条 x3），合计恰好 150 点，与
// ExperienceData_Xls[1].parameter = [20,50,70,100,130,150] 的末档完全相等。
const TrainingPointItemID int32 = 1023

// ClaimExpScore 实现 10029（累计档位领取，每档一次）。
//
// 【t59 修复的两个语义缺陷】
//  1. score 必须**精确等于**某一档真实阈值（parameter[i]）。
//     修复前是「score >= th 取最高档」，于是玩家传 20 而余额 150 时服务端发
//     第 6 档、回包 echo 150；客户端 UIExperienceCtrl.lua:454-477 用
//     SetExperienceRewardGet(_msg.score) 按 score **精确匹配**打 get 标记，
//     结果第 6 档被标已领、第 1 档仍未领 —— 累计条目与实物奖励整体错位。
//  2. 训练点数余额必须在**同一把锁内**校验（原子），而不是只靠 handler 前置夹。
//     修复前 storage 完全不看余额，任何绕过 handler 的调用路径都能 0 点领满档。
//
// 【为什么是「校验余额」而不是「扣除余额」—— 这是配表事实，不是取舍】
//
//	ExperienceData_Xls[1].parameter 是**累计**阈值（20/50/70/100/130/150），
//	而 74 条任务的总产出恰好是 150 点。若领取时扣除，第二次领 50 档时余额
//	已不足，后 5 档将永远不可达 —— 与「合计 150 = 末档 150」的设计矛盾。
//	客户端也从不扣减：UIExperienceCtrl.lua:397-423 OnRewardItemClick 只判
//	curPT >= _score and not get，CoinDataManager 侧无任何 1023 扣减调用。
//	故此处只做**达标校验**，不做扣减；「原子」落在「校验与发奖同一临界区」。
func (s *Store) ClaimExpScore(uid, expID, score int32) (int32, []*pb.Reward, error) {
	row, ok := ExperienceTable[expID]
	if !ok || len(row.Parameter) == 0 || len(row.Rewards) == 0 {
		return 0, nil, ErrProfileNoTable
	}
	idx := int32(-1)
	for i, th := range row.Parameter {
		if score == th && i < len(row.Rewards) {
			idx = int32(i)
			break
		}
	}
	if idx < 0 {
		return 0, nil, ErrProfileBadParam
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.profilePlayerLocked(uid); err != nil {
		return 0, nil, err
	}
	if s.claimedExpScores[uid] != nil && s.claimedExpScores[uid][expID*1000+idx] {
		return 0, nil, ErrProfileDuplicate
	}
	// 原子余额校验：与下面的发奖处于同一临界区，期间无任何其他写入。
	if !s.costBalanceLocked(uid, TrainingPointItemID, score) {
		return 0, nil, ErrProfileNoStock
	}
	r := row.Rewards[idx]
	rewards := []*pb.Reward{profileReward(r.ItemID, r.CostNum)}
	s.grantRewardsLockedNoSave(uid, rewards)
	if s.claimedExpScores[uid] == nil {
		s.claimedExpScores[uid] = make(map[int32]bool)
	}
	s.claimedExpScores[uid][expID*1000+idx] = true
	s.savePlayerLocked(uid)
	return idx, rewards, nil
}

// ExpStateSnapshot returns the 10028 view of the training (规划训练) archive:
// every chain head that is already unlocked, plus the two claimed-record maps
// needed to mark state/get flags. Values are copies, safe for handler use.
//
// '规划训练' 10028 需要同时下发三部分：
//   - experience[] 训练阶段树（id/stage/tasks/isLock）；
//   - tasks[] 每阶段任务节点（state 由 ExperiencetaskRewards 领取记录推导）；
//   - rewards[] 训练点数里程碑（get 由 ClaimedExpScores 推导）。
//
// 领取记录都在本结构体里持久化，因此 10028 与 10029/10030 必须共用这一份快照，
// 否则重启后已领节点会重新亮起。
func (s *Store) ExpStateSnapshot(uid int32) (claimedTasks map[int32]bool, claimedScores map[int32]bool, ok bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, exists := s.players[uid]; !exists {
		return nil, nil, false
	}
	claimedTasks = make(map[int32]bool, len(s.claimedExpTasks[uid]))
	for id, v := range s.claimedExpTasks[uid] {
		if v {
			claimedTasks[id] = true
		}
	}
	claimedScores = make(map[int32]bool, len(s.claimedExpScores[uid]))
	for id, v := range s.claimedExpScores[uid] {
		if v {
			claimedScores[id] = true
		}
	}
	return claimedTasks, claimedScores, true
}

// RecordRedPoint implements 10110 (last-read record for future 10016 content).
func (s *Store) RecordRedPoint(uid int32, ids []int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.redPointReads[uid] == nil {
		s.redPointReads[uid] = make(map[int32]int64)
	}
	now := time.Now().Unix()
	for _, v := range ids {
		if v > 0 {
			s.redPointReads[uid][v] = now
		}
	}
	s.savePlayerLocked(uid)
}

// RedPointReadIDs returns a sorted copy of recorded read red-point IDs for uid.
// When the player has no recorded entries (including legacy saves without redPointReads),
// it returns a non-nil empty slice.
func (s *Store) RedPointReadIDs(uid int32) []int32 {
	if s == nil {
		return []int32{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	reads := s.redPointReads[uid]
	out := make([]int32, 0, len(reads))
	for id := range reads {
		if id > 0 {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
