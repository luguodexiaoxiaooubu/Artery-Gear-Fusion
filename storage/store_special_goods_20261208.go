package storage

import (
	mathrand "math/rand"

	"server/config"
	"server/model"
	"server/pb"
)

const specialGoodsGoldTier int32 = 5

// GrantSpecialGoodsEquipPool 按 SpecialgoodsData_Xls（id=1..4）执行一次权威随机装备池发放：
// 掷出件数、装备表 ID、每件金色词条数与品质 5，逐件铸造并落盘持久化。
func (s *Store) GrantSpecialGoodsEquipPool(uid int32, cfg *config.ConfigManager, rnd *mathrand.Rand) ([]*model.PlayerEquip, []*pb.Reward, bool) {
	if s == nil || cfg == nil || uid <= 0 {
		return nil, nil, false
	}
	rolls, ok := cfg.RollSpecialGoodsEquips(rnd)
	if !ok || len(rolls) == 0 {
		return nil, nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return nil, nil, false
	}
	equips := make([]*model.PlayerEquip, 0, len(rolls))
	rewards := make([]*pb.Reward, 0, len(rolls))
	for _, spec := range rolls {
		eq := s.mintDropEquipLocked(uid, cfg, spec.EquipTableID, rnd)
		if eq == nil {
			continue
		}
		applySpecialGoodsRollToEquip(eq, spec.Quality, spec.GoldSubAttrNum, cfg, rnd)
		equips = append(equips, clonePlayerEquipDeep(eq))
		rewards = append(rewards, counterfeitEquipReward(spec.EquipTableID, eq))
	}
	if len(equips) == 0 {
		return nil, nil, false
	}
	s.savePlayerLocked(uid)
	return equips, rewards, true
}

// ApplySpecialGoodsGoldAffixes 对商店已铸造的特殊随机装备实例按 SpecialgoodsData[3]/[4]
// 施加权威品质（5）与加权随机金色词条数量（1:50% / 2:25% / 3:25%），并更新持久化存档。
func (s *Store) ApplySpecialGoodsGoldAffixes(uid int32, equipIDs []int32, cfg *config.ConfigManager, rnd *mathrand.Rand) int {
	if s == nil || cfg == nil || uid <= 0 || len(equipIDs) == 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return 0
	}
	wanted := make(map[int32]bool, len(equipIDs))
	for _, id := range equipIDs {
		if id > 0 {
			wanted[id] = true
		}
	}
	if len(wanted) == 0 {
		return 0
	}
	updated := 0
	for i, eq := range s.playerEquips[uid] {
		if eq == nil || !wanted[eq.ID] {
			continue
		}
		if !cfg.IsSpecialGoodsEquipID(eq.TableID) {
			continue
		}
		goldCount, quality, ok := cfg.RollSpecialGoodsGoldCount(rnd)
		if !ok {
			continue
		}
		cp := clonePlayerEquipDeep(eq)
		applySpecialGoodsRollToEquip(cp, quality, goldCount, cfg, rnd)
		cp.UpdateTime = s.NextEquipUpdateTime()
		s.playerEquips[uid][i] = cp
		updated++
	}
	if updated > 0 {
		s.savePlayerLocked(uid)
	}
	return updated
}

func applySpecialGoodsRollToEquip(eq *model.PlayerEquip, quality, targetGoldCount int32, cfg *config.ConfigManager, rnd *mathrand.Rand) {
	if eq == nil || cfg == nil {
		return
	}
	if quality > 0 {
		eq.Quality = quality
	}
	if targetGoldCount <= 0 {
		return
	}
	if targetGoldCount > 4 {
		targetGoldCount = 4
	}
	star := eq.ExtraQuality
	if star <= 0 {
		if def, ok := cfg.GetEquip(eq.TableID); ok && def != nil && def.Star > 0 {
			star = def.Star
		}
	}
	if star <= 0 {
		star = config.StrictLegalMaxEquipStar
	}
	minStarPID, maxStarPID, hasStarRange := config.CanonicalSubAttrStarRange(star)

	// 先清点现有金色（Intensify==5）副词条，不足则优先将既有非金词条升格到本星级 5 档，
	// 若总副词条数仍不足目标金条数，再从本星级 5 档标准候选池补齐（排除主属性同枚举）。
	goldNow := int32(0)
	usedEnums := make(map[int32]bool, 5)
	if eq.MainAttrs != nil && eq.MainAttrs.PropEnum > 0 {
		usedEnums[eq.MainAttrs.PropEnum] = true
	}
	for i := range eq.ExtraAttrs {
		usedEnums[eq.ExtraAttrs[i].PropEnum] = true
		if eq.ExtraAttrs[i].Intensify >= specialGoodsGoldTier {
			goldNow++
		}
	}
	for i := range eq.ExtraAttrs {
		if goldNow >= targetGoldCount {
			break
		}
		if eq.ExtraAttrs[i].Intensify >= specialGoodsGoldTier {
			continue
		}
		pid := eq.ExtraAttrs[i].PropID
		if !hasStarRange || pid < minStarPID || pid > maxStarPID {
			if starPID, ok := cfg.SubAttrPropIDForStarAndEnum(star, eq.ExtraAttrs[i].PropEnum); ok {
				pid = starPID
			}
		}
		if minV, maxV, ok := cfg.GetSubAttrRange(pid, specialGoodsGoldTier); ok && maxV >= minV && maxV > 0 {
			val := rollRangeInt32(minV, maxV, rnd)
			if val > 0 {
				eq.ExtraAttrs[i].PropID = pid
				eq.ExtraAttrs[i].Intensify = specialGoodsGoldTier
				eq.ExtraAttrs[i].Value = val
				goldNow++
			}
		}
	}
	if goldNow < targetGoldCount && len(eq.ExtraAttrs) < 4 {
		cands := cfg.SubAttrCandidatesForStar(star, specialGoodsGoldTier)
		for attempt := 0; goldNow < targetGoldCount && len(eq.ExtraAttrs) < 4 && attempt < len(cands)*2+16 && len(cands) > 0; attempt++ {
			var pid int32
			if rnd != nil {
				pid = cands[rnd.Intn(len(cands))]
			} else {
				pid = cands[mathrand.Intn(len(cands))]
			}
			enum, okEnum := cfg.SubAttrPropEnum(pid)
			if !okEnum || usedEnums[enum] {
				continue
			}
			minV, maxV, okRange := cfg.GetSubAttrRange(pid, specialGoodsGoldTier)
			if !okRange || maxV < minV || maxV <= 0 {
				continue
			}
			val := rollRangeInt32(minV, maxV, rnd)
			if val <= 0 {
				continue
			}
			usedEnums[enum] = true
			eq.ExtraAttrs = append(eq.ExtraAttrs, model.EquipSubAttr{
				PropEnum:  enum,
				PropID:    pid,
				Intensify: specialGoodsGoldTier,
				Value:     val,
				No:        int32(len(eq.ExtraAttrs) + 1),
				Lock:      true,
			})
			goldNow++
		}
	}
}

func rollRangeInt32(minV, maxV int32, rnd *mathrand.Rand) int32 {
	if maxV <= minV {
		return minV
	}
	span := int(maxV-minV) + 1
	if rnd != nil {
		return minV + int32(rnd.Intn(span))
	}
	return minV + int32(mathrand.Intn(span))
}
