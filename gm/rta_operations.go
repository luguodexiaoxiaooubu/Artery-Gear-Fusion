package gm

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"server/config"
)

type gmCatalogRTASeason struct {
	ID            int32   `json:"id"`
	Name          string  `json:"name"`
	SeasonType    int32   `json:"seasonType"`
	SeasonVer     int32   `json:"seasonVer"`
	SeasonBg      int32   `json:"seasonBg"`
	BattleFrenzy  int32   `json:"battleFrenzy"`
	PreBanSwitch  int32   `json:"preBanSwitch"`
	PreBanNum     int32   `json:"preBanNum"`
	RewardSummary string  `json:"rewardSummary"`
	TableStartAt  *string `json:"tableStartAt,omitempty"`
	TableEndAt    *string `json:"tableEndAt,omitempty"`
	Active        bool    `json:"active"`
	Selected      bool    `json:"selected"`
}

type gmCatalogRTAHero struct {
	ID      int32  `json:"id"`
	Name    string `json:"name"`
	Rare    int32  `json:"rare"`
	Element int32  `json:"element"`
	Career  int32  `json:"career"`
	SpAG    bool   `json:"spAg"`
	IconURL string `json:"iconUrl,omitempty"`
	Banned  bool   `json:"banned"`
}

type gmActiveRTASummary struct {
	Open            bool               `json:"open"`
	Status          string             `json:"status"`
	Source          string             `json:"source"`
	SeasonID        int32              `json:"seasonId"`
	SeasonName      string             `json:"seasonName,omitempty"`
	BattleFrenzy    int32              `json:"battleFrenzy"`
	PreBanNum       int32              `json:"preBanNum"`
	StartAt         *string            `json:"startAt"`
	EndAt           *string            `json:"endAt"`
	OverrideEnabled *bool              `json:"overrideEnabled,omitempty"`
	OverrideStartAt *string            `json:"overrideStartAt"`
	OverrideEndAt   *string            `json:"overrideEndAt"`
	ResetScore      bool               `json:"resetScore"`
	BanList         []int32            `json:"banList"`
	BanHeroes       []gmCatalogRTAHero `json:"banHeroes"`
	MaxBanCount     int                `json:"maxBanCount"`
	LatestSeasonID  int32              `json:"latestSeasonId"`
}

type gmRTACatalog struct {
	Active  *gmActiveRTASummary  `json:"active"`
	Seasons []gmCatalogRTASeason `json:"seasons"`
	Heroes  []gmCatalogRTAHero   `json:"heroes"`
}

type rtaOperationRequest struct {
	Action         string   `json:"action"`
	UpdateSchedule *bool    `json:"updateSchedule"`
	UpdateBanList  *bool    `json:"updateBanList"`
	SeasonID       *int32   `json:"seasonId"`
	Enabled        *bool    `json:"enabled"`
	StartAt        *string  `json:"startAt"`
	EndAt          *string  `json:"endAt"`
	ResetScore     *bool    `json:"resetScore"`
	BanList        *[]int32 `json:"banList"`
	Reason         string   `json:"reason"`
}

func formatRTASeasonName(s *config.RTASeasonConfig) string {
	if s == nil {
		return ""
	}
	if key := strings.TrimSpace(s.SeasonName); key != "" {
		if resolved := resolveI18nKeyText(s.ID, key, false); resolved != "" && !strings.HasPrefix(resolved, "rta_season_") {
			return fmt.Sprintf("第 %d 赛季 · %s", s.ID, resolved)
		}
	}
	return fmt.Sprintf("第 %d 赛季", s.ID)
}

func formatRTASeasonRewardSummary(cfg *config.ConfigManager, s *config.RTASeasonConfig) string {
	if s == nil {
		return "无奖励"
	}
	rewards := s.GradeRewards(1)
	if len(rewards) == 0 {
		return "无赛季结算奖励"
	}
	parts := make([]string, 0, len(rewards))
	for _, r := range rewards {
		if r.ItemID <= 0 {
			continue
		}
		name := strings.TrimSpace(resolveGMDisplayName(cfg, r.ItemID))
		if name != "" {
			parts = append(parts, fmt.Sprintf("%s×%d", name, r.RewardNum))
		} else {
			parts = append(parts, fmt.Sprintf("#%d×%d", r.ItemID, r.RewardNum))
		}
	}
	if len(parts) == 0 {
		return "无赛季结算奖励"
	}
	return "冠军档：" + strings.Join(parts, " + ")
}

func isNoOpRTAOverride(ov *config.RTAOperationOverride) bool {
	if ov == nil {
		return true
	}
	return ov.SeasonID == 0 &&
		ov.Enabled &&
		ov.StartTime == 0 &&
		ov.EndTime == 0 &&
		!ov.ResetScore &&
		len(ov.BanList) == 0
}

func (s *Server) buildRTACatalog(now int64) *gmRTACatalog {
	if s == nil || s.cfg == nil {
		return nil
	}
	res := s.cfg.ResolveRTAAt(now)
	ov := s.cfg.RTAOperationOverrideSnapshot()

	banSet := make(map[int32]bool, len(res.BanList))
	for _, id := range res.BanList {
		banSet[id] = true
	}

	seasonIDs := s.cfg.RTASeasonIDs()
	seasons := make([]gmCatalogRTASeason, 0, len(seasonIDs))
	activeSeasonName := ""
	activeBattleFrenzy := int32(0)
	activePreBanNum := int32(0)
	for _, sid := range seasonIDs {
		sc, ok := s.cfg.RTASeason(sid)
		if !ok || sc == nil {
			continue
		}
		name := formatRTASeasonName(sc)
		isActive := res.SeasonID == sid
		isSelected := ov != nil && ov.SeasonID == sid
		if isActive {
			activeSeasonName = name
			activeBattleFrenzy = sc.BattleFrenzy
			activePreBanNum = sc.PreBanNum
		}
		seasons = append(seasons, gmCatalogRTASeason{
			ID:            sc.ID,
			Name:          name,
			SeasonType:    sc.SeasonType,
			SeasonVer:     sc.SeasonVer,
			SeasonBg:      sc.SeasonBg,
			BattleFrenzy:  sc.BattleFrenzy,
			PreBanSwitch:  sc.PreBanSwitch,
			PreBanNum:     sc.PreBanNum,
			RewardSummary: formatRTASeasonRewardSummary(s.cfg, sc),
			TableStartAt:  unixTimeOrNil(int64(sc.SeasonStart)),
			TableEndAt:    unixTimeOrNil(int64(sc.SeasonEnd)),
			Active:        isActive,
			Selected:      isSelected,
		})
	}

	heroIDs := s.cfg.RTABannableArmorGirlIDs()
	heroes := make([]gmCatalogRTAHero, 0, len(heroIDs))
	heroByID := make(map[int32]gmCatalogRTAHero, len(heroIDs))
	for _, hid := range heroIDs {
		ag, ok := s.cfg.GetArmorGirl(hid)
		if !ok || ag == nil {
			continue
		}
		name := strings.TrimSpace(resolveGMDisplayName(s.cfg, hid))
		if name == "" {
			name = fmt.Sprintf("战姬 #%d", hid)
		}
		h := gmCatalogRTAHero{
			ID:      hid,
			Name:    name,
			Rare:    ag.Rare,
			Element: ag.Element,
			Career:  ag.Career,
			SpAG:    ag.SpAG == 1,
			IconURL: s.resolveIconURL(hid),
			Banned:  banSet[hid],
		}
		heroes = append(heroes, h)
		heroByID[hid] = h
	}

	banList := make([]int32, 0, len(res.BanList))
	banHeroes := make([]gmCatalogRTAHero, 0, len(res.BanList))
	for _, bid := range res.BanList {
		banList = append(banList, bid)
		if h, ok := heroByID[bid]; ok {
			banHeroes = append(banHeroes, h)
		} else {
			name := strings.TrimSpace(resolveGMDisplayName(s.cfg, bid))
			if name == "" {
				name = fmt.Sprintf("战姬 #%d", bid)
			}
			banHeroes = append(banHeroes, gmCatalogRTAHero{
				ID:      bid,
				Name:    name,
				IconURL: s.resolveIconURL(bid),
				Banned:  true,
			})
		}
	}

	status := "default_open"
	switch {
	case res.Source == "closed":
		status = "closed"
	case res.Source == "default":
		if res.Open {
			status = "default_open"
		} else {
			status = "closed"
		}
	case res.Open:
		status = "gm_open"
	case res.EffectiveStart > 0 && now < res.EffectiveStart:
		status = "upcoming"
	case res.EffectiveEnd > 0 && now >= res.EffectiveEnd:
		status = "ended"
	default:
		status = "closed"
	}

	var effStart *string
	var effEnd *string
	if res.Source != "closed" {
		effStart = unixTimeOrNil(res.EffectiveStart)
		effEnd = unixTimeOrNil(res.EffectiveEnd)
	} else {
		effStart = unixTimeOrNil(res.EffectiveStart)
	}

	active := &gmActiveRTASummary{
		Open:           res.Open,
		Status:         status,
		Source:         res.Source,
		SeasonID:       res.SeasonID,
		SeasonName:     activeSeasonName,
		BattleFrenzy:   activeBattleFrenzy,
		PreBanNum:      activePreBanNum,
		StartAt:        effStart,
		EndAt:          effEnd,
		ResetScore:     res.ResetScore,
		BanList:        banList,
		BanHeroes:      banHeroes,
		MaxBanCount:    config.RTAMaxGlobalBanList,
		LatestSeasonID: s.cfg.RTALatestSeasonID(),
	}
	if ov != nil {
		en := ov.Enabled
		active.OverrideEnabled = &en
		active.OverrideStartAt = unixTimeOrNil(ov.StartTime)
		active.OverrideEndAt = unixTimeOrNil(ov.EndTime)
	}

	return &gmRTACatalog{
		Active:  active,
		Seasons: seasons,
		Heroes:  heroes,
	}
}

func (s *Server) handleRTAOperation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if s == nil || s.cfg == nil {
		writeError(w, http.StatusServiceUnavailable, "运营配置不可用")
		return
	}
	var req rtaOperationRequest
	if err := readJSON(w, r, &req); err != nil {
		writeReadJSONError(w, err)
		return
	}
	req.Action = strings.TrimSpace(req.Action)
	req.Reason = strings.TrimSpace(req.Reason)
	if len(req.Reason) > gmReasonLimit {
		writeError(w, http.StatusBadRequest, "操作备注不得超过 256 字节")
		return
	}

	s.operationMu.Lock()
	defer s.operationMu.Unlock()

	prev := s.cfg.RTAOperationOverrideSnapshot()
	var next *config.RTAOperationOverride

	switch req.Action {
	case "restore_auto":
		next = nil
	case "close_rta":
		base := config.RTAOperationOverride{Enabled: false}
		if prev != nil {
			base = *prev
			base.BanList = append([]int32(nil), prev.BanList...)
			base.Enabled = false
		}
		if req.SeasonID != nil {
			if *req.SeasonID < 0 {
				writeError(w, http.StatusBadRequest, "seasonId 不能为负数")
				return
			}
			if *req.SeasonID > 0 {
				if sc, ok := s.cfg.RTASeason(*req.SeasonID); !ok || sc == nil {
					writeError(w, http.StatusNotFound, fmt.Sprintf("RTA 赛季 %d 不存在", *req.SeasonID))
					return
				}
			}
			base.SeasonID = *req.SeasonID
		}
		next = &base
	case "clear_bans":
		if prev != nil {
			base := *prev
			base.BanList = nil
			if !isNoOpRTAOverride(&base) {
				next = &base
			}
		}
	case "", "save", "set":
		updateSchedule := false
		if req.UpdateSchedule != nil {
			updateSchedule = *req.UpdateSchedule
		} else if req.SeasonID != nil || req.Enabled != nil || req.StartAt != nil || req.EndAt != nil || req.ResetScore != nil {
			updateSchedule = true
		}
		updateBanList := false
		if req.UpdateBanList != nil {
			updateBanList = *req.UpdateBanList
		} else if req.BanList != nil {
			updateBanList = true
		}
		if !updateSchedule && !updateBanList {
			writeError(w, http.StatusBadRequest, "请指定要调整的 RTA 赛季排期或全局禁用列表")
			return
		}

		base := config.RTAOperationOverride{Enabled: true}
		if prev != nil {
			base = *prev
			base.BanList = append([]int32(nil), prev.BanList...)
		}

		if updateSchedule {
			if req.SeasonID != nil {
				if *req.SeasonID < 0 {
					writeError(w, http.StatusBadRequest, "seasonId 不能为负数")
					return
				}
				if *req.SeasonID > 0 {
					if sc, ok := s.cfg.RTASeason(*req.SeasonID); !ok || sc == nil {
						writeError(w, http.StatusNotFound, fmt.Sprintf("RTA 赛季 %d 不存在", *req.SeasonID))
						return
					}
				}
				base.SeasonID = *req.SeasonID
			}
			if req.Enabled != nil {
				base.Enabled = *req.Enabled
			} else if prev == nil {
				base.Enabled = true
			}
			start, err := parseOperationTimestamp(req.StartAt)
			if err != nil {
				writeError(w, http.StatusBadRequest, "开始时间"+err.Error())
				return
			}
			end, err := parseOperationTimestamp(req.EndAt)
			if err != nil {
				writeError(w, http.StatusBadRequest, "结束时间"+err.Error())
				return
			}
			if start > 0 && end > 0 && end <= start {
				writeError(w, http.StatusBadRequest, "结束时间必须晚于开始时间")
				return
			}
			base.StartTime = start
			base.EndTime = end
			if req.ResetScore != nil {
				base.ResetScore = *req.ResetScore
			}
		}

		if updateBanList {
			var rawBans []int32
			if req.BanList != nil {
				rawBans = *req.BanList
			}
			seen := make(map[int32]struct{}, len(rawBans))
			for _, id := range rawBans {
				if id <= 0 {
					writeError(w, http.StatusBadRequest, fmt.Sprintf("战姬 ID %d 无效", id))
					return
				}
				if _, dup := seen[id]; dup {
					continue
				}
				if !s.cfg.IsRTABannableArmorGirl(id) {
					writeError(w, http.StatusBadRequest, fmt.Sprintf("战姬 %d 不在 RTA 可选普通战姬列表中", id))
					return
				}
				seen[id] = struct{}{}
			}
			if len(seen) > config.RTAMaxGlobalBanList {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("全局禁用战姬最多允许 %d 名（当前 %d 名）", config.RTAMaxGlobalBanList, len(seen)))
				return
			}
			base.BanList = append([]int32(nil), rawBans...)
		}

		if !isNoOpRTAOverride(&base) {
			next = &base
		}
	default:
		writeError(w, http.StatusBadRequest, "不支持的 action 类型")
		return
	}

	if req.Reason == "" {
		req.Reason = "GM 调整 RTA 赛季排期与全局禁用战姬"
	}

	const action = "operations.rta"
	details := map[string]any{
		"action":   req.Action,
		"previous": prev,
		"next":     next,
		"reason":   req.Reason,
	}
	if err := s.auditAction(action, 0, "attempt", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	if err := s.cfg.SetRTAOperationOverride(next); err != nil {
		details["error"] = err.Error()
		_ = s.auditAction(action, 0, "failure", details)
		writeError(w, http.StatusInternalServerError, "RTA 配置保存失败，请检查配置路径和审计记录")
		return
	}

	catalog := s.buildRTACatalog(time.Now().Unix())
	if catalog != nil && catalog.Active != nil {
		details["activeSeasonId"] = catalog.Active.SeasonID
		details["activeOpen"] = catalog.Active.Open
		details["activeStatus"] = catalog.Active.Status
		details["activeBanCount"] = len(catalog.Active.BanList)
	}
	if err := s.auditAction(action, 0, "success", details); err != nil {
		writeError(w, http.StatusInternalServerError, "设置已保存，结果审计写入失败，请刷新查看实际状态")
		return
	}

	writeJSON(w, http.StatusOK, struct {
		Accepted bool          `json:"accepted"`
		RTA      *gmRTACatalog `json:"rta"`
	}{
		Accepted: true,
		RTA:      catalog,
	})
}
