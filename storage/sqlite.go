package storage

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"hash"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	_ "modernc.org/sqlite"
	"server/model"
)

// sqlite.go — SQLite 持久化后端（t2 迁移 + 行级差异增量落盘 + 单次全表扫描冷加载）。
//
// 设计：内存 Store 语义零变化，所有 handler/storage 读写路径不动；
// 表结构保持通用 KV 形态：kv_meta（计数器）+ kv_docs（域,键,JSON 值）。
//
// 写侧：通过 sqlite_pool.go 按文件路径复用已初始化 PRAGMA 的长连接 + 按路径细粒度锁，
// 首次落盘或检测到外部篡改（文件 size/mtime、WAL 指纹或 PRAGMA data_version 变化）时
// 全量重写并重建行哈希缓存；后续刷盘仅对新增/变更行执行 INSERT OR REPLACE、对删除行
// 执行 DELETE，零变化直接跳过。
//
// 读侧：loadSnapshotFromDB 用 1 次 SELECT kv_meta + 1 次 SELECT kv_docs 替代原先的
// 10+45 次单域查询，在内存中按 domain 分桶后交给 joinAcc 归并，100% 兼容旧整域行与可读切行。

const (
	domainAccounts      = "accounts"
	domainPlayers       = "players"
	domainPlayerByAcct  = "player_by_account"
	domainPlayerByName  = "player_by_name"
	domainTokenToUID    = "token_to_uid"
	domainAccountTokens = "account_tokens"
	domainArmorGirls    = "armor_girls"
	// domainSupportGirls 存支援战姬库存（t3），与普通战姬库存分表存放。
	domainSupportGirls      = "support_girls"
	domainFormations        = "formations"
	domainAutoSkillNames    = "auto_skill_names"
	domainDIYGroups         = "diy_groups"
	domainPowerBuyCounts    = "power_buy_counts"
	domainClaimedExpT       = "claimed_exp_tasks"
	domainClaimedExpS       = "claimed_exp_scores"
	domainRedPointReads     = "red_point_reads"
	domainPveStates         = "pve_states"
	domainEquips            = "equips"
	domainStones            = "stones"
	domainItems             = "items"
	domainTasks             = "tasks"
	domainMails             = "mails"
	domainHandbook          = "handbook"
	domainPurchases         = "purchases"
	domainStoreRefresh      = "store_refreshes"
	domainGacha             = "gacha"
	domainFriends           = "friends"
	domainChatHistory       = "chat_history"
	domainHomeStates        = "home_states"
	domainPlayerSigns       = "player_signs"
	domainPlayerPrestige    = "player_prestiges"
	domainEquipPreinstalls  = "equip_preinstalls"
	domainPassStates        = "pass_states"
	domainMallExt           = "mall_ext"
	domainTaskCounters      = "task_counters"
	domainSuperCatBalls     = "super_cat_balls"
	domainArmorGirlWeapons  = "armor_girl_weapons"
	domainGuilds            = "guilds"
	domainPlayerGuild       = "player_guild"
	domainGuildJoinCds      = "guild_join_cds"
	domainAutoBattleConfigs = "auto_battle_configs"
	domainNineTaskStates    = "nine_task_states"
	domainAgSocialStates    = "ag_social_states"
	domainActivityPvpStates = "activity_pvp_states"
	domainRecommendTeams    = "section_recommend_teams"
	domainWorldBossHistory  = "world_boss_history"
	domainWorldBossLinkView = "world_boss_link_view"
)

const domainActivityExt = "activity_ext"

const (
	metaNextUID                = "next_uid"
	metaNextAGUID              = "next_aguid"
	metaNextTempUID            = "next_temp_uid"
	metaLastEquipUpdate        = "last_equip_update_time"
	metaLastItemUpdate         = "last_item_update_time"
	metaNextSuperCatBallID     = "next_super_cat_ball_id"
	metaLastSuperCatBallUpdate = "last_super_cat_ball_update_time"
	metaLastArmorGirlUpdate    = "last_armor_girl_update_time"
	metaRankSeedReset          = "rank_seed_reset_v1"
	metaStarterLockNormalized  = "starter_lock_normalized_v1"
	metaNextGuildID            = "next_guild_id"
	metaSchemaVersion          = "schema_version"
)

// CurrentStorageSchemaVersion is the current monotonic schema version for one-time
// startup storage migrations persisted in global kv_meta ("schema_version").
const CurrentStorageSchemaVersion int32 = 1

const sqliteSchema = `
CREATE TABLE IF NOT EXISTS kv_meta(k TEXT PRIMARY KEY, v TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS kv_docs(domain TEXT NOT NULL, dkey TEXT NOT NULL, val TEXT NOT NULL, PRIMARY KEY(domain, dkey));
`

// DBPathForTest 返回当前快照路径对应的 SQLite 文件路径（测试断言落盘用）。
func DBPathForTest() string {
	return dbPathFor(snapshotFile())
}

// WriteSnapshotJSONFixtureForTest 把一份 storeSnapshot JSON 直接写进该快照路径对应的
// SQLite 库（测试夹具用）。2026-11-04「全面换代」后不再支持 JSON 快照导入，
// 单测改用本函数造库：语义等价于「这个库本来就是旧版本写出来的」。
func WriteSnapshotJSONFixtureForTest(snapshotPath string, data []byte) error {
	snap := &storeSnapshot{}
	if err := json.Unmarshal(data, snap); err != nil {
		return fmt.Errorf("decode snapshot fixture: %w", err)
	}
	return saveSnapshotToDB(dbPathFor(snapshotPath), snap)
}

func queryDBCounts(dbPath string) (docs, metas int, err error) {
	unlock := lockDBPath(dbPath)
	defer unlock()

	db, _, pooled := getExistingPooledSQLiteLocked(dbPath)
	if !pooled {
		var openErr error
		db, openErr = openSQLite(dbPath)
		if openErr != nil {
			return -2, -2, openErr
		}
		defer db.Close()
	}
	if qerr := db.QueryRow("SELECT COUNT(*) FROM kv_docs").Scan(&docs); qerr != nil {
		return -3, -3, qerr
	}
	if qerr := db.QueryRow("SELECT COUNT(*) FROM kv_meta").Scan(&metas); qerr != nil {
		return -4, -4, qerr
	}
	return docs, metas, nil
}

// DBCountsForTest 返回全局库 + 全部分片的 kv_docs 总行数与全局 kv_meta 行数
// （-1 表示全局文件不存在）。t3 分片后全局库仅存索引，docs 必然变小，
// 故汇总分片以保留「flush 未提交 vs 提交了但 Load 不可见」的取证语义。
func DBCountsForTest() (docs, metas int) {
	dbPath := dbPathFor(snapshotFile())
	if _, err := os.Stat(dbPath); err != nil {
		return -1, -1
	}
	d, m, err := queryDBCounts(dbPath)
	if err != nil {
		return d, m
	}
	docs, metas = d, m

	// 累加各账号分片的 docs（metas 以全局为准，分片 metas 仅作调试副本）。
	dir := shardDirForSnapshot(snapshotFile())
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if len(name) < 4 {
				continue
			}
			lower := strings.ToLower(name)
			if len(lower) < 3 || lower[len(lower)-3:] != ".db" {
				continue
			}
			sd, _, serr := queryDBCounts(dbPathForShardFile(dir, name))
			if serr == nil && sd > 0 {
				docs += sd
			}
		}
	}
	return docs, metas
}

// ShardMetaCountForTest 返回某玩家分片的 kv_meta 行数（-1 文件不存在）。
// 一人一库的分片只存该玩家的私有数据，进程级计数器/水位属于全局库，
// 因此正常情况必须恒为 0。
func ShardMetaCountForTest(uid int32) int {
	path := shardPathForUID(snapshotFile(), uid)
	if _, err := os.Stat(path); err != nil {
		return -1
	}
	unlock := lockDBPath(path)
	defer unlock()

	db, _, pooled := getExistingPooledSQLiteLocked(path)
	if !pooled {
		var err error
		db, err = openSQLite(path)
		if err != nil {
			return -2
		}
		defer db.Close()
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM kv_meta").Scan(&n); err != nil {
		return -3
	}
	return n
}

// dbPathForShardFile 拼接分片目录下的 shard 文件全路径（DBCounts 内部用）。
func dbPathForShardFile(dir, name string) string {
	if filepath.Dir(filepath.Join(dir, name)) == dir {
		return filepath.Join(dir, name)
	}
	return filepath.Join(dir, filepath.Base(name))
}

// dbPathFor 把快照路径映射到 SQLite 文件路径：.json -> .db，其它直接加 .db 后缀。
func dbPathFor(snapshotPath string) string {
	if strings.HasSuffix(strings.ToLower(snapshotPath), ".json") {
		ext := filepath.Ext(snapshotPath)
		return strings.TrimSuffix(snapshotPath, ext) + ".db"
	}
	return snapshotPath + ".db"
}

func openSQLite(dbPath string) (*sql.DB, error) {
	if dir := filepath.Dir(dbPath); dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec("PRAGMA busy_timeout=10000"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec("PRAGMA synchronous=NORMAL"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec("PRAGMA temp_store=MEMORY"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec("PRAGMA cache_size=-8000"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(sqliteSchema); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

type encodedKVDoc struct {
	domain string
	dkey   string
	val    string
	sig    rowValSig
}

type encodedKVMeta struct {
	k   string
	v   string
	sig rowValSig
}

type encodedDBSnapshot struct {
	meta       []encodedKVMeta
	docs       []encodedKVDoc
	sum        [32]byte
	uniqueKeys bool
}

func appendEncodedStringMap[V any](enc *encodedDBSnapshot, domain string, m map[string]V) error {
	if len(m) == 0 {
		return nil
	}
	for _, k := range sortedStringKeys(m) {
		raw, err := json.Marshal(m[k])
		if err != nil {
			return err
		}
		valStr := string(raw)
		enc.docs = append(enc.docs, encodedKVDoc{
			domain: domain,
			dkey:   k,
			val:    valStr,
			sig:    hashRowVal(valStr),
		})
	}
	return nil
}

func appendEncodedIntMap[V any](enc *encodedDBSnapshot, domain string, m map[int32]V, compact bool) error {
	if len(m) == 0 {
		return nil
	}
	emit := func(dkey string, val any) error {
		valStr, err := encodeValString(val, compact)
		if err != nil {
			return err
		}
		enc.docs = append(enc.docs, encodedKVDoc{
			domain: domain,
			dkey:   dkey,
			val:    valStr,
			sig:    hashRowVal(valStr),
		})
		return nil
	}
	for _, uid := range sortedInt32Keys(m) {
		if err := splitValue(strconv.FormatInt(int64(uid), 10), m[uid], emit); err != nil {
			return fmt.Errorf("domain %s uid %d: %w", domain, uid, err)
		}
	}
	return nil
}

func writeStringToHash(h hash.Hash, s string) {
	if len(s) == 0 {
		return
	}
	_, _ = h.Write(unsafe.Slice(unsafe.StringData(s), len(s)))
}

// encodeSnapshotToDBRows 将 storeSnapshot 一次性序列化为不可变的 SQLite 行集合与确定性摘要，
// 消除 RLock 下的 JSON Marshal+Unmarshal 深拷贝以及锁外二次 Marshal。
func encodeSnapshotToDBRows(snap *storeSnapshot, writeMeta bool) (*encodedDBSnapshot, error) {
	if snap == nil {
		snap = &storeSnapshot{}
	}
	compact := isCompactSaveJSON()
	enc := &encodedDBSnapshot{
		docs: make([]encodedKVDoc, 0, 64),
	}
	if writeMeta {
		metas := []struct {
			k string
			v int64
		}{
			{metaNextUID, int64(snap.NextUID)},
			{metaNextAGUID, int64(snap.NextAGUID)},
			{metaNextTempUID, int64(snap.NextTempUID)},
			{metaLastEquipUpdate, snap.LastEquipUpdateTime},
			{metaLastItemUpdate, snap.LastItemUpdateTime},
			{metaNextSuperCatBallID, int64(snap.NextSuperCatBallID)},
			{metaLastSuperCatBallUpdate, snap.LastSuperCatBallUpdateTime},
			{metaLastArmorGirlUpdate, snap.LastArmorGirlUpdateTime},
			{metaRankSeedReset, rankSeedResetMetaValue(snap.RankSeedReset)},
			{metaStarterLockNormalized, starterLockNormalizedMetaValue(snap.StarterLockNormalized)},
			{metaNextGuildID, int64(snap.NextGuildID)},
			{metaSchemaVersion, int64(snap.SchemaVersion)},
		}
		enc.meta = make([]encodedKVMeta, 0, len(metas))
		for _, kv := range metas {
			vs := strconv.FormatInt(kv.v, 10)
			enc.meta = append(enc.meta, encodedKVMeta{k: kv.k, v: vs, sig: hashRowVal(vs)})
		}
	}

	if err := appendEncodedStringMap(enc, domainAccounts, snap.Accounts); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainPlayers, snap.Players, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedStringMap(enc, domainPlayerByAcct, snap.PlayerByAccount); err != nil {
		return nil, err
	}
	if err := appendEncodedStringMap(enc, domainPlayerByName, snap.PlayerByName); err != nil {
		return nil, err
	}
	if err := appendEncodedStringMap(enc, domainTokenToUID, snap.TokenToUID); err != nil {
		return nil, err
	}
	if err := appendEncodedStringMap(enc, domainAccountTokens, snap.AccountTokens); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainArmorGirls, snap.PlayerArmorGirls, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainSupportGirls, snap.PlayerSupportGirls, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainFormations, snap.PlayerFormations, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainAutoSkillNames, snap.PlayerAutoSkillNames, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainDIYGroups, snap.PlayerDIYGroups, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainPowerBuyCounts, snap.PowerBuyCounts, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainClaimedExpT, snap.ClaimedExpTasks, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainClaimedExpS, snap.ClaimedExpScores, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainRedPointReads, snap.RedPointReads, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainPveStates, snap.PlayerPveStates, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainEquips, snap.PlayerEquips, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainStones, snap.PlayerStones, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainItems, snap.PlayerItems, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainTasks, snap.PlayerTasks, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainMails, snap.PlayerMails, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainHandbook, snap.PlayerHandbook, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainPurchases, snap.PlayerPurchases, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainStoreRefresh, snap.StoreRefreshes, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainGacha, snap.PlayerGacha, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainFriends, snap.PlayerFriends, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainChatHistory, snap.ChatHistory, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainHomeStates, snap.HomeStates, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainSuperCatBalls, snap.PlayerSuperCatBalls, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainArmorGirlWeapons, snap.PlayerArmorGirlWeapons, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainPlayerSigns, snap.PlayerSigns, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainPlayerPrestige, snap.PlayerPrestiges, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainEquipPreinstalls, snap.PlayerEquipPreinstalls, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainPassStates, snap.PassStates, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainMallExt, snap.MallExtStates, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainActivityExt, snap.ActivityExtClaims, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainTaskCounters, snap.TaskCounters, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainNineTaskStates, snap.NineTaskStates, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainAgSocialStates, snap.AgSocialStates, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainActivityPvpStates, snap.ActivityPvpStates, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainGuilds, snap.Guilds, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainPlayerGuild, snap.PlayerGuild, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainGuildJoinCds, snap.GuildJoinCds, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainAutoBattleConfigs, snap.PlayerAutoBattleConfigs, compact); err != nil {
		return nil, err
	}
	if err := appendEncodedIntMap(enc, domainRecommendTeams, snap.SectionRecommendTeams, compact); err != nil {
		return nil, err
	}
	if len(snap.WorldBossHistory) > 0 {
		emit := func(dkey string, val any) error {
			valStr, err := encodeValString(val, compact)
			if err != nil {
				return err
			}
			enc.docs = append(enc.docs, encodedKVDoc{
				domain: domainWorldBossHistory,
				dkey:   dkey,
				val:    valStr,
				sig:    hashRowVal(valStr),
			})
			return nil
		}
		if err := splitValue("periods", snap.WorldBossHistory, emit); err != nil {
			return nil, fmt.Errorf("domain %s: %w", domainWorldBossHistory, err)
		}
	}
	if snap.WorldBossLinkView != nil {
		valStr, err := encodeValString(snap.WorldBossLinkView, compact)
		if err != nil {
			return nil, fmt.Errorf("domain %s: %w", domainWorldBossLinkView, err)
		}
		enc.docs = append(enc.docs, encodedKVDoc{
			domain: domainWorldBossLinkView,
			dkey:   "current",
			val:    valStr,
			sig:    hashRowVal(valStr),
		})
	}

	h := sha256.New()
	var sep [1]byte
	for _, m := range enc.meta {
		writeStringToHash(h, m.k)
		sep[0] = '='
		_, _ = h.Write(sep[:])
		writeStringToHash(h, m.v)
		sep[0] = '\n'
		_, _ = h.Write(sep[:])
	}
	for _, d := range enc.docs {
		writeStringToHash(h, d.domain)
		sep[0] = 0
		_, _ = h.Write(sep[:])
		writeStringToHash(h, d.dkey)
		_, _ = h.Write(sep[:])
		writeStringToHash(h, d.val)
		sep[0] = '\n'
		_, _ = h.Write(sep[:])
	}
	copy(enc.sum[:], h.Sum(nil))
	enc.uniqueKeys = true
	return enc, nil
}

// saveEncodedDB 将预编码好的不可变快照行集合写入 SQLite：
//   - 首次写入或外部篡改安全阀触发时执行单事务整表重写并建立行哈希缓存；
//   - 后续刷盘基于 (domain, dkey) -> rowValSig 仅对新增/变更行执行 INSERT OR REPLACE、
//     对已删行执行 DELETE，零变更直接跳过事务。
func saveEncodedDB(dbPath string, enc *encodedDBSnapshot) error {
	return saveEncodedDBMode(dbPath, enc, false)
}

func saveEncodedDBMode(dbPath string, enc *encodedDBSnapshot, forceFull bool) error {
	if enc == nil {
		enc = &encodedDBSnapshot{}
	}
	start := time.Now()
	key := cleanDBPath(dbPath)
	unlock := lockDBPathKey(key)
	defer unlock()

	preFP, fileExists := statDBFingerprint(dbPath)
	cached := getRowCacheKey(key)

	// Check closed-handle header version BEFORE opening SQLite (opening in WAL mode may touch sidecars).
	closedDeltaOK := false
	if !forceFull && fileExists && cached != nil && cached.connID == 0 &&
		preFP.valid && !preFP.walExists && !cached.fingerprint.walExists &&
		preFP == cached.fingerprint && cached.hasHeaderVer {
		if cc, vvf, hvOK := readSQLiteHeaderVersion(dbPath); hvOK && cc == cached.changeCounter && vvf == cached.versionValidFor {
			closedDeltaOK = true
		}
	}

	db, connID, isNewConn, err := acquirePooledSQLiteLocked(dbPath)
	if err != nil {
		return err
	}

	canDelta := false
	if !forceFull && fileExists && cached != nil && preFP.valid {
		if !isNewConn && cached.connID != 0 && cached.connID == connID && preFP == cached.fingerprint {
			curDV, dvErr := querySQLiteDataVersion(db)
			if dvErr == nil && curDV == cached.dataVersion {
				canDelta = true
			}
		} else if isNewConn && closedDeltaOK {
			canDelta = true
		}
	}
	if !canDelta && !isNewConn && cached != nil && (!fileExists || preFP != cached.fingerprint) {
		db, connID, err = reopenPooledSQLiteLocked(dbPath)
		if err != nil {
			forgetRowCacheKey(key)
			return err
		}
	}

	if canDelta {
		return commitDeltaEncodedDBLocked(db, dbPath, key, connID, enc, cached, start)
	}
	return commitFullEncodedDBLocked(db, dbPath, key, connID, enc, start)
}

func docSigOf(doc encodedKVDoc) rowValSig {
	if doc.sig.size == len(doc.val) && (doc.sig.h1 != 0 || doc.sig.h2 != 0) {
		return doc.sig
	}
	return hashRowVal(doc.val)
}

func metaSigOf(kv encodedKVMeta) rowValSig {
	if kv.sig.size == len(kv.v) && (kv.sig.h1 != 0 || kv.sig.h2 != 0) {
		return kv.sig
	}
	return hashRowVal(kv.v)
}

func commitDeltaEncodedDBLocked(
	db *sql.DB,
	dbPath, key string,
	connID uint64,
	enc *encodedDBSnapshot,
	cached *dbRowCacheEntry,
	start time.Time,
) error {
	// 1. Diff kv_meta
	var newMetaHashes map[string]rowValSig
	var metaUpserts []encodedKVMeta
	var metaDeletes []string
	if len(enc.meta) > 0 || len(cached.metaHashes) > 0 {
		newMetaHashes = make(map[string]rowValSig, len(enc.meta))
		matchedMeta := 0
		for _, kv := range enc.meta {
			sig := metaSigOf(kv)
			if _, dup := newMetaHashes[kv.k]; !dup {
				if oldSig, existed := cached.metaHashes[kv.k]; existed {
					matchedMeta++
					if oldSig != sig {
						metaUpserts = append(metaUpserts, kv)
					}
				} else {
					metaUpserts = append(metaUpserts, kv)
				}
			} else {
				metaUpserts = append(metaUpserts, kv)
			}
			newMetaHashes[kv.k] = sig
		}
		if matchedMeta < len(cached.metaHashes) {
			metaDeletes = make([]string, 0, len(cached.metaHashes)-matchedMeta)
			for k := range cached.metaHashes {
				if _, keep := newMetaHashes[k]; !keep {
					metaDeletes = append(metaDeletes, k)
				}
			}
		}
	}

	// 2. Diff kv_docs
	// Fast path for encodeSnapshotToDBRows (uniqueKeys=true): avoid reallocating the full
	// docHashes map on every delta flush; only allocate a seen map when deletions exist.
	var newDocHashes map[docRowKey]rowValSig
	var docUpserts []encodedKVDoc
	var docDeletes []docRowKey
	inPlaceDocs := false
	if enc.uniqueKeys {
		matchedDocs := 0
		for _, doc := range enc.docs {
			rk := docRowKey{domain: doc.domain, dkey: doc.dkey}
			sig := docSigOf(doc)
			if oldSig, existed := cached.docHashes[rk]; existed {
				matchedDocs++
				if oldSig != sig {
					docUpserts = append(docUpserts, doc)
				}
			} else {
				docUpserts = append(docUpserts, doc)
			}
		}
		if matchedDocs == len(cached.docHashes) {
			inPlaceDocs = true
		} else {
			newDocHashes = make(map[docRowKey]rowValSig, len(enc.docs))
			for _, doc := range enc.docs {
				newDocHashes[docRowKey{domain: doc.domain, dkey: doc.dkey}] = docSigOf(doc)
			}
			docDeletes = make([]docRowKey, 0, len(cached.docHashes)-matchedDocs)
			for rk := range cached.docHashes {
				if _, keep := newDocHashes[rk]; !keep {
					docDeletes = append(docDeletes, rk)
				}
			}
		}
	} else {
		newDocHashes = make(map[docRowKey]rowValSig, len(enc.docs))
		matchedDocs := 0
		for _, doc := range enc.docs {
			rk := docRowKey{domain: doc.domain, dkey: doc.dkey}
			sig := docSigOf(doc)
			if _, dup := newDocHashes[rk]; !dup {
				if oldSig, existed := cached.docHashes[rk]; existed {
					matchedDocs++
					if oldSig != sig {
						docUpserts = append(docUpserts, doc)
					}
				} else {
					docUpserts = append(docUpserts, doc)
				}
			} else {
				docUpserts = append(docUpserts, doc)
			}
			newDocHashes[rk] = sig
		}
		if matchedDocs < len(cached.docHashes) {
			docDeletes = make([]docRowKey, 0, len(cached.docHashes)-matchedDocs)
			for rk := range cached.docHashes {
				if _, keep := newDocHashes[rk]; !keep {
					docDeletes = append(docDeletes, rk)
				}
			}
		}
	}

	// 3. Zero-delta short-circuit: avoid SQLite transaction completely.
	// If this call resumed from a closed-handle cache entry (cached.connID == 0 -> connID),
	// bind the cache metadata to the newly pooled connection so subsequent writes stay in delta mode.
	if len(metaUpserts) == 0 && len(metaDeletes) == 0 && len(docUpserts) == 0 && len(docDeletes) == 0 {
		if cached.connID != connID {
			if curDV, dvErr := querySQLiteDataVersion(db); dvErr == nil {
				if postFP, fpOK := statDBFingerprint(dbPath); fpOK {
					updated := *cached
					updated.connID = connID
					updated.dataVersion = curDV
					updated.fingerprint = postFP
					updated.hasHeaderVer = false
					setRowCacheKey(key, &updated)
				}
			}
		}
		recordFlushMetrics(true, true, 0, 0, len(enc.docs), time.Since(start))
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		closeSQLitePoolEntryLocked(key)
		return err
	}
	rollback := func(err error) error {
		_ = tx.Rollback()
		closeSQLitePoolEntryLocked(key)
		return err
	}

	if len(metaDeletes) == 1 {
		if _, err := tx.Exec("DELETE FROM kv_meta WHERE k = ?", metaDeletes[0]); err != nil {
			return rollback(err)
		}
	} else if len(metaDeletes) > 1 {
		stmt, err := tx.Prepare("DELETE FROM kv_meta WHERE k = ?")
		if err != nil {
			return rollback(err)
		}
		for _, k := range metaDeletes {
			if _, err := stmt.Exec(k); err != nil {
				_ = stmt.Close()
				return rollback(err)
			}
		}
		if err := stmt.Close(); err != nil {
			return rollback(err)
		}
	}

	if len(metaUpserts) == 1 {
		if _, err := tx.Exec("INSERT OR REPLACE INTO kv_meta(k, v) VALUES(?, ?)", metaUpserts[0].k, metaUpserts[0].v); err != nil {
			return rollback(err)
		}
	} else if len(metaUpserts) > 1 {
		stmt, err := tx.Prepare("INSERT OR REPLACE INTO kv_meta(k, v) VALUES(?, ?)")
		if err != nil {
			return rollback(err)
		}
		for _, kv := range metaUpserts {
			if _, err := stmt.Exec(kv.k, kv.v); err != nil {
				_ = stmt.Close()
				return rollback(err)
			}
		}
		if err := stmt.Close(); err != nil {
			return rollback(err)
		}
	}

	if len(docDeletes) == 1 {
		if _, err := tx.Exec("DELETE FROM kv_docs WHERE domain = ? AND dkey = ?", docDeletes[0].domain, docDeletes[0].dkey); err != nil {
			return rollback(err)
		}
	} else if len(docDeletes) > 1 {
		stmt, err := tx.Prepare("DELETE FROM kv_docs WHERE domain = ? AND dkey = ?")
		if err != nil {
			return rollback(err)
		}
		for _, rk := range docDeletes {
			if _, err := stmt.Exec(rk.domain, rk.dkey); err != nil {
				_ = stmt.Close()
				return rollback(err)
			}
		}
		if err := stmt.Close(); err != nil {
			return rollback(err)
		}
	}

	if len(docUpserts) == 1 {
		d := docUpserts[0]
		if _, err := tx.Exec("INSERT OR REPLACE INTO kv_docs(domain, dkey, val) VALUES(?, ?, ?)", d.domain, d.dkey, d.val); err != nil {
			return rollback(err)
		}
	} else if len(docUpserts) > 1 {
		stmt, err := tx.Prepare("INSERT OR REPLACE INTO kv_docs(domain, dkey, val) VALUES(?, ?, ?)")
		if err != nil {
			return rollback(err)
		}
		for _, d := range docUpserts {
			if _, err := stmt.Exec(d.domain, d.dkey, d.val); err != nil {
				_ = stmt.Close()
				return rollback(err)
			}
		}
		if err := stmt.Close(); err != nil {
			return rollback(err)
		}
	}

	if err := tx.Commit(); err != nil {
		closeSQLitePoolEntryLocked(key)
		return err
	}
	// Rely on SQLite native WAL mode (synchronous=NORMAL + wal_autocheckpoint=1000) for hot
	// delta commits instead of forcing a full synchronous checkpoint on every single-row write.
	// Full rewrites, Save(), VACUUM INTO, and CloseSQLitePool still checkpoint cleanly into .db.
	if inPlaceDocs {
		docMap := cached.docHashes
		if docMap == nil && len(docUpserts) > 0 {
			docMap = make(map[docRowKey]rowValSig, len(docUpserts))
		}
		for _, doc := range docUpserts {
			docMap[docRowKey{domain: doc.domain, dkey: doc.dkey}] = docSigOf(doc)
		}
		newDocHashes = docMap
	}

	curDV, dvErr := querySQLiteDataVersion(db)
	postFP, fpOK := statDBFingerprint(dbPath)
	if dvErr == nil && fpOK {
		setRowCacheKey(key, &dbRowCacheEntry{
			metaHashes:  newMetaHashes,
			docHashes:   newDocHashes,
			fingerprint: postFP,
			dataVersion: curDV,
			connID:      connID,
		})
	} else {
		forgetRowCacheKey(key)
	}

	skipped := len(enc.docs) - len(docUpserts)
	if skipped < 0 {
		skipped = 0
	}
	recordFlushMetrics(true, false, len(docUpserts), len(docDeletes), skipped, time.Since(start))
	return nil
}

func commitFullEncodedDBLocked(
	db *sql.DB,
	dbPath, key string,
	connID uint64,
	enc *encodedDBSnapshot,
	start time.Time,
) error {
	var newMetaHashes map[string]rowValSig
	if len(enc.meta) > 0 {
		newMetaHashes = make(map[string]rowValSig, len(enc.meta))
		for _, kv := range enc.meta {
			newMetaHashes[kv.k] = metaSigOf(kv)
		}
	}
	newDocHashes := make(map[docRowKey]rowValSig, len(enc.docs))
	for _, doc := range enc.docs {
		newDocHashes[docRowKey{domain: doc.domain, dkey: doc.dkey}] = docSigOf(doc)
	}

	tx, err := db.Begin()
	if err != nil {
		closeSQLitePoolEntryLocked(key)
		return err
	}
	rollback := func(err error) error {
		_ = tx.Rollback()
		closeSQLitePoolEntryLocked(key)
		return err
	}
	if _, err := tx.Exec("DELETE FROM kv_docs"); err != nil {
		return rollback(err)
	}
	if _, err := tx.Exec("DELETE FROM kv_meta"); err != nil {
		return rollback(err)
	}
	if len(enc.meta) > 0 {
		mstmt, err := tx.Prepare("INSERT INTO kv_meta(k, v) VALUES(?, ?)")
		if err != nil {
			return rollback(err)
		}
		for _, kv := range enc.meta {
			if _, err := mstmt.Exec(kv.k, kv.v); err != nil {
				_ = mstmt.Close()
				return rollback(err)
			}
		}
		if err := mstmt.Close(); err != nil {
			return rollback(err)
		}
	}
	if len(enc.docs) > 0 {
		dstmt, err := tx.Prepare("INSERT INTO kv_docs(domain, dkey, val) VALUES(?, ?, ?)")
		if err != nil {
			return rollback(err)
		}
		for _, doc := range enc.docs {
			if _, err := dstmt.Exec(doc.domain, doc.dkey, doc.val); err != nil {
				_ = dstmt.Close()
				return rollback(err)
			}
		}
		if err := dstmt.Close(); err != nil {
			return rollback(err)
		}
	}
	if err := tx.Commit(); err != nil {
		closeSQLitePoolEntryLocked(key)
		return err
	}
	_, _ = db.Exec("PRAGMA wal_checkpoint(PASSIVE)")

	curDV, dvErr := querySQLiteDataVersion(db)
	postFP, fpOK := statDBFingerprint(dbPath)
	if dvErr == nil && fpOK {
		setRowCacheKey(key, &dbRowCacheEntry{
			metaHashes:  newMetaHashes,
			docHashes:   newDocHashes,
			fingerprint: postFP,
			dataVersion: curDV,
			connID:      connID,
		})
	} else {
		forgetRowCacheKey(key)
	}

	recordFlushMetrics(false, false, len(enc.docs), 0, 0, time.Since(start))
	log.Printf("[STORE] saved sqlite snapshot: %d doc rows to %s", len(enc.docs), dbPath)
	return nil
}

// saveSnapshotToDB 把 storeSnapshot 全量写入 SQLite 并释放连接句柄（测试夹具入口）。
func saveSnapshotToDB(dbPath string, snap *storeSnapshot) error {
	return saveSnapshotToDBWithMeta(dbPath, snap, true)
}

// saveSnapshotToDBWithMeta 同 saveSnapshotToDB，但可关闭 kv_meta 写入。
// 写完后立即释放该路径的连接池句柄，避免测试夹具在 Windows 上立刻覆写 sidecar 或删除 TempDir 时报占用。
func saveSnapshotToDBWithMeta(dbPath string, snap *storeSnapshot, writeMeta bool) error {
	enc, err := encodeSnapshotToDBRows(snap, writeMeta)
	if err != nil {
		return err
	}
	err = saveEncodedDB(dbPath, enc)
	CloseSQLitePool(dbPath)
	return err
}

func metaIntFromMap(metaMap map[string]string, k string) (int64, error) {
	s, ok := metaMap[k]
	if !ok {
		return 0, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("meta %s=%q: %w", k, s, err)
	}
	return n, nil
}

// loadSnapshotFromDB 从 SQLite 重建 storeSnapshot（单次全表扫描：1 次 kv_meta + 1 次 kv_docs）。
// hasData=false 表示 DB 文件不存在或两表皆空（新库）。
func loadSnapshotFromDB(dbPath string) (snap *storeSnapshot, hasData bool, err error) {
	unlock := lockDBPath(dbPath)
	defer unlock()

	if _, statErr := os.Stat(dbPath); statErr != nil {
		if os.IsNotExist(statErr) {
			return nil, false, nil
		}
		return nil, false, statErr
	}

	db, _, pooled := getExistingPooledSQLiteLocked(dbPath)
	if !pooled {
		db, err = openSQLite(dbPath)
		if err != nil {
			return nil, false, err
		}
		defer db.Close()
	}

	// 1) 单次读取全部 kv_meta
	metaMap := make(map[string]string, 16)
	mrows, err := db.Query("SELECT k, v FROM kv_meta")
	if err != nil {
		return nil, false, err
	}
	for mrows.Next() {
		var k, v string
		if err := mrows.Scan(&k, &v); err != nil {
			_ = mrows.Close()
			return nil, false, err
		}
		metaMap[k] = v
	}
	if err := mrows.Err(); err != nil {
		_ = mrows.Close()
		return nil, false, err
	}
	if err := mrows.Close(); err != nil {
		return nil, false, err
	}

	// 2) 单次全表扫描 kv_docs 并按 domain 内存分桶
	docsByDomain := make(map[string][]rawKVRow, 48)
	drows, err := db.Query("SELECT domain, dkey, val FROM kv_docs")
	if err != nil {
		return nil, false, err
	}
	docs := 0
	for drows.Next() {
		var domain, dkey, val string
		if err := drows.Scan(&domain, &dkey, &val); err != nil {
			_ = drows.Close()
			return nil, false, err
		}
		docsByDomain[domain] = append(docsByDomain[domain], rawKVRow{dkey: dkey, val: val})
		docs++
	}
	if err := drows.Err(); err != nil {
		_ = drows.Close()
		return nil, false, err
	}
	if err := drows.Close(); err != nil {
		return nil, false, err
	}

	if docs == 0 && len(metaMap) == 0 {
		return nil, false, nil
	}

	snap = &storeSnapshot{}
	var n int64
	if n, err = metaIntFromMap(metaMap, metaNextUID); err != nil {
		return nil, false, err
	}
	snap.NextUID = int32(n)
	if n, err = metaIntFromMap(metaMap, metaNextAGUID); err != nil {
		return nil, false, err
	}
	snap.NextAGUID = int32(n)
	if n, err = metaIntFromMap(metaMap, metaNextTempUID); err != nil {
		return nil, false, err
	}
	snap.NextTempUID = int32(n)
	if snap.LastEquipUpdateTime, err = metaIntFromMap(metaMap, metaLastEquipUpdate); err != nil {
		return nil, false, err
	}
	if snap.LastItemUpdateTime, err = metaIntFromMap(metaMap, metaLastItemUpdate); err != nil {
		return nil, false, err
	}
	if n, err = metaIntFromMap(metaMap, metaNextSuperCatBallID); err != nil {
		return nil, false, err
	}
	snap.NextSuperCatBallID = int32(n)
	if snap.LastSuperCatBallUpdateTime, err = metaIntFromMap(metaMap, metaLastSuperCatBallUpdate); err != nil {
		return nil, false, err
	}
	if snap.LastArmorGirlUpdateTime, err = metaIntFromMap(metaMap, metaLastArmorGirlUpdate); err != nil {
		return nil, false, err
	}
	if n, err = metaIntFromMap(metaMap, metaRankSeedReset); err != nil {
		return nil, false, err
	}
	snap.RankSeedReset = n != 0
	if n, err = metaIntFromMap(metaMap, metaStarterLockNormalized); err != nil {
		return nil, false, err
	}
	snap.StarterLockNormalized = n != 0
	if n, err = metaIntFromMap(metaMap, metaNextGuildID); err != nil {
		return nil, false, err
	}
	snap.NextGuildID = int32(n)
	if n, err = metaIntFromMap(metaMap, metaSchemaVersion); err != nil {
		return nil, false, err
	}
	snap.SchemaVersion = int32(n)

	if snap.Accounts, err = decodeDomainStr[*model.Account](domainAccounts, docsByDomain[domainAccounts]); err != nil {
		return nil, false, err
	}
	if snap.Players, err = decodeDomainInt[*model.Player](domainPlayers, docsByDomain[domainPlayers]); err != nil {
		return nil, false, err
	}
	if snap.PlayerByAccount, err = decodeDomainStr[int32](domainPlayerByAcct, docsByDomain[domainPlayerByAcct]); err != nil {
		return nil, false, err
	}
	if snap.PlayerByName, err = decodeDomainStr[int32](domainPlayerByName, docsByDomain[domainPlayerByName]); err != nil {
		return nil, false, err
	}
	if snap.TokenToUID, err = decodeDomainStr[int32](domainTokenToUID, docsByDomain[domainTokenToUID]); err != nil {
		return nil, false, err
	}
	if snap.AccountTokens, err = decodeDomainStr[string](domainAccountTokens, docsByDomain[domainAccountTokens]); err != nil {
		return nil, false, err
	}
	if snap.PlayerArmorGirls, err = decodeDomainInt[[]*model.ArmorGirl](domainArmorGirls, docsByDomain[domainArmorGirls]); err != nil {
		return nil, false, err
	}
	if snap.PlayerSupportGirls, err = decodeDomainInt[[]*model.SupportGirl](domainSupportGirls, docsByDomain[domainSupportGirls]); err != nil {
		return nil, false, err
	}
	if snap.PlayerFormations, err = decodeDomainInt[[]*model.Formation](domainFormations, docsByDomain[domainFormations]); err != nil {
		return nil, false, err
	}
	if snap.PlayerAutoSkillNames, err = decodeDomainInt[map[int32]map[int32]string](domainAutoSkillNames, docsByDomain[domainAutoSkillNames]); err != nil {
		return nil, false, err
	}
	if snap.PlayerDIYGroups, err = decodeDomainInt[[]*model.DIYGroup](domainDIYGroups, docsByDomain[domainDIYGroups]); err != nil {
		return nil, false, err
	}
	if snap.PlayerPveStates, err = decodeDomainInt[*model.PlayerPveState](domainPveStates, docsByDomain[domainPveStates]); err != nil {
		return nil, false, err
	}
	if snap.PlayerEquips, err = decodeDomainInt[[]*model.PlayerEquip](domainEquips, docsByDomain[domainEquips]); err != nil {
		return nil, false, err
	}
	if snap.PlayerStones, err = decodeDomainInt[map[int32]int32](domainStones, docsByDomain[domainStones]); err != nil {
		return nil, false, err
	}
	if snap.PlayerItems, err = decodeDomainInt[map[int32]*model.PlayerItem](domainItems, docsByDomain[domainItems]); err != nil {
		return nil, false, err
	}
	if snap.PlayerTasks, err = decodeDomainInt[map[int32]*model.PlayerTaskProgress](domainTasks, docsByDomain[domainTasks]); err != nil {
		return nil, false, err
	}
	if snap.PlayerMails, err = decodeDomainInt[[]*model.PlayerMail](domainMails, docsByDomain[domainMails]); err != nil {
		return nil, false, err
	}
	if snap.PlayerHandbook, err = decodeDomainInt[map[int32]*model.PlayerHandbookGroup](domainHandbook, docsByDomain[domainHandbook]); err != nil {
		return nil, false, err
	}
	if snap.PlayerPurchases, err = decodeDomainInt[map[int32]map[int32]int32](domainPurchases, docsByDomain[domainPurchases]); err != nil {
		return nil, false, err
	}
	if snap.StoreRefreshes, err = decodeDomainInt[map[int32]int32](domainStoreRefresh, docsByDomain[domainStoreRefresh]); err != nil {
		return nil, false, err
	}
	if snap.PlayerGacha, err = decodeDomainInt[map[int32]*GachaPoolState](domainGacha, docsByDomain[domainGacha]); err != nil {
		return nil, false, err
	}
	if snap.PlayerFriends, err = decodeDomainInt[*FriendLists](domainFriends, docsByDomain[domainFriends]); err != nil {
		return nil, false, err
	}
	if snap.ChatHistory, err = decodeDomainInt[[]*model.ChatLogEntry](domainChatHistory, docsByDomain[domainChatHistory]); err != nil {
		return nil, false, err
	}
	if snap.HomeStates, err = decodeDomainInt[*HomeState](domainHomeStates, docsByDomain[domainHomeStates]); err != nil {
		return nil, false, err
	}
	if snap.PlayerSigns, err = decodeDomainInt[map[int32]*model.PlayerSignRecord](domainPlayerSigns, docsByDomain[domainPlayerSigns]); err != nil {
		return nil, false, err
	}
	if snap.PlayerEquipPreinstalls, err = decodeDomainInt[map[int32]*model.EquipPreinstall](domainEquipPreinstalls, docsByDomain[domainEquipPreinstalls]); err != nil {
		return nil, false, err
	}
	if snap.PlayerPrestiges, err = decodeDomainInt[map[int32]*model.PlayerPrestige](domainPlayerPrestige, docsByDomain[domainPlayerPrestige]); err != nil {
		return nil, false, err
	}
	if snap.PassStates, err = decodeDomainInt[*PassState](domainPassStates, docsByDomain[domainPassStates]); err != nil {
		return nil, false, err
	}
	if snap.MallExtStates, err = decodeDomainInt[*MallExtState](domainMallExt, docsByDomain[domainMallExt]); err != nil {
		return nil, false, err
	}
	if snap.TaskCounters, err = decodeDomainInt[map[string]int32](domainTaskCounters, docsByDomain[domainTaskCounters]); err != nil {
		return nil, false, err
	}
	if snap.NineTaskStates, err = decodeDomainInt[*NineTaskState](domainNineTaskStates, docsByDomain[domainNineTaskStates]); err != nil {
		return nil, false, err
	}
	if snap.ActivityExtClaims, err = decodeDomainInt[*ActivityExtClaims](domainActivityExt, docsByDomain[domainActivityExt]); err != nil {
		return nil, false, err
	}
	if snap.AgSocialStates, err = decodeDomainInt[*AgSocialState](domainAgSocialStates, docsByDomain[domainAgSocialStates]); err != nil {
		return nil, false, err
	}
	if snap.ActivityPvpStates, err = decodeDomainInt[*ActivityPvpState](domainActivityPvpStates, docsByDomain[domainActivityPvpStates]); err != nil {
		return nil, false, err
	}
	if snap.PlayerSuperCatBalls, err = decodeDomainInt[map[int32]*model.SuperCatBall](domainSuperCatBalls, docsByDomain[domainSuperCatBalls]); err != nil {
		return nil, false, err
	}
	if snap.PlayerArmorGirlWeapons, err = decodeDomainInt[map[int32]*model.ArmorGirlWeapon](domainArmorGirlWeapons, docsByDomain[domainArmorGirlWeapons]); err != nil {
		return nil, false, err
	}
	if snap.Guilds, err = decodeDomainInt[*model.GuildRecord](domainGuilds, docsByDomain[domainGuilds]); err != nil {
		return nil, false, err
	}
	if snap.PlayerGuild, err = decodeDomainInt[int32](domainPlayerGuild, docsByDomain[domainPlayerGuild]); err != nil {
		return nil, false, err
	}
	if snap.GuildJoinCds, err = decodeDomainInt[int64](domainGuildJoinCds, docsByDomain[domainGuildJoinCds]); err != nil {
		return nil, false, err
	}
	if snap.PlayerAutoBattleConfigs, err = decodeDomainInt[*AutoBattleConfig](domainAutoBattleConfigs, docsByDomain[domainAutoBattleConfigs]); err != nil {
		return nil, false, err
	}
	if snap.PowerBuyCounts, err = decodeDomainInt[map[int32]int32](domainPowerBuyCounts, docsByDomain[domainPowerBuyCounts]); err != nil {
		return nil, false, err
	}
	if snap.ClaimedExpTasks, err = decodeDomainInt[map[int32]bool](domainClaimedExpT, docsByDomain[domainClaimedExpT]); err != nil {
		return nil, false, err
	}
	if snap.ClaimedExpScores, err = decodeDomainInt[map[int32]bool](domainClaimedExpS, docsByDomain[domainClaimedExpS]); err != nil {
		return nil, false, err
	}
	if snap.RedPointReads, err = decodeDomainInt[map[int32]int64](domainRedPointReads, docsByDomain[domainRedPointReads]); err != nil {
		return nil, false, err
	}
	if snap.SectionRecommendTeams, err = decodeDomainInt[[]*model.RecommendTeamRecord](domainRecommendTeams, docsByDomain[domainRecommendTeams]); err != nil {
		return nil, false, err
	}
	if histByKey, err := decodeDomainStr[[]*model.WorldBossHistoryPeriod](domainWorldBossHistory, docsByDomain[domainWorldBossHistory]); err != nil {
		return nil, false, err
	} else if len(histByKey["periods"]) > 0 {
		snap.WorldBossHistory = histByKey["periods"]
	}
	if lvByKey, err := decodeDomainStr[*model.WorldBossLinkViewRecord](domainWorldBossLinkView, docsByDomain[domainWorldBossLinkView]); err != nil {
		return nil, false, err
	} else if lv := lvByKey["current"]; lv != nil {
		snap.WorldBossLinkView = lv
	}
	log.Printf("[STORE] loaded sqlite snapshot: %d doc rows from %s (accts=%d players=%d byAcct=%d byName=%d tok=%d acctTok=%d ags=%d fms=%d diy=%d pve=%d)",
		docs, dbPath, len(snap.Accounts), len(snap.Players), len(snap.PlayerByAccount), len(snap.PlayerByName),
		len(snap.TokenToUID), len(snap.AccountTokens), len(snap.PlayerArmorGirls), len(snap.PlayerFormations),
		len(snap.PlayerDIYGroups), len(snap.PlayerPveStates))
	return snap, true, nil
}

// vacuumSQLiteInto 使用 SQLite 原生 VACUUM INTO 将 srcDB 一致性热备份到 dstDB，
// 期间通过 WAL 快照隔离读，不锁写服内存状态、不产生 -wal/-shm 伴随文件。
// 执行前主动释放 srcDB/dstDB 的连接池句柄，确保 Windows 上热备与临时 staging 清理零占用。
func vacuumSQLiteInto(srcDB, dstDB string) error {
	unlock := lockTwoDBPaths(srcDB, dstDB)
	defer unlock()

	closeSQLitePoolEntryLocked(cleanDBPath(srcDB))
	closeSQLitePoolEntryLocked(cleanDBPath(dstDB))

	if _, err := os.Stat(srcDB); err != nil {
		return err
	}
	if dir := filepath.Dir(dstDB); dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	for _, stale := range []string{dstDB + "-wal", dstDB + "-shm", dstDB} {
		if err := os.Remove(stale); err != nil && !os.IsNotExist(err) {
			return err
		}
	}

	db, err := sql.Open("sqlite", srcDB)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout=10000"); err != nil {
		return err
	}
	if _, err := db.Exec("VACUUM INTO ?", dstDB); err != nil {
		return err
	}
	return nil
}
