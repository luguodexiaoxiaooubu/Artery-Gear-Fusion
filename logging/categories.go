package logging

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"strings"
)

// Registered log category identifiers exposed to callers and GM inspection APIs.
const (
	CategoryServerTraffic   = "server_traffic"
	CategoryCombatBattles   = "combat_battles"
	CategoryNetworkProtocol = "network_protocol"
	CategoryEconomyMail     = "economy_mail"
	CategorySocialGuild     = "social_guild"
	CategoryGMAudit         = "gm_audit"
	CategorySystemErrors    = "system_errors"
	CategoryClientRuntime   = "client_runtime"
)

type categorySpec struct {
	Name        string
	Filename    string
	Description string
	Canonical   string
	Routed      bool // true for categorized rotating sinks wired to the main teeWriter
	Match       func(p []byte) bool
}

var (
	combatCategoryTags = [][]byte{
		[]byte("[RTA]"),
		[]byte("[RTA-BOT]"),
		[]byte("[BATTLE_INIT]"),
		[]byte("[TURN]"),
		[]byte("[TURN_SKIP]"),
		[]byte("[TURN_END]"),
		[]byte("[CAST_END]"),
		[]byte("[DMG]"),
		[]byte("[BUFF]"),
		[]byte("[SHIELD]"),
		[]byte("[GAUGE]"),
		[]byte("[COMBAT]"),
		[]byte("[Combat]"),
		[]byte("[TCP-BATTLE]"),
		[]byte("[SKILL]"),
		[]byte("[SKILLFW]"),
		[]byte("[SkillText]"),
		[]byte("[PVE]"),
		[]byte("[PVP]"),
		[]byte("[WB]"),
		[]byte("[WEEKLYBOSS]"),
		[]byte("[ROGUE]"),
		[]byte("[MOH]"),
		[]byte("[AI]"),
		[]byte("[T125]"),
		[]byte("[T82]"),
		[]byte("[B03]"),
		[]byte("[b03L06]"),
		[]byte("[B03L03]"),
		[]byte("[heroB04]"),
		[]byte("[T50]"),
		[]byte("[T54]"),
		[]byte("[T182"),
		[]byte("[T290]"),
		[]byte("[SQUAD]"),
		[]byte("[LOG] server="),
		[]byte("[CAT=combat_battles]"),
	}

	networkCategoryTags = [][]byte{
		[]byte("[HTTP]"),
		[]byte("[HTTP-CDN]"),
		[]byte("[TCP]"),
		[]byte("[LOGIN]"),
		[]byte("[AUTH]"),
		[]byte("[NET]"),
		[]byte("[SESSION]"),
		[]byte("[SLOW_HTTP]"),
		[]byte("[SLOW_TCP]"),
		[]byte("[PORT_ERROR]"),
		[]byte("[PPROF]"),
		[]byte("[CAT=network_protocol]"),
	}

	economyCategoryTags = [][]byte{
		[]byte("[MAIL]"),
		[]byte("[ECONOMY]"),
		[]byte("[SHOP]"),
		[]byte("[GACHA]"),
		[]byte("[Gacha]"),
		[]byte("[HOME]"),
		[]byte("[FLEET]"),
		[]byte("[CATBALL]"),
		[]byte("[SuperCat]"),
		[]byte("[REWARD]"),
		[]byte("[DROP]"),
		[]byte("[ITEM]"),
		[]byte("[RECHARGE]"),
		[]byte("[BuyActGoods]"),
		[]byte("[BuyTicketBossTimes]"),
		[]byte("[WEAPON]"),
		[]byte("[GROWTH]"),
		[]byte("[STAR]"),
		[]byte("[TASK]"),
		[]byte("[NEWPASS]"),
		[]byte("[GM-MAIL]"),
		[]byte("[CAT=economy_mail]"),
	}

	socialCategoryTags = [][]byte{
		[]byte("[GUILD]"),
		[]byte("[GVG]"),
		[]byte("[GUILDGVG]"),
		[]byte("[GUILDBOSS]"),
		[]byte("[CHAT]"),
		[]byte("[FRIEND]"),
		[]byte("[SOCIAL]"),
		[]byte("[RTA-MATCH]"),
		[]byte("[RTA-BP]"),
		[]byte("[CAT=social_guild]"),
	}

	gmAuditCategoryTags = [][]byte{
		[]byte("[GM]"),
		[]byte("[GM-AUDIT]"),
		[]byte("[GM-AUTH]"),
		[]byte("[GM-MAIL]"),
		[]byte("[GM-KICK]"),
		[]byte("[GM-OPS]"),
		[]byte("[GM-BROADCAST]"),
		[]byte("gm_audit"),
		[]byte("[CAT=gm_audit]"),
	}

	systemErrorExactTags = [][]byte{
		[]byte("[ERROR]"),
		[]byte("[WARN]"),
		[]byte("[FATAL]"),
		[]byte("[PANIC]"),
		[]byte("[SLOW]"),
		[]byte("[SLOW_HTTP]"),
		[]byte("[SLOW_TCP]"),
		[]byte("[BOOT]"),
		[]byte("[INIT]"),
		[]byte("[STORAGE]"),
		[]byte("[DB]"),
		[]byte("[MEM_RECLAIM]"),
		[]byte("[PORT_ERROR]"),
		[]byte("level=WARN"),
		[]byte("level=ERROR"),
		[]byte(`"level":"WARN"`),
		[]byte(`"level":"ERROR"`),
		[]byte("[CAT=system_errors]"),
	}
)

// orderedCategories defines the fixed whitelist of known log categories.
// Never construct filesystem paths from raw caller input; always resolve via this table.
var orderedCategories = []categorySpec{
	{
		Name:        CategoryServerTraffic,
		Filename:    "server_traffic.log",
		Description: "Aggregate server traffic and runtime log",
		Canonical:   "[LOG]",
		Routed:      false,
	},
	{
		Name:        CategoryCombatBattles,
		Filename:    "combat_battles.log",
		Description: "Combat, skill, damage, buff, shield, RTA, and AI battle traces",
		Canonical:   "[COMBAT]",
		Routed:      true,
		Match:       isBattleLogLine,
	},
	{
		Name:        CategoryNetworkProtocol,
		Filename:    "network_protocol.log",
		Description: "HTTP/TCP protocol traffic, CmdID latency, login, auth, and session lifecycle",
		Canonical:   "[NET]",
		Routed:      true,
		Match:       isNetworkLogLine,
	},
	{
		Name:        CategoryEconomyMail,
		Filename:    "economy_mail.log",
		Description: "Mail, broadcast delivery, shop, gacha, rewards, currency, fleet and catball economy",
		Canonical:   "[ECONOMY]",
		Routed:      true,
		Match:       isEconomyLogLine,
	},
	{
		Name:        CategorySocialGuild,
		Filename:    "social_guild.log",
		Description: "Guild, GVG, guild boss, chat, friend, and RTA matchmaking/BP events",
		Canonical:   "[SOCIAL]",
		Routed:      true,
		Match:       isSocialLogLine,
	},
	{
		Name:        CategoryGMAudit,
		Filename:    "gm_audit.log",
		Description: "GM admin actions, auth events, broadcasts, config overrides, and player edits",
		Canonical:   "[GM-AUDIT]",
		Routed:      true,
		Match:       isGMAuditLogLine,
	},
	{
		Name:        CategorySystemErrors,
		Filename:    "system_errors.log",
		Description: "Panics, errors, warnings, slow requests, startup/shutdown, storage/DB, and memory reclaim",
		Canonical:   "[ERROR]",
		Routed:      true,
		Match:       isSystemErrorLogLine,
	},
	{
		Name:        CategoryClientRuntime,
		Filename:    "client_runtime.log",
		Description: "Client ADB logcat runtime and exception stream",
		Canonical:   "[CLIENT LOG]",
		Routed:      false,
	},
}

var categorySpecByName = func() map[string]categorySpec {
	m := make(map[string]categorySpec, len(orderedCategories))
	for _, spec := range orderedCategories {
		m[spec.Name] = spec
	}
	return m
}()

func lookupCategorySpec(category string) (categorySpec, bool) {
	key := strings.TrimSpace(strings.ToLower(category))
	if key == "" || strings.ContainsAny(key, `/\.`+"\x00") {
		return categorySpec{}, false
	}
	spec, ok := categorySpecByName[key]
	return spec, ok
}

func containsAnyTag(p []byte, tags [][]byte) bool {
	for _, tag := range tags {
		if bytes.Contains(p, tag) {
			return true
		}
	}
	return false
}

func isBattleLogLine(p []byte) bool {
	return containsAnyTag(p, combatCategoryTags)
}

func isQuietHeartbeatLine(p []byte) bool {
	if !bytes.Contains(p, []byte("[Heartbeat]")) &&
		!bytes.Contains(p, []byte("cmd_id=9999")) &&
		!bytes.Contains(p, []byte(`"cmd_id":9999`)) {
		return false
	}
	return !isSystemErrorLogLine(p)
}

func isNetworkLogLine(p []byte) bool {
	if isQuietHeartbeatLine(p) {
		return false
	}
	return containsAnyTag(p, networkCategoryTags)
}

func isEconomyLogLine(p []byte) bool {
	return containsAnyTag(p, economyCategoryTags)
}

func isSocialLogLine(p []byte) bool {
	return containsAnyTag(p, socialCategoryTags)
}

func isGMAuditLogLine(p []byte) bool {
	return containsAnyTag(p, gmAuditCategoryTags)
}

func isSystemErrorLogLine(p []byte) bool {
	if containsAnyTag(p, systemErrorExactTags) {
		return true
	}
	if containsASCIIFold(p, "panic") || containsASCIIFold(p, "fatal") {
		return true
	}
	if hasNonEmptyKeyValue(p, "error=") || hasNonEmptyKeyValue(p, "err=") {
		return true
	}
	if containsASCIIFold(p, " error:") || containsASCIIFold(p, " error ") ||
		containsASCIIFold(p, " warn ") || containsASCIIFold(p, " warning:") {
		return true
	}
	if bytes.Contains(p, []byte("[STORE]")) || bytes.Contains(p, []byte("[CONFIG]")) {
		if containsASCIIFold(p, "fail") || containsASCIIFold(p, "error") ||
			containsASCIIFold(p, "warn") || containsASCIIFold(p, "shutdown") ||
			containsASCIIFold(p, "snapshot saved") {
			return true
		}
	}
	return false
}

// hasNonEmptyKeyValue returns true when p contains key (e.g. "err=" or "error=")
// at a field boundary followed by a meaningful non-empty, non-zero value.
// It deliberately ignores benign fields such as err="", err=0, err=<nil>, and err=ok.
func hasNonEmptyKeyValue(p []byte, lowerKey string) bool {
	kLen := len(lowerKey)
	if kLen == 0 || len(p) < kLen+1 {
		return false
	}
	for i := 0; i <= len(p)-kLen; i++ {
		if i > 0 {
			prev := p[i-1]
			if prev != ' ' && prev != '\t' && prev != ',' && prev != ';' && prev != '[' && prev != '(' && prev != '{' {
				continue
			}
		}
		matched := true
		for j := 0; j < kLen; j++ {
			b := p[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != lowerKey[j] {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		rest := p[i+kLen:]
		if len(rest) == 0 {
			continue
		}
		val := extractFieldValue(rest)
		if !isBenignErrValue(val) {
			return true
		}
	}
	return false
}

func extractFieldValue(rest []byte) string {
	if len(rest) == 0 {
		return ""
	}
	if rest[0] == '"' || rest[0] == '\'' {
		quote := rest[0]
		end := 1
		for end < len(rest) {
			if rest[end] == '\\' && end+1 < len(rest) {
				end += 2
				continue
			}
			if rest[end] == quote {
				return string(rest[1:end])
			}
			end++
		}
		return string(rest[1:])
	}
	end := 0
	for end < len(rest) {
		b := rest[end]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == ',' || b == ';' || b == ')' || b == ']' || b == '}' {
			break
		}
		end++
	}
	return string(rest[:end])
}

func isBenignErrValue(val string) bool {
	v := strings.TrimSpace(strings.ToLower(val))
	switch v {
	case "", "0", "<nil>", "nil", "null", "none", "ok", "false":
		return true
	default:
		return false
	}
}

type categorySink struct {
	spec  categorySpec
	file  *rotatingRunLog
	match func([]byte) bool
}

type categoryRouterWriter struct {
	sinks []categorySink
}

func (w *categoryRouterWriter) Write(p []byte) (int, error) {
	if w == nil || len(p) == 0 {
		return len(p), nil
	}
	var firstErr error
	for i := range w.sinks {
		s := &w.sinks[i]
		if s.file == nil || s.match == nil || !s.match(p) {
			continue
		}
		if _, err := s.file.Write(p); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return 0, firstErr
	}
	return len(p), nil
}

func formatLogMessage(msg string, args []any) string {
	if len(args) == 0 {
		return msg
	}
	return fmt.Sprintf(msg, args...)
}

func emitTaggedLog(category string, defaultTag string, msg string, args []any) {
	rendered := formatLogMessage(msg, args)
	if spec, ok := lookupCategorySpec(category); ok && spec.Routed && spec.Match != nil {
		if spec.Match([]byte(rendered)) {
			log.Print(rendered)
			return
		}
		if defaultTag == "" {
			defaultTag = spec.Canonical
		}
	}
	if defaultTag == "" {
		log.Print(rendered)
		return
	}
	if rendered == "" {
		log.Print(defaultTag)
		return
	}
	log.Printf("%s %s", defaultTag, rendered)
}

// LogCategory writes a message (optionally printf-formatted when args are
// provided) guaranteed to route into the specified registered category log
// as well as server_traffic.log and stderr.
func LogCategory(category, msg string, args ...any) {
	spec, ok := lookupCategorySpec(category)
	if !ok {
		rendered := formatLogMessage(msg, args)
		log.Printf("[LOG] %s", rendered)
		return
	}
	emitTaggedLog(spec.Name, spec.Canonical, msg, args)
}

// LogCombat logs a combat/battle trace line routed to combat_battles.log.
func LogCombat(msg string, args ...any) {
	emitTaggedLog(CategoryCombatBattles, "[COMBAT]", msg, args)
}

// LogNetwork logs a protocol/session line routed to network_protocol.log.
func LogNetwork(msg string, args ...any) {
	emitTaggedLog(CategoryNetworkProtocol, "[NET]", msg, args)
}

// LogEconomy logs an economy/mail/shop/gacha/fleet line routed to economy_mail.log.
func LogEconomy(msg string, args ...any) {
	emitTaggedLog(CategoryEconomyMail, "[ECONOMY]", msg, args)
}

// LogSocial logs a guild/GVG/chat/friend/RTA-match line routed to social_guild.log.
func LogSocial(msg string, args ...any) {
	emitTaggedLog(CategorySocialGuild, "[SOCIAL]", msg, args)
}

// LogAudit logs a GM admin/audit line routed to gm_audit.log.
func LogAudit(msg string, args ...any) {
	emitTaggedLog(CategoryGMAudit, "[GM-AUDIT]", msg, args)
}

// LogError logs an error line routed to system_errors.log (and flushed immediately).
func LogError(msg string, args ...any) {
	emitTaggedLog(CategorySystemErrors, "[ERROR]", msg, args)
}

// LogWarn logs a warning line routed to system_errors.log.
func LogWarn(msg string, args ...any) {
	emitTaggedLog(CategorySystemErrors, "[WARN]", msg, args)
}

// Ensure categoryRouterWriter satisfies io.Writer.
var _ io.Writer = (*categoryRouterWriter)(nil)
