package combat

// SkillFW lifecycle kernel — 寿命时钟与边界推进（STATE_CONTRACT §5）。
//
// 只实现有当前实现锚点的时钟：持有者回合边界、全局回合末两段式
// （先结算后递减）、换波清理。施加者端时钟（施加者已死如何递减，原版
// 未证）不支持；叠层上限、取整、同族跨 StateID 互顶不造值。DOT/HOT
// 数值结算口径约定：Applied.Value > 0 为直接 HP 伤害（穿盾，穿盾等价性
// 原版未证，标 unknown），Value < 0 为治疗（-Value，上限 MaxHP），
// Value == 0 只走时钟。次数型（Uses > 0）跳过回合递减，只在消费点归零。

// SkillFWTickLifecycle 推进作用域内单位的寿命时钟。scope 顺序即执行顺序。
func (b *SkillFWBattleState) SkillFWTickLifecycle(phase SkillFWLifecyclePhase, scope []SkillFWActorRef) SkillFWLifecycleOutcome {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := SkillFWLifecycleOutcome{Phase: phase}
	switch phase {
	case SkillFWPhaseRoundEndSettle:
		b.skillFWSettleLocked(scope, &out)
	case SkillFWPhaseRoundEndTick:
		b.skillFWTickClockLocked(scope, &out, true)
	case SkillFWPhaseOwnerTurnEnd, SkillFWPhaseOwnerTurnStart:
		b.skillFWTickClockLocked(scope, &out, false)
	case SkillFWPhaseWaveClear:
		b.skillFWWaveClearLocked(scope, &out)
	default:
		out.Issues = append(out.Issues, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, SkillFWEffectKey{}, "lifecycle with unknown phase", true))
	}
	return out
}

// skillFWSettleLocked 回合末结算相：DOT/HOT 先于递减执行；致死即进唯一
// 致命裁决，同单位后续跳过（防双致命）。调用方须已持锁。
func (b *SkillFWBattleState) skillFWSettleLocked(scope []SkillFWActorRef, out *SkillFWLifecycleOutcome) {
	for _, ref := range scope {
		u, ok := b.units[ref]
		if !ok {
			out.Issues = append(out.Issues, SkillFWNewIssue(SkillFWClsExecutionRefuse, SkillFWCodeMissingRow, SkillFWEffectKey{}, "settle scope ref not in battle", false))
			continue
		}
		if u.IsDead {
			continue
		}
		snap := append([]*SkillFWStatusInstance{}, u.Statuses...)
		for _, s := range snap {
			if u.IsDead {
				break
			}
			if s == nil || s.Applied.Value == 0 {
				continue
			}
			out.Settled++
			if s.Applied.Value > 0 {
				u.HP = settleDamage(u.HP, int32(s.Applied.Value)).After
				if u.HP == 0 {
					b.skillFWKillLocked(u, false, true, SkillFWEffectKey{})
				}
				continue
			}
			heal := int32(-s.Applied.Value)
			if u.HP < u.MaxHP {
				u.HP = settleHealing[int32](u.HP, heal, u.MaxHP).After
			}
		}
	}
}

// skillFWTickClockLocked 时钟递减相。roundEnd 为 true 时附带 CD 递减与
// 行动标记复位（全局回合末语义）；持有者相位只递减自身时钟。永久态
// （Total <= 0）不递减。调用方须已持锁。
func (b *SkillFWBattleState) skillFWTickClockLocked(scope []SkillFWActorRef, out *SkillFWLifecycleOutcome, roundEnd bool) {
	for _, ref := range scope {
		u, ok := b.units[ref]
		if !ok {
			out.Issues = append(out.Issues, SkillFWNewIssue(SkillFWClsExecutionRefuse, SkillFWCodeMissingRow, SkillFWEffectKey{}, "tick scope ref not in battle", false))
			continue
		}
		if u.IsDead {
			continue
		}
		if roundEnd {
			u.ActedThisRound = false
			for slot, cd := range u.SkillCD {
				if cd > 0 {
					u.SkillCD[slot] = cd - 1
				}
			}
		}
		kept := u.Statuses[:0]
		for _, s := range u.Statuses {
			if s == nil {
				continue
			}
			step := stepStatusClock(s.Remaining.Remaining, s.SkipFirstTick, s.Uses > 0, s.Remaining.Total > 0)
			s.SkipFirstTick = false
			s.Remaining.Remaining = step.remaining
			step.record(out)
			if step.expired {
				u.Shield -= int32(statusShieldAmount(s))
				continue
			}
			kept = append(kept, s)
		}
		for i := len(kept); i < len(u.Statuses); i++ {
			u.Statuses[i] = nil
		}
		u.Statuses = kept
		b.skillFWSyncShieldLocked(u)
	}
}

// skillFWWaveClearLocked 换波清理相：清临时态（Total > 0）与全部护盾，
// 永久态（Total <= 0）保留；击杀累计不清零；波次计数本身不推进（场次
// 切换归 orch / bridge，本层只做状态清理）。调用方须已持锁。
func (b *SkillFWBattleState) skillFWWaveClearLocked(scope []SkillFWActorRef, out *SkillFWLifecycleOutcome) {
	for _, ref := range scope {
		u, ok := b.units[ref]
		if !ok {
			out.Issues = append(out.Issues, SkillFWNewIssue(SkillFWClsExecutionRefuse, SkillFWCodeMissingRow, SkillFWEffectKey{}, "wave scope ref not in battle", false))
			continue
		}
		kept := u.Statuses[:0]
		for _, s := range u.Statuses {
			if s == nil {
				continue
			}
			if s.Remaining.Total > 0 {
				out.Expired++
				continue
			}
			kept = append(kept, s)
		}
		for i := len(kept); i < len(u.Statuses); i++ {
			u.Statuses[i] = nil
		}
		u.Statuses = kept
		u.Shield = 0
		u.ShieldBuffBacked = 0
		u.ActedThisRound = false
		out.Ticked++
	}
}
