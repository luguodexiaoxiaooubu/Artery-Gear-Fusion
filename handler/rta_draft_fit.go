package handler

import (
	"math/bits"
	"server/model"
)

func rtaDraftTheme(id string) string {
	if d, ok := rtaPoolIndex.designs[id]; ok {
		return d.theme
	}
	switch id {
	case rtaBotStrategyApexSpdCleave, rtaBotStrategySpeedCleave:
		return "rush"
	case rtaBotStrategyApexStripLockdown, rtaBotStrategyTempoControl:
		return "control"
	case rtaBotStrategyDotDetonate:
		return "dot"
	case rtaBotStrategyApexJessieWall:
		return "wall"
	case rtaBotStrategyImmortalCounter, rtaBotStrategyApexImmortalRevive:
		return "revive"
	case rtaBotStrategyApexReactiveCounter, rtaBotStrategyCounterBruiser:
		return "react"
	case rtaBotStrategyApexAssistSnipe:
		return "assist"
	case rtaBotStrategyBerserkLowHP:
		return "gamble"
	case rtaBotStrategyLowStarPerpetual, rtaBotStrategyLowStarSuppress:
		return "low"
	}
	return "open"
}

const (
	draftForce = draftCarry | draftBurst | draftFinish
	draftCover = draftProtect | draftWall | draftMedic | draftRevive
	draftTempo = draftPush | draftPull | draftStart
)

// Each slot is an OR set. A single pick can fill multiple roles but
// multiple overlapping effects cannot stack the same slot's score.
type draftNeeds [3]draftTags

func rtaDraftNeeds(theme string) draftNeeds {
	switch theme {
	case "rush":
		return draftNeeds{draftStart | draftPush, draftFracture | draftStrip, draftBurst | draftPierce}
	case "control":
		return draftNeeds{draftStrip, draftControl | draftDelay, draftPull | draftPush}
	case "dot":
		return draftNeeds{draftDot, draftDetonate, draftStrip | draftControl}
	case "react":
		return draftNeeds{draftCounter | draftDodge, draftCover, draftCleanse | draftImmune}
	case "assist":
		return draftNeeds{draftAssist, draftFracture | draftDeny, draftBurst | draftExtra}
	case "wall":
		return draftNeeds{draftWall | draftProtect, draftHeal | draftCleanse, draftCounter | draftPierce}
	case "revive":
		return draftNeeds{draftRevive, draftLock | draftProtect, draftCleanse | draftImmune}
	case "morph":
		return draftNeeds{draftMorph, draftPush | draftReset, draftCover}
	case "cycle":
		return draftNeeds{draftExtra, draftReset, draftPush | draftPull}
	case "safe":
		return draftNeeds{draftSafe, draftStrip | draftControl, draftCover}
	case "hunt":
		return draftNeeds{draftDeny, draftStrip | draftFracture, draftBurst | draftPierce}
	case "gamble":
		return draftNeeds{draftLock, draftFinish | draftPierce, draftRevive | draftProtect}
	default:
		return draftNeeds{draftTempo, draftForce, draftCover}
	}
}

type draftFit struct {
	roster              draftRoster
	needs               draftNeeds
	have, enemy         draftTags
	force, covers, size int
	expanded            bool
}

func rtaDraftFitFor(id string, ctx rtaBotBPContext) draftFit {
	_, expanded := rtaPoolIndex.designs[id]
	f := draftFit{roster: rtaRoster(), needs: rtaDraftNeeds(rtaDraftTheme(id)), size: len(ctx.BotPicks), expanded: expanded}
	for _, p := range ctx.BotPicks {
		tags := f.roster[p.TableID].tags
		f.have |= tags
		if tags&draftForce != 0 {
			f.force++
		}
		if tags&draftCover != 0 {
			f.covers++
		}
	}
	f.enemy = teamDraftTags(f.roster, ctx.HumanPicks)
	return f
}
func teamDraftTags(roster draftRoster, picks []model.RTAPick) draftTags {
	var tags draftTags
	for _, p := range picks {
		tags |= roster[p.TableID].tags
	}
	return tags
}
func draftCanDetonate(source, trigger draftTags) bool {
	return source&draftDot != 0 && trigger&draftExplodeAll != 0 ||
		source&draftBurn != 0 && trigger&draftIgnite != 0 ||
		source&draftShock != 0 && trigger&draftDischarge != 0
}

func (f draftFit) score(id int32) int32 {
	t := f.roster[id].tags
	if t == 0 {
		return 0
	}
	var v int32
	for i, slot := range f.needs {
		if slot == draftDetonate && f.have&draftDot != 0 && !draftCanDetonate(f.have, t) {
			continue
		}
		if slot == draftDot && f.have&draftDetonate != 0 && !draftCanDetonate(t, f.have) {
			continue
		}
		if f.have&slot == 0 && t&slot != 0 {
			v += int32(33 - i*8)
		}
	}
	if f.size >= 2 {
		if f.force == 0 && t&draftForce != 0 {
			v += 56
		}
		if f.covers == 0 && t&draftCover != 0 {
			v += 38
		}
		if f.size == 4 && f.force < 2 && t&draftForce != 0 {
			v += 38
		}
		if f.covers >= 2 && t&draftMedic != 0 && t&draftForce == 0 {
			v -= 36
		}
		if f.have&draftTempo == 0 && t&draftTempo != 0 {
			v += 25
		}
	}
	if draftCanDetonate(t, f.have) && !draftCanDetonate(f.have, f.have) {
		v += 40
	}
	if draftCanDetonate(f.have, t) && !draftCanDetonate(f.have, f.have) {
		v += 24
	}
	if f.have&draftPush != 0 && t&(draftSlow|draftCarry) == draftSlow|draftCarry {
		v += 13
	}
	if f.have&draftFracture != 0 && t&(draftBurst|draftFinish) != 0 {
		v += 12
	}
	// Counter a disclosed threat once. A hidden roster must not affect selection.
	var answers draftTags
	if f.enemy&draftRevive != 0 {
		answers |= draftDeny
	}
	if f.enemy&(draftControl|draftDot|draftDelay) != 0 {
		answers |= draftCleanse | draftImmune
	}
	if f.enemy&draftCounter != 0 {
		answers |= draftSafe
	}
	if f.enemy&(draftProtect|draftImmune|draftLock) != 0 {
		answers |= draftStrip
	}
	if f.enemy&draftWall != 0 {
		answers |= draftPierce
	}
	v += int32(min(2, bits.OnesCount64(uint64(t&answers&^f.have)))) * 24
	if !f.expanded {
		return v / 3
	}
	return v
}
