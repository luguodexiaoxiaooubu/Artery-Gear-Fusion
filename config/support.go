package config

import (
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// t63：SupportagData 家族四表（支援战姬）—— 服务端此前完全缺失，是批次D P1 的前置料。
//
// 真源：client_dump/lua/Game/Excel/Support*agData_Xls.lua（Lua 原表），
// 由 work/_gen_support.py 重建为 server/data/config/*.json。
// 严禁改用 client_dump/configs 下的旧 JSON（t45 审计：抽取脚本截断行/列，损失约 41%）。
//
// 四表分工（行数逐表对账：31 / 16 / 11 / 4）：
//   SupportagData_Xls          母表：支援 AG 本尊 + 肉鸽变体。supportCheck/supportCost/
//                              holdingCost/overviewID/open 等 6028 与编队面板全部依赖。
//   SupportfirepoweragData_Xls 火力型（supportType=1）进场参数 enterID/fixType/fixParam。
//   SupportfloatingagData_Xls  浮空型（supportType=2）站位偏移 deviationXYZ。
//   SupportassistagData_Xls    装置型（supportType=3）进场/退场/永续特效与进入技能 id。
//
// 肉鸽变体（210001xx/210002xx/210003xx/220001xx/220002xx，共 20 行）在 Lua 源里 open=0，
// 按蓝图要求原样保留，不做任何"补 open=1"的清洗。

// SupportAgConfig = SupportagData_Xls 一行。
type SupportAgConfig struct {
	ID              int32   `json:"id"`
	Note            string  `json:"note"`
	SupportType     int32   `json:"supportType"` // 1=火力 2=浮空 3=设备
	SkillInfo       int32   `json:"skillInfo"`
	ShowAG          int32   `json:"showAG"`
	OverviewID      int32   `json:"overviewID"`   // 6028 skillovid 字段来源（155xxx/156xxx/157xxx）
	SupportCheck    int32   `json:"supportCheck"` // 自动支援能量门槛（全表=16）
	SupportCost     int32   `json:"supportCost"`  // 单次施放消耗
	HoldingCost     int32   `json:"holdingCost"`  // 浮空型每回合维持消耗
	Open            int32   `json:"open"`         // 1=开放；肉鸽变体恒 0
	AgForce         int32   `json:"agForce"`
	AgTeam          int32   `json:"agTeam"`
	Rare            int32   `json:"rare"`
	ExSkill         IntList `json:"exSkill"`
	Position        int32   `json:"position"`    // 演出槽 1/2
	BattleValue     int32   `json:"battleValue"` // 仅评分，不是战斗属性
	UnlockType      int32   `json:"unlockType"`
	UnlockParam     int32   `json:"unlockParam"`
	ListPosition    int32   `json:"listPosition"`
	Birthday        string  `json:"birthday"`
	SupportHeadIcon string  `json:"supportHeadIcon"`
	SupportIcon     string  `json:"supportIcon"`
	FashionShow     IntList `json:"fashionShow"`
	SameAg          IntList `json:"sameAg"`
}

// SupportFirepowerConfig = SupportfirepoweragData_Xls 一行（火力型进场参数）。
type SupportFirepowerConfig struct {
	ID       int32  `json:"id"`
	Note     string `json:"note"`
	EnterID  int32  `json:"enterID"`
	FixType  int32  `json:"fixType"`
	FixParam int32  `json:"fixParam"`
}

// SupportFloatingConfig = SupportfloatingagData_Xls 一行（浮空型站位偏移）。
type SupportFloatingConfig struct {
	ID         int32   `json:"id"`
	Note       string  `json:"note"`
	DeviationX float64 `json:"deviationX"`
	DeviationY float64 `json:"deviationY"`
	DeviationZ float64 `json:"deviationZ"`
}

// SupportAssistConfig = SupportassistagData_Xls 一行（装置型特效与进入技能）。
type SupportAssistConfig struct {
	ID              int32   `json:"id"`
	Note            string  `json:"note"`
	Type            int32   `json:"type"`
	SpEffect        IntList `json:"spEffect"`
	SpEndEffect     int32   `json:"spEndEffect"`
	EnternalEffect  IntList `json:"enternalEffect"`
	EnterSkillsumID int32   `json:"enterSkillsumID"`
	EnterSkillovID  int32   `json:"enterSkillovID"`
	DeviationX      float64 `json:"deviationX"`
	DeviationY      float64 `json:"deviationY"`
	DeviationZ      float64 `json:"deviationZ"`
}

// LoadSupportTables 加载 SupportagData 家族四表（在 LoadAllConfigs 第 10 段调用）。
// 母表缺失即 fail-fast：6028 支援推送与支援编队面板没有母表就无从算起。
// 三张参数表缺失只告警（不同 supportType 的玩法可能尚未开放）。
func (m *ConfigManager) LoadSupportTables(dir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.loadSupportTablesLocked(dir, true); err != nil {
		return err
	}
	if m.sortedStaticCachesReady {
		m.supportsByType = buildSupportsByType(m.supportAGs)
	}
	skillGroupCacheMu.Lock()
	delete(skillGroupCaches, m)
	skillGroupCacheMu.Unlock()
	return nil
}

func (m *ConfigManager) loadSupportTablesLocked(dir string, loadShowAG bool) error {
	var supportAGs map[int32]*SupportAgConfig
	if err := loadJSONMap(filepath.Join(dir, "SupportagData_Xls.json"), &supportAGs); err != nil {
		return fmt.Errorf("failed to load SupportagData: %w", err)
	}
	if len(supportAGs) == 0 {
		return fmt.Errorf("SupportagData is empty: 6028 support push has no ground truth")
	}
	log.Printf("[CONFIG] SupportagData_Xls loaded: %d ids", len(supportAGs))

	var firepowers map[int32]*SupportFirepowerConfig
	if err := loadJSONMap(filepath.Join(dir, "SupportfirepoweragData_Xls.json"), &firepowers); err != nil {
		firepowers = nil
		log.Printf("[CONFIG] SupportfirepoweragData_Xls 未加载（%v）：火力型支援进场参数缺失", err)
	} else {
		log.Printf("[CONFIG] SupportfirepoweragData_Xls loaded: %d ids", len(firepowers))
	}
	var floats map[int32]*SupportFloatingConfig
	if err := loadJSONMap(filepath.Join(dir, "SupportfloatingagData_Xls.json"), &floats); err != nil {
		floats = nil
		log.Printf("[CONFIG] SupportfloatingagData_Xls 未加载（%v）：浮空型站位偏移缺失", err)
	} else {
		log.Printf("[CONFIG] SupportfloatingagData_Xls loaded: %d ids", len(floats))
	}
	var assists map[int32]*SupportAssistConfig
	if err := loadJSONMap(filepath.Join(dir, "SupportassistagData_Xls.json"), &assists); err != nil {
		assists = nil
		log.Printf("[CONFIG] SupportassistagData_Xls 未加载（%v）：装置型特效与进入技能缺失", err)
	} else {
		log.Printf("[CONFIG] SupportassistagData_Xls loaded: %d ids", len(assists))
	}
	m.supportAGs = supportAGs
	m.supportFirepowers = firepowers
	m.supportFloats = floats
	m.supportAssists = assists
	if loadShowAG {
		// t14：ShowagData 主键集合 —— 6014 energy[].girl[].showId 的自检源。
		// 缺失只告警（不影响服务端启动与业务），但会让守护用例失去交叉校验能力。
		if err := m.loadShowAGIDsLocked(dir); err != nil {
			log.Printf("[CONFIG] ShowagData_Xls ids 未加载（%v）：支援位秀 id 无法自检", err)
		}
	}
	return nil
}

func (m *ConfigManager) loadShowAGIDsLocked(dir string) error {
	set := make(map[int32]bool)
	if err := loadIDSet(filepath.Join(dir, "ShowagData_Xls.json"), &set); err != nil {
		return fmt.Errorf("failed to load ShowagData ids: %w", err)
	}
	m.showAGIDs = set
	log.Printf("[CONFIG] ShowagData_Xls ids loaded: %d", len(set))
	return nil
}

// showAGSwapAniRow 只解包「援护格挡换位演出」需要的 7 列动画名及形态切换 hensinForm
// （其余 90+ 列不建结构，与 loadItemShowIDs 的轻量口径同源）。
type showAGSwapAniRow struct {
	GoAni       string `json:"goAni"`
	DefAni      string `json:"defAni"`
	BackAni     string `json:"backAni"`
	BlockAni    string `json:"blockAni"`
	AwayAni     string `json:"awayAni"`
	IdleAwayAni string `json:"idleAwayAni"`
	AwayBackAni string `json:"awayBackAni"`
	HensinForm  int32  `json:"hensinForm"`
}

type showEnemyHensinRow struct {
	HensinForm int32 `json:"hensinForm"`
}

type showHensinIndex struct {
	agForward    map[int32]int32
	agReverse    map[int32]int32
	enemyForward map[int32]int32
	enemyReverse map[int32]int32
}

var (
	showHensinMu    sync.RWMutex
	showHensinByMgr = make(map[*ConfigManager]*showHensinIndex)
)

func buildReverseHensinMap(fwd map[int32]int32) map[int32]int32 {
	if len(fwd) == 0 {
		return nil
	}
	keys := make([]int32, 0, len(fwd))
	for k := range fwd {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	rev := make(map[int32]int32, len(fwd))
	for _, from := range keys {
		to := fwd[from]
		if to <= 0 || to == from {
			continue
		}
		if fwd[to] == 0 {
			if _, exists := rev[to]; !exists {
				rev[to] = from
			}
		}
	}
	return rev
}

func commitShowHensinIndex(m *ConfigManager, agFwd, enemyFwd map[int32]int32) {
	if m == nil {
		return
	}
	idx := &showHensinIndex{
		agForward:    agFwd,
		agReverse:    buildReverseHensinMap(agFwd),
		enemyForward: enemyFwd,
		enemyReverse: buildReverseHensinMap(enemyFwd),
	}
	showHensinMu.Lock()
	showHensinByMgr[m] = idx
	showHensinMu.Unlock()
}

func (m *ConfigManager) showHensinIndex() *showHensinIndex {
	if m == nil {
		return nil
	}
	showHensinMu.RLock()
	idx := showHensinByMgr[m]
	showHensinMu.RUnlock()
	return idx
}

// loadShowAGAllLocked 在单次流式扫描中同时加载 ShowagData_Xls 的主键集合与
// 换位演出动画完备集合，避免启动时把 1.47 MB ShowagData_Xls.json 读两遍。
func (m *ConfigManager) loadShowAGAllLocked(dir string) error {
	agFwd, err := m.loadShowAGAllWithHensinLocked(dir)
	if err != nil {
		return err
	}
	showHensinMu.Lock()
	existing := showHensinByMgr[m]
	var enemyFwd map[int32]int32
	if existing != nil {
		enemyFwd = existing.enemyForward
	}
	showHensinByMgr[m] = &showHensinIndex{
		agForward:    agFwd,
		agReverse:    buildReverseHensinMap(agFwd),
		enemyForward: enemyFwd,
		enemyReverse: buildReverseHensinMap(enemyFwd),
	}
	showHensinMu.Unlock()
	return nil
}

// loadShowAGAllWithHensinLocked 单次流式扫描 ShowagData_Xls.json，填充 showAGIDs、
// showAGSwapAni 并返回 showAG -> hensinForm 映射（用于变身 ShowID 切换与重连同步）。
func (m *ConfigManager) loadShowAGAllWithHensinLocked(dir string) (map[int32]int32, error) {
	ids := make(map[int32]bool, 512)
	complete := make(map[int32]bool, 512)
	hensin := make(map[int32]int32, 32)
	totalRows := 0
	var discard json.RawMessage
	_, err := streamJSONTopObject(filepath.Join(dir, "ShowagData_Xls.json"), func(k string, dec *json.Decoder) error {
		id64, parseErr := strconv.ParseInt(k, 10, 32)
		if parseErr != nil {
			return dec.Decode(&discard)
		}
		var r showAGSwapAniRow
		rp := &r
		if err := dec.Decode(&rp); err != nil {
			return err
		}
		id := int32(id64)
		ids[id] = true
		totalRows++
		if rp == nil {
			return nil
		}
		if r.GoAni != "" && r.DefAni != "" && r.BackAni != "" && r.BlockAni != "" &&
			r.AwayAni != "" && r.IdleAwayAni != "" && r.AwayBackAni != "" {
			complete[id] = true
		}
		if r.HensinForm > 0 {
			hensin[id] = r.HensinForm
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to load ShowagData: %w", err)
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("ShowagData_Xls.json has no integer id keys")
	}
	m.showAGIDs = ids
	m.showAGSwapAni = complete
	log.Printf("[CONFIG] ShowagData_Xls loaded (single-pass): %d ids, %d/%d swap-ani complete, %d hensinForm", len(ids), len(complete), totalRows, len(hensin))
	return hensin, nil
}

// loadShowAGHensinOnly 仅流式提取 ShowagData_Xls.json 的 hensinForm 映射（供二进制快照命中分支复用）。
func loadShowAGHensinOnly(dir string) (map[int32]int32, error) {
	hensin := make(map[int32]int32, 32)
	var discard json.RawMessage
	_, err := streamJSONTopObject(filepath.Join(dir, "ShowagData_Xls.json"), func(k string, dec *json.Decoder) error {
		id64, parseErr := strconv.ParseInt(k, 10, 32)
		if parseErr != nil {
			return dec.Decode(&discard)
		}
		var r showEnemyHensinRow
		rp := &r
		if err := dec.Decode(&rp); err != nil {
			return err
		}
		if rp != nil && r.HensinForm > 0 {
			hensin[int32(id64)] = r.HensinForm
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to load ShowagData hensinForm: %w", err)
	}
	return hensin, nil
}

// loadShowEnemyAllWithHensinLocked 单次流式扫描 ShowenemyData_Xls.json，填充 showEnemyIDs
// 并返回 showEnemy -> hensinForm 映射。
func (m *ConfigManager) loadShowEnemyAllWithHensinLocked(dir string) (map[int32]int32, error) {
	ids := make(map[int32]bool, 512)
	hensin := make(map[int32]int32, 32)
	var discard json.RawMessage
	_, err := streamJSONTopObject(filepath.Join(dir, "ShowenemyData_Xls.json"), func(k string, dec *json.Decoder) error {
		id64, parseErr := strconv.ParseInt(k, 10, 32)
		if parseErr != nil {
			return dec.Decode(&discard)
		}
		var r showEnemyHensinRow
		rp := &r
		if err := dec.Decode(&rp); err != nil {
			return err
		}
		id := int32(id64)
		ids[id] = true
		if rp != nil && r.HensinForm > 0 {
			hensin[id] = r.HensinForm
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to load ShowenemyData: %w", err)
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("ShowenemyData_Xls.json has no integer id keys")
	}
	m.showEnemyIDs = ids
	log.Printf("[CONFIG] ShowenemyData_Xls loaded: %d ids, %d hensinForm", len(ids), len(hensin))
	return hensin, nil
}

// loadShowEnemyHensinOnly 仅流式提取 ShowenemyData_Xls.json 的 hensinForm 映射（供二进制快照命中分支复用）。
func loadShowEnemyHensinOnly(dir string) (map[int32]int32, error) {
	hensin := make(map[int32]int32, 32)
	var discard json.RawMessage
	_, err := streamJSONTopObject(filepath.Join(dir, "ShowenemyData_Xls.json"), func(k string, dec *json.Decoder) error {
		id64, parseErr := strconv.ParseInt(k, 10, 32)
		if parseErr != nil {
			return dec.Decode(&discard)
		}
		var r showEnemyHensinRow
		rp := &r
		if err := dec.Decode(&rp); err != nil {
			return err
		}
		if rp != nil && r.HensinForm > 0 {
			hensin[int32(id64)] = r.HensinForm
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to load ShowenemyData hensinForm: %w", err)
	}
	return hensin, nil
}

// loadShowAGSwapAniLocked #25（Batch 6A / B6-T1 B-5②）：加载 ShowagData_Xls 的
// 换位演出动画完备集合。缺列/缺行不计入（fail-closed：查询侧对未载入 id 返回 false，
// 6018 打包白名单据此不播换位）。表缺失只告警，不阻塞启动。
func (m *ConfigManager) loadShowAGSwapAniLocked(dir string) error {
	complete := make(map[int32]bool, 512)
	totalRows := 0
	var discard json.RawMessage
	_, err := streamJSONTopObject(filepath.Join(dir, "ShowagData_Xls.json"), func(k string, dec *json.Decoder) error {
		id64, parseErr := strconv.ParseInt(k, 10, 32)
		if parseErr != nil {
			return dec.Decode(&discard)
		}
		var r showAGSwapAniRow
		rp := &r
		if err := dec.Decode(&rp); err != nil {
			return err
		}
		if rp == nil {
			return nil
		}
		totalRows++
		if r.GoAni != "" && r.DefAni != "" && r.BackAni != "" && r.BlockAni != "" &&
			r.AwayAni != "" && r.IdleAwayAni != "" && r.AwayBackAni != "" {
			complete[int32(id64)] = true
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to load ShowagData swap ani: %w", err)
	}
	m.showAGSwapAni = complete
	log.Printf("[CONFIG] ShowagData_Xls swap-ani complete rows loaded: %d/%d", len(complete), totalRows)
	return nil
}

// HasShowAG 报告 showAG id 是否存在于 ShowagData_Xls。
// 6014 的 energy[].girl[].showId 必须逐个命中，否则客户端支援位渲染取空。
func (m *ConfigManager) HasShowAG(id int32) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.showAGIDs[id]
}

// ShowAGSwapAniComplete 报告该 showAG 行的「援护格挡换位演出」动画是否完备
// （goAni/defAni/backAni/blockAni/awayAni/idleAwayAni/awayBackAni 七列齐全）。
// 未加载/缺行一律 false（fail-closed：宁可不下发 OrigenIndex != PosIndex，也不让
// 客户端在缺动画单位上播 GoBackBlock/BeBlockAction 取到 nil 动画名）。
func (m *ConfigManager) ShowAGSwapAniComplete(id int32) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.showAGSwapAni[id]
}

// GetShowAGHensinForm 返回 ShowagData_Xls[showID].hensinForm（未配置或为 0 返回 0）。
func (m *ConfigManager) GetShowAGHensinForm(showID int32) int32 {
	if showID <= 0 {
		return 0
	}
	idx := m.showHensinIndex()
	if idx == nil {
		return 0
	}
	return idx.agForward[showID]
}

// GetShowAGBaseFromHensin 返回单向形态 showID（hensinForm==0，如 101000070）对应的原 ShowAG id。
func (m *ConfigManager) GetShowAGBaseFromHensin(showID int32) int32 {
	if showID <= 0 {
		return 0
	}
	idx := m.showHensinIndex()
	if idx == nil {
		return 0
	}
	return idx.agReverse[showID]
}

// GetShowEnemyHensinForm 返回 ShowenemyData_Xls[showID].hensinForm（未配置或为 0 返回 0）。
func (m *ConfigManager) GetShowEnemyHensinForm(showID int32) int32 {
	if showID <= 0 {
		return 0
	}
	idx := m.showHensinIndex()
	if idx == nil {
		return 0
	}
	return idx.enemyForward[showID]
}

// GetShowEnemyBaseFromHensin 返回单向敌人形态 showID（如 20910004/20910020/20900022）对应的原 ShowEnemy id。
func (m *ConfigManager) GetShowEnemyBaseFromHensin(showID int32) int32 {
	if showID <= 0 {
		return 0
	}
	idx := m.showHensinIndex()
	if idx == nil {
		return 0
	}
	return idx.enemyReverse[showID]
}

// GetShowHensinForm 按单位类型优先查 ShowagData 或 ShowenemyData 的 hensinForm。
func (m *ConfigManager) GetShowHensinForm(showID int32, isAG bool) int32 {
	if showID <= 0 {
		return 0
	}
	if isAG {
		if h := m.GetShowAGHensinForm(showID); h > 0 {
			return h
		}
		return m.GetShowEnemyHensinForm(showID)
	}
	if h := m.GetShowEnemyHensinForm(showID); h > 0 {
		return h
	}
	return m.GetShowAGHensinForm(showID)
}

// GetShowBaseFromHensin 反向解析单向变身 showID 对应的原始基础 showID。
func (m *ConfigManager) GetShowBaseFromHensin(showID int32, isAG bool) int32 {
	if showID <= 0 {
		return 0
	}
	if isAG {
		if b := m.GetShowAGBaseFromHensin(showID); b > 0 {
			return b
		}
		return m.GetShowEnemyBaseFromHensin(showID)
	}
	if b := m.GetShowEnemyBaseFromHensin(showID); b > 0 {
		return b
	}
	return m.GetShowAGBaseFromHensin(showID)
}

// GetSupportAG 取支援 AG 母表行。
func (m *ConfigManager) GetSupportAG(id int32) (*SupportAgConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.supportAGs[id]
	return cfg, ok
}

// GetSupportFirepower 取火力型支援参数行。
func (m *ConfigManager) GetSupportFirepower(id int32) (*SupportFirepowerConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.supportFirepowers[id]
	return cfg, ok
}

// GetSupportFloating 取浮空型支援参数行。
func (m *ConfigManager) GetSupportFloating(id int32) (*SupportFloatingConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.supportFloats[id]
	return cfg, ok
}

// GetSupportAssist 取装置型支援参数行。
func (m *ConfigManager) GetSupportAssist(id int32) (*SupportAssistConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.supportAssists[id]
	return cfg, ok
}

// SupportsByType 按 supportType 取母表行（open 由调用方判定），按 id 升序保证确定性。
func (m *ConfigManager) SupportsByType(supportType int32) []*SupportAgConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.supportsByType[supportType])
	}
	out := make([]*SupportAgConfig, 0, len(m.supportAGs))
	for _, cfg := range m.supportAGs {
		if cfg.SupportType == supportType {
			out = append(out, cfg)
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j-1].ID > out[j].ID; j-- {
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out
}

// SupportTableSizes 返回四表行数（对账用）。t63 真源行数应为 31 / 16 / 11 / 4。
func (m *ConfigManager) SupportTableSizes() (ag, firepower, floating, assist int) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.supportAGs), len(m.supportFirepowers), len(m.supportFloats), len(m.supportAssists)
}

// supportSkillSumOffset 支援技能 skillsumid 与 overviewID 的固定偏移。
//
// t63 探针（docs/AGFREVIVAL/t63-overview-probe.md §3.3）：28/28 个
// SupportagData.overviewID 全部满足 skillsumid = overviewID - 4000000，
// 且 SkillsumData 与 SkilloverviewData 两表 note 逐字相同
// （15500101↔11500101「援护支援入场金」、15600181↔11600181）。
// 设备表 SupportassistagData 另以 enterSkillsumID/enterSkillovID 双列显式给出同一规律。
const supportSkillSumOffset int32 = 4000000

// SupportSkillSumID 把支援技能的 overviewID 翻译成 skillsumid。
//
// 必须在 skillsum 表里真实命中才返回 ok=true：查不到时调用方**
// 禁止盲目下发 0 或臆造 id** —— 客户端 SetRoundSkillData 用
// skillsumid 取 skillsum/skillbranch 行，缺行会让整段援护演出静默丢失。
func (m *ConfigManager) SupportSkillSumID(overviewID int32) (int32, bool) {
	if m == nil {
		return 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.supportSkillSumIDLocked(overviewID)
}

func (m *ConfigManager) supportSkillSumIDLocked(overviewID int32) (int32, bool) {
	// Reviewed variants have explicit same-overview sums; the legacy offset
	// remains the fallback for every other support.
	if _, known := reviewedFloatingSupportStages[overviewID]; known {
		_, sum, _, _, ok := m.supportFloatingVariantStageLocked(overviewID, false)
		return sum, ok
	}
	if overviewID <= supportSkillSumOffset {
		return 0, false
	}
	sumID := overviewID - supportSkillSumOffset
	_, ok := m.skillSums[sumID]
	if !ok {
		return 0, false
	}
	return sumID, true
}

// SupportFloatingAttackSkill 解析浮空支援（supportType=2）的「周期支援攻击」技能行。
//
// 配表真源（SkilloverviewData_Xls 157001xx 组，逐行核对）：
//
//	15700101 note="AG02_蕾拉_入场"
//	15700102 note="AG02_蕾拉_攻击"        ← 本函数返回这一行
//	15700103 note="AG02_蕾拉_出场"
//	15700104 note="AG02_蕾拉_攻击并出场"
//
// 组号 = 入场 overviewID / 100；四行里只有 note 恰好以「_攻击」结尾的是周期攻击
// （「_攻击并出场」不能误命中）。skillsumid 沿用 overviewID-4000000 的固定偏移，
// branch 取 ResolveSkill(ov,1).BranchID（13700102），targetNum = 配表默认命中数。
//
// 返回 ok=false 表示该组没有攻击行 —— 调用方应放弃本次攻击而不是拿入场行顶替，
// 否则客户端会把入场演出当攻击播放（supportparam=23 的特效语音对不上技能）。
type skillGroupIndexCache struct {
	skillCount int
	byGroup100 map[int32][]*SkillOverviewConfig
}

var (
	skillGroupCacheMu sync.RWMutex
	skillGroupCaches  = make(map[*ConfigManager]*skillGroupIndexCache)
)

// skillsInGroup100Locked returns all SkillOverviewConfig rows whose id/100 == group in O(1),
// building and caching the per-ConfigManager group index lazily when missing or stale.
// Caller must already hold m.mu.RLock() (lock order: m.mu -> skillGroupCacheMu).
func (m *ConfigManager) skillsInGroup100Locked(group int32) []*SkillOverviewConfig {
	if m == nil || group <= 0 {
		return nil
	}
	curCount := len(m.skills)

	skillGroupCacheMu.RLock()
	cached := skillGroupCaches[m]
	if cached != nil && cached.skillCount == curCount {
		rows := cached.byGroup100[group]
		skillGroupCacheMu.RUnlock()
		return rows
	}
	skillGroupCacheMu.RUnlock()

	byGroup := make(map[int32][]*SkillOverviewConfig, len(m.skills)/4+1)
	for id, cfg := range m.skills {
		if cfg == nil {
			continue
		}
		g := id / 100
		byGroup[g] = append(byGroup[g], cfg)
	}
	actualCount := len(m.skills)

	for _, rows := range byGroup {
		if len(rows) > 1 {
			sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
		}
	}

	skillGroupCacheMu.Lock()
	skillGroupCaches[m] = &skillGroupIndexCache{
		skillCount: actualCount,
		byGroup100: byGroup,
	}
	rows := byGroup[group]
	skillGroupCacheMu.Unlock()
	return rows
}

func (m *ConfigManager) SupportFloatingAttackSkill(entryOverviewID int32) (ov, sum, branch, targetNum int32, ok bool) {
	if m == nil {
		return 0, 0, 0, 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, known := reviewedFloatingSupportStages[entryOverviewID]; known {
		return m.supportFloatingVariantStageLocked(entryOverviewID, false)
	}
	if entryOverviewID <= 0 {
		return 0, 0, 0, 0, false
	}
	group := entryOverviewID / 100
	var attackID int32
	for _, cfg := range m.skillsInGroup100Locked(group) {
		if cfg != nil && strings.HasSuffix(cfg.Note, "_攻击") {
			attackID = cfg.ID
			targetNum = cfg.TargetNum
			break
		}
	}
	if attackID == 0 {
		return 0, 0, 0, 0, false
	}
	sumID, okSum := m.supportSkillSumIDLocked(attackID)
	if !okSum {
		return 0, 0, 0, 0, false
	}
	rs := m.resolveSkillLocked(attackID, 1)
	if rs == nil || rs.BranchID <= 0 {
		return 0, 0, 0, 0, false
	}
	if targetNum <= 0 {
		targetNum = 1
	}
	return attackID, sumID, rs.BranchID, targetNum, true
}

// SupportExitSkill 解析同组**纯离场**行。
//
// 组号规则与 SupportFloatingAttackSkill 相同（组号 = 入场 overviewID / 100），note 关键词按两族
// 原文分别匹配（实测 SkilloverviewData_Xls 全表）：
//
//	· 设备型 15500x01..04：「援护支援入场金」/「援护支援生效」/「援护支援离场」/「援护支援生效并离场」
//	· 浮空型 15700x01..04：「AG02_蕾拉_入场」/「…_攻击」/「…_出场」/「…_攻击并出场」
//
// 纯离场行 = note 以「离场」或「出场」结尾且**不含「并」**（排除「生效并离场」「攻击并出场」）。
// 解析不到返回 ok=false，调用方保持入场行既有行为，不拿入场行冒充已修。
func (m *ConfigManager) SupportExitSkill(entryOverviewID int32) (ov, sum, branch, targetNum int32, ok bool) {
	if m == nil {
		return 0, 0, 0, 0, false
	}
	if _, known := reviewedFloatingSupportStages[entryOverviewID]; known {
		// These rows expose normal/active-exit only. The caller already falls
		// back to active-exit when pure exit is absent; do not borrow group 03.
		return 0, 0, 0, 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.supportStageSkillByNoteLocked(entryOverviewID, func(note string) bool {
		if strings.Contains(note, "并") {
			return false
		}
		return strings.HasSuffix(note, "离场") || strings.HasSuffix(note, "出场")
	})
}

// SupportActiveSkill 解析同组「生效 / 攻击」这一档里**纯生效**的行。
//
// 配表真源（SkilloverviewData_Xls 15500x01 组，逐行核对）：
//
//	15500101 note="援护支援入场金"
//	15500102 note="援护支援生效"      ← 本函数返回这一行（设备型「立场生效」幕）
//	15500103 note="援护支援离场"
//	15500104 note="援护支援生效并离场"
//
// 谓词：note 含「生效」且**不含「并」**（排除 15500x04）。浮空族（15700x）没有「生效」行，
// 因此本函数对浮空组返回 ok=false —— 调用方按「没有该行就不发这一幕」fail-closed。
func (m *ConfigManager) SupportActiveSkill(entryOverviewID int32) (ov, sum, branch, targetNum int32, ok bool) {
	if m == nil {
		return 0, 0, 0, 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.supportStageSkillByNoteLocked(entryOverviewID, func(note string) bool {
		if strings.Contains(note, "并") {
			return false
		}
		return strings.Contains(note, "生效")
	})
}

// SupportActiveExitSkill 解析同组「生效并离场 / 攻击并出场」行（末日回合仍生效那一次）。
func (m *ConfigManager) SupportActiveExitSkill(entryOverviewID int32) (ov, sum, branch, targetNum int32, ok bool) {
	if m == nil {
		return 0, 0, 0, 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, known := reviewedFloatingSupportStages[entryOverviewID]; known {
		return m.supportFloatingVariantStageLocked(entryOverviewID, true)
	}
	return m.supportStageSkillByNoteLocked(entryOverviewID, func(note string) bool {
		return strings.Contains(note, "并离场") || strings.Contains(note, "并出场")
	})
}

// supportStageSkillByNoteLocked 按组号 + note 谓词挑一行并解析 sum/branch（调用方必须持有 m.mu.RLock）。
func (m *ConfigManager) supportStageSkillByNoteLocked(entryOverviewID int32, match func(string) bool) (ov, sum, branch, targetNum int32, ok bool) {
	if entryOverviewID <= 0 || match == nil {
		return 0, 0, 0, 0, false
	}
	group := entryOverviewID / 100
	var hitID int32
	for _, cfg := range m.skillsInGroup100Locked(group) {
		if cfg != nil && match(cfg.Note) {
			hitID = cfg.ID
			targetNum = cfg.TargetNum
			break
		}
	}
	if hitID == 0 {
		return 0, 0, 0, 0, false
	}
	sumID, okSum := m.supportSkillSumIDLocked(hitID)
	if !okSum {
		return 0, 0, 0, 0, false
	}
	rs := m.resolveSkillLocked(hitID, 1)
	if rs == nil || rs.BranchID <= 0 {
		return 0, 0, 0, 0, false
	}
	if targetNum <= 0 {
		targetNum = 1
	}
	return hitID, sumID, rs.BranchID, targetNum, true
}
