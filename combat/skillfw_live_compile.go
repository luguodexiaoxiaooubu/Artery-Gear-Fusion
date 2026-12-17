package combat

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"
	"sync"

	"server/config"
	"server/pb"
	"server/skilltext"
)

// SkillFW live compile — t9 production adaptation (FULL_REPLACEMENT_DEFINITIONS).
//
// Reads real actor skills (CombatSkill built by skillFromResolved/BuildAGSkills/
// BuildEnemySkills) and compiles them into the frozen SkillFWRegistry consumed by
// SkillFWLiveRuntime.Definitions. Reuses config.ResolveSkill provenance and the
// existing SkillFWCompile/EnableGate pipeline. Original-verified rules stay
// verified; current-impl-adopted rules carry adopted evidence with explicit
// adopted-interpretation sources (never verified forgery, never zero/const fill).
//
// Cost/CPGain/CD/target-segmentation are preserved as follows:
//   - Overview/Sum/Branch via SkillFWSkillKey + stage table (SumID/BranchID).
//   - Legal level via SkillOverview MaxLevel (enemy fixed 1) + R2 check.
//   - Cost (CP) + CPGain via SkillFWLiveEconomy (missing row is blocking, not zero).
//   - CD/ActionMark via SkillFWLiveCostLines helper (slot-aware, added by prepare).
//   - Target segmentation via Targets selector (BoxType/TargetAmount) + fighter Skills.
// No fixture base enters production; tests inject fixtures explicitly.
//
// t9 covers heal/shield/active-status/passive/morph/summon/bossChase/healRatio as
// adopted-or-verified new effects with per-kind current_impl handlers (no whole
// old engine as one operation). Heal fallback (attack-derived) and shield pending
// (0 with status still applied) are current_impl adopted, not original verified.

const (
	SkillFWLiveCompilerVersion   = "live-v2"
	SkillFWLiveRuleSchemaVersion = "live-s2"
)

// SkillFWLiveEconomy is the production battle-frozen economy.
// Cost holds CP lines per skill key; Gain holds CPGain lines per skill key.
// A missing key is a blocking missing-row (unknown skill must not cast free).
// A present key with empty Cost is a proven zero fee (config Cost==0).
type SkillFWLiveEconomy struct {
	Cost map[SkillFWSkillKey][]SkillFWCommitLine
	Gain map[SkillFWSkillKey][]SkillFWCommitLine
}

// SkillFWNewLiveEconomy builds the frozen economy (nil maps become empty).
func SkillFWNewLiveEconomy(cost map[SkillFWSkillKey][]SkillFWCommitLine, gain map[SkillFWSkillKey][]SkillFWCommitLine) *SkillFWLiveEconomy {
	if cost == nil {
		cost = make(map[SkillFWSkillKey][]SkillFWCommitLine)
	}
	if gain == nil {
		gain = make(map[SkillFWSkillKey][]SkillFWCommitLine)
	}
	return &SkillFWLiveEconomy{Cost: cost, Gain: gain}
}

// SkillFWEconomy implements SkillFWEconomySource. Missing key is blocking.
func (e *SkillFWLiveEconomy) SkillFWEconomy(key SkillFWSkillKey, level int32) (SkillFWCastEconomy, []SkillFWIssue) {
	if e == nil {
		return SkillFWCastEconomy{}, []SkillFWIssue{SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeMissingRow,
			SkillFWEffectKey{Skill: key}, "live economy not installed", true)}
	}
	costLines, ok := e.Cost[key]
	if !ok {
		return SkillFWCastEconomy{}, []SkillFWIssue{SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeMissingRow,
			SkillFWEffectKey{Skill: key}, "no live cost row for skill; unknown skill must not cast", true)}
	}
	out := SkillFWCastEconomy{}
	if costLines != nil {
		out.Cost = append([]SkillFWCommitLine{}, costLines...)
	}
	if g, ok := e.Gain[key]; ok && g != nil {
		out.Gain = append([]SkillFWCommitLine{}, g...)
	}
	_ = level
	return out, nil
}

var _ SkillFWEconomySource = (*SkillFWLiveEconomy)(nil).SkillFWEconomy

func (f *CombatFighter) usesEnemySkillDefinitions() bool {
	return f.Side == SideEnemy && !f.skillsFromPlayerSquad
}

// SkillFWLiveSkillSpace maps the configuration source to key space. Player uses
// skilloverview; enemy uses the separate enemy namespace (C1, never merged).
func SkillFWLiveSkillSpace(isEnemy bool) SkillFWKeySpace {
	if isEnemy {
		return SkillFWSpaceEnemy
	}
	return SkillFWSpaceSkillOverview
}

// SkillFWLiveSkillKey builds the registry key for a real combat skill.
func SkillFWLiveSkillKey(isEnemy bool, overviewID, level int32) SkillFWSkillKey {
	if level <= 0 {
		level = 1
	}
	return SkillFWSkillKey{Space: SkillFWLiveSkillSpace(isEnemy), ID: overviewID, Level: level}
}

// SkillFWLiveMaxLevel returns the legal max level for a real skill.
// Enemy admission skills are fixed 1 (original client SKILLLOAD); player skills
// use SkillOverview MaxLevel; missing overview returns 0 (row-missing path blocks).
func SkillFWLiveMaxLevel(overviewID int32, isEnemy bool) int32 {
	if isEnemy {
		return EnemyAdmissionSkillLevel
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	ov, ok := mgr.GetSkillOverview(overviewID)
	if !ok || ov == nil {
		return 0
	}
	return ov.MaxLevel
}

// SkillFWLiveRowExists reports whether the overview row exists in config.
func SkillFWLiveRowExists(overviewID int32) bool {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	_, ok := mgr.GetSkillOverview(overviewID)
	return ok
}

// SkillFWLiveAdoptedInterpretations lists the t9 compile strategy: which
// current_impl primitives the live definitions adopt. Hashed into RuleVersion
// SemanticIdentity (R-16) so version changes with strategy, not fixed snapshot.
func SkillFWLiveAdoptedInterpretations() []string {
	return []string{
		"current_impl:damage:SkillDamageMultiplier(SlotBaseRate*UpgradeFactor|TextRateApplied|EnemyPrimaryApplied)+Rates segs+t179 main/out split",
		"current_impl:heal:HealAmountForSkill(HealBasisForSkill+t97/t154/t244+HealBonus+t141sameSource)+t16scope+t179HealSegValues+banHeal5106+H3_15012902;pending fallback attack-derived (adopted, not original verified)",
		"current_impl:shield:ShieldBasisForSkill+t97/t238+ShieldBonus+ShieldBuffSpec+noteShieldGainLocked;pending 0 with status still applied (adopted)",
		"current_impl:status-active:ActiveItemsFor->BuffStateIDsForItemShow->parseActiveProbDur->representativeState->applyBuffLocked;shield itemshow 50999701 handled as shield, rest as status",
		"current_impl:status-passive:AttachPassiveSkills(lvNPassive permanent mount)+event hooks(attacked_clauses/later_cond/t35/t60) for no-mount passives;timing onWave for mount, onHit/onTick/onDeath for events (adopted)",
		"current_impl:morph:buildFormSkillsLocked(EvolSkillIDs+InheritLv/CD per CombatActorBase:368-373)",
		"current_impl:summon:SummonSpecs->buildSummonFighter (fail-closed on unknown summon id)",
		"current_impl:bossChase:bossChaseLocked(ChaseRandom+ReviveHP proportional heal)",
		"current_impl:economy:Cost CP column+Coward CPGain effect-side+CD/ActionMark slot-aware via SkillFWLiveCostLines",
		"current_impl:targets:BoxType/TargetAmount->selector+SelectSkillTargets+t16HealScope+taunt/designation;TargetOnly preserved via Count/pool",
	}
}

func skillFWLiveSourceRef() SkillFWSourceRef {
	return SkillFWSourceRef{
		Kind:           SkillFWSrcOriginalConfig,
		Path:           "server/data/config/SkilloverviewData_Xls.json",
		Hash:           SkillFWUnknownDeferred,
		Version:        "live",
		ModifiedStatus: "original",
		State:          SkillFWEvVerified,
	}
}

func skillFWLiveAdoptedSourceRef(adopted string) SkillFWSourceRef {
	return SkillFWSourceRef{
		Kind:                  SkillFWSrcCurrentImpl,
		Path:                  "server/combat/engine_skill.go+heal.go+buff.go+active_buffs.go+special_skills.go",
		Hash:                  SkillFWUnknownDeferred,
		Version:               "live-v2",
		ModifiedStatus:        "original",
		State:                 SkillFWEvAdopted,
		AdoptedInterpretation: adopted,
	}
}

func skillFWLiveExplicitTags() SkillFWAxisTags {
	return SkillFWAxisTags{
		Damage:    SkillFWTxtExplicit,
		Gauge:     SkillFWTxtExplicit,
		Heal:      SkillFWTxtExplicit,
		Shield:    SkillFWTxtExplicit,
		CP:        SkillFWTxtExplicit,
		Chance:    SkillFWTxtExplicit,
		Duration:  SkillFWTxtExplicit,
		Condition: SkillFWTxtExplicit,
	}
}

// SkillFWLiveTargetSelector maps BoxType/TargetAmount to a registered selector.
// BoxType==1 hits the foe side; otherwise the own side. -1 means all alive.
// Passive carriers address self. TargetOnly/amount>1 are preserved via Count and
// the fighter Skills pool (SelectSkillTargets同源), not invented here.
func SkillFWLiveTargetSelector(sk *CombatSkill) SkillFWTargetSelector {
	if sk.IsPassive {
		return SkillFWTargetSelector{Kind: SkillFWSelectorSelf, Count: 1}
	}
	if sk.BoxType == 1 {
		if sk.TargetAmount == -1 {
			return SkillFWTargetSelector{Kind: SkillFWSelectorAllEnemy}
		}
		n := sk.TargetAmount
		if n <= 0 {
			n = 1
		}
		return SkillFWTargetSelector{Kind: SkillFWSelectorSingleEnemy, Count: n}
	}
	if sk.TargetAmount == -1 {
		return SkillFWTargetSelector{Kind: SkillFWSelectorAllAlly}
	}
	n := sk.TargetAmount
	if n <= 0 {
		n = 1
	}
	return SkillFWTargetSelector{Kind: SkillFWSelectorSingleAlly, Count: n}
}

// normalCastSuppressesOverviewCost reports whether a skill's SkilloverviewData.cost
// column (preserved on CombatSkill.Cost) applies only to its CP-paying extra-action
// or conditional after-action trigger rather than normal casts.
//
// Covered families (sorted):
//   - Kandor S3: 15008203 (normal cast CD 6/5, 0 CP, +60 CP; S1 full-CP extra cast spends 100 CP)
//   - Kraken S2/S3: 15017602, 15017603 (normal cast 0 CP; after-action spends 25 CP once if CP>25)
//   - SP Pavlis S2: 15018502, 15018506, 15018509, 15018510, 15018516, 15018519, 15018520 (normal cast 0 CP; passive 100-CP chase spends 100 CP)
//   - Katty S3: 15019003, 15019004, 15019011, 15019012, 15019013, 15019014 (normal cast 0 CP, +40 CP on 19012..14; passive 15019002 chase spends 100 CP)
func normalCastSuppressesOverviewCost(sk *CombatSkill) bool {
	if sk == nil {
		return false
	}
	switch sk.OverviewID {
	case 15008203,
		15017602, 15017603,
		15018502, 15018506, 15018509, 15018510, 15018516, 15018519, 15018520,
		15019003, 15019004, 15019011, 15019012, 15019013, 15019014:
		return true
	default:
		return false
	}
}

// SkillFWExecuteCastWithFallbackLocked runs SkillFWExecuteCastForActorLocked for a
// manual 6017 request and, when a non-basic or invalid skill index is rejected (e.g.
// CD / insufficient CP / 5103 skill lock), falls back via ChooseSkillFor(actor) to a
// legal skill (or SkillPos=1 basic attack) so the turn is not swallowed by an empty 6018.
// Callers must hold e.mu via SkillFWWithLive and validate actor identity/stun before calling.
func (e *CombatEngine) SkillFWExecuteCastWithFallbackLocked(rt *SkillFWLiveRuntime, castKey string, actorID int32, actorRef SkillFWActorRef, useIdx, selectIdx int32) *SkillExecutionResult {
	if e == nil || rt == nil {
		return &SkillExecutionResult{ErrorCode: 1001, TargetHits: []TargetHit{}, DeadUnits: []DeadUnit{}}
	}
	actor, ok := rt.FighterLocked(actorRef)
	if !ok || actor == nil || actor.IsDead || actor.ID != actorID {
		return &SkillExecutionResult{ErrorCode: 1001, TargetHits: []TargetHit{}, DeadUnits: []DeadUnit{}}
	}
	reqSk, hasSlot := actor.Skills[useIdx]
	if !hasSlot {
		for _, s := range actor.Skills {
			if s != nil && s.OverviewID == useIdx {
				reqSk = s
				hasSlot = true
				break
			}
		}
	}
	isPassiveReq := hasSlot && reqSk != nil && reqSk.IsPassive
	if !isPassiveReq && !hasSlot && useIdx > 10000000 {
		if cfgMgr := config.GetConfigManager(); cfgMgr != nil {
			if rs := cfgMgr.ResolveSkill(useIdx, 1); rs != nil && rs.IsPassive {
				isPassiveReq = true
			}
		}
	}
	targetPos := selectIdx
	if IsSelfOnlySkill(reqSk) {
		targetPos = actor.Position
	}
	var res *SkillExecutionResult
	if isPassiveReq {
		log.Printf("[COMBAT] 手动请求命中被动技能拒绝 battleId=%d agID=%d idx=%d", e.BattleID, actor.ID, useIdx)
		res = &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError), TargetHits: []TargetHit{}, DeadUnits: []DeadUnit{}}
	} else {
		res = e.SkillFWExecuteCastForActorLocked(castKey, actorID, actorRef, useIdx, targetPos, nil, false, false, nil)
	}
	if res == nil || res.ErrorCode == 0 {
		return res
	}
	if IsFighterStunned(actor) || e.CurrentActor != actor {
		return res
	}
	nonBasicOrInvalid := useIdx > 1 || !hasSlot || reqSk == nil || reqSk.IsPassive || isPassiveReq
	if !nonBasicOrInvalid {
		return res
	}
	fallbackSk := ChooseSkillFor(actor)
	if fallbackSk != nil {
		fbTarget := e.skillFWFallbackTargetPosLocked(actor, reqSk, fallbackSk, selectIdx)
		if !(!isPassiveReq && hasSlot && reqSk != nil && fallbackSk.SkillPos == reqSk.SkillPos && fbTarget == targetPos) {
			if fbRes := e.SkillFWExecuteCastForActorLocked(castKey+":fallback", actorID, actorRef, fallbackSk.SkillPos, fbTarget, nil, false, false, nil); fbRes != nil && fbRes.ErrorCode == 0 {
				return fbRes
			}
		}
	}
	if basic := chooseBasicAttack(actor); basic != nil && (fallbackSk == nil || basic.SkillPos != fallbackSk.SkillPos) && (isPassiveReq || !hasSlot || reqSk == nil || basic.SkillPos != reqSk.SkillPos) {
		basicTarget := e.skillFWFallbackTargetPosLocked(actor, reqSk, basic, selectIdx)
		if fbRes := e.SkillFWExecuteCastForActorLocked(castKey+":fallback-basic", actorID, actorRef, basic.SkillPos, basicTarget, nil, false, false, nil); fbRes != nil && fbRes.ErrorCode == 0 {
			return fbRes
		}
	}
	return res
}

func (e *CombatEngine) skillFWFallbackTargetPosLocked(actor *CombatFighter, reqSk, fallbackSk *CombatSkill, preferredPos int32) int32 {
	if fallbackSk == nil {
		return preferredPos
	}
	if IsSelfOnlySkill(fallbackSk) {
		return actor.Position
	}
	if taunter := e.tauntSourceLocked(actor); taunter != nil && taunter.Side != actor.Side && !taunter.IsDead {
		return taunter.Position
	}
	if reqSk != nil && (reqSk.BoxType == 1) == (fallbackSk.BoxType == 1) && preferredPos > 0 {
		pool := TargetPoolForSkill(fallbackSk, actor.Side, actor.Position, e.Players, e.Enemies)
		if u, ok := pool[preferredPos]; ok && u != nil && !u.IsDead {
			return preferredPos
		}
	}
	return e.enemyAITargetPosLocked(actor, fallbackSk)
}

// SkillFWLiveCostLines returns the slot-aware cast-level lines for a real skill.
// CP from Cost>0 (unless normalCastSuppressesOverviewCost); CD from Cooldown>0 on active skills; ActionMark on actives.
// Support energy has no per-skill config evidence and is never added here.
func SkillFWLiveCostLines(sk *CombatSkill, slot int32) []SkillFWCommitLine {
	var out []SkillFWCommitLine
	if sk.Cost > 0 && !normalCastSuppressesOverviewCost(sk) {
		out = append(out, SkillFWCommitLine{Kind: SkillFWCommitCP, Amount: sk.Cost, Source: "cost:overview"})
	}
	if !sk.IsPassive && sk.Cooldown > 0 {
		out = append(out, SkillFWCommitLine{Kind: SkillFWCommitCD, Amount: sk.Cooldown, Source: "cd:" + skillFWLiveSlotString(slot)})
	}
	if !sk.IsPassive {
		out = append(out, SkillFWCommitLine{Kind: SkillFWCommitActionMark})
	}
	return out
}

func skillFWLiveSlotString(slot int32) string {
	if slot <= 0 {
		return "0"
	}
	buf := make([]byte, 0, 4)
	n := slot
	rev := make([]byte, 0, 4)
	for n > 0 {
		rev = append(rev, byte('0'+n%10))
		n /= 10
	}
	for i := len(rev) - 1; i >= 0; i-- {
		buf = append(buf, rev[i])
	}
	if len(buf) == 0 {
		return "0"
	}
	return string(buf)
}

// SkillFWLiveGainLines returns the rule-side CPGain lines (effect side, never
// part of CastCommit). Empty when CPGain<=0; no default gain is invented.
func SkillFWLiveGainLines(sk *CombatSkill) []SkillFWCommitLine {
	if sk.CPGain <= 0 {
		return nil
	}
	return []SkillFWCommitLine{{Kind: SkillFWCommitCPGain, Amount: sk.CPGain, Source: "cpgain:overview"}}
}

// skillFWLiveHealPayload resolves the heal axis request value for adopted
// current_impl: t97/t154/t244 ratio permille when proven, else attack-derived
// fallback TotalRate*1000 (existing HealAmountForSkill pending baseline).
func skillFWLiveHealPayload(sk *CombatSkill) (int64, string) {
	if r, _, _, ok := healTextRatioCondForSkill(sk.OverviewID, sk.SkillLevel); ok && r > 0 {
		return int64(r * 1000), "t97"
	}
	// t154 near-level and t244 enemy paths are inside HealAmountForSkill; at
	// compile time we only record the fallback marker, execution recomputes.
	return int64(sk.TotalRate * 1000), "fallback-attack-derived"
}

// skillFWLiveShieldPayload resolves the shield axis request value for adopted
// current_impl: t97/t238 ratio permille when proven, else 0 pending with status
// still applied (ShieldAmountForSkill returns 0, see buff.go:611-617).
func skillFWLiveShieldPayload(sk *CombatSkill) (int64, string) {
	if r, _, _, ok := shieldTextRatioCondForSkill(sk.OverviewID, sk.SkillLevel); ok && r > 0 {
		return int64(r * 1000), "t97"
	}
	if r, _, ok := t238ShieldTextRatio(sk.OverviewID, sk.SkillLevel); ok && r > 0 {
		return int64(r * 1000), "t238"
	}
	return 0, "pending-0-status-kept"
}

// skillFWLiveActiveSpecs returns the active-buff specs for a real skill level.
func skillFWLiveActiveSpecs(sk *CombatSkill) []ActiveBuffSpec {
	if sk.IsPassive {
		return nil
	}
	return ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel)
}

func skillFWLiveNeedsExtraStatusCarrier(sk *CombatSkill) bool {
	if sk == nil || sk.IsPassive {
		return false
	}
	if len(sk.Passives) > 0 || dispelStealTakesOver(sk.OverviewID, sk.SkillLevel) || t199ParseDispel(sk.OverviewID, sk.SkillLevel).verb != "" {
		return true
	}
	if mgr := config.GetConfigManager(); mgr != nil {
		if ov, ok := mgr.GetSkillOverview(sk.OverviewID); ok && ov != nil {
			if sp := ParseDispelSpecFromDesc(ov.ActiveDescForExactParse(sk.SkillLevel)); sp.IsDispel {
				return true
			}
		}
	}
	return false
}

func skillFWLiveHasShieldSpec(specs []ActiveBuffSpec) bool {
	for _, sp := range specs {
		if sp.ItemShowID == 50999701 {
			return true
		}
	}
	return false
}

func skillFWLiveNonShieldSpecs(specs []ActiveBuffSpec) []ActiveBuffSpec {
	out := make([]ActiveBuffSpec, 0, len(specs))
	for _, sp := range specs {
		if sp.ItemShowID == 50999701 {
			continue
		}
		out = append(out, sp)
	}
	return out
}

func skillFWUnconditionalCastPhrase(compact string, phrases []string) string {
	if compact == "" {
		return ""
	}
	// Strip passive/named-followup trailers so conditional or counter subskills cannot trigger cast-wide mods.
	head := compact
	for _, stop := range []string{"被动能力：", "获得被动", "使用「", "进行反击", "进行追加", "触发追击"} {
		if i := strings.Index(head, stop); i > 0 {
			head = head[:i]
		}
	}
	for _, sent := range strings.FieldsFunc(head, func(r rune) bool { return r == '。' || r == '；' || r == ';' }) {
		if sent == "" {
			continue
		}
		if strings.Contains(sent, "第九次") || strings.Contains(sent, "替换") || strings.Contains(sent, "追加") {
			continue
		}
		for _, seg := range strings.FieldsFunc(sent, func(r rune) bool { return r == '，' || r == ',' || r == '；' || r == ';' }) {
			for _, phrase := range phrases {
				if !strings.Contains(seg, phrase) {
					continue
				}
				if strings.Contains(sent, "若") && strings.Index(sent, "若") < strings.Index(sent, phrase) {
					continue
				}
				if strings.Contains(sent, "如果") && strings.Index(sent, "如果") < strings.Index(sent, phrase) {
					continue
				}
				if strings.Contains(sent, "当") && strings.Index(sent, "当") < strings.Index(sent, phrase) {
					continue
				}
				return phrase
			}
		}
	}
	return ""
}

// SkillFWLiveCompileInputForSkill builds structured compile inputs from a real
// CombatSkill. Verified kinds (damage/morph/summon/bossChase/healRatio) carry
// original-config payloads; heal/shield/active-status/passive carry adopted
// current_impl payloads with explicit adopted interpretations (no whole old
// engine as one operation, no invented original ratios).
func SkillFWLiveCompileInputForSkill(key SkillFWSkillKey, sk *CombatSkill, maxLevel int32, rowExists bool) (in SkillFWCompileSkillInput) {
	defer func() {
		// Attach unconditional exact-text native cast modifiers across all legal skill levels
		// when this skill has a real SkillFWEffectDamage effect.
		if sk != nil && !sk.IsPassive {
			type nativeCastModSpec struct {
				kind    string
				phrases []string
			}
			modSpecs := []nativeCastModSpec{
				{kind: "cast-must-crit", phrases: []string{
					"此技能必定暴击", "本次攻击必定暴击", "攻击必定暴击",
					"命中时必定触发暴击", "若本次攻击命中则必定发生暴击",
					"本技能命中时必定产生暴击", "该技能命中时必定暴击",
					"造成必定暴击的",
				}},
				{kind: "cast-cannot-crit", phrases: []string{"无法触发暴击", "不会触发暴击", "本次攻击无法暴击", "但不会暴击"}},
				{kind: "cast-counter-element", phrases: []string{"本次攻击会以克制目标的属性进行判定", "本次攻击以克制目标的属性进行判定", "攻击时视为克制属性"}},
			}
			dmgIdx := -1
			for i := range in.Effects {
				if in.Effects[i].Kind == SkillFWEffectDamage {
					dmgIdx = i
					break
				}
			}
			if dmgIdx >= 0 {
				texts := t144ExactTextsReadOnly(key.ID, key.Level, skilltext.TextDescEnabled())
				for _, spec := range modSpecs {
					for _, text := range texts {
						compact := strings.Join(strings.Fields(text), "")
						if phrase := skillFWUnconditionalCastPhrase(compact, spec.phrases); phrase != "" {
							source := SkillFWSourceRef{Kind: SkillFWSrcI18nExact, Path: fmt.Sprintf("Skilloverview_lv%dDesc_%d:%s", key.Level, key.ID, phrase), State: SkillFWEvVerified, Hash: "unknown", Version: "existing-exact-text", ModifiedStatus: "unknown"}
							already := false
							for _, existing := range in.Effects[dmgIdx].Payload.Mods {
								if existing.Kind == spec.kind {
									already = true
									break
								}
							}
							if !already {
								in.Effects[dmgIdx].Payload.Mods = append(in.Effects[dmgIdx].Payload.Mods, SkillFWModRef{Kind: spec.kind, Value: 1})
								in.Effects[dmgIdx].FieldSources = append(in.Effects[dmgIdx].FieldSources, SkillFWFieldProvenance{Field: "NativeCastModifier", Source: source, Tag: SkillFWTxtExplicit, Evidence: SkillFWEvVerified})
								in.Sources = append(in.Sources, source)
							}
							break
						}
					}
				}
			}
		}
		if rule, ok := skillAllLookup(key, sk); ok {
			in = skillAllCompileRule(in, rule)
		}
	}()
	src := skillFWLiveSourceRef()
	in = SkillFWCompileSkillInput{
		Key:       key,
		MaxLevel:  maxLevel,
		RowExists: rowExists,
		Sources:   []SkillFWSourceRef{src},
		Conditions: []SkillFWConditionSpec{
			{Ref: SkillFWCondUnconditional, Evidence: SkillFWEvVerified},
		},
	}
	sel := SkillFWLiveTargetSelector(sk)
	mkVerified := func(kind SkillFWEffectKind, payload SkillFWPayload, field string) SkillFWCompileEffectInput {
		return SkillFWCompileEffectInput{
			Kind:            kind,
			Targets:         sel,
			EmptyPoolPolicy: string(SkillFWEmptyPoolSkip),
			Condition:       SkillFWCondUnconditional,
			Timing:          SkillFWTimingOnCast,
			Chance:          SkillFWChancePolicy{Permille: 1000},
			Payload:         payload,
			Tags:            skillFWLiveExplicitTags(),
			Evidence:        SkillFWEvVerified,
			FieldSources: []SkillFWFieldProvenance{
				{Field: field, Source: src, Tag: SkillFWTxtExplicit, Evidence: SkillFWEvVerified},
				{Field: "Chance", Source: src, Tag: SkillFWTxtExplicit, Evidence: SkillFWEvVerified},
			},
		}
	}
	mkAdopted := func(kind SkillFWEffectKind, payload SkillFWPayload, field, adopted string, timing SkillFWTiming) SkillFWCompileEffectInput {
		adoptSrc := skillFWLiveAdoptedSourceRef(adopted)
		return SkillFWCompileEffectInput{
			Kind:            kind,
			Targets:         sel,
			EmptyPoolPolicy: string(SkillFWEmptyPoolSkip),
			Condition:       SkillFWCondUnconditional,
			Timing:          timing,
			Chance:          SkillFWChancePolicy{Permille: 1000},
			Payload:         payload,
			Tags:            skillFWLiveExplicitTags(),
			Evidence:        SkillFWEvAdopted,
			FieldSources: []SkillFWFieldProvenance{
				{Field: field, Source: adoptSrc, Tag: SkillFWTxtExplicit, Evidence: SkillFWEvAdopted},
				{Field: "Chance", Source: adoptSrc, Tag: SkillFWTxtExplicit, Evidence: SkillFWEvAdopted},
			},
		}
	}
	if sk.IsPassive {
		if len(sk.Passives) > 0 {
			// Passive mount proven by lvNPassive; attach stays on
			// AttachPassiveSkills (reused primitive). Timing onWave marks
			// battle/wave-start mount, not cast.
			adopt := "current_impl:status-passive:AttachPassiveSkills(lvNPassive mount, timing onWave)"
			eff := mkAdopted(SkillFWEffectStatus, SkillFWPayload{}, "Status", adopt, SkillFWTimingOnWave)
			eff.Targets = SkillFWTargetSelector{Kind: SkillFWSelectorSelf, Count: 1}
			in.Effects = []SkillFWCompileEffectInput{eff}
		} else {
			// Event passive with no mount payload: adopted carrier for
			// per-skill event hooks (attacked_clauses/later_cond/t35/t60/
			// extraTurn/dispel tables); execution consults those tables,
			// no whole-engine fallback.
			adopt := "current_impl:status-passive-event:no-mount; execution consults per-skill event tables (attacked_clauses/later_cond/t35/t60), timing onHit/onTick/onDeath as triggered"
			eff := mkAdopted(SkillFWEffectStatus, SkillFWPayload{}, "Status", adopt, SkillFWTimingOnHit)
			eff.Targets = SkillFWTargetSelector{Kind: SkillFWSelectorSelf, Count: 1}
			in.Effects = []SkillFWCompileEffectInput{eff}
		}
		return in
	}
	var effects []SkillFWCompileEffectInput
	addStatusForSpecs := func(specs []ActiveBuffSpec) {
		nonShield := skillFWLiveNonShieldSpecs(specs)
		if len(nonShield) == 0 && !skillFWLiveNeedsExtraStatusCarrier(sk) {
			return
		}
		// One adopted status carrier for the active-buff set; execution
		// expands per-spec prob/dur/state via ActiveBuffSpecsForSkill +
		// applyBuffLocked (not invented here).
		adopt := "current_impl:status-active:ActiveItemsFor->BuffStateIDsForItemShow->parseActiveProbDur->representativeState->applyBuffLocked"
		eff := mkAdopted(SkillFWEffectStatus, SkillFWPayload{}, "Status", adopt, SkillFWTimingOnCast)
		// Chance carries the first spec probability for gate visibility;
		// execution recomputes per-spec probabilities, not this single value.
		if len(nonShield) > 0 && nonShield[0].Probability > 0 && nonShield[0].Probability <= 100 {
			eff.Chance = SkillFWChancePolicy{Permille: nonShield[0].Probability * 10}
		}
		effects = append(effects, eff)
	}
	addShieldIfNeeded := func(specs []ActiveBuffSpec) {
		if !skillFWLiveHasShieldSpec(specs) {
			return
		}
		val, how := skillFWLiveShieldPayload(sk)
		adopt := "current_impl:shield:ShieldBasisForSkill+" + how + "+ShieldBuffSpec+noteShieldGainLocked;pending 0 keeps status (adopted)"
		effects = append(effects, mkAdopted(SkillFWEffectShield, SkillFWPayload{Shield: &SkillFWAxisPayload{Value: val}}, "Shield", adopt, SkillFWTimingOnCast))
	}
	specs := skillFWLiveActiveSpecs(sk)
	switch {
	case (sk.SkillType == SkillTypeTransform || sk.SkillType == SkillTypeTransformMulti) && (len(sk.EvolSkillIDs) > 0 || len(sk.FormSkillIDs) > 0):
		// t31：原表 FormSkillIDs-only 形态（Skillsum stParam 三目标、evolSkill 为空）
		// 与 Evol 形态同属「换 skilllist」，同一 Morph 机制，不新增第二套形态框架。
		// 若同时挂载了敌方攻击段表（如修罗 S3 15004603 / 15004607），追加 Damage 效果以承载 9 段打击。
		effects = append(effects, mkVerified(SkillFWEffectMorph, SkillFWPayload{}, "Morph"))
		if isMorphAttackCompositeSkill(sk, sk.BoxType, sk.Rates, sumFloatSlice(sk.Rates)) {
			effects = append(effects, mkVerified(SkillFWEffectDamage,
				SkillFWPayload{Damage: &SkillFWAxisPayload{Value: int64(sk.TotalRate * 1000)}, RawTextNumbers: skillFWLiveRawRates(sk)}, "Damage"))
		}
		addStatusForSpecs(specs)
		addShieldIfNeeded(specs)
	case sk.SkillType == SkillTypeSummon && len(sk.SummonSpecs) > 0:
		effects = append(effects, mkVerified(SkillFWEffectSummon, SkillFWPayload{}, "Summon"))
		addStatusForSpecs(specs)
		addShieldIfNeeded(specs)
	case sk.SkillType == SkillTypeHealRatio && sk.HasHealRatio:
		effects = append(effects, mkVerified(SkillFWEffectHeal,
			SkillFWPayload{Heal: &SkillFWAxisPayload{Value: int64(sk.HealRatio * 1000)}}, "Heal"))
		addStatusForSpecs(specs)
		addShieldIfNeeded(specs)
	case sk.SkillType == SkillTypeBossChase:
		effects = append(effects, mkVerified(SkillFWEffectDamage,
			SkillFWPayload{Damage: &SkillFWAxisPayload{Value: int64(sk.TotalRate * 1000)}, RawTextNumbers: skillFWLiveRawRates(sk)}, "Damage"))
		addStatusForSpecs(specs)
		addShieldIfNeeded(specs)
	case sk.Heals:
		val, how := skillFWLiveHealPayload(sk)
		adopt := "current_impl:heal:HealAmountForSkill(HealBasisForSkill+t97/t154/t244+HealBonus+t141sameSource)+t16scope+t179segs+banHeal5106+H3;payload " + how + " (adopted)"
		effects = append(effects, mkAdopted(SkillFWEffectHeal, SkillFWPayload{Heal: &SkillFWAxisPayload{Value: val}}, "Heal", adopt, SkillFWTimingOnCast))
		addStatusForSpecs(specs)
		addShieldIfNeeded(specs)
	case sk.BoxType == 1:
		effects = append(effects, mkVerified(SkillFWEffectDamage,
			SkillFWPayload{Damage: &SkillFWAxisPayload{Value: int64(sk.TotalRate * 1000)}, RawTextNumbers: skillFWLiveRawRates(sk)}, "Damage"))
		addStatusForSpecs(specs)
		addShieldIfNeeded(specs)
	default:
		// Own-side non-heal support: adopted status carrier for buffs plus
		// shield when the 50999701 carrier is present. Pure support without
		// ActiveItems still gets an adopted status carrier so execution can
		// drive per-skill support tables (proceeding/dispel/CD-reset via
		// specific primitives, never whole-engine fallback); owner stays new.
		if len(specs) > 0 {
			addStatusForSpecs(specs)
		} else {
			adopt := "current_impl:support-carrier:no ActiveItems; execution drives per-skill support tables (addProceedingLocked/dispel/CD-reset/extraTurn specific primitives)"
			effects = append(effects, mkAdopted(SkillFWEffectStatus, SkillFWPayload{}, "Status", adopt, SkillFWTimingOnCast))
		}
		addShieldIfNeeded(specs)
	}
	// Shield-only skills (no damage/heal primary but 50999701 carrier) would
	// otherwise fall through with only status; ensure shield present. The
	// addShieldIfNeeded calls above already cover specs paths; for specs==nil
	// shield cannot exist (shield needs ActiveItems), so no extra handling.
	if len(effects) == 0 {
		// Defensive: every real skill must have at least one new effect;
		// unknown is forbidden for real rows (missing/illegal handled by caller
		// via RowExists/MaxLevel gates). This fallback is adopted support.
		adopt := "current_impl:support-carrier fallback (adopted)"
		effects = append(effects, mkAdopted(SkillFWEffectStatus, SkillFWPayload{}, "Status", adopt, SkillFWTimingOnCast))
	}
	in.Effects = effects
	return in
}

func skillFWLiveRawRates(sk *CombatSkill) []int32 {
	if len(sk.Rates) == 0 {
		return nil
	}
	out := make([]int32, 0, len(sk.Rates))
	for _, r := range sk.Rates {
		out = append(out, int32(r*100))
	}
	return out
}

// skillFWLiveStructuralSnapshot hashes only the frozen battle structure:
// sorted keys, levels, maxLevels, Sum/Branch, Cost/CPGain/Cooldown, targets,
// SkillType/Heals/IsPassive/TotalRate/HealRatio. No full tree/config hash.
func skillFWLiveStructuralSnapshot(keys []SkillFWSkillKey, seen map[SkillFWSkillKey]*CombatSkill, cost, gain map[SkillFWSkillKey][]SkillFWCommitLine, stage map[SkillFWSkillKey][2]int32) string {
	h := sha256.New()
	writeStr := func(s string) { _, _ = h.Write([]byte(s)); _, _ = h.Write([]byte{0}) }
	writeI32 := func(v int32) {
		var buf [4]byte
		buf[0] = byte(v)
		buf[1] = byte(v >> 8)
		buf[2] = byte(v >> 16)
		buf[3] = byte(v >> 24)
		_, _ = h.Write(buf[:])
	}
	writeI64 := func(v int64) {
		var buf [8]byte
		for i := 0; i < 8; i++ {
			buf[i] = byte(v >> (8 * i))
		}
		_, _ = h.Write(buf[:])
	}
	for _, k := range keys {
		sk := seen[k]
		writeStr(string(k.Space))
		writeI32(k.ID)
		writeI32(k.Level)
		writeI32(SkillFWLiveMaxLevel(k.ID, k.Space == SkillFWSpaceEnemy))
		if st, ok := stage[k]; ok {
			writeI32(st[0])
			writeI32(st[1])
		}
		if cp, ok := cost[k]; ok {
			writeI32(int32(len(cp)))
			for _, l := range cp {
				writeStr(string(l.Kind))
				writeI64(int64(l.Amount))
			}
		} else {
			writeI32(-1)
		}
		if g, ok := gain[k]; ok && g != nil {
			writeI32(int32(len(g)))
			for _, l := range g {
				writeStr(string(l.Kind))
				writeI64(int64(l.Amount))
			}
		} else {
			writeI32(0)
		}
		if sk != nil {
			writeI32(sk.Cooldown)
			writeI32(sk.BoxType)
			writeI32(sk.TargetAmount)
			writeI32(sk.SkillType)
			if sk.Heals {
				writeI32(1)
			} else {
				writeI32(0)
			}
			if sk.IsPassive {
				writeI32(1)
			} else {
				writeI32(0)
			}
			writeI64(int64(sk.TotalRate * 1000))
			writeI64(int64(sk.HealRatio * 1000))
		}
	}
	return "live-struct-" + hex.EncodeToString(h.Sum(nil))[:16]
}

// SkillFWLiveCompileFighters compiles every distinct real skill across fighters.
// Returns the compile output plus frozen cost/gain/stage maps keyed by SkillKey.
// Fighters with nil/empty skills are skipped; duplicate keys are compiled once.
// Caller registers out into a SkillFWRegistry and freezes the loadout separately.
func SkillFWLiveCompileFighters(fighters []*CombatFighter) (SkillFWCompileOutput, map[SkillFWSkillKey][]SkillFWCommitLine, map[SkillFWSkillKey][]SkillFWCommitLine, map[SkillFWSkillKey][2]int32, []SkillFWIssue) {
	seen := make(map[SkillFWSkillKey]*CombatSkill)
	isEnemyByKey := make(map[SkillFWSkillKey]bool)
	stage := make(map[SkillFWSkillKey][2]int32)
	cost := make(map[SkillFWSkillKey][]SkillFWCommitLine)
	gain := make(map[SkillFWSkillKey][]SkillFWCommitLine)
	for _, f := range fighters {
		if f == nil {
			continue
		}
		isEnemy := f.usesEnemySkillDefinitions()
		for _, sk := range f.Skills {
			if sk == nil || sk.OverviewID <= 0 {
				continue
			}
			key := SkillFWLiveSkillKey(isEnemy, sk.OverviewID, sk.SkillLevel)
			if _, ok := seen[key]; !ok {
				seen[key] = sk
				isEnemyByKey[key] = isEnemy
			}
			stage[key] = [2]int32{sk.SumID, sk.BranchID}
			// Freeze proven zero vs missing distinctly: present key with empty
			// slice means proven zero fee; missing key (never inserted) blocks.
			if _, ok := cost[key]; !ok {
				var cp []SkillFWCommitLine
				if sk.Cost > 0 && !normalCastSuppressesOverviewCost(sk) {
					cp = []SkillFWCommitLine{{Kind: SkillFWCommitCP, Amount: sk.Cost, Source: "cost:overview"}}
				}
				cost[key] = cp
			}
			if _, ok := gain[key]; !ok {
				gain[key] = SkillFWLiveGainLines(sk)
			}
		}
	}
	keys := make([]SkillFWSkillKey, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.Space != b.Space {
			return a.Space < b.Space
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Level < b.Level
	})
	inputs := make([]SkillFWCompileSkillInput, 0, len(keys))
	for _, k := range keys {
		sk := seen[k]
		inputs = append(inputs, SkillFWLiveCompileInputForSkill(k, sk, SkillFWLiveMaxLevel(k.ID, isEnemyByKey[k]), SkillFWLiveRowExists(k.ID)))
	}
	snapshot := skillFWLiveStructuralSnapshot(keys, seen, cost, gain, stage)
	out, issues := SkillFWCompile(SkillFWCompileInput{
		SnapshotID:             snapshot,
		CompilerVersion:        SkillFWLiveCompilerVersion,
		RuleSchemaVersion:      SkillFWLiveRuleSchemaVersion,
		RegisteredConditions:   []SkillFWConditionRef{SkillFWCondUnconditional},
		AdoptedInterpretations: SkillFWLiveAdoptedInterpretations(),
		Provenance:             []SkillFWSourceRef{skillFWLiveSourceRef()},
		Skills:                 inputs,
	})
	return out, cost, gain, stage, issues
}

// SkillFWLiveInstallDefinitions freezes the registry version and installs the
// definition/economy slots on the live runtime. Caller must hold e.mu (via
// SkillFWWithLive); in-flight casts keep their stored BindingGen/RuleVersion.
func SkillFWLiveInstallDefinitions(rt *SkillFWLiveRuntime, reg *SkillFWRegistry, rules SkillFWRuleVersion, economy SkillFWEconomySource) {
	rt.Definitions = reg
	rt.Economy = economy
	rt.eventMaskReady = false
	_ = rules
}

type skillFWLiveInstallCacheKey struct {
	mgr             *config.ConfigManager
	buffEpoch       [4]uintptr
	descTbl         *skilltext.DescTable
	textDescEnabled bool
	t113Disabled    bool
	digest          [32]byte
}

type skillFWLiveInstallCacheEntry struct {
	reg     *SkillFWRegistry
	rules   SkillFWRuleVersion
	econFn  SkillFWEconomySource
	issues  []SkillFWIssue
	hasDefs bool
}

const maxSkillFWLiveInstallCacheEntries = 512

var (
	skillFWLiveInstallCacheMu sync.RWMutex
	skillFWLiveInstallCache   map[skillFWLiveInstallCacheKey]*skillFWLiveInstallCacheEntry
)

func skillFWLiveInstallCacheDigest(fighters []*CombatFighter) ([32]byte, bool) {
	seen := make(map[SkillFWSkillKey]*CombatSkill, len(fighters)*3)
	isEnemyByKey := make(map[SkillFWSkillKey]bool, len(fighters)*3)
	stage := make(map[SkillFWSkillKey][2]int32, len(fighters)*3)
	var slotBuf [8]int32
	for _, f := range fighters {
		if f == nil {
			continue
		}
		isEnemy := f.usesEnemySkillDefinitions()
		for _, slot := range skillFWLiveFighterSlotsInto(f, slotBuf[:0]) {
			sk := f.Skills[slot]
			if sk == nil || sk.OverviewID <= 0 {
				continue
			}
			key := SkillFWLiveSkillKey(isEnemy, sk.OverviewID, sk.SkillLevel)
			if _, ok := seen[key]; !ok {
				seen[key] = sk
				isEnemyByKey[key] = isEnemy
			}
			stage[key] = [2]int32{sk.SumID, sk.BranchID}
		}
	}
	if len(seen) == 0 {
		return [32]byte{}, false
	}
	keys := make([]SkillFWSkillKey, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.Space != b.Space {
			return a.Space < b.Space
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Level < b.Level
	})

	h := sha256.New()
	var buf8 [8]byte
	writeI32 := func(v int32) {
		binary.LittleEndian.PutUint32(buf8[:4], uint32(v))
		_, _ = h.Write(buf8[:4])
	}
	writeU64 := func(v uint64) {
		binary.LittleEndian.PutUint64(buf8[:8], v)
		_, _ = h.Write(buf8[:8])
	}
	writeBool := func(v bool) {
		if v {
			buf8[0] = 1
		} else {
			buf8[0] = 0
		}
		_, _ = h.Write(buf8[:1])
	}
	writeStr := func(s string) {
		writeI32(int32(len(s)))
		if len(s) > 0 {
			_, _ = h.Write([]byte(s))
		}
	}

	writeI32(int32(len(keys)))
	for _, k := range keys {
		sk := seen[k]
		writeStr(string(k.Space))
		writeI32(k.ID)
		writeI32(k.Level)
		writeBool(isEnemyByKey[k])
		st := stage[k]
		writeI32(st[0])
		writeI32(st[1])
		// Hash every static field of CombatSkill (excluding mutable CurrentCD).
		writeI32(sk.OverviewID)
		writeI32(sk.SkillPos)
		writeStr(sk.Name)
		writeI32(sk.SkillLevel)
		writeI32(sk.AutoOrder)
		writeBool(sk.IsCharge)
		writeBool(sk.IsPassive)
		writeI32(sk.TargetAmount)
		writeI32(sk.TargetOnly)
		writeI32(sk.BoxType)
		writeI32(int32(len(sk.Rates)))
		for _, r := range sk.Rates {
			writeU64(math.Float64bits(r))
		}
		writeU64(math.Float64bits(sk.TotalRate))
		writeU64(math.Float64bits(sk.SlotBaseRate))
		writeU64(math.Float64bits(sk.UpgradeFactor))
		writeU64(math.Float64bits(sk.SegSumRaw))
		writeBool(sk.TextRateApplied)
		writeU64(math.Float64bits(sk.TextRatePct))
		writeI32(sk.Cooldown)
		writeI32(sk.InitCD)
		writeI32(sk.Cost)
		writeBool(sk.Heals)
		writeI32(sk.SumID)
		writeI32(sk.BranchID)
		writeI32(int32(len(sk.SumBranches)))
		for _, br := range sk.SumBranches {
			writeI32(br.BranchID)
			writeI32(br.SkillType)
			writeI32(br.BoxType)
			writeI32(br.TargetAmount)
			writeI32(br.TargetOnly)
			writeI32(int32(len(br.Rates)))
			for _, r := range br.Rates {
				writeU64(math.Float64bits(r))
			}
		}
		writeI32(int32(len(sk.Passives)))
		for _, p := range sk.Passives {
			writeI32(p)
		}
		writeI32(sk.CPGain)
		writeI32(sk.SkillType)
		writeI32(int32(len(sk.FormSkillIDs)))
		for _, id := range sk.FormSkillIDs {
			writeI32(id)
		}
		writeI32(int32(len(sk.EvolSkillIDs)))
		for _, id := range sk.EvolSkillIDs {
			writeI32(id)
		}
		writeI32(sk.EvolInheritLv)
		writeI32(sk.EvolInheritCD)
		writeI32(int32(len(sk.SummonSpecs)))
		for _, sp := range sk.SummonSpecs {
			writeI32(sp.SummonID)
			writeI32(sp.PosIndex)
			writeI32(sp.Replace)
		}
		writeI32(sk.ChaseRandom)
		writeU64(math.Float64bits(sk.ReviveHP))
		writeU64(math.Float64bits(sk.HealRatio))
		writeBool(sk.HasHealRatio)
		writeU64(math.Float64bits(sk.HealBonus))
		writeU64(math.Float64bits(sk.ShieldBonus))
		writeBool(sk.ScaleByMaxHP)
		writeBool(sk.ScaleBySpeed)
		writeBool(sk.ScaleByDef)
		writeBool(sk.RateSplit)
		writeU64(math.Float64bits(sk.RateMain))
		writeU64(math.Float64bits(sk.RateOut))
		writeI32(sk.Index)
		writeI32(sk.SkillID)
		writeI32(int32(math.Float32bits(sk.Rate)))
		writeBool(sk.IsAOE)
		writeBool(sk.T227Extra)
		writeBool(sk.T227IgnoreShare)
		writeBool(sk.EnemyPrimaryApplied)
	}
	var sum [32]byte
	h.Sum(sum[:0])
	return sum, true
}

// skillFWLiveInstallCompileCached returns an immutable compiled registry, rule
// version, and economy closure for the battle's static skill set. Only clean
// non-blocking compiles are cached; invalid/empty formations always run uncached.
func skillFWLiveInstallCompileCached(fighters []*CombatFighter, textDescEnabled bool) (*SkillFWRegistry, SkillFWRuleVersion, SkillFWEconomySource, []SkillFWIssue, bool) {
	mgr := config.GetConfigManager()
	canCache := mgr != nil && skillAllUsingDefaultPartitions()
	var cacheKey skillFWLiveInstallCacheKey
	if canCache {
		digest, hasSkills := skillFWLiveInstallCacheDigest(fighters)
		canCache = hasSkills
		if canCache {
			cacheKey = skillFWLiveInstallCacheKey{
				mgr:             mgr,
				buffEpoch:       mgr.BuffStateCacheEpoch(),
				descTbl:         skilltext.DefaultDescTable(),
				textDescEnabled: textDescEnabled,
				t113Disabled:    t113Disabled(),
				digest:          digest,
			}
			skillFWLiveInstallCacheMu.RLock()
			entry, hit := skillFWLiveInstallCache[cacheKey]
			skillFWLiveInstallCacheMu.RUnlock()
			if hit && entry != nil {
				var issuesCopy []SkillFWIssue
				if len(entry.issues) > 0 {
					issuesCopy = append([]SkillFWIssue(nil), entry.issues...)
				}
				return entry.reg, entry.rules, entry.econFn, issuesCopy, entry.hasDefs
			}
		}
	}

	out, cost, gain, _, compileIssues := SkillFWLiveCompileFighters(fighters)
	var issues []SkillFWIssue
	if len(compileIssues) > 0 {
		issues = append(issues, compileIssues...)
	}
	if len(out.Defs) == 0 || skillFWHasBlockingIssue(issues) {
		return nil, SkillFWRuleVersion{}, nil, issues, false
	}
	reg := NewSkillFWRegistry()
	if regIssues := reg.Register(out); len(regIssues) > 0 {
		issues = append(issues, regIssues...)
	}
	if skillFWHasBlockingIssue(issues) {
		return nil, SkillFWRuleVersion{}, nil, issues, false
	}
	econ := SkillFWNewLiveEconomy(cost, gain)
	econFn := econ.SkillFWEconomy

	if canCache {
		entry := &skillFWLiveInstallCacheEntry{
			reg:     reg,
			rules:   out.Rules,
			econFn:  econFn,
			hasDefs: true,
		}
		if len(issues) > 0 {
			entry.issues = append([]SkillFWIssue(nil), issues...)
		}
		skillFWLiveInstallCacheMu.Lock()
		if skillFWLiveInstallCache == nil {
			skillFWLiveInstallCache = make(map[skillFWLiveInstallCacheKey]*skillFWLiveInstallCacheEntry, 64)
		} else if len(skillFWLiveInstallCache) >= maxSkillFWLiveInstallCacheEntries {
			clear(skillFWLiveInstallCache)
		}
		skillFWLiveInstallCache[cacheKey] = entry
		skillFWLiveInstallCacheMu.Unlock()
	}
	return reg, out.Rules, econFn, issues, true
}
