package combat

import (
	"log"

	"server/skilltext"
)

// t31：普莉西亚 S2（15021902 / RANK3 15021905 / RANK5 15021906）β 盾的「同次攻击收尾」。
//
// 原文明示的生命周期（t28 只读闭合，docs/analysis/skills_parallel_six_20261113/lane05/BETA_RULES.md）：
//
//	句1/2「敌方（非全体/全体）攻击前…为己方目标赋予〈防护罩〉」
//	句3「本次攻击后…为普莉西亚恢复 2/3/4 点能量，并清除由「β反应装甲v2」触发的防护罩状态」
//
// 即 β 盾只有一个存活窗口：**一次敌方攻击**。本文件只落实两件已证事实：
//  1. 本次攻击**新授**的 β 盾在同次攻击后一定清除——包括被伤害打光（TickValue 被压到 0）的情形；
//     零剩余不返能、不留 Duration=0 残留、不让后续 RANK5 把无盾值的残状态计成有效盾。
//  2. 真正授过 β 的**每次**攻击都恰好走一次收尾，包含反击/援助/追加这类额外行动。
//
// 明确不做（依据不足，见 BETA_LIFECYCLE_FIX.md 的更正节）：
//   - 不改费用主体（仍按持有者扣 10/20/30：原句「每名队友消耗」也可指由持有者按受保护人数付费，
//     且 30/60/90 恰为 3× 单人成本，语法不足以把付费方改成队友）；
//   - 不改回能是否按受盾目标数累加（句3 无「每个」量词，只能说明"最多一次"是推断，不升格为规则）；
//   - 不裁定「队友」是否含自身；不给 β 盾补任何回合数默认（duration=0 = 不按回合递减，
//     收尾靠句3 的显式清除，不等于「永久常驻」）。
//
// 【身份识别】按**记录指针**认本次攻击创建的 buff，不按 label：
// applyBuffLocked 合并同名（同 StateID）时只刷新数值、**不刷新 Label**（buff_apply.go:141-181），
// 连续授予会共享第一条记录的 label，按 label 认领会漏清或误清。保护范围：
//   - 合并到既有同名记录的情形（本次没有新建记录）不清除也不返能——那是别的来源的盾；
//   - 不同 StateID 的护盾记录一律不动（syncShieldAfterBuffLossLocked 只重算存活记录）。

// h05BetaGrant 是一次攻击里记下的一条 β 盾授予。
type h05BetaGrant struct {
	Holder *CombatFighter // 授盾者（持有 S2 的普莉西亚）
	Victim *CombatFighter // 受盾者
	Buff   *CombatBuff    // 本次攻击新建的护盾记录；nil 表示并入了既有记录（不收尾）
	Tier   int            // 能量档位 0/1/2（返能 2/3/4）
}

// h05BetaBeginAttackLocked 开始一次攻击的 β 记账。
// 若上一次记录没被收尾（异常路径），先只清不留、不返能——那次攻击并没有走到「本次攻击后」。
func (e *CombatEngine) h05BetaBeginAttackLocked() {
	if e == nil {
		return
	}
	if len(e.h05BetaGrants) > 0 {
		e.h05BetaSettleLocked(false, nil)
	}
	e.h05BetaGrants = nil
}

// h05BetaGrantLocked 授一次 β 盾并记入本次攻击的收尾清单。
// amount 由 skilltext 档位表给出（配表 BuffstateData 不承载护盾数值，见 t28）。
func (e *CombatEngine) h05BetaGrantLocked(holder, victim *CombatFighter, tier int, amount int32) bool {
	if e == nil || victim == nil || amount <= 0 || tier < 0 || tier > 2 {
		return false
	}
	beforeLen := len(victim.Buffs)
	shieldBefore := victim.Shield
	postStart := len(e.stagePostEffects)
	label := h05PrishiaBetaLabel + ":" + string(rune('0'+tier))
	spec := ShieldBuffSpec(h05PrishiaShieldState, 0, amount, label)
	spec.IndependentInstance = true
	if !e.applyBuffLocked(victim.Side, victim.Position, spec) {
		return false
	}
	// BUG-WIRE-02：β 盾属于「敌方攻击前」护盾授予。客户端按 Prebe -> Targetlist(OnHit) -> Postbe
	// 顺序回放（CombatMainController.lua:1525-1586）；若 PseudoBuffEffectShield(-1) 留在 Postbe，
	// 命中打碎护盾（FinalShield=0）后 Postbe 会重放受击前盾值造成客户端幽灵护盾。
	// 将本次前置授盾产生的 -1 效果迁至 stagePreEffects（st.Prebe），与原版受击前授盾时序严格一致。
	if e.inStage && !e.isProloguePresentationSuppressedLocked() && len(e.stagePostEffects) > postStart {
		victimSide := string(victim.Side)
		kept := e.stagePostEffects[:postStart]
		for _, w := range e.stagePostEffects[postStart:] {
			if w.Side == victimSide && w.Pos == victim.Position && w.EffectID == PseudoBuffEffectShield {
				e.stagePreEffects = append(e.stagePreEffects, w)
				continue
			}
			kept = append(kept, w)
		}
		e.stagePostEffects = kept
	}
	e.logShieldEventLocked("beta_grant", victim, shieldBefore, victim.Shield, h05PrishiaShieldState, label)
	var rec *CombatBuff
	for i := len(victim.Buffs) - 1; i >= beforeLen; i-- {
		cand := victim.Buffs[i]
		if cand != nil && cand.StateID == h05PrishiaShieldState && cand.IndependentInstance && cand.Label == label {
			rec = cand
			break
		}
	}
	grant := h05BetaGrant{Holder: holder, Victim: victim, Buff: rec, Tier: tier}
	e.h05BetaGrants = append(e.h05BetaGrants, grant)
	return true
}

// h05BetaSettleLocked 攻击后的 β 收尾：**先清除，再按残盾决定是否返能**。
//   - 清除：本次攻击新建的 β 记录一律移除（含 TickValue==0 的零值残留）；
//   - 返能：只有「仍留有盾值」（记录 TickValue>0 且目标盾量>0 且未阵亡）才按档 +2/3/4，
//     沿用既定「每个受盾目标一次」口径（句3 无「每个」量词，该口径未获原证升格，见报告）。
//
// refund=false 用于异常路径的只清不留（不伪造返还）。
func (e *CombatEngine) h05BetaSettleLocked(refund bool, res *SkillExecutionResult) int {
	if e == nil {
		return 0
	}
	grants := e.h05BetaGrants
	e.h05BetaGrants = nil
	cleared := 0
	for _, g := range grants {
		if g.Buff == nil || g.Victim == nil {
			continue
		}
		idx := -1
		for i, b := range g.Victim.Buffs {
			if b == g.Buff {
				idx = i
				break
			}
		}
		if idx < 0 {
			// BUG-WIRE-02：β 盾已在受击中被打碎移除（如 shield_broken:main_hit），不返能；
			// 若目标仍存活且当前护盾已归零，回填 TargetHits.FinalShield 并在段尾补发 -1(0)
			// 防止客户端多段取整或未中段残留前置 Prebe 盾值。
			if res != nil {
				for i := range res.TargetHits {
					hit := &res.TargetHits[i]
					if hit.Side == g.Victim.Side && hit.PosIndex == g.Victim.Position {
						hit.FinalShield = g.Victim.Shield
					}
				}
			}
			if e.inStage && !g.Victim.IsDead && g.Victim.Shield == 0 {
				vSide := string(g.Victim.Side)
				hasPostZero := false
				for _, w := range e.stagePostEffects {
					if w.Side == vSide && w.Pos == g.Victim.Position && w.EffectID == PseudoBuffEffectShield && w.Param1 == 0 {
						hasPostZero = true
						break
					}
				}
				if !hasPostZero {
					e.queueBuffEffectLocked(buffEffectWire{
						Side:     vSide,
						Pos:      g.Victim.Position,
						EffectID: PseudoBuffEffectShield,
						Param1:   0,
					})
				}
			}
			continue // 已被其它路径移除，不重复返能
		}
		residual := g.Buff.TickValue > 0 && g.Victim.Shield > 0 && !g.Victim.IsDead
		shieldBefore := g.Victim.Shield
		g.Victim.Buffs = append(g.Victim.Buffs[:idx:idx], g.Victim.Buffs[idx+1:]...)
		e.syncShieldAfterBuffLossLocked(g.Victim)
		e.logShieldEventLocked("beta_clear", g.Victim, shieldBefore, g.Victim.Shield, g.Buff.StateID, g.Buff.Label)
		cleared++
		if refund && residual {
			if amount, ok := skilltext.H05PrishiaS2Refund(g.Tier); ok && g.Holder != nil && !g.Holder.IsDead {
				g.Holder.CP += amount
				if g.Holder.BaseCP > 0 && g.Holder.CP > g.Holder.BaseCP {
					g.Holder.CP = g.Holder.BaseCP
				}
			}
		}
		if res != nil {
			for i := range res.TargetHits {
				hit := &res.TargetHits[i]
				if hit.Side == g.Victim.Side && hit.PosIndex == g.Victim.Position {
					hit.FinalShield = g.Victim.Shield
				}
			}
		}
	}
	if cleared > 0 {
		log.Printf("[COMBAT] %s t31 β 收尾 cleared=%d refund=%v", combatLogCtx(e), cleared, refund)
	}
	return cleared
}
