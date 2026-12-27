package combat

import (
	"fmt"
	"server/config"
	"server/model"
	"server/pb"
	"sync"
	"sync/atomic"
	"time"
)

func init() {
	// Alphabetically runs after all skillall_*/skills_* init() registrations.
	snapshotDefaultSkillAllPartitions()
}

type UnitSide string

// SideEnemy is the official hostile faction id (always "0_-1").
const SideEnemy UnitSide = "0_-1"

// SidePlayerFor builds the player faction id for a concrete uid.
//
// Client rule (client_dump/lua/Data/GameInfoDataManager.lua:266):
//
//	newID = tostring(plantform) .. '_' .. tostring(userid)
//
// -- Prefix: why "bilibili" and NOT "dev" -------------------------------
//
// plantform does default to "dev" (GameInfoDataManager.lua:29), but that
// default is always overwritten on this project's real client:
//
//	SDKInterface.lua:7 (MODULE TOP LEVEL, runs unconditionally on load):
//	    SDKInterface.Type = SDK.SDKInterface_LuaCall.Instance:GetSDKType()
//	SDKInterface.InitSDK (SDKInterface.lua:37-58):
//	    if Type == BILIBILI(1)/CPS(3)/YYX(4) -> SetPlatform(PLATFORM.BILIBILI)
//	GameInfoDataManager.SetPlatform (GameInfoDataManager.lua:97) -> plantform = "bilibili"
//
// The 5556 handset runs the Bilibili build, so the native GetSDKType() returns
// 1 and plantform becomes "bilibili".
//
// DO NOT re-introduce a DebugMode argument here. Common/LuaServerConfig.lua:11
// sets Define.AppConst.DebugMode = true, and InitSDK guards its *re-read* of
// GetSDKType() with "if not Define.AppConst.DebugMode" -- that guard is
// irrelevant because the module-level assignment at SDKInterface.lua:7 already
// ran. That mistaken inference once produced the "dev" prefix; it was refuted
// by live traffic showing platform = "bilibili".
//
// The only other plantform writer is the RTA branch inside GetNewID itself
// (OSType()=='win' and maptype==EnumBattle.Rta), unreachable for
// prologue/PVE.
//
// -- Suffix: why it must be our uid --------------------------------------
//
// userid is set from the server-issued msg.uid
// (DataManager.OnLoginCallBack -> SetUserId, DataManager.lua:735, and again
// in OnCreateCallBack at :779), so the suffix MUST be the uid this server
// hands out (storage.CreatePlayer: atomic.AddInt32(&nextUID,1)-1, starting at
// 100001). The previous hard-coded "dev_10001" was missing a digit.
//
// -- Where this string matters -------------------------------------------
//
// Inside combat the client does NOT compare against GetNewID(): it adopts the
// server value as its own baseline --
//
//	MapStateControl.StartCombat (MapStateControl.lua:198-205):
//	    CombatDataManager.SetTwoSideID(_msg.side)   -- sideAID = our Push.side
//	CombatDataManager.lua:149:
//	    waitround.currentside = (currentroundactor.side == sideAID)
//	CombatDataManager.lua:157:
//	    boolcurrentside = currentside or (... == GetNewID())  -- short-circuit
//
// So the in-combat SB path is self-consistent for ANY prefix (this is why the
// prologue tolerated the old wrong value). The prefix matters for the
// non-combat consumers of GetNewID(), which compare it strictly:
//
//	MapRoleControl.lua:253 / :1128   _mySide (map AG mounting)
//	MapRole.lua:295                  battle-data ownership
//	MapHelper.lua:517                role list selection
//	UICombatCtrl.lua:1138 / :1242    GetSideAID() == GetNewID()
//
// Matching the real client prefix keeps those paths consistent too.
func SidePlayerFor(uid int32) UnitSide {
	return UnitSide(fmt.Sprintf("bilibili_%d", uid))
}

// UltimateSkillPos 是 SkilloverviewData_Xls.skillPos 里「必杀/大招槽」的取值。
// 实测 1364 行 skillPos 分布 {0:3, 1:292, 2:503, 3:467, 4:96, 5:3}：1 = 普攻、2 = 战技、
// 3 = 必杀（妮欧 15000103 就是 skillPos=3），4/5 只在 boss 多技能上出现。
// 注意与 CONST.ROUNDSTAGE.SPSKILL(=5) 区分：前者是**配表槽位**，后者是**协议 stageparam**。
const UltimateSkillPos int32 = 3

// CombatSkill 由配表解析而来（Skilloverview -> Skillsum -> Skillbranch）
type CombatSkill struct {
	OverviewID   int32
	SkillPos     int32
	Name         string
	SkillLevel   int32 // 配表技能等级(1~6)，客户端据此取 lvNCD
	AutoOrder    int32 // AI 优先级，越小越优先
	IsCharge     bool  // 蓄力技
	IsPassive    bool  // 被动，不主动释放
	TargetAmount int32 // -1 = 全体
	TargetOnly   int32
	BoxType      int32 // 1 = 打敌方
	// Rates = 配表 SkillbranchData.SkillsSeg 的段百分比（客户端按本地同一张表把
	// FinalValue 切成跳字，见 CombatActorBase.lua:1024-1090）。t3 起它**只是切分比**，
	// 不再是技能总倍率。
	Rates []float64
	// TotalRate = 技能总倍率 = SlotBaseRate * UpgradeFactor（t3 口径；旧口径是 ΣRates）。
	// 单段消费方（如 special_skills.go bossChaseLocked）读它。
	TotalRate float64
	// ---- t3：技能伤害倍率（docs/AUDIT_2026-10-29.md §3.4） ----
	// SlotBaseRate = 槽位基准倍率（skillPos 1/2/3 -> 1.0/1.5/2.2；被动/未知槽 1.0），
	//                 由 config.SlotBaseRateForPos 标定。
	// UpgradeFactor = 等级增伤系数（1 + 累计「伤害量增加N%」，配表 skillUpgradeDescription）。
	// SegSumRaw = 配表 SkillsSeg 原始求和（诊断用；0 = 配表无 SkillsSeg）。
	// 0 值语义：SlotBaseRate/UpgradeFactor 为 0 表示「未经 ResolveSkill 标定的手工/兜底技能」
	// （engine 兜底 map、单测直接构造），引擎按 1.0 处理以保持旧口径；绝不在引擎里按
	// SkillPos 二次推导槽位倍率，否则 S3 会被放大成 2.2^2。
	SlotBaseRate  float64
	UpgradeFactor float64
	SegSumRaw     float64
	// TextRateApplied = 该技能的 TotalRate 已被「文案等级倍率」整体替换（t34/B14b）。
	// 为 true 时 TotalRate = TextRatePct/100，SkillDamageMultiplier 直接返回它，
	// **不得**再乘 SlotBaseRate/UpgradeFactor（双算会让 S1 普攻变成 1.16×1.30）。
	// 范围：仅 skillPos==1 的玩家战姬技能，见 config.applyTextDamageRate。
	TextRateApplied bool
	// TextRatePct = 生效的文案百分比原文值（151.1 = 151.1%），仅诊断用。
	TextRatePct float64
	Cooldown    int32
	// InitCD = 配表 SkilloverviewData.initCD（开局初始冷却，t11/B2）。
	// 单位与 Cooldown 同量纲（该单位自己的行动回合数）。只在「战斗开局构建技能组」
	// 时被写进 CurrentCD（skills.go applyInitialCooldowns），战斗中换形态/召唤/
	// 支援入场都不重放 initCD —— 那些路径没有配表依据要求重新起冷却。
	InitCD    int32
	CurrentCD int32
	// Cost = 配表 SkilloverviewData.cost（t14/B5a）。
	// t35：按用户裁定接入真实消耗闭环 —— 非被动主动技施放前校验 actor.CP >= Cost，
	// 不足则拒绝（6017 errorCode=1001）且不扣费；通过后每次施放只扣一次。
	// 全表 1364 行只有 23 行非零（验收基线 15012402 阿莎蕾娅2技能 cost=100）。
	Cost int32
	// Heals = 该技能是否真的治疗（t12/B3，来自 config.ResolvedSkill.Heals：
	// 己方池 BoxType!=1 且配表 lvNDesc 首段含「恢复…生命值」）。
	// 引擎只据此决定 dmgtype=5 与 HP 增加；boxType!=1 本身只代表目标池是己方。
	Heals       bool
	SumID       int32
	BranchID    int32
	SumBranches []config.ResolvedSkillBranch
	// Passives = 该技能该等级的被动 BUFF 状态 id 列表（SkilloverviewData.lvNPassive）。
	// t52：战斗构建期由 AttachPassiveSkills 挂载为永久 buff。
	Passives []int32
	// CPGain = 使用该技能获得的充能值（cpGain 列）。
	CPGain int32

	// ---- t55 特殊 skillType（SkillsumData.skillType + stParam 直译） ----
	// 0/1 走既有路径；2/3=变身（换 skilllist）、4=boss追击（随机N目标+比例回血）、
	// 5=比例回血、6=召唤。语义见 special_skills.go 头注释。
	SkillType int32
	// FormSkillIDs = SkillsumData.stParam 里直写的形态技能列表（t55 旧口径）。
	// t25/B11 起它降级为**兜底**：真正的形态源是每个技能自己的 EvolSkillIDs，
	// 因为客户端 CombatActorBase.lua:361-401 是按 evolSkill 逐条换表，
	// 且形态槽位取形态技能自身的 skillPos、等级/冷却按 InheritLv/InheritCD 决定。
	FormSkillIDs []int32
	// EvolSkillIDs / EvolInheritLv / EvolInheritCD = 配表 evolSkill / inheritLv /
	// inheritCD（t25/B11）。转变身时对**当前技能表里每个技能**取 EvolSkillIDs 并集，
	// 每个形态按 InheritLv 决定等级（1 = 继承原技能等级，0 = 1 级）、按 InheritCD
	// 决定冷却（1 = 继承原槽 CurrentCD，0 = 用形态自己的 InitCD）。
	EvolSkillIDs  []int32
	EvolInheritLv int32
	EvolInheritCD int32
	SummonSpecs   []config.SummonSpec
	ChaseRandom   int32
	ReviveHP      float64
	HealRatio     float64
	HasHealRatio  bool
	HealBonus     float64 // 升级文案「恢复量增加N%」独立成长（t36/N4，t32消费）
	ShieldBonus   float64 // 升级文案「防护罩的效果量增加N%」独立成长（t36/N4，t32消费）

	// ---- t6：战姬特殊伤害机制（生命/速度/防御转伤害，docs/AUDIT_2026-10-29.md §3.4 & Task-Fix-05） ----
	ScaleByMaxHP bool
	ScaleBySpeed bool
	ScaleByDef   bool

	// ---- t179：主目标 / 主目标外两套原文倍率（逐目标覆盖乘区）----
	// RateSplit=true 时，engine_skill 的伤害循环按「该目标是否为本次施放的主目标」
	// 选择 RateMain 或 RateOut（百分数，106 表示 106%）；为 false 时全部沿用
	// SkillDamageMultiplier(sk) 的单一乘区（零回归）。
	//
	// 精度口径：原文百分数按 100 归一后**直接**作为乘区，不再乘 SlotBaseRate/
	// UpgradeFactor —— 原文值本身已含等级成长（L1 106% → L6 137.8%）。
	// 段百分比（SkillsSeg）与末段轧差逻辑完全不动：本通道只换「乘区」，不加段。
	RateSplit bool
	RateMain  float64
	RateOut   float64

	// 兼容旧字段
	Index   int32
	SkillID int32
	Rate    float32
	IsAOE   bool

	// ---- t227：被动具名追加合成技能标记 ----
	// T227Extra = 该实例是 F-passive42 具名追加（爆裂赋能炮/金辉普照/赋性/延时爆弹）
	// 的合成技能：通用 stage-buff 路径抑制（载体概率由文本覆写，见 later_cond_t227.go）。
	// T227IgnoreShare = 无视伤害分摊（仅 15007304 赋性置位）。
	T227Extra           bool
	T227IgnoreShare     bool
	EnemyPrimaryApplied bool // t141：原文主伤倍率已接管（敌方专属通道）
}

// 序章试炼战姬的面板缩放系数（配表基础值 -> 战斗面板值）。
//
// 【为什么可以自定义数值】
// 客户端的 lastAttrs / basicAttrs 完全由服务端下发（进图包 BattleArmorGirl.base），
// 且客户端 Lua 内没有任何本地伤害计算（已全库检索确认）——战斗数值是纯服务端权威。
// 因此这三个系数是"标定"出来的，不是从某个公式推导出来的；本注释把标定过程写清楚，
// 并由 TestProloguePanelScaleRationale 锁定，防止后人无意中改成非线性。
//
// 【配表输入】
//
//	妮欧 ArmorgirlData 10010001: baseHP=302  baseAtk=60  baseDef=78
//	基多拉 EnemyData 20530906   : baseHP=28000 baseAtk=2200 baseDef=355 (isElite=2, BOSS)
//	妮欧技能（SkillbranchData，序章用 15000191~93 体验战斗系列）：
//	  atk1 BR 13000191 targetAmount=1   SkillsSeg=[0.4,0.6]        -> 总倍率 1.0
//	  atk2 BR 13000192 targetAmount=1   SkillsSeg=[.2,.2,.1,.1,.4] -> 总倍率 1.0
//	  atk3 BR 13000193 targetAmount=-1  SkillsSeg=10x0.1           -> 总倍率 1.0（全体）
//
// 【标定目标】60 级 6 星试炼队需在数轮内击破 28000 HP 的序章 BOSS。
//
// 【AtkScale=48 的推导】
//
//	atk = 60 * 48 = 2880
//	妮欧对基多拉单次伤害 = atk * 技能总倍率 * (1 - Def/(Def+500))
//	                         = 2880 * 1.0 * (1 - 355/855)
//	                         = 2880 * 0.5848 ~= 1685
//	BOSS 需要 28000 / 1685 ~= 16.6 发
//	二战编队 4 名战姬，每轮约 4 发 -> ~4.2 轮清场（匹配 battle_length_test 的轮数上限）
//
// 【HPScale=25 / DefScale=12 的推导】
//
//	妮欧 HP = 302 * 25 = 7550；基多拉 atk=2200，
//	单发对我方伤害 = 2200 * 1.0 * (1 - Def/(Def+500))
//	  Def = 78*12 = 936 -> 2200 * (1-936/1436) = 2200 * 0.348 ~= 766
//	即我方约可承受 7550/766 ~= 9.8 发，远大于清场所需轮数，战姬不会猝死；
//	同时 DefScale=12 让减伤落在 ~35% 的合理区间（不过高导致 BOSS 打不动，也不过低导致猝死）。
//
// 【边界条件】
//   - 系数必须为正整数且保持线性：服务端实现就是 base * scale，任何非线性都会让
//     "不同角色面板比例"失真（守护测试会失败）
//   - 编队包(network.buildPrologueSquadForBattle)与战斗引擎(engine.NewPrologueCombatEngine)
//     **必须共用同一套常量**，否则客户端显示的面板与实际伤害不一致
//
// 【不要改数值】改动 25/48/12 前先与 lead 确认；本段注释与守护测试需同步更新。
const (
	PrologueHPScale  = 25
	PrologueAtkScale = 48
	PrologueDefScale = 12
)

type CombatFighter struct {
	reviveSeq uint64 // current life for deferred actions, independent of boss phase changes
	ID        int32  // TableID
	ShowID    int32  // ShowAG ID

	// A squad snapshot keeps its player skill definitions even on the RTA opponent side.
	skillsFromPlayerSquad bool
	// Element = ArmorgirlData/EnemyData.element，P2-1 仅作服务端内存元数据。
	// 客户端按 CombatUnitDataBag.id 自行查本地配表；该字段不入任何协议包，
	// 也不参与伤害、目标选择或 dmgtype 计算。
	Element int32

	// ChangeTarget / Life 对应 EnemyData.changeTarget 与 CombatUnitDataBag.life（总力战/多管血 Boss 转阶段）。
	ChangeTarget int32
	Life         int32
	// InnateResist 对应 EnemyData.resist 的 18 位先天免疫掩码（不受 passivesDisabled / 5114 关闭）。
	InnateResist config.EnemyResistMask

	GUID          int32 // Slot GUID
	Side          UnitSide
	Position      int32
	Name          string
	Level         int32
	HP            int32
	MaxHP         int32
	Atk           int32
	Def           int32
	Speed         int32
	Crit          int32 // 暴击值(万分比)
	CritMul       int32 // 暴击伤害(千分比)
	LydiaBasicAOE bool  // 15008302：受击后普攻全体化，至自身下回合结束
	// ---- t103 赤鬼东云「内敛之鬼」被动（SkilloverviewData 15003802）派生字段 ----
	// 这三个字段不是 buff（配表该被动只有 BuffstateData 标记位、无数值列），
	// 由 combat/shinonome.go 在构建期与「任意目标回合开始时」覆盖写刷新。
	CritForbidden       bool  // 攻击不会触发暴击（消费点 engine_skill.go 暴击掷骰）
	CritConvAtkPctMilli int32 // 暴击率/暴伤转换出的攻击加成，单位＝百分比×1000（1% = 1000）
	T114AtkUpPctMilli   int32 // t114 G5b：15014302「攻击力提高 N%」常驻加成，同单位
	// ---- b02-lane03 组03：15002102 族「受到攻击时，增加自身 P% 攻击力，最多叠加 M 次，
	// 自身使用攻击技能后重新叠加」（skills_batch02_lane03.go）。
	// 与 T114AtkUpPctMilli 同一量纲与同一消费点（EffectiveAtk 末尾乘区），
	// 但语义是**受击累加 + 自家攻击技能后清零**的派生层数，不是常驻、不是 buff。
	L03AtkUpStacks int32 // 当前叠层（0..M，M 逐级从原文解析）
	// L03OwnTurnEnds = 15002514 内嵌被动「自身每 N 次回合结束时」的自身回合结束计数。
	L03OwnTurnEnds int32
	// L03EmbeddedPassiveFired = 「首次任意目标回合开始时」的一次性标记（消费即置位）。
	L03EmbeddedPassiveFired bool
	L03AtkUpPctMilli        int32 // 叠层对应的攻击加成，单位＝百分比×1000（10% = 10000）
	T114PiercedPending      bool  // t114 15015612：本段伤害是否贯穿防御（命中提交前暂存）
	T114PiercedRound        int32 // t114 15015612：目标上次受到穿刺攻击的轮次（0=从未）
	CritResPassivePermyriad int32 // 被动暴击抗性（万分比刻度，8000 = +80%）
	// CritRatePassivePermyriad 被动暴击率（万分比，3000 = +30%），由 initCritPassivesLocked
	// 按当前技能表覆盖重算：15006402的暴击率一半及15106603/15106699的独立25%。
	// EffectiveCrit统一读取，不制造状态或按重复技能槽叠加。
	CritRatePassivePermyriad int32
	// ---- t61 / F8 回合开始族派生字段（合同要求：真实消费，不是只写不读）----
	// HealReceivedDownPermille 受治疗量下降累计（万分比），15009985「每次自身回合开始时
	// 降低敌方 5% 受到回复量，最多降低 70%」；由 f8sReduceHeal 在治疗落血处真实扣减。
	HealReceivedDownPermille int32
	// F8SingleHitGuard / F8SingleHitGuardPct 15980204「回合开始时若存在其他己方目标，
	// 全体己方目标受到的单体攻击伤害减少 N%」的回合开始求值结果与减伤百分点，
	// 由伤害链 f8sSingleHitReductionPermilleLocked 真实消费。
	F8SingleHitGuard    bool
	F8SingleHitGuardPct int32
	Counter             int32 // t43 + Phase1A: 反击率(内部万分比，10000=100%；由面板千分比含1207反击套+200在建战边界×10换算)
	// ---- t227：被动具名追加节流 ----
	// T227Marks 被动 ov → 上次整包触发回合（e.Round）；nil 惰性创建。
	T227Marks map[int32]int32
	// B03CrystalSpdPct / B03CrystalSpdActive 苍晶角色速度（B03-G05 t21，15007513/14 专武句）：
	// 「自身首回合行动结束前，敌方每存在 1 名苍晶角色，自身速度提升 3%」。
	// 值在战斗开始按敌方苍晶人数一次性快照（b03W05BattleStartLocked），由 EffectiveSpd 乘算；
	// 自身首回合常规行动收尾即失效（b03W05OnPostCastLocked）。
	B03CrystalSpdPct    float64
	B03CrystalSpdActive bool
	SuitBuffs           []int32 // t43: 穿戴装备激活的机制型套装 Buff ID 列表
	// RankAura 该单位军衔（RANK）光环的原始输入（t99），由 game.RankAuraSpecs 按存档
	// 军衔等级解析后随编队快照带入；战斗内由 applyRankAuraBuffsCore 结算成
	// RankAuraMods。
	RankAura []RankAuraSpec
	// RankAuraMods 本回合生效的军衔光环属性修正合并层（t99，派生量，每次重算清零重建）。
	// 不进 f.Buffs：BuffseverData 行不是 BuffstateData 状态，伪造 StateID 会污染下发
	// 的 buff 列表并与同名真实 buff 走「同名刷新」互相覆盖（见 rank_aura.go 文件头）。
	RankAuraMods []AttrModifier
	// SkillAllDerived = t33 逐来源派生属性层（类型见 skillall_contract.go）。
	// 与 RankAuraMods 同一范式：**不是 buff、不进 f.Buffs、不下发图标**，
	// 只由 skillAllEffectiveBuffs 在 Effective* 取值处并入，刻度与真实 buff 的
	// AttrModifier 完全一致。每个条目带精确生成来源 {Owner, Tag}，因此
	// 「按来源清除」只去掉该来源，绝不动静态面板与别的来源。
	SkillAllDerived []SkillAllDerivedAttr
	// Numeric support shields have source ownership and lifetime, never a fake Buffstate.
	supportRogueShields []supportRogueShield
	// T52ReactionStep 是 1216 反应引擎已结算的「每损失10%生命」阶梯数，
	// 防止同一次受击/同一血量档重复推进。t52 text-derived。
	T52ReactionStep int32
	// FrozenStacks = t85 冰凝 1109 当前层数（每层速度 -10%，满 5 层转 1 回合眩晕）。
	FrozenStacks int32
	// T16DawnUsed = 15007785「受到攻击后生命值低于最大生命值的40%时，会立刻发动「破晓形态」，
	// 这个效果本次战斗只会发动一次」的一次性标记（服务端私有计数，不下发）。
	// 只在「破晓形态」(15007702) 真实执行成功后置位，失败绝不置位。
	T16DawnUsed bool
	// Append = AG 属性 9「援护攻击率」（千分比，含装备/套装），t16(H8) 援护概率的本人 P0。
	Append      int32
	AppendKnown bool // true = 面板真的给了 append（生产恒 true），用于区分真实 0 与旧夹具缺字段

	// T11302Stacks = t103/15011302 族「气运之刃」被动叠加层数（战斗开始初始叠加与
	// 任意角色行动后 +1 共用同一个计数器；自身使用攻击技能后清零）。
	// t275 只往这个**既有**计数器上加「战斗开始时（额外）叠加 N 次」，不新建计数器。
	T11302Stacks int32
	// T302HitsTaken = 15900911「每第 N 次受到攻击时，对攻击者造成电击」的自身受击计数
	// （每命中一次 +1；按原文 N 取模触发。t11 的「重新开始计算受到攻击次数」是另一技能，
	// 不复用本计数器，避免跨技能串计数）。
	T302HitsTaken int32
	// T320EnemyTurnEnds 15904704「敌方每 N 次回合结束时…」的对面阵营真实回合结束计数
	// （t320；只数 holder 对面阵营的 turnend，不数自身/同阵营，也不在回合开始累加）。
	T320EnemyTurnEnds int32
	// PavnishBurnAtkStacks 是 15005314 专武被动在自身回合结束累计的攻击力层数。
	// 每层 5%，全体存活敌方烧伤时当次额外一层，最多 16 层；由 EffectiveAtk 直接消费。
	PavnishBurnAtkStacks int32
	// MorphOriginSkills = t21 组06：变形前的技能表快照（槽位 → 技能副本），由
	// special_skills.go morphLocked 首次变形时写入（二次变形不覆盖）。用途只有一个：
	// 修罗 15004603/04/07/08 原文「任意角色回合结束时若自身能量值为 0，则结束「修罗模式」」
	// 需要一个可回退的「原槽身份」，退出时按槽位恢复并把形态槽当前冷却带回去
	// （不返还冷却、不清能量、不发资源）。非变形单位恒为 nil，不参与任何计算。
	MorphOriginSkills map[int32]*CombatSkill
	// FixedResist 是 t68 的“固定抵抗”绝对点数（与比例 Res/EffectiveRes 分离）。
	// 消费点：text_derived_t68.go 的 t68FixedResistBlocks（active_buffs.go 在 debuff 挂载前调用）；
	// 仅 1217 侵染（SuitBuffUnfix）在非演习玩法可越过。
	//
	// 【来源未接 · 禁止臆造（t47 登记）】本字段在全仓**没有生产写入点**，赋值只在测试夹具
	// （text_derived_t68_test.go）；配表与协议都没有「固定抵抗」列 ⇒ 生产恒为 0、t68 门恒定放行。
	// 真正在生产生效的「固定抵抗」是 buff_query.go 的 EffectHitFixedResistPermille=1300（t41，13%，
	// 经 EffectHitPermille → effectHitResisted → debuffResisted 接线）。
	// 拿到原文/抓包前，不得从 Res/等级/属性推导填充本字段，也不得据此改任何概率常数。
	FixedResist int32
	// hasStartedFirstTurn 记录单位是否已开始过至少一次自身行动回合（跨波不重置）。
	// 首次自己回合开始跳过自然 CD -1 以保留配表 initCD；第 2 次起每次自己回合开始 -1。
	hasStartedFirstTurn bool
	// GuardEnergy = t67 防卫模式能量（文本：开启100，自身被击-20，其他己方单体受击-10，归零结束）。
	GuardEnergy int32
	// B02ShuraEnergy = B02-G02 修罗能量池（15000902/15000905/15000906，I18n 精确级原文）：
	// 关卡开始 20；S2 施放全体己方 +gain（10/12/14/14/17/20，RANK 固定 20）；任意己方回合开始 +10；
	// 受击按自身能量档减伤（20/50/80 → 10%/15%/20%）；S3 吃能量倍率后清零。
	// 纯战斗内存量，不进任何协议包（消费点见 combat/hero_b02g02.go，接线由总控合并期接入）。
	B02ShuraEnergy int32
	// SPSurielS2Charges = SP 苏利尔（10000220）S2「驱逐」（15022002/04/11..14）的可使用次数。
	// I18nData_Xls_1.lua:2453-2562 原文：「该技能仅在触发过自身「驱逐」的被动效果后可使用 1 次」。
	// 初始为 0；AllyLethalPrevent 真实触发救下友方时置 1；主动施放提交后消耗 1 次。
	SPSurielS2Charges int32
	// Acc/Res = AG_ATTR 7/8「效果命中 / 效果抵抗」（mt.lua:621-622 原文即
	// 「ACC = 7, --效果命中」「RES = 8, --效果抵抗」），语义是**状态命中/状态抗性**
	// ——只作用于 debuff 是否挂载，与「攻击是否打中/被闪避」无关。
	//
	// 【为什么不叫 Hit/Dodge】t46 全仓核证：966 个客户端 Lua 里没有任何
	// dodgeRate/baseDodge/攻击命中率数值列；mt.lua:205 的 DODGECONFIG 属于
	// COMBATNUMBERCONFIG（CRITCONFIG/HEAVYCONFIG/DODGECONFIG/NORMALCONFIG/
	// HEALCONFIG 都是「id→飘字贴图序号」），不是战斗概率。因此不存在「基础命中率」
	// 这种属性，也不允许据此凭空造一个伤害命中掷骰。
	//
	// 刻度：千分比风格（同 Crit 的万分比、CritMul 的千分比，都是「按属性原值直接比」）。
	// BuffseverData 校准行 50900071 prop=acc propVal=60 ⇔「状态命中率提高6%」
	// ⇒ buff 侧换算成 60 与面板同刻度，二者可直接相加。
	Acc int32
	Res int32
	// b3L03DeflectCritStacks 专武 15006011-14「自身攻击每产生 1 次偏斜，则提升自身
	// 20% 暴击伤害，最多提升 60%，持续至战斗结束」的叠层次数（战斗内单调不减）。
	// 只在**真实偏斜落点**自增（复用引擎那次唯一偏斜判定，不另掷骰）；
	// EffectiveCritMul 的加算项读它（经 b3L03DeflectCritDmgPermyriad）。
	b3L03DeflectCritStacks int32
	// BaseCP = 充能上限（客户端 maxCP = ArmorgirlData_Xls.baseCP，CombatActorBase.lua:111）。
	// 序章试用队没有 ArmorgirlData 行，由引擎钉死 100 保持历史行为（t52 序章零变化）。
	BaseCP int32
	// CP = 行动者的当前充能值（6014 CombatUnitDataBag.cp / 6016 maincp / 6018 actorcp）。
	// t52 前这两个位置恒写 100；现在取自配表 baseCP 的真值。
	CP      int32
	Remould int32 // 义肢化率(AG_ATTR.REMOULD=9999)：排异公式输入，t14 只透传不计算
	Weary   int32 // 排异/疲劳剩余回合(0=未启用)：item2 接口位，禁止在包里写死 0
	Shield  int32 // 护盾值：段伤害先扣盾、破盾余量进 HP（客户端 CombatActorBase.onHit 同口径）
	// ShieldBuffBacked = Shield 中由护盾 buff 记账的部分（t13/B4）。
	// 客户端只有一个 self.shield 标量（CombatActorBase.lua:163/183/425），服务端
	// 也只有一个 Shield；SkillFW 直接盾增量等不挂状态的盾不计入本字段（51300003
	// 现已走 ShieldBuffSpec 计入背书层）。护盾 buff 到期/被清除时只回收这一部分，
	// 避免把非 buff 盾一起抹掉（buff_tick.go syncShieldAfterBuffLossLocked）。
	ShieldBuffBacked int32
	Proceeding       float32 // 0.0 ~ 1.0
	// ---- t125 跨技能具名改写（15007502「心不畏死」族）----
	// T125Pending = 下一次对应技能施放的原文改写窗口（消费即清，见 named_active_t125.go）。
	T125Pending t125Pending
	// T125LastTriggerRound = 上次触发回合（「每 N 回合可触发 1 次」窗口判定；0=未触发过）。
	T125LastTriggerRound int32
	// T139LastTriggerRound = t139「己方角色攻击后推进自身行动条，该效果 3 回合只能触发一次」
	// 的上次触发回合（0=未触发过，见 named_active_t139.go）。
	T139LastTriggerRound int32
	// t103 / 15009302：装配期「最大生命值提高 N%」的当前生命同步标记（幂等，1=已同步）。
	t103HPSynced int32
	// spireBaseMaxHP records base MaxHP before ApplySpireStimulantBuff for idempotency.
	spireBaseMaxHP int32
	// RogueBasicOnly restricts active skill usage to basic attacks (Rogue core 106001).
	RogueBasicOnly bool
	// t103 / 15007902：待发偏斜（1=已生成，等下一次真正受击消费一次）与最近掷骰回合。
	t103DeflectPending   int32
	t103DeflectRollRound int32
	IsDead               bool
	IsBoss               bool // BOSS 单位（EnemywaveData.bossMark 指定的站位；旧兜底路径回退 isElite==2）
	// SuppressPuppeteerRoundEndBuff 为 true 时（如暗区 8 蔷薇姬二阶段 S2 15902004 重召出的部下），
	// 部下回合结束时不再为傀儡师提供增益状态（仍保留存活光环与主动技）。
	SuppressPuppeteerRoundEndBuff bool
	// skillFWActor is identity metadata only; all combat values stay on this fighter.
	skillFWActor      SkillFWActorRef
	skillFWBindingGen uint32
	Skills            map[int32]*CombatSkill
	SkillListPb       []*pb.SkillInfoDataBag
	Buffs             []*CombatBuff // t20：挂在身上的 buff 实例（属性修正层输入）
	// SuperCatBall 战斗效果支持
	SuperCatBallID           int32
	SuperCatSkillLv          int32
	SuperCatUniqueSuppressed bool  // #11：同队出现多个唯一猫球时，非最靠前站位被抑制（原ID保留供幂等重算/追踪）
	SuperCatCD               int32 // 51300003/50/51/54/63 冷却回合数
	// 51300006/20/12/41/58 叠层计数
	SuperCatReduceStacks int32
	// 51300005「瞄准靶心！」首回合状态命中增益一次性标记：true=已施加（
	// 首回合结束后由 buff.Duration 自然递减消失，无需二次回收）。
	SuperCatAccApplied         bool
	SuperCatLastTriggerRound   int32   // e.Round+1 记录每 1 回合限制
	SuperCatRoundTriggerCount  int32   // 51300042 同回合已触发判定次数
	SuperCatRoundTriggerRound  int32   // 51300042 所属回合 (e.Round+1)
	SuperCatNextAtkAmp         float64 // 51300013/51300034 下 1 次自身攻击增伤倍率
	SuperCatTempAtkPermille    int32   // 51300031 击杀后临时攻击力提升（千分比）
	SuperCatTempAtkExpiresLeft int32   // 51300031 剩余自身回合结束次数
	SuperCatBurnDetonateMark   bool    // 51300042 回合结束待引爆〈烧伤〉
	SuperCatBurnDetonateProb   int32   // 51300042 引爆后扩散烧伤概率（千分比）
	SuperCatBurnDetonateCaster UnitSide
	SuperCatBurnDetonatePos    int32
	SuperCatRevived            bool // 51300053：本场战斗是否已触发过复活（跨波不重置）
	// 专属武装战斗装配（t62）：由 game 快照在进图时定格，战斗中只读。
	// WeaponID 如 1001（0=无专武），WeaponTier 为等阶 0..3（lv1/10/20/30）。
	WeaponID   int32
	WeaponTier int32
	// 誓约洗练词条战斗装配：由 game 快照定格（仅 index==0 生效组且 FavorTime!=0）。
	OathRippleIDs             []int32
	OathTurnStateInitialized  bool  // 顺势/破势/据守/坚守 是否已在战斗开始或回合开始刷新过
	OathTurnHasBuff           bool  // 最近一次任意目标回合开始时自身是否处于增益状态
	OathTurnHasDebuff         bool  // 最近一次任意目标回合开始时自身是否处于减益状态
	OathSkillStateInitialized bool  // 增益反击/减益反击/背水一战 是否已在战斗开始或任意技能后刷新过
	OathSkillHasBuff          bool  // 最近一次任意目标使用技能后自身是否处于增益状态
	OathSkillHasDebuff        bool  // 最近一次任意目标使用技能后自身是否处于减益状态
	OathSkillLowHP            bool  // 最近一次任意目标使用技能后自身生命比例是否低于 60%
	OathAtkCDLastRound        int32 // 攻击回旋（2401017xx）每回合限 1 次判定（e.Round+1）
	OathHitCDLastRound        int32 // 受击回旋（2401018xx）每回合限 1 次判定（e.Round+1）
	// GospelChaseBonus：重装兔梅尔专武（1003）福音 S3 命中后置位，
	// 下一次追加攻击（反击/援助/追击）伤害 +40% 后清零。
	GospelChaseBonus bool
	// T35ForceCounterOnce：15005585「自身回合结束时，下次受击必定使用以牙还牙反击」的一次性标记。
	// 由 F7 结束分发置位，在 t12OnHitCounterLocked 下一次受击时消费（跳过概率掷骰一次）。
	// 若持有者没有以牙还牙技能（15005502），标记照常消费、不凭空授予反击。
	T35ForceCounterOnce bool
	// B03LeilaS2Pending：B03-G01 蕾拉 S2「己方任意目标行动 3 回合后下一次追加」计数（-1=未 armed）。
	// B03LeilaS2Armed 防止 Go 零值 Pending==0 在从未施放 S2 时误触发首次追加。
	B03LeilaS2Pending int32
	B03LeilaS2Armed   bool
	// B03MeiBubble：B03-G01 梅瑞 S2 泡影效应位（buff 态 50033210 之外，致死门消费）。
	B03MeiBubble bool
	// T114CoreBroken：t114 G19「核心破坏」标记（Itemshow 51999006）。
	// 由国王与水晶剑族（15000203/15000204/15000211-14）击杀时置位；
	// resolveFatalOutcomeLocked 的急救（5002）分支看到此标记跳过复活（原文「无法复活」）。
	T114CoreBroken bool
	// T114CounterBonus：t114 G21b 15015511「自身反击率提升 N%」常驻加成（万分比，与 Counter 同单位）。
	T114CounterBonus int32
	// T114SnapHadBuff：t114 施法快照（15009502 追击条件：本施法命中瞬间各目标是否有增益）。
	// 挂施法者、单次施法内有效，post-cast 消费后清空。
	T114SnapHadBuff map[*CombatFighter]bool
	// T114Stamps：t114 各机制「每 N 回合可触发 1 次」类限制器的上次触发回合（e.Round）。
	// 键见 t114StampKey 常量；战斗内随单位释放，不进任何协议包。
	T114Stamps                 map[int32]int32
	T226DeathAtkStacks         int32
	T226DownStatStacks         int32
	T226SingleHits             int32
	T226ReturnPending          bool
	T226ReturnRound            int32
	T299CPAtkPctMilli          int32
	T249Once15902005           bool
	T289Once15007582           bool
	T225Marks                  map[int32]int32
	T311OwnEnds                int32
	T311AllyAtk                int32
	T311ForceDeflect           bool
	T311DefEnergy              int32
	T311PendingReviveStartOvID int32 // 15901703 战初已挂起：6014 全员满血进场，首回合 6016 随从扣血致死后由 6018 施放并复活
	T311PendingReviveStartWave int32
	T311OpeningReviveCastOvID  int32 // 本回合正处于战初 15901703 开场施放窗口（施放后清零）
	T226DownStatPct            float64
	// L04AllyTurnEnds / L04AssistRateUp：15006911..914「每 5/3 次除自身外友方目标回合结束时，
	// 自身进入援助攻击概率提升至 100% 的状态」的计数与布尔位（B03-G04 t25）。
	// 原文「概率提升效果无法叠加」⇒ 用布尔位而不是层数；「自身使用援助攻击后清除」⇒ 用后清零。
	L04AllyTurnEnds int32
	L04AssistRateUp bool
	// T226DownCritDmgPct 倒下叠层的「暴击伤害」侧（B03-G04 t23：15007012/713/714
	// 「每当场上有目标倒下，…提高自身 6% 暴击伤害，最多叠加 N 次」），逐档原文解析、
	// 与 T226DownStatStacks 同层计数，在 EffectiveCritMul 消费。
	T226DownCritDmgPct      float64
	Rank                    int32
	RankResPassivePermyriad int32
	RankDefBonusPermyriad   int32
	// 总力作战周常场地规则单位态（worldboss_field_rule.go）
	WBRuleTurnEnds        int32
	WBRuleLastTurnEndID   uint64
	WBRuleLastTurnStartID uint64
	WBRule20201AtkStacks  int32
	WBRule2042xAtkStacks  int32
	WBRuleDied            bool
	WBRuleRevivePending   bool
	WBRuleReviveAcked     bool
	// phase3bDefZeroActive mirrors 15108711 DEF=0 state on the owning fighter for O(1) lookup
	// from (*CombatFighter).EffectiveDef without scanning a global engine map.
	phase3bDefZeroActive bool
}

type CombatSessionState int32

const (
	StateInit      CombatSessionState = 0
	StateTurnReady CombatSessionState = 1 // Sent RoundStartPush, waiting for RoundSkill
	StateActing    CombatSessionState = 2 // Processing RoundSkill
	StateTurnEnd   CombatSessionState = 3 // Round complete
	StateWaveClear CombatSessionState = 4
	StateBattleEnd CombatSessionState = 5
)

// CombatEngine orchestrates a turn-based battle session
type CombatEngine struct {
	observations *battleBuffer // per engine, protected by mu
	// t35 额外行动事件队列（反击/援助/追加）：迭代消费 + 事件身份去重，无层数上限。
	t35Queue    []t35ExtraReq
	t35Seen     map[string]bool
	t35Draining bool
	// t125SuppressAssist = 本次施放禁止 t60 协同援助（15007502「但不会触发援助攻击」）。
	t125SuppressAssist bool
	// 具名反击（15000194→191）执行期身份；counter 域内禁止再被反击、跳过 5107 挑衅重定向。
	executingCounter bool
	executingAssist  bool
	// 192「云雀追刃·仅造成伤害」子施放：只抑制本技能自身状态/后置效果，不动受击者反应。
	damageOnlyCast bool
	// t16-merge: CONFLICT 段按 donor(R4) 保留（stage 插入的标记，非源码语义）
	// t182SweepDepth 15006102「凯旋挥击」追击递归门：一次常规施放最多追一次，
	// 追击段本身不再触发（避免 追加→追击→追加 链）。
	t182SweepDepth int32
	// t182G4Depth G4 共用族（概率具名追加 / 万天低血全体追击 / 随机援助）递归门：
	// 追加段与援助段都由 t60 结算，不回到本钩子；本门防同域二次进入。
	t182G4Depth int32
	// t182CleanseSeen 15200297 前半的「一次攻击事件一次」去重表（key = 动作身份|受击者）。
	// t296OnAttackedLocked 在**每一段命中**上各调一次，原文只写「受到攻击时」，
	// 既没给「每回合限一次」也没说多段各算一次 ⇒ 按「同一次攻击事件只净化一次」实现，
	// 不为它发明回合级上限；换动作（下一次技能/普攻）即重新生效。
	t182CleanseSeen map[string]struct{}
	// b3L03ChaseDepth 15006003「本次攻击偏斜时，再次使用「地狱变相」进行 1 次追加攻击，
	// …且不会再进行追加攻击」的递归门：一次施放最多追加一次。
	b3L03ChaseDepth int32
	// b3L03AllyPushPending 15006301「并推进随机 1 名我方目标行动条 15%」的执行请求。
	// 该推条属本次行动结算之后的效果（与 t216「攻击后」同域），必须在
	// actor.Proceeding 归零之后才落地，否则会被清零抹掉 ⇒ 收尾段只登记、归零后 flush。
	b3L03AllyPushPending bool

	// t216 施放后自推暂存：原文「攻击后，额外推进自身行动条 N%」属**本回合行动结束之后**
	// 的效果，必须排在 engine_skill.go 的「Reset actor proceeding」之后，
	// 否则会被那次清零抹掉（行动条推了等于没推）。由 t216KnifeConsumeLocked 写入，
	// 由施放末尾的 addProceedingLocked(actor, postActionProceeding + 本值) 一次性消费并清零。
	t216PostPushActor  *CombatFighter
	t216PostPushAmount float32
	// t216 L-BATTLE 幂等门：逐 (施放者|技能|作用域|波次) 只执行一次，
	// 避免 ctor/LoadBattle/AdvanceWave 三处重放把「关卡开始/战斗开始」双发。
	t216BSDone map[t216StartStampKey]bool
	// chaseKillCounts records consecutive kill-triggered follow-ups per actor.
	chaseKillCounts map[SkillFWActorRef]int32
	// rtaBelief 记录单场 RTA 战斗中对敌方隐藏装备/猫球/誓约的已观测信念状态（纯旁路、零 RNG 干预）。
	rtaBelief *rtaBotBeliefState
	// shadowSim 标记当前引擎为 RTA AI 沙盒影子推演副本：静默所有日志/观测/遥测，绝不污染真实战局。
	shadowSim bool

	// skillFWLive lives for this battle. Its State accesses these exact fighters.
	// Every *Locked runtime/state call requires the caller to hold mu exclusively.
	skillFWLive         *SkillFWLiveRuntime
	continuingEncounter bool
	// part02Runtime contains battle-local compatibility state reached from
	// skill callbacks. Like skillFWLive, every access occurs while mu is held.
	part02Runtime *part02RuntimeState
	part03Runtime *part03RuntimeState
	part04Runtime *part04RuntimeState
	// Per-battle lazy engine states owned directly by CombatEngine (atomic.Pointer preserves
	// lock-free lazy init while allowing GC to reclaim CombatEngine and its states once the
	// battle ends, replacing package-level sync.Map/map tables that pinned *CombatEngine forever).
	wave2NpAState             atomic.Pointer[wave2NpAEngineState]
	wave2NpBState             atomic.Pointer[wave2NpBEngineState]
	wave2T1State              atomic.Pointer[wave2T1EngineState]
	phase2aSmokoState         atomic.Pointer[phase2aSmokoState]
	p2bPart01State            atomic.Pointer[p2bPart01EngineState]
	phase3bS01State           atomic.Pointer[phase3bS01EngineState]
	phase3bS02State           atomic.Pointer[phase3bS02EngineState]
	phase3bS04NightWitchState atomic.Pointer[phase3bS04NightWitchState]
	t84DRState                atomic.Pointer[t84DREngineState]
	bossAuditState            atomic.Pointer[bossAuditEngineState]
	heroAuditState            atomic.Pointer[heroAuditEngineState]
	mu                        sync.RWMutex
	aiTargetDrawSeq           atomic.Uint64 // #4：RLock 安全的加权 AI 选靶递增序列
	SessionID                 string
	UID                       int32
	PeerUID                   int32 // 2P RTA 或 Bot 先手局的对侧真人玩家 UID（用于分用户战斗日志路由）
	BattleID                  int32
	Wave                      int32
	TotalWave                 int32
	Round                     int32
	CycleRound                int32
	State                     CombatSessionState
	Players                   map[int32]*CombatFighter // Pos -> Fighter
	Enemies                   map[int32]*CombatFighter // Pos -> Fighter
	CurrentActor              *CombatFighter
	LastSkillRes              *SkillExecutionResult
	roundVitals               roundVitalSnapshot
	pendingExtraStages        []*pb.CombatStageDataBag
	pendingExtraCooldowns     []*pb.SkillInfoDataBag
	extraStageAppliances      map[BuffApplicationKey]struct{}
	// reportedDeadUnits（#20）登记已随 6018 向客户端上报过死亡的单位（跨包持久；
	// 复活经 clearRevived、换波/新战局经 AdvanceWave/LoadBattle 清理）。客户端收到
	// 死亡即 Kill() 并把演员表置 nil；后续任何舞台都不得再把这类目标放进
	// Targetlist，也不得让它们的 Deathlist 再绕过 deadSet 过滤（ownDeaths 放行漏洞）。
	reportedDeadUnits map[pushUnitKey]bool
	// T35TextCounterCount 是本场战斗里「原文驱动的概率反击」成功入队次数（t35/D3）。
	// 纯观测量：不参与伤害、命中、门控或任何协议字段；供台账与用例断言使用。
	T35TextCounterCount int32
	CreatedAt           time.Time
	UpdatedAt           time.Time
	// DamageTel 是本场战斗各 fighter 的伤害/承伤/恢复/存活遥测聚合器（t8）
	DamageTel *DamageTelemetry

	// 波次胜负判定条件（来自 EnemyWaveData_Xls）
	LoseCondition  int32
	LoseParam      []int32
	LoseConditionS int32
	LoseParamS     []int32

	// 半血剧情触发器：BOSS 血量首次降到 <=50% 时触发一次
	StoryTriggered bool
	StoryEventID   int32 // 触发的剧情事件（MapeventData id），0 表示未配置
	PendingStory   bool  // 是否有一笔待下发的剧情触发
	StoryLog       []string

	// playerSide 缓存 SidePlayerFor(UID)，避免每次发包重复拼接字符串。
	// 由构造函数设置；UID 在会话期内不变（重登会新建引擎）。
	playerSide UnitSide

	// BattleType 是本场战斗所属的玩法类型（EnumBattle 值），由会话的
	// BattleSession.BattleType 透传，默认 0（EnumBattle.prologue）。
	//
	// 【为什么必须是真实值，不能硬编码 0】
	// 6014 BattleStart_S2C_Push.type 被设备版客户端直接用作出生逻辑门控：
	//   work/device_now/MapRoleControl.lua:327
	//     if _msg.type == 1 or _msg.type == 2 then  -- 包住 :328~:560 整段 BattleBorn
	// type=0（序章值）时整段被跳过：既不给 m_MapRoleList[pos]/m_MapRole2List[pos]
	// 写入真实 _combatUnitDataBag（不写 id/showid），也不调 SetDie(false)、
	// 不清上一波敌方残骸、不做 :552 我方人员校正。
	// 于是 MapRoleControl.InitRole:127 写下的「伪造 battledata」占位
	// （isag=true 但 id=nil，且 :130 已 SetDie(false)）会存活到
	// CombatMainController.OnFirstWaveReady，在 CombatActorBase:Init
	// （work/device_now/CombatActorBase.lua:110 rolexls=ArmorgirlData_Xls.GetExcelData(nil)）
	// 崩溃 => 敌方循环与 InitSkill 都不执行 => 实机「敌方 0 单位 + 技能槽 3 格全空」。
	// 序章保持 0：序章的 6014 链路已实机验证通过，且序章 UI 不显示波次计数。
	BattleType int32

	// actedThisRound 记录本整巡（full cycle）已至少行动过一次的单位 key（side#pos），
	// 用于推进 CycleRound 与义肢排异（Weary），不再锁定高速超车或满条推条再动。
	actedThisRound            map[string]bool
	currentActorGaugeConsumed bool              // true once CurrentActor's regular turn reset actor.Proceeding = 0
	extraTurnQueue            []queuedExtraTurn // consumed before normal round rollover
	currentTurnIsExtra        bool              // true when CurrentActor was selected via popExtraTurnLocked; preserves actedThisRound and Proceeding
	roundStartTurnID          uint64
	roundStartAppliedTurnID   uint64
	// t20 BUFF 内核：本轮累积的 buff 特效（6016 preparebelist 消费后清空）
	pendingEffects []buffEffectWire
	// Phase1C P1-13：回合边界/DOT 致死待在下一包 6016 Deathlist 同步的死者列表。
	pendingBoundaryDeaths []DeadUnit
	// changeTarget 形态切换补丁：ROUND_START DOT 切换入 pendingBoundaryPatches（随 6016.patchlist 下发），
	// 其余攻击/追击/反伤/支援期间切换入 pendingSkillPatches（随 6018/6028.patchlist 下发）。
	inBoundarySettlement   bool
	pendingBoundaryPatches []DeadUnit
	pendingSkillPatches    []DeadUnit
	// t62：本段所选主目标站位（executeSkillInternal 入口定格，供专武单体路由
	// 如 1012 挑衅「所选主目标」使用；常规/AoE 回退首个存活目标）。
	curTargetPos int32

	// ---- P1 段表现窗口（t48）：CombatStageDataBag 的 prebe(8)/prebs(9)/postbe(10)/postbs(11) ----
	// stagePreEffects 在本段执行前就已确定的表现（如 11026 族「追加回合」飘字）。
	stagePreEffects []buffEffectWire
	// stagePreStates 本段开始前的 buff 状态快照（prebs，buffisnew=false）。
	stagePreStates []*pb.UnitBuffStateDataBag
	// buffApplySeq 是会话内 buff 施加事件的单调序号；配合 session/round/action/
	// caster/target/buffID/source 组成事件身份，只用于同包表现去重，不参与存档。
	buffApplySeq uint64
	// stageStateAppliances 是本次 6018 包中 postbs 已首播的施加事件集合。
	// roundendbs 仍下发状态图标/时长，但不得把这些条目再次标成 buffisnew=true。
	stageStateAppliances map[BuffApplicationKey]struct{}
	// stagePostEffects 本段执行中产生的 buff 特效（postbe）；段内 buff 特效只走这里，
	// 不再重复进 pendingEffects，避免客户端同一帧播两次飘字。
	stagePostEffects []buffEffectWire
	// stagePostStates 本段执行后的 buff 状态（postbs，buffisnew=true）。
	stagePostStates []*pb.UnitBuffStateDataBag
	// inStage 段执行窗口标志：applyBuffLocked 据此把特效分流到 stagePostEffects。
	inStage bool

	// stageSpawned 记录「本次技能演出里新入场的单位」key（side#pos）。
	// 唯一用途：6018 的 alivelist（B8）。
	//
	// 客户端真源（work/device_lua_all）：CombatActorBase.lua:711-713 只在
	// currentskillshow.aliveEvt>0 的演出里注册 ReviveSummonListener；
	// 该监听器（CombatMainController.lua:751-755）把当前 stage 的 alivelist
	// 交给 DelayDisplayPatch(:1017-1063)，后者对列表内每个单位 Kill() 后
	// 由 MapRoleControl.ChangeRole 重建并播 CreateReviveEffect。
	// ⇒ alivelist 的语义是「此刻重新入场的单位」，不是「全场存活单位」。
	// 配表侧：SkillshowData_Xls 1125 行中 aliveEvt>0 仅 32 行，全是召唤/复活型演出。
	stageSpawned []string

	// enemyKills 是本条战斗链累计击杀的敌方单位数（t29）。
	//
	// 为什么要在死亡点累加而不是事后数 Enemies：AdvanceWave 会整体重建
	// Enemies map，上一波的尸体随之消失，事后数只能数到最后一波。
	// 由 engine.go 的唯一死亡写入点（target.IsDead = true）在
	// target.Side == SideEnemy 时 +1，保证跨波次累计。
	enemyKills int32

	// bossKills 是本条战斗链累计击杀的敌方 Boss 数（t224/funType41 敌种分类）。
	// 与 enemyKills 同点位登记、同点位回滚：凡 enemyKills++ 且 target.IsBoss
	// （EnemyData.isElite==2，spawn 时写入）即 +1；5004 不屈/5002 急救救回时
	// 与 enemyKills 一起 --，保证 0 <= bossKills <= enemyKills 恒成立。
	bossKills int32

	// rejectionEnabled = 本场战斗是否允许义肢排异（weary）推进。
	// 真源 CombatsectionconfigData_Xls.rejectionAvailable，按 battleType 查
	// （不是按 sectionID，客户端 MapDataManager.lua:277 用的就是 msg.type）。
	// 由 tcp 6013 在建好引擎后调 SetRejectionEnabled 写入。
	rejectionEnabled bool

	// wearyFrozen = 完全不碰 weary（序章专用）。
	// 序章（battleType=0）历史上一律 Weary=0 且不推进；rejectionAvailable 表行
	// 虽然也是 0（会得到 -1），但 -1 会让序章单位显示"已发生排异"的文字档，
	// 与历史实机表现不一致，所以序章用 frozen 把值钉死在 0。
	wearyFrozen bool

	// passivesDisabled = 禁止被动装配（序章专用，t52）。
	// 序章试用队经 CustommadeagData.armorGirlId 映射到 ArmorgirlData 行，
	// BuildAGSkills 会带出 lvNPassive 载荷；但 t52 之前序章的 showbufflist 恒空，
	// 装配被动会改变序章 6014/6016/6018 包体 ⇒ 序章必须显式关闭。
	passivesDisabled bool

	// ---- t64 支援子域（6028 / 6014 pos7-9）----
	// supportUnits 支援位（pos 7-9，不进 Players map：否则会被行动队列/结算当战姬）。
	supportUnits []*SupportUnit
	// supportPt 当前支援能量（客户端 RefreshSupportPt 的 fill 分子）。
	supportPt int32
	// supportMax 能量上限（fill 分母）。
	supportMax int32
	// supportGain 每回合回能（时机为蓝图假设，见 support.go 头注释）。
	supportGain int32
	// supportEnabled = 本场是否开启支援（CombatsectionconfigData.supportAvailable!=0 且有支援位）。
	supportEnabled bool
	// pendingSupport 已扣费但还没找到「同包 MAIN」下发的入场型支援动作
	// （浮空/设备/召回）。客户端 TryStartAppend 只读当前正在播放的
	// combatfightdata[APPEND]（CombatMainController.lua:1444-1471），独立推 6028
	// 会被 beginWithoutMain 丢掉，所以只能搭在本回合玩家自身 MAIN 的同一包里。
	pendingSupport *pendingSupportAction
	// pendingSupportEffect 设备型支援「立场生效」幕（15500x02 / 11500x02），与入场幕同包下发。
	// t16(B 组)：入场幕只说「我进来了」，生效幕才带受影响 targetlist（全体存活友军），
	// 客户端据此给该侧演员刷 sustain；没有这一档时 assistsup 只能空转。
	pendingSupportEffect *pb.CombatStageDataBag
	// supportGuard 设备型支援（type3）的护盾立场剩余回合（见 support_ops.go）。
	supportGuard        supportGuardState
	supportRogueCharges map[*CombatFighter]*supportNextSkillCharge
	// supportFloatingEnterRound 浮空支援入场回合（e.Round 快照），
	// 周期攻击判定 elapsed = e.Round - 该值，elapsed%4==0 且 >0 时出手。
	supportFloatingEnterRound int32
	// supportAssistEnterRound 设备型支援（type3）立场挂上的回合（e.Round 快照）。
	// t16(B 组)：assistsup1/2 >0 时客户端会按该侧 pos9 解引用支援与 SupportassistagData，
	// 所以**入场当回合不发 flags**（pos9 还没 ready），只在后续回合发。
	supportAssistEnterRound int32
	// supportStrikeRound 上一次浮空支援攻击发生在第几回合（防同回合重复结算）。
	supportStrikeRound int32
	// supportFloatingLeaveRound 记录因能量不足而自动退场的回合，次回合才恢复自然回能。
	supportFloatingLeaveRound int32
	// supportNextStrikeRound 下一次浮空支援攻击的**最早**回合（绝对值）。
	//
	// 为什么不用 (Round-入场)%4==0：引擎里一个 Round = 一个单位的行动
	// （RoundStart 后只有一名 actor 出手），「第 4 个回合」很容易正好落在
	// 敌方行动上，而支援攻击只能在玩家包里下发 ⇒ 整拍错过、永远不出手
	// （2026-11-05 19:14 实机：wave2 r5 是敌人行动，r9 前该波已清）。
	// 改为「到点后的第一个玩家回合出手，然后顺延 4 回合」。
	supportNextStrikeRound int32
	// pendingStrike 已结算但尚未随玩家 MAIN 包下发的浮空支援攻击 stage
	// （PrepareFloatingSupportStrike 写入，BuildRoundSkillPush 消费）。
	pendingStrike *pb.CombatStageDataBag
	// pendingStrikeAllDead = 支援攻击把敌人打光了（roundBag.Hasresult 要跟着为真）。
	pendingStrikeAllDead bool
	// t60：本次主技能结算中排入的 COUNTER/ADDITION 行动段。
	t60Actions          []t60Action
	t296Once            map[string]int32
	t296Gate            map[string]int32
	t296Shots           map[string]t296Shot
	t296LastHitCrit     bool
	t299First           map[string]bool
	T311FirstTurnBattle int32
	t82AdditionRound    int32
	t82AdditionCounts   map[string]int32
	t82AdditionConsumed map[string]int32
	// h05BetaGrants 本次攻击授出的 β 盾记录（普莉西亚 S2「本次攻击后清除」的唯一依据，
	// 见 hero_batch05_beta_lifecycle.go）。每次攻击开始时清空。
	h05BetaGrants []h05BetaGrant
	// skillFull150124HitConsumed tracks 15012402/15012411..14 per-hit 10-CP DR consumption
	// between IncomingDR and OnAttackedHit within a single attack target resolution.
	skillFull150124HitConsumed map[*CombatFighter]bool
	// rogueMod 保存 M28 远途试炼本场战斗挂载的祝福与增幅核心运行时效果。
	rogueMod *RogueCombatState
	// Per-engine write-locked hot-path caches (only touched under e.mu.Lock()).
	actorKeyCache       map[actorPosKey]string
	textDescScopeDepth  int
	textDescCachedValue bool
	// 总力作战周常场地规则引擎态（worldboss_field_rule.go）
	wbFieldRules       []int32
	wbFieldRulesInited bool
	wbDiceFirstTurnID  uint64
	// 总力作战 Boss 狂暴校准与 120 场上回合熔断状态（worldboss_enrage_calib.go）
	wbEnrageFieldTurns    int32
	wbEnrageStacks        int32
	wbEnrageLastTurnID    uint64
	wbEnrageFuseTriggered bool
	// 热熔裂缝兴奋剂等级（spire_stimulant.go）
	spireStimulantPower int32
	// 竞技场场地规则「空袭反制」（BattleData[23999999].fieldRule=[1], CombatdiceData[1..14]）
	arenaDiceInited     bool
	arenaDiceActive     bool
	arenaDiceStarted    bool
	arenaDiceJustFired  bool
	arenaDiceStage      int32
	arenaDiceCD         int32
	arenaDiceLastTurnID uint64
	// 扩展场地规则引擎态（RTA 危险度上升 10101/10200 与竞技场赛季天气 20..120 / fieldRuleB 35..130）
	fieldRuleExt *arenaFieldRuleExtState
}

// combatCastFrame 保存单次施法入口压栈的引擎瞬态字段，防止嵌套施法/受击同步追击
// 踩穿外层施法的 β 盾列表、受击消耗标记、推条暂存、表现舞台窗口与各分区施法期快照。
type combatCastFrame struct {
	betaGrants            []h05BetaGrant
	hit150124Consumed     map[*CombatFighter]bool
	lastHitCrit           bool
	b3L03AllyPushPending  bool
	t216PostPushActor     *CombatFighter
	t216PostPushAmount    float32
	inStage               bool
	t125SuppressAssist    bool
	executingCounter      bool
	executingAssist       bool
	damageOnlyCast        bool
	curTargetPos          int32
	gospelChaseCastActive bool
	meiyingNoCPGainActive bool
	stagePreEffects       []buffEffectWire
	stagePreStates        []*pb.UnitBuffStateDataBag
	stagePostEffects      []buffEffectWire
	stagePostStates       []*pb.UnitBuffStateDataBag
	stageStateAppliances  map[BuffApplicationKey]struct{}
	stageSpawned          []string
	hasStageSnapshot      bool
	hasPartSnapBackup     bool
	p2HadBuffBeforeCast   map[SkillFWActorRef]bool
	p2ShieldBeforeDamage  map[SkillFWActorRef]int32
	p2Mod111PreSeq        map[SkillFWActorRef]uint64
	p3Mod158UsingEnhanced map[part03BattleActorKey]bool
	p3Mod17203Consumed    map[part03BattleActorKey]bool
	p3Mod18301CounterWas  map[part03BattleActorKey]bool
	p3Mod17401Snap        map[part03BattleActorKey]part03Mod17401Snap
	p3Mod178Snap          map[part03BattleActorKey]part03Mod178Snap
	p3Mod190HOTSnap       map[part03BattleActorKey]part03Mod190HOTSnap
	p4S3WasReadyOnPreCast map[part04BattleActorKey]bool
	p4S04PreCastBuffSeq   map[part04BattleActorKey]uint64
}

type actorPosKey struct {
	side UnitSide
	pos  int32
}

type SkillExecutionResult struct {
	// roundPushCastKey identifies this result's frozen projection in the battle ledger.
	roundPushCastKey      string
	nestedPreEffects      []buffEffectWire
	nestedPreStates       []*pb.UnitBuffStateDataBag
	nestedPostEffects     []buffEffectWire
	nestedPostStates      []*pb.UnitBuffStateDataBag
	nestedStateAppliances map[BuffApplicationKey]struct{}
	nestedSpawned         []string
	ActorPos              int32
	ActorSide             UnitSide
	SkillIdx              int32
	// 实际释放技能的配表 ID（回放包必须按真实技能回，不能再按角色硬编码）
	SkillOvID     int32
	SkillSumID    int32
	SkillBranchID int32
	SkillLevel    int32
	// IsSPSkill 标记「这一击是必杀/SP 演出」：由技能槽位（SkilloverviewData.skillPos==3）
	// 决定，不用 SkilloverviewData.isCharge —— 实测 isCharge==1 的 188 行全是 boss/航点/
	// 讨伐专用技（15000192/15000682/15981824 ...），玩家常规战姬的必杀槽 isCharge 恒 0。
	// 客户端 CONST.ROUNDSTAGE.SPSKILL=5（CONST.lua:224-233），RoundSPSkillBegin 只认
	// fightlist 里 stageparam==5 的那一条（CombatDataManager.ReciveRoundSkillPush:266-278）。
	IsSPSkill bool
	// IsCharge 配表 SkilloverviewData.isCharge（蓄力技）。
	// t35：stageparam=5(SPSKILL) 只允许「必杀槽 + 蓄力」同时成立；玩家普通 S3 必须
	// 保持 MAIN(1)，否则 CombatMainController.lua:1445 TryStartAppend 的
	// currentstage == CONST.ROUNDSTAGE.MAIN 永远不成立，APPEND 追击被掐断。
	IsCharge bool
	// ErrorCode 本次施放被引擎拒绝时回给客户端的错误码（6017 RoundSkill_S2C.errorCode）。
	// 0 表示成功；5103 技能干扰 / cost 不足均回 1001 SysError（t35）。
	ErrorCode int32
	// t37 重入防护：by_damage 文案回血对同一次施放只结算一次。
	textDamageHealDone bool
	// t16H3Mark 记录 15012902 类「双支治疗」本次施放的口径：1==50% 只 B0、2=低于 50% 仅 B0×2、
	// 3=高于 50% B0+B2（收尾支）、9=追加支已结算（防重入）。0=本轮未命中该合同。
	t16H3Mark  int8
	TargetHits []TargetHit
	// ShareEchoes 6018 表现层追加的「分担者 HP/盾」条目（B26：15401602 常驻友军分担）。
	// 只被 buildRoundSkillPushLocked 投影成 TargetUnitDataBag，**不参与任何效果逻辑**：
	// 命中数统计/反击/追加/onhit 一律仍只看 TargetHits（那条链被 40+ 处效果读取）。
	ShareEchoes []TargetHit
	DeadUnits   []DeadUnit
	// t216 DeflectedUnits 本次施放被偏斜（elementDeflectRoll 命中）的目标集合。
	// 由 engine_skill.go 主命中循环在 deflectedTargets[target]=true 的同一处追加，
	// 语义与 t36「被偏斜目标不再附加攻击效果」完全同源，不二次掷骰。
	// 用途：15015612 族奖励段（12.7% selfMaxHP）按「技能×目标只掷一次偏斜」复用本集合，
	// 不重新消费随机数（element.go:146 每次技能×目标只消费一次）。
	DeflectedUnits  []DeadUnit
	AllEnemiesDead  bool
	CooldownUpdates []*pb.SkillInfoDataBag
	HpCostRows      []TargetHit
}

type TargetHit struct {
	PosIndex       int32
	DmgType        int32 // 1: normal, 2: dodge/deflect, 3: crit, 4: heavy, 5: heal（客户端 dmgtype==5 走绿字治疗分支）
	DamageValue    int32 // 该目标本技能的【总】伤害（= 各段 SegValues 之和，末段已轧差）
	FinalHp        int32
	FinalShield    int32   // 段结算完成后的护盾余量（客户端 TargetUnitDataBag.FinalShield）
	SegCount       int32   // 段数 == len(SkillbranchData.SkillsSeg)
	SegValues      []int32 // 逐段跳字数值（末段为轧差余量），ΣSegValues == DamageValue
	MainTarget     bool    // 客户端 TargetUnitDataBag.MainTarget：分摊/诅咒目标为 false
	Side           UnitSide
	IsDead         bool
	Dodged         bool  // 服务端内部必闪未命中标记（不上 protobuf wire；偏斜 DmgType=2 时为 false，必闪 DmgType=2 时为 true）
	ViaPostbe      bool  // 是否从 Targetlist 拆出并转为 stage.Postbe 表现（如攻击段吸血自疗）
	PostbeEffectID int32 // ViaPostbe=true 时使用的 BuffEffectData ID（如 51215200 / 51999998）
	// OriginPos 是「援护格挡」表现层原受击位（#25 / B6-T1 Option A）：
	//   0 = 无援护转移（沿用 OrigenIndex == PosIndex 的既有行为）；
	//   >0 = 原受击者位置 —— 仅 5053（t85ShareDamageLocked）与 5060
	//        （guardShareDamageLocked）的显式 20% 分担 echo 会写入
	//        （t103/B26/超猫/15400102 的团队分担保持 0，不参与换位演出）。
	// 是否真正随 6018 下发 OrigenIndex != PosIndex 由 buildRoundSkillPushLocked 的
	// 结构白名单（guardSwapOriginForStageLocked）裁决；伤害数值与本字段完全无关。
	OriginPos int32
}

// IsDodged 返回本次命中是否为必闪未命中（与偏斜灰字 DmgType=2 拆耦）。
func (h TargetHit) IsDodged() bool {
	return h.Dodged
}

type DeadUnit struct {
	Side UnitSide
	Pos  int32
}

// FighterDamageRecord 记录单个战斗单位的伤害/承伤/恢复/存活遥测（t8）。
// 对应客户端 Msg.proto 中的 DemageInfo 与 UIBattlePaperCtrl 统计项，模型层同构。
type FighterDamageRecord = model.BattleDamageRecord
