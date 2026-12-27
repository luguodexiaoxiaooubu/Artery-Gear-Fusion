package storage

import (
	"log"
	"os"
	"path/filepath"

	"server/config"
	"server/model"
)

// peekLoadedConfigForLoad returns the already-loaded ConfigManager without triggering
// lazy loading inside Store.mu. Swappable in tests to simulate pre-config cold Load().
var peekLoadedConfigForLoad = config.PeekLoadedConfigManager

// snapshotPathOverride lets tests isolate persistence from production data.
var snapshotPathOverride = ""

// snapshotPathDefault 是「进程级测试默认快照路径」：TestMain 在 m.Run() 前设置，
// 各用例用 SetSnapshotPathForTest("") 清理自己的 override 后会回落到这里，
// 而不是回落到 server/data/agf_save.json。
var snapshotPathDefault = ""

// SetSnapshotPathForTest redirects the snapshot file (test only).
// Actively closes pooled SQLite handles so Windows TempDir cleanup never hits sharing violations.
func SetSnapshotPathForTest(path string) {
	CloseAllSQLitePools()
	snapshotPathOverride = path
}

// SetSnapshotPathDefaultForTest 设置测试进程的默认快照路径（TestMain 专用）。
func SetSnapshotPathDefaultForTest(path string) {
	CloseAllSQLitePools()
	snapshotPathDefault = path
}

// SnapshotPathForTest 返回当前解析出的快照路径（守卫用例断言隔离生效）。
func SnapshotPathForTest() string {
	return snapshotFile()
}

// snapshotFile is the JSON persistence file for the in-memory store.
// It lets player accounts survive server restarts (previously every
// restart wiped all accounts, forcing re-registration on 5556).
func snapshotFile() string {
	if snapshotPathOverride != "" {
		return snapshotPathOverride
	}
	if snapshotPathDefault != "" {
		return snapshotPathDefault
	}
	cands := []string{
		"data/agf_save.json",
		"../data/agf_save.json",
		"../../data/agf_save.json",
		"server/data/agf_save.json",
	}
	for _, c := range cands {
		if abs, err := filepath.Abs(c); err == nil {
			if dir := filepath.Dir(abs); dir != "" {
				if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
					return abs
				}
			}
		}
	}
	return "agf_save.json"
}

// storeSnapshot is the serializable form of Store.
type storeSnapshot struct {
	Accounts         map[string]*model.Account    `json:"accounts"`
	Players          map[int32]*model.Player      `json:"players"`
	PlayerByAccount  map[string]int32             `json:"player_by_account"`
	PlayerByName     map[string]int32             `json:"player_by_name"`
	TokenToUID       map[string]int32             `json:"token_to_uid"`
	AccountTokens    map[string]string            `json:"account_tokens"`
	PlayerArmorGirls map[int32][]*model.ArmorGirl `json:"player_armor_girls"`
	// PlayerSupportGirls 是支援战姬库存（t3）：uid -> 已解锁支援战姬。
	// 与 PlayerArmorGirls（普通战姬）严格分离，id 语义为 SupportagData_Xls 主键。
	// 老快照无此键 => nil，冷启动兼容。
	PlayerSupportGirls map[int32][]*model.SupportGirl  `json:"player_support_girls"`
	PlayerFormations   map[int32][]*model.Formation    `json:"player_formations"`
	PlayerDIYGroups    map[int32][]*model.DIYGroup     `json:"player_diy_groups"`
	PowerBuyCounts     map[int32]map[int32]int32       `json:"power_buy_counts"`
	ClaimedExpTasks    map[int32]map[int32]bool        `json:"claimed_exp_tasks"`
	ClaimedExpScores   map[int32]map[int32]bool        `json:"claimed_exp_scores"`
	RedPointReads      map[int32]map[int32]int64       `json:"red_point_reads"`
	PlayerPveStates    map[int32]*model.PlayerPveState `json:"player_pve_states"`
	NextUID            int32                           `json:"next_uid"`
	NextAGUID          int32                           `json:"next_aguid"`
	NextTempUID        int32                           `json:"next_temp_uid"`
	// SuperCatBall 模块（CmdID 4055/4056/4057/4058）
	PlayerSuperCatBalls map[int32]map[int32]*model.SuperCatBall `json:"player_super_cat_balls"`
	// 专属武装拥有状态（CmdID 4043）。t62：老快照缺字段时为 nil，加载侧补空 map。
	PlayerArmorGirlWeapons     map[int32]map[int32]*model.ArmorGirlWeapon `json:"player_armor_girl_weapons"`
	NextSuperCatBallID         int32                                      `json:"next_super_cat_ball_id"`
	LastSuperCatBallUpdateTime int64                                      `json:"last_super_cat_ball_update_time"`
	LastArmorGirlUpdateTime    int64                                      `json:"last_armor_girl_update_time"`
	// RankSeedReset 是 Task-Fix-01 一次性存量迁移标记：true 表示历史种子值
	// rank==1 已归 0（见 storage/armorgirl_rank.go）。必须随快照/全局库持久化，
	// 否则每次冷启动都会重跑迁移、把玩家合法升到的 rank 1 抹掉。
	RankSeedReset bool `json:"rank_seed_reset_v1"`
	// StarterLockNormalized 是一次性初始战姬锁清洗标记：true 表示已完成历史
	// t61 种子默认锁清理，后续玩家主动锁定妮欧/布鲁不再被重置。
	StarterLockNormalized bool `json:"starter_lock_normalized_v1"`
	// SchemaVersion 是全局库一次性启动迁移的单调版本号（0 表示未执行过版本化迁移）。
	SchemaVersion int32 `json:"schema_version,omitempty"`
	// CmdID 4006 装备强化：以下字段老快照不存在时为零值，冷启动兼容。
	PlayerEquips        map[int32][]*model.PlayerEquip `json:"player_equips"`
	PlayerStones        map[int32]map[int32]int32      `json:"player_stones"`
	LastEquipUpdateTime int64                          `json:"last_equip_update_time"`
	// t24 P0 协议批：道具/任务/邮件/图鉴（老快照无这些键 → 零值兼容）
	PlayerItems        map[int32]map[int32]*model.PlayerItem          `json:"player_items"`
	PlayerTasks        map[int32]map[int32]*model.PlayerTaskProgress  `json:"player_tasks"`
	PlayerMails        map[int32][]*model.PlayerMail                  `json:"player_mails"`
	PlayerHandbook     map[int32]map[int32]*model.PlayerHandbookGroup `json:"player_handbook"`
	LastItemUpdateTime int64                                          `json:"last_item_update_time"`
	PlayerPurchases    map[int32]map[int32]map[int32]int32            `json:"player_purchases"`
	StoreRefreshes     map[int32]map[int32]int32                      `json:"store_refreshes"`
	// t80 抽卡族：老快照无此键 → 保持空 map（首次抽卡时惰性播种客户端默认）。
	PlayerGacha map[int32]map[int32]*GachaPoolState `json:"player_gacha"`
	// t91 编队族技能预设名：老快照无此键 → nil（首次 1008 时惰性建表；1006 默认返回 4 档空名）。
	PlayerAutoSkillNames map[int32]map[int32]map[int32]string `json:"player_auto_skill_names"`
	// 自动战斗账号级设置（目标策略/必杀限制/技能方案）：uid -> AutoBattleConfig。
	// 2026-11-04 从 data/autobattle_{target,boss_only,skill}.json 迁入；老快照无此键 -> nil（全部默认值）。
	PlayerAutoBattleConfigs map[int32]*AutoBattleConfig `json:"player_auto_battle_configs,omitempty"`
	// t99 好友域：四表（老快照无此键 → 空 map，冷启动兼容）。
	PlayerFriends map[int32]*FriendLists `json:"player_friends"`
	// t98 聊天域：世界频道历史（老快照无此键 → 空 map，冷启动兼容）。
	ChatHistory map[int32][]*model.ChatLogEntry `json:"chat_history"`
	// t101 家园族：uid -> HomeState（老快照无此键 → 空 map，冷启动兼容）。
	HomeStates map[int32]*HomeState `json:"home_states"`
	// t5 签到族：uid -> (signID*100+day) -> 记录（老快照无此键 → 空 map）。
	PlayerSigns map[int32]map[int32]*model.PlayerSignRecord `json:"player_signs"`
	// t13 声望族：uid -> itemID -> 累计声望与等级（老快照无此键 → 空 map）。
	PlayerPrestiges map[int32]map[int32]*model.PlayerPrestige `json:"player_prestiges"`
	// t74 通行证域（M15 15000s + M26 310000s）。老快照无此键 → 空 map。
	PassStates map[int32]*PassState `json:"pass_states,omitempty"`
	// t4 活动扩展域（M20 解谜 / M23 回归 / M24 全服Boss 等）。老快照无此键 → 空 map。
	ActivityExtClaims map[int32]*ActivityExtClaims `json:"activity_ext_claims,omitempty"`
	// t3 M08 九宫格任务：uid -> 已领任务/已领组数（老快照无此键 → 空 map）。
	NineTaskStates map[int32]*NineTaskState `json:"nine_task_states,omitempty"`
	// t3 M08 PVP 活动任务：uid -> 今日已领（老快照无此键 → 空 map）。
	ActivityPvpStates map[int32]*ActivityPvpState `json:"activity_pvp_states,omitempty"`
	// M04 图鉴社交族：uid -> 评论/点赞/图鉴展示位（老快照无此键 → 空 map）。
	AgSocialStates map[int32]*AgSocialState `json:"ag_social_states,omitempty"`
	// M03 商店族扩展：uid -> 槽位绑定/多日礼包/月卡/推送礼包（老快照无此键 → 空 map）。
	MallExtStates map[int32]*MallExtState `json:"mall_ext_states,omitempty"`
	// 一键穿戴预设（CmdID 4040/4041/4039）：uid -> 预设id -> 预设（老快照无此键 → nil，冷启动兼容）。
	PlayerEquipPreinstalls map[int32]map[int32]*model.EquipPreinstall `json:"player_equip_preinstalls"`
	// TaskCounters 是 t29 的任务事件计数器（uid -> counterKey -> 累计值）。
	// 它是任务进度的唯一权威事实源：进度由计数器按 funType 重算，
	// 因此这里丢一行就等于玩家丢一份历史进度。
	TaskCounters map[int32]map[string]int32 `json:"task_counters"`
	// t5 公会域：公会主记录（guildID -> 记录）与 uid->guildID 索引。
	// 都是共享域（跨账号），只进全局库、不进账号分片（见 shard.go buildGlobalSnapshot）。
	// 老快照无此键 → nil，冷启动兼容（表现为全部未入会）。
	Guilds      map[int32]*model.GuildRecord `json:"guilds"`
	PlayerGuild map[int32]int32              `json:"player_guild"`
	NextGuildID int32                        `json:"next_guild_id"`
	// t6 踢人/退会冷却：uid -> 冷却截止 Unix 秒。老快照无此键 → 空 map（无冷却）。
	GuildJoinCds map[int32]int64 `json:"guild_join_cds,omitempty"`
	// 6034 关卡最近真实通关推荐编队（按 sectionID 共享，只进全局库）。
	SectionRecommendTeams map[int32][]*model.RecommendTeamRecord `json:"section_recommend_teams,omitempty"`
	// M21 总力作战全局往期榜归档与 220007 登顶播报记录（只进全局库）。
	WorldBossHistory  []*model.WorldBossHistoryPeriod `json:"world_boss_history,omitempty"`
	WorldBossLinkView *model.WorldBossLinkViewRecord  `json:"world_boss_link_view,omitempty"`
}

// Save persists the store to disk (atomic write via temp + rename).
// Callers must NOT hold s.mu; Save takes RLock itself.
func (s *Store) Save() error {
	return s.saveToPath(snapshotFile())
}

func (s *Store) assembleGlobalOnlySnapshotRLocked() *storeSnapshot {
	return &storeSnapshot{
		Accounts:                   s.accounts,
		PlayerByAccount:            s.playerByAccount,
		PlayerByName:               s.playerByName,
		TokenToUID:                 s.tokenToUID,
		AccountTokens:              s.accountTokens,
		ChatHistory:                s.chatHistory,
		NextUID:                    s.loadNextUID(),
		NextAGUID:                  s.loadNextAGUID(),
		NextTempUID:                s.loadNextTempUID(),
		LastEquipUpdateTime:        s.equipUpdateTimeWatermark(),
		LastItemUpdateTime:         s.itemUpdateTimeWatermark(),
		NextSuperCatBallID:         s.loadNextSuperCatBallID(),
		LastSuperCatBallUpdateTime: s.superCatBallUpdateTimeWatermark(),
		LastArmorGirlUpdateTime:    s.armorGirlUpdateTimeWatermark(),
		RankSeedReset:              s.rankSeedReset,
		StarterLockNormalized:      s.starterLockNormalized,
		SchemaVersion:              s.schemaVersion,
		Guilds:                     s.guilds,
		PlayerGuild:                s.playerGuild,
		NextGuildID:                s.loadNextGuildID(),
		GuildJoinCds:               s.guildJoinCd,
		SectionRecommendTeams:      s.sectionRecommendTeams,
		WorldBossHistory:           s.snapshotWorldBossHistoryRLocked(),
		WorldBossLinkView:          s.snapshotWorldBossLinkViewRLocked(),
	}
}

// buildGlobalOnlyEncodedRLocked 在 RLock 下将全局库字段直接一次 JSON 序列化为
// 不可变 SQLite 行集合，彻底消除深拷贝往返（Marshal+Unmarshal+Marshal）。
func (s *Store) buildGlobalOnlyEncodedRLocked() (*encodedDBSnapshot, error) {
	return encodeSnapshotToDBRows(s.assembleGlobalOnlySnapshotRLocked(), true)
}

func stringSliceContains(xs []string, target string) bool {
	for _, x := range xs {
		if x == target {
			return true
		}
	}
	return false
}

// invalidateUIDIndex marks the O(1) per-UID reverse index cache dirty.
func (s *Store) invalidateUIDIndex() {
	s.uidIndexDirty.Store(true)
}

// isUIDIndexValidLocked verifies that the cached reverse index still matches live maps for uid.
// Caller must hold s.mu.RLock() (or Lock) and s.uidIndexMu.RLock() (or Lock).
func (s *Store) isUIDIndexValidLocked(uid int32) bool {
	if !s.uidIndexReady || s.uidIndexDirty.Load() {
		return false
	}
	if s.uidIndexAcctLen != len(s.playerByAccount) ||
		s.uidIndexNameLen != len(s.playerByName) ||
		s.uidIndexTokLen != len(s.tokenToUID) {
		return false
	}
	for _, acct := range s.uidToAccounts[uid] {
		if s.playerByAccount[acct] != uid {
			return false
		}
	}
	for _, name := range s.uidToNames[uid] {
		if s.playerByName[name] != uid {
			return false
		}
	}
	for _, tok := range s.uidToTokens[uid] {
		if s.tokenToUID[tok] != uid {
			return false
		}
	}
	if p := s.players[uid]; p != nil {
		if p.AccountID != "" && s.playerByAccount[p.AccountID] == uid && !stringSliceContains(s.uidToAccounts[uid], p.AccountID) {
			return false
		}
		if p.Name != "" && s.playerByName[p.Name] == uid && !stringSliceContains(s.uidToNames[uid], p.Name) {
			return false
		}
		if p.AccountID != "" {
			if tok := s.accountTokens[p.AccountID]; tok != "" && s.tokenToUID[tok] == uid && !stringSliceContains(s.uidToTokens[uid], tok) {
				return false
			}
		}
	}
	return true
}

// lookupUIDReverseIndexRLocked returns immutable slices of account IDs, player names, and
// session tokens owned by uid in O(1) amortized time, lazily rebuilding if global maps changed.
// Caller must hold s.mu.RLock() (or Lock).
func (s *Store) lookupUIDReverseIndexRLocked(uid int32) (accounts, names, tokens []string) {
	if !s.uidIndexDirty.Load() {
		s.uidIndexMu.RLock()
		if s.isUIDIndexValidLocked(uid) {
			accounts = s.uidToAccounts[uid]
			names = s.uidToNames[uid]
			tokens = s.uidToTokens[uid]
			s.uidIndexMu.RUnlock()
			return accounts, names, tokens
		}
		s.uidIndexMu.RUnlock()
	}

	s.uidIndexMu.Lock()
	if !s.isUIDIndexValidLocked(uid) {
		accts := make(map[int32][]string, len(s.playerByAccount))
		for acct, ownedUID := range s.playerByAccount {
			accts[ownedUID] = append(accts[ownedUID], acct)
		}
		nms := make(map[int32][]string, len(s.playerByName))
		for name, ownedUID := range s.playerByName {
			nms[ownedUID] = append(nms[ownedUID], name)
		}
		toks := make(map[int32][]string, len(s.tokenToUID))
		for tok, ownedUID := range s.tokenToUID {
			toks[ownedUID] = append(toks[ownedUID], tok)
		}
		s.uidToAccounts = accts
		s.uidToNames = nms
		s.uidToTokens = toks
		s.uidIndexAcctLen = len(s.playerByAccount)
		s.uidIndexNameLen = len(s.playerByName)
		s.uidIndexTokLen = len(s.tokenToUID)
		s.uidIndexReady = true
		s.uidIndexDirty.Store(false)
	}
	accounts = s.uidToAccounts[uid]
	names = s.uidToNames[uid]
	tokens = s.uidToTokens[uid]
	s.uidIndexMu.Unlock()
	return accounts, names, tokens
}

// assemblePlayerShardSnapshotRLocked 在 RLock 下装配单个 uid 的分片浅视图（零深拷贝、O(1) 反向索引）。
func (s *Store) assemblePlayerShardSnapshotRLocked(uid int32) (*storeSnapshot, bool) {
	if uid <= 0 {
		return &storeSnapshot{}, false
	}
	shard := &storeSnapshot{}
	hasData := false
	accts, names, toks := s.lookupUIDReverseIndexRLocked(uid)
	if len(accts) > 0 {
		shard.PlayerByAccount = make(map[string]int32, len(accts))
		for _, acct := range accts {
			shard.PlayerByAccount[acct] = uid
			if acc, ok := s.accounts[acct]; ok && acc != nil {
				if shard.Accounts == nil {
					shard.Accounts = make(map[string]*model.Account, len(accts))
				}
				shard.Accounts[acct] = acc
			}
			if tok, ok := s.accountTokens[acct]; ok {
				if shard.AccountTokens == nil {
					shard.AccountTokens = make(map[string]string, len(accts))
				}
				shard.AccountTokens[acct] = tok
			}
		}
	}
	if len(names) > 0 {
		shard.PlayerByName = make(map[string]int32, len(names))
		for _, name := range names {
			shard.PlayerByName[name] = uid
		}
	}
	if len(toks) > 0 {
		shard.TokenToUID = make(map[string]int32, len(toks))
		for _, tok := range toks {
			shard.TokenToUID[tok] = uid
		}
	}
	if v, ok := s.players[uid]; ok && v != nil {
		hasData = true
		shard.Players = map[int32]*model.Player{uid: v}
	}
	if v, ok := s.playerArmorGirls[uid]; ok {
		hasData = true
		shard.PlayerArmorGirls = map[int32][]*model.ArmorGirl{uid: v}
	}
	if v, ok := s.playerSupportGirls[uid]; ok {
		hasData = true
		shard.PlayerSupportGirls = map[int32][]*model.SupportGirl{uid: v}
	}
	if v, ok := s.playerFormations[uid]; ok {
		hasData = true
		shard.PlayerFormations = map[int32][]*model.Formation{uid: v}
	}
	if v, ok := s.playerDIYGroups[uid]; ok {
		hasData = true
		shard.PlayerDIYGroups = map[int32][]*model.DIYGroup{uid: v}
	}
	if v, ok := s.powerBuyCounts[uid]; ok {
		hasData = true
		shard.PowerBuyCounts = map[int32]map[int32]int32{uid: v}
	}
	if v, ok := s.claimedExpTasks[uid]; ok {
		hasData = true
		shard.ClaimedExpTasks = map[int32]map[int32]bool{uid: v}
	}
	if v, ok := s.claimedExpScores[uid]; ok {
		hasData = true
		shard.ClaimedExpScores = map[int32]map[int32]bool{uid: v}
	}
	if v, ok := s.redPointReads[uid]; ok {
		hasData = true
		shard.RedPointReads = map[int32]map[int32]int64{uid: v}
	}
	if v, ok := s.playerPveStates[uid]; ok && v != nil {
		hasData = true
		shard.PlayerPveStates = map[int32]*model.PlayerPveState{uid: v}
	}
	if v, ok := s.playerEquips[uid]; ok {
		hasData = true
		shard.PlayerEquips = map[int32][]*model.PlayerEquip{uid: v}
	}
	if v, ok := s.playerStones[uid]; ok {
		hasData = true
		shard.PlayerStones = map[int32]map[int32]int32{uid: v}
	}
	if v, ok := s.playerItems[uid]; ok {
		hasData = true
		shard.PlayerItems = map[int32]map[int32]*model.PlayerItem{uid: v}
	}
	if v, ok := s.playerTasks[uid]; ok {
		hasData = true
		shard.PlayerTasks = map[int32]map[int32]*model.PlayerTaskProgress{uid: v}
	}
	if v, ok := s.playerMails[uid]; ok {
		hasData = true
		shard.PlayerMails = map[int32][]*model.PlayerMail{uid: v}
	}
	if v, ok := s.playerHandbook[uid]; ok {
		hasData = true
		shard.PlayerHandbook = map[int32]map[int32]*model.PlayerHandbookGroup{uid: v}
	}
	if v, ok := s.playerPurchases[uid]; ok {
		hasData = true
		shard.PlayerPurchases = map[int32]map[int32]map[int32]int32{uid: v}
	}
	if v, ok := s.storeRefreshes[uid]; ok {
		hasData = true
		shard.StoreRefreshes = map[int32]map[int32]int32{uid: v}
	}
	if v, ok := s.playerGacha[uid]; ok {
		hasData = true
		shard.PlayerGacha = map[int32]map[int32]*GachaPoolState{uid: v}
	}
	if v, ok := s.playerAutoSkillNames[uid]; ok {
		hasData = true
		shard.PlayerAutoSkillNames = map[int32]map[int32]map[int32]string{uid: v}
	}
	if v, ok := s.playerFriends[uid]; ok && v != nil {
		hasData = true
		shard.PlayerFriends = map[int32]*FriendLists{uid: v}
	}
	if v, ok := s.homeStates[uid]; ok && v != nil {
		hasData = true
		shard.HomeStates = map[int32]*HomeState{uid: v}
	}
	if v, ok := s.playerSigns[uid]; ok {
		hasData = true
		shard.PlayerSigns = map[int32]map[int32]*model.PlayerSignRecord{uid: v}
	}
	if v, ok := s.playerPrestiges[uid]; ok {
		hasData = true
		shard.PlayerPrestiges = map[int32]map[int32]*model.PlayerPrestige{uid: v}
	}
	if v, ok := s.playerEquipPreinstalls[uid]; ok {
		hasData = true
		shard.PlayerEquipPreinstalls = map[int32]map[int32]*model.EquipPreinstall{uid: v}
	}
	if v, ok := s.passStates[uid]; ok && v != nil {
		hasData = true
		shard.PassStates = map[int32]*PassState{uid: v}
	}
	if v, ok := s.nineTaskStates[uid]; ok && v != nil {
		hasData = true
		shard.NineTaskStates = map[int32]*NineTaskState{uid: v}
	}
	if bucket := s.taskCounters[uid]; len(bucket) > 0 {
		hasData = true
		shard.TaskCounters = map[int32]map[string]int32{uid: bucket}
	}
	if v, ok := s.mallExtStates[uid]; ok && v != nil {
		hasData = true
		shard.MallExtStates = map[int32]*MallExtState{uid: v}
	}
	if v, ok := s.agSocialStates[uid]; ok && v != nil {
		hasData = true
		shard.AgSocialStates = map[int32]*AgSocialState{uid: v}
	}
	if v, ok := s.activityPvpStates[uid]; ok && v != nil {
		hasData = true
		shard.ActivityPvpStates = map[int32]*ActivityPvpState{uid: v}
	}
	if v, ok := s.activityExtClaims[uid]; ok && v != nil {
		hasData = true
		shard.ActivityExtClaims = map[int32]*ActivityExtClaims{uid: v}
	}
	if v, ok := s.playerSuperCatBalls[uid]; ok {
		hasData = true
		shard.PlayerSuperCatBalls = map[int32]map[int32]*model.SuperCatBall{uid: v}
	}
	if v, ok := s.playerArmorGirlWeapons[uid]; ok {
		hasData = true
		shard.PlayerArmorGirlWeapons = map[int32]map[int32]*model.ArmorGirlWeapon{uid: v}
	}
	if v, ok := s.playerAutoBattleConfigs[uid]; ok && v != nil {
		hasData = true
		shard.PlayerAutoBattleConfigs = map[int32]*AutoBattleConfig{uid: v}
	}
	if !hasData {
		return &storeSnapshot{}, false
	}
	return shard, true
}

// buildPlayerShardEncodedRLocked 在 RLock 下直接把单个 uid 的分片编码为不可变 SQLite 行与 SHA256 摘要，
// 消除 3x JSON 编解码（Marshal+Unmarshal+Marshal）；RUnlock 后可直接锁外落库。
func (s *Store) buildPlayerShardEncodedRLocked(uid int32) (*encodedDBSnapshot, bool, error) {
	shard, hasData := s.assemblePlayerShardSnapshotRLocked(uid)
	if !hasData {
		return nil, false, nil
	}
	enc, err := encodeSnapshotToDBRows(shard, false)
	if err != nil {
		return nil, false, err
	}
	return enc, true, nil
}

// buildAllEncodedRLocked 在 RLock 下把全量全局库与所有玩家分片一次性编码为不可变 SQLite 行集合，
// 供全量 Save / allShardsDirty 回退路径使用，避免 json.Marshal+Unmarshal 深拷贝全库。
func (s *Store) buildAllEncodedRLocked() (*encodedDBSnapshot, map[int32]*encodedDBSnapshot, []int32, error) {
	shallow := &storeSnapshot{
		Accounts:                   s.accounts,
		Players:                    s.players,
		PlayerByAccount:            s.playerByAccount,
		PlayerByName:               s.playerByName,
		TokenToUID:                 s.tokenToUID,
		AccountTokens:              s.accountTokens,
		PlayerArmorGirls:           s.playerArmorGirls,
		PlayerSupportGirls:         s.playerSupportGirls,
		PlayerFormations:           s.playerFormations,
		PlayerAutoSkillNames:       s.playerAutoSkillNames,
		PlayerDIYGroups:            s.playerDIYGroups,
		PowerBuyCounts:             s.powerBuyCounts,
		ClaimedExpTasks:            s.claimedExpTasks,
		ClaimedExpScores:           s.claimedExpScores,
		RedPointReads:              s.redPointReads,
		PlayerPveStates:            s.playerPveStates,
		PlayerEquips:               s.playerEquips,
		PlayerStones:               s.playerStones,
		PlayerItems:                s.playerItems,
		PlayerTasks:                s.playerTasks,
		PlayerMails:                s.playerMails,
		PlayerHandbook:             s.playerHandbook,
		PlayerPurchases:            s.playerPurchases,
		StoreRefreshes:             s.storeRefreshes,
		PlayerGacha:                s.playerGacha,
		PlayerFriends:              s.playerFriends,
		ChatHistory:                s.chatHistory,
		HomeStates:                 s.homeStates,
		PlayerSigns:                s.playerSigns,
		PlayerPrestiges:            s.playerPrestiges,
		PlayerEquipPreinstalls:     s.playerEquipPreinstalls,
		PassStates:                 s.passStates,
		NineTaskStates:             s.nineTaskStates,
		TaskCounters:               s.snapshotTaskCounters(),
		MallExtStates:              s.mallExtStates,
		AgSocialStates:             s.agSocialStates,
		ActivityPvpStates:          s.activityPvpStates,
		ActivityExtClaims:          s.activityExtClaims,
		PlayerSuperCatBalls:        s.playerSuperCatBalls,
		PlayerArmorGirlWeapons:     s.playerArmorGirlWeapons,
		PlayerAutoBattleConfigs:    s.playerAutoBattleConfigs,
		Guilds:                     s.guilds,
		PlayerGuild:                s.playerGuild,
		GuildJoinCds:               s.guildJoinCd,
		SectionRecommendTeams:      s.sectionRecommendTeams,
		WorldBossHistory:           s.snapshotWorldBossHistoryRLocked(),
		WorldBossLinkView:          s.snapshotWorldBossLinkViewRLocked(),
		NextUID:                    s.loadNextUID(),
		NextAGUID:                  s.loadNextAGUID(),
		NextTempUID:                s.loadNextTempUID(),
		LastEquipUpdateTime:        s.equipUpdateTimeWatermark(),
		LastItemUpdateTime:         s.itemUpdateTimeWatermark(),
		NextSuperCatBallID:         s.loadNextSuperCatBallID(),
		LastSuperCatBallUpdateTime: s.superCatBallUpdateTimeWatermark(),
		LastArmorGirlUpdateTime:    s.armorGirlUpdateTimeWatermark(),
		RankSeedReset:              s.rankSeedReset,
		StarterLockNormalized:      s.starterLockNormalized,
		SchemaVersion:              s.schemaVersion,
		NextGuildID:                s.loadNextGuildID(),
	}
	globalEnc, err := encodeSnapshotToDBRows(buildGlobalSnapshot(shallow), true)
	if err != nil {
		return nil, nil, nil, err
	}
	uidSet := collectSnapshotUIDs(shallow)
	uids := make([]int32, 0, len(uidSet))
	shardEncs := make(map[int32]*encodedDBSnapshot, len(uidSet))
	acctByUID, nameByUID, tokByUID := buildSnapshotReverseIndex(shallow)
	for uid := range uidSet {
		uids = append(uids, uid)
		enc, err := encodeSnapshotToDBRows(buildPlayerSnapshotWithIndex(shallow, uid, acctByUID[uid], nameByUID[uid], tokByUID[uid]), false)
		if err != nil {
			return nil, nil, nil, err
		}
		shardEncs[uid] = enc
	}
	return globalEnc, shardEncs, uids, nil
}

// saveToPath persists the current state to the SQLite file derived from path.
//
// 拆出来是为了让防抖 flush 写入「arm 定时器那一刻」定下的目标路径，而不是
// 触发时重新去读全局路径（语义与旧 JSON 实现一致）。
//
// Callers must NOT hold s.mu.
func (s *Store) saveToPath(path string) error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.mu.Lock()
	dirty := s.takeDirtyStateLocked()
	s.mu.Unlock()

	s.mu.RLock()
	// RLock 内一次编码为不可变 SQLite 行集合，RUnlock 后无共享指针竞争且零深拷贝往返。
	globalEnc, shardEncs, uids, err := s.buildAllEncodedRLocked()
	s.mu.RUnlock()
	if err != nil {
		s.mu.Lock()
		s.restoreDirtyStateLocked(dirty)
		s.mu.Unlock()
		return err
	}
	if err := saveAllEncodedShardedWithOptions(path, globalEnc, shardEncs, uids, true); err != nil {
		s.mu.Lock()
		s.restoreDirtyStateLocked(dirty)
		s.mu.Unlock()
		return err
	}
	return nil
}

// Load restores the store from the global SQLite file plus the per-uid shard files.
//
// 只认当前布局：全局库 dbPathFor(snapshotFile()) + agf_save.shards/<uid>.db。
// 不再读取任何旧格式（t2 前的 agf_save.json、旧账号名分片、autobattle_*.json）——
// 2026-11-04「全面换代」后旧档一律不兼容。
// 两者都没有数据时按全新启动处理（返回 nil，且不写空库）。
// Callers must NOT hold s.mu.
func (s *Store) Load() error {
	path := snapshotFile()
	snap, hasData, err := loadSnapshotFromDB(dbPathFor(path))
	if err != nil {
		return err
	}
	// 先在锁外把分片读出来，再一次性合并，避免持锁做 IO。
	shardSnaps := loadShardSnapshotsForPath(path)
	if !hasData && len(shardSnaps) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if hasData {
		s.applySnapshotLocked(snap)
	}
	for _, shard := range shardSnaps {
		s.mergeShardLocked(shard)
	}
	sources := make([]*storeSnapshot, 0, len(shardSnaps)+1)
	if hasData {
		sources = append(sources, snap)
	}
	sources = append(sources, shardSnaps...)
	watermarksChanged := s.normalizeIDWatermarksLocked(sources...)
	// 账号去渠道前缀幂等迁移（如 4_SakuraNight -> SakuraNight），在 token 清理前执行以保留在线会话。
	s.migrateStripAccountChannelPrefixLocked()
	// ST-08：清洗悬空（无活玩家）及已被当前 accountTokens 取代的历史 token_to_uid 条目。
	s.pruneStaleTokensLocked()
	// t80：分片里的旧 stones 必须在合并后再迁移一次（SQLite 路径的玩家账本来自 shard）。
	s.migrateLegacyStonesLocked()
	// t6：玩家档案来自分片（snap.Players 在 SQLite 路径下为 nil），因此旧档补齐
	// 必须在合并分片之后统一跑一遍；applySnapshotLocked 里的那次只覆盖旧 JSON 路径。
	if changedUIDs := normalizeAllLegacyProfileOwnedUIDs(s.players); len(changedUIDs) > 0 {
		for _, uid := range changedUIDs {
			s.markPlayerDirtyLocked(uid)
		}
		log.Printf("[STORE] 资料族已拥有列表旧档补齐: %d 个账号（分片合并后）", len(changedUIDs))
	}
	if pruned := s.pruneDanglingPendingRemouldLocked(); pruned > 0 {
		log.Printf("[STORE] 存量悬空 PendingRemouldEquip 清理完成: %d 个账号", pruned)
	}
	if cfg := peekLoadedConfigForLoad(); cfg != nil && cfg.IsLoaded() {
		for uid, p := range s.players {
			if normalizePlayerLevelExpWithConfigLocked(p, cfg) {
				s.markPlayerDirtyLocked(uid)
			}
		}
		for uid, list := range s.playerEquips {
			uidChanged := false
			for _, e := range list {
				if normalizeEquipSubAttrLocksWithConfig(e, cfg) {
					uidChanged = true
				}
			}
			if p := s.players[uid]; p != nil && p.PendingRemouldEquip != nil {
				if normalizeEquipSubAttrLocksWithConfig(p.PendingRemouldEquip, cfg) {
					uidChanged = true
				}
			}
			if uidChanged {
				s.markPlayerDirtyLocked(uid)
			}
		}
	} else {
		for uid := range s.players {
			s.recordDeferredConfigRepairLocked(uid)
		}
		for uid := range s.playerEquips {
			s.recordDeferredConfigRepairLocked(uid)
		}
	}
	if len(shardSnaps) > 0 {
		log.Printf("[STORE] loaded shards: %d (global accts=%d players=%d)", len(shardSnaps), len(s.accounts), len(s.players))
	}
	if s.schemaVersion < CurrentStorageSchemaVersion {
		s.migrateLegacySkipTicketsLocked()
	}
	s.applyArmorGirlRankSeedResetLocked()
	s.applyStarterLockNormalizedLocked()
	if !hasData || watermarksChanged {
		// 只有分片无全局库，或水位发生校正：必须落回全局库，防崩溃回退。
		s.markGlobalDirtyLocked()
	}
	if s.globalDirty || s.allShardsDirty || len(s.dirtyUIDs) > 0 {
		s.saveDirtyLocked()
	}
	return nil
}

// pruneDanglingPendingRemouldLocked clears any player.PendingRemouldEquip whose equip ID
// no longer exists in s.playerEquips[uid], preventing legacy saves from being permanently
// stuck on 4036 (ErrorEnum_EquipRemouldNotChoice). Strictly idempotent.
// Caller must hold s.mu write lock.
func (s *Store) pruneDanglingPendingRemouldLocked() int {
	if len(s.players) == 0 {
		return 0
	}
	pruned := 0
	for uid, p := range s.players {
		if p == nil || p.PendingRemouldEquip == nil {
			continue
		}
		targetID := p.PendingRemouldEquip.ID
		exists := false
		if targetID > 0 {
			for _, e := range s.playerEquips[uid] {
				if e != nil && e.ID == targetID {
					exists = true
					break
				}
			}
		}
		if !exists {
			p.PendingRemouldEquip = nil
			s.markPlayerDirtyLocked(uid)
			pruned++
		}
	}
	return pruned
}

// pruneStaleTokensLocked deletes dangling token_to_uid entries (pointing to a uid with no
// live player) and historical tokens superseded by the player's active accountTokens entry.
// Marks global + affected live player shards dirty so cleaned tokens persist out of SQLite.
// Caller must hold s.mu write lock.
func (s *Store) pruneStaleTokensLocked() int {
	if len(s.tokenToUID) == 0 {
		return 0
	}
	activeByUID := make(map[int32]map[string]struct{}, len(s.players))
	addActive := func(uid int32, tok string) {
		if uid <= 0 || tok == "" {
			return
		}
		set := activeByUID[uid]
		if set == nil {
			set = make(map[string]struct{}, 1)
			activeByUID[uid] = set
		}
		set[tok] = struct{}{}
	}
	for uid, p := range s.players {
		if p != nil && p.AccountID != "" {
			addActive(uid, s.accountTokens[p.AccountID])
		}
	}
	for acct, uid := range s.playerByAccount {
		if uid > 0 && s.players[uid] != nil {
			addActive(uid, s.accountTokens[acct])
		}
	}
	removed := 0
	for tok, uid := range s.tokenToUID {
		if s.players[uid] == nil {
			delete(s.tokenToUID, tok)
			removed++
			continue
		}
		if activeSet := activeByUID[uid]; len(activeSet) > 0 {
			if _, keep := activeSet[tok]; !keep {
				delete(s.tokenToUID, tok)
				s.markPlayerDirtyLocked(uid)
				removed++
			}
		}
	}
	if removed > 0 {
		s.markGlobalDirtyLocked()
		log.Printf("[STORE] pruned %d stale/dangling token_to_uid entries on load", removed)
	}
	return removed
}

// applySnapshotLocked installs snap into memory (nil map = keep current,
// 老快照缺键向后兼容语义保持不变）。Caller must hold s.mu.
func (s *Store) applySnapshotLocked(snap *storeSnapshot) {
	s.invalidateUIDIndex()
	// 重载快照时同步覆盖 schemaVersion（老夹具缺键为 0），保证重载迁移幂等。
	s.schemaVersion = snap.SchemaVersion
	loadedCfg := peekLoadedConfigForLoad()
	cfgReady := loadedCfg != nil && loadedCfg.IsLoaded()
	if snap.Accounts != nil {
		s.accounts = snap.Accounts
	}
	if snap.Players != nil {
		s.players = snap.Players
		// t6：资料族「已拥有列表」旧档补齐（nil → 建号默认值；当前佩戴项只补不删）。
		if changedUIDs := normalizeAllLegacyProfileOwnedUIDs(s.players); len(changedUIDs) > 0 {
			for _, uid := range changedUIDs {
				s.markPlayerDirtyLocked(uid)
			}
			log.Printf("[STORE] 资料族已拥有列表旧档补齐: %d 个账号（OwnNameCards/OwnCommanderBGs/HeadIcons/HeadIconFrames）", len(changedUIDs))
		}
		if cfgReady {
			for uid, p := range s.players {
				if normalizePlayerLevelExpWithConfigLocked(p, loadedCfg) {
					s.markPlayerDirtyLocked(uid)
				}
			}
		} else {
			for uid := range s.players {
				s.recordDeferredConfigRepairLocked(uid)
			}
		}
	}
	if snap.PlayerByAccount != nil {
		s.playerByAccount = snap.PlayerByAccount
	}
	if snap.PlayerByName != nil {
		s.playerByName = snap.PlayerByName
	}
	if snap.TokenToUID != nil {
		s.tokenToUID = snap.TokenToUID
	}
	if snap.AccountTokens != nil {
		s.accountTokens = snap.AccountTokens
	}
	if snap.PlayerArmorGirls != nil {
		s.playerArmorGirls = snap.PlayerArmorGirls
		skipGlobalLockNorm := s.starterLockNormalized || snap.StarterLockNormalized
		// 脏存档兼容：star==0 会让客户端 m_agMaxLvDic[0] 为 nil 并崩溃。
		for uid, list := range s.playerArmorGirls {
			playerLockNorm := skipGlobalLockNorm || (s.players[uid] != nil && s.players[uid].StarterLockNormalized)
			uidChanged := false
			for _, ag := range list {
				if NormalizeArmorGirlStar(ag) {
					uidChanged = true
				}
				if !playerLockNorm && NormalizeArmorGirlLock(ag) {
					uidChanged = true
				}
				if NormalizeArmorGirlRank(ag) {
					uidChanged = true
				}
			}
			if uidChanged {
				s.markPlayerDirtyLocked(uid)
			}
		}
	}
	if snap.PlayerSupportGirls != nil {
		s.playerSupportGirls = snap.PlayerSupportGirls
	}
	if snap.PlayerFormations != nil {
		s.playerFormations = snap.PlayerFormations
	}
	if snap.PlayerDIYGroups != nil {
		s.playerDIYGroups = snap.PlayerDIYGroups
	}
	if snap.PowerBuyCounts != nil {
		s.powerBuyCounts = snap.PowerBuyCounts
	}
	if snap.ClaimedExpTasks != nil {
		s.claimedExpTasks = snap.ClaimedExpTasks
	}
	if snap.ClaimedExpScores != nil {
		s.claimedExpScores = snap.ClaimedExpScores
	}
	if snap.RedPointReads != nil {
		s.redPointReads = snap.RedPointReads
	}
	if snap.PlayerPveStates != nil {
		s.playerPveStates = snap.PlayerPveStates
	}
	if snap.NextUID > 0 {
		s.storeNextUID(snap.NextUID)
	}
	if snap.NextAGUID > 0 {
		s.storeNextAGUID(snap.NextAGUID)
	}
	// 老快照没有 next_temp_uid → 保持初值 900000001（向后兼容）
	if snap.NextTempUID > 0 {
		s.storeNextTempUID(snap.NextTempUID)
	}
	// 专属武装拥有状态（t62）：nil 快照字段保持现状（兼容老快照），否则整体替换。
	if snap.PlayerArmorGirlWeapons != nil {
		s.playerArmorGirlWeapons = snap.PlayerArmorGirlWeapons
	} else if s.playerArmorGirlWeapons == nil {
		s.playerArmorGirlWeapons = make(map[int32]map[int32]*model.ArmorGirlWeapon)
	}
	// SuperCatBall 模块
	if snap.PlayerSuperCatBalls != nil {
		s.playerSuperCatBalls = snap.PlayerSuperCatBalls
	} else if s.playerSuperCatBalls == nil {
		s.playerSuperCatBalls = make(map[int32]map[int32]*model.SuperCatBall)
	}
	if snap.NextSuperCatBallID > 0 {
		s.storeNextSuperCatBallID(snap.NextSuperCatBallID)
	} else if s.loadNextSuperCatBallID() <= 0 {
		s.storeNextSuperCatBallID(1)
	}
	// 一次性迁移标记：只在快照说「已完成」时置位，绝不在加载时回退为 false。
	if snap.RankSeedReset {
		s.rankSeedReset = true
	}
	if snap.StarterLockNormalized {
		s.starterLockNormalized = true
	}
	s.raiseSuperCatBallUpdateTimeWatermark(snap.LastSuperCatBallUpdateTime)
	s.raiseArmorGirlUpdateTimeWatermark(snap.LastArmorGirlUpdateTime)
	// CmdID 4006 装备强化：老快照没有这三项 → 保持空/零（向后兼容）
	if snap.PlayerEquips != nil {
		s.playerEquips = snap.PlayerEquips
		// t25：脏存档兼容 —— suitId 非法会让客户端 Utility.FilterEquip
		// 直接 nil 索引崩溃（仓库面板从此再也打不开，见 equip_suit_normalize.go）。
		// ST-03：Load 期只探测已就绪配表，绝不在 Store.mu 内触发同步全量加载。
		if cfgReady {
			for uid, list := range s.playerEquips {
				uidChanged := false
				for _, e := range list {
					if NormalizeEquipSuitID(e, loadedCfg) {
						uidChanged = true
					}
					// t5：主属性空壳（attr_0/0）的存量坏档在这里补配表值，只补空不覆盖。
					if NormalizeEquipMainAttrs(e, loadedCfg) {
						uidChanged = true
					}
					// t8：存量 ExtraQuality<=0 坏档在这里补齐配表星级，对齐素材资格。
					if NormalizeEquipExtraQuality(e, loadedCfg) {
						uidChanged = true
					}
					// 存量误锁副词条修复：已达解锁强化等级却仍 Lock=true 的词条恢复为 Lock=false。
					if normalizeEquipSubAttrLocksWithConfig(e, loadedCfg) {
						uidChanged = true
					}
				}
				if p := s.players[uid]; p != nil && p.PendingRemouldEquip != nil {
					if normalizeEquipSubAttrLocksWithConfig(p.PendingRemouldEquip, loadedCfg) {
						uidChanged = true
					}
				}
				if uidChanged {
					s.markPlayerDirtyLocked(uid)
				}
			}
		} else {
			for uid := range s.playerEquips {
				s.recordDeferredConfigRepairLocked(uid)
			}
		}
		if snap.Players != nil {
			s.pruneDanglingPendingRemouldLocked()
		}
	}
	if snap.PlayerStones != nil {
		s.playerStones = snap.PlayerStones
	}
	s.raiseEquipUpdateTimeWatermark(snap.LastEquipUpdateTime)
	// t24 P0 协议批：老快照没有这四项 → 保持空 map（首次写入时惰性建桶）
	if snap.PlayerItems != nil {
		s.playerItems = snap.PlayerItems
	}
	// t19/t30/t80: legacy stones migrate into the items authority ledger once on load.
	// 语义（stone_items_unify_t19_test.go）：
	//   - 重叠 id：items 权威，stones 不得累加，只清 stones 条目；
	//   - 仅存在于 stones 的 id：数量搬入 items（权威账本），再清 stones；
	//   - 幂等：迁移是「文件 → 内存」的确定性映射，重复冷加载结果一致；
	//   - 账号隔离：逐 uid 处理，不跨账号合并。
	// 这样同一份数量永远不会从两个账本重复消费。
	s.migrateLegacyStonesLocked()
	if snap.PlayerTasks != nil {
		s.playerTasks = snap.PlayerTasks
	}
	if snap.PlayerMails != nil {
		s.playerMails = snap.PlayerMails
	}
	if snap.PlayerHandbook != nil {
		s.playerHandbook = snap.PlayerHandbook
	}
	s.raiseItemUpdateTimeWatermark(snap.LastItemUpdateTime)
	// t51 商店流：老快照无这两项 → 保持空 map（首次写入时惰性建桶）
	if snap.PlayerPurchases != nil {
		s.playerPurchases = snap.PlayerPurchases
	}
	if snap.StoreRefreshes != nil {
		s.storeRefreshes = snap.StoreRefreshes
	}
	// t80 抽卡族：老快照无此键 → 保持空 map（首次抽卡时惰性播种）。
	if snap.PlayerGacha != nil {
		s.playerGacha = snap.PlayerGacha
	}
	if snap.PlayerAutoSkillNames != nil {
		s.playerAutoSkillNames = snap.PlayerAutoSkillNames
	}
	// t98 聊天域：老快照无此键 → 保持空 map。
	if snap.ChatHistory != nil {
		s.chatHistory = snap.ChatHistory
	}
	// t99 好友域：老快照无此键 → 保持空 map。
	if snap.PlayerFriends != nil {
		s.playerFriends = snap.PlayerFriends
	}
	if snap.HomeStates != nil {
		s.homeStates = snap.HomeStates
	}
	// t5 签到族：老快照无此键 → 保持空 map（表现为全部未签）。
	if snap.PlayerSigns != nil {
		s.playerSigns = snap.PlayerSigns
	}
	// t13 声望族：老快照无此键 → 保持空 map（8001 时按配表惰性播种）。
	if snap.TaskCounters != nil {
		s.taskCounters = make(map[int32]taskCounterSet, len(snap.TaskCounters))
		for uid, bucket := range snap.TaskCounters {
			if bucket == nil {
				continue
			}
			s.taskCounters[uid] = taskCounterSet(bucket)
		}
	}
	if snap.PlayerPrestiges != nil {
		s.playerPrestiges = snap.PlayerPrestiges
		if cfgReady {
			for uid := range s.playerPrestiges {
				s.syncPlayerPowerBonusLocked(uid)
			}
		} else {
			for uid := range s.playerPrestiges {
				s.recordDeferredConfigRepairLocked(uid)
			}
		}
	}
	if snap.PassStates != nil {
		s.passStates = snap.PassStates
	}
	// t4 活动扩展域：老快照无此键 → 保持空 map（表现为全部未置位）。
	if snap.ActivityExtClaims != nil {
		s.activityExtClaims = snap.ActivityExtClaims
	}
	if snap.NineTaskStates != nil {
		s.nineTaskStates = snap.NineTaskStates
	}
	if snap.ActivityPvpStates != nil {
		s.activityPvpStates = snap.ActivityPvpStates
	}
	if snap.AgSocialStates != nil {
		s.agSocialStates = snap.AgSocialStates
	}
	if snap.MallExtStates != nil {
		s.mallExtStates = snap.MallExtStates
	}
	if snap.PlayerEquipPreinstalls != nil {
		s.playerEquipPreinstalls = snap.PlayerEquipPreinstalls
	}
	// t5 公会域：老快照无此键 → 保持空 map（表现为全部未入会）。
	if snap.Guilds != nil {
		s.guilds = snap.Guilds
	}
	if snap.PlayerGuild != nil {
		s.playerGuild = snap.PlayerGuild
	}
	if snap.NextGuildID > 0 {
		s.storeNextGuildID(snap.NextGuildID)
	}
	// t6 踢人冷却：老快照无此键 → 保持空 map（等价无冷却）。
	if snap.GuildJoinCds != nil {
		s.guildJoinCd = snap.GuildJoinCds
	} else if s.guildJoinCd == nil {
		s.guildJoinCd = make(map[int32]int64)
	}
	if snap.PlayerAutoBattleConfigs != nil {
		s.playerAutoBattleConfigs = snap.PlayerAutoBattleConfigs
	}
	if snap.SectionRecommendTeams != nil {
		s.sectionRecommendTeams = snap.SectionRecommendTeams
	} else if s.sectionRecommendTeams == nil {
		s.sectionRecommendTeams = make(map[int32][]*model.RecommendTeamRecord)
	}
	s.applyWorldBossGlobalSnapshotLocked(snap)
	log.Printf("[STORE] applied snapshot: %d accounts, %d players",
		len(s.accounts), len(s.players))
}

// NewStore returns an empty store with the default in-memory state.
func NewStore() *Store {
	return &Store{
		accounts:                make(map[string]*model.Account),
		players:                 make(map[int32]*model.Player),
		playerByAccount:         make(map[string]int32),
		playerByName:            make(map[string]int32),
		tokenToUID:              make(map[string]int32),
		accountTokens:           make(map[string]string),
		tempSessions:            make(map[string]*model.TempSession),
		tempSessionsByAccount:   make(map[string]*model.TempSession),
		playerArmorGirls:        make(map[int32][]*model.ArmorGirl),
		playerSupportGirls:      make(map[int32][]*model.SupportGirl),
		playerFormations:        make(map[int32][]*model.Formation),
		playerAutoSkillNames:    make(map[int32]map[int32]map[int32]string),
		playerAutoBattleConfigs: make(map[int32]*AutoBattleConfig),
		playerDIYGroups:         make(map[int32][]*model.DIYGroup),
		powerBuyCounts:          make(map[int32]map[int32]int32),
		claimedExpTasks:         make(map[int32]map[int32]bool),
		claimedExpScores:        make(map[int32]map[int32]bool),
		redPointReads:           make(map[int32]map[int32]int64),
		playerPveStates:         make(map[int32]*model.PlayerPveState),
		battleSessions:          make(map[string]*model.BattleSession),
		lastWonBattle:           make(map[int32]map[int32]int32),
		gvgBattleResults:        make(map[int32]*model.GvgBattleResult),
		playerEquips:            make(map[int32][]*model.PlayerEquip),
		playerStones:            make(map[int32]map[int32]int32),
		playerGacha:             make(map[int32]map[int32]*GachaPoolState),
		playerEquipPreinstalls:  make(map[int32]map[int32]*model.EquipPreinstall),
		chatHistory:             make(map[int32][]*model.ChatLogEntry),
		playerFriends:           make(map[int32]*FriendLists),
		homeStates:              make(map[int32]*HomeState),
		playerSigns:             make(map[int32]map[int32]*model.PlayerSignRecord),
		playerPrestiges:         make(map[int32]map[int32]*model.PlayerPrestige),
		passStates:              make(map[int32]*PassState),
		activityExtClaims:       make(map[int32]*ActivityExtClaims),
		nineTaskStates:          make(map[int32]*NineTaskState),
		activityPvpStates:       make(map[int32]*ActivityPvpState),
		agSocialStates:          make(map[int32]*AgSocialState),
		mallExtStates:           make(map[int32]*MallExtState),
		taskCounters:            make(map[int32]taskCounterSet),
		playerSuperCatBalls:     make(map[int32]map[int32]*model.SuperCatBall),
		guilds:                  make(map[int32]*model.GuildRecord),
		playerGuild:             make(map[int32]int32),
		nextGuildID:             1,
		guildJoinCd:             make(map[int32]int64),
		sectionRecommendTeams:   make(map[int32][]*model.RecommendTeamRecord),
		// t62：专属武装默认空（绝不赠送候选专武）。
		playerArmorGirlWeapons:   make(map[int32]map[int32]*model.ArmorGirlWeapon),
		nextUID:                  100001,
		nextAGUID:                1,
		nextSuperCatBallID:       1,
		nextTempUID:              900000001,
		dirtyUIDs:                make(map[int32]struct{}),
		deferredConfigRepairUIDs: make(map[int32]struct{}),
		newlyFinishedTasks:       make(map[int32]map[int32]struct{}),
		playerWriteEpoch:         make(map[int32]uint64),
		broadcastMail: broadcastMailState{
			campaigns: make(map[string]*BroadcastMailCampaign),
			delivered: make(map[int32]map[string]int32),
		},
	}
}
