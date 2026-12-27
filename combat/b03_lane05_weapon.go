package combat

// B03-G05（lane05，t21）：四位合法专武替换技能（15007511-14 / 15007611-14 / 15007711-14 /
// 15007811-14）的**逐句真实消费者**。
//
// 全部数值/条件来自该技能该等级的精确原文（t144ExactTexts，逐级取数、不近填、不写死），
// 取不到即 fail-closed（返回 ok=false，退回"没有这条子句"）。原配置正向取证见 REPORT §8；
// 未证数学关系（随机分布/叠加上限边界）在 REPORT 单独标注，不在此处编造默认值。
//
// 与本文件配套的既有真实入口（复用，不新建平行体系）：
//   - 增益缩短：t52ShortenBuffsLocked（control_dispel.go）同族语义，本文件按「只缩短增益」收窄；
//   - 冷却延长：t113ApplyCastGaugeCooldown → skilltext.EnemyCDExtendFor → t113ExtendCooldownLocked；
//   - 护罩数值：ShieldAmountForSkill → t97 文案比值（15007712+ 的「35% 攻击力」已可解析）；
//   - 状态落子：ActiveBuffSpecsForSkill（Desc2 → representativeStateForItemShowWithHint）；
//   - 行动条：addProceedingLocked；施放收尾：engine_skill.go 的 !isExtraAction 域。

import (
	"log"
	"regexp"
	"strconv"
	"strings"

	"server/config"
	"server/skilltext"
)

const (
	// b03W05ShockState 电击（BuffstateData 50000331，buffItemShow 50999802）。
	b03W05ShockState int32 = 50000331
	// 过载充能族：++/+/基础。icon 依次 magic3/magic2/magic1_unchanging（BuffstateData 实查）。
	b03W05OverloadPP int32 = 50077230
	b03W05OverloadP  int32 = 50077231
	b03W05Overload   int32 = 50077232
	// 15007811-14 的随机友方两态：防御力上升 / 免疫（BuffstateData influence 2 / 5003）。
	b03W05DefUpItem    int32 = 50999002
	b03W05ImmunityItem int32 = 50999503
	// 15007811-14 的速度两态：速度上升（除自身外全体己方）/ 速度大幅上升（自身）。
	b03W05SpdUpItem    int32 = 50999009
	b03W05SpdUpBigItem int32 = 50999109
	// b03W05CrystalElement 苍晶属性编号（1=热熔 2=苍晶 3=电磁，element_runtime_t36 已锁）。
	b03W05CrystalElement int32 = 2
)

// b03W05OwnedSkills 本文件按原文实现的专武技能域（15007511-14 / 15007611-14 / 15007711-14 / 15007811-14）。
// t28：条文消费者一律先过归属门禁——b03W05Texts 走 t144ExactTexts（全技能域），只凭文本 regex 会把
// 别家技能的同形子句当成自己的载荷：15009014「击杀目标时，…赋予除自身外全体己方目标〈速度上升〉状态，
// 持续 1 回合」在未击杀时也被本文件当作无条件载荷授予（原版该句整段以「击杀目标时」为前置）。
var b03W05OwnedSkills = map[int32]bool{
	15007511: true, 15007512: true, 15007513: true, 15007514: true,
	15007611: true, 15007612: true, 15007613: true, 15007614: true,
	15007711: true, 15007712: true, 15007713: true, 15007714: true,
	15007811: true, 15007812: true, 15007813: true, 15007814: true,
}

var (
	reB03W05HPCost     = regexp.MustCompile("消耗\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*自身当前生命值")
	reB03W05Shorten    = regexp.MustCompile("缩短目标增益状态持续时间\\s*([0-9]+)\\s*回合")
	reB03W05PerShock   = regexp.MustCompile("目标每有\\s*([0-9]+)\\s*个电击状态，?\\s*伤害提升\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	reB03W05CrystalSpd = regexp.MustCompile("敌方每存在\\s*([0-9]+)\\s*名苍晶角色，?\\s*自身速度提升\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	reB03W05OverPush   = regexp.MustCompile("推进自身\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*行动条")
	reB03W05OverReduce = regexp.MustCompile("提供\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*减伤")
	reB03W05OverAmp    = regexp.MustCompile("自身\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*/\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*/\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*的伤害增加")
	reB03W05CDExtend   = regexp.MustCompile("延长目标全部技能冷却时间\\s*([0-9]+)\\s*回合")
	reB03W05CastShield = regexp.MustCompile("释放后赋予自身\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*攻击力的[^。]{0,24}?持续\\s*([0-9]+)\\s*回合")
	reB03W05RandAlly   = regexp.MustCompile("有\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*概率为\\s*(随机\\s*([0-9]+)\\s*名|全体)\\s*己方目标赋予〈防御力上升〉或〈免疫〉状态中的随机\\s*1\\s*种，?\\s*持续\\s*([0-9]+)\\s*回合")
)

// b03W05Texts 该技能该等级的精确原文（合法级；复用 t144ExactTextsReadOnly 缓存，避免字符串键分配）。
func b03W05Texts(ovID, level int32) []string {
	return t144ExactTextsReadOnly(ovID, level, skilltext.TextDescEnabled())
}

func b03W05Num(s string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.Join(strings.Fields(s), ""), 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// b03W05HPCostPct 「消耗 N% 自身当前生命值」（15007511-14 全等级 30%）。
func b03W05HPCostPct(ovID, level int32) (float64, bool) {
	if !b03W05OwnedSkills[ovID] {
		return 0, false
	}
	for _, text := range b03W05Texts(ovID, level) {
		if m := reB03W05HPCost.FindStringSubmatch(text); m != nil {
			if v, ok := b03W05Num(m[1]); ok && v > 0 && v <= 100 {
				return v, true
			}
			return 0, false
		}
	}
	return 0, false
}

// b03W05ShortenGainTurns 「缩短目标增益状态持续时间 N 回合」（15007512+）。
func b03W05ShortenGainTurns(ovID, level int32) (int, bool) {
	for _, text := range b03W05Texts(ovID, level) {
		if m := reB03W05Shorten.FindStringSubmatch(text); m != nil {
			if v, err := strconv.Atoi(strings.Join(strings.Fields(m[1]), "")); err == nil && v > 0 && v <= 10 {
				return v, true
			}
			return 0, false
		}
	}
	return 0, false
}

// b03W05PerShockAmp 「目标每有 N 个电击状态，伤害提升 M%」（15007614；N 全等级 1、M=1.5）。
// 返回（每 "N 个" 的小数增量, N）。计数口径与 t14 的实例化一致：每个〈电击〉实例算 1 个。
func b03W05PerShockAmp(ovID, level int32) (float64, int, bool) {
	for _, text := range b03W05Texts(ovID, level) {
		m := reB03W05PerShock.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		per, err := strconv.Atoi(strings.Join(strings.Fields(m[1]), ""))
		pct, ok := b03W05Num(m[2])
		if err != nil || per <= 0 || !ok || pct <= 0 || pct > 1000 {
			return 0, 0, false
		}
		return pct / 100.0, per, true
	}
	return 0, 0, false
}

// b03W05CrystalSpd 「自身首回合行动结束前，敌方每存在 N 名苍晶角色，自身速度提升 M%」（15007513+）。
// 返回（每名角色的小数增量, N）。
func b03W05CrystalSpd(ovID, level int32) (float64, int, bool) {
	for _, text := range b03W05Texts(ovID, level) {
		m := reB03W05CrystalSpd.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		if !strings.Contains(text, "自身首回合行动结束前") {
			return 0, 0, false
		}
		per, err := strconv.Atoi(strings.Join(strings.Fields(m[1]), ""))
		pct, ok := b03W05Num(m[2])
		if err != nil || per <= 0 || !ok || pct <= 0 || pct > 100 {
			return 0, 0, false
		}
		return pct / 100.0, per, true
	}
	return 0, 0, false
}

// b03W05OverloadSpec 过载充能链（15007711-14 被动段逐句）。
type b03W05OverloadSpec struct {
	BattleStart bool       // 「战斗开始时获得〈过载充能++〉，不可被驱散」
	ResetOnCast bool       // 「释放后获得〈过载充能++〉」（15007713/14）
	PushPct     float32    // 「推进自身 N% 行动条」（每次降级都推，原文 10%）
	ReducePct   [3]float64 // ++/+/基础 的减伤（30/20/10%）
	AmpPct      [3]float64 // ++/+/基础 的增伤（24/16/8%，仅 15007714 有）
	HasAmp      bool
}

// b03W05OverloadKit 解析过载充能链；没有该句 ⇒ ok=false。
func b03W05OverloadKit(ovID, level int32) (b03W05OverloadSpec, bool) {
	var spec b03W05OverloadSpec
	found := false
	for _, text := range b03W05Texts(ovID, level) {
		if !strings.Contains(text, "过载充能") {
			continue
		}
		found = true
		spec.BattleStart = strings.Contains(text, "战斗开始时获得〈过载充能++〉")
		spec.ResetOnCast = strings.Contains(text, "释放后获得〈过载充能++〉")
		if m := reB03W05OverPush.FindStringSubmatch(text); m != nil {
			if v, ok := b03W05Num(m[1]); ok && v > 0 && v <= 100 {
				spec.PushPct = float32(v / 100.0)
			}
		}
		if ms := reB03W05OverReduce.FindAllStringSubmatch(text, -1); len(ms) == 3 {
			for i, m := range ms {
				if v, ok := b03W05Num(m[1]); ok && v >= 0 && v <= 100 {
					spec.ReducePct[i] = v / 100.0
				}
			}
		}
		if m := reB03W05OverAmp.FindStringSubmatch(text); m != nil {
			vals := [3]float64{}
			okAll := true
			for i := 0; i < 3; i++ {
				v, ok := b03W05Num(m[i+1])
				if !ok || v < 0 || v > 1000 {
					okAll = false
					break
				}
				vals[i] = v / 100.0
			}
			if okAll {
				spec.AmpPct = vals
				spec.HasAmp = true
			}
		}
		break
	}
	return spec, found
}

// b03W05RandomAlly 「有 N% 概率为随机 M 名 / 全体己方目标赋予〈防御力上升〉或〈免疫〉状态中的
// 随机 1 种，持续 D 回合」（15007811-14）。
type b03W05RandomAllySpec struct {
	Probability int32
	Count       int // 0 = 全体
	Duration    int32
}

func b03W05RandomAlly(ovID, level int32) (b03W05RandomAllySpec, bool) {
	for _, text := range b03W05Texts(ovID, level) {
		m := reB03W05RandAlly.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		prob, ok := b03W05Num(m[1])
		durV, err := strconv.Atoi(strings.Join(strings.Fields(m[4]), ""))
		if !ok || prob <= 0 || prob > 100 || err != nil || durV <= 0 || durV > 10 {
			return b03W05RandomAllySpec{}, false
		}
		spec := b03W05RandomAllySpec{Probability: int32(prob + 0.5), Duration: int32(durV)}
		if !strings.HasPrefix(m[2], "全体") {
			n, err := strconv.Atoi(strings.Join(strings.Fields(m[3]), ""))
			if err != nil || n <= 0 {
				return b03W05RandomAllySpec{}, false
			}
			spec.Count = n
		}
		return spec, true
	}
	return b03W05RandomAllySpec{}, false
}

// b03W05SelfStateClauses 自身侧/指定作用域状态子句的持续回合（15007613/14、15007711-14、15007811-14）。
//   - 状态命中上升：15007613/14「赋予自身〈状态命中上升〉状态，持续 3 回合」；
//   - 暴击伤害上升：15007711-14「并赋予自身〈攻击力上升〉和〈暴击伤害上升〉状态，持续2回合」；
//   - 速度上升（除自身外全体己方）、速度大幅上升（自身）：15007811-14「持续 2 回合」。
type b03W05SelfStateClauses struct {
	AccDur     int32 // 状态命中上升（自身）
	CritDmgDur int32 // 暴击伤害上升（自身，15007711-14 Desc2 缺 50999004）
	SpdUpDur   int32 // 速度上升（除自身外全体己方）
	SpdBigDur  int32 // 速度大幅上升（自身）
}

var (
	reB03W05AccSelf     = regexp.MustCompile("赋予自身〈状态命中上升〉状态，?\\s*持续\\s*([0-9]+)\\s*回合")
	reB03W05CritDmgSelf = regexp.MustCompile("赋予自身〈攻击力上升〉和〈暴击伤害上升〉状态，?\\s*持续\\s*([0-9]+)\\s*回合")
	reB03W05SpdUp       = regexp.MustCompile("赋予除自身外全体己方目标〈速度上升〉状态，?\\s*持续\\s*([0-9]+)\\s*回合")
	reB03W05SpdBig      = regexp.MustCompile("赋予自身〈速度大幅上升〉状态，?\\s*持续\\s*([0-9]+)\\s*回合")
	reB03W05AtkUpTeam   = regexp.MustCompile("赋予〈攻击力上升〉状态，?\\s*持续\\s*([0-9]+)\\s*回合")
	reB03W05ShockDur    = regexp.MustCompile("〈电击〉状态，?\\s*持续\\s*([0-9]+)\\s*回合")
)

func b03W05SelfStateClauseFor(ovID, level int32) (b03W05SelfStateClauses, bool) {
	var c b03W05SelfStateClauses
	found := false
	for _, text := range b03W05Texts(ovID, level) {
		if m := reB03W05AccSelf.FindStringSubmatch(text); m != nil {
			if v, err := strconv.Atoi(strings.Join(strings.Fields(m[1]), "")); err == nil && v > 0 && v <= 10 {
				c.AccDur = int32(v)
				found = true
			}
		}
		if m := reB03W05CritDmgSelf.FindStringSubmatch(text); m != nil {
			if v, err := strconv.Atoi(strings.Join(strings.Fields(m[1]), "")); err == nil && v > 0 && v <= 10 {
				c.CritDmgDur = int32(v)
				found = true
			}
		}
		if m := reB03W05SpdUp.FindStringSubmatch(text); m != nil {
			if v, err := strconv.Atoi(strings.Join(strings.Fields(m[1]), "")); err == nil && v > 0 && v <= 10 {
				c.SpdUpDur = int32(v)
				found = true
			}
		}
		if m := reB03W05SpdBig.FindStringSubmatch(text); m != nil {
			if v, err := strconv.Atoi(strings.Join(strings.Fields(m[1]), "")); err == nil && v > 0 && v <= 10 {
				c.SpdBigDur = int32(v)
				found = true
			}
		}
	}
	return c, found
}

func b03W05ClauseDur(ovID, level int32, re *regexp.Regexp) (int32, bool) {
	for _, text := range b03W05Texts(ovID, level) {
		if m := re.FindStringSubmatch(text); m != nil {
			if v, err := strconv.Atoi(strings.Join(strings.Fields(m[1]), "")); err == nil && v > 0 && v <= 10 {
				return int32(v), true
			}
		}
	}
	return 0, false
}

// b03W05CastShieldSpec 「释放后赋予自身 N% 攻击力的〈防护罩〉状态，持续 M 回合」（15007712+）。
//
// 为什么不交给通用 Desc2 + t97：t97 的护盾文案模板对这条**未命中**（实测 basis=maxhp、盾量 0，
// 只打一条「护盾数值待取证」）。原文显式写了「N% 攻击力」，属已证数值，因此在本 lane 按原文落
// 真实盾量，施加一律走 ShieldBuffSpec + applyBuffLocked（Shield 字段、受击压顶、下发、到期重算
// 全部沿用既有管线，不新建载体）。
func b03W05CastShieldSpec(ovID, level int32) (pct float64, dur int32, ok bool) {
	for _, text := range b03W05Texts(ovID, level) {
		m := reB03W05CastShield.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		v, vok := b03W05Num(m[1])
		d, err := strconv.Atoi(strings.Join(strings.Fields(m[2]), ""))
		if !vok || v <= 0 || v > 1000 || err != nil || d <= 0 || d > 10 {
			return 0, 0, false
		}
		return v, int32(d), true
	}
	return 0, 0, false
}

func (e *CombatEngine) b03W05ApplyCastShieldLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || sk == nil || actor.IsDead {
		return
	}
	pct, dur, ok := b03W05CastShieldSpec(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return
	}
	state := buffStateShield
	if sp, ok2 := f8sSpecByItem(sk.OverviewID, sk.SkillLevel, 50999701); ok2 && sp.StateID != 0 {
		state = sp.StateID
	}
	amount := int32(float64(actor.EffectiveAtk()) * pct / 100.0)
	if amount <= 0 {
		return
	}
	if e.applyBuffLocked(actor.Side, actor.Position,
		ShieldBuffSpec(state, dur, amount, "b03w05:shield:"+itoa32(sk.OverviewID))) {
		log.Printf("[B03] 施放后护盾 ov=%d target=%s pct=%.1f%% dur=%d amount=%d",
			sk.OverviewID, actor.Name, pct, dur, amount)
	}
}

// b03W05ApplyPreCastAccLocked 在施放前赋予自身〈状态命中上升〉(50999010)，
// 使 15007613/14 本技能 85%〈电击〉掷骰可享受状态命中上升（原文「赋予自身〈状态命中上升〉状态，
// 持续 3 回合，其后…」）。由 PreCast 调用，避免在 PostCast 重复叠加。
func (e *CombatEngine) b03W05ApplyPreCastAccLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || sk == nil || actor.IsDead {
		return
	}
	if !b03W05OwnedSkills[sk.OverviewID] {
		return
	}
	cl, ok := b03W05SelfStateClauseFor(sk.OverviewID, sk.SkillLevel)
	if !ok || cl.AccDur <= 0 {
		return
	}
	want := false // 增益
	stateID, _, _ := representativeStateForItemShowWithHint(50999010, &want)
	if stateID == 0 {
		return
	}
	spec := BuffSpecFromConfig(stateID, cl.AccDur)
	if spec == nil {
		return
	}
	spec.SourceSide = actor.Side
	spec.SourcePos = actor.Position
	spec.Label = "b03w05self:" + strconv.Itoa(int(sk.OverviewID))
	if e.applyBuffLocked(actor.Side, actor.Position, spec) {
		log.Printf("[B03] 施放前状态命中上升 ov=%d target=%s item=%d state=%d dur=%d",
			sk.OverviewID, actor.Name, 50999010, stateID, cl.AccDur)
	}
}

// b03W05ApplySelfStateClausesLocked 落"自身侧"三条状态（Desc2 无法表达作用域的条目）。
// 注：状态命中上升（50999010，15007613/14）已前移到 PreCast（b03W05ApplyPreCastAccLocked），此处不再重复施加。
func (e *CombatEngine) b03W05ApplySelfStateClausesLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || sk == nil || actor.IsDead {
		return
	}
	if !b03W05OwnedSkills[sk.OverviewID] {
		return
	}
	cl, ok := b03W05SelfStateClauseFor(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return
	}
	applyOne := func(f *CombatFighter, item int32, dur int32) {
		if f == nil || f.IsDead || dur <= 0 {
			return
		}
		want := false // 增益
		stateID, _, _ := representativeStateForItemShowWithHint(item, &want)
		if stateID == 0 {
			return
		}
		spec := BuffSpecFromConfig(stateID, dur)
		if spec == nil {
			return
		}
		spec.Label = "b03w05self:" + strconv.Itoa(int(sk.OverviewID))
		if e.applyBuffLocked(f.Side, f.Position, spec) {
			log.Printf("[B03] 自身侧状态 ov=%d target=%s item=%d state=%d dur=%d",
				sk.OverviewID, f.Name, item, stateID, dur)
		}
	}
	if cl.CritDmgDur > 0 {
		applyOne(actor, 50999004, cl.CritDmgDur) // 暴击伤害上升（自身，15007711-14）
	}
	if cl.SpdBigDur > 0 {
		applyOne(actor, b03W05SpdUpBigItem, cl.SpdBigDur) // 速度大幅上升（自身）
	}
	if cl.SpdUpDur > 0 {
		for _, al := range t113LivingAllies(actor, e) {
			if al == nil || al == actor {
				continue
			}
			applyOne(al, b03W05SpdUpItem, cl.SpdUpDur) // 速度上升（除自身外全体己方）
		}
	}
}

// ---- 消费点 ----

// b03W05ShortenTargetGainsLocked 「缩短目标增益状态持续时间 N 回合」（15007512+）。
//
// 只动**增益**（BuffstateData.Type==1）且 Duration>0 的实例；减益/永久被动不缩短。
// 时点：本次伤害结算完、状态落子之前（原文语序「缩短…后，赋予目标〈眩晕〉」）。
func (e *CombatEngine) b03W05ShortenTargetGainsLocked(sk *CombatSkill, targets []*CombatFighter) {
	if e == nil || sk == nil {
		return
	}
	// F-t31-01（t32）：归属门禁，与同文件其它钩子（如 b03W05WeaponAmpLocked 的持有者域）
	// 同口径复用 t28 的 b03W05OwnedSkills（16 个 lane05 专武行）。
	//
	// 根因：本钩子挂在 engine_skill.go 每次施放的公共落点上，而「缩短目标增益状态持续时间 N 回合」
	// 这句在别家技能里是**带概率/带前置条件**的载荷；只凭 regex 命中共用文本就落子，等于用 B03
	// 专武钩子改写别家技能的战斗行为：
	//   - 15001602（蜘蛛雷 S2，I18n lv1「有 80% 的概率缩短目标增益状态持续时间 2 回合」，L3=85%、
	//     L5=90%、L7+=100%）已有 t52 消费者按原文概率结算一次
	//     （text_derived_t52.go:56 DispelSpec{Shorten:2,Probability:80-100} → control_dispel.go:970
	//     t52Roll → t52ShortenBuffsLocked）。无门禁时本钩子在同一施放里先无条件缩 2 回合 ⇒
	//     概率被旁路（掷骰不通过也照缩）+ 掷骰通过时双触发（2+2=4 回合）。
	//   - 15001605（其 evolSkill 变体，同文）/15001607/15001608/15001683 同形，t52 未覆盖
	//     ⇒ 修前被误挂成「无条件缩短」，回归为死子句（本任务**不**借机实现它们）。
	if !b03W05OwnedSkills[sk.OverviewID] {
		return
	}
	n, ok := b03W05ShortenGainTurns(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	for _, t := range targets {
		if t == nil || t.IsDead {
			continue
		}
		shortened := 0
		e.discardBuffsLocked(t, func(b *CombatBuff) bool {
			if b == nil {
				return true
			}
			if b.Duration > 0 && isDisplayableBuffState(b.StateID) {
				if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Type == 1 {
					b.Duration -= int32(n)
					shortened++
					if b.Duration <= 0 {
						return true
					}
				}
			}
			return false
		})
		if shortened > 0 {
			e.syncShieldAfterBuffLossLocked(t)
			log.Printf("[B03] 「缩短目标增益 N 回合」ov=%d target=%s 缩短=%d", sk.OverviewID, t.Name, shortened)
		}
	}
}

// b03W05ExtendTargetCDLocked 「并延长目标全部技能冷却时间 N 回合」（15007514）。
//
// 真实消费者优先复用 t113 的收尾通道（skilltext.EnemyCDExtendFor → t113ExtendCooldownLocked）；
// 若该解析器对这句不成立，则由本函数在同一时点（伤害结算后、状态落子前）用同一底层
// t113ExtendCooldownLocked 落子，避免"原文有句、代码无消费者"。两条路径互斥，不会双加。
func (e *CombatEngine) b03W05ExtendTargetCDLocked(sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult) {
	if e == nil || sk == nil || res == nil {
		return
	}
	if _, _, ok := skilltext.EnemyCDExtendFor(sk.OverviewID, sk.SkillLevel); ok {
		return // t113 收尾通道负责
	}
	n, ok := b03W05CDExtendTurns(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return
	}
	for _, t := range targets {
		if t == nil || t.IsDead {
			continue
		}
		t113ExtendCooldownLocked(e, t, n, res)
	}
}

// b03W05CDExtendTurns 解析「延长目标全部技能冷却时间 N 回合」。
func b03W05CDExtendTurns(ovID, level int32) (int32, bool) {
	for _, text := range b03W05Texts(ovID, level) {
		if m := reB03W05CDExtend.FindStringSubmatch(text); m != nil {
			v, err := strconv.Atoi(strings.Join(strings.Fields(m[1]), ""))
			if err != nil || v <= 0 || v > 10 {
				return 0, false
			}
			return int32(v), true
		}
	}
	return 0, false
}

// b03W05WeaponAmpLocked 专武子句的伤害乘区（逐目标、唯一乘区，恒 >= 1）。
//
// 覆盖：
//   - 15007611-14「自身进行追加攻击时，伤害提高 20%」——只在 t272 追加上下文内生效；
//   - 15007614「目标每有 1 个电击状态，伤害提升 1.5%」——按目标〈电击〉实例数；
//   - 15007714「攻击时若自身处于〈过载充能++/+/基础〉，自身 24%/16%/8% 伤害增加」——按自身
//     当前档位取一档（互斥，不叠加）。
func (e *CombatEngine) b03W05WeaponAmpLocked(actor *CombatFighter, sk *CombatSkill, target *CombatFighter) float64 {
	if e == nil || actor == nil || sk == nil || sk.IsPassive {
		return 1.0
	}
	amp := 1.0
	// 三句原文主语都是"自身"（自身进行追加攻击时 / 自身进行攻击时 / 攻击时若自身处于…），
	// 因此按**持有者技能表**查子句，而不是按本次施放的 sk：追加施放的实际 sk 是「银月缭乱」，
	// 用它查会把 15007611-14 的 +20% 整条漏掉。
	// 注：「自身进行追加攻击时，伤害提高 20%」已由 t103 的既有消费者实现
	// （extra_attack_1500761x_t103.go，逐级表 15007611-14），本文件**不重复实现**，
	// 否则同一乘区双触发（本 lane t21 首版就踩过：实测倍率 1.44 而非 1.20）。
	perShock, perShockN, kitAmp, hasKitAmp := b03W05OwnedAmp(actor)
	if perShock > 0 && perShockN > 0 && target != nil {
		if n := b03W05CountStateInstances(target, b03W05ShockState); n > 0 {
			amp *= 1.0 + perShock*float64(n/perShockN)
		}
	}
	if hasKitAmp {
		if tier := b03W05OverloadTier(actor); tier >= 0 {
			amp *= 1.0 + kitAmp[tier]
		}
	}
	return amp
}

// b03W05OwnedAmp 从持有者技能表里取出三条"自身"主语增伤子句（首次命中即取，不叠加同句）。
func b03W05OwnedAmp(f *CombatFighter) (perShock float64, perShockN int, kitAmp [3]float64, hasKitAmp bool) {
	if f == nil {
		return 0, 0, [3]float64{}, false
	}
	for _, sk := range f.Skills {
		if sk == nil || sk.IsPassive {
			continue
		}
		if v, n, ok := b03W05PerShockAmp(sk.OverviewID, sk.SkillLevel); ok && v > 0 && perShock == 0 {
			perShock, perShockN = v, n
		}
		if kit, ok := b03W05OverloadKit(sk.OverviewID, sk.SkillLevel); ok && kit.HasAmp && !hasKitAmp {
			kitAmp, hasKitAmp = kit.AmpPct, true
		}
	}
	return perShock, perShockN, kitAmp, hasKitAmp
}

// b03W05CountStateInstances 数目标身上某状态的实例个数（t14 起「N 个〈X〉」是多实例）。
func b03W05CountStateInstances(f *CombatFighter, stateID int32) int {
	if f == nil {
		return 0
	}
	n := 0
	for _, b := range f.Buffs {
		if b != nil && b.StateID == stateID && b.Duration != 0 {
			n++
		}
	}
	return n
}

// b03W05OverloadTier 返回过载充能档位：0=++ 1=+ 2=基础，-1=无该状态。
func b03W05OverloadTier(f *CombatFighter) int {
	if f == nil {
		return -1
	}
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		switch b.StateID {
		case b03W05OverloadPP:
			return 0
		case b03W05OverloadP:
			return 1
		case b03W05Overload:
			return 2
		}
	}
	return -1
}

// b03W05DamageTakenMulLocked 15007711-14 过载充能减伤已统一由 t114OverchargeDRMul 唯一路径结算，
// 此处返回 1.0 避免与 t114 双重叠乘减伤（30%→51%）。
func (e *CombatEngine) b03W05DamageTakenMulLocked(_ *CombatFighter) float64 {
	return 1.0
}

// b03W05OverloadKitForFighter 取持有者身上带过载充能链的技能规格（不写死技能 id）。
func b03W05OverloadKitForFighter(f *CombatFighter) (b03W05OverloadSpec, bool) {
	if f == nil {
		return b03W05OverloadSpec{}, false
	}
	for _, slot := range skillFWLiveFighterSlots(f) {
		sk := f.Skills[slot]
		if sk == nil {
			continue
		}
		if kit, ok := b03W05OverloadKit(sk.OverviewID, sk.SkillLevel); ok {
			return kit, true
		}
	}
	return b03W05OverloadSpec{}, false
}

// b03W05OverloadOnAttackedLocked 15007711-14 过载充能受击降档与 10% 推条已统一由
// t114OnAttackedLocked -> t114OverchargeLocked 唯一路径结算，此处不再重复降档与推条。
func (e *CombatEngine) b03W05OverloadOnAttackedLocked(_ *CombatFighter) {}

// b03W05BattleStartLocked 战斗开始：过载充能++（15007711-14）与苍晶角色速度快照（15007513+）。
//
// 调用方持 e.mu（applyBattleStartPassivesCore 内核）。幂等：先清本函数挂的过载充能链再重挂，
// 与 OnBattleStartPassivesLocked 的"清 supercat: 再重挂"同口径。
func (e *CombatEngine) b03W05BattleStartLocked() {
	if e == nil {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			f := team[pos]
			if f == nil || f.IsDead {
				continue
			}
			// 过载充能++：由持有技能原文「战斗开始时获得〈过载充能++〉」驱动。
			if kit, ok := b03W05OverloadKitForFighter(f); ok && kit.BattleStart {
				e.removeFighterBuffsLocked(f, "b03w05_overload_reset", func(b *CombatBuff) bool {
					return b.StateID == b03W05OverloadPP || b.StateID == b03W05OverloadP || b.StateID == b03W05Overload
				})
				if f.T114Stamps == nil {
					f.T114Stamps = map[int32]int32{}
				}
				f.T114Stamps[t114StampOver] = 3
				if spec := BuffSpecFromConfig(b03W05OverloadPP, -1); spec != nil {
					spec.Label = "b03w05overload:" + strconv.Itoa(int(b03W05OverloadPP))
					e.applyBuffLocked(f.Side, f.Position, spec)
				}
			}
			// 苍晶角色速度：敌方每存在 1 名苍晶角色，自身速度 +M%，仅到自身首回合行动结束。
			f.B03CrystalSpdPct = 0
			f.B03CrystalSpdActive = false
			for _, slot := range skillFWLiveFighterSlots(f) {
				sk := f.Skills[slot]
				if sk == nil || sk.IsPassive {
					continue
				}
				per, perN, ok := b03W05CrystalSpd(sk.OverviewID, sk.SkillLevel)
				if !ok || per <= 0 || perN <= 0 {
					continue
				}
				count := 0
				foes := e.Players
				if f.Side != SideEnemy {
					foes = e.Enemies
				}
				for _, foePos := range combatPositions() {
					if foe := foes[foePos]; foe != nil && !foe.IsDead && foe.Element == b03W05CrystalElement {
						count++
					}
				}
				if count > 0 {
					f.B03CrystalSpdPct = per * float64(count/perN)
					f.B03CrystalSpdActive = true
					log.Printf("[B03] 苍晶速度 actor=%s 敌方苍晶=%d 速度+%.2f%%（自身首回合行动结束前）",
						f.Name, count, f.B03CrystalSpdPct*100)
				}
				break
			}
		}
	}
}

// b03W05OnPostCastLocked 常规施放收尾（!isExtraAction 域）：过载充能重置 ++、随机友方两态、
// 苍晶速度到期。
func (e *CombatEngine) b03W05OnPostCastLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil || sk.IsPassive || actor.IsDead {
		return
	}
	// 1) 苍晶速度：自身首回合行动（常规施放）结束 ⇒ 失效。
	if actor.B03CrystalSpdActive {
		actor.B03CrystalSpdActive = false
		actor.B03CrystalSpdPct = 0
	}
	// 2) 过载充能：释放后重置为 ++（15007713/14）。
	if kit, ok := b03W05OverloadKit(sk.OverviewID, sk.SkillLevel); ok && kit.ResetOnCast {
		e.removeFighterBuffsLocked(actor, "b03w05_overload_cast_reset", func(b *CombatBuff) bool {
			return b.StateID == b03W05OverloadPP || b.StateID == b03W05OverloadP || b.StateID == b03W05Overload
		})
		if actor.T114Stamps == nil {
			actor.T114Stamps = map[int32]int32{}
		}
		actor.T114Stamps[t114StampOver] = 3
		if spec := BuffSpecFromConfig(b03W05OverloadPP, -1); spec != nil {
			spec.Label = "b03w05overload:" + strconv.Itoa(int(b03W05OverloadPP))
			e.applyBuffLocked(actor.Side, actor.Position, spec)
		}
	}
	// 3) 「释放后赋予自身 35% 攻击力的〈防护罩〉」（15007712+）。
	e.b03W05ApplyCastShieldLocked(actor, sk)
	// 4) 自身侧三条状态（状态命中上升 / 速度上升除自身外 / 速度大幅上升）。
	e.b03W05ApplySelfStateClausesLocked(actor, sk)
	// 4) 「随机 N 名 / 全体己方目标赋予〈防御力上升〉或〈免疫〉中的随机 1 种」（15007811-14）。
	spec, ok := b03W05RandomAlly(sk.OverviewID, sk.SkillLevel)
	if !ok || spec.Duration <= 0 {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	if spec.Probability < 100 && !e.rollActiveBuffProbabilityLocked(actor, spec.Probability, "b03w05:randally:prob", 0) {
		log.Printf("[B03] 「随机友方防御上升/免疫」概率未中 ov=%d prob=%d", sk.OverviewID, spec.Probability)
		return
	}
	allies := t113LivingAllies(actor, e)
	if len(allies) == 0 {
		return
	}
	picked := allies
	if spec.Count > 0 && spec.Count < len(allies) {
		// 随机取 N 名（不重复）。随机分布原文未给 ⇒ 均匀抽取，REPORT 标"权重未证"。
		picked = e.chooseRandomFightersLocked(allies, int32(spec.Count), "b03w05:randally:pick", "b03w05:randally")
	}
	states := b03W05RandomAllyStates()
	if len(states) == 0 {
		log.Printf("[B03] 随机友方两态在 BuffstateData 中未解析到代表行，跳过")
		return
	}
	for idx, al := range picked {
		if al == nil || al.IsDead {
			continue
		}
		stateID := states[e.rollUniformIndexLocked(al, int32(len(states)), SkillFWRollAxisTrigger, "b03w05:randally:state", "b03w05:randally", uint16(idx))]
		bufSpec := BuffSpecFromConfig(stateID, spec.Duration)
		if bufSpec == nil {
			continue
		}
		bufSpec.Label = "b03w05randally:" + strconv.Itoa(int(sk.OverviewID))
		if e.applyBuffLocked(al.Side, al.Position, bufSpec) {
			log.Printf("[B03] 随机友方两态 ov=%d target=%s state=%d dur=%d", sk.OverviewID, al.Name, stateID, spec.Duration)
		}
	}
	_ = res
}

// b03W05RandomAllyStates 随机两态的代表状态：〈防御力上升〉/〈免疫〉各取一个代表行。
// 用 representativeStateForItemShowWithHint 走既有 Desc2→state 解析，不硬编码 state id。
func b03W05RandomAllyStates() []int32 {
	want := false // 增益
	var out []int32
	for _, item := range []int32{b03W05DefUpItem, b03W05ImmunityItem} {
		if stateID, _, _ := representativeStateForItemShowWithHint(item, &want); stateID != 0 {
			out = append(out, stateID)
		}
	}
	return out
}

// b03W05FilterRandomAllySpecs 从 Desc2 规格里剔除本文件**自管**的条目，避免通用管线双触发：
//   - 15007811-14：速度上升（除自身外）、速度大幅上升（自身）、防御力上升/免疫（随机 2 名或全体、
//     二选一）——Desc2 无法表达"除自身/随机/二选一"，通用落子会变成"全体都上两种"，故剔除；
//   - 15007711-14：过载充能++ 由本文件按"战斗开始/释放后"的时点管理（Desc2 无时点概念，
//     通用落子会按"持续 1 回合"挂，语义错误）。
func b03W05FilterRandomAllySpecs(ovID, level int32, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if len(specs) == 0 || !b03W05OwnedSkills[ovID] {
		return specs
	}
	_, randomClause := b03W05RandomAlly(ovID, level)
	_, overloadClause := b03W05OverloadKit(ovID, level)
	selfClauses, selfClause := b03W05SelfStateClauseFor(ovID, level)
	_, _, castShield := b03W05CastShieldSpec(ovID, level)
	if !randomClause && !overloadClause && !selfClause {
		return specs
	}
	atkUpDur, hasAtkUpTeam := b03W05ClauseDur(ovID, level, reB03W05AtkUpTeam)
	shockDur, hasShockDur := b03W05ClauseDur(ovID, level, reB03W05ShockDur)
	out := make([]ActiveBuffSpec, 0, len(specs))
	for _, sp := range specs {
		if randomClause {
			switch sp.ItemShowID {
			case b03W05DefUpItem, b03W05ImmunityItem, b03W05SpdUpItem, b03W05SpdUpBigItem:
				continue
			case 50999001:
				// 15007811-14：〈攻击力上升〉原文为全体己方无条件 100% 持续 2 回合，
				// 过滤随机友方条目之前 parseActiveProbabilities/Durations 会被 50%/1回合串染，此处按原文还原。
				sp.Probability = 100
				if hasAtkUpTeam && atkUpDur > 0 {
					sp.Duration = atkUpDur
				}
			}
		}
		if overloadClause && (sp.StateID == b03W05OverloadPP || sp.StateID == b03W05OverloadP || sp.StateID == b03W05Overload) {
			continue
		}
		// 施放后护盾：本 lane 按原文落真实盾量（t97 模板对这句未命中），避免通用管线再挂 0 盾载体。
		if castShield && sp.ItemShowID == 50999701 {
			continue
		}
		if selfClause {
			// 503 状态命中上升（自身）/ 暴击伤害上升（自身）/ 速度上升（除自身外）/ 速度大幅上升（自身）：
			// Desc2 表达不了作用域或漏配，由 b03W05ApplySelfStateClausesLocked 按原文落。
			if selfClauses.AccDur > 0 && sp.ItemShowID == 50999010 {
				continue
			}
			if selfClauses.AccDur > 0 && hasShockDur && shockDur > 0 && sp.ItemShowID == 50999802 {
				// 15007613/14：Desc2 顺序为电击在前、状态命中上升在后，而原文「持续 3 回合」在「持续 2 回合」前，
				// 导致通用位置解析把电击时长错配成 3 回合，此处按原文〈电击〉子句校正为 2 回合。
				sp.Duration = shockDur
			}
			if selfClauses.CritDmgDur > 0 && sp.ItemShowID == 50999004 {
				continue
			}
			if selfClauses.SpdUpDur > 0 && sp.ItemShowID == b03W05SpdUpItem {
				continue
			}
			if selfClauses.SpdBigDur > 0 && sp.ItemShowID == b03W05SpdUpBigItem {
				continue
			}
		}
		out = append(out, sp)
	}
	return out
}
