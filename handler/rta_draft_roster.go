package handler

import (
	"server/combat"
	"server/config"
	"server/game"
	"sync"
)

// Draft tags describe a kit or a build role. They never grant an effect.
type draftTags uint64

const (
	draftStart draftTags = 1 << iota
	draftCarry
	draftFront
	draftMedic
	draftAoe
	draftSingle
	draftPierce
	draftFracture
	draftFinish
	draftSafe
	draftPush
	draftPull
	draftExtra
	draftAssist
	draftReset
	draftDelay
	draftStrip
	draftControl
	draftDot
	draftDetonate
	draftMorph
	draftProtect
	draftRevive
	draftDeny
	draftHeal
	draftCleanse
	draftImmune
	draftCounter
	draftDodge
	draftLock
	draftWall
	draftSwift
	draftSlow
	draftBurst
	draftBurn
	draftShock
	draftCorrosion
	draftIgnite
	draftDischarge
	draftExplodeAll
)

type draftUnit struct {
	tags   draftTags
	active int
}
type draftRoster map[int32]draftUnit

// The battle profiles and the sorted legal roster use the same loaded config.
// Publish only a fully built, immutable index.
var loadedRTARoster = sync.OnceValue(func() draftRoster {
	return buildRTARoster(config.GetConfigManager())
})

func rtaRoster() draftRoster {
	if c := config.GetConfigManager(); c == nil || !c.IsLoaded() {
		return nil
	}
	return loadedRTARoster()
}
func buildRTARoster(cfg *config.ConfigManager) draftRoster {
	ids := game.RTABotAllLegalTableIDs(cfg)
	out := make(draftRoster, len(ids))
	for _, id := range ids {
		ag, ok := cfg.GetArmorGirl(id)
		if !ok || ag == nil {
			continue
		}
		role := rtaBotApexRoleOf(cfg, id)
		apex, std := rtaBotApexMetaByID[id].Tags, rtaBotMetaByID[id].Tags
		k := combat.InspectRTADraftKit(id)
		var tags draftTags
		if role == rtaRoleOpener {
			tags |= draftStart
		}
		if role == rtaRoleDPS {
			tags |= draftCarry
		}
		if role == rtaRoleBruiser {
			tags |= draftFront
		}
		if role == rtaRoleHealer {
			tags |= draftMedic
		}
		if k.AOE {
			tags |= draftAoe
		}
		if k.Single {
			tags |= draftSingle
		}
		if k.Pierce || apex&rtaApexTagAoEPen != 0 {
			tags |= draftPierce
		}
		if k.Break {
			tags |= draftFracture
		}
		if k.Execute {
			tags |= draftFinish
		}
		if k.Uncounterable {
			tags |= draftSafe
		}
		if k.Push || rtaBotIsAllyPushEnabler(id) {
			tags |= draftPush
		}
		if k.Pull {
			tags |= draftPull
		}
		if k.Extra {
			tags |= draftExtra
		}
		if k.Assist {
			tags |= draftAssist
		}
		if k.Reset {
			tags |= draftReset
		}
		if k.Extend {
			tags |= draftDelay
		}
		if k.Strip {
			tags |= draftStrip
		}
		if k.Control || apex&rtaApexTagDebuffControl != 0 {
			tags |= draftControl
		}
		if k.DOT || rtaBotIsDoTApplicator(id) {
			tags |= draftDot
		}
		if k.Detonate || rtaBotIsDoTDetonator(id) {
			tags |= draftDetonate
		}
		if k.Morph {
			tags |= draftMorph
		}
		if k.Protect || apex&rtaApexTagShield != 0 {
			tags |= draftProtect
		}
		if k.Revive || rtaBotIsReviver(id) {
			tags |= draftRevive
		}
		if k.DenyRevive || apex&rtaApexTagAntiRevive != 0 {
			tags |= draftDeny
		}
		if k.Heal {
			tags |= draftHeal
		}
		if k.Cleanse {
			tags |= draftCleanse
		}
		if k.Immune {
			tags |= draftImmune
		}
		if apex&rtaApexTagCounterAssist != 0 || std&rtaTagCounter != 0 {
			tags |= draftCounter
		}
		if apex&rtaApexTagEvasion != 0 {
			tags |= draftDodge
		}
		if apex&rtaApexTagHpLock != 0 {
			tags |= draftLock
		}
		if apex&rtaApexTagTankWall != 0 {
			tags |= draftWall
		}
		if ag.Speed >= 115000 {
			tags |= draftSwift
		}
		if rtaBotIsSlowNuker(cfg, id) || game.ApexRTABotSlowBuildFor(id) {
			tags |= draftSlow
		}
		if std&rtaTagBurst != 0 || apex&(rtaApexTagSpeedSingle|rtaApexTagAoEPen) != 0 {
			tags |= draftBurst
		}
		if k.Burn {
			tags |= draftBurn
		}
		if k.Shock {
			tags |= draftShock
		}
		if k.Corrosion {
			tags |= draftCorrosion
		}
		if k.Ignite {
			tags |= draftIgnite
		}
		if k.Discharge {
			tags |= draftDischarge
		}
		if k.ExplodeAll {
			tags |= draftExplodeAll
		}
		out[id] = draftUnit{tags, k.Active}
	}
	return out
}
