package gm

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"server/logging"
	"server/storage"
)

// OnlinePlayerSession captures one live authenticated game connection for GM monitoring.
type OnlinePlayerSession struct {
	UID             int32  `json:"uid"`
	RemoteAddr      string `json:"remoteAddr"`
	ConnectedAtUnix int64  `json:"connectedAtUnix"`
	LastActiveUnix  int64  `json:"lastActiveUnix"`
	OnlineSeconds   int64  `json:"onlineSeconds"`
	LastCmdID       int32  `json:"lastCmdId"`
	InBattle        bool   `json:"inBattle"`
	BattleKind      string `json:"battleKind"`
	BattleID        int32  `json:"battleId"`
	SessionID       string `json:"sessionId"`
}

// OnlinePlayerView enriches OnlinePlayerSession with read-only player & guild metadata.
type OnlinePlayerView struct {
	OnlinePlayerSession
	Nickname        string `json:"nickname"`
	Account         string `json:"account"`
	Level           int32  `json:"level"`
	Power           int32  `json:"power"`
	Gold            int64  `json:"gold"`
	Diamond         int32  `json:"diamond"`
	GuildID         int32  `json:"guildId"`
	GuildName       string `json:"guildName"`
	ArmorGirlCount  int    `json:"armorGirlCount"`
	ClearedChapters int    `json:"clearedChapters"`
	StatusLabel     string `json:"statusLabel"`
}

// RuntimeBattleBreakdown summarizes active battle distribution across gameplay modes.
type RuntimeBattleBreakdown struct {
	Total int `json:"total"`
	PVE   int `json:"pve"`
	RTA   int `json:"rta"`
	MOH   int `json:"moh"`
	Other int `json:"other"`
}

type gmKickPlayerRequest struct {
	UID    int32  `json:"uid"`
	Reason string `json:"reason"`
}

func (s *Server) registerOnlinePlayers(mux *http.ServeMux) {
	mux.HandleFunc("/api/online-players", s.handleOnlinePlayers)
	mux.HandleFunc("/api/online-players/kick", s.handleKickOnlinePlayer)
}

func callOnlinePlayers(fn func() []OnlinePlayerSession) (sessions []OnlinePlayerSession) {
	if fn == nil {
		return nil
	}
	defer func() {
		if recover() != nil {
			sessions = nil
		}
	}()
	return fn()
}

func callKickPlayer(fn func(int32, string) bool, uid int32, reason string) (kicked bool, ok bool) {
	if fn == nil {
		return false, false
	}
	defer func() {
		if recover() != nil {
			kicked = false
			ok = false
		}
	}()
	return fn(uid, reason), true
}

func onlineStatusLabel(inBattle bool, battleKind string, battleID int32) string {
	if !inBattle {
		return "大厅"
	}
	kind := strings.ToUpper(strings.TrimSpace(battleKind))
	var base string
	switch {
	case kind == "PVE" || kind == "STAGE" || kind == "CHAPTER" || kind == "MAIN" || strings.HasPrefix(kind, "PVE"):
		base = "PVE 战斗"
	case kind == "RTA" || kind == "PVP" || kind == "ARENA" || strings.Contains(kind, "RTA"):
		base = "RTA 对战"
	case kind == "MOH" || kind == "PROXY" || kind == "AUTO" || strings.Contains(kind, "MOH"):
		base = "代理作战"
	case kind == "GVG" || strings.Contains(kind, "GUILD") || strings.Contains(kind, "BOSS"):
		base = "公会/首领战"
	case kind != "":
		base = fmt.Sprintf("%s 战斗", strings.TrimSpace(battleKind))
	default:
		base = "战斗中"
	}
	if battleID > 0 {
		return fmt.Sprintf("%s #%d", base, battleID)
	}
	return base
}

func classifyBattleBucket(battleKind string) string {
	kind := strings.ToUpper(strings.TrimSpace(battleKind))
	switch {
	case kind == "PVE" || kind == "STAGE" || kind == "CHAPTER" || kind == "MAIN" || strings.HasPrefix(kind, "PVE"):
		return "pve"
	case kind == "RTA" || kind == "PVP" || kind == "ARENA" || strings.Contains(kind, "RTA"):
		return "rta"
	case kind == "MOH" || kind == "PROXY" || kind == "AUTO" || strings.Contains(kind, "MOH"):
		return "moh"
	default:
		return "other"
	}
}

func resolveBattleBreakdown(sessions []OnlinePlayerSession, fallbackTotal int) RuntimeBattleBreakdown {
	var b RuntimeBattleBreakdown
	seenBattle := make(map[string]struct{})
	for _, sess := range sessions {
		if !sess.InBattle {
			continue
		}
		bucket := classifyBattleBucket(sess.BattleKind)
		if sess.BattleID > 0 {
			key := bucket + ":" + strconv.Itoa(int(sess.BattleID))
			if _, dup := seenBattle[key]; dup {
				continue
			}
			seenBattle[key] = struct{}{}
		}
		switch bucket {
		case "pve":
			b.PVE++
		case "rta":
			b.RTA++
		case "moh":
			b.MOH++
		default:
			b.Other++
		}
		b.Total++
	}
	if fallbackTotal > b.Total {
		b.Other += fallbackTotal - b.Total
		b.Total = fallbackTotal
	}
	return b
}

func lookupPlayerGuild(store *storage.Store, uid int32) (int32, string) {
	if store == nil || uid <= 0 {
		return 0, ""
	}
	var guildID int32
	var guildName string
	store.GuildRead(func(w *storage.GuildWorld) {
		if w == nil {
			return
		}
		g := w.GuildOf(uid)
		if g == nil {
			return
		}
		guildID = g.ID
		guildName = g.Name
	})
	return guildID, guildName
}

func (s *Server) onlinePlayerMap() map[int32]OnlinePlayerSession {
	if s == nil || s.options.OnlinePlayers == nil {
		return nil
	}
	raw := callOnlinePlayers(s.options.OnlinePlayers)
	if len(raw) == 0 {
		return nil
	}
	out := make(map[int32]OnlinePlayerSession, len(raw))
	for _, sess := range raw {
		if sess.UID <= 0 {
			continue
		}
		existing, ok := out[sess.UID]
		if !ok || (sess.InBattle && !existing.InBattle) || sess.LastActiveUnix > existing.LastActiveUnix {
			out[sess.UID] = sess
		}
	}
	return out
}

func (s *Server) buildOnlinePlayerViews(now time.Time, sessions []OnlinePlayerSession) []OnlinePlayerView {
	views := make([]OnlinePlayerView, 0, len(sessions))
	nowUnix := now.Unix()
	for _, sess := range sessions {
		if sess.OnlineSeconds <= 0 && sess.ConnectedAtUnix > 0 && nowUnix >= sess.ConnectedAtUnix {
			sess.OnlineSeconds = nowUnix - sess.ConnectedAtUnix
		}
		view := OnlinePlayerView{
			OnlinePlayerSession: sess,
			StatusLabel:         onlineStatusLabel(sess.InBattle, sess.BattleKind, sess.BattleID),
		}
		if s != nil && s.store != nil && sess.UID > 0 {
			if detail, ok := s.store.GMPlayerSnapshot(sess.UID); ok {
				view.Nickname = detail.Player.Nickname
				view.Account = detail.Player.Account
				view.Level = detail.Player.Level
				view.Power = detail.Player.Power
				view.Gold = detail.Player.Gold
				view.Diamond = detail.Player.Diamond
				view.ArmorGirlCount = len(detail.ArmorGirls)
				cleared := 0
				for _, ch := range detail.Chapters {
					if ch.Cleared {
						cleared++
					}
				}
				view.ClearedChapters = cleared
			}
			view.GuildID, view.GuildName = lookupPlayerGuild(s.store, sess.UID)
		}
		views = append(views, view)
	}
	sort.SliceStable(views, func(i, j int) bool {
		if views[i].UID != views[j].UID {
			return views[i].UID < views[j].UID
		}
		return views[i].ConnectedAtUnix < views[j].ConnectedAtUnix
	})
	return views
}

func matchesOnlinePlayerQuery(view OnlinePlayerView, queryLower string) bool {
	if queryLower == "" {
		return true
	}
	if strings.Contains(strconv.FormatInt(int64(view.UID), 10), queryLower) {
		return true
	}
	if strings.Contains(strings.ToLower(view.Nickname), queryLower) {
		return true
	}
	if strings.Contains(strings.ToLower(view.Account), queryLower) {
		return true
	}
	if strings.Contains(strings.ToLower(view.RemoteAddr), queryLower) {
		return true
	}
	if strings.Contains(strings.ToLower(view.GuildName), queryLower) {
		return true
	}
	if strings.Contains(strings.ToLower(view.StatusLabel), queryLower) {
		return true
	}
	if strings.Contains(strings.ToLower(view.BattleKind), queryLower) {
		return true
	}
	return false
}

func (s *Server) handleOnlinePlayers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	values := r.URL.Query()
	query := strings.TrimSpace(values.Get("q"))
	if len(query) > gmSearchQueryLimit {
		writeError(w, http.StatusBadRequest, "搜索词过长")
		return
	}
	stateFilter := strings.ToLower(strings.TrimSpace(values.Get("state")))
	switch stateFilter {
	case "", "all", "battle", "lobby":
	default:
		writeError(w, http.StatusBadRequest, "state 参数无效，仅支持 all / battle / lobby")
		return
	}

	now := time.Now().UTC()
	var rawSessions []OnlinePlayerSession
	if s != nil {
		rawSessions = callOnlinePlayers(s.options.OnlinePlayers)
	}
	allViews := s.buildOnlinePlayerViews(now, rawSessions)

	inBattleCount := 0
	for _, v := range allViews {
		if v.InBattle {
			inBattleCount++
		}
	}

	queryLower := strings.ToLower(query)
	filtered := make([]OnlinePlayerView, 0, len(allViews))
	for _, view := range allViews {
		if stateFilter == "battle" && !view.InBattle {
			continue
		}
		if stateFilter == "lobby" && view.InBattle {
			continue
		}
		if !matchesOnlinePlayerQuery(view, queryLower) {
			continue
		}
		filtered = append(filtered, view)
	}

	fallbackBattles := 0
	if s != nil {
		fallbackBattles = callCount(s.options.ActiveBattleCount)
	}
	breakdown := resolveBattleBreakdown(rawSessions, fallbackBattles)

	writeJSON(w, http.StatusOK, struct {
		Players         []OnlinePlayerView     `json:"players"`
		TotalOnline     int                    `json:"totalOnline"`
		MatchedCount    int                    `json:"matchedCount"`
		InBattleCount   int                    `json:"inBattleCount"`
		BattleBreakdown RuntimeBattleBreakdown `json:"battleBreakdown"`
		KickSupported   bool                   `json:"kickSupported"`
		CapturedAt      string                 `json:"capturedAt"`
	}{
		Players:         filtered,
		TotalOnline:     len(allViews),
		MatchedCount:    len(filtered),
		InBattleCount:   inBattleCount,
		BattleBreakdown: breakdown,
		KickSupported:   s != nil && s.options.KickPlayer != nil,
		CapturedAt:      now.Format(time.RFC3339),
	})
}

func (s *Server) handleKickOnlinePlayer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	var req gmKickPlayerRequest
	if err := readJSON(w, r, &req); err != nil {
		writeReadJSONError(w, err)
		return
	}
	if req.UID <= 0 {
		writeError(w, http.StatusBadRequest, "玩家 UID 无效")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" || len(reason) > gmReasonLimit {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("踢下线原因不能为空且不得超过 %d 字节", gmReasonLimit))
		return
	}
	if s == nil || s.options.KickPlayer == nil {
		writeError(w, http.StatusServiceUnavailable, "当前服务未启用踢下线能力")
		return
	}

	const action = "online.kick"
	details := map[string]any{
		"uid":    req.UID,
		"reason": reason,
	}
	if err := s.auditAction(action, req.UID, "attempt", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	kicked, ok := callKickPlayer(s.options.KickPlayer, req.UID, reason)
	if !ok {
		details["error"] = "kick handler panicked"
		_ = s.auditAction(action, req.UID, "failure", details)
		writeError(w, http.StatusInternalServerError, "踢下线执行异常")
		return
	}

	outcome := "success"
	if !kicked {
		outcome = "not_online"
	}
	details["kicked"] = kicked
	logging.LogAudit("action=%s uid=%d kicked=%v reason=%q", action, req.UID, kicked, reason)
	if err := s.auditAction(action, req.UID, outcome, details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	writeJSON(w, http.StatusOK, struct {
		Accepted bool   `json:"accepted"`
		UID      int32  `json:"uid"`
		Kicked   bool   `json:"kicked"`
		Reason   string `json:"reason"`
	}{
		Accepted: true,
		UID:      req.UID,
		Kicked:   kicked,
		Reason:   reason,
	})
}
