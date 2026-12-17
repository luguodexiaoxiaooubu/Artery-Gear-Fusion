package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// GMRewardCatalogDomain identifies the authoritative delivery branch used by
// Store.grantSingleRewardLocked.
type GMRewardCatalogDomain uint8

const (
	GMRewardDomainCurrency GMRewardCatalogDomain = iota
	GMRewardDomainEquipment
	GMRewardDomainArmorGirl
	GMRewardDomainSuperCat
	GMRewardDomainSupport
	GMRewardDomainFashion
	GMRewardDomainProfile
	GMRewardDomainFurniture
	GMRewardDomainItem
)

const gmOathItemSystemConfigID int32 = 99900293

// GMRewardCatalogCategory is one fixed category exposed by the GM item catalog.
type GMRewardCatalogCategory struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// GMRewardCatalogCandidate is one grantable ID candidate and its display
// metadata. Duplicate IDs remain in delivery-priority order so the caller can
// apply IsDeliverableRewardID before choosing the first valid row.
type GMRewardCatalogCandidate struct {
	ID              int32
	Domain          GMRewardCatalogDomain
	Name            string
	NameKey         string
	NameKeys        []string
	Description     string
	DescriptionKey  string
	DescriptionKeys []string
	Aliases         []string
	Kind            int32
	Quality         int32
	Category        string
	CategoryName    string
	Subcategory     string
	SubcategoryName string
	Slot            int32
	SlotName        string
	Element         int32
	ElementName     string
	Career          int32
	CareerName      string
	Suit            int32
	SuitName        string
	SuitIDs         []int32
	SuitNames       []string
	SuitNameKeys    []string
}

var gmRewardCatalogCategories = []GMRewardCatalogCategory{
	{ID: "currency", Name: "货币"},
	{ID: "material", Name: "材料"},
	{ID: "recruit", Name: "招募"},
	{ID: "consumable", Name: "消耗品"},
	{ID: "box", Name: "礼盒与补给箱"},
	{ID: "girl", Name: "战姬"},
	{ID: "cat", Name: "培养猫球"},
	{ID: "support", Name: "支援战姬"},
	{ID: "equipment", Name: "装备"},
	{ID: "fashion", Name: "时装"},
	{ID: "furniture", Name: "家具"},
	{ID: "profile", Name: "名片装饰"},
	{ID: "super_cat", Name: "超级猫球"},
	{ID: "other", Name: "其他可发放物"},
}

var gmRewardCategoryNameByID = func() map[string]string {
	out := make(map[string]string, len(gmRewardCatalogCategories))
	for _, category := range gmRewardCatalogCategories {
		out[category.ID] = category.Name
	}
	return out
}()

var gmEquipmentSlotNames = map[int32]string{
	1: "火控系统",
	2: "能源系统",
	3: "装甲系统",
	4: "推进系统",
	5: "照准系统",
	6: "驱动骨架",
}

var gmElementNames = map[int32]string{
	1: "热熔",
	2: "苍晶",
	3: "电磁",
}

var gmCareerNames = map[int32]string{
	1: "强袭",
	2: "均衡",
	3: "防卫",
	4: "战术",
	5: "修复",
}

// GMRewardCatalogCategories returns the fixed category order shown by the GM UI.
func GMRewardCatalogCategories() []GMRewardCatalogCategory {
	return append([]GMRewardCatalogCategory(nil), gmRewardCatalogCategories...)
}

// GMRewardCatalogCategoryName returns the Chinese label for a category id.
func GMRewardCatalogCategoryName(id string) string {
	return gmRewardCategoryNameByID[id]
}

// GMRewardOathItemID returns the oath consumable selected by the authoritative
// SystemconfigData row. The row must also have a loaded ItemshowData row because
// the client uses that row for the item icon and display fallback.
func (m *ConfigManager) GMRewardOathItemID() (int32, bool) {
	if m == nil {
		return 0, false
	}
	system, ok := m.GetSystemConfig(gmOathItemSystemConfigID)
	if !ok || system == nil {
		return 0, false
	}
	id := system.Data1Int()
	if id <= 0 {
		return 0, false
	}
	show, ok := m.GetItemShow(id)
	if !ok || show == nil {
		return 0, false
	}
	return id, true
}

// IsGMRewardOathItemID reports whether id is the configured oath consumable.
func (m *ConfigManager) IsGMRewardOathItemID(id int32) bool {
	oathItemID, ok := m.GMRewardOathItemID()
	return ok && id == oathItemID
}

// GMRewardQualityName returns the client color label used for equipment and
// reward quality facets. The green/blue/purple boundaries are defined by
// CONST.MOH_AUTO_SELL_EQUIP_QUALITY_TYPE.
func GMRewardQualityName(quality int32) string {
	switch quality {
	case 1:
		return "白色"
	case 2:
		return "绿色"
	case 3:
		return "蓝色"
	case 4:
		return "紫色"
	case 5:
		return "金色"
	default:
		return ""
	}
}

// GMRewardElementName returns the verified AG element label.
func GMRewardElementName(element int32) string {
	return gmElementNames[element]
}

// GMRewardCareerName returns the verified AG career label.
func GMRewardCareerName(career int32) string {
	return gmCareerNames[career]
}

// GMRewardEquipmentSlotName returns the verified equipment slot label.
func GMRewardEquipmentSlotName(slot int32) string {
	return gmEquipmentSlotNames[slot]
}

// GMRewardCatalogCandidates returns every reward ID candidate backed by an
// actually loaded domain table. The order is the delivery order used by
// Store.grantSingleRewardLocked.
func (m *ConfigManager) GMRewardCatalogCandidates(currencyIDs []int32) ([]GMRewardCatalogCandidate, error) {
	if m == nil {
		return nil, fmt.Errorf("config manager is nil")
	}
	armorGirlTypes, err := gmArmorGirlTypeIndex()
	if err != nil {
		return nil, err
	}
	oathItemID, hasOathItem := m.GMRewardOathItemID()

	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]GMRewardCatalogCandidate, 0, 3400)

	if hasOathItem {
		item := gmCatalogCandidateFromShow(
			oathItemID,
			GMRewardDomainItem,
			m.itemShow[oathItemID],
			"consumable",
			"oath",
			"誓约道具",
		)
		item.Name = ""
		out = append(out, item)
	}

	for _, id := range gmSortedUniqueIDs(currencyIDs) {
		show := m.itemShow[id]
		subcategory := "currency"
		subcategoryName := "通用货币"
		if id == 1004 {
			subcategory = "commander_exp"
			subcategoryName = "指挥官经验"
		}
		out = append(out, gmCatalogCandidateFromShow(
			id,
			GMRewardDomainCurrency,
			show,
			"currency",
			subcategory,
			subcategoryName,
		))
	}

	for _, id := range gmSortedMapIDs(m.equips) {
		equipment := m.equips[id]
		if equipment == nil {
			continue
		}
		show := m.itemShow[id]
		slotName := gmEquipmentSlotNames[equipment.Type]
		suit := int32(0)
		suitName := ""
		if len(equipment.SuitID) > 0 {
			suit = equipment.SuitID[0]
			if row := m.equipSuits[suit]; row != nil {
				suitName = strings.TrimSpace(row.Name)
			}
		}
		item := gmCatalogCandidateFromShow(
			id,
			GMRewardDomainEquipment,
			show,
			"equipment",
			fmt.Sprintf("slot_%d", equipment.Type),
			slotName,
		)
		item.NameKeys = gmAppendUniqueString(item.NameKeys, fmt.Sprintf("Equiplist_name_%d", id))
		equipName := strings.TrimSpace(equipment.Name)
		item.Name = gmFirstNonEmpty(item.Name, equipName)
		item.Aliases = gmAppendUniqueString(item.Aliases, equipName)
		if equipment.Quality > 0 {
			item.Quality = equipment.Quality
		}
		item.Slot = equipment.Type
		item.SlotName = slotName
		item.Suit = suit
		item.SuitName = suitName
		for _, suitID := range equipment.SuitID {
			item.SuitIDs = append(item.SuitIDs, suitID)
			name := ""
			if row := m.equipSuits[suitID]; row != nil {
				name = strings.TrimSpace(row.Name)
			}
			item.SuitNames = append(item.SuitNames, name)
			item.SuitNameKeys = append(item.SuitNameKeys, fmt.Sprintf("Equipsuit_name_%d", suitID))
		}
		if len(item.SuitIDs) > 1 {
			item.SuitName = strings.Join(item.SuitNames, "、") + "（随机套装）"
		}
		out = append(out, item)
	}

	for _, id := range gmSortedMapIDs(m.armorGirls) {
		girl := m.armorGirls[id]
		if girl == nil {
			continue
		}
		show := m.itemShow[id]
		agType := armorGirlTypes[id]
		category, categoryName, subcategory, subcategoryName := gmArmorGirlCategory(agType)
		item := gmCatalogCandidateFromShow(
			id,
			GMRewardDomainArmorGirl,
			show,
			category,
			subcategory,
			subcategoryName,
		)
		item.CategoryName = categoryName
		if girl.ShowAG > 0 {
			item.NameKeys = gmAppendUniqueString(item.NameKeys, fmt.Sprintf("Showag_name_%d", girl.ShowAG))
			item.DescriptionKeys = gmAppendUniqueString(item.DescriptionKeys, fmt.Sprintf("Showag_agIntro_%d", girl.ShowAG))
		}
		girlNote := strings.TrimSpace(girl.Note)
		item.Name = gmFirstNonEmpty(item.Name, girlNote)
		item.Aliases = gmAppendUniqueString(item.Aliases, girlNote)
		if girl.Rare > 0 {
			item.Quality = girl.Rare
		}
		if agType == 1 {
			item.Element = girl.Element
			item.ElementName = gmElementNames[girl.Element]
			item.Career = girl.Career
			item.CareerName = gmCareerNames[girl.Career]
		}
		out = append(out, item)
	}

	if superCat := GetSuperCatManager(); superCat != nil {
		superCat.mu.RLock()
		for _, id := range gmSortedMapIDs(superCat.catBalls) {
			ball := superCat.catBalls[id]
			if ball == nil {
				continue
			}
			show := m.itemShow[id]
			item := gmCatalogCandidateFromShow(
				id,
				GMRewardDomainSuperCat,
				show,
				"super_cat",
				"super_cat",
				"超级猫球",
			)
			if ball.Quality > 0 {
				item.Quality = ball.Quality
			}
			item.NameKeys = gmAppendUniqueString(item.NameKeys, fmt.Sprintf("SuperCatball_txt_%d", id))
			item.NameKeys = gmAppendUniqueString(item.NameKeys, strings.TrimSpace(ball.SkillName))
			item.DescriptionKeys = gmAppendUniqueString(item.DescriptionKeys, strings.TrimSpace(ball.Lv1Desc))
			out = append(out, item)
		}
		superCat.mu.RUnlock()
	}

	for _, id := range gmSortedMapIDs(m.supportAGs) {
		support := m.supportAGs[id]
		if support == nil {
			continue
		}
		show := m.itemShow[id]
		subcategory := fmt.Sprintf("support_type_%d", support.SupportType)
		subcategoryName := map[int32]string{
			1: "火力型",
			2: "浮空型",
			3: "设备型",
		}[support.SupportType]
		if subcategoryName == "" {
			subcategory = "support"
			subcategoryName = "支援战姬"
		}
		item := gmCatalogCandidateFromShow(
			id,
			GMRewardDomainSupport,
			show,
			"support",
			subcategory,
			subcategoryName,
		)
		if support.ShowAG > 0 {
			item.NameKeys = gmAppendUniqueString(item.NameKeys, fmt.Sprintf("Showag_name_%d", support.ShowAG))
		}
		item.DescriptionKeys = gmAppendUniqueString(item.DescriptionKeys, fmt.Sprintf("Supportag_supportDesc_%d", id))
		if support.ShowAG > 0 {
			item.DescriptionKeys = gmAppendUniqueString(item.DescriptionKeys, fmt.Sprintf("Showag_agIntro_%d", support.ShowAG))
		}
		supportNote := strings.TrimSpace(support.Note)
		item.Name = gmFirstNonEmpty(item.Name, supportNote)
		item.Aliases = gmAppendUniqueString(item.Aliases, supportNote)
		if support.Rare > 0 {
			item.Quality = support.Rare
		}
		out = append(out, item)
	}

	for _, id := range gmSortedUniqueIDs(gmFashionOwnerIDs()) {
		item := gmCatalogCandidateFromShow(
			id,
			GMRewardDomainFashion,
			m.itemShow[id],
			"fashion",
			"girl_fashion",
			"战姬时装",
		)
		item.NameKeys = gmAppendUniqueString(item.NameKeys, fmt.Sprintf("Fashion_name_%d", id))
		item.DescriptionKeys = gmAppendUniqueString(item.DescriptionKeys, fmt.Sprintf("Fashion_fashionIntro_%d", id))
		if fashion, ok := GetFashionData(id); ok {
			fashionName := strings.TrimSpace(fashion.Name)
			item.Name = gmFirstNonEmpty(item.Name, fashionName)
			item.Aliases = gmAppendUniqueString(item.Aliases, fashionName)
		}
		out = append(out, item)
	}

	out = append(out, gmProfileCatalogCandidates(m.itemShow, AvatarIDs, GMRewardDomainProfile, "avatar", "头像", "Avatar_name_", "Avatar_approach_")...)
	out = append(out, gmProfileCatalogCandidates(m.itemShow, AvatarFrameIDs, GMRewardDomainProfile, "avatar_frame", "头像框", "Avatarframe_name_", "Avatarframe_approach_")...)
	out = append(out, gmProfileCatalogCandidates(m.itemShow, NamecardIDs, GMRewardDomainProfile, "namecard", "名片", "Namecard_name_", "Namecard_approach_")...)
	out = append(out, gmProfileCatalogCandidates(m.itemShow, CommanderBGIDs, GMRewardDomainProfile, "commander_bg", "指挥官背景", "BGCaptain_name_", "BGCaptain_approach_")...)

	for _, id := range gmSortedMapIDs(m.furnitureSuits) {
		suit := m.furnitureSuits[id]
		if suit == nil {
			continue
		}
		item := gmCatalogCandidateFromShow(
			id,
			GMRewardDomainFurniture,
			m.itemShow[id],
			"furniture",
			"furniture_suit",
			"家具套装",
		)
		item.NameKeys = gmAppendUniqueString(item.NameKeys, fmt.Sprintf("FurnitureSuits_name_%d", id))
		item.DescriptionKeys = gmAppendUniqueString(item.DescriptionKeys, fmt.Sprintf("FurnitureSuits_getdescription_%d", id))
		suitName := strings.TrimSpace(suit.Name)
		item.Name = gmFirstNonEmpty(item.Name, suitName)
		item.Aliases = gmAppendUniqueString(item.Aliases, suitName)
		out = append(out, item)
	}

	for _, id := range gmSortedUniqueIDs(FurnishingIDs) {
		item := gmCatalogCandidateFromShow(
			id,
			GMRewardDomainFurniture,
			m.itemShow[id],
			"furniture",
			"furniture_item",
			"家具单品",
		)
		if furnishing, ok := GetFurnishingConfig(id); ok && furnishing != nil {
			furnNote := strings.TrimSpace(furnishing.Note)
			item.Name = gmFirstNonEmpty(item.Name, furnNote)
			item.Aliases = gmAppendUniqueString(item.Aliases, furnNote)
		}
		out = append(out, item)
	}

	for _, id := range gmSortedMapIDs(m.itemList) {
		list := m.itemList[id]
		if list == nil {
			continue
		}
		item := gmCatalogCandidateFromShow(
			id,
			GMRewardDomainItem,
			m.itemShow[id],
			"",
			"",
			"",
		)
		item.Category, item.CategoryName, item.Subcategory, item.SubcategoryName = gmClassifyItem(id, list, m.itemShow[id])
		out = append(out, item)
	}

	return out, nil
}

func gmCatalogCandidateFromShow(
	id int32,
	domain GMRewardCatalogDomain,
	show *ItemShowConfig,
	category string,
	subcategory string,
	subcategoryName string,
) GMRewardCatalogCandidate {
	nameKey := gmItemShowKey(id)
	descKey := gmItemShowDescriptionKey(id)
	item := GMRewardCatalogCandidate{
		ID:              id,
		Domain:          domain,
		Category:        category,
		CategoryName:    gmRewardCategoryNameByID[category],
		Subcategory:     subcategory,
		SubcategoryName: subcategoryName,
		NameKey:         nameKey,
		NameKeys:        []string{nameKey},
		DescriptionKey:  descKey,
		DescriptionKeys: []string{descKey},
	}
	if show != nil {
		item.Name = strings.TrimSpace(show.Name)
		item.Description = strings.TrimSpace(show.Description)
		item.Kind = show.Type
		item.Quality = show.Quality
		item.Aliases = gmAppendUniqueString(item.Aliases, item.Name)
	}
	return item
}

func gmItemShowKey(id int32) string {
	return "Itemshow_name_" + strconv.FormatInt(int64(id), 10)
}

func gmItemShowDescriptionKey(id int32) string {
	return "Itemshow_description_" + strconv.FormatInt(int64(id), 10)
}

func gmArmorGirlCategory(agType int32) (category, categoryName, subcategory, subcategoryName string) {
	category = "other"
	categoryName = gmRewardCategoryNameByID[category]
	switch agType {
	case 1:
		return "girl", gmRewardCategoryNameByID["girl"], "normal_girl", "战姬"
	case 2:
		return "cat", gmRewardCategoryNameByID["cat"], "star_up", "升星战姬"
	case 3:
		return "cat", gmRewardCategoryNameByID["cat"], "rank_3", "三星突破战姬"
	case 4:
		return "cat", gmRewardCategoryNameByID["cat"], "rank_4", "四星突破战姬"
	case 5:
		return "cat", gmRewardCategoryNameByID["cat"], "rank_5", "五星突破战姬"
	case 6:
		return "cat", gmRewardCategoryNameByID["cat"], "exp", "经验猫球"
	case 7:
		return "other", gmRewardCategoryNameByID["other"], "enemy_cat", "敌人猫球模板"
	default:
		return "other", gmRewardCategoryNameByID["other"], "girl_template", "战姬模板"
	}
}

func gmClassifyItem(id int32, list *ItemListConfig, show *ItemShowConfig) (category, categoryName, subcategory, subcategoryName string) {
	showType := int32(0)
	if show != nil {
		showType = show.Type
	}

	switch list.ItemType {
	case 5:
		return gmNamedCategory("consumable", "stamina", "体力恢复")
	case 9:
		return gmNamedCategory("consumable", "favor", "战姬好感")
	case 25:
		return gmNamedCategory("consumable", "function_ticket", "功能券")
	case 7, 8:
		return gmNamedCategory("recruit", "employment_permit", "任用许可")
	}
	if showType == 57 {
		return gmNamedCategory("recruit", "ag_contract", "战姬聘用书")
	}
	if showType == 59 {
		return gmNamedCategory("recruit", "recruit_credential", "招募凭证")
	}

	if _, ok := OptionGiftTable[id]; ok || list.Type == 3 || gmIsBoxShowType(showType) ||
		(list.UsageRules > 0 && list.UsageRules != 4 && len(list.Rewards) > 0) {
		return gmNamedCategory("box", "box_"+strconv.FormatInt(int64(showType), 10), gmBoxSubcategoryName(showType))
	}

	if subcategory, subcategoryName = gmMaterialSubcategory(list.ItemType, showType); subcategory != "" {
		return "material", gmRewardCategoryNameByID["material"], subcategory, subcategoryName
	}

	switch list.ItemType {
	case 4, 17:
		return gmNamedCategory("material", "equipment_material", "装备材料")
	case 18, 19, 20:
		return gmNamedCategory("material", "decode_chip", "解码芯片")
	case 28:
		return gmNamedCategory("material", "remould_material", "重塑材料")
	case 29:
		return gmNamedCategory("material", "research_material", "深研素材")
	case 30:
		return gmNamedCategory("material", "research_tool", "深研工具")
	case 32:
		return gmNamedCategory("material", "super_cat_breach_stone", "超级猫球突破石")
	case 1:
		return gmNamedCategory("other", "monthly_card", "月卡")
	}
	return gmNamedCategory("other", "system_item", "系统道具")
}

func gmNamedCategory(category, subcategory, subcategoryName string) (string, string, string, string) {
	return category, gmRewardCategoryNameByID[category], subcategory, subcategoryName
}

func gmIsBoxShowType(showType int32) bool {
	switch showType {
	case 32, 55, 58, 74, 77, 79:
		return true
	default:
		return false
	}
}

func gmBoxSubcategoryName(showType int32) string {
	switch showType {
	case 10:
		return "资源礼包"
	case 32:
		return "补给箱"
	case 55:
		return "活动礼包"
	case 58:
		return "自选箱"
	case 69:
		return "每日补给"
	case 74:
		return "随机装备箱"
	case 77:
		return "福袋"
	case 79:
		return "自选礼包"
	default:
		return "礼包"
	}
}

func gmMaterialSubcategory(itemType, showType int32) (string, string) {
	switch showType {
	case 21:
		return "general_equipment_chip", "通用装备晶片"
	case 22:
		return "super_cat_strengthen_stone", "超级猫球强化石"
	case 23:
		return "weapon_chip", "火控系统晶片"
	case 24:
		return "energy_chip", "能源系统晶片"
	case 25:
		return "armor_chip", "装甲系统晶片"
	case 26:
		return "drive_chip", "推进系统晶片"
	case 27:
		return "aim_chip", "照准系统晶片"
	case 28:
		return "amplifier_chip", "驱动骨架晶片"
	case 37, 38:
		return "special_chip", "特殊晶片"
	case 86:
		return "research_material", "深研素材"
	case 87:
		return "research_tool", "深研工具"
	case 88:
		return "super_cat_breach_stone", "超级猫球突破石"
	}

	switch itemType {
	case 4, 17:
		return "equipment_material", "装备材料"
	case 10:
		return "growth_material", "养成材料"
	case 11:
		return "source_crystal", "源晶材料"
	case 12:
		return "research_key", "科研密钥"
	case 13:
		return "equipment_chip", "装备晶片"
	case 14, 15:
		return "armament_material", "武装材料"
	case 18, 19, 20:
		return "decode_chip", "解码芯片"
	case 23:
		return "decompose_material", "分解材料"
	case 24:
		return "substat_material", "词条材料"
	case 28:
		return "remould_material", "重塑材料"
	case 29:
		return "research_material", "深研素材"
	case 30:
		return "research_tool", "深研工具"
	case 32:
		return "super_cat_breach_stone", "超级猫球突破石"
	default:
		return "", ""
	}
}

func gmProfileCatalogCandidates(
	shows map[int32]*ItemShowConfig,
	ids []int32,
	domain GMRewardCatalogDomain,
	subcategory string,
	subcategoryName string,
	nameKeyPrefix string,
	approachKeyPrefix string,
) []GMRewardCatalogCandidate {
	out := make([]GMRewardCatalogCandidate, 0, len(ids))
	for _, id := range gmSortedUniqueIDs(ids) {
		item := gmCatalogCandidateFromShow(
			id,
			domain,
			shows[id],
			"profile",
			subcategory,
			subcategoryName,
		)
		idText := strconv.FormatInt(int64(id), 10)
		profileNameKey := nameKeyPrefix + idText
		item.NameKey = profileNameKey
		item.NameKeys = gmAppendUniqueString([]string{profileNameKey}, gmItemShowKey(id))
		if approachKeyPrefix != "" {
			item.DescriptionKeys = gmAppendUniqueString(item.DescriptionKeys, approachKeyPrefix+idText)
		}
		out = append(out, item)
	}
	return out
}

func gmAppendUniqueString(dst []string, val string) []string {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return dst
	}
	for _, existing := range dst {
		if existing == trimmed {
			return dst
		}
	}
	return append(dst, trimmed)
}

func gmFashionOwnerIDs() []int32 {
	out := make([]int32, 0, len(FashionOwnerTable))
	for id := range FashionOwnerTable {
		out = append(out, id)
	}
	return out
}

func gmFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func gmSortedMapIDs[T any](rows map[int32]*T) []int32 {
	out := make([]int32, 0, len(rows))
	for id := range rows {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func gmSortedUniqueIDs(ids []int32) []int32 {
	out := make([]int32, 0, len(ids))
	seen := make(map[int32]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

type gmArmorGirlTypeRow struct {
	Type int32 `json:"type"`
}

var (
	gmArmorGirlTypesOnce sync.Once
	gmArmorGirlTypes     map[int32]int32
	gmArmorGirlTypesErr  error
)

func gmArmorGirlTypeIndex() (map[int32]int32, error) {
	if mgr := PeekLoadedConfigManager(); mgr != nil {
		mgr.mu.RLock()
		ags := mgr.armorGirls
		loaded := mgr.isLoaded
		mgr.mu.RUnlock()
		if loaded && len(ags) > 0 {
			out := make(map[int32]int32, len(ags))
			for id, ag := range ags {
				if ag != nil && ag.Type > 0 {
					out[id] = ag.Type
				}
			}
			if len(out) > 0 {
				return out, nil
			}
		}
	}
	gmArmorGirlTypesOnce.Do(func() {
		dir, err := resolveAGConfigDir()
		if err != nil {
			gmArmorGirlTypesErr = err
			return
		}
		rows := make(map[int32]*gmArmorGirlTypeRow)
		path := filepath.Join(dir, "ArmorgirlData_Xls.json")
		if err := loadJSONMap(path, &rows); err != nil {
			gmArmorGirlTypesErr = fmt.Errorf("load ArmorgirlData types: %w", err)
			return
		}
		shard := filepath.Join(dir, "ArmorgirlData_Xls_1.json")
		if err := loadJSONMapMerge(shard, &rows); err != nil && !os.IsNotExist(err) {
			gmArmorGirlTypesErr = fmt.Errorf("load ArmorgirlData type shard: %w", err)
			return
		}
		gmArmorGirlTypes = make(map[int32]int32, len(rows))
		for id, row := range rows {
			if row != nil && row.Type > 0 {
				gmArmorGirlTypes[id] = row.Type
			}
		}
		if len(gmArmorGirlTypes) == 0 {
			gmArmorGirlTypesErr = fmt.Errorf("ArmorgirlData type index is empty")
		}
	})
	return gmArmorGirlTypes, gmArmorGirlTypesErr
}
