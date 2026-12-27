package combat

import "server/pb"

// isExtraCast reports the engine-issued extra-action domain (counter, assist,
// follow-up). Those casts never reset the actor's action gauge at the cast tail,
// so their typed self gauge must stay immediate and must never be re-added.
func (i *SkillFWLiveCastInput) isExtraCast() bool { return i != nil && i.Extra }

// SkillFWLiveRequest identifies an admitted action, not a network delivery. Key
// must be retained by the ingress for retries, including retries after turn advance.
// Cast and settlement have separate Key namespaces. Targets are request data.
type SkillFWLiveRequest struct {
	Key         string
	Boundary    SkillFWRequestBoundary
	Actor       SkillFWActorRef
	Skill       SkillFWSkillKey
	Targets     []SkillFWActorRef
	Wave, Round int32
	TurnID      uint64
	CastInput   *SkillFWLiveCastInput
}

// SkillFWLiveOperation is one ordered business operation. Data is the owning
// executor's typed payload; it must never contain a whole legacy request runner.
// InvocationID and Seq are assigned by this runtime, not by producers.
type SkillFWLiveOperation struct {
	Kind    SkillFWOpKind
	Effect  SkillFWEffectKey
	Targets []SkillFWActorRef
	Data    any
}

// Additional operation domains needed by real session execution/lifecycle.
const (
	SkillFWOpExtraTurn    SkillFWOpKind = "ExtraTurn"
	SkillFWOpRemoveStatus SkillFWOpKind = "RemoveStatus"
	SkillFWOpBeforeCast   SkillFWOpKind = "BeforeCast"
	SkillFWOpAfterCast    SkillFWOpKind = "AfterCast"
	SkillFWOpReaction     SkillFWOpKind = "Reaction"
	SkillFWOpResource     SkillFWOpKind = "Resource"
	SkillFWOpMorph        SkillFWOpKind = "Morph"
	SkillFWOpSummon       SkillFWOpKind = "Summon"
	SkillFWOpTurnStart    SkillFWOpKind = "TurnStart"
	SkillFWOpTurnEnd      SkillFWOpKind = "TurnEnd"
	SkillFWOpRoundEnd     SkillFWOpKind = "RoundEnd"
	SkillFWOpWave         SkillFWOpKind = "Wave"
	SkillFWOpSupport      SkillFWOpKind = "Support"

	// t33 state primitives. TransferStatus moves the real attached instances
	// (never dispel + rebuild); DeriveAttr/ClearDerived own the per-source derived
	// attribute ledger of one exact ApplyTag.
	SkillFWOpTransferStatus SkillFWOpKind = "TransferStatus"
	SkillFWOpDeriveAttr     SkillFWOpKind = "DeriveAttr"
	SkillFWOpClearDerived   SkillFWOpKind = "ClearDerived"
)

// SkillFWLivePlan contains the prepared cost and ordered operations. Context is
// an execution-owned per-request context, never a copied authoritative battle.
// Gains are explicit effect operations; there is no second economy lookup.
type SkillFWLivePlan struct {
	Primary              SkillFWActorRef // prepared legal primary, retained after death
	Attack, DesignSingle bool            // prepared action identity, independent of damage amount
	DesignGroup          bool            // frozen designed-group fact (amount > 1 || amount == -1); separate from DesignSingle/Extra
	Cost                 []SkillFWCommitLine
	Operations           []SkillFWLiveOperation
	Context              any
	Rules                SkillFWRuleVersion
	Definition           SkillFWDefinition
	Binding              SkillFWFinalBinding
}

type SkillFWLivePrepare func(*SkillFWLiveRuntime, SkillFWLiveRequest) (SkillFWLivePlan, []SkillFWIssue)
type SkillFWLiveExecute func(*SkillFWLiveRuntime, SkillFWLiveOperation, *SkillFWLiveResult) []SkillFWIssue
type SkillFWLiveProject func(*SkillFWLiveRuntime, *SkillFWLiveResult) []SkillFWIssue

// SkillFWLiveResult is a retained terminal fact. Committed partial failures are
// never returned to a legacy runner. Replay does not prepare, execute or project.
type SkillFWLiveResult struct {
	// Shared with the battle index so a reconstructed result with the same
	// cast and settlement identity sees the original causal claims.
	deliveries map[skillAllEventKey]bool
	// Request.Skill holds the resolved definition. Retain the original key
	// only when binding changed it, so the original request can replay.
	ingressSkill         *SkillFWSkillKey
	HitFacts             []SkillAllHitFact // committed authoritative hit snapshots, retained for replay
	ApplicationStart     uint64            // original buff application sequence before this committed frame
	Request              SkillFWLiveRequest
	Origin               SkillFWOriginRef
	CastID, SettlementID uint64
	BindingGen           uint32
	Plan                 SkillFWLivePlan
	Commit               SkillFWCommitOutcome
	Operations           SkillFWOpSequence
	Effects              []SkillFWEffectResult
	statusClauseRolls    map[skillAllStatusClauseKey]SkillFWRollRecord
	Events               []SkillFWEventRecord
	Native               *SkillExecutionResult
	Push                 *pb.RoundSkill_S2C_Push
	// PendingSelfGauge is the after-action self gauge (permille) this exact cast
	// already applied but whose action-end reset (actor.Proceeding = 0) will zero;
	// the cast tail takes it once and re-adds it after the reset. Actor binds it to
	// the committing caster so another frame or actor can never consume it.
	PendingSelfGauge      int64
	PendingSelfGaugeActor SkillFWActorRef
	// SelfGaugeResetDone marks that the cast tail already reset the caster's action
	// gauge. Effects dispatched after that point survive on their own and are never
	// recorded as pending, so nothing is ever re-added twice.
	SelfGaugeResetDone   bool
	KnockbackLandedCount int // count of opposing targets whose proceeding decreased in this cast
	Issues               []SkillFWIssue
	Terminal             SkillFWInvocationTerminal
	Replayed             bool
}

// SkillFWLiveStatusMeta only records provenance absent from CombatBuff. Mutable
// Duration/Uses/IsNew/SkipFirstTick/amounts remain exclusively on CombatBuff.
type SkillFWLiveStatusMeta struct {
	Source     SkillFWActorRef
	Provenance SkillFWWriteProvenance
	EffectRef  SkillFWEffectPresentationRef
	Total      int32
	Stacks     int32
	ItemShowID int32
	// Tag is the author-frozen ApplyTag of the effect that created or last
	// refreshed this instance, and CreatedCast is the committing cast that did it.
	// Together they let an exact-source removal touch only what its own producer
	// made, and never consume the lifetime within the cast that created it.
	Tag         string
	CreatedCast uint64
}

// SkillFWCastState cast 路径所需状态能力（写门 + 只读视图 + 费用归属绑定 + 支援池）。
type SkillFWCastState interface {
	SkillFWStateWriter
	SkillFWUnitReader
	SkillFWNoteCastActor(castID uint64, actor SkillFWActorRef)
	SkillFWSupportEnergy() int32
}

// SkillFWSettlementState 结算路径所需状态能力（写门 + 只读视图 + 时钟推进）。
type SkillFWSettlementState interface {
	SkillFWStateWriter
	SkillFWUnitReader
	SkillFWTickLifecycle(phase SkillFWLifecyclePhase, scope []SkillFWActorRef) SkillFWLifecycleOutcome
}

// SkillFWCastEconomy cast 级代价与 effect 级规则收益（数据来源归 definition/integration）。
type SkillFWCastEconomy struct {
	Cost []SkillFWCommitLine
	Gain []SkillFWCommitLine
}

// SkillFWEconomySource 按技能取经济口径；未注入即拒绝（不补默认费用）。
type SkillFWEconomySource func(key SkillFWSkillKey, level int32) (SkillFWCastEconomy, []SkillFWIssue)
