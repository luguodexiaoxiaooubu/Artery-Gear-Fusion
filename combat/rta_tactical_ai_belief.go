package combat

// rtaBotBeliefState 维护单场 RTA 战斗中 Bot 对敌方隐藏出装（反击套/反应套/誓约/超猫球）的
// 「已观测信念状态」（Fog-of-War）。
//
// 设计原则：
//   - 纯旁路观测记录，绝不改动战斗 RNG、技能结算公式或协议下发；
//   - 仅当实战中发生可观测事件（触发反击、触发 1216 反应推条、触发 51300015/33 猫球、
//     可见受击量等）时，才将该隐蔽装备信息标记为已观测；
//   - 在 FairBeliefMode=true 下，未观测前不直接透视敌方隐藏字段，仅对少数经典反击角采用
//     合理主流构筑先验，避免“开局读心术”手感。
type rtaUnitBelief struct {
	rtaPublicHistory
	opportunities, counters int32
	observedReactionCap     int32
	observedSuperCatID      int32
	observedHitsTaken       int32
}

type rtaBotBeliefState struct {
	units [2][16]rtaUnitBelief
	plans [2]rtaSideMemory
}

func (e *CombatEngine) ensureRTABeliefLocked() *rtaBotBeliefState {
	if e == nil {
		return nil
	}
	if e.rtaBelief == nil {
		e.rtaBelief = &rtaBotBeliefState{}
	}
	return e.rtaBelief
}

func (e *CombatEngine) rtaBeliefSlotIdxLocked(side UnitSide) int {
	if e != nil && side == e.playerSide {
		return 0
	}
	return 1
}

func (e *CombatEngine) rtaBeliefUnitReadOnlyLocked(f *CombatFighter) *rtaUnitBelief {
	if e == nil || e.rtaBelief == nil || f == nil || f.Position <= 0 || f.Position >= 16 {
		return nil
	}
	return &e.rtaBelief.units[e.rtaBeliefSlotIdxLocked(f.Side)][f.Position]
}

func (e *CombatEngine) observeRTACounterLocked(f *CombatFighter) {
	if e == nil || e.shadowSim || f == nil || f.Position <= 0 || f.Position >= 16 || e.BattleType != 18 {
		return
	}
	b := e.ensureRTABeliefLocked()
	b.units[e.rtaBeliefSlotIdxLocked(f.Side)][f.Position].counters++
}

func (e *CombatEngine) observeRTAReactionPushLocked(f *CombatFighter, capSets int32) {
	if e == nil || e.shadowSim || f == nil || f.Position <= 0 || f.Position >= 16 || capSets <= 0 || e.BattleType != 18 {
		return
	}
	b := e.ensureRTABeliefLocked()
	u := &b.units[e.rtaBeliefSlotIdxLocked(f.Side)][f.Position]
	if capSets > u.observedReactionCap {
		u.observedReactionCap = capSets
	}
}

func (e *CombatEngine) observeRTASuperCatLocked(f *CombatFighter, catID int32) {
	if e == nil || e.shadowSim || f == nil || f.Position <= 0 || f.Position >= 16 || catID <= 0 || e.BattleType != 18 {
		return
	}
	b := e.ensureRTABeliefLocked()
	u := &b.units[e.rtaBeliefSlotIdxLocked(f.Side)][f.Position]
	u.observedSuperCatID = catID
}

func (e *CombatEngine) observeRTAHitTakenLocked(f *CombatFighter) {
	if e == nil || e.shadowSim || f == nil || f.Position <= 0 || f.Position >= 16 || e.BattleType != 18 {
		return
	}
	b := e.ensureRTABeliefLocked()
	u := &b.units[e.rtaBeliefSlotIdxLocked(f.Side)][f.Position]
	u.observedHitsTaken++
}

// maskRTAEnemyGear 仅用于私有副本。面板 Counter 没有装备来源标记，
// 因而不能从中倒扣 1207。未触发时只保留可见状态和英雄先验。
// 机制套装存的是效果 ID，直接从已观察到的档位重建，禁止改写共享底层数组。
func maskRTAEnemyGear(f *CombatFighter, b *rtaUnitBelief) {
	if b == nil {
		b = &rtaUnitBelief{}
	}
	f.SuitBuffs = nil
	switch b.observedReactionCap {
	case 1:
		f.SuitBuffs = []int32{SuitBuffBoost1}
	case 2:
		f.SuitBuffs = []int32{SuitBuffBoost2}
	case 3:
		f.SuitBuffs = []int32{SuitBuffBoost3}
	}
	// Smooth the empirical rate with two prior opportunities. Public
	// counters are evidence of a risk, never a lookup of the hidden panel.
	f.Counter = (2*rtaPriorCounterBpsFor(f.ID) + 10000*b.counters) / (2 + max(b.opportunities, b.counters))
	if b.observedSuperCatID == 0 || b.observedSuperCatID != superCatCanonicalID(f.SuperCatBallID) {
		f.SuperCatBallID = 0
		f.SuperCatSkillLv = 0
	}
	// Damage alone does not identify an oath or its other affixes.
	f.OathRippleIDs = nil
}

// rtaPriorCounterBpsFor 返回公平信念模式下、尚未观测到实际反击前对经典反击向战姬的主流构筑先验（万分比）。
// 仅给予温和先验，绝不直接暴露对手是否穿了反击套。
func rtaPriorCounterBpsFor(heroID int32) int32 {
	switch heroID {
	case 10000217, // 至暗骑士维多利亚（常见反击/护盾半肉）
		10000068, // 杰西（常见反击铁桶）
		10000046, // 修罗（常见反击/吸血半肉）
		10000198, // 超武装希尔维娅（常见反击防御核）
		10000215: // SP 蕾拉（常见反击/吸血）
		return 1800
	case 10000070, // 黑月维多利亚
		10000197, // 蕾薇希雅
		10000162: // 拉莉斯
		return 1200
	default:
		return 0
	}
}
