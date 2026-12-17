package combat

import (
	"math"

	"server/config"
)

// ============================================================================
// M28 远途试炼（Rogue）战斗内祝福与增幅核心效果挂载引擎
//
// 约束（tools/check_server_invariants.py）：
//   - 本包严禁 import "math/rand"（概率判定复用 CombatEngine.rollChanceLocked）
//   - 本包严禁包级 make(map[...]) 与热路径 regexp.Compile
// ============================================================================

// RogueBlessInput 是传入战斗引擎的单个祝福 ID 与强化阶数（0/1/2/3）。
type RogueBlessInput struct {
	ID   int32
	Tier int32
}

// RogueDeferredEntry 记录未在 Phase 3a 接通、需留待 Phase 3b 专项实现的复杂机制条目。
type RogueDeferredEntry struct {
	Kind   string
	ID     int32
	Reason string
}

// RogueDeferredPhase3b 明确列出原表无直接数值定义、严禁伪造系数的机制说明（绝不静默伪造）。
func RogueDeferredPhase3b() []RogueDeferredEntry {
	return []RogueDeferredEntry{
		{Kind: "Core", ID: 108001, Reason: "老寒州正宗火水「被暴击时受到伤害提升」的具体百分比在 I18n/BuffstateData/BuffseverData/RogueconfigData 中均无配表定义（红线 6 不伪造系数；已保留核实的闪避率与闪避/偏斜后 +25%/层 增伤）"},
	}
}

// RogueCombatState 保存单场 Rogue 战斗挂载的祝福、奇物与局内战斗计数。
type RogueCombatState struct {
	BlessTier               map[int32]int32
	CoreSet                 map[int32]bool
	EmpowerStacks           map[*CombatFighter]int32
	BurnAtkStacks           map[*CombatFighter]int32
	Heal50103Used           map[*CombatFighter]bool
	Cleanse50202Turn        map[*CombatFighter]int32
	ActorTurnCount          map[*CombatFighter]int32
	Turn40202Count          map[*CombatFighter]int32
	Fire40202Count          int32
	BurnCounter40205Rd      map[*CombatFighter]int32
	Crit20205LastRd         int32
	Crit107001Stacks        map[*CombatFighter]int32
	Crit107001GainTurn      map[*CombatFighter]uint64
	Dodge108001Stacks       map[*CombatFighter]int32
	Dodge108001GainTurn     map[*CombatFighter]uint64
	RoundTurnCounter        int32
	EnemyTurnEnd40303Count  int32
	EnemyTurnEnd40303LastID uint64
	Active40304Stacks       map[*CombatFighter]int32
	AppliedCounterAdd       map[*CombatFighter]int32
	Active104001Pos         int32
	inBattleStart           bool
}

// 常用状态 ID（与 support_ops.go / buff.go / BuffstateData 核对一致）
const (
	rogueStateAtkUp              int32 = 40102124 // 攻击力上升
	rogueStateAtkUpL             int32 = 40402106 // 攻击力大幅上升
	rogueStateDefUp              int32 = 40102134 // 防御力上升
	rogueStateDefUpL             int32 = 40102136 // 防御大幅上升
	rogueStateSpdUp              int32 = 40102114 // 速度上升
	rogueStateSpdUpL             int32 = 40102116 // 速度大幅上升
	rogueStateCritUp             int32 = 50000009 // 暴击率上升
	rogueStateCritDmgUp          int32 = 40102125 // 暴击伤害上升
	rogueStateEffUp              int32 = 40102104 // 状态命中上升
	rogueStateHitUp              int32 = 40102106 // 命中率上升
	rogueStateResUp              int32 = 40502125 // 状态抵抗上升
	rogueStatePierce             int32 = 40102144 // 贯穿模块
	rogueStateDmgReduce          int32 = 40502124 // 受伤减轻
	rogueStateAtkDown            int32 = 40901302 // 攻击力下降
	rogueStateDefDown            int32 = 40403105 // 防御力下降
	rogueStateResDown            int32 = 40401143 // 状态抗性下降
	rogueStateHot                int32 = 40402154 // 持续恢复（bsInfluence=10004, buffItemShow=50999804）
	rogueStateEmpower1           int32 = 40103102 // 〈强化攻击1〉..〈强化攻击5〉=40103102..40103106（buffItemShow=50998001）
	rogueStateEmpower5           int32 = 40103106
	rogueStateBurnReset          int32 = 40403101 // 烧伤重置（buffItemShow=50998002）
	rogueStateBurnUnchanging     int32 = 40403104 // 不可清除的〈烧伤〉（bsIcon=debuff_burn_unchanging）
	rogueStateElectricInfect     int32 = 40403301 // 电击感染（buffItemShow=50998003）
	rogueStateElectricInfectDot  int32 = 40403304 // 电击感染扩散用〈电击〉（bsInfluence=10002）
	rogueState106001SkillLock    int32 = 40901202 // 106001 炎炎激辣泡面可见锁技图标（bsType=0, bsInfluence=5103, bsIcon=debuff_skilllock）
	rogueState104001BanRevive    int32 = 40900403 // 104001 禁复归战场（bsType=0, bsInfluence=5007）
	rogueState104001StandbyStun  int32 = 40900405 // 104001 待机眩晕（bsType=0, bsInfluence=5102）
	rogueState104001StandbyChain int32 = 40900406 // 104001 待机束缚（bsType=0, bsInfluence=5109）
	rogueState104001StandbyInv   int32 = 40900408 // 104001 待机无敌（bsType=0, bsInfluence=5001）
	rogueState104001StandbyImm   int32 = 40900409 // 104001 待机免疫（bsType=0, bsInfluence=5003）
	rogueState104001StandbyBan   int32 = 40900410 // 104001 待机不可强化（bsType=0, bsInfluence=5105）
	rogueState104001StandbyHide  int32 = 40900411 // 104001 待机隐匿（bsType=0, bsInfluence=5005）
	rogueBlessCoreDerivedTag           = "rogue:bless_core"
	rogue107001DerivedTag              = "rogue:107001_stack"
	rogue20202DerivedTag               = "rogue:20202_pos4"
	rogue40302DerivedTag               = "rogue:40302_burn_atk"
)

func (e *CombatEngine) rogueRollPctLocked(target *CombatFighter, pct float64, cause string) bool {
	return e.rollChanceLocked(target, pct/100.0, cause)
}

func (e *CombatEngine) rogueRollPctOrdinalLocked(target *CombatFighter, pct float64, cause string, ordinal uint16) bool {
	if e == nil {
		return false
	}
	return e.SkillFWLiveLocked().rollChanceLocked(target, pct/100.0, cause, cause, ordinal)
}

func isNonBasicSkill(sk *CombatSkill) bool {
	if sk == nil || sk.IsPassive {
		return false
	}
	if sk.SkillPos > 1 {
		return true
	}
	return sk.SkillPos == 0 && sk.Index > 1
}

func rogueIs104001StandbyState(stateID int32) bool {
	switch stateID {
	case rogueState104001StandbyStun,
		rogueState104001StandbyChain,
		rogueState104001StandbyInv,
		rogueState104001StandbyImm,
		rogueState104001StandbyBan,
		rogueState104001StandbyHide:
		return true
	}
	return false
}

func rogueIsEmpowerState(stateID int32) bool {
	return stateID >= rogueStateEmpower1 && stateID <= rogueStateEmpower5
}

func rogueIsAttackCast(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) bool {
	if actor == nil {
		return false
	}
	if sk != nil && (sk.Heals || (sk.BoxType != 0 && sk.BoxType != 1)) {
		return false
	}
	for _, tgt := range targets {
		if tgt != nil && tgt.Side != actor.Side {
			return true
		}
	}
	return false
}

// InstallRogueCombatModifiers 在 6013 开战构建期为战斗引擎挂载残血继承、全部可映射祝福与增幅核心效果。
// 本函数完全幂等：重复调用会先回滚旧 Rogue 派生属性、反击加成与开战标记再重新安装。
func InstallRogueCombatModifiers(e *CombatEngine, blessings []RogueBlessInput, coreIDs []int32, agResidualHP map[int32]int32) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	// 幂等清理：若同一引擎重复安装，先回滚上次写入的 Counter、RogueBasicOnly、派生标签与开战标记状态。
	if prev := e.rogueMod; prev != nil {
		for f, add := range prev.AppliedCounterAdd {
			if f != nil && add > 0 {
				f.Counter -= add
				if f.Counter < 0 {
					f.Counter = 0
				}
			}
		}
	}
	for _, pos := range combatPositions() {
		f := e.Players[pos]
		if f == nil {
			continue
		}
		f.RogueBasicOnly = false
		wbDropDerivedTagLocked(f, rogueBlessCoreDerivedTag)
		wbDropDerivedTagLocked(f, rogue107001DerivedTag)
		wbDropDerivedTagLocked(f, rogue20202DerivedTag)
		wbDropDerivedTagLocked(f, rogue40302DerivedTag)
		e.removeFighterBuffsLocked(f, "rogue:reinstall", func(b *CombatBuff) bool {
			if b == nil {
				return false
			}
			return rogueIs104001StandbyState(b.StateID) ||
				b.StateID == rogueState104001BanRevive ||
				b.StateID == rogueState106001SkillLock ||
				b.StateID == rogueStateBurnReset ||
				b.StateID == rogueStateElectricInfect ||
				rogueIsEmpowerState(b.StateID)
		})
	}

	rs := &RogueCombatState{
		BlessTier:           make(map[int32]int32, len(blessings)),
		CoreSet:             make(map[int32]bool, len(coreIDs)),
		EmpowerStacks:       make(map[*CombatFighter]int32),
		BurnAtkStacks:       make(map[*CombatFighter]int32),
		Heal50103Used:       make(map[*CombatFighter]bool),
		Cleanse50202Turn:    make(map[*CombatFighter]int32),
		ActorTurnCount:      make(map[*CombatFighter]int32),
		Turn40202Count:      make(map[*CombatFighter]int32),
		BurnCounter40205Rd:  make(map[*CombatFighter]int32),
		Crit107001Stacks:    make(map[*CombatFighter]int32),
		Crit107001GainTurn:  make(map[*CombatFighter]uint64),
		Dodge108001Stacks:   make(map[*CombatFighter]int32),
		Dodge108001GainTurn: make(map[*CombatFighter]uint64),
		Active40304Stacks:   make(map[*CombatFighter]int32),
		AppliedCounterAdd:   make(map[*CombatFighter]int32),
	}
	for _, b := range blessings {
		if b.ID > 0 {
			rs.BlessTier[b.ID] = b.Tier
		}
	}
	for _, cid := range coreIDs {
		if cid > 0 {
			rs.CoreSet[cid] = true
		}
	}
	e.rogueMod = rs

	// 1. 先按残血映射将已阵亡（pct <= 0）单位置死，再统计职业数量与安装派生属性（避免死人计入 105001..105005）。
	if agResidualHP != nil {
		for _, pos := range combatPositions() {
			f := e.Players[pos]
			if f == nil || f.IsDead {
				continue
			}
			if pct, ok := agResidualHP[f.GUID]; ok && pct <= 0 {
				f.HP = 0
				f.IsDead = true
			}
		}
	}

	// 2. 挂载静态装备词条类祝福与奇物（含 104001 的 BuffseverData 40900601..08）
	//    严禁覆写 f.MaxHP（保持基础 MaxHP，由 f.EffectiveMaxHP() 精确单次叠加派生 HP 修正）。
	e.rogueInstallDerivedStatsLocked()

	// 3. 按 f.EffectiveMaxHP() 初始化存活单位当前 HP 并继承残血百分比（按 GUID 匹配 RogueState.Ags）
	for _, pos := range combatPositions() {
		f := e.Players[pos]
		if f == nil || f.IsDead {
			continue
		}
		effMax := f.EffectiveMaxHP()
		if effMax <= 0 {
			effMax = f.MaxHP
		}
		if agResidualHP != nil {
			if pct, ok := agResidualHP[f.GUID]; ok {
				if pct <= 0 {
					f.HP = 0
					f.IsDead = true
				} else if pct < 100 {
					hp := int32((int64(effMax)*int64(pct) + 99) / 100)
					if hp < 1 {
						hp = 1
					}
					if hp > effMax {
						hp = effMax
					}
					f.HP = hp
				} else {
					f.HP = effMax
				}
				continue
			}
		}
		if f.HP >= f.MaxHP || f.HP > effMax {
			f.HP = effMax
		}
	}

	// 4. 触发战斗开始型祝福与奇物（10102, 30105, 30106, 40201, 40301, 40303, 50106, 104001, 105005, 106001）
	rs.inBattleStart = true
	e.rogueApplyBattleStartEffectsLocked()
	rs.inBattleStart = false
}

// CollectRoguePostBattleHPs 从引擎读取战斗结束时每名参战战姬的整数残血百分比（阵亡为 0，存活至少 1）。
func CollectRoguePostBattleHPs(e *CombatEngine) map[int32]int32 {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make(map[int32]int32, len(e.Players))
	for _, f := range e.Players {
		if f == nil || f.GUID <= 0 {
			continue
		}
		if f.IsDead || f.HP <= 0 {
			out[f.GUID] = 0
			continue
		}
		maxHP := f.EffectiveMaxHP()
		if maxHP <= 0 {
			maxHP = f.MaxHP
		}
		if maxHP <= 0 {
			out[f.GUID] = 100
			continue
		}
		pct := int32((int64(f.HP)*100 + int64(maxHP)/2) / int64(maxHP))
		if pct < 1 {
			pct = 1
		}
		if pct > 100 {
			pct = 100
		}
		out[f.GUID] = pct
	}
	return out
}

func (rs *RogueCombatState) tier(id int32) (tier int32, has bool) {
	if rs == nil {
		return 0, false
	}
	t, ok := rs.BlessTier[id]
	return t, ok
}

func (e *CombatEngine) rogueAllyFightersLocked() []*CombatFighter {
	out := make([]*CombatFighter, 0, len(e.Players))
	for pos := int32(1); pos <= 4; pos++ {
		if f := e.Players[pos]; f != nil && !f.IsDead && f.HP > 0 {
			out = append(out, f)
		}
	}
	return out
}

func (e *CombatEngine) rogueCareerCountsLocked() (assault, balance, defend, tactic, repair int32) {
	cfg := config.GetConfigManager()
	if cfg == nil {
		return
	}
	for _, f := range e.rogueAllyFightersLocked() {
		if ag, ok := cfg.GetArmorGirl(f.ID); ok && ag != nil {
			switch ag.Career {
			case 1:
				assault++
			case 2:
				balance++
			case 3:
				defend++
			case 4:
				tactic++
			case 5:
				repair++
			}
		}
	}
	return
}

func (e *CombatEngine) rogueInstallDerivedStatsLocked() {
	rs := e.rogueMod
	if rs == nil {
		return
	}
	var teamMods []AttrModifier

	if t, ok := rs.tier(10101); ok {
		val := int32(120)
		if t >= 1 {
			val = 180
		}
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrAtkVary, Value: val})
	}
	if t, ok := rs.tier(10107); ok {
		val := int32(180)
		if t >= 1 {
			val = 270
		}
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrAtkVary, Value: val})
	}
	if t, ok := rs.tier(20101); ok {
		val := int32(1000)
		if t >= 1 {
			val = 1500
		}
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrCrit, Value: val})
	}
	if t, ok := rs.tier(20102); ok {
		val := int32(150)
		if t >= 1 {
			val = 230
		}
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrCritMul, Value: val})
	}
	if t, ok := rs.tier(30101); ok {
		val := int32(180)
		if t >= 1 {
			val = 270
		}
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrDefVary, Value: val})
	}
	if t, ok := rs.tier(30102); ok {
		val := int32(150)
		if t >= 1 {
			val = 220
		}
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrDef, Value: val})
	}
	if t, ok := rs.tier(40101); ok {
		val := int32(180)
		if t >= 1 {
			val = 270
		}
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrAcc, Value: val})
	}
	if t, ok := rs.tier(40102); ok {
		val := int32(240)
		if t >= 1 {
			val = 360
		}
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrAtk, Value: val})
	}
	if t, ok := rs.tier(50101); ok {
		val := int32(180)
		if t >= 1 {
			val = 270
		}
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrHPVary, Value: val})
	}
	if t, ok := rs.tier(50102); ok {
		val := int32(1120)
		if t >= 1 {
			val = 1680
		}
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrHP, Value: val})
	}
	if t, ok := rs.tier(50204); ok {
		resVal := int32(300)
		if t == 1 {
			resVal = 450
		}
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrRes, Value: resVal})
		if t >= 2 {
			teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrHPVary, Value: 180})
		}
	}
	if t, ok := rs.tier(50301); ok {
		hpVal := int32(600)
		addDef := int32(200)
		if t == 1 {
			hpVal = 900
		} else if t == 2 {
			hpVal = 1200
			addDef = 0
		}
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrHPVary, Value: hpVal})
		if addDef > 0 {
			teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrDefVary, Value: addDef})
		}
	}

	// 奇物职业协同（105001..105004）
	assault, balance, defend, tactic, _ := e.rogueCareerCountsLocked()
	if rs.CoreSet[105001] && assault > 0 {
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrCritMul, Value: assault * 100})
	}
	if rs.CoreSet[105002] && balance > 0 {
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrAtkVary, Value: balance * 100})
	}
	if rs.CoreSet[105003] && defend > 0 {
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrDefVary, Value: defend * 100})
	}
	if rs.CoreSet[105004] && tactic > 0 {
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrSpd, Value: tactic * 10000})
	}
	if rs.CoreSet[104001] {
		// Primary raw table BuffseverData_Xls.lua:185-192 (40900601..40900608):
		// atkVary=1600, hpVary=1600, defVary=800, spdVary=250, crit=300(‰=3000bp), cMul=600, res=1000, acc=1000.
		teamMods = append(teamMods,
			AttrModifier{Enum: config.BuffAttrAtkVary, Value: 1600},
			AttrModifier{Enum: config.BuffAttrHPVary, Value: 1600},
			AttrModifier{Enum: config.BuffAttrDefVary, Value: 800},
			AttrModifier{Enum: config.BuffAttrSpdVary, Value: 250},
			AttrModifier{Enum: config.BuffAttrCrit, Value: 3000},
			AttrModifier{Enum: config.BuffAttrCritMul, Value: 600},
			AttrModifier{Enum: config.BuffAttrRes, Value: 1000},
			AttrModifier{Enum: config.BuffAttrAcc, Value: 1000},
		)
	}
	if rs.CoreSet[106001] {
		teamMods = append(teamMods,
			AttrModifier{Enum: config.BuffAttrAtkVary, Value: 600},
			AttrModifier{Enum: config.BuffAttrDefVary, Value: 600},
			AttrModifier{Enum: config.BuffAttrHPVary, Value: 600},
		)
	}
	if rs.CoreSet[107001] {
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrCritTaken, Value: 3000})
	}
	if rs.CoreSet[108001] {
		teamMods = append(teamMods, AttrModifier{Enum: config.BuffAttrEvasion, Value: 150})
	}
	if rs.CoreSet[401004] {
		// BuffstateData 40901601 bsInfluence=1114 (命中率下降20%), 40901602 (暴击率下降20%), 40901603 (暴击伤害下降50%).
		teamMods = append(teamMods,
			AttrModifier{Enum: config.BuffAttrHitRate, Value: -200},
			AttrModifier{Enum: config.BuffAttrCrit, Value: -2000},
			AttrModifier{Enum: config.BuffAttrCritMul, Value: -500},
		)
	}

	counterAdd := int32(0)
	if t, ok := rs.tier(20302); ok {
		counterAdd = 3000
		if t == 1 {
			counterAdd = 4500
		}
	}

	for _, f := range e.rogueAllyFightersLocked() {
		if len(teamMods) > 0 {
			owned := append([]AttrModifier(nil), teamMods...)
			wbSetDerivedTagLocked(f, rogueBlessCoreDerivedTag, owned)
		} else {
			wbDropDerivedTagLocked(f, rogueBlessCoreDerivedTag)
		}
		if counterAdd > 0 {
			f.Counter += counterAdd
			rs.AppliedCounterAdd[f] = counterAdd
		}
		// 106001 炎炎激辣泡面：大幅提升属性，但仅能释放普通攻击
		if rs.CoreSet[106001] {
			f.RogueBasicOnly = true
		}
	}
	// 20202 援助概率提升：为 4 号位己方目标提升 12%（T1: 18%）援助攻击概率
	if t, ok := rs.tier(20202); ok {
		if p4 := e.Players[4]; p4 != nil && !p4.IsDead {
			appendVal := int32(120)
			if t == 1 {
				appendVal = 180
			}
			wbSetDerivedTagLocked(p4, rogue20202DerivedTag, []AttrModifier{
				{Enum: config.BuffAttrAppend, Value: appendVal},
			})
		}
	}
}

func (e *CombatEngine) rogueApplyStateLocked(tgt *CombatFighter, stateID, dur int32, source *CombatFighter) bool {
	if tgt == nil || tgt.IsDead || stateID <= 0 {
		return false
	}
	if bs := BuffSpecFromConfig(stateID, dur); bs != nil {
		if source != nil {
			bs.WithSourceAtkSnapshot(source.EffectiveAtk())
			bs.SourceSide, bs.SourcePos = source.Side, source.Position
		}
		return e.applyBuffLocked(tgt.Side, tgt.Position, bs)
	}
	return false
}

func (e *CombatEngine) rogueHealFighterLocked(tgt *CombatFighter, amount int32) int32 {
	if e == nil || tgt == nil || tgt.IsDead || amount <= 0 {
		return 0
	}
	actual, _ := e.applyFighterHealLocked(nil, tgt, nil, amount, "rogue_heal")
	if actual > 0 && (e.rogueMod == nil || !e.rogueMod.inBattleStart) {
		e.queueBuffEffectLocked(buffEffectWire{
			Side:     string(tgt.Side),
			Pos:      tgt.Position,
			EffectID: genericHealBuffEffectID,
			Param1:   float32(actual),
			Param2:   float32(tgt.HP),
			Param3:   float32(tgt.Shield),
		})
	}
	return actual
}

func (e *CombatEngine) rogueSyncEmpowerBuffLocked(actor *CombatFighter, stacks int32) {
	if e == nil || actor == nil || actor.IsDead {
		return
	}
	if stacks < 1 {
		e.removeFighterBuffsLocked(actor, "rogue:10301:clear", func(b *CombatBuff) bool {
			return b != nil && rogueIsEmpowerState(b.StateID)
		})
		return
	}
	if stacks > 5 {
		stacks = 5
	}
	wantID := rogueStateEmpower1 + (stacks - 1)
	e.removeFighterBuffsLocked(actor, "rogue:10301:replace", func(b *CombatBuff) bool {
		return b != nil && rogueIsEmpowerState(b.StateID) && b.StateID != wantID
	})
	e.rogueApplyStateLocked(actor, wantID, 0, actor)
}

func (e *CombatEngine) rogueSyncSkillCooldownLocked(res *SkillExecutionResult, actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || sk == nil {
		return
	}
	actor.SkillListPb = BuildSkillListPb(actor, e.Players, e.Enemies)
	if res == nil {
		return
	}
	entry := buildCdlistEntry(actor, sk, e.Players, e.Enemies)
	if entry == nil {
		return
	}
	for i, cd := range res.CooldownUpdates {
		if cd != nil && cd.GetSkillovid() == sk.OverviewID && cd.GetSide() == string(actor.Side) && cd.GetPos() == actor.Position {
			res.CooldownUpdates[i] = entry
			return
		}
	}
	res.CooldownUpdates = append(res.CooldownUpdates, entry)
}

func (e *CombatEngine) rogueApply104001StandbyLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead {
		return
	}
	// Apply stun (5102) and chain (5109) BEFORE immunity (5003) so immunity does not block stun!
	// All 40900405..40900411 have bsType=0 and _unchanging icons (not counted as buffs/debuffs, undispellable).
	for _, stID := range []int32{
		rogueState104001StandbyStun,
		rogueState104001StandbyChain,
		rogueState104001StandbyInv,
		rogueState104001StandbyImm,
		rogueState104001StandbyBan,
		rogueState104001StandbyHide,
	} {
		e.rogueApplyStateLocked(f, stID, 999, f)
	}
}

func (e *CombatEngine) rogueClear104001StandbyLocked(f *CombatFighter) {
	if e == nil || f == nil {
		return
	}
	e.removeFighterBuffsLocked(f, "rogue:104001:activate", func(b *CombatBuff) bool {
		return b != nil && rogueIs104001StandbyState(b.StateID)
	})
}

func (e *CombatEngine) rogue104001IsStandbyLocked(f *CombatFighter) bool {
	if e == nil || e.rogueMod == nil || !e.rogueMod.CoreSet[104001] || f == nil || f.Side != e.playerSide {
		return false
	}
	return e.rogueMod.Active104001Pos > 0 && f.Position != e.rogueMod.Active104001Pos
}

func (e *CombatEngine) rogueForbidsReviveLocked(f *CombatFighter) bool {
	return e != nil && e.rogueMod != nil && e.rogueMod.CoreSet[104001] && f != nil && f.Side == e.playerSide
}

func (e *CombatEngine) rogueOnFighterDiedLocked(f *CombatFighter) {
	if e == nil || e.rogueMod == nil || !e.rogueMod.CoreSet[104001] || f == nil || f.Side != e.playerSide || !f.IsDead {
		return
	}
	rs := e.rogueMod
	if f.Position != rs.Active104001Pos {
		return
	}
	// Advance active slot in ascending 1..4 order to the next living ally.
	for pos := f.Position + 1; pos <= 4; pos++ {
		if next := e.Players[pos]; next != nil && !next.IsDead && next.HP > 0 {
			rs.Active104001Pos = next.Position
			e.rogueClear104001StandbyLocked(next)
			return
		}
	}
	for pos := int32(1); pos < f.Position; pos++ {
		if next := e.Players[pos]; next != nil && !next.IsDead && next.HP > 0 {
			rs.Active104001Pos = next.Position
			e.rogueClear104001StandbyLocked(next)
			return
		}
	}
	rs.Active104001Pos = 0
}

func (e *CombatEngine) rogueOnActorTurnEndTickLocked(f *CombatFighter) {
	rs := e.rogueMod
	if rs == nil || f == nil || f.Side != e.playerSide {
		return
	}
	if rs.Crit107001Stacks[f] > 0 {
		gained := rs.Crit107001GainTurn[f]
		if e.roundStartTurnID == 0 || gained < e.roundStartTurnID {
			delete(rs.Crit107001Stacks, f)
			delete(rs.Crit107001GainTurn, f)
			e.rogueSync107001StacksLocked(f)
		}
	}
	if rs.Dodge108001Stacks[f] > 0 {
		gained := rs.Dodge108001GainTurn[f]
		if e.roundStartTurnID == 0 || gained < e.roundStartTurnID {
			delete(rs.Dodge108001Stacks, f)
			delete(rs.Dodge108001GainTurn, f)
		}
	}
}

func min32(a, b int32) int32 {
	return min(a, b)
}

func (e *CombatEngine) rogueApplyBattleStartEffectsLocked() {
	rs := e.rogueMod
	if rs == nil {
		return
	}
	allies := e.rogueAllyFightersLocked()
	// 10102: 开战减少冷却 1 回合（60%/100%）
	if t, ok := rs.tier(10102); ok {
		chance := 60.0
		if t >= 1 {
			chance = 100.0
		}
		for _, f := range allies {
			if e.rogueRollPctLocked(f, chance, "rogue:10102:cd") {
				for _, slot := range skillFWLiveFighterSlots(f) {
					if sk := f.Skills[slot]; sk != nil && sk.CurrentCD > 0 {
						sk.CurrentCD--
					}
				}
			}
		}
	}
	// 30105: 开战 60%/100% 赋予防御力上升 2 回合
	if t, ok := rs.tier(30105); ok {
		chance := 60.0
		if t >= 1 {
			chance = 100.0
		}
		for _, f := range allies {
			if e.rogueRollPctLocked(f, chance, "rogue:30105:defup") {
				e.rogueApplyStateLocked(f, rogueStateDefUp, 2, f)
			}
		}
	}
	// 30106: 开战赋予 50%/75% 自身防御力的〈防护罩〉2 回合
	if t, ok := rs.tier(30106); ok {
		ratio := 0.50
		if t >= 1 {
			ratio = 0.75
		}
		for _, f := range allies {
			shield := int32(float64(f.EffectiveDef()) * ratio)
			if shield > 0 {
				e.applyBuffLocked(f.Side, f.Position, ShieldBuffSpec(buffStateShield, 2, shield, "rogue:30106"))
			}
		}
	}
	// 40201: 开战赋予全体攻击力上升/大幅上升
	if t, ok := rs.tier(40201); ok {
		stID := rogueStateAtkUp
		dur := int32(1)
		if t == 1 {
			dur = 2
		} else if t >= 2 {
			stID = rogueStateAtkUpL
		}
		for _, f := range allies {
			e.rogueApplyStateLocked(f, stID, dur, f)
		}
	}
	// 50106: 开战恢复 20%/30% 最大生命值
	if t, ok := rs.tier(50106); ok {
		pct := 0.20
		if t >= 1 {
			pct = 0.30
		}
		for _, f := range allies {
			heal := int32(float64(f.EffectiveMaxHP()) * pct)
			e.rogueHealFighterLocked(f, heal)
		}
	}
	// 105005: 每上场 1 名修复职业，全队获得相当于该修复战姬 10% 最大生命的护盾
	if rs.CoreSet[105005] {
		cfg := config.GetConfigManager()
		var shieldSum int32
		if cfg != nil {
			for _, f := range allies {
				if ag, ok := cfg.GetArmorGirl(f.ID); ok && ag != nil && ag.Career == 5 {
					shieldSum += int32(float64(f.EffectiveMaxHP()) * 0.10)
				}
			}
		}
		if shieldSum > 0 {
			for _, f := range allies {
				e.applyBuffLocked(f.Side, f.Position, ShieldBuffSpec(buffStateShield, 2, shieldSum, "rogue:105005"))
			}
		}
	}
	// 40301 烧伤重置：战斗开始时为己方攻击力最高的目标赋予〈烧伤重置〉(40403101)
	if _, ok := rs.tier(40301); ok {
		var best *CombatFighter
		var bestAtk int32
		for _, f := range allies {
			atk := f.EffectiveAtk()
			if best == nil || atk > bestAtk {
				best = f
				bestAtk = atk
			}
		}
		if best != nil {
			e.rogueApplyStateLocked(best, rogueStateBurnReset, 0, best)
		}
	}
	// 40303 电击感染：战斗开始时为 1 号位的己方目标赋予〈电击感染〉(40403301)
	if _, ok := rs.tier(40303); ok {
		if p1 := e.Players[1]; p1 != nil && !p1.IsDead && p1.HP > 0 {
			e.rogueApplyStateLocked(p1, rogueStateElectricInfect, 0, p1)
		}
	}
	// 106001 炎炎激辣泡面：挂可见锁技状态 40901202（bsType=0, Duration=0, debuff_skilllock）
	if rs.CoreSet[106001] {
		for _, f := range allies {
			e.rogueApplyStateLocked(f, rogueState106001SkillLock, 0, f)
		}
	}
	// 104001 最后一枚芯片：全队禁复归战场（40900403 + T114CoreBroken），仅 1..4 首位存活战姬可行动，
	// 其余存活友军挂待机不可判定状态（40900405/06/08/09/10/11），前一位阵亡后顺位解锁。
	if rs.CoreSet[104001] && len(allies) > 0 {
		rs.Active104001Pos = allies[0].Position
		for _, f := range allies {
			f.T114CoreBroken = true
			e.rogueApplyStateLocked(f, rogueState104001BanRevive, 0, f)
			if f.Position != rs.Active104001Pos {
				e.rogueApply104001StandbyLocked(f)
			}
		}
	}
}

// rogueOnPreCastLocked 在单位执行主动技能前触发回合开始类与前置检验效果。
func (e *CombatEngine) rogueOnPreCastLocked(actor *CombatFighter, isExtraAction bool) {
	rs := e.rogueMod
	if rs == nil || actor == nil || actor.IsDead || isExtraAction || actor.Side != e.playerSide {
		return
	}
	rs.RoundTurnCounter++
	rs.ActorTurnCount[actor]++
	// 40202: 首次回合开始（及仅 T1 每 6 回合开始；T2 仅首次回合开始，见 I18nData_Xls_3.lua:28446-28448）
	if t, ok := rs.tier(40202); ok {
		cnt := rs.Turn40202Count[actor]
		rs.Turn40202Count[actor] = cnt + 1
		fire := cnt == 0 || (t == 1 && cnt%6 == 0)
		if fire {
			var liveEnemies []*CombatFighter
			for _, em := range skillFullSortedFightersLocked(e.Enemies) {
				if em != nil && !em.IsDead {
					liveEnemies = append(liveEnemies, em)
				}
			}
			if len(liveEnemies) > 0 {
				fireIdx := rs.Fire40202Count
				rs.Fire40202Count++
				idx := 0
				if len(liveEnemies) > 1 {
					drawn := e.rollUniformIndexLocked(actor, int32(len(liveEnemies)), SkillFWRollAxisTargetSelection, "rogue:40202:target", "rogue:40202", uint16(fireIdx+1))
					if drawn >= 0 && int(drawn) < len(liveEnemies) {
						idx = int(drawn)
					}
				}
				tgt := liveEnemies[idx]
				if t >= 2 {
					e.rogueApplyStateLocked(tgt, buffStateBurn, 2, actor)
					e.rogueApplyStateLocked(tgt, buffStateElectric, 1, actor)
					e.rogueApplyStateLocked(tgt, buffStateElectric, 1, actor)
				} else if fireIdx%2 == 0 {
					e.rogueApplyStateLocked(tgt, buffStateBurn, 2, actor)
				} else {
					e.rogueApplyStateLocked(tgt, buffStateElectric, 1, actor)
					e.rogueApplyStateLocked(tgt, buffStateElectric, 1, actor)
				}
			}
		}
	}
	// 401002: 诅咒奇物：回合开始 25% 概率己方全体降防
	if rs.CoreSet[401002] && e.rogueRollPctLocked(actor, 25.0, "rogue:401002:defdown") {
		for _, f := range e.rogueAllyFightersLocked() {
			e.rogueApplyStateLocked(f, rogueStateDefDown, 1, actor)
		}
	}
}

// rogueDamageAmpLocked 返回 Rogue 祝福与奇物赋予攻方的伤害倍率与固定附加伤害（在 skillfw_live_effects 消费）。
func (e *CombatEngine) rogueDamageAmpLocked(actor, target *CombatFighter, sk *CombatSkill, isExtraAction bool, dmgType int32) (mul float64, flatAdd int32) {
	return e.rogueDamageAmpWithModeLocked(actor, target, sk, isExtraAction, e.executingCounter, e.executingAssist, dmgType)
}

func (e *CombatEngine) rogueDamageAmpWithModeLocked(actor, target *CombatFighter, sk *CombatSkill, isExtraAction, isCounter, isAssist bool, dmgType int32) (mul float64, flatAdd int32) {
	mul = 1.0
	rs := e.rogueMod
	if rs == nil || actor == nil || target == nil {
		return mul, 0
	}
	if actor.Side != e.playerSide {
		return mul, 0
	}
	nonBasic := isNonBasicSkill(sk)
	// 10301: 强化攻击每层使非普攻伤害+10%（上限 5 层=+50%）；T2 额外固定 +20%（满层 +70%，非每层+20%）
	if t, ok := rs.tier(10301); ok && nonBasic {
		bonus := float64(rs.EmpowerStacks[actor]) * 0.10
		if t == 2 {
			bonus += 0.20
		}
		if bonus > 0 {
			mul *= 1.0 + bonus
		}
	}
	// 20103: 追加攻击伤害+12/18%（排除反击与援助）
	if t, ok := rs.tier(20103); ok && isExtraAction && !isCounter && !isAssist {
		if t >= 1 {
			mul *= 1.18
		} else {
			mul *= 1.12
		}
	}
	// 20104: 反击伤害+12/18%（20302 T2 额外提升倍率，T3 额外附加最大生命伤害）
	if t, ok := rs.tier(20104); ok && isCounter {
		if t >= 1 {
			mul *= 1.18
		} else {
			mul *= 1.12
		}
	}
	if t, ok := rs.tier(20302); ok && isCounter {
		if t == 2 {
			mul *= 1.318
		} else if t >= 3 {
			flatAdd += int32(float64(actor.EffectiveMaxHP()) * 0.106)
		}
	}
	// 30104: 攻击时获得 30/45% 自身防御力的伤害加成
	if t, ok := rs.tier(30104); ok {
		ratio := 0.30
		if t >= 1 {
			ratio = 0.45
		}
		flatAdd += int32(float64(actor.EffectiveDef()) * ratio)
	}
	// 40204: 目标每个减益状态伤害+5/8%（T2 处于减益时+12% 且同时每层+5%，见 I18nData_Xls_3.lua:28454）
	if t, ok := rs.tier(40204); ok {
		debuffs := t35DebuffCount(target)
		if debuffs > 0 {
			if t >= 2 {
				mul *= 1.0 + 0.12 + 0.05*float64(debuffs)
			} else if t == 1 {
				mul *= 1.0 + 0.08*float64(debuffs)
			} else {
				mul *= 1.0 + 0.05*float64(debuffs)
			}
		}
	}
	// 50201: 攻击额外造成 4.2%（仅 T1: 6.4%）自身最大生命值伤害（封顶 1600，仅 T1: 2400）；
	//        T2 保持 4.2%/1600 并额外按当前生命比例每 1% +0.3% 伤害。
	if t, ok := rs.tier(50201); ok {
		ratio := 0.042
		capVal := int32(1600)
		if t == 1 {
			ratio = 0.064
			capVal = 2400
		}
		hpBonus := int32(float64(actor.EffectiveMaxHP()) * ratio)
		if hpBonus > capVal {
			hpBonus = capVal
		}
		flatAdd += hpBonus
		if t >= 2 && actor.EffectiveMaxHP() > 0 {
			hpPct := float64(actor.HP) * 100.0 / float64(actor.EffectiveMaxHP())
			mul *= 1.0 + hpPct*0.003
		}
	}
	// 101001..101003: 对热熔(1)/苍晶(2)/电磁(3)目标伤害提升 15%
	if (target.Element == 1 && rs.CoreSet[101001]) ||
		(target.Element == 2 && rs.CoreSet[101002]) ||
		(target.Element == 3 && rs.CoreSet[101003]) {
		mul *= 1.15
	}
	// 20105 / 20202 T2 援助攻击伤害加成
	if isAssist {
		mul *= e.rogueAssistDamageMulLocked(actor)
	}
	// 40304 电击转化：4 号位攻击前已消耗目标电击层数，每层 +10.6%（仅 T1:+21.2%）攻击/伤害加成
	if t, ok := rs.tier(40304); ok && actor.Position == 4 {
		if n := rs.Active40304Stacks[target]; n > 0 {
			perStack := 0.106
			if t == 1 {
				perStack = 0.212
			}
			mul *= 1.0 + float64(n)*perStack
			delete(rs.Active40304Stacks, target)
		}
	}
	// 108001 闪避后下回合伤害提升 25%/层（107001 已改由 SkillAllDerived 提供 +100% 暴击率与 +25%/层 暴击伤害）
	if st := rs.Dodge108001Stacks[actor]; st > 0 {
		mul *= 1.0 + 0.25*float64(st)
	}
	return mul, flatAdd
}

// rogueAssistDamageMulLocked 返回 Rogue 援助攻击增伤倍率（20105: +16%/+24%；20202 T2 4号位: +16%）。
func (e *CombatEngine) rogueAssistDamageMulLocked(actor *CombatFighter) float64 {
	rs := e.rogueMod
	if rs == nil || actor == nil || actor.Side != e.playerSide {
		return 1.0
	}
	mul := 1.0
	if t, ok := rs.tier(20105); ok {
		if t >= 1 {
			mul *= 1.24
		} else {
			mul *= 1.16
		}
	}
	if t, ok := rs.tier(20202); ok && t >= 2 && actor.Position == 4 {
		mul *= 1.16
	}
	return mul
}

// rogueSync107001StacksLocked 同步 107001 骑士面具层数到派生属性：
// 被暴击后获得 +100% 暴击率（+10000 万分比）与每层 +25% 暴击伤害（+250 千分比，最多 4 层）。
func (e *CombatEngine) rogueSync107001StacksLocked(f *CombatFighter) {
	if e == nil || e.rogueMod == nil || f == nil {
		return
	}
	st := e.rogueMod.Crit107001Stacks[f]
	if st <= 0 {
		wbDropDerivedTagLocked(f, rogue107001DerivedTag)
		return
	}
	if st > 4 {
		st = 4
	}
	wbSetDerivedTagLocked(f, rogue107001DerivedTag, []AttrModifier{
		{Enum: config.BuffAttrCrit, Value: 10000},
		{Enum: config.BuffAttrCritMul, Value: st * 250},
	})
}

// rogueConsume40304PreHitLocked 在 4 号位玩家攻击前消耗敌方目标的全部电击状态（最多计 5 层）。
func (e *CombatEngine) rogueConsume40304PreHitLocked(actor, target *CombatFighter) {
	rs := e.rogueMod
	if rs == nil || actor == nil || target == nil || target.IsDead || actor.Side != e.playerSide || actor.Position != 4 || target.Side == actor.Side {
		return
	}
	if _, ok := rs.tier(40304); !ok {
		return
	}
	count := rogueCountElectricStacks(target)
	if count <= 0 {
		delete(rs.Active40304Stacks, target)
		return
	}
	e.removeFighterBuffsLocked(target, "rogue:40304:consume", func(b *CombatBuff) bool {
		return b != nil && isElectricBuffState(b.StateID)
	})
	if count > 5 {
		count = 5
	}
	rs.Active40304Stacks[target] = count
}

// rogue40304PiercedDefLocked 应用 40304 消耗电击层数带来的额外防御贯穿（每层 15%，T2+ 每层 20%，最多 5 层）。
func (e *CombatEngine) rogue40304PiercedDefLocked(actor, target *CombatFighter, eDef int32) int32 {
	rs := e.rogueMod
	if rs == nil || actor == nil || target == nil || eDef <= 0 || actor.Side != e.playerSide || actor.Position != 4 {
		return eDef
	}
	t, ok := rs.tier(40304)
	if !ok {
		return eDef
	}
	n := rs.Active40304Stacks[target]
	if n <= 0 {
		return eDef
	}
	perStack := 0.15
	if t >= 2 {
		perStack = 0.20
	}
	pierce := float64(n) * perStack
	if pierce > 1.0 {
		pierce = 1.0
	}
	got := int32(math.Round(float64(eDef) * (1.0 - pierce)))
	if got < 0 {
		return 0
	}
	return got
}

// rogueIncomingDRLocked 计算玩家方目标受击时的 Rogue 减伤比例 [0, 0.85]。
func (e *CombatEngine) rogueIncomingDRLocked(target, attacker *CombatFighter) float64 {
	rs := e.rogueMod
	if rs == nil || target == nil || target.Side != e.playerSide {
		return 0
	}
	dr := 0.0
	// 10103: 必杀技可用时获得 8/12% 减伤
	if t, ok := rs.tier(10103); ok {
		if sk3 := target.Skills[3]; sk3 != nil && sk3.CurrentCD <= 0 {
			if t >= 1 {
				dr += 0.12
			} else {
				dr += 0.08
			}
		}
	}
	// 40203: 若场上有敌方处于烧伤，减伤 16%（仅 T1: 24%；T2 保持 16% 并推进 6% 行动条）
	if t, ok := rs.tier(40203); ok && e.rogueAnyEnemyHasBurnLocked() {
		if t == 1 {
			dr += 0.24
		} else {
			dr += 0.16
		}
	}
	// 50104: 自身生命高于 90% 时减伤 10/15%
	if t, ok := rs.tier(50104); ok && target.EffectiveMaxHP() > 0 && int64(target.HP)*100 > int64(target.EffectiveMaxHP())*90 {
		if t >= 1 {
			dr += 0.15
		} else {
			dr += 0.10
		}
	}
	// 102001..102003: 受到热熔/苍晶/电磁目标伤害降低 15%
	if attacker != nil && ((attacker.Element == 1 && rs.CoreSet[102001]) ||
		(attacker.Element == 2 && rs.CoreSet[102002]) ||
		(attacker.Element == 3 && rs.CoreSet[102003])) {
		dr += 0.15
	}
	if dr > 0.85 {
		dr = 0.85
	}
	return dr
}

func (e *CombatEngine) rogueAnyEnemyHasBurnLocked() bool {
	for _, em := range e.Enemies {
		if em != nil && !em.IsDead && rogueCountBurnStacks(em) > 0 {
			return true
		}
	}
	return false
}

func (e *CombatEngine) rogueAnyEnemyHasElectricLocked() bool {
	for _, em := range e.Enemies {
		if em != nil && !em.IsDead && rogueCountElectricStacks(em) > 0 {
			return true
		}
	}
	return false
}

func rogueCountBurnStacks(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	var n int32
	for _, b := range f.Buffs {
		if b != nil && isBurnBuffState(b.StateID) {
			n++
		}
	}
	return n
}

func rogueCountElectricStacks(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	var n int32
	for _, b := range f.Buffs {
		if b != nil && isElectricBuffState(b.StateID) {
			n++
		}
	}
	return n
}

func rogueFighterHasDOT(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b != nil && isDOTBuffState(b.StateID) {
			return true
		}
	}
	return false
}

func rogueDefAdditionalDamage(raw float64, defender *CombatFighter, ignoreDef bool) int32 {
	if raw <= 0 || defender == nil {
		return 0
	}
	if ignoreDef {
		return FinalizeMitigatedDamage(raw, RoundTrunc, true)
	}
	mit := DefenseMitigation(float64(defender.EffectiveDef()))
	return FinalizeMitigatedDamage(raw*mit, RoundTrunc, true)
}

func (e *CombatEngine) rogueDetonateBurnLocked(actor, target *CombatFighter, factor float64, res *SkillExecutionResult) int32 {
	if e == nil || actor == nil || target == nil || target.IsDead || factor <= 0 {
		return 0
	}
	// Ensure any burn buff without a snapshot falls back to current actor ATK so detonation never silently yields 0.
	fallbackAtk := actor.EffectiveAtk()
	for _, b := range target.Buffs {
		if b != nil && isBurnBuffState(b.StateID) && b.SourceAtkSnapshot <= 0 && fallbackAtk > 0 {
			b.SourceAtkSnapshot = fallbackAtk
		}
	}
	return skillFullDetonateDOTLocked(e, actor, target, isBurnBuffState, 0, factor, res)
}

func (e *CombatEngine) rogueSync40302BurnAtkLocked(f *CombatFighter) {
	if e == nil || e.rogueMod == nil || f == nil {
		return
	}
	st := e.rogueMod.BurnAtkStacks[f]
	if st <= 0 {
		wbDropDerivedTagLocked(f, rogue40302DerivedTag)
		return
	}
	if st > 10 {
		st = 10
	}
	wbSetDerivedTagLocked(f, rogue40302DerivedTag, []AttrModifier{
		{Enum: config.BuffAttrAtkVary, Value: st * 30},
	})
}

// rogueOnHitTakenLocked 保留既有 6 参签名，内部委托完整版（含护盾吸收、偏斜与 6018 结果通道）。
func (e *CombatEngine) rogueOnHitTakenLocked(target, attacker *CombatFighter, dmg int32, isAOE, wasCrit, dodged bool) {
	e.rogueOnHitTakenWithDetailsLocked(target, attacker, dmg, 0, isAOE, wasCrit, dodged, false, e.currentCastResultLocked())
}

// rogueOnHitTakenWithDetailsLocked 在玩家单位受击结算伤害后触发反伤/烧伤/回血/拉条。
func (e *CombatEngine) rogueOnHitTakenWithDetailsLocked(target, attacker *CombatFighter, hpDmg, shieldAbsorb int32, isAOE, wasCrit, dodged, deflected bool, res *SkillExecutionResult) {
	rs := e.rogueMod
	if rs == nil || target == nil || target.Side != e.playerSide {
		return
	}
	if dodged || deflected {
		if rs.CoreSet[108001] {
			if rs.Dodge108001Stacks[target] < 4 {
				rs.Dodge108001Stacks[target]++
			}
			rs.Dodge108001GainTurn[target] = e.roundStartTurnID
		}
		if dodged {
			return
		}
	}
	if wasCrit && rs.CoreSet[107001] {
		if rs.Crit107001Stacks[target] < 4 {
			rs.Crit107001Stacks[target]++
		}
		rs.Crit107001GainTurn[target] = e.roundStartTurnID
		e.rogueSync107001StacksLocked(target)
	}
	if !target.IsDead {
		// 40103 受击回防·火：受击后若有敌方处于烧伤，50/75% 赋予自身〈防御力上升〉1 回合
		if t, ok := rs.tier(40103); ok && e.rogueAnyEnemyHasBurnLocked() {
			ch := 50.0
			if t >= 1 {
				ch = 75.0
			}
			if e.rogueRollPctLocked(target, ch, "rogue:40103:defup") {
				e.rogueApplyStateLocked(target, rogueStateDefUp, 1, target)
			}
		}
		// 40104 受击提速·电：受击后若有敌方处于电击，50/75% 赋予自身〈速度上升〉1 回合
		if t, ok := rs.tier(40104); ok && e.rogueAnyEnemyHasElectricLocked() {
			ch := 50.0
			if t >= 1 {
				ch = 75.0
			}
			if e.rogueRollPctLocked(target, ch, "rogue:40104:spdup") {
				e.rogueApplyStateLocked(target, rogueStateSpdUp, 1, target)
			}
		}
		// 30103: 受击 30/45% 赋予自身防御上升
		if t, ok := rs.tier(30103); ok {
			ch := 30.0
			if t >= 1 {
				ch = 45.0
			}
			if e.rogueRollPctLocked(target, ch, "rogue:30103:defup") {
				e.rogueApplyStateLocked(target, rogueStateDefUp, 1, target)
			}
		}
		// 30202: 受击推进自身行动条 5%（T1单体/T2群体+5%）
		if t, ok := rs.tier(30202); ok {
			adv := float32(0.05)
			if (t == 1 && !isAOE) || (t >= 2 && isAOE) {
				adv += 0.05
			}
			e.addProceedingLocked(target, adv)
		}
		// 40203 T2: 同时推进自身行动条 6%
		if t, ok := rs.tier(40203); ok && t >= 2 && e.rogueAnyEnemyHasBurnLocked() {
			e.addProceedingLocked(target, 0.06)
		}
		// 401003: 诅咒奇物：被攻击减少 10% 行动条
		if rs.CoreSet[401003] {
			e.addProceedingLocked(target, -0.10)
		}
		// 50103: 受击后生命低于 50% 恢复 20/30%（每场 1 次）
		if t, ok := rs.tier(50103); ok && !rs.Heal50103Used[target] && target.EffectiveMaxHP() > 0 && int64(target.HP)*2 < int64(target.EffectiveMaxHP()) {
			rs.Heal50103Used[target] = true
			pct := 0.20
			if t >= 1 {
				pct = 0.30
			}
			e.rogueHealFighterLocked(target, int32(float64(target.EffectiveMaxHP())*pct))
		}
		// 50302: 受击恢复自身 6%（T1/T2: 10%；T3 保持 6% 且不给友方回血）；仅 T2 额外为友方回 3%
		if t, ok := rs.tier(50302); ok {
			pct := 0.06
			if t == 1 || t == 2 {
				pct = 0.10
			}
			e.rogueHealFighterLocked(target, int32(float64(target.EffectiveMaxHP())*pct))
			if t == 2 {
				for _, ally := range e.rogueAllyFightersLocked() {
					if ally != target {
						e.rogueHealFighterLocked(ally, int32(float64(target.EffectiveMaxHP())*0.03))
					}
				}
			}
		}
	}

	// 受击追加伤 / 挂烧伤（护盾全吸收仍视为受到攻击，触发 30301 与 40205）
	hitLanded := hpDmg > 0 || shieldAbsorb > 0
	if attacker != nil && !attacker.IsDead && hitLanded {
		// 30301: 受击对攻击者造成 100/150% 自身防御追加伤害（仅 T2 无视防御贯穿；T3 全敌 75% 追加伤害）
		if t, ok := rs.tier(30301); ok {
			ratio := 1.0
			if t == 1 {
				ratio = 1.5
			}
			ignoreDef := t == 2
			if t >= 3 {
				raw := float64(target.EffectiveDef()) * 0.75
				for _, pos := range combatPositions() {
					if em := e.Enemies[pos]; em != nil && !em.IsDead {
						refDmg := rogueDefAdditionalDamage(raw, em, false)
						e.rogueApplyDirectDamageWithResLocked(em, refDmg, res)
					}
				}
			} else {
				refDmg := rogueDefAdditionalDamage(float64(target.EffectiveDef())*ratio, attacker, ignoreDef)
				e.rogueApplyDirectDamageWithResLocked(attacker, refDmg, res)
			}
		}
		// 40205: 受击 70%（仅 T1: 100%）对攻击者造成烧伤（每回合1次，仅 T2 不限且概率保持 70%）
		if t, ok := rs.tier(40205); ok {
			if t >= 2 || rs.BurnCounter40205Rd[target] != e.Round {
				ch := 70.0
				if t == 1 {
					ch = 100.0
				}
				if e.rogueRollPctLocked(target, ch, "rogue:40205:burn") {
					rs.BurnCounter40205Rd[target] = e.Round
					e.rogueApplyStateLocked(attacker, buffStateBurn, 1, target)
				}
			}
		}
	}

	// 反射受到的伤害（50301 / 103002）
	if attacker != nil && !attacker.IsDead && hpDmg > 0 {
		// 50301: 反射 15/25% 受到伤害
		if t, ok := rs.tier(50301); ok {
			ratio := 0.15
			if t >= 3 {
				ratio = 0.25
			}
			e.rogueApplyDirectDamageWithResLocked(attacker, int32(float64(hpDmg)*ratio), res)
		}
		// 103002: 我方防卫职业（Career==3）承受伤害 20% 回敬对手
		if rs.CoreSet[103002] {
			if cfg := config.GetConfigManager(); cfg != nil {
				if ag, ok := cfg.GetArmorGirl(target.ID); ok && ag != nil && ag.Career == 3 {
					e.rogueApplyDirectDamageWithResLocked(attacker, int32(float64(hpDmg)*0.20), res)
				}
			}
		}
	}
}

func (e *CombatEngine) rogueApplyDirectDamageLocked(tgt *CombatFighter, dmg int32) {
	e.rogueApplyDirectDamageWithResLocked(tgt, dmg, e.currentCastResultLocked())
}

func (e *CombatEngine) rogueApplyDirectDamageWithResLocked(tgt *CombatFighter, dmg int32, res *SkillExecutionResult) {
	if tgt == nil || tgt.IsDead || dmg <= 0 {
		return
	}
	if e.damageNullifiedLocked(tgt) || e.supportDamageImmuneLocked(tgt) {
		return
	}
	shieldAbsorb, remain := e.absorbShieldLocked(tgt, dmg, "rogue")
	hpBefore := tgt.HP
	lifeBefore := tgt.Life
	if remain > 0 {
		tgt.HP -= remain
		if tgt.HP <= 0 {
			tgt.HP = 0
			wasAlive := !tgt.IsDead
			tgt.IsDead = true
			counted := e.registerKillLocked(tgt, wasAlive)
			stillDead := e.finishDeathLocked(tgt, wasAlive, counted)
			if stillDead && res != nil {
				skillFullAppendDeadUnitLocked(res, tgt)
			}
		}
	}
	wireHP := tgt.HP
	wireShield := tgt.Shield
	hpLoss := hpBefore - tgt.HP
	if !tgt.IsDead && tgt.Life != lifeBefore {
		wireHP = 0
		wireShield = 0
		hpLoss = hpBefore
	}
	if hpLoss > 0 {
		e.removeDowntimeOnDamageLocked(tgt)
	}
	damageTrace{
		Engine: e, Source: "rogue", Target: tgt, DmgType: DmgTypeOrdinary,
		ShieldAbsorb: shieldAbsorb, HpBefore: hpBefore, HpAfter: wireHP,
	}.emit()
	totalApplied := hpLoss + shieldAbsorb
	if totalApplied > 0 {
		e.queueBuffEffectLocked(buffEffectWire{
			Side:     string(tgt.Side),
			Pos:      tgt.Position,
			EffectID: genericHPCostBuffEffectID,
			Param1:   float32(totalApplied),
			Param2:   float32(wireHP),
			Param3:   float32(wireShield),
		})
	}
}

// rogueOnSingleHitExtraLocked 为 t60 常规反击/援助/追击单段攻击补齐施法后与受击后 Rogue 效果。
func (e *CombatEngine) rogueOnSingleHitExtraLocked(actor, target *CombatFighter, sk *CombatSkill, dmg int32, isCounter, isAssist, critOccurred bool, res *SkillExecutionResult) {
	rs := e.rogueMod
	if rs == nil || actor == nil || target == nil {
		return
	}
	if actor.Side == e.playerSide && !actor.IsDead {
		nonBasic := isNonBasicSkill(sk)
		basicActive := sk != nil && !sk.IsPassive && !nonBasic
		if basicActive {
			if t, ok := rs.tier(10301); ok && t >= 3 {
				cur := rs.EmpowerStacks[actor] + 1
				if cur > 5 {
					cur = 5
				}
				rs.EmpowerStacks[actor] = cur
				e.rogueSyncEmpowerBuffLocked(actor, cur)
			}
		} else if nonBasic {
			if t, ok := rs.tier(10302); ok && t == 1 && e.rogueRollPctLocked(actor, 50.0, "rogue:10302:cd") {
				if sk3 := actor.Skills[3]; sk3 != nil && !sk3.IsPassive {
					sk3.CurrentCD -= 2
					if sk3.CurrentCD < 0 {
						sk3.CurrentCD = 0
					}
					e.rogueSyncSkillCooldownLocked(res, actor, sk3)
				}
			}
		}
		if t, ok := rs.tier(20201); ok {
			adv := float32(0.05)
			if t == 1 {
				adv = 0.08
			} else if t >= 2 && critOccurred {
				adv += 0.05
			}
			e.addProceedingLocked(actor, adv)
		}
		if t, ok := rs.tier(20203); ok && ((!isCounter && !isAssist) || (t >= 2 && !isAssist)) {
			pct := 0.16
			if t == 1 {
				pct = 0.24
			}
			e.rogueHealFighterLocked(actor, int32(float64(actor.EffectiveAtk())*pct))
		}
		if t, ok := rs.tier(20204); ok && (isCounter || (t >= 2 && !isAssist)) {
			pct := 0.05
			if t == 1 {
				pct = 0.08
			}
			e.rogueHealFighterLocked(actor, int32(float64(actor.EffectiveMaxHP())*pct))
		}
		if t, ok := rs.tier(20205); ok && critOccurred && rs.Crit20205LastRd != e.Round {
			rs.Crit20205LastRd = e.Round
			ch := 50.0
			adv := float32(0.05)
			if t == 1 {
				adv = 0.08
			} else if t >= 2 {
				ch = 75.0
			}
			if e.rogueRollPctLocked(actor, ch, "rogue:20205:adv") {
				for _, ally := range e.rogueAllyFightersLocked() {
					e.addProceedingLocked(ally, adv)
				}
			}
		}
		if t, ok := rs.tier(50302); ok && t >= 3 {
			e.rogueHealFighterLocked(actor, int32(float64(actor.EffectiveMaxHP())*0.06))
		}
		if !target.IsDead && target.Side != actor.Side {
			if t, ok := rs.tier(40105); ok {
				ch := 50.0
				if t >= 1 {
					ch = 75.0
				}
				if e.rogueRollPctOrdinalLocked(target, ch, "rogue:40105:resdown", uint16(target.Position)) {
					e.rogueApplyStateLocked(target, rogueStateResDown, 1, actor)
				}
			}
			if rogueFighterHasDOT(target) {
				if t, ok := rs.tier(40106); ok {
					pb := float32(0.05)
					if t >= 1 {
						pb = 0.08
					}
					e.addProceedingLocked(target, -pb)
				}
				if t, ok := rs.tier(40206); ok {
					if t >= 2 {
						e.rogueApplyStateLocked(actor, rogueStateHot, 1, actor)
					} else {
						pct := 0.05
						if t == 1 {
							pct = 0.08
						}
						e.rogueHealFighterLocked(actor, int32(float64(actor.EffectiveMaxHP())*pct))
					}
				}
			}
		}
	}
}

// rogueOnPostCastLocked 保留既有 6 参签名，内部委托完整版并接入当前施法结果通道。
func (e *CombatEngine) rogueOnPostCastLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, directKills int32, isExtraAction bool, critOccurred bool) {
	e.rogueOnPostCastWithResLocked(actor, sk, targets, directKills, isExtraAction, critOccurred, e.currentCastResultLocked())
}

// rogueOnPostCastWithResLocked 在施法收尾（清零 Proceeding 之后）结算全部施法后及回合结束 Rogue 效果。
func (e *CombatEngine) rogueOnPostCastWithResLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, directKills int32, isExtraAction bool, critOccurred bool, res *SkillExecutionResult) {
	rs := e.rogueMod
	if rs == nil || actor == nil || actor.Side != e.playerSide {
		return
	}
	nonBasic := isNonBasicSkill(sk)
	basicActive := sk != nil && !sk.IsPassive && !nonBasic
	isAttackSkill := rogueIsAttackCast(actor, sk, targets)

	// 10104..10302: 非普攻技能后效果
	if nonBasic && !actor.IsDead {
		if t, ok := rs.tier(10104); ok {
			adv := float32(0.08)
			if t >= 1 {
				adv = 0.12
			}
			e.addProceedingLocked(actor, adv)
		}
		if t, ok := rs.tier(10105); ok {
			ratio := 0.50
			if t >= 1 {
				ratio = 0.75
			}
			sh := int32(float64(actor.EffectiveAtk()) * ratio)
			if sh > 0 {
				e.applyBuffLocked(actor.Side, actor.Position, ShieldBuffSpec(buffStateShield, 1, sh, "rogue:10105"))
			}
		}
		if t, ok := rs.tier(10106); ok {
			pbRatio := float32(0.10)
			if t >= 1 {
				pbRatio = 0.15
			}
			for _, tgt := range targets {
				if tgt != nil && !tgt.IsDead && tgt.Side != actor.Side {
					e.addProceedingLocked(tgt, -pbRatio)
				}
			}
		}
		if t, ok := rs.tier(10201); ok {
			dur := int32(1)
			if t == 1 {
				dur = 2
			}
			e.rogueApplyStateLocked(actor, rogueStateEffUp, dur, actor)
			if t >= 2 {
				e.rogueApplyStateLocked(actor, rogueStateHitUp, 1, actor)
			}
		}
		// 10202: I18nData_Xls_3.lua:28345-28347 -> T0=速度上升1t, T1=速度大幅上升1t, T2=速度上升2t
		if t, ok := rs.tier(10202); ok {
			if t == 1 {
				e.rogueApplyStateLocked(actor, rogueStateSpdUpL, 1, actor)
			} else {
				dur := int32(1)
				if t >= 2 {
					dur = 2
				}
				e.rogueApplyStateLocked(actor, rogueStateSpdUp, dur, actor)
			}
		}
		if t, ok := rs.tier(10203); ok {
			dur := int32(1)
			if t == 1 {
				dur = 2
			}
			e.rogueApplyStateLocked(actor, rogueStateAtkUp, dur, actor)
			if t >= 2 {
				e.rogueApplyStateLocked(actor, rogueStateCritUp, 1, actor)
			}
		}
		// 10204: I18nData_Xls_3.lua:28351-28353 -> T0=防御力上升1t, T1=防御大幅上升1t, T2=防御力上升2t
		if t, ok := rs.tier(10204); ok {
			if t == 1 {
				e.rogueApplyStateLocked(actor, rogueStateDefUpL, 1, actor)
			} else {
				dur := int32(1)
				if t >= 2 {
					dur = 2
				}
				e.rogueApplyStateLocked(actor, rogueStateDefUp, dur, actor)
			}
		}
		if t, ok := rs.tier(10205); ok {
			dur := int32(1)
			if t == 1 {
				dur = 2
			}
			e.rogueApplyStateLocked(actor, rogueStatePierce, dur, actor)
			if t >= 2 {
				e.rogueApplyStateLocked(actor, rogueStateCritDmgUp, 1, actor)
			}
		}
		if t, ok := rs.tier(10301); ok {
			add := int32(1)
			if t == 1 {
				add = 2
			}
			cur := rs.EmpowerStacks[actor] + add
			if cur > 5 {
				cur = 5
			}
			rs.EmpowerStacks[actor] = cur
			e.rogueSyncEmpowerBuffLocked(actor, cur)
		}
		if t, ok := rs.tier(10302); ok {
			chance := 50.0
			cdDec := int32(2)
			if t == 2 {
				chance = 100.0
			} else if t >= 3 {
				cdDec = 5
			}
			if (!isExtraAction || t == 1) && e.rogueRollPctLocked(actor, chance, "rogue:10302:cd") {
				if sk3 := actor.Skills[3]; sk3 != nil && !sk3.IsPassive {
					before := sk3.CurrentCD
					sk3.CurrentCD -= cdDec
					if sk3.CurrentCD < 0 {
						sk3.CurrentCD = 0
					}
					if sk3.CurrentCD != before {
						e.rogueSyncSkillCooldownLocked(res, actor, sk3)
					}
				}
			}
		}
		// 103003: 我方战术职业释放非普攻后推进我方全体行动条 20%
		if rs.CoreSet[103003] {
			if cfg := config.GetConfigManager(); cfg != nil {
				if ag, ok := cfg.GetArmorGirl(actor.ID); ok && ag != nil && ag.Career == 4 {
					for _, ally := range e.rogueAllyFightersLocked() {
						e.addProceedingLocked(ally, 0.20)
					}
				}
			}
		}
	} else if basicActive && !actor.IsDead {
		if t, ok := rs.tier(10301); ok && t >= 3 {
			cur := rs.EmpowerStacks[actor] + 1
			if cur > 5 {
				cur = 5
			}
			rs.EmpowerStacks[actor] = cur
			e.rogueSyncEmpowerBuffLocked(actor, cur)
		}
	}

	// 103001: 攻击击杀目标后为自身清空全部冷却
	if rs.CoreSet[103001] && directKills > 0 && !actor.IsDead {
		for _, slot := range skillFWLiveFighterSlots(actor) {
			s := actor.Skills[slot]
			if s != nil && !s.IsPassive {
				before := s.CurrentCD
				s.CurrentCD = 0
				if before > 0 || s.Cooldown > 0 {
					e.rogueSyncSkillCooldownLocked(res, actor, s)
				}
			}
		}
	}

	// 20201 / 20203 / 20204: 额外行动推进/回血（各分支互斥）
	if isExtraAction && !actor.IsDead {
		if t, ok := rs.tier(20201); ok {
			adv := float32(0.05)
			if t == 1 {
				adv = 0.08
			} else if t >= 2 && critOccurred {
				adv += 0.05
			}
			e.addProceedingLocked(actor, adv)
		}
		if t, ok := rs.tier(20203); ok && ((!e.executingCounter && !e.executingAssist) || (t >= 2 && !e.executingAssist)) {
			pct := 0.16
			if t == 1 {
				pct = 0.24
			}
			e.rogueHealFighterLocked(actor, int32(float64(actor.EffectiveAtk())*pct))
		}
		if t, ok := rs.tier(20204); ok && (e.executingCounter || (t >= 2 && !e.executingAssist)) {
			pct := 0.05
			if t == 1 {
				pct = 0.08
			}
			e.rogueHealFighterLocked(actor, int32(float64(actor.EffectiveMaxHP())*pct))
		}
	}

	// 20205: 暴击时 50%（仅 T2: 75%）推进全体行动条 5%（仅 T1: 8%）（每回合1次，各分支互斥）
	if t, ok := rs.tier(20205); ok && isAttackSkill && critOccurred && rs.Crit20205LastRd != e.Round {
		rs.Crit20205LastRd = e.Round
		ch := 50.0
		adv := float32(0.05)
		if t == 1 {
			adv = 0.08
		} else if t >= 2 {
			ch = 75.0
		}
		if e.rogueRollPctLocked(actor, ch, "rogue:20205:adv") {
			for _, ally := range e.rogueAllyFightersLocked() {
				e.addProceedingLocked(ally, adv)
			}
		}
	}

	// 攻击敌方后附带减益/推条/回血（30302, 30303, 40105, 40106, 40206, 40301, 40302, 50302 T3）
	if isAttackSkill && !actor.IsDead {
		firstLivingEnemy := func() *CombatFighter {
			for _, tgt := range targets {
				if tgt != nil && !tgt.IsDead && tgt.Side != actor.Side {
					return tgt
				}
			}
			return nil
		}
		if t, ok := rs.tier(30302); ok {
			ratio := 1.0
			if t == 1 {
				ratio = 1.5
			}
			ignoreDef := t == 2
			if t >= 3 {
				raw := float64(actor.EffectiveDef()) * 0.75
				for _, pos := range combatPositions() {
					if em := e.Enemies[pos]; em != nil && !em.IsDead {
						extra := rogueDefAdditionalDamage(raw, em, false)
						e.rogueApplyDirectDamageWithResLocked(em, extra, res)
					}
				}
			} else if tgt := firstLivingEnemy(); tgt != nil {
				extra := rogueDefAdditionalDamage(float64(actor.EffectiveDef())*ratio, tgt, ignoreDef)
				e.rogueApplyDirectDamageWithResLocked(tgt, extra, res)
			}
		}
		if t, ok := rs.tier(30303); ok && actor.Shield > 0 {
			ratio := 1.0
			if t == 1 {
				ratio = 1.5
			} else if t == 2 {
				ratio = 3.0
			}
			extra := int32(float64(actor.Shield) * ratio)
			if t >= 3 {
				extra = int32(float64(actor.Shield) * 0.75)
				for _, pos := range combatPositions() {
					if em := e.Enemies[pos]; em != nil && !em.IsDead {
						e.rogueApplyDirectDamageWithResLocked(em, extra, res)
					}
				}
			} else if tgt := firstLivingEnemy(); tgt != nil {
				e.rogueApplyDirectDamageWithResLocked(tgt, extra, res)
			}
			if t == 2 && actor.Shield > 0 {
				shieldBefore := actor.Shield
				actor.Shield = 0
				actor.ShieldBuffBacked = 0
				e.clipShieldBuffsLocked(actor)
				e.purgeBrokenShieldBuffsLocked(actor, "rogue_shatter")
				e.logShieldEventLocked("clear", actor, shieldBefore, 0, 0, "rogue_shatter")
				e.queueBuffEffectLocked(buffEffectWire{
					Side:     string(actor.Side),
					Pos:      actor.Position,
					EffectID: PseudoBuffEffectShield,
					Param1:   0,
				})
			}
		}
		if t, ok := rs.tier(50302); ok && t >= 3 {
			e.rogueHealFighterLocked(actor, int32(float64(actor.EffectiveMaxHP())*0.06))
		}
		anyTargetHasDOT := false
		for _, tgt := range targets {
			if tgt == nil || tgt.Side == actor.Side {
				continue
			}
			if t, ok := rs.tier(40105); ok && !tgt.IsDead {
				ch := 50.0
				if t >= 1 {
					ch = 75.0
				}
				if e.rogueRollPctOrdinalLocked(tgt, ch, "rogue:40105:resdown", uint16(tgt.Position)) {
					e.rogueApplyStateLocked(tgt, rogueStateResDown, 1, actor)
				}
			}
			hasDOT := rogueFighterHasDOT(tgt)
			if hasDOT {
				anyTargetHasDOT = true
				if t, ok := rs.tier(40106); ok && !tgt.IsDead {
					pb := float32(0.05)
					if t >= 1 {
						pb = 0.08
					}
					e.addProceedingLocked(tgt, -pb)
				}
			}
			burnCnt := rogueCountBurnStacks(tgt)
			if burnCnt > 0 {
				if t, ok := rs.tier(40302); ok {
					if !tgt.IsDead {
						detFactor := 1.0
						if t == 1 {
							detFactor = 1.5
						}
						e.rogueDetonateBurnLocked(actor, tgt, detFactor, res)
					}
					if t >= 2 && rs.BurnAtkStacks[actor] < 10 {
						rs.BurnAtkStacks[actor]++
						e.rogueSync40302BurnAtkLocked(actor)
					}
				}
				// 40301 烧伤重置：
				//   - T1：每个烧伤造成 31.8% 自身攻击力追加伤害（最多计 5 个）
				//   - T2：对目标造成〈防御力下降〉1 回合
				//   - 〈烧伤重置〉持有者单体攻击后：清除全部烧伤并重施不可清除〈烧伤〉2 回合（最多 4 个）
				if t, ok := rs.tier(40301); ok {
					if t == 1 && !tgt.IsDead {
						capped := min32(burnCnt, 5)
						bonusDmg := int32(float64(actor.EffectiveAtk()) * 0.318 * float64(capped))
						e.rogueApplyDirectDamageWithResLocked(tgt, bonusDmg, res)
					}
					if t >= 2 && !tgt.IsDead {
						e.rogueApplyStateLocked(tgt, rogueStateDefDown, 1, actor)
					}
					isSingle := sk == nil || !t261IsGroupAttack(sk, sk.TargetAmount)
					if isSingle && !tgt.IsDead && actor.HasBuff(rogueStateBurnReset) {
						reapply := min32(burnCnt, 4)
						e.removeFighterBuffsLocked(tgt, "rogue:40301:reset", func(b *CombatBuff) bool {
							return b != nil && isBurnBuffState(b.StateID)
						})
						for i := int32(0); i < reapply; i++ {
							e.rogueApplyStateLocked(tgt, rogueStateBurnUnchanging, 2, actor)
						}
					}
				}
			}
		}
		// 40206: 每次攻击至多触发一次（群体攻击不按命中目标数重复回血）
		if anyTargetHasDOT {
			if t, ok := rs.tier(40206); ok {
				if t >= 2 {
					e.rogueApplyStateLocked(actor, rogueStateHot, 1, actor)
				} else {
					pct := 0.05
					if t == 1 {
						pct = 0.08
					}
					e.rogueHealFighterLocked(actor, int32(float64(actor.EffectiveMaxHP())*pct))
				}
			}
		}
		// 20301 进攻追击概率提升：主动攻击后按概率以普攻进行追加攻击
		//   T0: 40% | T1: 40% (+暴击额外判定1次40%) | T2: 暴击100%否则40% | T3+: 60%
		if t, ok := rs.tier(20301); ok && !isExtraAction && !e.executingCounter && !e.executingAssist {
			if basic := actor.Skills[1]; basic != nil && !basic.IsPassive {
				if actorRef, okRef := e.SkillFWLiveLocked().LiveActorRefLocked(actor); okRef {
					var chances []float64
					switch {
					case t >= 3:
						chances = []float64{60.0}
					case t == 2:
						if critOccurred {
							chances = []float64{100.0}
						} else {
							chances = []float64{40.0}
						}
					case t == 1:
						chances = []float64{40.0}
						if critOccurred {
							chances = append(chances, 40.0)
						}
					default:
						chances = []float64{40.0}
					}
					for i, ch := range chances {
						if actor.IsDead {
							break
						}
						if !e.rogueRollPctOrdinalLocked(actor, ch, "rogue:20301:chase", uint16(i+1)) {
							continue
						}
						var chaseTarget *CombatFighter
						for _, tgt := range targets {
							if tgt != nil && !tgt.IsDead && tgt.Side != actor.Side {
								chaseTarget = tgt
								break
							}
						}
						if chaseTarget == nil {
							for _, em := range skillFullSortedFightersLocked(e.Enemies) {
								if em != nil && !em.IsDead {
									chaseTarget = em
									break
								}
							}
						}
						if chaseTarget == nil {
							break
						}
						e.executeExtraSkillStageLocked(t35ExtraReq{
							actor:      actor.ID,
							actorRef:   actorRef,
							slot:       1,
							targetPos:  chaseTarget.Position,
							stageparam: 4,
						})
					}
				}
			}
		}
	}

	// 非攻击技能后（50203, 401005）
	if !isAttackSkill && !isExtraAction {
		if t, ok := rs.tier(50203); ok {
			thresh := int32(80)
			if t == 1 {
				thresh = 70
			}
			allAbove := true
			allies := e.rogueAllyFightersLocked()
			for _, f := range allies {
				if f.EffectiveMaxHP() > 0 && int64(f.HP)*100 < int64(f.EffectiveMaxHP())*int64(thresh) {
					allAbove = false
					break
				}
			}
			if allAbove {
				for _, f := range allies {
					e.rogueApplyStateLocked(f, rogueStateDmgReduce, 2, actor)
					if t >= 2 {
						e.rogueApplyStateLocked(f, rogueStateResUp, 2, actor)
					}
				}
			}
		}
		if rs.CoreSet[401005] {
			for _, f := range e.rogueAllyFightersLocked() {
				loss := int32(float64(f.HP) * 0.15)
				if loss > 0 {
					hpBefore := f.HP
					if f.HP > loss {
						f.HP -= loss
					} else {
						f.HP = 1
					}
					if hpBefore != f.HP {
						damageTrace{
							Engine: e, Source: "rogue", Actor: actor, Target: f,
							HpBefore: hpBefore, HpAfter: f.HP,
						}.emit()
						e.queueBuffEffectLocked(buffEffectWire{
							Side:     string(f.Side),
							Pos:      f.Position,
							EffectID: genericHPCostBuffEffectID,
							Param1:   float32(hpBefore - f.HP),
							Param2:   float32(f.HP),
							Param3:   float32(f.Shield),
						})
					}
				}
			}
		}
	}

	// 常规回合结束结算（30201, 30203, 50105, 50202, 103004, 401001）
	if !isExtraAction && !actor.IsDead {
		if t, ok := rs.tier(30201); ok {
			var sh int32
			if t >= 2 {
				sh = int32(float64(actor.EffectiveMaxHP())*0.20 + float64(actor.EffectiveDef())*0.20)
			} else if t == 1 {
				sh = int32(float64(actor.EffectiveDef()) * 0.75)
			} else {
				sh = int32(float64(actor.EffectiveDef()) * 0.50)
			}
			if sh > 0 {
				e.applyBuffLocked(actor.Side, actor.Position, ShieldBuffSpec(buffStateShield, 1, sh, "rogue:30201"))
			}
		}
		if t, ok := rs.tier(30203); ok {
			ch := 70.0
			stID := rogueStateDefUp
			if t == 1 {
				ch = 100.0
			} else if t >= 2 {
				stID = rogueStateDefUpL
			}
			if e.rogueRollPctLocked(actor, ch, "rogue:30203:defup") {
				e.rogueApplyStateLocked(actor, stID, 1, actor)
			}
		}
		if t, ok := rs.tier(50105); ok {
			pct := 0.05
			if t >= 1 {
				pct = 0.08
			}
			e.rogueHealFighterLocked(actor, int32(float64(actor.EffectiveMaxHP())*pct))
		}
		// 50202: T0=HP>90%每2个自身回合清1减益, T1=HP>70%每2个自身回合, T2=HP>90%每1个自身回合（分支互斥）
		if t, ok := rs.tier(50202); ok {
			thresh := int32(90)
			cdTurns := int32(2)
			if t == 1 {
				thresh = 70
			} else if t >= 2 {
				cdTurns = 1
			}
			actorTurn := rs.ActorTurnCount[actor]
			if actorTurn <= 0 {
				actorTurn = 1
				rs.ActorTurnCount[actor] = actorTurn
			}
			if actor.EffectiveMaxHP() > 0 && int64(actor.HP)*100 > int64(actor.EffectiveMaxHP())*int64(thresh) {
				last := rs.Cleanse50202Turn[actor]
				if last == 0 || actorTurn-last >= cdTurns {
					if e.rogueCleanseOneDebuffLocked(actor) {
						rs.Cleanse50202Turn[actor] = actorTurn
					}
				}
			}
		}
		if rs.CoreSet[103004] {
			if cfg := config.GetConfigManager(); cfg != nil {
				if ag, ok := cfg.GetArmorGirl(actor.ID); ok && ag != nil && ag.Career == 5 {
					for _, ally := range e.rogueAllyFightersLocked() {
						e.rogueHealFighterLocked(ally, int32(float64(ally.EffectiveMaxHP())*0.10))
					}
				}
			}
		}
		// 401001: 回合结束施加 1 回合〈攻击力下降〉(40901302)，置 SkipFirstTick=true 防止被同回合 6019 Slot 3 立刻自吞噬。
		if rs.CoreSet[401001] && e.rogueRollPctLocked(actor, 50.0, "rogue:401001:atkdown") {
			if e.rogueApplyStateLocked(actor, rogueStateAtkDown, 1, actor) {
				seq := e.buffApplySeq
				for i := len(actor.Buffs) - 1; i >= 0; i-- {
					if b := actor.Buffs[i]; b != nil && b.StateID == rogueStateAtkDown && b.Application.Seq == seq {
						b.SkipFirstTick = true
						break
					}
				}
			}
		}
	}
	// 消费暴击/闪避临时层
	if !isExtraAction {
		delete(rs.Crit107001Stacks, actor)
		delete(rs.Crit107001GainTurn, actor)
		e.rogueSync107001StacksLocked(actor)
		delete(rs.Dodge108001Stacks, actor)
		delete(rs.Dodge108001GainTurn, actor)
	}
}

// rogueOnEnemyTurnEndLocked 处理 40303〈电击感染〉：
// 己方持有〈电击感染〉(40403301) 时，敌方每 2 次回合结束，若该敌人处于电击状态：
//   - T0: 对随机 1 名其他敌方目标施加〈电击〉2 回合
//   - T1: 对自身及随机 1 名其他敌方目标施加〈电击〉2 回合
//   - T2+: 对随机 2 名其他敌方目标施加〈电击〉2 回合
func (e *CombatEngine) rogueOnEnemyTurnEndLocked(enemy *CombatFighter) {
	rs := e.rogueMod
	if rs == nil || enemy == nil || enemy.IsDead || enemy.Side != SideEnemy {
		return
	}
	t, ok := rs.tier(40303)
	if !ok {
		return
	}
	if e.roundStartTurnID > 0 {
		if rs.EnemyTurnEnd40303LastID == e.roundStartTurnID {
			return
		}
		rs.EnemyTurnEnd40303LastID = e.roundStartTurnID
	}
	var holder *CombatFighter
	for _, ally := range e.rogueAllyFightersLocked() {
		if ally.HasBuff(rogueStateElectricInfect) {
			holder = ally
			break
		}
	}
	if holder == nil {
		return
	}
	rs.EnemyTurnEnd40303Count++
	if rs.EnemyTurnEnd40303Count%2 != 0 {
		return
	}
	if rogueCountElectricStacks(enemy) <= 0 {
		return
	}
	if t == 1 {
		e.rogueApplyStateLocked(enemy, rogueStateElectricInfectDot, 2, holder)
	}
	var others []*CombatFighter
	for _, em := range skillFullSortedFightersLocked(e.Enemies) {
		if em != nil && !em.IsDead && em != enemy {
			others = append(others, em)
		}
	}
	pickCount := 1
	if t >= 2 {
		pickCount = 2
	}
	if pickCount > len(others) {
		pickCount = len(others)
	}
	for i := 0; i < pickCount && len(others) > 0; i++ {
		idx := 0
		if len(others) > 1 {
			drawn := e.rollUniformIndexLocked(holder, int32(len(others)), SkillFWRollAxisTargetSelection, "rogue:40303:infect", "rogue:40303", uint16(i+1))
			if drawn >= 0 && int(drawn) < len(others) {
				idx = int(drawn)
			}
		}
		chosen := others[idx]
		others = append(others[:idx], others[idx+1:]...)
		e.rogueApplyStateLocked(chosen, rogueStateElectricInfectDot, 2, holder)
	}
}

func (e *CombatEngine) rogueCleanseOneDebuffLocked(f *CombatFighter) bool {
	if f == nil || len(f.Buffs) == 0 {
		return false
	}
	// Delegate to the authoritative debuff cleanse implementation:
	// strictly enforces Duration > 0, bsType == 2/4 (excluding marks/shields/pseudo-buffs),
	// and !isUnchangingBuffState.
	return len(e.removeFighterBuffsByTypeLocked(f, 2, 1)) > 0
}
