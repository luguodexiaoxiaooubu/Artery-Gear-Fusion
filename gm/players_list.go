package gm

import (
	"net/http"
	"strconv"
	"strings"

	"server/storage"
)

type gmPlayerSummaryView struct {
	storage.GMPlayerSummary
	Online      bool   `json:"online"`
	InBattle    bool   `json:"inBattle,omitempty"`
	StatusLabel string `json:"statusLabel,omitempty"`
}

func (s *Server) handlePlayersSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	if s == nil || s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "玩家存储不可用")
		return
	}
	values := r.URL.Query()
	offset, ok := parseGMPlayersPageParam(values["offset"], 0)
	if !ok || offset < 0 {
		writeError(w, http.StatusBadRequest, "offset 必须是非负整数")
		return
	}
	limit, ok := parseGMPlayersPageParam(values["limit"], storage.GMPlayerSearchLimit)
	if !ok || limit <= 0 || limit > storage.GMPlayerPageMaxLimit {
		writeError(w, http.StatusBadRequest, "limit 必须是 1 到 100 的整数")
		return
	}

	onlineOnly := false
	if rawOnline, present := values["onlineOnly"]; present {
		if len(rawOnline) != 1 {
			writeError(w, http.StatusBadRequest, "onlineOnly 参数重复")
			return
		}
		v := strings.ToLower(strings.TrimSpace(rawOnline[0]))
		switch v {
		case "", "0", "false":
			onlineOnly = false
		case "1", "true":
			onlineOnly = true
		default:
			writeError(w, http.StatusBadRequest, "onlineOnly 必须是 0/1/true/false")
			return
		}
	}

	query := strings.TrimSpace(values.Get("q"))
	if len(query) > gmSearchQueryLimit {
		writeError(w, http.StatusBadRequest, "搜索词过长")
		return
	}

	onlineMap := s.onlinePlayerMap()
	onlineCount := len(onlineMap)

	var players []storage.GMPlayerSummary
	var total int
	if onlineOnly {
		filtered := make([]storage.GMPlayerSummary, 0, len(onlineMap))
		for scanOffset := 0; len(onlineMap) > 0 && len(filtered) < len(onlineMap); {
			page, matchedTotal := s.store.ListGMPlayers(query, scanOffset, storage.GMPlayerPageMaxLimit)
			if len(page) == 0 {
				break
			}
			for _, p := range page {
				if _, isOnline := onlineMap[p.UID]; isOnline {
					filtered = append(filtered, p)
				}
			}
			scanOffset += len(page)
			if scanOffset >= matchedTotal {
				break
			}
		}
		total = len(filtered)
		if offset < total {
			end := offset + limit
			if end > total {
				end = total
			}
			players = filtered[offset:end]
		} else {
			players = make([]storage.GMPlayerSummary, 0)
		}
	} else {
		players, total = s.store.ListGMPlayers(query, offset, limit)
	}

	views := make([]gmPlayerSummaryView, 0, len(players))
	for _, p := range players {
		view := gmPlayerSummaryView{GMPlayerSummary: p}
		if sess, isOnline := onlineMap[p.UID]; isOnline {
			view.Online = true
			view.InBattle = sess.InBattle
			view.StatusLabel = onlineStatusLabel(sess.InBattle, sess.BattleKind, sess.BattleID)
		}
		views = append(views, view)
	}

	writeJSON(w, http.StatusOK, struct {
		Players     []gmPlayerSummaryView `json:"players"`
		Total       int                   `json:"total"`
		OnlineCount int                   `json:"onlineCount"`
		Offset      int                   `json:"offset"`
		Limit       int                   `json:"limit"`
	}{
		Players:     views,
		Total:       total,
		OnlineCount: onlineCount,
		Offset:      offset,
		Limit:       limit,
	})
}

func parseGMPlayersPageParam(raw []string, defaultValue int) (int, bool) {
	if len(raw) == 0 {
		return defaultValue, true
	}
	if len(raw) != 1 {
		return 0, false
	}
	value, err := strconv.Atoi(strings.TrimSpace(raw[0]))
	if err != nil {
		return 0, false
	}
	return value, true
}
