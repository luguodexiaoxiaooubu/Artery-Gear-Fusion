package storage

import (
	"sort"

	"server/model"
)

const defaultWorldBossHistoryKeep = 12
const defaultWorldBossLinkViewMax = 5

type wbGlobalState struct {
	History  []*model.WorldBossHistoryPeriod
	LinkView *model.WorldBossLinkViewRecord
}

func (s *Store) wbGlobalStateLocked() *wbGlobalState {
	if s == nil {
		return nil
	}
	return &s.wbGlobal
}

func worldBossPlayerCardOf(p *model.Player) model.WorldBossPlayerCard {
	c := cardOf(p)
	return model.WorldBossPlayerCard{
		UID:           c.UID,
		Name:          c.Name,
		Icon:          c.Icon,
		HeadFrame:     p.HeadFrame,
		Level:         c.Level,
		NameCard:      c.NameCard,
		CommanderBG:   c.CommanderBG,
		PVPSeasonRank: c.PVPSeasonRank,
		Birthday:      c.Birthday,
		CreateTime:    c.CreateTime,
		Combat:        c.Combat,
	}
}

func cloneWBHistoryRows(in []*model.WorldBossHistoryRankRow) []*model.WorldBossHistoryRankRow {
	if len(in) == 0 {
		return nil
	}
	out := make([]*model.WorldBossHistoryRankRow, 0, len(in))
	for _, r := range in {
		if r == nil {
			continue
		}
		cp := *r
		cp.Team = cloneWorldBossAGSlice(r.Team)
		out = append(out, &cp)
	}
	return out
}

func cloneWBHistoryPeriod(in *model.WorldBossHistoryPeriod) *model.WorldBossHistoryPeriod {
	if in == nil {
		return nil
	}
	cp := *in
	cp.MaxHitRows = cloneWBHistoryRows(in.MaxHitRows)
	cp.WeekRows = cloneWBHistoryRows(in.WeekRows)
	cp.SeasonRows = cloneWBHistoryRows(in.SeasonRows)
	return &cp
}

func cloneWBHistoryPeriods(in []*model.WorldBossHistoryPeriod) []*model.WorldBossHistoryPeriod {
	if len(in) == 0 {
		return nil
	}
	out := make([]*model.WorldBossHistoryPeriod, 0, len(in))
	for _, p := range in {
		if cp := cloneWBHistoryPeriod(p); cp != nil {
			out = append(out, cp)
		}
	}
	return out
}

func cloneWBLinkViewRecord(in *model.WorldBossLinkViewRecord) *model.WorldBossLinkViewRecord {
	if in == nil {
		return nil
	}
	cp := *in
	cp.FirstList = append([]int32(nil), in.FirstList...)
	return &cp
}

func sortWBHistoryRows(rows []*model.WorldBossHistoryRankRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Score != rows[j].Score {
			return rows[i].Score > rows[j].Score
		}
		return rows[i].UID < rows[j].UID
	})
}

func trimWBHistoryPeriods(periods []*model.WorldBossHistoryPeriod, maxKeep int) []*model.WorldBossHistoryPeriod {
	if maxKeep <= 0 {
		maxKeep = defaultWorldBossHistoryKeep
	}
	if len(periods) <= maxKeep {
		return periods
	}
	// Preserve the latest period for the most recent past seasons while keeping total <= maxKeep.
	protectedIdx := make(map[int]bool)
	seenSeasons := make(map[int32]bool)
	for i := len(periods) - 1; i >= 0 && len(seenSeasons) < 3; i-- {
		p := periods[i]
		if p == nil || p.SeasonID <= 0 || seenSeasons[p.SeasonID] {
			continue
		}
		seenSeasons[p.SeasonID] = true
		protectedIdx[i] = true
	}
	for len(periods) > maxKeep {
		dropIdx := -1
		for i := range periods {
			if !protectedIdx[i] {
				dropIdx = i
				break
			}
		}
		if dropIdx < 0 {
			dropIdx = 0
		}
		periods = append(periods[:dropIdx], periods[dropIdx+1:]...)
		// Recompute protected indices after slice shift.
		protectedIdx = make(map[int]bool)
		seenSeasons = make(map[int32]bool)
		for i := len(periods) - 1; i >= 0 && len(seenSeasons) < 3; i-- {
			p := periods[i]
			if p == nil || p.SeasonID <= 0 || seenSeasons[p.SeasonID] {
				continue
			}
			seenSeasons[p.SeasonID] = true
			protectedIdx[i] = true
		}
	}
	return periods
}

// snapshotWorldBossHistoryRLocked 返回全局往期榜归档深拷贝（调用方须至少持 s.mu.RLock）。
func (s *Store) snapshotWorldBossHistoryRLocked() []*model.WorldBossHistoryPeriod {
	if s == nil {
		return nil
	}
	st := s.wbGlobalStateLocked()
	return cloneWBHistoryPeriods(st.History)
}

// snapshotWorldBossLinkViewRLocked 返回全局播报状态深拷贝（调用方须至少持 s.mu.RLock）。
func (s *Store) snapshotWorldBossLinkViewRLocked() *model.WorldBossLinkViewRecord {
	if s == nil {
		return nil
	}
	st := s.wbGlobalStateLocked()
	return cloneWBLinkViewRecord(st.LinkView)
}

// applyWorldBossGlobalSnapshotLocked 从快照恢复全局总力历史与播报状态（调用方须持 s.mu 写锁）。
func (s *Store) applyWorldBossGlobalSnapshotLocked(snap *storeSnapshot) {
	if s == nil || snap == nil {
		return
	}
	st := s.wbGlobalStateLocked()
	if snap.WorldBossHistory != nil {
		st.History = cloneWBHistoryPeriods(snap.WorldBossHistory)
	}
	if snap.WorldBossLinkView != nil {
		st.LinkView = cloneWBLinkViewRecord(snap.WorldBossLinkView)
	}
}

// ArchiveWorldBossPeriodLocked 在写锁内幂等快照全服指定周期的真实排行并归档到全局持久化域。
// 调用方必须已持有 s.mu 写锁，且应在清空任何玩家该周期积分之前调用。
func (s *Store) ArchiveWorldBossPeriodLocked(seasonID, bossID, weekStart int32, archivedAt int64, maxKeep int) bool {
	if s == nil || seasonID <= 0 {
		return false
	}
	st := s.wbGlobalStateLocked()
	for _, existing := range st.History {
		if existing != nil && existing.SeasonID == seasonID && existing.BossID == bossID && existing.WeekStart == weekStart {
			return false
		}
	}

	var maxHitRows, weekRows, seasonRows []*model.WorldBossHistoryRankRow
	for _, p := range s.players {
		if p == nil || p.Combat == nil || p.Combat.WorldBoss == nil {
			continue
		}
		wb := p.Combat.WorldBoss
		if wb.SeasonID != seasonID {
			continue
		}
		if wb.OwnMaxScore <= 0 && wb.OwnWeekScore <= 0 && wb.OwnSeasonScore <= 0 {
			continue
		}
		card := worldBossPlayerCardOf(p)
		if wb.OwnMaxScore > 0 {
			team := cloneWorldBossAGSlice(wb.MaxHitTeam)
			if len(team) == 0 {
				team = cloneWorldBossAGSlice(wb.LastTeam)
			}
			maxHitRows = append(maxHitRows, &model.WorldBossHistoryRankRow{
				UID:                p.UID,
				Score:              wb.OwnMaxScore,
				PlayerCardSnapshot: card,
				Team:               team,
			})
		}
		if wb.OwnWeekScore > 0 {
			weekRows = append(weekRows, &model.WorldBossHistoryRankRow{
				UID:                p.UID,
				Score:              wb.OwnWeekScore,
				PlayerCardSnapshot: card,
			})
		}
		if wb.OwnSeasonScore > 0 {
			seasonRows = append(seasonRows, &model.WorldBossHistoryRankRow{
				UID:                p.UID,
				Score:              wb.OwnSeasonScore,
				PlayerCardSnapshot: card,
			})
		}
	}

	if len(maxHitRows) == 0 && len(weekRows) == 0 && len(seasonRows) == 0 {
		return false
	}
	sortWBHistoryRows(maxHitRows)
	sortWBHistoryRows(weekRows)
	sortWBHistoryRows(seasonRows)

	st.History = append(st.History, &model.WorldBossHistoryPeriod{
		SeasonID:   seasonID,
		BossID:     bossID,
		WeekStart:  weekStart,
		ArchivedAt: archivedAt,
		MaxHitRows: maxHitRows,
		WeekRows:   weekRows,
		SeasonRows: seasonRows,
	})
	st.History = trimWBHistoryPeriods(st.History, maxKeep)
	s.saveGlobalLocked()
	return true
}

// WorldBossArchivedPeriodAt 按 1 基倒序期号返回往期周期归档快照（index=1 为最近一期）。
func (s *Store) WorldBossArchivedPeriodAt(index int32) *model.WorldBossHistoryPeriod {
	if s == nil || index < 1 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.wbGlobalStateLocked()
	pos := len(st.History) - int(index)
	if pos < 0 || pos >= len(st.History) {
		return nil
	}
	return cloneWBHistoryPeriod(st.History[pos])
}

// WorldBossArchivedSeasonAt 按 1 基倒序返回除 excludeSeasonID 之外的往期赛季终榜归档（取每赛季最新归档）。
func (s *Store) WorldBossArchivedSeasonAt(excludeSeasonID, index int32) *model.WorldBossHistoryPeriod {
	if s == nil || index < 1 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.wbGlobalStateLocked()
	seen := make(map[int32]bool)
	matched := int32(0)
	for i := len(st.History) - 1; i >= 0; i-- {
		p := st.History[i]
		if p == nil || p.SeasonID <= 0 || p.SeasonID == excludeSeasonID || seen[p.SeasonID] {
			continue
		}
		seen[p.SeasonID] = true
		matched++
		if matched == index {
			return cloneWBHistoryPeriod(p)
		}
	}
	return nil
}

// WorldBossArchivedSeasonRank 从已归档历史中查某玩家在指定往期赛季的真实赛季榜名次与分值。
func (s *Store) WorldBossArchivedSeasonRank(uid, seasonID int32) (rank, score int32, ok bool) {
	if s == nil || uid <= 0 || seasonID <= 0 {
		return 0, 0, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.wbGlobalStateLocked()
	for i := len(st.History) - 1; i >= 0; i-- {
		p := st.History[i]
		if p == nil || p.SeasonID != seasonID {
			continue
		}
		for idx, row := range p.SeasonRows {
			if row != nil && row.UID == uid {
				return int32(idx + 1), row.Score, true
			}
		}
		return 0, 0, true
	}
	return 0, 0, false
}

// UpdateWorldBossLinkView 在全服当期最强一击第 1 名产生或易主时更新并持久化播报记录。
func (s *Store) UpdateWorldBossLinkView(seasonID, bossID, weekStart, topUID int32, topName string, maxEntries int) *model.WorldBossLinkViewRecord {
	if s == nil {
		return nil
	}
	if maxEntries <= 0 {
		maxEntries = defaultWorldBossLinkViewMax
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.wbGlobalStateLocked()
	if topUID <= 0 {
		return cloneWBLinkViewRecord(st.LinkView)
	}
	lv := st.LinkView
	if lv == nil || lv.SeasonID != seasonID || lv.BossID != bossID || lv.WeekStart != weekStart {
		lv = &model.WorldBossLinkViewRecord{
			SeasonID:  seasonID,
			BossID:    bossID,
			WeekStart: weekStart,
		}
		st.LinkView = lv
	}
	changed := false
	if len(lv.FirstList) == 0 {
		lv.FirstList = []int32{topUID}
		lv.LastLeaderUID = topUID
		lv.LastLeaderName = topName
		lv.FailName = ""
		changed = true
	} else if lv.LastLeaderUID != topUID {
		lv.FailName = lv.LastLeaderName
		lv.FirstList = append(lv.FirstList, topUID)
		if len(lv.FirstList) > maxEntries {
			lv.FirstList = append([]int32(nil), lv.FirstList[len(lv.FirstList)-maxEntries:]...)
		}
		lv.LastLeaderUID = topUID
		lv.LastLeaderName = topName
		changed = true
	}
	if changed {
		s.saveGlobalLocked()
	}
	return cloneWBLinkViewRecord(lv)
}

// WorldBossLinkViewSnapshot 只读返回当前持久化的 220007 播报记录深拷贝。
func (s *Store) WorldBossLinkViewSnapshot() *model.WorldBossLinkViewRecord {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.wbGlobalStateLocked()
	return cloneWBLinkViewRecord(st.LinkView)
}
