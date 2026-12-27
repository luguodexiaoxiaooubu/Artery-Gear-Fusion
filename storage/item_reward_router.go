package storage

import (
	"log"
	mathrand "math/rand"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

// GrantResult 汇集一次发奖事务（开箱/自选/兑换/合成/购买）产生的全部 S2C 条目与实例同步增量。
type GrantResult struct {
	Rewards       []*pb.Reward
	Equips        []*model.PlayerEquip
	ArmorGirls    []*pb.ArmorGirlInfo
	SuperCatBalls []*model.SuperCatBall
	Fashions      []int32
	HeadIcons     []int32
	HeadFrames    []int32
	NameCards     []int32
	CommanderBGs  []int32
}

// buildTypedReward 按 ItemshowData_Xls 填充展示类型与品质（缺失时回落 rewardTypeOf）。
func buildTypedReward(cfg *config.ConfigManager, defID, count int32) *pb.Reward {
	typ := rewardTypeOf(defID)
	qual := int32(1)
	if cfg != nil {
		if show, ok := cfg.GetItemShow(defID); ok && show != nil {
			if show.Type > 0 {
				typ = show.Type
			}
			if show.Quality > 0 {
				qual = show.Quality
			}
		}
	}
	return &pb.Reward{
		DefId:   proto.Int32(defID),
		Count:   proto.Int32(count),
		Type:    proto.Int32(typ),
		Quality: proto.Int32(qual),
	}
}

// createSuperCatBallLocked 在持写锁期间按配表铸造一只超级猫球实例（不单独触发 saveLocked）。
// Caller must hold s.mu (write).
func (s *Store) createSuperCatBallLocked(uid, tableID int32) *model.SuperCatBall {
	catCfg, ok := config.GetSuperCatManager().GetSuperCatBallConfig(tableID)
	if !ok || catCfg == nil {
		return nil
	}
	if s.playerSuperCatBalls == nil {
		s.playerSuperCatBalls = make(map[int32]map[int32]*model.SuperCatBall)
	}
	bucket := s.playerSuperCatBalls[uid]
	if bucket == nil {
		bucket = make(map[int32]*model.SuperCatBall)
		s.playerSuperCatBalls[uid] = bucket
	}
	id := s.allocSuperCatBallID()

	// SuperCatBall.Star 表示当前突破阶数（0 起算，对齐客户端 quality*10 + star 查 SupercatballstarData_Xls）；
	// 背包发奖路径（商店/开箱/邮件/任务/关卡结算）发生在扣费之后，按不吞玩家奖励口径允许入包，不因 SuperCatBagSize 丢弃已购/已赢奖励。
	_ = catCfg
	scb := &model.SuperCatBall{
		ID:         id,
		TableID:    tableID,
		AgID:       0,
		Enhanced:   0,
		Exp:        0,
		Time:       int32(time.Now().Unix()),
		Lock:       false,
		Star:       0,
		StarV:      1,
		UpdateTime: s.nextSuperCatBallUpdateTimeLocked(),
		Mark:       0,
	}
	bucket[id] = scb
	cpy := *scb
	return &cpy
}

// grantSupportGirlByIDLocked 按 SupportagData_Xls ID 幂等解锁支援战姬。
// Caller must hold s.mu (write).
func (s *Store) grantSupportGirlByIDLocked(uid, supportID int32, cfg *config.ConfigManager) bool {
	if cfg == nil {
		return false
	}
	def, ok := cfg.GetSupportAG(supportID)
	if !ok || def == nil {
		return false
	}
	for _, sg := range s.playerSupportGirls[uid] {
		if sg != nil && sg.ID == supportID {
			s.unlockSupportHandbookLocked(uid, def.ID, false)
			return true
		}
	}
	if s.playerSupportGirls == nil {
		s.playerSupportGirls = make(map[int32][]*model.SupportGirl)
	}
	s.playerSupportGirls[uid] = append(s.playerSupportGirls[uid], &model.SupportGirl{
		ID:           def.ID,
		ShowID:       def.ShowAG,
		Favorability: 0,
		GetTime:      time.Now().UnixNano() / int64(time.Millisecond),
	})
	s.unlockSupportHandbookLocked(uid, def.ID, false)
	return true
}

// IsDeliverableRewardID 报告 defID 是否属于服务端已接入权威分发路径的合法目标。
//
// 严格配表权威：不在下列 14 个域中的悬空 ID（如未配置 EquiplistData 的 49xxxxxx 装备或
// 未配置 SupercatballlistData 的 51300065）一律返回 false，禁止吞箱发空。
func (s *Store) IsDeliverableRewardID(defID int32, cfg *config.ConfigManager) bool {
	if defID <= 0 {
		return false
	}
	if defID == pb.CoinCommanderExp || pb.IsCurrencyDataID(defID) {
		return true
	}
	if config.GetSuperCatManager() != nil {
		if _, ok := config.GetSuperCatManager().GetSuperCatBallConfig(defID); ok {
			return true
		}
	}
	if _, ok := config.FashionOwnerOf(defID); ok {
		return true
	}
	if config.IsAvatarID(defID) || config.IsAvatarFrameID(defID) ||
		config.IsNamecardID(defID) || config.IsCommanderBGID(defID) ||
		config.IsFurnishingID(defID) {
		return true
	}
	if cfg != nil {
		if _, ok := cfg.GetEquip(defID); ok {
			return true
		}
		if _, ok := cfg.GetArmorGirl(defID); ok {
			return true
		}
		if _, ok := cfg.GetSupportAG(defID); ok {
			return true
		}
		if _, ok := cfg.GetFurnitureSuit(defID); ok {
			return true
		}
		if _, ok := cfg.GetItemList(defID); ok || cfg.IsGMRewardOathItemID(defID) {
			return true
		}
	}
	return false
}

// grantSingleRewardLocked 在持写锁内将 (defID, count) 权威路由到对应持久化域，不触发 saveLocked。
func (s *Store) grantSingleRewardLocked(uid, defID, count int32, cfg *config.ConfigManager, rnd *mathrand.Rand, out *GrantResult) bool {
	return s.grantSingleRewardWithSpecLocked(uid, defID, count, cfg, nil, rnd, out)
}

// grantSingleRewardWithSpecLocked 在持写锁内将 (defID, count) 权威路由到对应持久化域，
// 对装备支持传入可选 EquipMintSpec（动员令 goldNumberMin 保底 / 随机商店 63004001 槽位兑现）。
func (s *Store) grantSingleRewardWithSpecLocked(uid, defID, count int32, cfg *config.ConfigManager, equipSpec *EquipMintSpec, rnd *mathrand.Rand, out *GrantResult) bool {
	if defID <= 0 || count <= 0 {
		return false
	}
	player := s.players[uid]
	if player == nil {
		return false
	}
	if out == nil {
		out = &GrantResult{}
	}

	// 1. 1004 指挥官经验
	if defID == pb.CoinCommanderExp {
		s.addCommanderExpLocked(player, count)
		out.Rewards = append(out.Rewards, buildTypedReward(cfg, defID, count))
		return true
	}

	// 2. 其余 CurrencyData_Xls 232 种货币（一等字段或 playerItems 镜像）
	if pb.IsCurrencyDataID(defID) {
		switch defID {
		case pb.CoinGold:
			player.Gold += int64(count)
		case pb.CoinDiamond:
			player.Diamond += count
		case pb.CoinVDiamond:
			player.VDiamond += count
		case pb.CoinStrength:
			addPlayerPowerLocked(player, count, time.Now().Unix())
		case pb.CoinResearchTicket:
			player.ResearchTicket += count
		case pb.CoinSkipTicket:
			s.migrateLegacySkipTicketLocked(uid)
			player.SkipTicket += count
		default:
			s.addItemLockedNoSave(uid, defID, count)
		}
		out.Rewards = append(out.Rewards, buildTypedReward(cfg, defID, count))
		return true
	}

	// 3. 装备实例（EquiplistData_Xls）
	if cfg != nil {
		if _, isEquip := cfg.GetEquip(defID); isEquip {
			var spec EquipMintSpec
			if equipSpec != nil {
				spec = *equipSpec
			}
			grantedAny := false
			for i := int32(0); i < count; i++ {
				e := s.mintDropEquipWithSpecLocked(uid, cfg, defID, spec, rnd)
				if e == nil {
					continue
				}
				grantedAny = true
				out.Equips = append(out.Equips, e)
				out.Rewards = append(out.Rewards, counterfeitEquipReward(defID, e))
			}
			return grantedAny
		}
	}

	// 4. 战姬与经验/突破猫球战姬（ArmorgirlData_Xls：10000xxx 与 10080xxx）
	if cfg != nil {
		if _, isAG := cfg.GetArmorGirl(defID); isAG {
			grantedAny := false
			for i := int32(0); i < count; i++ {
				agInfo := s.mintArmorGirlLocked(uid, defID, 0, cfg)
				if agInfo == nil {
					continue
				}
				grantedAny = true
				out.ArmorGirls = append(out.ArmorGirls, agInfo)
				rw := buildTypedReward(cfg, defID, 1)
				rw.IsNew = proto.Bool(true)
				out.Rewards = append(out.Rewards, rw)
			}
			return grantedAny
		}
	}

	// 5. 超级猫球实例（SupercatballlistData_Xls：51300xxx）
	if scm := config.GetSuperCatManager(); scm != nil {
		if _, isSCB := scm.GetSuperCatBallConfig(defID); isSCB {
			grantedAny := false
			for i := int32(0); i < count; i++ {
				scb := s.createSuperCatBallLocked(uid, defID)
				if scb == nil {
					continue
				}
				grantedAny = true
				out.SuperCatBalls = append(out.SuperCatBalls, scb)
				rw := buildTypedReward(cfg, defID, 1)
				rw.IsNew = proto.Bool(true)
				out.Rewards = append(out.Rewards, rw)
			}
			return grantedAny
		}
	}

	// 6. 支援战姬（SupportagData_Xls：21000xxx）
	if cfg != nil {
		if _, isSup := cfg.GetSupportAG(defID); isSup {
			if s.grantSupportGirlByIDLocked(uid, defID, cfg) {
				out.Rewards = append(out.Rewards, buildTypedReward(cfg, defID, count))
				return true
			}
			return false
		}
	}

	// 7. 战姬时装（FashionData_Xls：100000xxx）
	if _, isFashion := config.FashionOwnerOf(defID); isFashion {
		prevLen := len(player.OwnFashions)
		player.OwnFashions = appendUniqueInt32(player.OwnFashions, defID)
		if len(player.OwnFashions) > prevLen {
			out.Fashions = append(out.Fashions, defID)
		}
		out.Rewards = append(out.Rewards, buildTypedReward(cfg, defID, count))
		return true
	}

	// 8. 个人名片装扮（头像 / 头像框 / 名片 / 指挥官背景）
	if config.IsAvatarID(defID) {
		prevLen := len(player.HeadIcons)
		player.HeadIcons = appendUniqueInt32(player.HeadIcons, defID)
		if len(player.HeadIcons) > prevLen {
			out.HeadIcons = append(out.HeadIcons, defID)
		}
		out.Rewards = append(out.Rewards, buildTypedReward(cfg, defID, count))
		return true
	}
	if config.IsAvatarFrameID(defID) {
		prevLen := len(player.HeadIconFrames)
		player.HeadIconFrames = appendUniqueInt32(player.HeadIconFrames, defID)
		if len(player.HeadIconFrames) > prevLen {
			out.HeadFrames = append(out.HeadFrames, defID)
		}
		out.Rewards = append(out.Rewards, buildTypedReward(cfg, defID, count))
		return true
	}
	if config.IsNamecardID(defID) {
		prevLen := len(player.OwnNameCards)
		player.OwnNameCards = appendUniqueInt32(player.OwnNameCards, defID)
		if len(player.OwnNameCards) > prevLen {
			out.NameCards = append(out.NameCards, defID)
		}
		out.Rewards = append(out.Rewards, buildTypedReward(cfg, defID, count))
		return true
	}
	if config.IsCommanderBGID(defID) {
		prevLen := len(player.OwnCommanderBGs)
		player.OwnCommanderBGs = appendUniqueInt32(player.OwnCommanderBGs, defID)
		if len(player.OwnCommanderBGs) > prevLen {
			out.CommanderBGs = append(out.CommanderBGs, defID)
		}
		out.Rewards = append(out.Rewards, buildTypedReward(cfg, defID, count))
		return true
	}

	// 9. 家具套装 / 家具单品（70000xxx，集齐单品自动解锁套装）
	isSuit := false
	if cfg != nil {
		_, isSuit = cfg.GetFurnitureSuit(defID)
	}
	if isSuit || config.IsFurnishingID(defID) {
		s.grantFurnishingLocked(uid, defID, cfg)
		out.Rewards = append(out.Rewards, buildTypedReward(cfg, defID, count))
		return true
	}

	// 9b. 公会增益（GuildbuffData 13001..13003，商店 68000002 购买激活，不落背包）
	if isGuildBuffRewardID(defID) {
		s.addGuildBuffLocked(uid, defID, count)
		out.Rewards = append(out.Rewards, buildTypedReward(cfg, defID, count))
		return true
	}

	// 10. 普通背包道具（ItemlistData_Xls）
	if cfg != nil {
		if _, isItem := cfg.GetItemList(defID); isItem || cfg.IsGMRewardOathItemID(defID) {
			s.addItemLockedNoSave(uid, defID, count)
			out.Rewards = append(out.Rewards, buildTypedReward(cfg, defID, count))
			return true
		}
	}

	log.Printf("[ITEM] uid=%d 无法分发未知奖励 id=%d count=%d，已跳过", uid, defID, count)
	return false
}

func isGuildBuffRewardID(defID int32) bool {
	if defID <= 0 {
		return false
	}
	for _, r := range config.AllGuildBuffs() {
		if r.ID == defID {
			return true
		}
	}
	return false
}

// isNonBagEntityRewardID 报告奖励是否属于「不得留存 playerItems 背包桶」的实体/解锁类域。
func isNonBagEntityRewardID(defID int32, cfg *config.ConfigManager) bool {
	if defID <= 0 {
		return false
	}
	if isGuildBuffRewardID(defID) {
		return true
	}
	if _, ok := config.FashionOwnerOf(defID); ok {
		return true
	}
	if config.IsAvatarID(defID) || config.IsAvatarFrameID(defID) ||
		config.IsNamecardID(defID) || config.IsCommanderBGID(defID) ||
		config.IsFurnishingID(defID) {
		return true
	}
	if config.GetSuperCatManager() != nil {
		if _, ok := config.GetSuperCatManager().GetSuperCatBallConfig(defID); ok {
			return true
		}
	}
	if cfg != nil {
		if _, ok := cfg.GetEquip(defID); ok {
			return true
		}
		if _, ok := cfg.GetArmorGirl(defID); ok {
			return true
		}
		if _, ok := cfg.GetSupportAG(defID); ok {
			return true
		}
		if _, ok := cfg.GetFurnitureSuit(defID); ok {
			return true
		}
	}
	return false
}

// SettleSpecialRewardsPostGrant 供商店 3002 等复用 BuyStoreGoodsAtomicWithCycle 的路径在成交后调用：
// 把默认落进 playerItems 的非背包实体/解锁条目清出背包桶并转入各自权威持久域，并就地回填 Extral/IsNew 等字段。
func (s *Store) SettleSpecialRewardsPostGrant(uid int32, rewards []*pb.Reward, cfg *config.ConfigManager) {
	_ = s.SettleSpecialRewardsPostGrantExpanded(uid, rewards, cfg)
}

// SettleSpecialRewardsPostGrantExpanded 在 SettleSpecialRewardsPostGrant 基础上返回按实体数量展开的
// 奖励切片：单件装备/唯一实体会就地回填 rw.Extral（新铸造实例 ID）、IsNew/Type/Quality/UpdateTime；
// 批量购买多件装备/战姬/猫球时，展开返回每件独立实例对应的 *pb.Reward（各自携带独立 Extral）。
func (s *Store) SettleSpecialRewardsPostGrantExpanded(uid int32, rewards []*pb.Reward, cfg *config.ConfigManager) []*pb.Reward {
	return s.SettleSpecialRewardsPostGrantWithSpecs(uid, rewards, cfg, nil)
}

// SettleSpecialRewardsPostGrantWithSpecs 与 SettleSpecialRewardsPostGrantExpanded 同口径，
// 额外接受按装备模板 tableID 索引的 EquipMintSpec，用于在商店原子成交后按精确规格铸造装备。
func (s *Store) SettleSpecialRewardsPostGrantWithSpecs(uid int32, rewards []*pb.Reward, cfg *config.ConfigManager, equipSpecs map[int32]EquipMintSpec) []*pb.Reward {
	if len(rewards) == 0 {
		return rewards
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return rewards
	}
	bucket := s.playerItems[uid]
	changed := false
	expanded := make([]*pb.Reward, 0, len(rewards))
	for _, rw := range rewards {
		if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
			if rw != nil {
				expanded = append(expanded, rw)
			}
			continue
		}
		defID := rw.GetDefId()
		cnt := rw.GetCount()
		if !isNonBagEntityRewardID(defID, cfg) {
			expanded = append(expanded, rw)
			continue
		}
		if bucket != nil {
			if it := bucket[defID]; it != nil {
				it.Count -= cnt
				if it.Count <= 0 {
					delete(bucket, defID)
				}
			}
		}
		var specPtr *EquipMintSpec
		if equipSpecs != nil {
			if sp, ok := equipSpecs[defID]; ok {
				specPtr = &sp
			}
		}
		var gr GrantResult
		s.grantSingleRewardWithSpecLocked(uid, defID, cnt, cfg, specPtr, nil, &gr)
		changed = true
		if len(gr.Rewards) == 0 {
			expanded = append(expanded, rw)
			continue
		}
		first := gr.Rewards[0]
		if first != nil {
			rw.Count = first.Count
			rw.IsNew = first.IsNew
			rw.Extral = first.Extral
			rw.Type = first.Type
			rw.Quality = first.Quality
			rw.UpdateTime = first.UpdateTime
		}
		expanded = append(expanded, rw)
		for _, extra := range gr.Rewards[1:] {
			if extra != nil {
				expanded = append(expanded, extra)
			}
		}
	}
	if changed {
		s.savePlayerLocked(uid)
	}
	return expanded
}

// SetOptionGiftChoices 为玩家持久化某商城自选礼包（GoodID）的已选奖励行主键。
func (s *Store) SetOptionGiftChoices(uid, goodID int32, rowPKs []int32) error {
	if goodID <= 0 || len(rowPKs) == 0 {
		return ErrProfileBadParam
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.profilePlayerLocked(uid)
	if err != nil {
		return err
	}
	if p.OptionGiftChoices == nil {
		p.OptionGiftChoices = make(map[int32][]int32)
	}
	p.OptionGiftChoices[goodID] = append([]int32(nil), rowPKs...)
	s.savePlayerLocked(uid)
	return nil
}

// GetOptionGiftChoices 读取某玩家为自选礼包（GoodID）保存的奖励行主键切片。
func (s *Store) GetOptionGiftChoices(uid, goodID int32) ([]int32, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.players[uid]
	if p == nil || p.OptionGiftChoices == nil {
		return nil, false
	}
	list := p.OptionGiftChoices[goodID]
	if len(list) == 0 {
		return nil, false
	}
	return append([]int32(nil), list...), true
}

// PlayerProfileUnlockSnapshot 只读返回玩家的皮肤与名片装扮解锁快照（供 10011 差分）。
func (s *Store) PlayerProfileUnlockSnapshot(uid int32) (fashions, icons, frames, namecards, bgs []int32, ok bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.players[uid]
	if p == nil {
		return nil, nil, nil, nil, nil, false
	}
	return append([]int32(nil), p.OwnFashions...),
		append([]int32(nil), p.HeadIcons...),
		append([]int32(nil), p.HeadIconFrames...),
		append([]int32(nil), p.OwnNameCards...),
		append([]int32(nil), p.OwnCommanderBGs...),
		true
}

// PlayerEquipIDSet 返回玩家当前持有的全部装备实例 id 集合（供 10011 equips 差分）。
func (s *Store) PlayerEquipIDSet(uid int32) map[int32]bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.playerEquips[uid]
	out := make(map[int32]bool, len(list))
	for _, e := range list {
		if e != nil && e.ID > 0 {
			out[e.ID] = true
		}
	}
	return out
}

// PlayerEquipsByIDs 按实例 id 列表返回 pb.Equip 切片（按 id 升序）。
func (s *Store) PlayerEquipsByIDs(uid int32, ids []int32) []*pb.Equip {
	if len(ids) == 0 {
		return nil
	}
	want := make(map[int32]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*pb.Equip
	for _, e := range s.playerEquips[uid] {
		if e != nil && want[e.ID] {
			out = append(out, EquipToPb(e))
		}
	}
	return out
}

// PlayerSuperCatBallIDSet 返回玩家当前持有的全部超级猫球实例 id 集合（供 10011 差分）。
func (s *Store) PlayerSuperCatBallIDSet(uid int32) map[int32]bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	bucket := s.playerSuperCatBalls[uid]
	out := make(map[int32]bool, len(bucket))
	for id, scb := range bucket {
		if scb != nil && id > 0 {
			out[id] = true
		}
	}
	return out
}

// PlayerSuperCatBallsByIDs 按实例 id 列表返回 SuperCatBall 副本（供 10011 推送）。
func (s *Store) PlayerSuperCatBallsByIDs(uid int32, ids []int32) []*model.SuperCatBall {
	if len(ids) == 0 {
		return nil
	}
	s.ensureSuperCatBallsMigrated(uid)
	s.mu.RLock()
	defer s.mu.RUnlock()
	bucket := s.playerSuperCatBalls[uid]
	if len(bucket) == 0 {
		return nil
	}
	out := make([]*model.SuperCatBall, 0, len(ids))
	for _, id := range ids {
		if scb := bucket[id]; scb != nil {
			cp := *scb
			out = append(out, &cp)
		}
	}
	return out
}
