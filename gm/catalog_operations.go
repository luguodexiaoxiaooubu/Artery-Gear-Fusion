package gm

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"server/config"
	"server/storage"
)

type gmCatalogPool struct {
	ID      int32             `json:"id"`
	Name    string            `json:"name"`
	Open    bool              `json:"open"`
	Mode    string            `json:"mode"`
	Enabled bool              `json:"enabled"`
	UpIDs   []int32           `json:"upIds"`
	UpNames map[string]string `json:"upNames,omitempty"`
	StartAt *string           `json:"startAt"`
	EndAt   *string           `json:"endAt"`
}

type gmCatalogActivity struct {
	ID         int32   `json:"id"`
	Name       string  `json:"name"`
	Alias      string  `json:"alias,omitempty"`
	IsResident bool    `json:"isResident"`
	Open       bool    `json:"open"`
	Mode       string  `json:"mode"`
	Enabled    bool    `json:"enabled"`
	StartAt    *string `json:"startAt"`
	EndAt      *string `json:"endAt"`
}

type gmCatalogWorldBoss struct {
	ID                 int32    `json:"id"`
	Name               string   `json:"name"`
	OfficialSeasonMark int32    `json:"officialSeasonMark"`
	BossIDs            []int32  `json:"bossIds"`
	BossNames          []string `json:"bossNames"`
	BossID             int32    `json:"bossId,omitempty"`
	ActiveBossID       int32    `json:"activeBossId,omitempty"`
	ActiveBossName     string   `json:"activeBossName,omitempty"`
	Open               bool     `json:"open"`
	Mode               string   `json:"mode"`
	Enabled            bool     `json:"enabled"`
	StartAt            *string  `json:"startAt"`
	EndAt              *string  `json:"endAt"`
}

type gmActiveWorldBossSummary struct {
	Open             bool    `json:"open"`
	Source           string  `json:"source"`
	SeasonID         int32   `json:"seasonId"`
	SeasonName       string  `json:"seasonName,omitempty"`
	BossID           int32   `json:"bossId"`
	BossName         string  `json:"bossName,omitempty"`
	BossElementBonus int32   `json:"bossElementBonus,omitempty"`
	BossElementName  string  `json:"bossElementName,omitempty"`
	BossBattleID     int32   `json:"bossBattleId,omitempty"`
	BossIdx          int32   `json:"bossIdx,omitempty"`
	BossTotal        int32   `json:"bossTotal,omitempty"`
	StartAt          *string `json:"startAt"`
	EndAt            *string `json:"endAt"`
}

func isRawWorldBossKey(v string) bool {
	return v == "" || strings.HasPrefix(v, "Arenaseason_") || strings.HasPrefix(v, "ui_") || strings.HasPrefix(v, "pic_")
}

func formatWorldBossSeasonName(id int32, name, remark, bossLie string) string {
	// 优先用游戏内 I18n（如 Arenaseason_worldboss_arenaname_01 -> "煌顶比武"），
	// 再回退非键值的自定义备注，避免把旧官服排期时间戳串拼进赛季主标题。
	for _, rawKey := range []string{remark, name} {
		if resolved := resolveI18nKeyText(id, rawKey, false); resolved != "" && !isRawWorldBossKey(resolved) {
			return fmt.Sprintf("第 %d 赛季 · %s", id, resolved)
		}
	}
	for _, raw := range []string{remark, name, bossLie} {
		v := strings.TrimSpace(raw)
		if isRawWorldBossKey(v) {
			continue
		}
		return fmt.Sprintf("第 %d 赛季 · %s", id, v)
	}
	return fmt.Sprintf("总力赛季 #%d", id)
}

func formatWorldBossName(id int32, raw string) string {
	v := strings.TrimSpace(raw)
	if v != "" {
		if resolved := resolveI18nKeyText(id, v, false); resolved != "" && !isRawWorldBossKey(resolved) {
			return resolved
		}
	}
	if isRawWorldBossKey(v) {
		return fmt.Sprintf("Boss #%d", id)
	}
	return v
}

var (
	activityChapterDashSuffixRe  = regexp.MustCompile(`\s*[-－—]\s*第[一二三四五六七八九十0-9]+章$`)
	activityChapterRomanSuffixRe = regexp.MustCompile(`\s*(?:前篇|后篇)?\s*(?:IV|III|II|I)$`)
)

func stripGMActivityChapterSuffix(title string) string {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return ""
	}
	cleaned := activityChapterDashSuffixRe.ReplaceAllString(trimmed, "")
	cleaned = activityChapterRomanSuffixRe.ReplaceAllString(cleaned, "")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return trimmed
	}
	return cleaned
}

// resolveGMActivityName 按游戏内真实展示口径解析活动名：
//  1. 直接查 I18n Timeevent_name_<id>（与客户端 UICopyMainCtrl.lua:1234 一致，覆盖全部常驻活动）；
//  2. 限时活动通过 TimeeventchapterData.replayBelongEvent 或常驻配对 id+900 复用同活动 I18n 标题；
//  3. 无常驻配对的限时/联动活动回退至归属章节标题 Timeeventchapter_chapterTitle_<cid>
//     或图鉴剧情标题 IllustratedBookPlot_name_<cid>（去除章节号后缀）；
//  4. 以上皆缺失时 fail-open 回退至 TimeeventData.name（如 49 积分树或无 I18n 环境）。
func resolveGMActivityName(cfg *config.ConfigManager, activity *config.ActivityEventConfig) (string, string) {
	if activity == nil {
		return "", ""
	}
	rawAlias := sanitizeGMDisplayText(activity.Name, fmt.Sprintf("Timeevent_name_%d", activity.ID))
	resolved := resolveI18nKeyText(activity.ID, fmt.Sprintf("Timeevent_name_%d", activity.ID), false)
	if resolved == "" && cfg != nil {
		if replayID := cfg.ActivityReplayEventID(activity.ID); replayID > 0 {
			resolved = resolveI18nKeyText(replayID, fmt.Sprintf("Timeevent_name_%d", replayID), false)
		}
	}
	if resolved == "" && cfg != nil && activity.IsResident == 0 && activity.ID > 0 && activity.ID < 900 {
		residentID := activity.ID + 900
		if resident, ok := cfg.GetActivityEvent(residentID); ok && resident != nil && resident.IsResident == 1 {
			resolved = resolveI18nKeyText(residentID, fmt.Sprintf("Timeevent_name_%d", residentID), false)
		}
	}
	if resolved == "" && cfg != nil {
		chapterIDs := cfg.ActivityDisplayChapterIDs(activity.ID)
		for _, cid := range chapterIDs {
			if title := resolveI18nKeyText(cid, fmt.Sprintf("Timeeventchapter_chapterTitle_%d", cid), false); title != "" {
				resolved = stripGMActivityChapterSuffix(title)
				break
			}
		}
		if resolved == "" {
			for _, cid := range chapterIDs {
				if title := resolveI18nKeyText(cid, fmt.Sprintf("IllustratedBookPlot_name_%d", cid), false); title != "" {
					resolved = stripGMActivityChapterSuffix(title)
					break
				}
			}
		}
	}
	if resolved == "" {
		return rawAlias, ""
	}
	if rawAlias != "" && rawAlias != resolved {
		return resolved, rawAlias
	}
	return resolved, ""
}

func formatWorldBossElementName(elem int32) string {
	key := fmt.Sprintf("element_%d", elem)
	if resolved := resolveI18nKeyText(elem, key, false); resolved != "" && !isRawWorldBossKey(resolved) {
		return resolved
	}
	return ""
}

func (s *Server) handleCatalogOperations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	if s != nil {
		s.operationMu.Lock()
		defer s.operationMu.Unlock()
	}

	pools := make([]gmCatalogPool, 0)
	activities := make([]gmCatalogActivity, 0)
	worldBosses := make([]gmCatalogWorldBoss, 0)
	var activeWorldBoss *gmActiveWorldBossSummary
	var fleetPlan *gmFleetPlanCatalog
	var rtaCatalog *gmRTACatalog
	if s != nil && s.cfg != nil {
		now := time.Now()
		fleetPlan = s.buildFleetPlanCatalog(now.Unix())
		rtaCatalog = s.buildRTACatalog(now.Unix())
		for _, poolID := range s.cfg.CardpoolIDs() {
			pool, ok := s.cfg.GetCardpool(poolID)
			if !ok || pool == nil {
				continue
			}
			upIDs := make([]int32, 0, len(pool.UPCharacter))
			var upNames map[string]string
			for _, upID := range pool.UPCharacter {
				if upID > 0 {
					upIDs = append(upIDs, upID)
					if name := resolveGMDisplayName(s.cfg, upID); name != "" {
						if upNames == nil {
							upNames = make(map[string]string, len(pool.UPCharacter))
						}
						upNames[strconv.FormatInt(int64(upID), 10)] = name
					}
				}
			}
			row := gmCatalogPool{
				ID:      pool.ID,
				Name:    sanitizeGMDisplayText(pool.Note, fmt.Sprintf("Cardpool_note_%d", pool.ID)),
				Open:    s.cfg.OperationEnabledAt("pool", pool.ID, now.Unix(), storage.GachaPoolOpenAt(pool, now.Unix())),
				Mode:    s.cfg.OperationMode("pool", pool.ID),
				UpIDs:   upIDs,
				UpNames: upNames,
				StartAt: parseGachaTime(pool.UpStartTime),
				EndAt:   parseGachaTime(pool.UpLastTime),
			}
			row.Enabled = row.Open
			if schedule, ok := s.cfg.OperationSchedule("pool", pool.ID); ok {
				row.Enabled = schedule.Enabled
				row.StartAt = unixTimeOrNil(schedule.StartTime)
				row.EndAt = unixTimeOrNil(schedule.EndTime)
			}
			pools = append(pools, row)
		}

		for _, activityID := range s.cfg.AllEventIDs() {
			activity, ok := s.cfg.GetActivityEvent(activityID)
			if !ok || activity == nil {
				continue
			}
			displayName, alias := resolveGMActivityName(s.cfg, activity)
			row := gmCatalogActivity{
				ID:         activity.ID,
				Name:       displayName,
				Alias:      alias,
				IsResident: activity.IsResident == 1,
				Open:       s.cfg.ActivityOpenAt(activity.ID, now.Unix()),
				Mode:       s.cfg.OperationMode("activity", activity.ID),
				StartAt:    unixTimeOrNil(activity.StartTime),
				EndAt:      unixTimeOrNil(activity.EndTime),
			}
			row.Enabled = row.Open
			if schedule, ok := s.cfg.OperationSchedule("activity", activity.ID); ok {
				row.Enabled = schedule.Enabled
				row.StartAt = unixTimeOrNil(schedule.StartTime)
				row.EndAt = unixTimeOrNil(schedule.EndTime)
			}
			activities = append(activities, row)
		}

		res := s.cfg.ResolveWorldBossAt(now.Unix())
		for _, season := range s.cfg.WorldBossSeasons() {
			if season == nil {
				continue
			}
			bossIDs := make([]int32, 0, len(season.BossGroup))
			bossNames := make([]string, 0, len(season.BossGroup))
			for _, bid := range season.BossGroup {
				if bid <= 0 {
					continue
				}
				bossIDs = append(bossIDs, bid)
				bName := fmt.Sprintf("Boss #%d", bid)
				if boss, bok := s.cfg.WorldBossBossByID(bid); bok && boss != nil {
					bName = formatWorldBossName(bid, boss.BossName)
				}
				bossNames = append(bossNames, bName)
			}
			open := res.Open && res.Season != nil && res.Season.ID == season.ID
			mode := s.cfg.OperationMode("worldboss", season.ID)
			row := gmCatalogWorldBoss{
				ID:                 season.ID,
				Name:               formatWorldBossSeasonName(season.ID, season.Name, season.SeasonRemark, season.BossLie),
				OfficialSeasonMark: season.OfficialSeasonMark,
				BossIDs:            bossIDs,
				BossNames:          bossNames,
				Open:               open,
				Mode:               mode,
				Enabled:            false,
				StartAt:            unixTimeOrNil(int64(season.StartTime)),
				EndAt:              unixTimeOrNil(int64(season.EndTime)),
			}
			if open && res.Boss != nil {
				row.ActiveBossID = res.Boss.ID
				row.ActiveBossName = formatWorldBossName(res.Boss.ID, res.Boss.BossName)
			}
			if schedule, ok := s.cfg.OperationSchedule("worldboss", season.ID); ok {
				row.Enabled = schedule.Enabled
				row.BossID = schedule.BossID
				row.StartAt = unixTimeOrNil(schedule.StartTime)
				row.EndAt = unixTimeOrNil(schedule.EndTime)
			}
			worldBosses = append(worldBosses, row)
		}
		activeSummary := &gmActiveWorldBossSummary{
			Open:    res.Open,
			Source:  res.Source,
			StartAt: unixTimeOrNil(res.EffectiveStart),
			EndAt:   unixTimeOrNil(res.EffectiveEnd),
		}
		if res.Season != nil {
			activeSummary.SeasonID = res.Season.ID
			activeSummary.SeasonName = formatWorldBossSeasonName(res.Season.ID, res.Season.Name, res.Season.SeasonRemark, res.Season.BossLie)
			activeSummary.BossTotal = int32(len(res.Season.BossGroup))
		}
		if res.Boss != nil {
			activeSummary.BossID = res.Boss.ID
			activeSummary.BossName = formatWorldBossName(res.Boss.ID, res.Boss.BossName)
			activeSummary.BossElementBonus = res.Boss.BossElementBonus
			activeSummary.BossElementName = formatWorldBossElementName(res.Boss.BossElementBonus)
			activeSummary.BossBattleID = res.Boss.BossBattleID
			activeSummary.BossIdx = res.BossIdx
		}
		activeWorldBoss = activeSummary
	}

	writeJSON(w, http.StatusOK, struct {
		Pools           []gmCatalogPool           `json:"pools"`
		Activities      []gmCatalogActivity       `json:"activities"`
		WorldBosses     []gmCatalogWorldBoss      `json:"worldBosses"`
		ActiveWorldBoss *gmActiveWorldBossSummary `json:"activeWorldBoss,omitempty"`
		FleetPlan       *gmFleetPlanCatalog       `json:"fleetPlan,omitempty"`
		RTA             *gmRTACatalog             `json:"rta,omitempty"`
		ServerTime      string                    `json:"serverTime"`
	}{
		Pools:           pools,
		Activities:      activities,
		WorldBosses:     worldBosses,
		ActiveWorldBoss: activeWorldBoss,
		FleetPlan:       fleetPlan,
		RTA:             rtaCatalog,
		ServerTime:      config.NowCST().Format(time.RFC3339),
	})
}

func parseGachaTime(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	negative := strings.HasPrefix(value, "-")
	digits := strings.TrimPrefix(strings.TrimPrefix(value, "+"), "-")
	if digits == "" {
		return nil
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return nil
		}
	}
	unix, err := strconv.ParseInt(value, 10, 64)
	if err != nil || unix <= 0 || negative {
		return nil
	}
	return unixTimeOrNil(unix)
}

func unixTimeOrNil(unix int64) *string {
	if unix <= 0 {
		return nil
	}
	formatted := time.Unix(unix, 0).UTC().Format(time.RFC3339)
	return &formatted
}
