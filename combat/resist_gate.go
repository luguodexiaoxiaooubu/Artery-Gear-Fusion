package combat

import (
	"server/config"
)

// resistGateClass 定义状态抵抗门的三分法分类（#35 抵抗门统一收口）：
//   - resistGateLegacy：StateID<=0（B 类非状态敌对效果）、bsType=0 非控制非护盾或查无配表行，
//     沿用调用方 LegacyHostile 口径（不全局翻转 bsType=0，避免误放行如 50193320 塞壬支配等效果）。
//   - resistGateSkip：bsType=1（正面增益）、bsType=3（标记）或护盾（bsInfluence=5099），永不进抵抗门。
//   - resistGateRequired：bsType=2/4 或控制状态（5101 宕机 / 5102 眩晕，含 bsType=0 控制如 40900405），必走抵抗门。
type resistGateClass uint8

const (
	resistGateLegacy resistGateClass = iota
	resistGateSkip
	resistGateRequired
)

// resistGateClassForState 只读 BuffstateData 权威类型分类；不以文案/家族分类 ActiveBuffSpec.IsDebuff 为真相。
func resistGateClassForState(stateID int32) resistGateClass {
	if stateID <= 0 {
		return resistGateLegacy
	}
	if isShieldBuffState(stateID) {
		return resistGateSkip
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return resistGateLegacy
	}
	st, ok := mgr.GetBuffState(stateID)
	if !ok || st == nil {
		return resistGateLegacy
	}
	if isDebuffBuffState(stateID) {
		return resistGateRequired
	}
	switch st.Type {
	case 1, 3:
		return resistGateSkip
	default:
		return resistGateLegacy
	}
}

type resistGateSpec struct {
	StateID       int32
	ItemShowID    int32
	Probability   int32
	Duration      int32
	LegacyHostile bool // 仅 class==resistGateLegacy 时消费；B 类/type0 敌对旧调用传 true
}

func resistGateSpecFromActive(sp ActiveBuffSpec, legacyHostile bool) resistGateSpec {
	return resistGateSpec{
		StateID:       sp.StateID,
		ItemShowID:    sp.ItemShowID,
		Probability:   sp.Probability,
		Duration:      sp.Duration,
		LegacyHostile: legacyHostile,
	}
}

type resistBlock uint8

const (
	resistNotBlocked resistBlock = iota
	resistBlockedFixed
	resistBlockedEffectHit
)

func (g resistGateSpec) requiresResistGate() bool {
	switch resistGateClassForState(g.StateID) {
	case resistGateSkip:
		return false
	case resistGateRequired:
		return true
	default:
		return g.LegacyHostile
	}
}

// stateResistBlockLocked 是全仓统一的抵抗门入口：
// 1. resistGateSkip 直接放行（不进固定抵抗与效果命中门）；
// 2. resistGateRequired 或 (resistGateLegacy && LegacyHostile) 依次执行 t68 固定抵抗与比例效果命中门。
func (e *CombatEngine) stateResistBlockLocked(caster, target *CombatFighter, g resistGateSpec, cause string, ordinal uint16) resistBlock {
	if caster == nil || target == nil {
		return resistNotBlocked
	}
	if !g.requiresResistGate() {
		return resistNotBlocked
	}
	if e.t68FixedResistBlocks(caster, target) {
		return resistBlockedFixed
	}
	spec := ActiveBuffSpec{
		StateID:     g.StateID,
		ItemShowID:  g.ItemShowID,
		Probability: g.Probability,
		Duration:    g.Duration,
		IsDebuff:    true,
	}
	if e.debuffResistedLocked(caster, target, spec, cause, ordinal) {
		return resistBlockedEffectHit
	}
	return resistNotBlocked
}

type probRollMode uint8

const (
	probCallerOwned probRollMode = iota // 第一版默认：概率门仍由调用方原样执行，不改动现网 RNG 序列
	probActiveBuff                      // rollActiveBuffProbabilityLocked
	probT52                             // rollT52PercentLocked
)

type stateApplyOptions struct {
	ItemShowID         int32
	Cause              string
	ProbCause          string
	Ordinal            uint16
	Label              string
	ProbMode           probRollMode
	IgnoreResist       bool      // 仅“原文明确无视抗性”使用；正面增益无需依赖此开关
	LegacyHostile      bool      // B 类/type0 旧门；增益/护盾传 false
	QueueResistFloat   bool      // 被抵抗时是否入队 PseudoBuffEffectResist (-2) 飘字；按调用方原契约显式指定
	IncludeAtkSnapshot bool      // 是否写入 caster.EffectiveAtk() 作为 DOT 攻击快照
	MarkSpecDebuff     bool      // 是否显式标记 BuffSpec.IsDebuff = true
	Spec               *BuffSpec // 可选精确配表覆盖
}

// applyStateWithResistGateLocked 是统一状态落子入口：
// 概率门（默认 callerOwned）→ 类型三分法判定 → 固定抵抗/效果命中门 → BuffSpec 构造与落子。
func (e *CombatEngine) applyStateWithResistGateLocked(caster, target *CombatFighter, stateID, prob, duration int32, opts stateApplyOptions) bool {
	if e == nil || target == nil || target.IsDead {
		return false
	}
	switch opts.ProbMode {
	case probActiveBuff:
		probCause := opts.ProbCause
		if probCause == "" {
			probCause = opts.Cause
		}
		if prob < 100 && !e.rollActiveBuffProbabilityLocked(target, prob, probCause, opts.Ordinal) {
			return false
		}
	case probT52:
		probCause := opts.ProbCause
		if probCause == "" {
			probCause = opts.Cause
		}
		if !e.rollT52PercentLocked(target, prob, probCause, opts.Ordinal) {
			return false
		}
	}
	if !opts.IgnoreResist && caster != nil {
		g := resistGateSpec{
			StateID:       stateID,
			ItemShowID:    opts.ItemShowID,
			Probability:   prob,
			Duration:      duration,
			LegacyHostile: opts.LegacyHostile,
		}
		if e.stateResistBlockLocked(caster, target, g, opts.Cause, opts.Ordinal) != resistNotBlocked {
			if opts.QueueResistFloat {
				e.queueBuffEffectLocked(buffEffectWire{
					Side:     string(target.Side),
					Pos:      target.Position,
					EffectID: PseudoBuffEffectResist,
				})
			}
			return false
		}
	}
	spec := opts.Spec
	if spec == nil {
		spec = BuffSpecFromConfig(stateID, duration)
	}
	if spec == nil {
		return false
	}
	if opts.Label != "" {
		spec.Label = opts.Label
	}
	if opts.MarkSpecDebuff {
		spec.IsDebuff = true
	}
	if caster != nil {
		spec.SourceSide = caster.Side
		spec.SourcePos = caster.Position
		if opts.IncludeAtkSnapshot {
			spec.WithSourceAtkSnapshot(caster.EffectiveAtk())
		}
	}
	return e.applyBuffLocked(target.Side, target.Position, spec)
}
