package model

import "time"

// TempSession represents a temporary battle session for prologue
type TempSession struct {
	Token          string          `json:"token"`
	AccountID      string          `json:"account_id"`
	SectionID      int32           `json:"section_id"`
	Wave           int32           `json:"wave"`
	AllWave        int32           `json:"all_wave"`
	BattleID       string          `json:"battle_id"`
	UnlockedPlots  map[int32]int64 `json:"unlocked_plots"`
	UnlockedDicts  map[int32]int64 `json:"unlocked_dicts"`
	CreatedAt      time.Time       `json:"created_at"`
	LastActivityAt time.Time       `json:"last_activity_at"`
	Completed      bool            `json:"completed"`

	// TempUID is a placeholder uid handed to brand-new accounts that have not
	// created a role yet. It lives in the 900000001+ range so it can never
	// collide with real player uids (100001+, from nextUID).
	//
	// Why it exists: the client stores msg.uid verbatim
	// (DataManager.OnLoginCallBack -> SetUserId, DataManager.lua:735) and then
	// derives its faction id as GetNewID() = plantform .. '_' .. userid. If the
	// login reply carries a different uid than PlayerRegist_S2C later does, the
	// client's side string silently changes mid-session and every strict
	// comparison (boolcurrentside, _mySide, ...) breaks. Previously the login
	// reply hard-coded 10001 while CreatePlayer handed out 100001+.
	//
	// omitempty keeps legacy snapshots (which have no temp_uid) untouched;
	// TempUID == 0 means "no placeholder assigned".
	TempUID int32 `json:"temp_uid,omitempty"`
}

// Account represents a user account
type Account struct {
	AccountID         string    `json:"account_id"` // appUid
	ChannelID         string    `json:"channel_id"`
	SDKType           int32     `json:"sdk_type"`
	Token             string    `json:"token"`
	Status            int32     `json:"status"` // 0: normal, 1: banned
	BanEndTime        int64     `json:"ban_end_time"`
	RoleState         int32     `json:"role_state"` // 0: new, 1: in prologue, 2: creating, 3: active
	PrologueCompleted bool      `json:"prologue_completed"`
	UnlockedPlots     []int32   `json:"unlocked_plots"`
	UnlockedDicts     []int32   `json:"unlocked_dicts"`
	CreatedAt         time.Time `json:"created_at"`
	LastLoginAt       time.Time `json:"last_login_at"`
}

// Player represents a game player entity
// TechTreeState 是一棵科技树的进度（TechTreeInfo.trees 的服务端权威副本）：
// ID 为 TechtreeData_Xls.id；UnlockID 是该树已解锁的节点 id（领取星级奖励后
// 并入 reward.unlockNode），与客户端 HandbookDataManager.m_UnlockedNode 同语义。
type TechTreeState struct {
	ID       int32   `json:"id"`
	UnlockID []int32 `json:"unlock_id,omitempty"`
}

type Player struct {
	UID             int32  `json:"uid"`
	AccountID       string `json:"account_id"`
	Name            string `json:"name"`
	Level           int32  `json:"level"`
	CurExp          int32  `json:"cur_exp"`
	MaxExp          int32  `json:"max_exp"`
	Power           int32  `json:"power"`
	PowerUpdateTime int64  `json:"power_update_time"`
	// PowerLimitBonus 是声望 1015 提供的自然恢复能源上限增量（+0..+20），由 storage
	// 从 PlayerPrestiges 实时推导维护，不落盘。
	PowerLimitBonus    int32  `json:"-"`
	Gold               int64  `json:"gold"`
	Diamond            int32  `json:"diamond"`
	VDiamond           int32  `json:"vdiamond"`
	Icon               int32  `json:"icon"`
	HeadFrame          int32  `json:"head_frame"`
	NameCard           int32  `json:"name_card"`
	CommanderBG        int32  `json:"commander_bg"`
	CommanderID        int32  `json:"commander_id"`
	Gender             int32  `json:"gender"`
	Birthday           int32  `json:"birthday"`
	Content            string `json:"content"`
	DefaultFormation   int32  `json:"default_formation"`
	EquipRemouldEnergy int32  `json:"equip_remould_energy"`
	EquipBagSize       int32  `json:"equip_bag_size"`
	// AgBagSize 是战姬机库容量（4007 HangarExpansion 扩容的权威副本）：0 = 老存档缺键，
	// 运行期按默认 200 处理，上限取 Systemconfig 99900060（700），见 storage/ag_first_store.go。
	AgBagSize int32 `json:"ag_bag_size,omitempty"`
	// SuperCatBagSize 是超级猫球背包容量（4062 HangarExpansion 扩容的权威副本）：
	// 0 = 老存档缺键，读取方按 100 兼容（storage.SuperCatBagSize）。
	SuperCatBagSize int32 `json:"super_cat_bag_size,omitempty"`
	// SkillRefreshTimes 是技能重置（4027）已消耗次数对应的到期时间戳（unix 秒）：
	// 空 = 从未重置；与客户端 ArmorGirlRepository.skillRefreshTimes 同口径
	// （<= now 视为已恢复，见 UISkillUpgradeCtrl.GetResetCDText）。
	SkillRefreshTimes []int32 `json:"skill_refresh_times,omitempty"`
	// TechTrees / TechTreeReceivedRewardIDs 是科技树（4033 领奖 / 4035 查询）权威副本，
	// 与客户端 TechTreeInfo{trees{id, unlockId[]}, receivedRewardId} 同结构；
	// 老存档缺键 = 无任何树进度，读取方按空处理，不新造存档通道。
	TechTrees                 []*TechTreeState  `json:"tech_trees,omitempty"`
	TechTreeReceivedRewardIDs []int32           `json:"tech_tree_received_rewards,omitempty"`
	PendingRemouldEquip       *PlayerEquip      `json:"pending_remould_equip,omitempty"`
	ShowDIYGroupID            int32             `json:"show_diy_group_id"`
	SkinBGDIY                 int32             `json:"skin_bg_diy"`
	PVPSeasonRank             int32             `json:"pvp_season_rank"`
	ServerID                  int32             `json:"server_id"`
	CreatedAt                 int64             `json:"created_at"`
	UpdatedAt                 int64             `json:"updated_at"`
	OwnNameCards              []int32           `json:"own_name_cards"`
	OwnCommanderBGs           []int32           `json:"own_commander_bgs"`
	HeadIcons                 []int32           `json:"head_icons"`
	HeadIconFrames            []int32           `json:"head_icon_frames"`
	OwnFashions               []int32           `json:"own_fashions,omitempty"`
	OptionGiftChoices         map[int32][]int32 `json:"option_gift_choices,omitempty"`
	ShowIDs                   []int32           `json:"show_ids"`
	UnlockedPlots             []int32           `json:"unlocked_plots"`
	UnlockedDicts             []int32           `json:"unlocked_dicts"`
	Guides                    []int32           `json:"guides"`
	Options                   map[int32]string  `json:"options"`
	// PowerTime 记录上次体力恢复结算的时间戳（秒），用于 10011 powerInfo 的
	// time 字段。老快照没有该键 -> 零值（= 不推 powerInfo），向后兼容。
	PowerTime int32 `json:"power_time,omitempty"`
	// SupportType/SupportEnergy 支援偏好（6031 SetSupportAuto，t76）：
	// 0=关闭/1=火力/2=浮空/3=设备；0=永不自发/1=达标即放/2=满能量才放。
	// 零值=关闭/永不，老快照缺键即默认关闭，向后兼容。
	SupportType   int32 `json:"support_type,omitempty"`
	SupportEnergy int32 `json:"support_energy,omitempty"`
	// AutobattlePref 是自动战斗偏好权威副本（6022）：0=老存档缺键，1=关，2=开；
	// 写入编码见 storage/autobattle_pref.go autobattlePrefCode。
	AutobattlePref int8 `json:"autobattle_pref,omitempty"`
	// SectionClearedEvents 是「本次进图已清战斗事件」的持久副本（t15，2026-11-09）：
	// key = sectionID，value = 已结算的 COMBAT 地图事件 id（升序去重）。
	// 显式进图（sectionId != 0）清空该 section 条目 —— 关卡允许重刷；
	// 重连（sectionId == 0）与进程重载由它恢复，用于 6001 的 SaveEventIds，
	// 避免客户端回图后把已清事件当成未打而重复触发（5017 现场）。
	SectionClearedEvents map[int32][]int32 `json:"section_cleared_events,omitempty"`
	// ResearchTicket 是 1601 深研票据的一等货币计数（storage/item_sell.go）：
	// 不进 playerItems，随存档快照落库；老存档缺键 -> 0。
	ResearchTicket int32 `json:"research_ticket,omitempty"`
	// SkipTicket is the 1603 监禁之城 skip-ticket currency. It is persisted as
	// a first-class balance and never duplicated in playerItems.
	SkipTicket int32 `json:"skip_ticket,omitempty"`
	// ---- t2 基础账号 / 战斗 / 招募域（10040/10041/6035/6037）----
	//
	// RechargeOrders 是充值下单账本（10040 StartRecharge / 10041 GoogleExchange）。
	// 本服没有支付通道，也没有服务端充值配表（server/config 无 recharge 表），因此订单
	// 只记录「客户端下单意图 + 服务端下发的 outTradeNo」用于幂等回执与 10117 推送：
	// 不发货、不改货币、不伪造商品价格（无配表依据的数值一律不发明）。
	// 老存档缺键 -> nil，向后兼容。
	RechargeOrders []*RechargeOrder `json:"recharge_orders,omitempty"`
	// SpireFastRecords 是塔层速通记录（6037 SpireFastRanking）：key = spire 层 id。
	// 由战斗胜利结算写入（storage.RecordSpireFast），本域只读并据此生成排行榜；
	// 没有记录 = 未上榜，绝不伪造 turn。
	// 老存档缺键 -> nil，向后兼容。
	SpireFastRecords map[int32]*SpireFastRecord `json:"spire_fast_records,omitempty"`
	// AppliedRecommendTeams 是「应用推荐编队」（6035 ApplyRecommendTeam）的存档：
	// key = sectionId，value = 客户端上报的 SQUADFORMATION 原始 wire 载荷快照。
	// 回包按原字节回放，服务端不改写客户端编队结构。
	// 老存档缺键 -> nil，向后兼容。
	AppliedRecommendTeams map[int32][]*SquadFormationSnapshot `json:"applied_recommend_teams,omitempty"`
	// Combat 是 t6 战斗四域（PVP / 世界 Boss / RTA / 肉鸽）的存档聚合根。
	//
	// 挂在 Player 上而不是新增 storage 域，是因为 storage 的域注册要改
	// snapshot.go / sqlite.go / shard.go 三个公共文件十余处，而那些文件在 t6
	// 期间正被并发修改；Player 走既有快照通道即可持久化，零额外接线。
	// 老存档缺键 -> nil，各 handler 经 ensureCombat 惰性初始化。
	Combat *CombatState `json:"combat,omitempty"`
	// StarterLockNormalized 标记是否已对早期 t61 遗留的初始战姬（10000001 妮欧 /
	// 10000011 布鲁）默认锁做过一次性兼容清洗。新建账号与已迁移账号均为 true，
	// 之后玩家主动上锁的妮欧/布鲁在重启读盘时必须保留，不可再清零。
	StarterLockNormalized bool `json:"starter_lock_normalized,omitempty"`
}

// RechargeOrder 是一条充值下单记录（t2：10040 StartRecharge / 10041 GoogleExchange）。
type RechargeOrder struct {
	Seq     int32 `json:"seq"`  // 单调序号（同一玩家内），用于 outTradeNo 幂等
	Kind    int8  `json:"kind"` // 1 = 10040 StartRecharge，2 = 10041 GoogleExchange
	ID      int32 `json:"id"`
	StoreID int32 `json:"store_id"`
	GoodID  int32 `json:"good_id"`
	Pos     int32 `json:"pos"`
	// OutTradeNo 是服务端下发的订单号（客户端原样回传/展示），格式见 handler 层。
	OutTradeNo string `json:"out_trade_no"`
	CreatedAt  int64  `json:"created_at"`
	// Status 是订单发货状态，取值与客户端 PayManager 的三态寄存器同口径：
	//   0 = 未支付（10040 刚下单）
	//   1 = 已支付未发货（官方支付回调后才可能出现；本服无支付通道，恒不进入）
	//   2 = 已确认发货（10116 EndRecharge 结算完成，客户端把订单移出重试队列）
	// 有了它 10116 才是幂等的：同一 outTradeNo 重复到达只回放，不再发一次货。
	Status int8 `json:"status"`
	// ConfirmedAt 是 10116 结算时刻（Unix 秒，0 表示尚未确认）。
	ConfirmedAt int64 `json:"confirmed_at,omitempty"`
}

// SpireFastRecord 是某一塔层的速通最佳记录（t2：6037 SpireFastRanking）。
type SpireFastRecord struct {
	SpireID   int32 `json:"spire_id"`
	Turn      int32 `json:"turn"` // 通关回合数（客户端战报统计，越小越好）
	Time      int64 `json:"time"` // 达成时刻（Unix 秒）
	UpdatedAt int64 `json:"updated_at"`
}

// SquadFormationSnapshot 是一条 SQUADFORMATION 的存档镜像（t2：6035）。
//
// SQUADFORMATION / AGFORMATION 在 pb_to_proto 还原时没有生成结构体，服务端不解析
// 编队内部字段，只保存原始 wire 载荷并在 6035 回包里原样回放。
type SquadFormationSnapshot struct {
	SquadID int32  `json:"squad_id,omitempty"`
	Raw     []byte `json:"raw,omitempty"`
}

// PlayerMaterial 是数据采集（battleType=3）单关的永久通关记录（t166）：
// 由 storage.recordMaterialClearLocked 写入，MaterialID 是 MaterialData_Xls id。
type PlayerMaterial struct {
	GroupID    int32 `json:"group_id"`
	MaterialID int32 `json:"material_id"`
	Cleared    bool  `json:"cleared"`
	ClearTime  int64 `json:"clear_time"`
	PassCount  int32 `json:"pass_count"`
}

// ArmorGirlSkill represents a skill level
type ArmorGirlSkill struct {
	ID         int32  `json:"id"`
	Level      int32  `json:"level"`
	UpdateTime string `json:"update_time"`
}

// ArmorGirl represents a battle girl entity
type ArmorGirl struct {
	GUID              int32             `json:"guid"`
	PlayerUID         int32             `json:"player_uid"`
	TableID           int32             `json:"table_id"`
	Star              int32             `json:"star"`
	Level             int32             `json:"level"`
	CurExp            int32             `json:"cur_exp"`
	MaxExp            int32             `json:"max_exp"`
	AwakeLevel        int32             `json:"awake_level"`
	Rank              int32             `json:"rank"`
	FashionID         int32             `json:"fashion_id"`
	Favorability      int32             `json:"favorability"`
	Combat            int32             `json:"combat"`
	CurPower          int32             `json:"cur_power"`
	IsLock            bool              `json:"is_lock"`
	GetTime           int64             `json:"get_time"`
	UpdateTime        string            `json:"update_time"`
	Skills            []*ArmorGirlSkill `json:"skills"`
	Equips            []int32           `json:"equips"` // 6 slots
	FavorTime         int64             `json:"favor_time"`
	FavorType         int32             `json:"favor_type"`
	FavorRemouldAttrs []*FavorProp      `json:"favor_remould_attrs"`
	SuperCatBallId    int32             `json:"super_cat_ball_id"`
}

// ArmorGirlWeapon represents an exclusive weapon owned by an ArmorGirl (Msg.proto:440-449).
type ArmorGirlWeapon struct {
	ID            int32 `json:"id"`              // 战姬 GUID (agGUID)
	WeaponID      int32 `json:"weapon_id"`       // 专属武装配置 ID (如 1001)
	LevelID       int32 `json:"level_id"`        // 专属武装等级 ID (如 1001001)
	LevelUnlockID int32 `json:"level_unlock_id"` // 专属武装突破 ID (如 1001001)
}

// SuperCatBall represents an owned SuperCatBall instance (Msg.proto:940-951).
type SuperCatBall struct {
	ID         int32  `json:"id"`
	TableID    int32  `json:"table_id"`
	AgID       int32  `json:"ag_id"`
	Enhanced   int32  `json:"enhanced"`
	Exp        int32  `json:"exp"`
	Time       int32  `json:"time"`
	Lock       bool   `json:"lock"`
	Star       int32  `json:"star"`
	StarV      int32  `json:"star_v,omitempty"`
	UpdateTime string `json:"update_time"`
	Mark       int32  `json:"mark"`
}

// FavorProp represents one favor remould attribute entry (誓约洗练词条槽位组).
type FavorProp struct {
	Index   int32   `json:"index"`
	TableID []int32 `json:"table_id"`
	IsLock  []bool  `json:"is_lock"`
}

// SupportGirl represents an owned support AG (支援战姬).
// ID is the SupportagData_Xls primary key (not a GUID); ShowID mirrors SupportagData_Xls.showAG
// and must exist in ShowagData_Xls so the client can resolve showAgXls.
type SupportGirl struct {
	ID           int32 `json:"id"`
	ShowID       int32 `json:"show_id"`
	Favorability int32 `json:"favorability"`
	GetTime      int64 `json:"get_time"`
}

// FormationSlot represents one slot in a squad
type FormationSlot struct {
	Position       int32 `json:"position"` // 1~4
	ArmorGirlGUID  int32 `json:"ag_guid"`
	IsMain         bool  `json:"is_main"`
	AutoSkillIndex int32 `json:"auto_skill_index"`
}

// Formation represents a team setup
type Formation struct {
	SquadID   int32            `json:"squad_id"`
	SquadName string           `json:"squad_name"`
	Slots     []*FormationSlot `json:"slots"`
	Assist    []int32          `json:"assist"`
}

// DIYGroup represents main page display setup
type DIYGroup struct {
	ID           int32 `json:"id"`
	Type         int32 `json:"type"`
	IsLock       bool  `json:"is_lock"`
	Live2D       bool  `json:"live2d"`
	ArmorGirlID  int32 `json:"armor_girl_id"`
	FashionID    int32 `json:"fashion_id"`
	BackgroundID int32 `json:"background_id"`
	CGID         int32 `json:"cg_id"`
	X            int32 `json:"x"`
	Y            int32 `json:"y"`
}

// SectionState represents stage progress state
type SectionState int32

const (
	SectionStateLock   SectionState = 0 // Locked
	SectionStateUnlock SectionState = 1 // Unlocked (Not passed)
	SectionStatePass   SectionState = 2 // Passed
)

// SectionStarInfo represents stage star objective
type SectionStarInfo struct {
	StarID   int32 `json:"star_id"`
	Achieved bool  `json:"achieved"`
}

// PlayerSection represents single stage progress for a player
type PlayerSection struct {
	SectionID     int32              `json:"section_id"`
	ChapterID     int32              `json:"chapter_id"`
	State         SectionState       `json:"state"`
	PassCount     int32              `json:"pass_count"`
	StarBits      int32              `json:"star_bits"`
	Stars         []*SectionStarInfo `json:"stars"`
	FirstPassTime int64              `json:"first_pass_time"`
	UpdatedAt     int64              `json:"updated_at"`
	BossHP        int32              `json:"boss_hp,omitempty"`
	HasBossHP     bool               `json:"has_boss_hp,omitempty"`
	UsedCount     int32              `json:"used_count,omitempty"`
	UsedResetAt   int64              `json:"used_reset_at,omitempty"`
}

// ChapterChestStatus represents chapter star chest status
type ChapterChestStatus struct {
	ChestID      int32 `json:"chest_id"`
	RequiredStar int32 `json:"required_star"`
	IsClaimed    bool  `json:"is_claimed"`
}

// PlayerChapter represents chapter progress for a player
type PlayerChapter struct {
	ChapterID     int32                         `json:"chapter_id"`
	StarCount     int32                         `json:"star_count"`
	Chests        map[int32]*ChapterChestStatus `json:"chests"`
	Sections      map[int32]*PlayerSection      `json:"sections"`
	LastSectionID int32                         `json:"last_section_id"`
	IsNew         bool                          `json:"is_new"`
	UpdatedAt     int64                         `json:"updated_at"`
}

// PlayerSpire represents climbing tower progress
//
// t5 日常作战：热熔裂缝的真源是 SpiregroupData_Xls[2].leves（102 层 1001..1102），
// 客户端 UITowerCtrl/PveDataManager 依赖「从前到后连续 clear=true」的 Spires 序列
// 推算当前层（GetTowerDisplayData = clearCount+1），因此服务端必须精确记录
// 已通关层集合，而不是只存一个 MaxFloor 标量。
type PlayerSpire struct {
	CurrentFloor int32 `json:"current_floor"`
	MaxFloor     int32 `json:"max_floor"`
	MopUpFloor   int32 `json:"mop_up_floor"`
	// ClearFloors 是已通关的塔层 id 集合（按 SpiregroupData[2].leves 顺序语义）。
	// 客户端 2005 的 Spire.Clear 必须且只能由它推导。
	ClearFloors []int32 `json:"clear_floors"`
	// RewardedFloors 是已领取通关奖的层 id（对应 Spire.GetReward=true）。
	// 客户端 2011 扫荡只补「已通关但未领奖」的层。
	RewardedFloors []int32 `json:"rewarded_floors"`
	IsDailyRaided  bool    `json:"is_daily_raided"`
	DailyResetTime int64   `json:"daily_reset_time"`
	// Time 是客户端 2005 climbingTowers.time（下一次刷新的 Unix 秒）。
	// 为 0 会让 UITowerCtrl.Start 显示「策划为了测试临时改的不刷新」。
	Time      int64 `json:"time"`
	UpdatedAt int64 `json:"updated_at"`
}

// PlayerThreeColorTower 是三色塔（属性塔）一组的进度。
//
// 客户端语义（client_dump/lua/Data/PveDataManager.lua）：
//   - GetServerDefualtTowerIndex :1236-1244 取 status==1 的第一个索引；
//   - ThreeColorTowerLevelStatus 返回 0=锁 / 1=当前可挑战 / 2=已通关；
//   - GetThreeColorTowerProgressByGroupId :1091-1100 数 status==2 的条数。
type PlayerThreeColorTower struct {
	GroupID int32 `json:"group_id"`
	// ClearFloors 是已通关层 id 集合（对应 Spire.GetReward 无关，纯 Clear 语义）。
	ClearFloors []int32 `json:"clear_floors"`
	// Times 是当日剩余挑战次数（ThreeColorTowerGroup.times）。
	Times int32 `json:"times"`
	// RefreshTime 是次数刷新时间（Unix 秒）。
	RefreshTime int64 `json:"refresh_time"`
	UpdatedAt   int64 `json:"updated_at"`
}

// PlayerCatBallLevelAG 是猫球难题某一关的评价与所选 AG。
type PlayerCatBallLevelAG struct {
	LevelID int32 `json:"level_id"`
	// State：0=未挑战，1=已通关，2=完美（客户端按 2/1/其他 换三档评价图）。
	State int32 `json:"state"`
	// AGIDs 是已为该关选定的猫球 AG 实例 id 列表。
	AGIDs []int32 `json:"ag_ids"`
}

// PlayerCatBall 是猫球难题玩法的玩家进度（对应 2005 catBallGroup）。
//
// 客户端硬约束（client_dump/lua/Data/PveDataManager.lua:204-208）：
// 2005 的 catBallGroup 必须带 curProblemId，否则整块被丢弃、入口直接隐藏。
type PlayerCatBall struct {
	GroupID int32 `json:"group_id"`
	// CurProblemID 是当前进行中的关卡 id（0 表示尚未开始，客户端按 isUnlock 分支）。
	CurProblemID int32 `json:"cur_problem_id"`
	// WinCount 是累计胜场（320005 结算累加，320006 按 winSessionDemand 发奖）。
	WinCount int32 `json:"win_count"`
	// ChallengeNum 是当日已消耗挑战次数（免费 defaultCount + 购买 limitBuy 为上限）。
	ChallengeNum int32 `json:"challenge_num"`
	// BoughtNum 是当日已购买次数（上限 CatballproblemgroupData.limitBuy）。
	BoughtNum int32 `json:"bought_num"`
	// Levels 是按关卡 id 的进度。
	Levels map[int32]*PlayerCatBallLevelAG `json:"levels"`
	// SelectedAGs 是玩家在编队面板选定的 AG（对应 playerSelectAgBaens）。
	SelectedAGs []int32 `json:"selected_ags"`
	// UsedAGs 是本轮已上阵过的 AG（对应 usedAgIdList）。
	UsedAGs []int32 `json:"used_ags"`
	// WinRewardClaimed 标记当日胜场奖励是否已领。
	WinRewardClaimed bool `json:"win_reward_claimed"`
	// RewardWinCount 是上次领奖时的胜场快照。
	RewardWinCount int32 `json:"reward_win_count"`
	// ShowAGID 是结算面板展示的战姬（ArmorgirlData 表 id）。
	// 真源：client_dump/lua/UI/Misc/UICatBallSettlementCtrl.lua:24-121 InitVew 直接
	// ArmorgirlData_Xls.GetExcelData(msg.showId).showAG 且无 nil 守卫，showId 必须是
	// 合法的 ArmorgirlData 表 id，故只能取玩家实际出战战姬的 tableId。
	ShowAGID int32 `json:"show_ag_id"`
	// RefreshTime 是每日刷新时间（Unix 秒）。
	RefreshTime int64 `json:"refresh_time"`
	UpdatedAt   int64 `json:"updated_at"`
}

// PlayerDarkArea 是「压制暗区」（日常作战 DARK_AREA 页签）的玩家进度。
//
// 真源：client_dump/lua/Game/Excel/DarkareagroupData_Xls.lua 全表只有 1 行
//
//	{id=1, note="高难玩法压制暗区", leves={1,2,3,4,5,6,7,8}, start=1,
//	 section=16100510, time=0}
//
// 以及 DarkareaData_Xls.lua 的 8 层（battleId 28810001..28810008、unlockId 2..9、
// scene="8019"、bossDisplay=209000xx）。
//
// 客户端 state 语义（client_dump/lua/Data/PveDataManager.lua:741-762
// GetDarkAreaDisplayData；client_dump/lua/UI/UIDarkArea/UIDarkAreaCtrl.lua:131-170
// Start、:236-360 Clicklevel；UIDarkAreaCell.lua:38-136 RefreshCell）：
//   - serverData 只收 state ~= 2 的层，chapterlevels 收全量；
//   - showIndex = #serverData，「已通关层数 = 总层数 - #serverData」，
//     showIndex 恰好指向第一个未通关层；
//   - state == 0 表示该层「可挑战/未通关」，state == 2 表示「已通关」。
//
// state == 1 客户端无任何特殊分支，因此服务端只发 0 或 2，绝不发第三种值。
// 特别注意：8 层全发 2 会让 serverData 为空、chapterlevels[0] 取 nil 直接崩，
// 所以必须精确保留至少一个 0（未通关层）。
type PlayerDarkArea struct {
	GroupID int32 `json:"group_id"`
	// ClearFloors 是已通关的暗区层 id 集合（DarkareaData_Xls 的 id，1..8）。
	//
	// 2005 的 DarkAreaBean.state 由它配合层序推导，映射为：
	//   0 = 已通关（当前层之前的连续前缀）
	//   1 = 当前可挑战层（第一个尚未通关的层）
	//   2 = 尚未到达（锁定）
	// 依据是客户端 UIDarkAreaCell.lua:57-96 / UIDarkAreaCtrl.lua:263-319、443
	// 三处分支，详见 storage/pve_dark_area.go 文件头「状态语义」一节。
	// 早于 t5 的旧档只有 clear_floors 列，无需迁移：本字段语义未变，
	// 变的是由它派生 state 的算法。
	ClearFloors []int32 `json:"clear_floors"`
	UpdatedAt   int64   `json:"updated_at"`
}

// PlayerCounterfeit represents daily simulation copies
type PlayerCounterfeit struct {
	GroupID        int32 `json:"group_id"`
	DungeonID      int32 `json:"dungeon_id"`
	ClearedToday   bool  `json:"cleared_today"`
	DisplayState   int32 `json:"display_state"`
	DailyPassCount int32 `json:"daily_pass_count"`
	ResetTime      int64 `json:"reset_time"`
}

// BattleSessionState represents battle session status
type BattleSessionState int32

const (
	BattleSessionCreated  BattleSessionState = 1
	BattleSessionInBattle BattleSessionState = 3
	BattleSessionSettled  BattleSessionState = 4
)

// MapSkillCDCarryover persists a single skill slot's cooldown across walk-map encounters.
type MapSkillCDCarryover struct {
	Slot       int32 `json:"slot"`
	OverviewID int32 `json:"overview_id"`
	CurrentCD  int32 `json:"current_cd"`
}

// MapUnitCarryover persists a single player unit's HP/CP/death/weary/CD state across walk-map encounters.
type MapUnitCarryover struct {
	Position            int32                 `json:"position"`
	TableID             int32                 `json:"table_id"`
	GUID                int32                 `json:"guid"`
	HP                  int32                 `json:"hp"`
	MaxHP               int32                 `json:"max_hp"`
	CP                  int32                 `json:"cp"`
	IsDead              bool                  `json:"is_dead,omitempty"`
	Weary               int32                 `json:"weary,omitempty"`
	HasRejectionBuff    bool                  `json:"has_rejection_buff,omitempty"`
	HasStartedFirstTurn bool                  `json:"has_started_first_turn,omitempty"`
	T103HPSynced        int32                 `json:"t103_hp_synced,omitempty"`
	SkillCDs            []MapSkillCDCarryover `json:"skill_cds,omitempty"`
}

// MapCarryoverState persists squad carryover on BattleSession so disconnect/reconnect/5001 relogin
// mid-map preserves damaged HP, dead units, skill cooldowns, weary/rejection, and support energy.
type MapCarryoverState struct {
	EncounterJSON    string                      `json:"encounter,omitempty"`
	SectionID        int32                       `json:"section_id"`
	PlaySessionID    string                      `json:"play_session_id"`
	BattleType       int32                       `json:"battle_type"`
	RejectionEnabled bool                        `json:"rejection_enabled,omitempty"`
	SupportEnabled   bool                        `json:"support_enabled,omitempty"`
	SupportPt        int32                       `json:"support_pt,omitempty"`
	SupportMax       int32                       `json:"support_max,omitempty"`
	Units            map[int32]*MapUnitCarryover `json:"units,omitempty"`
}

// BattleSession represents distributed battle session
type BattleSession struct {
	SessionID  string `json:"session_id"`
	UID        int32  `json:"uid"`
	SectionID  int32  `json:"section_id"`
	SquadID    int32  `json:"squad_id"`
	BattleType int32  `json:"battle_type"`
	// MultipleReward 是 2002 ChoiceSection 接受并绑定到本游玩实例的服务端奖励倍数。
	// 仅在线专武副本 group 7 使用；0/缺键（旧存档、直进图、其它玩法）按单倍处理。
	MultipleReward int32 `json:"multiple_reward,omitempty"`
	// UsePowerItem 是 2002 ChoiceSection.isUseCoupon 校验通过并绑定到本游玩实例的
	// 「定向减能凭证（1060）」启用标记；供 6001 EnterSection_S2C.usePowerItem 回显与
	// 2003 胜利结算折减体力并原子扣除 1060。旧存档缺键自动为 false。
	UsePowerItem   bool               `json:"use_power_item,omitempty"`
	Type1          int32              `json:"type1,omitempty"`
	Type2          int32              `json:"type2,omitempty"`
	Type3          int32              `json:"type3,omitempty"`
	IsTrial        bool               `json:"is_trial,omitempty"`
	TrialCustomIDs []int32            `json:"trial_custom_ids,omitempty"`
	MapCarryover   *MapCarryoverState `json:"map_carryover,omitempty"`
	BattleHost     string             `json:"battle_host"`
	BattlePort     int32              `json:"battle_port"`
	State          BattleSessionState `json:"state"`
	RandomSeed     int64              `json:"random_seed"`
	CreateTime     int64              `json:"create_time"`
	EnterTime      int64              `json:"enter_time"`
	ExpireTime     int64              `json:"expire_time"`
}

// BattleTelemetry 是一次进图的**服务端战斗遥测**（2003 星级判定的输入）。
//
// 为什么不挂 BattleSession：会话只在 2009「选择关卡」里创建，而玩家/测试
// 可以只发 6001 EnterSection 直接进图（此时没有会话），把遥测挂在会话上会
// 静默丢失「谁出战 / 有没有人倒下」这两个事实，星级判定就会退回瞎猜。
//
// 生命周期跟随「一次进图」：
//   - 6001 EnterSection（显式 sectionId）重置；
//   - 6001 重连（sectionId==0）保留 —— 断线重连要继续打同一条战斗链；
//   - 换号/重登由 network 层显式清理。
type BattleTelemetry struct {
	SectionID int32 `json:"section_id"`
	// SquadTables：6001 定格的我方出战战姬 tableId（按出战顺序）。
	//   服务端 6014/6021 下发的编队来自同一份快照，所以这就是「实际出战编队」。
	SquadTables []int32 `json:"squad_tables,omitempty"`
	// Deaths：6021 收口前由引擎 Players[*].IsDead 统计的我方阵亡数（跨波次累计）。
	Deaths int32 `json:"deaths"`
	// DeathsRecorded 区分「记录的阵亡数就是 0」与「根本没有遥测」。
	// 只有 true 才允许判定 type=2「过关时未损失任意战姬」—— 宁可少给一颗星，
	// 也不能在服务端没看见战斗的情况下白送。
	DeathsRecorded bool `json:"deaths_recorded"`
	// EnemyKills 是本条战斗链（跨波次）累计击杀的敌方单位数。
	//
	// 用途（t29）：TaskData funType=10「任意玩法中消灭N个敌方单位」与
	// funType=41「在主线中消灭N个一般敌方单位」的权威数据源。
	// 客户端不上报击杀数，引擎被杀单位也不持久化，所以必须在 6021 收口
	// 时刻（引擎状态还活着）由 network 层写入，2003 结算时读走。
	EnemyKills int32 `json:"enemy_kills"`
	// BossKills 是本条战斗链累计击杀的 **Boss** 敌方单位数（t186）。
	// 旧会话没有该字段时按 0 处理（全部计入非 Boss 击杀）；写入侧与
	// 读取侧都按 EnemyKills 钳制，脏值不会让普通击杀变成负数。
	BossKills int32 `json:"boss_kills"`
	// DamageRecords 是本条战斗链全员伤害明细遥测（t24）。
	// 6021 收口时由引擎导出的造成伤害、承伤、恢复与阵亡状态，供 2003/2010 结算回包同构回填。
	DamageRecords []BattleDamageRecord `json:"damage_records,omitempty"`
	// SettledRecords 记录本次结算已消费的伤害明细缓存（t32）。
	// 用于支持同关卡结算请求的网络重试，避免重试时战报丢失。
	SettledRecords []BattleDamageRecord `json:"settled_records,omitempty"`
	// DamageEpoch 递增代际：每次 6021 记录真实战斗伤害时自增（t37）。
	// 用于区分同关卡的新战斗（新代际）与同次结算的网络重试（同代际），不得按记录空/非空推测。
	DamageEpoch int64 `json:"damage_epoch"`
	// SettledEpoch 记录上次已完成消费的代际。
	// 当 SettledEpoch == DamageEpoch 时，表明当前代际已结算消费过，后续同关卡请求属重试；
	// 当 DamageEpoch > SettledEpoch 时，表明有新战斗收口，必须消费新战斗数据。
	SettledEpoch int64 `json:"settled_epoch"`
}

// BattleDamageRecord 记录单个战斗单位的伤害/承伤/恢复/存活遥测（t8/t24）。
// 对应客户端 Msg.proto 中的 DemageInfo 与 UIBattlePaperCtrl 统计项。
type BattleDamageRecord struct {
	Type int32 `json:"type"` // 1: 我方 (SidePlayer), 2: 敌方 (SideEnemy)
	ID   int32 `json:"id"`   // 战斗内 TableID（战姬 ArmorgirlData id 或怪物 EnemyData id），服务端去重/记账用
	// DisplayID 是 DemageInfo.field 1 实际下发的展示 id：我方战姬必须是
	// ArmorGirl.ShowAG（ShowagData_Xls 主键，如 100000010），敌方是 ShowEnemy。
	// 客户端 UIBattlePaperCtrl.RefreshCell 用这个 id 查 ShowagData/ShowenemyData
	// 并读 picCard2；用 TableID（10000001）两支都查不到，会在 :367 索引 nil 报错，
	// 头像空白且名字落回预制体默认文本「防御」。
	// 为 0 时由编码层回退到 ID（兼容旧存档/其他结算路径）。
	DisplayID int32 `json:"display_id,omitempty"`
	Pos       int32 `json:"pos"`    // Position (1..4)
	Damage    int64 `json:"damage"` // 造成伤害 (demage)
	Suffer    int64 `json:"suffer"` // 承受伤害 (suffer)
	Resume    int64 `json:"resume"` // 恢复生命 (resume)
	Die       int32 `json:"die"`    // 阵亡标志 (1=死亡, 0=存活)
}

// EquipSubAttr 装备实例上的一条副词条（对应协议 PropVal）。
//
// 字段与 game.SubAttr 一一对应，但落在 model 层以便直接 JSON 持久化。
type EquipSubAttr struct {
	PropEnum  int32 `json:"prop_enum"` // 属性枚举（atk=1/hp=3/...）
	PropID    int32 `json:"prop_id"`   // EquipextrapropData_Xls 行 id（区间来源）
	Intensify int32 `json:"intensify"` // 档位 2..5（0/1 会让客户端崩）
	Value     int32 `json:"value"`
	No        int32 `json:"no"`   // 客户端排序键，严格递增
	Lock      bool  `json:"lock"` // 协议 PropVal.lock(5)：该词条是否已锁定
}

// PlayerEquip 装备实例。
//
// 客户端 EquipData:Init 要求 tableId 必须在 EquiplistData_Xls 存在，
// 否则整条装备不入库（EquipData.lua:211）。
type PlayerEquip struct {
	ID      int32 `json:"id"`       // 装备唯一实例 id
	TableID int32 `json:"table_id"` // EquiplistData_Xls id
	// AgID 存【战姬实例 id（ArmorGirl.GUID）】，不是 ArmorgirlData_Xls 的配表 id：
	// 客户端 EquipDataManager.lua:1281 / AGDataManager.lua:400 都以实例 id 为键。
	// 0 = 未穿戴（哨兵）。反查唯一入口：storage.Store.WornEquipIDs。
	AgID         int32          `json:"ag_id"`
	Enhanced     int32          `json:"enhanced"` // 强化等级
	Exp          int32          `json:"exp"`      // 溢出余量经验
	SuitID       int32          `json:"suit_id"`
	Quality      int32          `json:"quality"`
	ExtraQuality int32          `json:"extra_quality"`
	Time         int32          `json:"time"`        // 获得时间（秒）
	UpdateTime   string         `json:"update_time"` // 毫秒时间戳字符串，严格递增
	IsLock       bool           `json:"is_lock"`
	MainAttrs    *EquipSubAttr  `json:"main_attrs"`
	ExtraAttrs   []EquipSubAttr `json:"extra_attrs"` // 追加顺序稳定，绝不重排

	// 以下 5 个字段对应协议 Equip.mark(14) / element(15) / career(16) /
	// awakeAttr(17) / awakeLevel(18)，客户端 EquipData:Init（EquipData.lua:138）
	// 会【整对象重建】——缺字段即被清零：星标丢失、觉醒状态归零。
	// 老快照没有这些键 => JSON 反序列化取零值，天然兼容，不会 panic。
	Mark       int32 `json:"mark"`        // 标记（星标）
	Element    int32 `json:"element"`     // 属性阵营
	Career     int32 `json:"career"`      // 职业限制
	AwakeAttr  int32 `json:"awake_attr"`  // 觉醒属性（propEnum）
	AwakeLevel int32 `json:"awake_level"` // 觉醒等级
}

// PlayerPveState aggregates complete PVE state for a player
type PlayerPveState struct {
	UID          int32                        `json:"uid"`
	Chapters     map[int32]*PlayerChapter     `json:"chapters"`
	Spire        *PlayerSpire                 `json:"spire"`
	Counterfeits map[int32]*PlayerCounterfeit `json:"counterfeits"`
	// ThreeColorTowers 是三色塔（属性塔）按组 id 的进度；t5 新增。
	ThreeColorTowers map[int32]*PlayerThreeColorTower `json:"three_color_towers"`
	// CatBall 是猫球难题玩法进度；t5 新增。
	CatBall *PlayerCatBall `json:"cat_ball"`
	// DarkAreas 是「压制暗区」按组 id 的进度；t72 新增。
	// 客户端 2005 的 darkAreaGroup 只认 groupId=1（
	// ChapterSectionDataManager.GetDungeonsDarkAreaID 恒返回 1）。
	DarkAreas map[int32]*PlayerDarkArea `json:"dark_areas"`
	// EventQuests 是「日常作战-资源本」按 EventquestgroupData_Xls 组 id 的进度；t2 新增。
	EventQuests   map[int32]*PlayerEventQuest `json:"event_quests"`
	ActiveSession *BattleSession              `json:"active_session"`
	// Materials 是数据采集的存档域：MaterialData_Xls id -> 单关通关记录；t166。
	Materials map[int32]*PlayerMaterial `json:"materials,omitempty"`
	// ActivitySections 是活动关（活动章）进度的独立容器；t54。
	// 活动关 id（1640xxxx/1610xxxx）绝不能落进 Chapters[主线章].Sections
	// （旧污染形态），否则 12003 活动面板与主线面板互相污染。
	// 12003 面板与 GetPlayerSection 都以此容器为真源之一。
	ActivitySections map[int32]*PlayerSection `json:"activity_sections,omitempty"`
	// SettledReceipts 是 2003 结算的**领域收据**（t39）：sectionID -> 最近一次成功结算的收据。
	//
	// 用途：同一场战斗的 2003 网络重试必须幂等 —— 不重复扣体力、不重复
	// ++PassCount、不重复发奖与记任务，且要把“原来的业务结果”稳定地交回
	// 客户端。收据即该次结算的领域结果快照（奖励/经验/任务/关卡快照/
	// 入包明细），重放时直接回放它，而不是重新计算。
	//
	// 键为 sectionID 而非全局单值：战斗 A 结算后切到非战斗关 B，B 没有收据
	// 应当照旧放行，绝不能被 A 的已消费值误拦。
	//
	// 生命周期：每 section 只保留最后一条（有界，不随战斗次数增长）；老存档
	// 没有该键 → nil，按“无收据”处理（行为与旧实现一致，不伪造收据）。
	//
	// 注意：它**不是**计数器。判定依据是收据里的 SessionID 与当前
	// ActiveSession 是否同一场战斗，而不是累计次数。
	SettledReceipts map[int32]*SettleReceipt `json:"settled_receipts,omitempty"`
	// MOHSession 是代理作战（多次挂机）会话快照（t209）；nil = 当前没有进行中的会话。
	// 老存档缺键即 nil，冷启动天然兼容。
	MOHSession *MOHSession `json:"moh_session,omitempty"`
	// MOHFinalReport 是服务端自动封单时冻结的终战 6029 回包。
	//
	// 它只在同一游玩实例断线后、6029 尚未领取时用于恢复；人工停单、
	// 新关卡/新游玩实例和已领取快照都不得继续复用。
	MOHFinalReport *MOHFinalReport `json:"moh_final_report,omitempty"`
	// MOHLastStop 是最近一次人工停单的精确游玩实例回执。
	//
	// 10019 的 OPTION 只有 key/value。TCP 能提供真实 PlaySessionID，HTTP
	// 不能。回执只按这个服务端身份阻止上一场仍在途的战斗继续代理自动行动，
	// 不按 section 或跨通道先后顺序猜测请求归属。
	MOHLastStop *MOHStopReceipt `json:"moh_last_stop,omitempty"`
	// WeeklyBoss 是「异化航点」（周 BOSS）的进度存档；t12 新增。
	// 老存档缺键即 nil，冷启动天然兼容（BuildWeeklyBoss 会自动初始化）。
	WeeklyBoss *PlayerWeeklyBoss `json:"weekly_boss,omitempty"`
	// Mazes 是「区域探索」（RegionalExploration / Maze）单关通关进度（mazeID -> 状态）。
	// 老存档缺键即 nil，冷启动幂等兼容（组 1 起始关默认解锁，组 2 需通关 16200103）。
	Mazes map[int32]*PlayerMaze `json:"mazes,omitempty"`
}

// PlayerWeeklyBoss 是「异化航点」（周 BOSS / weeklyBoss）的进度存档（t12）。
//
// 客户端语义（client_dump/lua/Data/PveDataManager.lua 与
// client_dump/lua/UI/UIWeekBoss/UIWeekBossCtrl.lua）：
//   - 2005 的 weeklyBoss.waypointLevel[i].clear 决定该关「已通关/可挑战」；
//   - WeeklyCurrentIndex :297-328 取**第一个 clear==false** 的下标，全 clear
//     则返回 #levels ⇒ 服务端只需诚实下发 clear 布尔，客户端自行推导定位；
//   - GetWeeklyBossMaxHistoryLevel :374-382 读 maxHistoryLevel（缺省 -1），
//     UIWeekBossCtrl.lua:257-261 用它 + WeeklybossData.mopupLevel 推导自动扫荡
//     提示链，:274 无 nil 守卫 ⇒ 该值必须是真实 WeeklybossData id 或 -1。
//
// 与 Spire / DarkArea 的根本区别：周 BOSS 的关卡 id（1001-1005、11001..）
// 与 SpireData_Xls 的塔层 id **完全重叠**，且这些 id 在 SectionData_Xls 里
// 没有任何行（已实测）。因此「这一场到底属于哪个玩法」唯一可靠的判据是
// BattleSession.BattleType（客户端 Utility.lua:27-45 weeklyBoss=10），
// 绝不能靠 sectionID 查表猜。
type PlayerWeeklyBoss struct {
	// WeekIndex 是最近一次装配使用的周标识（年*100+ISO周），用于跨周重置。
	WeekIndex int32 `json:"week_index"`
	// GroupID 是该周选中的航点大组（WeeklybossgroupData_Xls id）。
	// 「本周是哪一组」属运营数据、工作区无真源，由 storage 按周标识确定性推导。
	GroupID int32 `json:"group_id"`
	// ClearLevels 是本周已通关的关卡 id 集合（WeeklybossData_Xls id）。
	ClearLevels []int32 `json:"clear_levels"`
	// ClearedAt 记录各关最近一次通关时间（Unix 秒），仅排查用。
	ClearedAt map[int32]int64 `json:"cleared_at,omitempty"`
	// MopupClaimed 记录本周已领取过自动扫荡奖励的扫荡目标关 ID（防重复领取）。
	MopupClaimed []int32 `json:"mopup_claimed"`
	// MaxHistoryLevel 是跨周永久保留的「历史最高已通关关卡 ID」（WeeklybossData_Xls id；0 表示从未通关）。
	// 用于 2005/2006 的 weeklyBoss.maxHistoryLevel 展示与跨周重置时的自动扫荡目标推导。
	// 老存档缺键为 0，由 storage.ensureWeeklyBossLocked 幂等从既有 ClearLevels 回填。
	MaxHistoryLevel int32 `json:"max_history_level,omitempty"`
	// PendingMopupLevel 是本周跨周自动扫荡后待通过 16001 领取奖励的扫荡目标关 ID
	//（= WeeklybossData_Xls[MaxHistoryLevel].mopupLevel，如 1005..10005 / 11005 / 13005；0 表示无待领扫荡）。
	// 16001 成功发奖后清零并记入 MopupClaimed，防重领且跨重启幂等。
	PendingMopupLevel int32 `json:"pending_mopup_level,omitempty"`
	// RefreshTime 是本周刷新时间点（Unix 秒，下周一 05:00）。
	//
	// 【t9：不要把它复用成「已播报周」标记】
	// 该字段历史语义是 Unix 秒时间戳（约 1.7e9），磁盘老快照里可能存在任意
	// 历史值；改成周键语义会与旧值混淆。周刷新提示的去重改用 RefreshNoticeWeek。
	RefreshTime int64 `json:"refresh_time"`
	// RefreshNoticeWeek 是**最近一次已下发「本周进度已刷新」提示的业务周键**
	// （值域 = weeklyBossWeekKey，如 202645）。
	//
	// 用途（t9 口径 B）：跨周重置后要让客户端弹一次 I18n
	// `WeeklyBoss_refresh_tips_1`「本周进度已刷新，请重新进入」，载体是 2005 的
	// `weeklyBoss.weekRefresh`（客户端 PveDataManager.lua:289-295 读它，
	// PanelManager.lua:2212-2217 等三处据此把玩家挡回 UICopyMain）。
	//
	// 为什么不复用 RefreshTime：两者值域不同（周键约 2.0e5 vs Unix 秒约 1.7e9），
	// 复用会把老档历史时间戳误判成周键。
	//
	// 兼容规则（全部在 storage.ensureWeeklyBossLocked 落实）：
	//   - 新号：创建时直接对齐当前周键 ⇒ 永不误弹；
	//   - 老档缺键/为 0：视为「从未播报」，**静默对齐**当前周键、不弹提示，
	//     绝不可把 0 当成「确实发生了跨周」；
	//   - 只有真正观察到 WeekIndex 由旧周变为本周，才在本次 2005 下发时置 1。
	RefreshNoticeWeek int32 `json:"refresh_notice_week,omitempty"`
	UpdatedAt         int64 `json:"updated_at"`
}

// MOHSession 是一次「多次挂机 / 代理作战」会话的冻结快照（t209）。
//
// 语义边界：它**不是**收益计算器，而是 2003 已发放事实的流水账。
// 6029 只把这些事实聚合回放给客户端面板（客户端全字段只读、不二次入包）。
//
// 生命周期：
//
//	3008="1" → 开启（StartMOHSession；未封存的会话原样复用，幂等）
//	每场 2003 成功 → 追加一轮（RecordMOHSettle，按 SessionID 去重）
//	3008="0" → 立即封存（SealMOHSession，不清数据：当前战斗仍可手动接管）
//	当前战斗收口后 → 客户端发 6029；只回放停单前已提交轮次
//	6029 → 聚合 + 清空（BuildOfflineSettleReply）
//
// 为什么 level/favor 要「开始时快照」：offlineHistory.level 的语义是
// 「挂机前等级」（UIMultipleOnHookEndCtrl.lua:596-599 用它和当前等级比较，
// 决定是否显示 Lv.A ▶ B 箭头），而结算时刻的 Level 已被挂机本身改写。
type MOHSession struct {
	// InstanceID 是服务端为这一次代理作战铸出的内部会话代际，不对客户端下发。
	// 旧存档缺键时在首次使用时补铸；它用于隔离同一批网络请求与后续新会话。
	InstanceID string `json:"instance_id,omitempty"`
	StartedAt  int64  `json:"started_at"` // unix 秒，同时作为 offlineReport.time
	SealedAt   int64  `json:"sealed_at,omitempty"`
	SectionID  int32  `json:"section_id"`
	SquadID    int32  `json:"squad_id"`
	BattleType int32  `json:"battle_type"`
	Type1      int32  `json:"type1,omitempty"`
	Type2      int32  `json:"type2,omitempty"`
	Type3      int32  `json:"type3,omitempty"`
	StartLevel int32  `json:"start_level"`
	StartExp   int32  `json:"start_exp"`
	// AgStart 是编队战姬在会话开始时的等级/好感快照（key = AG GUID）。
	// 只快照编队成员：客户端只为编队 5 格取 offlineHistory.agExp；
	// 全量快照会让存档随战姬数量线性膨胀，且没有消费点。
	AgStart map[int32]MOHAgStart `json:"ag_start,omitempty"`
	// SupStart 是编队支援位战姬在会话开始时的好感快照（key = 支援战姬 id）。
	// 6029 的 offlineHistory.supportHeart 用 num=起点、now=当前回放（t211），
	// 与 AgStart 同因：结算时刻的当前值已被挂机本身改写。
	SupStart map[int32]int32 `json:"sup_start,omitempty"`
	// Settings 是开始挂机时客户端随 10019 上传的代理作战选项快照（t211）。
	// 存在会话里而不是每轮现读 p.Options：面板语义是「这一次挂机用的什么规则」，
	// 玩家中途改设置不应改写已在进行的这一轮。
	Settings *MOHSettings `json:"settings,omitempty"`
	// BuyPower* 记录本次会话的自动补充能源流水，用于 offlineReport
	// itemId/itemNum/itemAdd（客户端 MultipleOnHookDataManager.lua:792-806 用它
	// 渲染「购买体力 N 次 / 消耗 M 个」）。
	BuyPowerTimes   int32 `json:"buy_power_times,omitempty"`
	BuyPowerItemID  int32 `json:"buy_power_item_id,omitempty"`
	BuyPowerItemNum int32 `json:"buy_power_item_num,omitempty"`
	// UsePowerItem 记录本次代理作战是否在 2002 启用「定向减能凭证（1060）」。
	// 供 6001 EnterSection_S2C.usePowerItem（含第 2+ 轮续打）回显与每轮结算折减扣除。
	UsePowerItem bool `json:"use_power_item,omitempty"`
	// PlaySessionID 是服务端 6013 已绑定的当前游玩实例。
	//
	// 与 InstanceID 分工：InstanceID 标识整次 MOH；PlaySessionID 标识当前这场
	// 战斗/重连生命周期。TCP 10019 停单只允许命中后者相同的当前连接。
	PlaySessionID string `json:"play_session_id,omitempty"`
	// ManualStoppedAt 非 0 表示玩家已经人工停单。停单立即封存，不再等待或
	// 结算停单时仍在进行的战斗；6029 只回放此刻以前已提交的 Rounds。
	ManualStoppedAt int64 `json:"manual_stopped_at,omitempty"`
	// LegacyPendingStop 只用于读取旧归档。t212 曾把战斗中的人工停单保存成
	// pending_stop=true；新规则把它视为已经人工停单，不再续跑或补记。
	LegacyPendingStop bool `json:"pending_stop,omitempty"`
	// OfflineActive 标记该代理作战会话已交由服务端离线托管（断线后后台继续推演），
	// 或正在等待玩家重登接管。重连回到前台 TCP 或封存时复位为 false。
	OfflineActive bool `json:"offline_active,omitempty"`
	// AvgRoundSec 记录本会话实测的平均单轮耗时（秒），用于离线托管节奏节流，
	// 避免断线后零耗时瞬间扫荡完所有轮次。
	AvgRoundSec int32 `json:"avg_round_sec,omitempty"`
	// LastRoundAt 记录上一轮结算（或会话起始）时间戳（unix 秒）。
	LastRoundAt int64              `json:"last_round_at,omitempty"`
	Rounds      []*MOHSessionRound `json:"rounds,omitempty"`
}

// MOHFinalReport 是代理作战自动封单后的待领终战回包。
//
// RspBytes 是完整 OfflineSettleAccounts_S2C 的 protobuf 序列化结果。冻结回包
// 避免服务端在断线重连后按已经变化的好感、编队或等级重新聚合，导致客户端看到
// 与自动封单时不同的终战战报。
type MOHFinalReport struct {
	InstanceID       string `json:"instance_id"`
	PlaySessionID    string `json:"play_session_id"`
	SectionID        int32  `json:"section_id"`
	SquadID          int32  `json:"squad_id"`
	BattleType       int32  `json:"battle_type"`
	Type1            int32  `json:"type1,omitempty"`
	Type2            int32  `json:"type2,omitempty"`
	Type3            int32  `json:"type3,omitempty"`
	SealedAt         int64  `json:"sealed_at"`
	Stopped          string `json:"stopped"`
	OfflineNum       int32  `json:"offline_num"`
	UsePowerItem     bool   `json:"use_power_item,omitempty"`
	CompletedOffline bool   `json:"completed_offline,omitempty"`
	RspBytes         []byte `json:"rsp_bytes"`
}

// MOHStopReceipt 是人工停单对应的精确游玩实例回执。会话被 6029 消费后仍
// 保留 PlaySessionID，使旧 battle 连接在当前战斗内继续禁止代理自动行动。
type MOHStopReceipt struct {
	PlaySessionID string `json:"play_session_id,omitempty"`
	StoppedAt     int64  `json:"stopped_at,omitempty"`
}

// MOHAgStart 是单个战姬的会话起点值。
type MOHAgStart struct {
	Level int32 `json:"level"`
	Favor int32 `json:"favor"`
}

// MOHSettings 是「代理作战」开始面板的选项快照（客户端 CONST.SETTING_TYPE 3001-3013）。
//
// 语义依据 client_dump/lua/Common/CONST.lua:249-286（键）与 :332-369（枚举值），
// 行为依据 client_dump/lua/Logic/MultipleOnHookControl.lua:CheckIsOnHooking 的四道闸。
// 客户端把全部选项塞进同一条 10019（optionList = [3011,3012,3001,3002,3003,3010,
// 3004,3013,3005,3006,3008]，3008 在末尾），因此服务端在 3008="1" 时一次性读到全量。
type MOHSettings struct {
	// Count 是 3001「共 N 次」的计划轮次上限。
	Count int32 `json:"count,omitempty"`
	// AgainWhenFailed 是 3002「失败后自动再次挑战」("1"=是）。
	AgainWhenFailed bool `json:"again_when_failed,omitempty"`
	// StopAtMaxLv 是 3003「有战姬达到满级时停止」("1"=是）。
	StopAtMaxLv bool `json:"stop_at_max_lv,omitempty"`
	// AutoSellEquip 是 3004「自动分解装备」星级阈值（MOH_AUTO_SELL_EQUIP_TYPE）。
	AutoSellEquip int32 `json:"auto_sell_equip,omitempty"`
	// AutoSellEquipQ 是 3013「自动分解装备」品质阈值（MOH_AUTO_SELL_EQUIP_QUALITY_TYPE）。
	AutoSellEquipQ int32 `json:"auto_sell_equip_q,omitempty"`
	// AutoSellAG 是 3005「自动退役战姬」星级阈值（MOH_AUTO_SELL_AG_TYPE）。
	AutoSellAG int32 `json:"auto_sell_ag,omitempty"`
	// AutoBuyStrength 是 3006「自动补充能源」方式（MOH_AUTO_BUY_STRENGTH_TYPE）。
	AutoBuyStrength int32 `json:"auto_buy_strength,omitempty"`
	// RewardMul 是 3012 多倍奖励开关；客户端仅回显，服务端不放大（见 D9）。
	RewardMul int32 `json:"reward_mul,omitempty"`
	// ContinueOffline 是 3011「离线时战斗是否继续」（CONST.SETTING_TYPE.IS_MULTIPLE_OFFLINE）
	// 或 2002 ChoiceSection.multiple_offline，开启后 TCP 断线由服务端后台继续推演。
	ContinueOffline bool `json:"continue_offline,omitempty"`
}

// MOHSessionRound 是「一场战斗」的回放条目，等价于一条 pb.OfflineBattleHistory。
//
// 存 model 自己的类型而不是 pb 类型：model 包不 import pb（既有约定见
// SettleReceipt / SettleReceiptReward 对 pb.Reward 的镜像）。
type MOHSessionRound struct {
	SessionID string           `json:"session_id"` // 去重键：同一 BattleSession 重放 2003 不重复记
	IsWin     bool             `json:"is_win"`
	Exp       int32            `json:"exp"`
	Heart     int32            `json:"heart,omitempty"`
	Cost      []MOHRewardDelta `json:"cost,omitempty"`
	Reward    []MOHRewardDelta `json:"reward,omitempty"`
	AgExp     []MOHAgExpDelta  `json:"ag_exp,omitempty"`
	Support   []int32          `json:"support,omitempty"`
	At        int64            `json:"at"`
}

// MOHRewardDelta 是 pb.Reward 的无环镜像（字段与 SettleReceiptReward 对齐）。
type MOHRewardDelta struct {
	DefID  int32 `json:"def_id"`
	Count  int32 `json:"count"`
	Type   int32 `json:"type,omitempty"`
	IsNew  bool  `json:"is_new,omitempty"`
	Extral int32 `json:"extral,omitempty"`
}

// MOHAgExpDelta 是 pb.AgExp 的镜像：本轮战姬经验增量（num）与落库后经验（now）。
type MOHAgExpDelta struct {
	ID  int32 `json:"id"`
	Num int32 `json:"num"`
	Now int32 `json:"now"`
}

// SettleReceipt 是一次 2003 成功结算的**领域收据**（t39）。
//
// 为什么定义在 model 包：它挂在 PlayerPveState 上才能随存档持久化，而
// PlayerPveState 属于 model。因此本结构**不得引用 pb 或 storage 的类型**
// （model 不 import pb，更不得反向依赖 storage，否则成环）：pb.Reward /
// pb.AgExp 由 storage 侧辅助函数显式转换（见 storage/settle_receipt.go），
// 转换方向恒为 storage -> model。
//
// 它记录的是「业务结算结果」，不是最终 wire 字节：2003 回包的 Chapters 由
// handler 按存档现算。战报只保留本次会话的数值快照，重试时重新编码。
type SettleReceipt struct {
	// Older receipts have no report. Never substitute a newer session's telemetry.
	DamageRecords []BattleDamageRecord `json:"damage_records,omitempty"`
	// SessionID 是本次结算对应 BattleSession.SessionID —— 幂等判定的**唯一键**。
	// 同一 SessionID 再次 2003 即为网络重试；换了会话才是新战斗。
	SessionID string `json:"session_id"`
	SectionID int32  `json:"section_id"`
	IsWin     bool   `json:"is_win"`
	// 关卡进度快照（深拷贝，绝不与存档共享指针）。
	ChapterID int32          `json:"chapter_id"`
	Section   *PlayerSection `json:"section,omitempty"`
	// Rewards 是本次结算发放的奖励（SettleGrantDetail 的可见投影）。
	Rewards []SettleReceiptReward `json:"rewards,omitempty"`
	// AchievedTasks 是本次达成、可供领取的任务 id。
	AchievedTasks []int32              `json:"achieved_tasks,omitempty"`
	AgExp         []SettleReceiptAgExp `json:"ag_exp,omitempty"`
	// PowerCost / Exp preserve the readable 2003 settlement values on replay.
	// The player's live power and config may have changed after the original
	// response, so these values cannot always be reconstructed from current state.
	PowerCost int32 `json:"power_cost,omitempty"`
	Exp       int32 `json:"exp,omitempty"`
	// CreatedAt 是收据生成时间（unix 秒），仅用于诊断，不参与判定。
	CreatedAt int64 `json:"created_at,omitempty"`
}

// SettleReceiptReward 是 pb.Reward 的无环镜像（字段一一对应）。
type SettleReceiptReward struct {
	DefID      int32  `json:"def_id"`
	Count      int32  `json:"count"`
	IsNew      bool   `json:"is_new,omitempty"`
	Extral     int32  `json:"extral,omitempty"`
	Type       int32  `json:"type,omitempty"`
	Sold       bool   `json:"sold,omitempty"`
	Quality    int32  `json:"quality,omitempty"`
	UpdateTime string `json:"update_time,omitempty"`
}

// SettleReceiptAgExp 是 pb.AgExp 的无环镜像。
type SettleReceiptAgExp struct {
	ID  int32 `json:"id"`
	Num int32 `json:"num"`
	Now int32 `json:"now"`
}

// PlayerEventQuest 是资源本（捕获猫球 4 / 赏金任务 5 / 晶片补给 6 /
// 专武副本 7）的每日进度。
//
// 客户端契约（client_dump/lua/UI/Misc/UIExpDungeonsCtrl.lua:384-523）：
//   - 2005 里每组的 section **条数**决定关卡解锁位置：
//     curChapter = #m_EventQuestChapterData，
//     index < curChapter 已完成、index == curChapter 当前关、index > curChapter 未解锁。
//     所以服务端必须只下发「已通关的关卡 + 当前这一关」，全量下发会让玩家
//     永远停在最后一关之后的「未解锁」状态，点不动。
//   - remainingTime 是**当日剩余挑战次数**（type==2 的专武副本 0 次时客户端
//     直接弹买次数面板，不发起 2002）。
//   - buyTime 是**当日已买次数**，上限是 EventquestgroupData.limitBuy。
type PlayerEventQuest struct {
	GroupID int32 `json:"group_id"`
	// ClearedSections 是已通关的 EventquestData_Xls id 集合；2005 的
	// EventQuest.clear 只能由它推导，且条数决定解锁位置。
	ClearedSections []int32 `json:"cleared_sections"`
	// RemainTimes 是当日剩余挑战次数；每天 05:00 重置回 defaultCount。
	RemainTimes int32 `json:"remain_times"`
	// BuyTimes 是当日已购买次数；每天 05:00 清零。
	BuyTimes int32 `json:"buy_times"`
	// ResetTime 是下一次刷新时间（Unix 秒，本地 05:00）。
	ResetTime int64 `json:"reset_time"`
	UpdatedAt int64 `json:"updated_at"`
}

// PlayerMaze 记录单个区域探索（MazeData_Xls）关卡的通关进度。
type PlayerMaze struct {
	MazeID     int32 `json:"maze_id"`
	Completion int32 `json:"completion"` // 0..100
	ClearedAt  int64 `json:"cleared_at,omitempty"`
}

// RecommendAGRecord 是 6034 推荐编队中单名出战战姬的真实快照。
type RecommendAGRecord struct {
	TableID    int32 `json:"table_id"`
	Level      int32 `json:"level"`
	Star       int32 `json:"star"`
	Tech       int32 `json:"tech"` // AwakeLevel
	ExclWeapon int32 `json:"excl_weapon"`
	Position   int32 `json:"position"` // 1..4
}

// RecommendTeamRecord 是 6034 TeamRecommend 的真实玩家通关编队记录。
type RecommendTeamRecord struct {
	UID         int32                `json:"uid"`
	BattleType  int32                `json:"battle_type,omitempty"`
	SectionStar int32                `json:"section_star"`
	TeamCombat  int32                `json:"team_combat"`
	Weight      int32                `json:"weight"`
	IsAuto      int32                `json:"is_auto"`
	AGInfos     []*RecommendAGRecord `json:"ag_infos"`
	Heat        int32                `json:"heat"`
	Time        int32                `json:"time"`
}
