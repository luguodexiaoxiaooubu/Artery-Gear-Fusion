// Code generated external loader for activity_full_tables.
// Data is loaded at runtime from <configDir>/generated/activity_full_tables.json(.gz).
package config

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

type ActivityItemReward struct {
	ItemID int32
	Count  int32
}

type ResidentActivityInfo struct {
	ID            int32
	EventNumber   int32
	EventShowTime int64
	OpenTime      int64
}

type ActivityFullEventMeta struct {
	ID            int32
	Name          string
	Type          int32
	IsResident    int32
	EventNumber   int32
	EventShowTime int64
	OpenTime      int64
	StartTime     int64
	EndTime       int64
	TaskGroup     int32
	CoinID        int32
	PointID       int32
	StoreID       int32
	PointRank     []int32
	RandomGroup   []int32
}

type JigsawPuzzleConfig struct {
	ID          int32
	Pieces      []int32
	DropPreview []int32
	DropID      int32
}

type JigsawPieceConfig struct {
	ID       int32
	UnlockPt int32
}

type LevelGameConfig struct {
	ID          int32
	TimeEventID int32
	Levels      []int32
}

type LevelGameSectionConfig struct {
	ID        int32
	Documents []int32
	Type      int32
	WinScore  int32
}

type ReasoningSandboxGroupConfig struct {
	ID              int32
	EventID         int32
	BaseIDs         []int32
	ReasoningResult []int32
	ClueIDs         []int32
	DefaultEnding   int32
}

type ReasoningSandboxBaseConfig struct {
	ID       int32
	OpenType int32
	AreaClue []int32
}

type ReasoningDataConfig struct {
	ID               int32
	SandboxID        int32
	ClueList         []int32
	UnlockSection    int32
	CorrectReasoning int32
}

type ReasoningClueConfig struct {
	ID       int32
	EventID  int32
	OpenType int32
}

type EventPointRankConfig struct {
	ID          int32 `json:"id"`
	PointNum    int32 `json:"pointNum"`
	RewardGroup int32 `json:"rewardGroup"`
	BelongGroup int32 `json:"belongGroup"`
}

type EventPointRankGroupConfig struct {
	ID       int32  `json:"id"`
	MainIcon string `json:"mainIcon"`
}

type ReturnEventConfig struct {
	ID            int32
	UIType        int32
	EventDuration int32
	PlotMainID    int32
}

type ReturnRewardDisplayConfig struct {
	ID          int32
	UIType      int32
	CharacterID int32
}

type ReturnSignInConfig struct {
	ID         int32
	GroupID    int32
	Rewards    []int32
	RewardsNum []int32
}

type ReturnTaskGroupConfig struct {
	ID         int32
	Tasks      []int32
	CurrencyID int32
}

type ServerBossGroupConfig struct {
	ID                  int32
	CurrencyID          int32
	MaxChallengeNum     int32
	DefaultChallengeNum int32
	ChallengeRecharge   int32
	RechargeCoolDown    int32
	RankingGroup        int32
}

type ServerBossBattleConfig struct {
	ID            int32
	IsSpecialCost int32
}

type ServerBossBattleRewardConfig struct {
	ID             int32
	RewardGroupID  int32
	DamageRequired int32
	BattleReward   int32
}

type ServerBossModeConfig struct {
	ID                int32
	ModeBattle        int32
	ServerBossPhases  []int32
	BattleRewardGroup int32
}

type ServerBossStepEventConfig struct {
	ID            int32
	TriggerType   int32
	TriggerParam  []int32
	TriggeredPlot int32
}

type PromotionCumGearConfig struct {
	PromotionID int32
	Template    int32
	GearID      int32
	Cost        int32
	CostIDs     []int32
	CostTimes   []int32
	Rewards     []ActivityItemReward
}

type MonthCardConfig struct {
	ID          int32
	Type        int32
	MaxNum      int32
	Duration    int32
	PaymentID   int32
	StoreID     int32
	GoodsID     int32
	BuyRewards  []ActivityItemReward
	DailyReward []ActivityItemReward
}

type EventPassTaskConfig struct {
	ID         int32
	WhichGroup int32
	WhichWeek  int32
	FunType    int32
	Parameter  []int32
	NextTask   int32
	Rewards    []ActivityItemReward
}

type EventSectionConfig struct {
	ID          int32
	Chapter     int32
	SectionType int32
	MapCost     int32
}

type EventUnchainedSectionConfig struct {
	ID            int32
	BelongChapter int32
	SectionCost   int32
	RewardIDs     []int32
	FirstRewards  []int32
	BattleID      int32
}

type EventSpireConfig struct {
	ID        int32
	Group     int32
	EnterCost int32
}

type EventFashionChapterConfig struct {
	ID       int32
	EventID  int32
	Sections []int32
}

var (
	activityFullDataMu              sync.Mutex
	activityFullDataLoaded          bool
	embeddedActivityEventMetas      []ActivityFullEventMeta
	embeddedJigsawPuzzles           []JigsawPuzzleConfig
	embeddedJigsawPieces            []JigsawPieceConfig
	embeddedLevelGames              []LevelGameConfig
	embeddedLevelGameSections       []LevelGameSectionConfig
	embeddedReasoningGroups         []ReasoningSandboxGroupConfig
	embeddedReasoningBases          []ReasoningSandboxBaseConfig
	embeddedReasoningResults        []ReasoningDataConfig
	embeddedReasoningClues          []ReasoningClueConfig
	embeddedEventPointRanks         []EventPointRankConfig
	embeddedEventPointRankGroups    []EventPointRankGroupConfig
	embeddedReturnEvents            []ReturnEventConfig
	embeddedReturnRewardDisplays    []ReturnRewardDisplayConfig
	embeddedReturnSignIns           []ReturnSignInConfig
	embeddedReturnTaskGroups        []ReturnTaskGroupConfig
	embeddedServerBossGroups        []ServerBossGroupConfig
	embeddedServerBossBattles       []ServerBossBattleConfig
	embeddedServerBossBattleRewards []ServerBossBattleRewardConfig
	embeddedServerBossModes         []ServerBossModeConfig
	embeddedServerBossStepEvents    []ServerBossStepEventConfig
	embeddedPromotionCumGears       []PromotionCumGearConfig
	embeddedMonthCards              []MonthCardConfig
	embeddedEventPassTasks          []EventPassTaskConfig
	embeddedEventSections           []EventSectionConfig
	embeddedEventUnchainedSections  []EventUnchainedSectionConfig
	embeddedEventSpires             []EventSpireConfig
	embeddedEventFashionChapters    []EventFashionChapterConfig
	embeddedEventGoodsIDs           []int32
)

func loadActivityFullDataLocked() {
	var p activityFullEmbeddedPayload
	LoadGeneratedTable("activity_full_tables", &p)
	embeddedActivityEventMetas = p.EventMetas
	embeddedJigsawPuzzles = p.JigsawPuzzles
	embeddedJigsawPieces = p.JigsawPieces
	embeddedLevelGames = p.LevelGames
	embeddedLevelGameSections = p.LevelGameSections
	embeddedReasoningGroups = p.ReasoningGroups
	embeddedReasoningBases = p.ReasoningBases
	embeddedReasoningResults = p.ReasoningResults
	embeddedReasoningClues = p.ReasoningClues
	embeddedEventPointRanks = p.EventPointRanks
	embeddedEventPointRankGroups = p.EventPointRankGroups
	embeddedReturnEvents = p.ReturnEvents
	embeddedReturnRewardDisplays = p.ReturnRewardDisplays
	embeddedReturnSignIns = p.ReturnSignIns
	embeddedReturnTaskGroups = p.ReturnTaskGroups
	embeddedServerBossGroups = p.ServerBossGroups
	embeddedServerBossBattles = p.ServerBossBattles
	embeddedServerBossBattleRewards = p.ServerBossBattleRewards
	embeddedServerBossModes = p.ServerBossModes
	embeddedServerBossStepEvents = p.ServerBossStepEvents
	embeddedPromotionCumGears = p.PromotionCumGears
	embeddedMonthCards = p.MonthCards
	embeddedEventPassTasks = p.EventPassTasks
	embeddedEventSections = p.EventSections
	embeddedEventUnchainedSections = p.EventUnchainedSections
	embeddedEventSpires = p.EventSpires
	embeddedEventFashionChapters = p.EventFashionChapters
	embeddedEventGoodsIDs = p.EventGoodsIDs
}

func ensureActivityFullDataLoaded() {
	activityFullDataMu.Lock()
	defer activityFullDataMu.Unlock()
	if activityFullDataLoaded {
		return
	}
	loadActivityFullDataLocked()
	activityFullDataLoaded = true
}

func reloadActivityFullData() {
	activityFullDataMu.Lock()
	loadActivityFullDataLocked()
	activityFullDataLoaded = true
	activityFullDataMu.Unlock()

	activityFullMgrMu.Lock()
	activityFullMgr = nil
	activityFullMgrMu.Unlock()
}

// 表统计：TimeeventBossBattle=55, TimeeventTicketBossBattle=108, TimeeventFashion=12, TimeeventPad=5, EventPassTaskGroup=1, ServerBossRankings=10
var (
	EmbeddedActivityLuaTableCounts = map[string]int{
		"TimeeventData":                       119,
		"JigsawpuzzleData":                    4,
		"JigsawpuzzlepieceData":               21,
		"LevelgameData":                       2,
		"LevelgamesectionData":                6,
		"ReasoningsandboxgroupData":           4,
		"ReasoningsandboxbaseData":            20,
		"ReasoningdataData":                   66,
		"ReasoningcluedataData":               80,
		"TimeeventpointrankData":              289,
		"TimeeventpointrankgroupData":         8,
		"ReturneventData":                     1,
		"ReturneventreturnrewardData":         1,
		"ReturneventsigninData":               7,
		"ReturneventtaskgroupData":            1,
		"TimeeventserverbossgroupData":        3,
		"TimeeventserverbossbattleData":       3,
		"TimeeventserverbossbattlerewardData": 5,
		"TimeeventserverbossmodesData":        8,
		"TimeeventserverbossrankingsData":     10,
		"TimeeventserverbossstepeventsData":   19,
		"MonthcardData":                       1,
		"EventpasstaskData":                   35,
		"EventpasstaskgroupData":              1,
		"TimeeventsectionData":                27,
		"TimeeventbossbattleData":             55,
		"TimeeventticketbossbattleData":       108,
		"TimeeventunchainedsectionData":       3,
		"TimeeventspireData":                  10,
		"TimeeventfashionData":                12,
		"TimeeventfashionchapterData":         3,
		"TimeeventpadData":                    5,
		"EventgoodsData":                      681,
	}
)

// ── ActivityFullManager 单例（零工作目录依赖） ──────────────

type ActivityFullManager struct {
	mu sync.RWMutex

	residentActivities []ResidentActivityInfo
	eventMetas         map[int32]*ActivityFullEventMeta

	jigsawPuzzles map[int32]*JigsawPuzzleConfig
	jigsawPieces  map[int32]*JigsawPieceConfig

	levelGames        map[int32]*LevelGameConfig
	levelGameSections map[int32]*LevelGameSectionConfig

	reasoningGroups    map[int32]*ReasoningSandboxGroupConfig
	reasoningBases     map[int32]*ReasoningSandboxBaseConfig
	reasoningResults   map[int32]*ReasoningDataConfig
	reasoningBySandbox map[int32][]*ReasoningDataConfig
	reasoningClues     map[int32]*ReasoningClueConfig

	eventPointRanks      map[int32]*EventPointRankConfig
	eventPointRanksByGrp map[int32][]*EventPointRankConfig
	eventPointRankGrps   map[int32]*EventPointRankGroupConfig

	returnEvents     map[int32]*ReturnEventConfig
	returnDisplays   map[int32]*ReturnRewardDisplayConfig
	returnSignIns    map[int32]*ReturnSignInConfig
	returnTaskGroups map[int32]*ReturnTaskGroupConfig

	serverBossGroups      map[int32]*ServerBossGroupConfig
	serverBossBattles     map[int32]*ServerBossBattleConfig
	serverBossBattleRewds map[int32]*ServerBossBattleRewardConfig
	serverBossModes       map[int32]*ServerBossModeConfig
	serverBossStepEvents  map[int32]*ServerBossStepEventConfig

	cumGearsByPromo map[int32][]PromotionCumGearConfig
	cumGearLookup   map[int32]map[int32]PromotionCumGearConfig

	monthCards        map[int32]*MonthCardConfig
	eventPassTasks    map[int32]*EventPassTaskConfig
	eventSections     map[int32]*EventSectionConfig
	unchainedSections map[int32]*EventUnchainedSectionConfig
	eventSpires       map[int32]*EventSpireConfig
	fashionChapters   map[int32]*EventFashionChapterConfig

	sortedReady                bool
	returnSignInsSorted        []*ReturnSignInConfig
	serverBossGroupsSorted     []*ServerBossGroupConfig
	serverBossBattlesSorted    []*ServerBossBattleConfig
	serverBossStepEventsSorted []*ServerBossStepEventConfig
	serverBossModesSorted      []*ServerBossModeConfig
}

var (
	activityFullMgrMu sync.Mutex
	activityFullMgr   *ActivityFullManager
)

// GetActivityFullManager 返回活动全量管理器单例（从外置生成的配表初始化）。
func GetActivityFullManager() *ActivityFullManager {
	activityFullMgrMu.Lock()
	defer activityFullMgrMu.Unlock()
	if activityFullMgr == nil {
		activityFullMgr = newActivityFullManagerEmbedded()
	}
	return activityFullMgr
}

// NewActivityFullManagerFromDir 兼容旧测试入口：先构建嵌入数据，若 dir 提供新 JSON 则覆盖可选表。
func NewActivityFullManagerFromDir(dir string) *ActivityFullManager {
	mgr := newActivityFullManagerEmbedded()
	if dir != "" {
		mgr.loadOptionalJSONFromDir(dir)
	}
	return mgr
}

func newActivityFullManagerEmbedded() *ActivityFullManager {
	ensureActivityFullDataLoaded()
	mgr := &ActivityFullManager{
		eventMetas:            make(map[int32]*ActivityFullEventMeta, len(embeddedActivityEventMetas)),
		jigsawPuzzles:         make(map[int32]*JigsawPuzzleConfig, len(embeddedJigsawPuzzles)),
		jigsawPieces:          make(map[int32]*JigsawPieceConfig, len(embeddedJigsawPieces)),
		levelGames:            make(map[int32]*LevelGameConfig, len(embeddedLevelGames)),
		levelGameSections:     make(map[int32]*LevelGameSectionConfig, len(embeddedLevelGameSections)),
		reasoningGroups:       make(map[int32]*ReasoningSandboxGroupConfig, len(embeddedReasoningGroups)),
		reasoningBases:        make(map[int32]*ReasoningSandboxBaseConfig, len(embeddedReasoningBases)),
		reasoningResults:      make(map[int32]*ReasoningDataConfig, len(embeddedReasoningResults)),
		reasoningBySandbox:    make(map[int32][]*ReasoningDataConfig),
		reasoningClues:        make(map[int32]*ReasoningClueConfig, len(embeddedReasoningClues)),
		eventPointRanks:       make(map[int32]*EventPointRankConfig, len(embeddedEventPointRanks)),
		eventPointRanksByGrp:  make(map[int32][]*EventPointRankConfig),
		eventPointRankGrps:    make(map[int32]*EventPointRankGroupConfig, len(embeddedEventPointRankGroups)),
		returnEvents:          make(map[int32]*ReturnEventConfig, len(embeddedReturnEvents)),
		returnDisplays:        make(map[int32]*ReturnRewardDisplayConfig, len(embeddedReturnRewardDisplays)),
		returnSignIns:         make(map[int32]*ReturnSignInConfig, len(embeddedReturnSignIns)),
		returnTaskGroups:      make(map[int32]*ReturnTaskGroupConfig, len(embeddedReturnTaskGroups)),
		serverBossGroups:      make(map[int32]*ServerBossGroupConfig, len(embeddedServerBossGroups)),
		serverBossBattles:     make(map[int32]*ServerBossBattleConfig, len(embeddedServerBossBattles)),
		serverBossBattleRewds: make(map[int32]*ServerBossBattleRewardConfig, len(embeddedServerBossBattleRewards)),
		serverBossModes:       make(map[int32]*ServerBossModeConfig, len(embeddedServerBossModes)),
		serverBossStepEvents:  make(map[int32]*ServerBossStepEventConfig, len(embeddedServerBossStepEvents)),
		cumGearsByPromo:       make(map[int32][]PromotionCumGearConfig),
		cumGearLookup:         make(map[int32]map[int32]PromotionCumGearConfig),
		monthCards:            make(map[int32]*MonthCardConfig, len(embeddedMonthCards)),
		eventPassTasks:        make(map[int32]*EventPassTaskConfig, len(embeddedEventPassTasks)),
		eventSections:         make(map[int32]*EventSectionConfig, len(embeddedEventSections)),
		unchainedSections:     make(map[int32]*EventUnchainedSectionConfig, len(embeddedEventUnchainedSections)),
		eventSpires:           make(map[int32]*EventSpireConfig, len(embeddedEventSpires)),
		fashionChapters:       make(map[int32]*EventFashionChapterConfig, len(embeddedEventFashionChapters)),
	}
	for i := range embeddedActivityEventMetas {
		ev := &embeddedActivityEventMetas[i]
		mgr.eventMetas[ev.ID] = ev
		if ev.IsResident == 1 {
			mgr.residentActivities = append(mgr.residentActivities, ResidentActivityInfo{
				ID:            ev.ID,
				EventNumber:   ev.EventNumber,
				EventShowTime: ev.EventShowTime,
				OpenTime:      ev.OpenTime,
			})
		}
	}
	sort.Slice(mgr.residentActivities, func(i, j int) bool {
		return mgr.residentActivities[i].EventNumber < mgr.residentActivities[j].EventNumber
	})
	for i := range embeddedJigsawPuzzles {
		p := &embeddedJigsawPuzzles[i]
		mgr.jigsawPuzzles[p.ID] = p
	}
	for i := range embeddedJigsawPieces {
		p := &embeddedJigsawPieces[i]
		mgr.jigsawPieces[p.ID] = p
	}
	for i := range embeddedLevelGames {
		l := &embeddedLevelGames[i]
		mgr.levelGames[l.ID] = l
	}
	for i := range embeddedLevelGameSections {
		s := &embeddedLevelGameSections[i]
		mgr.levelGameSections[s.ID] = s
	}
	for i := range embeddedReasoningGroups {
		g := &embeddedReasoningGroups[i]
		mgr.reasoningGroups[g.ID] = g
	}
	for i := range embeddedReasoningBases {
		b := &embeddedReasoningBases[i]
		mgr.reasoningBases[b.ID] = b
	}
	for i := range embeddedReasoningResults {
		r := &embeddedReasoningResults[i]
		mgr.reasoningResults[r.ID] = r
		mgr.reasoningBySandbox[r.SandboxID] = append(mgr.reasoningBySandbox[r.SandboxID], r)
	}
	for i := range embeddedReasoningClues {
		c := &embeddedReasoningClues[i]
		mgr.reasoningClues[c.ID] = c
	}
	for i := range embeddedEventPointRanks {
		r := &embeddedEventPointRanks[i]
		mgr.eventPointRanks[r.ID] = r
		mgr.eventPointRanksByGrp[r.BelongGroup] = append(mgr.eventPointRanksByGrp[r.BelongGroup], r)
	}
	for grpID := range mgr.eventPointRanksByGrp {
		list := mgr.eventPointRanksByGrp[grpID]
		sort.Slice(list, func(i, j int) bool {
			if list[i].PointNum != list[j].PointNum {
				return list[i].PointNum < list[j].PointNum
			}
			return list[i].ID < list[j].ID
		})
	}
	for i := range embeddedEventPointRankGroups {
		g := &embeddedEventPointRankGroups[i]
		mgr.eventPointRankGrps[g.ID] = g
	}
	for i := range embeddedReturnEvents {
		e := &embeddedReturnEvents[i]
		mgr.returnEvents[e.ID] = e
	}
	for i := range embeddedReturnRewardDisplays {
		d := &embeddedReturnRewardDisplays[i]
		mgr.returnDisplays[d.ID] = d
	}
	for i := range embeddedReturnSignIns {
		s := &embeddedReturnSignIns[i]
		mgr.returnSignIns[s.ID] = s
	}
	for i := range embeddedReturnTaskGroups {
		t := &embeddedReturnTaskGroups[i]
		mgr.returnTaskGroups[t.ID] = t
	}
	for i := range embeddedServerBossGroups {
		g := &embeddedServerBossGroups[i]
		mgr.serverBossGroups[g.ID] = g
	}
	for i := range embeddedServerBossBattles {
		b := &embeddedServerBossBattles[i]
		mgr.serverBossBattles[b.ID] = b
	}
	for i := range embeddedServerBossBattleRewards {
		r := &embeddedServerBossBattleRewards[i]
		mgr.serverBossBattleRewds[r.ID] = r
	}
	for i := range embeddedServerBossModes {
		m := &embeddedServerBossModes[i]
		mgr.serverBossModes[m.ID] = m
	}
	for i := range embeddedServerBossStepEvents {
		s := &embeddedServerBossStepEvents[i]
		mgr.serverBossStepEvents[s.ID] = s
	}
	for _, g := range embeddedPromotionCumGears {
		mgr.cumGearsByPromo[g.PromotionID] = append(mgr.cumGearsByPromo[g.PromotionID], g)
		if mgr.cumGearLookup[g.PromotionID] == nil {
			mgr.cumGearLookup[g.PromotionID] = make(map[int32]PromotionCumGearConfig)
		}
		mgr.cumGearLookup[g.PromotionID][g.GearID] = g
	}
	for i := range embeddedMonthCards {
		mc := &embeddedMonthCards[i]
		mgr.monthCards[mc.ID] = mc
	}
	for i := range embeddedEventPassTasks {
		pt := &embeddedEventPassTasks[i]
		mgr.eventPassTasks[pt.ID] = pt
	}
	for i := range embeddedEventSections {
		es := &embeddedEventSections[i]
		mgr.eventSections[es.ID] = es
	}
	for i := range embeddedEventUnchainedSections {
		us := &embeddedEventUnchainedSections[i]
		mgr.unchainedSections[us.ID] = us
	}
	for i := range embeddedEventSpires {
		sp := &embeddedEventSpires[i]
		mgr.eventSpires[sp.ID] = sp
	}
	for i := range embeddedEventFashionChapters {
		fc := &embeddedEventFashionChapters[i]
		mgr.fashionChapters[fc.ID] = fc
	}
	mgr.returnSignInsSorted = buildSortedNonNilValues(mgr.returnSignIns, func(v *ReturnSignInConfig) int32 { return v.ID })
	mgr.serverBossGroupsSorted = buildSortedNonNilValues(mgr.serverBossGroups, func(v *ServerBossGroupConfig) int32 { return v.ID })
	mgr.serverBossBattlesSorted = buildSortedNonNilValues(mgr.serverBossBattles, func(v *ServerBossBattleConfig) int32 { return v.ID })
	mgr.serverBossStepEventsSorted = buildSortedNonNilValues(mgr.serverBossStepEvents, func(v *ServerBossStepEventConfig) int32 { return v.ID })
	mgr.serverBossModesSorted = buildSortedNonNilValues(mgr.serverBossModes, func(v *ServerBossModeConfig) int32 { return v.ID })
	mgr.sortedReady = true
	return mgr
}

func (afm *ActivityFullManager) loadOptionalJSONFromDir(dir string) {
	var pr map[int32]*EventPointRankConfig
	p := filepath.Join(dir, "TimeeventpointrankData_Xls.json")
	if err := loadJSONMap(p, &pr); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("[CONFIG] TimeeventpointrankData_Xls 加载失败: path=%s err=%v", p, err)
		}
		return
	}
	if len(pr) > 0 {
		afm.mu.Lock()
		for k, v := range pr {
			if v != nil {
				afm.eventPointRanks[k] = v
			}
		}
		afm.mu.Unlock()
	}
}

// ── 访问器 ─────────────────────────────────────────────────

func (afm *ActivityFullManager) ResidentActivities() []ResidentActivityInfo {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	out := make([]ResidentActivityInfo, len(afm.residentActivities))
	copy(out, afm.residentActivities)
	return out
}

func (afm *ActivityFullManager) IsResidentActivity(eventID int32) bool {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	ev, ok := afm.eventMetas[eventID]
	return ok && ev != nil && ev.IsResident == 1
}

func (afm *ActivityFullManager) ResidentActivityCount() int {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	return len(afm.residentActivities)
}

func (afm *ActivityFullManager) ResidentActivityIDs() []int32 {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	out := make([]int32, len(afm.residentActivities))
	for i, r := range afm.residentActivities {
		out[i] = r.ID
	}
	return out
}

func (afm *ActivityFullManager) GetEventMeta(id int32) (*ActivityFullEventMeta, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	m, ok := afm.eventMetas[id]
	return m, ok
}

func (afm *ActivityFullManager) GetJigsawPuzzle(id int32) (*JigsawPuzzleConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.jigsawPuzzles[id]
	return c, ok
}

func (afm *ActivityFullManager) GetJigsawPiece(id int32) (*JigsawPieceConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.jigsawPieces[id]
	return c, ok
}

func (afm *ActivityFullManager) GetLevelGame(id int32) (*LevelGameConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.levelGames[id]
	return c, ok
}

func (afm *ActivityFullManager) GetLevelGameSection(id int32) (*LevelGameSectionConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.levelGameSections[id]
	return c, ok
}

func (afm *ActivityFullManager) GetReasoningGroup(id int32) (*ReasoningSandboxGroupConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.reasoningGroups[id]
	return c, ok
}

func (afm *ActivityFullManager) GetReasoningBase(id int32) (*ReasoningSandboxBaseConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.reasoningBases[id]
	return c, ok
}

func (afm *ActivityFullManager) GetReasoningResultsBySandbox(sandboxID int32) []*ReasoningDataConfig {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	list := afm.reasoningBySandbox[sandboxID]
	out := make([]*ReasoningDataConfig, len(list))
	copy(out, list)
	return out
}

func (afm *ActivityFullManager) GetReasoningResult(id int32) (*ReasoningDataConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.reasoningResults[id]
	return c, ok
}

func (afm *ActivityFullManager) GetEventPointRank(id int32) (*EventPointRankConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.eventPointRanks[id]
	return c, ok
}

func (afm *ActivityFullManager) GetEventPointRanksByGroup(belongGroup int32) []*EventPointRankConfig {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	list := afm.eventPointRanksByGrp[belongGroup]
	out := make([]*EventPointRankConfig, len(list))
	copy(out, list)
	return out
}

func (afm *ActivityFullManager) GetEventPointRankGroup(id int32) (*EventPointRankGroupConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.eventPointRankGrps[id]
	return c, ok
}

func (afm *ActivityFullManager) GetReturnEvent(id int32) (*ReturnEventConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.returnEvents[id]
	return c, ok
}

func (afm *ActivityFullManager) GetReturnSignIn(id int32) (*ReturnSignInConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.returnSignIns[id]
	return c, ok
}

func (afm *ActivityFullManager) AllReturnSignIns() []*ReturnSignInConfig {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	if afm.sortedReady {
		return cloneSlice(afm.returnSignInsSorted)
	}
	return buildSortedNonNilValues(afm.returnSignIns, func(v *ReturnSignInConfig) int32 { return v.ID })
}

func (afm *ActivityFullManager) GetServerBossGroup(id int32) (*ServerBossGroupConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.serverBossGroups[id]
	return c, ok
}

func (afm *ActivityFullManager) AllServerBossGroups() []*ServerBossGroupConfig {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	if afm.sortedReady {
		return cloneSlice(afm.serverBossGroupsSorted)
	}
	return buildSortedNonNilValues(afm.serverBossGroups, func(v *ServerBossGroupConfig) int32 { return v.ID })
}

func (afm *ActivityFullManager) GetServerBossBattle(id int32) (*ServerBossBattleConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.serverBossBattles[id]
	return c, ok
}

func (afm *ActivityFullManager) AllServerBossBattles() []*ServerBossBattleConfig {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	if afm.sortedReady {
		return cloneSlice(afm.serverBossBattlesSorted)
	}
	return buildSortedNonNilValues(afm.serverBossBattles, func(v *ServerBossBattleConfig) int32 { return v.ID })
}

func (afm *ActivityFullManager) AllServerBossStepEvents() []*ServerBossStepEventConfig {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	if afm.sortedReady {
		return cloneSlice(afm.serverBossStepEventsSorted)
	}
	return buildSortedNonNilValues(afm.serverBossStepEvents, func(v *ServerBossStepEventConfig) int32 { return v.ID })
}

func (afm *ActivityFullManager) AllServerBossModes() []*ServerBossModeConfig {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	if afm.sortedReady {
		return cloneSlice(afm.serverBossModesSorted)
	}
	return buildSortedNonNilValues(afm.serverBossModes, func(v *ServerBossModeConfig) int32 { return v.ID })
}

func (afm *ActivityFullManager) GetServerBossBattleReward(id int32) (*ServerBossBattleRewardConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.serverBossBattleRewds[id]
	return c, ok
}

func (afm *ActivityFullManager) GetCumGear(promotionID, gearID int32) (PromotionCumGearConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	m := afm.cumGearLookup[promotionID]
	if m == nil {
		return PromotionCumGearConfig{}, false
	}
	g, ok := m[gearID]
	return g, ok
}

func (afm *ActivityFullManager) GetCumGears(promotionID int32) []PromotionCumGearConfig {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	list := afm.cumGearsByPromo[promotionID]
	out := make([]PromotionCumGearConfig, len(list))
	copy(out, list)
	return out
}

func (afm *ActivityFullManager) GetMonthCard(id int32) (*MonthCardConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.monthCards[id]
	return c, ok
}

func (afm *ActivityFullManager) GetEventPassTask(id int32) (*EventPassTaskConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.eventPassTasks[id]
	return c, ok
}

func (afm *ActivityFullManager) GetEventSection(id int32) (*EventSectionConfig, bool) {
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.eventSections[id]
	return c, ok
}

// AllEventGoodsIDs 返回 EventgoodsData_Xls 全量主键（升序）。
func AllEventGoodsIDs() []int32 {
	ensureActivityFullDataLoaded()
	out := make([]int32, len(embeddedEventGoodsIDs))
	copy(out, embeddedEventGoodsIDs)
	return out
}

// AllEventIDs 返回 ConfigManager 中全部 TimeeventData 活动 id（升序）。
func (m *ConfigManager) AllEventIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.eventIDsSorted)
	}
	return sortedMapKeys(m.activityEvents)
}
