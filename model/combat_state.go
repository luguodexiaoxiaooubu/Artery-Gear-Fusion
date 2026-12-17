package model

// ============================================================================
// t6 战斗四域存档（PVP / 世界 Boss / RTA / 肉鸽）
//
// 【为什么挂在 Player 上而不是新增 storage 域】
// storage 的域注册横跨 snapshot.go / sqlite.go / shard.go 三个公共文件共十余处接线，
// 而这些文件在 t6 期间正被其他任务并发修改。Player 已在既有快照通道里逐字段落库
// （storage 的 buildSnapshot/load 会 JSON 化整个 Player），因此把四域状态作为
// Player.Combat 一个指针字段挂上，零额外接线即可持久化，也不与他人冲突。
//
// 【兼容】老存档没有 combat 键 -> nil；所有读写路径都经 ensure 惰性初始化，
// 因此不需要任何数据迁移。
// ============================================================================

// CombatState 是四域状态的聚合根。
type CombatState struct {
	PVP       *PVPState       `json:"pvp,omitempty"`
	WorldBoss *WorldBossState `json:"world_boss,omitempty"`
	RTA       *RTAState       `json:"rta,omitempty"`
	Rogue     *RogueState     `json:"rogue,omitempty"`
}

// ---------------------------------------------------------------------------
// M13 PVP
// ---------------------------------------------------------------------------

// PVPFormationSlot 是防守/进攻编队的单个槽位快照（对应 ARMORGIRLFORMATION）。
type PVPFormationSlot struct {
	Position       int32 `json:"position"`
	ArmorGirlID    int32 `json:"armor_girl_id"`
	IsMain         bool  `json:"is_main,omitempty"`
	AutoSkillIndex int32 `json:"auto_skill_index,omitempty"`
}

// PVPEnemy 是竞技场对手池里的一条（服务端刷新时从 ArenarobotData_Xls 取真实行）。
type PVPEnemy struct {
	RobotID     int32  `json:"robot_id"` // ArenarobotData_Xls.id
	Level       int32  `json:"level"`    // arenalevel
	Name        string `json:"name"`     // arenarobot 的 name
	Score       int32  `json:"score"`    // arenarobot 的 score
	Icon        int32  `json:"icon,omitempty"`
	Head        int32  `json:"head,omitempty"`
	BattleID    int32  `json:"battle_id,omitempty"`
	Repeats     int32  `json:"repeats,omitempty"`
	RefreshTime int32  `json:"refresh_time,omitempty"`
	Beaten      bool   `json:"beaten,omitempty"`
}

// PVPOppRecord 记录对同一实战对手的当日挑战次数或两次刷新之间的失败次数（desc18/desc19）。
type PVPOppRecord struct {
	OpponentID int32 `json:"opponent_id"`
	Count      int32 `json:"count"`
}

// PVPNpcCooldown 记录训练模式 NPC 的冷却截止时间（Unix 秒）。
type PVPNpcCooldown struct {
	RobotID   int32 `json:"robot_id"`
	CoolUntil int64 `json:"cool_until"`
}

// PVPHistoryFormationSlot 保存对战历史上某一方的单个战姬快照（供 13007 HistoryAg.Formation 展示）。
type PVPHistoryFormationSlot struct {
	Position   int32 `json:"position"`
	TableID    int32 `json:"table_id"`
	Level      int32 `json:"level"`
	Star       int32 `json:"star"`
	Combat     int32 `json:"combat"`
	AwakeLevel int32 `json:"awake_level,omitempty"`
	Rank       int32 `json:"rank,omitempty"`
	ShowID     int32 `json:"show_id,omitempty"`
}

// PVPHistory 是一条对战历史（对应 HISTORYAG / OFFLINEHISTORY）。
type PVPHistory struct {
	OpponentName     string `json:"opponent_name,omitempty"`
	Score            int32  `json:"score"`
	Honour           int32  `json:"honour,omitempty"`
	Status           bool   `json:"status"` // true=胜
	Revenge          bool   `json:"revenge,omitempty"`
	IsRevengeHistory bool   `json:"is_revenge_history,omitempty"`
	Appraise         int32  `json:"appraise,omitempty"`
	BattleHistoryID  string `json:"battle_history_id,omitempty"`
	Time             int32  `json:"time,omitempty"`
	// 以下字段支撑防守记录与复仇战（desc12-16）；omitempty 兼容旧存档。
	OpponentUID       int32                      `json:"opponent_uid,omitempty"`
	IsAttack          bool                       `json:"is_attack,omitempty"`
	HasDirection      bool                       `json:"has_direction,omitempty"`
	OpponentLevel     int32                      `json:"opponent_level,omitempty"`
	OpponentIcon      int32                      `json:"opponent_icon,omitempty"`
	OpponentHead      int32                      `json:"opponent_head,omitempty"`
	OpponentScore     int32                      `json:"opponent_score,omitempty"`
	OpponentGuild     string                     `json:"opponent_guild,omitempty"`
	OpponentCombat    int32                      `json:"opponent_combat,omitempty"`
	OfflineRead       bool                       `json:"offline_read,omitempty"`
	OpponentFormation []*PVPHistoryFormationSlot `json:"opponent_formation,omitempty"`
}

// PVPStats 是周/最佳统计（对应 WEEKSTATISTICS / BESTSTATISTICS）。
type PVPStats struct {
	Score  int32 `json:"score"`
	Attack int32 `json:"attack"`
	Defend int32 `json:"defend"`
	Wins   int32 `json:"wins"`
}

// PVPState 是玩家 PVP 存档。
//
// 数值口径：score/ranking/wins/attack/defend 全部是玩家真值（初始 0，随结算推进）；
// season/group/refreshTime 来自 ArenaseasonData_Xls 当前赛季行；对手池来自
// ArenarobotData_Xls 真实行——不编造敌人，不伪造段位。
type PVPState struct {
	Season            int32               `json:"season"`
	Group             int32               `json:"group"`
	No                int32               `json:"no"`        // 当前所在的 ArenaData 段位/组 id
	LastTime          int32               `json:"last_time"` // 赛季结束时间戳（Arenaseason.arenaend）
	Score             int32               `json:"score"`
	SeasonScore       int32               `json:"season_score"`
	Ranking           int32               `json:"ranking"`
	Wins              int32               `json:"wins"`
	Attack            int32               `json:"attack"`
	Defend            int32               `json:"defend"`
	DefendWin         int32               `json:"defend_win"` // 防守胜场（真实结算记录；旧存档缺省 0）
	DefendFail        int32               `json:"defend_fail"`
	RefreshTime       int32               `json:"refresh_time"`
	RefreshTimes      int32               `json:"refresh_times"`   // 已刷新次数
	ChallengeTimes    int32               `json:"challenge_times"` // 本周期已用挑战次数
	ChallengeBuyTimes int32               `json:"challenge_buy_times"`
	RepeatTimes       int32               `json:"repeat_times"`
	Auto              bool                `json:"auto"`
	AttackSquadID     int32               `json:"attack_squad_id"`
	DefendSet         []*PVPFormationSlot `json:"defend_set,omitempty"`
	Enemies           []*PVPEnemy         `json:"enemies,omitempty"`
	History           []*PVPHistory       `json:"history,omitempty"`
	Week              *PVPStats           `json:"week,omitempty"`
	Best              *PVPStats           `json:"best,omitempty"`
	// SeasonSeen 记录玩家已经「看到」的赛季 id，用于 13011 赛季切换推送的幂等。
	SeasonSeen int32 `json:"season_seen,omitempty"`
	// W4-1b：本赛季首次升段奖励领奖账本（按 ArenaseasonData.seasonNum 切换清空，绝不按余额反推）。
	// ClaimedRankIDs 记录本赛季已领过的 ArenaData_Xls 行 id（范围 1..34，排除起始段 35）。
	RankClaimSeason int32   `json:"rank_claim_season,omitempty"`
	ClaimedRankIDs  []int32 `json:"claimed_rank_ids,omitempty"`
	// 以下字段支撑演习规则（desc7-22）：连胜、每日 05:00 次数重置、独立训练 NPC 池与冷却、
	// 同对手 2 败不扣分/每日 3 次上限及复仇目标绑定。全部使用标量或值切片，保证浅拷贝快照无竞态。
	CurrentStreak         int32            `json:"current_streak,omitempty"`
	BestStreak            int32            `json:"best_streak,omitempty"`
	ChallengeResetDay     int32            `json:"challenge_reset_day,omitempty"`
	NpcList               []*PVPEnemy      `json:"npc_list,omitempty"`
	NpcCooldowns          []PVPNpcCooldown `json:"npc_cooldowns,omitempty"`
	OppDailyAttacks       []PVPOppRecord   `json:"opp_daily_attacks,omitempty"`
	OppRefreshLosses      []PVPOppRecord   `json:"opp_refresh_losses,omitempty"`
	ActiveBattleTargetID  int32            `json:"active_battle_target_id,omitempty"`
	ActiveBattleIsRevenge bool             `json:"active_battle_is_revenge,omitempty"`
	ActiveBattleHistoryID string           `json:"active_battle_history_id,omitempty"`
	ActiveBattleAuto      bool             `json:"active_battle_auto,omitempty"`
}

// ---------------------------------------------------------------------------
// M21 世界 Boss
// ---------------------------------------------------------------------------

// WorldBossAG 是一次出战阵容里的单个战姬快照（对应 WORLDBOSSAGINFO）。
type WorldBossAG struct {
	GUID      int32 `json:"guid,omitempty"`
	TableID   int32 `json:"table_id"`
	Level     int32 `json:"level"`
	Star      int32 `json:"star"`
	Tech      int32 `json:"tech"`
	Power     int32 `json:"power"`
	FashionID int32 `json:"fashion_id,omitempty"`
	Position  int32 `json:"position"`
}

// WorldBossLog 是一条挑战记录（对应 WORLDBOSSLOG）。
type WorldBossLog struct {
	BossID int32          `json:"boss_id"`
	Hurt   int32          `json:"hurt"`
	Score  int32          `json:"score"`
	Team   []*WorldBossAG `json:"team,omitempty"`
	Time   int32          `json:"time"`
}

// WorldBossState 是玩家世界 Boss 存档。
//
// ownMaxScore/ownWeekScore/ownSeasonScore 分开保存是有意的：客户端
// WorldBossDataManager.SetRankData 会分别读这三个值展示三张榜的名次，
// 用一个值冒充三个会在切榜时出现明显错位。
type WorldBossState struct {
	SeasonID       int32           `json:"season_id"`
	BossID         int32           `json:"boss_id"`
	OwnMaxScore    int32           `json:"own_max_score"`
	OwnWeekScore   int32           `json:"own_week_score"`
	OwnSeasonScore int32           `json:"own_season_score"`
	Exp            int32           `json:"exp"`
	BattleCount    int32           `json:"battle_count"`
	LastTeam       []*WorldBossAG  `json:"last_team,omitempty"`
	Logs           []*WorldBossLog `json:"logs,omitempty"`
	// WeekStart 是 ownWeekScore 所归属那一周的起始时间戳；换周即清零 week 分。
	WeekStart int32 `json:"week_start,omitempty"`
	// SweepCount 记录本日已扫荡次数，用于 220009 的合法次数上限判断。
	SweepCount int32 `json:"sweep_count,omitempty"`
	// DailyResetDate 记录上一次 05:00 CST 日切的业务日期（"YYYY-MM-DD"），用于幂等重置 BattleCount。
	DailyResetDate string `json:"daily_reset_date,omitempty"`
	// MaxHitHurt 记录本周最强一击对应的真实伤害（不受 Logs 10 条截断影响）。
	MaxHitHurt int32 `json:"max_hit_hurt,omitempty"`
	// MaxHitAddition 记录本周最强一击对应的队伍加成百分比。
	MaxHitAddition int32 `json:"max_hit_addition,omitempty"`
	// MaxHitTeam 记录打出本周最强一击时的出战战姬快照。
	MaxHitTeam []*WorldBossAG `json:"max_hit_team,omitempty"`
	// ActiveTeams 保存 220005 提交的多队阵容（最多 3 队×4 人），供进图/接力与加成校验。
	ActiveTeams [][]*WorldBossAG `json:"active_teams,omitempty"`
	// SeasonSettledID 记录已经触发/下发过 220010 结算的最近赛季 ID，防止重复结算推送。
	SeasonSettledID int32 `json:"season_settled_id,omitempty"`
}

// WorldBossPlayerCard 是往期总力榜条目的玩家名片快照。
type WorldBossPlayerCard struct {
	UID           int32  `json:"uid"`
	Name          string `json:"name,omitempty"`
	Icon          int32  `json:"icon,omitempty"`
	HeadFrame     int32  `json:"head_frame,omitempty"`
	Level         int32  `json:"level,omitempty"`
	NameCard      int32  `json:"name_card,omitempty"`
	CommanderBG   int32  `json:"commander_bg,omitempty"`
	PVPSeasonRank int32  `json:"pvp_season_rank,omitempty"`
	Birthday      int32  `json:"birthday,omitempty"`
	CreateTime    int32  `json:"create_time,omitempty"`
	Combat        int32  `json:"combat,omitempty"`
}

// WorldBossHistoryRankRow 是往期总力榜的单条玩家排行快照。
type WorldBossHistoryRankRow struct {
	UID                int32               `json:"uid"`
	Score              int32               `json:"score"`
	PlayerCardSnapshot WorldBossPlayerCard `json:"player_card"`
	Team               []*WorldBossAG      `json:"team,omitempty"`
}

// WorldBossHistoryPeriod 是单个总力周期（周/Boss/赛季）的全局归档排行榜快照。
type WorldBossHistoryPeriod struct {
	SeasonID   int32                      `json:"season_id"`
	BossID     int32                      `json:"boss_id"`
	WeekStart  int32                      `json:"week_start"`
	ArchivedAt int64                      `json:"archived_at"`
	MaxHitRows []*WorldBossHistoryRankRow `json:"max_hit_rows,omitempty"`
	WeekRows   []*WorldBossHistoryRankRow `json:"week_rows,omitempty"`
	SeasonRows []*WorldBossHistoryRankRow `json:"season_rows,omitempty"`
}

// WorldBossLinkViewRecord 是全服当期总力最强一击登顶播报序列（对应 220007 linkView）。
type WorldBossLinkViewRecord struct {
	SeasonID       int32   `json:"season_id"`
	BossID         int32   `json:"boss_id"`
	WeekStart      int32   `json:"week_start"`
	FirstList      []int32 `json:"first_list,omitempty"`
	LastLeaderUID  int32   `json:"last_leader_uid,omitempty"`
	LastLeaderName string  `json:"last_leader_name,omitempty"`
	FailName       string  `json:"fail_name,omitempty"`
}

// ---------------------------------------------------------------------------
// M25 RTA
// ---------------------------------------------------------------------------

// RTAState 是玩家 RTA 存档（本地会话：无真实对手时以自身影子匹配，
// 具体标注见 handler/combat_rta.go）。
type RTAState struct {
	SeasonID       int32 `json:"season_id"`
	Score          int32 `json:"score"`
	Rank           int32 `json:"rank"`
	RepeatedWinNum int32 `json:"repeated_win_num"`
	WinNum         int32 `json:"win_num"`
	LoseNum        int32 `json:"lose_num"`
	DrawNum        int32 `json:"draw_num"`
	PlacementNum   int32 `json:"placement_num"`
	PlacementAll   int32 `json:"placement_all"`
	LastBattleTime int32 `json:"last_battle_time"`
	// t82：房间级结算账本（以 roomId 为 key）。同一房间重复 6001/重连/并发只结算一次；
	// 新房独立结算；Save/NewStore.Load 必须保留。
	LastBattleRoomID int64   `json:"last_battle_room_id,omitempty"`
	LastBattleWin    int32   `json:"last_battle_win,omitempty"`
	InRoom           bool    `json:"in_room"`
	RoomID           int64   `json:"room_id,omitempty"`
	BanList          []int32 `json:"ban_list,omitempty"`
	// IntDatas 是 300019/300020 的 repeated int32 原样快照（客户端偏好位）。
	IntDatas []int32 `json:"int_datas,omitempty"`

	// ---- 房间/选人会话态（300001~300018）----
	// RoomStatus 与 RTAClientStatus.ServerStatus 同构：0 ENTER、1 BAN_1、
	// 2~11 PICK_1~PICK_10、12 BAN_2、13 TRIM、14 START、15 MAIN、16 END。
	// 客户端 S1EnterMain~S6StartBattle 全部按该值分支，故它是流程的唯一真源。
	RoomStatus int32 `json:"room_status,omitempty"`
	// SelfPicks 是本人已提交的选人快照（RTAPick 与 PICKAGINFO 字段一一对应）。
	SelfPicks []RTAPick `json:"self_picks,omitempty"`
	// SelfBans 是二阶段禁用（RTABan.agId）累积的数值。
	SelfBans []int32 `json:"self_bans,omitempty"`
	// BattleOrder 是 TRIM 阶段提交的出战顺序（RTAChangePosition 的 agId 序列）。
	BattleOrder []int32 `json:"battle_order,omitempty"`
	// QueueAt 是进入匹配队列的 unix 秒，0 表示不在队列。
	QueueAt int32 `json:"queue_at,omitempty"`
	// Opponent 是对手快照；UID==0 表示尚未配对（匹配中）。
	Opponent RTAOpponent `json:"opponent,omitempty"`
	// BotActive 标记对手由服务端代为操作（本地影子），用于无第二台客户端时走完流程。
	BotActive bool `json:"bot_active,omitempty"`
	// Platform 是 RTALogin.server 的平台串（客户端把它当分区标识，300016 的 side 也用它）。
	Platform string `json:"platform,omitempty"`
	// RecentBan 记录最近预禁的战姬表 ID（最近 4 个，对应 RealtimearenasettingData_Xls.recentlyUsed）。
	RecentBan []int32 `json:"recent_ban,omitempty"`
	// BattleLogs 记录最近 50 场真实 RTA 对战历史（对应 RealtimearenasettingData_Xls.battleLogNum）。
	BattleLogs []RTABattleLogRecord `json:"battle_logs,omitempty"`
}

// RTABattlePlayerSnap 对应 PLAYERLOGINFO 的存档快照。
type RTABattlePlayerSnap struct {
	Server       string `json:"server,omitempty"`
	Name         string `json:"name,omitempty"`
	GuildName    string `json:"guild_name,omitempty"`
	Head         int32  `json:"head,omitempty"`
	Icon         int32  `json:"icon,omitempty"`
	UID          int32  `json:"uid,omitempty"`
	Rank         int32  `json:"rank,omitempty"`
	Score        int32  `json:"score,omitempty"`
	PlacementNum int32  `json:"placement_num,omitempty"`
}

// RTABattleLogRecord 对应 RTABattleLog 的存档记录。
type RTABattleLogRecord struct {
	RoomID       int64               `json:"room_id,omitempty"`
	EnemyInfo    RTABattlePlayerSnap `json:"enemy_info"`
	IsWin        int32               `json:"is_win"` // 1胜 2负 0平
	IsFirstPick  bool                `json:"is_first_pick"`
	MyTeam       []RTAPick           `json:"my_team,omitempty"`
	EnemyTeam    []RTAPick           `json:"enemy_team,omitempty"`
	MyBan        []int32             `json:"my_ban,omitempty"`
	EnemyBan     []int32             `json:"enemy_ban,omitempty"`
	BattleTime   int32               `json:"battle_time"`
	ScoreDelta   int32               `json:"score"`
	PlacementNum int32               `json:"placement_num"`
}

// RTAPick 是 PICKAGINFO 的存档镜像（RTA 选人阶段提交的战姬快照）。
// 字段号见 client_dump/protos/RTA.proto:98。
type RTAPick struct {
	ID         int32 `json:"id"`
	TableID    int32 `json:"table_id"`
	Level      int32 `json:"level"`
	Star       int32 `json:"star"`
	Tech       int32 `json:"tech"`
	ExclWeapon int32 `json:"excl_weapon"`
	Rank       int32 `json:"rank"`
	IsBan      bool  `json:"is_ban,omitempty"`
	FashionID  int32 `json:"fashion_id,omitempty"`
}

// RTAOpponent 是对手的最小快照：足以还原 RTAPLAYER 与 PLAYERLOGINFO。
type RTAOpponent struct {
	UID          int32     `json:"uid"`
	Server       string    `json:"server,omitempty"`
	Name         string    `json:"name,omitempty"`
	Head         int32     `json:"head,omitempty"`
	Icon         int32     `json:"icon,omitempty"`
	Rank         int32     `json:"rank,omitempty"`
	Score        int32     `json:"score,omitempty"`
	PlacementNum int32     `json:"placement_num,omitempty"`
	Picks        []RTAPick `json:"picks,omitempty"`
	Bans         []int32   `json:"bans,omitempty"`
	// Pool 是影子对手的候选战姬池（建房间时从玩家真实机库快照，只读不改），
	// 保证同一房间内对手每次代选的候选集合稳定、可重放。
	Pool []RTAPick `json:"pool,omitempty"`
}

// ---------------------------------------------------------------------------
// M28 肉鸽
// ---------------------------------------------------------------------------

// RogueAGHP 是肉鸽出战战姬的当前血量（对应 AGBEAN，HP 取 0..100 整数百分比）。
type RogueAGHP struct {
	AgID int32 `json:"ag_id"`
	HP   int32 `json:"hp"`
}

// RogueBlessBeanState 对应 proto BLESS。
type RogueBlessBeanState struct {
	ID   int32 `json:"id"`
	Type int32 `json:"type"`
}

// RogueEventParamState 对应 proto EVENTPARAM（重登后仍保留候选列表）。
type RogueEventParamState struct {
	EventID        int32                  `json:"event_id"`
	ParamList      []int32                `json:"param_list,omitempty"`
	ParamBlessList []*RogueBlessBeanState `json:"param_bless_list,omitempty"`
}

// RogueBranchState 对应 proto BRANCHEVENT。
type RogueBranchState struct {
	BranchID      int32                   `json:"branch_id"`
	GroupEventID  int32                   `json:"group_event_id,omitempty"`
	GroupParams   []*RogueEventParamState `json:"group_params,omitempty"`
	FinishGroup   []int32                 `json:"finish_group,omitempty"`
	BranchIsValid bool                    `json:"branch_is_valid"`
}

// RogueNodeState 对应 proto NODE（完整保存运行期事件状态）。
type RogueNodeState struct {
	ID                int32                   `json:"id"`
	NodeEventID       int32                   `json:"node_event_id,omitempty"`
	GroupEventID      int32                   `json:"group_event_id,omitempty"`
	GroupParams       []*RogueEventParamState `json:"group_params,omitempty"`
	FinishGroup       []int32                 `json:"finish_group,omitempty"`
	BranchID          int32                   `json:"branch_id,omitempty"`
	BranchEvents      []*RogueBranchState     `json:"branch_events,omitempty"`
	FinishBranch      []int32                 `json:"finish_branch,omitempty"`
	GroupEventIsValid bool                    `json:"group_event_is_valid,omitempty"`
	InRecoverStore    bool                    `json:"in_recover_store,omitempty"`
}

// RogueBattleOutcome 保存 6021 写入、供 350012 消费的真实战果与残血。
type RogueBattleOutcome struct {
	EventID  int32                `json:"event_id"`
	BattleID int32                `json:"battle_id"`
	IsWin    bool                 `json:"is_win"`
	Ags      []*RogueAGHP         `json:"ags,omitempty"`
	Damage   []BattleDamageRecord `json:"damage,omitempty"`
}

// RogueState 是玩家肉鸽存档。
type RogueState struct {
	CurChapterID int32 `json:"cur_chapter_id"`
	CurSectionID int32 `json:"cur_section_id"`
	CurNodeID    int32 `json:"cur_node_id,omitempty"`
	// ChapterStatus key=chapterId，value=状态位（0=未开，1=进行中，2=已通关）。
	ChapterStatus map[int32]int32 `json:"chapter_status,omitempty"`
	// RunSectionIDs 本次探索生成的有序小节列表（含 sectionPct<100 的随机隐藏节）。
	RunSectionIDs []int32 `json:"run_section_ids,omitempty"`
	// SectionNodes key=sectionId，value=该节展开后的节点 id 列表。
	SectionNodes map[int32][]int32 `json:"section_nodes,omitempty"`
	// CurNode 当前正在执行的节点详细状态（含分支/候选/已完成事件）。
	CurNode       *RogueNodeState `json:"cur_node,omitempty"`
	FinishedNodes []int32         `json:"finished_nodes,omitempty"`
	WinSections   []int32         `json:"win_sections,omitempty"`
	// WinSectionNodes key=sectionId，value=该节实际选中的节点 id（350000/350001 已通小节回填 curNode）。
	// 老存档缺该字段时由 FinishedNodes ∩ SectionNodes[sectionId] 无损推导。
	WinSectionNodes map[int32]int32 `json:"win_section_nodes,omitempty"`
	RoguePoints     int32           `json:"rogue_points"`
	RunPoints       int32           `json:"run_points,omitempty"`
	// Buffs / Cores / HandBooks 为图鉴永久解锁记录；BlessList / RunCores 为当前局内持有。
	Buffs     []int32 `json:"buffs,omitempty"`
	Cores     []int32 `json:"cores,omitempty"`
	HandBooks []int32 `json:"hand_books,omitempty"`
	BlessList []int32 `json:"bless_list,omitempty"`
	RunCores  []int32 `json:"run_cores,omitempty"`
	// BlessTypes key=blessId，value=当前强化形态（0=基础, 1/2/3=强化分支）。
	BlessTypes              map[int32]int32 `json:"bless_types,omitempty"`
	SupportAgs              []int32         `json:"support_ags,omitempty"`
	SupportID               int32           `json:"support_id,omitempty"`
	IsSetSupportAG          bool            `json:"is_set_support_ag,omitempty"`
	SupportAGPendingUpgrade bool            `json:"support_ag_pending_upgrade,omitempty"`
	SupportUpgradeIDs       []int32         `json:"support_upgrade_ids,omitempty"`
	UpgradedSupportGroups   []int32         `json:"upgraded_support_groups,omitempty"`
	Auto                    bool            `json:"auto,omitempty"`
	Ags                     []*RogueAGHP    `json:"ags,omitempty"`
	RecoverStore            []*RogueAGHP    `json:"recover_store,omitempty"`
	// ClaimedPoint 已领取的积分档 id；ClaimedHandBook 已领取的图鉴档 id。
	ClaimedPoint      []int32             `json:"claimed_point,omitempty"`
	ClaimedHandBook   []int32             `json:"claimed_hand_book,omitempty"`
	RefreshTime       int32               `json:"refresh_time,omitempty"`
	WeeklyInitialized bool                `json:"weekly_initialized,omitempty"`
	MultiRewardTimes  int32               `json:"multi_reward_times,omitempty"`
	CD                int32               `json:"cd,omitempty"`
	PendingBattle     *RogueBattleOutcome `json:"pending_battle,omitempty"`
}
