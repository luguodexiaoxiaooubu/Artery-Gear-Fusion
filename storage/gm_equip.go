package storage

import (
	"fmt"
	mathrand "math/rand"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"server/config"
	"server/game"
	"server/model"
)

const (
	GMCustomEquipMaxLevel    int32 = 15
	GMCustomEquipMaxSubAttrs int32 = 4
	GMCustomEquipMaxCount    int32 = 20
	GMCustomEquipMaxAttrVal  int32 = 10_000_000
	gmEquipCanonicalMinID    int32 = config.CanonicalSubAttrMinID
	gmEquipCanonicalMaxID    int32 = config.CanonicalSubAttrMaxID
)

// GMCustomEquipSubAttr describes one custom sub-attribute in a GM equip grant.
type GMCustomEquipSubAttr struct {
	PropEnum  int32  `json:"propEnum"`
	PropType  string `json:"propType,omitempty"`
	Value     int32  `json:"value"`
	Intensify int32  `json:"intensify,omitempty"`
}

// GMCustomEquipGrantRequest holds validated parameters for granting custom equips.
type GMCustomEquipGrantRequest struct {
	UID           int32                  `json:"uid"`
	TableID       int32                  `json:"tableId"`
	SuitID        int32                  `json:"suitId,omitempty"`
	Level         int32                  `json:"level"`
	MainAttrType  int32                  `json:"mainAttrType,omitempty"`
	MainAttrValue int32                  `json:"mainAttrValue,omitempty"`
	SubAttrCount  int32                  `json:"subAttrCount"`
	SubAttrs      []GMCustomEquipSubAttr `json:"subAttrs,omitempty"`
	Count         int32                  `json:"count"`
	Locked        bool                   `json:"locked"`
	Reason        string                 `json:"reason"`
	RequestID     string                 `json:"requestId"`
}

// GMGrantedEquipSummary summarizes one newly minted custom equip instance.
type GMGrantedEquipSummary struct {
	EquipUID      int32                  `json:"equipUid"`
	TableID       int32                  `json:"tableId"`
	SuitID        int32                  `json:"suitId"`
	Level         int32                  `json:"level"`
	Quality       int32                  `json:"quality"`
	ExtraQuality  int32                  `json:"extraQuality"`
	Locked        bool                   `json:"locked"`
	MainAttrType  int32                  `json:"mainAttrType"`
	MainAttrValue int32                  `json:"mainAttrValue"`
	SubAttrs      []GMCustomEquipSubAttr `json:"subAttrs"`
}

// GMCustomEquipGrantResult is returned by GrantGMCustomEquips.
type GMCustomEquipGrantResult struct {
	Equips []GMGrantedEquipSummary `json:"equips"`
}

type gmEquipReceiptKey struct {
	store *Store
	key   string
}

var (
	gmEquipReceiptMu    sync.Mutex
	gmEquipReceiptCache = make(map[gmEquipReceiptKey]GMCustomEquipGrantResult)
	gmEquipReceiptOrder []gmEquipReceiptKey
)

var gmValidEquipPropEnums = map[int32]bool{
	1:  true, // atk
	2:  true, // def
	3:  true, // hp
	4:  true, // spd
	5:  true, // crit
	6:  true, // cMul
	7:  true, // acc
	8:  true, // res
	14: true, // atkVary
	15: true, // defVary
	16: true, // hpVary
}

// IsValidGMEquipPropEnum reports whether propEnum is a supported equip attribute enum.
func IsValidGMEquipPropEnum(propEnum int32) bool {
	return gmValidEquipPropEnums[propEnum]
}

// GMEquipPropEnums returns all supported equip attribute enums in display order.
func GMEquipPropEnums() []int32 {
	return []int32{1, 2, 3, 4, 5, 6, 7, 8, 14, 15, 16}
}

// GrantGMCustomEquips validates, mints, persists, and bumps the GM reward sync
// revision for count custom equipment instances on uid.
func (s *Store) GrantGMCustomEquips(
	req GMCustomEquipGrantRequest,
	cfg *config.ConfigManager,
) (GMCustomEquipGrantResult, bool, error) {
	var empty GMCustomEquipGrantResult
	if s == nil {
		return empty, false, ErrGMInvalidMutation
	}
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	if cfg == nil || !cfg.IsLoaded() {
		return empty, false, fmt.Errorf("%w：装备配置尚未加载", ErrGMInvalidMutation)
	}

	normalized, def, err := normalizeGMCustomEquipRequest(req, cfg)
	if err != nil {
		return empty, false, err
	}

	fingerprint := gmCustomEquipFingerprint(normalized)
	receiptKey := "equip:" + normalized.RequestID

	s.gmMu.Lock()
	defer s.gmMu.Unlock()

	if receipt, ok, err := s.lookupGMReceiptLocked(receiptKey, fingerprint); err != nil {
		return empty, false, err
	} else if ok {
		if cached, found := lookupGMEquipReceiptCache(s, receiptKey); found {
			return cached, true, nil
		}
		return gmEquipResultFromReceipt(receipt, normalized), true, nil
	}

	// Build equip template specs before taking s.mu so invalid sub-attr/main-attr
	// config issues never mutate player state.
	type resolvedSubAttr struct {
		propEnum  int32
		propID    int32
		intensify int32
		value     int32
	}

	var mainProp, mainValue int32
	_, _, hasConfigFixedMain := cfg.ResolveEquipMainAttr(normalized.TableID, nil)
	fixedMain := normalized.MainAttrType > 0 || !game.IsRandomMainAttrSlot(def.Type) || hasConfigFixedMain
	if fixedMain {
		mainProp, mainValue, err = resolveGMMainAttr(normalized, def, cfg, nil)
		if err != nil {
			return empty, false, err
		}
		if config.StrictLegalEquipEnabled() {
			if !isStrictLegalMainAttrForSlot(def, cfg, mainProp) {
				return empty, false, fmt.Errorf("%w：严格模式下部位 %d 不允许主属性 %s", ErrGMInvalidItem, def.Type, config.PropEnumName(mainProp))
			}
			if capVal, capOK := strictLegalMainAttrCap(def.Star, mainProp, normalized.Level); !capOK || mainValue > capVal {
				return empty, false, fmt.Errorf("%w：严格模式下主属性 %s 数值 %d 超过 %d★+%d 上限 %d", ErrGMInvalidItem, config.PropEnumName(mainProp), mainValue, def.Star, normalized.Level, capVal)
			}
		}
	}

	// If SubAttrs were explicitly provided, validate uniqueness & collision against fixedMain now.
	var resolvedSubs []resolvedSubAttr
	if len(normalized.SubAttrs) > 0 {
		resolvedSubs = make([]resolvedSubAttr, 0, len(normalized.SubAttrs))
		seenSub := make(map[int32]bool, len(normalized.SubAttrs))
		for i, sub := range normalized.SubAttrs {
			if seenSub[sub.PropEnum] {
				return empty, false, fmt.Errorf("%w：副属性 %s 重复", ErrGMInvalidItem, config.PropEnumName(sub.PropEnum))
			}
			if fixedMain && sub.PropEnum == mainProp {
				return empty, false, fmt.Errorf("%w：第 %d 条副属性（%s）不能与主属性重复", ErrGMInvalidItem, i+1, config.PropEnumName(sub.PropEnum))
			}
			seenSub[sub.PropEnum] = true
			propID, intensify := resolveGMSubAttrPropAndTier(cfg, sub.PropEnum, sub.Value, sub.Intensify)
			resolvedSubs = append(resolvedSubs, resolvedSubAttr{
				propEnum:  sub.PropEnum,
				propID:    propID,
				intensify: intensify,
				value:     sub.Value,
			})
		}
	}

	s.mu.Lock()
	if s.players[normalized.UID] == nil {
		s.mu.Unlock()
		return empty, false, ErrGMPlayerNotFound
	}

	var maxID int32 = 70000000
	for _, cur := range s.playerEquips[normalized.UID] {
		if cur != nil && cur.ID > maxID {
			maxID = cur.ID
		}
	}

	extraQuality := def.Star
	if extraQuality <= 0 {
		extraQuality = 1
	}
	quality := def.Quality
	if quality <= 0 {
		quality = 1
	}
	mainTier := game.MainAttrIntensifyTier(normalized.Level, game.SubAttrUnlockLevelsOf())
	nowUnix := int32(time.Now().Unix())
	if s.playerEquips == nil {
		s.playerEquips = make(map[int32][]*model.PlayerEquip)
	}

	minted := make([]*model.PlayerEquip, 0, normalized.Count)
	summaries := make([]GMGrantedEquipSummary, 0, normalized.Count)
	entities := make([]GMRewardEntity, 0, normalized.Count)

	for i := int32(0); i < normalized.Count; i++ {
		curMainProp, curMainVal := mainProp, mainValue
		if !fixedMain {
			usedBySub := make(map[int32]bool, len(resolvedSubs))
			for _, sub := range resolvedSubs {
				usedBySub[sub.propEnum] = true
			}
			curMainProp, curMainVal, err = resolveGMMainAttr(normalized, def, cfg, usedBySub)
			if err != nil {
				s.mu.Unlock()
				return empty, false, err
			}
			if config.StrictLegalEquipEnabled() {
				if !isStrictLegalMainAttrForSlot(def, cfg, curMainProp) {
					s.mu.Unlock()
					return empty, false, fmt.Errorf("%w：严格模式下部位 %d 不允许主属性 %s", ErrGMInvalidItem, def.Type, config.PropEnumName(curMainProp))
				}
				if capVal, capOK := strictLegalMainAttrCap(def.Star, curMainProp, normalized.Level); !capOK || curMainVal > capVal {
					s.mu.Unlock()
					return empty, false, fmt.Errorf("%w：严格模式下主属性 %s 数值 %d 超过 %d★+%d 上限 %d", ErrGMInvalidItem, config.PropEnumName(curMainProp), curMainVal, def.Star, normalized.Level, capVal)
				}
			}
		}

		var extraAttrs []model.EquipSubAttr
		var summarySubs []GMCustomEquipSubAttr
		if len(resolvedSubs) > 0 {
			extraAttrs = make([]model.EquipSubAttr, 0, len(resolvedSubs))
			summarySubs = make([]GMCustomEquipSubAttr, 0, len(resolvedSubs))
			for idx, sub := range resolvedSubs {
				extraAttrs = append(extraAttrs, model.EquipSubAttr{
					PropEnum:  sub.propEnum,
					PropID:    sub.propID,
					Intensify: sub.intensify,
					Value:     sub.value,
					No:        int32(idx + 1),
					Lock:      false,
				})
				summarySubs = append(summarySubs, GMCustomEquipSubAttr{
					PropEnum:  sub.propEnum,
					PropType:  config.PropEnumName(sub.propEnum),
					Value:     sub.value,
					Intensify: sub.intensify,
				})
			}
		} else if normalized.SubAttrCount > 0 {
			genSubs := rollGMHighSubAttrs(cfg, normalized.SubAttrCount, curMainProp)
			extraAttrs = make([]model.EquipSubAttr, 0, len(genSubs))
			summarySubs = make([]GMCustomEquipSubAttr, 0, len(genSubs))
			for idx, sub := range genSubs {
				extraAttrs = append(extraAttrs, model.EquipSubAttr{
					PropEnum:  sub.propEnum,
					PropID:    sub.propID,
					Intensify: sub.intensify,
					Value:     sub.value,
					No:        int32(idx + 1),
					Lock:      false,
				})
				summarySubs = append(summarySubs, GMCustomEquipSubAttr{
					PropEnum:  sub.propEnum,
					PropType:  config.PropEnumName(sub.propEnum),
					Value:     sub.value,
					Intensify: sub.intensify,
				})
			}
		} else {
			summarySubs = []GMCustomEquipSubAttr{}
		}

		maxID++
		equip := &model.PlayerEquip{
			ID:           maxID,
			TableID:      normalized.TableID,
			AgID:         0,
			Enhanced:     normalized.Level,
			Exp:          0,
			SuitID:       normalized.SuitID,
			Quality:      quality,
			ExtraQuality: extraQuality,
			Time:         nowUnix,
			UpdateTime:   s.NextEquipUpdateTime(),
			IsLock:       normalized.Locked,
			MainAttrs: &model.EquipSubAttr{
				PropEnum:  curMainProp,
				Intensify: mainTier,
				Value:     curMainVal,
			},
			ExtraAttrs: extraAttrs,
		}
		s.playerEquips[normalized.UID] = append(s.playerEquips[normalized.UID], equip)
		minted = append(minted, equip)

		summaries = append(summaries, GMGrantedEquipSummary{
			EquipUID:      equip.ID,
			TableID:       equip.TableID,
			SuitID:        equip.SuitID,
			Level:         equip.Enhanced,
			Quality:       equip.Quality,
			ExtraQuality:  equip.ExtraQuality,
			Locked:        equip.IsLock,
			MainAttrType:  curMainProp,
			MainAttrValue: curMainVal,
			SubAttrs:      summarySubs,
		})
		entities = append(entities, GMRewardEntity{
			Kind:       GMRewardKindEquip,
			GUID:       equip.ID,
			TemplateID: equip.TableID,
		})
	}
	s.savePlayerLocked(normalized.UID)
	s.mu.Unlock()

	revision := s.incrementGMRewardRevisionLocked(normalized.UID)
	result := GMCustomEquipGrantResult{Equips: summaries}
	storeGMEquipReceiptCache(s, receiptKey, cloneGMCustomEquipGrantResult(result))
	s.rememberGMReceiptLocked(receiptKey, gmReceipt{
		Kind:        "equip",
		Fingerprint: fingerprint,
		Grant: GMRewardResult{
			Rewards:  []GMReward{{ID: normalized.TableID, Count: normalized.Count}},
			Entities: entities,
		},
		UID:       normalized.UID,
		Revision:  revision,
		CreatedAt: time.Now(),
	})
	_ = minted
	return cloneGMCustomEquipGrantResult(result), false, nil
}

func normalizeGMCustomEquipRequest(
	req GMCustomEquipGrantRequest,
	cfg *config.ConfigManager,
) (GMCustomEquipGrantRequest, *config.EquipConfig, error) {
	if req.UID <= 0 {
		return req, nil, fmt.Errorf("%w：玩家 UID 无效", ErrGMInvalidMutation)
	}
	req.Reason = strings.TrimSpace(req.Reason)
	req.RequestID = strings.TrimSpace(req.RequestID)
	if req.Reason == "" || req.RequestID == "" {
		return req, nil, fmt.Errorf("%w：reason 和 requestId 不能为空", ErrGMInvalidMutation)
	}
	if req.TableID <= 0 {
		return req, nil, fmt.Errorf("%w：装备模板 tableId 必须大于 0", ErrGMInvalidItem)
	}
	def, ok := cfg.GetEquip(req.TableID)
	if !ok || def == nil {
		return req, nil, fmt.Errorf("%w：装备模板 %d 不在 EquiplistData_Xls", ErrGMUnknownReward, req.TableID)
	}
	strictLegal := config.StrictLegalEquipEnabled()
	if strictLegal && (def.Star <= 0 || def.Star > config.StrictLegalMaxEquipStar) {
		return req, nil, fmt.Errorf("%w：严格模式仅允许 1..%d★ 装备，模板 %d 为 %d★", ErrGMInvalidItem, config.StrictLegalMaxEquipStar, req.TableID, def.Star)
	}
	if len(def.SuitID) == 0 {
		return req, nil, fmt.Errorf("%w：装备 %d 没有可用套装", ErrGMUnknownReward, req.TableID)
	}

	suitID := req.SuitID
	if suitID == 0 {
		if resolved := cfg.ResolveEquipSuitID(req.TableID); resolved > 0 {
			for _, candidate := range def.SuitID {
				if candidate == resolved {
					if _, _, showOK := cfg.ResolveEquipSuitShow(req.TableID, resolved); showOK {
						suitID = resolved
					}
					break
				}
			}
		}
		if suitID == 0 {
			for _, candidate := range def.SuitID {
				if _, _, showOK := cfg.ResolveEquipSuitShow(req.TableID, candidate); showOK {
					suitID = candidate
					break
				}
			}
		}
		if suitID == 0 {
			return req, nil, fmt.Errorf("%w：装备模板 %d 没有具备有效展示信息的套装", ErrGMUnknownReward, req.TableID)
		}
	} else {
		inTemplate := false
		for _, candidate := range def.SuitID {
			if candidate == suitID {
				inTemplate = true
				break
			}
		}
		if !inTemplate {
			return req, nil, fmt.Errorf("%w：套装 %d 不属于装备 %d 的合法套装列表", ErrGMInvalidItem, suitID, req.TableID)
		}
	}
	if _, ok := cfg.GetEquipSuit(suitID); !ok {
		return req, nil, fmt.Errorf("%w：套装 %d 不在 EquipsuitData_Xls", ErrGMUnknownReward, suitID)
	}
	if _, _, ok := cfg.ResolveEquipSuitShow(req.TableID, suitID); !ok {
		return req, nil, fmt.Errorf("%w：装备模板 %d（套装 %d）的 suitShowId 缺失或指向未解析占位", ErrGMUnknownReward, req.TableID, suitID)
	}
	req.SuitID = suitID

	if req.Level < 0 || req.Level > GMCustomEquipMaxLevel {
		return req, nil, fmt.Errorf("%w：强化等级必须在 0..%d 之间", ErrGMInvalidMutation, GMCustomEquipMaxLevel)
	}
	if req.Count < 1 || req.Count > GMCustomEquipMaxCount {
		return req, nil, fmt.Errorf("%w：发放数量必须在 1..%d 之间", ErrGMInvalidMutation, GMCustomEquipMaxCount)
	}
	if req.MainAttrType < 0 {
		return req, nil, fmt.Errorf("%w：主属性类型无效", ErrGMInvalidItem)
	}
	if req.MainAttrType > 0 && !IsValidGMEquipPropEnum(req.MainAttrType) {
		return req, nil, fmt.Errorf("%w：不支持的主属性类型 %d", ErrGMInvalidItem, req.MainAttrType)
	}
	if req.MainAttrValue < 0 || req.MainAttrValue > GMCustomEquipMaxAttrVal {
		return req, nil, fmt.Errorf("%w：主属性数值必须在 1..%d 之间", ErrGMInvalidItem, GMCustomEquipMaxAttrVal)
	}
	if req.MainAttrType == 0 && req.MainAttrValue > 0 {
		return req, nil, fmt.Errorf("%w：指定自定义主属性数值时必须同时选择主属性类型", ErrGMInvalidItem)
	}
	if strictLegal && req.MainAttrType > 0 {
		if !isStrictLegalMainAttrForSlot(def, cfg, req.MainAttrType) {
			return req, nil, fmt.Errorf("%w：严格模式下部位 %d 不允许主属性 %s", ErrGMInvalidItem, def.Type, config.PropEnumName(req.MainAttrType))
		}
		if req.MainAttrValue > 0 {
			if capVal, capOK := strictLegalMainAttrCap(def.Star, req.MainAttrType, req.Level); !capOK || req.MainAttrValue > capVal {
				return req, nil, fmt.Errorf("%w：严格模式下主属性 %s 数值 %d 超过 %d★+%d 上限 %d", ErrGMInvalidItem, config.PropEnumName(req.MainAttrType), req.MainAttrValue, def.Star, req.Level, capVal)
			}
		}
	}

	if req.SubAttrCount < 0 || req.SubAttrCount > GMCustomEquipMaxSubAttrs {
		return req, nil, fmt.Errorf("%w：副词条数量必须在 0..%d 之间", ErrGMInvalidMutation, GMCustomEquipMaxSubAttrs)
	}
	if len(req.SubAttrs) > int(GMCustomEquipMaxSubAttrs) {
		return req, nil, fmt.Errorf("%w：副词条数量不得超过 %d 条", ErrGMInvalidMutation, GMCustomEquipMaxSubAttrs)
	}
	if len(req.SubAttrs) > 0 && len(req.SubAttrs) != int(req.SubAttrCount) {
		return req, nil, fmt.Errorf("%w：subAttrCount=%d 与 subAttrs 条数(%d)不一致", ErrGMInvalidMutation, req.SubAttrCount, len(req.SubAttrs))
	}

	cleanedSubs := make([]GMCustomEquipSubAttr, 0, len(req.SubAttrs))
	for i, sub := range req.SubAttrs {
		if !IsValidGMEquipPropEnum(sub.PropEnum) {
			return req, nil, fmt.Errorf("%w：第 %d 条副属性类型 %d 非法", ErrGMInvalidItem, i+1, sub.PropEnum)
		}
		if sub.Value <= 0 || sub.Value > GMCustomEquipMaxAttrVal {
			return req, nil, fmt.Errorf("%w：第 %d 条副属性数值必须在 1..%d 之间", ErrGMInvalidItem, i+1, GMCustomEquipMaxAttrVal)
		}
		if sub.Intensify != 0 && (sub.Intensify < game.SubAttrTierMin || sub.Intensify > game.SubAttrTierMax) {
			return req, nil, fmt.Errorf("%w：第 %d 条副属性档位必须在 2..5 之间", ErrGMInvalidItem, i+1)
		}
		if strictLegal {
			if subCap, capOK := cfg.CanonicalSubAttrMax(sub.PropEnum); !capOK || sub.Value > subCap {
				return req, nil, fmt.Errorf("%w：严格模式下第 %d 条副属性（%s）数值 %d 超过 6★ 正规上限 %d", ErrGMInvalidItem, i+1, config.PropEnumName(sub.PropEnum), sub.Value, subCap)
			}
		}
		cleanedSubs = append(cleanedSubs, GMCustomEquipSubAttr{
			PropEnum:  sub.PropEnum,
			PropType:  config.PropEnumName(sub.PropEnum),
			Value:     sub.Value,
			Intensify: sub.Intensify,
		})
	}
	req.SubAttrs = cleanedSubs
	return req, def, nil
}

// resolveGMMainAttr computes the authoritative main attribute (propEnum, wireValue)
// for a GM custom equip grant.
func resolveGMMainAttr(
	req GMCustomEquipGrantRequest,
	def *config.EquipConfig,
	cfg *config.ConfigManager,
	avoidEnums map[int32]bool,
) (int32, int32, error) {
	propEnum := req.MainAttrType
	if propEnum == 0 {
		if resolvedProp, resolvedVal, ok := cfg.ResolveEquipMainAttr(req.TableID, nil); ok && resolvedProp > 0 && resolvedVal > 0 {
			propEnum = resolvedProp
			if req.MainAttrValue == 0 {
				if def.Star > 6 || !matchesStandardL0MainAttr(def.Star, propEnum, resolvedVal) {
					return propEnum, scaleBaseMainAttrGrowth(resolvedVal, req.Level), nil
				}
			}
		} else if game.IsRandomMainAttrSlot(def.Type) {
			pool := game.RandomMainAttrCandidatesForSlot(def.Type)
			filtered := make([]int32, 0, len(pool))
			for _, candidate := range pool {
				if !avoidEnums[candidate] {
					filtered = append(filtered, candidate)
				}
			}
			if len(filtered) > 0 {
				propEnum = filtered[mathrand.Intn(len(filtered))]
			} else if len(pool) > 0 {
				propEnum = pool[mathrand.Intn(len(pool))]
			} else {
				rolledEnum, rolledVal, ok := game.RollRandomMainAttr(def.Type, def.Star)
				if !ok || rolledEnum <= 0 || rolledVal <= 0 {
					return 0, 0, fmt.Errorf("%w：无法为装备 %d 生成随机主属性", ErrGMInvalidItem, req.TableID)
				}
				propEnum = rolledEnum
			}
		} else {
			return 0, 0, fmt.Errorf("%w：无法从配表解析装备 %d 的主属性", ErrGMInvalidItem, req.TableID)
		}
	}

	if req.MainAttrValue > 0 {
		return propEnum, req.MainAttrValue, nil
	}

	// Auto-compute value for (star, propEnum, level).
	if resolvedProp, resolvedVal, ok := cfg.ResolveEquipMainAttr(req.TableID, nil); ok && resolvedProp == propEnum && resolvedVal > 0 {
		if def.Star > 6 || !matchesStandardL0MainAttr(def.Star, propEnum, resolvedVal) {
			return propEnum, scaleBaseMainAttrGrowth(resolvedVal, req.Level), nil
		}
	}

	if val, ok := game.MainAttrGrowthValue(def.Star, propEnum, req.Level); ok && val > 0 {
		return propEnum, val, nil
	}
	return 0, 0, fmt.Errorf("%w：无法计算装备 %d 主属性 %d 等级 %d 的成长数值", ErrGMInvalidItem, req.TableID, propEnum, req.Level)
}

func matchesStandardL0MainAttr(star, propEnum, resolvedVal int32) bool {
	stdVal, ok := game.MainAttrGrowthValue(star, propEnum, 0)
	return ok && stdVal == resolvedVal
}

func scaleBaseMainAttrGrowth(base, level int32) int32 {
	if level <= 0 {
		return base
	}
	if level >= game.MainAttrMaxLevel {
		return base * 5
	}
	return base * (4 + level) / 4
}

type gmSubAttrRowMatch struct {
	propID    int32
	intensify int32
}

// resolveGMSubAttrPropAndTier finds a valid EquipextrapropData_Xls row ID and
// intensify tier (2..5) matching (propEnum, value). Canonical playable 6★ rows
// (50000408..50000418) and playable rows are preferred over special
// developer/NPC rows so client tooltips and workshop bounds stay authentic.
func resolveGMSubAttrPropAndTier(cfg *config.ConfigManager, propEnum, value, desiredTier int32) (int32, int32) {
	props := cfg.GetEquipExtraProps()
	if len(props) == 0 {
		tier := desiredTier
		if tier < game.SubAttrTierMin || tier > game.SubAttrTierMax {
			tier = game.SubAttrTierMax
		}
		return 0, tier
	}

	ids := make([]int32, 0, len(props))
	canonicalID := int32(0)
	fallbackID := int32(0)
	for id, row := range props {
		if row == nil || config.PropStringEnum[row.Prop] != propEnum {
			continue
		}
		ids = append(ids, id)
		if id >= gmEquipCanonicalMinID && id <= gmEquipCanonicalMaxID {
			canonicalID = id
		}
		if fallbackID == 0 || id < fallbackID {
			fallbackID = id
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	if canonicalID == 0 {
		canonicalID = fallbackID
	}

	matchInSet := func(candidateIDs []int32) (gmSubAttrRowMatch, bool) {
		var best gmSubAttrRowMatch
		found := false
		for _, id := range candidateIDs {
			row := props[id]
			if row == nil {
				continue
			}
			for _, tier := range row.RegionColour {
				if desiredTier != 0 && tier != desiredTier {
					continue
				}
				minV, maxV, ok := cfg.GetSubAttrRange(id, tier)
				if !ok || maxV <= 0 || value < minV || value > maxV {
					continue
				}
				if !found || tier > best.intensify {
					best = gmSubAttrRowMatch{propID: id, intensify: tier}
					found = true
				}
			}
		}
		return best, found
	}

	// 1. Canonical 6★ rows (50000408..50000418)
	if canonicalID >= gmEquipCanonicalMinID && canonicalID <= gmEquipCanonicalMaxID {
		if m, ok := matchInSet([]int32{canonicalID}); ok {
			return m.propID, m.intensify
		}
	}

	// 2. Playable rows: strict mode permits only legal <=6★ rows; non-strict permits all normal >=50000078 rows.
	strictLegal := config.StrictLegalEquipEnabled()
	playable := make([]int32, 0, len(ids))
	special := make([]int32, 0, 16)
	for _, id := range ids {
		if strictLegal {
			if cfg.IsStrictLegalSubAttrPropID(id) {
				playable = append(playable, id)
			}
			continue
		}
		if id >= 50000078 {
			playable = append(playable, id)
		} else {
			special = append(special, id)
		}
	}
	if m, ok := matchInSet(playable); ok {
		return m.propID, m.intensify
	}
	if !strictLegal {
		// 3. Special rows (< 50000078, e.g. high values like 305% crit / 175 spd)
		if m, ok := matchInSet(special); ok {
			return m.propID, m.intensify
		}
	}

	// 4. Value outside every table row (extreme custom GM value): pick canonical row
	// with tier 5 if above range, or tier 2 if below range.
	if desiredTier >= game.SubAttrTierMin && desiredTier <= game.SubAttrTierMax {
		return canonicalID, desiredTier
	}
	if canonicalID > 0 {
		if _, maxV, ok := cfg.GetSubAttrRange(canonicalID, game.SubAttrTierMax); ok && value > maxV {
			return canonicalID, game.SubAttrTierMax
		}
		if minV, _, ok := cfg.GetSubAttrRange(canonicalID, game.SubAttrTierMin); ok && value < minV {
			return canonicalID, game.SubAttrTierMin
		}
	}
	return canonicalID, game.SubAttrTierMax
}

type gmGeneratedSubAttr struct {
	propEnum  int32
	propID    int32
	intensify int32
	value     int32
}

// rollGMHighSubAttrs generates count distinct tier-4/5 high-roll sub-attributes
// excluding mainPropEnum.
func rollGMHighSubAttrs(cfg *config.ConfigManager, count, mainPropEnum int32) []gmGeneratedSubAttr {
	if count <= 0 {
		return nil
	}
	// Priority pool favors high-value combat stats while still randomizing across all 11.
	pool := append([]int32(nil), GMEquipPropEnums()...)
	mathrand.Shuffle(len(pool), func(i, j int) {
		pool[i], pool[j] = pool[j], pool[i]
	})

	out := make([]gmGeneratedSubAttr, 0, count)
	for _, enum := range pool {
		if int32(len(out)) >= count {
			break
		}
		if enum == mainPropEnum {
			continue
		}
		propID := gmCanonicalPropIDForEnum(cfg, enum)
		if propID <= 0 {
			continue
		}
		tier := game.SubAttrTierMax
		if mathrand.Intn(4) == 0 {
			tier = 4
		}
		minV, maxV, ok := cfg.GetSubAttrRange(propID, tier)
		if !ok || maxV <= 0 {
			tier = game.SubAttrTierMax
			minV, maxV, ok = cfg.GetSubAttrRange(propID, tier)
		}
		if !ok || maxV <= 0 {
			continue
		}
		// High roll: upper half of the tier range.
		span := maxV - minV + 1
		lo := minV + span/2
		if lo > maxV {
			lo = minV
		}
		val := lo + int32(mathrand.Intn(int(maxV-lo+1)))
		if enum == 4 {
			// Round speed to clean 0.1 display increments (multiple of 100).
			val = ((val + 50) / 100) * 100
			if val < minV {
				val = minV
			}
			if val > maxV {
				val = maxV
			}
		} else if enum >= 5 {
			// Round percentage attrs to clean 0.1% increments (already x10 scale).
			if val <= 0 {
				val = minV
			}
		}
		out = append(out, gmGeneratedSubAttr{
			propEnum:  enum,
			propID:    propID,
			intensify: tier,
			value:     val,
		})
	}
	return out
}

func gmCanonicalPropIDForEnum(cfg *config.ConfigManager, propEnum int32) int32 {
	if id := cfg.CanonicalSubAttrPropID(propEnum); id > 0 {
		return id
	}
	props := cfg.GetEquipExtraProps()
	var best int32
	for id, row := range props {
		if row == nil || config.PropStringEnum[row.Prop] != propEnum {
			continue
		}
		if id >= gmEquipCanonicalMinID && id <= gmEquipCanonicalMaxID {
			return id
		}
		if best == 0 || id > best {
			best = id
		}
	}
	return best
}

// GMCatalogSubAttrInfo exposes canonical sub-attr tier ranges for the GM UI.
type GMCatalogSubAttrTier struct {
	Intensify int32  `json:"intensify"`
	Label     string `json:"label"`
	Min       int32  `json:"min"`
	Max       int32  `json:"max"`
}

// GMCatalogSubAttrRanges returns canonical tier ranges (2..5) for propEnum.
func GMCatalogSubAttrRanges(cfg *config.ConfigManager, propEnum int32) (canonicalID int32, tiers []GMCatalogSubAttrTier, normalMin int32, normalMax int32) {
	if cfg == nil {
		return 0, nil, 0, 0
	}
	canonicalID = gmCanonicalPropIDForEnum(cfg, propEnum)
	if canonicalID <= 0 {
		return 0, nil, 0, 0
	}
	tierLabels := map[int32]string{2: "绿", 3: "蓝", 4: "紫", 5: "金"}
	tiers = make([]GMCatalogSubAttrTier, 0, 4)
	for tier := game.SubAttrTierMin; tier <= game.SubAttrTierMax; tier++ {
		minV, maxV, ok := cfg.GetSubAttrRange(canonicalID, tier)
		if !ok || maxV <= 0 {
			continue
		}
		if normalMin == 0 || minV < normalMin {
			normalMin = minV
		}
		if maxV > normalMax {
			normalMax = maxV
		}
		tiers = append(tiers, GMCatalogSubAttrTier{
			Intensify: tier,
			Label:     tierLabels[tier],
			Min:       minV,
			Max:       maxV,
		})
	}
	return canonicalID, tiers, normalMin, normalMax
}

func gmCustomEquipFingerprint(req GMCustomEquipGrantRequest) string {
	var b strings.Builder
	for i, s := range req.SubAttrs {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%d:%d:%d", s.PropEnum, s.Value, s.Intensify)
	}
	return gmFingerprint(
		"equip",
		strconv.Itoa(int(req.UID)),
		req.RequestID,
		req.Reason,
		strconv.Itoa(int(req.TableID)),
		strconv.Itoa(int(req.SuitID)),
		strconv.Itoa(int(req.Level)),
		strconv.Itoa(int(req.MainAttrType)),
		strconv.Itoa(int(req.MainAttrValue)),
		strconv.Itoa(int(req.SubAttrCount)),
		b.String(),
		strconv.Itoa(int(req.Count)),
		strconv.FormatBool(req.Locked),
	)
}

func storeGMEquipReceiptCache(s *Store, key string, result GMCustomEquipGrantResult) {
	k := gmEquipReceiptKey{store: s, key: key}
	gmEquipReceiptMu.Lock()
	defer gmEquipReceiptMu.Unlock()
	if _, exists := gmEquipReceiptCache[k]; !exists {
		gmEquipReceiptOrder = append(gmEquipReceiptOrder, k)
		for len(gmEquipReceiptOrder) > gmReceiptLimit {
			oldest := gmEquipReceiptOrder[0]
			gmEquipReceiptOrder = gmEquipReceiptOrder[1:]
			delete(gmEquipReceiptCache, oldest)
		}
	}
	gmEquipReceiptCache[k] = result
}

func lookupGMEquipReceiptCache(s *Store, key string) (GMCustomEquipGrantResult, bool) {
	gmEquipReceiptMu.Lock()
	defer gmEquipReceiptMu.Unlock()
	res, ok := gmEquipReceiptCache[gmEquipReceiptKey{store: s, key: key}]
	if !ok {
		return GMCustomEquipGrantResult{}, false
	}
	return cloneGMCustomEquipGrantResult(res), true
}

func gmEquipResultFromReceipt(receipt gmReceipt, req GMCustomEquipGrantRequest) GMCustomEquipGrantResult {
	equips := make([]GMGrantedEquipSummary, 0, len(receipt.Grant.Entities))
	for _, ent := range receipt.Grant.Entities {
		if ent.Kind != GMRewardKindEquip {
			continue
		}
		equips = append(equips, GMGrantedEquipSummary{
			EquipUID: ent.GUID,
			TableID:  ent.TemplateID,
			SuitID:   req.SuitID,
			Level:    req.Level,
			Locked:   req.Locked,
		})
	}
	return GMCustomEquipGrantResult{Equips: equips}
}

func cloneGMCustomEquipGrantResult(src GMCustomEquipGrantResult) GMCustomEquipGrantResult {
	out := GMCustomEquipGrantResult{
		Equips: make([]GMGrantedEquipSummary, len(src.Equips)),
	}
	for i, eq := range src.Equips {
		cp := eq
		if eq.SubAttrs != nil {
			cp.SubAttrs = append([]GMCustomEquipSubAttr(nil), eq.SubAttrs...)
		} else {
			cp.SubAttrs = []GMCustomEquipSubAttr{}
		}
		out.Equips[i] = cp
	}
	return out
}
