package combat

import (
	"regexp"

	"server/config"
)

var (
	reT114AllyPush    = regexp.MustCompile("\u53d7\u5230\u5355\u4f53\u63f4\u52a9\u653b\u51fb.{0,32}?\u63a8\u8fdb\u81ea\u8eab\u884c\u52a8\u6761\\s*(\\d+)\\s*%?")
	reT114PerRoundLim = regexp.MustCompile("\u6bcf\u56de\u5408\u53ef\u89e6\u53d1\\s*(\\d+)\\s*\u6b21")
	reT114SelfCDDown  = regexp.MustCompile("\u4e3a\u81ea\u8eab\u51cf\u5c11\u51b7\u5374\u65f6\u95f4\\s*(\\d+)\\s*\u56de\u5408")
	reT114ChasePct    = regexp.MustCompile("\u6709\\s*(\\d+)\\s*%\\s*\u7684\u6982\u7387\u4f7f\u7528\u300c")
	reT114PostPush    = regexp.MustCompile("\u63a8\u8fdb\u81ea\u8eab\u884c\u52a8\u6761\\s*(\\d+)\\s*%?")
	reT114ShieldAtk   = regexp.MustCompile("\u8d4b\u4e88\u81ea\u8eab\\s*(\\d+)\\s*%\\s*\u653b\u51fb\u529b\u7684")
)

var t114AllyHitIDs = []int32{15010911, 15010912, 15010913, 15010914}

var t114KalmiaID int32 = 15007513

var reT114KalmiaSpd = regexp.MustCompile("苍晶.{0,24}?速度提升\\s*(\\d+)\\s*%?")

var t114DownCD03 int32 = 15021503

var t114DownCD06 int32 = 15021506

var t114DownCD07 int32 = 15021507

var t114DownCD09 int32 = 15021509

var t114Chase56 int32 = 15005604

var t114Chase56Skill int32 = 15005603

var t114Chase95 int32 = 15009502

var t114Append22 int32 = 15014302

const t114StampAllyHit int32 = 9

const t114StampDownCD int32 = 10

const t114StampAppend22 int32 = 11

const t114BurnStateID int32 = 50000351

const t114AtkUpStateID int32 = 40102124

const t114AtkBigUpStateID int32 = 40402106

func (e *CombatEngine) t114OnSpecialHitLocked(target *CombatFighter, stage int32) {
	if e == nil || target == nil || target.IsDead {
		return
	}
	if stage != 3 && stage != 4 {
		return
	}
	team := e.teamForSideLocked(target.Side)
	for _, pos := range combatPositions() {
		holder := team[pos]
		if holder == nil || holder.IsDead {
			continue
		}
		sk := t114HolderSkill(holder, t114AllyHitIDs)
		if sk == nil {
			continue
		}
		m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT114AllyPush)
		if !ok {
			continue
		}
		pct, ok := t114GroupInt(m, 1)
		if !ok || pct <= 0 || pct > 100 {
			continue
		}
		interval := int32(3)
		if l, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT114RoundLim); ok {
			if v, ok := t114GroupInt(l, 1); ok && v > 0 {
				interval = v
			}
		}
		if !t114StampOK(holder, t114StampAllyHit, interval, e.Round) {
			continue
		}
		e.addProceedingLocked(holder, float32(pct)/100.0)
		t114StampSet(holder, t114StampAllyHit, e.Round)
	}
}

func t114ApplyCounterPassiveLocked(f *CombatFighter) {
	if f == nil {
		return
	}
	f.T114CounterBonus = 0
	if sk := b26NamedCounterSkill(f); sk != nil {
		if m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT114CounterUp); ok {
			if v, ok := t114GroupInt(m, 1); ok && v > 0 && v <= 100 {
				f.T114CounterBonus = v * 100
			}
		}
	}
}

var reT114CounterUp = regexp.MustCompile("\u81ea\u8eab\u53cd\u51fb\u7387\u63d0\u5347\\s*(\\d+)\\s*%?")

// t114BattleStartLocked G3：15007711~15007714「战斗开始时获得〈过载充能++〉，
// 不可被驱散」。幂等：先清自有 t114:overcharge 标记再重挂（战斗开始核心在
// 构建/读档/换波三处调用，supercat 同口径）。Tier 记 3（++），减伤/降档/推条
// 由受击侧 t114OverchargeLocked 按原文逐级消费。
func (e *CombatEngine) t114BattleStartLocked() {
	if e == nil {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			holder := team[pos]
			if holder == nil || holder.IsDead {
				continue
			}
			// t114 15007513 黑狐北斗：首回合加速（敌方苍晶计数，见函数注释）。
			e.t114KalmiaFirstTurnLocked(holder)
			if t114HolderSkill(holder, t114OverchargeIDs) == nil {
				continue
			}
			e.removeFighterBuffsLocked(holder, "t114_overcharge_start", func(b *CombatBuff) bool {
				return b.Label == "t114:overcharge"
			})
			if holder.T114Stamps == nil {
				holder.T114Stamps = map[int32]int32{}
			}
			holder.T114Stamps[t114StampOver] = 3
			if spec := BuffSpecFromConfig(t114OverMarkPP, 0); spec != nil {
				spec.Label = "t114:overcharge"
				spec.SourceSide = holder.Side
				spec.SourcePos = holder.Position
				e.applyBuffLocked(holder.Side, holder.Position, spec)
			}
		}
	}
}

// t114KalmiaFirstTurnLocked 15007513 黑狐北斗被动：「自身首回合行动结束前，
// 敌方每存在 1 名苍晶角色，自身速度提升 3%」。苍晶 = element==2（热熔 1/苍晶 2/
// 电磁 3，见 ElementReduceInfluenceToElement）。Duration=1：持有者首回合结束
// tickFighterBuffsLocked 递减消失（ bonus 只覆盖首回合行动）。StateID 置 0：
// 纯属性增益不需要图标（supercat:51300005 同口径），不臆造 BuffstateData 行。
// charge 递减点数原文未见载体，按验收 4 列缺口（见 REMAINING_GAPS）。
func (e *CombatEngine) t114KalmiaFirstTurnLocked(holder *CombatFighter) {
	if e == nil || holder == nil || holder.IsDead {
		return
	}
	if t12SkillByOverview(holder, 15007513) == nil {
		return
	}
	// b03W05BattleStartLocked（engine_passive.go:204）已在同一开局设置 B03CrystalSpdActive/Pct，
	// 避免实机开局同时叠加两份 +3%/名苍晶增速（保留孤立调用 t114BattleStartLocked 的单测兼容）。
	if holder.B03CrystalSpdActive && holder.B03CrystalSpdPct > 0 {
		return
	}
	n := int32(0)
	foes := e.Enemies
	if holder.Side == SideEnemy {
		foes = e.Players
	}
	for _, f := range foes {
		if f != nil && !f.IsDead && f.Element == 2 {
			n++
		}
	}
	if n <= 0 {
		return
	}
	spec := &BuffSpec{
		StateID:  0,
		Duration: 1,
		Mods:     []AttrModifier{{Enum: config.BuffAttrSpdVary, Value: 30 * n}},
		Label:    "t114:kalmia15007513",
	}
	spec.SourceSide = holder.Side
	spec.SourcePos = holder.Position
	e.applyBuffLocked(holder.Side, holder.Position, spec)
}

func (e *CombatEngine) t114OnAnyDownCDLocked(dying *CombatFighter) {
	if e == nil || dying == nil || !dying.IsDead {
		return
	}
	e.eachFighterLocked(func(f *CombatFighter) {
		if f == nil || f.IsDead {
			return
		}
		if sk := t12SkillByOverview(f, t114DownCD09); sk != nil {
			e.t114DownCDOneLocked(f, sk)
			return
		}
		for _, ovID := range []int32{t114DownCD03, t114DownCD06, t114DownCD07} {
			if sk := t12SkillByOverview(f, ovID); sk != nil {
				if dying.Side != f.Side || dying == f {
					return
				}
				e.t114DownCDOneLocked(f, sk)
				return
			}
		}
	})
}

func (e *CombatEngine) t114DownCDOneLocked(f *CombatFighter, sk *CombatSkill) {
	n := int32(1)
	if m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT114SelfCDDown); ok {
		if v, ok := t114GroupInt(m, 1); ok && v > 0 {
			n = v
		}
	}
	if e == nil || e.passivesDisabled || f == nil || f.IsDead || e.fighterHasPassiveLockLocked(f) {
		return
	}
	if !t114StampOK(f, t114StampDownCD, 1, e.Round) {
		return
	}
	if sk.CurrentCD <= 0 {
		return
	}
	sk.CurrentCD -= n
	if sk.CurrentCD < 0 {
		sk.CurrentCD = 0
	}
	f.SkillListPb = BuildSkillListPb(f, e.Players, e.Enemies)
	if res := e.currentCastResultLocked(); res != nil {
		e.t47PushCDUpdateLocked(f, sk, res)
	} else if entry := buildCdlistEntry(f, sk, e.Players, e.Enemies); entry != nil {
		e.pendingExtraCooldowns = append(e.pendingExtraCooldowns, entry)
	}
	t114StampSet(f, t114StampDownCD, e.Round)
}
