package combat

import "server/config"

// SkillFWOpAppendCast re-runs one frozen held skill as a full extra-action cast
// (the existing t35RunExtraLocked/executeExtraSkillStageLocked native path). It
// is never an ExtraTurn, a bare Damage delta or a counter-only placeholder.
const SkillFWOpAppendCast SkillFWOpKind = "AppendCast"
const (
	SkillFWOpExtendStatus  SkillFWOpKind = "ExtendStatus"
	SkillFWOpShortenStatus SkillFWOpKind = "ShortenStatus"
	SkillFWOpDetonate      SkillFWOpKind = "Detonate"
	SkillFWOpAllyAssist    SkillFWOpKind = "AllyAssist"
)

// SkillAllRule is an authoring input, not a second registry. Each exact-level
// rule is compiled into the existing SkillFWDefinition and frozen there.
type SkillAllRule struct {
	Effects []SkillAllEffect
}

// SkillAllEffect is one independently targeted, conditioned and rolled effect.
// Multiple segments are separate entries, in source order. No implicit chance,
// duration, amount basis or condition is supplied by the shared layer.
type SkillAllEffect struct {
	CDSkill                                 SkillFWSkillKey     // exact final held binding; zero preserves CDSlot
	CDMode                                  string              // empty/adjust or reset; reset is not a numeric delta
	TargetCount                             int32               // required positive count for random audiences
	Candidate                               SkillAllCondition   // optional candidate filter, evaluated before selecting
	StateSource                             string              // RemoveStatus: any, self, event-actor; no implicit wildcard
	SummonSpecs                             []config.SummonSpec // exact configuration grant, frozen at assembly
	SummonSource                            SkillFWSourceRef
	SummonCooldown                          string           // config or ready, explicit entry policy
	TriggerClock                            string           // action-turn, owner-turn or round, required for limits
	MaxTriggers, Cooldown                   int32            // per effect, successful operation; zero disables limit
	Source                                  SkillFWSourceRef // explicit original evidence; unknown rules must not register
	Phase                                   string           // before-hit, after-hit, after-state, after-action; event for passive effects
	OwnerRole                               string           // events: actor, target, actor-ally, target-ally, any
	Event                                   string           // hit, after-cast, turn-end; empty for an active effect
	Audience                                string           // self, selected, allies, other-allies, enemies, event-actor, event-target
	Condition                               SkillAllCondition
	Chance                                  int32  // permille; zero is a real zero, never default 1000
	ChanceGroup                             string // same declared active status clause and recipient share one trigger roll
	Action                                  SkillFWOpKind
	Value                                   SkillAllValue
	StateID, Duration, Uses                 int32
	SkipFirstTick, Debuff, IgnoreResistance bool
	// SameCastMultiInstance lets one exact cast create several instances of the
	// same state instead of refreshing one. Default false keeps the existing rule.
	SameCastMultiInstance bool
	Count                 int // dispel/transfer count; -1 explicitly means all; AppendCast: exactly 1 append is proven
	// AppendSkill is the frozen identity of the SAME skill to append; AppendStage
	// is the existing 6018 stage bucket. Only ADDITION=4 is proven in this batch
	// (Count is exactly 1); 2..3 are deliberately unsupported, not silently mapped.
	// Neither field is a sum/show id.
	AppendSkill                                    SkillFWSkillKey
	AppendStage                                    int32
	CDSlot                                         int32 // 0 explicitly means every slot
	ReactionOverview, ReactionLevel, ReactionStage int32
	Replaces                                       string // exact existing producer token; only its audited call site may test ownership

	// ---- t33 state primitives. Every field below is authoring input frozen into
	// the same CompiledPayload; the shared executor never derives a rule from a
	// skill ID, a mutable provider or the raw text. ----

	// TransferFrom names the exact current holder of the instances moved by
	// SkillFWOpTransferStatus. The holder is always a fact of the cast, never the
	// receiver: "primary" is the committed cast primary, so a steal expresses
	// "primary -> self" as TransferFrom=primary with Audience=self. No implicit
	// holder exists.
	TransferFrom string // self, primary, event-actor, event-target
	// TransferKind is the exact instance class filter for a transfer. "state"
	// additionally requires StateID, which is the only exact-state form.
	TransferKind string // buff, debuff, any, state
	// StatusFilter restricts ExtendStatus / ShortenStatus ("buff", "debuff", "any",
	// or "state" with positive StateID). Finite-duration instances only (Duration>0).
	StatusFilter string
	// ApplyTag is the author-frozen identity shared by a producer and its exact
	// consumer. ApplyStatus/RemoveStatus use it to label the created instance so a
	// later removal can only touch what that producer made; DeriveAttr/ClearDerived
	// use it to label the per-source derived-attribute ledger entries.
	ApplyTag string
	// StateChoices is the frozen candidate list of a uniform 1-of-N status choice
	// (e.g. 15017694 "…中的 1 种"). Exactly one candidate is drawn per invocation
	// through the recorded battle RNG and that one state is applied to the whole
	// resolved audience. It is not a probability and cannot be encoded as Chance;
	// StateID must stay 0 when it is set.
	StateChoices []int32
	ChoiceCount  int32 // <= 1 picks 1 choice; > 1 picks ChoiceCount distinct candidates from StateChoices
	// AttrEnum is one real engine AttrModifier enum (config.BuffAttr*). A derived
	// value is never a fabricated BuffstateData row and never reaches f.Buffs.
	AttrEnum int32
	// Period fires the effect once every Period real advances of TriggerClock. It
	// counts clock advances only: never MaxTriggers, never a round/stack shortcut.
	Period int32
	// DetonateKind restricts SkillFWOpDetonate ("shock", "burn", "corrosion", "any")
	// and consumes matched DOTs on each resolved recipient with Value factor.
	DetonateKind string
	// AssistMode selects the ally assist strategy for SkillFWOpAllyAssist
	// ("random", "t125-random").
	AssistMode string
}

// SkillAllAttrGaugeKnockReduce is the internal AttrModifier axis of the
// source-scoped "受到的行动条减少效果降低 N%" family. It is NOT a BuffstateData
// id and never enters f.Buffs or any client payload. Its frozen value keeps the
// original percentage scale (原文 3% -> 3); the consumer converts it to permille
// (x10) and caps the total at 1000‰ so the knockback can be fully negated but
// never inverted.
const SkillAllAttrGaugeKnockReduce int32 = 9201

// SkillAllDerivedKey is the exact generating source of one derived-attribute
// ledger entry: the actor that produced it and its author-frozen tag.
type SkillAllDerivedKey struct {
	Owner SkillFWActorRef
	Tag   string
}

// SkillAllDerivedAttr is one source-scoped derived attribute layer entry. It is
// read by the existing Effective* aggregation through the same AttrModifier scale
// as real buffs, so a real EffectiveCrit/EffectiveAtk query sees it; it is not a
// buff, carries no StateID and is never sent to the client.
type SkillAllDerivedAttr struct {
	Key  SkillAllDerivedKey
	Mods []AttrModifier
}
type SkillAllCondition struct {
	And     *SkillAllCondition // conjunction; comparable authoring value, recursively cloned
	Skill   SkillFWSkillKey    // exact held skill for cd-ready/cd-on-cooldown
	Subject string             // self, target, event-actor, event-target
	Kind    string             // always, hp-below, hp-at-most, cp-at-least, has-state, lacks-state, has-immortal (Buffstate Influence 5004), landed, critical, deflected, normal-action, basic-attack
	Value   int32              // HP threshold in permille; CP in points; speed-below in displayed speed points (compared against EffectiveSpd()/1000); state in Buffstate namespace
}
type SkillAllValue struct {
	ResultSource           string // applied-count: exact earlier typed effect Source.Path
	AppliedState           int32  // alternative applied-count: actual new BuffApplicationKey.BuffID, source=owner
	Basis                  string // flat, actor-atk, actor-def, actor-maxhp, actor-hp, actor-losthp, actor-speed, target-maxhp, target-hp, target-losthp, recipient-maxhp, recipient-hp, recipient-losthp, event-damage, ally-alive-count, other-ally-alive-count, knockback-landed-count, self-state-count, target-state-count
	Numerator, Denominator int64  // exact rational; one integer division, toward zero
	Offset                 int64
	MaxCap                 int64 // optional positive cap on computed value; 0 means uncapped
	StateFilter            int32 // optional stateID (>10000) or influence (<=10000) for state-count bases
}

// Providers are pure exact-key lookups registered only by package init. They
// receive a static skill copy, never a fighter or runtime. false means unowned.
type SkillAllRuleProvider func(SkillFWSkillKey, CombatSkill) (SkillAllRule, bool)
