package combat

// t250 支援动作的数值与表现落地。
//
// 设计依据（均已按铁律4 精读客户端真源 + 配表）：
//   - type1 火力（SupportagData.supportType=1，动作码 11）：技能描述「消耗全部战术点，
//     占用当前行动回合，攻击全体敌方目标，贯穿一定防御对其造成伤害」。⇒ 该动作
//     本身就是本回合的 MAIN stage（stageparam=1、supportparam=11、actpos=8），
//     客户端 RoundMainBegin 的 issupportstage 分支会直接演支援位出手。
//   - type2 浮空（21）/ type3 设备（31）/ 召回（22）：描述「入场时不占用当前行动
//     回合」⇒ 只能作为 APPEND stage 搭在玩家本回合自身 MAIN 的同一个
//     CombatRoundDataBag 里（CombatMainController.lua:1444-1471 TryStartAppend
//     只读 currentfightdata[APPEND]，而 ReciveRoundSkillPush 每次整表替换）。
//     独立推 6028 会被 beginWithoutMain 丢弃 —— 这正是「支援战姬不生效」的根因。
//
// 数值来源：SupportagData 与 SupportfirepoweragData 均无伤害系数列（fixType/fixParam
// 为站位表现参数）。经用户授权定标 [CALIBRATED-USER-AUTH-20261208]（HOLD-ENG-02 / B2-9b），
// 全部 7 张常规支援卡（21000001..04 火力 + 22000001..03 浮空）在 standardSupportCalibTable
// 中以「我方全体攻击力总和 × 60% + 目标最大生命值 × 8%（重装兔梅尔 15600199 额外 35% 穿防；
// 提诺诺/女王蜂 15600399 附 21000031 无视抗性减速 1t；浮空 15700101/15700201 附官方 2200* 光环
// 与 4 回合周期支援攻击）」统一收口。

import (
	"log"
	"sort"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/pb"
)

const (
	// [CALIBRATED-USER-AUTH-20261208] HOLD-ENG-02 (B2-9b):
	// User-authorized standard support firepower/floating strike calibration ratios
	// covering all 7 regular support cards (21000001..04 / 22000001..03).
	supportFirepowerAtkRatio   = 0.60 // 我方全体攻击力总和的占比
	supportFirepowerMaxHpRatio = 0.08 // 目标最大生命值占比
	supportFirepowerDefPierce  = 0.35 // 防御穿透比例（仅 15600199 重装兔梅尔「贯穿一定防御」）

	// supportStrikeInterval 浮空支援「每几回合一次支援攻击」。
	// 来源：SkilloverviewData 15700101/15700102 lv1Desc 逐字「每4回合消耗部分战术点，进行一次支援攻击」
	// （用户 m01891 拍板「按技能文案为主」）。
	supportStrikeInterval int32 = 4
)

// standardSupportCalibSpec records the user-authorized calibrated parameters for each
// of the 7 standard support cards (21000001..04 firepower + 22000001..03 floating).
// [CALIBRATED-USER-AUTH-20261208] HOLD-ENG-02.
type standardSupportCalibSpec struct {
	SupportID        int32
	OverviewID       int32
	StrikeOverviewID int32
	SupportType      int32
	Name             string
	SumAtkRatio      float64
	TargetMaxHpRatio float64
	DefPierce        float64
}

var standardSupportCalibTable = []standardSupportCalibSpec{
	{21000001, 15600199, 15600199, 1, "重装兔梅尔", supportFirepowerAtkRatio, supportFirepowerMaxHpRatio, supportFirepowerDefPierce},
	{21000002, 15600299, 15600299, 1, "红爪莱德", supportFirepowerAtkRatio, supportFirepowerMaxHpRatio, 0},
	{21000003, 15600399, 15600399, 1, "武装巨人提诺诺", supportFirepowerAtkRatio, supportFirepowerMaxHpRatio, 0},
	{21000004, 15600399, 15600399, 1, "女王蜂", supportFirepowerAtkRatio, supportFirepowerMaxHpRatio, 0},
	{22000001, 15700101, 15700102, 2, "追迹空袭·蕾拉", supportFirepowerAtkRatio, supportFirepowerMaxHpRatio, 0},
	{22000002, 15700201, 15700202, 2, "沉默鸦·瑞文", supportFirepowerAtkRatio, supportFirepowerMaxHpRatio, 0},
	{22000003, 15700201, 15700202, 2, "航空母舰", supportFirepowerAtkRatio, supportFirepowerMaxHpRatio, 0},
}

func standardSupportCalibFor(supportID, ov int32) (standardSupportCalibSpec, bool) {
	if supportID > 0 {
		for _, spec := range standardSupportCalibTable {
			if spec.SupportID == supportID {
				return spec, true
			}
		}
	}
	if ov > 0 {
		for _, spec := range standardSupportCalibTable {
			if spec.StrikeOverviewID == ov || spec.OverviewID == ov {
				return spec, true
			}
		}
	}
	return standardSupportCalibSpec{}, false
}

// supportAuraStates 浮空支援（type2）的在场光环状态。
//
// 这**不是**自造数值：配表里真实存在 4 个 BuffstateData 行（全表唯一的 2200* 键），
// 数值写在 buffItemShow → ItemshowData.description 的中文描述里：
//
//	22000011 攻击力上升50%（itemShow 50999051，bsInfluence 1001）
//	22000012 暴击率上升50%（50999053，1003）
//	22000021 暴击抗性上升50%（50999076，1026）
//	22000022 防御力上升60%（50999052，1002）
//
// 配表里这 4 行**没有任何表引用**（BattleData/EnemywaveData 的 22xxxxxx 是同号波次行，
// 不是引用），也就是「谁挂、挂给谁」只能由服务端决定 —— 正是本表的职责。
// 数值统一走 config.BuffModifiersForState 解析，服务端不硬编码百分比。
var supportAuraStates = map[int32][]int32{
	15700101: {22000011, 22000012}, // 追迹空袭·蕾拉：攻击力 + 暴击率
	15700201: {22000021, 22000022}, // 沉默鸦·瑞文：暴击抗性 + 防御力
}

// pendingSupportAction 等待即时包或普通行动包消费的支援动作。
type pendingSupportAction struct {
	unit   *SupportUnit
	action int32
	// activeExit true = 该回合**已经出手过**再离场，出场行要用「攻击并出场/生效并离场」
	// （15700x04 / 15500x04）。浮空支援「回合末付不起下一次攻击」就是这样：
	// 先按节拍打了一发，再在 6019 回能后判定离场 ⇒ 原演出是「攻击 + 出场」合成一幕。
	activeExit bool
	// prepare 是 21/31 入场幕在玩家普通技能 cast-open 时冻结的表现快照。
	// 权威状态与费用已经在 RunSupportLocked 提交；这里只冻结 PREPARE 的可见值时点，
	// 防止本回合 MAIN / 浮空攻击产生的新状态和后续扣费提前混进入场演出。
	prepare *pendingSupportPrepareSnapshot
	// priorExit 只保存另一支援位尚未发出的退场，随本次入场消费，不跨波。
	priorExit *pendingSupportAction
}

func (p *pendingSupportAction) automaticExit() bool {
	return p != nil && (p.action == SupportActionAutoLeave || p.action == SupportActionExpire)
}

type pendingSupportPrepareSnapshot struct {
	supportpt  int32
	prebs      []*pb.UnitBuffStateDataBag
	appliances map[BuffApplicationKey]struct{}
}

// freezePendingSupportPrepareLocked 在普通技能 Open 阶段、任何技能状态落地前
// 冻结 21/31 的 PREPARE 载荷。调用方已持有 e.mu。
func (e *CombatEngine) freezePendingSupportPrepareLocked() {
	if e == nil {
		return
	}
	p := e.pendingSupport
	if p == nil || p.unit == nil || p.prepare != nil {
		return
	}
	if p.action != SupportActionFloating && p.action != SupportActionAssist {
		return
	}
	prebs, keys := e.buffStateBagsWithAppliancesLocked(true, e.stageStateAppliances)
	e.clearBuffIsNewForKeysLocked(keys)
	p.prepare = &pendingSupportPrepareSnapshot{
		supportpt:  e.supportPt,
		prebs:      prebs,
		appliances: keys,
	}
	log.Printf("[COMBAT] 支援入场快照冻结 action=%d pos=%d 支援=%d ov=%d 能量=%d/%d 状态键=%d",
		p.action, p.unit.Pos, p.unit.SupportID, p.unit.OverviewID,
		e.supportPt, e.supportMax, len(keys))
}

// supportGuardState 设备型支援（type3）的护盾立场剩余回合。
//
// 配表依据（SupportassistagData 三行 open=1，技能描述逐字）：
//   - 15500101 应急立场：1 回合内保护友军不受伤害和减益 → 1+1
//   - 15500201 防护立场：2 回合内不受伤害 → 无敌 2
//   - 15500301 免疫立场：2 回合内不受减益 → 免疫 2
type supportGuardState struct {
	invincibleRounds int32 // >0：我方免疫伤害
	immunityRounds   int32 // >0：我方免疫新的减益
	stateID          int32 // 触发它的支援 overviewID（日志用）
}

// ReapplySupportAura 换战局后重新挂上浮空支援的光环，并重新起算周期攻击节拍。
//
// 为什么需要：LoadBattle 会 clearBuffsKeepingRejectionLocked 清掉所有 buff（含光环），
// 而支援单位本身在场（SupportUnit 不变）⇒ 不重挂表现会整段消失；同时 Round 复位成 1，
// 旧的入场回合快照会让 elapsed 变负、周期攻击永远不再触发（t252 实机 wave3 现场）。
func (e *CombatEngine) ReapplySupportAura() {
	e.mu.Lock()
	defer e.mu.Unlock()
	u := e.supportUnitByTypeLocked(2)
	if u == nil || !u.Active {
		e.supportFloatingEnterRound = 0
		e.supportNextStrikeRound = 0
		return
	}
	e.supportFloatingEnterRound = e.Round
	e.supportNextStrikeRound = e.Round + supportStrikeInterval
	e.applySupportAuraLocked(u)
}

// ResetSupportStateLocked 在单局战斗结束、换战局（LoadBattle）或重置时彻底清理支援在场状态，
// 避免上一局的浮空模型跨局残留在空中（u.Active 泄漏导致 6014 下发 used），并摘除光环与节拍。
// 调用方必须已持有 e.mu。
func (e *CombatEngine) ResetSupportStateLocked() {
	// t5：LoadBattle 会走到这里；同一 CombatEngine 换战局时，本场运行时身份
	// （随机源/请求账本/CastID 与 SettlementID 序列/入场世代）必须按真正战局边界
	// 强制重装，即使配置BattleID与上一场相同（同关重开）。同场调用不走这里。
	e.SkillFWLiveLocked().BeginNewBattleForLoadLocked()
	for _, u := range e.supportUnits {
		if u != nil {
			u.Active = false
		}
	}
	e.pendingSupport = nil
	e.supportAssistEnterRound = 0
	e.supportStrikeRound = 0
	e.supportFloatingLeaveRound = 0
	e.pendingSupportEffect = nil
	e.pendingStrike = nil
	e.pendingStrikeAllDead = false
	e.supportFloatingEnterRound = 0
	e.supportNextStrikeRound = 0
	e.clearSupportAuraLocked()
	if e.supportGuard.stateID != 0 {
		e.supportGuard = supportGuardState{}
	}
	e.supportRogueCharges = nil
}

// applySupportStateChangeLocked 支援入场/退场时的持续效果切换。
// 调用方必须已持有 e.mu。
func (e *CombatEngine) applySupportStateChangeLocked(u *SupportUnit, action int32) {
	if u == nil {
		return
	}
	switch action {
	case SupportActionRecall:
		e.clearSupportAuraLocked()
		e.supportFloatingEnterRound = 0
		e.supportNextStrikeRound = 0
		e.supportFloatingLeaveRound = 0
		e.supportAssistEnterRound = 0
		if d := e.supportUnitByTypeLocked(3); d != nil {
			d.Active = false
		}
		if e.supportGuard.stateID != 0 {
			log.Printf("[COMBAT] 设备支援立场提前结束 overview=%d", e.supportGuard.stateID)
			ov := e.supportGuard.stateID
			e.supportGuard = supportGuardState{}
			// t16(C 组)：提前结束同样要下发「离场」幕，否则客户端仍在「在场」。
			e.queueSupportExitStageLocked(ov)
		}
	case SupportActionFloating:
		e.supportFloatingLeaveRound = 0
		e.supportFloatingEnterRound = e.Round
		// 「每 4 回合」按入场回合起算；到时后由第一个玩家回合出手（见 floatingStrikeStageLocked）。
		e.supportNextStrikeRound = e.Round + supportStrikeInterval
		e.applySupportAuraLocked(u)
	case SupportActionAssist:
		e.supportAssistEnterRound = e.Round
		e.armSupportGuardLocked(u)
		// t16(B 组)：立场真正挂上之后补一幕「援护支援生效」（15500x02），
		// 与入场幕同包下发（顺序：入场→生效），带上受影响 targetlist。
		if e.supportGuard.stateID != 0 {
			e.pendingSupportEffect = e.buildSupportEffectStageLocked(u)
		} else {
			e.pendingSupportEffect = nil // fail-closed：没有授予任何立场就不发生效幕
		}
	}
	if e.observations != nil {
		switch action {
		case SupportActionRecall:
			e.observeSupportLocked("recall", e.supportPt)
		case SupportActionFloating:
			e.observeSupportLocked("floating", e.supportPt)
		case SupportActionAssist:
			e.observeSupportLocked("device", e.supportPt)
		}
	}
}

// applySupportAuraLocked 浮空支援在场：给全体存活友方挂上真实的光环 buff 状态。
//
// 走 applyBuffLocked 而不是私有字段，换来三件事：
//  1. 数值由配表描述解析（BuffSpecFromConfig → BuffModifiersForState），
//     攻/暴/暴抗/防都进 Effective* 主链，与其它增益同一套乘区，不会双计；
//  2. 客户端按配表显示图标、飘字与 bsAddEffect 特效（原来只有一行日志）；
//  3. 支援位退场时按 stateID 精确摘除，不会残留。
func (e *CombatEngine) applySupportAuraLocked(u *SupportUnit) {
	if u == nil {
		return
	}
	if _, ok := supportRogueSpecForOverview(u.OverviewID); ok {
		e.applySupportRogueVariantLocked(u)
		return
	}
	states := supportAuraStates[u.OverviewID]
	if len(states) == 0 {
		log.Printf("[COMBAT] 浮空支援 overview=%d 无光环状态行，跳过（配表缺 BuffstateData 2200*）", u.OverviewID)
		return
	}
	for _, p := range sortedFighters(e.teamForSideLocked(e.playerSide)) {
		if p == nil || p.IsDead || p.Side != e.playerSide {
			continue
		}
		for _, id := range states {
			spec := BuffSpecFromConfig(id, 0) // Duration=0 ⇒ 永久，与支援位共存亡
			if spec == nil {
				continue
			}
			spec.SourceSide = e.playerSide
			spec.SourcePos = u.Pos
			spec.Label = "support-aura"
			if !e.applyBuffLocked(p.Side, p.Position, spec) {
				continue
			}
			log.Printf("[COMBAT] 浮空支援光环 pos=%d state=%d mods=%v", p.Position, id, spec.Mods)
		}
	}
}

// clearSupportAuraLocked 浮空支援退场：按 stateID 摘除光环 buff。
func (e *CombatEngine) clearSupportAuraLocked() {
	e.clearAllSupportRogueVariantsLocked()
	states := make(map[int32]bool, 4)
	for _, list := range supportAuraStates {
		for _, id := range list {
			states[id] = true
		}
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			p := team[pos]
			if p == nil || len(p.Buffs) == 0 {
				continue
			}
			e.removeFighterBuffsLocked(p, "support_aura_clear", func(b *CombatBuff) bool {
				return states[b.StateID] && b.Label == "support-aura"
			})
		}
	}
}

// armSupportGuardLocked 按支援技能描述武装护盾立场。
func (e *CombatEngine) armSupportGuardLocked(u *SupportUnit) {
	g := supportGuardState{stateID: u.OverviewID}
	switch u.OverviewID {
	case 15500201:
		g.invincibleRounds = 2
	case 15500301:
		g.immunityRounds = 2
	case 15500101:
		g.invincibleRounds = 1
		g.immunityRounds = 1
	default:
		// t71 fail-closed：SupportagData 的 supportType=3 只有 15500101/15500201/
		// 15500301 三种 overviewID（23000004 与 23000003 共用 15500301）。走到这里
		// 说明携带了一个**没有任何配表原证**的设备型 overview——旧实现"最少保障 1+1"
		// 等于给无配置对象凭空发保护（免伤 + 减益免疫），属扩大规则，故改为不授予
		// 任何立场并直接返回（supportGuard 保持原值，stateID=0 不会产生到期日志）。
		// 正常三种设备支援走上面的确定分支，行为一字不变。
		log.Printf("[COMBAT] 设备支援 %d 无配表立场映射，不授予保护（fail-closed，无原证不扩面）", u.OverviewID)
		return
	}
	e.supportGuard = g
	log.Printf("[COMBAT] 设备支援入场 overview=%d 无敌=%d 回合 免疫=%d 回合",
		g.stateID, g.invincibleRounds, g.immunityRounds)
}

// buildSupportEffectStageLocked 构造设备型支援的「立场生效」幕（15500x02 / 11500x02）。
//
// t16(B 组) 依据（t141 已读消费链）：入场幕只说「支援进场」，客户端的 sustain 刷新
// 依赖本幕 supportparam=31 + 受影响 targetlist；没有这一幕时 assistsup 只能空转，
// 立场图标/持续效果在客户端永远不亮。
//
// 边界：
//   - 只有配表真有「生效」行（note 含生效且不含并）才发；浮空族没有该行 ⇒ 返回 nil；
//   - 立场没真正挂上（armSupportGuardLocked fail-closed）时调用方不会写本字段；
//   - targetlist 是「本侧全体存活友方」（立场作用域），DmgType=0/FinalValue=0 表示非伤害幕，
//     属协议等价 encode（客户端该幕只读 PosIndex/NumSide/FinalHp/FinalShield）。
//   - 11500x02 的 skillType=1，设备 Lua 会在 StageReset→ResetStageHitTargets
//     回写本幕 FinalHp/FinalShield，并在 ActorStart→RefreshSupportData 回写
//     supportpt。该幕保持既有 SPSKILL 通道，但最终 6018 构包时必须把
//     targetlist/supportpt 刷新为播放时点值，禁止把 MAIN 前的血盾与点数回退。
func (e *CombatEngine) buildSupportEffectStageLocked(u *SupportUnit) *pb.CombatStageDataBag {
	if e == nil || u == nil {
		return nil
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil
	}
	ov, sum, branch, _, ok := mgr.SupportActiveSkill(u.OverviewID)
	if !ok || ov <= 0 || sum <= 0 {
		return nil
	}
	targets := e.supportEffectTargetListLocked()
	return &pb.CombatStageDataBag{
		Stageparam:    proto.Int32(SupportStageParamSPSkill),
		Actside:       proto.String(string(e.playerSide)),
		Actpos:        proto.Int32(u.Pos),
		Skillsumid:    proto.Int32(sum),
		Skillbranchid: proto.Int32(branch),
		Skillovid:     proto.Int32(ov),
		Targetlist:    targets,
		Deathlist:     []*pb.CombatDeathDataBag{},
		Alivelist:     []*pb.CombatUnitDataBag{},
		Battleid:      proto.Int32(e.BattleID),
		Waveindex:     proto.Int32(e.currentWaveLocked()),
		Supportparam:  proto.Int32(SupportActionAssist),
		Supportpt:     proto.Int32(e.supportPt),
		Actorcp:       proto.Int32(0),
	}
}

func (e *CombatEngine) supportEffectTargetListLocked() []*pb.TargetUnitDataBag {
	ownTeam := e.teamForSideLocked(e.playerSide)
	allies := make([]*CombatFighter, 0, len(ownTeam))
	for _, p := range ownTeam { // 键是 1-based 站位，禁止下标遍历
		if p != nil && !p.IsDead && p.Side == e.playerSide {
			allies = append(allies, p)
		}
	}
	sort.Slice(allies, func(i, j int) bool { return allies[i].Position < allies[j].Position })
	targets := make([]*pb.TargetUnitDataBag, 0, len(allies))
	for _, p := range allies {
		targets = append(targets, &pb.TargetUnitDataBag{
			DmgType:     proto.Int32(0),
			FinalValue:  proto.Int32(0),
			PosIndex:    proto.Int32(p.Position),
			FinalHp:     proto.Int32(p.HP),
			NumSide:     proto.String(string(p.Side)),
			FinalShield: proto.Int32(p.Shield),
			MainTarget:  proto.Bool(false),
			// #25（B6-T1 §3.3-3）：立场生效 targetlist 的 OrigenIndex 归一为 PosIndex，
			// 恢复「OrigenIndex == PosIndex（无援护转移）」协议不变量；写 0 会让客户端
			// HitListener 的 `PosIndex ~= OrigenIndex` 误判为换位条目（若该舞台有 hitEvt，
			// 会对存活单位误播一次 GoBackBlock(false) 回位动作）。
			OrigenIndex: proto.Int32(p.Position),
		})
	}
	return targets
}

// takePendingSupportEffectStageLocked 取出并清空挂起的「立场生效」幕。
// SPSKILL 在 MAIN 后播放；skillType=1 会让客户端回写 targetlist 的血盾和
// stage.supportpt，因此必须在这里刷成同一 6018 最终构包时的值。
func (e *CombatEngine) takePendingSupportEffectStageLocked() *pb.CombatStageDataBag {
	st := e.pendingSupportEffect
	e.pendingSupportEffect = nil
	if st != nil {
		st.Supportpt = proto.Int32(e.supportPt)
		st.Targetlist = e.supportEffectTargetListLocked()
	}
	return st
}

// queueSupportExitStageLocked 设备型立场结束（到期／提前结束／退场）时补一幕「离场」stage。
//
// t16(C 组) 依据：客户端只在 supportparam∈{11,22,24,33,34} 且 isnormal 幕做停援+SetActive(false)，
// 而原实现到期只 log+清零、不发 stage/param ⇒ 支援位永远停在「在场」。
// 动作码取 SupportActionExpire(33)：CombatSupportBase.lua:99-137 对 24/33/34 逐句同效，
// 24 已被「战术点不足自动离场」占用 ⇒ 33 是**工程编码选择**，原具体数值无源。
// 技能行由 takePendingSupportStageLocked 用 SupportExitSkill 解析出场行（援护支援离场 15500x03）。
func (e *CombatEngine) queueSupportExitStageLocked(overviewID int32) {
	if e == nil || overviewID <= 0 {
		return
	}
	if e.pendingSupport != nil {
		return // 已有挂起动作时让位，避免覆盖尚未下发的入场幕
	}
	e.pendingSupport = &pendingSupportAction{
		unit:   &SupportUnit{SupportType: 3, Pos: SupportPosAssist, OverviewID: overviewID},
		action: SupportActionExpire,
	}
}

// TickSupportGuard 回合末递减设备型支援的立场回合数。
func (e *CombatEngine) TickSupportGuard() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.SkillFWLiveLocked().TickSupportGuardLocked()
}

// supportInvincibleLocked 我方目标是否处于设备支援的无敌立场。
func (e *CombatEngine) supportInvincibleLocked(f *CombatFighter) bool {
	return f != nil && f.Side == e.playerSide && e.supportGuard.invincibleRounds > 0
}

// supportDamageImmuneLocked 支援立场「不会受到伤害」的统一判定（t71）。
//
// 只比 supportInvincibleLocked 多一条存活判断，供主伤害链以外的伤害入口使用；
// 主链继续调用 supportInvincibleLocked，一字不改。原文 15500101/15500201
// 「保护友军不会受到伤害」**没有任何伤害类型排除**，因此主伤害/追加段(COUNTER/
// ADDITION)/反击/支援火力/专武/固定伤害/DOT/5053 分担/反伤一律同判；
// 而自伤消耗、直接设血、治疗不是伤害，不经过本判定。
func (e *CombatEngine) supportDamageImmuneLocked(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	return e.supportInvincibleLocked(f)
}

// supportImmunityLocked 我方目标是否处于设备支援的免疫（减益）立场。
func (e *CombatEngine) supportImmunityLocked(f *CombatFighter) bool {
	return f != nil && f.Side == e.playerSide && e.supportGuard.immunityRounds > 0
}

// ClearPendingSupport 作废未下发的入场型支援（回合结束了也没有可搭的 MAIN）。
func (e *CombatEngine) ClearPendingSupport() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.clearPendingSupportLocked()
}

func (e *CombatEngine) clearPendingSupportLocked() {
	if e.pendingSupport == nil {
		return
	}
	log.Printf("[COMBAT] 支援挂起作废 action=%d pos=%d（本回合没有可搭的 MAIN）",
		e.pendingSupport.action, e.pendingSupport.unit.Pos)
	e.pendingSupport = nil
}

// takePendingSupportStageLocked 取出挂起动作，构造**进场/退场** stage。
//
// 浮空/设备入场（21/31）标 PREPARE(6)，与当前正常玩家 MAIN(1) 同包：
// 客户端在 STANDBY 先消费 PREPARE，结束后继续同一包的 MAIN。
// 离场/召回（22/24/33）仍标 SPSKILL(5)；周期攻击（23）走 APPEND(2)。
//
// 调用方必须已持有 e.mu；没有挂起时返回 nil。
func (e *CombatEngine) takePendingSupportStageLocked() *pb.CombatStageDataBag {
	st, _, _ := e.takePendingSupportStageForPushLocked(nil)
	return st
}

// 两种 6018 共享同一次取出。另一支援位的旧退场只带最终能量，不重复投影新入场的光环。
func (e *CombatEngine) takePendingSupportStageForPushLocked(suppress map[BuffApplicationKey]struct{}) (*pb.CombatStageDataBag, *pb.CombatStageDataBag, map[BuffApplicationKey]struct{}) {
	p := e.pendingSupport
	if p == nil || p.unit == nil {
		return nil, nil, nil
	}
	e.pendingSupport = nil
	u := p.unit
	supportpt := e.supportPt
	var prebs []*pb.UnitBuffStateDataBag
	var preKeys map[BuffApplicationKey]struct{}
	if p.prepare != nil {
		supportpt = p.prepare.supportpt
		prebs = p.prepare.prebs
		preKeys = p.prepare.appliances
	}
	stage := e.supportActionStageLocked(p, supportpt)
	var priorExit *pb.CombatStageDataBag
	if p.priorExit != nil {
		priorExit = e.supportActionStageLocked(p.priorExit, e.supportPt)
	}
	// prebs：把刚挂上的光环 buff 状态随这一幕下发，客户端按配表显示图标/飘字，
	// 不必等下一次 6016（入场当回合就该看见「攻击力上升50%」）。
	// 同包 roundendbs 不应把这些 IsNew 状态再播一遍。
	if p.prepare == nil {
		if len(suppress) > 0 {
			prebs = e.buffStateBagsForLocked(true, suppress)
		} else {
			prebs, preKeys = e.buffStateBagsWithAppliancesLocked(true, e.stageStateAppliances)
		}
	}
	attachBuffStates(stage, fStagePreBS, prebs)
	log.Printf("[COMBAT] 支援进场/退场下发 stageparam=%d action=%d pos=%d 支援=%d ov=%d 能量=%d/%d",
		stage.GetStageparam(), p.action, u.Pos, u.SupportID, u.OverviewID, supportpt, e.supportMax)
	return stage, priorExit, preKeys
}

func (e *CombatEngine) supportActionStageLocked(p *pendingSupportAction, supportpt int32) *pb.CombatStageDataBag {
	u := p.unit
	// t16(D 组)：离场动作（召回 22 / 自动离场 24 / 立场到期 33）必须下发**出场行**，
	// 否则客户端拿到的是入场行（15700101/15700201…），出场演出 15700103/15700203 永不播。
	// 解析不到出场行时保持原行为（不拿入场行冒充已修）。
	sumID, branchID, ovID := u.SkillSumID, u.SkillBranchID, u.OverviewID
	switch p.action {
	case SupportActionRecall, SupportActionAutoLeave, SupportActionExpire:
		if mgr := config.GetConfigManager(); mgr != nil {
			// 主用纯离场行（浮空 15700x03「_出场」/ 设备 15500x03「援护支援离场」）。
			// 纯离场行缺失时才退到「生效并离场 / 攻击并出场」（15700x04 / 15500x04）：
			// 那一档是「末日回合仍生效并顺带离场」，本路径（召回/自动离场/立场到期）
			// 不掌握那个时点，不能主动升级，只在无 03 行时兜底，避免拿入场行顶替。
			primary, secondary := mgr.SupportExitSkill, mgr.SupportActiveExitSkill
			if p.activeExit {
				// 本回合已出手再离场 ⇒ 原演出就是「攻击并出场 / 生效并离场」那一行。
				primary, secondary = secondary, primary
			}
			if exOv, exSum, exBranch, _, okEx := primary(u.OverviewID); okEx {
				ovID, sumID, branchID = exOv, exSum, exBranch
			} else if exOv, exSum, exBranch, _, ok2 := secondary(u.OverviewID); ok2 {
				ovID, sumID, branchID = exOv, exSum, exBranch
			}
		}
	}
	stageParam := SupportStageParamSPSkill
	if p.action == SupportActionFloating || p.action == SupportActionAssist {
		stageParam = SupportStageParamPrepare
	}
	return &pb.CombatStageDataBag{
		Stageparam:    proto.Int32(stageParam),
		Actside:       proto.String(string(e.playerSide)),
		Actpos:        proto.Int32(u.Pos),
		Skillsumid:    proto.Int32(sumID),
		Skillbranchid: proto.Int32(branchID),
		Skillovid:     proto.Int32(ovID),
		Targetlist:    []*pb.TargetUnitDataBag{},
		Deathlist:     []*pb.CombatDeathDataBag{},
		// B8：alivelist 的语义是「本段新入场的单位」（客户端只拿它做
		// Kill+重建+复活特效，见 engine_push.spawnedUnitBagsLocked 的推导）。
		// 支援入场不召唤新单位 ⇒ 空表；入场的支援位本身由 6014/6016 的
		// 支援位数据与 supportpt/supportready 驱动，不靠 alivelist。
		Alivelist:    []*pb.CombatUnitDataBag{},
		Battleid:     proto.Int32(e.BattleID),
		Waveindex:    proto.Int32(e.currentWaveLocked()),
		Supportparam: proto.Int32(p.action),
		Supportpt:    proto.Int32(supportpt),
		Actorcp:      proto.Int32(0),
	}
}

// buildSupportFirepowerBagLocked 结算一次火力支援（全体敌方 AoE）并返回 MAIN 包。
// 调用方必须已持有 e.mu，且已扣过 supportCost。
func (e *CombatEngine) buildSupportFirepowerBagLocked(u *SupportUnit, action int32) *pb.CombatRoundDataBag {
	// map 的键是 1-based 站位（engine.go:405），不能用 [0,len) 下标遍历，
	// 否则会漏掉最后一个敌人（t250 回归：2 敌只结算 1 个）。
	opponents := e.opposingTeamForSideLocked(e.playerSide)
	targets := make([]*CombatFighter, 0, len(opponents))
	for _, em := range opponents {
		if em != nil && !em.IsDead {
			targets = append(targets, em)
		}
	}
	return e.buildSupportStrikeBagLocked(u, action, SupportStageParamMain, targets,
		u.OverviewID, u.SkillSumID, u.SkillBranchID)
}

// buildSupportStrikeBagLocked 结算一次支援伤害并构造 MAIN 包。
//
// 两条调用路径共用同一套伤害/盾/无敌/不屈口径：
//   - 火力支援（type1）：targets=全体存活敌人，技能行=入场 overview（157 组）；
//   - 浮空周期攻击（type2, supportparam=23）：targets=按血量升序选中的
//     AttackTargetNum 个敌人，技能行=157001xx 组里 note=_攻击 的那行。
//
// 调用方必须已持有 e.mu。
func (e *CombatEngine) buildSupportStrikeBagLocked(u *SupportUnit, action, stageParam int32, targets []*CombatFighter, ov, sum, branch int32) *pb.CombatRoundDataBag {
	stage, allDead := e.supportStrikeStageLocked(u, action, stageParam, targets, ov, sum, branch)
	return supportStrikeRoundBagLocked(e, stage, allDead)
}

// supportStrikeStageLocked 结算一次支援伤害，返回该段 stage 与「敌人是否已全歼」。
//
// 拆出来是为了让浮空周期攻击能把这段 stage **追加进玩家 MAIN 包**（同包多 stage），
// 而不是自己占一个 6018 包 —— 后者会让客户端把支援当成玩家这一回合的行动。
// 调用方必须已持有 e.mu。
func (e *CombatEngine) supportStrikeStageLocked(u *SupportUnit, action, stageParam int32, targets []*CombatFighter, ov, sum, branch int32) (*pb.CombatStageDataBag, bool) {
	spec, rogue := supportRogueSpecForOverview(u.OverviewID)
	if rogue && (u.SupportType != 2 || !u.Active || action != SupportActionFloatingStrike) {
		return nil, false
	}
	rfSpec, isRogueFire := supportRogueFirepowerSpecForOverview(ov)
	var sumAtk int64
	if rogue || isRogueFire {
		for _, ally := range e.supportRogueLivingAlliesLocked() {
			sumAtk += int64(ally.EffectiveAtk())
		}
	} else {
		for _, p := range e.teamForSideLocked(e.playerSide) {
			if p != nil && !p.IsDead && p.Side == e.playerSide {
				sumAtk += int64(p.EffectiveAtk())
			}
		}
	}

	sort.Slice(targets, func(i, j int) bool { return targets[i].Position < targets[j].Position })

	hits := make([]*pb.TargetUnitDataBag, 0, len(targets))
	deaths := make([]*pb.CombatDeathDataBag, 0)
	for i, tgt := range targets {
		eDef := float64(tgt.EffectiveDef())
		base := float64(sumAtk)*supportFirepowerAtkRatio + float64(tgt.EffectiveMaxHP())*supportFirepowerMaxHpRatio
		if rogue {
			// The reviewed ten percent enters the normal DEF pipeline. These
			// rows grant neither firepower max-HP damage nor extra DEF penetration.
			eDef = float64(tgt.EffectiveDef())
			base = float64(sumAtk) * float64(spec.StrikeAtkPct) / 100
		} else if isRogueFire {
			eDef = float64(tgt.EffectiveDef()) * (1.0 - rfSpec.DefPierce)
			base = float64(sumAtk) * rfSpec.SumAtkRatio
		} else if stdSpec, hasStd := standardSupportCalibFor(u.SupportID, ov); hasStd {
			base = float64(sumAtk)*stdSpec.SumAtkRatio + float64(tgt.EffectiveMaxHP())*stdSpec.TargetMaxHpRatio
			if stdSpec.DefPierce > 0 {
				eDef = float64(tgt.EffectiveDef()) * (1.0 - stdSpec.DefPierce)
			}
		} else if ov == 15600199 {
			// 仅 15600199（重装兔梅尔）原版文案含「贯穿一定防御」；其余普通火力/浮空支援无穿防。
			eDef = float64(tgt.EffectiveDef()) * (1.0 - supportFirepowerDefPierce)
		}
		mitigation := DefenseMitigation(eDef)
		dmg := FinalizeMitigatedDamage(base*mitigation, RoundNearest, true)
		reported := dmg
		// 无敌（5001）与次数无敌（5051）及设备支援免伤立场统一经 damageNullifiedLocked 判定：伤害归零但按原值上报。
		if e.damageNullifiedLocked(tgt) || e.supportDamageImmuneLocked(tgt) {
			dmg = 0
		}
		// t54：支援火力攻击同样走「受到攻击」，15007482 的单次伤害上限在护盾吸收前夹取；
		// reported（上报表 FinalValue）同步改成夹取后的值——客户端 OnHit 用 FinalValue
		// 逐段飘字，报旧值会让飘字大于真实掉血。
		if capped, applied := e.t54CapIncomingHitLocked(tgt, dmg); applied {
			dmg = capped
			reported = capped
		}
		hpBefore := tgt.HP
		// t13/B4：吸收量同步回护盾 buff 记账值（到期重算不得复活已耗盾量）。
		shieldAbsorb, dmg := e.absorbShieldLocked(tgt, dmg, "support_strike")
		if dmg > 0 {
			tgt.HP = settleDamage(tgt.HP, dmg).After
			if tgt.HP == 0 {
				wasAlive := !tgt.IsDead
				tgt.IsDead = true
				// t12：支援攻击死亡点收敛到唯一实现（kill_count_t12.go）。
				counted := e.registerKillLocked(tgt, wasAlive)
				stillDead := e.finishDeathLocked(tgt, wasAlive, counted)
				if stillDead {
					deaths = append(deaths, &pb.CombatDeathDataBag{
						Side: proto.String(string(tgt.Side)),
						Pos:  proto.Int32(tgt.Position),
					})
				}
			}
		}
		if hpBefore != tgt.HP || shieldAbsorb > 0 {
			damageTrace{
				Engine: e, Source: "support", Target: tgt, DmgType: 1,
				ShieldAbsorb: shieldAbsorb, HpBefore: hpBefore, HpAfter: tgt.HP,
			}.emit()
		}
		hits = append(hits, &pb.TargetUnitDataBag{
			DmgType:     proto.Int32(1),
			FinalValue:  proto.Int32(reported),
			PosIndex:    proto.Int32(tgt.Position),
			FinalHp:     proto.Int32(tgt.HP),
			NumSide:     proto.String(string(tgt.Side)),
			FinalShield: proto.Int32(tgt.Shield),
			MainTarget:  proto.Bool(i == 0),
			OrigenIndex: proto.Int32(tgt.Position),
		})
	}
	// B8：支援攻击片段不产生新单位 ⇒ alivelist 留空（语义见 engine_push.spawnedUnitBagsLocked）。
	alive := []*pb.CombatUnitDataBag{}
	allDead := true
	opponents := e.opposingTeamForSideLocked(e.playerSide)
	for _, em := range opponents {
		if em != nil && !em.IsDead {
			allDead = false
			break
		}
	}

	stage := &pb.CombatStageDataBag{
		Stageparam:    proto.Int32(stageParam),
		Actside:       proto.String(string(e.playerSide)),
		Actpos:        proto.Int32(u.Pos),
		Skillsumid:    proto.Int32(sum),
		Skillbranchid: proto.Int32(branch),
		Skillovid:     proto.Int32(ov),
		Targetlist:    hits,
		Deathlist:     deaths,
		Alivelist:     alive,
		Battleid:      proto.Int32(e.BattleID),
		Waveindex:     proto.Int32(e.currentWaveLocked()),
		Supportparam:  proto.Int32(action),
		Supportpt:     proto.Int32(e.supportPt),
		Actorcp:       proto.Int32(0),
	}
	if rogue && len(hits) > 0 {
		e.applySupportRogueStrikeActionsLocked(u, spec, stage)
	} else if isRogueFire {
		e.applySupportRogueFirepowerEffectsLocked(rfSpec, targets, stage)
	} else if ov == 15600399 {
		e.applySupportTinono399SpeedDownLocked(targets, stage)
	}
	log.Printf("[COMBAT] 支援攻击释放 action=%d pos=%d 支援=%d ov=%d 全体攻击和=%d 目标 %d 个 击杀 %d 剩余能量=%d/%d",
		action, u.Pos, u.SupportID, ov, sumAtk, len(hits), len(deaths), e.supportPt, e.supportMax)
	return stage, allDead
}

// supportStrikeRoundBagLocked 把一段支援伤害 stage 包成独立的一包 6018（火力支援用）。
func supportStrikeRoundBagLocked(e *CombatEngine, stage *pb.CombatStageDataBag, allDead bool) *pb.CombatRoundDataBag {
	a1, a2 := e.assistSupFlagsLocked(e.playerSide)
	return &pb.CombatRoundDataBag{
		Roundnum:       proto.Int32(e.Round),
		Mainskillindex: proto.Int32(0),
		Fightlist:      []*pb.CombatStageDataBag{stage},
		Hasresult:      proto.Bool(allDead),
		Resultparam:    proto.String(""),
		Cdlist:         []*pb.SkillInfoDataBag{},
		Alivelist:      stage.Alivelist,
		Deathlist:      []*pb.CombatDeathDataBag{},
		Patchlist:      e.drainSkillPatchBagsLocked(stage.Alivelist),
		Maincp:         proto.Int32(0),
		Battleid:       proto.Int32(e.BattleID),
		Waveindex:      proto.Int32(e.currentWaveLocked()),
		Assistsup1:     proto.Int32(a1),
		Assistsup2:     proto.Int32(a2),
		Roundside:      proto.String(string(e.playerSide)),
	}
}

// CheckFloatingSupportUpkeep 回合末检查浮空支援能否支付**下一次**支援攻击。
// 不再逐回合扣除 holdingCost；若当前战术点 < holdingCost 则挂起自动离场。
//
// 技能描述逐字：「战术点不足以支持下次支援攻击时，空中支援将自动离开战场。」
// 所以判定放在 6019 回能之后、下一回合开始之前；不足则挂起 supportparam=24，
// 随下一次玩家 MAIN 包的 SPSKILL stage 下发（CombatSupportBase.lua:99-137 判退场）。
//
// 返回 true = 本次已安排离场（调用方打日志用）。
func (e *CombatEngine) CheckFloatingSupportUpkeep() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.SkillFWLiveLocked().CheckFloatingSupportUpkeepLocked()
}

// PrepareFloatingSupportStrike 浮空支援（type2）在场时「每 4 回合一次支援攻击」的结算入口。
//
// 口径校准（2026-12-24，依据 I18nData_Xls_1.lua:4748/4780 Skilloverview_lv1Desc_15700101/15700201 与用户确认）：
//   - 浮空支援在场期间停止自然回能，普通行动不扣除 holdingCost；
//   - elapsed = e.Round - 入场回合 >= 4 时触发一次支援攻击，并在实际攻击时扣除一次 holdingCost(3)；
//   - 战术点不足 holdingCost 时挂起 supportparam=24（CombatSupportBase.lua:99-137 判退场），自动离场不占回合；
//   - 攻击本身是 supportparam=23 的 stage（CombatMainController.lua:1771 播 99900034 支援攻击特效+语音）。
//
// 调用时机与下发方式（t252 关键改动）：必须在**玩家本回合行动结算之后、
// BuildRoundSkillPush 之前**调用。stage 暂存到 e.pendingStrike，由
// BuildRoundSkillPush 追加进玩家 MAIN 的同一个 6018 包，客户端按
// MAIN → … → APPEND 的链在一次演出里消费完 —— 支援攻击不再自己占一包 6018
// （旧实现那样做会让客户端把它当成玩家这一回合的行动）。
func (e *CombatEngine) PrepareFloatingSupportStrike() {
	e.mu.Lock()
	defer e.mu.Unlock()
	rt := e.SkillFWLiveLocked()
	for _, result := range rt.casts {
		if result.Native == e.LastSkillRes && result.Push != nil {
			return
		}
	}
	rt.PrepareFloatingSupportStrikeLocked()
}

func (rt *SkillFWLiveRuntime) PrepareFloatingSupportStrikeLocked() {
	e := rt.Engine
	e.pendingStrike = nil
	e.pendingStrikeAllDead = false
	stage, allDead := e.floatingStrikeStageLocked()
	if stage == nil {
		return
	}
	e.pendingStrike = stage
	e.pendingStrikeAllDead = allDead
}

// 出手前不足、最后一击耗尽以及回合末兜底都属于本回合支援仍生效的情形。
// 离场先于回能结算时也必须保留这一回合的停回能标记。
func (e *CombatEngine) exitFloatingForEnergyLocked(u *SupportUnit) {

	u.Active = false
	e.supportFloatingEnterRound = 0
	e.supportNextStrikeRound = 0
	e.supportFloatingLeaveRound = e.Round
	e.clearSupportAuraLocked()
	e.observeSupportLocked("energy_exit", e.supportPt)
}

// floatingStrikeStageLocked 结算浮空支援的一次周期攻击。调用方必须已持有 e.mu（写）。
//
// 返回 nil = 本回合无支援攻击：未入场/未到节拍/本回合已打过/玩家这一回合没出手。
func (e *CombatEngine) floatingStrikeStageLocked() (*pb.CombatStageDataBag, bool) {
	if !e.supportEnabled || e.supportStrikeRound == e.Round {
		return nil, false
	}
	u := e.supportUnitByTypeLocked(2)
	if u == nil || !u.Active {
		return nil, false
	}
	_, rogue := supportRogueSpecForOverview(u.OverviewID)
	res := e.LastSkillRes
	if res == nil || (e.playerSide != "" && res.ActorSide != e.playerSide) || (e.playerSide == "" && res.ActorSide == SideEnemy) {
		return nil, false
	}
	if e.supportFloatingEnterRound <= 0 || u.AttackOverviewID <= 0 || u.AttackSumID <= 0 {
		return nil, false
	}
	if e.supportNextStrikeRound <= 0 || e.Round < e.supportNextStrikeRound {
		return nil, false
	}
	if e.supportPt < u.HoldingCost {
		// 战术点不足：自动离场，不占行动回合（随玩家 MAIN 同包的 SPSKILL stage 下发）。
		e.exitFloatingForEnergyLocked(u)
		// 这一支是**出手前**就付不起 ⇒ 本回合没有攻击幕，出场行走纯「出场」（15700x03）。
		e.pendingSupport = &pendingSupportAction{unit: u, action: SupportActionAutoLeave, activeExit: false}
		log.Printf("[COMBAT] 浮空支援能量不足自动离场 pos=%d 支援=%d 能量=%d 需=%d",
			u.Pos, u.SupportID, e.supportPt, u.HoldingCost)
		return nil, false
	}
	// 选目标：存活敌人按血量升序（低血优先补刀），取 AttackTargetNum 个。
	opponents := e.opposingTeamForSideLocked(e.playerSide)
	targets := make([]*CombatFighter, 0, len(opponents))
	for _, em := range opponents { // 键 1-based，禁止下标遍历
		if em != nil && !em.IsDead && (!rogue || (em.HP > 0 && em.Side != e.playerSide)) {
			targets = append(targets, em)
		}
	}
	if len(targets) == 0 {
		return nil, false
	}
	sort.SliceStable(targets, func(i, j int) bool {
		if rogue && targets[i].HP == targets[j].HP {
			return targets[i].Position < targets[j].Position
		}
		return targets[i].HP < targets[j].HP
	})
	targetNum := u.AttackTargetNum
	if u.AttackSumID > 0 {
		if sumCfg, ok := config.GetConfigManager().GetSkillSum(u.AttackSumID); ok && sumCfg != nil && sumCfg.TargetAmount != 0 {
			targetNum = sumCfg.TargetAmount
		}
	}
	n := int(targetNum)
	if n <= 0 || n > len(targets) {
		n = len(targets)
	}
	targets = targets[:n]
	// 「每 4 回合消耗部分战术点，进行一次支援攻击」：仅在实际触发攻击时扣除一次 holdingCost。
	beforePt := e.supportPt
	if u.HoldingCost > 0 {
		e.supportPt -= u.HoldingCost
		if e.supportPt < 0 {
			e.supportPt = 0
		}
	}
	e.observeSupportLocked("strike", beforePt)
	log.Printf("[COMBAT] 浮空支援周期攻击 pos=%d 支援=%d ov=%d 第%d回合 -%d 剩余能量=%d/%d",
		u.Pos, u.SupportID, u.AttackOverviewID, e.Round, u.HoldingCost, e.supportPt, e.supportMax)
	stage, allDead := e.supportStrikeStageLocked(u, SupportActionFloatingStrike, SupportStageParam, targets,
		u.AttackOverviewID, u.AttackSumID, u.AttackBranchID)
	e.supportStrikeRound = e.Round
	if u.HoldingCost > 0 && e.supportPt < u.HoldingCost {
		// 本次攻击扣费后已不足以支持下次支援攻击：立即摘除光环与在场标记，并在本回合
		// 同包 APPEND(23) 之后同步附带纯离场 SPSKILL(24, 15700x03)，避免后续连续敌方回合
		// 或我方眩晕/空行动回合造成客户端模型滞留或漏收退场演出。
		e.exitFloatingForEnergyLocked(u)
		if e.pendingSupport == nil {
			e.pendingSupport = &pendingSupportAction{unit: u, action: SupportActionAutoLeave, activeExit: false}
		}
		log.Printf("[COMBAT] 浮空支援攻击后战术点不足立即自动离场 pos=%d 支援=%d 剩余能量=%d 需=%d",
			u.Pos, u.SupportID, e.supportPt, u.HoldingCost)
	} else {
		e.supportNextStrikeRound = e.Round + supportStrikeInterval
	}
	return stage, allDead
}

const (
	supportStateSpeedDown       int32 = 50000049 // 速度下降（bsInfluence=109, buffItemShow=50999209）
	supportStateTinonoSpeedDown int32 = 21000031 // 提诺诺 15600399 专用速度下降（bsType=0 不可驱散, bsInfluence=109, buffItemShow=50999209）
	supportStateStatusHit       int32 = 50000389 // 状态命中上升（bsInfluence=10, buffItemShow=50999010）
	supportStateAtkUp           int32 = 50000001 // 攻击力上升（bsInfluence=1, buffItemShow=50999001）
	supportItemEmpowerAtk       int32 = 50998001 // 肉鸽〈强化攻击〉
	supportItemBurnReset        int32 = 50998002 // 肉鸽〈烧伤重置〉
	supportItemElecInfect       int32 = 50998003 // 肉鸽〈电击感染〉
)

type supportRogueFirepowerSpec struct {
	OverviewID  int32
	SumAtkRatio float64
	DefPierce   float64
}

var supportRogueFirepowerSpecs = map[int32]supportRogueFirepowerSpec{
	15600181: {OverviewID: 15600181, SumAtkRatio: 0.60, DefPierce: 0.30},
	15600182: {OverviewID: 15600182, SumAtkRatio: 0.60, DefPierce: 0.30},
	15600183: {OverviewID: 15600183, SumAtkRatio: 0.60, DefPierce: 0.30},
	15600184: {OverviewID: 15600184, SumAtkRatio: 0.60, DefPierce: 0.30},
	15600281: {OverviewID: 15600281, SumAtkRatio: 1.20, DefPierce: 0},
	15600282: {OverviewID: 15600282, SumAtkRatio: 1.20, DefPierce: 0},
	15600283: {OverviewID: 15600283, SumAtkRatio: 1.20, DefPierce: 0},
	15600284: {OverviewID: 15600284, SumAtkRatio: 1.20, DefPierce: 0},
	15600381: {OverviewID: 15600381, SumAtkRatio: 0.80, DefPierce: 0},
	15600382: {OverviewID: 15600382, SumAtkRatio: 0.80, DefPierce: 0},
	15600383: {OverviewID: 15600383, SumAtkRatio: 0.80, DefPierce: 0},
	15600384: {OverviewID: 15600384, SumAtkRatio: 0.80, DefPierce: 0},
}

func supportRogueFirepowerSpecForOverview(ov int32) (supportRogueFirepowerSpec, bool) {
	s, ok := supportRogueFirepowerSpecs[ov]
	return s, ok
}

type supportNextSkillCharge struct {
	DmgBonus float64 // next non-basic skill damage bonus (0.50 or 1.00)
	PostCnt  int32   // next non-basic skill post cleanse(1)+heal(10% maxHP) repeat count
}

func (e *CombatEngine) grantSupportRogueChargeLocked(f *CombatFighter, dmgBonus float64, postCnt int32) {
	if e == nil || f == nil {
		return
	}
	if e.supportRogueCharges == nil {
		e.supportRogueCharges = make(map[*CombatFighter]*supportNextSkillCharge)
	}
	cur := e.supportRogueCharges[f]
	if cur == nil {
		cur = &supportNextSkillCharge{}
		e.supportRogueCharges[f] = cur
	}
	if dmgBonus > 0 {
		cur.DmgBonus = dmgBonus
	}
	if postCnt > 0 {
		cur.PostCnt = postCnt
	}
}

func isSupportNonBasicActiveSkill(sk *CombatSkill) bool {
	if sk == nil || sk.IsPassive {
		return false
	}
	if sk.SkillPos > 0 {
		return sk.SkillPos > 1
	}
	return sk.Index > 1
}

// ConsumeSupportNextSkillDmgBonusLocked consumes pending Rogue Mel 15600183 next-non-basic-skill damage bonus.
// The caller must hold e.mu for writing.
func (e *CombatEngine) ConsumeSupportNextSkillDmgBonusLocked(actor *CombatFighter, sk *CombatSkill) float64 {
	if e == nil || actor == nil || !isSupportNonBasicActiveSkill(sk) {
		return 0
	}
	c := e.supportRogueCharges[actor]
	if c == nil || c.DmgBonus <= 0 {
		return 0
	}
	bonus := c.DmgBonus
	c.DmgBonus = 0
	return bonus
}

// TriggerSupportNextSkillPostLocked consumes pending Rogue Mel 15600184 next-non-basic-skill post cleanse+heal.
// The caller must hold e.mu for writing.
func (e *CombatEngine) TriggerSupportNextSkillPostLocked(actor *CombatFighter, sk *CombatSkill) int32 {
	if e == nil || actor == nil || actor.IsDead || !isSupportNonBasicActiveSkill(sk) {
		return 0
	}
	c := e.supportRogueCharges[actor]
	if c == nil || c.PostCnt <= 0 {
		return 0
	}
	cnt := c.PostCnt
	c.PostCnt = 0
	for i := int32(0); i < cnt; i++ {
		e.removeFighterBuffsByTypeLocked(actor, 2, 1)
		e.supportHealMaxHPPctLocked(actor, 10, nil)
	}
	return cnt
}

func supportFighterHasItemShow(f *CombatFighter, itemShow int32) bool {
	if f == nil || itemShow <= 0 {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.ItemShow == itemShow {
			return true
		}
	}
	return false
}

func (e *CombatEngine) supportHealMaxHPPctLocked(f *CombatFighter, pct int32, stage *pb.CombatStageDataBag) int32 {
	if e == nil || f == nil || f.IsDead || pct <= 0 {
		return 0
	}
	maxHP := f.EffectiveMaxHP()
	if maxHP <= 0 {
		maxHP = f.MaxHP
	}
	amount := int32(int64(maxHP) * int64(pct) / 100)
	if amount <= 0 {
		return 0
	}
	actual, _ := e.applyFighterHealLocked(nil, f, nil, amount, "support_heal")
	if actual <= 0 {
		return 0
	}
	if stage != nil {
		stage.Targetlist = append(stage.Targetlist, &pb.TargetUnitDataBag{
			DmgType:     proto.Int32(5),
			FinalValue:  proto.Int32(actual),
			PosIndex:    proto.Int32(f.Position),
			FinalHp:     proto.Int32(f.HP),
			NumSide:     proto.String(string(f.Side)),
			FinalShield: proto.Int32(f.Shield),
			MainTarget:  proto.Bool(false),
			// #25（B6-T1 §3.3-3）：支援治疗条目的 OrigenIndex 归一为 PosIndex（见上）。
			OrigenIndex: proto.Int32(f.Position),
		})
	} else {
		// Mel 113 (15600184) post-cast 10% MaxHP heal runs without a support stage;
		// emit genericHealBuffEffectID (51999998) so 6018 stage.Postbe syncs HP cleanly.
		e.queueBuffEffectLocked(buffEffectWire{
			Side:     string(f.Side),
			Pos:      f.Position,
			EffectID: genericHealBuffEffectID,
			Param1:   float32(actual),
			Param2:   float32(f.HP),
			Param3:   float32(f.Shield),
		})
	}
	return actual
}

func (e *CombatEngine) applySupportTinono399SpeedDownLocked(targets []*CombatFighter, stage *pb.CombatStageDataBag) {
	if e == nil || stage == nil {
		return
	}
	previousInStage, previousPost := e.inStage, e.stagePostEffects
	e.inStage, e.stagePostEffects = true, nil
	defer func() {
		attachBuffEffects(stage, fStagePostBE, e.stagePostEffects)
		postbs, postKeys := e.buffStateBagsWithAppliancesLocked(true, e.stageStateAppliances)
		e.stageStateAppliances = postKeys
		attachBuffStates(stage, fStagePostBS, postbs)
		e.inStage, e.stagePostEffects = previousInStage, previousPost
	}()
	for _, tgt := range targets {
		if tgt == nil || tgt.IsDead {
			continue
		}
		if spec := BuffSpecFromConfig(supportStateTinonoSpeedDown, 1); spec != nil {
			spec.Label = "support:15600399-spddown"
			e.applyBuffLocked(tgt.Side, tgt.Position, spec)
		}
	}
}

func (e *CombatEngine) applySupportRogueFirepowerEffectsLocked(rfSpec supportRogueFirepowerSpec, targets []*CombatFighter, stage *pb.CombatStageDataBag) {
	if e == nil || stage == nil {
		return
	}
	previousInStage, previousPost := e.inStage, e.stagePostEffects
	e.inStage, e.stagePostEffects = true, nil
	defer func() {
		attachBuffEffects(stage, fStagePostBE, e.stagePostEffects)
		postbs, postKeys := e.buffStateBagsWithAppliancesLocked(true, e.stageStateAppliances)
		e.stageStateAppliances = postKeys
		attachBuffStates(stage, fStagePostBS, postbs)
		e.inStage, e.stagePostEffects = previousInStage, previousPost
	}()

	allies := e.supportRogueLivingAlliesLocked()
	reduceUltCD := func(f *CombatFighter, n int32) {
		if f == nil || n <= 0 {
			return
		}
		if ult := f.Skills[3]; ult != nil && ult.CurrentCD > 0 {
			ult.CurrentCD -= n
			if ult.CurrentCD < 0 {
				ult.CurrentCD = 0
			}
		}
	}
	highestAtkAlly := func() *CombatFighter {
		if len(allies) == 0 {
			return nil
		}
		best := allies[0]
		for _, f := range allies[1:] {
			if f.EffectiveAtk() > best.EffectiveAtk() {
				best = f
			}
		}
		return best
	}

	switch rfSpec.OverviewID {
	case 15600181:
		for _, f := range allies {
			reduceUltCD(f, 1)
		}
	case 15600182:
		for _, f := range allies {
			delta := int32(2)
			if supportFighterHasItemShow(f, supportItemEmpowerAtk) {
				delta++
			}
			reduceUltCD(f, delta)
		}
	case 15600183:
		for _, f := range allies {
			reduceUltCD(f, 1)
			dmgBonus := 0.50
			if supportFighterHasItemShow(f, supportItemEmpowerAtk) {
				dmgBonus += 0.50
			}
			e.grantSupportRogueChargeLocked(f, dmgBonus, 0)
		}
	case 15600184:
		for _, f := range allies {
			reduceUltCD(f, 1)
			cnt := int32(1)
			if supportFighterHasItemShow(f, supportItemEmpowerAtk) {
				cnt = 2
			}
			e.grantSupportRogueChargeLocked(f, 0, cnt)
		}
	case 15600281:
		for _, f := range allies {
			if bs := BuffSpecFromConfig(supportStateStatusHit, 2); bs != nil {
				e.applyBuffLocked(f.Side, f.Position, bs)
			}
		}
	case 15600282:
		for _, f := range allies {
			if bs := BuffSpecFromConfig(supportStateStatusHit, 2); bs != nil {
				e.applyBuffLocked(f.Side, f.Position, bs)
			}
			if bs := BuffSpecFromConfig(supportStateAtkUp, 2); bs != nil {
				e.applyBuffLocked(f.Side, f.Position, bs)
			}
		}
	case 15600283:
		for _, f := range allies {
			if bs := BuffSpecFromConfig(supportStateStatusHit, 2); bs != nil {
				e.applyBuffLocked(f.Side, f.Position, bs)
			}
		}
		if caster := highestAtkAlly(); caster != nil {
			dur := int32(1)
			if supportFighterHasItemShow(caster, supportItemBurnReset) {
				dur = 2
			}
			for _, tgt := range targets {
				if tgt == nil || tgt.IsDead {
					continue
				}
				e.applyStateWithResistGateLocked(caster, tgt, buffStateBurn, 100, dur, stateApplyOptions{
					Cause:              "support:15600283:burn:resist",
					Ordinal:            uint16(tgt.Position),
					LegacyHostile:      true,
					QueueResistFloat:   true,
					IncludeAtkSnapshot: true,
				})
			}
		}
	case 15600284:
		for _, f := range allies {
			if bs := BuffSpecFromConfig(supportStateStatusHit, 2); bs != nil {
				e.applyBuffLocked(f.Side, f.Position, bs)
			}
		}
		if caster := highestAtkAlly(); caster != nil {
			hasInfect := supportFighterHasItemShow(caster, supportItemElecInfect)
			for _, tgt := range targets {
				if tgt == nil || tgt.IsDead {
					continue
				}
				sp := ActiveBuffSpec{StateID: buffStateElectric, Probability: 100, Duration: 2}
				if e.b03L02ApplyElectricLocked(caster, tgt, sp, "rogue-firepower:284") && hasInfect {
					e.ensureSameCastStateInstancesLocked(tgt, SameCastInstanceRequest{
						StateID: buffStateElectric, Want: 2, Dur: 2, Reason: "rogue-firepower:284-infect",
					})
				}
			}
		}
	case 15600381:
		for _, f := range allies {
			e.supportHealMaxHPPctLocked(f, 30, stage)
		}
	case 15600382:
		for _, f := range allies {
			e.supportHealMaxHPPctLocked(f, 45, stage)
		}
	case 15600383:
		for _, f := range allies {
			e.removeFighterBuffsByTypeLocked(f, 2, 1)
			e.supportHealMaxHPPctLocked(f, 30, stage)
		}
	case 15600384:
		for _, f := range allies {
			e.supportHealMaxHPPctLocked(f, 20, stage)
			if bs := BuffSpecFromConfig(h05ClariceLimitedState, 0); bs != nil {
				bs.Uses = 1
				e.applyBuffLocked(f.Side, f.Position, bs)
			}
		}
	}
}

func (e *CombatEngine) clearBuffIsNewForKeysLocked(keys map[BuffApplicationKey]struct{}) {
	if e == nil || len(keys) == 0 {
		return
	}
	for _, m := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range m {
			if f == nil {
				continue
			}
			for _, b := range f.Buffs {
				if b != nil && b.IsNew {
					if _, ok := keys[b.Application]; ok {
						b.IsNew = false
					}
				}
			}
		}
	}
}

// BuildImmediateSupportRoundBag 构造点选浮空入场/设备入场/召回后立即下发的 6018 回合包（不占当前行动回合）。
// 同包 roundendbs 会按 BuffApplicationKey 抑制 prebs 中已播过的新挂状态，防止客户端重复飘字/挂特效。
func (e *CombatEngine) BuildImmediateSupportRoundBag() *pb.CombatRoundDataBag {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	stage, priorExit, preKeys := e.takePendingSupportStageForPushLocked(nil)
	if stage == nil {
		return nil
	}
	fightlist := []*pb.CombatStageDataBag{stage}
	if priorExit != nil {
		fightlist = append(fightlist, priorExit)
	}
	if eff := e.takePendingSupportEffectStageLocked(); eff != nil {
		fightlist = append(fightlist, eff)
	}
	e.clearBuffIsNewForKeysLocked(preKeys)
	roundendbs := e.buffStateBagsForLocked(true, preKeys)
	a1, a2 := e.assistSupFlagsLocked(e.playerSide)
	return &pb.CombatRoundDataBag{
		Roundnum:       proto.Int32(e.Round),
		Mainskillindex: proto.Int32(0),
		Fightlist:      fightlist,
		Hasresult:      proto.Bool(false),
		Resultparam:    proto.String(""),
		Cdlist:         []*pb.SkillInfoDataBag{},
		Alivelist:      []*pb.CombatUnitDataBag{},
		Roundendbe:     []*pb.BuffEffectDatabag{},
		Roundendbs:     roundendbs,
		Deathlist:      []*pb.CombatDeathDataBag{},
		Patchlist:      []*pb.CombatUnitDataBag{},
		Maincp:         proto.Int32(0),
		Battleid:       proto.Int32(e.BattleID),
		Waveindex:      proto.Int32(e.currentWaveLocked()),
		Assistsup1:     proto.Int32(a1),
		Assistsup2:     proto.Int32(a2),
		Roundside:      proto.String(string(e.playerSide)),
	}
}

// ResumeSameActorTurn 在不占回合的 6028 支援演出收尾（6019->6015）后恢复原当前行动者，
// 不推进时间轴或触发重复的回合开始/整巡钩子，并顺延浮空支援计数以保持真实回合间隔。
func (e *CombatEngine) ResumeSameActorTurn() *CombatFighter {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	if e.CurrentActor != nil && !e.CurrentActor.IsDead {
		if !e.isCurrentExtraTurnActorLocked(e.CurrentActor) && e.CurrentActor.Proceeding < 1.0 {
			e.CurrentActor.Proceeding = 1.0
		}
		if e.supportFloatingEnterRound > 0 {
			e.supportFloatingEnterRound++
		}
		if e.supportNextStrikeRound > 0 {
			e.supportNextStrikeRound++
		}
		actor := e.CurrentActor
		e.mu.Unlock()
		return actor
	}
	e.mu.Unlock()
	return e.AdvanceTimeline()
}
