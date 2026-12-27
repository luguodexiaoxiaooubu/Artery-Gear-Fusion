package combat

// BUFF 内核（t20 / 批次A）
//
// 设计要点：
//   1. 真值全部来自配表（BuffstateData / BuffeffectData / BuffseverData），服务端不臆造 buff。
//   2. 属性修正层（与 EffectiveAttr 实现逐字一致）：
//        最终面板 = (基础(含装备) + Σ绝对值flat) × (1 + Σ千分比/1000)
//      先加后乘，下限夹到 1。排异反应的 -50% 用千分比形式
//      （atkVary/defVary/spdVary = -500）表达。
//   3. 线上报文的三张表（showbufflist / preparebelist / preparebslist / roundendbe / roundendbs）
//      在服务端 pb 里是**缺失的**（server/proto 是客户端 proto 的子集，且宿主无 protoc），
//      因此用 protobuf-go 的 unknown-field 注入补齐：
//        - BuffStateDataBag 服务端是 {id=1, val=2}，客户端是 {buffstateid=1, buffduration=2, buffisnew=3}；
//          id/val 恰好落在同号同类型上，只有 buffisnew(bool,3) 需要注入。
//        - BuffEffectDatabag 服务端完全没有，按 side=1/pos=2/buffeffectid=3/parameter1..3=4..6 手工编码后注入。
//      局限（已记入 module_notes）：注入字段不受 pb 校验，字段号错一位客户端就会静默丢弃，故全部写成常量并有守护测试。

import (
	"log"
	"math"
	"strings"
	"sync"

	"server/config"
)

// ---- 线上字段号（与客户端 client_dump/protos/Msg.proto:545-567 逐字对应）----

// AttrModifier 一条属性修正。
// 千分比类（AtkVary/DefVary/HPVar/Vary/SpdVary）Value 单位是千分之一（-500 = -50%）；
// 其它枚举是绝对值加减。
type AttrModifier struct {
	Enum  int32
	Value int32
}

// CombatBuff 挂在一个战斗单位身上的一个 buff 实例。
type CombatBuff struct {
	StateID  int32          `json:"state_id"`
	Duration int32          `json:"duration"` // 剩余回合；<=0 表示永久（不递减）
	IsNew    bool           `json:"is_new"`   // 客户端 buffisnew：为真才播施加浮字/特效
	Mods     []AttrModifier `json:"mods"`
	Label    string         `json:"label"` // 来源说明，仅日志用
	// EffectID 施加时用的 buffeffectid（与 BuffSpec.EffectID 同源）。
	// 回合末结算（TickBuffSettlement）靠它反查 BuffeffectData.beInfluence 决定
	// 这一下是掉血、回血还是什么都不做 —— 只靠 StateID 无法区分，
	// 因为同一个 BuffstateData 行可以配出不同 beInfluence 的效果。
	EffectID int32 `json:"effect_id"`
	// TickValue 每回合末结算的数值（DOT 伤害量 / HOT 治疗量），0 表示不结算。
	// 由施加方通过 BuffSpec.TickValue 给出：配表里**没有**这个数字
	//（BuffstateData 10 列 / BuffeffectData 6 列全都不含数值列，见下方批次1 说明）。
	TickValue         int32 `json:"tick_value"`
	SourceAtkSnapshot int32 `json:"source_atk_snapshot,omitempty"`
	// Uses 是「次数型」状态的剩余次数（t29）：>0 表示该状态由次数而非回合决定有效期，
	// 每消费一次减 1，减到 0 移除实例；0 表示非次数型（按 Duration 走既有 tick）。
	// 依据：原文「赋予〈受伤减轻〉状态 1 次」「赋予 1 次〈限次无敌〉」；配表无次数列，
	// 故次数只来自原文。本车道（组03）只需要能**读**它来区分「次数」与「回合」，
	// 好让神乐 S2「延长全部增益 1 回合」不去给限次状态加回合；
	// 与 lane06（组06 t29）同定义、同字段名，便于整合时共存。
	Uses int32 `json:"uses,omitempty"`
	// SourceSide / SourcePos 施加者战斗坐标（t250）。
	// 挑衅（bsInfluence=5107）的语义是「强制攻击该状态的添加者」，没有来源
	// 坐标就挑不出目标；同名刷新时按最新施加者覆盖（见 applyBuffLocked）。
	SourceSide UnitSide `json:"source_side,omitempty"`
	// Keep credit independent of later occupants of the same wave slot.
	sourceID, sourceShowID int32
	detachedSourcePos      int32 // retired slot for statistics only, never a live target
	SourcePos              int32 `json:"source_pos,omitempty"`
	// SkipFirstTick 首 tick 保护：仅当自身行动中由内部技能（不含 turn-start /
	// battle-start / wave-start / turn-end 及外部通用入口）给自身施加正面 Buff 时为 true；
	// 下一次 tickFighterBuffsLocked 跳过递减并消费标记。
	SkipFirstTick bool `json:"skip_first_tick,omitempty"`
	// IndependentInstance 为 true 时不与已有同 StateID 实例合并，创建独立指针实例，
	// 供事件驱动按指针精确清除的临时状态/护盾使用（如普莉希亚 β 盾）。
	IndependentInstance bool `json:"independent_instance,omitempty"`
	// Application 是本次施加事件的身份。它不改变战斗数值，也不落存档；
	// 服务端用它区分「同一施加在 postbs/roundendbs 重复通知」与
	// 不同来源、不同目标、不同叠层的合法同名状态。
	Application BuffApplicationKey
}

// BuffApplicationKey 以会话/回合/行动/施法者/目标/buffID/来源关联一次 BUFF 施加。
// Seq 区分同一帧内对同目标的多次合法施加；零值仅用于手工构造的测试夹具。
type BuffApplicationKey struct {
	SessionID  string
	Round      int32
	Action     int32
	CasterSide UnitSide
	CasterPos  int32
	TargetSide UnitSide
	TargetPos  int32
	BuffID     int32
	SourceSide UnitSide
	SourcePos  int32
	Seq        uint64
}

// BuffSpec 施加 buff 的规格（配表 → 运行时）。
//
// 【两个特效字段分属两个不同的命名空间，t94 已钉死，禁止混用】
//
//	EffectID         = 协议 BuffEffectDatabag.buffeffectid（Msg.proto:548-555），
//	                   合法域 = BuffeffectData_Xls.id ∪ {-1,-2,-3,-4} ∪ {0=不发}。
//	                   客户端 CombatActorBase:TriggerBuffEffect（CombatActorBase.lua:1362-1437）
//	                   直接拿它去 BuffeffectData_Xls.GetExcelData；:1382-1384 查不到就静默
//	                   return（不崩、不报错 → 错值等于白丢表现，最难发现的一类缺陷）。
//	SustainEffectID  = BuffstateData.bsSustainEffect 的原值，属于 **CombateffectData**
//	                   命名空间（7xxxxxx），当前协议里**没有任何字段承载它**，只作数据留存。
//	                   绝不能把它（或 bsAddEffect）赋给 EffectID —— 实测 bsAddEffect 非零
//	                   2133 行、bsSustainEffect 非零 648 行，与 BuffeffectData 的 id 全集
//	                   交集均为 **0**（t94 步骤0 独立复核）。
//
// 真正的桥是 BuffeffectData.beAddEffect：BuffeffectData 行本身就是「表现绑定」，
// 由 buffeffectid → 该行 → beAddEffect(7xxxxxx) → CombateffectData_Xls 播特效。
// 所以 7xxxxxx 只能出现在 beAddEffect 位置，不能出现在 buffeffectid 位置。
type BuffSpec struct {
	StateID  int32
	Duration int32
	Mods     []AttrModifier
	EffectID int32 // buffeffectid：BuffeffectData id 或 -1..-4 伪效果，0 表示不发
	// SustainEffectID = bsSustainEffect 原值（CombateffectData 命名空间，7xxxxxx）。
	// 实测 50503000（义肢排异）的施加特效为 0、持续特效为 7000601（note 逐字
	// "义肢疲劳DeBuff持续"），所以两个挂载点必须分开保存，不能共用一个字段。
	// 本字段**不上线**：协议无对应字段，仅保留配表事实供后续考古。
	SustainEffectID int32
	// Param1..3 是施加这一下要带给客户端的 parameter1~3（Msg.proto:558-567）。
	// 客户端 CombatActorBase:TriggerBuffEffect 的消费口径（t30 复核 CombatActorBase.lua:1403-1449）：
	//   parameter1 = 飘字数值 shownum；parameter2 = 结算后 HP；parameter3 = 结算后护盾。
	// 三者在 beInfluence=2/4/10001/11013/11025（掉血）与 3/5（回血）时才被读取；
	// beInfluence=1 读 parameter1 作行动条推进值；6/11023/11024 读 parameter2 作战力。
	// 填 0 表示该效果不涉及这些量（客户端 PrintHitNum(isdmg, 0) 不飘字但仍刷血条）。
	Param1 float32
	Param2 float32
	Param3 float32
	// TickValue 每回合末结算量（BuffSpec 层声明，落到 CombatBuff.TickValue）。
	// >0 时：beInfluence 属掉血类则每回合扣 TickValue 点 HP；
	// 属回血类则每回合回 TickValue 点 HP（夹到 EffectiveMaxHP）。
	TickValue         int32
	SourceAtkSnapshot int32 // application-time EffectiveAtk for supported attack-snapshot DOTs
	// Uses 次数型状态剩余次数（t29），落到 CombatBuff.Uses；0 = 非次数型。
	// 与 lane06（组06 t29）同定义同字段名，整合时可直接合并。
	Uses int32
	// SourceSide / SourcePos 施加者坐标，落到 CombatBuff 同名字段（t250 挑衅追源）。
	SourceSide UnitSide
	SourcePos  int32
	Label      string
	// IsDebuff 明确标注为减益（由 active_buffs / SkillAll 等上游传入）；
	// 为 true 时即使配置表 bsType 非 2/4 也严禁授予 SkipFirstTick。
	IsDebuff bool
	// SkipFirstTick 首 tick 保护请求：仅自身行动中由内部技能施加给自己的正面 Buff
	// （不含生命周期事件）在内部入口置 true；外部公开入口 ApplyBuff/ApplyShield
	// 强制清洗为 false。最终是否跳期由 applyBuffInternal 内 shouldSkipFirstTickLocked 统一裁决。
	SkipFirstTick bool
	// IndependentInstance 为 true 时不与已有同 StateID 实例合并，创建独立指针实例，
	// 供事件驱动按指针精确清除的临时状态/护盾使用。
	IndependentInstance bool
}

// buffeffectid < 0 的伪效果常量：客户端硬编码在 CombatActorBase.lua:1363-1379，
// **不查 BuffeffectData**，直接消费 parameter1~3。
const (
	// PseudoBuffEffectShield -1：parameter1 = 护盾值，客户端 self.shield = floor(p1)
	// 并刷新血条（CombatActorBase.lua:1364-1371）。
	PseudoBuffEffectShield int32 = -1
	// PseudoBuffEffectResist -2：飘字 combatUI_resist（:1372-1373）。
	PseudoBuffEffectResist int32 = -2
	// PseudoBuffEffectImmunity -3：飘字 combatUI_immunity（:1374-1375）。
	PseudoBuffEffectImmunity int32 = -3
	// PseudoBuffEffectReflection -4：飘字 combatUI_reflection（:1376-1377）。
	PseudoBuffEffectReflection int32 = -4
)

const (
	buffStateCorrosion int32 = 50000311
	buffStateBurn      int32 = 50000351
	buffStateElectric  int32 = 50000331
	// automaticDOTEffect 是真实 BuffeffectData id，但 beFloatText 经 I18n 为「分摊」。
	// 不能把机制类烧伤/腐蚀/感电 DOT 的每一跳都复用它，否则客户端会显示错误文案。
	// 自动状态 DOT 改走同族、无飘字的 HP-loss effect；施加状态本身仍由
	// BuffstateData.bsFloatText 显示「烧伤/腐蚀/感电」。
	automaticDOTEffect      int32 = 51000101
	automaticDOTEffectClean int32 = 51000103 // beInfluence=2, beFloatType=0, 无 beFloatText
)

// t11 超级猫球第三批用到的两个 BuffstateData 真实行（禁止臆造）：
//   - buffStateImmune 50000371：〈免疫〉族（bsInfluence=5003, buffItemShow=50999503,
//     bsIcon=buff_immunity），51300014「铜墙铁壁！」的免疫载体。
//   - buffStateShield 50001320：〈防护罩〉族（bsInfluence=5099, buffItemShow=50999701,
//     bsIcon=buff_shield），51300014 的防护罩图标载体（护盾值本身走 PseudoBuffEffectShield）。
const (
	buffStateImmune int32 = 50000371
	buffStateShield int32 = 50001320
)

// t13 反伤/反射：BuffstateData 反射行为标记（bsInfluence=28/1028）。
// 28=反射（reflect），1028=反伤（damage reflect，带 bsFloatText="buffstate_text_50000003"）。
// 两者语义相同（受击者将伤害反弹给攻击者），数值真源=config.ReflectionRatioPerMille。
// 实证行：50999013/50165220/50504014/150111801/150901021/40503101/40503102/40900301。
const (
	buffInfluenceReflect       int32 = 28
	buffInfluenceDamageReflect int32 = 1028
	// buffInfluenceMixed20001 20001 是混合大类，同时含反射行与减伤行（t91）：
	// 反射行 50165210（itemshow 50999028 / bsIcon buff_reflection，与 1028 反伤
	// 同文案同图标）；减伤行 50000401（itemshow 50999511 / buff_dmgreduction）。
	buffInfluenceMixed20001 int32 = 20001
	// buffItemShowReflection 50999028：20001 族真反射行的 itemshow（t91）。
	buffItemShowReflection int32 = 50999028
	// buffIconReflection "buff_reflection"：20001 族真反射行的 bsIcon（t91）。
	buffIconReflection = "buff_reflection"
)

// t68 技能干扰：BuffstateData 技能干扰行为标记（bsInfluence=5103）。
// 实证行：50000231（图标 debuff_skilllock，Itemshow 50999611「技能干扰」，见 skill_lock_t68_test.go）。
const BuffInfluenceSkillLock int32 = 5103

// t72 束缚：BuffstateData 行动条增减免疫行为标记（bsInfluence=5109）。
// 实证行：50999040（狸鞠 S3 15022203 载体，t71 取证；Itemshow 50999609
// 「不会受到行动条增减效果的影响」）。门控只认 Influence==5109，不认角色 id。
const BuffInfluenceChain int32 = 5109

// t79 武装过热：BuffstateData 展示 id（buffItemShow=50999612）。
// 对应 BuffstateData_Xls 50166320 / 50166321 / 50166322（debuff_uncold 技能无法自然冷却）。
// 严禁按 bsInfluence==5113 一刀切：同桶的 50999034 为禁疗（debuff_banheal，buffItemShow=50999606）。
const overheatItemShow int32 = 50999612

var overheatExplicitStates = map[int32]bool{
	50166320: true,
	50166321: true,
	50166322: true,
}

// WithSourceAtkSnapshot stores the source's effective ATK at application time.
func (s *BuffSpec) WithSourceAtkSnapshot(atk int32) *BuffSpec {
	if s != nil && isAttackSnapshotDOTState(s.StateID) {
		s.SourceAtkSnapshot = atk
	}
	return s
}

// BuffSpecFromConfig 依据 BuffstateData 构造施加规格，**含属性修正**（t7）。
//
// 【属性修正从哪来】BuffstateData 全 10 列没有任何数值列，数值写在
// BuffstateData.buffItemShow → ItemshowData.description 的中文描述里
// （如 50000001 → 50999001「攻击力上升50%」）。config.BuffModifiersForState
// 负责 stateID → description → []config.BuffModifier（已换算到引擎刻度），
// 这里 1:1 转成 AttrModifier 填进 Mods，combat 层不认中文、不做单位换算。
// 解析不出数值的 buff（「无法行动」「吸收伤害」等行为标记）Mods 为空 —— 宁缺勿错。
//
// 调用方仍可用 AddPercent/AddFlat 追加：排异 50503000 的描述
// 「攻击力、防御力、速度均下降50%」现在也能解析出 3 条 (14/15/17,-500)（t7 前由 t21 手工构造）。
//
// 【t94 修复】这里不再把 def.AddEffect(bsAddEffect) 赋给 EffectID。
// bsAddEffect 是 CombateffectData 命名空间（7xxxxxx），与 buffeffectid 要求的
// BuffeffectData 命名空间**零交集**；旧代码等于每挂一个 buff 就给客户端喂一个查不到的 id，
// 客户端 CombatActorBase.lua:1382 静默 return —— 表现白丢且无任何报错。
// 配置层不存在「BuffstateData → BuffeffectData」的映射列（已逐列求交验证），
// 因此按「宁缺勿错」下发 0；真正的桥 beAddEffect 需要 BuffeffectData 行做包装，
// 覆盖率仅 4/34，不具备通用性。详见 docs/agent_cache/module_notes/buff_kernel.md 的勘误。
func BuffSpecFromConfig(stateID int32, duration int32) *BuffSpec {
	spec := &BuffSpec{StateID: stateID, Duration: duration, Label: "config"}
	mgr := config.GetConfigManager()
	if def, ok := mgr.GetBuffState(stateID); ok {
		spec.EffectID = 0 // bsAddEffect 属 CombateffectData，禁止进 buffeffectid
		spec.SustainEffectID = def.SustainEffect
		if spec.Label == "config" {
			spec.Label = def.Icon
		}
	}
	// t7：属性修正（攻/防/速/暴击…）来自 ItemshowData.description 的文本解析，
	// 结果已是引擎刻度（千分比/万分比/点数），这里只做结构转换。
	if mgr != nil {
		if mods := mgr.BuffModifiersForState(stateID); len(mods) > 0 {
			spec.Mods = make([]AttrModifier, 0, len(mods))
			for _, m := range mods {
				if m.Value == 0 {
					continue
				}
				spec.Mods = append(spec.Mods, AttrModifier{Enum: m.Enum, Value: m.Value})
			}
		}
	}
	return spec
}

// PercentBuffSpec 构造百分比减益（排异反应 -50% 走这里）。
// atkPM/defPM/spdPM 是千分比，例如 -500 表示 -50%。
// AddPercent 追加一条千分比修正（14..17 = atkVary/defVary/hpVary/spdVary；
// -500 表示 -50%，与 game/ag_attr.go 的 attrVary=0.001 同口径）。支持链式调用。
func (s *BuffSpec) AddPercent(enum int32, perMille int32) *BuffSpec {
	if s != nil && perMille != 0 {
		s.Mods = append(s.Mods, AttrModifier{Enum: enum, Value: perMille})
	}
	return s
}

// AddFlat 追加一条绝对值修正（1..10 = atk/def/hp/spd/crit/cMul/acc/res/append/counter）。
// 与 AddPercent 构成"固定值 + 百分比"两层，结算时先加固定值再乘百分比，见 EffectiveAttr。
func (s *BuffSpec) AddFlat(enum int32, value int32) *BuffSpec {
	if s != nil && value != 0 {
		s.Mods = append(s.Mods, AttrModifier{Enum: enum, Value: value})
	}
	return s
}

// WithEffect 为一个 BuffSpec 指定 buffeffectid 与结算三参（链式，供施加方使用）。
//
// 服务端内部构造 DOT/HOT 的标准写法：
//
//	spec := BuffSpecFromConfig(stateID, 3).WithTick(effectID, dotDamage)
//
// 其中 effectID 必须是 BuffeffectData_Xls 里 beInfluence 属掉血/回血类的真实 id
// （IsValidBuffEffectID 会挡住 7xxxxxx 与负数伪效果：伪效果没有 Duration 语义，
// 挂成 DOT 会在回合末被当掉血类反复结算，语义错乱）。
func (s *BuffSpec) WithEffect(effectID int32) *BuffSpec {
	if s == nil {
		return s
	}
	if effectID > PseudoBuffEffectShield && IsValidBuffEffectID(effectID) {
		s.EffectID = effectID
	}
	return s
}

// WithTick 指定每回合末结算量（DOT 伤害 / HOT 治疗），并同步 BuffSpec.Param1。
// Param1 在施加瞬间也会随特效下发（客户端只对掉血/回血类读它），保持一致可避免
// 「施加时飘 0、回合末飘 N」的观感割裂。
func (s *BuffSpec) WithTick(tickValue int32) *BuffSpec {
	if s == nil {
		return s
	}
	if tickValue > 0 {
		s.TickValue = tickValue
		s.Param1 = float32(tickValue)
	}
	return s
}

// WithParams 直接指定下发用的 parameter1~3（护盾/行动条等非 DOT 类效果用）。
func (s *BuffSpec) WithParams(p1, p2, p3 float32) *BuffSpec {
	if s == nil {
		return s
	}
	s.Param1, s.Param2, s.Param3 = p1, p2, p3
	return s
}

func PercentBuffSpec(stateID int32, duration int32, atkPM, defPM, spdPM int32, label string) *BuffSpec {
	spec := &BuffSpec{StateID: stateID, Duration: duration, Label: label}
	if def, ok := config.GetConfigManager().GetBuffState(stateID); ok {
		spec.EffectID = 0 // 同 BuffSpecFromConfig：bsAddEffect 不是 buffeffectid
		spec.SustainEffectID = def.SustainEffect
	}
	if atkPM != 0 {
		spec.Mods = append(spec.Mods, AttrModifier{Enum: config.BuffAttrAtkVary, Value: atkPM})
	}
	if defPM != 0 {
		spec.Mods = append(spec.Mods, AttrModifier{Enum: config.BuffAttrDefVary, Value: defPM})
	}
	if spdPM != 0 {
		spec.Mods = append(spec.Mods, AttrModifier{Enum: config.BuffAttrSpdVary, Value: spdPM})
	}
	return spec
}

// BuffCast 一次「技能在段窗口内施加 buff」的请求（P1 交接点）。
// 权威来源（Skillbranch.Skills -> BuffstateData）仍在考证，批次 P2 接管自动装配；
// 当前由调用方显式给出，特效走 CombatStageDataBag.postbe（字段 10）。
type BuffCast struct {
	Side     UnitSide
	Pos      int32
	StateID  int32
	Duration int32
	EffectID int32
	Label    string
}

// ExtraRoundEffectIDs 11026 族「追加回合」演出 id（BuffeffectData.beInfluence==11026，共 62 行，
// 全部 beAddEffect=7000116 / beFloatType=3 / beFloatText=buffeff_text_51999002「追加回合」）。
// t42 裁定：机制由批次B 行动序列自理，本次只复刻官方飘字演出。
// 实测 id 全集见 t42 附录；这里取开头三条做稳定契约（数值语义不参与判定）。
var ExtraRoundEffectIDs = []int32{151100402, 151102903, 151103801}

// ExtraRoundEffectID 取一条 11026 族 id 用于「追加回合」飘字。
func ExtraRoundEffectID() int32 { return ExtraRoundEffectIDs[0] }

// ---- BUFF 批次1：持续伤害 / 持续治疗 / 护盾 的回合末结算 ----
//
// 【为什么数值由服务端算而不是查表】
// BuffstateData 只有 10 列（id/bsType/bsInfluence/buffItemShow/bsIcon/bsAddEffect/
// bsSustainEffect/bsFloatType/bsFloatText/soundID），BuffeffectData 只有 6 列
// （id/beInfluence/beAddEffect/beFloatType/beFloatText/soundID），**两张表都没有任何
// 伤害/治疗数值列**（t30 逐列复核 config/buff.go:31-52 与 server/data/config 实测）。
// 所以 DOT/治疗/护盾的量只能由服务端在施加时用 BuffSpec.Param1..3 显式给出，
// 这与「禁写死静态返回」并不冲突：数值来自施加方的技能计算，配表只决定表现。
//
// 【beInfluence 口径（客户端 CombatActorBase.lua:1403-1449 逐行核对）】
//
//	1                 -> RefreshPreceedCell(parameter1)      行动条
//	2/4/10001/11013/11025 -> BuffRefreshHpbar(true,  p1,p2,p3) 掉血
//	3/5               -> BuffRefreshHpbar(false, p1,p2,p3) 回血
//	6/11023/11024     -> RefreshRoleCP(parameter2)          战力
//
// 服务端必须自己把 p1/p2/p3 算成「飘字值 / 结算后 HP / 结算后护盾」，
// 否则客户端血条会跳到错误数值（这是 t30 修掉的核心缺陷）。
const (
	// BuffInfluenceHPLoss 掉血类 beInfluence（2 与 4 的区别只是客户端播不播受击动作）。
	BuffInfluenceHPLoss    int32 = 2
	BuffInfluenceHPLossAlt int32 = 4
	// BuffInfluenceHPGain 回血类。
	BuffInfluenceHPGain    int32 = 3
	BuffInfluenceHPGainAlt int32 = 5
	// BuffInfluencePreceed 行动条推进（parameter1）。
	BuffInfluencePreceed int32 = 1
	// BuffInfluenceShield 护盾类（t30 B3 新增）：BuffstateData_Xls 里 bsInfluence==5099
	// 的 205 行**全部**是 bsIcon ∈ {buff_shield(203), buff_shield_unchanging(2)}，
	// 语义唯一、零歧义 —— 这是配置层唯一一处「state ↔ 战斗语义」可以直接证实的对应关系。
	//
	// 客户端对 5099 不查 BuffeffectData（它自带 beInfluence），所以服务端不能用
	// resolveBuffInfluence 判它；护盾的正确下发通道是伪效果 buffeffectid=-1：
	// CombatActorBase.lua:1363-1371 `if recivebuffeffect.buffeffectid < 0 then`
	// 直接 `self.shield = math.floor(parameter1)` 并刷新血条。
	BuffInfluenceShield int32 = 5099
)

// ---------------------------------------------------------------------------
// t10：BuffstateData.bsInfluence 语义类别（与 IsShieldInfluence 同型，全部经全表
// 实测核对；gate 判定一律按 bsInfluence，不按 bsIcon——icon 存在跨类行，如
// 50999034 icon=debuff_banheal 但 bsInfluence=5113）。
// ---------------------------------------------------------------------------
const (
	// BuffInfluenceInvincible 5001：无敌（18 行 desc 全「伤害无效[，不能被解除]」，
	// icon=buff_invincible* 家族 18 行全 5001 零杂行）。客户端无对应展示分支，
	// 由服务端伤害结算端跳过扣血（战斗逻辑类别，非纯展示）。
	BuffInfluenceInvincible int32 = 5001
	// BuffInfluenceFirstAid 5002：急救/复活（14 行中 9 行可解析且值全部=30%：
	// 「死亡时，将会以30%生命值复活」；150900402 等 5 行无 itemShow 文本，同语义）。
	BuffInfluenceFirstAid int32 = 5002
	// BuffInfluenceImmunity 5003：免疫（54 行 desc 全「不会被新产生的减益状态及
	// 效果影响[，不能被解除]」，icon=buff_immunity 族唯一）。
	BuffInfluenceImmunity int32 = 5003
	// BuffInfluenceImmortal 5004：不屈（21 行 desc 全「不会死亡，受到致命伤害会以
	// 1点生命值存活」，icon=buff_immortal 11 行全 5004 零杂行）。
	BuffInfluenceImmortal int32 = 5004
	// BuffInfluenceMark 5104：标记（58 行中 57 行「受到伤害增加15%」值全部=15）。
	BuffInfluenceMark int32 = 5104
	// BuffInfluenceBanIncrease 5105：不可强化（71 行 desc 全「无法添加新的增益
	// 状态[，不能被解除]」，icon=debuff_banincrease 族唯一）。
	BuffInfluenceBanIncrease int32 = 5105
	// BuffInfluenceBanHeal 5106：禁疗（76 行 desc 全「无法恢复生命值」）。
	BuffInfluenceBanHeal int32 = 5106
	// BuffInfluenceGuaranteedDodge52 5052：必定闪避（t117；识别只看 bsInfluence，
	// 其中 7 行 buffItemShow=0 不得作为排除条件，见 dodge_t117_test.go）。
	BuffInfluenceGuaranteedDodge52 int32 = 5052
	// BuffInfluenceGuaranteedDodge54 5054：必定闪避（t117；全表唯一行 50999029，
	// bsType=0 自增益侧，buffItemShow=50079210）。
	BuffInfluenceGuaranteedDodge54 int32 = 5054
	// buffItemShowDamageReduction 50999511：受伤减轻族 itemshow（t98；该族 10 行
	// 共用同一条 description「受到伤害降低20%」。识别只看此键，不看 bsInfluence
	// ——20001 是混合大类，含反射行 50165210（itemshow 50999028）。
	buffItemShowDamageReduction int32 = 50999511
)

// ShieldBuffSpec 构造一个护盾 buff（t30 B3，t13/B4 补齐数值管线）。
//
// 护盾量 shield 由调用方按配表**基准**算出后传入（`ShieldAmountForSkill`）。
// 配表没有任何护盾数值列（BuffstateData 10 列 / BuffeffectData 6 列 /
// BuffseverData.prop 19 种 / ItemshowData 无 50999701 行 / SkilloverviewData 53 列），
// 详见 docs/analysis/skill_implementation_audit_20261108/B4/CLIENT_READING_CHECKLIST.md §5。
//
// 护盾量同时写进 Param1（下发 parameter1）与 TickValue（buff 层记账，供到期重算），
// 见 applyBuffLocked 的护盾分支。
//
// duration：0 表示永久（跟随整场战斗），>0 表示剩余回合，TickBuffs 每回合递减。
func ShieldBuffSpec(stateID int32, duration int32, shield int32, label string) *BuffSpec {
	spec := &BuffSpec{StateID: stateID, Duration: duration, Label: label}
	if def, ok := config.GetConfigManager().GetBuffState(stateID); ok {
		spec.EffectID = 0 // 配表路径恒 0，理由同 BuffSpecFromConfig
		spec.SustainEffectID = def.SustainEffect
		if label == "" {
			spec.Label = def.Icon
		}
	}
	if shield < 0 {
		shield = 0
	}
	spec.TickValue = shield
	if shield > 0 {
		// 伪效果 -1：客户端 CombatActorBase.lua:1362-1371 直接把 parameter1
		// 赋给 self.shield，不查 BuffeffectData。
		spec.EffectID = PseudoBuffEffectShield
		spec.Param1 = float32(shield)
	}
	return spec
}

// isShieldBuffState 判断一个 BuffstateData id 是否属于护盾族（bsInfluence==5099）。
//
// 配表事实（已证实）：BuffstateData 全表 bsInfluence==5099 的 205 行，bsIcon 只有
// buff_shield / buff_shield_unchanging 两种，buffItemShow 恒 50999701；
// 技能 Desc2 的护盾键就是 50999701（SkilloverviewData 36 行含「防护罩」文案）。
// 不按 icon 字符串判定，避免大小写/改图标漂移。
func isShieldBuffState(stateID int32) bool {
	if stateID <= 0 {
		return false
	}
	meta, ok := cachedBuffStateMeta(config.GetConfigManager(), stateID)
	return ok && meta.isShield
}

// IsShieldBuffState 导出版本：判断一个 BuffstateData id 是否属于护盾族（bsInfluence==5099）。
func IsShieldBuffState(stateID int32) bool {
	return isShieldBuffState(stateID)
}

// skillShieldRatios 技能护盾系数表（盾量 = 基准面板 × 系数）。
//
// 【为什么是空表】护盾**数值**在配表里完全不存在（见 ShieldBuffSpec 注释与 B4 核对单 §5）：
// 36 个上盾技能的文案只写「根据自身最大生命值/攻击力/防御力决定防护罩效果量」，
// 没有任何百分比；BuffstateData / BuffeffectData / BuffseverData / ItemshowData
// 都没有数值列。因此这里不登记任何提案值（计划 §5 风险①：宁可 0 也不猜）。
//
// 待用户/原版证据给出系数后，只需在这里登记 skillOvid → 系数，整条链路
// （施加 → 盾量 → 抵扣 → 到期 → 6016/6018 推送）即可生效；测试用
// `setSkillShieldRatioForTest` 临时登记来验证闭环。
//
// t97：文案里**显式写出**的百分比不再需要登记到本表——由
// combat/text_pct_t97.go 在读取时解析（原文真源、有边界、不落表），
// 本表因此继续保持空表（TestT44_ProductionGuards_ZeroMagicNumbers 守护）。
var skillShieldRatios = map[int32]float64{}

// ShieldBasis 盾量基准（从技能主动描述解析，配表事实）。
type ShieldBasis int32

const (
	ShieldBasisMaxHP ShieldBasis = iota // 「根据自身最大生命值决定防护罩效果量」（多数）
	ShieldBasisAtk                      // 「根据自身攻击力决定防护罩效果量」（15008002/15005984 等）
	ShieldBasisDef                      // 「根据自身的防御力决定防护罩效果量」（15006502）
)

type shieldBasis = ShieldBasis

const (
	shieldBasisMaxHP = ShieldBasisMaxHP
	shieldBasisAtk   = ShieldBasisAtk
	shieldBasisDef   = ShieldBasisDef
)

func (b ShieldBasis) String() string {
	switch b {
	case ShieldBasisAtk:
		return "atk"
	case ShieldBasisDef:
		return "def"
	default:
		return "maxhp"
	}
}

// ShieldBasisForSkill 从技能主动描述判断盾量基准（只认配表措辞，不猜技能名）。
//
// 认法（已证实文案）：描述里出现「根据自身攻击力」→ atk；
// 出现「根据自身的防御力」或「根据自身防御力」→ def；其余（含「根据自身最大生命值」）→ maxhp。
func ShieldBasisForSkill(overviewID int32, level int32) ShieldBasis {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return shieldBasisMaxHP
	}
	ov, ok := mgr.GetSkillOverview(overviewID)
	if !ok || ov == nil {
		return shieldBasisMaxHP
	}
	if level <= 0 {
		level = 1
	}
	desc := ov.ActiveDescFor(level)
	if strings.Contains(desc, "根据自身攻击力") {
		return shieldBasisAtk
	}
	if strings.Contains(desc, "根据自身的防御力") || strings.Contains(desc, "根据自身防御力") {
		return shieldBasisDef
	}
	return shieldBasisMaxHP
}

var shieldValueMissingLogged sync.Map

// ShieldAmountForSkill 计算一次技能护盾的盾量。
//
// 数值 = 基准面板 × 系数。系数来源按优先级：
//  1. skillShieldRatios（**仅测试注入**，生产恒空表）；
//  2. t97 文案解析：原始技能文案里紧贴「〈防护罩〉」显式写出的百分比与基准
//     （如 15006502 lv1「赋予 60% 自身防御力的〈防护罩〉」⇒ DEF×0.60），
//     见 combat/text_pct_t97.go；
//  3. 都没有 ⇒ 打一次性日志并返回 0：**机制照挂、数值待取证**，
//     绝不用提案值填充（计划 §5 风险①）。
func ShieldAmountForSkill(actor *CombatFighter, sk *CombatSkill) int32 {
	if actor == nil || sk == nil {
		return 0
	}
	basis := ShieldBasisForSkill(sk.OverviewID, sk.SkillLevel)
	ratio, registered := skillShieldRatios[sk.OverviewID]
	textExactLevelTotal := false
	if !registered || ratio <= 0 {
		// Only the reviewed exact-I18n cells already contain their level growth.
		if res := shieldTextRatioCondSourceForSkill(sk.OverviewID, sk.SkillLevel); res.ok && t97CondMet(res.cond, actor, nil) {
			ratio, basis, registered = res.ratio, res.shieldBasis, true
			textExactLevelTotal = res.exactLevelTotal
		}
	}
	if amount, ok := heroBatch06ShieldAmountForSkill(actor, sk); ok {
		return amount
	}
	// t238：敌人原文写明「N% 自身最大生命值 / N% 攻击力」的护盾，按原文公式落真实盾量
	// （配表无系数列，此前一律 0）；只有基准没有比值的仍走下面的 unknown 分支。
	if !registered || ratio <= 0 {
		if r, b2, ok := t238ShieldTextRatio(sk.OverviewID, sk.SkillLevel); ok {
			ratio, basis, registered = r, b2, true
		}
	}

	if !registered || ratio <= 0 {
		if _, seen := shieldValueMissingLogged.Load(sk.OverviewID); !seen {
			shieldValueMissingLogged.Store(sk.OverviewID, struct{}{})
			log.Printf("[Combat] 护盾数值待取证 skill=%d lv=%d basis=%s（配表无系数列；状态照挂，盾量 0）",
				sk.OverviewID, sk.SkillLevel, basis.String())
		}
		return 0
	}
	var base int32
	switch basis {
	case shieldBasisAtk:
		base = actor.EffectiveAtk()
	case shieldBasisDef:
		base = actor.EffectiveDef()
	default:
		base = actor.EffectiveMaxHP()
	}
	if base <= 0 {
		return 0
	}
	bonus := 0.0
	if !textExactLevelTotal {
		bonus = sk.ShieldBonus
		if bonus <= 0 {
			if mgr := config.GetConfigManager(); mgr != nil {
				if ov, ok := mgr.GetSkillOverview(sk.OverviewID); ok && ov != nil {
					bonus = ov.ShieldBonus(sk.SkillLevel)
				}
			}
		}
	}
	var amount int32
	if textExactLevelTotal {
		// Reviewed percentages have at most one decimal place: restore their
		// exact permille coefficient before integer floor (32.3% must not lose 1).
		// This rounds the coefficient only; DEF784 * 70% still floors to 548.
		permille := int64(math.Round(ratio * 1000))
		amount = int32(int64(base) * permille / 1000)
	} else {
		amount = int32(float64(base) * ratio * (1.0 + bonus))
	}
	if amount < 0 {
		amount = 0
	}
	return amount
}

// setSkillShieldRatioForTest 仅供测试登记/清除系数（生产代码不调用）。
func setSkillShieldRatioForTest(overviewID int32, ratio float64) {
	if ratio <= 0 {
		delete(skillShieldRatios, overviewID)
		shieldValueMissingLogged.Delete(overviewID)
		return
	}
	skillShieldRatios[overviewID] = ratio
}

// SetSkillShieldRatioForTest 供测试登记/清除系数（生产代码不调用）。
func SetSkillShieldRatioForTest(overviewID int32, ratio float64) {
	setSkillShieldRatioForTest(overviewID, ratio)
}

// detachSimulationBuffs detaches a shallow fighter copy without applying buffs
// again. The copied scalar shield and backing already describe these instances.
func (f *CombatFighter) detachSimulationBuffs() {
	src := f.Buffs
	f.Buffs = nil
	if len(src) == 0 {
		return
	}
	f.Buffs = make([]*CombatBuff, len(src))
	for i, b := range src {
		f.Buffs[i] = cloneEncounterBuff(b)
	}
}
