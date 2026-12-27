package storage

// ============================================================================
// t6 战斗四域（PVP / 世界 Boss / RTA / 肉鸽）存档访问器
//
// 【为什么不改 snapshot.go / sqlite.go / shard.go】
// 四域状态挂在 model.Player.Combat（见 model/combat_state.go 的说明），
// Player 本来就在既有快照通道里整体 JSON 落库，因此这里只需要一个持写锁、
// 惰性初始化、结束即 saveLocked 的访问器，不需要任何新域注册。
//
// 【锁纪律】与 WithHomeState 完全同构：写锁内改内存 + saveLocked，返回深拷贝
// 供 handler 层编码回包，避免 handler 持锁做序列化。
// ============================================================================

import (
	"errors"
	mathrand "math/rand"
	"sort"
	"sync/atomic"
	"time"

	"server/config"
	"server/model"
	"server/pb"
)

// ErrCombatPlayerNotFound 表示该 uid 当前没有玩家记录（登录前或测试夹具）。
var ErrCombatPlayerNotFound = errors.New("storage: combat player not found")

// ensureCombatLocked 惰性初始化四域状态容器。调用者必须持有写锁。
func ensureCombatLocked(p *model.Player) *model.CombatState {
	if p.Combat == nil {
		p.Combat = &model.CombatState{}
	}
	return p.Combat
}

// EnsurePVPLocked 惰性初始化 PVP 块。调用者必须持写锁。
func EnsurePVPLocked(p *model.Player) *model.PVPState {
	c := ensureCombatLocked(p)
	if c.PVP == nil {
		c.PVP = &model.PVPState{Week: &model.PVPStats{}, Best: &model.PVPStats{}}
	}
	if c.PVP.Week == nil {
		c.PVP.Week = &model.PVPStats{}
	}
	if c.PVP.Best == nil {
		c.PVP.Best = &model.PVPStats{}
	}
	return c.PVP
}

// EnsureWorldBossLocked 惰性初始化世界 Boss 块。调用者必须持写锁。
func EnsureWorldBossLocked(p *model.Player) *model.WorldBossState {
	c := ensureCombatLocked(p)
	if c.WorldBoss == nil {
		c.WorldBoss = &model.WorldBossState{}
	}
	return c.WorldBoss
}

// EnsureRTALocked 惰性初始化 RTA 块。调用者必须持写锁。
func EnsureRTALocked(p *model.Player) *model.RTAState {
	c := ensureCombatLocked(p)
	if c.RTA == nil {
		c.RTA = &model.RTAState{}
	}
	return c.RTA
}

// EnsureRogueLocked 惰性初始化肉鸽块。调用者必须持写锁。
func EnsureRogueLocked(p *model.Player) *model.RogueState {
	c := ensureCombatLocked(p)
	if c.Rogue == nil {
		c.Rogue = &model.RogueState{}
	}
	return c.Rogue
}

// WithCombat 在写锁内对四域状态就地变更并落盘，返回变更后的深拷贝。
//
// fn 为 nil 时只读（仍返回深拷贝）。fn 返回错误则不落盘、错误原样上抛——
// 这样 handler 里的「校验失败不写档」语义天然成立，不会出现半写。
func (s *Store) WithCombat(uid int32, fn func(*model.CombatState, *model.Player) error) (*model.CombatState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil {
		return nil, ErrCombatPlayerNotFound
	}
	ensureCombatLocked(player)
	if fn != nil {
		if err := fn(player.Combat, player); err != nil {
			return nil, err
		}
		player.UpdatedAt = time.Now().Unix()
		s.savePlayerLocked(uid)
	}
	return cloneCombatState(player.Combat), nil
}

// CombatSnapshot 返回四域状态深拷贝（只读，不落盘）。
func (s *Store) CombatSnapshot(uid int32) (*model.CombatState, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.players[uid]
	if !ok || p == nil {
		return nil, false
	}
	return cloneCombatState(p.Combat), true
}

func clonePVPFormationSlots(in []*model.PVPFormationSlot) []*model.PVPFormationSlot {
	if in == nil {
		return nil
	}
	out := make([]*model.PVPFormationSlot, len(in))
	for i, s := range in {
		if s != nil {
			cp := *s
			out[i] = &cp
		}
	}
	return out
}

// isArmorGirlInPVPDefendLocked 判断战姬实例 GUID 当前是否在玩家演习防守编队（PVP.DefendSet）中。
// 调用方必须已持有 s.mu（读锁或写锁）。
func (s *Store) isArmorGirlInPVPDefendLocked(uid, agGUID int32) bool {
	if agGUID <= 0 {
		return false
	}
	p := s.players[uid]
	if p == nil || p.Combat == nil || p.Combat.PVP == nil {
		return false
	}
	for _, sl := range p.Combat.PVP.DefendSet {
		if sl != nil && sl.ArmorGirlID == agGUID {
			return true
		}
	}
	return false
}

// IsArmorGirlInPVPDefend 返回指定战姬当前是否在演习防守编队中（供 4001/4015/4016/4028/4029/4036 与属性装配调用）。
func (s *Store) IsArmorGirlInPVPDefend(uid, agGUID int32) bool {
	if s == nil || uid <= 0 || agGUID <= 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.isArmorGirlInPVPDefendLocked(uid, agGUID)
}

// ArmorGirlInPVPMap 批量返回玩家演习防守编队中的所有战姬 GUID 集合（供 10002 登录批量装配，避免 N+1 锁）。
func (s *Store) ArmorGirlInPVPMap(uid int32) map[int32]bool {
	if s == nil || uid <= 0 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.players[uid]
	if p == nil || p.Combat == nil || p.Combat.PVP == nil || len(p.Combat.PVP.DefendSet) == 0 {
		return nil
	}
	out := make(map[int32]bool, len(p.Combat.PVP.DefendSet))
	for _, sl := range p.Combat.PVP.DefendSet {
		if sl != nil && sl.ArmorGirlID > 0 {
			out[sl.ArmorGirlID] = true
		}
	}
	return out
}

// clearPVPDefendRefsLocked 防御性移除演习防守编队中已不存在的战姬引用。调用方须持写锁。
func (s *Store) clearPVPDefendRefsLocked(uid int32, removed map[int32]bool) {
	if len(removed) == 0 {
		return
	}
	p := s.players[uid]
	if p == nil || p.Combat == nil || p.Combat.PVP == nil || len(p.Combat.PVP.DefendSet) == 0 {
		return
	}
	kept := make([]*model.PVPFormationSlot, 0, len(p.Combat.PVP.DefendSet))
	for _, sl := range p.Combat.PVP.DefendSet {
		if sl == nil || removed[sl.ArmorGirlID] {
			continue
		}
		kept = append(kept, sl)
	}
	p.Combat.PVP.DefendSet = kept
}

// SetPVPDefendFormation 单锁原子保存 13001 演习防守编队：
//  1. 对入参 AutoSkillIndex <= 0 的槽位，按同 ArmorGirlID 继承旧 DefendSet 中合法的 AutoSkillIndex
//     （与 1004 preserveSlotAutoSkillIndexes 同口径，防止调整站位清零 1007 已选防守技能方案）；
//  2. 对 inPVP 状态实际翻转（0->1 或 1->0）的战姬严格递增 ag.UpdateTime
//     （客户端 AGDataManager.UpdateData 严格大于旧值才覆盖），返回升序变更 GUID 供双通道 10011 推送；
//  3. 统一落盘并返回深拷贝的已保存槽位。
func (s *Store) SetPVPDefendFormation(uid int32, slots []*model.PVPFormationSlot) ([]*model.PVPFormationSlot, []int32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil {
		return nil, nil, ErrCombatPlayerNotFound
	}
	pvp := EnsurePVPLocked(player)
	oldSet := make(map[int32]bool, len(pvp.DefendSet))
	prevAutoSkill := make(map[int32]int32, len(pvp.DefendSet))
	for _, old := range pvp.DefendSet {
		if old != nil && old.ArmorGirlID > 0 {
			oldSet[old.ArmorGirlID] = true
			if validAutoSkillPlanID(old.AutoSkillIndex) {
				prevAutoSkill[old.ArmorGirlID] = old.AutoSkillIndex
			}
		}
	}
	nextSlots := make([]*model.PVPFormationSlot, 0, len(slots))
	newSet := make(map[int32]bool, len(slots))
	for _, sl := range slots {
		if sl == nil || sl.ArmorGirlID <= 0 {
			continue
		}
		cp := *sl
		if cp.AutoSkillIndex <= 0 {
			if idx, ok := prevAutoSkill[cp.ArmorGirlID]; ok {
				cp.AutoSkillIndex = idx
			}
		}
		nextSlots = append(nextSlots, &cp)
		newSet[cp.ArmorGirlID] = true
	}
	pvp.DefendSet = nextSlots

	flipped := make(map[int32]bool)
	for gid := range oldSet {
		if !newSet[gid] {
			flipped[gid] = true
		}
	}
	for gid := range newSet {
		if !oldSet[gid] {
			flipped[gid] = true
		}
	}
	var changedGUIDs []int32
	if len(flipped) > 0 {
		for _, ag := range s.playerArmorGirls[uid] {
			if ag != nil && flipped[ag.GUID] {
				ag.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
				changedGUIDs = append(changedGUIDs, ag.GUID)
			}
		}
		sort.Slice(changedGUIDs, func(i, j int) bool { return changedGUIDs[i] < changedGUIDs[j] })
	}
	player.UpdatedAt = time.Now().Unix()
	s.savePlayerLocked(uid)
	return clonePVPFormationSlots(pvp.DefendSet), changedGUIDs, nil
}

func clonePVPEnemies(in []*model.PVPEnemy) []*model.PVPEnemy {
	if in == nil {
		return nil
	}
	out := make([]*model.PVPEnemy, len(in))
	for i, e := range in {
		if e != nil {
			cp := *e
			out[i] = &cp
		}
	}
	return out
}

func clonePVPHistoryFormation(in []*model.PVPHistoryFormationSlot) []*model.PVPHistoryFormationSlot {
	if in == nil {
		return nil
	}
	out := make([]*model.PVPHistoryFormationSlot, len(in))
	for i, s := range in {
		if s != nil {
			cp := *s
			out[i] = &cp
		}
	}
	return out
}

func clonePVPHistory(in []*model.PVPHistory) []*model.PVPHistory {
	if in == nil {
		return nil
	}
	out := make([]*model.PVPHistory, len(in))
	for i, h := range in {
		if h != nil {
			cp := *h
			cp.OpponentFormation = clonePVPHistoryFormation(h.OpponentFormation)
			out[i] = &cp
		}
	}
	return out
}

func cloneRTAPicks(in []model.RTAPick) []model.RTAPick {
	if in == nil {
		return nil
	}
	out := make([]model.RTAPick, len(in))
	copy(out, in)
	return out
}

func cloneRTABattleLogs(in []model.RTABattleLogRecord) []model.RTABattleLogRecord {
	if in == nil {
		return nil
	}
	out := make([]model.RTABattleLogRecord, len(in))
	for i, rec := range in {
		cp := rec
		cp.MyTeam = cloneRTAPicks(rec.MyTeam)
		cp.EnemyTeam = cloneRTAPicks(rec.EnemyTeam)
		cp.MyBan = cloneInt32Slice(rec.MyBan)
		cp.EnemyBan = cloneInt32Slice(rec.EnemyBan)
		out[i] = cp
	}
	return out
}

// cloneCombatState 深拷贝四域状态，避免 handler 编码或跨玩家快照读时与写路径共享底层数组或元素指针。
func cloneCombatState(in *model.CombatState) *model.CombatState {
	if in == nil {
		return nil
	}
	out := &model.CombatState{}
	if in.PVP != nil {
		v := *in.PVP
		v.DefendSet = clonePVPFormationSlots(in.PVP.DefendSet)
		v.Enemies = clonePVPEnemies(in.PVP.Enemies)
		v.History = clonePVPHistory(in.PVP.History)
		v.ClaimedRankIDs = cloneInt32Slice(in.PVP.ClaimedRankIDs)
		v.NpcList = clonePVPEnemies(in.PVP.NpcList)
		if in.PVP.NpcCooldowns != nil {
			v.NpcCooldowns = make([]model.PVPNpcCooldown, len(in.PVP.NpcCooldowns))
			copy(v.NpcCooldowns, in.PVP.NpcCooldowns)
		}
		if in.PVP.OppDailyAttacks != nil {
			v.OppDailyAttacks = make([]model.PVPOppRecord, len(in.PVP.OppDailyAttacks))
			copy(v.OppDailyAttacks, in.PVP.OppDailyAttacks)
		}
		if in.PVP.OppRefreshLosses != nil {
			v.OppRefreshLosses = make([]model.PVPOppRecord, len(in.PVP.OppRefreshLosses))
			copy(v.OppRefreshLosses, in.PVP.OppRefreshLosses)
		}
		if in.PVP.Week != nil {
			w := *in.PVP.Week
			v.Week = &w
		}
		if in.PVP.Best != nil {
			w := *in.PVP.Best
			v.Best = &w
		}
		out.PVP = &v
	}
	if in.WorldBoss != nil {
		out.WorldBoss = cloneWorldBossState(in.WorldBoss)
	}
	if in.RTA != nil {
		v := *in.RTA
		v.BanList = cloneInt32Slice(in.RTA.BanList)
		v.IntDatas = cloneInt32Slice(in.RTA.IntDatas)
		v.SelfPicks = cloneRTAPicks(in.RTA.SelfPicks)
		v.SelfBans = cloneInt32Slice(in.RTA.SelfBans)
		v.BattleOrder = cloneInt32Slice(in.RTA.BattleOrder)
		v.Opponent.Picks = cloneRTAPicks(in.RTA.Opponent.Picks)
		v.Opponent.Bans = cloneInt32Slice(in.RTA.Opponent.Bans)
		v.Opponent.Pool = cloneRTAPicks(in.RTA.Opponent.Pool)
		v.RecentBan = cloneInt32Slice(in.RTA.RecentBan)
		v.BattleLogs = cloneRTABattleLogs(in.RTA.BattleLogs)
		out.RTA = &v
	}
	if in.Rogue != nil {
		out.Rogue = cloneRogueState(in.Rogue)
	}
	return out
}

func cloneInt32Int32Map(in map[int32]int32) map[int32]int32 {
	if in == nil {
		return nil
	}
	out := make(map[int32]int32, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneInt32Int32SliceMap(in map[int32][]int32) map[int32][]int32 {
	if in == nil {
		return nil
	}
	out := make(map[int32][]int32, len(in))
	for k, v := range in {
		out[k] = append([]int32(nil), v...)
	}
	return out
}

// ============================================================================
// t6 跨玩家只读聚合（PVP 镜像对手 / 世界 Boss 排行）
//
// 【为什么放在本文件】storage 没有 AllPlayers/Players() 公开枚举接口，
// 而 PVP 的「镜像」与世界 Boss 的排行榜本质上都要遍历全部玩家存档。
// 这里只做**只读**聚合（RLock 内组行、返回深拷贝），不新增域、不改
// snapshot.go / sqlite.go / shard.go 等公共文件，与 SpireProgressRows
// （storage/gap_store.go:252）的做法一致。
// ============================================================================

// PVPDefenderRow 是一条 PVP 防守镜像（其他玩家的防守编队 + 段位信息）。
//
// 只有**真正设置过防守编队**（Combat.PVP.DefendSet 非空）的玩家才会出现在
// 结果里：没有防守阵容的玩家在客户端面板上无可展示内容，编造一套会直接
// 变成「假对手」。Score 取该玩家存档真值，不做任何推断。
type PVPDefenderRow struct {
	PlayerCardSnapshot
	HeadFrame int32
	Score     int32
	Wins      int32
	Defend    int32
	Formation []*model.PVPFormationSlot
}

// AllPlayerUIDs 返回当前加载的所有有效玩家 UID 升序快照（只读）。
func (s *Store) AllPlayerUIDs() []int32 {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	uids := make([]int32, 0, len(s.players))
	for uid, p := range s.players {
		if p != nil && uid > 0 {
			uids = append(uids, uid)
		}
	}
	s.mu.RUnlock()
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	return uids
}

// PVPDefenderRows 返回除 excludeUID 之外所有设置过防守编队的玩家（按分数降序）。
func (s *Store) PVPDefenderRows(excludeUID int32) []PVPDefenderRow {
	s.mu.RLock()
	rows := make([]PVPDefenderRow, 0, len(s.players))
	for uid, p := range s.players {
		if p == nil || uid == excludeUID || p.Combat == nil || p.Combat.PVP == nil {
			continue
		}
		pvp := p.Combat.PVP
		if len(pvp.DefendSet) == 0 {
			continue
		}
		rows = append(rows, PVPDefenderRow{
			PlayerCardSnapshot: cardOf(p),
			HeadFrame:          p.HeadFrame,
			Score:              pvp.Score,
			Wins:               pvp.Wins,
			Defend:             pvp.Defend,
			Formation:          append([]*model.PVPFormationSlot(nil), pvp.DefendSet...),
		})
	}
	s.mu.RUnlock()

	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Score != rows[j].Score {
			return rows[i].Score > rows[j].Score
		}
		return rows[i].UID < rows[j].UID
	})
	return rows
}

// WorldBossRankRow 是一条世界 Boss 排行条目。
//
// ownMaxScore / ownWeekScore / ownSeasonScore 三者分开搬运，绝不互相顶替：
// 客户端 WorldBossDataManager.SetRankData（:170）会分别展示三张榜。
// 三项全 0 的玩家不上榜（未挑战过 = 没有成绩，不伪造 0 分条目）。
type WorldBossRankRow struct {
	PlayerCardSnapshot
	SeasonID       int32
	OwnMaxScore    int32
	OwnWeekScore   int32
	OwnSeasonScore int32
	BattleCount    int32
	MaxHitAddition int32
	LastTeam       []*model.WorldBossAG
	MaxHitTeam     []*model.WorldBossAG
	Logs           []*model.WorldBossLog
}

// WorldBossRankRows 返回某赛季下所有有成绩的玩家（按 ownMaxScore 降序）。
//
// seasonID == 0 表示「不筛赛季」（取全部有成绩的玩家），供赛季表缺失时的降级路径用；
// 调用方应优先传真实赛季 id。
func (s *Store) WorldBossRankRows(seasonID int32) []WorldBossRankRow {
	s.mu.RLock()
	rows := make([]WorldBossRankRow, 0, len(s.players))
	for _, p := range s.players {
		if p == nil || p.Combat == nil || p.Combat.WorldBoss == nil {
			continue
		}
		wb := p.Combat.WorldBoss
		if wb.OwnMaxScore <= 0 && wb.OwnWeekScore <= 0 && wb.OwnSeasonScore <= 0 {
			continue
		}
		if seasonID != 0 && wb.SeasonID != 0 && wb.SeasonID != seasonID {
			continue
		}
		rows = append(rows, WorldBossRankRow{
			PlayerCardSnapshot: cardOf(p),
			SeasonID:           wb.SeasonID,
			OwnMaxScore:        wb.OwnMaxScore,
			OwnWeekScore:       wb.OwnWeekScore,
			OwnSeasonScore:     wb.OwnSeasonScore,
			BattleCount:        wb.BattleCount,
			MaxHitAddition:     wb.MaxHitAddition,
			LastTeam:           cloneWorldBossAGSlice(wb.LastTeam),
			MaxHitTeam:         cloneWorldBossAGSlice(wb.MaxHitTeam),
			Logs:               append([]*model.WorldBossLog(nil), wb.Logs...),
		})
	}
	s.mu.RUnlock()

	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].OwnMaxScore != rows[j].OwnMaxScore {
			return rows[i].OwnMaxScore > rows[j].OwnMaxScore
		}
		return rows[i].UID < rows[j].UID
	})
	return rows
}

// WorldBossTeamOf 返回某玩家世界 Boss 最近一次出战阵容（220004 GetRankTeamInfo 用）。
//
// 只读他人存档的只读视图：没有记录即 ok=false，handler 如实回空阵容。
func (s *Store) WorldBossTeamOf(uid int32) ([]*model.WorldBossAG, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.players[uid]
	if p == nil || p.Combat == nil || p.Combat.WorldBoss == nil || len(p.Combat.WorldBoss.LastTeam) == 0 {
		return nil, false
	}
	return append([]*model.WorldBossAG(nil), p.Combat.WorldBoss.LastTeam...), true
}

// PVPRankRow 是一条竞技场排行条目（13004 PvPRank 用）。
//
// 与 PVPDefenderRows 的区别：上榜不要求设置过防守编队 —— 排行榜看的是打过的
// 分数（pvp.Score）。从未参与过竞技场（Score 与 Attack 均为 0）的玩家不上榜，
// 避免伪造 0 分名次。
type PVPRankRow struct {
	PlayerCardSnapshot
	HeadFrame   int32
	Score       int32
	SeasonScore int32
	Wins        int32
	// Formation 是防守编队快照（可为空：未设置过防守编队的玩家依然可以上榜）。
	Formation []*model.PVPFormationSlot
}

// PVPRankRows 返回全服竞技场周段位排行（Score 降序、UID 升序），最多 limit 条（<=0 不限）。
//
// 只读聚合，与 SpireProgressRows 同构：RLock 内遍历 s.players 组行后排序，
// 不写任何存档。
func (s *Store) PVPRankRows(limit int) []PVPRankRow {
	s.mu.RLock()
	rows := make([]PVPRankRow, 0, len(s.players))
	for _, p := range s.players {
		if p == nil || p.Combat == nil || p.Combat.PVP == nil {
			continue
		}
		pvp := p.Combat.PVP
		if pvp.Score == 0 && pvp.Attack == 0 {
			continue // 从没参与过竞技场：不上榜
		}
		rows = append(rows, PVPRankRow{
			PlayerCardSnapshot: cardOf(p),
			HeadFrame:          p.HeadFrame,
			Score:              pvp.Score,
			SeasonScore:        pvp.SeasonScore,
			Wins:               pvp.Wins,
			Formation:          append([]*model.PVPFormationSlot(nil), pvp.DefendSet...),
		})
	}
	s.mu.RUnlock()

	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Score != rows[j].Score {
			return rows[i].Score > rows[j].Score
		}
		return rows[i].UID < rows[j].UID
	})
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	return rows
}

// PVPSeasonRankRows 返回全服竞技场赛季积分排行（SeasonScore > 0，SeasonScore 降序、Score 降序、UID 升序）。
func (s *Store) PVPSeasonRankRows(limit int) []PVPRankRow {
	s.mu.RLock()
	rows := make([]PVPRankRow, 0, len(s.players))
	for _, p := range s.players {
		if p == nil || p.Combat == nil || p.Combat.PVP == nil {
			continue
		}
		pvp := p.Combat.PVP
		if pvp.SeasonScore <= 0 {
			continue
		}
		rows = append(rows, PVPRankRow{
			PlayerCardSnapshot: cardOf(p),
			HeadFrame:          p.HeadFrame,
			Score:              pvp.Score,
			SeasonScore:        pvp.SeasonScore,
			Wins:               pvp.Wins,
			Formation:          append([]*model.PVPFormationSlot(nil), pvp.DefendSet...),
		})
	}
	s.mu.RUnlock()

	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].SeasonScore != rows[j].SeasonScore {
			return rows[i].SeasonScore > rows[j].SeasonScore
		}
		if rows[i].Score != rows[j].Score {
			return rows[i].Score > rows[j].Score
		}
		return rows[i].UID < rows[j].UID
	})
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	return rows
}

func cloneWorldBossAGSlice(in []*model.WorldBossAG) []*model.WorldBossAG {
	if len(in) == 0 {
		return nil
	}
	out := make([]*model.WorldBossAG, 0, len(in))
	for _, a := range in {
		if a == nil {
			continue
		}
		cp := *a
		out = append(out, &cp)
	}
	return out
}

func cloneWorldBossState(in *model.WorldBossState) *model.WorldBossState {
	if in == nil {
		return nil
	}
	v := *in
	v.LastTeam = cloneWorldBossAGSlice(in.LastTeam)
	v.MaxHitTeam = cloneWorldBossAGSlice(in.MaxHitTeam)
	if len(in.Logs) > 0 {
		v.Logs = make([]*model.WorldBossLog, 0, len(in.Logs))
		for _, l := range in.Logs {
			if l == nil {
				continue
			}
			cp := *l
			cp.Team = cloneWorldBossAGSlice(l.Team)
			v.Logs = append(v.Logs, &cp)
		}
	}
	if len(in.ActiveTeams) > 0 {
		v.ActiveTeams = make([][]*model.WorldBossAG, len(in.ActiveTeams))
		for i, team := range in.ActiveTeams {
			v.ActiveTeams[i] = cloneWorldBossAGSlice(team)
		}
	}
	return &v
}

var wbCSTZone = time.FixedZone("CST", 8*3600)

// WorldBossDailyResetKey 返回以北京时间 05:00 为日切线的业务日期串。
func WorldBossDailyResetKey(now int64) string {
	return time.Unix(now, 0).In(wbCSTZone).Add(-5 * time.Hour).Format("2006-01-02")
}

// ApplyWorldBossDailyResetLocked 在持写锁期间按 05:00 CST 日切推进挑战次数（Help_content_100804 desc5）：
//   - 首次/老存档（DailyResetDate == ""）：幂等初始化为 dailyCap（默认 5）并登记当日；
//   - 同日（DailyResetDate == todayKey）：不重复补发；
//   - 跨过 N 个 05:00 CST 日切：每跨一日 +1 次（可累加），上限为 dailyCap（5），并清零当日 SweepCount。
//
// 禁止以 BattleCount==0 判定迁移：仅比较 DailyResetDate 是否已切到当日。
func ApplyWorldBossDailyResetLocked(wb *model.WorldBossState, dailyCap int32, now int64) bool {
	if wb == nil {
		return false
	}
	if dailyCap <= 0 {
		dailyCap = 5
	}
	key := WorldBossDailyResetKey(now)
	if wb.DailyResetDate == key {
		return false
	}
	if wb.DailyResetDate == "" {
		wb.DailyResetDate = key
		wb.BattleCount = dailyCap
		wb.SweepCount = 0
		return true
	}
	prevDay, err1 := time.Parse("2006-01-02", wb.DailyResetDate)
	curDay, err2 := time.Parse("2006-01-02", key)
	if err1 != nil || err2 != nil {
		wb.DailyResetDate = key
		if wb.BattleCount < dailyCap {
			wb.BattleCount++
			if wb.BattleCount > dailyCap {
				wb.BattleCount = dailyCap
			}
		}
		wb.SweepCount = 0
		return true
	}
	elapsedDays := int32(curDay.Sub(prevDay) / (24 * time.Hour))
	if elapsedDays <= 0 {
		// 时钟回拨：绝不白送次数。
		return false
	}
	if wb.BattleCount < 0 {
		wb.BattleCount = 0
	}
	nextCount := int64(wb.BattleCount) + int64(elapsedDays)
	if nextCount > int64(dailyCap) {
		nextCount = int64(dailyCap)
	}
	wb.BattleCount = int32(nextCount)
	wb.SweepCount = 0
	wb.DailyResetDate = key
	return true
}

// ResetWorldBossWeeklyBattleCountLocked 在每周结算边界（周一 05:00 CST）清零上周未消耗次数，
// 再按新周起始日（weekStart）至 now 跨过的每日 05:00 结算点累加每日 +1 次（上限 dailyCap）：
//   - 周一 05:00（新周首日）：清零旧未用次数 + 当日 1 次 => BattleCount = 1；
//   - 周三（新周第 3 日首次上线）：0 + 3 => BattleCount = 3；
//   - 跨 5 天以上：上限 dailyCap（5）。
func ResetWorldBossWeeklyBattleCountLocked(wb *model.WorldBossState, weekStart int32, dailyCap int32, now int64) {
	if wb == nil {
		return
	}
	if dailyCap <= 0 {
		dailyCap = 5
	}
	wb.BattleCount = 0
	wb.SweepCount = 0
	base := now
	if weekStart > 0 && int64(weekStart) <= now {
		base = int64(weekStart)
	}
	wb.DailyResetDate = WorldBossDailyResetKey(base - 24*3600)
	ApplyWorldBossDailyResetLocked(wb, dailyCap, now)
}

// CommitWorldBossSweep 在单一写锁内原子完成扫荡前置校验、05:00 日切迁移、
// ItemcostData[69000002]（1075×10 + 1009×30 乘以 sweepCount）真实扣费、
// BattleCount 递减、周/赛季积分与 Boss 经验累加，以及 14 域奖励入包。
func (s *Store) CommitWorldBossSweep(
	uid int32,
	sweepCount int32,
	dailyCap int32,
	now int64,
	seasonID, bossID, weekStart int32,
	scorePerSweep, teamExpPerSweep int32,
	costs []config.ItemCostEntry,
	rewards []*pb.Reward,
	cfg *config.ConfigManager,
) (*model.WorldBossState, *GrantResult, pb.ErrorEnum, error) {
	if sweepCount <= 0 {
		return nil, nil, pb.ErrorEnum_ErrorEnum_FAIL, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil {
		return nil, nil, pb.ErrorEnum_ErrorEnum_FAIL, ErrCombatPlayerNotFound
	}
	wb := EnsureWorldBossLocked(player)
	if weekStart > 0 && wb.WeekStart != 0 && wb.WeekStart != weekStart {
		wb.WeekStart = weekStart
		wb.OwnWeekScore = 0
		wb.OwnMaxScore = 0
		wb.MaxHitHurt = 0
		wb.MaxHitAddition = 0
		wb.MaxHitTeam = nil
		ResetWorldBossWeeklyBattleCountLocked(wb, weekStart, dailyCap, now)
	} else {
		ApplyWorldBossDailyResetLocked(wb, dailyCap, now)
	}

	if wb.OwnMaxScore <= 0 {
		return cloneWorldBossState(wb), nil, pb.ErrorEnum_ErrorEnum_WorldBossSweepNoScore, nil
	}
	if wb.BattleCount < sweepCount {
		return cloneWorldBossState(wb), nil, pb.ErrorEnum_ErrorEnum_WorldBossCountLimit, nil
	}

	// 前置校验所有费用（任一不足零改动）
	for _, cost := range costs {
		if cost.ItemID <= 0 || cost.CostNum <= 0 {
			continue
		}
		total64 := int64(cost.CostNum) * int64(sweepCount)
		if total64 <= 0 || total64 > int64(1<<31-1) {
			return cloneWorldBossState(wb), nil, pb.ErrorEnum_ErrorEnum_InsufficientToConsume, nil
		}
		if !s.hasCurrencyAtLocked(uid, cost.ItemID, total64, now) {
			if cost.ItemID == pb.CoinStrength {
				return cloneWorldBossState(wb), nil, pb.ErrorEnum_ErrorEnum_NoPower, nil
			}
			return cloneWorldBossState(wb), nil, pb.ErrorEnum_ErrorEnum_InsufficientToConsume, nil
		}
	}

	// 原子扣费
	for _, cost := range costs {
		if cost.ItemID <= 0 || cost.CostNum <= 0 {
			continue
		}
		total64 := int64(cost.CostNum) * int64(sweepCount)
		total := int32(total64)
		if !s.deductCurrencyAtLocked(uid, cost.ItemID, total64, now) {
			if cost.ItemID == pb.CoinStrength {
				return cloneWorldBossState(wb), nil, pb.ErrorEnum_ErrorEnum_NoPower, nil
			}
			return cloneWorldBossState(wb), nil, pb.ErrorEnum_ErrorEnum_InsufficientToConsume, nil
		}
		s.recordCurrencySpendTaskLocked(uid, cost.ItemID, total)
	}

	if seasonID > 0 {
		wb.SeasonID = seasonID
	}
	if bossID > 0 {
		wb.BossID = bossID
	}
	if weekStart > 0 && wb.WeekStart != weekStart {
		wb.WeekStart = weekStart
		wb.OwnWeekScore = 0
	}
	wb.BattleCount -= sweepCount
	wb.SweepCount += sweepCount
	totalScore := int64(scorePerSweep) * int64(sweepCount)
	if totalScore > 0 {
		if int64(wb.OwnWeekScore)+totalScore > int64(1<<31-1) {
			wb.OwnWeekScore = 1<<31 - 1
		} else {
			wb.OwnWeekScore += int32(totalScore)
		}
		if int64(wb.OwnSeasonScore)+totalScore > int64(1<<31-1) {
			wb.OwnSeasonScore = 1<<31 - 1
		} else {
			wb.OwnSeasonScore += int32(totalScore)
		}
	}
	if teamExpPerSweep > 0 {
		wb.Exp += teamExpPerSweep * sweepCount
	}

	// 14 域分发奖励
	grantRes := &GrantResult{}
	rnd := mathrand.New(mathrand.NewSource(nextWorldBossSweepGrantSeed(uid)))
	for _, rw := range rewards {
		if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
			continue
		}
		s.grantSingleRewardLocked(uid, rw.GetDefId(), rw.GetCount(), cfg, rnd, grantRes)
	}
	s.RecordWorldBossSweepLocked(uid, sweepCount)
	player.UpdatedAt = time.Now().Unix()
	s.savePlayerLocked(uid)
	return cloneWorldBossState(wb), grantRes, pb.Err_Success, nil
}

var wbSweepGrantRNGSeq uint64

func nextWorldBossSweepGrantSeed(uid int32) int64 {
	seq := atomic.AddUint64(&wbSweepGrantRNGSeq, 1)
	mix := uint64(time.Now().UnixNano()) ^ (uint64(uint32(uid)) * 0x9e3779b97f4a7c15) ^ (seq * 0x517cc1b727220a95)
	return int64(mix)
}

var pvpBusinessCSTLoc = time.FixedZone("CST", 8*3600)

func pvpBusinessDayKeyAt(nowUnix int64) int32 {
	t := time.Unix(nowUnix, 0).In(pvpBusinessCSTLoc).Add(-5 * time.Hour)
	return int32(t.Year()*10000 + int(t.Month())*100 + t.Day())
}

// PVPBuyChallengeTimesResult 承载 13008 单锁原子购买挑战次数的结果。
type PVPBuyChallengeTimesResult struct {
	Code              int32
	ChallengeTimes    int32
	ChallengeBuyTimes int32
	DiamondAfter      int32
	DiamondSpent      int32
}

// BuyPVPChallengeTimes 在单把 s.mu 写锁内原子执行 13008 PvPChallengeTimesBuy：
// 1) EnsurePVPLocked + 05:00 CST 跨日同步 + 赛季编号回填；
// 2) buyMax 上限校验；
// 3) 钻石余额校验 + 扣钻 + 资源消耗任务埋点与进度重算；
// 4) 更新 ChallengeTimes / ChallengeBuyTimes 并防抖落盘。
// 消除两次 WithCombat 间的 TOCTOU 并发超买与扣钻白亏。
func (s *Store) BuyPVPChallengeTimes(uid, no, price, buyMax, times int32, nowTime int64) PVPBuyChallengeTimesResult {
	if s == nil || uid <= 0 {
		return PVPBuyChallengeTimesResult{Code: int32(pb.Err_ParamError)}
	}
	if times <= 0 {
		times = 1
	}
	if nowTime <= 0 {
		nowTime = time.Now().Unix()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.players[uid]
	if p == nil {
		return PVPBuyChallengeTimesResult{Code: int32(pb.Err_ParamError)}
	}
	pvp := EnsurePVPLocked(p)
	dayKey := pvpBusinessDayKeyAt(nowTime)
	dirty := false
	if pvp.ChallengeResetDay != dayKey {
		if pvp.ChallengeResetDay != 0 {
			pvp.ChallengeTimes = 0
			pvp.ChallengeBuyTimes = 0
			pvp.OppDailyAttacks = nil
		}
		pvp.ChallengeResetDay = dayKey
		dirty = true
	}
	if no > 0 && pvp.No == 0 {
		// 仅允许写入真实 ArenaseasonData 行 id，绝不用客户端 arenatype(1/2) 覆盖赛季 id；
		// 由调用方传入规范化后的赛季 id（0 表示不修改）。
		pvp.No = no
		dirty = true
	}
	if buyMax > 0 && pvp.ChallengeBuyTimes >= buyMax {
		if dirty {
			p.UpdatedAt = nowTime
			s.savePlayerLocked(uid)
		}
		return PVPBuyChallengeTimesResult{
			Code:              int32(pb.ErrorEnum_ErrorEnum_InsufficientTimes),
			ChallengeTimes:    pvp.ChallengeTimes,
			ChallengeBuyTimes: pvp.ChallengeBuyTimes,
		}
	}
	var spent int32
	if price > 0 {
		if p.Diamond < price {
			if dirty {
				p.UpdatedAt = nowTime
				s.savePlayerLocked(uid)
			}
			return PVPBuyChallengeTimesResult{
				Code:              int32(pb.Err_CostNotEnough),
				ChallengeTimes:    pvp.ChallengeTimes,
				ChallengeBuyTimes: pvp.ChallengeBuyTimes,
			}
		}
		p.Diamond -= price
		spent = price
		s.recordCurrencySpendTaskLocked(uid, pb.CoinDiamond, price)
		s.recomputeTaskProgressLocked(uid)
	}
	// 允许 ChallengeTimes 变为负数：客户端 UIJJCMainCtrl.lua:186-188 / UITipsCtrl.lua:80-88
	// 以 allCishu(10) - ChallengeTimes 展示并计算剩余次数，满次或未用尽时购买亦须精确增加 +times。
	pvp.ChallengeTimes -= times
	pvp.ChallengeBuyTimes++
	p.UpdatedAt = nowTime
	s.savePlayerLocked(uid)
	return PVPBuyChallengeTimesResult{
		Code:              int32(pb.Err_Success),
		ChallengeTimes:    pvp.ChallengeTimes,
		ChallengeBuyTimes: pvp.ChallengeBuyTimes,
		DiamondAfter:      p.Diamond,
		DiamondSpent:      spent,
	}
}

// PVPRefreshResult 是 SpendAndRefreshPVP 的原子结果。
type PVPRefreshResult struct {
	Code         int32
	Rolled       []*model.PVPEnemy
	RefreshTime  int32
	RefreshTimes int32
	Wins         int32
	CostDefID    int32
	CostSpent    int32
	CostAfter    int32
}

// SpendAndRefreshPVP 在单把 s.mu 写锁内原子校验刷新冷却/扣费（typ==1 付费刷新按
// ArenaseasonData.refreshCost/refreshNum 扣钻或道具，typ!=1 免费刷新到期重置 RefreshTimes=0）
// 并应用新的对手池，消除扣费与刷新之间的竞态。
func (s *Store) SpendAndRefreshPVP(
	uid int32,
	typ int32,
	costDefID, costNum int32,
	cd int32,
	nowTime int64,
	rollFn func(pvp *model.PVPState) []*model.PVPEnemy,
) PVPRefreshResult {
	if s == nil || uid <= 0 {
		return PVPRefreshResult{Code: int32(pb.Err_ParamError)}
	}
	if nowTime <= 0 {
		nowTime = time.Now().Unix()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.players[uid]
	if p == nil {
		return PVPRefreshResult{Code: int32(pb.Err_ParamError)}
	}
	pvp := EnsurePVPLocked(p)
	dayKey := pvpBusinessDayKeyAt(nowTime)
	if pvp.ChallengeResetDay != dayKey {
		if pvp.ChallengeResetDay != 0 {
			pvp.ChallengeTimes = 0
			pvp.ChallengeBuyTimes = 0
			pvp.OppDailyAttacks = nil
		}
		pvp.ChallengeResetDay = dayKey
	}

	if typ != 1 && pvp.RefreshTimes > 0 && pvp.RefreshTime != 0 && nowTime < int64(pvp.RefreshTime) {
		return PVPRefreshResult{Code: int32(pb.ErrorEnum_ErrorEnum_InsufficientTimes)}
	}

	var spent, after int32
	if typ == 1 && costNum > 0 {
		if costDefID <= 0 {
			costDefID = pb.CoinDiamond
		}
		switch costDefID {
		case pb.CoinDiamond:
			if p.Diamond < costNum {
				return PVPRefreshResult{Code: int32(pb.Err_CostNotEnough)}
			}
			p.Diamond -= costNum
			spent = costNum
			after = p.Diamond
			s.recordCurrencySpendTaskLocked(uid, pb.CoinDiamond, costNum)
			s.recomputeTaskProgressLocked(uid)
		case pb.CoinGold:
			if p.Gold < int64(costNum) {
				return PVPRefreshResult{Code: int32(pb.Err_CostNotEnough)}
			}
			p.Gold -= int64(costNum)
			spent = costNum
			after = int32(p.Gold)
			s.recordCurrencySpendTaskLocked(uid, pb.CoinGold, costNum)
			s.recomputeTaskProgressLocked(uid)
		default:
			items := s.playerItems[uid]
			it := items[costDefID]
			if it == nil || it.Count < costNum {
				return PVPRefreshResult{Code: int32(pb.Err_CostNotEnough)}
			}
			it.Count -= costNum
			if it.Count <= 0 {
				delete(items, costDefID)
				after = 0
			} else {
				after = it.Count
			}
			spent = costNum
		}
	}

	if rollFn != nil {
		pvp.Enemies = rollFn(pvp)
	}
	pvp.RepeatTimes = 0
	pvp.CurrentStreak = 0
	pvp.OppRefreshLosses = nil
	if typ == 1 {
		if pvp.RefreshTimes <= 0 {
			pvp.RefreshTimes = 1
		}
		pvp.RefreshTimes++
	} else {
		// 免费刷新触发新一轮 CD，置 RefreshTimes=1 使客户端在 CD 内切为「付费刷新」
		// （UIJJCMainCtrl.lua:234；CD 到期后客户端与下次 13000/13003 自动归零回「免费刷新」）。
		pvp.RefreshTimes = 1
	}
	pvp.RefreshTime = int32(nowTime) + cd
	p.UpdatedAt = nowTime
	s.savePlayerLocked(uid)
	return PVPRefreshResult{
		Code:         int32(pb.Err_Success),
		Rolled:       clonePVPEnemies(pvp.Enemies),
		RefreshTime:  pvp.RefreshTime,
		RefreshTimes: pvp.RefreshTimes,
		Wins:         pvp.CurrentStreak,
		CostDefID:    costDefID,
		CostSpent:    spent,
		CostAfter:    after,
	}
}
