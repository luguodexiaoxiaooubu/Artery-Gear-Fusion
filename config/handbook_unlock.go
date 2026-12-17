package config

// t9 图鉴 handbook 事件解锁组（UnlockData_Xls 的 unlockContentType11 部分）。
//
// 为什么必须单独落表：图鉴页 (x/y) 的唯一数据链是
//
//	HANDBOOKGROUP.id -> 客户端 UnlockData_Xls[type] -> HandbookDataManager.AddData
//	-> m_HandbookData[11][eventId] = time
//
// （work/device_lua_all/HandbookDataManager.lua:399-497；详见
// docs/agent_cache/module_notes/handbook_unlock_path.md §2-§6）
// 而 server/data/config 里从来只有 HandbookentryData_Xls（图鉴条目 1..995），
// 没有 UnlockData_Xls；client_dump/configs 的导出又丢了 unlockContentType* 列。
// 于是服务端只能下发 195 个 contentType 含 1（AG）的解锁组，与含 11（EVENT）的
// 组交集为空 —— 主线图鉴因此恒显示 0/7（用户实测口径）。
//
// 真源与导出一律走 work/_gen_handbook_unlock.py（从明文 Lua 解析），
// 不得手工编辑 server/data/config/HandbookUnlockGroup_Xls.json。

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
)

// HandbookUnlockGroupConfig 是一行图鉴事件解锁组。
//
//   - ID         解锁组 id，即客户端 HANDBOOKGROUP.id，同时也是主线/活动关卡的
//     sectionId（第一章 7 组 16100101/16900101..16900105/16100110
//     与 2008 ChapterInfo.sections、2003/2010 结算的 sectionId 一一对应）
//   - ContentType 该组的全部 content 类型（1=AG 2=时装箱 7=词条 10=CG 11=EVENT …），仅供排查；
//     服务端不按它判定，判定只看 HasContent()
//   - EventIDs   unlockContentType11 的事件 id 列表（HandbookeventData_Xls.id）。
//     客户端拿到组后把这些 id 全部写成已解锁。
//   - CGIDs      unlockContentType10 的 CG 事件 id 列表（HandbookcgeventData_Xls.id）。
//     第九章 16100810 / 第三章 16100210 / 4 个活动关等 type10-only 组只有这一列；
//     旧加载器把 EventIDs 为空的行删掉，导致通关后登录/10017/10011 都不下发。
//   - EntryIDs   unlockContentType7 的词条 id 列表（HandbookentryData_Xls.id）。
//     1-7 (16100107) / 4-10 (16100410) / 5-10 (16100510) 等纯词条组只有这一列。
type HandbookUnlockGroupConfig struct {
	ID          int32   `json:"id"`
	ContentType []int32 `json:"contentType"`
	EventIDs    []int32 `json:"eventIds"`
	CGIDs       []int32 `json:"cgIds"`
	EntryIDs    []int32 `json:"entryIds"`
}

// HasContent 报告该组是否至少解锁一个图鉴内容（EVENT、CG 或词条 ENTRY）。
//
// 客户端 HandbookDataManager.AddData 按 UnlockData_Xls[type] 展开，EventIDs 为空
// 但 CGIDs 或 EntryIDs 非空的组同样必须下发；加载器/组装器/增量器一律以本方法为准，
// 不再使用 len(EventIDs)>0（P0/P1-A 根因）。
func (g *HandbookUnlockGroupConfig) HasContent() bool {
	if g == nil {
		return false
	}
	return len(g.EventIDs) > 0 || len(g.CGIDs) > 0 || len(g.EntryIDs) > 0
}

func (m *ConfigManager) loadHandbookUnlockGroupsLocked(dir string) error {
	groups := make(map[int32]*HandbookUnlockGroupConfig)
	if err := loadJSONMap(filepath.Join(dir, "HandbookUnlockGroup_Xls.json"), &groups); err != nil {
		if os.IsNotExist(err) {
			m.handbookUnlockGroups = groups
			log.Printf("[CONFIG] HandbookUnlockGroup_Xls 缺失：图鉴事件组不下发（主线图鉴停在未解锁）")
			return nil
		}
		return fmt.Errorf("failed to load HandbookUnlockGroup: %w", err)
	}
	kept, dropped := 0, 0
	for id, g := range groups {
		// 防御：缺 id / 既无事件 id 又无 CG id 的行不参与下发（AddData 对空组是空操作）。
		if g == nil || !g.HasContent() || id <= 0 {
			delete(groups, id)
			dropped++
			continue
		}
		if g.ID == 0 {
			g.ID = id
		}
		kept++
	}
	m.handbookUnlockGroups = groups
	log.Printf("[CONFIG] HandbookUnlockGroup_Xls 图鉴事件解锁组 %d 组（丢弃空行 %d）", kept, dropped)
	return nil
}

// GetHandbookUnlockGroup 按解锁组 id 查一行。
func (m *ConfigManager) GetHandbookUnlockGroup(id int32) (*HandbookUnlockGroupConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	g, ok := m.handbookUnlockGroups[id]
	return g, ok
}

// HandbookUnlockGroups 返回全部图鉴事件解锁组，按 id 升序（确定性下发顺序）。
//
// 返回切片副本：调用方（登录/10017 组装）会遍历它，不受加载期 map 变更影响。
func (m *ConfigManager) HandbookUnlockGroups() []*HandbookUnlockGroupConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.handbookUnlockGroupsSorted)
	}
	return buildSortedHandbookUnlockGroups(m.handbookUnlockGroups)
}

// HandbookEventGroupCount 返回已加载的图鉴事件解锁组数量（0 表示表缺失或未加载）。
func (m *ConfigManager) HandbookEventGroupCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, g := range m.handbookUnlockGroups {
		if g != nil && g.HasContent() {
			n++
		}
	}
	return n
}

// HandbookUniversalGroupID 是 UnlockData_Xls 中承载全量音乐鉴赏（type=13）、
// 基础词条（type=7）与初始 CG（type=10）的通用初始解锁组 ID。
const HandbookUniversalGroupID int32 = 99999999

// handbookAGGroupByTableID 映射普通/联动/猫球战姬 TableID 到 UnlockData_Xls 的图鉴组 id（unlockContentType1）。
var handbookAGGroupByTableID = map[int32]int32{
	10000001: 1, 10000002: 2, 10000003: 3, 10000004: 4, 10000005: 5, 10000006: 6,
	10000007: 7, 10000008: 8, 10000009: 9, 10000011: 11, 10000012: 12, 10000013: 13,
	10000014: 14, 10000015: 15, 10000016: 16, 10000017: 17, 10000019: 19, 10000020: 20,
	10000021: 21, 10000023: 23, 10000024: 24, 10000025: 25, 10000026: 26, 10000027: 27,
	10000028: 28, 10000030: 30, 10000031: 31, 10000032: 32, 10000033: 33, 10000034: 34,
	10000035: 35, 10000036: 36, 10000037: 37, 10000038: 38, 10000039: 39, 10000041: 41,
	10000042: 42, 10000043: 43, 10000044: 44, 10000046: 46, 10000047: 47, 10000048: 48,
	10000049: 49, 10000050: 50, 10000051: 51, 10000052: 52, 10000053: 53, 10000055: 55,
	10000056: 56, 10000057: 57, 10000058: 58, 10000059: 59, 10000060: 60, 10000061: 61,
	10000062: 62, 10000063: 63, 10000064: 64, 10000065: 65, 10000066: 66, 10000067: 67,
	10000068: 68, 10000069: 69, 10000070: 70, 10000071: 71, 10000073: 73, 10000074: 74,
	10000075: 75, 10000076: 76, 10000077: 77, 10000078: 78, 10000079: 79, 10000080: 80,
	10000081: 81, 10000082: 82, 10000083: 83, 10000085: 85, 10000086: 86, 10000090: 90,
	10000093: 93, 10000094: 94, 10000095: 95, 10000096: 96, 10000097: 97, 10000098: 98,
	10000099: 99, 10000100: 100, 10000101: 101, 10000102: 102, 10000104: 104, 10000105: 105,
	10000106: 106, 10000107: 107, 10000108: 108, 10000109: 109, 10000110: 110, 10000111: 111,
	10000112: 112, 10000113: 113, 10000114: 114, 10000115: 115, 10000119: 119, 10000120: 120,
	10000124: 124, 10000126: 126, 10000127: 127, 10000128: 128, 10000129: 129, 10000130: 130,
	10000138: 138, 10000139: 139, 10000140: 140, 10000141: 141, 10000143: 143, 10000144: 144,
	10000146: 146, 10000147: 147, 10000155: 155, 10000156: 156, 10000157: 157, 10000158: 158,
	10000160: 160, 10000161: 161, 10000162: 162, 10000165: 165, 10000166: 166, 10000167: 167,
	10000168: 168, 10000169: 169, 10000170: 170, 10000172: 172, 10000174: 174, 10000176: 176,
	10000178: 178, 10000179: 179, 10000183: 183, 10000185: 185, 10000190: 190, 10000191: 191,
	10000192: 192, 10000193: 193, 10000197: 197, 10000198: 198, 10000201: 201, 10000215: 215,
	10000216: 216, 10000217: 217, 10000218: 218, 10000219: 219, 10000220: 220, 10000221: 221,
	10000222: 222, 10040001: 4001, 10040002: 4002, 10040003: 4003, 10040011: 4011, 10040012: 4012,
	10040013: 4013, 10040014: 4014, 10040015: 4015, 10040016: 4016, 10040021: 4021, 10040022: 4022,
	10040023: 4023, 10040024: 4024, 10040025: 4025, 10040026: 4026, 10040027: 4027, 10040031: 4031,
	10040041: 4041, 10040051: 4051, 10040052: 4052, 10040053: 4053, 10060015: 16015, 10060016: 16016,
	10060017: 16017, 10060047: 16047, 10060048: 16048, 10060049: 16049, 10060050: 16050, 10060051: 16051,
	10060052: 16052, 10060053: 16053, 10060054: 16054, 10060055: 16055, 10060056: 16056, 10060057: 16057,
	10060058: 16058, 10060065: 16065, 10060066: 16066, 10080010: 18010, 10080011: 18011, 10080012: 18012,
	10080029: 18029, 10080030: 18030, 10080031: 18031,
}

// handbookSupportGroupByID 映射支援战姬 SupportagData_Xls.id 到 UnlockData_Xls 的图鉴组 id（unlockContentType5）。
var handbookSupportGroupByID = map[int32]int32{
	21000001: 21001, 21000002: 21002, 21000003: 21003, 22000001: 22001,
	22000002: 22002, 23000001: 23001, 23000002: 23002, 23000003: 23003,
}

// handbookOathPlotGroupByAGTableID 映射战姬 TableID 到 UnlockData_Xls 的誓约剧情图鉴组 id（unlockContentType14）。
var handbookOathPlotGroupByAGTableID = map[int32]int32{
	10000001: 1000111, 10000002: 1000211, 10000003: 1000311, 10000004: 1000411, 10000005: 1000511, 10000006: 1000611,
	10000007: 1000711, 10000008: 1000811, 10000009: 1000911, 10000011: 1001111, 10000012: 1001211, 10000013: 1001311,
	10000014: 1001411, 10000015: 1001511, 10000016: 1001611, 10000017: 1001711, 10000019: 1001911, 10000020: 1002011,
	10000021: 1002111, 10000023: 1002311, 10000024: 1002411, 10000025: 1002511, 10000026: 1002611, 10000027: 1002711,
	10000028: 1002811, 10000030: 1003011, 10000031: 1003111, 10000032: 1003211, 10000033: 1003311, 10000034: 1003411,
	10000035: 1003511, 10000036: 1003611, 10000037: 1003711, 10000038: 1003811, 10000039: 1003911, 10000041: 1004111,
	10000042: 1004211, 10000043: 1004311, 10000044: 1004411, 10000046: 1004611, 10000047: 1004711, 10000048: 1004811,
	10000049: 1004911, 10000050: 1005011, 10000051: 1005111, 10000052: 1005211, 10000053: 1005311, 10000055: 1005511,
	10000056: 1005611, 10000057: 1005711, 10000058: 1005811, 10000059: 1005911, 10000060: 1006011, 10000061: 1006111,
	10000062: 1006211, 10000063: 1006311, 10000064: 1006411, 10000065: 1006511, 10000066: 1006611, 10000067: 1006711,
	10000068: 1006811, 10000069: 1006911, 10000070: 1007011, 10000071: 1007111, 10000073: 1007311, 10000074: 1007411,
	10000075: 1007511, 10000076: 1007611, 10000077: 1007711, 10000078: 1007811, 10000079: 1007911, 10000080: 1008011,
	10000081: 1008111, 10000082: 1008211, 10000083: 1008311, 10000085: 1008511, 10000086: 1008611, 10000090: 1009011,
	10000093: 1009311, 10000094: 1009411, 10000095: 1009511, 10000096: 1009611, 10000097: 1009711, 10000098: 1009811,
	10000099: 1009911, 10000100: 1010011, 10000101: 1010111, 10000102: 1010211, 10000104: 1010411, 10000105: 1010511,
	10000106: 1010611, 10000107: 1010711, 10000108: 1010811, 10000109: 1010911, 10000110: 1011011, 10000111: 1011111,
	10000112: 1011211, 10000113: 1011311, 10000114: 1011411, 10000115: 1011511, 10000119: 1011911, 10000120: 1012011,
	10000124: 1012411, 10000126: 1012611, 10000127: 1012711, 10000128: 1012811, 10000129: 1012911, 10000130: 1013011,
	10000138: 1013811, 10000139: 1013911, 10000140: 1014011, 10000141: 1014111, 10000143: 1014311, 10000144: 1014411,
	10000146: 1014611, 10000147: 1014711, 10000155: 1015511, 10000156: 1015611, 10000157: 1015711, 10000158: 1015811,
	10000160: 1016011, 10000161: 1016111, 10000162: 1016211, 10000165: 1016511, 10000166: 1016611, 10000167: 1016711,
	10000168: 1016811, 10000169: 1016911, 10000170: 1017011, 10000172: 1017211, 10000174: 1017411, 10000176: 1017611,
	10000178: 1017811, 10000179: 1017911, 10000183: 1018311, 10000185: 1018511, 10000190: 1019011, 10000191: 1019111,
	10000192: 1019211, 10000193: 1019311, 10000197: 1019711, 10000198: 1019811, 10000201: 1020111, 10000215: 1021511,
	10000216: 1021611, 10000217: 1021711, 10000218: 1021811, 10000219: 1021911, 10000220: 1022011, 10000221: 1022111,
	10000222: 1022211,
}

// HandbookAGGroupIDForTableID 返回战姬配置 TableID 对应的图鉴组 id。
func HandbookAGGroupIDForTableID(tableID int32) (int32, bool) {
	gid, ok := handbookAGGroupByTableID[tableID]
	return gid, ok
}

// HandbookSupportGroupIDForID 返回支援战姬配置 id 对应的图鉴组 id。
func HandbookSupportGroupIDForID(supportID int32) (int32, bool) {
	gid, ok := handbookSupportGroupByID[supportID]
	return gid, ok
}

// HandbookOathPlotGroupIDForAG 返回战姬配置 TableID 对应的誓约剧情图鉴组 id。
func HandbookOathPlotGroupIDForAG(tableID int32) (int32, bool) {
	gid, ok := handbookOathPlotGroupByAGTableID[tableID]
	return gid, ok
}

var (
	handbookGroupSetsOnce    sync.Once
	handbookAGGroupIDSet     map[int32]bool
	handbookOathGroupIDSet   map[int32]bool
	handbookSupportGroupOnce sync.Once
	handbookSupportGroupSet  map[int32]bool
)

func ensureHandbookGroupSets() {
	handbookGroupSetsOnce.Do(func() {
		agSet := make(map[int32]bool, len(handbookAGGroupByTableID))
		for _, gid := range handbookAGGroupByTableID {
			if gid > 0 {
				agSet[gid] = true
			}
		}
		oathSet := make(map[int32]bool, len(handbookOathPlotGroupByAGTableID))
		for _, gid := range handbookOathPlotGroupByAGTableID {
			if gid > 0 {
				oathSet[gid] = true
			}
		}
		handbookAGGroupIDSet = agSet
		handbookOathGroupIDSet = oathSet
	})
}

// IsAGHandbookGroupID 报告 gid 是否属于 UnlockData_Xls 的战姬拥有图鉴组（unlockContentType1）。
func IsAGHandbookGroupID(gid int32) bool {
	if gid <= 0 {
		return false
	}
	ensureHandbookGroupSets()
	return handbookAGGroupIDSet[gid]
}

// IsOathPlotHandbookGroupID 报告 gid 是否属于 UnlockData_Xls 的誓约剧情图鉴组（unlockContentType14）。
func IsOathPlotHandbookGroupID(gid int32) bool {
	if gid <= 0 {
		return false
	}
	ensureHandbookGroupSets()
	return handbookOathGroupIDSet[gid]
}

// IsSupportHandbookGroupID 报告 gid 是否属于支援战姬静态映射的图鉴组（unlockContentType5）。
func IsSupportHandbookGroupID(gid int32) bool {
	if gid <= 0 {
		return false
	}
	handbookSupportGroupOnce.Do(func() {
		supSet := make(map[int32]bool, len(handbookSupportGroupByID))
		for _, sgid := range handbookSupportGroupByID {
			if sgid > 0 {
				supSet[sgid] = true
			}
		}
		handbookSupportGroupSet = supSet
	})
	return handbookSupportGroupSet[gid]
}

// ---- 非 section 同号的特殊图鉴组（P1 真源核实）----
//
// UnlockData 里有 6 个 type10-only 组的组 id 不是 SectionData 主键：
//   - 20230001「猫球叛乱」：客户端 Locktips = 完成猫球崛起1-3解锁；
//     猫球崛起 I 的活动章 7401 的 1-3 战斗关是 16400952（SectionData，chapter=7401），
//     因此该 CG 组按 16400952 的 Pass 门控，而不是按 20230001 查节表。
//   - 20340001/20380001/30320000/30330001/30340001 是活动签到/翻牌的「相簿记录」道具：
//     客户端 Locktips 分别为 获取“相簿记录” / 获得道具“万圣节相簿记录” /
//     获取“魔法少女的一瞬” / 获取“岁序更新回忆卡” / 获取“和她的悠闲午后”解锁，
//     道具 id 见 ItemlistData_Xls（60000644/60000475/60000469/60000476/60000481）。
//     这些组没有节表可门控，按「背包持有对应道具」自动补组；道具未获得不提前下发。
var handbookGroupSectionOverride = map[int32]int32{
	20230001: 16400952,
}

var handbookGroupItemOverride = map[int32]int32{
	20340001: 60000644, // 相簿记录
	20380001: 60000475, // 万圣节相簿记录
	30320000: 60000469, // 魔法少女的一瞬
	30330001: 60000476, // 岁序更新回忆卡
	30340001: 60000481, // 和她的悠闲午后
}

// HandbookGroupGateSection 返回特殊 CG 组应门控的关卡 id（默认组 id 本身同号）。
func HandbookGroupGateSection(groupID int32) (int32, bool) {
	sec, ok := handbookGroupSectionOverride[groupID]
	return sec, ok
}

// HandbookGroupGateItem 返回特殊 CG 组对应的解锁道具 id（无则 false）。
func HandbookGroupGateItem(groupID int32) (int32, bool) {
	item, ok := handbookGroupItemOverride[groupID]
	return item, ok
}

// HandbookGroupForGatedSection 反向查「某关卡 Pass 时应增量下发的特殊 CG 组」。
// 例如 16400952（猫球崛起1-3）通关后要下发 20230001，而不是 16400952 本身。
func HandbookGroupForGatedSection(sectionID int32) (int32, bool) {
	for gid, sec := range handbookGroupSectionOverride {
		if sec == sectionID {
			return gid, true
		}
	}
	return 0, false
}
