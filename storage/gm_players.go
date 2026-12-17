package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"server/config"
	"server/model"
	"server/pb"
)

const (
	GMPlayerSearchLimit = 50
	GMRewardKindGirl    = "girl"
	GMRewardKindEquip   = "equipment"
	gmRewardKindsLimit  = 64
	gmItemCountLimit    = int64(1_000_000)
	gmEntityCountLimit  = int64(100)
	gmReceiptLimit      = 4096
)

var (
	ErrGMPlayerNotFound  = errors.New("GM 玩家不存在")
	ErrGMInvalidItem     = errors.New("GM 奖励参数无效")
	ErrGMUnknownReward   = errors.New("GM 奖励无法经 14 域路由交付")
	ErrGMRequestConflict = errors.New("同一 requestId 已用于不同参数")
	ErrGMInvalidMutation = errors.New("GM 变更参数无效")
)

// GMReward 是 GM HTTP 与 storage 之间的最小奖励项。
type GMReward struct {
	ID    int32 `json:"id"`
	Count int32 `json:"count"`
}

type GMPlayerSummary struct {
	UID      int32  `json:"uid"`
	Account  string `json:"account"`
	Nickname string `json:"nickname"`
	Level    int32  `json:"level"`
}

type GMPlayerProfile struct {
	UID      int32  `json:"uid"`
	Account  string `json:"account"`
	Nickname string `json:"nickname"`
	Level    int32  `json:"level"`
	Gold     int64  `json:"gold"`
	Diamond  int32  `json:"diamond"`
	VDiamond int32  `json:"vDiamond"`
	Power    int32  `json:"power"`
}

type GMPlayerItem struct {
	ID    int32 `json:"id"`
	Count int32 `json:"count"`
}

type GMPlayerArmorGirl struct {
	GUID           int32 `json:"guid"`
	TableID        int32 `json:"tableId"`
	Level          int32 `json:"level"`
	Star           int32 `json:"star"`
	Rank           int32 `json:"rank,omitempty"`
	IsLock         bool  `json:"isLock,omitempty"`
	WornEquipCount int   `json:"wornEquipCount,omitempty"`
	InHome         bool  `json:"inHome,omitempty"`
	InExpedition   bool  `json:"inExpedition,omitempty"`
	InPVP          bool  `json:"inPvp,omitempty"`
	InFormation    bool  `json:"inFormation,omitempty"`
}

type GMPlayerEquip struct {
	ID       int32 `json:"id"`
	TableID  int32 `json:"tableId"`
	SuitID   int32 `json:"suitId"`
	Enhanced int32 `json:"enhanced"`
	Quality  int32 `json:"quality"`
	IsLock   bool  `json:"isLock,omitempty"`
	AgID     int32 `json:"agId,omitempty"`
	Mark     int32 `json:"mark,omitempty"`
}

type GMPlayerGacha struct {
	PoolID int32 `json:"poolId"`
	Draws  int32 `json:"draws"`
	Pity   int32 `json:"pity"`
}

type GMPlayerChapter struct {
	ID      int32 `json:"id"`
	Cleared bool  `json:"cleared"`
}

type GMPlayerDetail struct {
	Player     GMPlayerProfile     `json:"player"`
	Items      []GMPlayerItem      `json:"items"`
	Equips     []GMPlayerEquip     `json:"equips"`
	ArmorGirls []GMPlayerArmorGirl `json:"armorGirls"`
	Gacha      []GMPlayerGacha     `json:"gacha"`
	Chapters   []GMPlayerChapter   `json:"chapters"`
	MailCount  int                 `json:"mailCount"`
}

type GMRewardResult struct {
	Rewards  []GMReward       `json:"rewards"`
	Entities []GMRewardEntity `json:"entities"`
	sync     gmRewardSync
}

type GMRewardEntity struct {
	Kind       string `json:"kind"`
	GUID       int32  `json:"guid"`
	TemplateID int32  `json:"templateId"`
}

type gmRewardSync struct {
	Fashions        []int32
	HeadIcons       []int32
	HeadFrames      []int32
	NameCards       []int32
	CommanderBGs    []int32
	SuperCatBallIDs []int32
	SupportGirlIDs  []int32
	FurnitureIDs    []int32
}

type gmRewardOwnership struct {
	supports  map[int32]bool
	furniture map[int32]bool
	cfg       *config.ConfigManager
}

type gmReceipt struct {
	Kind        string
	Fingerprint string
	Grant       GMRewardResult
	Reclaim     GMReclaimResult
	Mail        GMMailSendResult
	UID         int32
	Revision    uint64
	CreatedAt   time.Time
}

// NormalizeGMRewardItems 合并重复 ID，并校验单次请求的项数和数量上界。
func NormalizeGMRewardItems(items []GMReward, allowEmpty bool) ([]GMReward, error) {
	if len(items) == 0 {
		if allowEmpty {
			return []GMReward{}, nil
		}
		return nil, fmt.Errorf("%w：至少需要一个奖励项", ErrGMInvalidItem)
	}
	aggregated := make(map[int32]int64, len(items))
	for _, item := range items {
		if item.ID <= 0 {
			return nil, fmt.Errorf("%w：奖励 ID 必须大于 0", ErrGMInvalidItem)
		}
		if item.Count <= 0 {
			return nil, fmt.Errorf("%w：奖励数量必须大于 0", ErrGMInvalidItem)
		}
		next := aggregated[item.ID] + int64(item.Count)
		if next > gmItemCountLimit {
			return nil, fmt.Errorf("%w：奖励 %d 的聚合数量超过 %d", ErrGMInvalidItem, item.ID, gmItemCountLimit)
		}
		aggregated[item.ID] = next
	}
	if len(aggregated) > gmRewardKindsLimit {
		return nil, fmt.Errorf("%w：奖励 ID 去重后不得超过 %d 个", ErrGMInvalidItem, gmRewardKindsLimit)
	}

	out := make([]GMReward, 0, len(aggregated))
	for id, count := range aggregated {
		out = append(out, GMReward{ID: id, Count: int32(count)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// NormalizeGMGrantItems 对 GM 直接发奖执行 14 域可交付校验。
func (s *Store) NormalizeGMGrantItems(items []GMReward, cfg *config.ConfigManager) ([]GMReward, error) {
	normalized, err := NormalizeGMRewardItems(items, false)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, ErrGMInvalidMutation
	}
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	for _, item := range normalized {
		if !s.IsDeliverableRewardID(item.ID, cfg) {
			return nil, fmt.Errorf("%w：%d", ErrGMUnknownReward, item.ID)
		}
		if equip, isEquip := cfg.GetEquip(item.ID); isEquip {
			if equip == nil || len(equip.SuitID) == 0 {
				return nil, fmt.Errorf("%w：装备 %d 没有可用套装", ErrGMUnknownReward, item.ID)
			}
			for _, suitID := range equip.SuitID {
				if _, ok := cfg.GetEquipSuit(suitID); !ok {
					return nil, fmt.Errorf("%w：装备 %d 的套装 %d 不在配表", ErrGMUnknownReward, item.ID, suitID)
				}
			}
		}
		if isNonBagEntityRewardID(item.ID, cfg) && int64(item.Count) > gmEntityCountLimit {
			return nil, fmt.Errorf("%w：实体奖励 %d 单次不得超过 %d 个", ErrGMInvalidItem, item.ID, gmEntityCountLimit)
		}
	}
	return normalized, nil
}

// GMPlayerExists 避免 HTTP 层为了校验而装配完整玩家快照。
func (s *Store) GMPlayerExists(uid int32) bool {
	if s == nil || uid <= 0 {
		return false
	}
	s.mu.RLock()
	_, ok := s.players[uid]
	s.mu.RUnlock()
	return ok
}

// GMPlayerSnapshot 在一个真实读锁临界区内装配 GM 详情，不泄漏内部指针。
func (s *Store) GMPlayerSnapshot(uid int32) (GMPlayerDetail, bool) {
	var detail GMPlayerDetail
	if s == nil || uid <= 0 {
		return detail, false
	}
	now := time.Now().Unix()

	s.mu.RLock()
	defer s.mu.RUnlock()
	player := s.players[uid]
	if player == nil {
		return detail, false
	}
	projPower, _ := projectPlayerPower(player, now)
	detail.Player = GMPlayerProfile{
		UID:      player.UID,
		Account:  player.AccountID,
		Nickname: player.Name,
		Level:    player.Level,
		Gold:     player.Gold,
		Diamond:  player.Diamond,
		VDiamond: player.VDiamond,
		Power:    projPower,
	}
	detail.Items = make([]GMPlayerItem, 0)
	detail.Equips = make([]GMPlayerEquip, 0)
	detail.ArmorGirls = make([]GMPlayerArmorGirl, 0)
	detail.Gacha = make([]GMPlayerGacha, 0)
	detail.Chapters = make([]GMPlayerChapter, 0)

	for _, item := range s.playerItems[uid] {
		if item != nil && item.ID > 0 && item.Count > 0 {
			detail.Items = append(detail.Items, GMPlayerItem{ID: item.ID, Count: item.Count})
		}
	}
	wornCountByAG := make(map[int32]int)
	for _, eq := range s.playerEquips[uid] {
		if eq == nil || eq.ID <= 0 {
			continue
		}
		if eq.AgID > 0 {
			wornCountByAG[eq.AgID]++
		}
		detail.Equips = append(detail.Equips, GMPlayerEquip{
			ID:       eq.ID,
			TableID:  eq.TableID,
			SuitID:   eq.SuitID,
			Enhanced: eq.Enhanced,
			Quality:  eq.Quality,
			IsLock:   eq.IsLock,
			AgID:     eq.AgID,
			Mark:     eq.Mark,
		})
	}
	inFormationAG := make(map[int32]bool)
	for _, f := range s.playerFormations[uid] {
		if f == nil {
			continue
		}
		for _, slot := range f.Slots {
			if slot != nil && slot.ArmorGirlGUID > 0 {
				inFormationAG[slot.ArmorGirlGUID] = true
			}
		}
		for _, assist := range f.Assist {
			if assist > 0 {
				inFormationAG[assist] = true
			}
		}
	}
	for _, girl := range s.playerArmorGirls[uid] {
		if girl == nil {
			continue
		}
		detail.ArmorGirls = append(detail.ArmorGirls, GMPlayerArmorGirl{
			GUID:           girl.GUID,
			TableID:        girl.TableID,
			Level:          girl.Level,
			Star:           girl.Star,
			Rank:           girl.Rank,
			IsLock:         girl.IsLock,
			WornEquipCount: wornCountByAG[girl.GUID],
			InHome:         s.armorGirlHomeRoomIDLocked(uid, girl.GUID) > 0,
			InExpedition:   s.isArmorGirlInActiveExpeditionLocked(uid, girl.GUID),
			InPVP:          s.isArmorGirlInPVPDefendLocked(uid, girl.GUID),
			InFormation:    inFormationAG[girl.GUID],
		})
	}
	for _, pool := range s.playerGacha[uid] {
		if pool == nil {
			continue
		}
		detail.Gacha = append(detail.Gacha, GMPlayerGacha{
			PoolID: pool.PoolID, Draws: pool.Times, Pity: pool.PityCount,
		})
	}
	if pve := s.playerPveStates[uid]; pve != nil {
		for id, chapter := range pve.Chapters {
			if id <= 0 {
				continue
			}
			detail.Chapters = append(detail.Chapters, GMPlayerChapter{
				ID: id, Cleared: gmChapterCleared(chapter),
			})
		}
	}
	for _, mail := range s.playerMails[uid] {
		if gmMailVisibleAt(mail, now) {
			detail.MailCount++
		}
	}

	sort.Slice(detail.Items, func(i, j int) bool { return detail.Items[i].ID < detail.Items[j].ID })
	sort.Slice(detail.Equips, func(i, j int) bool { return detail.Equips[i].ID < detail.Equips[j].ID })
	sort.Slice(detail.ArmorGirls, func(i, j int) bool { return detail.ArmorGirls[i].GUID < detail.ArmorGirls[j].GUID })
	sort.Slice(detail.Gacha, func(i, j int) bool { return detail.Gacha[i].PoolID < detail.Gacha[j].PoolID })
	sort.Slice(detail.Chapters, func(i, j int) bool { return detail.Chapters[i].ID < detail.Chapters[j].ID })
	return detail, true
}

func gmChapterCleared(chapter *model.PlayerChapter) bool {
	if chapter == nil || len(chapter.Sections) == 0 {
		return false
	}
	for _, section := range chapter.Sections {
		if section == nil || section.State != model.SectionStatePass {
			return false
		}
	}
	return true
}

// GrantGMPlayerRewards 在同一个 GM 请求回执边界内调用既有 14 域路由器。
func (s *Store) GrantGMPlayerRewards(uid int32, items []GMReward, reason, requestID string, cfg *config.ConfigManager) (GMRewardResult, bool, error) {
	var empty GMRewardResult
	if s == nil {
		return empty, false, ErrGMInvalidMutation
	}
	requestID = strings.TrimSpace(requestID)
	reason = strings.TrimSpace(reason)
	if requestID == "" || reason == "" {
		return empty, false, fmt.Errorf("%w：reason 和 requestId 不能为空", ErrGMInvalidMutation)
	}
	normalized, err := s.NormalizeGMGrantItems(items, cfg)
	if err != nil {
		return empty, false, err
	}
	fingerprint := gmFingerprint("grant", strconv.Itoa(int(uid)), requestID, reason, gmItemsFingerprint(normalized))

	s.gmMu.Lock()
	defer s.gmMu.Unlock()
	key := "grant:" + requestID
	if receipt, ok, err := s.lookupGMReceiptLocked(key, fingerprint); err != nil {
		return empty, false, err
	} else if ok {
		return receipt.Grant, true, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return empty, false, ErrGMPlayerNotFound
	}
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	rewards := make([]*pb.Reward, 0, len(normalized))
	for _, item := range normalized {
		rewards = append(rewards, &pb.Reward{
			DefId: protoInt32(item.ID),
			Count: protoInt32(item.Count),
		})
	}
	before := s.gmRewardOwnershipLocked(uid, normalized, cfg)
	granted := s.GrantRoutedRewardsLocked(uid, cfg, rewards)
	if granted == nil || len(granted.Rewards) == 0 {
		return empty, false, fmt.Errorf("%w：14 域路由器未产生交付", ErrGMUnknownReward)
	}
	s.savePlayerLocked(uid)

	revision := s.incrementGMRewardRevisionLocked(uid)
	sync := gmRewardSyncFromGrant(granted)
	sync.SupportGirlIDs = s.newGMSupportGirlIDsLocked(uid, before)
	sync.FurnitureIDs = s.newGMFurnitureIDsLocked(uid, before)
	result := GMRewardResult{
		Rewards:  append([]GMReward(nil), normalized...),
		Entities: gmEntitiesFromGrant(granted),
		sync:     sync,
	}
	s.mergeGMRewardStateLocked(uid, result, cfg)
	s.rememberGMReceiptLocked(key, gmReceipt{
		Kind: "grant", Fingerprint: fingerprint, Grant: cloneGMRewardResult(result),
		UID: uid, Revision: revision, CreatedAt: time.Now(),
	})
	return cloneGMRewardResult(result), false, nil
}

func (s *Store) lookupGMReceiptLocked(key, fingerprint string) (gmReceipt, bool, error) {
	if s.gmReceipts == nil {
		return gmReceipt{}, false, nil
	}
	receipt, ok := s.gmReceipts[key]
	if !ok {
		return gmReceipt{}, false, nil
	}
	if receipt.Fingerprint != fingerprint {
		return gmReceipt{}, false, ErrGMRequestConflict
	}
	receipt.Grant = cloneGMRewardResult(receipt.Grant)
	receipt.Reclaim = cloneGMReclaimResult(receipt.Reclaim)
	return receipt, true, nil
}

func (s *Store) rememberGMReceiptLocked(key string, receipt gmReceipt) {
	if s.gmReceipts == nil {
		s.gmReceipts = make(map[string]gmReceipt)
	}
	if len(s.gmReceipts) >= gmReceiptLimit {
		var oldestKey string
		var oldest time.Time
		for candidateKey, candidate := range s.gmReceipts {
			if oldestKey == "" || candidate.CreatedAt.Before(oldest) {
				oldestKey, oldest = candidateKey, candidate.CreatedAt
			}
		}
		if oldestKey != "" {
			delete(s.gmReceipts, oldestKey)
		}
	}
	s.gmReceipts[key] = receipt
}

func gmFingerprint(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func gmItemsFingerprint(items []GMReward) string {
	var builder strings.Builder
	for _, item := range items {
		fmt.Fprintf(&builder, "%d:%d;", item.ID, item.Count)
	}
	return builder.String()
}

func gmEntitiesFromGrant(granted *GrantResult) []GMRewardEntity {
	if granted == nil {
		return nil
	}
	entities := make([]GMRewardEntity, 0, len(granted.ArmorGirls)+len(granted.Equips))
	for _, girl := range granted.ArmorGirls {
		if girl == nil || girl.GetId() <= 0 || girl.GetTableId() <= 0 {
			continue
		}
		entities = append(entities, GMRewardEntity{
			Kind: GMRewardKindGirl, GUID: girl.GetId(), TemplateID: girl.GetTableId(),
		})
	}
	for _, equip := range granted.Equips {
		if equip == nil || equip.ID <= 0 || equip.TableID <= 0 {
			continue
		}
		entities = append(entities, GMRewardEntity{
			Kind: GMRewardKindEquip, GUID: equip.ID, TemplateID: equip.TableID,
		})
	}
	sort.Slice(entities, func(i, j int) bool {
		if entities[i].Kind != entities[j].Kind {
			return entities[i].Kind < entities[j].Kind
		}
		return entities[i].GUID < entities[j].GUID
	})
	return entities
}

func gmRewardSyncFromGrant(granted *GrantResult) gmRewardSync {
	if granted == nil {
		return gmRewardSync{}
	}
	sync := gmRewardSync{
		Fashions:     append([]int32(nil), granted.Fashions...),
		HeadIcons:    append([]int32(nil), granted.HeadIcons...),
		HeadFrames:   append([]int32(nil), granted.HeadFrames...),
		NameCards:    append([]int32(nil), granted.NameCards...),
		CommanderBGs: append([]int32(nil), granted.CommanderBGs...),
	}
	for _, ball := range granted.SuperCatBalls {
		if ball != nil && ball.ID > 0 {
			sync.SuperCatBallIDs = append(sync.SuperCatBallIDs, ball.ID)
		}
	}
	sort.Slice(sync.SuperCatBallIDs, func(i, j int) bool {
		return sync.SuperCatBallIDs[i] < sync.SuperCatBallIDs[j]
	})
	return sync
}

func (s *Store) gmRewardOwnershipLocked(
	uid int32,
	items []GMReward,
	cfg *config.ConfigManager,
) gmRewardOwnership {
	owned := gmRewardOwnership{
		supports:  make(map[int32]bool),
		furniture: make(map[int32]bool),
		cfg:       cfg,
	}
	if s == nil || uid <= 0 || cfg == nil {
		return owned
	}
	for _, item := range items {
		if item.ID <= 0 {
			continue
		}
		if _, ok := cfg.GetSupportAG(item.ID); ok {
			owned.supports[item.ID] = s.hasSupportGirlLocked(uid, item.ID)
		}
		if _, ok := cfg.GetFurnitureSuit(item.ID); ok || config.IsFurnishingID(item.ID) {
			owned.furniture[item.ID] = s.hasFurnitureLocked(uid, item.ID, cfg)
		}
	}
	return owned
}

func (s *Store) newGMSupportGirlIDsLocked(uid int32, before gmRewardOwnership) []int32 {
	ids := make([]int32, 0, len(before.supports))
	for id, wasOwned := range before.supports {
		if !wasOwned && s.hasSupportGirlLocked(uid, id) {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func (s *Store) newGMFurnitureIDsLocked(uid int32, before gmRewardOwnership) []int32 {
	ids := make([]int32, 0, len(before.furniture))
	for id, wasOwned := range before.furniture {
		if !wasOwned && s.hasFurnitureLocked(uid, id, before.cfg) {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func (s *Store) hasSupportGirlLocked(uid, supportID int32) bool {
	for _, row := range s.playerSupportGirls[uid] {
		if row != nil && row.ID == supportID {
			return true
		}
	}
	return false
}

func (s *Store) hasFurnitureLocked(uid, id int32, cfg *config.ConfigManager) bool {
	state := s.homeStates[uid]
	if state == nil {
		return false
	}
	if cfg != nil {
		if _, ok := cfg.GetFurnitureSuit(id); ok {
			for _, suitID := range state.MasterShip.FurnishSuit {
				if suitID == id {
					return true
				}
			}
			return false
		}
	}
	if config.IsFurnishingID(id) {
		for _, itemID := range state.MasterShip.OwnedFurnishings {
			if itemID == id {
				return true
			}
		}
	}
	return false
}

func cloneGMRewardResult(result GMRewardResult) GMRewardResult {
	result.Rewards = cloneSlice(result.Rewards)
	result.Entities = cloneSlice(result.Entities)
	result.sync = gmRewardSync{
		Fashions:        cloneSlice(result.sync.Fashions),
		HeadIcons:       cloneSlice(result.sync.HeadIcons),
		HeadFrames:      cloneSlice(result.sync.HeadFrames),
		NameCards:       cloneSlice(result.sync.NameCards),
		CommanderBGs:    cloneSlice(result.sync.CommanderBGs),
		SuperCatBallIDs: cloneSlice(result.sync.SuperCatBallIDs),
		SupportGirlIDs:  cloneSlice(result.sync.SupportGirlIDs),
		FurnitureIDs:    cloneSlice(result.sync.FurnitureIDs),
	}
	return result
}

func cloneSlice[T any](input []T) []T {
	if input == nil {
		return nil
	}
	output := make([]T, len(input))
	copy(output, input)
	return output
}
