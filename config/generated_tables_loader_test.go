package config

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeSyntheticJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %s: %v", path, err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeSyntheticGzipJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	defer f.Close()
	gw := gzip.NewWriter(f)
	if err := json.NewEncoder(gw).Encode(v); err != nil {
		t.Fatalf("encode %s: %v", path, err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("close gzip %s: %v", path, err)
	}
}

func TestGeneratedTablesEmptyDirFallback(t *testing.T) {
	emptyDir := t.TempDir()
	t.Setenv("AGF_CONFIG_DIR", emptyDir)
	t.Setenv("AGF_DATA_DIR", "")
	t.Cleanup(func() {
		PreloadGeneratedTables()
	})

	PreloadGeneratedTables()

	if mgr := GetActivityFullManager(); mgr == nil || len(AllEventGoodsIDs()) != 0 {
		t.Fatalf("expected non-nil empty activity manager and empty goods")
	}
	if got := HandbookFavorVoiceGroupsFor(990001, 10); len(got) != 0 || IsFavorVoiceHandbookGroupID(990001) {
		t.Fatalf("expected empty handbook favor voice fallback, got %v", got)
	}
	if _, ok := GetConditionConfig(990001); ok {
		t.Fatalf("expected missing condition config")
	}
	if FashionDataTable == nil || PaymentDataTable == nil || MonthCardDataTable == nil {
		t.Fatalf("expected non-nil empty shop_fashion maps")
	}
	if _, ok := GetFashionData(990001); ok {
		t.Fatalf("expected missing fashion data")
	}
	if ChapterDataTable == nil || ChapterChestTable == nil || SectionToChapter == nil {
		t.Fatalf("expected non-nil empty story_drop maps")
	}
	if _, ok := GetAgStory(990001); ok {
		t.Fatalf("expected missing ag story")
	}
	if _, ok := GetGuildTask(990001); ok || len(SystemsFunctionOpenRows()) != 0 {
		t.Fatalf("expected empty systems tables")
	}
	if OptionGiftTable == nil || FashionOwnerTable == nil || FurnitureSuitPieces == nil {
		t.Fatalf("expected non-nil empty item_domain maps")
	}
	if IsAvatarID(990001) || IsAvatarFrameID(990001) || IsNamecardID(990001) || IsCommanderBGID(990001) || IsFurnishingID(990001) {
		t.Fatalf("expected false for unknown synthetic item domain IDs")
	}
}

func TestGeneratedTablesLoadSyntheticJSONAndGzip(t *testing.T) {
	cfgDir := t.TempDir()
	genDir := filepath.Join(cfgDir, "generated")
	t.Setenv("AGF_CONFIG_DIR", cfgDir)
	t.Setenv("AGF_DATA_DIR", "")
	t.Cleanup(func() {
		PreloadGeneratedTables()
	})

	writeSyntheticGzipJSONFile(t, filepath.Join(genDir, "activity_full_tables.json.gz"), activityFullEmbeddedPayload{
		EventMetas:    []ActivityFullEventMeta{{ID: 990001, Name: "SyntheticEvent", IsResident: 1, EventNumber: 1}},
		EventGoodsIDs: []int32{990101, 990102},
	})
	writeSyntheticJSONFile(t, filepath.Join(genDir, "handbook_favor_voice.json"), handbookFavorVoicePayload{
		ByEntityID: map[int32]FavorVoiceGroupSet{990002: {Lv6: 990601, Lv8: 990801, Lv10: 991001}},
		GroupIDs:   []int32{990601, 990801, 991001},
	})
	writeSyntheticGzipJSONFile(t, filepath.Join(genDir, "mothership_support_tables.json.gz"), mothershipSupportPayload{
		ConditionData: []ConditionConfig{{ID: 990003, Condition: "SyntheticCond", Params: []int32{10}}},
	})
	writeSyntheticJSONFile(t, filepath.Join(genDir, "shop_fashion_tables.json"), shopFashionPayload{
		FashionData: []FashionDataEntry{{ID: 9900040, Name: "SyntheticFashion", AgBelonging: 990004}},
		PaymentData: []PaymentDataEntry{{ID: 990005, GoodsID: "synthetic.sku.001", GoodsType: 1}},
	})
	writeSyntheticGzipJSONFile(t, filepath.Join(genDir, "story_drop_tables.json.gz"), storyDropPayload{
		ChapterData: []ChapterDataEntry{{ID: 990006, Type: 1, Sections: []int32{9906001}}},
		AgStory:     []AgStoryEntry{{ID: 990007, Favorability: 5, TaskID: 990701}},
	})
	writeSyntheticJSONFile(t, filepath.Join(genDir, "systems_full_tables.json"), systemsFullPayload{
		GuildTaskRows:     []GuildTaskEntry{{ID: 990008, FunType: 2}},
		RogueConfigValues: map[string][]int32{"SyntheticKey": {42}},
	})
	writeSyntheticJSONFile(t, filepath.Join(genDir, "item_domain_tables.json"), itemDomainPayload{
		OptionGift:          map[int32]OptionGiftConfig{990009: {ID: 990009, Type: 1, OptionReward: []int32{990901}}},
		FashionOwner:        map[int32]int32{9900040: 990004},
		AvatarIDs:           []int32{991001},
		AvatarFrameIDs:      []int32{991002},
		NamecardIDs:         []int32{991003},
		CommanderBGIDs:      []int32{991004},
		FurnishingIDs:       []int32{991005},
		FurnitureSuitPieces: map[int32][]int32{992001: {991005}},
	})

	PreloadGeneratedTables()

	if goods := AllEventGoodsIDs(); len(goods) != 2 || goods[0] != 990101 {
		t.Fatalf("unexpected activity event goods: %v", goods)
	}
	if mgr := GetActivityFullManager(); mgr == nil || len(mgr.residentActivities) != 1 {
		t.Fatalf("expected 1 resident activity in ActivityFullManager")
	}
	if groups := HandbookFavorVoiceGroupsFor(990002, 8); len(groups) != 2 || !IsFavorVoiceHandbookGroupID(991001) {
		t.Fatalf("unexpected handbook favor voice groups: %v", groups)
	}
	if cond, ok := GetConditionConfig(990003); !ok || cond.Condition != "SyntheticCond" {
		t.Fatalf("unexpected condition config: %+v ok=%v", cond, ok)
	}
	if fd, ok := GetFashionData(9900040); !ok || fd.AgBelonging != 990004 {
		t.Fatalf("unexpected fashion data: %+v ok=%v", fd, ok)
	}
	if pay, ok := GetPaymentData(990005); !ok || pay.GoodsID != "synthetic.sku.001" {
		t.Fatalf("unexpected payment data: %+v ok=%v", pay, ok)
	}
	if ch := ChapterDataTable[990006]; ch == nil || len(ch.Sections) != 1 || ch.Sections[0] != 9906001 {
		t.Fatalf("unexpected chapter data: %+v", ch)
	}
	if st, ok := GetAgStory(990007); !ok || st.TaskID != 990701 {
		t.Fatalf("unexpected ag story: %+v ok=%v", st, ok)
	}
	if gt, ok := GetGuildTask(990008); !ok || gt.FunType != 2 {
		t.Fatalf("unexpected guild task: %+v ok=%v", gt, ok)
	}
	if got := GetRogueConfigInt("SyntheticKey", 0); got != 42 {
		t.Fatalf("unexpected rogue config int: %d", got)
	}
	if opt, ok := GetOptionGift(990009); !ok || len(opt.OptionReward) != 1 || opt.OptionReward[0] != 990901 {
		t.Fatalf("unexpected option gift: %+v ok=%v", opt, ok)
	}
	if owner, ok := FashionOwnerOf(9900040); !ok || owner != 990004 {
		t.Fatalf("unexpected fashion owner: %d ok=%v", owner, ok)
	}
	if !IsAvatarID(991001) || !IsAvatarFrameID(991002) || !IsNamecardID(991003) || !IsCommanderBGID(991004) || !IsFurnishingID(991005) {
		t.Fatalf("expected synthetic item domain IDs to match")
	}
}

func TestEnrichGoodsRandomMetaFromLua(t *testing.T) {
	cfgDir := t.TempDir()
	luaPath := filepath.Join(cfgDir, "GoodsData_Xls.lua")
	luaContent := `local GoodsData_Xls = {}
["990101"]={id=990101,goldNumberMin=2,randomPoolLimit={},randomBonusLvl=0},
["990102"]={id=990102,goldNumberMin=0,randomPoolLimit={995001,995002},randomBonusLvl=3},
return GoodsData_Xls
`
	if err := os.WriteFile(luaPath, []byte(luaContent), 0o644); err != nil {
		t.Fatalf("write synthetic GoodsData_Xls.lua: %v", err)
	}
	goods := map[int32]*GoodsConfig{
		990101: {ID: 990101},
		990102: {ID: 990102},
	}
	filled, src := enrichGoodsStagFromLua(cfgDir, goods)
	if filled != 2 || src != luaPath {
		t.Fatalf("expected filled=2 from %s, got filled=%d src=%q", luaPath, filled, src)
	}
	if goods[990101].GoldNumberMin != 2 {
		t.Fatalf("expected GoldNumberMin=2, got %d", goods[990101].GoldNumberMin)
	}
	if goods[990102].RandomBonusLvl != 3 || len(goods[990102].RandomPoolLimit) != 2 || goods[990102].RandomPoolLimit[0] != 995001 {
		t.Fatalf("unexpected random meta for 990102: %+v", goods[990102])
	}
}
