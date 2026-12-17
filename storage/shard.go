package storage

import (
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"server/model"
)

// shard.go — 一人一库（方案A）：每个玩家一个分片库，按 UID 命名。
//
// 2026-11-04「全面换代」后的唯一布局（不兼容任何更早的格式）：
//   - 全局库（agf_save.db）只存索引与共享域：accounts / player_by_account /
//     player_by_name / token_to_uid / account_tokens / chat_history + 计数器
//     （next_uid/next_aguid/next_temp_uid/last_equip/last_item）+ 公会域。
//     由 buildGlobalSnapshot 白名单裁剪，per-uid 域一律置 nil。
//   - 每个玩家一个分片库：<globalBase>.shards/<uid>.db，存该 uid 的全部
//     per-uid 域（players、armorgirls、formations、equips、items、tasks、
//     mails、pve_states 等，见 buildPlayerSnapshot）。分片名只由 uid 决定，
//     与账号名解耦：账号改名/换渠道不改档名，也没有账号名非法字符的碰撞面。
//   - Save 全量重写全局库 + 所有玩家分片（未变化的逐字节相同分片靠写缓存跳过）。
//     Load 先装载全局，再逐分片合并（分片胜出）。
//   - 分片目录里只认 <uid>.db；无法解析成 uid 的文件（旧账号名分片、
//     _orphans.db 等）一律**不读不删**，仅告警提示人工处理；<uid>.db 但该 uid
//     已不存在的孤儿分片，校验可读后删除（读不出来则保留，绝不静默删档）。
//   - 测试隔离：分片目录由快照路径派生（<base>.shards），SetSnapshotPathForTest
//     切换路径即切换分片目录；pendingSavePath 定格语义保持
//     （saveToPath(path) 全程只用传入的 path 派生目录）。
//
// 客户端侧依据：账号/存档语义完全由服务端 Store 决定；客户端
// DataManager.OnLoginCallBack / OnCreateCallBack 只消费 uid/token/section，
// 不做任何分库逻辑，故分片对客户端透明。

// shardDirForSnapshot 由快照路径派生分片目录：<base>.shards。
func shardDirForSnapshot(snapshotPath string) string {
	dbPath := dbPathFor(snapshotPath)
	dir := filepath.Dir(dbPath)
	base := strings.TrimSuffix(filepath.Base(dbPath), ".db")
	if base == "" || base == ".db" {
		base = "agf_save"
	}
	return filepath.Join(dir, base+".shards")
}

// shardFileNameForUID 是玩家分片的规范文件名：<uid>.db。
func shardFileNameForUID(uid int32) string {
	return strconv.FormatInt(int64(uid), 10) + ".db"
}

// shardPathForUID 返回某玩家的分片库路径。
func shardPathForUID(snapshotPath string, uid int32) string {
	return filepath.Join(shardDirForSnapshot(snapshotPath), shardFileNameForUID(uid))
}

// ShardDirForTest 返回当前快照路径对应的分片目录（测试/运维用）。
func ShardDirForTest() string {
	return shardDirForSnapshot(snapshotFile())
}

// ShardPathForUIDForTest 返回当前快照路径下某玩家的分片库路径。
func ShardPathForUIDForTest(uid int32) string {
	return shardPathForUID(snapshotFile(), uid)
}

// ShardUIDsForTest 列出当前分片目录下已落盘的玩家分片 uid（升序）。
// 只统计规范名 <uid>.db；旧布局与 _legacy/ 不计入。目录不存在返回空。
func ShardUIDsForTest() []int32 {
	dir := shardDirForSnapshot(snapshotFile())
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []int32
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		uid, ok := uidFromShardFileName(e.Name())
		if !ok {
			continue
		}
		out = append(out, uid)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// uidFromShardFileName 解析规范分片名 <uid>.db；非规范名（旧布局、
// _orphans.db、临时文件）返回 false。
func uidFromShardFileName(name string) (int32, bool) {
	lower := strings.ToLower(name)
	if !strings.HasSuffix(lower, ".db") {
		return 0, false
	}
	base := name[:len(name)-3]
	if base == "" {
		return 0, false
	}
	for _, r := range base {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(base, 10, 32)
	if err != nil || v <= 0 {
		return 0, false
	}
	return int32(v), true
}

// filterIntMap 只保留 keep 集合中 uid 的条目；无命中返回 nil（落库跳过）。
func filterIntMap[V any](m map[int32]V, keep map[int32]struct{}) map[int32]V {
	if len(m) == 0 || len(keep) == 0 {
		return nil
	}
	if len(keep) <= len(m) {
		var out map[int32]V
		for k := range keep {
			if v, ok := m[k]; ok {
				if out == nil {
					out = make(map[int32]V, len(keep))
				}
				out[k] = v
			}
		}
		return out
	}
	var out map[int32]V
	for k, v := range m {
		if _, ok := keep[k]; ok {
			if out == nil {
				out = make(map[int32]V)
			}
			out[k] = v
		}
	}
	return out
}

// buildSnapshotReverseIndex 一次性为整份 storeSnapshot 建立 uid -> accounts/names/tokens 反向索引，
// 消除全量 Save 分片时的 O(U^2) 全局索引线性扫描。
func buildSnapshotReverseIndex(snap *storeSnapshot) (byAcct, byName, byTok map[int32][]string) {
	if snap == nil {
		return nil, nil, nil
	}
	if len(snap.PlayerByAccount) > 0 {
		byAcct = make(map[int32][]string, len(snap.PlayerByAccount))
		for acct, uid := range snap.PlayerByAccount {
			byAcct[uid] = append(byAcct[uid], acct)
		}
	}
	if len(snap.PlayerByName) > 0 {
		byName = make(map[int32][]string, len(snap.PlayerByName))
		for name, uid := range snap.PlayerByName {
			byName[uid] = append(byName[uid], name)
		}
	}
	if len(snap.TokenToUID) > 0 {
		byTok = make(map[int32][]string, len(snap.TokenToUID))
		for tok, uid := range snap.TokenToUID {
			byTok[uid] = append(byTok[uid], tok)
		}
	}
	return byAcct, byName, byTok
}

// fillPerUIDFieldsWithoutNameTok 复制 per-uid 域（不含 PlayerByName/TokenToUID，由调用方按需填）。
func fillPerUIDFieldsWithoutNameTok(dst, snap *storeSnapshot, keep map[int32]struct{}) {
	dst.Players = filterIntMap(snap.Players, keep)
	dst.PlayerArmorGirls = filterIntMap(snap.PlayerArmorGirls, keep)
	dst.PlayerSupportGirls = filterIntMap(snap.PlayerSupportGirls, keep)
	dst.PlayerFormations = filterIntMap(snap.PlayerFormations, keep)
	dst.PlayerDIYGroups = filterIntMap(snap.PlayerDIYGroups, keep)
	dst.PowerBuyCounts = filterIntMap(snap.PowerBuyCounts, keep)
	dst.ClaimedExpTasks = filterIntMap(snap.ClaimedExpTasks, keep)
	dst.ClaimedExpScores = filterIntMap(snap.ClaimedExpScores, keep)
	dst.RedPointReads = filterIntMap(snap.RedPointReads, keep)
	dst.PlayerPveStates = filterIntMap(snap.PlayerPveStates, keep)
	dst.PlayerEquips = filterIntMap(snap.PlayerEquips, keep)
	dst.PlayerStones = filterIntMap(snap.PlayerStones, keep)
	dst.PlayerItems = filterIntMap(snap.PlayerItems, keep)
	dst.PlayerTasks = filterIntMap(snap.PlayerTasks, keep)
	dst.PlayerMails = filterIntMap(snap.PlayerMails, keep)
	dst.PlayerHandbook = filterIntMap(snap.PlayerHandbook, keep)
	dst.PlayerPurchases = filterIntMap(snap.PlayerPurchases, keep)
	dst.StoreRefreshes = filterIntMap(snap.StoreRefreshes, keep)
	dst.PlayerGacha = filterIntMap(snap.PlayerGacha, keep)
	dst.PlayerAutoSkillNames = filterIntMap(snap.PlayerAutoSkillNames, keep)
	dst.PlayerFriends = filterIntMap(snap.PlayerFriends, keep)
	dst.HomeStates = filterIntMap(snap.HomeStates, keep)
	dst.PlayerSigns = filterIntMap(snap.PlayerSigns, keep)
	dst.PlayerPrestiges = filterIntMap(snap.PlayerPrestiges, keep)
	dst.PlayerEquipPreinstalls = filterIntMap(snap.PlayerEquipPreinstalls, keep)
	// t74：通行证域（已购 / 领取位图 / 周期领取键 / 迁移版本）随玩家分片走。
	dst.PassStates = filterIntMap(snap.PassStates, keep)
	// t77：九宫格任务域（已领任务 / 已领组数）必须随玩家分片走。
	//
	// 【修复的真实缺陷】修复前全量快照里有 NineTaskStates 字段，但
	// fillPerUIDFields 与 buildGlobalSnapshot **两边都没有它** ⇒ saveShardedSnapshot
	// 写全局库时把它置 nil、写玩家分片时又不拷贝 ⇒ 落盘后整体丢失。
	// 表现为：领完任务/组奖励后重登，任务又变回可领、组进度回到第 1 组，
	// 玩家可以无限重复领取同一批奖励。这条不是「没实现」，是持久化遗漏。
	dst.NineTaskStates = filterIntMap(snap.NineTaskStates, keep)
	dst.TaskCounters = filterIntMap(snap.TaskCounters, keep)
	dst.MallExtStates = filterIntMap(snap.MallExtStates, keep)
	// t123：M04 图鉴社交族（评论 / 战姬点赞 / 本人点赞 / 最后评论日 / 图鉴展示位）是
	// per-uid 域，必须随玩家分片落盘。
	//
	// 【修复的真实缺陷】storeSnapshot.AgSocialStates 在结构里声明、buildSnapshotRLocked
	// 也包含它，但 fillPerUIDFields 与 buildGlobalSnapshot **两边都没有它**：写全局库时
	// 被剥离成 nil，写玩家分片时又不拷贝 ⇒ Save → NewStore().Load() 后评论/点赞/展示位
	// 整体归零（t118 在 118.4019.reload_defect 钉住的 4019 持久化缺陷）。
	// 这里按 uid 切进分片，账号之间互不可见；合并侧见 mergeShardLocked 的回灌。
	dst.AgSocialStates = filterIntMap(snap.AgSocialStates, keep)
	// t128：M08 PVP 活动任务领取态（Day + Claimed）同样是 per-uid 私有域。
	// 与 AgSocialStates 同型的持久化缺口：结构里声明、buildSnapshotRLocked 包含，
	// 但分片切分/回灌缺失 ⇒ 冷启动后「今日已领」回退，8014 可重复领奖。
	dst.ActivityPvpStates = filterIntMap(snap.ActivityPvpStates, keep)
	// t8：活动扩展域（雇佣激活/单任务领取/组奖励）随玩家分片走。
	dst.ActivityExtClaims = filterIntMap(snap.ActivityExtClaims, keep)
	dst.PlayerSuperCatBalls = filterIntMap(snap.PlayerSuperCatBalls, keep)
	dst.PlayerArmorGirlWeapons = filterIntMap(snap.PlayerArmorGirlWeapons, keep)
	dst.PlayerAutoBattleConfigs = filterIntMap(snap.PlayerAutoBattleConfigs, keep)
}

// collectSnapshotUIDs 返回全量快照中所有具有真实玩家实体或业务域行的 uid 并集。
// 不再仅因悬空 PlayerByName / TokenToUID 索引残留就生成孤儿玩家分片。
func collectSnapshotUIDs(snap *storeSnapshot) map[int32]struct{} {
	out := map[int32]struct{}{}
	if snap == nil {
		return out
	}
	for uid := range snap.Players {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerArmorGirls {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerSupportGirls {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerFormations {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerDIYGroups {
		out[uid] = struct{}{}
	}
	for uid := range snap.PowerBuyCounts {
		out[uid] = struct{}{}
	}
	for uid := range snap.ClaimedExpTasks {
		out[uid] = struct{}{}
	}
	for uid := range snap.ClaimedExpScores {
		out[uid] = struct{}{}
	}
	// t77：九宫格状态也要参与 uid 集合，否则「只领过九宫格任务」的账号
	// 不会产生分片，落盘时该域被静默丢弃。
	for uid := range snap.NineTaskStates {
		out[uid] = struct{}{}
	}
	for uid := range snap.RedPointReads {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerPveStates {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerEquips {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerStones {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerItems {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerTasks {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerMails {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerHandbook {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerPurchases {
		out[uid] = struct{}{}
	}
	for uid := range snap.StoreRefreshes {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerGacha {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerAutoSkillNames {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerFriends {
		out[uid] = struct{}{}
	}
	for uid := range snap.PassStates {
		out[uid] = struct{}{}
	}
	for uid := range snap.ActivityPvpStates {
		out[uid] = struct{}{}
	}
	for uid := range snap.AgSocialStates {
		out[uid] = struct{}{}
	}
	for uid := range snap.MallExtStates {
		out[uid] = struct{}{}
	}
	for uid := range snap.HomeStates {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerSigns {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerPrestiges {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerEquipPreinstalls {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerSuperCatBalls {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerArmorGirlWeapons {
		out[uid] = struct{}{}
	}
	for uid := range snap.PlayerAutoBattleConfigs {
		out[uid] = struct{}{}
	}
	for uid := range snap.TaskCounters {
		out[uid] = struct{}{}
	}
	// t8：只有活动扩展域事实、没有其它 per-uid 行的 uid 也要产分片，
	// 否则孤儿/裸 uid 的雇佣领取记录会在分片落盘时被静默丢弃。
	for uid := range snap.ActivityExtClaims {
		out[uid] = struct{}{}
	}
	return out
}

// buildGlobalSnapshot 从全量快照剥出全局库部分（索引+共享+计数器）。
// per-uid 域一律置 nil，使全局库不再存任何账号私有行。
func buildGlobalSnapshot(snap *storeSnapshot) *storeSnapshot {
	if snap == nil {
		return &storeSnapshot{}
	}
	return &storeSnapshot{
		Accounts:                   snap.Accounts,
		PlayerByAccount:            snap.PlayerByAccount,
		PlayerByName:               snap.PlayerByName,
		TokenToUID:                 snap.TokenToUID,
		AccountTokens:              snap.AccountTokens,
		ChatHistory:                snap.ChatHistory,
		NextUID:                    snap.NextUID,
		NextAGUID:                  snap.NextAGUID,
		NextTempUID:                snap.NextTempUID,
		LastEquipUpdateTime:        snap.LastEquipUpdateTime,
		LastItemUpdateTime:         snap.LastItemUpdateTime,
		NextSuperCatBallID:         snap.NextSuperCatBallID,
		LastSuperCatBallUpdateTime: snap.LastSuperCatBallUpdateTime,
		LastArmorGirlUpdateTime:    snap.LastArmorGirlUpdateTime,
		RankSeedReset:              snap.RankSeedReset,
		StarterLockNormalized:      snap.StarterLockNormalized,
		SchemaVersion:              snap.SchemaVersion,
		// 公会域是跨账号共享域（一个公会的成员分属多个账号分片），
		// 因此只能落在全局库；账号分片不写 guilds/player_guild（见 buildAccountSnapshot）。
		Guilds:      snap.Guilds,
		PlayerGuild: snap.PlayerGuild,
		NextGuildID: snap.NextGuildID,
		// t6 踢人冷却同样是跨账号共享事实（被踢者 uid 与被踢公会分属不同分片），
		// 只落全局库；漏写会让重启后 24h 冷却直接消失。
		GuildJoinCds:          snap.GuildJoinCds,
		SectionRecommendTeams: snap.SectionRecommendTeams,
		WorldBossHistory:      snap.WorldBossHistory,
		WorldBossLinkView:     snap.WorldBossLinkView,
	}
}

// buildPlayerSnapshotWithIndex 使用预构建的反向索引切出单个 uid 的分片（O(1) 索引查表）。
func buildPlayerSnapshotWithIndex(snap *storeSnapshot, uid int32, accts, names, toks []string) *storeSnapshot {
	if snap == nil {
		return &storeSnapshot{}
	}
	keep := map[int32]struct{}{uid: {}}
	shard := &storeSnapshot{}
	if len(accts) > 0 {
		shard.PlayerByAccount = make(map[string]int32, len(accts))
		for _, acct := range accts {
			shard.PlayerByAccount[acct] = uid
			if acc, ok := snap.Accounts[acct]; ok && acc != nil {
				if shard.Accounts == nil {
					shard.Accounts = make(map[string]*model.Account, len(accts))
				}
				shard.Accounts[acct] = acc
			}
			if tok, ok := snap.AccountTokens[acct]; ok {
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
	fillPerUIDFieldsWithoutNameTok(shard, snap, keep)
	return shard
}

func saveAllEncodedSharded(snapshotPath string, globalEnc *encodedDBSnapshot, shardEncs map[int32]*encodedDBSnapshot, uids []int32) error {
	return saveAllEncodedShardedWithOptions(snapshotPath, globalEnc, shardEncs, uids, false)
}

func saveAllEncodedShardedWithOptions(snapshotPath string, globalEnc *encodedDBSnapshot, shardEncs map[int32]*encodedDBSnapshot, uids []int32, closeAfter bool) error {
	dbPath := dbPathFor(snapshotPath)
	if err := saveEncodedDB(dbPath, globalEnc); err != nil {
		return err
	}
	if closeAfter {
		closeSQLitePoolKeepRowCache(dbPath)
	}
	shardDir := shardDirForSnapshot(snapshotPath)
	if err := os.MkdirAll(shardDir, 0755); err != nil {
		CloseSQLitePool(dbPath)
		return err
	}
	written := make(map[int32]struct{}, len(uids))
	openedPaths := make([]string, 0, len(uids)+1)
	if !closeAfter {
		openedPaths = append(openedPaths, dbPath)
	}
	closeOpened := func() {
		for _, p := range openedPaths {
			CloseSQLitePool(p)
		}
	}
	for _, uid := range uids {
		shardEnc := shardEncs[uid]
		if shardEnc == nil {
			continue
		}
		path := shardPathForUID(snapshotPath, uid)
		written[uid] = struct{}{}
		if shardDigestUnchanged(path, uid, shardEnc.sum) {
			recordShardCacheSkipMetrics(len(shardEnc.docs))
			if closeAfter {
				closeSQLitePoolKeepRowCache(path)
				rememberShardDigest(path, uid, shardEnc.sum)
			}
			continue
		}
		if err := saveEncodedDB(path, shardEnc); err != nil {
			closeOpened()
			return err
		}
		if closeAfter {
			closeSQLitePoolKeepRowCache(path)
		} else {
			openedPaths = append(openedPaths, path)
		}
		rememberShardDigest(path, uid, shardEnc.sum)
	}
	if err := retireShardDir(shardDir, written); err != nil {
		closeOpened()
		return err
	}
	return nil
}

// retireShardDir 收拾分片目录里本轮没写到的文件：
//   - 规范名 <uid>.db 但该 uid 已不存在 → 删除并清缓存；若文件读不出来
//     （损坏档）则保留并告警，绝不静默删档。
//   - 非 <uid>.db 的文件 → 不读不删，只告警一次（旧布局残留需人工处理）。
//   - 子目录一律跳过。
func retireShardDir(shardDir string, written map[int32]struct{}) error {
	entries, err := os.ReadDir(shardDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".db") {
			continue
		}
		uid, ok := uidFromShardFileName(name)
		if !ok {
			warnUnknownShard(shardDir, name)
			continue
		}
		if _, keep := written[uid]; keep {
			continue
		}
		path := filepath.Join(shardDir, name)
		if _, _, err := loadSnapshotFromDB(path); err != nil {
			log.Printf("[STORE] stale shard %s kept (unreadable): %v", name, err)
			continue
		}
		if err := removeStaleShardBundle(path); err != nil {
			log.Printf("[STORE] remove stale shard %s failed: %v", name, err)
			continue
		}
		forgetShardPayload(path, uid)
		log.Printf("[STORE] stale shard %s removed (uid %d no longer exists)", name, uid)
	}
	return nil
}

// removeStaleShardBundle removes the database and SQLite's WAL/SHM sidecars as
// one retirement unit. Releases any pooled connection under the per-path lock first
// so Windows never fails with a sharing violation.
func removeStaleShardBundle(path string) error {
	return closeAndRemoveSQLiteBundle(path)
}

// unknownShardWarnOnce 让「不是 <uid>.db 的文件」每个路径只告警一次：
// retireShardDir 每次 flush 都会扫目录，不节流会把日志刷满。
var unknownShardWarnOnce = struct {
	sync.Mutex
	seen map[string]struct{}
}{seen: map[string]struct{}{}}

func warnUnknownShard(dir, name string) {
	key := filepath.Join(dir, name)
	unknownShardWarnOnce.Lock()
	_, warned := unknownShardWarnOnce.seen[key]
	unknownShardWarnOnce.seen[key] = struct{}{}
	unknownShardWarnOnce.Unlock()
	if !warned {
		log.Printf("[STORE] ignore %s: not a <uid>.db shard (rename or remove it manually)", key)
	}
}

// ensureMapInitialized 确保合并目标 map 非空（NewStore 缺省部分 map，写路径惰性建桶）。
func (s *Store) ensureShardMergeMaps() {
	if s.accounts == nil {
		s.accounts = make(map[string]*model.Account)
	}
	if s.players == nil {
		s.players = make(map[int32]*model.Player)
	}
	if s.playerByAccount == nil {
		s.playerByAccount = make(map[string]int32)
	}
	if s.playerByName == nil {
		s.playerByName = make(map[string]int32)
	}
	if s.tokenToUID == nil {
		s.tokenToUID = make(map[string]int32)
	}
	if s.accountTokens == nil {
		s.accountTokens = make(map[string]string)
	}
	if s.playerArmorGirls == nil {
		s.playerArmorGirls = make(map[int32][]*model.ArmorGirl)
	}
	if s.playerSupportGirls == nil {
		s.playerSupportGirls = make(map[int32][]*model.SupportGirl)
	}
	if s.playerFormations == nil {
		s.playerFormations = make(map[int32][]*model.Formation)
	}
	if s.playerAutoSkillNames == nil {
		s.playerAutoSkillNames = make(map[int32]map[int32]map[int32]string)
	}
	if s.playerAutoBattleConfigs == nil {
		s.playerAutoBattleConfigs = make(map[int32]*AutoBattleConfig)
	}
	if s.playerDIYGroups == nil {
		s.playerDIYGroups = make(map[int32][]*model.DIYGroup)
	}
	if s.powerBuyCounts == nil {
		s.powerBuyCounts = make(map[int32]map[int32]int32)
	}
	if s.claimedExpTasks == nil {
		s.claimedExpTasks = make(map[int32]map[int32]bool)
	}
	if s.playerSuperCatBalls == nil {
		s.playerSuperCatBalls = make(map[int32]map[int32]*model.SuperCatBall)
	}
	if s.playerArmorGirlWeapons == nil {
		s.playerArmorGirlWeapons = make(map[int32]map[int32]*model.ArmorGirlWeapon)
	}
	if s.claimedExpScores == nil {
		s.claimedExpScores = make(map[int32]map[int32]bool)
	}
	if s.redPointReads == nil {
		s.redPointReads = make(map[int32]map[int32]int64)
	}
	if s.playerPveStates == nil {
		s.playerPveStates = make(map[int32]*model.PlayerPveState)
	}
	if s.playerEquips == nil {
		s.playerEquips = make(map[int32][]*model.PlayerEquip)
	}
	if s.playerStones == nil {
		s.playerStones = make(map[int32]map[int32]int32)
	}
	if s.playerItems == nil {
		s.playerItems = make(map[int32]map[int32]*model.PlayerItem)
	}
	if s.playerTasks == nil {
		s.playerTasks = make(map[int32]map[int32]*model.PlayerTaskProgress)
	}
	if s.playerMails == nil {
		s.playerMails = make(map[int32][]*model.PlayerMail)
	}
	if s.playerHandbook == nil {
		s.playerHandbook = make(map[int32]map[int32]*model.PlayerHandbookGroup)
	}
	if s.playerPurchases == nil {
		s.playerPurchases = make(map[int32]map[int32]map[int32]int32)
	}
	if s.storeRefreshes == nil {
		s.storeRefreshes = make(map[int32]map[int32]int32)
	}
	if s.playerGacha == nil {
		s.playerGacha = make(map[int32]map[int32]*GachaPoolState)
	}
	if s.playerFriends == nil {
		s.playerFriends = make(map[int32]*FriendLists)
	}
	if s.homeStates == nil {
		s.homeStates = make(map[int32]*HomeState)
	}
	if s.playerSigns == nil {
		s.playerSigns = make(map[int32]map[int32]*model.PlayerSignRecord)
	}
	if s.playerPrestiges == nil {
		s.playerPrestiges = make(map[int32]map[int32]*model.PlayerPrestige)
	}
	if s.passStates == nil {
		s.passStates = make(map[int32]*PassState)
	}
	if s.nineTaskStates == nil {
		s.nineTaskStates = make(map[int32]*NineTaskState)
	}
	if s.taskCounters == nil {
		s.taskCounters = make(map[int32]taskCounterSet)
	}
	if s.mallExtStates == nil {
		s.mallExtStates = make(map[int32]*MallExtState)
	}
	// t123：图鉴社交域合并前必须确保可写（测试/直构 Store 走 mergeShardLocked 时可能为 nil）。
	if s.agSocialStates == nil {
		s.agSocialStates = make(map[int32]*AgSocialState)
	}
	// t128：PVP 活动任务域同理。
	if s.activityPvpStates == nil {
		s.activityPvpStates = make(map[int32]*ActivityPvpState)
	}
	// t8：合并分片前必须确保该 map 可写（NewStore 会初始化，但测试/直构 Store
	// 走 mergeShardLocked 时可能是 nil，向 nil map 赋值直接 panic）。
	if s.activityExtClaims == nil {
		s.activityExtClaims = make(map[int32]*ActivityExtClaims)
	}
}

// authoritativeAccountTokenForUIDLocked returns the current active account token
// for uid if one is known in s.accountTokens (via Player.AccountID or playerByAccount).
// Caller must hold s.mu.
func (s *Store) authoritativeAccountTokenForUIDLocked(uid int32) string {
	if uid <= 0 {
		return ""
	}
	if p := s.players[uid]; p != nil && p.AccountID != "" {
		if tok := s.accountTokens[p.AccountID]; tok != "" {
			return tok
		}
	}
	for acct, boundUID := range s.playerByAccount {
		if boundUID == uid {
			if tok := s.accountTokens[acct]; tok != "" {
				return tok
			}
		}
	}
	return ""
}

// mergeShardLocked 把单个分片的 per-uid 数据合并进内存（分片胜出）。
// 全局索引类（accounts/映射/token）仅补缺，不覆盖全局新值。
// Caller must hold s.mu.
func (s *Store) mergeShardLocked(shard *storeSnapshot) {
	if shard == nil {
		return
	}
	s.invalidateUIDIndex()
	s.ensureShardMergeMaps()
	for acct, acc := range shard.Accounts {
		if _, ok := s.accounts[acct]; !ok && acc != nil {
			s.accounts[acct] = acc
		}
	}
	for acct, uid := range shard.PlayerByAccount {
		if _, ok := s.playerByAccount[acct]; !ok {
			s.playerByAccount[acct] = uid
		}
	}
	for name, uid := range shard.PlayerByName {
		if _, ok := s.playerByName[name]; !ok {
			s.playerByName[name] = uid
		}
	}
	for acct, tok := range shard.AccountTokens {
		if _, ok := s.accountTokens[acct]; !ok {
			s.accountTokens[acct] = tok
		}
	}
	for uid, v := range shard.Players {
		s.players[uid] = v
	}
	// ST-08：仅合入属于活跃玩家、且未被当前全局 accountTokens 取代的 token，
	// 防止陈旧分片在重启后把历史旧 token 复活回 s.tokenToUID。
	for tok, uid := range shard.TokenToUID {
		if s.players[uid] == nil {
			continue
		}
		if activeTok := s.authoritativeAccountTokenForUIDLocked(uid); activeTok != "" && tok != activeTok {
			continue
		}
		if _, ok := s.tokenToUID[tok]; !ok {
			s.tokenToUID[tok] = uid
		}
	}
	for uid, v := range shard.PlayerArmorGirls {
		s.playerArmorGirls[uid] = v
		playerNormalized := s.starterLockNormalized || (s.players[uid] != nil && s.players[uid].StarterLockNormalized)
		uidChanged := false
		for _, ag := range v {
			if NormalizeArmorGirlStar(ag) {
				uidChanged = true
			}
			if !playerNormalized && NormalizeArmorGirlLock(ag) {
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
	for uid, v := range shard.PlayerSupportGirls {
		s.playerSupportGirls[uid] = v
	}
	for uid, v := range shard.PlayerFormations {
		s.playerFormations[uid] = v
	}
	for uid, v := range shard.PlayerDIYGroups {
		s.playerDIYGroups[uid] = v
	}
	for uid, v := range shard.PowerBuyCounts {
		s.powerBuyCounts[uid] = v
	}
	for uid, v := range shard.ClaimedExpTasks {
		s.claimedExpTasks[uid] = v
	}
	for uid, v := range shard.ClaimedExpScores {
		s.claimedExpScores[uid] = v
	}
	for uid, v := range shard.RedPointReads {
		s.redPointReads[uid] = v
	}
	for uid, v := range shard.PlayerPveStates {
		s.playerPveStates[uid] = v
	}
	for uid, v := range shard.PlayerSuperCatBalls {
		s.playerSuperCatBalls[uid] = v
	}
	for uid, v := range shard.PlayerArmorGirlWeapons {
		s.playerArmorGirlWeapons[uid] = v
	}
	// t25：脏存档兼容 —— suitId 不在 EquipsuitData_Xls 会让客户端
	// Utility.FilterEquip 直接 nil 索引崩溃（仓库/装备背包等 5 个界面）。
	// ST-03：Load 期仅探测已就绪配表，未加载时延后到 RunDeferredPostLoadConfigRepairs。
	loadedCfg := peekLoadedConfigForLoad()
	cfgReady := loadedCfg != nil && loadedCfg.IsLoaded()
	for uid, v := range shard.PlayerEquips {
		s.playerEquips[uid] = v
		if cfgReady {
			uidChanged := false
			for _, e := range v {
				if NormalizeEquipSuitID(e, loadedCfg) {
					uidChanged = true
				}
				// t5：同上，主属性空壳的存量分片坏档在合并期补配表值。
				if NormalizeEquipMainAttrs(e, loadedCfg) {
					uidChanged = true
				}
				// t8：同上，分片中 ExtraQuality<=0 坏档在合并期补齐配表星级。
				if NormalizeEquipExtraQuality(e, loadedCfg) {
					uidChanged = true
				}
			}
			if uidChanged {
				s.markPlayerDirtyLocked(uid)
			}
		} else {
			s.recordDeferredConfigRepairLocked(uid)
		}
	}
	for uid, v := range shard.PlayerStones {
		s.playerStones[uid] = v
	}
	for uid, v := range shard.PlayerItems {
		s.playerItems[uid] = v
	}
	// t96/t19/t30：分片合并后定点迁移 —— 分片旧 stones 整桶覆盖（上）会抹掉
	// applySnapshotLocked 已做的重叠删除；此处对合并后账本按 items 为准再删
	// 一次重叠 stones。只删重叠 id（items 权威），不清空整桶，不碰 stones-only
	// 合法条目；对已迁移账本是空操作，可重复执行。顺序无关：items/stones 任一
	// 分片后到都会收敛（BuildLoginItemList 显示侧本就 items 优先）。
	for uid, bucket := range s.playerItems {
		if bucket == nil {
			continue
		}
		stones, ok := s.playerStones[uid]
		if stones == nil || !ok {
			continue
		}
		uidChanged := false
		for id := range bucket {
			if _, dup := stones[id]; dup {
				delete(stones, id)
				uidChanged = true
			}
		}
		if uidChanged {
			s.markPlayerDirtyLocked(uid)
		}
	}
	for uid, v := range shard.PlayerTasks {
		s.playerTasks[uid] = v
	}
	for uid, v := range shard.PlayerMails {
		s.playerMails[uid] = v
	}
	for uid, v := range shard.PlayerHandbook {
		s.playerHandbook[uid] = v
	}
	for uid, v := range shard.PlayerPurchases {
		s.playerPurchases[uid] = v
	}
	for uid, v := range shard.StoreRefreshes {
		s.storeRefreshes[uid] = v
	}
	for uid, v := range shard.PlayerGacha {
		s.playerGacha[uid] = v
	}
	for uid, v := range shard.PlayerAutoSkillNames {
		s.playerAutoSkillNames[uid] = v
	}
	// t2：技能方案已换成「AutoBattleConfig.SkillPlans 随快照入库」，buildPlayerSnapshot
	// 会按 uid 把它切进 shard（builder 里有 filterIntMap(snap.PlayerAutoBattleConfigs, keep)），
	// 合并期漏掉这一域 => 冷启动后玩家保存的技能序整体丢失（写进去读不回来）。
	for uid, v := range shard.PlayerAutoBattleConfigs {
		s.playerAutoBattleConfigs[uid] = v
	}
	for uid, v := range shard.PlayerFriends {
		s.playerFriends[uid] = v
	}
	for uid, v := range shard.PassStates {
		s.passStates[uid] = v
	}
	// t77：九宫格任务域（已领任务 / 已领组数）。
	//
	// 【修复的真实缺陷】修复前这一域在快照结构里有字段，但**三处都漏了**：
	//   buildPlayerSnapshot 之前无 fillPerUIDFields 项 → 分片里没有；
	//   buildGlobalSnapshot 明确置 nil（per-uid 域不进全局库）；
	//   mergeShardLocked 这里也没有回灌。
	// 于是落盘后整体丢失，表现为「领完任务再重登，任务又变可领、组进度回到第 1 组」，
	// 玩家可无限重复领取同一批奖励。
	for uid, v := range shard.NineTaskStates {
		s.nineTaskStates[uid] = v
	}

	for uid, v := range shard.HomeStates {
		s.homeStates[uid] = v
	}
	for uid, v := range shard.PlayerSigns {
		s.playerSigns[uid] = v
	}
	for uid, v := range shard.PlayerPrestiges {
		s.playerPrestiges[uid] = v
		if cfgReady {
			s.syncPlayerPowerBonusLocked(uid)
		} else {
			s.recordDeferredConfigRepairLocked(uid)
		}
	}
	for uid, v := range shard.PlayerEquipPreinstalls {
		s.playerEquipPreinstalls[uid] = v
	}
	for uid, v := range shard.TaskCounters {
		if v == nil {
			continue
		}
		s.taskCounters[uid] = taskCounterSet(v)
	}
	// t8：分片里的商店族扩展状态（槽位覆盖 / 多日礼包 / 月卡 / 推送礼包 /
	// 每日补给 / 限购周期键）必须合并回内存，否则冷启动后这些玩家事实整体
	// 消失 —— 表现为「买过的东西不生效」「限购次数回退」。
	for uid, v := range shard.MallExtStates {
		if v == nil {
			continue
		}
		s.mallExtStates[uid] = v
	}
	// t123：M04 图鉴社交域（评论 / 点赞 / 图鉴展示位）必须回灌内存，否则冷启动后
	// 这些玩家事实整体消失 —— 表现为「评论过的战姬评论列表变空、点赞数回退、
	// 图鉴展示位丢失」。归属是 per-uid：分片里只有该账号自己的状态。
	for uid, v := range shard.AgSocialStates {
		if v == nil {
			continue
		}
		s.agSocialStates[uid] = v
	}
	// t128：PVP 活动任务域必须回灌，否则冷启动后「今日已领」整体回退（重复领奖）。
	for uid, v := range shard.ActivityPvpStates {
		if v == nil {
			continue
		}
		s.activityPvpStates[uid] = v
	}
	// t8：活动扩展域事实必须合并回内存，否则冷启动后「已激活/已领取」整体回退，
	// 客户端会重新出现可领取黄钮，且 270003/270004 可被重复兑现。
	for uid, v := range shard.ActivityExtClaims {
		if v == nil {
			continue
		}
		s.activityExtClaims[uid] = v
	}
	// 4 个增量 updateTime 水位统一取分片最大值（CAS 只升不降，防回退导致 updateTime 倒流）。
	s.raiseEquipUpdateTimeWatermark(shard.LastEquipUpdateTime)
	s.raiseItemUpdateTimeWatermark(shard.LastItemUpdateTime)
	s.raiseSuperCatBallUpdateTimeWatermark(shard.LastSuperCatBallUpdateTime)
	s.raiseArmorGirlUpdateTimeWatermark(shard.LastArmorGirlUpdateTime)
}

// loadShardSnapshotsForPath 在锁外逐个读盘，供 Load 合并用。
//
// 只加载规范名 <uid>.db；其它文件（旧账号名分片、_orphans.db 等）不读，
// 只告警一次提示人工处理；子目录一律跳过。
func loadShardSnapshotsForPath(snapshotPath string) []*storeSnapshot {
	dir := shardDirForSnapshot(snapshotPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []*storeSnapshot
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".db") {
			continue
		}
		if _, ok := uidFromShardFileName(name); !ok {
			warnUnknownShard(dir, name)
			continue
		}
		shardSnap, hasData, err := loadSnapshotFromDB(filepath.Join(dir, name))
		if err != nil {
			log.Printf("[STORE] shard %s load failed: %v", name, err)
			continue
		}
		if !hasData || shardSnap == nil {
			continue
		}
		out = append(out, shardSnap)
	}
	return out
}
