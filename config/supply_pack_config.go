package config

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"time"
)

// 签到页「每日定点补给」礼包族配置（PromotionconfigData_Xls / DailypackData_Xls）。
//
// 背景：客户端签到页左侧列表里有一张「每日补给」卡片，数据来自两条独立来源，
// 缺一不可，缺任何一条都会让卡片渲染时崩（都是无 nil 保护的点号取值）：
//
//  1. PromotionconfigData_Xls id=17（name「每日定点补给」，open=1，template=0 即
//     PROMOTION_TYPE.OTHER，endTime=1909370857，sort=2）：
//     uiParams = {titleText:"每日补给", isSupplyPack:"True", itemid:94000003,
//     showsign:"True", signType:5}。
//     客户端 SignDataManager.lua:263-283 的「每日礼包」分支遍历
//     PromotionInfoManager.GetActivePromotionDatas(CONST.PROMOTION_TYPE.OTHER)，
//     命中 template==0 且时间在 [startTime,endTime] 的行后，必须同时满足
//     v.uiParams and v.uiParams.isSupplyPack 才会造出
//     {type = CONST.SIGN_TYPE.DAILY(5), id = uiParams.itemid, sort, titleText,
//      isOpen = needOpen, day = 0} 这张卡片。
//  2. DailypackData_Xls id=94000003（type=2，time=7，dailyReward 4 项）：
//     卡片渲染时 UISignCtrl.lua:157-167 直接取
//     DailypackData_Xls.GetExcelData(cellData.id).time 拼
//     I18nFormat.GetString('dailybox_7day', time)，
//     并在 ShowReward（:400-440）里取 DailyPackDataMananger 条目的 .rewards。
//
// 服务端职责（12017 DailyPackPush，见 handler/daily_pack.go）：
//   - DailyPackReward.id        = uiParams.itemid（94000003）
//   - DailyPackReward.endTime   = PromotionconfigData.endTime（1909370857）
//   - DailyPackReward.rewards   = DailypackData.dailyReward（4 项）
//   - DailyPackReward.overDays  = DailypackData.time（7）
// 这几项全部从配表读，禁止写死，也禁止凭空发明有效期。
//
// 数据来源：server/data/config/*.json 由 tools/lua_excel_to_json.py 从
// client_dump/lua/Game/Excel/*.lua 按 Lua 重建（client_dump/configs/*.json 旧
// JSON 把 uiParams/params 等嵌套表截断成 "{" 这类残片，不可用）。
// 行数硬对账：PromotionconfigData_Xls 声明 579 行 / 解析 579 行；
// DailypackData_Xls 声明 3 行 / 解析 3 行。

// PromotionUiParams 对应 PromotionconfigData_Xls.uiParams。
//
// 全表 uiParams 的键集已穷举：字符串键 bgMaskName / bgTextureName /
// btnNormalTextureName / btnSecltTextureName / btnTextureName / descText1 /
// entranceIcon / helpDesc / helpTime / helpTitle / hideOnFinish / isDailySign /
// isDrawCard / isMonthCard / isSupplyPack / mainBtnTextureName / showsign /
// titleText，整数键 adTimePosX / adTimePosY / bgPosX / bgPosY / btnPosX /
// btnPosY / itemid / mPosX / mPosY / signType。
// 本结构只建模服务端真正消费的字段；未列出的键由 encoding/json 直接忽略。
//
// 注意 isSupplyPack / isDailySign / isMonthCard / isDrawCard / showsign /
// hideOnFinish 在源表里是字符串 "True"/"False"（不是 bool），按字符串收，
// 判定时与 "True" 精确比较，避免 "False" 被误判为真。
type PromotionUiParams struct {
	TitleText    string `json:"titleText"`
	IsSupplyPack string `json:"isSupplyPack"`
	IsDailySign  string `json:"isDailySign"`
	IsMonthCard  string `json:"isMonthCard"`
	IsDrawCard   string `json:"isDrawCard"`
	Showsign     string `json:"showsign"`
	HideOnFinish string `json:"hideOnFinish"`
	EntranceIcon string `json:"entranceIcon"`
	ItemID       int32  `json:"itemid"`
	SignType     int32  `json:"signType"`
}

// PromotionConfig 对应 PromotionconfigData_Xls（活动/礼包总表，579 行）。
//
// params 是全表差异最大的自由结构（timeEventId / eventStore / rewards /
// currencyId / costIds ... 数十种键，且同一键在不同行可能是表也可能是数组），
// 本批不消费，原样保留为 RawMessage，避免为它发明 schema。
type PromotionConfig struct {
	ID        int32           `json:"id"`
	Name      string          `json:"name"`
	Open      int32           `json:"open"`
	StartTime int32           `json:"startTime"`
	EndTime   int32           `json:"endTime"`
	Template  int32           `json:"template"`
	Sort      int32           `json:"sort"`
	Params    json.RawMessage `json:"params"`
	// RawUiParams / RawBannerImage 保留配表 uiParams / bannerImage 的原始 JSON 文本。
	//
	// 为什么不能只留结构体：19002 PromotionInfoPush 把 uiParams / bannerImage 当
	// **字符串**下发，客户端 PromotionInfoData.lua:20-74 用 cjson 强解析后按键取值，
	// 不同活动读的键完全不同（isDailySign / isMonthCard / isDrawCard / isSupplyPack /
	// bgTextureName / bgPosX ...；bannerImage 是对象 {bannerType,bannerImage,jumpTo,ID}）。
	// 结构体只建模服务端自己消费的键，若拿结构体回写，其余键会被静默丢弃 ⇒
	// 客户端签到列表的四类卡片就少字段。故一律原样透传配表文本，不重构、不补默认值。
	RawUiParams    json.RawMessage `json:"uiParams"`
	RawBannerImage json.RawMessage `json:"bannerImage"`
	// UiParams 由 RawUiParams 在加载后解析而来（见 loadSupplyPackConfigs），
	// 只供服务端判定用，不参与 JSON 编解码，避免与 RawUiParams 争同一 tag。
	UiParams             *PromotionUiParams `json:"-"`
	activityID           int32
	rewardTreeOriginNode int32
}

// SupplyPackItemID 返回「签到页补给礼包」的礼包道具 id；不是补给礼包的行返回 false。
//
// 判定口径镜像客户端 SignDataManager.lua:271 的 v.uiParams.isSupplyPack：
// 全表 579 行里 isSupplyPack 只有 "True" 与 null 两种取值，且仅 id=17 为 "True"。
func (p *PromotionConfig) SupplyPackItemID() (int32, bool) {
	if p == nil || p.UiParams == nil || p.UiParams.IsSupplyPack != "True" {
		return 0, false
	}
	if p.UiParams.ItemID <= 0 {
		return 0, false
	}
	return p.UiParams.ItemID, true
}

// DailypackReward 对应 DailypackData_Xls.dailyReward 的元素。
type DailypackReward struct {
	ItemID int32 `json:"itemId"`
	Num    int32 `json:"num"`
}

// DailypackConfig 对应 DailypackData_Xls（每日礼包奖励表，3 行）。
//
// 94000001 type=1 time=10 dailyReward=[{1020,1}]
// 94000002 type=2 time=1  dailyReward=[{1018,1},{1002,90},{60000030,3},{10080012,2}]
// 94000003 type=2 time=7  dailyReward=[{1018,1},{1002,90},{60000030,3},{10080012,2}]
//
// 交叉验证：94000003 的 dailyReward 与客户端 ItemshowData_Xls_1.lua:1175
// 「每日定点补给（7天）」的 packContent 四项完全一致（1018x1 / 1002x90 /
// 60000030x3 / 10080012x2），说明 dailyReward 就是礼包内容，可直接作为
// 12017 的 rewards 下发。
type DailypackConfig struct {
	ID             int32             `json:"id"`
	Type           int32             `json:"type"`
	DailyReward    []DailypackReward `json:"dailyReward"`
	DifDailyReward json.RawMessage   `json:"difdailyReward"`
	BuyReward      json.RawMessage   `json:"buyReward"`
	Time           int32             `json:"time"`
	Mail           int32             `json:"mail"`
}

// loadSupplyPackConfigs 加载签到页补给礼包族 2 张表（由 LoadAllConfigs 调用，
// 调用者已持写锁）。fail-fast：缺表就只能发明 endTime / rewards / 有效期，
// 正是 AGENTS.md 第五章「严禁写死静态返回值」所禁止的。
func (m *ConfigManager) loadSupplyPackConfigs(actualDir string) error {
	tabs := []error{
		loadHomeTable(filepath.Join(actualDir, "PromotionconfigData_Xls.json"), &m.promotionConfigs, "PromotionconfigData_Xls", 579),
		loadHomeTable(filepath.Join(actualDir, "DailypackData_Xls.json"), &m.dailypacks, "DailypackData_Xls", 3),
	}
	for _, err := range tabs {
		if err != nil {
			return err
		}
	}

	// 从原始 params 提取活动关联，并缓存判定用的 uiParams。
	for _, row := range m.promotionConfigs {
		if row == nil {
			continue
		}
		var params struct {
			TimeEventID int32 `json:"timeEventId"`
			RewardTree  *struct {
				OriginNode int32 `json:"originNode"`
			} `json:"rewardTree"`
		}
		if len(row.Params) > 0 && json.Unmarshal(row.Params, &params) == nil {
			row.activityID = params.TimeEventID
			if params.RewardTree != nil {
				row.rewardTreeOriginNode = params.RewardTree.OriginNode
			}
		}
		if len(row.RawUiParams) == 0 {
			continue
		}
		parsed := &PromotionUiParams{}
		if err := json.Unmarshal(row.RawUiParams, parsed); err == nil {
			row.UiParams = parsed
		}
	}

	// 反查索引：补给礼包行（isSupplyPack == "True"）按 sort 升序。
	// 客户端按 PromotionInfoManager 的行序遍历，服务端 push 顺序同样要稳定。
	m.supplyPackPromotions = m.supplyPackPromotions[:0]
	for _, row := range m.promotionConfigs {
		if _, ok := row.SupplyPackItemID(); ok {
			m.supplyPackPromotions = append(m.supplyPackPromotions, row)
		}
	}
	sort.Slice(m.supplyPackPromotions, func(i, j int) bool {
		if m.supplyPackPromotions[i].Sort != m.supplyPackPromotions[j].Sort {
			return m.supplyPackPromotions[i].Sort < m.supplyPackPromotions[j].Sort
		}
		return m.supplyPackPromotions[i].ID < m.supplyPackPromotions[j].ID
	})
	return nil
}

// GetPromotion 返回 PromotionconfigData_Xls 的一行（12017 的 endTime 来源）。
func (m *ConfigManager) GetPromotion(id int32) (*PromotionConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.promotionConfigs[id]
	return cfg, ok
}

// RewardTreeID 解析 template==51 积分树活动 params.rewardTree.originNode 对应的 TreeID。
// 若活动不存在、非 template==51、未配置 rewardTree.originNode 或根节点缺失，返回 (0, false)。
func (m *ConfigManager) RewardTreeID(promotionID int32) (int32, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	promo := m.promotionConfigs[promotionID]
	if promo == nil || promo.Template != 51 || promo.rewardTreeOriginNode <= 0 {
		return 0, false
	}
	origin, ok := m.rewardTreeNodes[promo.rewardTreeOriginNode]
	if !ok || origin == nil || origin.TreeID <= 0 {
		return 0, false
	}
	return origin.TreeID, true
}

// PromotionActivityLinks returns the promotion-to-activity relationships loaded from the tables.
func (m *ConfigManager) PromotionActivityLinks() map[int32]int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	links := make(map[int32]int32)
	for id, row := range m.promotionConfigs {
		if row != nil && row.activityID > 0 && m.activityEvents[row.activityID] != nil {
			links[id] = row.activityID
		}
	}
	return links
}

// GetDailypack 返回 DailypackData_Xls 的一行（12017 的 rewards/overDays 来源）。
func (m *ConfigManager) GetDailypack(id int32) (*DailypackConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.dailypacks[id]
	return cfg, ok
}

// AllDailypacks 返回 DailypackData_Xls 的全部行（按 id 升序）。
//
// 供 M03 的 3012 ManyPack_S2C_Push 构造多日礼包列表：客户端
// MonthCardDataMananger.InitSmallCard 遍历 msg.pack，按 pack.id 作为
// DailypackData 的主键查表取展示信息，所以下发集合必须来自该配表本身。
func (m *ConfigManager) AllDailypacks() []*DailypackConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.dailypacksSorted)
	}
	return buildSortedNonNilValues(m.dailypacks, func(v *DailypackConfig) int32 { return v.ID })
}

// OpenPromotions 返回「已开启且当前落在时间窗内」的全部活动/礼包行（按 sort、id 升序）。
//
// 判定口径镜像客户端 PromotionInfoManager：
//   - PromotionInfoManager.lua:160-176 SetPromotion：只把 open==1 的行存进 m_PromotionData；
//   - PromotionInfoManager.lua:64-79 GetActivePromotionDatas：注册后再按
//     TimeCenter.Now() 落在 [startTime, endTime] 内过滤。
//
// 服务端只在登录期下发一次 19002，所以两层过滤都必须在服务端先做：否则已结束的活动
// 会被客户端 SetPromotion 注册后又立刻被 GetActivePromotionDatas 过滤掉（白占带宽），
// 而未开始的活动会被下发给客户端当作已开启（错误提示/空入口）。
//
// 2026-11-06 实测：579 行里 open==1 且时间窗内只有 id=7（开服签到，template=7=SIGN）、
// 10（每日签到，isDailySign）、11（月卡，isMonthCard）、16（新人每日招募证，isDrawCard）、
// 17（每日定点补给，isSupplyPack）这 5 行 —— 恰好覆盖客户端签到页左侧列表的四类卡片
// 与补给卡；此前只下发 id=17，其余四类卡片在客户端侧根本不会生成。
func (m *ConfigManager) OpenPromotions(now time.Time) []*PromotionConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	nowUnix := now.Unix()
	out := make([]*PromotionConfig, 0, len(m.promotionConfigs))
	for _, row := range m.promotionConfigs {
		if row == nil || row.Open != 1 {
			continue
		}
		if int64(row.StartTime) > nowUnix || int64(row.EndTime) < nowUnix {
			continue
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Sort != out[j].Sort {
			return out[i].Sort < out[j].Sort
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// OpenTimedActivityIDs 返回全部 open==1、template==1（TIMED_ACTIVITY）且带
// params.timeEventId 的活动 id（去重升序，不受时间窗限制）。
//
// 用途（P2-4）：客户端 UIHandbook_CGCtrl/PlotCtrl 的「活动」页签用
// PromotionInfoManager.GetActivityPromotionDatas(skipTimeCheck=true) 只按
// params.timeEventId 匹配 Illustratedbook*Data.ActivityId；19002 若只下发当前
// 时间窗内的 promotion，历史活动 CG/剧情相册会整页不显示。服务端另行补一组
// 「只服务图鉴匹配」的合成 promotion（见 handler.handbookPromotionWire），
// 其时间窗为 0 所以其它按真实时间过滤的 UI 不受影响。
func (m *ConfigManager) OpenTimedActivityIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.openTimedActivityIDsSorted)
	}
	seen := make(map[int32]bool, len(m.promotionConfigs))
	out := make([]int32, 0, len(m.promotionConfigs))
	for _, row := range m.promotionConfigs {
		if row == nil || row.Open != 1 || row.Template != 1 || row.activityID <= 0 {
			continue
		}
		if seen[row.activityID] {
			continue
		}
		seen[row.activityID] = true
		out = append(out, row.activityID)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// PromotionsByTemplate returns configured rows, newest first, regardless of window.
func (m *ConfigManager) PromotionsByTemplate(template int32) []*PromotionConfig {
	m.mu.RLock()
	if m.sortedStaticCachesReady {
		out := cloneSliceOrNil(m.promotionsByTemplate[template])
		m.mu.RUnlock()
		return out
	}
	var out []*PromotionConfig
	for _, row := range m.promotionConfigs {
		if row != nil && row.Template == template {
			out = append(out, row)
		}
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartTime != out[j].StartTime {
			return out[i].StartTime > out[j].StartTime
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// SupplyPackPromotions 返回全部补给礼包行（按 sort 升序）。
func (m *ConfigManager) SupplyPackPromotions() []*PromotionConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*PromotionConfig, len(m.supplyPackPromotions))
	copy(out, m.supplyPackPromotions)
	return out
}
