package combat

import (
	"encoding/json"
	"math"

	"server/config"
)

const (
	spireStimulantSysConfigID int32 = 99900026
	spireStimulantDerivedTag        = "spire:stimulant"
	spireStimulantMaxPower    int32 = 3
)

// ApplySpireStimulantBuff applies the Spire (热熔裂缝) stimulant buff selected via
// ChoiceSection.power (1..3) to all player units in the combat engine.
//
// Official config basis:
//   - SystemconfigData_Xls[99900026].data3:
//     power=1 -> [50599001, 50599002, 50599003] (atkVary/defVary/hpVary +100 = +10%)
//     power=2 -> [50599004, 50599005, 50599006] (atkVary/defVary/hpVary +200 = +20%)
//     power=3 -> [50599007, 50599008, 50599009] (atkVary/defVary/hpVary +300 = +30%)
//   - UITowerCtrl.lua:542-563 confirms levels 1/2/3 map to +10%/+20%/+30%.
//
// power <= 0 is a no-op. Calling ApplySpireStimulantBuff again with the same or
// updated power is idempotent (base MaxHP is recorded once and derived ATK/DEF
// modifiers are replaced by tag).
func (e *CombatEngine) ApplySpireStimulantBuff(power int32) {
	if e == nil || power <= 0 {
		return
	}
	if power > spireStimulantMaxPower {
		power = spireStimulantMaxPower
	}
	atkPermille, defPermille, hpPermille := resolveSpireStimulantPermille(power)
	if atkPermille <= 0 && defPermille <= 0 && hpPermille <= 0 {
		return
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	e.spireStimulantPower = power
	var derivedMods []AttrModifier
	if atkPermille != 0 {
		derivedMods = append(derivedMods, AttrModifier{Enum: config.BuffAttrAtkVary, Value: atkPermille})
	}
	if defPermille != 0 {
		derivedMods = append(derivedMods, AttrModifier{Enum: config.BuffAttrDefVary, Value: defPermille})
	}

	for _, pos := range combatPositions() {
		f := e.Players[pos]
		if f == nil {
			continue
		}
		if len(derivedMods) > 0 {
			modsCopy := make([]AttrModifier, len(derivedMods))
			copy(modsCopy, derivedMods)
			wbSetDerivedTagLocked(f, spireStimulantDerivedTag, modsCopy)
		}
		if hpPermille > 0 && f.MaxHP > 0 {
			if f.spireBaseMaxHP <= 0 {
				f.spireBaseMaxHP = f.MaxHP
			}
			oldMax := f.MaxHP
			boostedMax := int32(math.Round(float64(f.spireBaseMaxHP) * (1.0 + float64(hpPermille)/1000.0)))
			if boostedMax < 1 {
				boostedMax = 1
			}
			f.MaxHP = boostedMax
			if !f.IsDead && f.HP > 0 {
				if f.HP >= oldMax {
					f.HP = boostedMax
				} else {
					delta := boostedMax - oldMax
					f.HP += delta
					if f.HP < 1 {
						f.HP = 1
					}
					if f.HP > boostedMax {
						f.HP = boostedMax
					}
				}
			}
		}
	}
}

func resolveSpireStimulantPermille(power int32) (atkPermille, defPermille, hpPermille int32) {
	if mgr := config.GetConfigManager(); mgr != nil {
		if sc, ok := mgr.GetSystemConfig(spireStimulantSysConfigID); ok && sc != nil && len(sc.Data3) > 0 {
			var tiers [][]int32
			if err := json.Unmarshal(sc.Data3, &tiers); err == nil {
				idx := int(power - 1)
				if idx >= 0 && idx < len(tiers) {
					var a, d, h int32
					var matched bool
					for _, sevID := range tiers[idx] {
						sev, ok := mgr.GetBuffSever(sevID)
						if !ok || sev == nil {
							continue
						}
						switch sev.Prop {
						case "atkVary":
							a += sev.PropVal
							matched = true
						case "defVary":
							d += sev.PropVal
							matched = true
						case "hpVary":
							h += sev.PropVal
							matched = true
						}
					}
					if matched {
						return a, d, h
					}
				}
			}
		}
	}
	// Verified fallback from SystemconfigData_Xls[99900026] + BuffseverData_Xls[50599001..50599009]:
	// power 1 -> 100 (+10%), power 2 -> 200 (+20%), power 3 -> 300 (+30%).
	p := power * 100
	return p, p, p
}
