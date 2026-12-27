package config

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"server/skilltext"
)

// SkillOverviewConfig = SkilloverviewData_Xls 的一行（技能定义）
type SkillOverviewConfig struct {
	ID   int32
	Note string
	// SkillName = 配表 skillName 列（客户端显示名，含换行的多行名也原样保留）。
	// t50：这是「原文引号里的技能名 → 具体 overview id」的唯一结构化真源。
	// 技能名在世界观里跨版本重复（如「光线裂解」15002301/15002381、「崩山打」
	// 15007403/15007483、「白磷铝热剂燃烧弹」15006403/15006404/15006483），
	// 因此**不得**用名字全局反查到某个固定 id 再去改它；正确用法是先限定
	// 「持有者自己的技能表」（见 combat.t50OwnSkillByNameLocked），名对不上的
	// 变体天然不会被选中，也不需要猜任何 id。
	SkillName string
	AutoOrder int32 // AI 优先级，越小越优先
	// DefaultAutoCondition / DefaultAutoPriority = 客户端「恢复默认设置」用的两列
	// （UIAutoSettingCtrl.SureRestData :262-264 把它们写回 selectAutoCondition /
	// selectAutoPriority）。1006 下发默认档 skillConfig 时必须以这两列为真源，
	// 不得自造默认值；实测 1364 行中两列普遍为 0（0 = 无条件 / 未配置）。
	DefaultAutoCondition int32
	DefaultAutoPriority  int32
	// Explicit zero requests random selection. Missing data retains the legacy fallback.
	BaseAutoPriority    int32
	HasBaseAutoPriority bool
	IsCharge            int32
	IsPassive           int32
	SkillPos            int32
	// TargetNum = 配表 targetNum 列（默认命中目标数，浮空支援周期攻击用）。
	TargetNum int32
	MaxLevel  int32
	// UpgradeCost 是技能「升到下一级」所需的道具 id（客户端配表 upgradeCost 列，
	// 长度 = MaxLevel-1；空表示该技能不消耗道具）。
	UpgradeCost []int32
	InitCD      int32
	// EvolSkill = 配表 evolSkill 列（t25/B11）：该技能变形后的形态技能 id 列表。
	// 全表 106 行非空（例 15001601 -> {15001604}），语义见 combat/special_skills.go 的
	// morphLocked：变身 = 把施法者整张技能表换成「每个现有技能的 evolSkill 并集」。
	// 注意它是**数组**：一个技能可以有多形态，形态之间也可互指（15001601 <-> 15001604）。
	EvolSkill []int32
	// InheritLv = 形态技能是否继承原技能等级（1 = 继承，0 = 固定 1 级）。
	// 全表 (inheritLv,inheritCD) 组合：(1,1)=57、(0,0)=32、(1,0)=17。
	InheritLv int32
	// InheritCD = 形态技能是否继承原技能当前冷却（1 = 继承，0 = 用形态自己的 initCD）。
	// 真机依据：work/device_lua_all/CombatActorBase.lua:368-373。
	InheritCD int32
	// CPGain = 使用该技能获得的充能值（客户端配表 cpGain 列）。
	// t52：只做解析与透传，充能条 UI 由客户端本地驱动（t42 裁定），
	// 服务端只在 6014/6016/6018 下发 actorcp/maincp 的真值。
	CPGain int32
	// Cost = 配表 cost 列（t14/B5a）。全表 1364 行只有 23 行非零
	// （25×2、70×1、80×1、100×19），且**不随专武/RANK 变化**
	// （15012402 与专武行 15012411-14 同为 100；15019003 与 15019004/11-14 同为 100；
	// 15018502 与 RANK2/5/6 同为 100）。
	//
	// 语义（消耗什么资源 / 何时扣 / 不足怎么办）在配表、真机 Lua、协议里都**没有证据**：
	// 客户端战斗代码完全不读 cost（全树 grep 只命中道具/重置/觉醒消耗），
	// 6017 也没有任何消耗字段。因此本字段**只做透传，不参与任何逻辑** ——
	// 扣减公式与门槛属 B5b，必须等用户裁定（见 docs/analysis/.../B5/B5_SPLIT_AND_EVIDENCE_GAPS.md）。
	Cost int32
	// Boost = 配表 boost 列（HOLD-CFG-06 / CFG-P2-04：SkilloverviewData_Xls_2 中 17 行 isCharge=1 的充能参数）。
	Boost  int32             `json:"boost"`
	Levels map[int32][]int32 // level -> []SkillsumID
	CDs    map[int32]int32   // level -> 冷却回合
	// ActiveItems = level -> []ItemshowData id（客户端配表 lvNDesc2 列）。
	// 这是主动技能「释放时施加」的唯一结构化载荷：文案 lvNDesc 只给概率/持续回合，
	// 真正挂什么 buff 由 Desc2 的 Itemshow id 经 BuffstateData.buffItemShow 反查。
	// 50999607（挑衅）/50999701（护盾）等无属性 Mods 的走缺口标记，绝不臆造数值。
	ActiveItems map[int32][]int32 // level -> []ItemshowID
	// ActiveDescs = level -> lvNDesc 原文（概率 N% 与持续 N 回合的解析源）。
	ActiveDescs map[int32]string // level -> lvNDesc raw
	// Passives = level -> []BuffstateData id（客户端配表 lvNPassive 列）。
	// 这是配表中唯一「技能 → BUFF 状态」的结构化映射：957 个被动 id 全部命中
	// BuffstateData_Xls；主动技能的段内 buff 没有任何配表列（SkillsumData /
	// SkillbranchData / SkillshowData 均已核查，additionEffect 是 700xxxx 段的
	// CombateffectData 表现特效），故被动是 t52 权威装配的唯一真源。
	Passives map[int32][]int32
	// UpgradeDescs = skillUpgradeDescription 原文（第 i 项 = 升到 i+2 级的文案）。
	// t3：这是配表中唯一的「技能等级增伤」真源（564 行非空，全部是字符串）。
	UpgradeDescs []string
	// DamageUpByLevel = level -> 累计「伤害量增加N%」加成（小数，如 0.30）。
	// 只统计完全等于「伤害量增加N%」的文案片段（"追加技能伤害量增加5%"、"伤害提升量
	// 增加2%"、"分摊伤害量增加2%"、"反击伤害量增加10%"、状态发生率/恢复量/冷却时间
	// 等一律不计入）。level 1 = 0（基础档）。全表核对：最高 55%（pos1），
	// 分布 0/20/25/30/35/40/45/50/55%。
	DamageUpByLevel map[int32]float64
	// HealUpByLevel / ShieldUpByLevel（t36/N4）：level -> 累计「恢复量增加N%」/
	// 「防护罩(效果|状态|的效果)量增加N%」的相对增量（小数，如 0.15）。
	//
	// 与 DamageUpByLevel **并列且互不相乘**：三者来自同一份 skillUpgradeDescription，
	// 但描述的是三种不同效果。全表词形穷举（2026-11-09）：
	//   恢复量增加{5,10,15,20,33}%        142 段
	//   防护罩效果量增加{1,2}%             8 段
	//   防护罩状态量增加{5,10,15}%         8 段
	//   防护罩的效果量增加{1,2,3,5,10}%    12 段
	// nil 表示该技能没有这类成长文案（区别于「有文案但值为 0」）。
	HealUpByLevel   map[int32]float64
	ShieldUpByLevel map[int32]float64
}

func (s *SkillOverviewConfig) Level(n int32) []int32 {
	if s == nil {
		return nil
	}
	if v, ok := s.Levels[n]; ok {
		return v
	}
	ks := make([]int, 0, len(s.Levels))
	for k := range s.Levels {
		ks = append(ks, int(k))
	}
	sort.Ints(ks)
	var best []int32
	for _, k := range ks {
		if int32(k) <= n {
			best = s.Levels[int32(k)]
		}
	}
	if best == nil && len(ks) > 0 {
		best = s.Levels[int32(ks[0])]
	}
	return best
}

func (s *SkillOverviewConfig) CD(n int32) int32 {
	if s == nil {
		return 0
	}
	if v, ok := s.CDs[n]; ok {
		return v
	}
	bestKey := int32(0)
	best := int32(0)
	found := false
	for k, v := range s.CDs {
		if k <= n && (!found || k > bestKey) {
			bestKey = k
			best = v
			found = true
		}
	}
	if !found {
		return 0
	}
	return best
}

// Passive 返回该技能某等级对应的被动 BUFF 状态 id 列表（配表 lvNPassive）。
// 语义：等级 <= n 的最近一档（与 Level/CD 同规则）；无载荷返回 nil。
func (s *SkillOverviewConfig) Passive(n int32) []int32 {
	if s == nil || len(s.Passives) == 0 {
		return nil
	}
	if v, ok := s.Passives[n]; ok && len(v) > 0 {
		return v
	}
	ks := make([]int, 0, len(s.Passives))
	for k := range s.Passives {
		ks = append(ks, int(k))
	}
	sort.Ints(ks)
	var best []int32
	for _, k := range ks {
		if int32(k) <= n {
			best = s.Passives[int32(k)]
		}
	}
	if best == nil && len(ks) > 0 {
		best = s.Passives[int32(ks[0])]
	}
	return best
}

// DamageBonus 返回该技能升到 level 级时累计的「伤害量增加N%」加成（小数，0.30 = +30%）。
// 语义：level <= n 的最近一档（与 Level/CD/Passive 同规则）；level<=1 或无文案时为 0。
// t3：这是技能等级增伤的唯一真源（SkilloverviewData.skillUpgradeDescription）。
func (s *SkillOverviewConfig) DamageBonus(level int32) float64 {
	if s == nil || len(s.DamageUpByLevel) == 0 || level <= 1 {
		return 0
	}
	if v, ok := s.DamageUpByLevel[level]; ok {
		return v
	}
	bestKey := int32(0)
	best := 0.0
	for k, v := range s.DamageUpByLevel {
		if k <= level && (bestKey == 0 || k > bestKey) {
			bestKey = k
			best = v
		}
	}
	return best
}

// SkillSumConfig = SkillsumData_Xls
type SkillSumConfig struct {
	ID           int32
	Note         string
	SkillType    int32
	BoxType      int32 // 1 = 打敌方, 2 = 己方(含自身), 3 = 仅自身, 4 = 除自身外己方
	TargetOnly   int32
	TargetAmount int32 // -1 = 全体
	// MarkType = 配表 markType 列（HOLD-CFG-06 / CFG-P2-04：SkillsumData 2,890 行 {1,2,3} 标记类型）。
	MarkType    int32 `json:"markType"`
	FloorBranch int32
	// STParam 是 skillType 的特殊载荷原始 JSON（各类型形态完全不同，见 accessors）：
	//   2/3 变身族 : [[0,0,<Skilloverview id 列表>]]
	//   4   boss追击: {"Random":N(1..4),"ReviveHP":0.1..1}
	//   5   比例回血: "0.3" / "1"（字符串，个别行是数字）
	//   6   召唤    : [{"SummonID":id,"PosIndex":1..3,"Replace":0|1}]
	//   0/1        : null
	// t42 已对 0(30行)/2+3(58行)/4(48行)/5(7行)/6(29行) 全量抽样确认结构。
	STParam json.RawMessage
}

// SkillBranchConfig = SkillbranchData_Xls（SkillsSeg 为分段伤害倍率）
type SkillBranchConfig struct {
	ID        int32
	Note      string
	Skills    []int32
	SkillsSeg []float64
	// Skinskills = 皮肤专属演出覆盖（6583 行中 809 行带该列）。
	// 形态：[{Skin:<ShowagData 主键>, Skills:[<SkillshowData 主键>...]}]
	// 客户端 CombatActorBase:SetRoundSkillData 的消费口径（t30 完整精读）：
	//   if skillbranch.Skinskills ~= nil then
	//     for i = 1, #Skinskills do
	//       if Skinskills[i].Skin == self.showData.num_SkinShowID then checkshow = Skinskills[i].Skills end
	//     end
	//   end
	//   if checkshow == nil then checkshow = skillbranch.Skills end
	// num_SkinShowID 即 ShowagData_Xls 主键（配表无该列，t30 实测）。
	// 服务端不下发 show id（客户端本地已持有整张 SkillbranchData），
	// 解析它的唯一用途是判定「该技能是否有视频演出」→ 见 Skillshow 读取层。
	SkinSkills []SkinSkillShows
}

// SkinSkillShows = SkillbranchData.Skinskills 的一条（皮肤 -> 演出 id 列表）。
type SkinSkillShows struct {
	Skin   int32   `json:"Skin"`
	Skills []int32 `json:"Skills"`
}

// SkillShowConfig = SkillshowData_Xls（技能演出表，客户端 CombatActorBase 消费）
//
// 客户端消费链（t30 完整精读 work/device_now/CombatActorBase.lua:456-602）：
//
//	SetRoundSkillData -> 取 skillbranch.Skills（或皮肤覆盖 Skinskills）里的每个 show id
//	 -> SkillshowData_Xls.GetExcelData(showID) 入 roundShowList
//	 -> PlaySkillAnimation -> RealPlaySkillAnimation(roundShowList[1])
//	     ClearTrack(0) / SetAnimation(0, aniName) / camAnimation / soundID / endEvt
//
// 关键实测结论：**部署版客户端的 PlaySkillAnimation 已被裁剪成两行，删掉了
// skillVideo 播放分支**（旧版 client_dump/lua/Data/Combat/CombatActorBase.lua:572-631
// 才有 PanelManager.OpenUIVideo）。因此「大招视频不播」无法靠服务端修好，
// 服务端只能如实下发 skillovid/skillsumid/skillbranchid 三件套，
// 并用本表的 SkillVideo 字段给出「该技能本应有视频」的诊断证据。
type SkillShowConfig struct {
	ID           int32
	Note         string
	AniName      string
	CamAnimation int32
	// SkillVideo > 0 表示配表为该演出挂了视频资源（1126 行里 161 行如此）。
	SkillVideo int32
	EndEvt     int32
	AppendEvt  int32
}

// ResolvedSkill = 可直接用于战斗计算
type ResolvedSkill struct {
	OverviewID int32
	Note       string
	SkillPos   int32
	AutoOrder  int32
	IsCharge   bool
	IsPassive  bool
	Cooldown   int32
	// InitCD = 配表 SkilloverviewData.initCD：该技能在战斗开局时的初始冷却
	// （t11/B2）。单位是「该单位自己的行动回合数」，与 lvNCD 同量纲：
	// 89 行非零样本里 80 行 initCD == lv1CD，其余 9 行（SP蕾拉各 RANK、
	// 一天刃 boss 技能2/3）都是 initCD < lv1CD，说明它是独立的开局面板值，
	// 不是从 lvNCD 推导出来的。客户端只按 skilllist.cd 显示
	// （work/device_lua_all/CombatActorBase.lua:240 / :432），因此服务端下发 0
	// 就等于「开局全部可用」，与配表不符。
	InitCD int32
	// EvolSkill / InheritLv / InheritCD（t25/B11）：变身形态链，语义见
	// SkillOverviewConfig 同名字段与 combat/special_skills.go 的 morphLocked。
	EvolSkill    []int32
	InheritLv    int32
	InheritCD    int32
	TargetAmount int32
	TargetOnly   int32
	SkillType    int32
	BoxType      int32
	SkillLevel   int32
	SumID        int32
	BranchID     int32
	Rates        []float64
	TotalRate    float64

	// ---- t3：技能伤害倍率（docs/AUDIT_2026-10-29.md §3.4 修复） ----
	// SegSumRaw  = 配表 SkillsSeg 的原始求和（0 = 配表无 SkillsSeg，已兜底单段 1.0）。
	//              仅作诊断/审计用；**不再是**总倍率（旧实现把它当倍率，导致 99.6% 技能恒为 1.0）。
	// SlotBaseRate = 槽位基准倍率（skillPos 1/2/3 -> 1.0/1.5/2.2；被动与未知槽 -> 1.0）。
	//              配表三表（Skilloverview/Skillsum/Skillbranch）均无倍率列，数值依据见
	//              SlotBaseRateForPos 的注释（任务提案默认值）。
	// UpgradeBonus = 累计「伤害量增加N%」（skillUpgradeDescription，配表真源，如 0.30）。
	// UpgradeFactor = 1 + UpgradeBonus；等级 1 时为 1.0（零增伤）。
	// 总倍率：TotalRate = SlotBaseRate * UpgradeFactor；
	// 每段伤害 = EffectiveAtk * SlotBaseRate * UpgradeFactor * SegPercent * 暴击 * mitigation。
	SegSumRaw     float64
	SlotBaseRate  float64
	UpgradeBonus  float64
	UpgradeFactor float64

	// ---- t34/B14b：文案倍率接管（用户裁定「技能数值以文本为主」，策略 B+D）----
	// TextRateApplied = 本次解析是否用文案值整体替换了 TotalRate。
	//   为 true 时 TotalRate = TextRatePct/100，**不再**是 SlotBaseRate*UpgradeFactor；
	//   战斗侧必须用 combat.SkillDamageMultiplier 取倍率，它会识别该标记并禁止双算。
	// TextRatePct = 生效的文案百分比（例如 151.1 表示 151.1%）。
	// TextRateNote = 未生效原因（fail-open 日志用，空 = 已生效或未尝试）。
	// 本批范围（用户选定 B+D）：仅 skillPos==1、仅玩家 AG 家族、首句唯一「造成 N% 攻击力」。
	// 敌方 / S2 / S3 / 被动 / 含混文案一律保持 SlotBaseRate*UpgradeFactor 现值。
	TextRateApplied bool
	TextRatePct     float64
	TextRateNote    string

	// ---- t141：敌人/BOSS 原文主伤害倍率（与 t34 玩家批次正交）----
	// 旧 t34 批次把「非玩家家族」与「确凿敌方专属」两道门当成永久范围；用户已明确
	// 敌人/BOSS 同属本任务范围，因此另开一条**只服务敌人**的通道：同一套严格原文
	// 解析（skilltext.DefaultTable().Lookup，语义拒绝集不变），命中则整体替换 TotalRate。
	// EnemyPrimaryApplied = 本通道是否接管（战斗侧 SkillDamageMultiplier 同口径取 TotalRate）。
	// EnemyPrimaryPct = 生效的原文百分比；EnemyPrimaryNote = 未接管原因。
	EnemyPrimaryApplied bool
	EnemyPrimaryPct     float64
	EnemyPrimaryNote    string

	// ---- t179：主目标 / 主目标外「两套原文倍率」（逐目标覆盖乘区）----
	// 与上面的单值通道**正交**：15000901/15000904 首句同时给出两个倍率，
	// 单值通道会以 split_main_offtarget fail-open（TextRateApplied=false，
	// TotalRate 仍是 SlotBaseRate*UpgradeFactor）；本组字段只负责回答
	// 「主目标用哪个乘区、其他目标用哪个乘区」，由 combat 逐目标选取，
	// **不修改 TotalRate**（否则会把槽位基准与成长双算或抹平）。
	// TextRateSplit = 是否接管（true 时战斗侧主目标用 TextRateMainPct、其余用 TextRateOutPct）。
	// TextRateSplitNote = 未接管原因（含环境回滚、池门槛、灰度门槛、解析 fail-open）。
	TextRateSplit     bool
	TextRateMainPct   float64
	TextRateOutPct    float64
	TextRateSplitNote string
	// Passives = 该技能该等级的被动 BUFF 状态 id 列表（lvNPassive）。
	// t52：战斗构建期由引擎挂载为永久 buff，经 t20 属性修正层生效。
	Passives []int32
	// CPGain = 使用该技能获得的充能值（cpGain 列）。
	CPGain int32
	// Cost = 配表 cost 列（t14/B5a），**只透传不参与逻辑**。
	// 全表 23 行非零、全部 skillPos∈{2,3}、不随专武/RANK 变化；
	// 客户端不读该字段，协议也无对应字段 ⇒ 扣减/门槛属 B5b，等用户裁定。
	Cost int32

	// ---- t55 特殊 skillType 直译（SkillsumData.skillType + stParam） ----
	// 取值：0=敌方普攻 1=普通 2/3=变身族 4=boss追击 5=比例回血 6=召唤。
	// 0/1 走既有伤害/治疗路径（零回归），2..6 由 engine 的 special_skills.go 处理。
	// SkillType 字段已在上面定义（ResolveSkill 早先已透传），此处只补 stParam 派生值。
	// FormSkillIDs = 变身形态的技能（Skilloverview id）列表；SummonSpecs = 召唤表；
	// ChaseRandom/ReviveHP = 追击随机目标数与回血比例；HealRatio = 比例回血系数。
	FormSkillIDs []int32
	SummonSpecs  []SummonSpec
	ChaseRandom  int32
	ReviveHP     float64
	HealRatio    float64
	HasHealRatio bool

	// SumBranches 保存 SkilloverviewData.levelN 中每个有效 Skillsum 的完整元数据与各自段表，
	// 防止多 Skillsum 技能（155 个技能 / 455 个等级格）在只取首 sum 顶层字段时丢失后续分支的
	// TargetAmount/TargetOnly/SkillType/BoxType/BranchID/STParam 与各自 Rates。
	SumBranches []ResolvedSkillBranch

	// ---- t36/N4：恢复量 / 护盾量的等级成长（与伤害成长**完全独立**）----
	// 配表真源：skillUpgradeDescription 里的「恢复量增加N%」与「防护罩(的)?(效果|状态)量增加N%」
	// （全表词形穷举见 buildHealUpByLevel / buildShieldUpByLevel 注释）。
	//
	// 语义：相对 lv1 的**累计相对增量**（0.15 = +15%），**不是基量比例本身**。
	// 基量比例（MaxHP 的百分之几）在配表、文案、协议三源中都不存在，
	// 因此这里只给「成长倍数」，基量仍待取证（见 REPORT.md §4/§5）。
	//
	// 为什么必须与 DamageBonus 分开：升级文案里三类成长是并列的独立效果
	// （例 15004903「恢复量增加15%/冷却-1/恢复量增加15%」），把恢复/护盾成长累进
	// DamageBonus 会让纯治疗技的伤害倍率凭空变大（历史缺陷 N4）。
	HealBonus   float64
	ShieldBonus float64

	// ---- t12/B3：治疗判定（己方池 + 文案含「恢复…生命值」） ----
	// 配表没有 heal 列，SkillType 也没有「治疗」这一型（只有 5=比例回血，全表 7 行），
	// lvNDesc2 在 54 个治疗技里 12 个为空、其余是护盾/无敌/持续恢复等互不相同的族，
	// 与非治疗友方技完全重叠 —— 结构化字段无法区分治疗。判定见 DescribesHeal。
	Heals bool

	// ---- t6：战姬特殊伤害机制（生命/速度/防御转伤害，docs/AUDIT_2026-10-29.md §3.4 & Task-Fix-05） ----
	// ScaleByMaxHP = 根据自身最大生命值提高伤害（lv1Desc 包含「根据自身最大生命值」）
	// ScaleBySpeed = 根据自身速度提高伤害（lv1Desc 包含「根据自身速度」且不含「差值」）
	// ScaleByDef   = 根据自身防御力提高伤害（lv1Desc 包含「根据自身防御力」或「根据自身的防御力」）
	ScaleByMaxHP bool
	ScaleBySpeed bool
	ScaleByDef   bool

	// ---- t115：原文严谨识别门（与上面的 JSON 提示词标签**互补**，不替代） ----
	//
	// 上面三个标签依赖配表 lvNDesc 里出现「根据自身最大生命值…提高伤害」这类**提示词**。
	// 实测这条通道有两处硬伤（t111 34 组实测 + 本任务复现）：
	//   - 杰西 15006801/02/03 的 lvNDesc 数字被 MaskNumbers 屏蔽成「＿%」，句子退化成
	//     「造成 ＿% 攻击力+＿% 自身最大生命值的伤害」，标签恒 false；
	//   - 妮欧 15000103 的 lvNDesc 是另一版无数字文案，「根据自身最大生命值」只修饰护盾，
	//     标签同样 false —— 但它的 I18n 原文伤害句确实是「95.4% 攻击力+4.2% 自身最大生命值」。
	//
	// 因此补一条**只看原文**的门：skilltext.StatScaleFor 在未屏蔽原文里解析出完整且无歧义
	// 的「A% 攻击力 + B% 自身最大生命值」伤害公式（并且没有被状态分支/召唤基准改写）时置真。
	// 注意：本字段只报告「原文够清楚」，**不等于**生产已接管 —— 激活名单在
	// combat/stat_scale.go（本批只放 t111 实测过的 3 个技能，其余同规则技能见报告 backlog）。
	TextMixedSelfHP bool
}

// ResolvedSkillBranch 单个 Skillsum 分支的完整解析元数据（独立于多 sum 拼接的顶层 rs.Rates）。
type ResolvedSkillBranch struct {
	SumID        int32
	TargetAmount int32
	TargetOnly   int32
	SkillType    int32
	BoxType      int32
	BranchID     int32
	Rates        []float64
	SegSumRaw    float64
	FormSkillIDs []int32
	SummonSpecs  []SummonSpec
	ChaseRandom  int32
	ReviveHP     float64
	HealRatio    float64
	HasHealRatio bool
}

var (
	reLevel = regexp.MustCompile("^level([0-9]+)$")
	reCD    = regexp.MustCompile("^lv([0-9]+)CD$")
	// rePassive 匹配 lvNPassive（被动技能载荷：N 级对应的 BuffstateData id 列表）
	rePassive = regexp.MustCompile("^lv([0-9]+)Passive$")
	reDesc    = regexp.MustCompile("^lv([0-9]+)Desc$")
	reDesc2   = regexp.MustCompile("^lv([0-9]+)Desc2$")
	// reUpgradeDamage 精确匹配升级文案中的「伤害量增加N%」（t3）。
	// 必须整段匹配：`追加技能伤害量增加5%`/`伤害提升量增加2%`/`分摊伤害量增加2%`/
	// `反击伤害量增加10%` 都带前缀定语，不能当作该技能自身的伤害倍率。
	reUpgradeDamage = regexp.MustCompile("^伤害量增加([0-9]+(?:\\.[0-9]+)?)%$")
	// reUpgradeSplit 把一条文案按换行与常见分隔符切成独立效果片段
	// （实测形如 `伤害提升量增加2%/行动条增加量增加2%`）。
	reUpgradeSplit = regexp.MustCompile("[\\n\\r/；;，,]")
	// reUpgradeHeal / reUpgradeShield（t36/N4）：恢复量与护盾量的等级成长。
	//
	// 词形来自全表 skillUpgradeDescription 片段穷举（server/data/config 三个
	// SkilloverviewData_Xls*.json，2026-11-09 统计）：
	//   恢复量增加{5,10,15,20,33}%        合计 142 段
	//   防护罩效果量增加{1,2}%             8 段
	//   防护罩状态量增加{5,10,15}%         8 段
	//   防护罩的效果量增加{1,2,3,5,10}%    12 段
	// 因此护盾必须覆盖三种词形（效果量 / 状态量 / 的效果量）。同样要求整段匹配：
	// 「追加技能恢复量增加5%」「分摊防护罩效果量增加2%」这类带前缀定语的不算。
	reUpgradeHeal   = regexp.MustCompile("^恢复量增加([0-9]+(?:\\.[0-9]+)?)%$")
	reUpgradeShield = regexp.MustCompile("^防护罩(?:效果量|状态量|的效果量)增加([0-9]+(?:\\.[0-9]+)?)%$")
)

// 槽位基准倍率（SkilloverviewData.skillPos -> 伤害倍率）。t3 数值依据：
//
//	【为什么配表里查不到】SkilloverviewData 只有 skillPos/maxLevel/levelN/lvNCD/lvNPassive/
//	lvNDesc/lvNDesc2/cpGain/upgradeCost/skillUpgradeDescription；SkillsumData 只有
//	skillType/boxType/targetOnly/targetAmount/markType/floorBranch/stParam；SkillbranchData
//	只有 Skills/SkillsSeg/Skinskills。三张表都**没有技能倍率列**（python 聚合核对，2026-10-29），
//	旧实现把 ΣSkillsSeg 当倍率，5922/6583 行恰好=1.0 → 99.6% 技能伤害相同（审计 §3.4）。
//
//	【数值来源】任务提案默认值：普攻 1.0 / 战技 1.5 / 必杀 2.2。取 2.2 而非 2.0/2.5 是为了让
//	「必杀」相对战技再上一个台阶（1.5 -> 2.2），同时保持序章标定（types.go PrologueAtkScale）
//	不至于让 BOSS 一轮暴毙；配表将来补出真实倍率时只改本函数（唯一真源点）。
//
//	【槽位归属】1364 行 skillPos 分布 {0:3,1:292,2:503,3:467,4:96,5:3}；4/5 全是「被动」技能
//	（如 15000194 体验战斗boss-妮欧被动、15001684 高难航点防卫蜘蛛被动技能），0 是 3 条异常行。
//	被动与未知槽一律中性 1.0：被动不进主动伤害循环，任何抬升都只会污染敌方数值。
const (
	SlotBaseRateAttack   = 1.0 // skillPos=1 普攻
	SlotBaseRateSkill    = 1.5 // skillPos=2 战技
	SlotBaseRateUltimate = 2.2 // skillPos=3 必杀

	// ---- t6：战姬特殊伤害机制配置（docs/AUDIT_2026-10-29.md §3.4 & Task-Fix-05） ----
	//
	// 依据 AGENTS.md 规范与任务“无配表依据不臆造数值”约束：
	// 配表与客户端 Lua 仅在技能描述中包含自然语言文案，无独立加成数值列与计算公式。
	// 因此特殊伤害加成作为【显式配置项】，默认禁用（Enabled=false，系数全为 0.0），不得默认生效。
	// 保留提案参考值（Proposal*），仅当外部显式通过 SetSpecialSkillScaleConfig 开启时才参与计算。

	// ProposalHPScaleRate 提案参考值：6% MaxHP（无配表依据，默认不生效）
	ProposalHPScaleRate = 0.06
	// ProposalDefScaleRate 提案参考值：60% Def（无配表依据，默认不生效）
	ProposalDefScaleRate = 0.60
	// ProposalSpeedScaleRate 提案参考值：每点速度 +0.15% 乘算（无配表依据，默认不生效）
	ProposalSpeedScaleRate = 0.0015
)

// SpecialSkillScaleConfig 特殊伤害加成机制配置（实验性/可选配置）。
type SpecialSkillScaleConfig struct {
	Enabled        bool    // 是否启用特殊属性转伤害计算（无配表依据，默认 false 禁用）
	HPScaleRate    float64 // 生命转伤害系数（提案参考值 0.06，默认 0.0）
	DefScaleRate   float64 // 防御转伤害系数（提案参考值 0.60，默认 0.0）
	SpeedScaleRate float64 // 速度加伤系数（提案参考值 0.0015，默认 0.0）
}

var (
	specialScaleMu         sync.RWMutex
	currentSpecialScaleCfg = SpecialSkillScaleConfig{
		Enabled:        false,
		HPScaleRate:    0.0,
		DefScaleRate:   0.0,
		SpeedScaleRate: 0.0,
	}
)

// GetSpecialSkillScaleConfig 获取当前特殊伤害机制配置（并发安全）。
func GetSpecialSkillScaleConfig() SpecialSkillScaleConfig {
	specialScaleMu.RLock()
	defer specialScaleMu.RUnlock()
	return currentSpecialScaleCfg
}

// SetSpecialSkillScaleConfig 设置特殊伤害机制配置（供测试或实验性玩法显式启用）。
func SetSpecialSkillScaleConfig(cfg SpecialSkillScaleConfig) {
	specialScaleMu.Lock()
	defer specialScaleMu.Unlock()
	currentSpecialScaleCfg = cfg
}

// ResetSpecialSkillScaleConfig 重置为默认禁用状态（Enabled=false, 系数=0.0）。
func ResetSpecialSkillScaleConfig() {
	SetSpecialSkillScaleConfig(SpecialSkillScaleConfig{
		Enabled:        false,
		HPScaleRate:    0.0,
		DefScaleRate:   0.0,
		SpeedScaleRate: 0.0,
	})
}

// SlotBaseRateForPos 返回某技能槽位的基准伤害倍率（t3 唯一真源点）。
func SlotBaseRateForPos(pos int32) float64 {
	switch pos {
	case 1:
		return SlotBaseRateAttack
	case 2:
		return SlotBaseRateSkill
	case 3:
		return SlotBaseRateUltimate
	default:
		// 0（未知）、4/5（被动）、以及任何越界值：中性 1.0。
		return 1.0
	}
}

// parseUpgradeDescs 把 skillUpgradeDescription 的 JSON（数组或空对象）转成文案数组。
func parseUpgradeDescs(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var arr []string
	if err := json.Unmarshal(raw, &arr); err == nil {
		return arr
	}
	// 空对象 {} / null：该技能没有升级文案。
	return nil
}

// parseUpgradeDamage 从一条升级文案里提取「伤害量增加N%」的总百分点（不带百分号，如 5）。
// 多个片段各自匹配时累加（如 `伤害量增加5%/伤害量增加5%` 视为 10）。
func parseUpgradeDamage(desc string) float64 {
	total := 0.0
	for _, tok := range reUpgradeSplit.Split(desc, -1) {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		m := reUpgradeDamage.FindStringSubmatch(tok)
		if m == nil {
			continue
		}
		v, err := strconv.ParseFloat(m[1], 64)
		if err != nil || v <= 0 {
			continue
		}
		total += v
	}
	return total
}

// buildDamageUpByLevel 把「第 i 项 = 升到 i+2 级」的文案数组累加成 level -> 累计加成（小数）。
// 例：妮欧 15000101 文案 [5%,5%,5%,5%,10%] → {2:.05,3:.10,4:.15,5:.20,6:.30}。
// 文案比 maxLevel-1 短时（全表 64 行，如 15000401 maxLevel=7 只有 5 条）按已有项累加，
// 缺档沿用最近一档（与 DamageBonus 的就近回退一致）。
func buildDamageUpByLevel(descs []string) map[int32]float64 {
	if len(descs) == 0 {
		return nil
	}
	out := make(map[int32]float64, len(descs))
	cum := 0.0
	for i, d := range descs {
		cum += parseUpgradeDamage(d) / 100.0
		out[int32(i+2)] = cum
	}
	return out
}

// parseUpgradeGrowth 从一条升级文案里提取「恢复量增加N%」或「防护罩…量增加N%」的
// 总百分点；多条片段命中时累加（例如「恢复量增加15%/恢复量增加15%」= 30）。
// 与 parseUpgradeDamage 的唯一区别是正则，其余口径（整段匹配、v<=0 跳过）完全一致。
func parseUpgradeGrowth(desc string, re *regexp.Regexp) float64 {
	total := 0.0
	for _, tok := range reUpgradeSplit.Split(desc, -1) {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		m := re.FindStringSubmatch(tok)
		if m == nil {
			continue
		}
		v, err := strconv.ParseFloat(m[1], 64)
		if err != nil || v <= 0 {
			continue
		}
		total += v
	}
	return total
}

// buildGrowthByLevel 是 buildDamageUpByLevel 的同构版本（t36/N4），只换解析正则。
// 第 i 项 = 升到 i+2 级；缺档由调用方的 *Bonus(level) 就近回退。
func buildGrowthByLevel(descs []string, re *regexp.Regexp) map[int32]float64 {
	if len(descs) == 0 {
		return nil
	}
	out := make(map[int32]float64, len(descs))
	cum := 0.0
	hit := false
	for i, d := range descs {
		if v := parseUpgradeGrowth(d, re); v > 0 {
			hit = true
			cum += v / 100.0
		}
		out[int32(i+2)] = cum
	}
	if !hit {
		// 全表没有任何该词形：返回 nil，避免让「无恢复成长」和「恢复成长恒 0」混淆。
		return nil
	}
	return out
}

// buildHealUpByLevel / buildShieldUpByLevel 是 t36/N4 的两个独立成长表。
// 刻意不合并成一张表：恢复量与护盾量是两种不同效果，混在一起就无法判断
// 「这个技能提高了恢复量还是盾量」。
func buildHealUpByLevel(descs []string) map[int32]float64 {
	return buildGrowthByLevel(descs, reUpgradeHeal)
}

func buildShieldUpByLevel(descs []string) map[int32]float64 {
	return buildGrowthByLevel(descs, reUpgradeShield)
}

// growthAt 按 level 取值并就近回退（与 DamageBonus 同口径：取 <=level 的最大档）。
func growthAt(table map[int32]float64, level int32) float64 {
	if len(table) == 0 || level <= 1 {
		return 0
	}
	if v, ok := table[level]; ok {
		return v
	}
	bestKey := int32(0)
	best := 0.0
	for k, v := range table {
		if k <= level && (bestKey == 0 || k > bestKey) {
			bestKey = k
			best = v
		}
	}
	return best
}

// HealBonus 返回该技能某等级的恢复量累计成长（0.15 = +15%）。
// 与 DamageBonus 语义并列但**互不相乘**：调用方（combat 层）决定基量后再应用。
func (s *SkillOverviewConfig) HealBonus(level int32) float64 {
	if s == nil {
		return 0
	}
	return growthAt(s.HealUpByLevel, level)
}

// ShieldBonus 返回该技能某等级的护盾量累计成长（0.15 = +15%）。
func (s *SkillOverviewConfig) ShieldBonus(level int32) float64 {
	if s == nil {
		return 0
	}
	return growthAt(s.ShieldUpByLevel, level)
}

// reHealDesc 匹配配表文案里的回血措辞「恢复/回复…生命值」（t12/B3 + PreloadSkillSubtable pool + user-authorized calibration 2026-11-28）。
// 全表穷举：己方池技能里命中 54 个，都是「恢复生命值 / 恢复全部生命值 /
// 根据…恢复生命值」这几种写法，以及 15500020「为全体友方回复一定比例生命值」；
// 伤害技的吸血/队友回血措辞（「根据造成的伤害…恢复/回复生命值」）BoxType==1，调用方只对己方池取值。
var reHealDesc = regexp.MustCompile(`(?:恢复|回复)[^，。；\n]{0,10}生命值`)

// reDescTag 匹配配表文案里的富文本标签（`<color=#009B12>` / `</color>` 等）。
//
// t73 R1：治疗识别的真凶是标签而不是数字掩码 —— ActiveDescFor 返回的是**带标签**的
// 文案，reHealDesc 的 10 字窗口被 `<color=#＿B＿> ＿% </color>自身最大` 吃光（28 字），
// 去标签后同一条只剩「 ＿% 自身最大」（8 字）即可命中。语义与
// combat/text_pct_t97.go 的 t97TagRe 一致；config 不能反向 import combat，
// 故在此保留一份（两边都是 `<[^>]*>`，任何改动必须同步）。
var reDescTag = regexp.MustCompile(`(?is)</?(?:color(?:=[^>]*)?|b|i|size(?:=[^>]*)?)>`)

// StripDescTags 去掉配表文案里的富文本标签，其余（含数字掩码 ＿）原样保留。
//
// 只给「措辞识别」用（DescribesHeal）；**不得**用于数字解析——数字解析依赖
// ActiveDescFor 的屏蔽文本（skilltext/desc.go 刻意把 19 个技能的百分比压成 ＿，
// 否则施法概率会被误抓成 6%~75%）。
func StripDescTags(desc string) string {
	if desc == "" || !strings.ContainsRune(desc, '<') {
		return desc
	}
	return reDescTag.ReplaceAllString(desc, "")
}

// DescribesHeal 判定该技能某等级的主动效果是否包含「恢复生命值」（t12/B3）。
//
// 为什么只能用文案：配表里没有 heal 列，SkillsumData.skillType 只有 5=比例回血
// （全表 7 行），lvNDesc2 指向的 ItemshowData 在 54 个治疗技里 12 个为空、其余
// 是护盾/无敌/持续恢复等互不相同的族，与 248 个非治疗友方技完全重叠 ——
// 结构化字段无法区分治疗。lvNDesc 是配表里唯一「玩家可见的效果声明」，且回血
// 措辞被固定着色 <color=#009b12>恢复生命值</color>（客户端绿字语义）。
//
// 边界 1：只看第一段（\n 之前）。15006502「青金领域」的「恢复生命值」出现在
// \n 之后的被动段，其主动效果只有护盾，不得据此判为治疗。
// 边界 2：本函数只回答「文案是否声称回血」，是否真正走治疗分支还要 BoxType!=1，
// 由 ResolveSkill 合并（见 ResolvedSkill.Heals）。
//
// 边界 3（t73 R1）：匹配前先去掉富文本标签。文案里的数字被着色包着
// （`<color=#009B12> 16% </color>自身最大生命值`），标签本身就 15 字，把
// reHealDesc 的 10 字窗口吃光，导致「恢复…生命值」这 15 个己方池治疗技全部漏判。
// 去标签后掩码态（＿）也能命中，因此**不需要**动 ActiveDescFor / MaskNumbers。
// 注意：本函数只影响措辞判定，不改变 ActiveDescFor 的返回值（数字解析器依赖屏蔽文本）。
func (s *SkillOverviewConfig) DescribesHeal(n int32) bool {
	if s == nil {
		return false
	}
	raw := s.ActiveDescFor(n)
	if raw == "" {
		// t154：当级不是配表合法等级（配表只配到前几级，如 15004903 只到 L4 而觉醒后按
		// L5/L6 施放）时，ActiveDescFor 按 t144 一律返回空，治疗会被误判成伤害。
		// 这里只为**措辞判定**取近等级 I18n 原文（不抽数值、不改任何倍率），
		// 数值仍由 combat.t97/t141 的精确/回落通道各自判定，且回落值不参与「同源」。
		raw = s.nearWordingFor(n)
	}
	if raw == "" {
		return false
	}
	// 首段规则（只看 \n 之前）对两条支路都生效。
	if i := strings.IndexByte(raw, '\n'); i >= 0 {
		raw = raw[:i]
	}
	// 支路 1（既有口径，行为不变）：直接对带标签的原文匹配 —— 全表 54 个治疗技走这里。
	if reHealDesc.MatchString(raw) {
		return true
	}
	// 支路 2（t76 新增）：去掉富文本标签后，再按 t73 R1 白名单的同族措辞判定。
	//
	// 措辞形式固定为「恢复 X% 自身|目标最大生命值的血量」，因此下面这些同源异义文案
	// 不会进（逐条实测）：
	//   · 自身攻击力 15402402/404/411-414「恢复 X% 自身攻击力的生命值」（另批 B 组同族）；
	//   · 15900406/413「恢复 X%  最大生命值」（无「的」）、15902005/206「已损失的生命值」；
	//   · 15108205「恢复自身恢复 全部 生命值」（无百分比）。
	desc := StripDescTags(raw)
	loc := reHealDescRatio.FindStringIndex(desc)
	if loc == nil {
		return false
	}
	// 只看「本句里回血从句之前的文字」：若触发条件出现在回血之前，说明这条回血是条件/
	// 受击触发出来的，不是主动施放的主效果（t73 §6 N5 的 36 个条件闸门技能）。
	// 反例与正例（实测）：
	//   · 15010902「有友方目标受到…时…其后为全体己方目标恢复 X% 自身最大生命值的血量」
	//     ⇒ 前缀含「受到/时，」⇒ 判为非主动，排除；
	//   · 15008112 / 15010604 回血在首句开头、条件子句在其后 ⇒ 前缀无触发词 ⇒ 保留。
	prefix := desc[:loc[1]]
	if strings.Contains(prefix, "复活") {
		return false
	}
	if reDescHealTrigger.MatchString(prefix) {
		return false
	}
	// 边界 5（t76）：措辞与白名单同族、但本批明确不接管（逐条给出实测理由）。
	if _, blocked := healRecognitionBlocked[s.ID]; blocked {
		return false
	}
	return true
}

// reHealDescRatio 是 t73 R1 白名单的同族措辞：`恢复 X% 自身|目标最大生命值的血量`。
//
// 它只用于「既有 reHealDesc 未命中」的补充判定，因此不会改变既有 54 个治疗技的口径；
// 实测（t76，全表技能×全等级扫描）加上它后翻转集恰好是 t73 §5.1 的 14 个白名单 id
// （15021803/15021804 形态同族，但 t97 取不到比例，见 healRecognitionBlocked）。
// t16(H2)：同族措辞补「(自身|目标)已损失生命值」——15010002 L1–L4 原文是
// 「…恢复 30%/31.5%/34.5%/39.0% 目标已损失生命值的血量」，旧式样只认「最大生命值的血量」，
// 于是 DescribesHeal 恒 false（box1 混合技不进 heal 分支，且 t97/heal.go:517-523 的
// HealBasisLostHP 映射没有入口）。这里只扩措辞，不改数字解析：L5 原文缺数时
// healTextRatioCondForSkill 仍 ok=false（不产 ratio），不得拿 L4 的 39% 冒充。
var reHealDescRatio = regexp.MustCompile("(?:恢复|回复)[^，。；\\n]{0,12}(?:(?:自身|目标)最大生命值的血量|(?:自身|目标)已损失的?生命值)")

// reDescHealTrigger 匹配「条件/触发」措辞（受击、每当、若、…时，），用于把触发型回血
// 挡在白名单之外（t76；t73 §6 N5 的 36 个条件闸门技能）。只作用于支路 2，
// 既有 54 个治疗技的口径不受影响。
var reDescHealTrigger = regexp.MustCompile(`受到|每当|若|时，`)

// healRecognitionBlocked 登记「文案与白名单同族、但本批明确不接管」的例外技能。
//
// 表里每个 id 都有实测理由，改动前必须先补数值闸门证据（t73 T6/T10）：
//   - 15017004：被动技（isPassive=1），治疗挂在受击追加的〈重整旗鼓〉上，没有主动
//     施放入口，置 true 等于白改并会挤掉「受击减伤/推条」语义（t73 §5.3）。
//
// 注：15021803 / 15021804 已由 t16/t97 补齐「清除全部减益状态后恢复 10%..13% 自身最大生命值」
// 精确解析，移出屏蔽表以恢复全队治疗。
var healRecognitionBlocked = map[int32]string{
	15017004: "被动技：受击追加〈重整旗鼓〉，无主动施放入口（t73 §5.3）",
}

type skillLevelFieldKind uint8

const (
	skillLevelFieldNone skillLevelFieldKind = iota
	skillLevelFieldLevel
	skillLevelFieldCD
	skillLevelFieldPassive
	skillLevelFieldDesc
	skillLevelFieldDesc2
)

func parsePositiveASCIIDigitsInt32(s string) (int32, bool) {
	if len(s) == 0 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, _ := strconv.ParseInt(s, 10, 32)
	return int32(v), true
}

// parseSkillLevelField matches ^level([0-9]+)$, ^lv([0-9]+)CD$, ^lv([0-9]+)Passive$,
// ^lv([0-9]+)Desc$, and ^lv([0-9]+)Desc2$ without invoking regexp per field.
func parseSkillLevelField(field string) (skillLevelFieldKind, int32) {
	if strings.HasPrefix(field, "level") {
		if lv, ok := parsePositiveASCIIDigitsInt32(field[len("level"):]); ok {
			return skillLevelFieldLevel, lv
		}
		return skillLevelFieldNone, 0
	}
	if !strings.HasPrefix(field, "lv") {
		return skillLevelFieldNone, 0
	}
	rest := field[2:]
	switch {
	case strings.HasSuffix(rest, "CD"):
		if lv, ok := parsePositiveASCIIDigitsInt32(rest[:len(rest)-len("CD")]); ok {
			return skillLevelFieldCD, lv
		}
	case strings.HasSuffix(rest, "Passive"):
		if lv, ok := parsePositiveASCIIDigitsInt32(rest[:len(rest)-len("Passive")]); ok {
			return skillLevelFieldPassive, lv
		}
	case strings.HasSuffix(rest, "Desc"):
		if lv, ok := parsePositiveASCIIDigitsInt32(rest[:len(rest)-len("Desc")]); ok {
			return skillLevelFieldDesc, lv
		}
	case strings.HasSuffix(rest, "Desc2"):
		if lv, ok := parsePositiveASCIIDigitsInt32(rest[:len(rest)-len("Desc2")]); ok {
			return skillLevelFieldDesc2, lv
		}
	}
	return skillLevelFieldNone, 0
}

// streamJSONRowFields streams an inner row object `{ "field": value, ... }` from dec,
// invoking onField for each field. JSON `null` rows are skipped cleanly; any other
// non-object value returns an error (matching encoding/json.Unmarshal into a map).
func streamJSONRowFields(dec *json.Decoder, onField func(field string, dec *json.Decoder) error) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok == nil {
		return nil
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return fmt.Errorf("expected JSON row object '{', got %v", tok)
	}
	for dec.More() {
		ftok, err := dec.Token()
		if err != nil {
			return err
		}
		field, ok := ftok.(string)
		if !ok {
			return fmt.Errorf("expected JSON field name string, got %T", ftok)
		}
		if err := onField(field, dec); err != nil {
			return err
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := endTok.(json.Delim); !ok || d != '}' {
		return fmt.Errorf("expected closing JSON row object '}', got %v", endTok)
	}
	return nil
}

func (m *ConfigManager) loadSkillOverviews(dir string, names ...string) error {
	m.invalidateSkillClassificationCachesLocked()
	if m.skills == nil {
		m.skills = make(map[int32]*SkillOverviewConfig, 2048)
	}
	var val json.RawMessage
	loaded := 0
	for _, name := range names {
		p := filepath.Join(dir, name+".json")
		fi, statErr := os.Stat(p)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				continue
			}
			return statErr
		}
		slab := newStructSlab[SkillOverviewConfig](fi.Size())
		_, err := streamJSONTopObject(p, func(k string, dec *json.Decoder) error {
			id64, parseErr := strconv.ParseInt(k, 10, 32)
			if parseErr != nil {
				return dec.Decode(&val)
			}
			cfg := slab.alloc()
			cfg.ID = int32(id64)
			if err := streamJSONRowFields(dec, func(field string, dec *json.Decoder) error {
				if err := dec.Decode(&val); err != nil {
					return err
				}
				switch field {
				case "note":
					if !isJSONNull(val) && !isJSONEmptyObject(val) {
						if err := json.Unmarshal(val, &cfg.Note); err != nil {
							return fmt.Errorf("skill %d note: %w", cfg.ID, err)
						}
					}
				case "skillName":
					// t50：技能名（原文引号内名称的归属定位真源，见结构体注释）。
					if !isJSONNull(val) && !isJSONEmptyObject(val) {
						var s string
						if err := json.Unmarshal(val, &s); err != nil {
							return fmt.Errorf("skill %d skillName: %w", cfg.ID, err)
						}
						cfg.SkillName = s
					}
				case "autoOrder":
					if err := decodeTolerantInt32(val, &cfg.AutoOrder); err != nil {
						return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
					}
				case "defaultAutoCondition":
					if err := decodeTolerantInt32(val, &cfg.DefaultAutoCondition); err != nil {
						return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
					}
				case "baseAutoPriority":
					if !isJSONNull(val) && !isJSONEmptyObject(val) && !isJSONEmptyString(val) {
						if err := decodeTolerantInt32(val, &cfg.BaseAutoPriority); err != nil {
							return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
						}
						cfg.HasBaseAutoPriority = true
					}
				case "defaultAutoPriority":
					if err := decodeTolerantInt32(val, &cfg.DefaultAutoPriority); err != nil {
						return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
					}
				case "isCharge":
					if err := decodeTolerantInt32(val, &cfg.IsCharge); err != nil {
						return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
					}
				case "isPassive":
					if err := decodeTolerantInt32(val, &cfg.IsPassive); err != nil {
						return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
					}
				case "skillPos":
					if err := decodeTolerantInt32(val, &cfg.SkillPos); err != nil {
						return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
					}
				case "targetNum":
					if err := decodeTolerantInt32(val, &cfg.TargetNum); err != nil {
						return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
					}
				case "maxLevel":
					if err := decodeTolerantInt32(val, &cfg.MaxLevel); err != nil {
						return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
					}
				case "initCD":
					if err := decodeTolerantInt32(val, &cfg.InitCD); err != nil {
						return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
					}
				case "evolSkill":
					// t25/B11：形态技能列表（{} 表示不变身）。只解析，不改任何数值。
					if ids, ok := parseFastInt32Array(val); ok {
						if len(ids) > 0 {
							cfg.EvolSkill = ids
						}
					} else if !isJSONNull(val) && !isJSONEmptyObject(val) {
						var ids []int32
						if err := json.Unmarshal(val, &ids); err != nil {
							return fmt.Errorf("skill %d evolSkill: %w", cfg.ID, err)
						}
						if len(ids) > 0 {
							cfg.EvolSkill = ids
						}
					}
				case "inheritLv":
					if err := decodeTolerantInt32(val, &cfg.InheritLv); err != nil {
						return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
					}
				case "inheritCD":
					if err := decodeTolerantInt32(val, &cfg.InheritCD); err != nil {
						return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
					}
				case "cpGain":
					if err := decodeTolerantInt32(val, &cfg.CPGain); err != nil {
						return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
					}
				case "cost":
					// t14/B5a：只解析透传，不参与任何判定（语义待 B5b 裁定）。
					if err := decodeTolerantInt32(val, &cfg.Cost); err != nil {
						return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
					}
				case "boost":
					if err := decodeTolerantInt32(val, &cfg.Boost); err != nil {
						return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
					}
				case "upgradeCost":
					if ids, ok := parseFastInt32Array(val); ok {
						cfg.UpgradeCost = ids
					} else if !isJSONNull(val) && !isJSONEmptyObject(val) {
						if err := json.Unmarshal(val, &cfg.UpgradeCost); err != nil {
							return fmt.Errorf("skill %d upgradeCost: %w", cfg.ID, err)
						}
					}
				case "skillUpgradeDescription":
					// t3：技能等级增伤的唯一配表真源（{} = 无升级文案）。
					cfg.UpgradeDescs = parseUpgradeDescs(val)
				default:
					kind, lv := parseSkillLevelField(field)
					switch kind {
					case skillLevelFieldLevel:
						var ids []int32
						if fast, ok := parseFastInt32Array(val); ok {
							ids = fast
						} else if !isJSONNull(val) && !isJSONEmptyObject(val) {
							if err := json.Unmarshal(val, &ids); err != nil {
								return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
							}
						}
						if len(ids) > 0 {
							if cfg.Levels == nil {
								cfg.Levels = make(map[int32][]int32, 6)
							}
							cfg.Levels[lv] = ids
						}
					case skillLevelFieldCD:
						var cd int32
						if fastCD, ok := parseFastInt32(val); ok {
							if cfg.CDs == nil {
								cfg.CDs = make(map[int32]int32, 6)
							}
							cfg.CDs[lv] = fastCD
						} else if !isJSONNull(val) && !isJSONEmptyObject(val) && !isJSONEmptyString(val) {
							if err := decodeTolerantInt32(val, &cd); err != nil {
								return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
							}
							if cfg.CDs == nil {
								cfg.CDs = make(map[int32]int32, 6)
							}
							cfg.CDs[lv] = cd
						}
					case skillLevelFieldPassive:
						// lvNPassive：非被动技能是 {}（空对象），放行 null / {}。
						var ids []int32
						if fast, ok := parseFastInt32Array(val); ok {
							ids = fast
						} else if !isJSONNull(val) && !isJSONEmptyObject(val) {
							if err := json.Unmarshal(val, &ids); err != nil {
								return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
							}
						}
						if len(ids) > 0 {
							if cfg.Passives == nil {
								cfg.Passives = make(map[int32][]int32, 4)
							}
							cfg.Passives[lv] = ids
						}
					case skillLevelFieldDesc:
						if !isJSONNull(val) && !isJSONEmptyObject(val) {
							var s string
							if err := json.Unmarshal(val, &s); err != nil {
								return fmt.Errorf("skill %d %s: %w", cfg.ID, field, err)
							}
							if s != "" {
								if cfg.ActiveDescs == nil {
									cfg.ActiveDescs = make(map[int32]string, 4)
								}
								cfg.ActiveDescs[lv] = s
							}
						}
					case skillLevelFieldDesc2:
						if ids := parseDesc2IDs(val); len(ids) > 0 {
							if cfg.ActiveItems == nil {
								cfg.ActiveItems = make(map[int32][]int32, 4)
							}
							cfg.ActiveItems[lv] = ids
						}
					}
				}
				return nil
			}); err != nil {
				return err
			}
			cfg.DamageUpByLevel = buildDamageUpByLevel(cfg.UpgradeDescs)
			// t36/N4：恢复量/护盾量成长与伤害成长各自成表，绝不混算。
			cfg.HealUpByLevel = buildHealUpByLevel(cfg.UpgradeDescs)
			cfg.ShieldUpByLevel = buildShieldUpByLevel(cfg.UpgradeDescs)
			m.skills[cfg.ID] = cfg
			return nil
		})
		if err != nil {
			return err
		}
		loaded++
	}
	if loaded == 0 && len(names) > 0 {
		return fmt.Errorf("SkilloverviewData: no shard could be loaded from %s: %w", dir, os.ErrNotExist)
	}
	return nil
}

func parseDesc2IDs(raw json.RawMessage) []int32 {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			return nil
		}
		parts := strings.Split(s, ",")
		out := make([]int32, 0, len(parts))
		seen := map[int32]bool{}
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			v, err := strconv.ParseInt(p, 10, 32)
			if err != nil || v <= 0 {
				continue
			}
			id := int32(v)
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
		return out
	}
	var arr []int32
	if err := json.Unmarshal(raw, &arr); err == nil {
		out := make([]int32, 0, len(arr))
		seen := map[int32]bool{}
		for _, id := range arr {
			if id <= 0 || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
		return out
	}
	return nil
}

func (s *SkillOverviewConfig) ActiveItemsFor(n int32) []int32 {
	if s == nil || len(s.ActiveItems) == 0 {
		return nil
	}
	if v, ok := s.ActiveItems[n]; ok && len(v) > 0 {
		return v
	}
	ks := make([]int, 0, len(s.ActiveItems))
	for k := range s.ActiveItems {
		ks = append(ks, int(k))
	}
	sort.Ints(ks)
	var best []int32
	for _, k := range ks {
		if int32(k) <= n {
			best = s.ActiveItems[int32(k)]
		}
	}
	if best == nil && len(ks) > 0 {
		best = s.ActiveItems[int32(ks[0])]
	}
	return best
}

// ActiveDescFor 返回某技能某等级的「强动效果文案」（口径：JSON lvNDesc 优先，
// 缺失时回落到 I18nData_Xls.lua 的同一份真源）。
//
// 取值优先级（t36/N1）：
//  1. 配表 JSON 的 lvNDesc（SkilloverviewData_Xls*.json）—— 精确等级优先，其次
//     <=n 的最大等级，最后退到最小等级；这段逻辑自 t12/B3 起未变。
//  2. 仅当 (1) 完全取不到文案时，回落到 skilltext 的 I18n 原文
//     （LookupNear，同口径回落）。回落值经 MaskNumbers 屏蔽数字，原因见
//     skilltext.MaskNumbers 注释：desc 还被两个未审计的纯数字解析器消费。
//
// 【为什么需要回落】配表 JSON 的 lvNDesc 全表仅 52.0% 非空（玩家 49.8%），而文案在
// I18nData_Xls.lua 里是齐的。缺文案会让 DescribesHeal / ShieldBasisForSkill /
// ScaleBy* 静默回落默认值（治疗被判成伤害、护盾基准全变 maxhp），见
// docs/analysis/skill_numeric_20261109/REPORT.md §3。
//
// 【纪律】回落只补措辞，绝不产出数值：不抽百分比、不改任何倍率。数值仍走
// skilltext.RateTable（严格闸门 PrimaryDamagePercent）与 config 的成长表。
// 回滚开关：AGF_TEXT_DESC=0（skilltext.TextDescEnabled）。
func (s *SkillOverviewConfig) ActiveDescFor(n int32) string {
	if s == nil {
		return ""
	}
	// t144：等级必须落在配表 maxLevel 之内。超出合法等级时**不返回任何文案** ——
	// 否则 jsonDescFor/i18nDescFor 的就近填补会把别的等级（通常是最高级）的原文
	// 借给一个不存在的等级，数值通道据此解析出别的等级的数字。
	if !s.TextLevelLegal(n) {
		return ""
	}
	if v := s.jsonDescFor(n); v != "" {
		return v
	}
	return s.i18nDescFor(n)
}

// ActiveDescForParse 返回供「概率 / 持续回合」解析使用的文案：取值顺序与
// ActiveDescFor 完全一致（JSON lvNDesc 优先，空则回落 I18n 原文），
// 但回落层**不做数字掩码**。
//
// t9/K1-K2（t5 裁决 A3）：MaskNumbers 把 I18n 里的数字替换成「＿」，掩码后的文本
// 永远解析不出 N% 与「持续N回合」，是主动技能概率/时长大面积回落到 100/1 的单一
// 根因（t3 证据：C1 213 技能/1206 对、C6 1060 技能/3679 对，desc_src 全为 i18n）。
// 掩码只保留在展示层——ActiveDescFor 行为逐字不变，数值路径（RateTable /
// DescribesHeal / ShieldBasisForSkill 等）不受影响，只有主动状态解析改读本方法。
//
// 【纪律】本方法只提供文案，不做任何数值推断；抽值与闸门仍在 combat.parseActive*。
func (s *SkillOverviewConfig) ActiveDescForParse(n int32) string {
	if s == nil {
		return ""
	}
	return s.ActiveDescForExactParse(n)
}

// TextLevelLegal 报告 n 是否是本技能配表的合法等级（1..maxLevel）。
//
// maxLevel 取自 SkilloverviewData 的 maxLevel 列（15009302=6、15000402=5、15004301=6，
// 逐行经 tools/query_config.py 取证，见 docs/analysis/complete_skill_repair_v2/exact_level_text/）。
//
// maxLevel=0 的行实测全库只有 3 个（15010291/15010292/15010293，80 级 BOSS 技能），
// 三行的 lvNDesc 都只有 lv1 一级 ⇒ 它们的合法等级就是 1，别的等级不是真实等级。
func (s *SkillOverviewConfig) TextLevelLegal(n int32) bool {
	if s == nil || n < 1 {
		return false
	}
	if s.MaxLevel <= 0 {
		return n == 1
	}
	return n <= s.MaxLevel
}

// jsonExactDescFor 只取 lvNDesc[n] 本身（t144），不做邻近等级填补。
func (s *SkillOverviewConfig) jsonExactDescFor(n int32) string {
	if len(s.ActiveDescs) == 0 || n < 1 {
		return ""
	}
	if v, ok := s.ActiveDescs[n]; ok && v != "" {
		return v
	}
	return ""
}

// ActiveDescForExactParse 返回「该技能**该等级**」的未掩码原文，是**数值解析**的唯一入口。
//
// 解析优先级（I18n 优先，JSON 仅作兜底）：
//   - 先取真机 I18n 精确 lvNDesc 键（i18nRawDescFor -> skilltext.DescFor），避免服务端
//     陈旧 JSON lvNDesc（如 15007103/15007003/15003003/15008002/15008103）覆盖新版数值；
//   - 仅当 I18n 精确键缺失或 TextDescEnabled 关闭时，才回落配表 JSON lvNDesc[n]；
//   - 两者都没有就返回空串，由调用方 fail-closed，不借邻级、不借别的技能、不借别的形态。
func (s *SkillOverviewConfig) ActiveDescForExactParse(n int32) string {
	if s == nil || !s.TextLevelLegal(n) {
		return ""
	}
	if v := s.i18nRawDescFor(n); v != "" {
		return v
	}
	return s.jsonExactDescFor(n)
}

// i18nRawDescFor 与 i18nDescFor 同源同门槛，但不做 MaskNumbers（仅供数值解析）。
//
// t144：这里必须用 **精确键**（skilltext.DescFor），不能用 DescForNear —— 后者在
// 该级缺键时会退到 ≤n 的最大级/最小级，令数值解析读到别的等级的原文。
func (s *SkillOverviewConfig) i18nRawDescFor(n int32) string {
	if s.ID <= 0 || !skilltext.TextDescEnabled() || !s.TextLevelLegal(n) {
		return ""
	}
	raw, ok := skilltext.DescFor(s.ID, n)
	if !ok {
		return ""
	}
	return raw
}

// nearWordingFor 返回「仅用于措辞判定」的近等级 I18n 原文（t154）。
//
// 与 i18nDescFor 的差别只有一处：**不要求当级是合法等级**。它绝不进入数值通道
// （ActiveDescFor / ActiveDescForParse / RateTable 都没有它的分支），只有 DescribesHeal
// 这类「这句文案是否在讲回血」的布尔判定会用它。
func (s *SkillOverviewConfig) nearWordingFor(n int32) string {
	if s == nil || s.ID <= 0 || !skilltext.TextDescEnabled() || n < 1 {
		return ""
	}
	raw, ok := skilltext.DescForNear(s.ID, n)
	if !ok {
		return ""
	}
	return raw
}

// ActiveJSONDescFor 只读配表 JSON 的 lvNDesc（不做 I18n 覆盖，专供冻结回归基线通道）。
func (s *SkillOverviewConfig) ActiveJSONDescFor(n int32) string {
	if s == nil {
		return ""
	}
	return s.jsonDescFor(n)
}

// jsonDescFor 是 t12/B3 的原始取值逻辑（只读配表 JSON 的 lvNDesc）。
func (s *SkillOverviewConfig) jsonDescFor(n int32) string {
	if len(s.ActiveDescs) == 0 {
		return ""
	}
	if v, ok := s.ActiveDescs[n]; ok && v != "" {
		return v
	}
	ks := make([]int, 0, len(s.ActiveDescs))
	for k := range s.ActiveDescs {
		ks = append(ks, int(k))
	}
	sort.Ints(ks)
	best := ""
	for _, k := range ks {
		if int32(k) <= n {
			best = s.ActiveDescs[int32(k)]
		}
	}
	if best == "" && len(ks) > 0 {
		best = s.ActiveDescs[int32(ks[0])]
	}
	return best
}

// i18nDescFor 是 t36/N1 的回落层：JSON 无文案时取 I18nData_Xls.lua 的原文。
//
// 只在 jsonDescFor 返回空时才调用，因此「JSON 有文案」的技能行为逐字不变；
// I18n 也取不到时返回空串，与回落前完全一致（绝不编造文案）。
func (s *SkillOverviewConfig) i18nDescFor(n int32) string {
	if s.ID <= 0 || !skilltext.TextDescEnabled() || !s.TextLevelLegal(n) {
		return ""
	}
	raw, ok := skilltext.DescForNear(s.ID, n)
	if !ok || raw == "" {
		return ""
	}
	return skilltext.MaskNumbers(raw)
}

// HasJSONDesc 报告该技能是否有配表 JSON 文案（任何等级）。仅供诊断与报告统计。
func (s *SkillOverviewConfig) HasJSONDesc() bool {
	return s != nil && len(s.ActiveDescs) > 0
}

func (m *ConfigManager) loadSkillSums(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	res := make(map[int32]*SkillSumConfig, estimateMapCapFromFileSize(fi.Size()))
	slab := newStructSlab[SkillSumConfig](fi.Size())
	var val json.RawMessage
	_, err = streamJSONTopObject(path, func(k string, dec *json.Decoder) error {
		id, parseErr := strconv.ParseInt(k, 10, 32)
		if parseErr != nil {
			return dec.Decode(&val)
		}
		cfg := slab.alloc()
		cfg.ID = int32(id)
		if err := streamJSONRowFields(dec, func(field string, dec *json.Decoder) error {
			if err := dec.Decode(&val); err != nil {
				return err
			}
			switch field {
			case "skillType":
				if err := decodeTolerantInt32(val, &cfg.SkillType); err != nil {
					return fmt.Errorf("skillsum %d %s: %w", cfg.ID, field, err)
				}
			case "boxType":
				if err := decodeTolerantInt32(val, &cfg.BoxType); err != nil {
					return fmt.Errorf("skillsum %d %s: %w", cfg.ID, field, err)
				}
			case "targetOnly":
				if err := decodeTolerantInt32(val, &cfg.TargetOnly); err != nil {
					return fmt.Errorf("skillsum %d %s: %w", cfg.ID, field, err)
				}
			case "targetAmount":
				if err := decodeTolerantInt32(val, &cfg.TargetAmount); err != nil {
					return fmt.Errorf("skillsum %d %s: %w", cfg.ID, field, err)
				}
			case "markType":
				if err := decodeTolerantInt32(val, &cfg.MarkType); err != nil {
					return fmt.Errorf("skillsum %d %s: %w", cfg.ID, field, err)
				}
			case "floorBranch":
				if err := decodeTolerantInt32(val, &cfg.FloorBranch); err != nil {
					return fmt.Errorf("skillsum %d %s: %w", cfg.ID, field, err)
				}
			case "stParam":
				if !isJSONNull(val) {
					cfg.STParam = append(json.RawMessage(nil), val...)
				}
			}
			return nil
		}); err != nil {
			return err
		}
		res[cfg.ID] = cfg
		return nil
	})
	if err != nil {
		return err
	}
	m.skillSums = res
	return nil
}

func (m *ConfigManager) loadSkillBranches(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	res := make(map[int32]*SkillBranchConfig, estimateMapCapFromFileSize(fi.Size()))
	slab := newStructSlab[SkillBranchConfig](fi.Size())
	var val json.RawMessage
	_, err = streamJSONTopObject(path, func(k string, dec *json.Decoder) error {
		id, parseErr := strconv.ParseInt(k, 10, 32)
		if parseErr != nil {
			return dec.Decode(&val)
		}
		cfg := slab.alloc()
		cfg.ID = int32(id)
		if err := streamJSONRowFields(dec, func(field string, dec *json.Decoder) error {
			if err := dec.Decode(&val); err != nil {
				return err
			}
			switch field {
			case "note":
				if !isJSONNull(val) && !isJSONEmptyObject(val) {
					if err := json.Unmarshal(val, &cfg.Note); err != nil {
						return fmt.Errorf("skillbranch %d note: %w", cfg.ID, err)
					}
				}
			case "Skills":
				if ids, ok := parseFastInt32Array(val); ok {
					cfg.Skills = ids
				} else if !isJSONNull(val) && !isJSONEmptyObject(val) {
					if err := json.Unmarshal(val, &cfg.Skills); err != nil {
						return fmt.Errorf("skillbranch %d Skills: %w", cfg.ID, err)
					}
				}
			case "SkillsSeg":
				if !isJSONNull(val) && !isJSONEmptyObject(val) {
					if err := json.Unmarshal(val, &cfg.SkillsSeg); err != nil {
						return fmt.Errorf("skillbranch %d SkillsSeg: %w", cfg.ID, err)
					}
				}
			case "Skinskills":
				if !isJSONNull(val) && !isJSONEmptyObject(val) {
					if err := json.Unmarshal(val, &cfg.SkinSkills); err != nil {
						return fmt.Errorf("skillbranch %d Skinskills: %w", cfg.ID, err)
					}
				}
			}
			return nil
		}); err != nil {
			return err
		}
		res[cfg.ID] = cfg
		return nil
	})
	if err != nil {
		return err
	}
	m.skillBranches = res
	return nil
}

// loadSkillShows 载入 SkillshowData_Xls（技能演出表）。
// 缺文件时静默跳过：本表只服务「大招视频诊断」，缺席不应阻断启动。
func (m *ConfigManager) loadSkillShows(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	res := make(map[int32]*SkillShowConfig, estimateMapCapFromFileSize(fi.Size()))
	slab := newStructSlab[SkillShowConfig](fi.Size())
	var val json.RawMessage
	_, err = streamJSONTopObject(path, func(k string, dec *json.Decoder) error {
		id, parseErr := strconv.ParseInt(k, 10, 32)
		if parseErr != nil {
			return dec.Decode(&val)
		}
		cfg := slab.alloc()
		cfg.ID = int32(id)
		if err := streamJSONRowFields(dec, func(field string, dec *json.Decoder) error {
			if err := dec.Decode(&val); err != nil {
				return err
			}
			switch field {
			case "aniName":
				if !isJSONNull(val) && !isJSONEmptyObject(val) {
					if err := json.Unmarshal(val, &cfg.AniName); err != nil {
						return fmt.Errorf("skillshow %d aniName: %w", cfg.ID, err)
					}
				}
			case "camAnimation":
				if err := decodeTolerantInt32(val, &cfg.CamAnimation); err != nil {
					return fmt.Errorf("skillshow %d %s: %w", cfg.ID, field, err)
				}
			case "skillVideo":
				if err := decodeTolerantInt32(val, &cfg.SkillVideo); err != nil {
					return fmt.Errorf("skillshow %d %s: %w", cfg.ID, field, err)
				}
			case "endEvt":
				if err := decodeTolerantInt32(val, &cfg.EndEvt); err != nil {
					return fmt.Errorf("skillshow %d %s: %w", cfg.ID, field, err)
				}
			case "appendEvt":
				if err := decodeTolerantInt32(val, &cfg.AppendEvt); err != nil {
					return fmt.Errorf("skillshow %d %s: %w", cfg.ID, field, err)
				}
			}
			return nil
		}); err != nil {
			return err
		}
		res[cfg.ID] = cfg
		return nil
	})
	if err != nil {
		return err
	}
	m.skillShows = res
	return nil
}

func (m *ConfigManager) GetSkillOverview(id int32) (*SkillOverviewConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.skills[id]
	return s, ok
}

func (m *ConfigManager) GetSkillSum(id int32) (*SkillSumConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.skillSums[id]
	return s, ok
}

// GetSkillShow 取技能演出行（SkillshowData_Xls）。
func (m *ConfigManager) GetSkillShow(id int32) (*SkillShowConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.skillShows[id]
	return s, ok
}

// SkillShowIDsForBranch 返回该 branch 的全部演出 show id（含皮肤覆盖）。
// 顺序：先把 Skills 按序加入，再按 Skinskills 出现顺序追加；
// 判定「是否有视频」时与客户端一致——皮肤覆盖是**替换**而非追加，
// 因此对有皮肤覆盖的条目只取覆盖分支。这里返回并集是为了诊断用，
// 真正判定视频走 SkillHasVideo。
func (m *ConfigManager) SkillShowIDsForBranch(branchID int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.skillShowIDsForBranchLocked(branchID)
}

func (m *ConfigManager) skillShowIDsForBranchLocked(branchID int32) []int32 {
	br, ok := m.skillBranches[branchID]
	if !ok || br == nil {
		return nil
	}
	out := make([]int32, 0, len(br.Skills)+4)
	out = append(out, br.Skills...)
	for _, sk := range br.SkinSkills {
		out = append(out, sk.Skills...)
	}
	return out
}

// SkillHasVideo 判定该技能链（overview -> level sum -> floorBranch -> shows）
// 是否有任何一条演出挂了 skillVideo>0。
//
// 用途（t30 A 项）：服务端无法让客户端播视频（部署版已裁剪分支），
// 但必须能诚实回答「这个技能本来有没有视频」——有视频却是骨骼动画，
// 就是客户端侧缺陷；没视频则是配表本来就如此，服务端无责。
func (m *ConfigManager) SkillHasVideo(overviewID, level int32) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	rs := m.resolveSkillLocked(overviewID, level)
	if rs == nil {
		return false
	}
	for _, showID := range m.skillShowIDsForBranchLocked(rs.BranchID) {
		if sc, ok := m.skillShows[showID]; ok && sc != nil && sc.SkillVideo > 0 {
			return true
		}
	}
	return false
}

// AllPassiveBuffStateIDs 返回全表出现过的被动 buff 状态 id（lvNPassive 列的并集，已去重升序）。
//
// 用途（t43 守护）：引擎把这些 id 挂成永久 buff（passive.go:attachPassivesForLocked），
// 再经 CombatFighter.buffStateBag 下发到 showbufflist / preparebslist。客户端
// UICombatSlateCtrl.lua:10 会对每条做 ItemshowData 查询，因此这批 id 是
// 「能否安全下发」这条链路上最大的输入集合，必须可被守护测试整体枚举。
func (m *ConfigManager) AllPassiveBuffStateIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.passiveBuffStateIDsSorted)
	}
	return buildSortedPassiveBuffStateIDs(m.skills)
}
func (m *ConfigManager) GetSkillBranch(id int32) (*SkillBranchConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.skillBranches[id]
	return b, ok
}

// ResolveSkill 把 Skilloverview ID + 等级解析为战斗可用技能
func (m *ConfigManager) ResolveSkill(overviewID int32, level int32) *ResolvedSkill {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.resolveSkillLocked(overviewID, level)
}

func (m *ConfigManager) resolveSkillLocked(overviewID int32, level int32) *ResolvedSkill {
	ov, ok := m.skills[overviewID]
	if !ok || ov == nil {
		return nil
	}
	if level <= 0 {
		level = 1
	}
	rs := &ResolvedSkill{
		OverviewID: overviewID,
		SkillLevel: level,
		Note:       ov.Note,
		SkillPos:   ov.SkillPos,
		AutoOrder:  ov.AutoOrder,
		IsCharge:   ov.IsCharge == 1,
		IsPassive:  ov.IsPassive == 1,
		Cooldown:   ov.CD(level),
		InitCD:     ov.InitCD,
		EvolSkill:  ov.EvolSkill,
		InheritLv:  ov.InheritLv,
		InheritCD:  ov.InheritCD,
		CPGain:     ov.CPGain,
		Cost:       ov.Cost,
		Passives:   ov.Passive(level),
	}
	for _, sumID := range ov.Level(level) {
		sum, ok := m.skillSums[sumID]
		if !ok || sum == nil {
			continue
		}
		branch := ResolvedSkillBranch{
			SumID:        sumID,
			TargetAmount: sum.TargetAmount,
			TargetOnly:   sum.TargetOnly,
			SkillType:    sum.SkillType,
			BoxType:      sum.BoxType,
			BranchID:     sum.FloorBranch,
			FormSkillIDs: sum.FormSkillIDs(),
			SummonSpecs:  sum.SummonSpecs(),
			HealRatio:    0,
		}
		branch.ChaseRandom, branch.ReviveHP, _ = sum.ChaseSpec()
		branch.HealRatio, branch.HasHealRatio = sum.HealRatio()
		if br, ok := m.skillBranches[sum.FloorBranch]; ok && br != nil {
			if len(br.SkillsSeg) > 0 {
				branch.Rates = make([]float64, len(br.SkillsSeg))
				copy(branch.Rates, br.SkillsSeg)
				for _, r := range br.SkillsSeg {
					branch.SegSumRaw += r
				}
			}
			// PreloadSkillSubtable pool + user-authorized calibration 2026-11-28:
			// 15007881 lists [11007881 (primary AoE), 11007884 (50% weakened chase)]; keep primary rs.Rates
			// to 11007881's 4 segs ([0.2, 0.2, 0.3, 0.3]) while retaining 11007884 in rs.SumBranches.
			if overviewID != 15007881 || len(rs.SumBranches) == 0 {
				rs.Rates = append(rs.Rates, br.SkillsSeg...)
			}
		}
		rs.SumBranches = append(rs.SumBranches, branch)
		if rs.SumID == 0 {
			rs.SumID = branch.SumID
			rs.TargetAmount = branch.TargetAmount
			rs.TargetOnly = branch.TargetOnly
			rs.SkillType = branch.SkillType
			rs.BoxType = branch.BoxType
			rs.BranchID = branch.BranchID
			rs.FormSkillIDs = branch.FormSkillIDs
			rs.SummonSpecs = branch.SummonSpecs
			rs.ChaseRandom = branch.ChaseRandom
			rs.ReviveHP = branch.ReviveHP
			rs.HealRatio = branch.HealRatio
			rs.HasHealRatio = branch.HasHealRatio
		}
	}

	// t12/B3：治疗 = 己方池 + 文案声称回血。boxType（1=敌方，2/3/4=己方）只决定
	// 目标池，绝不能单独当成治疗（A4 BUG-02：668 行 boxType!=1 里大量是纯增益/拉条）。
	rs.Heals = rs.BoxType != 1 && ov.DescribesHeal(level)

	// t3：SkillsSeg 只作「段百分比切分」保留在 Rates（客户端 HitListener 按本地
	// SkillbranchData.SkillsSeg 把 FinalValue 切成跳字，见 CombatMainController.lua:693-749
	// 与 CombatActorBase.lua:1024-1090），**不再**用 ΣSkillsSeg 当总倍率。
	//
	// 旧病灶（docs/AUDIT_2026-10-29.md §3.4）：6583 行 SkillsSeg 里 5922 行恰好求和 1.0、
	// 639 行为空（被兜底成 1.0），于是 99.6% 的技能总倍率都是 1.0 —— 普攻/战技/必杀伤害趋同。
	//
	// 新口径：总倍率 = 槽位基准倍率 × 等级增伤系数。
	//   - 槽位基准倍率：skillPos 1/2/3 -> 1.0/1.5/2.2（配表无倍率列，见 SlotBaseRateForPos）；
	//   - 等级增伤系数：1 + 累计「伤害量增加N%」（skillUpgradeDescription，配表真源）。
	// 多 Skillsum 的等级（如克拉肯 15017602 Lv1 = 两个 sum）会叠加两套 SkillsSeg 段落，
	// 保持 Rates 原样（26 段），段百分比合计仍是配表原值。
	rs.SegSumRaw = 0
	for _, r := range rs.Rates {
		rs.SegSumRaw += r
	}
	if len(rs.Rates) == 0 {
		// 配表 SkillsSeg 为空（639 行，如「群体强化」「群体回血」）：单段兜底 100%。
		rs.Rates = []float64{1.0}
	}
	// t36/N4：恢复量/护盾量成长独立取值，绝不进 DamageBonus。
	rs.HealBonus = ov.HealBonus(level)
	rs.ShieldBonus = ov.ShieldBonus(level)
	rs.SlotBaseRate = SlotBaseRateForPos(rs.SkillPos)
	rs.UpgradeBonus = ov.DamageBonus(level)
	rs.UpgradeFactor = 1.0 + rs.UpgradeBonus
	rs.TotalRate = rs.SlotBaseRate * rs.UpgradeFactor

	// t34/B14b：文案倍率接管（用户裁定「技能数值以文本为主」，策略 B+D）。
	// 命中时 TotalRate 被**整体替换**为「当前等级文案值 / 100」——文案值本身已含等级
	// 成长（例 15000201 Lv1 116.6% → Lv8 151.6%，而配表升级描述为空），所以绝不能再乘
	// SlotBaseRate 或 UpgradeFactor（双算）；未命中则保持上面的现值并记录 fail-open 原因。
	m.applyTextDamageRateLocked(rs)

	// t179：主目标 / 主目标外逐目标倍率（与上面的单值通道正交，见字段注释）。
	// 必须在 applyTextDamageRate 之后：本通道不读取、也不修改 TotalRate，
	// 两者同时命中同一技能时以「单值通道决定总倍率、本通道决定分流」为准。
	m.applySplitDamageRateLocked(rs)

	// t141：敌人/BOSS 主伤害（玩家批次之外的第二条通道，见 applyEnemyPrimaryRate）。
	m.applyEnemyPrimaryRateLocked(rs)

	// t6：特殊伤害机制标签解析（生命值/速度/防御力转伤害）
	desc := ov.ActiveDescFor(level)
	if desc == "" {
		desc = ov.ActiveDescFor(1)
	}
	rs.ScaleByMaxHP = strings.Contains(desc, "根据自身最大生命值") && strings.Contains(desc, "提高伤害")
	rs.ScaleBySpeed = strings.Contains(desc, "根据自身速度") && !strings.Contains(desc, "差值") && strings.Contains(desc, "提高伤害")
	rs.ScaleByDef = (strings.Contains(desc, "根据自身防御力") || strings.Contains(desc, "根据自身的防御力")) && strings.Contains(desc, "提高伤害")

	// t115：JSON 提示词标签之外，再取一次**原文**严谨识别结论（只读、带缓存，见
	// skilltext/stat_scale.go 的 StatScaleFor）。两者是「互补」关系：标签为真时沿用 t61
	// 口径；标签为假而原文门为真时，由 combat/stat_scale.go 按激活名单决定是否接管。
	rs.TextMixedSelfHP = skilltext.StatScaleFor(overviewID, level).SelfHPMixedText
	return rs
}

// ---------------------------------------------------------------------------
// t34/B14b：文本驱动的技能倍率（用户裁定「数值以文本为主」，策略 B+D）
//
// 依据：docs/analysis/skill_implementation_audit_20261108/TEXT_NUMERIC_PLAN.md（规则 R1–R10）
// 与 B14a/TEXT_VALUE_CROSSCHECK.md（全量差异表）、B14a/text_value_crosscheck.csv。
// 本批（B + D）范围刻意最小：
//   - 只接 skillPos==1（用户选的分槽灰度第一槽）；
//   - 只接玩家战姬家族（敌方、航点、活动变体一律不改）；
//   - 只接「首句恰好一个『造成 N% 攻击力』」的文案（skilltext.PrimaryDamagePercent，
//     与 B14a 差异表逐条同口径）；多值/混合/强化/主目标外/缺级/范围外一律 fail-open。
// 未做的（等证据，不得顺手扩）：S2/S3 接入、能量强化倍率、cost/CP、lvNDesc2。
// ---------------------------------------------------------------------------

const maxSkillRateFailOpenLogs = 4096

var (
	textRateLogMu  sync.Mutex
	textRateLogged = map[string]struct{}{}

	// t179：主/附目标分流的 fail-open 日志去重（与上面同一把锁，见 logSplitRateFailOpen）。
	splitRateLogged = map[string]struct{}{}
)

// skillFamily 返回技能概述 id 的「家族」编号（id/100）。
//
// 为什么需要家族而不是精确 id：ArmorgirlData.skillInfo 只列基础三技能，
// 专武/觉醒/活动变体（例 15000211 猎犬蕾拉）不在任何 skillInfo 里，但它们与基础技能
// 同家族（15000201/02/03 同属 150002）。B14a 用「精确 id ∈ skillInfo」判归属，
// 把 15000211 误判成 other（t34 任务书明确要求不得误排除）；家族口径把它纠正为玩家侧。
// 家族号是配表命名规则（150 + AG 编号 + 槽/形态位），B14a/CSV 全量核对无一例冲突。
func skillFamily(overviewID int32) int32 { return overviewID / 100 }

// invalidateSkillClassificationCachesLocked 清理依赖 ArmorgirlData / EnemyData 的派生集合。
// 调用方必须已经持有 m.mu 写锁，锁顺序固定为 m.mu -> m.skillClassMu。
func (m *ConfigManager) invalidateSkillClassificationCachesLocked() {
	if m == nil {
		return
	}
	m.skillClassMu.Lock()
	m.skillClassBuilt = false
	m.playerFamilySet = nil
	m.enemySkillSet = nil
	m.enemyOnlySet = nil
	m.skillClassMu.Unlock()
}

// ensureSkillClassificationCachesLocked 按 ConfigManager 实例懒构建玩家技能家族、
// 敌方技能并集与敌方专属技能差集，避免包级单槽缓存在多实例并发时反复抖动并滞留 GC 引用。
// 调用方必须已经持有 m.mu 读锁，锁顺序固定为 m.mu -> m.skillClassMu。
func (m *ConfigManager) ensureSkillClassificationCachesLocked() (playerFamilies, enemyIDs, enemyOnly map[int32]struct{}) {
	m.skillClassMu.RLock()
	if m.skillClassBuilt {
		pf, en, ex := m.playerFamilySet, m.enemySkillSet, m.enemyOnlySet
		m.skillClassMu.RUnlock()
		return pf, en, ex
	}
	m.skillClassMu.RUnlock()

	m.skillClassMu.Lock()
	defer m.skillClassMu.Unlock()
	if m.skillClassBuilt {
		return m.playerFamilySet, m.enemySkillSet, m.enemyOnlySet
	}

	playerFamilies = make(map[int32]struct{}, 512)
	playerIDs := make(map[int32]struct{}, 1024)
	enemyIDs = make(map[int32]struct{}, 1024)

	for _, ag := range m.armorGirls {
		if ag == nil {
			continue
		}
		for _, sk := range ag.SkillInfo {
			if sk > 0 {
				playerFamilies[skillFamily(sk)] = struct{}{}
				playerIDs[sk] = struct{}{}
			}
		}
	}
	for _, en := range m.enemies {
		if en == nil {
			continue
		}
		for _, sk := range en.AdmissionSkill {
			if sk > 0 {
				enemyIDs[sk] = struct{}{}
			}
		}
	}

	enemyOnly = make(map[int32]struct{}, len(enemyIDs))
	for id := range enemyIDs {
		if _, isPlayer := playerIDs[id]; !isPlayer {
			enemyOnly[id] = struct{}{}
		}
	}

	m.playerFamilySet = playerFamilies
	m.enemySkillSet = enemyIDs
	m.enemyOnlySet = enemyOnly
	m.skillClassBuilt = true
	return playerFamilies, enemyIDs, enemyOnly
}

// playerSkillFamiliesLocked 返回全部玩家战姬技能家族（按 ConfigManager 实例缓存）。
// 调用方必须已经持有 m.mu 读锁，锁顺序固定为 m.mu -> m.skillClassMu。
func (m *ConfigManager) playerSkillFamiliesLocked() map[int32]struct{} {
	playerFamilies, _, _ := m.ensureSkillClassificationCachesLocked()
	return playerFamilies
}

// IsPlayerSkillOverview 判断技能概述 id 是否属于玩家战姬（家族口径，见 skillFamily）。
//
// 无法归属时返回 false（调用方 fail-open 保持现值并记录 owner_not_player）。
func (m *ConfigManager) IsPlayerSkillOverview(overviewID int32) bool {
	if m == nil || overviewID <= 0 {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.isPlayerSkillOverviewLocked(overviewID)
}

func (m *ConfigManager) isPlayerSkillOverviewLocked(overviewID int32) bool {
	if m == nil || overviewID <= 0 {
		return false
	}
	_, ok := m.playerSkillFamiliesLocked()[skillFamily(overviewID)]
	return ok
}

func (m *ConfigManager) enemySkillSets() (enemy map[int32]struct{}, exclusive map[int32]struct{}) {
	if m == nil {
		return nil, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.enemySkillSetsLocked()
}

// enemySkillSetsLocked 返回「敌方技能并集」与「敌方专属技能差集」（按 ConfigManager 实例缓存）。
//
// t20/P1-2：为什么不直接用计划里的「93 个重叠家族黑名单」——家族级黑名单会误杀合法
// 玩家技能。决定性反例：15004101 是玩家战姬「爆破金雉菲比」(AG 10000041) 的 skillInfo
// 首槽，同时被 BOSS 变体 20700041「AGBOSS-爆破金雉」按 admissionSkill 借用；按家族或
// 「id ∈ EnemyData」一刀切都会把菲比的合法普攻也打回原生倍率。
//
// 因此判定改成「集合差」：先取敌方全部 admissionSkill 的并集，再减去玩家 skillInfo 的
// 并集，剩下的才是**确凿的敌方专属**。共享 id 因为在玩家侧出现过而被自然保留。
// 实测：敌方 603 个 id 中 601 个为敌方专属，2 个为共享（15004101、15500023）。
// 调用方必须已经持有 m.mu 读锁，锁顺序固定为 m.mu -> m.skillClassMu。
func (m *ConfigManager) enemySkillSetsLocked() (enemy map[int32]struct{}, exclusive map[int32]struct{}) {
	_, enemyIDs, enemyOnly := m.ensureSkillClassificationCachesLocked()
	return enemyIDs, enemyOnly
}

// IsEnemyExclusiveSkill 判断技能概述 id 是否为「确凿的敌方专属技能」
// （出现在某条 EnemyData.admissionSkill，且不出现在任何 ArmorgirlData.skillInfo）。
//
// 共享 id（玩家与敌方都用）返回 false —— 它们按玩家侧处理，见 enemySkillSets 注释。
func (m *ConfigManager) IsEnemyExclusiveSkill(overviewID int32) bool {
	if m == nil || overviewID <= 0 {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.isEnemyExclusiveSkillLocked(overviewID)
}

func (m *ConfigManager) isEnemyExclusiveSkillLocked(overviewID int32) bool {
	if m == nil || overviewID <= 0 {
		return false
	}
	_, exclusive := m.enemySkillSetsLocked()
	_, found := exclusive[overviewID]
	return found
}

// EnemySkillSetSizes 返回（敌方技能并集大小, 敌方专属大小）。仅供统计与守护测试。
func (m *ConfigManager) EnemySkillSetSizes() (int, int) {
	if m == nil {
		return 0, 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, x := m.enemySkillSetsLocked()
	return len(e), len(x)
}

// AllSkillOverviewIDs 返回配表里全部技能概述 id（升序）。用于统计/守护测试。
func (m *ConfigManager) AllSkillOverviewIDs() []int32 {
	m.mu.RLock()
	if m.sortedStaticCachesReady {
		out := cloneSlice(m.skillOverviewIDsSorted)
		m.mu.RUnlock()
		return out
	}
	ids := make([]int32, 0, len(m.skills))
	for id := range m.skills {
		ids = append(ids, id)
	}
	m.mu.RUnlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// NormalizeSkillName 归一化技能名以便**精确**比较（t50）。
//
// 配表 skillName 含换行与多余空白（如「绝技\n「岚影湖光」」），客户端显示时忽略它们；
// 原文引号里写的是紧凑名（「光线裂解」）。归一化只去空白/换行，不做任何模糊匹配、
// 不做前缀或包含匹配 —— 名字必须完全一致才算同一技能，避免「崩山打」误配别的行。
func NormalizeSkillName(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case ' ', '\t', '\n', '\r', '\u3000':
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// SkillIDsByExactName 按归一化后的技能名反查全部 overview id（升序，t50）。
//
// 用途仅限「原文引号里的技能名」定位候选族：同名技能在不同版本/世界里有多行
// （如「光线裂解」= 15002301/15002381），因此调用方**必须**再用持有者自己的技能表
// 收窄（combat.t50OwnSkillByNameLocked），绝不拿本函数的第一个 id 硬改冷却。
func (m *ConfigManager) SkillIDsByExactName(name string) []int32 {
	want := NormalizeSkillName(name)
	if m == nil || want == "" {
		return nil
	}
	m.mu.RLock()
	if m.sortedStaticCachesReady {
		out := cloneSlice(m.skillIDsByExactName[want])
		m.mu.RUnlock()
		return out
	}
	ids := make([]int32, 0, 4)
	for id, ov := range m.skills {
		if ov != nil && NormalizeSkillName(ov.SkillName) == want {
			ids = append(ids, id)
		}
	}
	m.mu.RUnlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// TextRateNoteDisabledByEnv 是 AGF_TEXT_DAMAGE 关闭时写入 TextRateNote 的原因码
// （字符串与 INHERITANCE_NEXT_PLAN.md §1.1 一致）。
const TextRateNoteDisabledByEnv = "disabled_by_env"

func (m *ConfigManager) applyTextDamageRateLocked(rs *ResolvedSkill) {
	if rs == nil || m == nil {
		return
	}
	// t14/P1-1：运行期回滚开关。AGF_TEXT_DAMAGE=0/false/off... 时**整批**回退原生
	// SlotBaseRate*UpgradeFactor：TextRateApplied 保持 false => combat.SkillDamageMultiplier
	// 自动走原生分支，无需改代码、无需删 skilltext/rates.go。
	// 每次调用现读环境（不是启动快照）；闸门置于最前，关闭时连灰度判定都跳过。
	if !skilltext.TextDamageEnabled() {
		rs.TextRateNote = TextRateNoteDisabledByEnv
		return
	}
	// t36/N5：灰度范围由「仅 pos1」扩到「pos1..pos3」的非被动技能。
	//
	// 依据：B14a 差异表逐级复核（docs/analysis/skill_numeric_20261109/REPORT.md §2.3）
	// 显示 pos2 的可判等级行有 212 个、pos3 有 491 个，文案倍率与自造槽位倍率的
	// 偏差分别为 −24.5% / −41.6%（中位 −23.7% / −44.6%）：不是「必杀技就该更强」，
	// 而是分布问题 —— 文案 pos3 倍率从 1.0 到 2.7 不等，单一常数 2.2 无法覆盖。
	//
	// 仍然**不接**的范围（保持 SlotBaseRate*UpgradeFactor 现值）：
	//   - 被动（IsPassive）：不进主动伤害循环，接了只会污染被动条目的诊断字段；
	//   - skillPos 0/4/5：0 是配表异常行（3 条），4/5 全是被动技。
	// 敌方家族与敌方专属仍由下面两道闸门拦下（策略 D：仅玩家）。
	if rs.IsPassive || rs.SkillPos < 1 || rs.SkillPos > 3 {
		rs.TextRateNote = "slot_out_of_batch"
		return
	}
	if !m.isPlayerSkillOverviewLocked(rs.OverviewID) {
		rs.TextRateNote = "owner_not_player"
		return
	}
	// t20/P1-2：阵营加固。家族口径会把「敌方 Boss 变体的专属技能」也算成玩家家族
	// （同一 150xxx 命名段），这里追加「确凿敌方专属」闸门拦下。
	// 判据是配表集合并集差，不是人工 id 黑名单；玩家与敌方共用的 id 不在其中。
	if m.isEnemyExclusiveSkillLocked(rs.OverviewID) {
		rs.TextRateNote = "owner_enemy_exclusive"
		return
	}
	pct, reason := skilltext.DefaultTable().Lookup(rs.OverviewID, rs.SkillLevel)
	if reason != "" {
		rs.TextRateNote = reason
		logTextRateFailOpen(rs.OverviewID, rs.SkillLevel, reason)
		return
	}
	rs.TextRateApplied = true
	rs.TextRatePct = pct
	rs.TotalRate = pct / 100.0
}

// SplitRateNoteDisabledByEnv 是 AGF_SPLIT_MAIN 关闭时写入 TextRateSplitNote 的原因码。
const SplitRateNoteDisabledByEnv = skilltext.SplitReasonDisabled

func (m *ConfigManager) applySplitDamageRateLocked(rs *ResolvedSkill) {
	if rs == nil || m == nil {
		return
	}
	// 运行期一键回滚：AGF_SPLIT_MAIN=0 ⇒ 整批回到「全体同倍率」。
	if !skilltext.SplitDamageEnabled() {
		rs.TextRateSplitNote = SplitRateNoteDisabledByEnv
		return
	}
	// G1：只要「全体敌方目标」池的技能。
	if rs.TargetAmount != -1 || rs.BoxType != 1 || rs.TargetOnly != 1 {
		rs.TextRateSplitNote = "split_gate_pool"
		return
	}
	// G7：与单值文本通道相同的灰度边界（玩家 AG / 主动 / skillPos 1..3）。
	if rs.IsPassive || rs.SkillPos < 1 || rs.SkillPos > 3 {
		rs.TextRateSplitNote = "split_gate_slot"
		return
	}
	if !m.isPlayerSkillOverviewLocked(rs.OverviewID) {
		rs.TextRateSplitNote = "split_gate_owner"
		return
	}
	if m.isEnemyExclusiveSkillLocked(rs.OverviewID) {
		rs.TextRateSplitNote = "split_gate_enemy_exclusive"
		return
	}
	parsed := skilltext.SplitDamagePercents(rs.OverviewID, rs.SkillLevel)
	if parsed.Reason != "" {
		rs.TextRateSplitNote = parsed.Reason
		logSplitRateFailOpen(rs.OverviewID, rs.SkillLevel, parsed.Reason)
		return
	}
	rs.TextRateSplit = true
	rs.TextRateMainPct = parsed.Main
	rs.TextRateOutPct = parsed.Out
	rs.TextRateSplitNote = ""
}

func recordSkillRateFailOpenLog(logged map[string]struct{}, key string) bool {
	textRateLogMu.Lock()
	defer textRateLogMu.Unlock()
	if _, ok := logged[key]; ok {
		return false
	}
	if len(logged) >= maxSkillRateFailOpenLogs {
		return false
	}
	logged[key] = struct{}{}
	return true
}

// logSplitRateFailOpen 每个 (技能, 等级, 原因) 只打一次日志，避免战斗循环刷屏（有上限守卫）。
func logSplitRateFailOpen(overviewID, level int32, reason string) {
	key := skilltext.TextKey{Kind: "Skilloverview", ID: overviewID, Level: level}.String() + "/" + reason
	if !recordSkillRateFailOpenLog(splitRateLogged, key) {
		return
	}
	log.Printf("[SkillText] 主/附目标分流 fail-open（保持现有倍率）: %s", key)
}

// logTextRateFailOpen 每个 (技能, 等级, 原因) 只打一次日志，避免战斗循环刷屏（有上限守卫）。
func logTextRateFailOpen(overviewID, level int32, reason string) {
	key := skilltext.TextKey{Kind: "Skilloverview", ID: overviewID, Level: level}.String() + "/" + reason
	if !recordSkillRateFailOpenLog(textRateLogged, key) {
		return
	}
	log.Printf("[SkillText] 文案倍率 fail-open（保持现有倍率）: %s", key)
}

// ---------------------------------------------------------------------------

// OverviewIDForSkillSum 反查某个 Skillsum id 的**唯一**属主 Skilloverview id。
//
// 依据（t10）：配表里 Skillsum 与 Skilloverview 的成对关系只有一处 ——
// SkilloverviewData.levelN = [skillsumid]（ResolveSkill 与客户端 SetRoundSkillData
// 都按这一对下发 skillovid/skillsumid），所以「某个 sum 属于哪个 overview」是由
// levelN 直接定义的、不需要猜的映射。
//
// 唯一用途：stParam 形态列表误写 sum id 的 4 行（实测 9 个 id）。
//   - 11904602/11904604/11904605/11904606 → 15004693/15004695/15004696/15004697
//     （15004698「BOSS天刃修罗简单变身」、15004699「普通变身」，evolSkill 为空，
//     stParam=[[0,0,<sum id 列表>]]，按 overview 解析全部落空 ⇒ 变身原本完全无效）
//   - 15200403/15200404/15200407/15200408/15200411 → 无属主（两表皆无）⇒ 仍 fail-closed
//
// 多属主或查不到时返回 ok=false：宁可变身无效，也不猜一个归属。
func (m *ConfigManager) OverviewIDForSkillSum(sumID int32) (int32, bool) {
	if m == nil || sumID <= 0 {
		return 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	found := int32(0)
	hits := 0
	for ovID, ov := range m.skills {
		if ov == nil {
			continue
		}
		owned := false
		for _, levelSums := range ov.Levels {
			for _, s := range levelSums {
				if s == sumID {
					owned = true
					break
				}
			}
			if owned {
				break
			}
		}
		if owned {
			hits++
			if hits > 1 {
				return 0, false
			}
			found = ovID
		}
	}
	if hits == 1 {
		return found, true
	}
	return 0, false
}

// t55：stParam 四种形态的解析器（每种只认自己那一支，形态不符返回 nil/false）
// ---------------------------------------------------------------------------

// SummonSpec = skillType 6 的一条召唤指令（stParam 数组元素）。
//
//	SummonID : 被召唤单位的配表 id。t10 全量重扫：29 行 / 82 条规格 / 55 个唯一 id，
//	           45 个命中 EnemyData_Xls（召唤全部来自敌方侧）、0 个命中 ArmorgirlData、
//	           10 个三表皆无（客户端更新版漂移，服务端打日志跳过）。早先注释的「8 个」
//	           是抽样漏数；实际缺失 id = 20415033/20415034/20423033/20423034/
//	           20431033/20431034/20439033/20439034/20447033/20447034。
//	PosIndex : 落位（1..3），即目标阵营 map 的 key。
//	Replace  : 1 = 占位者被替换；0 = 只填空位，占用则跳过。
type SummonSpec struct {
	SummonID int32
	PosIndex int32
	Replace  int32
}

// FormSkillIDs 解析 skillType 2/3 的形态技能列表。
//
// 配表逐字：
//
//	11001630 「AG03_绿蜘蛛人形状态_进入机甲状态」
//	  stParam = [[0, 0, 15001604, 15001605, 15001606]]
//	11902104 「夜之魔女变身」
//	  stParam = [[0, 0, 15902201, 15902202, 15902203, 15902210]]
//
// 前两位是占位（恒 0,0），第三位起才是 Skilloverview id（不是 Skillsum id）。
// 与客户端 ChangeFormSkill(~317-413) 的 evolSkill 链同构：变形 = 换 skilllist。
func (s *SkillSumConfig) FormSkillIDs() []int32 {
	if s == nil || len(s.STParam) == 0 {
		return nil
	}
	var nested [][]json.RawMessage
	if json.Unmarshal(s.STParam, &nested) == nil && len(nested) > 0 {
		row := nested[0]
		out := make([]int32, 0, len(row))
		for i, cell := range row {
			if i < 2 {
				continue // 占位 0,0
			}
			var id int32
			if json.Unmarshal(cell, &id) == nil && id > 0 {
				out = append(out, id)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	var flat []int32
	if json.Unmarshal(s.STParam, &flat) == nil && len(flat) > 2 {
		return append([]int32(nil), flat[2:]...)
	}
	return nil
}

// SummonSpecs 解析 skillType 6 的召唤指令表。
//
// 配表逐字：
//
//	11980231 「新讨伐章鱼atk4（3技能）1层」
//	  stParam = [{"SummonID":20415034,"PosIndex":2,"Replace":0},
//	             {"SummonID":20415033,"PosIndex":3,"Replace":0}]
func (s *SkillSumConfig) SummonSpecs() []SummonSpec {
	if s == nil || len(s.STParam) == 0 {
		return nil
	}
	var rows []map[string]json.RawMessage
	if json.Unmarshal(s.STParam, &rows) != nil {
		return nil
	}
	out := make([]SummonSpec, 0, len(rows))
	for _, row := range rows {
		var sp SummonSpec
		var id, pos, replace int32
		if json.Unmarshal(row["SummonID"], &id) == nil {
			sp.SummonID = id
		}
		if json.Unmarshal(row["PosIndex"], &pos) == nil {
			sp.PosIndex = pos
		}
		if json.Unmarshal(row["Replace"], &replace) == nil {
			sp.Replace = replace
		}
		if sp.SummonID <= 0 {
			continue
		}
		if sp.PosIndex <= 0 {
			sp.PosIndex = 1
		}
		out = append(out, sp)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ChaseSpec 解析 skillType 4（boss 追击）的 {"Random":N,"ReviveHP":ratio}。
//
// 配表逐字（48/48 全量同形）：
//
//	11007093 「活动boss黑骑士3技能」 stParam = {"Random":2,"ReviveHP":1}
//
// Random 实测取值 1..4；ReviveHP 是回血比例（0.1..1，个别行写成整数 1）。
// 返回的 ok=false 表示该技能不是追击族（stParam 形态不符）。
func (s *SkillSumConfig) ChaseSpec() (random int32, reviveHP float64, ok bool) {
	if s == nil || len(s.STParam) == 0 {
		return 0, 0, false
	}
	var row map[string]json.RawMessage
	if json.Unmarshal(s.STParam, &row) != nil || row == nil {
		return 0, 0, false
	}
	rawRandom, hasRandom := row["Random"]
	if !hasRandom {
		return 0, 0, false
	}
	if json.Unmarshal(rawRandom, &random) != nil || random <= 0 {
		return 0, 0, false
	}
	if rawHP, hasHP := row["ReviveHP"]; hasHP {
		if v, yes := parseSTFloat(rawHP); yes {
			reviveHP = v
		}
	}
	return random, reviveHP, true
}

// HealRatio 解析 skillType 5（比例回血）的字符串系数。
//
// 配表逐字：
//
//	11010130 「光之atk3」   stParam = "1"
//	11012420 「阿莎蕾娅2技能」 stParam = "0.3"
//
// 7 行全量抽样：只有字符串与数字两种写法，语义 = 以目标 MaxHP 为基数的回血比例。
func (s *SkillSumConfig) HealRatio() (float64, bool) {
	if s == nil || len(s.STParam) == 0 {
		return 0, false
	}
	return parseSTFloat(s.STParam)
}

// parseSTFloat 容忍 number / 数字字符串两种写法（stParam 里两种都出现过）。
func parseSTFloat(raw json.RawMessage) (float64, bool) {
	var f float64
	if json.Unmarshal(raw, &f) == nil {
		return f, true
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		if v, err := strconv.ParseFloat(strings.TrimSpace(str), 64); err == nil {
			return v, true
		}
	}
	return 0, false
}

func NormalizeParseText(s string) string {
	if s == "" {
		return s
	}
	if !strings.ContainsAny(s, " \t\u00a0\u3000\u2009\u200b\u2007\u2002\u2003") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case ' ', '\t', '\u00a0', '\u3000', '\u2009', '\u200b', '\u2007', '\u2002', '\u2003':
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
