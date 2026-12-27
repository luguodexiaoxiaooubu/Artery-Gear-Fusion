package combat

import "fmt"

// part01 精确级规则表（t3）。
//
// 每个条目都是「原版配表该技能该等级的整句原文」+ 本框架的 typed operation。
// 本表只收**当前生产链确实缺失**的效果：
//   - 主动「解除…增益状态」：通用链路 combat/control_dispel.go 的
//     ParseDispelSpecFromDesc 只认「解除强化 / 个强化状态 / 全部强化状态」等旧短语，
//     「解除目标全部增益状态 / 解除所有增益状态」一律 IsDispel=false（见
//     active_buffs.go:1019-1025 的同类记录）；敌方通道 enemy_status_t199.go 只覆盖
//     IsEnemyExclusiveSkill 的敌方施法者。因此这批玩家侧/通用侧技能此前**一条增益都
//     没被解除**，由本表以 Dispel 逐个落地。
//   - 既有正确效果（普通伤害、Desc2 状态、护盾/治疗/行动条/冷却的文本推导通道）不重
//     复登记：它们已由 skillfw_live_* 的原生产者在同一帧消费，本表不发布第二份。
//
// 证据纪律：Source.Path 指向 SkilloverviewData_Xls.json 的**精确等级**行；
// AdoptedInterpretation 保存逐字原文子句；数字（数量/方向）只从该子句读出，
// 句内没有概率词即无条件（Chance=1000 是「原文无条件」而非「未证默认满概率」）。
const (
	skillAllPart01ConfigPath      = "SkilloverviewData_Xls.json"
	skillAllPart01EvidenceVersion = "server-config-20261114"
	skillAllPart01ExtractTime     = "2026-11-15"
)

// skillAllPart01Row = 一条有原文子句的精确级效果作者输入。
type skillAllPart01Row struct {
	Overview int32
	Level    int32
	Clause   string // 逐字原文子句（去富文本标签后），用于台账与测试复核
	Phase    string
	Audience string
	Action   SkillFWOpKind
	Count    int // Dispel/Cleanse 个数；-1 = 原文「全部/所有」

	// 以下字段只在本行原句确有该语义时才填；零值表示「该句没有这一段」，
	// 不表示默认满概率/默认自身/默认一回合（见文档 §D 的来源边界纪律）。
	EnemySpace            bool   // true = 敌方命名空间（SkillFWSpaceEnemy + EnemyAdmissionSkillLevel）
	Event                 string // 被动事件：hit / turn-start / turn-end
	OwnerRole             string // 事件持有关系：actor / target / actor-ally / target-ally / actor-enemy
	Chance                int32  // 千分比；0 = 原文真零，其余行显式写 1000
	StateID               int32
	Duration              int32
	Debuff                bool
	IgnoreResistance      bool
	SameCastMultiInstance bool
	TargetCount           int32              // 随机受众的精确人数（原句「随机一名」= 1）
	Candidate             *SkillAllCondition // 随机受众的候选过滤（原句「有增益状态的」）
	Condition             *SkillAllCondition // 本效果成立条件（原句「若…存在」）
	GaugePermille         int32              // 行动条增减，千分比：原句「15%」= 150；负数=击退
	CPAmount              int32              // 能量值增减的绝对值：原句「增加100能量值」= 100
	ValueBasis            string             // 非空 = 用该值基替代 flat 表达（仅 target-debuff-count 经 15401201 取证）
	ValueNumer            int64              // 值基分子（15401201 额外击退：每减益 -30‰）
	ValueDenom            int64              // 值基分母（必须 > 0，由 validator 强制）
	StatusFilter          string             // Extend/Shorten 的状态筛选：buff/debuff/any/state
	I18nSource            bool               // true = 原文只在 I18n（配表 lvNDesc 为空），来源写 skilltext 通道
	ResolveItem           int32              // 非零 = 用既有解析口径取 Desc2 item 的代表状态
	Replaces              string             // 显式接管旧 Desc2 落子：active-state:<StateID>
	TriggerClock          string
	MaxTriggers           int32
	Cooldown              int32
}

// effectiveChance 是行内声明的概率（千分比）；零值表示原文无概率词 ⇒ 1000。
func (r skillAllPart01Row) effectiveChance() int32 {
	if r.Chance == 0 {
		return 1000
	}
	return r.Chance
}

func (r skillAllPart01Row) effect() SkillAllEffect {
	cond := SkillAllCondition{Subject: "self", Kind: "always"}
	if r.Condition != nil {
		cond = *r.Condition
	}
	chance := r.Chance
	if chance == 0 {
		chance = 1000 // 原句子句无概率词 ⇒ 无条件；概率句必须显式写千分比
	}
	e := SkillAllEffect{
		Source: SkillFWSourceRef{
			Kind:                  SkillFWSrcOriginalConfig,
			Path:                  fmt.Sprintf("%s#%d:lv%dDesc", skillAllPart01ConfigPath, r.Overview, r.Level),
			Hash:                  "unknown",
			Version:               skillAllPart01EvidenceVersion,
			ExtractionTime:        skillAllPart01ExtractTime,
			ModifiedStatus:        "unknown",
			AdoptedInterpretation: r.Clause,
			State:                 SkillFWEvVerified,
		},
		Phase:                 r.Phase,
		Event:                 r.Event,
		OwnerRole:             r.OwnerRole,
		Audience:              r.Audience,
		Condition:             cond,
		Chance:                chance,
		Action:                r.Action,
		Count:                 r.Count,
		StateID:               r.StateID,
		Duration:              r.Duration,
		Debuff:                r.Debuff,
		IgnoreResistance:      r.IgnoreResistance,
		SameCastMultiInstance: r.SameCastMultiInstance,
		TargetCount:           r.TargetCount,
		Replaces:              r.Replaces,
		StatusFilter:          r.StatusFilter,
		TriggerClock:          r.TriggerClock,
		MaxTriggers:           r.MaxTriggers,
		Cooldown:              r.Cooldown,
	}
	if r.Candidate != nil {
		e.Candidate = *r.Candidate
	}
	if r.GaugePermille != 0 {
		e.Value = SkillAllValue{Basis: "flat", Numerator: int64(r.GaugePermille), Denominator: 1}
	}
	if r.CPAmount != 0 {
		e.Value = SkillAllValue{Basis: "flat", Numerator: int64(r.CPAmount), Denominator: 1}
	}
	if r.ValueBasis != "" {
		e.Value = SkillAllValue{Basis: r.ValueBasis, Numerator: r.ValueNumer, Denominator: r.ValueDenom}
	}
	if r.I18nSource {
		e.Source = skillAllPart01I18nEvidence(r.Overview, r.Level, r.Clause)
	}
	if r.ResolveItem != 0 {
		// Desc2 状态在**提供者调用时**解析（此时配表已加载），init 阶段不读配表。
		// 这里只留一个内部标记，由 SkillAllPart01Rules 用既有生产者口径解析后转成
		// active-state 接管 token；解析不到则整条规则不登记（fail-closed，不猜状态）。
		e.Replaces = "resolve:" + itoa32(r.ResolveItem)
	}
	return e
}

// skillAllPart01I18nEvidence 是「配表 lvNDesc 为空、原文只在 I18n」的条目来源。
// 这类条目不能用 SkilloverviewData_Xls.json#lvNDesc 作路径（那里是空串），必须落到真实消费入口
// skilltext.DescFor（与 engine 的 t35/t213/t296 同一真源），否则等于伪造证据。
func skillAllPart01I18nEvidence(ov, lv int32, clause string) SkillFWSourceRef {
	return SkillFWSourceRef{
		Kind: SkillFWSrcOriginalConfig, Path: "skilltext.DescFor#" + itoa32(ov) + ":lv" + itoa32(lv) + "Desc",
		Hash: "unknown", Version: "i18n-" + skillAllPart01EvidenceVersion, ExtractionTime: skillAllPart01ExtractTime,
		ModifiedStatus: "unknown", State: SkillFWEvVerified, AdoptedInterpretation: clause,
	}
}

// skillAllPart01Rows 是有原文证据的逐级效果；同一技能的不同等级各占一行，不借邻级。
var skillAllPart01Rows = embeddedCombatRules().Part01Rows

// skillAllPart01Table 按精确键冻结**玩家命名空间**（skilloverview）作者输入；重复键是施工错误。
var skillAllPart01Table, skillAllPart01EnemyTableComputed = func() (map[SkillFWSkillKey]SkillAllRule, map[SkillFWSkillKey]SkillAllRule) {
	playerOut := make(map[SkillFWSkillKey]SkillAllRule, len(skillAllPart01Rows))
	enemyOut := make(map[SkillFWSkillKey]SkillAllRule, len(skillAllPart01Rows))
	for _, row := range skillAllPart01Rows {
		space := SkillFWSpaceSkillOverview
		level := row.Level
		if row.EnemySpace {
			space = SkillFWSpaceEnemy
			level = EnemyAdmissionSkillLevel
		}
		key := SkillFWSkillKey{Space: space, ID: row.Overview, Level: level}
		out := playerOut
		if row.EnemySpace {
			out = enemyOut
		}
		entry := out[key]
		if entry.Effects == nil {
			entry = SkillAllRule{Effects: []SkillAllEffect{}}
		}
		entry.Effects = append(entry.Effects, row.effect())
		out[key] = entry
	}
	for _, row := range skillAllPart01Rows {
		switch row.Phase {
		case "before-hit", "after-hit", "after-state", "after-action":
		case "event":
			if row.Event == "" || row.OwnerRole == "" {
				panic(fmt.Sprintf("part01 row %d lv%d event effect without event/owner role", row.Overview, row.Level))
			}
		default:
			panic(fmt.Sprintf("part01 row %d lv%d unsupported phase %s", row.Overview, row.Level, row.Phase))
		}
		if row.Action == SkillFWOpDispel || row.Action == SkillFWOpCleanse {
			if row.Count == 0 || row.Count < -1 {
				panic(fmt.Sprintf("part01 row %d lv%d has no explicit count", row.Overview, row.Level))
			}
		}
		if row.Audience == "random-allies" || row.Audience == "random-enemies" || row.Audience == "random-other-allies" {
			if row.TargetCount <= 0 {
				panic(fmt.Sprintf("part01 row %d lv%d random audience without exact target count", row.Overview, row.Level))
			}
		}
	}
	registerBatch07KnifePushRules(playerOut)
	return playerOut, enemyOut
}()

// registerBatch07KnifePushRules 为 15011202 / 15011204 L1-L6 登记「全体击退 + 每成功击退一个目标推进自身行动条」。
// 15011202 由 ArmorgirlData#10000112.skillInfo 授予，15011204 由 AwakeData#669.mainNum 授予，均无 EnemyData 授予；
// 保持 skillAllPart01Rows(221 行) 不动，直接写入玩家命名空间精确表：
//   - Effect1（enemies, flat -pct, Replaces="cast-enemy-knock"）：经 SkillAllOwnsEnemyKnockLocked 让通用 t113 让位不双扣；
//     skillall_shared.go 按 Proceeding 前后差值是否非零记 AppliedCount=1（5109 束缚/原本为 0/减伤至 0 时为 0）。
//   - Effect2（self, applied-count, ResultSource=Effect1.Source.Path）：排在 after-action（live_cast.go:907 归零之后、
//     :163 6018 构造之前），累加本次真实击退目标数 × 同级百分比。
//
// 边界：钳制/免疫/额外行动等极端情况是否算「成功击退」无独立原表定义，标未知；15011211/13/14 属共享 t216 与文本冲突范围，此处不纳。
func registerBatch07KnifePushRules(playerOut map[SkillFWSkillKey]SkillAllRule) {
	levels := []int32{200, 200, 250, 250, 300, 300}
	for _, ov := range []int32{15011202, 15011204} {
		for i, pct := range levels {
			lv := int32(i + 1)
			key := SkillFWSkillKey{Space: SkillFWSpaceSkillOverview, ID: ov, Level: lv}
			if _, exists := playerOut[key]; exists {
				panic(fmt.Sprintf("part01 batch07 duplicate key %+v", key))
			}
			playerOut[key] = SkillAllRule{Effects: skillAllBatch07Effects(ov, lv, pct)}
		}
	}
}

func skillAllBatch07Effects(ov, lv, pct int32) []SkillAllEffect {
	base := fmt.Sprintf("%s#%d:lv%dDesc", skillAllPart01ConfigPath, ov, lv)
	src := func(suffix, clause string) SkillFWSourceRef {
		return SkillFWSourceRef{
			Kind: SkillFWSrcOriginalConfig, Path: base + suffix, Hash: "unknown",
			Version: skillAllPart01EvidenceVersion, ExtractionTime: skillAllPart01ExtractTime,
			ModifiedStatus: "unknown", AdoptedInterpretation: clause, State: SkillFWEvVerified,
		}
	}
	cond := SkillAllCondition{Subject: "self", Kind: "always"}
	return skillAllMustSequence(
		skillAllClause{slot: "knock", effect: SkillAllEffect{
			Source: src("#knock", fmt.Sprintf("对敌方全体目标造成伤害并击退行动条%d%%", pct/10)),
			Phase:  "after-action", Audience: "enemies", Condition: cond, Chance: 1000,
			Action:   SkillFWOpGauge,
			Value:    SkillAllValue{Basis: "flat", Numerator: -int64(pct), Denominator: 1},
			Replaces: "cast-enemy-knock",
		}},
		skillAllClause{slot: "self-push", resultFrom: "knock", effect: SkillAllEffect{
			Source: src("#self-push", fmt.Sprintf("每成功击退一个目标行动条，推进自身行动条%d%%", pct/10)),
			Phase:  "after-action", Audience: "self", Condition: cond, Chance: 1000,
			Action: SkillFWOpGauge,
			Value:  SkillAllValue{Basis: "applied-count", Numerator: int64(pct), Denominator: 1},
		}},
	)
}

// skillAllPart01EnemyTable 是**敌方命名空间**（SkillFWSpaceEnemy）的独立键表。
//
// 关键事实（本次核对，skillfw_live_compile.go:82-115）：真实敌方单位一律用
// SkillFWSpaceEnemy + 固定 EnemyAdmissionSkillLevel，与 skilloverview 是**不同 key**，
// 同一数字跨 space 不自动生效，也禁止无证据两边都启用。
//
// 本表当前为空，原因是证据而不是代码限制：15980231-15980235 在
// EnemyData 5 片（admissionSkill）、BattleData、EnemywaveData、Supportag/Supportassistag/
// Supportfloatingag 全表检索均无授予行，config 里除自身 Skilloverview 行外无任何引用
// （复核脚本 scratch/skill_framework_20261114/part01_enemy_scan.py、part01_grant_scan2.py、
// part01_grant_scan3.py）。因此它们不能按敌方命名空间登记——那等于自造授予。
// 有敌方授予证据的条目按「精确 space + EnemyAdmissionSkillLevel」加在本表，不走 skilloverview。
var skillAllPart01EnemyTable = skillAllPart01EnemyTableComputed

// skillAllPart01Desc2State 只认**同一 skill + 同一 level 的同一 Desc2 item** 在既有通用主动状态
// 管线（ActiveBuffSpecsForSkill）里的那份 spec：
//   - 这是生产链自己会落的那条 spec，因此 Replaces=active-state:<它的 StateID> 恰好只接管这一条，
//     不会顺手抑制别的同 item 效果；
//   - 不回落 f8sSpecByItem / representativeStateForItemShow 的「家族代表行」：那两条是别的通道/
//     全局多数派选择，用它们填一个「找得到」的 StateID 等于把未核实的映射冒充成本技能的证据。
//
// 解析不到 ⇒ 返回 false，调用方不登记该规则并把技能记进 blocked（如实 current_impl 缺口）。
func skillAllPart01Desc2State(overview, level, itemShow int32) (int32, bool) {
	for _, sp := range ActiveBuffSpecsForSkill(overview, level) {
		if sp.ItemShowID == itemShow && sp.StateID > 0 && !sp.IsDebuff {
			return sp.StateID, true
		}
	}
	return 0, false
}

// skillAllPart01CoveredByExisting 记录「原文确有解除…增益，但当前敌方专属通道
// combat/enemy_status_t199.go 的 t199DispelSpecForActor 已按逐子句原文接管」的技能：
// 它们**不重复登记**，台账登记其真实消费者（本表由 TestSkillAllPart01CoveredEvidence
// 用 t199ParseDispel 逐条复核，防止把没接管的条目错记成已覆盖）。
var skillAllPart01CoveredByExisting = map[int32]string{
	15109005: "enemy-exclusive: t199 逐子句得 解除+增益 count=0 ⇒ 全体增益解除已由敌方通道执行",
	15900302: "enemy-exclusive: t199 解除+增益 count=0",
	15900323: "enemy-exclusive: t199 解除+增益 count=0",
	15901003: "enemy-exclusive: t199 解除+增益 count=1（原文「1个」）",
	15901008: "enemy-exclusive: t199 解除+增益 count=1",
	15901015: "enemy-exclusive: t199 解除+增益 count=1",
	15910305: "enemy-exclusive: t199 解除+增益 count=0",
}

// skillAllPart01CoveredByProducer 记录「由**其他既有专属 producer**逐子句接管」的技能：
// 与 covered-by-existing（t199 敌方驱散通道）分开登记，因为它们的验证入口不同
// （boundary_f7f8_t35.go 的分句表，不是 t199ParseDispel），不能混用同一份自检。
var skillAllPart01CoveredByProducer = map[int32]string{
	15011211: "skilltext.EnemyKnockFor 提供击退；第二子句「每成功击退一个目标行动条，推进自身行动条20/20/25/25/30/30%」已由 skills_bulk_part02_complex.go 的 after-action Gauge + knockback-landed-count 落地；固定攻击后30%仍由 t216 消费",
	15011212: "既有 t216KnifeConsumeLocked 已单独消费击退、按真实 Proceeding 下降数逐目标自推20/20/25/25/30/30%及固定攻击后30%；其计数路径与当前 KnockbackLandedCount 在真实出招上同义，不重复迁入 typed",
	15011213: "skilltext.EnemyKnockFor 提供击退；第二子句「每成功击退一个目标行动条，推进自身行动条20/20/25/25/30/30%」已由 skills_bulk_part02_complex.go 的 after-action Gauge + knockback-landed-count 落地；固定攻击后30%和单体/非基础攻击被动仍由既有路径消费",
	15011214: "skilltext.EnemyKnockFor 提供击退；第二子句「每成功击退一个目标行动条，推进自身行动条20/20/25/25/30/30%」已由 skills_bulk_part02_complex.go 的 after-action Gauge + knockback-landed-count 落地；固定攻击后30%和单体/非基础攻击被动仍由既有路径消费",
	15002303: "skills_batch02_lane03.go §12（l03CarolineAllyCDSkills + reL03ExcludeSelf：手选友方位置 + 原文「除自身外N名」逐级参数，CD −2）；追加回合由 t35 文案通道（extraTurnGrantForSkill → extraTurnSelf，id 无关）真实入队 ⇒ 两个子句都已有具体消费者，本区不重复登记",
	15002304: "同上（lane03 §12，CD −3）；追加回合同样由 t35 文案通道下发 ⇒ 不重复登记",
	15002383: "enemy_mechanics_t156.go既有t156EnemyCastCooldownLocked已按原句排自身且仅选1名己方CD-3；B06仅补减后SkillListPb与res.CooldownUpdates到冻结6018的既有发布，不新typed、不重复减CD。真实Enemy22162023整kit→实际施法的native值/归0/非self一名/res与冻结6018/重放门通过；无other不减self反例复用首轮PASS。自身追加回合仍既有t35；2回合群敌击退窗口/完整AI留Residual，不据子句门算全技能完成",
	15003182: "attacked_clauses_t317.go t317ShieldSpecFor：逐级「每受到N次攻击 → 自身护盾 M 回合」+ 电击对攻击者，已实现 ⇒ 不重复登记",
	15002301: "crit_cd_t213.go（critCooldownReductionSkills 名单）已实现「暴击 → 自身全部技能冷却 −1」⇒ 不重复登记",
	15011202: "B07 已落地（skillAllPart01Table）：after-action Effect1 以 cast-enemy-knock 逐级击退全体敌方 20/20/25/25/30/30%（t113 让位不双扣），Effect2 以 applied-count 引用 Effect1.Source.Path 按真实成功击退目标数推进自身同级比例行动条；钳制/免疫/额外行动原义边界标未知",
	15011204: "B07 已落地（skillAllPart01Table）：after-action Effect1 以 cast-enemy-knock 逐级击退全体敌方 20/20/25/25/30/30%（t113 让位不双扣），Effect2 以 applied-count 引用 Effect1.Source.Path 按真实成功击退目标数推进自身同级比例行动条；Desc2 攻击力下降仍走既有 active_buffs 链；钳制/免疫/额外行动原义边界标未知",
	15008284: "boundary_f7f8_t35.go: t35BTrigEnemyStart + t35BCondEnemyShockAny + t35BEffDispelRandomEnemyBuff（敌方回合开始·电击条件·随机解除有增益敌人 1 个增益）",
	15002682: "enemy_mechanics_t156.go t156EnemyCastGaugeLocked：确凿敌方专属（EnemyData 22161026 授予、无 ArmorgirlData.skillInfo 引用），原文「推进自身行动条50%」无条件词 ⇒ 自推 0.5 已有原生消费者；清减益走通用 ParseDispelSpecFromDesc、攻击力上升走 Desc2（50999001）、烧伤引爆走伤害倍率 ⇒ typed 重复登记会与原生双发（实测 1.0 vs 0.5），本区不登记",
	15980341: "boundary_f7f8_t35.go: t35BTrigEnemyEnd + t35BCondSelfNoDebuff + t35BEffStateSelf + t35BEffRemoveOwnDesc2State（敌方回合结束·按减益有无赋予/解除速度上升）",
	15006482: "暴抗30%由原生b3L03/t54消费，攻击暴击自身10%推条仍由本表typed生产；非暴击受击自身暴击率上升1回合由既有t50消费。B05新增Enemy22150064整kit→实际普通/重击触发、暴击反例→50000009/Duration1/Crit+5000/冻结6018/重放门PASS，不重复造typed。完整AI/人物属性及用户验收不由该子句门证明",
	15006402: "暴击率/暴击抗性上升 L1-L4 属性子句由原生链覆盖（core t52 只读：b3L03/t54；AG10000064 grant→BuildSkills→AttachPassiveSkills→passive.go initCritPassivesLocked→buff_query.go EffectiveCrit/CritRes，加算 3000/3500/4000/5000 万分比 points；lvNPassive 状态 buffItemShow=0→BuffMods 空，无双计）。同技能推条子句仍由本表 typed 行生产（已注册）",
	15900305: "trigger_crit_t50.go t50HitCritLocked 组13（t50CritReceivedAllyProceedSkill）：持有者受到暴击→全体己方（含持有者，按站位全队 live）推进 pct/100 行动条，pct 由 t50ParsePct 按本级原文解析（I18n lv1Desc『自身受到暴击时，推进全体己方目标行动条 15% 』）；t50 全链路 TestFullSkillLifecycleT50CritReceivedAllyProceed 已证 ⇒ typed 不重复登记",
	15009604: "L1-L6 全子句已闭环：①腐蚀→自身追加回合由 typed 规则落地；②根据腐蚀数每层+15%伤害与③50%~100%随机延长目标全部减益1-2回合由 skills_full_mod_part02.go（part02AfterHitDamagePct / part02AfterAttackTarget）落地；t35 旧通道 Unevaluable 不重复消费",
}

// skillAllPart01Blocked 记录本区**尚未落地**的条目与原因（缺的是本区没有的生产者/时点/授予，
// 不是 unknown）。15008282/15009604/15009682 的追加回合曾撤回，现 t27 以 selected 主体
// （t20 冻结能力）重新按 typed 落地；三条已迁 Residual（部分落地），本表只留真正未落项。
var skillAllPart01Blocked = map[int32]string{
	// 15200394 已由 skills_bulk_part04_complex.go 通过 has-shield 实装（参见 skills_bulk_part04_full_test.go）。
	15200392: "（无授予行）「击退目标30%的行动条」：无任何 EnemyData/玩家侧授予 ⇒ 不登记",
	15900397: "（无授予行）「推进除自己以外的全体己方目标行动条10%」：无授予 ⇒ 不登记（能力本身 other-allies 可表达）",
	15900398: "（无授予行）「击退目标30%的行动条」：无授予 ⇒ 不登记",
	15200391: "（无授予行）「推进除自己以外的我方全体行动条10%」：无授予 ⇒ 不登记",
	15006484: "「自身受到攻击未被暴击时，推进自身行动条10%」：无任何授予行（EnemyData 与玩家侧配表均 0 引用），且『未被暴击』需要否定式暴击事实，当前条件集无 ⇒ 不登记",

	15708208: "（敌方授予 EnemyData 20350182「50级秃鹫影分身」）「受到攻击时，推进本体行动条15%，每回合最多触发1次」：『本体』指影分身的本体（20350082「60层BOSS-50级裂爪秃鹫」），当前受众/目标语法无法定位『本体』单位，且无既有挂点（源码无『本体行动条』实现）；时钟口径按同族受击通道 t296OncePerRound=e.Round（整巡）已取证，不缺时钟、缺目标解析",
	15005884: "（敌方授予 EnemyData 22165058）「己方开始行动时，清除自身1个减益状态」：control_dispel.go ParseDispelSpecFromDesc 能解析出 清除/targetType2/count1，但通用解析只挂主动施放链（active_buffs.go:956-998 需 actor/sk/liveTargets），本技能 isPassive=1/maxLevel=1 永不施放 ⇒ 原 covered-by-existing 判定不成立（事实：解析在、触发消费者为 0）。N15-A 已由 passive_ally_cleanse.go 的回合开始同侧持有者钩子接管，解除动作复用 ExecuteDispelLocked(holder,2,1)",
	15107099: "无任何授予行（EnemyData 5 片 admissionSkill 与玩家侧配表均 0 引用）⇒ 保持未授予，不登记",
	15108799: "无任何授予行 ⇒ 保持未授予，不登记（15108703 同句已由 20100087 授予，单独按敌方空间落）",
	15910302: "无任何授予行 ⇒ 「随机1名敌人防御力下降2回合」保持未授予，不登记",
	15920102: "无任何授予行（EnemyData 5 片 admissionSkill 与玩家侧配表均 0 引用）⇒「受击后生命<50% 推进自身行动条100% 并清除全部技能冷却，每场战斗仅1次」不登记；其中『清除全部技能冷却』还缺 clear-to-zero 语义（shared 现为 max(0,old+value)）",
	15980304: "无任何授予行 ⇒「推进除自己以外全体己方行动条10%」不登记（能力本身可用 other-allies）",
	15900208: "（敌 20980001）server/设备Overview的群受推条句与I18n_3原key的冥海怒涛/狂暴/不屈/攻升长句冲突；Desc2三项亦关联后者，来源版本未裁定，本批不登记、不改表",
	15980241: "无授予行；且「战斗开始时推进自身行动条50%」缺 battle-start 事件（turn-start 是行动者回合开始，不同时点）",
	15980242: "无授予行；同 15980241 的 battle-start 缺口",
	15980243: "无授予行；同 15980241 的 battle-start 缺口",
	15904637: "受击自推25%已落敌方命名空间typed行；剩余「防御力上升2回合」「回合开始HP<70%→速度上升2回合+暴击率上升1回合」无Desc2/Skillsum映射（lv1Passive系influence-20001占位），不猜StateID，待t7",
	15904638: "同15904637（受击自推25%已落）；另「自身攻击且减益<3时伤害+35%」为条件伤害修正，无对应typed伤害值基，待t7",
}

// skillAllPart01Residual 记录「本区已落地部分子句、仍有原文子句待证或待实现」的条目：
// 已有真实 typed/native 消费者不代表全技能完成，残留子句必须逐条可见。
var skillAllPart01Residual = map[int32]string{
	15002383: "B06只补既有排自身单友方CD-3发布并证真实grant/native/res/6018/重放；自身追加回合仍由既有t35文案通道。剩余：原句『本技能使用后的2回合中每次己方单位回合结束击退全敌5%』虽有boundary_f7f8_t35的CD窗口消费者，但精确2回合轴/外部减CD干扰与完整AI仍缺独立原义证据与E2E，不改该窗口",
	15980231: "已落「解除目标所有增益状态」；召唤子句由**既有** SkillType6 通道执行（SkillsumData 11980231.stParam = SummonID 20415034/20415033、PosIndex 2/3，经 LiveSpecial→summonLocked），本区不重复登记 Summon op（t14 复核，双召风险）；剩余未决仅为 GRANT=none（无可指认 Enemy/Battle 授予）",
	15980232: "同上：增益解除已落地；召唤由既有 SkillType6 通道（sum 11980232.stParam）执行；GRANT=none",
	15980233: "同上：增益解除已落地；召唤由既有 SkillType6 通道（sum 11980233.stParam）执行；GRANT=none",
	15980234: "同上：增益解除已落地；召唤由既有 SkillType6 通道（sum 11980234.stParam，branch 与 3 层共用 13980233）执行；GRANT=none",
	15980235: "同上：增益解除已落地；召唤由既有 SkillType6 通道（sum 11980235.stParam，branch 13980233）执行；GRANT=none",
	15009682: "腐蚀→追加回合已由typed落地且已升级为 has-corrosion-stacks>=1 覆盖腐蚀全族；剩余：①「使自己造成的腐蚀状态持续时间增加2回合」缺延长受众/时点/自身来源独立原证（evidence_missing，保持未实现不造机制）；②「优先攻击存在腐蚀状态的目标」为AI择敌职责",
}
