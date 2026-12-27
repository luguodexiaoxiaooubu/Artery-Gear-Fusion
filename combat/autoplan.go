package combat

import (
	"fmt"
	"log"
	"sort"
	"sync"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/pb"

	"server/model"
)

// 自动战斗「技能释放方案」域（t6）：1007 载荷解析 + 方案选招 + selectAutoPriority 选目标。
//
// 协议与客户端实证（docs/agent_cache/module_notes/autobattle_persistence_strategy_forensics.md §1.2 / §2.2）：
//
//	SetAgAutoSkillC2S（PlayerAndMall.proto:592）
//	  { required int32 agUniqId = 1; repeated AUTOSKILL autoSkill = 2;
//	    optional int32 squadId = 3; optional int32 autoSkillIndex = 4; }
//	AutoSkill（Msg.proto:687）  { id=1(战姬 TableID) index=2(方案序号) skillConfig=3 change=4 use=5 name=6 }
//	SkillConfig（Msg.proto:678）{ skillPos=1 selectAutoCondition=2 selectAutoPriority=3 index=4 skillId=5 }
//	客户端发包：UIAutoSettingCtrl.lua:1342 SendSkill（mSkillData 拷贝后填 agUniqId/squadId/autoSkillIndex）。
//
// 只解析上述已取证 tag；未取证的 tag 一律按 wire type 整段跳过，不臆造字段语义。
// 方案语义（客户端 CombatMainController.lua:2237-2563）：
//   - Slots 按 Index 升序 = 释放优先级（值越小越先试）；
//   - 未出现在 Slots 中的 skillPos = 该技能被禁用（客户端只遍历列表内技能）；
//   - selectAutoCondition = 释放条件；selectAutoPriority = 目标选择优先级。
//
// 与 t5 的目标策略接口兼容：本文件不引用 t5 的 TargetPriority 常量；selectAutoPriority
// 未配置（0）时 ChooseTargetsBySelectPriority 返回 nil，调用方继续走 t5 的 bossFilter
// 策略；配置了非零值则按 TargetpriorityData_Xls 全表策略选目标（含 5=优先 Boss/精英）。

type SkillPlanSlot = model.SkillPlanSlot
type AutoSkillPlan = model.AutoSkillPlan

// SetAgAutoSkillReq 是 1007 SetAgAutoSkillC2S 的解析结果。
type SetAgAutoSkillReq struct {
	AgUniqID       int32           `json:"ag_uniq_id"`
	SquadID        int32           `json:"squad_id"`
	AutoSkillIndex int32           `json:"auto_skill_index"`
	Plans          []AutoSkillPlan `json:"auto_skill"`
}

// ParseSetAgAutoSkillC2S 解析 1007 请求体（Protobuf 线格式，手写 codec，不依赖生成代码）。
func ParseSetAgAutoSkillC2S(body []byte) (*SetAgAutoSkillReq, error) {
	message := &pb.SetAgAutoSkillC2S{}
	if err := proto.Unmarshal(body, message); err != nil {
		return nil, fmt.Errorf("SetAgAutoSkill: %w", err)
	}
	req := &SetAgAutoSkillReq{
		AgUniqID: message.GetAgUniqId(), SquadID: message.GetSquadId(), AutoSkillIndex: message.GetAutoSkillIndex(),
	}
	for _, item := range message.GetAutoSkill() {
		plan := AutoSkillPlan{TableID: item.GetId(), PlanID: item.GetIndex(), Change: item.GetChange(), Use: item.GetUse(), Name: item.GetName()}
		for _, slot := range item.GetSkillConfig() {
			plan.Slots = append(plan.Slots, SkillPlanSlot{
				SkillPos: slot.GetSkillPos(), Condition: slot.GetSelectAutoCondition(),
				Priority: slot.GetSelectAutoPriority(), Index: slot.GetIndex(), SkillID: slot.GetSkillId(),
			})
		}
		req.Plans = append(req.Plans, plan)
	}
	return req, nil
}

func MarshalSetAgAutoSkillRsp(errorCode int32) []byte {
	data, err := proto.Marshal(&pb.SetAgAutoSkill_S2C{ErrorCode: proto.Int32(errorCode)})
	if err != nil {
		log.Printf("[Combat] MarshalSetAgAutoSkillRsp marshal failed (errCode=%d): %v", errorCode, err)
		return nil
	}
	return data
}

// hpPercentOf 返回战斗单位当前生命百分比（MaxHP 非正时按满血处理，避免除零）。
func hpPercentOf(f *CombatFighter) int32 {
	if f == nil || f.MaxHP <= 0 {
		return 100
	}
	return int32(int64(f.HP) * 100 / int64(f.MaxHP))
}

// aliveAlliesOf 统计与 f 同侧的存活单位数（含 f 自身）。
// 兼容旧签名：只有玩家池时等价于旧实现（敌方 f 恒 0），生产路径请用
// AutoConditionMetFor 内部的「双侧」统计。
func aliveAlliesOf(f *CombatFighter, players map[int32]*CombatFighter) int32 {
	matched, _ := autoConditionSideStat(f, players, nil, true, nil)
	return matched
}

// autoConditionWarned 只让每个未知条件/优先级 ID 打一次告警，避免每回合刷屏。
var autoConditionWarned sync.Map

// autoPlanWarnOnce 同一个 key 只记一条日志。
func autoPlanWarnOnce(key, format string, args ...any) {
	if _, loaded := autoConditionWarned.LoadOrStore(key, struct{}{}); loaded {
		return
	}
	log.Printf(format, args...)
}

// autoConditionTables 把敌我两个单位表并成固定长度的数组，避免每次求值分配切片。
// 同一单位只会出现在其中一个表里（引擎侧 Players/Enemies 互斥）。
func autoConditionTables(players, enemies map[int32]*CombatFighter) [2]map[int32]*CombatFighter {
	return [2]map[int32]*CombatFighter{players, enemies}
}

// autoConditionSideStat 统计「与 f 同侧（sameSide=true）或异侧」的存活单位数与其中
// 满足 pred 的数量。pred 为 nil 时只统计总数。死亡单位一律不计。
//
// 为什么同时遍历敌我两表：AutoConditionMet 的调用方（玩家自动回合）既可能是玩家单位
// 也可能在测试/特殊玩法里是敌方单位，按 Side 过滤比按「players=友方」猜测更可靠。
func autoConditionSideStat(f *CombatFighter, players, enemies map[int32]*CombatFighter, sameSide bool, pred func(*CombatFighter) bool) (matched, total int32) {
	if f == nil {
		return 0, 0
	}
	for _, table := range autoConditionTables(players, enemies) {
		for _, u := range table {
			if u == nil || u.IsDead {
				continue
			}
			if (u.Side == f.Side) != sameSide {
				continue
			}
			total++
			if pred == nil || pred(u) {
				matched++
			}
		}
	}
	return matched, total
}

// fighterHasStateInfluence 判断单位是否持有 Duration>0 且 bsInfluence==influence 的状态。
func fighterHasStateInfluence(f *CombatFighter, influence int32) bool {
	return fighterCountStateInfluence(f, influence) > 0
}

// fighterHasActiveStealth 判断单位是否持有 Duration>0 的隐匿状态（含 5005 及 1013+50999505）。
func fighterHasActiveStealth(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	for _, b := range f.Buffs {
		if b != nil && b.Duration > 0 && isStealthBuffState(b.StateID) {
			return true
		}
	}
	return false
}

// fighterCountStateInfluence 统计单位身上 Duration>0 且 bsInfluence==influence 的状态数。
func fighterCountStateInfluence(f *CombatFighter, influence int32) int32 {
	if f == nil || f.IsDead {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	var count int32
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil && cfg.Influence == influence {
			count++
		}
	}
	return count
}

// autoCondHPBelow 生成「生命百分比低于 pct」谓词。
func autoCondHPBelow(pct int32) func(*CombatFighter) bool {
	return func(u *CombatFighter) bool { return hpPercentOf(u) < pct }
}

// autoCondDebuffAtLeast 生成「减益状态数 >= n」谓词（bsType 2/4 或控制类，与驱散同源）。
func autoCondDebuffAtLeast(n int) func(*CombatFighter) bool {
	return func(u *CombatFighter) bool { return int(t239DebuffCount(u)) >= n }
}

// autoCondBuffAtLeast 生成「增益状态数 >= n」谓词（bsType 1 或护盾，与驱散同源）。
func autoCondBuffAtLeast(n int) func(*CombatFighter) bool {
	return func(u *CombatFighter) bool { return int(t239BuffCount(u)) >= n }
}

// autoCondStateInfluence 生成「持有 bsInfluence 族状态」谓词。
func autoCondStateInfluence(influence int32) func(*CombatFighter) bool {
	return func(u *CombatFighter) bool { return fighterHasStateInfluence(u, influence) }
}

// effectiveInterTurnCD returns the effective remaining cooldown of a skill on u when
// inspected during actor's turn. Because TickActorCooldownsLocked runs at u's own turn
// start (after u's first turn) instead of turn end (HelpData 100302 desc3), another
// non-overheated unit that already started its first turn carries a +1 inter-turn offset.
func effectiveInterTurnCD(u, actor *CombatFighter, rawCD int32) int32 {
	if rawCD <= 0 {
		return 0
	}
	if u != nil && u != actor && u.hasStartedFirstTurn && !fighterHasOverheat(u) {
		return rawCD - 1
	}
	return rawCD
}

// autoCondUltOnCD 生成「必杀槽（3）冷却中」谓词（按 actor 视角对齐回合末 CD 口径）。
func autoCondUltOnCDFor(actor *CombatFighter) func(*CombatFighter) bool {
	return func(u *CombatFighter) bool {
		if u == nil {
			return false
		}
		ult := u.Skills[3]
		return ult != nil && effectiveInterTurnCD(u, actor, ult.CurrentCD) > 0
	}
}

// autoCondUltOnCD 兼容无 actor 参数的自身必杀冷却判定。
func autoCondUltOnCD(u *CombatFighter) bool {
	if u == nil {
		return false
	}
	ult := u.Skills[3]
	return ult != nil && ult.CurrentCD > 0
}

// AutoConditionMet 求值 SkillConfig.selectAutoCondition（兼容旧签名）。
//
// 旧签名不带敌方映射：凡是依赖敌方信息的条件（2001xxxx/1008xxxx/1011xxxx/1012xxxx/
// 1013xxxx/15019341）一律返回 false —— 信息缺失时「条件不成立」比「条件恒成立」安全，
// 不会让 AI 在条件未满足时把技能当无条件放掉。生产路径用 AutoConditionMetFor。
func AutoConditionMet(f *CombatFighter, cond int32, players map[int32]*CombatFighter) bool {
	return AutoConditionMetFor(f, cond, players, nil)
}

// AutoConditionMetFor 求值 SkillConfig.selectAutoCondition（Client CombatconditionData_Xls 真源）。
//
// 覆盖 SkilloverviewData_Xls*.json 实存的全部 38 个非零条件（2026-11-30 复核）：
//
//	10010001/04/05/06        自身生命 <80/50/40/30%
//	10011002                 自身能量 >= 80
//	10012001                 自身有增益状态
//	10013001/02              自身有 1 个 / >=2 个减益状态
//	10014011/12/13/21        己方存活 <3 / <2 / ==1 / <4（有角色阵亡）
//	10015001                 自身必杀冷却中
//	10016101                 自身隐匿（bsInfluence 5005）
//	10080001/02              敌方有电击 / 烧伤
//	10090001/02              友方有减益 / 友方有 >=2 减益
//	10100001                 友方全体处于减益
//	10110001/02              敌方全体处于减益 / 增益
//	10120001/02              敌方有减益 / 敌方有 >=2 减益
//	10130001/02              敌方有增益 / 敌方有 >=2 增益
//	15019341                 敌方有眩晕
//	15191401                 效果目标（自身阵营）存活数 >1
//	20010001/03/04/05/06     敌方有生命 <80/60/50/40/30%
//	30010001/03/04/05/06     友方有生命 <80/60/50/40/30%
//	30015001                 友方有必杀冷却中
//
// 配表外的未知 ID 走告警日志后维持「满足」（不锁死玩家技能），但每个 ID 只告警一次。
func AutoConditionMetFor(f *CombatFighter, cond int32, players, enemies map[int32]*CombatFighter) bool {
	if cond == 0 {
		return true
	}
	if f == nil {
		return true
	}
	anyAlly := func(pred func(*CombatFighter) bool) bool {
		m, _ := autoConditionSideStat(f, players, enemies, true, pred)
		return m > 0
	}
	anyFoe := func(pred func(*CombatFighter) bool) bool {
		m, _ := autoConditionSideStat(f, players, enemies, false, pred)
		return m > 0
	}
	allAllies := func(pred func(*CombatFighter) bool) bool {
		m, t := autoConditionSideStat(f, players, enemies, true, pred)
		return t > 0 && m == t
	}
	allFoes := func(pred func(*CombatFighter) bool) bool {
		m, t := autoConditionSideStat(f, players, enemies, false, pred)
		return t > 0 && m == t
	}
	switch cond {
	// ---- 自身 ----
	case 10010001:
		return hpPercentOf(f) < 80
	case 10010004:
		return hpPercentOf(f) < 50
	case 10010005:
		return hpPercentOf(f) < 40
	case 10010006:
		return hpPercentOf(f) < 30
	case 10011002:
		return f.CP >= 80
	case 10012001:
		return autoCondBuffAtLeast(1)(f)
	case 10013001:
		return autoCondDebuffAtLeast(1)(f)
	case 10013002:
		return autoCondDebuffAtLeast(2)(f)
	case 10014011:
		allies, _ := autoConditionSideStat(f, players, enemies, true, nil)
		return allies < 3
	case 10014012:
		allies, _ := autoConditionSideStat(f, players, enemies, true, nil)
		return allies < 2
	case 10014013:
		allies, _ := autoConditionSideStat(f, players, enemies, true, nil)
		return allies == 1
	case 10014021:
		allies, _ := autoConditionSideStat(f, players, enemies, true, nil)
		return allies < 4
	case 10015001:
		return autoCondUltOnCD(f)
	case 10016101:
		return fighterHasActiveStealth(f)
	// ---- 敌方状态 ----
	case 10080001:
		return anyFoe(autoCondStateInfluence(BuffStateInfluenceElectric))
	case 10080002:
		return anyFoe(autoCondStateInfluence(BuffStateInfluenceBurn))
	// ---- 友方状态 ----
	case 10090001:
		return anyAlly(autoCondDebuffAtLeast(1))
	case 10090002:
		return anyAlly(autoCondDebuffAtLeast(2))
	case 10100001:
		return allAllies(autoCondDebuffAtLeast(1))
	// ---- 敌方状态（全体/任意） ----
	case 10110001:
		return allFoes(autoCondDebuffAtLeast(1))
	case 10110002:
		return allFoes(autoCondBuffAtLeast(1))
	case 10120001:
		return anyFoe(autoCondDebuffAtLeast(1))
	case 10120002:
		return anyFoe(autoCondDebuffAtLeast(2))
	case 10130001:
		return anyFoe(autoCondBuffAtLeast(1))
	case 10130002:
		return anyFoe(autoCondBuffAtLeast(2))
	// ---- 角色专属 ----
	case 15019341:
		return anyFoe(autoCondStateInfluence(BuffInfluenceStun))
	case 15191401:
		// 「效果目标的己方存活数大于1」：15019202 族技能的目标池是己方（boxType 2），
		// 因此效果目标的己方 == 施法者阵营；以同侧存活数 >1 表达。
		allies, _ := autoConditionSideStat(f, players, enemies, true, nil)
		return allies > 1
	// ---- 敌方生命百分比 ----
	case 20010001:
		return anyFoe(autoCondHPBelow(80))
	case 20010003:
		return anyFoe(autoCondHPBelow(60))
	case 20010004:
		return anyFoe(autoCondHPBelow(50))
	case 20010005:
		return anyFoe(autoCondHPBelow(40))
	case 20010006:
		return anyFoe(autoCondHPBelow(30))
	// ---- 友方生命百分比 / 冷却 ----
	case 30010001:
		return anyAlly(autoCondHPBelow(80))
	case 30010003:
		return anyAlly(autoCondHPBelow(60))
	case 30010004:
		return anyAlly(autoCondHPBelow(50))
	case 30010005:
		return anyAlly(autoCondHPBelow(40))
	case 30010006:
		return anyAlly(autoCondHPBelow(30))
	case 30015001:
		return anyAlly(autoCondUltOnCDFor(f))
	default:
		autoPlanWarnOnce(fmt.Sprintf("auto-condition-%d", cond),
			"[Combat] 自动战斗条件 %d 不在 CombatconditionData 已知集合内，按「满足」处理（不锁死技能）", cond)
		return true
	}
}

// ChooseSkillForWithPlan 按玩家自定义技能方案选招（1007）。
//
// An empty plan uses the current equipment. Saved plans can fall back only to a legal basic attack.
func ChooseSkillForWithPlan(f *CombatFighter, plan []SkillPlanSlot, players map[int32]*CombatFighter, foes ...map[int32]*CombatFighter) *CombatSkill {
	var enemies map[int32]*CombatFighter
	if len(foes) > 0 {
		enemies = foes[0]
	}
	return ChooseAutoSkill(f, plan, players, enemies, nil)
}

// AutoSkillTrace observes the same gate evaluation as the actual selection.
type AutoSkillTrace func(slot SkillPlanSlot, reason string)

func ChooseAutoSkill(f *CombatFighter, plan []SkillPlanSlot, players, enemies map[int32]*CombatFighter, trace AutoSkillTrace) *CombatSkill {
	if f == nil || len(f.Skills) == 0 {
		return nil
	}
	if len(plan) == 0 {
		plan = EquippedAutoPlan(f)
	}
	ordered := make([]SkillPlanSlot, len(plan))
	copy(ordered, plan)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Index != ordered[j].Index {
			return ordered[i].Index < ordered[j].Index
		}
		return ordered[i].SkillPos < ordered[j].SkillPos
	})
	// t68：5103 技能干扰及 Rogue 106001 下方案里的主动技同样不可执行，只保留普攻槽位。
	locked := fighterHasSkillLock(f) || f.RogueBasicOnly
	try := func(slot SkillPlanSlot, fallback bool) *CombatSkill {
		sk := resolveSkillSlotForPlan(f, slot.SkillPos)
		reason := ""
		switch {
		case sk == nil || sk.IsPassive || isBattleStartOnlyPseudoActive(sk) || (fallback && isNonBasicSkill(sk)):
			reason = "unavailable"
		case sk.CurrentCD > 0:
			reason = "cooldown"
		case locked && isNonBasicSkill(sk):
			reason = "locked"
		case players != nil && !autoAllyAvailable(f, sk, players, enemies):
			reason = "no_ally"
		case !skillAffordableForNormalCast(f, sk):
			reason = "energy"
		case !CanCastSpecialGate(f, sk):
			reason = "special_gate"
		case !AutoConditionMetFor(f, slot.Condition, players, enemies):
			reason = "condition"
		}
		if reason != "" {
			if trace != nil {
				trace(slot, reason)
			}
			return nil
		}
		if trace != nil {
			if fallback {
				trace(slot, "basic_fallback")
			} else {
				trace(slot, "selected")
			}
		}
		return sk
	}
	for _, slot := range ordered {
		if sk := try(slot, false); sk != nil {
			return sk
		}
	}
	return try(SkillPlanSlot{SkillPos: 1}, true)
}

// resolveSkillSlotForPlan 按「技能槽位 SkillPos」解析方案要释放的技能。
//
// 旧实现直接 f.Skills[slot.SkillPos]：f.Skills 的 map key 来自 BuildAGSkills* 的装配
// 顺序（i+1），而方案槽位来自 SkilloverviewData.skillPos。当前 151 名战姬两者恒等，
// 但形态/专武/RANK 表一旦插入顺序变化，就会把 S3 释放成 S2（修罗 S3 错位的同类风险）。
// 解析顺序：
//  1. map key 命中且 SkillPos 一致（或技能未标注 SkillPos 的旧夹具）→ 直接用；
//  2. 遍历 f.Skills 找 SkillPos 真正匹配的技能；
//  3. 仍找不到才回退 map key（保持历史行为，不因脏数据把技能禁用）。
func resolveSkillSlotForPlan(f *CombatFighter, skillPos int32) *CombatSkill {
	if f == nil || skillPos <= 0 {
		return nil
	}
	direct := f.Skills[skillPos]
	if direct != nil && (direct.SkillPos == 0 || direct.SkillPos == skillPos) {
		return direct
	}
	for _, sk := range f.Skills {
		if sk != nil && sk.SkillPos == skillPos {
			return sk
		}
	}
	return direct
}

// isBattleStartOnlyPseudoActive reports whether sk is a battle-start-only skill
// whose config row has isPassive=0 (15103411 波动强化) so AI plans never cast it
// repeatedly as an active team-wide buff.
func isBattleStartOnlyPseudoActive(sk *CombatSkill) bool {
	return sk != nil && sk.OverviewID == 15103411
}

// SkillPlanTargetPriority 取某技能槽在方案里配置的目标选择优先级（0 = 未配置 / 该槽不在方案内）。
func SkillPlanTargetPriority(plan []SkillPlanSlot, skillPos int32) int32 {
	for _, slot := range plan {
		if slot.SkillPos == skillPos {
			return slot.Priority
		}
	}
	return 0
}

// 目标选择优先级用到的 BuffstateData.bsInfluence 家族（2026-11-30 对配表只读复核）：
//
//	15    回避率上升（18 行，bsIcon=buff_dodgeup / buff_dodgeupL）
//	102   防御力下降（216 行，debuff_defdown）
//	109   速度下降（110 行，debuff_spddown）
//	5003  免疫（54 行，buff_immunity）
//	5998  竖琴师的诅咒（3 行，debuff_harpcurse）
//
// 识藏明锋不是 influence 家族，只有 50192210 这一行（15019202/205/206 战初赋予）。
const (
	autoPrioInfluenceEvadeUp   int32 = 15
	autoPrioInfluenceDefDown   int32 = 102
	autoPrioInfluenceSpdDown   int32 = 109
	autoPrioInfluenceImmune    int32 = 5003
	autoPrioInfluenceHarpCurse int32 = 5998
	autoPrioStateSamePos       int32 = 50192210
)

// selectPriorityScore 返回某单位在 selectAutoPriority 下的排序分数：**越小越优先**。
// 无法归类的优先级返回 ok=false，调用方按位置升序兜底（并只告警一次）。
//
// 语义真源：TargetpriorityData_Xls.description（全部 34 个技能表实存 ID）。
func selectPriorityScore(actor, u *CombatFighter, priority int32) (int32, bool) {
	if u == nil {
		return 0, false
	}
	switch priority {
	case 1: // 优先选取生命比例最低的目标
		return hpPercentOf(u), true
	case 2: // 优先选取生命比例最高的目标
		return -hpPercentOf(u), true
	case 3: // 优先选取最大生命值低的目标
		return u.MaxHP, true
	case 4: // 优先选取最大生命值高的目标
		return -u.MaxHP, true
	case 5: // 优先选取精英怪和首领
		if u.IsBoss {
			return 0, true
		}
		return 1, true
	case 6: // 优先选取克制属性的目标
		if actor != nil && ElementBeats(actor.Element, u.Element) == 1 {
			return 0, true
		}
		return 1, true
	case 7: // 优先选择不被克制属性的目标
		if actor != nil && ElementBeats(actor.Element, u.Element) == -1 {
			return 1, true
		}
		return 0, true
	case 8: // 优先选择攻击力高的目标
		return -u.EffectiveAtk(), true
	case 9: // 优先选择行动条最靠前的目标
		return -int32(u.Proceeding * 1000), true
	case 10: // 优先选择行动条最靠后的目标
		return int32(u.Proceeding * 1000), true
	case 17: // 优先选择剩余冷却最长的角色
		var cd int32
		for _, sk := range u.Skills {
			if sk != nil && sk.CurrentCD > 0 {
				cd += effectiveInterTurnCD(u, actor, sk.CurrentCD)
			}
		}
		return -cd, true
	case 18: // 优先选择生命值最低的目标
		return u.HP, true
	case 19: // 优先选择生命值最高的目标
		return -u.HP, true
	case 20: // 优先选择速度最低的目标
		return u.EffectiveSpd(), true
	case 21: // 优先选择速度最高的目标
		return -u.EffectiveSpd(), true
	case 1100: // 优先选择无属性的目标
		if u.Element <= 0 {
			return 0, true
		}
		return 1, true
	case 1101, 1102, 1103: // 优先选择 热熔/苍晶/电磁 属性的目标
		if u.Element == priority-1100 {
			return 0, true
		}
		return 1, true
	case 1201, 1202, 1203, 1204: // 优先选择 N 号位的目标
		if u.Position == priority-1200 {
			return 0, true
		}
		return 1, true
	case 1401: // 优先选择腐蚀状态最多的目标
		return -corrosionStackCount(u), true
	case 1402: // 优先选择电击状态最多的目标
		return -fighterCountStateInfluence(u, BuffStateInfluenceElectric), true
	case 1403: // 优先选择烧伤状态最多的目标
		return -fighterCountStateInfluence(u, BuffStateInfluenceBurn), true
	case 1404: // 优先选择防御力下降状态的目标
		return -fighterCountStateInfluence(u, autoPrioInfluenceDefDown), true
	case 1405: // 优先选择减速下降状态的目标
		return -fighterCountStateInfluence(u, autoPrioInfluenceSpdDown), true
	case 1406: // 优先选择眩晕状态的目标
		return -fighterCountStateInfluence(u, BuffInfluenceStun), true
	case 1407: // 优先选择宕机状态的目标
		return -fighterCountStateInfluence(u, BuffInfluenceDowntime), true
	case 1501: // 优先选择增益状态最少的目标
		return int32(t239BuffCount(u)), true
	case 1502: // 优先选择减益状态最少的目标
		return int32(t239DebuffCount(u)), true
	case 1601: // 优先选择增益状态最多的目标
		return -int32(t239BuffCount(u)), true
	case 1602: // 优先选择减益状态最多的目标
		return -int32(t239DebuffCount(u)), true
	case 15000803: // 优先选择防护罩状态的目标
		return -fighterShieldStateCount(u), true
	case 15006003: // 优先选择回避率上升状态的目标
		return -fighterCountStateInfluence(u, autoPrioInfluenceEvadeUp), true
	case 15019202: // 优先选择处于识藏明锋
		return -fighterStateIDCount(u, autoPrioStateSamePos), true
	case 15290101: // 优先选择竖琴师的诅咒状态最多的目标
		return -fighterCountStateInfluence(u, autoPrioInfluenceHarpCurse), true
	case 15903901: // 优先选择免疫状态的目标
		return -fighterCountStateInfluence(u, autoPrioInfluenceImmune), true
	default:
		autoPlanWarnOnce(fmt.Sprintf("auto-priority-%d", priority),
			"[Combat] 自动战斗目标优先级 %d 不在 TargetpriorityData 已知集合内，按位置升序兜底", priority)
		return 0, false
	}
}

// fighterShieldStateCount 统计单位身上 Duration>0 的护盾族状态（bsInfluence 5099）。
func fighterShieldStateCount(f *CombatFighter) int32 {
	if f == nil || f.IsDead {
		return 0
	}
	var count int32
	for _, b := range f.Buffs {
		if b != nil && b.Duration > 0 && isShieldBuffState(b.StateID) {
			count++
		}
	}
	return count
}

// fighterStateIDCount 统计单位身上某个具体 BuffstateData 行（Duration>0）的数量。
func fighterStateIDCount(f *CombatFighter, stateID int32) int32 {
	if f == nil || f.IsDead || stateID <= 0 {
		return 0
	}
	var count int32
	for _, b := range f.Buffs {
		if b != nil && b.StateID == stateID && b.Duration > 0 {
			count++
		}
	}
	return count
}

// ChooseTargetsBySelectPriority 按 SkillConfig.selectAutoPriority 选目标（客户端
// CombatMainController.lua:2456-2557 只实现了 1..5，其余按 TargetpriorityData_Xls 全表补齐）。
//
// 覆盖 TargetpriorityData_Xls 里的全部非零优先级：
//
//	1/2/3/4     生命比例最低/最高、最大生命最低/最高
//	5           精英/首领优先
//	6/7         属性克制 / 不被克制
//	8/9/10      攻击力高、行动条最前/最后
//	17/18/19    剩余冷却最长、生命值最低/最高
//	20/21       速度最低/最高
//	1100~1103   无属性 / 热熔 / 苍晶 / 电磁
//	1201~1204   指定站位
//	1401~1407   腐蚀/电击/烧伤/防御下降/速度下降/眩晕/宕机 最多
//	1501/1502   增益/减益最少
//	1601/1602   增益/减益最多
//	15000803/15006003/15019202/15290101/15903901  护盾/回避上升/识藏明锋/竖琴师诅咒/免疫
//
// 配表里还有 1 个脏值 10090001（条件 ID 误填进 selectAutoPriority 列，技能表仅 1 行）；
// 它按「未知优先级」处理：位置升序 + 一次性告警，不同技能因此被锁死。
//
// priority <= 0（未配置）返回 nil，调用方保持既有 BossFilter / 位置升序路径不变。
// 排序键 = (优先级分数, 位置升序)，因此同一输入的结果确定，不引入随机。
// caster 是可选第 4 参（变参只为兼容历史 3 参调用点），只用于属性克制类（6/7）；
// 不传时这两类退化为位置升序。
func ChooseTargetsBySelectPriority(units map[int32]*CombatFighter, amount, priority int32, caster ...*CombatFighter) []*CombatFighter {
	if priority <= 0 {
		return nil
	}
	var actor *CombatFighter
	if len(caster) > 0 {
		actor = caster[0]
	}
	type scored struct {
		u     *CombatFighter
		score int32
	}
	list := make([]scored, 0, len(units))
	for _, u := range units {
		if u == nil || u.IsDead {
			continue
		}
		score, _ := selectPriorityScore(actor, u, priority)
		list = append(list, scored{u: u, score: score})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if priority == 1 || priority == 2 {
			leftCross, rightCross := autoHPCross(list[i].u, list[j].u)
			if leftCross != rightCross {
				if priority == 1 {
					return leftCross < rightCross
				}
				return leftCross > rightCross
			}
			return list[i].u.Position < list[j].u.Position
		}
		if list[i].score != list[j].score {
			return list[i].score < list[j].score
		}
		return list[i].u.Position < list[j].u.Position
	})
	if amount > 0 && int32(len(list)) > amount {
		list = list[:amount]
	}
	out := make([]*CombatFighter, 0, len(list))
	for _, it := range list {
		out = append(out, it.u)
	}
	return out
}
