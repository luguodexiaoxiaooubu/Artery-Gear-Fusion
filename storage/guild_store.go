package storage

// 公会域存储（t5）：M17 公会 / M18 公会Boss / M22 公会战。
//
// 为什么用「单事务视图」而不是每个协议一个方法：本域 62 条 C2S 大量是
// 读-改-写同一份 GUILDINFO（建会/审批/权限/宣发/任务/Boss/GVG 全部要回
// guildInfo 快照），逐协议铺方法会写出上百个几乎重复的加锁段。这里只在
// 域边界加两把锁：
//
//	GuildRead(fn)  读锁，fn 只读（可编码线包，不可改 map、不可存引用）
//	GuildTx(fn)    写锁，fn 内读改写；返回后统一 saveLocked() 防抖落盘
//
// 持久化：storeSnapshot.Guilds（guildID -> *model.GuildRecord）与
// storeSnapshot.PlayerGuild（uid -> guildID）走 SQLite 的 "guilds" /
// "player_guild" 域表；两者都是共享域（跨账号），只写全局库、不进账号分片
// （见 shard.go buildGlobalSnapshot）；NextGuildID 走 kv_meta。
//
// 多人兼容语义：GuildTx 是进程内串行点，等价官方「公会单点权威」——两个
// 客户端同时申请入会同公会，第二个必然看到第一个的结果（按到达序应用）。

import (
	mathrand "math/rand"
	"sort"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

// GuildWorld 是一次公会域事务/只读视图的根。
//
// 生命周期仅限回调内部：回调之外所有指针都可能被并发的 buildSnapshotRLocked
// 深拷贝或其它事务改写，禁止泄漏。需要跨调用保留的数据必须自行拷贝。
type GuildWorld struct {
	Guilds      map[int32]*model.GuildRecord
	PlayerGuild map[int32]int32
	NextGuildID int32
	// t6：建会金币消耗需要在同一把公会写锁内完成「校验 + 扣费 + 建会」，
	// 否则校验与扣费之间会插入别的扣费点。这里只暴露最小写面（见 SpendGold）。
	Players map[int32]*model.Player
	// t6 踢人冷却：uid -> 冷却截止 Unix 秒（被踢者在该时间前不能创建/加入公会）。
	GuildJoinCd map[int32]int64
	spentUIDs   []int32
	store       *Store
}

// ActiveBattleSessionSettled 在已持有 GuildTx 写锁内只读检查 uid 当前活跃会话是否已结算。
func (w *GuildWorld) ActiveBattleSessionSettled(uid int32) bool {
	if w == nil || w.store == nil {
		return false
	}
	pve, ok := w.store.playerPveStates[uid]
	if !ok || pve == nil || pve.ActiveSession == nil {
		return false
	}
	return pve.ActiveSession.State == model.BattleSessionSettled
}

// ClaimActiveBattleSession 在已持有 GuildTx 写锁内认领玩家当前活跃战斗会话为 BattleSessionSettled。
func (w *GuildWorld) ClaimActiveBattleSession(uid int32) (sectionID int32, sessionID string, hasSession bool, alreadySettled bool) {
	if w == nil || w.store == nil {
		return 0, "", false, false
	}
	pve, ok := w.store.playerPveStates[uid]
	if !ok || pve == nil || pve.ActiveSession == nil {
		return 0, "", false, false
	}
	sess := pve.ActiveSession
	if sess.State == model.BattleSessionSettled {
		return sess.SectionID, sess.SessionID, true, true
	}
	sess.State = model.BattleSessionSettled
	return sess.SectionID, sess.SessionID, true, false
}

// PeekBattleDamageRecords 在已持有 GuildTx 写锁内只读获取伤害遥测，不推进 SettledEpoch。
func (w *GuildWorld) PeekBattleDamageRecords(uid, sectionID int32) []model.BattleDamageRecord {
	if w == nil || w.store == nil {
		return nil
	}
	tel := w.store.battleTelemetry[uid]
	if tel == nil || tel.DamageEpoch == 0 {
		return nil
	}
	if sectionID != 0 && tel.SectionID != 0 && tel.SectionID != sectionID {
		return nil
	}
	if tel.DamageEpoch > tel.SettledEpoch {
		return append([]model.BattleDamageRecord(nil), tel.DamageRecords...)
	}
	if len(tel.SettledRecords) > 0 {
		return append([]model.BattleDamageRecord(nil), tel.SettledRecords...)
	}
	return nil
}

// ConsumeBattleDamageRecords 在已持有 GuildTx 写锁内消费伤害遥测并推进 SettledEpoch。
func (w *GuildWorld) ConsumeBattleDamageRecords(uid, sectionID int32) []model.BattleDamageRecord {
	if w == nil || w.store == nil {
		return nil
	}
	tel := w.store.battleTelemetry[uid]
	if tel == nil || tel.DamageEpoch == 0 {
		return nil
	}
	if sectionID != 0 && tel.SectionID != 0 && tel.SectionID != sectionID {
		return nil
	}
	if tel.DamageEpoch > tel.SettledEpoch {
		tel.SettledEpoch = tel.DamageEpoch
		records := append([]model.BattleDamageRecord(nil), tel.DamageRecords...)
		tel.SettledRecords = records
		tel.DamageRecords = nil
		return records
	}
	if tel.DamageEpoch == tel.SettledEpoch && tel.DamageEpoch > 0 {
		if len(tel.SettledRecords) > 0 {
			return append([]model.BattleDamageRecord(nil), tel.SettledRecords...)
		}
		return nil
	}
	return nil
}

// PeekBattleDamageRecords 只读读取 uid 在指定关卡的战斗伤害遥测，不推进 SettledEpoch。
func (s *Store) PeekBattleDamageRecords(uid, sectionID int32) []model.BattleDamageRecord {
	return s.BattleDamageRecords(uid, sectionID)
}

// SpendGold 在公会事务内扣金币（建会消耗专用）。返回 false 表示余额不足且零改动。
func (w *GuildWorld) SpendGold(uid int32, amount int64) bool {
	if amount <= 0 {
		return true
	}
	p := w.Players[uid]
	if p == nil || p.Gold < amount {
		return false
	}
	p.Gold -= amount
	w.spentUIDs = append(w.spentUIDs, uid)
	return true
}

// PlayerLevel 返回玩家等级（缺失为 0），用于建会等级门槛。
func (w *GuildWorld) PlayerLevel(uid int32) int32 {
	if p := w.Players[uid]; p != nil {
		return p.Level
	}
	return 0
}

// JoinCdUntil 返回 uid 的公会加入冷却截止时间（0 表示无冷却）。
func (w *GuildWorld) JoinCdUntil(uid int32) int64 {
	if w.GuildJoinCd == nil {
		return 0
	}
	return w.GuildJoinCd[uid]
}

// Guild 按 id 取公会（nil 表示不存在）。
func (w *GuildWorld) Guild(id int32) *model.GuildRecord {
	if w == nil || id == 0 {
		return nil
	}
	return w.Guilds[id]
}

// GuildOf 取 uid 所在公会（nil 表示未加入）。
func (w *GuildWorld) GuildOf(uid int32) *model.GuildRecord {
	if w == nil {
		return nil
	}
	gid, ok := w.PlayerGuild[uid]
	if !ok || gid == 0 {
		return nil
	}
	return w.Guilds[gid]
}

// All 返回全部公会，按 id 升序（随机列表/搜索结果顺序稳定）。
func (w *GuildWorld) All() []*model.GuildRecord {
	if w == nil {
		return nil
	}
	out := make([]*model.GuildRecord, 0, len(w.Guilds))
	for _, g := range w.Guilds {
		if g != nil {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// NewGuild 分配新公会 id（从 NextGuildID 递增，永不复用已删 id）。
func (w *GuildWorld) NewGuild() int32 {
	if w.NextGuildID <= 0 {
		w.NextGuildID = 1
	}
	id := w.NextGuildID
	w.NextGuildID++
	return id
}

// AddMember 把成员写入公会并登记 uid 索引。
func (w *GuildWorld) AddMember(g *model.GuildRecord, m *model.GuildMember) {
	if g == nil || m == nil {
		return
	}
	if g.Members == nil {
		g.Members = map[int32]*model.GuildMember{}
	}
	m.GuildID = g.ID
	g.Members[m.UID] = m
	w.PlayerGuild[m.UID] = g.ID
}

// RemoveMember 摘除成员并清 uid 索引（公会为空时不在这里删，见 GuildTx 调用方）。
func (w *GuildWorld) RemoveMember(g *model.GuildRecord, uid int32) {
	if g != nil && g.Members != nil {
		delete(g.Members, uid)
	}
	if w.PlayerGuild != nil {
		delete(w.PlayerGuild, uid)
	}
}

// ensureGuildMapsLocked 初始化缺失的公会域 map。调用方须持有 s.mu 写锁。
func (s *Store) ensureGuildMapsLocked() {
	if s.guilds == nil {
		s.guilds = make(map[int32]*model.GuildRecord)
	}
	if s.playerGuild == nil {
		s.playerGuild = make(map[int32]int32)
	}
	if s.guildJoinCd == nil {
		s.guildJoinCd = make(map[int32]int64)
	}
}

// GuildRead 在读锁下提供公会域只读视图（fn 内禁止改写、禁止保存指针）。
func (s *Store) GuildRead(fn func(w *GuildWorld)) {
	if fn == nil {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	fn(&GuildWorld{
		Guilds: s.guilds, PlayerGuild: s.playerGuild, NextGuildID: s.loadNextGuildID(),
		Players: s.players, GuildJoinCd: s.guildJoinCd,
	})
}

// GuildTx 在写锁下执行公会域读改写，结束时安排一次防抖落盘。
//
// 落盘语义：与其它域一致——saveLocked 只 arm 2s 防抖定时器，不做同步 IO，
// 因此 fn 里做重计算（编码大包）不会拖住磁盘。
func (s *Store) GuildTx(fn func(w *GuildWorld)) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureGuildMapsLocked()
	w := &GuildWorld{
		Guilds: s.guilds, PlayerGuild: s.playerGuild, NextGuildID: s.loadNextGuildID(),
		Players: s.players, GuildJoinCd: s.guildJoinCd, store: s,
	}
	fn(w)
	s.storeNextGuildID(w.NextGuildID)
	for _, suid := range w.spentUIDs {
		s.markPlayerDirtyLocked(suid)
	}
	s.saveGlobalLocked()
}

// GuildBuildResult 承载一次公会建设的提交结果。
type GuildBuildResult struct {
	Code             int32
	BuildIDs         []int32
	BuildRefreshTime int32
	Guild            *model.GuildRecord
}

// CommitGuildBuild 在单把写锁内完成公会建设提交事务：
// 1) 权限与公会归属校验；
// 2) 每日维护与当日 buildID 重复检查；
// 3) 费用校验与扣除（1001 金币 或 1075 道具，不足时零改动）；
// 4) 发放个人奖励（1074 同盟磁卡）；
// 5) 更新成员与公会贡献值/经验（按配表 PlayerContribution/GuildContribution/GuildExp）；
// 6) 记录任务事件（TaskCounterGuildBuild +1）；
// 7) 防抖落盘。
func (s *Store) CommitGuildBuild(uid, buildID int32, cfg *config.GuildBuildConfig, now, day int64, errNotInGuild, errGuildBuildRepeat, errNoGold, errLackMaterial int32) GuildBuildResult {
	if cfg == nil || buildID <= 0 {
		return GuildBuildResult{Code: 1001} // errOperationNotAllow
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	s.ensureGuildMapsLocked()
	gid, inGuild := s.playerGuild[uid]
	if !inGuild || gid <= 0 {
		return GuildBuildResult{Code: errNotInGuild}
	}
	g := s.guilds[gid]
	if g == nil {
		return GuildBuildResult{Code: errNotInGuild}
	}

	// 每日维护（同 ensureGuildDaily）
	if g.CbRefreshTime < day {
		g.CbVal = 0
		g.CbRefreshTime = day
	}
	m, ok := g.Members[uid]
	if !ok || m == nil {
		return GuildBuildResult{Code: errNotInGuild}
	}
	if m.CbRefreshTime < day {
		m.CbVal = 0
		m.CbRefreshTime = day
	}
	if int64(m.BuildRefreshTime) < day {
		m.BuildIDs = nil
		m.BuildRefreshTime = int32(day)
	}

	// 当日重复检查
	for _, id := range m.BuildIDs {
		if id == buildID {
			return GuildBuildResult{Code: errGuildBuildRepeat}
		}
	}

	// 费用前置校验（任一不足零改动）
	player := s.players[uid]
	for _, cost := range cfg.Item {
		if cost.ItemID == 1001 {
			if player == nil || player.Gold < int64(cost.CostNum) {
				return GuildBuildResult{Code: errNoGold}
			}
		} else {
			bucket := s.playerItems[uid]
			if bucket == nil || bucket[cost.ItemID] == nil || bucket[cost.ItemID].Count < cost.CostNum {
				return GuildBuildResult{Code: errLackMaterial}
			}
		}
	}

	// 扣费
	for _, cost := range cfg.Item {
		if cost.ItemID == 1001 {
			player.Gold -= int64(cost.CostNum)
		} else {
			bucket := s.playerItems[uid]
			bucket[cost.ItemID].Count -= cost.CostNum
			bucket[cost.ItemID].UpdateTime = s.nextItemUpdateTimeLocked()
			if bucket[cost.ItemID].Count <= 0 {
				delete(bucket, cost.ItemID)
			}
		}
	}

	// 发放个人奖励（例如 1074 同盟磁卡），统一走 14-domain 路由。
	cfgMgr := config.GetConfigManager()
	rnd := mathrand.New(mathrand.NewSource(time.Now().UnixNano()))
	for _, rew := range cfg.PlayerReward {
		if rew.ItemID > 0 && rew.RewardNum > 0 {
			if !s.grantSingleRewardLocked(uid, rew.ItemID, rew.RewardNum, cfgMgr, rnd, nil) {
				s.addItemLocked(uid, rew.ItemID, rew.RewardNum)
			}
		}
	}

	// 更新公会建设与贡献并结算公会升级
	m.BuildIDs = append(m.BuildIDs, buildID)
	m.BuildRefreshTime = int32(day)
	m.CbVal += int64(cfg.PlayerContribution)
	m.TotalCbVal += int64(cfg.PlayerContribution)
	m.Exp += int64(cfg.PlayerContribution)
	g.CbVal += int64(cfg.GuildContribution)
	g.TotalCbVal += int64(cfg.GuildContribution)
	g.Exp += int64(cfg.GuildExp)
	s.applyGuildExpLocked(g)

	// 推进公会周常建设任务（GuildtaskData_Xls funType=60: 1004=资金建设, 1005=情报书建设）
	ensureGuildTasksLocked(g, now)
	for _, gt := range config.AllGuildTasks() {
		if gt.FunType != 60 || len(gt.Parameter) < 2 || gt.Parameter[0] != buildID {
			continue
		}
		if g.Tasks == nil {
			g.Tasks = map[int32]*model.GuildTaskState{}
		}
		ts := g.Tasks[gt.ID]
		if ts == nil {
			ts = &model.GuildTaskState{
				TaskID:      gt.ID,
				State:       0,
				CurSchedule: 0,
				MaxSchedule: gt.Parameter[len(gt.Parameter)-1],
				RefreshTime: g.TaskRefreshTime,
			}
			g.Tasks[gt.ID] = ts
		}
		if ts.State == 0 && ts.MaxSchedule > 0 && ts.CurSchedule < ts.MaxSchedule {
			ts.CurSchedule++
			if ts.CurSchedule >= ts.MaxSchedule {
				ts.CurSchedule = ts.MaxSchedule
				ts.State = 1
			}
			s.recordPendingGuildTaskLocked(uid, ts)
		}
	}

	// 记录任务事件（直接调持锁版，同源计数）
	s.RecordTaskEventsLocked(uid, []TaskEvent{{Key: TaskCounterGuildBuild, Delta: 1}})

	// 防抖落盘
	s.markPlayerDirtyLocked(uid)
	s.saveGlobalLocked()

	return GuildBuildResult{
		Code:             9, // errOK
		BuildIDs:         append([]int32(nil), m.BuildIDs...),
		BuildRefreshTime: m.BuildRefreshTime,
		Guild:            g,
	}
}

// ---- t6：踢人冷却 / 公会等级曲线 / 签到提交 ----

// SetGuildJoinCd 记录 uid 的公会加入冷却截止时间（踢人/退会/解散时写入）。
// until<=0 表示清除。持久化（快照 guild_join_cds）。
func (s *Store) SetGuildJoinCd(uid int32, until int64) {
	if uid == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.guildJoinCd == nil {
		s.guildJoinCd = make(map[int32]int64)
	}
	if until > 0 {
		s.guildJoinCd[uid] = until
	} else {
		delete(s.guildJoinCd, uid)
	}
	s.saveGlobalLocked()
}

// GuildJoinCd 返回 uid 的公会加入冷却截止时间（0 表示无冷却）。
func (s *Store) GuildJoinCd(uid int32) int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.guildJoinCd[uid]
}

// guildLevelCurve 返回某等级的公会升级经验与人数上限（GuildlevelData 真源）。
//
// 配表未载入时回退到修复前的最小兼容曲线（1200*Level / 15+2*(Level-1)），
// 只在缺表时生效，绝不覆盖已载入的真值。
func guildLevelCurve(level int32) (exp int64, member int32) {
	if cfg := config.GetConfigManager(); cfg != nil {
		if row, ok := cfg.GuildLevelRow(level); ok {
			return row.Exp, row.Member
		}
	}
	return int64(1200) * int64(level), 15 + 2*(level-1)
}

// applyGuildExpLocked 按 GuildlevelData 曲线消费公会经验并推进等级。
// Caller must hold s.mu (write).
func (s *Store) applyGuildExpLocked(g *model.GuildRecord) {
	if g == nil {
		return
	}
	maxLevel := int32(0)
	if cfg := config.GetConfigManager(); cfg != nil {
		maxLevel = cfg.GuildMaxLevel()
	}
	for g.UpLevelExp > 0 && g.Exp >= g.UpLevelExp {
		next := g.Level + 1
		if maxLevel > 0 && next > maxLevel {
			// 满级：不再升级，UpLevelExp 置 0 表示没有下一级。
			g.UpLevelExp = 0
			return
		}
		g.Exp -= g.UpLevelExp
		g.Level = next
		g.UpLevelExp, g.MaxNum = guildLevelCurve(next)
	}
}

// ensureGuildDailyLocked 做公会级每日重置（签到人数/建设值/成员当日建设）。
// Caller must hold s.mu (write).
func ensureGuildDailyLocked(g *model.GuildRecord, day int64) {
	if g.SignRefreshTime < day {
		g.YesterdaySignNum = g.SignNum
		g.SignNum = 0
		g.SignRefreshTime = day
	}
	if g.CbRefreshTime < day {
		g.CbVal = 0
		g.CbRefreshTime = day
	}
	for _, m := range g.Members {
		if m.CbRefreshTime < day {
			m.CbVal = 0
			m.CbRefreshTime = day
			m.NowSupportNum = 0
			m.TodaySupportInit = 0
		}
		if int64(m.BuildRefreshTime) < day {
			m.BuildIDs = nil
			m.BuildRefreshTime = int32(day)
		}
	}
	for reqUID, st := range g.Supports {
		if st == nil || (st.RefreshTime > 0 && st.RefreshTime < day) {
			delete(g.Supports, reqUID)
		}
	}
}

// GuildSignResult 承载一次公会签到（17021 / 17031 / 17001 / 17017）的提交结果。
type GuildSignResult struct {
	Code        int32
	Rewards     []config.TaskRewardEntry // 本次实发的签到达成度梯级奖励（GuildsigninData）
	Everyday    []config.TaskRewardEntry // 本次实发的每日签到奖励（GuildconfigData 2003.data3）
	Guild       *model.GuildRecord
	Mutated     bool // 本次调用是否实际变更了签到或梯级领奖状态
	SignedToday bool // 本次调用后该成员今日是否已签到
}

// CommitGuildSign 在单把写锁内完成一次显式公会签到（17021）：
// 当日已签时返回 errAlreadySign 且零改动；未签时执行每日首签与当日达标梯级统一发奖。
func (s *Store) CommitGuildSign(uid int32, tiers []config.GuildSignTier, everyday []config.TaskRewardEntry, day int64, dayKey int32, errNotInGuild, errAlreadySign int32) GuildSignResult {
	return s.commitGuildSign(uid, tiers, everyday, day, dayKey, true, errNotInGuild, errAlreadySign)
}

// CommitGuildAutoSign 在单把写锁内完成进入/创建/受邀入会（17031 / 17001 / 17017）的
// 每日自动签到与当日达标梯级补领（W4-2）：
//   - 当日首次进入：推进 SignDay/SignDays/g.SignNum 并真实发放每日签到奖励（1074×10）；
//   - 无论首次或同日重入：遍历 GuildsigninData 6 档，凡 g.SignNum >= signinNum 且今日未领过的梯级，
//     实发该档道具与三列贡献/公会经验并记入 m.SignClaimedTiers；
//   - 仅本次实际发放的条目进入 Rewards / Everyday，无变更时保持只读且不触发落盘。
func (s *Store) CommitGuildAutoSign(uid int32, tiers []config.GuildSignTier, everyday []config.TaskRewardEntry, day int64, dayKey int32) GuildSignResult {
	return s.commitGuildSign(uid, tiers, everyday, day, dayKey, false, 0, 0)
}

func (s *Store) commitGuildSign(uid int32, tiers []config.GuildSignTier, everyday []config.TaskRewardEntry, day int64, dayKey int32, strictDaily bool, errNotInGuild, errAlreadySign int32) GuildSignResult {
	s.mu.Lock()
	defer s.mu.Unlock()

	gid, ok := s.playerGuild[uid]
	if !ok || gid <= 0 {
		return GuildSignResult{Code: errNotInGuild}
	}
	g := s.guilds[gid]
	if g == nil {
		return GuildSignResult{Code: errNotInGuild}
	}
	dayRolled := g.SignRefreshTime < day
	ensureGuildDailyLocked(g, day)
	m := g.Members[uid]
	if m == nil {
		return GuildSignResult{Code: errNotInGuild}
	}
	if strictDaily && m.SignDay == dayKey {
		return GuildSignResult{Code: errAlreadySign, SignedToday: true}
	}

	cfg := config.GetConfigManager()
	res := GuildSignResult{Code: int32(pb.Err_Success), Guild: g}
	var mutated, playerDirty bool
	grantSignItem := func(itemID, count int32) {
		if itemID <= 0 || count <= 0 {
			return
		}
		if s.players[uid] != nil {
			s.grantSingleRewardLocked(uid, itemID, count, cfg, nil, nil)
		} else {
			s.addItemLockedNoSave(uid, itemID, count)
		}
		playerDirty = true
	}

	claimed := make(map[int32]bool, len(m.SignClaimedTiers))
	if m.SignTierDay == dayKey {
		for _, tid := range m.SignClaimedTiers {
			claimed[tid] = true
		}
	}

	if m.SignDay != dayKey {
		m.SignDay = dayKey
		m.SignDays++
		g.SignNum++
		if m.SignTierDay != dayKey {
			m.SignTierDay = dayKey
			m.SignClaimedTiers = nil
		}
		mutated = true
		for _, rw := range everyday {
			if rw.ItemID <= 0 || rw.RewardNum <= 0 {
				continue
			}
			grantSignItem(rw.ItemID, rw.RewardNum)
			res.Everyday = append(res.Everyday, config.TaskRewardEntry{ItemID: rw.ItemID, RewardNum: rw.RewardNum})
		}
	}

	for _, t := range tiers {
		if t.ID <= 0 || t.SigninNum <= 0 || g.SignNum < t.SigninNum {
			continue
		}
		if claimed[t.ID] {
			continue
		}
		if m.SignTierDay != dayKey {
			m.SignTierDay = dayKey
			m.SignClaimedTiers = nil
		}
		claimed[t.ID] = true
		m.SignClaimedTiers = append(m.SignClaimedTiers, t.ID)
		mutated = true
		if t.ItemID > 0 && t.RewardNum > 0 {
			grantSignItem(t.ItemID, t.RewardNum)
			res.Rewards = append(res.Rewards, config.TaskRewardEntry{ItemID: t.ItemID, RewardNum: t.RewardNum})
		}
		if t.PlayerContribution > 0 {
			m.CbVal += int64(t.PlayerContribution)
			m.TotalCbVal += int64(t.PlayerContribution)
			m.Exp += int64(t.PlayerContribution)
		}
		if t.GuildContribution > 0 {
			g.CbVal += int64(t.GuildContribution)
			g.TotalCbVal += int64(t.GuildContribution)
		}
		if t.GuildExp > 0 {
			g.Exp += int64(t.GuildExp)
		}
	}

	if mutated {
		s.applyGuildExpLocked(g)
		if playerDirty {
			s.markPlayerDirtyLocked(uid)
		}
		s.saveGlobalLocked()
	} else if dayRolled {
		s.saveGlobalLocked()
	}
	res.Mutated = mutated
	res.SignedToday = m.SignDay == dayKey
	return res
}

// GuildMembership 返回 uid 的成员记录副本与所属公会 id（0 表示未加入）。
//
// 登录推送要用：调用方拿到副本后可以安全地脱离锁编码，不会被并发退会撕开。
func (s *Store) GuildMembership(uid int32) (*model.GuildMember, int32) {
	var out *model.GuildMember
	var gid int32
	s.GuildRead(func(w *GuildWorld) {
		g := w.GuildOf(uid)
		if g == nil {
			return
		}
		m, ok := g.Members[uid]
		if !ok || m == nil {
			return
		}
		gid = g.ID
		cp := *m
		if m.BuildIDs != nil {
			cp.BuildIDs = append([]int32(nil), m.BuildIDs...)
		}
		if m.SignClaimedTiers != nil {
			cp.SignClaimedTiers = append([]int32(nil), m.SignClaimedTiers...)
		}
		out = &cp
	})
	return out, gid
}

// GuildSupportResult 承载一次公会支援（17024）的原子提交结果。
type GuildSupportResult struct {
	Code      int32
	TargetUID int32
	Rewards   []*pb.Reward
}

// CommitGuildSupport 在单把写锁内原子完成 17024 公会道具支援（GP-5）：
//  1. 按 targetOrItemID 定位同盟其他成员的活跃支援请求（优先按请求者 UID 匹配，
//     兼容按 itemID 匹配同盟内其他成员当日未满且本支援者未捐献过的请求）；
//  2. 校验公会归属、禁止支援自己、单人单请求防重（15014）、请求上限与个人每日支援上限；
//  3. 按 GuildsupportData_Xls.supNum（5/2/3/1）校验并扣除背包道具；
//  4. 把本次捐献进度记在**请求者**的 GuildSupportState（SupportNum/ReceivedNum/Supporters），
//     推进支援者 NowSupportNum++、贡献/公会经验并发放 supReward；
//  5. 标记玩家分片与全局库脏并调度防抖落盘。
func (s *Store) CommitGuildSupport(
	uid, targetOrItemID int32,
	day int64,
	defaultMaxNum, errNotInGuild, errOperationNotAllow, errGuildSupportTooLarge, errGuildSupportRepeat, errLackMaterial int32,
) GuildSupportResult {
	if s == nil || targetOrItemID <= 0 {
		return GuildSupportResult{Code: errOperationNotAllow}
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	s.ensureGuildMapsLocked()
	gid, inGuild := s.playerGuild[uid]
	if !inGuild || gid <= 0 {
		return GuildSupportResult{Code: errNotInGuild}
	}
	g := s.guilds[gid]
	if g == nil {
		return GuildSupportResult{Code: errNotInGuild}
	}
	ensureGuildDailyLocked(g, day)
	m, ok := g.Members[uid]
	if !ok || m == nil || s.players[uid] == nil {
		return GuildSupportResult{Code: errNotInGuild}
	}
	if m.MaxSupportNum > 0 && m.NowSupportNum >= m.MaxSupportNum {
		return GuildSupportResult{Code: errGuildSupportTooLarge}
	}

	// 定位请求者与目标 GuildSupportState。
	var targetUID int32
	var targetSt *model.GuildSupportState
	if st, exists := g.Supports[targetOrItemID]; exists && st != nil {
		targetUID = targetOrItemID
		targetSt = st
	} else {
		// 兼容旧调用方直接传 itemID：挑选同盟内其他成员匹配该 itemID 的最小 uid 活跃请求。
		otherUIDs := make([]int32, 0, len(g.Supports))
		for otherUID := range g.Supports {
			if otherUID != uid {
				otherUIDs = append(otherUIDs, otherUID)
			}
		}
		sort.Slice(otherUIDs, func(i, j int) bool { return otherUIDs[i] < otherUIDs[j] })
		for _, otherUID := range otherUIDs {
			ost := g.Supports[otherUID]
			if ost == nil || ost.ItemID != targetOrItemID {
				continue
			}
			// 优先选尚未捐献且未满的请求；若都已满/已捐献则命中第一条以便返回准确错误码。
			if targetSt == nil {
				targetUID = otherUID
				targetSt = ost
			}
			alreadySupported := ost.Supporters != nil && ost.Supporters[uid]
			notFull := ost.SupportMaxNum <= 0 || ost.SupportNum < ost.SupportMaxNum
			if !alreadySupported && notFull {
				targetUID = otherUID
				targetSt = ost
				break
			}
		}
	}
	if targetSt == nil || targetUID <= 0 {
		return GuildSupportResult{Code: errOperationNotAllow}
	}
	if targetUID == uid {
		return GuildSupportResult{Code: errOperationNotAllow}
	}

	var supEntry config.GuildSupportEntry
	var hasEntry bool
	if targetSt.ExclID > 0 {
		supEntry, hasEntry = config.GetGuildSupport(targetSt.ExclID)
	}
	if !hasEntry && targetSt.ItemID > 0 {
		for _, sr := range config.AllGuildSupports() {
			if sr.Item == targetSt.ItemID {
				supEntry = sr
				hasEntry = true
				break
			}
		}
	}
	if !hasEntry || supEntry.Item <= 0 {
		return GuildSupportResult{Code: errOperationNotAllow}
	}
	itemID := supEntry.Item
	supNum := supEntry.SupNum
	if supNum <= 0 {
		supNum = 1
	}
	supMax := supEntry.MaxNum
	if supMax <= 0 {
		supMax = defaultMaxNum
	}
	if targetSt.Supporters != nil && targetSt.Supporters[uid] {
		return GuildSupportResult{Code: errGuildSupportRepeat}
	}
	if supMax > 0 && targetSt.SupportNum >= supMax {
		return GuildSupportResult{Code: errGuildSupportTooLarge}
	}

	bucket := s.playerItems[uid]
	if bucket == nil || bucket[itemID] == nil || bucket[itemID].Count < supNum {
		return GuildSupportResult{Code: errLackMaterial}
	}

	// 所有前置校验通过，执行扣材（supNum）+ 请求者状态推进 + 发奖。
	bucket[itemID].Count -= supNum
	bucket[itemID].UpdateTime = s.nextItemUpdateTimeLocked()
	if bucket[itemID].Count <= 0 {
		delete(bucket, itemID)
	}

	m.NowSupportNum++
	targetSt.RequesterUID = targetUID
	targetSt.ItemID = itemID
	targetSt.ExclID = supEntry.ID
	targetSt.SingleSupportNum = supNum
	targetSt.SupportMaxNum = supMax
	targetSt.SupportNum += supNum
	if supMax > 0 && targetSt.SupportNum > supMax {
		targetSt.SupportNum = supMax
	}
	targetSt.ReceivedNum += supNum
	if targetSt.Supporters == nil {
		targetSt.Supporters = map[int32]bool{}
	}
	targetSt.Supporters[uid] = true
	if supMax > 0 && targetSt.SupportNum >= supMax {
		targetSt.State = 1
	}

	var supRewards []*pb.Reward
	for _, rw := range supEntry.SupReward {
		if rw.ItemID > 0 && rw.Count > 0 {
			supRewards = append(supRewards, &pb.Reward{DefId: proto.Int32(rw.ItemID), Count: proto.Int32(rw.Count)})
		}
	}
	out, _ := s.grantGuildContribAndRewardsLocked(uid, supEntry.PlayerContribution, supEntry.GuildContribution, supEntry.GuildExp, config.GetConfigManager(), supRewards)
	s.markPlayerDirtyLocked(uid)
	s.saveGlobalLocked()
	return GuildSupportResult{
		Code:      int32(pb.Err_Success),
		TargetUID: targetUID,
		Rewards:   out.Rewards,
	}
}

// GuildBuffsSnapshot 返回玩家所在公会的全部有效公会增益（10002 登录 / 10011 增量用），
// 始终返回非 nil 切片，按 BuffId 升序排列。
func (s *Store) GuildBuffsSnapshot(uid int32) []*pb.GuildBuff {
	out := []*pb.GuildBuff{}
	if s == nil || uid <= 0 {
		return out
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	gid := s.playerGuild[uid]
	if gid <= 0 {
		return out
	}
	g := s.guilds[gid]
	if g == nil || len(g.Buffs) == 0 {
		return out
	}
	ids := make([]int32, 0, len(g.Buffs))
	for id, num := range g.Buffs {
		if id > 0 && num > 0 {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		out = append(out, &pb.GuildBuff{
			BuffId:  proto.Int32(id),
			BuffNum: proto.Int32(g.Buffs[id]),
		})
	}
	return out
}

// GuildBuffMapSnapshot 返回玩家所在公会的增益计数浅拷贝，供 HTTP PlayerDelta 差值同步 10011。
func (s *Store) GuildBuffMapSnapshot(uid int32) map[int32]int32 {
	out := map[int32]int32{}
	if s == nil || uid <= 0 {
		return out
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	gid := s.playerGuild[uid]
	if gid <= 0 {
		return out
	}
	g := s.guilds[gid]
	if g == nil || len(g.Buffs) == 0 {
		return out
	}
	for id, num := range g.Buffs {
		if id > 0 && num > 0 {
			out[id] = num
		}
	}
	return out
}

// addGuildBuffLocked 在已持 s.mu 写锁下为玩家所在公会激活/叠加 GuildbuffData 增益次数（GP-8）。
// 每次购买增加 entry.Time（10）次，上限为 entry.Limit（100）。
func (s *Store) addGuildBuffLocked(uid, buffID, count int32) (int32, bool) {
	if s == nil || uid <= 0 || buffID <= 0 || count <= 0 {
		return 0, false
	}
	var entry config.GuildBuffEntry
	var found bool
	for _, r := range config.AllGuildBuffs() {
		if r.ID == buffID {
			entry = r
			found = true
			break
		}
	}
	if !found {
		return 0, false
	}
	s.ensureGuildMapsLocked()
	gid := s.playerGuild[uid]
	if gid <= 0 {
		return 0, false
	}
	g := s.guilds[gid]
	if g == nil {
		return 0, false
	}
	if g.Buffs == nil {
		g.Buffs = map[int32]int32{}
	}
	perUnit := entry.Time
	if perUnit <= 0 {
		perUnit = 1
	}
	next := g.Buffs[buffID] + count*perUnit
	if entry.Limit > 0 && next > entry.Limit {
		next = entry.Limit
	}
	g.Buffs[buffID] = next
	s.saveGlobalLocked()
	return next, true
}

// grantGuildContribAndRewardsLocked 在持有 s.mu 写锁下累加贡献/公会经验并经 14-domain 路由发奖。
func (s *Store) grantGuildContribAndRewardsLocked(uid, playerCb, guildCb, guildExp int32, cfg *config.ConfigManager, rewards []*pb.Reward) (*GrantResult, bool) {
	out := &GrantResult{}
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	dirty := false
	if gid := s.playerGuild[uid]; gid > 0 {
		if g := s.guilds[gid]; g != nil {
			if m := g.Members[uid]; m != nil && playerCb > 0 {
				m.CbVal += int64(playerCb)
				m.TotalCbVal += int64(playerCb)
				m.Exp += int64(playerCb)
				dirty = true
			}
			if guildCb > 0 {
				g.CbVal += int64(guildCb)
				g.TotalCbVal += int64(guildCb)
				dirty = true
			}
			if guildExp > 0 {
				g.Exp += int64(guildExp)
				s.applyGuildExpLocked(g)
				dirty = true
			}
		}
	}
	rnd := mathrand.New(mathrand.NewSource(time.Now().UnixNano()))
	for _, rw := range rewards {
		if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
			continue
		}
		if s.IsPrestigeItem(rw.GetDefId()) {
			s.addPrestigeLocked(uid, rw.GetDefId(), rw.GetCount())
			out.Rewards = append(out.Rewards, &pb.Reward{DefId: proto.Int32(rw.GetDefId()), Count: proto.Int32(rw.GetCount())})
			dirty = true
			continue
		}
		if s.grantSingleRewardLocked(uid, rw.GetDefId(), rw.GetCount(), cfg, rnd, out) {
			dirty = true
		}
	}
	return out, dirty
}

// GrantGuildContribAndRewards 原子累加成员/公会贡献、公会经验（含升级结算）并通过 14-domain 路由发奖。
func (s *Store) GrantGuildContribAndRewards(uid, playerCb, guildCb, guildExp int32, cfg *config.ConfigManager, rewards []*pb.Reward) *GrantResult {
	out := &GrantResult{}
	if s == nil {
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return out
	}
	out, dirty := s.grantGuildContribAndRewardsLocked(uid, playerCb, guildCb, guildExp, cfg, rewards)
	if dirty {
		s.savePlayerLocked(uid)
	}
	return out
}

// ---- W4-3 公会周常任务统一推进与变更队列 ----

// guildWeekStart 返回北京时间本周一 05:00 的 Unix 秒（与 COMMON_REFRESH_HOUR=5 及 handler/guild.go 同口径）。
func guildWeekStart(now int64) int64 {
	tm := config.UnixCST(now).Add(-5 * time.Hour)
	day := time.Date(tm.Year(), tm.Month(), tm.Day(), 5, 0, 0, 0, config.CSTLocation()).Unix()
	return day - int64((tm.Weekday()+6)%7)*86400
}

// ensureGuildTasksLocked 惰性初始化或按周刷新公会周常任务（调用方须持 s.mu 写锁）。
func ensureGuildTasksLocked(g *model.GuildRecord, now int64) bool {
	if g == nil {
		return false
	}
	if g.Tasks == nil {
		g.Tasks = map[int32]*model.GuildTaskState{}
	}
	rows := config.AllGuildTasks()
	if len(rows) == 0 {
		return false
	}
	weekStart := guildWeekStart(now)
	_, hasReal := g.Tasks[rows[0].ID]
	if len(g.Tasks) > 0 && g.TaskRefreshTime >= weekStart && hasReal {
		return false
	}
	g.Tasks = make(map[int32]*model.GuildTaskState, len(rows))
	for _, r := range rows {
		maxSch := int32(5)
		if len(r.Parameter) > 0 {
			if v := r.Parameter[len(r.Parameter)-1]; v > 0 {
				maxSch = v
			}
		}
		g.Tasks[r.ID] = &model.GuildTaskState{
			TaskID:      r.ID,
			State:       0,
			CurSchedule: 0,
			MaxSchedule: maxSch,
			RefreshTime: weekStart,
		}
	}
	g.TaskRefreshTime = weekStart
	return true
}

// recordPendingGuildTaskLocked 登记该玩家的公会周常变更快照（调用方须持 s.mu 写锁）。
func (s *Store) recordPendingGuildTaskLocked(uid int32, ts *model.GuildTaskState) {
	if uid <= 0 || ts == nil || ts.TaskID <= 0 {
		return
	}
	if s.pendingGuildTaskUpdates == nil {
		s.pendingGuildTaskUpdates = make(map[int32]map[int32]*model.GuildTaskState)
	}
	bucket := s.pendingGuildTaskUpdates[uid]
	if bucket == nil {
		bucket = make(map[int32]*model.GuildTaskState, 2)
		s.pendingGuildTaskUpdates[uid] = bucket
	}
	_, existed := bucket[ts.TaskID]
	cp := *ts
	bucket[ts.TaskID] = &cp
	if !existed {
		s.pendingGuildTaskCount.Add(1)
	}
}

// advanceGuildWeeklyTasksForCounterLocked 在统一任务事件入口推进公会周常（1001/1002/1003）。
// 调用方必须已持有 s.mu 写锁。
//
// 口径（W4-3）：
//   - battle_win_hard_main -> funType=58 (1001 困难主线)
//   - target_annihilate    -> funType=8, param[0]==4 (1002 目标歼灭)
//   - exercise             -> funType=46 (1003 演习)
//   - 封顶 maxSchedule；达到上限时 state 转为 1（可领）；已领(2)不回退；
//   - 仅当进度或状态真实变化时才登记 pending 并调用 saveGlobalLocked。
func (s *Store) advanceGuildWeeklyTasksForCounterLocked(uid int32, key string, delta int32) {
	if uid <= 0 || delta <= 0 {
		return
	}
	var wantFunType int32
	var wantParam0 int32
	switch key {
	case TaskCounterBattleWinHardMain:
		wantFunType = 58
	case TaskCounterTargetAnnihilate:
		wantFunType = 8
		wantParam0 = 4
	case TaskCounterExercise:
		wantFunType = 46
	default:
		return
	}
	gid := s.playerGuild[uid]
	if gid <= 0 {
		return
	}
	g := s.guilds[gid]
	if g == nil || g.Members[uid] == nil {
		return
	}
	rows := config.AllGuildTasks()
	if len(rows) == 0 {
		return
	}
	ensureGuildTasksLocked(g, time.Now().Unix())
	changed := false
	for _, gt := range rows {
		if gt.FunType != wantFunType {
			continue
		}
		if wantParam0 > 0 && (len(gt.Parameter) < 2 || gt.Parameter[0] != wantParam0) {
			continue
		}
		ts := g.Tasks[gt.ID]
		if ts == nil {
			maxSch := int32(5)
			if len(gt.Parameter) > 0 {
				if v := gt.Parameter[len(gt.Parameter)-1]; v > 0 {
					maxSch = v
				}
			}
			ts = &model.GuildTaskState{
				TaskID:      gt.ID,
				State:       0,
				CurSchedule: 0,
				MaxSchedule: maxSch,
				RefreshTime: g.TaskRefreshTime,
			}
			g.Tasks[gt.ID] = ts
		}
		if ts.State != 0 || ts.MaxSchedule <= 0 || ts.CurSchedule >= ts.MaxSchedule {
			continue
		}
		next := ts.CurSchedule + delta
		if next > ts.MaxSchedule {
			next = ts.MaxSchedule
		}
		nextState := ts.State
		if next >= ts.MaxSchedule {
			nextState = 1
		}
		if next == ts.CurSchedule && nextState == ts.State {
			continue
		}
		ts.CurSchedule = next
		ts.State = nextState
		s.recordPendingGuildTaskLocked(uid, ts)
		changed = true
	}
	if changed {
		s.saveGlobalLocked()
	}
}

// ConsumeChangedGuildTasks 原子取出并清空该玩家自上次消费以来发生进度/状态变化的
// 公会周常任务副本（按 TaskID 升序），供 HTTP/TCP 网关推 17028 → 17035。
// 无待推项时经 atomic 快路径直接返回 nil（零锁、零分配）。
func (s *Store) ConsumeChangedGuildTasks(uid int32) []*model.GuildTaskState {
	if s == nil || uid <= 0 || s.pendingGuildTaskCount.Load() == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	bucket := s.pendingGuildTaskUpdates[uid]
	if len(bucket) == 0 {
		return nil
	}
	out := make([]*model.GuildTaskState, 0, len(bucket))
	for _, ts := range bucket {
		if ts != nil {
			cp := *ts
			out = append(out, &cp)
		}
	}
	delete(s.pendingGuildTaskUpdates, uid)
	s.pendingGuildTaskCount.Add(-int32(len(bucket)))
	sort.Slice(out, func(i, j int) bool { return out[i].TaskID < out[j].TaskID })
	return out
}
