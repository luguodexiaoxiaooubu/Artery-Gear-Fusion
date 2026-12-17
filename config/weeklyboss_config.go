package config

// ============================================================================
// t12 异化航点（周 BOSS / WeeklyBoss，客户端 2005 Pve_S2C.weeklyBoss 唯一数据源）
//
// 客户端链路（铁律 4 完整边界精读）：
//   - client_dump/lua/Data/PveDataManager.lua:169-170 只有
//     Utility.GetStringLength(tostring(msg.weeklyBoss))>0 时才整块覆盖
//     PveData.weeklyBoss ⇒ 服务端必须下发**完整**结构，不能下发半截。
//   - client_dump/lua/UI/UIWeekBoss/UIWeekBossCtrl.lua:76-144 InitData：
//     :83 m_GroupID = weeklyBoss.id，:84 group = WeeklybossgroupData_Xls.GetExcelData(id)
//     → :143 group.audioId（id=0 时 group nil，必崩）
//     :86-88 chapterlevels 由 waypointLevel[i].id 组装，:265 m_Count = #chapterlevels
//   - 同文件 :376-389 ShowRecoAGGrid 恒刷新 3 格（temp={1,2,3}），
//     :492 每格读 m_RecommendAGList[index].agId ⇒ recommendAG 必须 ≥3 条
//   - 同文件 :570-644 Showchapter：:572 WeeklybossData_Xls[levelId] →
//     :603-606 sectionData = GetWeeklyBossWayPointLevelById(levelId) →
//     BuffstateData_Xls[sectionData.buffId] → ItemshowData_Xls[buffData.buffItemShow]
//     → I18n "weeklyboss_randombuff_type_"..sectionData.buffTarget .. Itemshow_description
//     三处**都没有 nil 守卫** ⇒ buffId 必须是 BuffstateData 里真实存在的行，
//     buffTarget 必须是 21/22/23（I18nData_Xls_1.lua:11763-11765 只定义这三个）。
//   - 同文件 :196-213 ShowMopUpReward :209 读
//     WeeklyBossdata().waypointLevel[1].id ⇒ waypointLevel 必须非空。
//
// 配表真源（client_dump/lua/Game/Excel/*_Xls.lua，经 tools/lua_excel_to_json.py
// 转换到 server/data/config/*_Xls.json，逐行核对一致）：
//   - WeeklybossgroupData_Xls  15 行：{id, note, type, leves, bg, nextbg, audioId,
//     start, section, time, pointRewardId}。group1-10 type=1（每组 5 关，
//     leves=1001..10005），group11-15 type=2（leves 仍取 5 关 11001..15005，
//     另有 11011..15015 十行同组但不在 leves 里）。
//     section 是「下一组」的组号（group15 section=0 表示链尾）。
//   - WeeklybossData_Xls       100 行：{id, group, enterCost, power, code, enemys,
//     unlockId, scene, battleId, bossDisplay, rewardId, serverRewardid,
//     combatBuff, mopupLevel, mopupReward, pointRewardId, Recommendteam, ...}
//   - WeeklybossrecommendData_Xls 3 行：{id, recoAG, buff}；buff 是
//     BuffseverData_Xls 的 key（50900164/165/166 = {atk, 300} ⇒ 客户端
//     math.floor(300/10).."%" = "30%"）。
//
// 【不存在真源、必须规则推导的两点 —— 已在日志中显式标注】
//   1) 「本周是哪一组」是运营数据，工作区无任何周次表、captures/ 亦不存在。
//      这里按「周序号 % 组数」确定性选组，保证同一周内多次 2005 结果一致。
//   2) 逐关 buffId（异化因子）没有关卡↔因子映射表：
//      WeeklybossbuffgroupData_Xls 全 15 行只有 id（空表），
//      WeeklybossrandomgroupData_Xls 的 id（11001..）在 BuffstateData 里不存在
//      且全仓无消费点，WeeklybossData.combatBuff ≡ 组号（与 recommendData 的
//      id 空间不同）。因此只能在**真实存在的异化因子 id**（ItemshowData 中
//      name=="异化因子" 的 75 条 50504xxx/50506xxx，BuffstateData 全部命中且
//      buffItemShow=自身）内做确定性选取，绝不发明 id。
// ============================================================================

import (
	"fmt"
	"path/filepath"
	"sort"
)

// WeeklyBossLevelConfig 对应 WeeklybossData_Xls 的一行（异化航点的一关）。
type WeeklyBossLevelConfig struct {
	ID    int32 `json:"id"`
	Group int32 `json:"group"`
	// EnterCost 是 ItemcostData_Xls 的主键（客户端 Showchapter :585 用它取消耗，
	// 缺行会 nil 索引崩溃）。实测 66207001 的 moneyCost = [{1009, 0}] ⇒ 0 消耗。
	EnterCost LooseIntList `json:"enterCost"`
	// Power 是推荐战力（客户端 :608 text_LevelNum 直接显示）。
	Power int32 `json:"power"`
	// Code 是关号文案（"1".."5"），客户端 RefreshCell :452 用作标题。
	Code string `json:"code"`
	// Bg / TitleBg / ResultImage / Icon / Bgm 是客户端展示资源名。
	Bg          string `json:"bg"`
	TitleBg     string `json:"titlebg"`
	ResultImage string `json:"resultImage"`
	Icon        string `json:"icon"`
	Bgm         string `json:"bgm"`
	// Enemys 是出场怪物 id，BossDisplay 是立绘 id（客户端 :573-575 查
	// EnemyData_Xls / ShowenemyData_Xls，缺行会 nil 崩）。
	Enemys      LooseIntList `json:"enemys"`
	BossDisplay int32        `json:"bossDisplay"`
	// UnlockID 是下一关 id（0 = 该组末关，或 group11-15 的高难关）。
	UnlockID int32 `json:"unlockId"`
	// Scene / BattleID 是进图真源（不走 MapData_Xls）。
	Scene    string `json:"scene"`
	BattleID int32  `json:"battleId"`
	// RewardID 是客户端奖励预览列（:609 ShowRewardGrid，恒展示 3 格）。
	RewardID []RewardAmount `json:"rewardId"`
	// ServerRewardID 是服务端掉落池 id（RewardpoolData_Xls.rewardPool）。
	// 实测每关都是 [<组专属池 68801xx>, 770041] 或仅 [770041]。
	ServerRewardID LooseIntList `json:"serverRewardid"`
	// CombatBuff 是本关的「异化因子组」编号（实测 group1 五关全 1 …
	// group15 十关全 15，即等于组号）。
	//
	// 【t16 D4：这是真实玩法缺口，不是「不需要」】
	// 配置已装载但**当前没有任何代码消费它**：
	//   - 客户端：`grep -rli combatbuff client_dump/lua` 只命中配表本身
	//     （Game/Excel/WeeklybossData_Xls.lua），Lua 逻辑层零引用 ⇒ 客户端
	//     不靠它做任何表现。
	//   - 服务端：`grep -rni combatbuff --include=*.go server/` 只命中本结构体
	//     与 combat 包里无关的 CombatBuff 类型；server/data/config 全表扫描也只有
	//     WeeklybossData_Xls.json 带这一列。
	//   - 战斗装配链（network/tcp_cmd_section.go 定格 SquadInput →
	//     network/tcp_cmd_battle.go:237 combat.NewCombatEngineFromSquad）**没有
	//     任何关卡级/玩法级 BUFF 入参**，combat.NewCombatEngineFromSquad 的签名
	//     （server/combat/squad_engine.go:67）里没有 buff 参数。
	// 也就是说「异化航点关卡按 combatBuff 给敌我上因子」这条玩法在服务端**未实现**：
	// combat 包本身有通用入口 combat.(*CombatEngine).ApplyBuff
	// （server/combat/buff_apply.go:29），但没有任何调用方从配表读 combatBuff 施加。
	// 影响：异化航点关卡的战斗数值与主线关一致（少了这一层因子 BUFF）。
	// 本轮（t16）只如实登记缺口与挂点，**不实现**（缺真源：combatBuff→具体
	// BuffSpec 的映射表在工作区不存在，硬套等于发明战斗数值）。
	CombatBuff int32 `json:"combatBuff"`
	// MopupLevel 是**扫荡提示文案的参照关**，不是发奖池来源（t16 D2）。
	//
	// 实测：group1 五关全是 -1；group2 五关都是 1005；group3 的 3001-3004=1005、
	// 3005=2005；即「本组第 1 关指向上一组末关、第 5 关指向再上一组末关」；
	// group11-15 各 10 关（11001..11015 与 11011..11015），例如 13005 指向自身。
	//
	// 客户端唯一消费点 UIWeekBossCtrl.lua:270-286 用它拼「下周首次进入异化航点
	// 时会自动扫荡到 X」的提示文案（I18n WeeklyBoss_Sweep_tips =
	// "※下周首次进入异化航点时，会自动扫荡到 %s"，I18nData_Xls_2.lua:5808）：
	//   :274 mopupLevel == -1      -> 文案取 1001
	//   :276 mopupLevel == 13005   -> 文案取 14001（特判）
	//   :279-283 其它              -> 取 mopupLevel 所在组的 section 组的 start
	// 三处都有 nil 保护，不会因缺行崩。
	// ⇒ 服务端计算 16001 奖励时**不得**改成读本字段指向的关的 mopupReward。
	MopupLevel int32 `json:"mopupLevel"`
	// MopupReward 是自动扫荡的**实际奖励池**（16001 唯一奖池真源）。
	// 配表事实：全表只有 group1-10 末关非空 = 1005/2005/…/10005，
	// 池 id 6881101..6881110；group11-15 的 50 个关卡 id 一个都没配。
	MopupReward LooseIntList `json:"mopupReward"`
	// PointRewardID 是累计通关奖励（组表侧也有一份同名列）。
	PointRewardID []RewardAmount `json:"pointRewardId"`
	// RecommendTeam 为 1 时客户端显示「推荐队伍」按钮（:634-642）。
	RecommendTeam int32 `json:"Recommendteam"`
}

// WeeklyBossGroupConfig 对应 WeeklybossgroupData_Xls 的一行（一个「航点」大组）。
type WeeklyBossGroupConfig struct {
	ID    int32        `json:"id"`
	Note  string       `json:"note"`
	Type  int32        `json:"type"`
	Leves LooseIntList `json:"leves"`
	// Start 是组的首关，Section 是「下一组」的组号（0 = 链尾）。
	Start   int32 `json:"start"`
	Section int32 `json:"section"`
	// Time 实测恒 2，语义不明、无消费点，保留原值。
	Time    int32  `json:"time"`
	Bg      string `json:"bg"`
	NextBg  string `json:"nextbg"`
	AudioID int32  `json:"audioId"`
	// PointRewardID 是该组的累计通关奖励。
	PointRewardID []RewardAmount `json:"pointRewardId"`
}

// WeeklyBossRecommendConfig 对应 WeeklybossrecommendData_Xls 的一行。
//
// RecoAG 是推荐战姬 TableID 列表（客户端只取前 3 格展示）；
// Buff 是 BuffseverData_Xls 的 key（客户端 :496/:497 取 propVal/10 显示）。
type WeeklyBossRecommendConfig struct {
	ID     int32        `json:"id"`
	RecoAG LooseIntList `json:"recoAG"`
	Buff   LooseIntList `json:"buff"`
}

// loadWeeklyBossConfigs 加载异化航点三张表并建反查索引。
//
// 行数下限按真源硬对账（100/15/3），配表被截断时直接失败 —— 2005 的
// waypointLevel 是客户端 UIWeekBoss 的唯一数据源，半截表比没有表更危险：
// group.leves 缺项会让 chapterlevels 少几格，:270-286 的扫荡提示链
// （mopupLevel → group → section → start）会取到 nil 并崩。
func (m *ConfigManager) loadWeeklyBossConfigs(actualDir string) error {
	tabs := []error{
		loadHomeTable(filepath.Join(actualDir, "WeeklybossData_Xls.json"), &m.weeklyBossLevels, "WeeklybossData_Xls", 100),
		loadHomeTable(filepath.Join(actualDir, "WeeklybossgroupData_Xls.json"), &m.weeklyBossGroups, "WeeklybossgroupData_Xls", 15),
		loadHomeTable(filepath.Join(actualDir, "WeeklybossrecommendData_Xls.json"), &m.weeklyBossRecommends, "WeeklybossrecommendData_Xls", 3),
	}
	for _, err := range tabs {
		if err != nil {
			return err
		}
	}

	// 反查 1：组号升序（「本周是哪一组」的取模基准，必须稳定）。
	m.weeklyBossGroupIDs = make([]int32, 0, len(m.weeklyBossGroups))
	for id := range m.weeklyBossGroups {
		m.weeklyBossGroupIDs = append(m.weeklyBossGroupIDs, id)
	}
	sort.Slice(m.weeklyBossGroupIDs, func(i, j int) bool { return m.weeklyBossGroupIDs[i] < m.weeklyBossGroupIDs[j] })

	// 反查 2：组号 -> 该组关卡（leves 顺序；leves 缺失时退回 unlockId 链）。
	m.weeklyBossLevelsByGroup = make(map[int32][]int32, len(m.weeklyBossGroups))
	for _, gid := range m.weeklyBossGroupIDs {
		grp := m.weeklyBossGroups[gid]
		if grp == nil {
			continue
		}
		var ids []int32
		for _, lv := range grp.Leves {
			if _, ok := m.weeklyBossLevels[lv]; ok {
				ids = append(ids, lv)
			}
		}
		if len(ids) == 0 {
			ids = weeklyBossChain(m.weeklyBossLevels, grp.Start)
		}
		m.weeklyBossLevelsByGroup[gid] = ids
	}

	// 反查 3：异化因子 id 全集（客户端 Showchapter :603-606 三连取值的安全域）。
	//
	// 口径：ItemshowData 中 name=="异化因子" 的行。实测 75 条
	// （50504001..50506221），BuffstateData 全部命中且 buffItemShow=自身，
	// I18n Itemshow_description_<id> 也全部存在（0 缺失）。
	m.weeklyBossFactorIDs = m.weeklyBossFactorIDs[:0]
	for id, row := range m.itemShow {
		if row != nil && row.Name == "异化因子" {
			m.weeklyBossFactorIDs = append(m.weeklyBossFactorIDs, id)
		}
	}
	sort.Slice(m.weeklyBossFactorIDs, func(i, j int) bool { return m.weeklyBossFactorIDs[i] < m.weeklyBossFactorIDs[j] })
	return nil
}

// weeklyBossChain 沿 unlockId 枚举一条关卡链（leves 缺失时的兜底）。
//
// group11-15 的高难关 unlockId 全为 0（每组自成一段），因此链长会停在 1，
// 这正是配表事实，不做补齐。
func weeklyBossChain(levels map[int32]*WeeklyBossLevelConfig, start int32) []int32 {
	out := make([]int32, 0, 8)
	seen := make(map[int32]bool, 8)
	cur := start
	for cur != 0 && !seen[cur] {
		row, ok := levels[cur]
		if !ok {
			break
		}
		seen[cur] = true
		out = append(out, cur)
		cur = row.UnlockID
	}
	return out
}

// GetWeeklyBossLevel 返回一关的配表行。
func (m *ConfigManager) GetWeeklyBossLevel(id int32) (*WeeklyBossLevelConfig, bool) {
	if m == nil || id <= 0 {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	row, ok := m.weeklyBossLevels[id]
	return row, ok
}

// GetWeeklyBossGroup 返回一个航点大组的配表行。
func (m *ConfigManager) GetWeeklyBossGroup(id int32) (*WeeklyBossGroupConfig, bool) {
	if m == nil || id <= 0 {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	row, ok := m.weeklyBossGroups[id]
	return row, ok
}

// WeeklyBossGroupIDs 返回全部航点组号（升序，稳定）。
func (m *ConfigManager) WeeklyBossGroupIDs() []int32 {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]int32, len(m.weeklyBossGroupIDs))
	copy(out, m.weeklyBossGroupIDs)
	return out
}

// WeeklyBossLevelsOfGroup 返回某组的关卡 id（leves 顺序，升序不重排）。
func (m *ConfigManager) WeeklyBossLevelsOfGroup(groupID int32) []int32 {
	if m == nil || groupID <= 0 {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	src := m.weeklyBossLevelsByGroup[groupID]
	out := make([]int32, len(src))
	copy(out, src)
	return out
}

// WeeklyBossRecommendIDs 返回推荐组 id（升序）。
func (m *ConfigManager) WeeklyBossRecommendIDs() []int32 {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.weeklyBossRecommendIDsSorted)
	}
	out := make([]int32, 0, len(m.weeklyBossRecommends))
	for id := range m.weeklyBossRecommends {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// GetWeeklyBossRecommend 返回推荐组配表行。
func (m *ConfigManager) GetWeeklyBossRecommend(id int32) (*WeeklyBossRecommendConfig, bool) {
	if m == nil || id <= 0 {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	row, ok := m.weeklyBossRecommends[id]
	return row, ok
}

// WeeklyBossFactorIDs 返回全部异化因子 id（升序）。
func (m *ConfigManager) WeeklyBossFactorIDs() []int32 {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]int32, len(m.weeklyBossFactorIDs))
	copy(out, m.weeklyBossFactorIDs)
	return out
}

// WeeklyBossFactorPick 在异化因子全集内做确定性选取（无配表映射，规则推导）。
//
// 规则：index = (levelID + weekIndex) % len(factors)，同一周同一关结果恒定。
// 绝不返回配表里不存在的 id —— 客户端 Showchapter :603-606 对
// BuffstateData_Xls[sectionData.buffId].buffItemShow 无 nil 守卫，发假 id 必崩。
func (m *ConfigManager) WeeklyBossFactorPick(levelID, weekIndex int32) (id int32, ok bool) {
	ids := m.WeeklyBossFactorIDs()
	if len(ids) == 0 || levelID <= 0 {
		return 0, false
	}
	idx := (int(levelID) + int(weekIndex)) % len(ids)
	if idx < 0 {
		idx += len(ids)
	}
	return ids[idx], true
}

// WeeklyBossFactorTarget 推导异化因子的生效侧（21 我方 / 22 敌方 / 23 双方）。
//
// 无配表真源：WeeklybossData / groupData 都没有 buffTarget 列。客户端只把
// I18n "weeklyboss_randombuff_type_<buffTarget>" 当文案前缀（:603-606），
// 因此这里按因子语义确定性推导，取值域严格限定在 21/22/23：
//   - 弱化类（描述含「弱化」或「伤害降低」，即 50506xxx 一族）作用在玩家侧 ⇒ 21
//   - 其余增益类作用在关卡敌方侧 ⇒ 22
//
// 描述文本取自 ItemshowData_Xls（服务端已加载的同一张表），不写死文案。
func (m *ConfigManager) WeeklyBossFactorTarget(factorID int32) int32 {
	if m == nil || factorID <= 0 {
		return weeklyBossTargetEnemy
	}
	m.mu.RLock()
	row := m.itemShow[factorID]
	m.mu.RUnlock()
	if row == nil {
		return weeklyBossTargetEnemy
	}
	if containsAny(row.Description, "弱化", "降低") {
		return weeklyBossTargetSelf
	}
	return weeklyBossTargetEnemy
}

// 异化因子生效侧（唯一合法取值域，见 WeeklyBossFactorTarget 注释）。
const (
	weeklyBossTargetSelf  int32 = 21 // 【我方生效】
	weeklyBossTargetEnemy int32 = 22 // 【敌方生效】
)

// containsAny 报告 s 是否包含任意一个子串。
func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if sub != "" && len(s) >= len(sub) && indexOf(s, sub) >= 0 {
			return true
		}
	}
	return false
}

// indexOf 是 strings.Index 的本地实现（避免为一个调用引入新 import 歧义）。
func indexOf(s, sub string) int {
	n, m := len(s), len(sub)
	if m == 0 {
		return 0
	}
	for i := 0; i+m <= n; i++ {
		if s[i:i+m] == sub {
			return i
		}
	}
	return -1
}

var _ = fmt.Sprintf // 保持 fmt 可用（loadHomeTable 的错误包装在别处使用）。
