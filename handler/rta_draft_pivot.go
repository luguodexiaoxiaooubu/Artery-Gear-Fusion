package handler

import (
	"server/config"
	"server/model"
	"slices"
)

// Evaluate only committed picks and public bans. No bench or preselection.
func draftUnderPressure(theme string, enemy []model.RTAPick, roster draftRoster) bool {
	var answer draftTags
	switch theme {
	case "rush":
		answer = draftStart | draftSwift
	case "revive":
		answer = draftDeny
	case "dot":
		answer = draftCleanse | draftImmune
	case "react":
		answer = draftSafe
	case "control":
		answer = draftImmune | draftCleanse
	case "wall":
		answer = draftPierce
	default:
		return false
	}
	hits := 0
	for _, pk := range enemy {
		if roster[pk.TableID].tags&answer != 0 {
			hits++
		}
	}
	return hits >= 2
}
func rtaDraftReadiness(cfg *config.ConfigManager, bp rtaBotBlueprint, c rtaBotBPContext) (int, bool) {
	score := 0
	anchors := 0
	for i, s := range bp.Core {
		owned := slices.ContainsFunc(c.BotPicks, func(pk model.RTAPick) bool { return pk.TableID == s.TableID })
		if owned || !rtaBotPickConflict(cfg, s.TableID, c) {
			if i < 2 {
				anchors++
			}
			if owned {
				score += 24
			} else {
				score += 4
			}
		}
	}
	return score, anchors > 0
}

// Late transitions need a usable core and must preserve already locked roles.
// A lost card alone is harmless if its partner still supports the plan.
func maybePivotRTADraft(p *rtaBotProfile, c rtaBotBPContext) {
	if p == nil || p.draftSwitched || len(c.BotPicks) > 3 {
		return
	}
	origin, ok := lookupRTABotBlueprint(p.Strategy)
	if !ok || origin.PureLowStar {
		return
	}
	_, expanded := rtaPoolIndex.designs[p.Strategy]
	if !expanded && len(c.BotPicks) == 0 {
		return
	}
	cfg := rtaBotCfg(c.Cfg)
	db := rtaRoster()
	theme := rtaDraftTheme(p.Strategy)
	_, usable := rtaDraftReadiness(cfg, origin, c)
	pressure := draftUnderPressure(theme, c.HumanPicks, db)
	if usable && !pressure {
		return
	}
	// Legacy openers already have a dedicated blocked-core search.
	if !expanded && !pressure && origin.Apex && len(c.BotPicks) <= 2 {
		return
	}
	have := teamDraftTags(db, c.BotPicks)
	best, top := p.Strategy, -1
	for _, id := range rtaStrategyPool(p.Tier) {
		b, ok := lookupRTABotBlueprint(id)
		next := rtaDraftTheme(id)
		if !ok || id == p.Strategy || b.PureLowStar || b.Apex != origin.Apex || (pressure && next == theme) || draftUnderPressure(next, c.HumanPicks, db) {
			continue
		}
		score, viable := rtaDraftReadiness(cfg, b, c)
		if !viable {
			continue
		}
		needs := rtaDraftNeeds(next)
		for _, mask := range needs {
			if have&mask != 0 {
				score += 14
			}
		}
		if pressure {
			switch theme {
			case "rush":
				if next == "wall" || next == "react" {
					score += 52
				}
			case "revive":
				if next == "wall" || next == "cycle" {
					score += 52
				}
			case "dot", "control":
				if next == "rush" || next == "hunt" || next == "assist" {
					score += 52
				}
			case "react", "wall":
				if next == "control" || next == "hunt" {
					score += 52
				}
			}
		}
		// Seeded tie-break avoids always selecting the first viable team.
		score += int(rtaBotSeedJitter(p.MatchSeed, 159, b.Core[0].TableID, 7))
		if score > top {
			best, top = id, score
		}
	}
	if best != p.Strategy {
		p.Strategy = best
		p.draftSwitched = true
	}
}
