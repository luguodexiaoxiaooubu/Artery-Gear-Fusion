package config

import (
	"fmt"
	"path/filepath"
	"sort"
)

// t5 首批协议（12003 GetActivity / 12000 Sign / 4011 Lock / 4010 Sale / 4009 Recast）
// 所依赖的配表族真源。
//
// 全部由 work/_gen_firstbatch.py / work/_gen_activitytask.py 从客户端 Lua 源头
// （client_dump/lua/Game/Excel/*.lua）解析重建，行数与声明逐一硬对账
// （decl == parsed），严禁使用 client_dump/configs/*.json 旧 JSON。
//
// 表与职责（客户端引用点见右侧）：
//
//	TimeeventData_Xls         活动主表（119 行）：subEvent 子活动 id 列表、taskGroup 任务组、
//	                          type 活动类型、coinId/pointId 活动代币、startTime/endTime 开放窗口。
//	                          引用点 RequestCenter.SendMsg_GetActivity(id) 的 id 就是本表主键。
//	TimeevntsubData_Xls       活动子表（139 行）：type ∈ {2,5} 即「章节组」，
//	                          extraId[0] 指向 TimeeventchapterData 的章节 id。
//	                          引用点 TimeEventChapterDataManager.UpdateInfo（loveData 集合）。
//	TimeeventchapterData_Xls  活动章节表（222 行）：sections 关卡 id 序列 + finalSectionId。
//	EventtaskData_Xls         活动任务表（1043 行）：funType/parameter 任务条件、
//	                          rewards 奖励、time 限时。
//	                          引用点 LTActivityDataManager.NewMissionData（taskId 查表）。
//	EventtaskgroupData_Xls    活动任务组表（62 行）：containTask 组内任务 id 列表。
//	                          引用点 TimeeventData.taskGroup -> 本表 -> EventtaskData。
//	SigninData_Xls            签到组表（3 行）：model(1=SEVEN / 2=THIRTY)、Rewards 首档与数量。
//	                          引用点 ActivityManager.UpdateConfig 按 model 归档。
//	SigninrewardData_Xls      签到奖励表（42 行）：sign_id 归属签到组、CostType/CostCount 消耗、
//	                          Rewards/RewardsCount 奖励。
//	ExtrapropdisassembleData_Xls 装备分解回收表（60 行）：四维 key
//	                          (suitType, star, quality, goldAttrNum) -> costID。
//	                          引用点 EquipDataManager.GetEquipCastReturn + m_EquipCastReturnMap。

// ActivityEventConfig 对应 TimeeventData_Xls（活动主表）。
//
// subEvent 在真源里是 id 数组；用 LooseIntList 兼容残缺形态（与 p0_tables 一致）。
type ActivityEventConfig struct {
	ID          int32        `json:"id"`
	Name        string       `json:"name"`
	Type        int32        `json:"type"`
	SubEvent    LooseIntList `json:"subEvent"`
	AdPic       string       `json:"adPic"`
	PromotionID int32        `json:"promotionId"`
	IsResident  int32        `json:"isResident"`
	// TaskGroup 指向 EventtaskgroupData_Xls：活动任务组的归属键。
	TaskGroup int32 `json:"taskGroup"`
	// CoinID/PointID/EventPoints 是活动内代币与积分。
	CoinID      int32 `json:"coinId"`
	PointID     int32 `json:"pointId"`
	EventPoints int32 `json:"eventPoints"`
	// StoreID 是本活动绑定的活动商店分组 id（EventstoreData_Xls.id，如 28→7000300）；
	// 活动商店归属反查用（12019 货架/12010 购买），无绑定时该活动没有货架。
	StoreID       int32        `json:"storeId"`
	ExtraStoreIDs LooseIntList `json:"extraStoreId"`
	PublicEventID int32        `json:"pubicEventId"`
	// 时间窗口（unix 秒）：StartTime/EndTime 决定 12003 是否拒绝。
	StartTime int64 `json:"startTime"`
	EndTime   int64 `json:"endTime"`
	// PointRank / RandomGroup / MiniGameType 用于 12003 活动详情与小游戏装配。
	PointRank    LooseIntList `json:"pointRank"`
	RandomGroup  LooseIntList `json:"randomGroup"`
	MiniGameType int32        `json:"miniGameType"`
}

// ActivitySubConfig 对应 TimeevntsubData_Xls（活动子表）。
//
// 只有 type ∈ {2,5} 的行会被客户端当成「章节组」消费，见
// TimeEventChapterDataManager.UpdateInfo 里 loveData 的构建。
type ActivitySubConfig struct {
	ID   int32 `json:"id"`
	Type int32 `json:"type"`
	// SubType 是子玩法细分（真机抓包里多为 0），12003 原样回填 chapter.type。
	SubType int32 `json:"subType"`
	// ExtraID 首项指向 TimeeventchapterData 的章节 id。
	ExtraID LooseIntList `json:"extraId"`
	// ChapterID/SectionID/ActivityID 是真源里的显式关联列；实测活动子表
	// 这几列多数为 0，因此关联仍以 ExtraID[0] 为准（服务端优先读显式列，回退 ExtraID）。
	ChapterID  int32  `json:"chapterId"`
	SectionID  int32  `json:"sectionId"`
	ActivityID int32  `json:"activityId"`
	LockDes    string `json:"lockDes"`
	// HOLD-CFG-09 (CFG-P2-08): 活动子玩法开放条件及参数列。
	OpenCondition IntList `json:"openCondition"`
	Param         IntList `json:"param"`
}

// ActivityChapterConfig 对应 TimeeventchapterData_Xls（活动章节表）。
type ActivityChapterConfig struct {
	ID       int32        `json:"id"`
	Type     int32        `json:"type"`
	Note     string       `json:"note"`
	Sections LooseIntList `json:"sections"`
	// FinalSectionID 是 lastSectionId 为 0 时客户端回落的终点关卡。
	FinalSectionID int32 `json:"finalSectionId"`
	// BelongEvent 是章节归属的活动主 id（回查用）。
	BelongEvent int32 `json:"belongEvent"`
	// ReplayBelongEvent 是章节归属的常驻回放活动 id（t38：0 表示无回放归属；
	// 4501/4502/4503 均为 926，即修罗之道常驻回放收录原活动 26 的三章）。
	ReplayBelongEvent int32 `json:"replayBelongEvent"`
	// ActivityID 在真源里指向活动子 id（更新版口径），本批仅作参考。
	ActivityID int32 `json:"activityId"`
	// SubID 真源全表恒 0（已实测 222/222），因此不能用来反查 sub。
	SubID int32 `json:"subId"`
	// HOLD-CFG-09 (CFG-P2-08): 活动章节解锁条件及参数列。
	UnlockCondition IntList `json:"unlockCondition"`
	UnlockParam1    IntList `json:"unlockParam1"`
}

// EventTaskReward 是 EventtaskData_Xls.rewards 的元素。
//
// 注意键名是 rewardnum（不是 ItemcostData 的 costnum），因此不能复用
// ItemCostEntry —— 复用会导致奖励数量整体读成 0。
type EventTaskReward struct {
	ItemID    int32 `json:"itemid"`
	RewardNum int32 `json:"rewardnum"`
}

// EventTaskConfig 对应 EventtaskData_Xls（活动任务表）。
type EventTaskConfig struct {
	ID    int32  `json:"id"`
	Title string `json:"title"`
	Desc  string `json:"desc"`
	// TaskType 任务类型；FunType + Parameter 是完成条件真源
	// （LTActivityDataManager/PVPTaskDataManager 都按 funType 分派统计口径）。
	TaskType  int32             `json:"taskType"`
	FunType   int32             `json:"funType"`
	Parameter LooseIntList      `json:"parameter"`
	Rewards   []EventTaskReward `json:"rewards"`
	// Time 限时秒数（0 表示不限时）；NextTask 是链式下一环。
	Time     int32 `json:"time"`
	NextTask int32 `json:"nextTask"`
	Fresh    int32 `json:"fresh"`
	// HOLD-CFG-09 (CFG-P2-08): 活动开启后第 N 天解锁该任务（0=开服即开放）。
	StartAfterDay int32 `json:"startAfterDay"`
}

// IsUnlockedForEventDay 判定活动任务在活动开启第 eventDay 天（1-based）是否已解锁。
func (c *EventTaskConfig) IsUnlockedForEventDay(eventDay int32) bool {
	if c == nil || c.StartAfterDay <= 0 {
		return true
	}
	return eventDay >= c.StartAfterDay
}

// EventTaskGroupConfig 对应 EventtaskgroupData_Xls（活动任务组表）。
type EventTaskGroupConfig struct {
	ID          int32        `json:"id"`
	ContainTask LooseIntList `json:"containTask"`
}

// SigninConfig 对应 SigninData_Xls（签到组表）。
//
// model 是客户端归档依据（ActivityManager.UpdateConfig）：
//
//	1 -> SEVEN（7 日签到）  2 -> THIRTY（30 日/每日签到）
//
// 其它值客户端会 logError「未知签到类型」，因此加载期校验。
type SigninConfig struct {
	ID   int32  `json:"id"`
	Note string `json:"note"`
	// Rewards 在真源里是 [首档奖励 id, 档位数]（如 [1001,28]），不是奖励列表。
	Rewards      LooseIntList `json:"Rewards"`
	Type         int32        `json:"Type"`
	TimeType     int32        `json:"TimeType"`
	Model        int32        `json:"model"`
	GetModel     int32        `json:"getModel"`
	Sort         int32        `json:"sort"`
	LabelContent string       `json:"labelContent"`
}

// SigninRewardConfig 对应 SigninrewardData_Xls（签到奖励表）。
type SigninRewardConfig struct {
	ID   int32  `json:"id"`
	Note string `json:"note"`
	// SignID 归属签到组（应等于 SigninConfig.ID）。
	SignID int32 `json:"sign_id"`
	// Rewards/RewardsCount 逐项配对：第 i 项奖励道具 Rewards[i] 数量 RewardsCount[i]。
	Rewards      LooseIntList `json:"Rewards"`
	RewardsCount LooseIntList `json:"RewardsCount"`
	// CostType/CostCount 是签到消耗（实测全表 CostType=1002 钻石、CostCount=10）。
	CostType  int32 `json:"CostType"`
	CostCount int32 `json:"CostCount"`
}

// DisassembleKey 是 ExtrapropdisassembleData_Xls 的四维主键。
type DisassembleKey struct {
	SuitType    int32
	Star        int32
	Quality     int32
	GoldAttrNum int32
}

// DisassembleConfig 对应 ExtrapropdisassembleData_Xls（装备分解回收表）。
//
// 客户端口径（EquipDataManager.GetEquipCastReturn + m_EquipCastReturnMap）：
//
//	suitType  <- EquipsuitData_Xls[equip.suitId].type
//	star      <- EquiplistData_Xls[tableId].star
//	quality   <- equip.quality
//	goldAttrNum <- 该装备 extraAttrs 中 intensify==5 的条数
//
// 命中后取 costID，再查 ItemcostData_Xls[costID].itemCost 作为回收材料。
type DisassembleConfig struct {
	ID          int32 `json:"id"`
	SuitType    int32 `json:"suitType"`
	Star        int32 `json:"star"`
	Quality     int32 `json:"quality"`
	GoldAttrNum int32 `json:"goldAttrNum"`
	CostID      int32 `json:"costID"`
}

// loadActivityConfigs 加载 t5 首批协议依赖的活动/签到/分解族共 8 张表
// （由 LoadAllConfigs 调用，调用者已持写锁）。
//
// 全部 fail-fast：这 8 张表是 12003/12000/4010 的唯一真源，缺任一张
// 就只能靠发明数值糊过去，属于 AGENTS.md 阶段三明令禁止的静态返回值。
func (m *ConfigManager) loadActivityConfigs(actualDir string) error {
	tabs := []error{
		loadHomeTable(filepath.Join(actualDir, "TimeeventData_Xls.json"), &m.activityEvents, "TimeeventData_Xls", 100),
		loadHomeTable(filepath.Join(actualDir, "TimeevntsubData_Xls.json"), &m.activitySubs, "TimeevntsubData_Xls", 100),
		loadHomeTable(filepath.Join(actualDir, "TimeeventchapterData_Xls.json"), &m.activityChapters, "TimeeventchapterData_Xls", 200),
		loadHomeTable(filepath.Join(actualDir, "EventtaskData_Xls.json"), &m.eventTasks, "EventtaskData_Xls", 1000),
		loadHomeTable(filepath.Join(actualDir, "EventtaskgroupData_Xls.json"), &m.eventTaskGroups, "EventtaskgroupData_Xls", 60),
		loadHomeTable(filepath.Join(actualDir, "SigninData_Xls.json"), &m.signinConfigs, "SigninData_Xls", 3),
		loadHomeTable(filepath.Join(actualDir, "SigninrewardData_Xls.json"), &m.signinRewards, "SigninrewardData_Xls", 40),
		loadHomeTable(filepath.Join(actualDir, "ExtrapropdisassembleData_Xls.json"), &m.disassembleCfg, "ExtrapropdisassembleData_Xls", 60),
	}
	for _, err := range tabs {
		if err != nil {
			return err
		}
	}

	// 反查索引：签到组 -> 该组奖励 id（升序）；分解表 -> 四维 key。
	m.signinRewardIDsBySign = make(map[int32][]int32, len(m.signinConfigs))
	for id, r := range m.signinRewards {
		if r == nil {
			continue
		}
		m.signinRewardIDsBySign[r.SignID] = append(m.signinRewardIDsBySign[r.SignID], id)
	}
	for sid := range m.signinRewardIDsBySign {
		sort.Slice(m.signinRewardIDsBySign[sid], func(i, j int) bool {
			return m.signinRewardIDsBySign[sid][i] < m.signinRewardIDsBySign[sid][j]
		})
	}
	m.disassembleByKey = make(map[DisassembleKey]*DisassembleConfig, len(m.disassembleCfg))
	for _, d := range m.disassembleCfg {
		if d == nil {
			continue
		}
		m.disassembleByKey[DisassembleKey{
			SuitType:    d.SuitType,
			Star:        d.Star,
			Quality:     d.Quality,
			GoldAttrNum: d.GoldAttrNum,
		}] = d
	}

	// 加载期不变量：签到组 model 必须只有 1/2（客户端其它值 logError 空转）。
	for id, s := range m.signinConfigs {
		if s == nil {
			continue
		}
		if s.Model != 1 && s.Model != 2 {
			return fmt.Errorf("SigninData_Xls[%d].model = %d，客户端只接受 1(SEVEN)/2(THIRTY)", id, s.Model)
		}
	}
	return nil
}

// GetActivityEvent 按活动主 id 取 TimeeventData_Xls 行。
func (m *ConfigManager) GetActivityEvent(id int32) (*ActivityEventConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.activityEvents[id]
	return cfg, ok
}

// GetActivitySub 按子活动 id 取 TimeevntsubData_Xls 行。
func (m *ConfigManager) GetActivitySub(id int32) (*ActivitySubConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.activitySubs[id]
	return cfg, ok
}

// GetActivityChapter 按章节 id 取 TimeeventchapterData_Xls 行。
func (m *ConfigManager) GetActivityChapter(id int32) (*ActivityChapterConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.activityChapters[id]
	return cfg, ok
}

// ActivityReplayEventID 返回限时活动在 TimeeventchapterData_Xls 中关联的常驻回放活动 ID（无关联返回 0）。
func (m *ConfigManager) ActivityReplayEventID(eventID int32) int32 {
	if m == nil || eventID <= 0 {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	best := int32(0)
	for _, ch := range m.activityChapters {
		if ch == nil || ch.BelongEvent != eventID || ch.ReplayBelongEvent <= 0 {
			continue
		}
		if best == 0 || ch.ReplayBelongEvent < best {
			best = ch.ReplayBelongEvent
		}
	}
	return best
}

// ActivityDisplayChapterIDs 返回归属某活动的全部章节 ID（升序去重），用于 GM 展示名称解析。
func (m *ConfigManager) ActivityDisplayChapterIDs(eventID int32) []int32 {
	if m == nil || eventID <= 0 {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen := make(map[int32]struct{}, 4)
	add := func(id int32) {
		if id <= 0 {
			return
		}
		if _, exists := m.activityChapters[id]; !exists {
			return
		}
		seen[id] = struct{}{}
	}
	for id, ch := range m.activityChapters {
		if ch == nil {
			continue
		}
		if ch.BelongEvent == eventID || ch.ReplayBelongEvent == eventID {
			add(id)
		}
	}
	if ev, ok := m.activityEvents[eventID]; ok && ev != nil {
		for _, sid := range ev.SubEvent {
			sub, sok := m.activitySubs[sid]
			if !sok || sub == nil {
				continue
			}
			add(sub.ChapterID)
			for _, cid := range sub.ExtraID {
				add(cid)
			}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]int32, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// ActivityChapterOfSection 反查某关卡属于哪个活动章节（t54 活动关独立进度容器用）。
//
// 线性扫 activityChapters 而不另建反向索引：活动章只有个位数（4501/4502/4503…），
// 而索引一旦与热更重载的表不同步就会把进度写进已经改号的章节。多章命中时取
// 章节 id 最小的一个（配表按活动期排序，小 id 是更早的常驻章），保证结果确定。
func (m *ConfigManager) ActivityChapterOfSection(sectionID int32) (int32, bool) {
	if sectionID <= 0 {
		return 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	best := int32(0)
	for id, ch := range m.activityChapters {
		if ch == nil {
			continue
		}
		for _, sec := range ch.Sections {
			if sec == sectionID {
				if best == 0 || id < best {
					best = id
				}
				break
			}
		}
	}
	if best == 0 {
		return 0, false
	}
	return best, true
}

// GetEventTask 按任务 id 取 EventtaskData_Xls 行。
func (m *ConfigManager) GetEventTask(id int32) (*EventTaskConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.eventTasks[id]
	return cfg, ok
}

// GetEventTaskGroup 按任务组 id 取 EventtaskgroupData_Xls 行。
func (m *ConfigManager) GetEventTaskGroup(id int32) (*EventTaskGroupConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.eventTaskGroups[id]
	return cfg, ok
}

// SigninConfigIDs 返回全部签到组 id（升序）。
//
// 用途：12014 ActivityConfigsPush 必须把 SigninData_Xls 的**每一组**都下发，
// 否则客户端 ActivityManager.UpdateConfig 建不出 m_SignData[model]，
// 签到面板 GetSignReward(type,index) 会在 nil 上索引崩溃
// （work/device_lua_all/ActivityManager.lua:535-547 无 nil 守卫）。
func (m *ConfigManager) SigninConfigIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.signinConfigIDsSorted)
	}
	return sortedMapKeys(m.signinConfigs)
}

// GetSigninConfig 按签到组 id 取 SigninData_Xls 行。
func (m *ConfigManager) GetSigninConfig(id int32) (*SigninConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.signinConfigs[id]
	return cfg, ok
}

// GetSigninReward 按签到奖励 id 取 SigninrewardData_Xls 行。
func (m *ConfigManager) GetSigninReward(id int32) (*SigninRewardConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.signinRewards[id]
	return cfg, ok
}

// SigninRewardIDsForSign 返回某个签到组的全部奖励 id（升序 = 档位顺序）。
//
// 客户端 SigninData.Rewards 只是一个 [首档 id, 档位数] 的提示，
// 真正的档位序列必须由服务端按 sign_id 反查后排序给出。
func (m *ConfigManager) SigninRewardIDsForSign(signID int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := m.signinRewardIDsBySign[signID]
	out := make([]int32, len(ids))
	copy(out, ids)
	return out
}

// GetDisassemble 按客户端四维口径取装备分解回收表行。
func (m *ConfigManager) GetDisassemble(suitType, star, quality, goldAttrNum int32) (*DisassembleConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.disassembleByKey[DisassembleKey{
		SuitType:    suitType,
		Star:        star,
		Quality:     quality,
		GoldAttrNum: goldAttrNum,
	}]
	return cfg, ok
}

// ActivityChapterIDsForSub 取子活动（章节组）下的章节 id 序列（t38 双参：
// subID 章节组 + eventID 当前活动；常驻回放活动按 ReplayBelongEvent 收录）。
//
// 关联口径：
//  1. 回放 path：ReplayBelongEvent==eventID && ActivityID==subID 的章节全部收录
//     （如 926 收录 4501/4502/4503；原活动 26 无此标注行，不会命中）；
//  2. 显式 path（回放 path 为空时）：真源 TimeevntsubData.extraId 首项即章节 id，
//     显式列 chapterId 多数为 0，仅在非零时优先使用。
//
// 回放命中的行即便同时出现在 extraId 里也不重复（去重保序：回放 path 按 id 升序）。
func (m *ConfigManager) ActivityChapterIDsForSub(subID, eventID int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sub, ok := m.activitySubs[subID]
	if !ok || sub == nil {
		return nil
	}
	if eventID != 0 {
		ev := m.activityEvents[eventID]
		isResident := ev != nil && ev.IsResident == 1
		var matched []int32
		for id, ch := range m.activityChapters {
			if ch == nil || ch.ActivityID != subID {
				continue
			}
			if isResident {
				if ch.ReplayBelongEvent == eventID {
					matched = append(matched, id)
				}
			} else if ch.BelongEvent == eventID || ch.ReplayBelongEvent == eventID {
				matched = append(matched, id)
			}
		}
		if len(matched) > 0 {
			sort.Slice(matched, func(i, j int) bool { return matched[i] < matched[j] })
			return matched
		}
	}
	var out []int32
	if sub.ChapterID != 0 {
		if _, ok := m.activityChapters[sub.ChapterID]; ok {
			out = append(out, sub.ChapterID)
		}
	}
	for _, id := range sub.ExtraID {
		if _, ok := m.activityChapters[id]; !ok {
			continue
		}
		dup := false
		for _, seen := range out {
			if seen == id {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, id)
		}
	}
	return out
}

// ActivitySubIDsForEvent 返回某活动下**可作为章节组消费**的子活动 id（type ∈ {2,5}）。
//
// 客户端 TimeEventChapterDataManager.UpdateInfo 只把 type==2 或 type==5 的
// sub id 当成章节组（loveData 集合），其它 type（如 4/7 的 Boss/COVER_LEVEL）
// 走各自独立面板，不能混进 12003 的 chapter 树。
func (m *ConfigManager) ActivitySubIDsForEvent(eventID int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ev, ok := m.activityEvents[eventID]
	if !ok || ev == nil {
		return nil
	}
	var out []int32
	for _, sid := range ev.SubEvent {
		sub, ok := m.activitySubs[sid]
		if !ok || sub == nil {
			continue
		}
		if sub.Type != 2 && sub.Type != 5 {
			continue
		}
		out = append(out, sid)
	}
	return out
}

// AllActivitySubIDsForEvent 返回某活动下全部有效子活动 id（覆盖 type ∈ {1,2,3,4,5,7,8,9}），
// 保留 ev.SubEvent 原始顺序（供 12003/12011 全子玩法组装使用）。
func (m *ConfigManager) AllActivitySubIDsForEvent(eventID int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSliceOrNil(m.allActivitySubIDsByEvent[eventID])
	}
	ev, ok := m.activityEvents[eventID]
	if !ok || ev == nil {
		return nil
	}
	var out []int32
	for _, sid := range ev.SubEvent {
		sub, ok := m.activitySubs[sid]
		if !ok || sub == nil {
			continue
		}
		out = append(out, sid)
	}
	return out
}

// GetActivitySubType 返回子活动 id 对应的 TimeevntsubData.type。
func (m *ConfigManager) GetActivitySubType(subID int32) (int32, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sub, ok := m.activitySubs[subID]
	if !ok || sub == nil {
		return 0, false
	}
	return sub.Type, true
}

// t17 活动商店三表（EventstoreData/EventgoodsData/TimeeventticketbossbattleData）——12019/12010/12027 数据源

// EventStoreConfig 活动商店分组配置（EventstoreData_Xls.json，39行）
type EventStoreConfig struct {
	ID              int32  `json:"id"`
	Name            string `json:"name"`
	UnlockType      int32  `json:"unlockType"`
	StartTime       int32  `json:"startTime"`
	EndTime         int32  `json:"endTime"`
	EventStoreChar  int32  `json:"eventStoreChar"`
	Dialogue        int32  `json:"dialogue"`
	GoodBg          string `json:"goodBg"`
	Bgm             int32  `json:"Bgm"`
	UnlockCondition int32  `json:"unlockCondition"`
}

// EventGoodsConfig 活动商品配置（EventgoodsData_Xls.json，681行）
type EventGoodsConfig struct {
	ID           int32        `json:"id"`
	ItemID       int32        `json:"itemId"`
	Note         string       `json:"note"`
	IsDouble     int32        `json:"isDouble"`
	ItemAmount   int32        `json:"itemAmount"`
	CostID       LooseIntList `json:"costId"`
	CostAmount   LooseIntList `json:"costAmount"`
	IsFree       int32        `json:"isFree"`
	FalseCost    int32        `json:"falseCost"`
	Times        int32        `json:"times"`
	RefreshType  LooseIntList `json:"refreshType"`
	DisCountTime int32        `json:"disCountTime"`
	GiftType     int32        `json:"GiftType"`
	GoodsLimit   LooseIntList `json:"goodsLimit"`
	TipID        int32        `json:"tipId"`
}

// TicketBossConfig 门票BOSS战配置（TimeeventticketbossbattleData_Xls.json，108行）
type TicketBossConfig struct {
	ID                 int32        `json:"id"`
	BattleID           int32        `json:"battleId"`
	CostItemID         int32        `json:"costItemID"`
	CostNum            LooseIntList `json:"costNum"`
	MaxBattleNum       int32        `json:"maxBattleNum"`
	MaxBuyNum          int32        `json:"maxBuyNum"`
	EnterCost          int32        `json:"enterCost"`
	EventCoin          int32        `json:"eventCoin"`
	Difficulty         int32        `json:"difficulty"`
	ChaterID           int32        `json:"chaterId"`
	IsLimited          int32        `json:"isLimited"`
	MapScene           int32        `json:"mapScene"`
	RecommendStrength  int32        `json:"recommendstrength"`
	FirstRewardDisplay LooseIntList `json:"firstRewardDisplay"`
	RewardID           LooseIntList `json:"rewardId"`
	ServerRewardID     LooseIntList `json:"serverRewardid"`
	UnlockCondition    LooseIntList `json:"unlockCondition"`
	UnlockParam1       LooseIntList `json:"unlockParam1"`
	UnlockParam2       LooseIntList `json:"unlockParam2"`
	SkipBattle         int32        `json:"SkipBattle"`
	SkipConsume        LooseIntList `json:"SkipConsume"`
	SkipRewardID       LooseIntList `json:"SkipRewardid"`
	BossName           string       `json:"bossName"`
	BossDesc           string       `json:"bossDesc"`
}

func (m *ConfigManager) loadActivityStoreTablesLocked(actualDir string) error {
	var eventStores map[int32]*EventStoreConfig
	if err := loadJSONMap(filepath.Join(actualDir, "EventstoreData_Xls.json"), &eventStores); err != nil {
		return fmt.Errorf("failed to load EventstoreData: %w", err)
	}
	var eventGoods map[int32]*EventGoodsConfig
	if err := loadJSONMap(filepath.Join(actualDir, "EventgoodsData_Xls.json"), &eventGoods); err != nil {
		return fmt.Errorf("failed to load EventgoodsData: %w", err)
	}
	var ticketBosses map[int32]*TicketBossConfig
	if err := loadJSONMap(filepath.Join(actualDir, "TimeeventticketbossbattleData_Xls.json"), &ticketBosses); err != nil {
		return fmt.Errorf("failed to load TimeeventticketbossbattleData: %w", err)
	}
	m.eventStores = eventStores
	m.eventGoods = eventGoods
	m.ticketBosses = ticketBosses
	return nil
}

// GetEventStore 返回活动商店分组行。
func (m *ConfigManager) GetEventStore(id int32) (*EventStoreConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.eventStores[id]
	return c, ok
}

// eventStoreGoodsPrefixByStore maps the 8 multi-tab / mismatched-coin Eventstore
// shelves to their exact EventgoodsData_Xls ID prefixes (id/100).
//
// Why this is required instead of TimeeventData.coinId alone:
//   - Act 63 (FAG Phase 2): TimeeventData.coinId=1350 (gacha box), while stores
//     7002001..7002003 sell 92101xx (1352 + 1001 Gold), 92201xx (1352), 92301xx (1352).
//   - Act 54 (Madoka): TimeeventData.coinId=1261 (gacha box), while stores
//     7001600..7001601 sell 91601xx (1064/1065/1260) and 91701xx (1260).
//   - Act 51 (FAG Phase 1): TimeeventData.coinId=0, while store 7001400 sells 91401xx (1221).
//   - Act 93 (Neptune): stores 7003400 and 7003401 both use 1134, so tab 1 (98401xx)
//     and tab 2 (98501xx, unlockType=3) must be partitioned per tab.
var eventStoreGoodsPrefixByStore = map[int32]int32{
	7001400: 91401,
	7001600: 91601,
	7001601: 91701,
	7002001: 92101,
	7002002: 92201,
	7002003: 92301,
	7003400: 98401,
	7003401: 98501,
}

var eventStorePrimaryCoinOverride = map[int32]int32{
	7001400: 1221,
	7001600: 1260,
	7001601: 1260,
	7002001: 1352,
	7002002: 1352,
	7002003: 1352,
	7003400: 1134,
	7003401: 1134,
}

// GetEventStoreCoinByStore 反查活动商店分组绑定的主要活动币。
//
// 绝大多数常规活动商店由 TimeeventData.storeId→coinId 一一确定；
// 多页签或抽奖币/商店币分离的活动（51/54/63/93）返回对应商店实际使用的主活动币。
// 无映射（未登记分组）返回 false，调用方按空货架/拒绝处理。
func (m *ConfigManager) GetEventStoreCoinByStore(storeID int32) (int32, bool) {
	if m == nil || storeID <= 0 {
		return 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.eventStores[storeID] == nil {
		return 0, false
	}
	if coin, ok := eventStorePrimaryCoinOverride[storeID]; ok {
		return coin, true
	}
	for _, ev := range m.activityEvents {
		if ev != nil && activityEventHasStore(ev, storeID) && ev.CoinID > 0 {
			return ev.CoinID, true
		}
	}
	return 0, false
}

// EventStoreGoods 返回指定活动商店（EventstoreData.id）的有序货架商品列表。
//
// 多页签 / 异币商店按 EventgoodsData_Xls 明确的商品分段归属各自页签；
// 其余 31 个常规活动商店保持原有「唯一标价币 == 本店活动币」口径。
func (m *ConfigManager) EventStoreGoods(storeID int32) []*EventGoodsConfig {
	if m == nil || storeID <= 0 {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.eventStores[storeID] == nil {
		return nil
	}
	if prefix, ok := eventStoreGoodsPrefixByStore[storeID]; ok {
		out := make([]*EventGoodsConfig, 0, 20)
		for _, id := range AllEventGoodsIDs() {
			if id/100 != prefix {
				continue
			}
			if g := m.eventGoods[id]; g != nil {
				out = append(out, g)
			}
		}
		return out
	}
	var coin int32
	for _, ev := range m.activityEvents {
		if ev != nil && activityEventHasStore(ev, storeID) && ev.CoinID > 0 {
			coin = ev.CoinID
			break
		}
	}
	if coin <= 0 {
		return nil
	}
	out := make([]*EventGoodsConfig, 0, 24)
	for _, id := range AllEventGoodsIDs() {
		g := m.eventGoods[id]
		if g == nil || len(g.CostID) != 1 || g.CostID[0] != coin {
			continue
		}
		out = append(out, g)
	}
	return out
}

// EventStoreHasGoods 报告 goodsID 是否属于指定活动商店 storeID 的合法货架。
func (m *ConfigManager) EventStoreHasGoods(storeID, goodsID int32) bool {
	if m == nil || storeID <= 0 || goodsID <= 0 {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.eventStores[storeID] == nil {
		return false
	}
	g := m.eventGoods[goodsID]
	if g == nil {
		return false
	}
	if prefix, ok := eventStoreGoodsPrefixByStore[storeID]; ok {
		return goodsID/100 == prefix
	}
	for _, ev := range m.activityEvents {
		if ev != nil && activityEventHasStore(ev, storeID) && ev.CoinID > 0 {
			return len(g.CostID) == 1 && g.CostID[0] == ev.CoinID
		}
	}
	return false
}

// ResolveEventForStore 根据 EventstoreData.id 反查其所属主活动及该活动的有序商店页签列表。
func (m *ConfigManager) ResolveEventForStore(storeID int32) (*ActivityEventConfig, []int32) {
	if m == nil || storeID <= 0 {
		return nil, nil
	}
	for _, eventID := range m.AllEventIDs() {
		storeIDs := m.ActivityStoreIDs(eventID)
		for _, sid := range storeIDs {
			if sid == storeID {
				ev, _ := m.GetActivityEvent(eventID)
				return ev, storeIDs
			}
		}
	}
	return nil, nil
}

// ActivityStoreIDs resolves the original primary/extra/public store bindings.
func (m *ConfigManager) ActivityStoreIDs(activityID int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	event := m.activityEvents[activityID]
	if event == nil {
		return nil
	}
	if event.PublicEventID > 0 {
		event = m.activityEvents[event.PublicEventID]
		if event == nil {
			return nil
		}
	}
	ids := []int32{event.StoreID}
	ids = append(ids, event.ExtraStoreIDs...)
	result := make([]int32, 0, len(ids))
	seen := make(map[int32]bool, len(ids))
	for _, id := range ids {
		if id > 0 && !seen[id] && m.eventStores[id] != nil {
			result = append(result, id)
			seen[id] = true
		}
	}
	return result
}

func activityEventHasStore(event *ActivityEventConfig, storeID int32) bool {
	if event.StoreID == storeID {
		return true
	}
	for _, id := range event.ExtraStoreIDs {
		if id == storeID {
			return true
		}
	}
	return false
}

// GetEventGoods 返回活动商品行。
func (m *ConfigManager) GetEventGoods(id int32) (*EventGoodsConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.eventGoods[id]
	return c, ok
}

// GetTicketBoss 返回门票BOSS战行。
func (m *ConfigManager) GetTicketBoss(id int32) (*TicketBossConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.ticketBosses[id]
	return c, ok
}
