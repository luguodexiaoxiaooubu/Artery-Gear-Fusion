package gm

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"server/config"
	"server/pb"
	"server/skilltext"
)

const (
	gmCatalogDefaultLimit = 40
	gmCatalogMaxLimit     = 100
)

type gmCatalogItem struct {
	ID              int32    `json:"id"`
	Name            string   `json:"name"`
	Kind            int32    `json:"kind"`
	Quality         int32    `json:"quality"`
	Category        string   `json:"category"`
	CategoryName    string   `json:"categoryName"`
	Subcategory     string   `json:"subcategory"`
	SubcategoryName string   `json:"subcategoryName"`
	Description     string   `json:"description"`
	Slot            int32    `json:"slot"`
	SlotName        string   `json:"slotName"`
	Element         int32    `json:"element"`
	ElementName     string   `json:"elementName"`
	Career          int32    `json:"career"`
	CareerName      string   `json:"careerName"`
	Suit            int32    `json:"suit"`
	SuitName        string   `json:"suitName"`
	SuitIDs         []int32  `json:"suitIds,omitempty"`
	SuitNames       []string `json:"suitNames,omitempty"`
	IconURL         string   `json:"iconUrl,omitempty"`
	MailAllowed     bool     `json:"mailAllowed"`
	Aliases         []string `json:"-"`
}

type gmCatalogFacet struct {
	ID    int32  `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type gmCatalogCategoryFacet struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type gmCatalogFacets struct {
	Qualities []gmCatalogFacet `json:"qualities"`
	Slots     []gmCatalogFacet `json:"slots"`
	Elements  []gmCatalogFacet `json:"elements"`
	Careers   []gmCatalogFacet `json:"careers"`
	Suits     []gmCatalogFacet `json:"suits"`
}

type gmCatalogResponse struct {
	Items      []gmCatalogItem          `json:"items"`
	Total      int                      `json:"total"`
	Offset     int                      `json:"offset"`
	Limit      int                      `json:"limit"`
	Categories []gmCatalogCategoryFacet `json:"categories"`
	Facets     gmCatalogFacets          `json:"facets"`
}

type gmCatalogQuery struct {
	Search     string
	Category   string
	Quality    int32
	HasQuality bool
	Slot       int32
	HasSlot    bool
	Element    int32
	HasElement bool
	Career     int32
	HasCareer  bool
	Suit       int32
	HasSuit    bool
	Offset     int
	Limit      int
}

type gmCatalogRewardPolicy interface {
	IsDeliverableRewardID(int32, *config.ConfigManager) bool
	IsGMMailAttachmentID(int32, *config.ConfigManager) bool
}

func (s *Server) handleCatalogItems(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}

	query, err := parseGMCatalogQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if s == nil || s.cfg == nil || s.store == nil {
		writeJSON(w, http.StatusOK, queryGMItemCatalog(nil, query))
		return
	}

	candidates, err := s.cfg.GMRewardCatalogCandidates(pb.AllCurrencyIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "catalog unavailable")
		return
	}
	catalog := buildGMItemCatalog(candidates, s.cfg, s.store)
	for i := range catalog {
		iconURL := s.resolveIconURL(catalog[i].ID)
		if catalog[i].Category == "equipment" && (iconURL == "" || isUnknownEquipIconURL(iconURL)) {
			if def, ok := s.cfg.GetEquip(catalog[i].ID); ok && def != nil {
				for _, suitID := range def.SuitID {
					showID, show, ok := s.cfg.ResolveEquipSuitShow(catalog[i].ID, suitID)
					if !ok {
						continue
					}
					if candidateIcon := s.resolveEquipSuitIconURL(showID, show, catalog[i].ID); candidateIcon != "" && !isUnknownEquipIconURL(candidateIcon) {
						iconURL = candidateIcon
						break
					}
				}
			}
		}
		catalog[i].IconURL = iconURL
	}
	writeJSON(w, http.StatusOK, queryGMItemCatalog(catalog, query))
}

func parseGMCatalogQuery(r *http.Request) (gmCatalogQuery, error) {
	values := r.URL.Query()
	query := gmCatalogQuery{
		Search:   strings.TrimSpace(values.Get("q")),
		Category: strings.ToLower(strings.TrimSpace(values.Get("category"))),
		Offset:   0,
		Limit:    gmCatalogDefaultLimit,
	}
	if len(query.Search) > gmMaxQueryLength {
		return gmCatalogQuery{}, fmt.Errorf("query too long")
	}
	if query.Category != "" {
		if config.GMRewardCatalogCategoryName(query.Category) == "" {
			return gmCatalogQuery{}, fmt.Errorf("invalid category")
		}
	}

	var err error
	query.Quality, query.HasQuality, err = parseGMCatalogPositiveInt(values.Get("quality"), "quality")
	if err != nil {
		return gmCatalogQuery{}, err
	}
	query.Slot, query.HasSlot, err = parseGMCatalogPositiveInt(values.Get("slot"), "slot")
	if err != nil {
		return gmCatalogQuery{}, err
	}
	query.Element, query.HasElement, err = parseGMCatalogPositiveInt(values.Get("element"), "element")
	if err != nil {
		return gmCatalogQuery{}, err
	}
	query.Career, query.HasCareer, err = parseGMCatalogPositiveInt(values.Get("career"), "career")
	if err != nil {
		return gmCatalogQuery{}, err
	}
	query.Suit, query.HasSuit, err = parseGMCatalogPositiveInt(values.Get("suit"), "suit")
	if err != nil {
		return gmCatalogQuery{}, err
	}

	if raw := strings.TrimSpace(values.Get("offset")); raw != "" {
		value, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || value < 0 {
			return gmCatalogQuery{}, fmt.Errorf("offset must be non-negative")
		}
		query.Offset = int(value)
		if int64(query.Offset) != value {
			return gmCatalogQuery{}, fmt.Errorf("offset is too large")
		}
	}
	if raw := strings.TrimSpace(values.Get("limit")); raw != "" {
		value, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || value < 1 || value > gmCatalogMaxLimit {
			return gmCatalogQuery{}, fmt.Errorf("limit must be between 1 and %d", gmCatalogMaxLimit)
		}
		query.Limit = int(value)
	}
	return query, nil
}

func parseGMCatalogPositiveInt(raw, name string) (int32, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false, nil
	}
	value, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || value <= 0 {
		return 0, false, fmt.Errorf("%s must be a positive integer", name)
	}
	return int32(value), true, nil
}

func buildGMItemCatalog(
	candidates []config.GMRewardCatalogCandidate,
	cfg *config.ConfigManager,
	policy gmCatalogRewardPolicy,
) []gmCatalogItem {
	out := make([]gmCatalogItem, 0, len(candidates))
	seen := make(map[int32]struct{}, len(candidates))
	for _, candidate := range candidates {
		if candidate.ID <= 0 || policy == nil {
			continue
		}
		if !policy.IsDeliverableRewardID(candidate.ID, cfg) {
			continue
		}
		if _, ok := seen[candidate.ID]; ok {
			continue
		}
		seen[candidate.ID] = struct{}{}
		name := resolveGMCatalogKeys(candidate.ID, candidate.Name, candidate.NameKey, candidate.NameKeys, false)
		descFallback := candidate.Description
		if strings.TrimSpace(descFallback) != "" && strings.TrimSpace(descFallback) == strings.TrimSpace(candidate.Name) {
			descFallback = ""
		}
		desc := resolveGMCatalogKeys(candidate.ID, descFallback, candidate.DescriptionKey, candidate.DescriptionKeys, true)

		suitName := candidate.SuitName
		suitNames := append([]string(nil), candidate.SuitNames...)
		if len(candidate.SuitNameKeys) > 0 && len(suitNames) == len(candidate.SuitNameKeys) {
			for i, key := range candidate.SuitNameKeys {
				if resolved := resolveI18nKeyText(candidate.ID, key, false); resolved != "" {
					suitNames[i] = resolved
				}
			}
			if len(suitNames) == 1 && suitNames[0] != "" {
				suitName = suitNames[0]
			} else if len(suitNames) > 1 {
				suitName = strings.Join(suitNames, "、") + "（随机套装）"
			}
		}

		aliases := buildGMCatalogAliases(candidate, name)
		if candidate.Category == "equipment" && cfg != nil {
			if def, ok := cfg.GetEquip(candidate.ID); ok && def != nil && len(def.SuitID) > 0 {
				var suitShows []int32
				for _, suitID := range def.SuitID {
					if showID, _, ok := cfg.ResolveEquipSuitShow(candidate.ID, suitID); ok && showID > 0 {
						suitShows = append(suitShows, showID)
					}
				}
				if len(suitShows) > 0 {
					var firstRealName string
					seenAlias := make(map[string]struct{}, len(aliases)+len(suitShows)+1)
					for _, a := range aliases {
						seenAlias[strings.ToLower(a)] = struct{}{}
					}
					addEquipAlias := func(raw string) {
						clean := sanitizeGMDisplayText(raw, "")
						if clean == "" {
							return
						}
						lower := strings.ToLower(clean)
						if _, dup := seenAlias[lower]; dup {
							return
						}
						seenAlias[lower] = struct{}{}
						aliases = append(aliases, clean)
					}
					addEquipAlias(name)
					for _, showID := range suitShows {
						showName := gmResolveEquipItemName(cfg, 0, showID)
						if showName == "" {
							continue
						}
						addEquipAlias(showName)
						if firstRealName == "" && !strings.HasPrefix(showName, "需要解析") {
							firstRealName = showName
						}
					}
					if (name == "" || strings.HasPrefix(name, "需要解析")) && firstRealName != "" {
						if len(suitShows) > 1 {
							name = fmt.Sprintf("%s 等%d套", firstRealName, len(suitShows))
						} else {
							name = firstRealName
						}
					}
				}
			}
		}
		out = append(out, gmCatalogItem{
			ID:              candidate.ID,
			Name:            name,
			Kind:            candidate.Kind,
			Quality:         candidate.Quality,
			Category:        candidate.Category,
			CategoryName:    candidate.CategoryName,
			Subcategory:     candidate.Subcategory,
			SubcategoryName: candidate.SubcategoryName,
			Description:     desc,
			Slot:            candidate.Slot,
			SlotName:        candidate.SlotName,
			Element:         candidate.Element,
			ElementName:     candidate.ElementName,
			Career:          candidate.Career,
			CareerName:      candidate.CareerName,
			Suit:            candidate.Suit,
			SuitName:        suitName,
			SuitIDs:         append([]int32(nil), candidate.SuitIDs...),
			SuitNames:       suitNames,
			MailAllowed:     policy.IsGMMailAttachmentID(candidate.ID, cfg),
			Aliases:         aliases,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func queryGMItemCatalog(catalog []gmCatalogItem, query gmCatalogQuery) gmCatalogResponse {
	filtered := make([]gmCatalogItem, 0, len(catalog))
	for _, item := range catalog {
		if gmCatalogItemMatches(item, query, "") {
			filtered = append(filtered, item)
		}
	}

	start := query.Offset
	if start > len(filtered) {
		start = len(filtered)
	}
	end := start + query.Limit
	if end > len(filtered) {
		end = len(filtered)
	}
	page := append([]gmCatalogItem(nil), filtered[start:end]...)
	if page == nil {
		page = []gmCatalogItem{}
	}

	return gmCatalogResponse{
		Items:      page,
		Total:      len(filtered),
		Offset:     query.Offset,
		Limit:      query.Limit,
		Categories: gmCatalogCategoryFacets(catalog),
		Facets:     gmCatalogFacetsFor(catalog, query),
	}
}

func gmCatalogItemMatches(item gmCatalogItem, query gmCatalogQuery, skip string) bool {
	if query.Search != "" {
		needle := strings.ToLower(query.Search)
		idText := strconv.FormatInt(int64(item.ID), 10)
		matched := strings.Contains(strings.ToLower(item.Name), needle) ||
			strings.Contains(idText, needle)
		if !matched {
			for _, alias := range item.Aliases {
				if strings.Contains(strings.ToLower(alias), needle) {
					matched = true
					break
				}
			}
		}
		if !matched {
			return false
		}
	}
	if skip != "category" && query.Category != "" && item.Category != query.Category {
		return false
	}
	if skip != "quality" && query.HasQuality && item.Quality != query.Quality {
		return false
	}
	if skip != "slot" && query.HasSlot && item.Slot != query.Slot {
		return false
	}
	if skip != "element" && query.HasElement && item.Element != query.Element {
		return false
	}
	if skip != "career" && query.HasCareer && item.Career != query.Career {
		return false
	}
	if skip != "suit" && query.HasSuit && !gmCatalogHasSuit(item, query.Suit) {
		return false
	}
	return true
}

func gmCatalogCategoryFacets(catalog []gmCatalogItem) []gmCatalogCategoryFacet {
	counts := make(map[string]int)
	for _, item := range catalog {
		counts[item.Category]++
	}
	definitions := config.GMRewardCatalogCategories()
	out := make([]gmCatalogCategoryFacet, 0, len(definitions))
	for _, category := range definitions {
		out = append(out, gmCatalogCategoryFacet{
			ID:    category.ID,
			Name:  category.Name,
			Count: counts[category.ID],
		})
	}
	return out
}

func gmCatalogFacetsFor(catalog []gmCatalogItem, query gmCatalogQuery) gmCatalogFacets {
	qualityCounts := make(map[int32]int)
	slotCounts := make(map[int32]int)
	elementCounts := make(map[int32]int)
	careerCounts := make(map[int32]int)
	suitCounts := make(map[int32]int)
	suitNames := make(map[int32]string)
	for _, item := range catalog {
		if gmCatalogItemMatches(item, query, "quality") && item.Quality > 0 {
			qualityCounts[item.Quality]++
		}
		if gmCatalogItemMatches(item, query, "slot") && item.Slot > 0 {
			slotCounts[item.Slot]++
		}
		if gmCatalogItemMatches(item, query, "element") && item.Element > 0 {
			elementCounts[item.Element]++
		}
		if gmCatalogItemMatches(item, query, "career") && item.Career > 0 {
			careerCounts[item.Career]++
		}
		if gmCatalogItemMatches(item, query, "suit") {
			if len(item.SuitIDs) == 0 && item.Suit > 0 {
				suitCounts[item.Suit]++
				suitNames[item.Suit] = item.SuitName
			}
			seenSuits := make(map[int32]bool)
			for index, suitID := range item.SuitIDs {
				if suitID <= 0 || seenSuits[suitID] {
					continue
				}
				seenSuits[suitID] = true
				suitCounts[suitID]++
				if index < len(item.SuitNames) {
					suitNames[suitID] = item.SuitNames[index]
				}
			}
		}
	}

	return gmCatalogFacets{
		Qualities: gmNumericFacet(qualityCounts, func(id int32) string {
			return gmCatalogQualityFacetName(id, query.Category)
		}),
		Slots: gmNumericFacet(slotCounts, func(id int32) string {
			return config.GMRewardEquipmentSlotName(id)
		}),
		Elements: gmNumericFacet(elementCounts, func(id int32) string {
			return config.GMRewardElementName(id)
		}),
		Careers: gmNumericFacet(careerCounts, func(id int32) string {
			return config.GMRewardCareerName(id)
		}),
		Suits: gmNumericFacet(suitCounts, func(id int32) string {
			return suitNames[id]
		}),
	}
}

func gmCatalogHasSuit(item gmCatalogItem, suitID int32) bool {
	if len(item.SuitIDs) == 0 {
		return item.Suit == suitID
	}
	for _, candidateID := range item.SuitIDs {
		if candidateID == suitID {
			return true
		}
	}
	return false
}

func gmNumericFacet(
	counts map[int32]int,
	name func(int32) string,
) []gmCatalogFacet {
	ids := make([]int32, 0, len(counts))
	for id := range counts {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]gmCatalogFacet, 0, len(ids))
	for _, id := range ids {
		out = append(out, gmCatalogFacet{
			ID:    id,
			Name:  name(id),
			Count: counts[id],
		})
	}
	return out
}

func gmCatalogQualityFacetName(quality int32, category string) string {
	switch category {
	case "girl", "cat", "support":
		return strconv.FormatInt(int64(quality), 10) + "星"
	case "currency", "material", "recruit", "consumable", "box", "equipment":
		return config.GMRewardQualityName(quality)
	default:
		return "品质" + strconv.FormatInt(int64(quality), 10)
	}
}

var gmRawLocalizationKeyPrefixes = []string{
	"Itemshow_name_",
	"Itemshow_description_",
	"Chapter_",
	"Cardpool_",
	"CardPool_",
	"Timeevent_",
	"TimeEvent_",
	"Timeeventchapter_",
	"Avatar_name_",
	"Avatar_approach_",
	"Avatarframe_name_",
	"Avatarframe_approach_",
	"Namecard_name_",
	"Namecard_approach_",
	"BGCaptain_name_",
	"BGCaptain_approach_",
	"Fashion_name_",
	"Fashion_fashionIntro_",
	"Equiplist_name_",
	"Equipsuit_name_",
	"Showag_name_",
	"Showag_agIntro_",
	"Supportag_",
	"FurnitureSuits_",
	"SuperCatball_",
	"SuperCatBallList_Skillname_",
	"SuperCatBallSkill_lv1Desc_",
}

var gmUnityRichTextTagRe = regexp.MustCompile(`</?(?:color|size)(?:=[^>]*)?>|</?[bi]>`)

func isGMRawLocalizationKey(value, key string) bool {
	if value == "" {
		return false
	}
	if key != "" && value == key {
		return true
	}
	if strings.ContainsAny(value, " \t\r\n") {
		return false
	}
	for _, prefix := range gmRawLocalizationKeyPrefixes {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
}

func sanitizeGMDisplayText(text, key string) string {
	value := strings.TrimSpace(text)
	if value == "" || isGMRawLocalizationKey(value, key) {
		return ""
	}
	return value
}

func isGMPlaceholderDescription(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true
	}
	switch trimmed {
	case "我是？？？的描述", "我是???的描述", "我是消耗品的描述", "占位描述", "描述", "暂无描述", "？？？", "???":
		return true
	}
	if strings.HasPrefix(trimmed, "我是") && strings.HasSuffix(trimmed, "的描述") {
		return true
	}
	if strings.HasPrefix(trimmed, "测试创建角色立绘描述") || strings.HasPrefix(trimmed, "测试师团徽章") {
		return true
	}
	return false
}

func cleanGMDescriptionText(text, key string) string {
	cleaned := gmUnityRichTextTagRe.ReplaceAllString(text, "")
	cleaned = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(cleaned)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	sanitized := sanitizeGMDisplayText(cleaned, key)
	if sanitized == "" || isGMPlaceholderDescription(sanitized) {
		return ""
	}
	return sanitized
}

func resolveI18nKeyText(id int32, key string, isDesc bool) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	format := func(raw string) string {
		if isDesc {
			return cleanGMDescriptionText(raw, key)
		}
		return sanitizeGMDisplayText(raw, key)
	}
	if strings.HasPrefix(key, "Itemshow_name_") {
		targetID := id
		if parsed, err := strconv.ParseInt(strings.TrimPrefix(key, "Itemshow_name_"), 10, 32); err == nil && parsed > 0 {
			targetID = int32(parsed)
		}
		if value, ok := skilltext.ItemShowName(targetID); ok {
			if clean := format(value); clean != "" {
				return clean
			}
		}
	}
	if strings.HasPrefix(key, "Itemshow_description_") {
		targetID := id
		if parsed, err := strconv.ParseInt(strings.TrimPrefix(key, "Itemshow_description_"), 10, 32); err == nil && parsed > 0 {
			targetID = int32(parsed)
		}
		if value, ok := skilltext.ItemShowDescription(targetID); ok {
			if clean := format(value); clean != "" {
				return clean
			}
		}
	}
	if value, ok := skilltext.I18nText(key); ok {
		if clean := format(value); clean != "" {
			return clean
		}
	}
	// Last-resort offline fallback when shared I18n Lua files are unavailable.
	if value := format(gmCatalogTranslations[key]); value != "" {
		return value
	}
	return ""
}

func resolveGMCatalogKeys(id int32, fallbackText, primaryKey string, extraKeys []string, isDesc bool) string {
	trimmed := strings.TrimSpace(fallbackText)
	keys := make([]string, 0, 1+len(extraKeys)+1)
	appendKey := func(k string) {
		k = strings.TrimSpace(k)
		if k == "" {
			return
		}
		for _, existing := range keys {
			if existing == k {
				return
			}
		}
		keys = append(keys, k)
	}
	for _, k := range extraKeys {
		appendKey(k)
	}
	appendKey(primaryKey)
	if isGMRawLocalizationKey(trimmed, "") {
		appendKey(trimmed)
	}

	for _, key := range keys {
		if resolved := resolveI18nKeyText(id, key, isDesc); resolved != "" {
			return resolved
		}
	}
	if isDesc {
		return cleanGMDescriptionText(trimmed, primaryKey)
	}
	return sanitizeGMDisplayText(trimmed, primaryKey)
}

func resolveGMCatalogText(id int32, text, key string) string {
	isDesc := strings.HasPrefix(key, "Itemshow_description_") || strings.Contains(key, "Desc_")
	return resolveGMCatalogKeys(id, text, key, nil, isDesc)
}

func buildGMCatalogAliases(candidate config.GMRewardCatalogCandidate, resolvedName string) []string {
	aliases := make([]string, 0, len(candidate.Aliases)+2)
	seen := map[string]struct{}{}
	if resolvedName != "" {
		seen[strings.ToLower(resolvedName)] = struct{}{}
	}
	addAlias := func(raw string) {
		clean := sanitizeGMDisplayText(raw, "")
		if clean == "" {
			return
		}
		lower := strings.ToLower(clean)
		if _, dup := seen[lower]; dup {
			return
		}
		seen[lower] = struct{}{}
		aliases = append(aliases, clean)
	}
	addAlias(candidate.Name)
	for _, alias := range candidate.Aliases {
		addAlias(alias)
	}
	for _, key := range candidate.NameKeys {
		if resolved := resolveI18nKeyText(candidate.ID, key, false); resolved != "" {
			addAlias(resolved)
		}
	}
	return aliases
}

// resolveGMDisplayName resolves a best-effort Chinese display name for an item,
// currency, equipment, or armor girl ID using authoritative in-game I18n first,
// falling back to loaded configs when I18n is unavailable.
func resolveGMDisplayName(cfg *config.ConfigManager, id int32) string {
	if id <= 0 {
		return ""
	}
	idText := strconv.FormatInt(int64(id), 10)
	keys := []string{
		"Avatar_name_" + idText,
		"Avatarframe_name_" + idText,
		"Namecard_name_" + idText,
		"BGCaptain_name_" + idText,
		"Itemshow_name_" + idText,
		"Fashion_name_" + idText,
		"Equiplist_name_" + idText,
		"SuperCatball_txt_" + idText,
		"FurnitureSuits_name_" + idText,
	}
	if cfg != nil {
		if girl, ok := cfg.GetArmorGirl(id); ok && girl != nil && girl.ShowAG > 0 {
			keys = append(keys, "Showag_name_"+strconv.FormatInt(int64(girl.ShowAG), 10))
		}
		if support, ok := cfg.GetSupportAG(id); ok && support != nil && support.ShowAG > 0 {
			keys = append(keys, "Showag_name_"+strconv.FormatInt(int64(support.ShowAG), 10))
		}
	}
	for _, key := range keys {
		if name := resolveI18nKeyText(id, key, false); name != "" {
			return name
		}
	}
	if cfg != nil {
		if show, ok := cfg.GetItemShow(id); ok && show != nil {
			if name := sanitizeGMDisplayText(show.Name, keys[0]); name != "" {
				return name
			}
		}
		if girl, ok := cfg.GetArmorGirl(id); ok && girl != nil {
			if note := sanitizeGMDisplayText(girl.Note, ""); note != "" {
				return note
			}
		}
		if equip, ok := cfg.GetEquip(id); ok && equip != nil {
			if name := sanitizeGMDisplayText(equip.Name, ""); name != "" {
				return name
			}
		}
		if support, ok := cfg.GetSupportAG(id); ok && support != nil {
			if note := sanitizeGMDisplayText(support.Note, ""); note != "" {
				return note
			}
		}
		if fashion, ok := config.GetFashionData(id); ok && fashion != nil {
			if name := sanitizeGMDisplayText(fashion.Name, ""); name != "" {
				return name
			}
		}
		if furnishing, ok := config.GetFurnishingConfig(id); ok && furnishing != nil {
			if note := sanitizeGMDisplayText(furnishing.Note, ""); note != "" {
				return note
			}
		}
	}
	return ""
}
