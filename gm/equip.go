package gm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"server/config"
	"server/game"
	"server/skilltext"
	"server/storage"
)

var gmEquipSlotLabelMap = map[int32]string{
	1: "武器系统",
	2: "能源系统",
	3: "防护系统",
	4: "推进系统",
	5: "瞄准元件",
	6: "增幅元件",
}

var gmEquipAttrMetaList = []struct {
	PropEnum  int32
	PropKey   string
	Name      string
	Unit      string
	Scale     int32
	IsPercent bool
	Decimals  int
	MainSlots []int32
}{
	{1, "atk", "攻击", "", 1, false, 0, []int32{1, 4, 5, 6}},
	{2, "def", "防御", "", 1, false, 0, []int32{3, 4, 5, 6}},
	{3, "hp", "生命", "", 1, false, 0, []int32{2, 4, 5, 6}},
	{4, "spd", "速度", "", 1000, false, 1, []int32{4}},
	{5, "crit", "暴击", "%", 10, true, 1, []int32{5}},
	{6, "cMul", "暴伤", "%", 10, true, 1, []int32{5}},
	{7, "acc", "状态命中", "%", 10, true, 1, []int32{6}},
	{8, "res", "状态抵抗", "%", 10, true, 1, []int32{6}},
	{14, "atkVary", "攻击(%)", "%", 10, true, 1, []int32{4, 5, 6}},
	{15, "defVary", "防御(%)", "%", 10, true, 1, []int32{4, 5, 6}},
	{16, "hpVary", "生命(%)", "%", 10, true, 1, []int32{4, 5, 6}},
}

type gmEquipOptionSuit struct {
	ID      int32   `json:"id"`
	Name    string  `json:"name"`
	Desc    string  `json:"desc"`
	BaseNum int32   `json:"baseNum"`
	Num     []int32 `json:"num"`
	Prop    string  `json:"prop"`
	PropVal []int32 `json:"propVal"`
	IconURL string  `json:"iconUrl,omitempty"`
}

type gmEquipOptionAttr struct {
	PropEnum        int32                          `json:"propEnum"`
	PropKey         string                         `json:"propKey"`
	Name            string                         `json:"name"`
	Unit            string                         `json:"unit"`
	Scale           int32                          `json:"scale"`
	IsPercent       bool                           `json:"isPercent"`
	Decimals        int                            `json:"decimals"`
	MainSlots       []int32                        `json:"mainSlots"`
	CanonicalPropID int32                          `json:"canonicalPropId"`
	NormalMin       int32                          `json:"normalMin"`
	NormalMax       int32                          `json:"normalMax"`
	MaxAllowed      int32                          `json:"maxAllowed"`
	Tiers           []storage.GMCatalogSubAttrTier `json:"tiers"`
}

type gmEquipTemplateSuitOption struct {
	SuitID   int32  `json:"suitId"`
	SuitName string `json:"suitName"`
	ShowID   int32  `json:"showId,omitempty"`
	ItemName string `json:"itemName"`
	IconURL  string `json:"iconUrl,omitempty"`
}

type gmEquipTemplateOption struct {
	ID               int32                       `json:"id"`
	Name             string                      `json:"name"`
	BaseName         string                      `json:"baseName"`
	Slot             int32                       `json:"slot"`
	SlotName         string                      `json:"slotName"`
	Star             int32                       `json:"star"`
	Quality          int32                       `json:"quality"`
	QualityName      string                      `json:"qualityName"`
	ExtraMin         int32                       `json:"extraMin"`
	ExtraMax         int32                       `json:"extraMax"`
	SuitIDs          []int32                     `json:"suitIds"`
	SuitOptions      []gmEquipTemplateSuitOption `json:"suitOptions"`
	DefaultMainProp  int32                       `json:"defaultMainProp"`
	DefaultMainValue int32                       `json:"defaultMainValue"`
	IconURL          string                      `json:"iconUrl,omitempty"`
}

type gmEquipOptionsResponse struct {
	Slots              []gmCatalogFacet              `json:"slots"`
	Qualities          []gmCatalogFacet              `json:"qualities"`
	Stars              []int32                       `json:"stars"`
	Suits              []gmEquipOptionSuit           `json:"suits"`
	AttrTypes          []gmEquipOptionAttr           `json:"attrTypes"`
	SlotMainCandidates map[string][]int32            `json:"slotMainCandidates"`
	MainGrowthTable    map[string]map[string][]int32 `json:"mainGrowthTable"`
	UnlockLevels       []int32                       `json:"unlockLevels"`
	MaxLevel           int32                         `json:"maxLevel"`
	MaxCount           int32                         `json:"maxCount"`
	MaxSubAttrCount    int32                         `json:"maxSubAttrCount"`
	StrictLegalEquip   bool                          `json:"strictLegalEquip,omitempty"`
	Templates          []gmEquipTemplateOption       `json:"templates"`
}

type gmFlexPropType int32

func (p *gmFlexPropType) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*p = 0
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var str string
		if err := json.Unmarshal(data, &str); err != nil {
			return err
		}
		str = strings.TrimSpace(str)
		if str == "" {
			*p = 0
			return nil
		}
		if num, err := strconv.ParseInt(str, 10, 32); err == nil {
			*p = gmFlexPropType(num)
			return nil
		}
		if enum, ok := config.PropStringEnum[str]; ok {
			*p = gmFlexPropType(enum)
			return nil
		}
		return fmt.Errorf("unknown propType %q", str)
	}
	var num int32
	if err := json.Unmarshal(data, &num); err != nil {
		return err
	}
	*p = gmFlexPropType(num)
	return nil
}

type gmEquipSubAttrHTTPRequest struct {
	PropType  gmFlexPropType `json:"propType"`
	PropEnum  int32          `json:"propEnum"`
	Value     int32          `json:"value"`
	Intensify int32          `json:"intensify"`
}

type gmEquipGrantHTTPRequest struct {
	UID           int32                       `json:"uid,omitempty"`
	TableID       int32                       `json:"tableId"`
	SuitID        int32                       `json:"suitId"`
	Level         int32                       `json:"level"`
	MainAttrType  gmFlexPropType              `json:"mainAttrType"`
	MainAttrValue int32                       `json:"mainAttrValue"`
	SubAttrCount  int32                       `json:"subAttrCount"`
	SubAttrs      []gmEquipSubAttrHTTPRequest `json:"subAttrs"`
	Count         int32                       `json:"count"`
	Locked        bool                        `json:"locked"`
	Reason        string                      `json:"reason"`
	RequestID     string                      `json:"requestId"`
}

type gmGrantedEquipView struct {
	storage.GMGrantedEquipSummary
	Name     string `json:"name"`
	Slot     int32  `json:"slot"`
	SlotName string `json:"slotName"`
	SuitName string `json:"suitName"`
	IconURL  string `json:"iconUrl,omitempty"`
}

func (s *Server) registerEquip(mux *http.ServeMux) {
	mux.HandleFunc("/api/catalog/equip-options", s.handleCatalogEquipOptions)
	mux.HandleFunc("/api/players/{uid}/equip-grant", s.handleEquipGrant)
}

func gmEquipSlotName(slot int32) string {
	if label, ok := skilltext.I18nText(fmt.Sprintf("equipment_type%d", slot)); ok && label != "" {
		return label
	}
	return gmEquipSlotLabelMap[slot]
}

func gmEquipSuitName(cfg *config.ConfigManager, suitID int32) string {
	if suitID <= 0 {
		return ""
	}
	if name := resolveI18nKeyText(suitID, fmt.Sprintf("Equipsuit_name_%d", suitID), false); name != "" {
		return name
	}
	if cfg != nil {
		if suit, ok := cfg.GetEquipSuit(suitID); ok && suit != nil {
			return sanitizeGMDisplayText(suit.Name, "")
		}
	}
	return ""
}

func isUnknownEquipIconURL(u string) bool {
	return strings.Contains(strings.ToLower(u), "equip_unknown_type")
}

func (s *Server) resolveEquipSuitIconURL(showID int32, show *config.ItemShowConfig, tableID int32) string {
	if showID > 0 {
		if showURL := s.resolveIconURL(showID); showURL != "" && !isUnknownEquipIconURL(showURL) {
			return showURL
		}
		if show != nil && show.Icon != "" {
			if spriteURL := s.resolveSpriteIconURL(show.Icon); spriteURL != "" && !isUnknownEquipIconURL(spriteURL) {
				return spriteURL
			}
		}
		return ""
	}
	if tableURL := s.resolveIconURL(tableID); tableURL != "" && !isUnknownEquipIconURL(tableURL) {
		return tableURL
	}
	return ""
}

func gmResolveEquipItemName(cfg *config.ConfigManager, tableID, showID int32) string {
	if showID > 0 {
		key := fmt.Sprintf("Itemshow_name_%d", showID)
		if name := resolveI18nKeyText(showID, key, false); name != "" {
			return name
		}
		if cfg != nil {
			if show, ok := cfg.GetItemShow(showID); ok && show != nil {
				if name := sanitizeGMDisplayText(show.Name, key); name != "" {
					return name
				}
			}
		}
		return ""
	}
	return resolveGMDisplayName(cfg, tableID)
}

func (s *Server) equipConfig() *config.ConfigManager {
	if s != nil && s.cfg != nil {
		return s.cfg
	}
	return config.GetConfigManager()
}

func (s *Server) handleCatalogEquipOptions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	cfg := s.equipConfig()
	if cfg == nil || !cfg.IsLoaded() {
		writeError(w, http.StatusServiceUnavailable, "装备配置不可用")
		return
	}

	values := r.URL.Query()
	search := strings.ToLower(strings.TrimSpace(values.Get("q")))
	slotFilter, hasSlot, err := parseGMCatalogPositiveInt(values.Get("slot"), "slot")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	starFilter, hasStar, err := parseGMCatalogPositiveInt(values.Get("star"), "star")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	qualityFilter, hasQuality, err := parseGMCatalogPositiveInt(values.Get("quality"), "quality")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	suitFilter, hasSuit, err := parseGMCatalogPositiveInt(values.Get("suit"), "suit")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	equipIDs := cfg.EquipIDs()
	strictLegal := config.StrictLegalEquipEnabled()

	slotCounts := make(map[int32]int)
	qualityCounts := make(map[int32]int)
	starSet := make(map[int32]bool)
	suitSet := make(map[int32]bool)
	templates := make([]gmEquipTemplateOption, 0, len(equipIDs))

	for _, id := range equipIDs {
		def, ok := cfg.GetEquip(id)
		if !ok || def == nil || len(def.SuitID) == 0 {
			continue
		}
		if strictLegal && def.Star > config.StrictLegalMaxEquipStar {
			continue
		}
		slotName := gmEquipSlotName(def.Type)
		suitOptions := make([]gmEquipTemplateSuitOption, 0, len(def.SuitID))
		validSuitIDs := make([]int32, 0, len(def.SuitID))
		for _, suitID := range def.SuitID {
			if _, ok := cfg.GetEquipSuit(suitID); !ok {
				continue
			}
			showID, show, ok := cfg.ResolveEquipSuitShow(id, suitID)
			if !ok {
				continue
			}
			suitSet[suitID] = true
			validSuitIDs = append(validSuitIDs, suitID)
			suitName := gmEquipSuitName(cfg, suitID)
			itemName := gmResolveEquipItemName(cfg, id, showID)
			suitIconURL := s.resolveEquipSuitIconURL(showID, show, id)
			suitOptions = append(suitOptions, gmEquipTemplateSuitOption{
				SuitID:   suitID,
				SuitName: suitName,
				ShowID:   showID,
				ItemName: itemName,
				IconURL:  suitIconURL,
			})
		}
		if len(suitOptions) == 0 {
			continue
		}

		slotCounts[def.Type]++
		if def.Quality > 0 {
			qualityCounts[def.Quality]++
		}
		if def.Star > 0 {
			starSet[def.Star] = true
		}

		if hasSlot && def.Type != slotFilter {
			continue
		}
		if hasStar && def.Star != starFilter {
			continue
		}
		if hasQuality && def.Quality != qualityFilter {
			continue
		}
		if hasSuit {
			matchedSuit := false
			for _, sid := range validSuitIDs {
				if sid == suitFilter {
					matchedSuit = true
					break
				}
			}
			if !matchedSuit {
				continue
			}
		}

		baseName := resolveGMDisplayName(cfg, id)
		displayName := baseName
		if len(suitOptions) == 1 && suitOptions[0].ItemName != "" {
			displayName = suitOptions[0].ItemName
		} else if len(suitOptions) > 1 && (displayName == "" || strings.HasPrefix(displayName, "需要解析")) {
			for _, opt := range suitOptions {
				if opt.ItemName != "" && !strings.HasPrefix(opt.ItemName, "需要解析") {
					displayName = fmt.Sprintf("%s 等%d套装", opt.ItemName, len(suitOptions))
					break
				}
			}
		}

		if search != "" {
			idStr := strconv.FormatInt(int64(id), 10)
			matched := strings.Contains(idStr, search) ||
				strings.Contains(strings.ToLower(displayName), search) ||
				strings.Contains(strings.ToLower(baseName), search)
			if !matched {
				for _, opt := range suitOptions {
					if strings.Contains(strings.ToLower(opt.ItemName), search) ||
						strings.Contains(strings.ToLower(opt.SuitName), search) {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
		}

		extraMin, extraMax := int32(0), int32(0)
		if len(def.ExtraNum) >= 1 {
			extraMin = def.ExtraNum[0]
			extraMax = extraMin
		}
		if len(def.ExtraNum) >= 2 {
			extraMax = def.ExtraNum[1]
		}
		if extraMax > storage.GMCustomEquipMaxSubAttrs {
			extraMax = storage.GMCustomEquipMaxSubAttrs
		}
		if extraMin > extraMax {
			extraMin = extraMax
		}

		defaultMainProp, defaultMainValue := int32(0), int32(0)
		if prop, val, ok := cfg.ResolveEquipMainAttr(id, nil); ok && prop > 0 && val > 0 {
			defaultMainProp = prop
			defaultMainValue = val
		}

		tplIconURL := ""
		for _, opt := range suitOptions {
			if opt.IconURL != "" && !isUnknownEquipIconURL(opt.IconURL) {
				tplIconURL = opt.IconURL
				break
			}
		}
		if tplIconURL == "" {
			if u := s.resolveIconURL(id); u != "" && !isUnknownEquipIconURL(u) {
				tplIconURL = u
			}
		}

		templates = append(templates, gmEquipTemplateOption{
			ID:               id,
			Name:             displayName,
			BaseName:         baseName,
			Slot:             def.Type,
			SlotName:         slotName,
			Star:             def.Star,
			Quality:          def.Quality,
			QualityName:      config.GMRewardQualityName(def.Quality),
			ExtraMin:         extraMin,
			ExtraMax:         extraMax,
			SuitIDs:          validSuitIDs,
			SuitOptions:      suitOptions,
			DefaultMainProp:  defaultMainProp,
			DefaultMainValue: defaultMainValue,
			IconURL:          tplIconURL,
		})
	}

	slots := make([]gmCatalogFacet, 0, 6)
	for slot := int32(1); slot <= 6; slot++ {
		slots = append(slots, gmCatalogFacet{
			ID:    slot,
			Name:  gmEquipSlotName(slot),
			Count: slotCounts[slot],
		})
	}

	qualities := make([]gmCatalogFacet, 0, len(qualityCounts))
	for q := int32(1); q <= 5; q++ {
		if cnt := qualityCounts[q]; cnt > 0 {
			qualities = append(qualities, gmCatalogFacet{
				ID:    q,
				Name:  config.GMRewardQualityName(q),
				Count: cnt,
			})
		}
	}

	stars := make([]int32, 0, len(starSet))
	for st := range starSet {
		stars = append(stars, st)
	}
	sort.Slice(stars, func(i, j int) bool { return stars[i] < stars[j] })

	suitIDs := make([]int32, 0, len(suitSet))
	for sid := range suitSet {
		suitIDs = append(suitIDs, sid)
	}
	sort.Slice(suitIDs, func(i, j int) bool { return suitIDs[i] < suitIDs[j] })

	suits := make([]gmEquipOptionSuit, 0, len(suitIDs))
	for _, sid := range suitIDs {
		row, ok := cfg.GetEquipSuit(sid)
		if !ok || row == nil {
			continue
		}
		suits = append(suits, gmEquipOptionSuit{
			ID:      row.ID,
			Name:    gmEquipSuitName(cfg, sid),
			Desc:    sanitizeGMDisplayText(row.Prop, "") + fmt.Sprintf("%v", row.PropVal),
			BaseNum: row.BaseNum,
			Num:     append([]int32(nil), row.Num...),
			Prop:    row.Prop,
			PropVal: append([]int32(nil), row.PropVal...),
		})
	}
	// Replace suit.Desc with clean in-game description when available.
	enrichEquipSuitDescriptions(suits)
	for i := range suits {
		if iconName := equipSuitIconMap[suits[i].ID]; iconName != "" {
			suits[i].IconURL = s.resolveSpriteIconURL(iconName)
		}
	}

	attrTypes := make([]gmEquipOptionAttr, 0, len(gmEquipAttrMetaList))
	for _, meta := range gmEquipAttrMetaList {
		canonicalID, tiers, normalMin, normalMax := storage.GMCatalogSubAttrRanges(cfg, meta.PropEnum)
		maxAllowed := storage.GMCustomEquipMaxAttrVal
		if strictLegal {
			maxAllowed = normalMax
			if main6, ok := game.MainAttrGrowthValue(config.StrictLegalMaxEquipStar, meta.PropEnum, storage.GMCustomEquipMaxLevel); ok && main6 > maxAllowed {
				maxAllowed = main6
			}
		}
		attrTypes = append(attrTypes, gmEquipOptionAttr{
			PropEnum:        meta.PropEnum,
			PropKey:         meta.PropKey,
			Name:            meta.Name,
			Unit:            meta.Unit,
			Scale:           meta.Scale,
			IsPercent:       meta.IsPercent,
			Decimals:        meta.Decimals,
			MainSlots:       append([]int32(nil), meta.MainSlots...),
			CanonicalPropID: canonicalID,
			NormalMin:       normalMin,
			NormalMax:       normalMax,
			MaxAllowed:      maxAllowed,
			Tiers:           tiers,
		})
	}

	slotMainCandidates := map[string][]int32{
		"1": {1},
		"2": {3},
		"3": {2},
		"4": game.RandomMainAttrCandidatesForSlot(4),
		"5": game.RandomMainAttrCandidatesForSlot(5),
		"6": game.RandomMainAttrCandidatesForSlot(6),
	}

	mainGrowthTable := make(map[string]map[string][]int32, 6)
	for star := int32(1); star <= 6; star++ {
		starKey := strconv.Itoa(int(star))
		byAttr := make(map[string][]int32, len(gmEquipAttrMetaList))
		for _, meta := range gmEquipAttrMetaList {
			levels := make([]int32, storage.GMCustomEquipMaxLevel+1)
			okAll := true
			for lv := int32(0); lv <= storage.GMCustomEquipMaxLevel; lv++ {
				val, ok := game.MainAttrGrowthValue(star, meta.PropEnum, lv)
				if !ok {
					okAll = false
					break
				}
				levels[lv] = val
			}
			if okAll {
				byAttr[strconv.Itoa(int(meta.PropEnum))] = levels
			}
		}
		mainGrowthTable[starKey] = byAttr
	}

	unlockLevels := game.SubAttrUnlockLevelsOf()
	if len(unlockLevels) == 0 {
		unlockLevels = append([]int32(nil), game.MainAttrIntensifyDefaultThresholds...)
	}

	writeJSON(w, http.StatusOK, gmEquipOptionsResponse{
		Slots:              slots,
		Qualities:          qualities,
		Stars:              stars,
		Suits:              suits,
		AttrTypes:          attrTypes,
		SlotMainCandidates: slotMainCandidates,
		MainGrowthTable:    mainGrowthTable,
		UnlockLevels:       unlockLevels,
		MaxLevel:           storage.GMCustomEquipMaxLevel,
		MaxCount:           storage.GMCustomEquipMaxCount,
		MaxSubAttrCount:    storage.GMCustomEquipMaxSubAttrs,
		StrictLegalEquip:   strictLegal,
		Templates:          templates,
	})
}

var (
	equipSuitDescOnce sync.Once
	equipSuitDescMap  map[int32]string
	equipSuitIconMap  map[int32]string
)

func enrichEquipSuitDescriptions(suits []gmEquipOptionSuit) {
	equipSuitDescOnce.Do(func() {
		candidates := []string{
			filepath.Join("data", "config", "EquipsuitData_Xls.json"),
			filepath.Join("server", "data", "config", "EquipsuitData_Xls.json"),
			filepath.Join("..", "data", "config", "EquipsuitData_Xls.json"),
			filepath.Join("..", "server", "data", "config", "EquipsuitData_Xls.json"),
		}
		for _, path := range candidates {
			raw, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			var parsed map[string]struct {
				ID   int32  `json:"id"`
				Desc string `json:"desc"`
				Icon string `json:"icon"`
			}
			if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed) == 0 {
				continue
			}
			out := make(map[int32]string, len(parsed))
			icons := make(map[int32]string, len(parsed))
			for _, row := range parsed {
				if row.ID <= 0 {
					continue
				}
				if strings.TrimSpace(row.Desc) != "" {
					out[row.ID] = strings.TrimSpace(row.Desc)
				}
				if strings.TrimSpace(row.Icon) != "" {
					icons[row.ID] = strings.TrimSpace(row.Icon)
				}
			}
			equipSuitDescMap = out
			equipSuitIconMap = icons
			return
		}
	})
	for i := range suits {
		if desc := equipSuitDescMap[suits[i].ID]; desc != "" {
			suits[i].Desc = desc
		} else {
			suits[i].Desc = fmt.Sprintf("%d件套生效", suits[i].BaseNum)
		}
	}
}

func (s *Server) handleEquipGrant(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if s == nil || s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "玩家存储不可用")
		return
	}

	rawUID := r.PathValue("uid")
	if rawUID == "" {
		rawUID = strings.TrimPrefix(r.URL.Path, "/api/players/")
		rawUID = strings.TrimSuffix(rawUID, "/equip-grant")
	}
	uid64, err := strconv.ParseInt(strings.TrimSpace(rawUID), 10, 32)
	if err != nil || uid64 <= 0 {
		writeError(w, http.StatusBadRequest, "玩家 UID 无效")
		return
	}
	uid := int32(uid64)

	var req gmEquipGrantHTTPRequest
	if err := readJSON(w, r, &req); err != nil {
		writeReadJSONError(w, err)
		return
	}
	if req.UID != 0 && req.UID != uid {
		writeError(w, http.StatusBadRequest, "请求体 uid 与路径 uid 不一致")
		return
	}
	reason, requestID, err := validateGMOperationText(req.Reason, req.RequestID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.store.GMPlayerExists(uid) {
		writeError(w, http.StatusNotFound, "玩家不存在")
		return
	}

	subAttrs := make([]storage.GMCustomEquipSubAttr, 0, len(req.SubAttrs))
	for _, sub := range req.SubAttrs {
		propEnum := int32(sub.PropType)
		if propEnum == 0 {
			propEnum = sub.PropEnum
		} else if sub.PropEnum != 0 && sub.PropEnum != propEnum {
			writeError(w, http.StatusBadRequest, "副属性 propType 与 propEnum 冲突")
			return
		}
		subAttrs = append(subAttrs, storage.GMCustomEquipSubAttr{
			PropEnum:  propEnum,
			Value:     sub.Value,
			Intensify: sub.Intensify,
		})
	}

	count := req.Count
	if count == 0 {
		count = 1
	}

	storageReq := storage.GMCustomEquipGrantRequest{
		UID:           uid,
		TableID:       req.TableID,
		SuitID:        req.SuitID,
		Level:         req.Level,
		MainAttrType:  int32(req.MainAttrType),
		MainAttrValue: req.MainAttrValue,
		SubAttrCount:  req.SubAttrCount,
		SubAttrs:      subAttrs,
		Count:         count,
		Locked:        req.Locked,
		Reason:        reason,
		RequestID:     requestID,
	}

	const action = "equip.grant"
	details := map[string]any{
		"requestId":     requestID,
		"reason":        reason,
		"tableId":       storageReq.TableID,
		"suitId":        storageReq.SuitID,
		"level":         storageReq.Level,
		"mainAttrType":  storageReq.MainAttrType,
		"mainAttrValue": storageReq.MainAttrValue,
		"subAttrCount":  storageReq.SubAttrCount,
		"subAttrs":      storageReq.SubAttrs,
		"count":         storageReq.Count,
		"locked":        storageReq.Locked,
	}
	if err := s.auditAction(action, uid, "attempt", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	cfg := s.equipConfig()
	// Serialize per-UID equip mutation against active HTTP/TCP snapshot-diff windows.
	// Released BEFORE NotifyRewards so lock order (gmLive.opMu -> LockUID) is never inverted.
	unlockUID := s.store.LockUID(uid)
	result, replayed, grantErr := s.store.GrantGMCustomEquips(storageReq, cfg)
	unlockUID()
	if grantErr != nil {
		details["replayed"] = replayed
		details["error"] = grantErr.Error()
		if auditErr := s.auditAction(action, uid, "failure", details); auditErr != nil {
			writeError(w, http.StatusInternalServerError, "审计写入失败")
			return
		}
		writeGMMutationError(w, grantErr)
		return
	}

	views := make([]gmGrantedEquipView, 0, len(result.Equips))
	equipUIDs := make([]int32, 0, len(result.Equips))
	for _, eq := range result.Equips {
		equipUIDs = append(equipUIDs, eq.EquipUID)
		slot := int32(0)
		showID := int32(0)
		var show *config.ItemShowConfig
		if cfg != nil {
			if def, ok := cfg.GetEquip(eq.TableID); ok && def != nil {
				slot = def.Type
			}
			if resolvedShowID, resolvedShow, ok := cfg.ResolveEquipSuitShow(eq.TableID, eq.SuitID); ok {
				showID = resolvedShowID
				show = resolvedShow
			}
		}
		grantedIconURL := s.resolveEquipSuitIconURL(showID, show, eq.TableID)
		suitName := gmEquipSuitName(cfg, eq.SuitID)
		slotName := gmEquipSlotName(slot)
		views = append(views, gmGrantedEquipView{
			GMGrantedEquipSummary: eq,
			Name:                  gmResolveEquipItemName(cfg, eq.TableID, showID),
			Slot:                  slot,
			SlotName:              slotName,
			SuitName:              suitName,
			IconURL:               grantedIconURL,
		})
	}

	details["equipUids"] = equipUIDs
	details["replayed"] = replayed
	if err := s.auditAction(action, uid, "success", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	delivery := DeliveryResult{State: "unavailable", ClientApplied: "unknown"}
	if s.options.NotifyRewards != nil {
		delivery = s.options.NotifyRewards(context.WithoutCancel(r.Context()), uid)
	}

	writeJSON(w, http.StatusOK, struct {
		Accepted bool                 `json:"accepted"`
		Replayed bool                 `json:"replayed"`
		UID      int32                `json:"uid"`
		Equips   []gmGrantedEquipView `json:"equips"`
		Delivery DeliveryResult       `json:"delivery"`
	}{
		Accepted: true,
		Replayed: replayed,
		UID:      uid,
		Equips:   views,
		Delivery: delivery,
	})
}
