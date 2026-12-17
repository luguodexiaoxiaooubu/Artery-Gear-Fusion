package model

// 公会域（M17 公会 / M18 公会Boss / M22 公会战）持久化模型（t5）。
//
// 设计：
//   - 单进程内存权威 + SQLite 域表持久化（storage 域 "guilds" / "player_guild"）。
//   - 多人兼容语义：同一公会的任何读改写都在 Store 写锁内完成（storage.GuildTx），
//     等价官方「公会单点权威」；多客户端并发时按到达序串行应用，不做乐观锁。
//   - 结构体全部是纯数据（无 mutex、无对 live 对象的别名）：快照层用 JSON 往返
//     做深拷贝（storage/snapshot.go buildSnapshotRLocked），任何内嵌锁都会破坏它。
//   - 配表缺口（实测 server/config 无任何 guild 表）：
//     公会等级经验 UpLevelExp、人数上限 MaxNum、Boss 关卡表 id、GVG 赛季窗口
//     均采用「最小可运行兼容值」并就地标注 MIN-COMPAT；奖励道具不伪造，
//     官方 GuildSign_Xls/GuildTask_Xls 未载入时奖励列表按空返回（状态照实推进）。

// GuildMember 是 GUILDPLAYER（Guild.proto:1-30）的持久化形态。
type GuildMember struct {
	UID     int32 `json:"uid"`
	GuildID int32 `json:"guild_id"`
	// PermissionLevel 0=普通成员 1=会长 2=副会长（官方 17006 只区分 0/1/2）。
	PermissionLevel  int32   `json:"permission_level"`
	Exp              int64   `json:"exp"`          // 个人公会贡献经验（GUILDPLAYER.exp:5）
	StatusGuild      int32   `json:"status_guild"` // 0=正常（语义未确证，恒 0）
	CbVal            int64   `json:"cb_val"`       // 当日建设值
	TotalCbVal       int64   `json:"total_cb_val"`
	CbRefreshTime    int64   `json:"cb_refresh_time"`
	BuildIDs         []int32 `json:"build_ids"` // 当日已建设建筑 id（GuildBuildRepeat 防重）
	BuildRefreshTime int32   `json:"build_refresh_time"`
	NowSupportNum    int32   `json:"now_support_num"`
	MaxSupportNum    int32   `json:"max_support_num"`
	TodaySupportInit int32   `json:"today_support_init"`
	CdTime           int64   `json:"cd_time"` // 退会冷却截止 Unix 秒（GUILDPLAYER.cdTime:4）
	JoinTime         int64   `json:"join_time"`
	// SignDay 上次签到日键（yyyymmdd），SignDays 累计签到天数（GUILDINFO.signNum 口径）。
	SignDay  int32 `json:"sign_day"`
	SignDays int32 `json:"sign_days"`
	// W4-2：当日已领过的公会签到达成度梯级（GuildsigninData.id，1..6），按 SignTierDay 跨天清空。
	SignTierDay      int32   `json:"sign_tier_day,omitempty"`
	SignClaimedTiers []int32 `json:"sign_claimed_tiers,omitempty"`
}

// GuildApply 是一条入会申请（17009 申请 → 17013 列表 / 17014 通过 / 17015 拒绝）。
type GuildApply struct {
	UID     int32 `json:"uid"`
	GuildID int32 `json:"guild_id"`
	Time    int64 `json:"time"`
}

// GuildTaskState 是 GUILDTASKINFO（公会任务：17028/17034/17029）的持久化形态。
type GuildTaskState struct {
	TaskID      int32          `json:"task_id"`
	State       int32          `json:"state"` // 0=进行中 1=可领取 2=已领取（兼容旧存档）
	CurSchedule int32          `json:"cur_schedule"`
	MaxSchedule int32          `json:"max_schedule"`
	RefreshTime int64          `json:"refresh_time"`
	ClaimedBy   map[int32]bool `json:"claimed_by,omitempty"` // 按成员 uid 隔离本周领奖状态
}

// GuildSupportState 是 GUILDSUPPORTINFO（公会助战：17023/17024/17030）的持久化形态。
type GuildSupportState struct {
	ItemID           int32          `json:"item_id"` // 助战战姬/道具 id（客户端 17030 传入并回显）
	SupportNum       int32          `json:"support_num"`
	SingleSupportNum int32          `json:"single_support_num"`
	SupportMaxNum    int32          `json:"support_max_num"`
	State            int32          `json:"state"`
	ReceivedNum      int32          `json:"received_num"`
	ExclID           int32          `json:"excl_id"`
	RefreshTime      int64          `json:"refresh_time"`
	RequesterUID     int32          `json:"requester_uid,omitempty"`
	Supporters       map[int32]bool `json:"supporters,omitempty"` // 本日已对该请求捐献的成员 uid
}

// GuildBossEntry 是 GUILDBOSSINFO（GuildBoss.proto:13-22）的持久化形态。
type GuildBossEntry struct {
	TableID int32 `json:"table_id"`
	IsLock  bool  `json:"is_lock"`
	// IsComplete 表示该难度已被击破；RemainHP 在 HPScale>=2 时是千分比 0..1000。
	IsComplete      bool    `json:"is_complete"`
	RemainHP        int64   `json:"remain_hp"`
	RemainTime      int64   `json:"remain_time"`
	LockAG          []int32 `json:"lock_ag"`
	LockEquip       []int32 `json:"lock_equip"`
	PursuitActive   bool    `json:"pursuit_active,omitempty"`
	PursuitExpireAt int64   `json:"pursuit_expire_at,omitempty"`
}

// GuildBossTaskState 是 GUILDBOSSTASKINFO（GuildBoss.proto:35-41）的持久化形态。
type GuildBossTaskState struct {
	TaskID          int32 `json:"task_id"`
	State           int32 `json:"state"` // 0=undone 1=available 2=received
	CurSchedule     int32 `json:"cur_schedule"`
	MaxSchedule     int32 `json:"max_schedule"`
	FirstKillPlayer int32 `json:"first_kill_player"`
}

// GuildBossLogEntry 是 GUILDBOSSLOG（GuildBoss.proto:27-32）的持久化形态。
type GuildBossLogEntry struct {
	UserName string `json:"user_name"`
	BossID   int32  `json:"boss_id"`
	First    bool   `json:"first"`
	KillTime int64  `json:"kill_time"`
}

// GuildBossPlayerProgress 是单个指挥官在同盟推演（M18）中的个人挑战进度。
type GuildBossPlayerProgress struct {
	UID         int32                     `json:"uid"`
	FreeCount   int32                     `json:"free_count"`
	RefreshTime int64                     `json:"refresh_time"`
	PayCount    int32                     `json:"pay_count"`
	BuyCount    int32                     `json:"buy_count"`
	Bosses      map[int32]*GuildBossEntry `json:"bosses"`
	Hurt        int64                     `json:"hurt"`
	RemainHP    int64                     `json:"remain_hp"`
	SettleAt    int64                     `json:"settle_at"`
	StageSetID  int32                     `json:"stage_set_id,omitempty"`
	HPScale     int32                     `json:"hp_scale,omitempty"`
}

// GuildBossState 是公会 Boss 活动（M18 20000-20007）的持久化状态。
type GuildBossState struct {
	ActivityID  int32                         `json:"activity_id"`
	FreeCount   int32                         `json:"free_count"`
	RefreshTime int64                         `json:"refresh_time"`
	PayCount    int32                         `json:"pay_count"`
	BuyCount    int32                         `json:"buy_count"`
	EndTime     int64                         `json:"end_time"`
	Bosses      map[int32]*GuildBossEntry     `json:"bosses"`
	Tasks       map[int32]*GuildBossTaskState `json:"tasks"`
	Logs        []*GuildBossLogEntry          `json:"logs"`
	// Hurt 是本次活动累计伤害（20007 hurt 回显）；RemainHP 是全场剩余血量。
	Hurt     int64 `json:"hurt"`
	RemainHP int64 `json:"remain_hp"`
	SettleAt int64 `json:"settle_at"`

	// StageSetID 是本代 GuildBossSection.ActivityID（当前为 600，关卡 241..244）。
	// 旧存档没有该字段（零值），由 ensureBoss 一次性迁移到当前代。
	StageSetID int32 `json:"stage_set_id,omitempty"`
	// HPScale 是内部血量口径版本：0/1=旧绝对值（1,000,000），2=千分比（0..1000）。
	// 迁移完成后恒为 2；20000/20007 对外统一换算为 0..100 百分比。
	HPScale int32 `json:"hp_scale,omitempty"`
	// PlayerProgress 按指挥官 uid 隔离 Boss 血量/次数/解锁/追击状态（Help_content_101203 page1 desc3）；
	// Tasks 与 Logs 仍由全同盟共享（同盟战况 desc2）。
	PlayerProgress map[int32]*GuildBossPlayerProgress `json:"player_progress,omitempty"`
	// LegacyMigrated 标记老存档顶级共享字段（Bosses/FreeCount 等）是否已一次性迁移完毕。
	LegacyMigrated bool `json:"legacy_migrated,omitempty"`
}

// GuildGvgSquad 是公会战进攻/防守阵容（230008 写入，230007/230017 回显）。
//
// 玩家防守阵容的 Set1/Set2 存客户端原始 ARMORGIRLFORMATION 线载荷（base64 落 JSON）：
// 服务端只做「配置归属 + 占用校验」，不解释战姬明细，因此回显字节与客户端
// 提交完全一致——这是最小可运行兼容实现，官方阵容校验规则未确证。
//
// 模拟敌方守军（solo 模式）的 Set1/Set2 则存 GVGARMORGIRLINFO 线载荷，
// 供 230012 按客户端契约直接回显；ShadowRobotIDs 记录每站位对应的
// ArenamaderobotData 行 id，6013 据此重建完整战斗属性（等级/星级/觉醒/军衔）。
type GuildGvgSquad struct {
	UID      int32    `json:"uid"`
	Position int32    `json:"position"`
	Set1     [][]byte `json:"set1"`
	Set2     [][]byte `json:"set2"`
	UpdateAt int64    `json:"update_at"`
	// ShadowRobotIDs 仅模拟敌方守军使用：pos(1..8) -> ArenamaderobotData.id。
	// omitempty 保证玩家阵容与老存档零值无损。
	ShadowRobotIDs map[int32]int32 `json:"shadow_robot_ids,omitempty"`
}

// GuildGvgShadowGuild 是单人/小服模式合成的模拟敌方公会（GUILDGVGINFO 的可变子集）。
//
// Badge/Border 必须取本服 GuildiconData 真实存在的 id（10000..10007 /
// 12000..12007），否则客户端 GuildiconData_Xls.GetExcelData 返回 nil 后崩。
type GuildGvgShadowGuild struct {
	ID      int32  `json:"id,omitempty"`
	Name    string `json:"name,omitempty"`
	Badge   int32  `json:"badge,omitempty"`
	Border  int32  `json:"border,omitempty"`
	Level   int32  `json:"level,omitempty"`
	Faction int32  `json:"faction,omitempty"`
	Policy  string `json:"policy,omitempty"`
}

// GuildGvgPendingAttack 是 230020 提交的进攻意图。
//
// 它是「客户端选定出战编队 -> 6001 定格编队 -> 230030 结算」这条链路的
// 唯一权威来源：6001 只认这里的 ArmorGirlSet1（绝不回退默认编队），
// 230030 只认 TargetUID/FleetPos，避免跨局误判。
type GuildGvgPendingAttack struct {
	AttackerUID   int32    `json:"attacker_uid,omitempty"`
	TargetUID     int32    `json:"target_uid,omitempty"`
	FleetPos      int32    `json:"fleet_pos,omitempty"`
	Round         int32    `json:"round,omitempty"`
	ArmorGirlSet1 [][]byte `json:"armor_girl_set1,omitempty"` // 原始 ARMORGIRLFORMATION（position 1..8）
	CreatedAt     int64    `json:"created_at,omitempty"`
	ExpireAt      int64    `json:"expire_at,omitempty"`
}

// GvgBattleResult 是 6019 收口时记录的「本场 GVG 真实战斗结果」，供 230030
// 精确读取。230030 走 HTTP 网关，拿不到 TCP 连接态，因此结果必须落在
// store 的进程内槽位（不持久化，重启后退化为保守失败口径）。
type GvgBattleResult struct {
	Win        bool  `json:"win,omitempty"`
	Draw       bool  `json:"draw,omitempty"`
	TwoWave    bool  `json:"two_wave,omitempty"`
	Win1       bool  `json:"win1,omitempty"`
	Win2       bool  `json:"win2,omitempty"`
	BattleID   int32 `json:"battle_id,omitempty"`
	Wave       int32 `json:"wave,omitempty"`
	Team1Alive bool  `json:"team1_alive,omitempty"`
	Team2Alive bool  `json:"team2_alive,omitempty"`
	At         int64 `json:"at,omitempty"`
	// PlaySessionID 绑定本场 6019 所属的游玩实例（230020 铸造的 BattleSession）。
	// 230030 结算前必须与本次认领的会话比对：不匹配即为跨局残留，整条丢弃。
	// omitempty 保证老存档/旧夹具（空值）按兼容口径放行。
	PlaySessionID string `json:"play_session_id,omitempty"`
}

// SquadSlotRef 是「站位 -> 玩家存档战姬 GUID」的出战引用（GVG 固定编队用）。
type SquadSlotRef struct {
	Position int32
	GUID     int32
}

// GuildGvgBattleship 是舰队（230004 写入，230005 回显）的持久化形态。
type GuildGvgBattleship struct {
	Position    int32  `json:"position"`
	Blood       int32  `json:"blood"`
	UID         int32  `json:"uid"`
	AttackedNum int32  `json:"attacked_num"`
	Raw         []byte `json:"raw"` // 客户端原始 GUILDGVGBATTLESHIPINFO
}

// GuildGvgBattleLog 是 GUILDGVGBATTLELOG（230014 战斗记录）。
type GuildGvgBattleLog struct {
	WinType  int32  `json:"win_type"`
	SeasonID int32  `json:"season_id"`
	Rounds   int32  `json:"rounds"`
	Guild1   string `json:"guild1"`
	Guild2   string `json:"guild2"`
	Time     int64  `json:"time"`
	// Batch 6B Wave2：230010 战况页需要的两场比分与攻守标记。
	Battle1        int32 `json:"battle1,omitempty"`
	Battle2        int32 `json:"battle2,omitempty"`
	AttackOrDefend int32 `json:"attack_or_defend,omitempty"`
	MyUID          int32 `json:"my_uid,omitempty"`
	EnemyUID       int32 `json:"enemy_uid,omitempty"`
}

// GuildGvgState 是公会战（M22）的持久化状态。
//
// MIN-COMPAT：官方 GVG 配表（赛季 id/时段/对局匹配）未载入，赛季 id 由
// 30 天周期推导（见 handler/guild_gvg.go 的 gvgSeasonID），状态机按
// 「开赛日 0-1 天 WarmUp → 2 天 Ready → 3-5 天 Battle → 6 天 Match → 休息」推进，
// 单机无对手公会时 enemyInfo/bye 走「轮空」语义（bye=true）。
type GuildGvgState struct {
	SeasonID     int32                         `json:"season_id"`
	Faction      int32                         `json:"faction"`
	Policy       string                        `json:"policy"` // GUILDGVGINFO.policy:8 是 string（策略文本/枚举名）
	Score        int32                         `json:"score"`
	SeasonScore  int32                         `json:"season_score"`
	Rank         int32                         `json:"rank"`
	MyAttackNum  int32                         `json:"my_attack_num"`
	AttackMaxNum int32                         `json:"attack_max_num"`
	Squads       map[int32]*GuildGvgSquad      `json:"squads"`
	Battleships  map[int32]*GuildGvgBattleship `json:"battleships"`
	BattleLogs   []*GuildGvgBattleLog          `json:"battle_logs"`
	SettleAt     int64                         `json:"settle_at"`
	// Members 保存每名成员的防守位血量等可变状态（230009/230022 回显）。
	Members map[int32]*GuildGvgMemberStatus `json:"members"`

	// ---- Batch 6B Wave2：单人/小服模拟敌方公会（全部 omitempty） ----
	//
	// 老存档反序列化为零值；ensureGvg 在开关开启时惰性补齐。关闭开关只
	// 停止生成/使用影子数据，不清除已落盘字段（可无损回滚）。
	SoloMode     bool                          `json:"solo_mode,omitempty"`
	ShadowGuild  *GuildGvgShadowGuild          `json:"shadow_guild,omitempty"`
	ShadowFleets map[int32]*GuildGvgBattleship `json:"shadow_fleets,omitempty"`
	ShadowSquads map[int32]*GuildGvgSquad      `json:"shadow_squads,omitempty"`
	// PendingAttacks 按进攻者 uid 隔离 230020 进攻意图，避免多人同盟并发互踩。
	PendingAttacks map[int32]*GuildGvgPendingAttack `json:"pending_attacks,omitempty"`
	// PendingAttack 为老存档遗留单槽位字段，ensureGvg 幂等迁移进 PendingAttacks 后清空。
	PendingAttack *GuildGvgPendingAttack `json:"pending_attack,omitempty"`
	// MemberPendingRoundRewards / MemberRoundRewardDelivered* 按玩家 uid 隔离下一次
	// 230001 展示的轮次奖励弹窗（只做展示去重，真实入包已在 230030 完成）。
	MemberPendingRoundRewards       map[int32]int32 `json:"member_pending_round_rewards,omitempty"`
	MemberRoundRewardDelivered      map[int32]bool  `json:"member_round_reward_delivered,omitempty"`
	MemberRoundRewardDeliveredRound map[int32]int32 `json:"member_round_reward_delivered_round,omitempty"`
	// 以下三项为老存档遗留全公会单例字段，ensureGvg 幂等迁移至按人 map 后清空。
	PendingRoundReward        int32 `json:"pending_round_reward,omitempty"`
	RoundRewardDelivered      bool  `json:"round_reward_delivered,omitempty"`
	RoundRewardDeliveredRound int32 `json:"round_reward_delivered_round,omitempty"`
	// SoloRoundID 是影子舰队血量/进攻次数所归属的 GuildgvgroundsData 轮次 id。
	// 轮次切换时重置全员 Attacks 并回满 5 个据点（单人/多人同盟按轮重置）。
	SoloRoundID int32 `json:"solo_round_id,omitempty"`
}

// GuildGvgMemberStatus 是 GUILDGVGMEMBERBATTLESTATUSINFO（230009/230022）的可变部分。
type GuildGvgMemberStatus struct {
	UID        int32 `json:"uid"`
	Position   int32 `json:"position"`
	Blood      int32 `json:"blood"`
	DefendWin  int32 `json:"defend_win"`
	DefendLose int32 `json:"defend_lose"`
	DefendEven int32 `json:"defend_even"`
	AttackWin  int32 `json:"attack_win"`
	AttackLose int32 `json:"attack_lose"`
	AttackEven int32 `json:"attack_even"`
	Attacks    int32 `json:"attacks"`
}

// GuildRecord 是一个公会的全量持久化记录（GUILDINFO + 全部子域）。
type GuildRecord struct {
	ID           int32  `json:"id"`
	Name         string `json:"name"`
	Type         int32  `json:"type"` // 建会时的 type（0=自由加入 1=需审核，见 Create 参数）
	Badge        int32  `json:"badge"`
	Border       int32  `json:"border"`
	Level        int32  `json:"level"`
	Exp          int64  `json:"exp"`
	UpLevelExp   int64  `json:"up_level_exp"`
	MaxNum       int32  `json:"max_num"`
	Bulletin     string `json:"bulletin"`
	Introduction string `json:"introduction"`
	JoinLevel    int32  `json:"join_level"`
	JoinReview   int32  `json:"join_review"`
	PresidentUID int32  `json:"president_uid"`
	CreateTime   int64  `json:"create_time"`
	// 签到：SignRefreshTime 为当日刷新点（跨天重置 SignNum），SignNum 当日已签人数。
	SignRefreshTime  int64 `json:"sign_refresh_time"`
	SignNum          int32 `json:"sign_num"`
	YesterdaySignNum int32 `json:"yesterday_sign_num"`
	// 建设值（公会活跃）：CbVal 当日，TotalCbVal 累计，CbRefreshTime 当日刷新点。
	CbVal           int64                        `json:"cb_val"`
	TotalCbVal      int64                        `json:"total_cb_val"`
	CbRefreshTime   int64                        `json:"cb_refresh_time"`
	Members         map[int32]*GuildMember       `json:"members"`
	Applies         map[int32]*GuildApply        `json:"applies"`
	Invites         map[int32]int64              `json:"invites"` // uid -> 邀请时间（17019 发出）
	Tasks           map[int32]*GuildTaskState    `json:"tasks"`
	TaskRefreshTime int64                        `json:"task_refresh_time"`
	Supports        map[int32]*GuildSupportState `json:"supports"`
	Icons           map[int32]bool               `json:"icons"` // 已解锁公会头像
	Buffs           map[int32]int32              `json:"buffs,omitempty"`
	Boss            *GuildBossState              `json:"boss"`
	Gvg             *GuildGvgState               `json:"gvg"`
}

// MemberCount 返回当前成员数（GUILDINFO.nowNum）。
func (g *GuildRecord) MemberCount() int32 {
	if g == nil {
		return 0
	}
	return int32(len(g.Members))
}

// President 返回会长成员记录（GUILDINFO.president，required）。
func (g *GuildRecord) President() *GuildMember {
	if g == nil {
		return nil
	}
	if m, ok := g.Members[g.PresidentUID]; ok {
		return m
	}
	// 兜底：会长 uid 与成员表不一致时取任一成员，避免下发 required 空。
	for _, m := range g.Members {
		return m
	}
	return nil
}

// IsMember 报告 uid 是否为该公会成员。
func (g *GuildRecord) IsMember(uid int32) bool {
	if g == nil {
		return false
	}
	_, ok := g.Members[uid]
	return ok
}

// BossState 惰性创建并返回公会 Boss 状态。
func (g *GuildRecord) BossState() *GuildBossState {
	if g.Boss == nil {
		g.Boss = &GuildBossState{
			Bosses: map[int32]*GuildBossEntry{},
			Tasks:  map[int32]*GuildBossTaskState{},
		}
	}
	if g.Boss.Bosses == nil {
		g.Boss.Bosses = map[int32]*GuildBossEntry{}
	}
	if g.Boss.Tasks == nil {
		g.Boss.Tasks = map[int32]*GuildBossTaskState{}
	}
	return g.Boss
}

// GvgState 惰性创建并返回公会战状态。
func (g *GuildRecord) GvgState() *GuildGvgState {
	if g.Gvg == nil {
		g.Gvg = &GuildGvgState{
			Squads:      map[int32]*GuildGvgSquad{},
			Battleships: map[int32]*GuildGvgBattleship{},
			Members:     map[int32]*GuildGvgMemberStatus{},
		}
	}
	if g.Gvg.Squads == nil {
		g.Gvg.Squads = map[int32]*GuildGvgSquad{}
	}
	if g.Gvg.Battleships == nil {
		g.Gvg.Battleships = map[int32]*GuildGvgBattleship{}
	}
	if g.Gvg.Members == nil {
		g.Gvg.Members = map[int32]*GuildGvgMemberStatus{}
	}
	if g.Gvg.ShadowFleets == nil {
		g.Gvg.ShadowFleets = map[int32]*GuildGvgBattleship{}
	}
	if g.Gvg.ShadowSquads == nil {
		g.Gvg.ShadowSquads = map[int32]*GuildGvgSquad{}
	}
	if g.Gvg.PendingAttacks == nil {
		g.Gvg.PendingAttacks = map[int32]*GuildGvgPendingAttack{}
	}
	if g.Gvg.MemberPendingRoundRewards == nil {
		g.Gvg.MemberPendingRoundRewards = map[int32]int32{}
	}
	if g.Gvg.MemberRoundRewardDelivered == nil {
		g.Gvg.MemberRoundRewardDelivered = map[int32]bool{}
	}
	if g.Gvg.MemberRoundRewardDeliveredRound == nil {
		g.Gvg.MemberRoundRewardDeliveredRound = map[int32]int32{}
	}
	return g.Gvg
}

// SupportState 惰性创建并返回某成员的助战状态。
func (g *GuildRecord) SupportState(uid int32) *GuildSupportState {
	if g.Supports == nil {
		g.Supports = map[int32]*GuildSupportState{}
	}
	st, ok := g.Supports[uid]
	if !ok || st == nil {
		st = &GuildSupportState{SupportMaxNum: defaultGuildSupportMaxNum}
		g.Supports[uid] = st
	}
	if st.SupportMaxNum == 0 {
		st.SupportMaxNum = defaultGuildSupportMaxNum
	}
	return st
}

// defaultGuildSupportMaxNum 是每名成员每日可被支援次数的兼容值。
//
// MIN-COMPAT：官方 GuildSupport_Xls 未载入，取 5（客户端 GUILDSUPPORTINFO.supportMaxNum
// 仅用于进度条 x/y 展示，不参与服务端校验）。
const defaultGuildSupportMaxNum int32 = 5
