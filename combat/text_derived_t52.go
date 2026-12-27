package combat

// t52：文本推导战斗规则（EVIDENCE_T50_COMBAT.md §7）。
//
// 证据分级：
//   - 明确文本：驱散概率/数量、束缚 5109 行动条免疫、1207 反击率 20%、1212 吸血
//     实际伤害 20%、1216 每损失 10% 最大生命推进 5%——直接采用。
//   - 推断：反击伤害/时点、协战概率/倍率未在原始材料中给出，集中保留为 text-derived
//     参数，未在本批伪造完整阶段包；报告标注 evidence_missing。
//
// 本文件只实现可由现有引擎稳定承载的部分：驱散/净化（含概率/缩短）、束缚自然跑条
// 门控、1212 吸血、1216 受击按血量阶梯推进。所有推断常量集中在此，禁止散落。

import (
	"sync"

	"server/config"
	"server/skilltext"
)

type t52DispelCacheKey struct {
	ov              *config.SkillOverviewConfig
	descTbl         *skilltext.DescTable
	textDescEnabled bool
	ovID            int32
	level           int32
}

var t52DispelCache sync.Map // t52DispelCacheKey -> DispelSpec

const (
	// T52LifestealRate 1212 四件套：恢复实际伤害量的 20% [原文直接采用]。
	T52LifestealRate = 0.20
	// T52PomoLifestealRate 破魔 50081310：按实际 HP 损失恢复 20%
	// （主人 2026-11-30 裁定；与 1212 掠能套装独立结算叠加）。
	T52PomoLifestealRate = 0.20
	// T52ReactionEngineStepPct 1216：每损失 10% 最大生命推进 5% 行动条 [原文直接采用]。
	T52ReactionEngineStepPct = 10
	T52ReactionEngineGain    = 0.05
)

// t52DispelSpecForSkill 返回文本推导的驱散/净化参数。
// 概率/数量来自 I18n 原文；Count=0 表示全部。
// 15001602 常态是“缩短持续时间 2 回合”，用 Shorten 表示；防卫模式解除全部已由 text_derived_t67.go t67DispelSpecForActor → enemy_status_t199.go 实装。
func t52DispelSpecForSkill(sk *CombatSkill) DispelSpec {
	if sk == nil {
		return DispelSpec{}
	}
	lv := sk.SkillLevel
	if lv <= 0 {
		lv = 1
	}
	switch sk.OverviewID {
	case 15000504: // 猫球atk3觉醒：60/70/85%，解除 1 个增益 + 命中下降
		p := int32(60)
		if lv >= 5 {
			p = 85
		} else if lv >= 3 {
			p = 70
		}
		return DispelSpec{IsDispel: true, TargetType: 1, Count: 1, Probability: p}
	case 15000802: // 菲蒂：70/80/100%，解除 2 个增益 + 防护罩
		p := int32(70)
		if lv >= 5 {
			p = 100
		} else if lv >= 3 {
			p = 80
		}
		return DispelSpec{IsDispel: true, TargetType: 1, Count: 2, Probability: p}
	case 15001602, 15001605, 15001607, 15001608: // 蜘蛛雷：80/85/90/100%，缩短增益 2 回合
		p := int32(80)
		if lv >= 7 {
			p = 100
		} else if lv >= 5 {
			p = 90
		} else if lv >= 3 {
			p = 85
		}
		return DispelSpec{IsDispel: true, TargetType: 1, Count: 0, Shorten: 2, Probability: p}
	case 15000604, 15000682: // 天鹅：清除 1 个减益
		return DispelSpec{IsDispel: true, TargetType: 2, Count: 1, Probability: 100}
	case 15000684: // 高难航点天鹅：清除全部减益
		return DispelSpec{IsDispel: true, TargetType: 2, Count: 0, Probability: 100}
	}
	// t-batch04（萝丝梅莉 15009502）：「目标存在增益状态时，解除目标全部〈增益状态〉」。
	// 通用短语表不认「解除目标全部增益状态」，见 hero_batch04_095.go 的原文取证；
	// 判定失败时继续走下面的通用解析（保持旧行为）。
	if spec, ok := heroB04RoseS2DispelSpec(sk); ok {
		return spec
	}
	// 其他技能沿用 t38 文本解析；无概率文本按 100% 处理。
	mgr := config.GetConfigManager()
	if mgr != nil {
		if ov, ok := mgr.GetSkillOverview(sk.OverviewID); ok && ov != nil {
			key := t52DispelCacheKey{
				ov:              ov,
				descTbl:         skilltext.DefaultDescTable(),
				textDescEnabled: skilltext.TextDescEnabled(),
				ovID:            sk.OverviewID,
				level:           sk.SkillLevel,
			}
			if v, hit := t52DispelCache.Load(key); hit {
				return v.(DispelSpec)
			}
			spec := ParseDispelSpecFromDesc(ov.ActiveDescForExactParse(sk.SkillLevel))
			if spec.IsDispel && spec.Probability == 0 {
				spec.Probability = 100
			}
			t52DispelCache.Store(key, spec)
			return spec
		}
	}
	return ParseDispelSpecFromDesc("")
}

// t52ShortenBuffsLocked 将目标身上的有限时长可驱散增益状态缩短 n 回合；<=0 立即移除。
// Phase1B P1-7：只处理 Duration>0、bsType==1（或护盾且非标记 bsType!=3）且非不可解除状态。调用方持 e.mu。
func (e *CombatEngine) t52ShortenBuffsLocked(target *CombatFighter, n int) int {
	if e == nil || target == nil || n <= 0 {
		return 0
	}
	mgr := config.GetConfigManager()
	changed := 0
	e.discardBuffsLocked(target, func(b *CombatBuff) bool {
		if b == nil {
			return true
		}
		eligible := false
		if b.Duration > 0 && !isUnchangingBuffState(b.StateID) {
			if mgr == nil {
				eligible = true
			} else if isDisplayableBuffState(b.StateID) {
				if cfg, ok := cachedBuffStateConfig(mgr, b.StateID); ok && cfg != nil {
					eligible = (cfg.Type == 1 || isShieldBuffState(b.StateID)) && cfg.Type != 3
				}
			}
		}
		if eligible {
			b.Duration -= int32(n)
			changed++
			if b.Duration <= 0 {
				return true
			}
		}
		return false
	})
	if changed > 0 {
		e.syncShieldAfterBuffLossLocked(target)
	}
	return changed
}

// t52PostHitLocked 在每次实际伤害结算后调用：
//   - 攻击者 1212 四件套：按实际 HP 损失恢复 20%；
//   - 攻击者持有破魔 50081310：按实际 HP 损失恢复 20%（与 1212 独立叠加）；
//   - 受击者 1216 反应引擎：按最大生命损失阶梯推进行动条，每 10% 给 5%。
//
// 不递归触发攻击/反伤；被 5109 束缚时 addProceedingLocked 会自行丢弃推进。
// 直接调用方（测试/兼容）不带施法上下文，按普通攻击处理。
func (e *CombatEngine) t52PostHitLocked(actor, target *CombatFighter, hpBefore int32, res *SkillExecutionResult) {
	e.t52PostHitWithCastLocked(actor, target, false, false, hpBefore, res)
}

// t52PostHitWithCastLocked 是命中后结算的唯一实现。
// supportSkill/healSkill 只用于破魔吸血门控：支援与纯治疗技能不按伤害吸血；
// 1212 掠能套装保持原有语义，不受这两个标志影响。
func (e *CombatEngine) t52PostHitWithCastLocked(actor, target *CombatFighter, supportSkill, healSkill bool, hpBefore int32, res *SkillExecutionResult) {
	if e == nil || actor == nil || target == nil || hpBefore <= target.HP {
		return
	}
	hpLoss := hpBefore - target.HP
	if hpLoss <= 0 {
		return
	}
	if hasT52SuitBuff(actor, SuitBuffLifesteal) && !actor.IsDead {
		heal := int32(float64(hpLoss) * T52LifestealRate)
		if actual, _ := e.applyFighterHealLocked(actor, actor, nil, heal, "t52_lifesteal"); actual > 0 {
			e.ensureDamageTelLocked().RecordHeal(actor, actor, int64(actual))
			if res != nil {
				res.TargetHits = append(res.TargetHits, e.healHit(actor, actual))
			}
		}
	}
	// 破魔 50081310：按本次实际 HP 损失恢复 20%，与 1212 各自独立结算。
	// 护盾全吸收时 hpBefore == target.HP，已在函数入口早退（hpLoss==0 不吸血）。
	if !supportSkill && !healSkill && b03HasHamag(actor) && !actor.IsDead {
		heal := int32(float64(hpLoss) * T52PomoLifestealRate)
		if actual, _ := e.applyFighterHealLocked(actor, actor, nil, heal, "t52_pomo_lifesteal"); actual > 0 {
			e.ensureDamageTelLocked().RecordHeal(actor, actor, int64(actual))
			if res != nil {
				res.TargetHits = append(res.TargetHits, e.healHit(actor, actual))
			}
		}
	}
	if target.IsDead {
		return
	}
	effMax := target.EffectiveMaxHP()
	if effMax <= 0 {
		return
	}
	if sets := t61ReactionCapFor(target); sets > 0 {
		// 1216 反应引擎（EquipsuitData[1216], num=[2,4,6]）：
		// 「受到攻击时，每损失最大生命值的 10%，增加自身 5% 行动条」。
		// 按本次实际 HP 损失 / EffectiveMaxHP() 计算档数，支持治疗回血后再次触发，
		// 并按 2/4/6 件激活套数（1/2/3 组）叠加每档推进量（5%/10%/15%）。
		lostPct := int32(int64(hpLoss) * 100 / int64(effMax))
		steps := lostPct / T52ReactionEngineStepPct
		if steps > 0 {
			gain := float32(steps) * float32(sets) * T52ReactionEngineGain
			target.T52ReactionStep += steps
			e.addProceedingLocked(target, gain)
			e.observeRTAReactionPushLocked(target, sets)
		}
	}
}

func hasT52SuitBuff(f *CombatFighter, id int32) bool {
	if f == nil {
		return false
	}
	for _, v := range f.SuitBuffs {
		if v == id {
			return true
		}
	}
	return false
}

// random used only for text-derived probability checks; kept local to make the
// inference point explicit and testable via probability=100/0 fixtures.
//
// t35：概率点现在统一经 t52RollFn 间接调用，以便「原文写 50%」这类中间概率也能被
// 定向测试精确覆盖（此前只能用 100/0 夹具绕过概率，无法断言 50% 条款本身）。
// 端点短路仍在 t52Roll 内，语义与改动前完全一致。
func t52Roll(percent int32) bool {
	if percent >= 100 {
		return true
	}
	if percent <= 0 {
		return false
	}
	return t52RollFn(percent)
}

func defaultT52Roll(percent int32) bool {
	return skillFWCompatInt32n(100) < percent
}

var (
	t52RollFn     = defaultT52Roll
	t52RollCustom bool
)

// SetT52RollForTest 仅供测试替换概率掷骰实现。
func SetT52RollForTest(fn func(percent int32) bool) (restore func()) {
	prev := t52RollFn
	prevCustom := t52RollCustom
	if fn == nil {
		t52RollFn = defaultT52Roll
		t52RollCustom = false
	} else {
		t52RollFn = fn
		t52RollCustom = true
	}
	return func() {
		t52RollFn = prev
		t52RollCustom = prevCustom
	}
}
