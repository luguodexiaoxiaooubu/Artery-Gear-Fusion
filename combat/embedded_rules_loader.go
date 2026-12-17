package combat

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
)

//go:embed embedded_combat_rules.json.gz
var embeddedCombatRulesGzip []byte

type embeddedCombatRulesPayload struct {
	Part01Complex      []skillCompactRuleSpec       `json:"part01Complex"`
	Part01Verified     []skillCompactRuleSpec       `json:"part01Verified"`
	Part02Complex      []skillCompactRuleSpec       `json:"part02Complex"`
	Part02Verified     []skillCompactRuleSpec       `json:"part02Verified"`
	Part03Complex      []skillCompactRuleSpec       `json:"part03Complex"`
	Part03Wave2Complex []skillCompactRuleSpec       `json:"part03Wave2Complex"`
	Part03Verified     []skillCompactRuleSpec       `json:"part03Verified"`
	Part04Complex      []skillCompactRuleSpec       `json:"part04Complex"`
	Part04Verified     []skillCompactRuleSpec       `json:"part04Verified"`
	Part01Rows         []skillAllPart01Row          `json:"part01Rows"`
	Part02Authored     []skillAllPart02AuthoredRule `json:"part02Authored"`
	Part02LevelGrid    string                       `json:"part02LevelGrid"`
	Part03Rows         []skillAllPart03Row          `json:"part03Rows"`
}

var (
	embeddedCombatRulesOnce  sync.Once
	embeddedCombatRulesCache embeddedCombatRulesPayload
)

// embeddedCombatRules 解压内嵌战斗纯数据规则表（仅用于包级 var 初始化阶段）。
func embeddedCombatRules() *embeddedCombatRulesPayload {
	embeddedCombatRulesOnce.Do(func() {
		gr, err := gzip.NewReader(bytes.NewReader(embeddedCombatRulesGzip))
		if err != nil {
			panic(fmt.Sprintf("combat: open embedded rules gzip: %v", err))
		}
		defer gr.Close()
		if err := json.NewDecoder(gr).Decode(&embeddedCombatRulesCache); err != nil {
			panic(fmt.Sprintf("combat: decode embedded rules gzip: %v", err))
		}
		patchEmbeddedCombatRules(&embeddedCombatRulesCache)
		if combatSlimMeta {
			stripSlimMetaFromEmbeddedPayload(&embeddedCombatRulesCache)
		}
	})
	return &embeddedCombatRulesCache
}

func init() {
	// 所有包级 var 已消费完毕，释放外层容器切片头以利 GC 回收临时规则spec。
	embeddedCombatRulesCache = embeddedCombatRulesPayload{}
}

func stripSlimMetaFromEmbeddedPayload(p *embeddedCombatRulesPayload) {
	stripSpecs := func(specs []skillCompactRuleSpec) {
		for i := range specs {
			stripSlimMetaFromEffects(specs[i].Effects)
		}
	}
	stripSpecs(p.Part01Complex)
	stripSpecs(p.Part01Verified)
	stripSpecs(p.Part02Complex)
	stripSpecs(p.Part02Verified)
	stripSpecs(p.Part03Complex)
	stripSpecs(p.Part03Wave2Complex)
	stripSpecs(p.Part03Verified)
	stripSpecs(p.Part04Complex)
	stripSpecs(p.Part04Verified)
	for i := range p.Part02Authored {
		stripSlimMetaFromEffects(p.Part02Authored[i].Effects)
	}
}

func stripSlimMetaFromEffects(effects []SkillAllEffect) {
	stripRef := func(s *SkillFWSourceRef) {
		if (s.Kind == SkillFWSrcI18nExact || s.Kind == SkillFWSrcOriginalConfig) && s.State == SkillFWEvVerified {
			s.Path = ""
			s.Version = ""
			s.AdoptedInterpretation = ""
		}
	}
	for i := range effects {
		stripRef(&effects[i].Source)
		stripRef(&effects[i].SummonSource)
	}
}

// patchEmbeddedCombatRules applies audited runtime corrections to embedded JSON
// specs without mutating embedded_combat_rules.json.gz directly:
//   - A-P0-10 (15900398): AoE knockback audience "primary" -> "enemies" so SkillAll
//     matches I18nData_Xls_1.lua:7019 and cleanly yields t113 without double-knock.
//   - A-P1-01 (15111801): Replaces "active-state:40901202" -> "active-state:50000231"
//     matching the resolved 技能干扰 state ID so ActiveSpecs yields cleanly.
//   - A-P1-03 (15904609/15904610): Place Gauge (+15%) before ApplyStatus (40102134)
//     so ApplyStatus does not immediately satisfy influence=2 and suppress Gauge on hit 1
//     (which otherwise left Gauge's round-cooldown unconsumed and fired late on hit 2).
//   - B-P0-08 (15980302): Self speed-down 50000049 audience "enemies" -> "self" and
//     phase "after-action" matching I18nData_Xls_1.lua:6911 ("并赋予自身防护罩效果和速度下降效果").
func patchEmbeddedCombatRules(p *embeddedCombatRulesPayload) {
	patchList := func(specs *[]skillCompactRuleSpec) {
		in := *specs
		var extra []skillCompactRuleSpec
		for i := range in {
			sp := &in[i]
			for _, targetID := range []int32{15900398, 15111801, 15904609, 15904610, 15980302} {
				matched := sp.ID == targetID
				idxInIDs := -1
				for j, id := range sp.IDs {
					if id == targetID {
						matched = true
						idxInIDs = j
						break
					}
				}
				if !matched {
					continue
				}
				var targetEffects []SkillAllEffect
				if len(sp.IDs) > 1 && idxInIDs >= 0 {
					// Split targetID out into an independent spec so sibling IDs are untouched.
					sp.IDs = append(sp.IDs[:idxInIDs], sp.IDs[idxInIDs+1:]...)
					cloned := skillCompactRuleSpec{
						Space:   sp.Space,
						ID:      targetID,
						MinLv:   sp.MinLv,
						MaxLv:   sp.MaxLv,
						Effects: append([]SkillAllEffect(nil), sp.Effects...),
					}
					extra = append(extra, cloned)
					targetEffects = extra[len(extra)-1].Effects
				} else {
					targetEffects = sp.Effects
				}
				if (targetID == 15904609 || targetID == 15904610) && len(targetEffects) >= 2 &&
					targetEffects[0].Action == SkillFWOpApplyStatus && targetEffects[0].StateID == 40102134 &&
					targetEffects[1].Action == SkillFWOpGauge && targetEffects[1].Condition.Kind == "lacks-influence" {
					targetEffects[0], targetEffects[1] = targetEffects[1], targetEffects[0]
				}
				for k := range targetEffects {
					eff := &targetEffects[k]
					switch targetID {
					case 15900398:
						if eff.Action == SkillFWOpGauge && eff.Audience == "primary" && eff.Replaces == "cast-enemy-knock" {
							eff.Audience = "enemies"
						}
					case 15111801:
						if eff.Action == SkillFWOpApplyStatus && eff.StateID == 50000231 && eff.Replaces == "active-state:40901202" {
							eff.Replaces = "active-state:50000231"
						}
					case 15980302:
						if eff.Action == SkillFWOpApplyStatus && eff.StateID == 50000049 && eff.Audience == "enemies" {
							eff.Audience = "self"
							// 原文先「清除自身所有减益状态」再「并赋予自身防护罩效果和速度下降效果」，
							// 须放在 after-action（主动净化之后）避免刚挂上的自身减速立刻被同技能自净清掉。
							eff.Phase = "after-action"
						}
					}
				}
			}
		}
		if len(extra) > 0 {
			*specs = append(in, extra...)
		}
	}
	patchList(&p.Part04Complex)
	patchList(&p.Part04Verified)
	patchHeroAuditEmbeddedRules(p)
}

// patchHeroAuditEmbeddedRules applies audited Batch C2 runtime corrections without
// mutating embedded_combat_rules.json.gz directly:
//   - HERO-P0-13 (15016603/04 刘星瑶): canonical SkillLock 50000231 (bsType=2, Debuff=true)
//     while retaining Replaces:"active-state:40901202" so ActiveSpecs yields cleanly.
//   - HERO-P1-03 (15018313/14 洛蕾尔): 30% provoke extend runs in "after-state" (after Slot 6 apply).
//   - HERO-P1-20 (15401103/04/11..14 鹿目圆): strip global BuffAttrCritMul ("s154011-critmul")
//     so CritDmg stacks apply strictly when casting S3 (via heroAuditMadokaS3CritMulBonusLocked).
//   - HERO-P1-21 (15401203/04 晓美焰): buff extend runs in "after-state" checking ANY living enemy >= 2 debuffs.
//   - HERO-P1-26 (15400202/04/11..14 科洛蒂娅): offensive dispel & knockback require not-deflected-or-dodged and resist check.
//   - HERO-P1-28 (15016201 拉莉斯): ally push runs in "after-action" so caster's own share survives Proceeding=0 reset.
//   - HERO-P1-29 (15016601/03/04 刘星瑶) & HERO-P1-30 (15019203/04 格蕾丝): after-hit enemy debuffs require not-deflected-or-dodged.
func patchHeroAuditEmbeddedRules(p *embeddedCombatRulesPayload) {
	notDeflected := func() SkillAllCondition {
		return SkillAllCondition{Subject: "target", Kind: "not-deflected-or-dodged"}
	}
	andNotDeflected := func(c SkillAllCondition) SkillAllCondition {
		if c.Kind == "" || c.Kind == "always" {
			return notDeflected()
		}
		nd := notDeflected()
		c.And = &nd
		return c
	}

	// Part03 (Complex + Wave2Complex + Verified): 15016601/03/04, 15018313/14, 15019203/04
	patchPart03 := func(specs []skillCompactRuleSpec) {
		for i := range specs {
			sp := &specs[i]
			hasID := func(id int32) bool {
				if sp.ID == id {
					return true
				}
				for _, x := range sp.IDs {
					if x == id {
						return true
					}
				}
				return false
			}
			switch {
			case hasID(15016601):
				for k := range sp.Effects {
					eff := &sp.Effects[k]
					if eff.Phase == "after-hit" && eff.Audience == "enemies" && eff.Action == SkillFWOpApplyStatus {
						eff.Condition = andNotDeflected(eff.Condition)
					}
				}
			case hasID(15016603) || hasID(15016604):
				for k := range sp.Effects {
					eff := &sp.Effects[k]
					if eff.Phase == "after-hit" && eff.Audience == "enemies" && eff.Action == SkillFWOpApplyStatus {
						if eff.StateID == 40901202 {
							eff.StateID = 50000231
							eff.Debuff = true
						}
						eff.Condition = andNotDeflected(eff.Condition)
					}
				}
			case hasID(15018313) || hasID(15018314):
				for k := range sp.Effects {
					eff := &sp.Effects[k]
					if eff.Action == SkillFWOpExtendStatus && eff.StateID == 50000211 && eff.Phase == "after-hit" {
						eff.Phase = "after-state"
					}
				}
			case hasID(15019203) || hasID(15019204):
				for k := range sp.Effects {
					eff := &sp.Effects[k]
					if eff.Phase == "after-hit" && eff.Audience == "primary" && eff.Action == SkillFWOpApplyStatus &&
						(eff.StateID == 50000251 || eff.StateID == 50000085) {
						eff.Condition = andNotDeflected(eff.Condition)
					}
				}
			}
		}
	}
	patchPart03(p.Part03Complex)
	patchPart03(p.Part03Wave2Complex)
	patchPart03(p.Part03Verified)

	// Part04 (Complex + Verified): 15401103/04/11..14 (strip global s154011-critmul), 15401203/04 (after-state + any enemy >=2 debuffs)
	patchPart04 := func(specs []skillCompactRuleSpec) {
		for i := range specs {
			sp := &specs[i]
			hasAny := func(ids ...int32) bool {
				for _, id := range ids {
					if sp.ID == id {
						return true
					}
					for _, x := range sp.IDs {
						if x == id {
							return true
						}
					}
				}
				return false
			}
			if hasAny(15021504) {
				// HERO-P1-04b: SP 蕾拉觉醒 S1 速度下降为「暴击时」条件，保留 active-state:21000031 占位
				// 并将无条件 after-hit 落子置 Chance=0，由 t50CastCritSpeedDownLocked 独占暴击判定。
				for k := range sp.Effects {
					eff := &sp.Effects[k]
					if eff.Action == SkillFWOpApplyStatus && eff.StateID == 50000049 && eff.Phase == "after-hit" {
						eff.Chance = 0
						eff.Debuff = true
					}
				}
			}
			if hasAny(15401103, 15401104, 15401111, 15401112, 15401113, 15401114) {
				kept := sp.Effects[:0]
				for _, eff := range sp.Effects {
					if eff.ApplyTag == "s154011-critmul" {
						continue
					}
					kept = append(kept, eff)
				}
				sp.Effects = kept
			}
			if hasAny(15401203, 15401204) {
				for k := range sp.Effects {
					eff := &sp.Effects[k]
					if eff.Action == SkillFWOpExtendStatus && eff.StatusFilter == "buff" && eff.Phase == "after-hit" {
						eff.Phase = "after-state"
						eff.Condition = SkillAllCondition{Subject: "self", Kind: "enemy-any-debuff-count-at-least", Value: 2}
					}
				}
			}
		}
	}
	patchPart04(p.Part04Complex)
	patchPart04(p.Part04Verified)

	// Part01Rows: Klaudia 15400202/04/11..14 enemy dispel & knockback require not-deflected-or-dodged and resist gate;
	// HERO-P2-04: Alice 15006301 random-ally push applies on extra actions too (always instead of normal-action).
	for i := range p.Part01Rows {
		r := &p.Part01Rows[i]
		switch r.Overview {
		case 15006301:
			if r.Replaces == "alice-random-ally-push" && r.Condition != nil && r.Condition.Kind == "normal-action" {
				c := *r.Condition
				c.Kind = "always"
				r.Condition = &c
			}
		case 15400202, 15400204, 15400211, 15400212, 15400213, 15400214:
			if r.Audience == "enemies" && (r.Action == SkillFWOpDispel || (r.Action == SkillFWOpGauge && r.GaugePermille < 0)) {
				nd := notDeflected()
				if r.Condition == nil || r.Condition.Kind == "" || r.Condition.Kind == "always" {
					r.Condition = &nd
				} else {
					c := *r.Condition
					c.And = &nd
					r.Condition = &c
				}
				r.Debuff = true
			}
		}
	}
	patchAliceSpecs := func(specs []skillCompactRuleSpec) {
		for i := range specs {
			for k := range specs[i].Effects {
				eff := &specs[i].Effects[k]
				if eff.Replaces == "alice-random-ally-push" && eff.Condition.Kind == "normal-action" {
					eff.Condition.Kind = "always"
				}
			}
		}
	}
	patchAliceSpecs(p.Part01Complex)
	patchAliceSpecs(p.Part01Verified)

	// Part02Authored: Lalis 15016201 ally push after-hit -> after-action so self share survives Proceeding=0.
	for i := range p.Part02Authored {
		rule := &p.Part02Authored[i]
		if rule.Overview == 15016201 {
			for k := range rule.Effects {
				eff := &rule.Effects[k]
				if eff.Action == SkillFWOpGauge && eff.Audience == "allies" && eff.Phase == "after-hit" {
					eff.Phase = "after-action"
				}
			}
		}
	}
}
