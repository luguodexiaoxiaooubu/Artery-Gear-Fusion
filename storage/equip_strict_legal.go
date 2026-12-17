package storage

import (
	"fmt"
	"log"
	"sort"

	"server/config"
	"server/game"
	"server/model"
)

func strictLegalFixedSlotMainProp(slot int32) int32 {
	switch slot {
	case 1:
		return game.RandomMainAttrAtk // 武器 -> 固定攻击
	case 2:
		return game.RandomMainAttrHp // 能源 -> 固定生命
	case 3:
		return game.RandomMainAttrDef // 防护 -> 固定防御
	default:
		return 0
	}
}

func isStrictLegalMainAttrForSlot(def *config.EquipConfig, cfg *config.ConfigManager, propEnum int32) bool {
	if def == nil || !IsValidGMEquipPropEnum(propEnum) {
		return false
	}
	if game.IsRandomMainAttrSlot(def.Type) {
		return game.IsRandomMainAttrSlotCandidate(def.Type, propEnum)
	}
	if fixed := strictLegalFixedSlotMainProp(def.Type); fixed > 0 {
		return propEnum == fixed
	}
	if cfg != nil {
		if resolvedProp, _, ok := cfg.ResolveEquipMainAttr(def.ID, nil); ok && resolvedProp == propEnum {
			return true
		}
	}
	return false
}

func strictLegalMainAttrCap(star, propEnum, level int32) (int32, bool) {
	if star < 1 {
		star = 1
	}
	if star > config.StrictLegalMaxEquipStar {
		star = config.StrictLegalMaxEquipStar
	}
	if level < 0 {
		level = 0
	}
	if level > game.MainAttrMaxLevel {
		level = game.MainAttrMaxLevel
	}
	return game.MainAttrGrowthValue(star, propEnum, level)
}

func strictLegalReplacementMainProp(slot int32, usedSubs map[int32]bool) int32 {
	if fixed := strictLegalFixedSlotMainProp(slot); fixed > 0 {
		return fixed
	}
	var prefs []int32
	switch slot {
	case 4:
		prefs = []int32{
			game.RandomMainAttrSpd,
			game.RandomMainAttrAtkVary,
			game.RandomMainAttrHpVary,
			game.RandomMainAttrDefVary,
			game.RandomMainAttrAtk,
			game.RandomMainAttrHp,
			game.RandomMainAttrDef,
		}
	case 5:
		prefs = []int32{
			game.RandomMainAttrAtkVary,
			game.RandomMainAttrCMul,
			game.RandomMainAttrCrit,
			game.RandomMainAttrHpVary,
			game.RandomMainAttrDefVary,
			game.RandomMainAttrAtk,
			game.RandomMainAttrHp,
			game.RandomMainAttrDef,
		}
	case 6:
		prefs = []int32{
			game.RandomMainAttrAtkVary,
			game.RandomMainAttrHpVary,
			game.RandomMainAttrDefVary,
			game.RandomMainAttrAcc,
			game.RandomMainAttrRes,
			game.RandomMainAttrAtk,
			game.RandomMainAttrHp,
			game.RandomMainAttrDef,
		}
	default:
		return game.RandomMainAttrAtk
	}
	for _, prop := range prefs {
		if !usedSubs[prop] {
			return prop
		}
	}
	return prefs[0]
}

// findStrictLegal6StarReplacement picks a deterministic legal 6★ template matching oldDef.Type
// (preferring same quality, same suitId with valid suitShowId, and standard 6★ L0 main attr).
func findStrictLegal6StarReplacement(cfg *config.ConfigManager, oldDef *config.EquipConfig, curSuitID int32) (int32, *config.EquipConfig, int32, bool) {
	if cfg == nil || oldDef == nil {
		return 0, nil, 0, false
	}
	equipIDs := cfg.EquipIDs()
	containsSuit := func(def *config.EquipConfig, suitID int32) bool {
		if suitID <= 0 || def == nil {
			return false
		}
		for _, sid := range def.SuitID {
			if sid == suitID {
				return true
			}
		}
		return false
	}
	standardMain := func(candID int32, cand *config.EquipConfig) bool {
		if game.IsRandomMainAttrSlot(cand.Type) {
			return true
		}
		prop, val, ok := cfg.ResolveEquipMainAttr(candID, nil)
		return ok && matchesStandardL0MainAttr(config.StrictLegalMaxEquipStar, prop, val)
	}

	// Pass 1: exact 6★ + same slot + same quality + curSuitID valid suitShow + standard L0 main attr.
	for _, candID := range equipIDs {
		cand, ok := cfg.GetEquip(candID)
		if !ok || cand == nil || cand.Star != config.StrictLegalMaxEquipStar || cand.Type != oldDef.Type {
			continue
		}
		if oldDef.Quality > 0 && cand.Quality != oldDef.Quality {
			continue
		}
		if containsSuit(cand, curSuitID) {
			if _, suitOK := cfg.GetEquipSuit(curSuitID); suitOK {
				if _, _, showOK := cfg.ResolveEquipSuitShow(candID, curSuitID); showOK && standardMain(candID, cand) {
					return candID, cand, curSuitID, true
				}
			}
		}
	}

	// Pass 2: exact 6★ + same slot + curSuitID valid suitShow (any quality).
	for _, candID := range equipIDs {
		cand, ok := cfg.GetEquip(candID)
		if !ok || cand == nil || cand.Star != config.StrictLegalMaxEquipStar || cand.Type != oldDef.Type {
			continue
		}
		if containsSuit(cand, curSuitID) {
			if _, suitOK := cfg.GetEquipSuit(curSuitID); suitOK {
				if _, _, showOK := cfg.ResolveEquipSuitShow(candID, curSuitID); showOK {
					return candID, cand, curSuitID, true
				}
			}
		}
	}

	// Pass 3: any 6★ + same slot with any valid suitShow.
	for _, candID := range equipIDs {
		cand, ok := cfg.GetEquip(candID)
		if !ok || cand == nil || cand.Star != config.StrictLegalMaxEquipStar || cand.Type != oldDef.Type {
			continue
		}
		for _, sid := range cand.SuitID {
			if _, suitOK := cfg.GetEquipSuit(sid); !suitOK {
				continue
			}
			if _, _, showOK := cfg.ResolveEquipSuitShow(candID, sid); showOK {
				return candID, cand, sid, true
			}
		}
	}
	return 0, nil, 0, false
}

func resolveStrictLegalSubAttrPropAndTier(cfg *config.ConfigManager, propEnum, val, curTier int32) (int32, int32) {
	canonID := cfg.CanonicalSubAttrPropID(propEnum)
	if canonID <= 0 {
		tier := curTier
		if tier < game.SubAttrTierMin || tier > game.SubAttrTierMax {
			tier = game.SubAttrTierMax
		}
		return 0, tier
	}
	if curTier >= game.SubAttrTierMin && curTier <= game.SubAttrTierMax {
		if minV, maxV, ok := cfg.GetSubAttrRange(canonID, curTier); ok && val >= minV && val <= maxV {
			return canonID, curTier
		}
	}
	for tier := game.SubAttrTierMax; tier >= game.SubAttrTierMin; tier-- {
		if minV, maxV, ok := cfg.GetSubAttrRange(canonID, tier); ok && val >= minV && val <= maxV {
			return canonID, tier
		}
	}
	if minV, _, ok := cfg.GetSubAttrRange(canonID, game.SubAttrTierMin); ok && val < minV {
		return canonID, game.SubAttrTierMin
	}
	return canonID, game.SubAttrTierMax
}

func appendUniqueReason(reasons []string, r string) []string {
	for _, existing := range reasons {
		if existing == r {
			return reasons
		}
	}
	return append(reasons, r)
}

// SanitizeEquipStrictLegal idempotently brings a single equipment instance into
// strict legal 6★ limits:
//   - star > 6 templates are downgraded to a matching 6★ template (keeping slot/suit)
//   - enhanced clamped to 0..15
//   - illegal slot main attributes (e.g. slot 5/6 speed) are replaced without losing sub-attrs
//   - main attribute values above (star, prop, level) authority are clamped
//   - sub-attribute values above canonical 6★ max are clamped and non-playable propIDs remapped
//
// Running SanitizeEquipStrictLegal a second time on any already-sanitized equip returns changed=false.
func SanitizeEquipStrictLegal(e *model.PlayerEquip, cfg *config.ConfigManager) (changed bool, reasons []string) {
	if e == nil || cfg == nil || !cfg.IsLoaded() {
		return false, nil
	}

	def, hasDef := cfg.GetEquip(e.TableID)
	if hasDef && def != nil && def.Star > config.StrictLegalMaxEquipStar {
		if newTID, newDef, newSuit, ok := findStrictLegal6StarReplacement(cfg, def, e.SuitID); ok {
			e.TableID = newTID
			if newSuit > 0 {
				e.SuitID = newSuit
			}
			if newDef.Quality > 0 {
				e.Quality = newDef.Quality
			}
			e.ExtraQuality = newDef.Star
			def = newDef
			changed = true
			reasons = appendUniqueReason(reasons, "star_downgraded")
		}
	}

	targetStar := config.StrictLegalMaxEquipStar
	if hasDef && def != nil && def.Star >= 1 && def.Star <= config.StrictLegalMaxEquipStar {
		targetStar = def.Star
	}
	if e.ExtraQuality > config.StrictLegalMaxEquipStar {
		e.ExtraQuality = targetStar
		changed = true
		reasons = appendUniqueReason(reasons, "extra_quality_clamped")
	}
	if e.Quality > 5 {
		e.Quality = 5
		changed = true
		reasons = appendUniqueReason(reasons, "quality_clamped")
	}
	if e.Enhanced < 0 {
		e.Enhanced = 0
		changed = true
		reasons = appendUniqueReason(reasons, "level_clamped")
	} else if e.Enhanced > game.MainAttrMaxLevel {
		e.Enhanced = game.MainAttrMaxLevel
		changed = true
		reasons = appendUniqueReason(reasons, "level_clamped")
	}

	// Sanitize sub-attributes first so illegal-slot main replacement avoids colliding with them.
	usedSubs := make(map[int32]bool, len(e.ExtraAttrs))
	cleanSubs := make([]model.EquipSubAttr, 0, len(e.ExtraAttrs))
	subChanged := false
	for _, sub := range e.ExtraAttrs {
		if !IsValidGMEquipPropEnum(sub.PropEnum) || usedSubs[sub.PropEnum] {
			subChanged = true
			reasons = appendUniqueReason(reasons, "sub_deduped")
			continue
		}
		if len(cleanSubs) >= game.MaxSubAttrHardCap {
			subChanged = true
			reasons = appendUniqueReason(reasons, "sub_truncated")
			break
		}
		usedSubs[sub.PropEnum] = true

		origVal := sub.Value
		if subCap, ok := cfg.CanonicalSubAttrMax(sub.PropEnum); ok && sub.Value > subCap {
			sub.Value = subCap
			subChanged = true
			reasons = appendUniqueReason(reasons, "sub_clamped")
		}
		if sub.Value <= 0 {
			sub.Value = 1
			subChanged = true
			reasons = appendUniqueReason(reasons, "sub_clamped")
		}

		pidEnum, hasPID := cfg.SubAttrPropEnum(sub.PropID)
		needPIDRemap := sub.PropID <= 0 || !hasPID || pidEnum != sub.PropEnum || !cfg.IsStrictLegalSubAttrPropID(sub.PropID)
		if needPIDRemap {
			newPID, newTier := resolveStrictLegalSubAttrPropAndTier(cfg, sub.PropEnum, sub.Value, sub.Intensify)
			if newPID != sub.PropID || newTier != sub.Intensify {
				sub.PropID = newPID
				sub.Intensify = newTier
				subChanged = true
			}
			reasons = appendUniqueReason(reasons, "sub_propid_remapped")
		} else {
			tierOK := sub.Intensify >= game.SubAttrTierMin && sub.Intensify <= game.SubAttrTierMax
			if tierOK {
				minV, maxV, rangeOK := cfg.GetSubAttrRange(sub.PropID, sub.Intensify)
				tierOK = rangeOK && sub.Value >= minV && sub.Value <= maxV
			}
			if !tierOK || sub.Value != origVal {
				// Keep existing PropID if another tier covers sub.Value; otherwise remap to canonical row.
				matchedTier := int32(0)
				if sub.Intensify >= game.SubAttrTierMin && sub.Intensify <= game.SubAttrTierMax {
					if minV, maxV, ok := cfg.GetSubAttrRange(sub.PropID, sub.Intensify); ok && sub.Value >= minV && sub.Value <= maxV {
						matchedTier = sub.Intensify
					}
				}
				if matchedTier == 0 {
					for tier := game.SubAttrTierMax; tier >= game.SubAttrTierMin; tier-- {
						if minV, maxV, ok := cfg.GetSubAttrRange(sub.PropID, tier); ok && sub.Value >= minV && sub.Value <= maxV {
							matchedTier = tier
							break
						}
					}
				}
				if matchedTier > 0 {
					if matchedTier != sub.Intensify {
						sub.Intensify = matchedTier
						subChanged = true
					}
				} else {
					newPID, newTier := resolveStrictLegalSubAttrPropAndTier(cfg, sub.PropEnum, sub.Value, sub.Intensify)
					if newPID != sub.PropID || newTier != sub.Intensify {
						sub.PropID = newPID
						sub.Intensify = newTier
						subChanged = true
					}
				}
			}
		}

		wantNo := int32(len(cleanSubs) + 1)
		if sub.No != wantNo {
			sub.No = wantNo
			subChanged = true
		}
		cleanSubs = append(cleanSubs, sub)
	}
	if subChanged {
		e.ExtraAttrs = cleanSubs
		changed = true
	}

	// Sanitize main attribute.
	unlockLevels := game.SubAttrUnlockLevelsOf()
	if e.MainAttrs == nil || e.MainAttrs.PropEnum <= 0 || !IsValidGMEquipPropEnum(e.MainAttrs.PropEnum) {
		slot := int32(0)
		if def != nil {
			slot = def.Type
		}
		newProp := strictLegalReplacementMainProp(slot, usedSubs)
		capVal, _ := strictLegalMainAttrCap(targetStar, newProp, e.Enhanced)
		if capVal <= 0 {
			capVal = 1
		}
		e.MainAttrs = &model.EquipSubAttr{
			PropEnum:  newProp,
			Intensify: game.MainAttrIntensifyTier(e.Enhanced, unlockLevels),
			Value:     capVal,
		}
		changed = true
		reasons = appendUniqueReason(reasons, "main_missing")
	} else if def != nil && !isStrictLegalMainAttrForSlot(def, cfg, e.MainAttrs.PropEnum) {
		newProp := strictLegalReplacementMainProp(def.Type, usedSubs)
		capVal, _ := strictLegalMainAttrCap(targetStar, newProp, e.Enhanced)
		if capVal <= 0 {
			capVal = 1
		}
		e.MainAttrs.PropEnum = newProp
		e.MainAttrs.Value = capVal
		e.MainAttrs.Intensify = game.MainAttrIntensifyTier(e.Enhanced, unlockLevels)
		changed = true
		reasons = appendUniqueReason(reasons, "illegal_slot_main")
	} else if capVal, ok := strictLegalMainAttrCap(targetStar, e.MainAttrs.PropEnum, e.Enhanced); ok {
		if e.MainAttrs.Value > capVal {
			e.MainAttrs.Value = capVal
			e.MainAttrs.Intensify = game.MainAttrIntensifyTier(e.Enhanced, unlockLevels)
			changed = true
			reasons = appendUniqueReason(reasons, "main_clamped")
		} else if e.MainAttrs.Value <= 0 && capVal > 0 {
			e.MainAttrs.Value = capVal
			changed = true
			reasons = appendUniqueReason(reasons, "main_clamped")
		}
	}

	// Remove any sub-attribute colliding with main attribute.
	if e.MainAttrs != nil && e.MainAttrs.PropEnum > 0 && len(e.ExtraAttrs) > 0 {
		filtered := make([]model.EquipSubAttr, 0, len(e.ExtraAttrs))
		collided := false
		for _, sub := range e.ExtraAttrs {
			if sub.PropEnum == e.MainAttrs.PropEnum {
				collided = true
				continue
			}
			sub.No = int32(len(filtered) + 1)
			filtered = append(filtered, sub)
		}
		if collided {
			e.ExtraAttrs = filtered
			changed = true
			reasons = appendUniqueReason(reasons, "sub_collides_main")
		}
	}

	return changed, reasons
}

// EnsureEquipsStrictLegal scans all loaded player equips (and pending remould equip)
// when AGF_STRICT_LEGAL_EQUIP is enabled, clamping/converting any illegal gear back
// to legal 6★ bounds, marking modified shards dirty, and scheduling persistence.
func (s *Store) EnsureEquipsStrictLegal(cfg *config.ConfigManager) (fixedEquips, fixedPlayers int) {
	if s == nil || !config.StrictLegalEquipEnabled() {
		return 0, 0
	}
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	if cfg == nil || !cfg.IsLoaded() {
		return 0, 0
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	uidSet := make(map[int32]struct{}, len(s.playerEquips)+len(s.players))
	for uid := range s.playerEquips {
		uidSet[uid] = struct{}{}
	}
	for uid := range s.players {
		uidSet[uid] = struct{}{}
	}
	uids := make([]int32, 0, len(uidSet))
	for uid := range uidSet {
		uids = append(uids, uid)
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })

	for _, uid := range uids {
		uidFixed := 0
		for _, eq := range s.playerEquips[uid] {
			if eq == nil {
				continue
			}
			if changed, _ := SanitizeEquipStrictLegal(eq, cfg); changed {
				eq.UpdateTime = s.NextEquipUpdateTime()
				uidFixed++
			}
		}
		if p := s.players[uid]; p != nil && p.PendingRemouldEquip != nil {
			if changed, _ := SanitizeEquipStrictLegal(p.PendingRemouldEquip, cfg); changed {
				p.PendingRemouldEquip.UpdateTime = s.NextEquipUpdateTime()
				uidFixed++
			}
		}
		if uidFixed > 0 {
			fixedPlayers++
			fixedEquips += uidFixed
			s.markPlayerDirtyLocked(uid)
			log.Printf("[STORE] 严格合法装备校准 uid=%d: 修正 %d 件装备", uid, uidFixed)
		}
	}

	if fixedEquips > 0 {
		s.saveDirtyLocked()
	}
	return fixedEquips, fixedPlayers
}

func summarizeSanitizeReasons(counts map[string]int) string {
	if len(counts) == 0 {
		return "合法性校准"
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := ""
	for i, k := range keys {
		if i > 0 {
			out += ", "
		}
		out += fmt.Sprintf("%s×%d", k, counts[k])
	}
	return out
}
