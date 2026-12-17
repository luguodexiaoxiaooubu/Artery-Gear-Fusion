package combat

// 支援系统内核（t64 建立，t250 重做下发通道）。
//
// 客户端真源（铁律4 精读）：
//   - 6028 请求动作码：11=火力、21=浮空、22=召回、31=设备
//     （UICombatCtrl.lua:974-988 → SocketReqCenter.lua:285-289）。
//   - 支援位槽位：7=浮空(type2)、8=火力(type1)、9=设备(type3)。
//   - supportready 三态：0=可放(btn_opensup)、1=禁用隐藏、2=浮空在场可召回(btn_supreturn)
//     （CombatMainController.lua:1142-1148）。
//
// t250 下发通道（旧实现两处错误，这就是「支援战姬不生效」的根因）：
//   1. 火力支援本身**占用当前行动回合**（技能描述逐字），必须是 MAIN stage
//      （stageparam=1、supportparam=11），客户端 RoundMainBegin 的
//      issupportstage 分支（actpos>6）直接演支援位出手；
//   2. 浮空/设备入场「不占用当前行动回合」，但必须在该主行动开始前演出。
//      因此入场 stage 标 PREPARE(6)，并与玩家自身 MAIN(1) 放进同一个
//      CombatRoundDataBag；客户端在 STANDBY 先消费 PREPARE，结束后继续
//      同一包的 MAIN（CombatMainController.lua:1277-1288、1329-1347）。
//      独立推 6028 包没有 MAIN，会被 beginWithoutMain 提前结束该回合。
//   3. 召回/自动离场/到期离场仍走 SPSKILL(5)，浮空周期攻击仍走 APPEND(2)。
//   具体数值/光环/立场见 support_ops.go。
//
// 能量模型（蓝图 §1.2）：初始 init、每回合 +gain、上限 max；释放扣 supportCost。
// 配表 CombatsectionconfigData 全 0 时按蓝图给出的 id0/id1/id2 默认 10/2/16 兜底。
// 「每回合 +gain 的时机」是蓝图标注的**假设**，需实机校准（PROGRESS 已登记偏差）。

import (
	"fmt"
	"log"

	"google.golang.org/protobuf/proto"

	"server/pb"
)

// 支援位槽位（蓝图 §1.7）。
const (
	SupportPosFloating  int32 = 7 // 浮空 supportType=2，动作码 21
	SupportPosFirepower int32 = 8 // 火力 supportType=1，动作码 11
	SupportPosAssist    int32 = 9 // 设备 supportType=3，动作码 31
)

// 6028 请求动作码 = 客户端 SendMsg_RoundSupportSkill(supportType) 的参数。
const (
	SupportActionFirepower int32 = 11 // 火力支援
	SupportActionFloating  int32 = 21 // 浮空支援
	SupportActionRecall    int32 = 22 // 召回浮空
	SupportActionAssist    int32 = 31 // 设备支援

	// 下面两个是**服务端下发**的 supportparam（客户端只读不请求），
	// 语义由 CombatMainController.lua:1771 与 CombatSupportBase.lua:99-137 锁定：
	SupportActionFloatingStrike int32 = 23 // 浮空在场每 4 回合的支援攻击（APPEND stage）
	SupportActionAutoLeave      int32 = 24 // 战术点不足，空中支援自动离场（SPSKILL stage）
	// SupportActionExpire 设备型（supportType=3）立场到期的离场 stage 动作码。
	// 客户端 CombatSupportBase.lua:99-137 对 24/33/34 逐句同效（停援+SetActive(false)+
	// 图标禁用+清常驻），三者原具体数值无源 ⇒ **本值是工程编码选择**，取未被服务端
	// 既有语义占用的 33（24 已被「战术点不足自动离场」占用，借用会串语义）。
	SupportActionExpire int32 = 33
)

// supportready 三态（CombatMainController.lua:1142-1148）。
const (
	SupportReadyAvailable int32 = 0 // 可放（btn_opensup）
	SupportReadyDisabled  int32 = 1 // 禁用/隐藏
	SupportReadyRecall    int32 = 2 // 浮空在场可召回（btn_supreturn）
)

// SupportStageParam APPEND stage 的 stageparam 值。
// 客户端 CombatDataManager 按 stageparam 分桶：1=MAIN、2=APPEND（单条覆盖）。
// 浮空支援的**周期攻击**（supportparam=23）走这条：客户端 RoundAppendBegin 会播
// combatUI_supportattack 横幅。⚠ 该横幅的文案是「援护攻击」，**不是「支援出手」**：
//   - 文案真源：I18nData_Xls_1.lua:14861 `["combatUI_supportattack"]=「援护攻击」`；
//   - 播放点：work/device_lua_all/CombatMainController.lua:1464（在 RoundAppendBegin 内）。
//
// 原注释写「语义上就是『支援出手』这一幕」是笔误（t47 注释更正）；准确说法：APPEND 幕借用的是
// 「援护攻击」这条机制名。⇒ 入场走 PREPARE(6)，离场/召回走 SPSKILL(5)。
// 本段只描述通道选择，不涉及任何概率。
const SupportStageParam int32 = 2

// SupportStageParamPrepare 是 ROUNDSTAGE.PREPARE。浮空/设备入场 stage
// 与玩家正常 MAIN 同包下发，客户端在 STANDBY 先消费本段，再进入 MAIN。
const SupportStageParamPrepare int32 = 6

// SupportStageParamSPSkill SPSKILL stage 的 stageparam 值（ROUNDSTAGE.SPSKILL=5）。
// 浮空支援的**退场/召回**以及设备立场离场走这条（supportparam 22/24/33）。
//
// 为什么不是 APPEND(2)：APPEND 会走 RoundAppendBegin 强制播
// combatUI_supportattack「援护攻击」横幅（同文件 :1464），这就是用户说的
// 「你把支援写成援护攻击了」。
//
// SPSKILL 与 APPEND 在同一条消费链上（MAIN → COUNTER → ADDITION → SPSKILL → RoundEnd，
// 同文件 :1296-1305），RoundSPSkillBegin（:1510-1523）不播任何横幅，且 StageReset
// 按 actpos>6 取支援位演员 ⇒ 演出就是「支援位进场」，不占玩家行动回合。
const SupportStageParamSPSkill int32 = 5

// SupportStageParamMain MAIN stage 的 stageparam 值。
// 火力支援占用当前行动回合，走 MAIN 桶（客户端 RoundMainBegin）。
const SupportStageParamMain int32 = 1

// supportErrorCode 支援请求被拒时回给客户端的错误码。
//
// 不能使用 pb.ErrorEnum_ErrorEnum_FAIL（= -1）：errorCode 是 protobuf 的
// int32 varint，负值会编码成 10 字节并让客户端解码成超大数；客户端
// ErrorMessageHandler 也会因此取不到文案。统一用 SysError（正值）。
const supportErrorCode int32 = int32(pb.ErrorEnum_ErrorEnum_SysError)

// 能量缺省（CombatsectionconfigData 全 0 兜底；蓝图 §1.2 id0/id1/id2 均为 10/2/16）。
const (
	DefaultSupportInitialEnergy int32 = 10
	DefaultSupportGainEnergy    int32 = 2
	DefaultSupportMaxEnergy     int32 = 16
)

// SupportUnit 一个已装入战斗的支援位。
//
// 属性无配表源（SupportagData 只有 battleValue 评分，无 baseHP/atk/def），
// 6014 单位包的血量与等级统一由 supportUnitBagLocked 使用
// [CALIBRATED-USER-AUTH-20261208] 定标常量（supportCalibUnitMaxHP/supportCalibUnitLevel）构造。
type SupportUnit struct {
	Pos           int32
	SupportID     int32
	SupportType   int32
	ShowAG        int32
	Favorability  int32
	OverviewID    int32
	SkillSumID    int32
	SkillBranchID int32
	SupportCost   int32
	HoldingCost   int32
	SupportCheck  int32
	EternalEffect int32
	// 浮空支援（type2）的「周期支援攻击」技能行（157001xx 组 note=_攻击 那行），
	// 由 supportStartup 用 config.SupportFloatingAttackSkill 预解析后带入，
	// 引擎层不持有 ConfigManager。全 0 = 该支援没有攻击行，TryFloatingSupportStrike 放弃出手。
	AttackOverviewID int32
	AttackSumID      int32
	AttackBranchID   int32
	AttackTargetNum  int32
	// Active 浮空/设备是否在场（在场时 supportready=2，浮空每 4 回合可支援攻击）。
	Active bool
}

// SupportIDs 返回本场已装入的支援战姬 id（去重保序）。
//
// t211：代理作战每轮结算要把「这一轮有哪些支援战姬参与」记进账本，6029
// 才有料可回填。supportUnits 是私有字段，这里只暴露只读快照，不改引擎状态。
func (e *CombatEngine) SupportIDs() []int32 {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if len(e.supportUnits) == 0 {
		return nil
	}
	seen := make(map[int32]struct{}, len(e.supportUnits))
	ids := make([]int32, 0, len(e.supportUnits))
	for _, u := range e.supportUnits {
		if u == nil || u.SupportID == 0 {
			continue
		}
		if _, ok := seen[u.SupportID]; ok {
			continue
		}
		seen[u.SupportID] = struct{}{}
		ids = append(ids, u.SupportID)
	}
	return ids
}

// ConfigureSupport 装入支援位并初始化能量。
//
// initEnergy/gainEnergy/maxEnergy 来自 CombatsectionconfigData（battleType 索引）；
// 三者全 0（配表未配置或老存档）时按蓝图默认 10/2/16 兜底，避免支援永远灰。
func (e *CombatEngine) ConfigureSupport(units []*SupportUnit, initEnergy, gainEnergy, maxEnergy int32, enabled bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.supportUnits = units
	if !enabled || len(units) == 0 {
		e.supportEnabled = false
		e.supportPt = 0
		e.supportMax = 0
		e.supportGain = 0
		e.applySupportRogueEquipBonusesLocked()
		return
	}
	if initEnergy == 0 && gainEnergy == 0 && maxEnergy == 0 {
		initEnergy, gainEnergy, maxEnergy = DefaultSupportInitialEnergy, DefaultSupportGainEnergy, DefaultSupportMaxEnergy
	}
	if maxEnergy <= 0 {
		maxEnergy = DefaultSupportMaxEnergy
	}
	if initEnergy > maxEnergy {
		initEnergy = maxEnergy
	}
	e.supportEnabled = true
	e.supportPt = initEnergy
	e.supportMax = maxEnergy
	e.supportGain = gainEnergy
	e.applySupportRogueEquipBonusesLocked()
	log.Printf("[COMBAT] 支援装入 battleId=%d 支援位 %d 个 能量 %d/%d 每回合+%d",
		e.BattleID, len(units), initEnergy, maxEnergy, gainEnergy)
}

// SupportPt 返回当前支援能量（客户端 RefreshSupportPt 的 fill 分子）。
func (e *CombatEngine) SupportPt() int32 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.supportPt
}

// SupportReady 返回当前 supportready 三态。
func (e *CombatEngine) SupportReady() int32 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.supportReadyLocked()
}

// supportReadyLocked 计算 supportready：浮空在场=2（可召回），否则能量够=0、不够=1。
// 调用方必须已持有 e.mu。
func (e *CombatEngine) supportReadyLocked() int32 {
	if !e.supportEnabled {
		return SupportReadyDisabled
	}
	for _, u := range e.supportUnits {
		if u != nil && u.Active && u.SupportType == 2 {
			return SupportReadyRecall
		}
	}
	for _, u := range e.supportUnits {
		if u != nil && e.supportPt >= u.SupportCheck {
			return SupportReadyAvailable
		}
	}
	return SupportReadyDisabled
}

// AdvanceSupportEnergy 推进一个回合的支援自然回能（+supportGain，维持消耗由 CheckFloatingSupportUpkeep 扣减）。
//
// 口径锁定（2026-11-24，依据 SupportagData.holdingCost + UISupportAGCtrl SkillCost2 + Wiki「每回合消耗：3」）：
//   - 浮空支援入场消耗 supportCost（7），在场期间每回合（6019 RoundEnd）先回 supportGain(+2)，
//     再于 CheckFloatingSupportUpkeepLocked 扣除当回合维持消耗 holdingCost(3)（净 -1/回合）；
//   - 第 4 回合触发周期支援攻击时总共只扣当回合的 holdingCost(3)，不再额外重复扣费；
//   - 战术点不足以支付 holdingCost(3) 时触发 SupportActionAutoLeave(24) 自动离场。
//
// 返回 (新能量, 是否发生变化)，供调用方决定是否下发。
func (e *CombatEngine) AdvanceSupportEnergy() (int32, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.SkillFWLiveLocked().AdvanceSupportEnergyLocked()
}

// supportUnitByTypeLocked 按 6028 请求语义找目标支援位（type 1/2/3）。
// 调用方必须已持有 e.mu。
func (e *CombatEngine) supportUnitByTypeLocked(supportType int32) *SupportUnit {
	for _, u := range e.supportUnits {
		if u != nil && u.SupportType == supportType {
			return u
		}
	}
	return nil
}

// SupportPolicy 返回本场支援开关与能量阈值（服务端自动支援判定用）。
// check 取当前支援位里最小的 supportCheck（没有支援位时为 0）。
func (e *CombatEngine) SupportPolicy() (enabled bool, pt, maxPt, check int32) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if !e.supportEnabled || len(e.supportUnits) == 0 {
		return false, 0, 0, 0
	}
	for _, u := range e.supportUnits {
		if u == nil || u.SupportCheck <= 0 {
			continue
		}
		if check == 0 || u.SupportCheck < check {
			check = u.SupportCheck
		}
	}
	return true, e.supportPt, e.supportMax, check
}

// BuildSupportPush 处理一次 6028 支援请求（含扣费与下发包构造）。
//
// 返回 (bag, errCode)：
//   - errCode != 9 → 拒绝（未开支援/无支援位/能量不足/skillsumid 缺失），
//     调用方只回错误 ACK，绝不下发空包 —— 客户端会按 actpos 找
//     playerSupportTable[7..9]，缺单位会直接报 nil 索引错误；
//   - errCode == 9 且 bag != nil → 该动作**占用本回合行动**（type1 火力），
//     bag 的 fightlist 是 MAIN stage（stageparam=1），调用方立即推 6028；
//   - errCode == 9 且 bag == nil → 入场型动作（浮空/设备/召回）已扣费并挂起，
//     由本回合玩家自身 MAIN 的 6018 同包尾巴下发 APPEND（见 support_ops.go）。
func (e *CombatEngine) BuildSupportPush(action int32) (*pb.CombatRoundDataBag, int32) {
	e.mu.Lock()
	defer e.mu.Unlock()
	rt := e.SkillFWLiveLocked()
	key := fmt.Sprintf("support:b%d:n%d", e.BattleID, rt.supportSeq+1)
	return rt.RunSupportLocked(key, action)
}

const (
	// [CALIBRATED-USER-AUTH-20261208] HOLD-ENG-02 (B2-9b):
	// SupportagData carries no baseHP/baseAtk/baseDef columns; calibrate 6014 pos7-9
	// support unit bags explicitly so CombatSupportBase.Init renders consistent HP/Level.
	supportCalibUnitMaxHP int32 = 10000
	supportCalibUnitLevel int32 = 60
)

// supportUnitBagLocked 构造 6014 里 pos7-9 的支援位单位包（[CALIBRATED-USER-AUTH-20261208]）。
func supportUnitBagLocked(e *CombatEngine, u *SupportUnit) *pb.CombatUnitDataBag {
	if u == nil {
		return nil
	}
	return &pb.CombatUnitDataBag{
		Side:       proto.String(string(e.playerSide)),
		Id:         proto.Int32(u.SupportID),
		Showid:     proto.Int32(u.ShowAG),
		Pos:        proto.Int32(u.Pos),
		Hp:         proto.Int32(supportCalibUnitMaxHP),
		Maxhp:      proto.Int32(supportCalibUnitMaxHP),
		Cp:         proto.Int32(0),
		Shield:     proto.Int32(0),
		Proceeding: proto.Float32(0),
		Skilllist: []*pb.SkillInfoDataBag{{
			Side:      proto.String(string(e.playerSide)),
			Pos:       proto.Int32(u.Pos),
			Skillovid: proto.Int32(u.OverviewID),
			Cd:        proto.Int32(0),
			Skilllv:   proto.Int32(1),
			Sumid:     proto.Int32(u.SkillSumID),
		}},
		Level:        proto.Int32(supportCalibUnitLevel),
		Isag:         proto.Bool(true),
		Iselite:      proto.Bool(false),
		Mask:         proto.Int32(0),
		Weary:        proto.Int32(-1),
		Life:         proto.Int32(1),
		Showbufflist: emptyBuffStateBag(),
	}
}
