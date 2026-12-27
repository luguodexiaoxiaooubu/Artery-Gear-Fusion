package combat

import (
	"math"

	"server/config"
)

// IsValidBuffEffectID 判断一个 buffeffectid 是否落在客户端可消费的合法域内：
// 0（不发）、-1..-4（伪效果）、或 BuffeffectData_Xls 里真实存在的 id。
// 任何 7xxxxxx（CombateffectData 命名空间）都会返回 false。
func IsValidBuffEffectID(id int32) bool {
	switch id {
	case 0, PseudoBuffEffectShield, PseudoBuffEffectResist,
		PseudoBuffEffectImmunity, PseudoBuffEffectReflection:
		return true
	}
	if id < 0 {
		return false
	}
	_, ok := config.GetConfigManager().GetBuffEffect(id)
	return ok
}

// isReflectionState 判断一个 BuffstateData id 是否为反伤/反射状态。
// 反射百分比本身不在 BuffstateData（逐技能参数，见 config/buff_modifier.go 注释），
// 「是否触发反射」由 bsInfluence=28/1028 决定；20001 是混合大类，只认反射标记
// （itemshow==50999028 且 bsIcon==buff_reflection，t91），减伤行 50000401 与
// 无标记同族行一律不命中。
func isReflectionState(stateID int32) bool {
	if meta, ok := cachedBuffStateMeta(config.GetConfigManager(), stateID); ok {
		return meta.isReflection
	}
	return false
}

// fighterHasSkillLock 判断战姬是否处于技能干扰封锁下：身上任一 Duration>0 的
// buff，其 BuffstateData.bsInfluence==5103 即封锁（自动选招与手动主动技共用此口径）。
// Duration<=0 视为过期，不封（t69 口径）；未知 StateID（配表查不到）不算封锁，
// 不因未知配表锁死玩家技能；config manager 为空时返回 false。
func fighterHasSkillLock(f *CombatFighter) bool {
	return fighterHasActiveInfluence(f, BuffInfluenceSkillLock, true)
}

// fighterHasChainLock 判断单位是否处于束缚下：身上任一 Duration>0 的 buff，
// 其 BuffstateData.bsInfluence==5109 即免疫一切行动条增减注入。
// Duration<=0 视为过期，不阻（t73 口径）；未知 StateID（配表查不到）跳过，
// 不因未知配表锁死行动条；config manager 为空时返回 false。
// 与 fighterHasSkillLock 同范式。
func fighterHasChainLock(f *CombatFighter) bool {
	return fighterHasActiveInfluence(f, BuffInfluenceChain, true)
}

// fighterHasOverheat 判断战姬是否处于武装过热状态。
// 仅认 Duration > 0 的存活实例；永久实例（Duration <= 0）不生效；
// state 属于 50166320/21/22 或通过 buffItemShow==50999612（反查集合）判定。
func fighterHasOverheat(f *CombatFighter) bool {
	if f == nil || len(f.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if overheatExplicitStates[b.StateID] {
			return true
		}
		if mgr != nil {
			if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok && meta.isOverheat {
				return true
			}
		}
	}
	return false
}

// requestedActiveSkillUnderLock 解析一次手动主动技请求（t68/t69）：skillID 可为
// 槽位（SkillPos）或配表 OverviewID（客户端 useIndex 两种填法，先按 OverviewID
// 匹配，未命中再按 SkillPos 匹配）。返回 (命中技能, 是否拒绝)：5103 封锁下的
// 非被动主动技（SkillPos>1）一律拒绝且调用方不得产生任何副作用；被动、普攻
// （SkillPos<=1）、未知 id、未封锁时一律放行（未知 id 返回 nil,false）。
func (e *CombatEngine) requestedActiveSkillUnderLock(f *CombatFighter, skillID int32) (*CombatSkill, bool) {
	var sk *CombatSkill
	if f != nil {
		for _, s := range f.Skills {
			if s != nil && s.OverviewID == skillID {
				sk = s
				break
			}
		}
		if sk == nil {
			for _, s := range f.Skills {
				if s != nil && s.SkillPos == skillID {
					sk = s
					break
				}
			}
		}
	}
	if sk != nil && !sk.IsPassive && ((sk.SkillPos > 1 && fighterHasSkillLock(f)) || (f != nil && f.RogueBasicOnly && isNonBasicSkill(sk))) {
		return nil, true
	}
	return sk, false
}

// targetHasReflectionBuff 判断目标是否带任意反伤/反射 buff（bsInfluence=28/1028 或 20001 反射行）。
// 遍历 target.Buffs，任一 StateID 命中反射标记即返回 true。
func (e *CombatEngine) targetHasReflectionBuff(target *CombatFighter) bool {
	_, ok := e.targetReflectionRatioPermille(target)
	return ok
}

// targetReflectionRatioPermille 返回目标身上反射状态对应的反伤比例（千分比）：
// 优先按 config.ReflectionRatioForState 解析各存活反射状态的真实 I18n/配表百分比并取最大值；
// 若仅存在无明确百分比描述的反射状态（如 buffItemShow=0），保留 300‰（ReflectionRatioPerMille）兼容兜底。
func (e *CombatEngine) targetReflectionRatioPermille(target *CombatFighter) (int32, bool) {
	pm, _, ok := e.targetReflectionSpecLocked(target)
	return pm, ok
}

// targetReflectionSpecLocked 返回目标反射状态的最大反伤比例（千分比）及其对应的最大生命上限（千分比，0=无上限）。
func (e *CombatEngine) targetReflectionSpecLocked(target *CombatFighter) (int32, int32, bool) {
	if target == nil {
		return 0, 0, false
	}
	mgr := config.GetConfigManager()
	best := int32(0)
	bestCap := int32(0)
	hasReflect := false
	hasParsed := false
	for _, b := range target.Buffs {
		if b == nil || !isReflectionState(b.StateID) {
			continue
		}
		hasReflect = true
		capPM := int32(0)
		if mgr != nil {
			if c, ok := mgr.ReflectionMaxHPCapForState(b.StateID); ok && c > 0 {
				capPM = c
			}
		} else if b.StateID == 50165210 {
			capPM = 500
		}
		if b.StateID == 150111801 {
			// Phase1B P1-10：15111803 被动反伤状态 buffItemShow=0，原文明确 20%。
			if !hasParsed || 200 > best {
				best = 200
				bestCap = capPM
				hasParsed = true
			}
			continue
		}
		if mgr != nil {
			if pm, ok := mgr.ReflectionRatioForState(b.StateID); ok && pm > 0 {
				if !hasParsed || pm > best || (pm == best && capPM > 0 && (bestCap == 0 || capPM < bestCap)) {
					best = pm
					bestCap = capPM
					hasParsed = true
				}
			}
		}
	}
	if !hasReflect {
		return 0, 0, false
	}
	if !hasParsed {
		return config.ReflectionRatioPerMille, bestCap, true
	}
	return best, bestCap, true
}

// t22/B9：DOT/HOT 状态族 Influence 常量（BuffstateData.bsInfluence 空间）。
const (
	BuffStateInfluenceCorrosion int32 = 10001
	BuffStateInfluenceElectric  int32 = 10002
	BuffStateInfluenceBurn      int32 = 10003
	BuffStateInfluenceHOT       int32 = 10004
)

func isCorrosionBuffState(stateID int32) bool {
	if stateID == buffStateCorrosion {
		return true
	}
	meta, ok := cachedBuffStateMeta(config.GetConfigManager(), stateID)
	return ok && meta.influence == BuffStateInfluenceCorrosion
}

func corrosionStackCount(f *CombatFighter) int32 {
	if f == nil || f.IsDead {
		return 0
	}
	var count int32
	for _, buff := range f.Buffs {
		if buff != nil && buff.Duration > 0 && isCorrosionBuffState(buff.StateID) {
			count++
		}
	}
	return count
}

func isElectricBuffState(stateID int32) bool {
	if stateID == buffStateElectric || stateID == rogueStateElectricInfectDot {
		return true
	}
	meta, ok := cachedBuffStateMeta(config.GetConfigManager(), stateID)
	return ok && meta.influence == BuffStateInfluenceElectric
}

func isBurnBuffState(stateID int32) bool {
	if stateID == buffStateBurn || stateID == rogueStateBurnUnchanging {
		return true
	}
	meta, ok := cachedBuffStateMeta(config.GetConfigManager(), stateID)
	return ok && meta.influence == BuffStateInfluenceBurn
}

func isHOTBuffState(stateID int32) bool {
	meta, ok := cachedBuffStateMeta(config.GetConfigManager(), stateID)
	return ok && meta.influence == BuffStateInfluenceHOT
}

func isDOTBuffState(stateID int32) bool {
	return isCorrosionBuffState(stateID) || isElectricBuffState(stateID) || isBurnBuffState(stateID)
}

func isDOTOrHOTBuffState(stateID int32) bool {
	return isDOTBuffState(stateID) || isHOTBuffState(stateID)
}

func isAutomaticDOTState(stateID int32) bool {
	return stateID == buffStateCorrosion || stateID == buffStateBurn || stateID == buffStateElectric
}

func isAttackSnapshotDOTState(stateID int32) bool {
	return isBurnBuffState(stateID) || isElectricBuffState(stateID)
}

// ---- 属性修正层 ----

// Round once in permille units. Test the saturation threshold before multiplying
// so stacked modifiers cannot overflow even when both operands exceed int32.
func roundedCombatAttr(base, scale int64) int32 {
	if base < 0 {
		base, scale = -base, -scale
	}
	if base <= 0 || scale <= 0 {
		return 1
	}
	const limit = int64(math.MaxInt32) * 1000
	if base > limit/scale {
		return math.MaxInt32
	}
	return max(1, int32((base*scale+500)/1000))
}

// EffectiveAttr 把 buff 修正叠加到基础属性上。
// 固定公式：v = (base + Σflat) * (1 + Σvary/1000)，四舍五入，最低 1。
func EffectiveAttr(base int32, buffs []*CombatBuff, flatEnum, varyEnum int32) int32 {
	flat := int64(0)
	vary := int64(0)
	for _, b := range buffs {
		if b == nil {
			continue
		}
		for _, m := range b.Mods {
			switch m.Enum {
			case flatEnum:
				flat += int64(m.Value)
			case varyEnum:
				vary += int64(m.Value)
			}
		}
	}
	return roundedCombatAttr(int64(base)+flat, 1000+vary)
}

func effectiveAttrFighter(base int32, f *CombatFighter, flatEnum, varyEnum int32) int32 {
	flat := int64(0)
	vary := int64(0)
	if f != nil {
		// t85 冰凝 1109 已由 EffectiveSpd 按 FrozenStacks 统一结算每层 -10%，此处跳过 1109 状态自带的
		// BuffAttrSpdVary(-100) 修正，避免与 FrozenStacks 叠加造成双重减速。
		skipFrozenSpdMod := varyEnum == config.BuffAttrSpdVary && t85EffectiveFrozenStacks(f) > 0
		for _, b := range f.Buffs {
			if b == nil {
				continue
			}
			skipThisBuffSpdVary := skipFrozenSpdMod && t85IsFrozenState(b.StateID)
			for _, m := range b.Mods {
				switch m.Enum {
				case flatEnum:
					flat += int64(m.Value)
				case varyEnum:
					if skipThisBuffSpdVary {
						continue
					}
					vary += int64(m.Value)
				}
			}
		}
		for _, m := range f.RankAuraMods {
			switch m.Enum {
			case flatEnum:
				flat += int64(m.Value)
			case varyEnum:
				vary += int64(m.Value)
			}
		}
		for i := range f.SkillAllDerived {
			for _, m := range f.SkillAllDerived[i].Mods {
				switch m.Enum {
				case flatEnum:
					flat += int64(m.Value)
				case varyEnum:
					vary += int64(m.Value)
				}
			}
		}
		switch varyEnum {
		case config.BuffAttrAtkVary:
			vary += int64(superCatAtkVaryPermille(f))
		case config.BuffAttrDefVary:
			vary += int64(superCatDefVaryPermille(f))
		case config.BuffAttrSpdVary:
			vary += int64(superCatSpdVaryPermille(f))
		}
	}
	return roundedCombatAttr(int64(base)+flat, 1000+vary)
}

func effectiveFlatAttrFighter(base int32, f *CombatFighter, enum int32, floor int32) int32 {
	flat := int64(0)
	if f != nil {
		for _, b := range f.Buffs {
			if b == nil {
				continue
			}
			for _, m := range b.Mods {
				if m.Enum == enum {
					flat += int64(m.Value)
				}
			}
		}
		for _, m := range f.RankAuraMods {
			if m.Enum == enum {
				flat += int64(m.Value)
			}
		}
		for i := range f.SkillAllDerived {
			for _, m := range f.SkillAllDerived[i].Mods {
				if m.Enum == enum {
					flat += int64(m.Value)
				}
			}
		}
	}
	v := int64(base) + flat
	if v < int64(floor) {
		return floor
	}
	if v > int64(^uint32(0)>>1) {
		return int32(^uint32(0) >> 1)
	}
	return int32(v)
}

// EffectiveAtk 含 buff 的攻击力。
//
// t252：浮空支援光环不再是私有字段 —— 它现在是一条真实的常驻 buff
// （BuffstateData 22000011/22000012/22000021/22000022，数值来自 ItemshowData
// 描述文案，由 BuffSpecFromConfig 解析），自然走进 EffectiveAttr 的乘区，
// 与其它增益同一条链，也就不会再出现「双计/漏计」。
func (f *CombatFighter) EffectiveAtk() int32 {
	if f == nil {
		return 1
	}
	atk := effectiveAttrFighter(f.Atk, f, config.BuffAttrAtk, config.BuffAttrAtkVary)
	// t103：赤鬼东云「内敛之鬼」—— 按自身暴击率/暴击伤害转换出的攻击加成。
	// 加成的来源与刷新时点见 combat/shinonome.go；这里只做一次乘法，
	// 与 buff 乘区串联（先算 buff 后的攻击，再乘转换比例），不参与叠加。
	// t226（15012403）：阵亡叠层走**施放伤害乘区**（engine_skill.go 的独立乘子位），
	// 不进 EffectiveAtk —— 否则会与 active 段原文倍率双乘。
	// t226（15007095/96/97）：倒下叠层「攻击力及防御力提高 5%，最多叠加 99 次」。
	// B03-G04 续接：15007002/15007011「每当场上有目标倒下，提高自身 6/6.5/7/8% 攻击力及
	// 防御力，最多叠加 5 次」与 15007095 族共用同一派生字段（层数由阵亡事件写、
	// 百分比由各自合法级原文解析进 T226DownStatPct）。百分比优先取解析值，
	// 解析缺失时回落 5%（15007095 族既定原文值），不改变旧族行为。
	if f.T226DownStatStacks > 0 {
		pct := f.T226DownStatPct
		if pct <= 0 {
			pct = 0.05
		}
		atk = boundedCombatInt32(math.Round(float64(atk) * (1.0 + pct*float64(f.T226DownStatStacks))))
		if atk < 1 {
			atk = 1
		}
	}
	if f.CritConvAtkPctMilli != 0 {
		atk = boundedCombatInt32(math.Round(float64(atk) * (1.0 + float64(f.CritConvAtkPctMilli)/100000.0)))
		if atk < 1 {
			atk = 1
		}
	}
	// t299：15001502「根据自身的能量，每 1 点能量提升自身 1% 的攻击力」——
	// 加成值由回合开始刷新写入，这里只做一次乘法，不与其他加成叠加。
	if f.T299CPAtkPctMilli != 0 {
		atk = boundedCombatInt32(math.Round(float64(atk) * (1.0 + float64(f.T299CPAtkPctMilli)/100000.0)))
		if atk < 1 {
			atk = 1
		}
	}
	// b02-lane03 组03：15002102 族「受到攻击时，增加自身 P% 攻击力，最多叠加 M 次，
	// 自身使用攻击技能后重新叠加」（skills_batch02_lane03.go）。叠层由受击时点写入、
	// 自家攻击技能后清零，与 T114AtkUpPctMilli 同一乘区口径（各乘一次，互不覆盖）。
	if f.L03AtkUpPctMilli != 0 {
		atk = boundedCombatInt32(math.Round(float64(atk) * (1.0 + float64(f.L03AtkUpPctMilli)/100000.0)))
		if atk < 1 {
			atk = 1
		}
	}
	// t114 G5b：15014302「自身攻击力提高 N%」常驻加成（与转换乘区串联，各乘一次）。
	if f.T114AtkUpPctMilli != 0 {
		atk = boundedCombatInt32(math.Round(float64(atk) * (1.0 + float64(f.T114AtkUpPctMilli)/100000.0)))
		if atk < 1 {
			atk = 1
		}
	}
	// B03-G02(lane02) L02-05：15005702「鹤之加护」按已损失生命提攻击（逐级原文，随实时血量）。
	if m := b03L02ChihayaAtkMult(f); m != 1.0 {
		atk = boundedCombatInt32(math.Round(float64(atk) * m))
		if atk < 1 {
			atk = 1
		}
	}
	// t275 / t103：15011302「任意角色行动后，增加自身 2% 攻击力，并记录叠加层数」——
	// 每层按原文百分比线性累加（逐级从原文读 2/2.5/2.5/3/3/4/5，不写死）；
	// 层数由战斗开始初始叠加与「任意角色行动后 +1」共同推进，自身攻击技能后清零。
	if s := t11302AtkScale(f); s != 1.0 {
		atk = boundedCombatInt32(math.Round(float64(atk) * s))
		if atk < 1 {
			atk = 1
		}
	}
	if s := heroBatch01PavnishBurnAtkScale(f); s != 1.0 {
		atk = boundedCombatInt32(math.Round(float64(atk) * s))
		if atk < 1 {
			atk = 1
		}
	}
	return atk
}

func superCat51300007BonusRatio(f *CombatFighter) float64 {
	if f == nil || f.SuperCatBallID != 51300007 {
		return 0
	}
	effMax := f.EffectiveMaxHP()
	if effMax <= 0 || f.HP >= effMax {
		return 0
	}
	lostPercent := (int64(effMax) - int64(f.HP)) * 100 / int64(effMax)
	if lostPercent <= 0 {
		return 0
	}
	rate, maxCap := config.GetSuperCatManager().Get51300007Bonus(f.SuperCatSkillLv)
	bonus := float64(lostPercent) * rate
	if bonus > maxCap {
		bonus = maxCap
	}
	return bonus
}

// EffectiveDef 含 buff 的防御力。
func (f *CombatFighter) EffectiveDef() int32 {
	if f == nil {
		return 1
	}
	if phase3bS02DefZeroActive(f) {
		return 0
	}
	baseDef := effectiveAttrFighter(f.Def, f, config.BuffAttrDef, config.BuffAttrDefVary)
	// 51300007: 自身每损失 1% 生命值，提升防御力及状态抵抗，最多提高 25% ~ 50%
	if bonus := superCat51300007BonusRatio(f); bonus > 0 {
		baseDef = boundedCombatInt32(float64(baseDef) * (1.0 + bonus))
	}
	// t84/F-70-6：15003202「安迪的防御力增加 N%」（被动常驻；lv1-6：10/11/12/14/16/20）。
	// 无 buff 载体（lv1Passive 50032210 无 mods），按持有者该技能等级文本解析，不写死。
	if pct, ok := t84AndyDefBonusPct(f); ok {
		baseDef = boundedCombatInt32(float64(baseDef) * (1.0 + float64(pct)/100.0))
	}
	// 15014004 L1–7: the mounted awakened passive grants permanent 30% defense.
	if skillAllPart04VeronicaDefBonus(f) {
		baseDef = boundedCombatInt32(float64(baseDef) * 1.3)
	}
	// t275：15011304「攻击力和防御力 +N%/层」的防御侧（攻击侧在 EffectiveAtk）。
	if s := t11302DefScale(f); s != 1.0 {
		baseDef = boundedCombatInt32(math.Round(float64(baseDef) * s))
		if baseDef < 1 {
			baseDef = 1
		}
	}
	// t311：15021902/905/906 能量→防御（战初与每次回合结束快照，原文 0.5% 解析）。
	if s := t311DefEnergyScale(f); s != 1.0 {
		baseDef = boundedCombatInt32(math.Round(float64(baseDef) * s))
		if baseDef < 1 {
			baseDef = 1
		}
	}
	// B03-G04 续接：t226 倒下叠层「攻击力**及防御力**」的防御侧。原文同一句同时给攻/防，
	// 因此与 EffectiveAtk 使用同一派生字段（T226DownStatStacks/Pct），只做一次乘法；
	// 旧族 15007095/96/97 的 5% 由解析值（或缺失回落 5%）覆盖，行为不变。
	if f.T226DownStatStacks > 0 {
		pct := f.T226DownStatPct
		if pct <= 0 {
			pct = 0.05
		}
		baseDef = boundedCombatInt32(math.Round(float64(baseDef) * (1.0 + pct*float64(f.T226DownStatStacks))))
		if baseDef < 1 {
			baseDef = 1
		}
	}
	return baseDef
}

// EffectiveSpd 含 buff 的速度。
func (f *CombatFighter) EffectiveSpd() int32 {
	if f == nil {
		return 1
	}
	spd := effectiveAttrFighter(f.Speed, f, config.BuffAttrSpd, config.BuffAttrSpdVary)
	// t85 冰凝 1109：每层速度 -10%，上限 5 层；仅在仍持有 1109 状态时生效，且跳过 1109 自带 BuffAttrSpdVary 防双算。
	if stacks := t85EffectiveFrozenStacks(f); stacks > 0 {
		spd = int32(math.Round(float64(spd) * (1.0 - T85FrozenSpeedPerStack*float64(stacks))))
		if spd < 1 {
			spd = 1
		}
	}
	// t311：15022202/205/206 未处于复归禁止（5007）时速度 +N%（原文 8% 解析）。
	if s := t311SpdScale(f); s != 1.0 {
		spd = int32(float64(spd) * s)
		if spd < 1 {
			spd = 1
		}
	}
	// B03-G02(lane02) L02-05：15005702 半血以下提速 60%（阈值严格小于，逐级原文）。
	if m := b03L02ChihayaSpdMult(f); m != 1.0 {
		spd = int32(float64(spd) * m)
		if spd < 1 {
			spd = 1
		}
	}
	// t103 / 15016902 第 1 句：「自身存在减益状态时，速度上升 10/15/20/25/30%」。
	// 条件是自身身上有减益/控制状态（t103HasAnyDebuff，Duration>0 才计），
	// 数值按持有者该被动技能的**当前等级**从原文取，不写死、不按家族套用。
	if pct, ok := t103DebuffSpeedPct(f); ok && t103HasAnyDebuff(f) {
		spd = int32(float64(spd) * (1.0 + pct/100.0))
		if spd < 1 {
			spd = 1
		}
	}
	// B03-G05（t21）：15007513/14「自身首回合行动结束前，敌方每存在 1 名苍晶角色，自身速度提升 3%」。
	// 值在战斗开始时按敌方苍晶人数快照（b03W05BattleStartLocked），首回合行动收尾即清。
	if f.B03CrystalSpdActive && f.B03CrystalSpdPct > 0 {
		spd = int32(float64(spd) * (1.0 + f.B03CrystalSpdPct))
		if spd < 1 {
			spd = 1
		}
	}
	// 15013802 / 15013804：持有〈七障尽破〉(50138230) 时速度下降 70%。
	// 通过 BuffSpecFromConfig 挂载时 50138230 已携带 BuffAttrSpdVary=-700；此处仅在未携带该 Mod 时兜底，避免重复乘算。
	if hero150138NeedsSpdFallback(f) {
		spd = int32(math.Round(float64(spd) * 0.30))
		if spd < 1 {
			spd = 1
		}
	}
	return spd
}

func hero150138NeedsSpdFallback(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	hasSkill := false
	for _, sk := range f.Skills {
		if sk != nil && sk.SkillLevel > 0 && (sk.OverviewID == 15013802 || sk.OverviewID == 15013804) {
			hasSkill = true
			break
		}
	}
	if !hasSkill {
		return false
	}
	has50138230 := false
	for _, b := range f.Buffs {
		if b == nil || b.StateID != 50138230 {
			continue
		}
		has50138230 = true
		for _, m := range b.Mods {
			if m.Enum == config.BuffAttrSpdVary && m.Value != 0 {
				return false
			}
		}
	}
	return has50138230
}

// EffectiveMaxHP 含 buff 的最大生命。
func (f *CombatFighter) EffectiveMaxHP() int32 {
	if f == nil {
		return 1
	}
	hp := effectiveAttrFighter(f.MaxHP, f, config.BuffAttrHP, config.BuffAttrHPVary)
	// t103 / 15009302 第 1 句：「艾卡西亚的最大生命值提高 10/10/15/15/20/20%」。
	// 该被动的四个 lvNPassive state 全是裸标记（influence/type/itemshow/addEffect 全 0），
	// 引擎原本没有任何 maxHP 实现 ⇒ 按持有者当前等级从原文取数，不写死、不按家族套用。
	if pct, ok := t103MaxHPPct(f); ok {
		hp = boundedCombatInt32(float64(hp) * (1.0 + pct/100.0))
		if hp < 1 {
			hp = 1
		}
	}
	return hp
}

// EffectiveCrit 含 buff 的暴击率（万分比，10000 = 100%，rollCrit 用 SkillFWDrawBasisPoints(10000) 判定）。
//
// 刻度约定：
//   - f.Crit 在入口边界（buildSquadFighter / NewTrialCombatEngine / NewPrologueCombatEngine / InitWave / buildSummonFighter）
//     统一将面板/配表千分比（1000 = 100%）×10 转为万分比；
//   - BuffAttrCrit（「暴击率上升N%」→ N*100；RankBuffModifierOf「crit」propVal*10）、
//     CritRatePassivePermyriad 与 superCatCritPermyriad 均为万分比，直接同刻度加和。
//
// t7 之前暴击判定直接裸读 actor.Crit，buff 的暴击修正在实战中完全不生效。
const (
	// SystemconfigData_Xls[99900103].data1 = 1000 (100% -> 10000 bp)
	MaxEffectiveCritPermyriad int32 = 10000
	// SystemconfigData_Xls[99900104].data1 = 3500 (350% -> 3500 permille)
	MaxEffectiveCritMulPermille int32 = 3500
)

func (f *CombatFighter) EffectiveCrit() int32 {
	if f == nil {
		return 0
	}
	res := effectiveFlatAttrFighter(f.Crit, f, config.BuffAttrCrit, 0)
	// 派生被动暴击率统一由 initCritPassivesLocked覆盖重算，包含15006402的
	// 暴击率一半及15106603/15106699独立25%，同一万分比刻度。
	if f.CritRatePassivePermyriad > 0 {
		res += f.CritRatePassivePermyriad
	}
	res += superCatCritPermyriad(f)
	if res > MaxEffectiveCritPermyriad {
		res = MaxEffectiveCritPermyriad
	}
	return res
}

// EffectiveCritRes 含 buff 的暴击抗性（万分比）。
//
// 数值来源：BuffstateData 22000021 的描述「暴击抗性上升50%」→
// (BuffAttrCritRes, 5000)。语义是**抵扣攻击方暴击率**，与状态抗性（BuffAttrRes）
// 完全是两回事；t252 之前词表把它错解析成状态抗性，等于光环空转。
func (f *CombatFighter) EffectiveCritRes() int32 {
	if f == nil {
		return 0
	}
	res := effectiveFlatAttrFighter(0, f, config.BuffAttrCritRes, 0)
	// t103：赤鬼东云「内敛之鬼」自带「暴击抗性提高80%」（配表无数值列，取客户端文案，
	// 见 config/shinonome.go）。与 buff 修正同一刻度（万分比）直接加和。
	if f.CritResPassivePermyriad > 0 {
		res += f.CritResPassivePermyriad
	}
	res += superCatCritResPermyriad(f)
	res += oathCritResPermyriad(f)
	return res
}

// EffectiveCritTaken 被暴击率（万分比，t46-downtime）：持有者**被攻击时攻击方**暴击率的加成。
//
// 数值来源：BuffstateData.bsInfluence=5101 家族的 buffItemShow 50999601
// 「无法行动，受到攻击时被暴击率上升100%；受到伤害时解除宕机状态」
// → config.BuffModifiersFromDescription 解析成 (BuffAttrCritTaken, 10000)。
// 与 EffectiveCrit 严格分离：这条修正绝不进持有者自己的暴击率（t46 之前方向是反的）。
// 消费点：effectiveHitCritBasisPoints 将被暴击率加入本次攻击的暴击判定。
func (f *CombatFighter) EffectiveCritTaken() int32 {
	if f == nil {
		return 0
	}
	return effectiveFlatAttrFighter(0, f, config.BuffAttrCritTaken, 0)
}

// effectiveHitCritBasisPoints combines the attacker's rate and the target's modifiers in basis points.
func effectiveHitCritBasisPoints(actor, target *CombatFighter, elementRelation int) int32 {
	chance := actor.EffectiveCrit() - target.EffectiveCritRes() + target.EffectiveCritTaken()
	if elementRelation == 1 {
		chance += ElementAdvantageCritBasisPoints
	}
	return chance
}

// EffectiveCritMul 含 buff 的暴击伤害（千分比，1500 = 1.5 倍）。
//
// 数值来源同上：「暴击伤害提高N%」→ (BuffAttrCritMul, N*10)，
// 与配表 BuffseverData 校准行 cMul propVal=100 ⇔ 描述「暴击伤害提高10%」一致。
func (f *CombatFighter) EffectiveCritMul() int32 {
	if f == nil {
		return 1000
	}
	base := effectiveFlatAttrFighter(f.CritMul, f, config.BuffAttrCritMul, 0) + t16FusionCritMulDelta(f) + b3L03DeflectCritDmgPermyriad(f)
	// B03-G04（t23）：倒下叠层的暴击伤害侧（15007012/713/714「…提高自身 6% 暴击伤害，
	// 最多叠加 N 次」）。层数与百分比都由各自原文解析，与攻/防两侧共用同一层计数。
	if f.T226DownCritDmgPct > 0 && f.T226DownStatStacks > 0 {
		base = boundedCombatInt32(math.Round(float64(base) * (1.0 + f.T226DownCritDmgPct*float64(f.T226DownStatStacks))))
	}
	if base > MaxEffectiveCritMulPermille {
		base = MaxEffectiveCritMulPermille
	}
	return base
}

// EffectiveAcc 含 buff 的状态命中（AG_ATTR 7「效果命中」，mt.lua:621）。
//
// 【语义边界 — t46 全仓核证】这是**状态命中**：只决定 debuff 是否挂到目标身上，
// 与「攻击打不打中 / 会不会被闪避」无关。客户端 966 个 Lua 里不存在攻击命中率
// 数值列（mt.lua:205 的 DODGECONFIG 是飘字贴图配置），所以不存在「基础命中率」
// 属性，也不允许据此造伤害命中掷骰。
//
// 【刻度】与 buff 修正同刻度：BuffseverData 50900071 prop=acc propVal=60 ⇔
// 「状态命中率提高6%」，config 侧已把描述换算成 (BuffAttrAcc, 60)。面板/装备
// （ItemshowEquipAttr propEnum 7，如 subAttrs value=270）给的是同一刻度的原值。
// 因此 base 与 buff 直接相加，无需二次缩放。
//
// 【t46 修复】此前 base 硬编码 0（注释称「战斗单位无面板 acc 列」），导致
// 面板/装备/套装/敌人身上的 acc 全部丢失，只剩 buff 一路有效。现在 base = f.Acc。
func (f *CombatFighter) EffectiveAcc() int32 {
	if f == nil {
		return 0
	}
	return effectiveFlatAttrFighter(f.Acc, f, config.BuffAttrAcc, 0) + T351IntrinsicAccBonus(f) + skillFull15012414BonusAccRes(f) + superCatAccPermille(f)
}

// EffectiveRes 含 buff 的状态抗性（AG_ATTR 8「效果抵抗」，mt.lua:622）。
//
// 【t46 新增】此方法此前**根本不存在** —— 全仓唯一读取 res 的地方是
// active_buffs.go 的 test-only 抵抗钩子，也就是说生产环境连"目标有多少抵抗"
// 都拿不到。这是属性通路的断层，先补齐读取口。
//
// 【仍然不做的事】本方法只回答「抵抗值是多少」，**不**回答「抵抗概率是多少」。
// 15% 绝对抵抗与 max(150, Res-Acc) 经核证在原版配表 / 客户端 Lua / 协议定义中
// 均无直接数值依据（docs/analysis/combat_states_20261109/REPORT.md:465），
// 按 evidence_missing 处理，禁止在此臆造概率公式。
func (f *CombatFighter) EffectiveRes() int32 {
	if f == nil {
		return 0
	}
	res := effectiveFlatAttrFighter(f.Res, f, config.BuffAttrRes, 0) + skillFull15012414BonusAccRes(f)
	if bonus := superCat51300007BonusRatio(f); bonus > 0 {
		// 51300007 同步提升状态抵抗（属性层为千分比刻度：25% = 250）
		res += int32(math.Round(bonus * 1000))
	}
	return res
}

// HasBuff 是否挂着某个 buff。
func (f *CombatFighter) HasBuff(stateID int32) bool {
	if f == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b != nil && b.StateID == stateID {
			return true
		}
	}
	return false
}

// IsHPLossInfluence 判断 beInfluence 是否属于掉血类（含 10001/11013/11025 三个别名）。
func IsHPLossInfluence(inf int32) bool {
	switch inf {
	case BuffInfluenceHPLoss, BuffInfluenceHPLossAlt, 10001, 11013, 11025:
		return true
	}
	return false
}

// IsHPGainInfluence 判断 beInfluence 是否属于回血类。
func IsHPGainInfluence(inf int32) bool {
	return inf == BuffInfluenceHPGain || inf == BuffInfluenceHPGainAlt
}

// IsShieldInfluence 判断 beInfluence 是否属于护盾类（5099）。
// 注意它**不走 BuffeffectData**：5099 是 BuffstateData.bsInfluence 的取值，
// 而 resolveBuffInfluence 只查 BuffeffectData.beInfluence（另一套 id 空间），
// 两者不可混用（混用会让护盾 buff 永远结算不出护盾）。
func IsShieldInfluence(inf int32) bool { return inf == BuffInfluenceShield }

// IsBuffStateInfluence 按 BuffstateData.bsInfluence 判定类别（区别于
// resolveBuffInfluence 查的 BuffeffectData.beInfluence——两套 id 空间不可混用）。
func IsBuffStateInfluence(inf int32) bool {
	switch inf {
	case BuffInfluenceInvincible, BuffInfluenceFirstAid, BuffInfluenceImmunity,
		BuffInfluenceImmortal, BuffInfluenceMark, BuffInfluenceBanIncrease,
		BuffInfluenceBanHeal:
		return true
	}
	return false
}

func IsInvincibleInfluence(inf int32) bool { return inf == BuffInfluenceInvincible }

// damageNullifiedLocked 是「这一次伤害是否整体无效」的统一判定，用于**非主链**的真实
// 伤害入口（t64 追加/反击/固定伤害漏斗、5053 分担者、反伤落回攻击者、两种 DOT）。
//
// 组成（两族都是"受伤者本人身上带的状态/立场"，与阵营无关）：
//  1. 普通无敌：BuffstateData.bsInfluence==5001（18 行零例外；Itemshow 50999501
//     「无敌／伤害无效」16 行 + 50999551「伤害无效，不能被解除」2 行）。文案没有任何
//     伤害类型排除，全库也没有"无视无敌/真实伤害"原文（「贯穿」92 处全是防御穿透），
//     故不承认破无敌例外。
//  2. 设备型支援免伤立场（t71/t250）：15500101/15500201「保护友军不会受到伤害」。
//
// 主链（engine_skill.go）不走本函数：它需要额外的 invHit 语义（伤害归零但命中仍按
// 原值上报），本函数只回答"要不要落血"。
// 推断边界：反伤与 DOT 是否属"受到伤害"无原版反证（原版服务端不可得），沿用 t71 §9.1/§9.3。
func (e *CombatEngine) damageNullifiedLocked(f *CombatFighter) bool {
	if e == nil || f == nil {
		return false
	}
	if _, inv := e.buffStateInfluenceLocked(f, IsInvincibleInfluence); inv {
		return true
	}
	if e.supportDamageImmuneLocked(f) {
		return true
	}
	// Phase1B P1-8：限次无敌（5051）在辅助伤害/DOT/反伤/分担漏斗同样生效并消费一次。
	return e.consumeLimitedInvincibleLocked(f)
}

func IsFirstAidInfluence(inf int32) bool { return inf == BuffInfluenceFirstAid }

func IsImmunityInfluence(inf int32) bool { return inf == BuffInfluenceImmunity }

func IsImmortalInfluence(inf int32) bool { return inf == BuffInfluenceImmortal }

func IsMarkInfluence(inf int32) bool { return inf == BuffInfluenceMark }

// IsBanIncreaseInfluence 判断 bsInfluence 是否属于「无法添加新的增益状态」族。
// t17：5105（71 行）与 5114（4 行：50222310-50222312、50999033）Itemshow 文案逐字相同
// （50999605「无法添加新的增益状态」），同族合并判定；施加门（buff_apply.go）不区分来源。
func IsBanIncreaseInfluence(inf int32) bool {
	return inf == BuffInfluenceBanIncrease || inf == BuffInfluenceBanNewBuff
}

func IsBanHealInfluence(inf int32) bool { return inf == BuffInfluenceBanHeal }

// IsGuaranteedDodgeInfluence 判断 bsInfluence 是否属于必定闪避（5052/5054，t117）。
func IsGuaranteedDodgeInfluence(inf int32) bool {
	return inf == BuffInfluenceGuaranteedDodge52 || inf == BuffInfluenceGuaranteedDodge54
}

// ---- t17：B 档机制族（BuffstateData.bsInfluence 空间）----
//
// 行数与文案均为 BuffstateData_Xls 全表只读复算 + ItemshowData_Xls_1 直读
// （工具 scratch/t17/scan_t17.py，结果 docs/analysis/buff_numeric_restoration_20261111/
// t17_mechanics_rows.json）。
const (
	// BuffInfluenceElementReduceFire 20：热熔减伤（2 行 50185320/50185420，bsIcon=buff_e1def）。
	BuffInfluenceElementReduceFire int32 = 20
	// BuffInfluenceElementReduceCrystal 21：苍晶减伤（2 行 50185321/50185421，buff_e2def）。
	BuffInfluenceElementReduceCrystal int32 = 21
	// BuffInfluenceElementReduceThunder 22：电磁减伤（2 行 50185322/50185422，buff_e3def）。
	BuffInfluenceElementReduceThunder int32 = 22
	// BuffInfluenceTauntAreaAll 5010：全体挑衅（1 行 50999035）。
	BuffInfluenceTauntAreaAll int32 = 5010
	// BuffInfluenceTauntAreaGroup 5061：全体挑衅（7 行：40300002/50127330/50190440/50416211…）。
	BuffInfluenceTauntAreaGroup int32 = 5061
	// BuffInfluenceGuard 5060：援护（1 行 50032220，buffItemShow=50999507）。
	BuffInfluenceGuard int32 = 5060
	// BuffInfluenceActionBarFreeze 5112：行动条无法自然增加（1 行 50999030）。
	BuffInfluenceActionBarFreeze int32 = 5112
	// BuffInfluenceBanNewBuff 5114：无法添加新的增益状态（4 行，见 IsBanIncreaseInfluence）。
	BuffInfluenceBanNewBuff int32 = 5114
	// BuffInfluenceVoidExtraTurn 5116：无效追加回合（1 行 50412210）。
	BuffInfluenceVoidExtraTurn int32 = 5116

	// BuffItemShowDefPierce 20001 混合大类里「所有攻击无视目标20%的防御」子域
	// 的 buffItemShow（20 行，bsIcon=buff_piercing / buff_piercing_unchanging）。
	BuffItemShowDefPierce int32 = 50999509
	// BuffItemShowForcedAttack 「强制使用基本技能攻击该状态的添加者」展示载体：
	// 5107 挑衅族与 0/5108 空间的 50999011/50999012 共用它。
	BuffItemShowForcedAttack int32 = 50999607
	// BuffElementReducePermille 属性减伤 15%：20/21/22 六行 Itemshow 文案逐字
	// 「受到<属性>属性战姬的攻击时，减少15%伤害」。
	BuffElementReducePermille int32 = 150
	// BuffDefPiercePermille 50999509 文案逐字「无视目标20%的防御」。
	BuffDefPiercePermille int32 = 200
)

// IsElementReduceInfluence 判断是否为属性减伤族（20/21/22）。
func IsElementReduceInfluence(inf int32) bool {
	switch inf {
	case BuffInfluenceElementReduceFire, BuffInfluenceElementReduceCrystal, BuffInfluenceElementReduceThunder:
		return true
	}
	return false
}

// ElementReduceInfluenceToElement 把属性减伤 influence 映射到 ArmorgirlData/EnemyData
// 的 element 编号。真源：ConditionData_Xls 的 AgElement 条件 —— params={1,..}
// 「队伍中包含N名热熔核心战姬」、{2,..} 苍晶、{3,..} 电磁；与 bsIcon
// buff_e1def/e2def/e3def 一一对应（六行全部核对）。
func ElementReduceInfluenceToElement(inf int32) (int32, bool) {
	switch inf {
	case BuffInfluenceElementReduceFire:
		return 1, true
	case BuffInfluenceElementReduceCrystal:
		return 2, true
	case BuffInfluenceElementReduceThunder:
		return 3, true
	}
	return 0, false
}

// IsTauntFamilyInfluence 判断是否为「强制攻击施加者」族：5107 单挑 + 5010/5061 全体。
// 三者 Itemshow 文案同为「使全体敌方目标只能攻击自己」/「该状态的添加者」。
func IsTauntFamilyInfluence(inf int32) bool {
	switch inf {
	case BuffInfluenceTaunt, BuffInfluenceTauntAreaAll, BuffInfluenceTauntAreaGroup:
		return true
	}
	return false
}

// IsGuardInfluence 判断是否为「援护指定目标」族：5053（5 行）+ 5060（1 行），
// 六行 buffItemShow 同为 50999507。
func IsGuardInfluence(inf int32) bool { return inf == 5053 || inf == BuffInfluenceGuard }

// IsActionBarFreezeInfluence 5112：行动条无法自然增加。
func IsActionBarFreezeInfluence(inf int32) bool { return inf == BuffInfluenceActionBarFreeze }

// IsVoidExtraTurnInfluence 5115 禁制结界（禁自身）与 5116 绝对秩序（禁敌方）。
// 具体极性分流：5115 仅阻持状态者自身（FighterForbidsExtraTurn），
// 5116（I18nData_Xls.lua:11919「无效敌方获得的追加回合效果」）仅阻对侧单位（OpponentVoidsExtraTurnLocked）。
func IsVoidExtraTurnInfluence(inf int32) bool {
	return inf == BuffInfluenceForbidExtraTurn || inf == BuffInfluenceVoidExtraTurn
}

// IsOpponentVoidExtraTurnInfluence 5116〈绝对秩序〉：自身持有时使敌方无法获得追加回合。
func IsOpponentVoidExtraTurnInfluence(inf int32) bool {
	return inf == BuffInfluenceVoidExtraTurn
}

// fighterHasActionBarFreeze 判断单位是否处于「行动条无法自然增加」状态（t17/5112）。
// 只认 Duration>0 的实例；未知配表行跳过（不因未知状态改变行动顺序）。
func fighterHasActionBarFreeze(f *CombatFighter) bool {
	return fighterHasActiveInfluence(f, BuffInfluenceActionBarFreeze, false)
}

// applyElementDamageReduceLocked 结算属性减伤（t17）：目标身上每个 Duration>0 的
// 20/21/22 状态，若其属性与攻击者 Element 相同，伤害 ×(1000-150)/1000 逐次相乘
// （文案「能够与效果提供的伤害降低同时生效，逐次计算」）；每步最低 1 点。
// 攻击者为 nil / Element<=0 / 配表缺行时不做任何缩减（不猜属性）。
func (e *CombatEngine) applyElementDamageReduceLocked(attacker, target *CombatFighter, dmg int32) int32 {
	if dmg <= 0 || attacker == nil || target == nil || attacker.Element <= 0 || len(target.Buffs) == 0 {
		return dmg
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return dmg
	}
	for _, b := range target.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		meta, ok := cachedBuffStateMeta(mgr, b.StateID)
		if !ok {
			continue
		}
		elem, ok := ElementReduceInfluenceToElement(meta.influence)
		if !ok || elem != attacker.Element {
			continue
		}
		dmg = int32(float64(dmg) * float64(1000-BuffElementReducePermille) / 1000.0)
		if dmg < 1 {
			dmg = 1
		}
	}
	return dmg
}

// buffDefPierceLocked 结算 20001 子域 50999509「所有攻击无视目标20%的防御」（t17）：
// 攻击者身上任一 Duration>0、influence==20001 且 buffItemShow==50999509 的状态使目标
// eDef 缩 20%（只缩防御项，与 1002/1218 贯穿同口径）；多行不叠加、不硬编码全局效果。
// 已被 exclusiveWeaponPiercedDef 消费的 40102144（贯穿模块）以及由 15011303/11-14 原生消费的
// 50113311 在此跳过，防止 computeHitEffectiveDefLocked 双重穿防（0.8*0.8=0.64）。
func (e *CombatEngine) buffDefPierceLocked(attacker *CombatFighter, eDef int32) int32 {
	if attacker == nil || eDef <= 0 || len(attacker.Buffs) == 0 {
		return eDef
	}
	native11303 := t11303PiercePctFor(attacker) > 0
	mgr := config.GetConfigManager()
	if mgr == nil {
		return eDef
	}
	for _, b := range attacker.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if b.StateID == pierceModuleStateID {
			continue
		}
		if native11303 && b.StateID == t11303PierceModuleState {
			continue
		}
		meta, ok := cachedBuffStateMeta(mgr, b.StateID)
		if !ok {
			continue
		}
		if meta.influence == buffInfluenceMixed20001 && meta.itemShow == BuffItemShowDefPierce {
			return eDef * (1000 - BuffDefPiercePermille) / 1000
		}
	}
	return eDef
}

func (e *CombatEngine) guardShareCandidateRateLocked(target *CombatFighter) float64 {
	if e == nil || target == nil || len(target.Buffs) == 0 {
		return 0
	}
	for _, b := range target.Buffs {
		if b == nil || !t85IsProtectState(b.StateID) {
			continue
		}
		protector := e.fighterLocked(b.SourceSide, b.SourcePos)
		if protector != nil && protector != target && !protector.IsDead {
			return T85ProtectShareRate
		}
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	for _, b := range target.Buffs {
		if b == nil {
			continue
		}
		if b.Duration <= 0 && b.Label != t84ProtectOnceLabel {
			continue
		}
		meta, ok := cachedBuffStateMeta(mgr, b.StateID)
		if !ok || meta.influence != BuffInfluenceGuard {
			continue
		}
		protector := e.fighterLocked(b.SourceSide, b.SourcePos)
		if protector != nil && protector != target && !protector.IsDead {
			return T85ProtectShareRate
		}
	}
	return 0
}

// guardShareDamageLocked 结算「援护指定目标」族（t17：5053 五行 + 5060 一行，
// buffItemShow 同为 50999507）的伤害分担：受击者身上任一援护状态由其施加者
// 承担 20%（T85ProtectShareRate，t85 口径），只分担一次、不递归。
// 承担者不存在/已死/与受击者同一人时跳过该条，继续看下一条。
// t91/F-70-6：带 t84ProtectOnceLabel 的单次实例不受 Duration>0 门限约束
// （仅限带标实例；无标实例的既有门限不变）且在分担后按标移除。
func (e *CombatEngine) guardShareDamageLocked(target *CombatFighter, dmg int32) int32 {
	if e == nil || target == nil || dmg <= 0 || len(target.Buffs) == 0 {
		return dmg
	}
	// 5053 的既有实现（t85）保持原样，避免与既有 20% 口径漂移；已分担则不再重复走 5060。
	before := dmg
	dmg = e.t85ShareDamageLocked(target, dmg)
	if dmg < before || dmg <= 0 {
		return dmg
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return dmg
	}
	for i, b := range target.Buffs {
		if b == nil {
			continue
		}
		if b.Duration <= 0 && b.Label != t84ProtectOnceLabel {
			continue
		}
		meta, ok := cachedBuffStateMeta(mgr, b.StateID)
		if !ok || meta.influence != BuffInfluenceGuard {
			continue
		}
		protector := e.fighterLocked(b.SourceSide, b.SourcePos)
		if protector == nil || protector == target || protector.IsDead {
			continue
		}
		share := int32(float64(dmg) * T85ProtectShareRate)
		if share < 1 {
			share = 1
		}
		if share > dmg {
			share = dmg
		}
		// #25（B6-T1 Option A）：5060 的单体分担 echo 同样记录 OriginPos=原受击位
		// （表现层字段，20% 数值与既路径完全一致）。
		e.t85ApplyProtectorDamageWithOriginLocked(protector, share, target.Position)
		if b.Label == t84ProtectOnceLabel {
			e.t84ConsumeProtectOnceLocked(target, i)
		}
		return dmg - share
	}
	return dmg
}

// isDamageReductionState 判断一个 BuffstateData id 是否为受伤减轻状态（t98）：
// 只认 buffItemShow==50999511（buff_dmgreduction 族）；20001 族反射行与 28 族
// 反射行 itemshow 均为 50999028，被天然排除；未知行（配表缺失）返回 false。
func isDamageReductionState(stateID int32) bool {
	meta, ok := cachedBuffStateMeta(config.GetConfigManager(), stateID)
	return ok && meta.isDamageReduction
}

// targetHasDamageReductionBuff 判断目标身上是否存在受伤减轻 buff（t98）。
// 遍历目标 Buffs，任一 StateID 命中减伤族即返回 true；nil 单位/nil 条目/
// 未知配表行一律跳过（不因未知配表改变伤害）。
func (e *CombatEngine) targetHasDamageReductionBuff(f *CombatFighter) bool {
	return fighterHasDamageReductionBuff(f)
}

// fighterHasDamageReductionBuff 是无锁版本，供 DOT/HOT 结算（不经引擎上下文）
// 复用同一判据（t26）：判据本身只读 f.Buffs 与配表，不依赖引擎锁。
func fighterHasDamageReductionBuff(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if isDamageReductionState(b.StateID) {
			return true
		}
	}
	return false
}

// consumeDamageReductionChargeLocked 消费一个「次数型」受伤减轻状态（Uses>0）。
//
// t29 依据：15012903 族原文「赋予〈受伤减轻〉状态 1 次」——次数才是有效期，不是回合。
// 只动 Uses>0 的实例：扣 1 次，扣到 0 移除该实例；Uses==0（按回合的受伤减轻，族内其他行）
// 保持既有行为，本函数不碰。多个次数型实例时只消费最先命中的一个（与
// consumeGuaranteedDodgeLocked 同口径：不叠乘、按实例逐个消费）。
// 调用方必须持有 e.mu。
func (e *CombatEngine) consumeDamageReductionChargeLocked(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil || b.Uses <= 0 || !isDamageReductionState(b.StateID) {
			continue
		}
		b.Uses--
		if b.Uses <= 0 {
			targetBuff := b
			e.removeFighterBuffsLocked(f, "consume_damage_reduction", func(cur *CombatBuff) bool {
				return cur == targetBuff
			})
		}
		return true
	}
	return false
}

// buffStateInfluenceLocked 取单位身上命中的第一个满足 match 的 BuffstateData.bsInfluence。
// 返回 (influence, true) 表示单位当前持有该类别的 buff 状态；否则 (0, false)。
// 调用方必须持有 e.mu。
func (e *CombatEngine) buffStateInfluenceLocked(f *CombatFighter, match func(int32) bool) (int32, bool) {
	if f == nil || len(f.Buffs) == 0 {
		return 0, false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		// t38 兼容：夹具直接传入 bsInfluence（如 5106 禁疗 / 5004 不屈 / 5109 束缚 / 5102 眩晕）
		if match(b.StateID) {
			return b.StateID, true
		}
		if mgr != nil {
			// B1：先按真实 BuffstateData 主键精确判定；只有该 ID 不在 BuffstateData 中时，
			// 才兼容夹具直接传入 itemshow（如 50999602）。避免真实状态行 50016310（bsInfluence=20001）
			// 被同号 buffItemShow 的 50999021（bsInfluence=5002 急救）误匹配导致无限自救。
			if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok {
				if match(meta.influence) {
					return meta.influence, true
				}
				continue
			}
			// 兼容夹具直接传入 itemshow（如 50999602）
			if ids := cachedBuffStateIDsForItemShow(mgr, b.StateID); len(ids) > 0 {
				for _, id := range ids {
					if meta0, ok0 := cachedBuffStateMeta(mgr, id); ok0 {
						if match(meta0.influence) {
							return meta0.influence, true
						}
					}
				}
			}
		}
	}
	return 0, false
}

// guaranteedDodgeIndexLocked 取目标身上第一个必定闪避实例在 Buffs 中的下标，
// 无则返回 -1。识别只看 bsInfluence==5052/5054（t117），不看 buffItemShow。
// 调用方必须持有 e.mu。
func (e *CombatEngine) guaranteedDodgeIndexLocked(f *CombatFighter) int32 {
	if f == nil || len(f.Buffs) == 0 {
		return -1
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return -1
	}
	for i, b := range f.Buffs {
		if b == nil {
			continue
		}
		if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok && IsGuaranteedDodgeInfluence(meta.influence) {
			return int32(i)
		}
	}
	return -1
}

// consumeGuaranteedDodgeLocked 消费目标身上的一个必定闪避实例（只移除一个，
// 其余 buff 原样保留）；消费成功返回 true，无实例返回 false。
// 调用方必须持有 e.mu。
func (e *CombatEngine) consumeGuaranteedDodgeLocked(f *CombatFighter) bool {
	idx := e.guaranteedDodgeIndexLocked(f)
	if f == nil || idx < 0 || int(idx) >= len(f.Buffs) {
		return false
	}
	targetBuff := f.Buffs[idx]
	e.removeFighterBuffsLocked(f, "consume_guaranteed_dodge", func(cur *CombatBuff) bool {
		return cur == targetBuff
	})
	return true
}

// resolveBuffInfluence 取一个 buff 状态的 beInfluence（BuffeffectData 缺行返回 false）。
//
// 【为什么只看 EffectID 不看 SustainEffectID】EffectID 与 Buffeffectid 同空间
// （IsValidBuffEffectID 已守卫），SustainEffectID 是 CombateffectData 的 7xxxxxx，
// 查 BuffeffectData 必然落空。旧实现在这里混用过一次，见 buff.go:135-141 的勘误。
func resolveBuffInfluence(spec *BuffSpec) (int32, bool) {
	if spec == nil || spec.EffectID <= 0 {
		return 0, false
	}
	def, ok := config.GetConfigManager().GetBuffEffect(spec.EffectID)
	if !ok {
		return 0, false
	}
	return def.Influence, true
}

// ---- t35：共感领域（15005103）反噬 ----
//
// 配表事实（只读核对 2026-11-11）：
//   - BuffstateData 里 buffItemShow==50999613 共 8 行：50051310/11/12/13、50176210/11/12、
//     150901415，全部 bsInfluence=5108、bsIcon=debuff_empathy；
//   - 同为 influence 5108 的还有 50999012（buffItemShow=50999607 / buff_spider），属
//     「强制攻击空间共享」，由 taunt.go isForcedAttackState 消费 ⇒ 本机制必须按
//     buffItemShow 识别，不能按 influence 5108 识别（否则会把空间共享当成共感）；
//   - 文案（t46 已定版，**权威来源 = I18n 表**）：
//     work/device_lua_all/I18nData_Xls.lua:11971
//     Itemshow_description_50999613 =「除自身外的友方目标受到伤害时，自身受到无视防御的额外伤害」
//     （:11973 Itemshow_description_50999663 同文 +「，不能被解除」）。
//     ⚠ 来源差异（勿删，供后人核对）：两份 ItemshowData 导出
//     （server/data/config/ItemshowData_Xls_1.json:50999613.description、
//     client_dump/configs/ItemshowData_Xls_1.json:50999613.description）以及
//     work/device_lua_all/ItemshowData_Xls_1.lua:203/204 都是**旧副本**，写「包括自身在内」；
//     I18nData_Xls.lua 才是 UI 实际读取的权威文案（旧执行上下文的成员只在 I18nData_Xls_*.lua
//     里检索，漏掉了无后缀的 I18nData_Xls.lua，故一度以为键位不存在）。
//     现行**行为**（t35 起「自身受伤不触发」）与权威文案「除自身外」一致，本次只更正注释，不改行为。
//
// 比例：用户 2026-11-11 明确「按照 40% 来设计」＝**产品决策**，不是配表数值，
// 也不声称官方文本/E7 证实。除比例外，下列口径均为实现选择（见 EMPATHY_IMPLEMENTATION.md §4）。
const (
	// BuffItemShowEmpathy 是共感领域的 itemshow（8 行载体共用）。
	BuffItemShowEmpathy int32 = 50999613
	// BuffInfluenceEmpathy 是共感领域的 bsInfluence（与 50999012 空间共享同值）。
	BuffInfluenceEmpathy int32 = 5108
	// EmpathyReflectPermille 反噬比例：友方破盾后扣血基数 D（含致死溢出）的 40%（用户指定，千分比）。
	EmpathyReflectPermille int32 = 400
)

// fighterHasEmpathyBuff 判断单位是否持有「共感领域」状态。
// 按 buffItemShow 识别（不硬编码单个 stateID），并兼容 t38 夹具直接传 itemshow 的写法。
func fighterHasEmpathyBuff(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if b.StateID == BuffItemShowEmpathy {
			return true
		}
		if mgr == nil {
			continue
		}
		if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok && meta.itemShow == BuffItemShowEmpathy {
			return true
		}
		// 夹具可能直接塞 itemshow：解析它对应的 state 行再判 itemshow。
		if ids := cachedBuffStateIDsForItemShow(mgr, b.StateID); len(ids) > 0 {
			for _, id := range ids {
				if meta, ok := cachedBuffStateMeta(mgr, id); ok && meta.itemShow == BuffItemShowEmpathy {
					return true
				}
			}
		}
	}
	return false
}

// empathyAmount 计算反噬数值：友方破盾后扣血基数 D（含致死溢出）× 40%，向下取整；D>0 时最低 1。
// 取整规则固定为 floor（整数运算 dealt*400/1000），测试钉死。
func empathyAmount(dealt int32) int32 {
	if dealt <= 0 {
		return 0
	}
	amt := int32(int64(dealt) * int64(EmpathyReflectPermille) / 1000)
	if amt < 1 {
		amt = 1
	}
	return amt
}

// applyEmpathyReflectLocked 结算共感反噬（t35）。调用方必须持有 e.mu，且处于主动技能
// 受击结算内（治疗技不调用）。
//
// 顺序（测试钉死，条文见 EMPATHY_IMPLEMENTATION.md §4）：
//  1. D = 受击友方的破盾后扣血基数（护盾吸收已剔除、含致死前溢出）；D<=0 直接返回；
//  2. 自身持有共感不触发（自身受伤不触发）；
//  3. 同阵营其他存活持有者各结算一次（多持有者都吃，互不递归、不叠加到同一持有者）；
//  4. 数值 = D×40%（floor，最低 1）；**不吃防御**（文案「无视防御」），不暴击、不参与属性克制；
//  5. 免疫：持有者无敌（5001）时本次反噬不造成伤害、不下发 hit（与「伤害无效」同口径）；
//  6. 减伤：持有者带受伤减轻（50999511）时仍乘 0.8（文案只写「无视防御」，无「无视减伤」证据）；
//  7. 护盾：先扣盾、破盾余量进 HP（与反伤同口径），hit 上报总额；
//  8. 致死：与主伤害同构（计数/不屈/急救/死亡名单），反噬本身不再触发共感（无递归）。
func (e *CombatEngine) applyEmpathyReflectLocked(res *SkillExecutionResult, damaged *CombatFighter, dealt int32) {
	if res == nil || damaged == nil || dealt <= 0 {
		return
	}
	// 自身受伤不触发。
	if fighterHasEmpathyBuff(damaged) {
		return
	}
	pool := e.Players
	if damaged.Side == SideEnemy {
		pool = e.Enemies
	}
	if len(pool) == 0 {
		return
	}
	var posBuf [16]int32
	positions := posBuf[:0]
	if len(pool) > len(posBuf) {
		positions = make([]int32, 0, len(pool))
	}
	for pos := range pool {
		positions = append(positions, pos)
	}
	for i := 1; i < len(positions); i++ {
		v := positions[i]
		j := i
		for j > 0 && positions[j-1] > v {
			positions[j] = positions[j-1]
			j--
		}
		positions[j] = v
	}
	for _, pos := range positions {
		holder := pool[pos]
		if holder == nil || holder.IsDead || holder == damaged {
			continue
		}
		if !fighterHasEmpathyBuff(holder) {
			continue
		}
		amt := empathyAmount(dealt)
		if amt <= 0 {
			continue
		}
		// 免疫：无敌 / 次数无敌(5051) → 本次反噬无效，不下发 hit。
		// t71：设备型支援免伤立场同判（共感反噬也是真实伤害）。
		if e.damageNullifiedLocked(holder) || e.supportDamageImmuneLocked(holder) {
			continue
		}
		// 减伤：50999511 仍生效（无「无视减伤」证据）。
		if e.targetHasDamageReductionBuff(holder) {
			amt = int32(float64(amt) * 800.0 / 1000.0)
			if amt < 1 {
				amt = 1
			}
		}
		total := amt
		hpBefore := holder.HP
		_, amt = e.absorbShieldLocked(holder, amt, "empathy")
		holder.HP = settleDamage(holder.HP, amt).After
		holderDead := false
		if holder.HP == 0 && !holder.IsDead {
			holder.IsDead = true
			// t12：共感反噬死亡点收敛到唯一实现（kill_count_t12.go）；未进入本分支即 !IsDead。
			counted := e.registerKillLocked(holder, true)
			holderDead = e.finishDeathLocked(holder, true, counted)
		}
		if hpBefore-holder.HP > 0 {
			e.removeDowntimeOnDamageLocked(holder)
		}
		// 上报：dmgtype=6（与反伤同属「非主链额外伤害」，客户端按既有分支显示）。
		res.TargetHits = append(res.TargetHits, TargetHit{
			PosIndex:    holder.Position,
			DmgType:     6,
			DamageValue: total,
			FinalHp:     holder.HP,
			FinalShield: holder.Shield,
			SegCount:    1,
			SegValues:   []int32{total},
			MainTarget:  false,
			Side:        holder.Side,
			IsDead:      holder.IsDead,
		})
		e.ensureDamageTelLocked().RecordDamage(damaged, holder, creditedHit(total-amt, hpBefore, amt))
		damageTrace{
			Engine: e, Source: "empathy", Actor: damaged, Target: holder, DmgType: 6,
			Raw: total, HpBefore: hpBefore, HpAfter: holder.HP,
		}.emit()
		if holderDead {
			e.ensureDamageTelLocked().UpdateDead(holder, true)
			dup := false
			for _, d := range res.DeadUnits {
				if d.Side == holder.Side && d.Pos == holder.Position {
					dup = true
					break
				}
			}
			if !dup {
				res.DeadUnits = append(res.DeadUnits, DeadUnit{Side: holder.Side, Pos: holder.Position})
			}
		}
	}
}

// ---- t41：效果判定顺序与「最终效果命中率 ≤ 87%」 ----
//
// 原文（work/device_lua_all/HelpData_Xls.lua:18，记录 id=104002 「效果判定」，desc1..desc6）：
//
//	desc1「无论是AG还是傀儡，当攻击技能有额外的对敌负面效果时，大部分都需要按照以下几率判定效果是否生效。」
//	desc2「1.攻击类技能首先会判定该次技能是否被敌方偏斜，若该次攻击触发偏斜，则技能附加效果不会生效。」
//	desc3「2.在描述效果当中有效果发动几率的技能，需要先按照发动几率来判定是否生效……」（← active_buffs.go 的 prob 掷骰）
//	desc4「3.若判定技能将会产生效果，将会以技能或状态效果命中的几率来判定技能效果是否发动。」（← 本节）
//	desc5「但在战斗中，所有单位都将拥有固定的效果抵抗，无论最后的效果命中率达到多少，都不会超过87%。」
//	desc6「4.如果一个技能带有多个负面效果，每个效果都将单独计算效果抵抗率，来判定是否命中。」
//
// 落地口径（唯一入口 effectHitResisted，由 active_buffs.go 的 debuffResisted 调用）：
//  1. 偏斜前置：t36 已把被偏斜目标从效果落点剔除（engine_skill.go effTargets），不进入本节；
//  2. 发动几率：仍是 active_buffs.go:419-427 的逐 spec prob 掷骰，粒度「每条状态一次」；
//  3. 命中：permille = 10000 + EffectiveAcc - EffectiveRes，再钳到≤8700（固定抵抗至少13%）；
//  4. 多效果：debuff 循环对每条 spec 各自调用一次，天然独立判定（desc6）。
//
// 未证不扩：1217 浸染两件套「无视固定抵抗」目前**不**给 87% 上限豁免——t68 把它建模成
// 独立于比例的 FixedResist 绝对门槛，该套装与「命中率上限」是否同一条机制没有原文/抓包证据，
// 按任务要求不扩大。若日后拿到证据，只需改 EffectHitPermille 一处。
const (
	// EffectHitBasePermille 效果命中基础值：100%（HelpData 100701 desc7/desc8 只说
	// 「状态命中提升命中率 / 状态抵抗提升抵抗几率」，没有给基数公式，这里取满命中为基线）。
	EffectHitBasePermille int32 = 10000
	// EffectHitCapPermille 最终效果命中率硬上限：87%（HelpData 104002 desc5 逐字）。
	EffectHitCapPermille int32 = 8700
	// EffectHitFixedResistPermille 固定效果抵抗：100% − 87% = 13%（desc5「所有单位都将拥有固定的效果抵抗」）。
	EffectHitFixedResistPermille int32 = 1300
	// EffectHitAccResScale 把 Acc/Res 的**千分比**原始刻度换成判定用的**万分比**（B20 定标）。
	// 原始证据：套装 1204（EquipsuitData_Xls.lua:8）propVal=200 ⇔ 原文「状态命中提升20%」；
	// BuffseverData 50900071 行 propVal=60 ⇔ 6% ⇒ 全链路（面板/装备/套装/敌方 baseAcc·baseRes/
	// buff 词表/RankBuff/T351 常驻 25%）一律千分比，raw 侧不换算，只在本判定入口 ×10。
	EffectHitAccResScale int32 = 10
)

// EffectHitPermille 返回「技能或状态效果命中」的最终概率（万分比）。
// 普通单位上限为 EffectHitCapPermille (8700 = 87%，保留 13% 固定抵抗)；
// 佩戴 1217 侵染武装两件套（SuitBuffUnfix）在非演习玩法下无视 13% 固定抵抗上限，
// 上限放开至 EffectHitBasePermille (10000 = 100%，仍受目标状态抵抗扣减)。
func EffectHitPermille(caster, target *CombatFighter) int32 {
	return EffectHitPermilleInEngine(nil, caster, target)
}

// EffectHitPermilleInEngine 按当前战斗类型求值最终效果命中率（万分比）：
// 演习类玩法中 1217 侵染武装不生效（Help_content_100601「在各类演习玩法中不会生效」）。
func EffectHitPermilleInEngine(e *CombatEngine, caster, target *CombatFighter) int32 {
	permille := EffectHitBasePermille
	if caster != nil {
		acc := caster.EffectiveAcc()
		if e != nil {
			acc += e.heroAuditAccBonusPermilleLocked(caster)
		}
		permille += acc * EffectHitAccResScale
	}
	if target != nil {
		res := target.EffectiveRes()
		if e != nil {
			res += e.heroAuditResBonusPermilleLocked(target)
		}
		permille -= res * EffectHitAccResScale
	}
	capPermille := EffectHitCapPermille
	if t68HasInfiltrator(caster) && (e == nil || !e.isExerciseBattle()) {
		capPermille = EffectHitBasePermille
	}
	if permille > capPermille {
		permille = capPermille
	}
	if permille < 0 {
		permille = 0
	}
	return permille
}

// effectHitRoller is the compatibility roller for consumers that do not yet
// carry a committed SkillFW operation. Core live consumers use the battle RNG
// through engine_rng.go.
//
// 返回值语义与调用方 effectHitResisted 一致：**true = 被抵抗/未命中**。
// 因此抵抗率必须是 1 − permille/10000（用 >=）：permille=8700（命中上限 87%）时抵抗 13%，
// 正好是 HelpData 104002 desc5 的固定抵抗。写成 `<` 会把方向反过来（抵抗 87%、命中 13%）。
func defaultEffectHitRoll(permille int32) bool {
	if permille <= 0 {
		return true
	}
	if permille >= 10000 {
		return false
	}
	return skillFWCompatInt32n(10000) >= permille
}

var (
	effectHitRoller       = defaultEffectHitRoll
	effectHitRollerCustom bool
)

// SetEffectHitRollForTest 只供测试替换命中掷骰，返回恢复函数。
// fn 语义与默认实现一致：true = 被抵抗、false = 必命中。
// 默认实现**不是**恒命中——它是 HelpData 104002 要求的真实随机（13% 固定抵抗）；
// 需要确定性结果的用例才替换成固定值。生产代码不得调用。
func SetEffectHitRollForTest(fn func(permille int32) bool) func() {
	old := effectHitRoller
	oldCustom := effectHitRollerCustom
	if fn == nil {
		effectHitRoller = defaultEffectHitRoll
		effectHitRollerCustom = false
	} else {
		effectHitRoller = fn
		effectHitRollerCustom = true
	}
	return func() {
		effectHitRoller = old
		effectHitRollerCustom = oldCustom
	}
}

// effectHitRollForTest reports a test-owned override without invoking the
// compatibility global roller. Core live code calls this before battle RNG.
func effectHitRollForTest(permille int32) (bool, bool) {
	if !isEffectHitRollerCustom() {
		return false, false
	}
	return effectHitRoller(permille), true
}

// effectHitResisted 判定一次「状态效果是否被抵抗」（true = 被抵抗/未命中）。
// 这是 HelpData 104002 第 3 步的唯一实现点：粒度「每条状态 × 每个目标」一次。
func effectHitResisted(caster, target *CombatFighter) bool {
	if effectHitRoller == nil {
		return defaultEffectHitRoll(EffectHitPermille(caster, target))
	}
	return effectHitRoller(EffectHitPermille(caster, target))
}
