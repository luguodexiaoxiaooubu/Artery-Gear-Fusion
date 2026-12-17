package storage

import (
	"sort"
	"strconv"
	"strings"
)

const GMPlayerPageMaxLimit = 100

// ListGMPlayers 返回匹配玩家的稳定 UID 分页和匹配总数。
func (s *Store) ListGMPlayers(query string, offset, limit int) ([]GMPlayerSummary, int) {
	snapshot := s.gmPlayerDirectorySnapshot()
	if len(snapshot) == 0 {
		return snapshot, 0
	}
	sort.Slice(snapshot, func(i, j int) bool {
		return snapshot[i].UID < snapshot[j].UID
	})

	query = strings.TrimSpace(query)
	queryFold := strings.ToLower(query)
	queryUID, hasQueryUID := int32(0), false
	if parsed, err := strconv.ParseInt(query, 10, 32); err == nil && parsed > 0 {
		queryUID = int32(parsed)
		hasQueryUID = true
	}

	matches := make([]GMPlayerSummary, 0, len(snapshot))
	for _, player := range snapshot {
		if query == "" ||
			(hasQueryUID && player.UID == queryUID) ||
			strings.Contains(strings.ToLower(player.Nickname), queryFold) ||
			strings.Contains(strings.ToLower(player.Account), queryFold) {
			matches = append(matches, player)
		}
	}
	total := len(matches)

	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = GMPlayerSearchLimit
	} else if limit > GMPlayerPageMaxLimit {
		limit = GMPlayerPageMaxLimit
	}
	if offset >= total {
		return make([]GMPlayerSummary, 0), total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return matches[offset:end], total
}

// SearchGMPlayers 保留旧调用签名，空查询返回按 UID 升序的第一页。
func (s *Store) SearchGMPlayers(query string, limit int) []GMPlayerSummary {
	if limit <= 0 || limit > GMPlayerSearchLimit {
		limit = GMPlayerSearchLimit
	}
	result, _ := s.ListGMPlayers(query, 0, limit)
	return result
}

func (s *Store) gmPlayerDirectorySnapshot() []GMPlayerSummary {
	if s == nil {
		return make([]GMPlayerSummary, 0)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	snapshot := make([]GMPlayerSummary, 0, len(s.players))
	for _, player := range s.players {
		if player == nil || player.UID <= 0 {
			continue
		}
		snapshot = append(snapshot, GMPlayerSummary{
			UID:      player.UID,
			Account:  player.AccountID,
			Nickname: player.Name,
			Level:    player.Level,
		})
	}
	return snapshot
}

// LookupGMPlayerBriefs 批量按 UID 只读查询玩家昵称/账号/等级，供 GM 按玩家日志列表快速关联展示。
func (s *Store) LookupGMPlayerBriefs(uids []int32) map[int32]GMPlayerSummary {
	out := make(map[int32]GMPlayerSummary, len(uids))
	if s == nil || len(uids) == 0 {
		return out
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, uid := range uids {
		if uid <= 0 {
			continue
		}
		if _, dup := out[uid]; dup {
			continue
		}
		if p := s.players[uid]; p != nil {
			out[uid] = GMPlayerSummary{
				UID:      p.UID,
				Account:  p.AccountID,
				Nickname: p.Name,
				Level:    p.Level,
			}
		}
	}
	return out
}
