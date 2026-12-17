package combat

import (
	"log"
	"regexp"
	"strconv"

	"server/config"
	"server/skilltext"
)

// t216 F-387IDs-R2：L-BATTLE（战斗/关卡开始）与 L-ATTACKED（受到攻击）两条 lane 的
// **通用**生产消费者。
//
// 口径（不逐 ID 实现、也不以分诊表计完成）：
//   - 判定完全按该技能**该等级原文**（t12Match 读 exact-level I18n，不用掩码展示串）；
//   - 一条规则覆盖同措辞的所有 ID（15000902 族、15000909 族、15011212 同族等）；
//   - 解析不到数值就不落地并 log 一次，不猜、不套别族比例；
//   - 状态一律取该技能 Desc2 解出的 spec（ActiveBuffSpecsForSkill），不写死 state id。
//
// 已接入的句子（原文逐字见 docs/analysis/complete_skill_repair_v2/lifecycle_text/
// CELL_LEDGER_T216_R3.csv 的 consumer 列）：
//   L-BATTLE ①「关卡开始时，自身获得 N 基础能量值」
//   L-BATTLE ②「每场战斗开始时，自身额外获得 N 能量值」（含 RANK 前缀行）
//   L-BATTLE ③「战斗开始时，推进自身行动条 P%」/「战斗开始时，自身行动条推进 P%」
//   L-BATTLE ④「战斗开始时（自身）技能冷却时间减少 N 回合」
//   L-ATTACKED ⑤「受到攻击时，推进全体己方目标行动条 P%」
//   L-ATTACKED ⑥「受到攻击时，推进自身行动条 P%」
//   L-ATTACKED ⑦「受到攻击时，若攻击者没有增益状态，则对攻击者造成〈攻击力下降〉状态，持续 N 回合」
//
// 明确**不在**本文件（保持窄 unknown，不臆造）：护盾量/防御力/速度等无基数句、
// 「以此技能可以使用的状态进入战斗」的形态语义、「战斗开始时赋予〈X〉」的 Desc2 多状态歧义、
// 攻击者增益数换算的伤害提升（缺基数口径）。

var (
	reT216BSEnergyLevel = regexp.MustCompile("关卡开始时[，,]?自身获得\\s*(\\d+)\\s*基础能量值")
	reT216BSEnergyWave  = regexp.MustCompile("(?:每场)?战斗开始时[，,]?自身额外获得\\s*(\\d+)\\s*能量值")
	reT216BSSelfPush    = regexp.MustCompile("战斗开始时[^。]{0,14}?推进自身行动条\\s*([\\d.]+)\\s*%")
	reT216BSSelfPushB   = regexp.MustCompile("战斗开始时[^。]{0,6}?自身行动条推进\\s*([\\d.]+)\\s*%")
	reT216BSCDReduce    = regexp.MustCompile("战斗开始时[^。]{0,14}?(?:技能冷却时间减少|减少技能的冷却时间)\\s*(\\d+)\\s*回合")
	reT216HitAllyPush   = regexp.MustCompile("受到攻击时[，,]推进全体己方目标行动条\\s*([\\d.]+)\\s*%")
	reT216HitSelfPush   = regexp.MustCompile("受到攻击时[，,]推进自身行动条\\s*([\\d.]+)\\s*%")
	// 原文两种写法并存：带〈〉的与不带括号的（「则对攻击者造成攻击力下降状态」），
	// 故括号只作可选字符类，不改语义。
	reT216HitAtkDown = regexp.MustCompile("受到攻击时[，,]若攻击者没有增益状态[，,]则对攻击者造成[〈「]?攻击力下降[〉」]?状态[，,]持续\\s*(\\d+)\\s*回合")
)

// t216IntOf 从原文抓一个正整数。
func t216IntOf(skillID, level int32, re *regexp.Regexp) (int32, bool) {
	return t216IntOfWithFlag(skillID, level, re, skilltext.TextDescEnabled())
}

func (e *CombatEngine) t216IntOfLocked(skillID, level int32, re *regexp.Regexp) (int32, bool) {
	return t216IntOfWithFlag(skillID, level, re, e.textDescEnabledLocked())
}

func t216IntOfWithFlag(skillID, level int32, re *regexp.Regexp, textDescEnabled bool) (int32, bool) {
	m, ok := t12MatchWithFlag(skillID, level, re, textDescEnabled)
	if !ok || len(m) < 2 {
		return 0, false
	}
	v, err := strconv.Atoi(m[1])
	if err != nil || v <= 0 {
		return 0, false
	}
	return int32(v), true
}

// t216FltOf 从原文抓一个百分比（浮点口径，供 0.5% 这类逐级小步进）。
func t216FltOf(skillID, level int32, re *regexp.Regexp) (float64, bool) {
	return t216FltOfWithFlag(skillID, level, re, skilltext.TextDescEnabled())
}

func (e *CombatEngine) t216FltOfLocked(skillID, level int32, re *regexp.Regexp) (float64, bool) {
	return t216FltOfWithFlag(skillID, level, re, e.textDescEnabledLocked())
}

func t216FltOfWithFlag(skillID, level int32, re *regexp.Regexp, textDescEnabled bool) (float64, bool) {
	m, ok := t12MatchWithFlag(skillID, level, re, textDescEnabled)
	if !ok || len(m) < 2 {
		return 0, false
	}
	f, err := strconv.ParseFloat(m[1], 64)
	if err != nil || f <= 0 || f > 1000 {
		return 0, false
	}
	return f, true
}

type t216StartStampKey struct {
	actor   string
	skillID int32
	scope   byte
	wave    int32
}

func (e *CombatEngine) t216BattleStartKey(actor *CombatFighter, skillID int32, scope byte) t216StartStampKey {
	key := t216StartStampKey{actor: e.actorKeyLocked(actor), skillID: skillID, scope: scope}
	if scope != 'b' {
		key.wave = e.Wave
	}
	return key
}

// t216BattleStartStampOnce 按施放者、技能和作用域防重。
// 'b' 是关卡级作用域，其余作用域包含当前波次。
func (e *CombatEngine) t216BattleStartStampOnce(actor *CombatFighter, skillID int32, scope byte) bool {
	if e.t216BSDone == nil {
		e.t216BSDone = make(map[t216StartStampKey]bool)
	}
	key := e.t216BattleStartKey(actor, skillID, scope)
	if e.t216BSDone[key] {
		return false
	}
	e.t216BSDone[key] = true
	return true
}

// t216BattleStartLocked L-BATTLE ①②③④：真实战斗开始入口
// （engine_passive.go applyBattleStartPassivesCore 末尾，ctor/LoadBattle/AdvanceWave 三处共用）。
func (e *CombatEngine) t216BattleStartLocked() {
	if e == nil || e.passivesDisabled {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range team {
			if f == nil || f.IsDead {
				continue
			}
			e.t216BattleStartActorLocked(f)
		}
	}
	// HOOK_B02（组02 t14）：修罗关卡开始能量 20（整场一次；换波不重置）。
	e.b02ShuraBattleStartBusLocked()
}

func (e *CombatEngine) t216BattleStartActorLocked(f *CombatFighter) {
	// t275：B5 战斗开始攻击力护盾 / B6 初始叠层（同一总线、同一幂等门；B1-B4 保持原样）。
	e.t275BattleStartActorLocked(f)
	// t311：L-BATTLE 剩余明确子句（可用/CD/状态/周期/特殊事件），同总线同幂等门。
	e.t311BattleStartActorLocked(f)
	for _, slot := range t114SortedSlots(f) {
		sk := f.Skills[slot]
		if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
			continue
		}
		// ① 关卡开始时基础能量（整场一次）：与 ArmorgirlData.cp 同源（buildSquadFighter 已按配表 cp 注入初始能量），
		// 故此处补足至目标值（f.CP < v 时置 v），不无脑 += 导致 009/185 开局翻倍；② 每场战斗开始额外能量仍保持 += v。
		// A-P0-02：若 SkillAll 已在同一入口先行发过同事件 Resource，则 t216 让位（与 skillall_events.go t216BSDone 双向互斥）。
		if v, ok := e.t216IntOfLocked(sk.OverviewID, sk.SkillLevel, reT216BSEnergyLevel); ok && f.BaseCP > 0 &&
			(e.skillFWLive == nil || !e.skillFWLive.SkillAllHasEmittedStartActionLocked(f, sk, "battle-start", 0, SkillFWOpResource)) &&
			e.t216BattleStartStampOnce(f, sk.OverviewID, 'b') {
			f.CP = min(max(f.CP, v), f.BaseCP)
		}
		// ② 每场战斗开始额外能量（每波一次）
		if v, ok := e.t216IntOfLocked(sk.OverviewID, sk.SkillLevel, reT216BSEnergyWave); ok && f.BaseCP > 0 &&
			(e.skillFWLive == nil || (!e.skillFWLive.SkillAllHasEmittedStartActionLocked(f, sk, "wave-start", e.Wave, SkillFWOpResource) &&
				!(e.Wave <= 1 && e.skillFWLive.SkillAllHasEmittedStartActionLocked(f, sk, "battle-start", 0, SkillFWOpResource)))) &&
			e.t216BattleStartStampOnce(f, sk.OverviewID, 'w') {
			f.CP = min(f.CP+v, f.BaseCP)
		}
		// ③ 战斗开始时推进自身行动条（若已被 t311 Boss 战初句式接管则不再双推）
		if _, dup := e.t12MatchLocked(sk.OverviewID, sk.SkillLevel, reT311BossPush); !dup {
			if pct, ok := e.t216FltOfLocked(sk.OverviewID, sk.SkillLevel, reT216BSSelfPush); ok {
				if e.t216BattleStartStampOnce(f, sk.OverviewID, 'w') {
					e.addProceedingLocked(f, float32(pct)/100.0)
				}
			} else if pct, ok := e.t216FltOfLocked(sk.OverviewID, sk.SkillLevel, reT216BSSelfPushB); ok {
				if e.t216BattleStartStampOnce(f, sk.OverviewID, 'w') {
					e.addProceedingLocked(f, float32(pct)/100.0)
				}
			}
		}
		// ④ 战斗开始时技能冷却减少（若已被 t311 战初减少句式或 SkillAll battle-start CD 接管则不再双减）
		if _, dup := e.t12MatchLocked(sk.OverviewID, sk.SkillLevel, reT311CDReduce); !dup &&
			(e.skillFWLive == nil || !e.skillFWLive.SkillAllOwnsInstalledEventActionLocked(f, sk, "battle-start", SkillFWOpCD)) {
			if v, ok := e.t216IntOfLocked(sk.OverviewID, sk.SkillLevel, reT216BSCDReduce); ok {
				if e.t216BattleStartStampOnce(f, sk.OverviewID, 'w') {
					for _, slot2 := range t114SortedSlots(f) {
						if s2 := f.Skills[slot2]; s2 != nil && s2.CurrentCD > 0 {
							s2.CurrentCD -= v
							if s2.CurrentCD < 0 {
								s2.CurrentCD = 0
							}
						}
					}
				}
			}
		}
	}
	// B03-G01（lane01/t2）：梅瑞 S2 战斗开始为自身挂泡影。
	e.b03MeiGrantBubbleLocked(f)
}

// t216AttackedLocked L-ATTACKED ⑤⑥⑦：真实受击总线
// （engine_skill.go 主命中段落命中之后，与 t12 族 E/D、t60 反击同一时点）。
func (e *CombatEngine) t216AttackedLocked(victim, attacker *CombatFighter, landed bool) {
	if e == nil || e.passivesDisabled || victim == nil || attacker == nil || victim.IsDead {
		return
	}
	if !landed || victim.Side == attacker.Side {
		return
	}
	for _, slot := range t114SortedSlots(victim) {
		sk := victim.Skills[slot]
		if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
			continue
		}
		// ⑤ 推进全体己方目标行动条
		// t4 双生产者：typed 冻结定义已持有该 exact 受击推条事件（带每回合 cap）时，
		// 旧 t216 消费者让位；旧消费无回合上限，二者同发会把 +100 翻倍。只读冻结定义，
		// 不按技能 ID 硬编码，也不影响未 author 该子句的技能。
		if pct, ok := e.t216FltOfLocked(sk.OverviewID, sk.SkillLevel, reT216HitAllyPush); ok {
			owned := e.skillFWLive != nil && e.skillFWLive.SkillAllOwnsT216HitAllyPushLocked(SkillFWLiveSkillKey(victim.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel), pct)
			if !owned {
				team := e.teamForSideLocked(victim.Side)
				for _, pos := range combatPositions() {
					if ally := team[pos]; ally != nil && !ally.IsDead {
						e.addProceedingLocked(ally, float32(pct)/100.0)
					}
				}
			}
		}
		// ⑥ 推进自身行动条（A-P0-05：15016668/15016669 由 skills_full_mod_part03 OnAttackedHit 独占）
		if pct, ok := e.t216FltOfLocked(sk.OverviewID, sk.SkillLevel, reT216HitSelfPush); ok {
			key := SkillFWLiveSkillKey(victim.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel)
			if sk.OverviewID != 15016668 && sk.OverviewID != 15016669 && !e.skillFWLive.ownsT216HitPushLocked(key, pct, "self") {
				e.addProceedingLocked(victim, float32(pct)/100.0)
			}
		}
		// ⑦ 攻击者无增益 → 对攻击者造成〈攻击力下降〉
		if dur, ok := e.t216IntOfLocked(sk.OverviewID, sk.SkillLevel, reT216HitAtkDown); ok {
			// 「没有增益状态」= 没有任何 Type==1（增益）状态；减益/图标载体不算增益。
			if attacker.IsDead || t216HasBuffState(attacker) {
				continue
			}
			if spec := t216AtkDownSpec(sk.OverviewID, sk.SkillLevel); spec != nil {
				spec.Duration = dur
				spec.Label = "t216:atkdown:" + itoa32(sk.OverviewID)
				spec.SourceSide = victim.Side
				spec.SourcePos = victim.Position
				e.applyBuffLocked(attacker.Side, attacker.Position, spec)
			} else {
				log.Printf("[Combat] t216 L-ATTACKED 攻击力下降载体缺失 skill=%d lv=%d", sk.OverviewID, sk.SkillLevel)
			}
		}
	}
}

// t216HasBuffState 攻击者当前是否带有任一生效中的「增益」（HERO-P2-06：校验 Duration>0||Uses>0 并纳入护盾）。
func t216HasBuffState(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil || (b.Duration <= 0 && b.Uses <= 0) {
			continue
		}
		if isShieldBuffState(b.StateID) {
			return true
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Type == 1 {
				return true
			}
		}
	}
	return false
}

// t216AtkDownSpec 从该技能 Desc2 解出 bsInfluence==101（debuff_atkdown）的 spec。
func t216AtkDownSpec(overviewID, level int32) *BuffSpec {
	mgr := config.GetConfigManager()
	for _, sp := range ActiveBuffSpecsForSkill(overviewID, level) {
		st, ok := mgr.GetBuffState(sp.StateID)
		if !ok || st == nil || st.Influence != 101 {
			continue
		}
		spec := BuffSpecFromConfig(sp.StateID, sp.Duration)
		if spec != nil {
			return spec
		}
	}
	return nil
}
