package combat

// event_round_t225 —— 通用回合计数 / 施放标记 / 回合边界消费者（t225）。
//
// 覆盖 t216 指定的 77 个 ROUND/计数 ID 的回合边界子句（共 205 个 (id,level) cell，
// 见 docs/analysis/complete_skill_repair_v2/event_round/CELLTRACE_T225.csv）。
// 其它轴子句（主动伤害/追加回合执行/反击援护追击本体/死亡/召唤/能量/伤害上限/贯穿）
// 不归本文件：celltrace 逐条指明 owner，本文件只实现回合边界 + N 次计数 + 施放标记
// + 每 N 回合节流 + 叠加层（叠层数值来自原文或配表 Itemshow 描述，无一手写）。
//
// 架构（沿 t114/t35 表驱动口径）：
//   - 计数/节流/标记全部落在 holder 自身的 T225Marks（map[int32]int32，随单位释放）；
//   - 数值全部运行时从原文解析（t12SkillTexts = config lvNDesc + I18n DescFor 双源合并），
//     不逐技能手写数字；原文无 N 的子句不猜（见 celltrace unknown）；
//   - 状态授予走 BuffSpecFromConfig（t7 口径：量级来自配表 Itemshow 描述；
//     原文显式 N 覆盖配表默认值，见 t225GrantState）；
//   - 回合开始的触发概率从原文取值，使用战局抽样账本。
//
// 接线（3 处单行 hook，不改既有语义）：
//   - turn_boundary_t35.go onActorTurnStart/EndLocked 尾部 += t225RoundDispatchLocked；
//   - trigger_onhit_t12.go t12OnHitTriggersLocked 尾部 += t225OnHitCountLocked；
//   - engine_skill.go 两处施放点（常规 + 特殊技）+= t225OnCastLocked。

import (
	"fmt"
	"log"
	"regexp"
	"sort"

	"server/config"
)

// —— T225 标记键（holder.T225Marks 的键；按机制分区，值语义见各函数注释） ——
const (
	t225KeyHitBase            int32 = 100 // 受击计数：key = base + 表序号；值为累计次数
	t225KeyHit021Cast         int32 = 90  // 021 最近一次已计入的真实 attack CastID 低 32 位
	t225KeyHit021CastH        int32 = 91  // 021 最近一次已计入的真实 attack CastID 高 32 位
	t225KeyHitSingleCast      int32 = 92  // 15901218 最近一次已计入的真实 attack CastID 低 32 位
	t225KeyHitSingleCastH     int32 = 93  // 15901218 最近一次已计入的真实 attack CastID 高 32 位
	t225KeyHitEveryThreeCast  int32 = 94  // 15103303 最近一次已计入的真实 attack CastID 低 32 位
	t225KeyHitEveryThreeCastH int32 = 95  // 15103303 最近一次已计入的真实 attack CastID 高 32 位
	t225KeyHitSelfAtkUpCast   int32 = 96  // 15102804 最近一次已计入的真实 attack CastID 低 32 位
	t225KeyHitSelfAtkUpCastH  int32 = 97  // 15102804 最近一次已计入的真实 attack CastID 高 32 位
	t225KeyHit031Cast         int32 = 80  // 115000031 最近一次已计入的真实 attack CastID 低 32 位
	t225KeyHit031CastH        int32 = 81  // 115000031 最近一次已计入的真实 attack CastID 高 32 位
	t225KeyHit034Cast         int32 = 82  // 115000034 最近一次已计入的真实 attack CastID 低 32 位
	t225KeyHit034CastH        int32 = 83  // 115000034 最近一次已计入的真实 attack CastID 高 32 位
	t225KeyHit035Cast         int32 = 84  // 115000035 最近一次已计入的真实 attack CastID 低 32 位
	t225KeyHit035CastH        int32 = 85  // 115000035 最近一次已计入的真实 attack CastID 高 32 位
	t225KeyHitEveryThreeCount int32 = t225KeyHitBase + 21
	t225KeyAllyEndBase        int32 = 200 // 他人回合结束计数
	t225KeyOwnEndBase         int32 = 300 // 自身回合结束计数
	t225KeyCastBase           int32 = 400 // 施放计数（含 15107316 系全局观测、15010604 标记、15900310 叠层）
	t225KeyThrottle           int32 = 500 // 每 N 回合节流：值 = 上次触发时的 e.Round（500+序号）
	t225KeyFirst              int32 = 600 // 首次标记：值 = 1 表示已触发过（600+序号）
	t225KeyStackBase          int32 = 700 // 叠层数（700+序号）
)

func t225Marks(f *CombatFighter) map[int32]int32 {
	if f == nil {
		return nil
	}
	if f.T225Marks == nil {
		f.T225Marks = map[int32]int32{}
	}
	return f.T225Marks
}

func t225Count(f *CombatFighter, key int32) int32 {
	if f == nil || f.T225Marks == nil {
		return 0
	}
	return f.T225Marks[key]
}

func t225Bump(f *CombatFighter, key int32) int32 {
	m := t225Marks(f)
	if m == nil {
		return 0
	}
	m[key]++
	return m[key]
}

// t225ThrottleOK 每 N 回合节流（沿 t114StampOK 口径：round-last >= interval）。
// key 由调用方按子句分配（本文件内 500+序号；attacked 轴复用时自行分配 ≥900 避免碰撞）。
// interval<=0 视为无限制（恒 true，不写 stamp）。
func t225ThrottleOK(f *CombatFighter, key int32, interval int32, round int32) bool {
	if f == nil || interval <= 0 {
		return true
	}
	if f.T225Marks == nil {
		return true
	}
	last, ok := f.T225Marks[key]
	if !ok {
		return true
	}
	return round-last >= interval
}

func t225ThrottleSet(f *CombatFighter, key int32, round int32) {
	m := t225Marks(f)
	if m == nil {
		return
	}
	m[key] = round
}

var t225RollForTest func(pct int32) bool

// t225PinRoll 固定后续 t225 概率门（返回恢复函数；与 t12CounterRollFn 同用法）。
func t225PinRoll(fn func(pct int32) bool) func() {
	old := t225RollForTest
	t225RollForTest = fn
	return func() { t225RollForTest = old }
}

// —— 状态 ID（全部配表实查，见 CELLTRACE_T225.csv 的 state 列） ——
const (
	t225StAtkUp      int32 = 50001310 // 攻击力上升（50999001，buff_atkup；量级走 Itemshow 50% 口径）
	t225StDefUp      int32 = 50001110 // 防御力上升（50999002，buff_defup）
	t225StDefDown    int32 = 50001210 // 防御力下降（50999202，debuff_defdown）
	t225StAtkDown    int32 = 50000017 // 攻击力下降（50999201，debuff_atkdown；bsInfluence=101，旧误写 50001801 实为防御力下降）
	t225StSpdUp      int32 = 50002110 // 速度上升（50999009，buff_spdup）
	t225StHitUp      int32 = 50000397 // 命中率上升（50999014，buff_hitup）
	t225StHitDown    int32 = 50000065 // 命中率下降（50999214，debuff_hitdown）
	t225StCritUp     int32 = 50000009 // 暴击率上升（50999003，buff_critup）
	t225StHidden     int32 = 50147221 // 隐匿（谢珀特被动族可解除隐匿：bsType=1，bsInfluence=5005，buffItemShow=50999505，bsIcon=buff_hidden；严禁使用 40900411 不可解除；旧误写 50999005 实为技能干扰）
	t225StStun       int32 = 50000201 // 眩晕（t35 已证，debuff_stun）
	t225StAshura     int32 = 50046310 // 修罗模式内部标记（bsType=0，buffItemShow=0 隐藏标记）
	t225StAshuraBoss int32 = 50046042 // Boss 修罗模式可见状态（bsType=0，bsInfluence=1001，buffItemShow=50046310，bsIcon=buff_shyura_unchanging，攻+30%/速+20%）
	t225StShieldIS   int32 = 50999701 // 防护罩 itemshow 族（门禁存在性用）
	t225StPomo       int32 = 50081310 // 破魔（t35 已证）

	t225InfAtkUp      int32 = 1
	t225InfDefUp      int32 = 2
	t225InfSpdUp      int32 = 9
	t225InfHitUp      int32 = 14
	t225InfAtkDown    int32 = 101
	t225InfDefDown    int32 = 102
	t225InfHitDown    int32 = 114
	t225InfAshuraBoss int32 = 1001
	t225InfMixed20001 int32 = 20001
	t225ItemDefDown   int32 = 50999202
)

// —— 具名技能解析集（I18n skillName 实查，见输入 skillnames_t225.py 输出） ——
var (
	t225HuiMang  = map[int32]bool{15014703: true}                                                                                                                                                                                                                                                                                                                                                                                                 // 晖芒掠影
	t225JuYao    = map[int32]bool{15017683: true, 15017687: true}                                                                                                                                                                                                                                                                                                                                                                                 // 巨妖幻化
	t225JiaoLong = map[int32]bool{15021803: true, 15021804: true}                                                                                                                                                                                                                                                                                                                                                                                 // 矫若游龙
	t225ZiWo     = map[int32]bool{15111203: true}                                                                                                                                                                                                                                                                                                                                                                                                 // 自我赦免
	t225ChunBai  = map[int32]bool{15022103: true, 15022111: true, 15022112: true, 15022113: true, 15022114: true}                                                                                                                                                                                                                                                                                                                                 // 纯白幻梦
	t225MaoQiu   = map[int32]bool{15100302: true, 15100305: true, 15100306: true, 15100308: true, 15100310: true, 15107202: true, 15107206: true, 15107208: true, 15107302: true, 15107307: true, 15107309: true, 15107311: true, 15107313: true, 15107315: true, 15802202: true, 15802302: true, 15802702: true}                                                                                                                                 // 猫球炸弹
	t225ChenXing = map[int32]bool{15200391: true, 15900301: true, 15900306: true, 15900310: true, 15900314: true, 15900317: true, 15900322: true, 15900397: true, 15900901: true, 15900904: true, 15900908: true, 15900912: true, 15900916: true, 15900920: true, 15900997: true, 15910301: true, 15910304: true, 15980301: true, 15980311: true, 15980312: true, 15980313: true, 15980314: true, 15980315: true, 15980316: true, 15980317: true} // 晨星黯淡之时
	t225NiYing   = map[int32]bool{15014702: true, 15014704: true}                                                                                                                                                                                                                                                                                                                                                                                 // 霓影穿云（15014702/15014704：initCD=0，lv1..6CD=7..5，未处于冷却时触发）
)

// t225SkillInSet 取 holder 技能表中 overview 落在 set 内的第一个技能（槽位升序，保证确定性）。
func t225SkillInSet(f *CombatFighter, set map[int32]bool) *CombatSkill {
	if f == nil || len(f.Skills) == 0 {
		return nil
	}
	slots := make([]int32, 0, len(f.Skills))
	for slot := range f.Skills {
		slots = append(slots, slot)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	for _, slot := range slots {
		sk := f.Skills[slot]
		if sk != nil && set[sk.OverviewID] {
			return sk
		}
	}
	return nil
}

// t225SkillSlot 取 holder 技能表中 overview 落在 set 内的槽位（无则 0）。
func t225SkillSlot(f *CombatFighter, set map[int32]bool) int32 {
	if f == nil || len(f.Skills) == 0 {
		return 0
	}
	slots := make([]int32, 0, len(f.Skills))
	for slot := range f.Skills {
		slots = append(slots, slot)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	for _, slot := range slots {
		if sk := f.Skills[slot]; sk != nil && set[sk.OverviewID] {
			return slot
		}
	}
	return 0
}

// t225GrantStateExpect 在授出状态前按配置校验期望 bsType 与 bsInfluence（wantType<0 或
// wantInfluence==0 表示不限制该维），防止错写减益或不可解除变体被静默授予。
func t225GrantStateExpect(e *CombatEngine, target *CombatFighter, stateID int32, duration int32, wantType int32, wantInfluence int32, label string) bool {
	if e == nil || target == nil || target.IsDead {
		return false
	}
	if mgr := config.GetConfigManager(); mgr != nil && mgr.IsLoaded() {
		cfg, ok := cachedBuffStateConfig(mgr, stateID)
		if !ok || cfg == nil || (wantType >= 0 && cfg.Type != wantType) || (wantInfluence != 0 && cfg.Influence != wantInfluence) {
			gotType, gotInf := int32(-1), int32(-1)
			if ok && cfg != nil {
				gotType, gotInf = cfg.Type, cfg.Influence
			}
			log.Printf("[Combat][state-audit] t225 reject state=%d label=%s wantType=%d wantInf=%d gotOK=%v gotType=%d gotInf=%d",
				stateID, label, wantType, wantInfluence, ok, gotType, gotInf)
			return false
		}
	}
	return t225GrantState(e, target, stateID, duration, label)
}

// t225HasInfluence 按语义影响族（bsInfluence）判定单位当前是否持有指定状态家族（Duration>0）；
// 当配置管理器未加载时，回退匹配规范状态 ID（fallbackStateID）。
func t225HasInfluence(f *CombatFighter, influence, fallbackStateID int32) bool {
	if f == nil || f.IsDead {
		return false
	}
	if fighterHasStateInfluence(f, influence) {
		return true
	}
	mgr := config.GetConfigManager()
	if mgr == nil || !mgr.IsLoaded() {
		return fallbackStateID != 0 && t35HasState(f, fallbackStateID)
	}
	return false
}

// t225GrantState 按 t7 口径授予（BuffSpecFromConfig 量级 + 调用方 duration/label）。
// 原文显式 N 覆盖配表默认值时，调用方改用 t225GrantStateN。
func t225GrantState(e *CombatEngine, target *CombatFighter, stateID int32, duration int32, label string) bool {
	if e == nil || target == nil || target.IsDead {
		return false
	}
	spec := BuffSpecFromConfig(stateID, duration)
	if spec == nil {
		return false
	}
	spec.Label = label
	spec.SourceSide = target.Side
	spec.SourcePos = target.Position
	return e.applyBuffLocked(target.Side, target.Position, spec)
}

// t225GrantStateN 原文显式百分比覆盖配表默认量级（enum 为 BuffAttr Vary 系列，pct 为文案百分点）。
func t225GrantStateN(e *CombatEngine, target *CombatFighter, stateID int32, duration int32, enumVary int32, pct float64, label string) bool {
	if e == nil || target == nil || target.IsDead {
		return false
	}
	spec := BuffSpecFromConfig(stateID, duration)
	if spec == nil {
		spec = &BuffSpec{StateID: stateID, Duration: duration}
	}
	spec.Mods = []AttrModifier{{Enum: enumVary, Value: int32(pct*10 + 0.5)}}
	spec.Label = label
	spec.SourceSide = target.Side
	spec.SourcePos = target.Position
	return e.applyBuffLocked(target.Side, target.Position, spec)
}

// t225HasAtkUp 全体存活性判定：给 15021812-14「全体己方角色处于攻击力上升」用
// （itemshow 族存在性，与 t35HasItemShow 同口径）。
func t225AlliesHaveItemShow(e *CombatEngine, holder *CombatFighter, show int32) bool {
	if e == nil || holder == nil {
		return false
	}
	team := e.teamForSideLocked(holder.Side)
	found := false
	for _, pos := range combatPositions() {
		a := team[pos]
		if a == nil || a.IsDead {
			continue
		}
		found = true
		if !t35HasItemShow(a, show) {
			return false
		}
	}
	return found
}

// t225CountDebuffs 与 removeFighterBuffsInternal 同谓词的计数版（只数，不移除）。
func t225CountDebuffs(f *CombatFighter) int {
	if f == nil {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	n := 0
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		cfg, ok := mgr.GetBuffState(b.StateID)
		if !ok || cfg == nil || cfg.Type == 3 {
			continue
		}
		if cfg.Type == 2 || cfg.Type == 4 || isControlBuffState(b.StateID) {
			n++
		}
	}
	return n
}

// —— 原文参数正则（作用于 t12SkillTexts 双源合并文本，已 StripDescTags） ——
var (
	reT225PushN      = regexp.MustCompile("(?:推进|增加)[^，。；]*行动条\\s*(\\d+)\\s*%")
	reT225PushStart  = regexp.MustCompile("回合开始[^。]*?(?:推进|增加)[^，。；]*?行动条\\s*(\\d+)\\s*%")
	reT225PushEnd    = regexp.MustCompile("回合结束[^。]*?(?:推进|增加)[^，。；]*?行动条\\s*(\\d+)\\s*%")
	reT225CutN       = regexp.MustCompile("减少[^，。；]*行动条\\s*(\\d+)\\s*%")
	reT225CleanseAll = regexp.MustCompile("清除全部减益|解除全部减益|清除自身所有减益|解除自身所有减益")
	reT225CleanseN   = regexp.MustCompile("清除\\s*(\\d+)\\s*个减益|解除\\s*(\\d+)\\s*个减益")
	reT225HPBelow    = regexp.MustCompile("生命(?:比例)?低于\\s*(\\d+)\\s*%")
	reT225HPAbove    = regexp.MustCompile("生命比例高于\\s*(\\d+)\\s*%")
	reT225DebuffGE   = regexp.MustCompile("减益数目大于等于\\s*(\\d+)\\s*个")
	reT225EveryAlly  = regexp.MustCompile("每\\s*(\\d+)\\s*次除自身外友方目标回合结束时")
	reT225EveryOwn   = regexp.MustCompile("每\\s*(\\d+)\\s*次自身回合结束时")
	reT225EveryCast  = regexp.MustCompile("每有\\s*(\\d+)\\s*名角色释放技能后")
	reT225ThrottleA  = regexp.MustCompile("每\\s*(\\d+)\\s*回合可触发")
	reT225ThrottleB  = regexp.MustCompile("分别每\\s*(\\d+)\\s*回合可触发")
	reT225ThrottleC  = regexp.MustCompile("该效果\\s*(\\d+)\\s*回合只能触发")
	reT225ShieldPct  = regexp.MustCompile("(\\d+(?:\\.\\d+)?)\\s*%\\s*自身最大生命值的")
	reT225DmgCurA    = regexp.MustCompile("造成\\s*(\\d+)\\s*%当前生命值")
	reT225DmgCurB    = regexp.MustCompile("造成其当前生命的\\s*(\\d+)\\s*%")
	reT225AtkStack   = regexp.MustCompile("提高自身\\s*(\\d+(?:\\.\\d+)?)\\s*%\\s*攻击力")
	reT225CritDmgPct = regexp.MustCompile("(\\d+(?:\\.\\d+)?)\\s*%\\s*暴击伤害")
	reT225Energy100  = regexp.MustCompile("能量(?:值)?(?:达到|等于)\\s*100")
	reT225HPFull     = regexp.MustCompile("生命为100%")
	reT225AllLow     = regexp.MustCompile("全体己方目标的生命比例均低于\\s*(\\d+)\\s*%")
	reT225FirstStart = regexp.MustCompile("首次回合开始")
	reT225ProbClean  = regexp.MustCompile("有\\s*(\\d+)\\s*%\\s*概率为自身清除\\s*(\\d+)\\s*个减益")
)

// t225ThrottleInterval 解析「每 N 回合 1 次」类节流（三种原文形变取 N）。
func t225ThrottleInterval(ovID, level int32) (int32, bool) {
	for _, re := range []*regexp.Regexp{reT225ThrottleB, reT225ThrottleA, reT225ThrottleC} {
		if v, ok := t114MatchInt(ovID, level, re); ok && v > 0 {
			return v, true
		}
	}
	return 0, false
}

// t225CleanseCount 解析净化数：all=true 表示全部（count<=0 传 ExecuteDispelLocked）。
func t225CleanseCount(ovID, level int32) (count int, all bool, ok bool) {
	for _, text := range t225Texts(ovID, level) {
		if reT225CleanseAll.FindString(text) != "" {
			return 0, true, true
		}
		if m := reT225CleanseN.FindStringSubmatch(text); m != nil {
			for _, g := range m[1:] {
				if g == "" {
					continue
				}
				if v, good := t114ParseInt(g); good && v > 0 {
					return int(v), false, true
				}
			}
		}
	}
	return 0, false, false
}

func t225ShieldMilli(ovID, level int32) (int32, bool) {
	for _, text := range t225Texts(ovID, level) {
		if m := reT225ShieldPct.FindStringSubmatch(text); m != nil && len(m) > 1 {
			if v := parseT12DecimalMilli(m[1]); v > 0 && v <= 100000 {
				return v, true
			}
		}
	}
	return 0, false
}

// t225PctMilli 解析文案百分点为 milli（5 → 5000，2.5 → 2500）。
func t225PctMilli(ovID, level int32, re *regexp.Regexp) (int32, bool) {
	for _, text := range t225Texts(ovID, level) {
		if m := re.FindStringSubmatch(text); m != nil {
			for _, g := range m[1:] {
				if g == "" {
					continue
				}
				if v := parseT12DecimalMilli(g); v > 0 && v <= 1000000 {
					return v, true
				}
			}
		}
	}
	return 0, false
}

// t225Texts 取 holder 技能原文（双源合并，与 t12Match 同源）。
func t225Texts(ovID, level int32) []string { return t12SkillTexts(ovID, level) }

// —— 回合分发入口（由 onActorTurnStart/EndLocked 调用，调用方持 e.mu） ——
// 值为 true 的 ov 具有已实现的回合边界子句；false/缺席的一律不碰（unknown 见 celltrace）。
var t225RoundOVs = map[int32]bool{
	15006002: true, 15006911: true, 15006912: true, 15006913: true, 15006914: true,
	15008104: true, 15008111: true, 15008112: true, 15008113: true, 15008114: true, 15010604: true,
	15014402: true, 15014702: true, 15014704: true, 15016463: true, 15017203: true, 15017677: true,
	15017678: true, 15017684: true, 15017688: true, 15017689: true, 15017698: true,
	15017699: true, 15018312: true, 15018313: true, 15018314: true, 15019115: true,
	15019702: true, 15019705: true, 15019708: true, 15019710: true, 15021811: true, 15021812: true, 15021813: true, 15021814: true,
	15022102: true, 15022105: true, 15022106: true, 15022113: true, 15022114: true,
	15100213: true, 15100214: true, 15100215: true, 15100407: true, 15100408: true,
	15100409: true, 15105905: true, 15106005: true, 15106105: true,
	15107009: true, 15107010: true, 15107011: true, 15107109: true,
	15107110: true, 15107111: true, 15107316: true, 15107317: true, 15107318: true,
	15110403: true, 15111202: true, 15111805: true, 15900310: true, 15900320: true,
	15900321: true, 15900719: true, 15900907: true,
}

func (e *CombatEngine) t225RoundDispatchLocked(actor *CombatFighter, isStart bool) {
	if e == nil || actor == nil {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			holder := team[pos]
			if holder == nil || holder.IsDead || len(holder.Skills) == 0 {
				continue
			}
			for _, sk := range holder.Skills {
				if sk == nil {
					continue
				}
				if !t225RoundOVs[sk.OverviewID] {
					continue
				}
				if isStart {
					e.t225RoundStartLocked(actor, holder, sk)
				} else {
					e.t225RoundEndLocked(actor, holder, sk)
				}
			}
		}
	}
	if !isStart {
		e.phase3bOnTurnEndLocked(actor)
		e.wave2T1OnTurnEndLocked(actor)
		e.wave2NpBOnTurnEndLocked(actor)
	}
}

func t225IsOwn(actor, holder *CombatFighter) bool { return actor == holder }

func t225IsFoe(actor, holder *CombatFighter) bool {
	return actor != nil && holder != nil && actor.Side != holder.Side
}

func t225IsAllyOther(actor, holder *CombatFighter) bool {
	return actor != nil && holder != nil && actor != holder && actor.Side == holder.Side
}

// —— 回合开始子句 ——
func (e *CombatEngine) t225RoundStartLocked(actor, holder *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || holder == nil || sk == nil || holder.IsDead {
		return
	}
	switch sk.OverviewID {
	case 15010604:
		e.t225Start10604(actor, holder, sk)
	case 15014702, 15014704:
		e.t225Start14702(actor, holder, sk)
	case 15016463:
		e.t225Start16463(actor, holder, sk)
	case 15017203:
		e.t225Start17203(actor, holder, sk)
	case 15021811, 15021812, 15021813, 15021814:
		e.t225Start21811(actor, holder, sk)
	case 15100407, 15100408, 15100409:
		e.t225Start151004(actor, holder, sk)
	case 15110403:
		e.t225Start151104(actor, holder, sk)
	case 15111202:
		e.t225Start151112(actor, holder, sk)
	case 15019702, 15019705, 15019708, 15019710:
		e.t225Start19702(actor, holder, sk)
	case 15022102, 15022105, 15022106:
		e.t225Start22102(actor, holder, sk)
	case 15008104, 15008111, 15008112, 15008113, 15008114:
		// 15008104（觉醒 S3）与专武形态 15008111..15008114 同构：敌方回合开始、
		// 自身持有破魔时推进自身 10%，无环境开关、唯一路径执行。
		e.t225Start08111(actor, holder, sk)
	case 15900907:
		e.t225Start15900907(actor, holder, sk)
	}
}

// t225Start10604：自身回合开始时，若有施放标记：清除标记；若防护罩生效，推进全体己方 10%。
func (e *CombatEngine) t225Start10604(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	if t225Count(holder, t225KeyCastBase) == 0 {
		return
	}
	t225Marks(holder)[t225KeyCastBase] = 0
	if !t35HasItemShow(holder, t225StShieldIS) {
		return
	}
	n, ok := t114MatchInt(sk.OverviewID, sk.SkillLevel, reT225PushStart)
	if !ok || n <= 0 {
		return
	}
	for _, pos := range combatPositions() {
		if a := e.fighterLocked(holder.Side, pos); a != nil && !a.IsDead {
			e.addProceedingLocked(a, float32(n)/100.0)
		}
	}
}

// t225Start14702：任意目标回合开始时，若霓影穿云未处于冷却中，获得可解除隐匿 1 回合。
// 霓影穿云即 bearer 自身 S2（15014702/15014704：initCD=0，lv1..6CD=7..5；冷却中不授予）。
func (e *CombatEngine) t225Start14702(actor, holder *CombatFighter, sk *CombatSkill) {
	ready := t225SkillInSet(holder, t225NiYing)
	if ready == nil || ready.CurrentCD > 0 {
		return
	}
	t225GrantStateExpect(e, holder, t225StHidden, 1, 1, BuffInfluenceStealth, "t225:14702:hidden")
}

// t225Start16463：自身回合开始时，若自身存在护盾值，清除全部减益并赋予攻击力大幅上升(40402106)和暴击率上升(50000009) 1 回合（D2-06）。
func (e *CombatEngine) t225Start16463(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	if holder.Shield <= 0 {
		return
	}
	e.ExecuteDispelLocked(holder, 2, 0)
	part04ApplyBuffDirect(e, holder, holder, 40402106, 1, "t225:15016463:atklarge")
	part04ApplyBuffDirect(e, holder, holder, 50000009, 1, "t225:15016463:critup")
}

// t225Start17203：自身回合开始时，若能量达到 100，清除 1 个减益并重置旌展附行云。
// 旌展附行云即 bearer 自身技能 15017203：重置自身该技能冷却。
func (e *CombatEngine) t225Start17203(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	has100 := false
	for _, text := range t225Texts(sk.OverviewID, sk.SkillLevel) {
		if reT225Energy100.FindString(text) != "" {
			has100 = true
			break
		}
	}
	if !has100 || holder.CP < 100 {
		return
	}
	e.ExecuteDispelLocked(holder, 2, 1)
	t225CDReset(holder, map[int32]bool{15017203: true})
}

// t225Start21811：自身回合开始时，若矫若游龙未处于冷却中，有 N% 概率清除 M 个减益。
func (e *CombatEngine) t225Start21811(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	ready := t225SkillInSet(holder, t225JiaoLong)
	if ready == nil || ready.CurrentCD > 0 {
		return
	}
	for _, text := range t225Texts(sk.OverviewID, sk.SkillLevel) {
		if m := reT225ProbClean.FindStringSubmatch(text); m != nil && len(m) > 2 {
			prob, ok1 := t114ParseInt(m[1])
			cnt, ok2 := t114ParseInt(m[2])
			if !ok1 || !ok2 || prob <= 0 || cnt <= 0 {
				continue
			}
			var triggered bool
			if t225RollForTest != nil {
				triggered = t225RollForTest(prob)
			} else {
				cause := fmt.Sprintf("t225:turn-start:%d:%d", e.roundStartTurnID, sk.OverviewID)
				triggered = e.SkillFWLiveLocked().rollPercentLocked(holder, prob, SkillFWRollAxisTrigger, cause, "t225:skill-description", 0)
			}
			if triggered {
				e.ExecuteDispelLocked(holder, 2, int(cnt))
			}
			return
		}
	}
}

// t225Start151004：自身首次回合开始时，减少全体己方角色行动条 20%。
// 持有人为敌方首领时「己方」按持有人口径（与 15006911 同规则），字面实现并钳制下限。
func (e *CombatEngine) t225Start151004(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	hasFirst := false
	for _, text := range t225Texts(sk.OverviewID, sk.SkillLevel) {
		if reT225FirstStart.FindString(text) != "" {
			hasFirst = true
			break
		}
	}
	if !hasFirst {
		return
	}
	if t225Count(holder, t225KeyFirst) != 0 {
		return
	}
	t225Marks(holder)[t225KeyFirst] = 1
	n, ok := t114MatchInt(sk.OverviewID, sk.SkillLevel, reT225CutN)
	if !ok || n <= 0 {
		return
	}
	for _, pos := range combatPositions() {
		if a := e.fighterLocked(holder.Side, pos); a != nil && !a.IsDead {
			e.addProceedingLocked(a, -float32(n)/100.0)
		}
	}
}

// t225Start151104：自身回合开始时，若存在减益，清除 1 个并获得攻击力上升 2 回合。
func (e *CombatEngine) t225Start151104(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	if t225CountDebuffs(holder) < 1 {
		return
	}
	e.ExecuteDispelLocked(holder, 2, 1)
	t225GrantStateExpect(e, holder, t225StAtkUp, 2, 1, t225InfAtkUp, "t225:15110403:atkup")
}

// t225Start151112：回合开始时（按自身口径），若自身生命为 100%，重置自我赦免冷却。
func (e *CombatEngine) t225Start151112(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	full := false
	for _, text := range t225Texts(sk.OverviewID, sk.SkillLevel) {
		if reT225HPFull.FindString(text) != "" {
			full = true
			break
		}
	}
	if !full {
		return
	}
	if holder.HP < holder.MaxHP {
		return
	}
	t225CDReset(holder, t225ZiWo)
}

// t225Start19702：任意目标回合开始时，按自身攻击力刷新防御加成（每 600 点 +5%，上限 35%）。
// 写入无图标 SkillAllDerived（而非可见增益 50001110），避免污染可见增益计数与驱散。
func (e *CombatEngine) t225Start19702(actor, holder *CombatFighter, sk *CombatSkill) {
	if holder == nil {
		return
	}
	atk := holder.EffectiveAtk()
	pct := (atk / 600) * 5
	if pct > 35 {
		pct = 35
	}
	t225ReplaceLabelBuff(e, holder, "t225:15019702:def")
	if pct <= 0 {
		t225SetSelfDerived(holder, "t225:15019702:def")
		return
	}
	t225SetSelfDerived(holder, "t225:15019702:def",
		AttrModifier{Enum: int32(config.BuffAttrDefVary), Value: pct * 10},
	)
}

// t225Start22102：自身回合开始时，若存在其他存活友军，清除 1 个减益。
func (e *CombatEngine) t225Start22102(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	team := e.teamForSideLocked(holder.Side)
	other := false
	for _, pos := range combatPositions() {
		a := team[pos]
		if a != nil && a != holder && !a.IsDead {
			other = true
			break
		}
	}
	if !other {
		return
	}
	e.ExecuteDispelLocked(holder, 2, 1)
}

// t225Start08111：敌方目标回合开始时，若自身携带破魔，推进自身行动条 10%。
func (e *CombatEngine) t225Start08111(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsFoe(actor, holder) {
		return
	}
	if !t35HasState(holder, t225StPomo) {
		return
	}
	n, ok := t114MatchInt(sk.OverviewID, sk.SkillLevel, reT225PushStart)
	if !ok || n <= 0 {
		return
	}
	e.addProceedingLocked(holder, float32(n)/100.0)
}

// t225Start15900907：自身回合开始时，按自身减益数降低暴击率（每层 -15%，无减益不挂）。
func (e *CombatEngine) t225Start15900907(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	t225ReplaceLabelBuff(e, holder, "t225:15900907:critdown")
	n := t225CountDebuffs(holder)
	if n <= 0 {
		return
	}
	spec := BuffSpecFromConfig(t225StCritUp, 0)
	if spec == nil {
		spec = &BuffSpec{StateID: t225StCritUp, Duration: 0}
	}
	spec.Mods = []AttrModifier{{Enum: int32(config.BuffAttrCrit), Value: -1500 * int32(n)}}
	spec.Label = "t225:15900907:critdown"
	spec.SourceSide = holder.Side
	spec.SourcePos = holder.Position
	e.applyBuffLocked(holder.Side, holder.Position, spec)
}

// t225FoeSide 持有人对侧阵营（与 teamForSideLocked 同口径：SideEnemy 走敌方表，其余走玩家表）。
func t225FoeSide(e *CombatEngine, holder *CombatFighter) UnitSide {
	if holder != nil && holder.Side == SideEnemy {
		if e != nil && e.playerSide != "" {
			return e.playerSide
		}
		if e != nil {
			return SidePlayerFor(e.UID)
		}
		return ""
	}
	return SideEnemy
}

// —— 回合结束子句 ——
func (e *CombatEngine) t225RoundEndLocked(actor, holder *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || holder == nil || sk == nil || holder.IsDead {
		return
	}
	switch sk.OverviewID {
	case 15006002:
		e.t225End06002(actor, holder, sk)
	case 15006911, 15006912, 15006913, 15006914:
		e.t225End069(actor, holder, sk)
	case 15008111, 15008112, 15008113, 15008114:
		e.t225End08111(actor, holder, sk)
	case 15014402:
		e.t225End14402(actor, holder, sk)
	case 15014704:
		e.t225End14704(actor, holder, sk)
	case 15017677:
		e.t225End17677(actor, holder, sk)
	case 15017678:
		e.t225End17678(actor, holder, sk)
	case 15017684, 15017688, 15017689:
		e.t225End1768488(actor, holder, sk)
	case 15017698, 15017699:
		e.t225End1769899(actor, holder, sk)
	case 15018312, 15018313, 15018314:
		e.t225End183(actor, holder, sk)
	case 15019115:
		e.t225End19115(actor, holder, sk)
	case 15021812, 15021813, 15021814:
		e.t225End218(actor, holder, sk)
	case 15022113, 15022114:
		e.t225End22113(actor, holder, sk)
	case 15100213, 15100214, 15100215, 15107009, 15107010, 15107011, 15107109, 15107110, 15107111:
		e.t225End15100(actor, holder, sk)
	case 15100407, 15100408, 15100409:
		e.t225End151004(actor, holder, sk)
	case 15105905, 15106005, 15106105:
		e.enemyCagePuppeteerRoundEndLocked(actor, holder, sk)
	case 15107316, 15107317, 15107318:
		e.t225End151073(actor, holder, sk)
	case 15111805:
		e.t225End151118(actor, holder, sk)
	case 15900310:
		e.t225End15900310(actor, holder, sk)
	case 15900320, 15900321:
		e.t225End15900320(actor, holder, sk)
	case 15900719:
		e.t225End15900719(actor, holder, sk)
	case 15900907:
		e.t225End15900907(actor, holder, sk)
	}
}

// t225End06002：敌方目标回合结束时，若自身生命低于 50%，每 2 回合触发：清除 2 减益 + 攻击上升。
func (e *CombatEngine) t225End06002(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsFoe(actor, holder) {
		return
	}
	th, ok := t225ThrottleInterval(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return
	}
	low, ok := t114MatchInt(sk.OverviewID, sk.SkillLevel, reT225HPBelow)
	if !ok || holder.HP*100 >= holder.MaxHP*low {
		return
	}
	key := t225KeyThrottle + 1
	if !t225ThrottleOK(holder, key, th, e.Round) {
		return
	}
	cnt, all, ok := t225CleanseCount(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return
	}
	t225ThrottleSet(holder, key, e.Round)
	if all {
		e.ExecuteDispelLocked(holder, 2, 0)
	} else {
		e.ExecuteDispelLocked(holder, 2, cnt)
	}
	t225GrantStateExpect(e, holder, t225StAtkUp, 2, 1, t225InfAtkUp, "t225:15006002:atkup")
}

// t225End069：除自身外友方目标回合结束计数（11/12 每 5 次，13/14 每 3 次）：置援助标记。
func (e *CombatEngine) t225End069(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsAllyOther(actor, holder) {
		return
	}
	n, ok := t114MatchInt(sk.OverviewID, sk.SkillLevel, reT225EveryAlly)
	if !ok || n <= 0 {
		return
	}
	key := t225KeyAllyEndBase + sk.OverviewID%100
	if t225Bump(holder, key)%n != 0 {
		return
	}
	t225Marks(holder)[t225KeyCastBase+sk.OverviewID%100] = 1
}

// t225AllyAidMark 供援助轴消费 15006911-14 的援助标记（-1=无此机制，0=无标记，1=有标记）。
func t225AllyAidMark(holder *CombatFighter, ovID int32) int32 {
	if holder == nil || holder.T225Marks == nil {
		return -1
	}
	switch ovID {
	case 15006911, 15006912, 15006913, 15006914:
		return holder.T225Marks[t225KeyCastBase+ovID%100]
	}
	return -1
}

// t225End08111：敌方目标回合结束时，若自身携带破魔，推进除自身外友军 5%。
func (e *CombatEngine) t225End08111(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsFoe(actor, holder) {
		return
	}
	if !t35HasState(holder, t225StPomo) {
		return
	}
	n, ok := t114MatchInt(sk.OverviewID, sk.SkillLevel, reT225PushEnd)
	if !ok || n <= 0 {
		return
	}
	pct := n
	for _, pos := range combatPositions() {
		if a := e.fighterLocked(holder.Side, pos); a != nil && a != holder && !a.IsDead {
			e.addProceedingLocked(a, float32(pct)/100.0)
		}
	}
}

// t225End14704：己方其他/敌方目标回合结束时，晖芒掠影冷却 -1（各自每 2 回合节流）。
func (e *CombatEngine) t225End14704(actor, holder *CombatFighter, sk *CombatSkill) {
	th, ok := t225ThrottleInterval(sk.OverviewID, sk.SkillLevel)
	if !ok {
		th = 2
	}
	if t225IsAllyOther(actor, holder) {
		key := t225KeyThrottle + 2
		if !t225ThrottleOK(holder, key, th, e.Round) {
			return
		}
		t225ThrottleSet(holder, key, e.Round)
		t225CDCut(holder, t225HuiMang, 1)
		return
	}
	if t225IsFoe(actor, holder) {
		key := t225KeyThrottle + 3
		if !t225ThrottleOK(holder, key, th, e.Round) {
			return
		}
		t225ThrottleSet(holder, key, e.Round)
		t225CDCut(holder, t225HuiMang, 1)
	}
}

// t225End17677：自身回合结束时轮流对 1-4 号位敌方目标造成 1 回合眩晕（走效果抵抗与免疫检定，D2-03）。
func (e *CombatEngine) t225End17677(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	key := t225KeyOwnEndBase + 77
	c := t225Bump(holder, key)
	pos := int32(1 + (c-1)%4)
	target := e.fighterLocked(t225FoeSide(e, holder), pos)
	if target == nil || target.IsDead {
		return
	}
	part04ApplyDebuffWithResist(e, holder, target, t225StStun, 1, 100, false, "t225:15017677:stun")
}

// t225End17678：自身回合结束轮流对 1-4 号位敌方目标造成 1 回合眩晕（过抵抗/免疫）；
// 任意目标回合结束时，若自身处于眩晕/宕机/技能干扰，解除对应控制并赋予 50176837（到下回合开始前受伤害 +50%，D2-03）。
func (e *CombatEngine) t225End17678(actor, holder *CombatFighter, sk *CombatSkill) {
	if t225IsOwn(actor, holder) {
		key := t225KeyOwnEndBase + 78
		c := t225Bump(holder, key)
		pos := int32(1 + (c-1)%4)
		if target := e.fighterLocked(t225FoeSide(e, holder), pos); target != nil && !target.IsDead {
			part04ApplyDebuffWithResist(e, holder, target, t225StStun, 1, 100, false, "t225:15017678:stun")
		}
	}
	if !bossAuditHasKrakenControl(holder) {
		return
	}
	e.bossAuditRemoveKrakenControlLocked(holder)
	part04ApplyBuffDirect(e, holder, holder, 50176837, 2, "boss:kraken:vuln")
}

// t225End1768488：两句拆分（原文两句不同轴）：
// 任意回合结束：88 有命中下降赋命中上升；89 有攻击/命中下降赋攻击+命中上升（无生命门）。
// 敌方回合结束 + 自身生命低于 50%：84/88/89 巨妖幻化冷却 -1（第二句）。
func (e *CombatEngine) t225End1768488(actor, holder *CombatFighter, sk *CombatSkill) {
	switch sk.OverviewID {
	case 15017688:
		if t225HasInfluence(holder, t225InfHitDown, t225StHitDown) {
			t225GrantStateExpect(e, holder, t225StHitUp, 2, 1, t225InfHitUp, "t225:15017688:hitup")
		}
	case 15017689:
		if t225HasInfluence(holder, t225InfAtkDown, t225StAtkDown) || t225HasInfluence(holder, t225InfHitDown, t225StHitDown) {
			t225GrantStateExpect(e, holder, t225StAtkUp, 2, 1, t225InfAtkUp, "t225:15017689:atkup")
			t225GrantStateExpect(e, holder, t225StHitUp, 2, 1, t225InfHitUp, "t225:15017689:hitup")
		}
	}
	if !t225IsFoe(actor, holder) {
		return
	}
	low, ok := t114MatchInt(sk.OverviewID, sk.SkillLevel, reT225HPBelow)
	if !ok || holder.MaxHP <= 0 || holder.HP*100 >= holder.MaxHP*low {
		return
	}
	t225CDCut(holder, t225JuYao, 1)
}

// t225End1769899：任意目标回合结束时：98 有命中下降赋予命中上升；99 有攻击/命中下降赋予攻击+命中上升。
func (e *CombatEngine) t225End1769899(actor, holder *CombatFighter, sk *CombatSkill) {
	switch sk.OverviewID {
	case 15017698:
		if t225HasInfluence(holder, t225InfHitDown, t225StHitDown) {
			t225GrantStateExpect(e, holder, t225StHitUp, 2, 1, t225InfHitUp, "t225:15017698:hitup")
		}
	case 15017699:
		if t225HasInfluence(holder, t225InfAtkDown, t225StAtkDown) || t225HasInfluence(holder, t225InfHitDown, t225StHitDown) {
			t225GrantStateExpect(e, holder, t225StAtkUp, 2, 1, t225InfAtkUp, "t225:15017699:atkup")
			t225GrantStateExpect(e, holder, t225StHitUp, 2, 1, t225InfHitUp, "t225:15017699:hitup")
		}
	}
}

// t225End183：自身回合结束时，获得自身最大生命值 10.5% 的防护罩 2 回合。
func (e *CombatEngine) t225End183(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	milli, ok := t225ShieldMilli(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return
	}
	maxHP := holder.EffectiveMaxHP()
	if maxHP <= 0 {
		return
	}
	val := int32(float64(maxHP)*float64(milli)/100000.0 + 0.5)
	spec := ShieldBuffSpec(t225ShieldState(), 2, val, "t225:150183:shield")
	e.applyBuffLocked(holder.Side, holder.Position, spec)
}

func t225ShieldState() int32 { return 50001320 }

// t225End19115：每 2 次自身回合结束时，推进自身行动条（队友 4+→20%，3→12%，≤2→5%）。
func (e *CombatEngine) t225End19115(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	n, ok := t114MatchInt(sk.OverviewID, sk.SkillLevel, reT225EveryOwn)
	if !ok || n <= 0 {
		return
	}
	key := t225KeyOwnEndBase + 15
	if t225Bump(holder, key)%n != 0 {
		return
	}
	team := e.teamForSideLocked(holder.Side)
	alive := int32(0)
	for _, pos := range combatPositions() {
		if a := team[pos]; a != nil && !a.IsDead {
			alive++
		}
	}
	push := int32(5)
	if alive >= 4 {
		push = 20
	} else if alive == 3 {
		push = 12
	}
	e.addProceedingLocked(holder, float32(push)/100.0)
}

// t225End218：自身回合结束时，若全体己方处于攻击力上升，推进自身 10%。
func (e *CombatEngine) t225End218(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	if !t225AlliesHaveItemShow(e, holder, 50999001) {
		return
	}
	n, ok := t114MatchInt(sk.OverviewID, sk.SkillLevel, reT225PushEnd)
	if !ok || n <= 0 {
		return
	}
	e.addProceedingLocked(holder, float32(n)/100.0)
}

// t225End22113：自身回合结束时，若全体己方生命比例均低于 50%，纯白幻梦冷却 -1。
func (e *CombatEngine) t225End22113(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	low, ok := t114MatchInt(sk.OverviewID, sk.SkillLevel, reT225AllLow)
	if !ok || low <= 0 {
		return
	}
	team := e.teamForSideLocked(holder.Side)
	any := false
	for _, pos := range combatPositions() {
		a := team[pos]
		if a == nil || a.IsDead || a.MaxHP <= 0 {
			continue
		}
		any = true
		if a.HP*100 >= a.MaxHP*low {
			return
		}
	}
	if !any {
		return
	}
	t225CDCut(holder, t225ChunBai, 1)
}

// t225End15100：任意目标回合结束时，若自身减益数达标（N 原文），清除 2 个减益。
func (e *CombatEngine) t225End15100(actor, holder *CombatFighter, sk *CombatSkill) {
	// A-P0-07：15100213..15 / 15107009..11 / 15107109..11 已由同总线上的 t239OnActorTurnEndLocked 独占，
	// 避免 8+ 减益时同一回合结束内先后触发两次各清 2 个（实清 4 个）。
	if _, ownedByT239 := t239SpecFor(sk.OverviewID, sk.SkillLevel); ownedByT239 {
		return
	}
	n, ok := t114MatchInt(sk.OverviewID, sk.SkillLevel, reT225DebuffGE)
	if !ok || n <= 0 {
		return
	}
	if t225CountDebuffs(holder) < int(n) {
		return
	}
	e.ExecuteDispelLocked(holder, 2, 2)
}

// t225End151004：自身回合结束时，推进除自身外攻击力最高的 1 名友军 10%/20%。
func (e *CombatEngine) t225End151004(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	n, ok := t114MatchInt(sk.OverviewID, sk.SkillLevel, reT225PushEnd)
	if !ok || n <= 0 {
		return
	}
	best := t225HighestAtkAllyExclSelf(e, holder)
	if best == nil {
		return
	}
	e.addProceedingLocked(best, float32(n)/100.0)
}

// t225End151073：敌方目标回合结束时，若敌方有减益，推进自身 10%。
func (e *CombatEngine) t225End151073(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsFoe(actor, holder) {
		return
	}
	if t225CountDebuffs(actor) < 1 {
		return
	}
	n, ok := t114MatchInt(sk.OverviewID, sk.SkillLevel, reT225PushEnd)
	if !ok || n <= 0 {
		return
	}
	e.addProceedingLocked(holder, float32(n)/100.0)
}

// t225End151118：自身回合结束时，对生命比例高于 50% 的敌方造成 20% 当前生命值伤害（贯穿）。
func (e *CombatEngine) t225End151118(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	foes := e.teamForSideLocked(t225FoeSide(e, holder))
	for _, pos := range combatPositions() {
		t := foes[pos]
		if t == nil || t.IsDead || t.MaxHP <= 0 {
			continue
		}
		if t.HP*100 <= t.MaxHP*50 {
			continue
		}
		pct, ok := t225PctMilli(sk.OverviewID, sk.SkillLevel, reT225DmgCurA)
		if !ok {
			continue
		}
		t225DirectDamageLocked(e, holder, t, pct)
	}
}

// t225End15900310：自身回合结束时，移除晨星叠加的暴击下降并清零层数。
func (e *CombatEngine) t225End15900310(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	t225ReplaceLabelBuff(e, holder, "t225:15900310:critdown")
	t225Marks(holder)[t225KeyCastBase+10] = 0
}

// t225End15900320：敌方目标回合结束时，若自身无防御下降，赋予攻击+速度上升 1 回合。
func (e *CombatEngine) t225End15900320(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsFoe(actor, holder) {
		return
	}
	if t225HasInfluence(holder, t225InfDefDown, t225StDefDown) || t35HasItemShow(holder, t225ItemDefDown) {
		return
	}
	t225GrantStateExpect(e, holder, t225StAtkUp, 1, 1, t225InfAtkUp, "t225:15900320:atkup")
	t225GrantStateExpect(e, holder, t225StSpdUp, 1, 1, t225InfSpdUp, "t225:15900320:spdup")
}

// t225End15900719：自身回合结束时，对生命比例高于 80% 的目标造成其当前生命 40% 的贯穿伤害。
func (e *CombatEngine) t225End15900719(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	gate, ok := t114MatchInt(sk.OverviewID, sk.SkillLevel, reT225HPAbove)
	if !ok || gate <= 0 {
		return
	}
	pct, ok := t225PctMilli(sk.OverviewID, sk.SkillLevel, reT225DmgCurB)
	if !ok {
		return
	}
	foes := e.teamForSideLocked(t225FoeSide(e, holder))
	for _, pos := range combatPositions() {
		t := foes[pos]
		if t == nil || t.IsDead || t.MaxHP <= 0 {
			continue
		}
		if t.HP*100 <= t.MaxHP*gate {
			continue
		}
		t225DirectDamageLocked(e, holder, t, pct)
	}
}

// t225End15900907：自身回合结束时，移除开回合挂的暴击下降并清空连击暴击率惩罚（D3-05）。
func (e *CombatEngine) t225End15900907(actor, holder *CombatFighter, sk *CombatSkill) {
	if !t225IsOwn(actor, holder) {
		return
	}
	t225ReplaceLabelBuff(e, holder, "t225:15900907:critdown")
	if st := e.part04RuntimeStateLocked(); st != nil {
		delete(st.critChainPenalty, part04Key(e, holder))
	}
}

// —— 共享小件 ——
// t225HasControl 目标是否处于眩晕/宕机（bsInfluence 5101/5102，常驻判定）。
func t225HasControl(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if b.StateID == t225StStun || b.StateID == 50999602 {
			return true
		}
		if mgr == nil {
			continue
		}
		if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil {
			if cfg.Influence == BuffInfluenceStun || cfg.Influence == BuffInfluenceDowntime {
				return true
			}
		}
	}
	return false
}

// t225RemoveControl 只移除眩晕/宕机类控制 buff（对应 15017678「解除对应状态」，不碰其它减益）。
func t225RemoveControl(e *CombatEngine, f *CombatFighter) {
	if e == nil || f == nil {
		return
	}
	mgr := config.GetConfigManager()
	e.removeFighterBuffsLocked(f, "t225_remove_control", func(b *CombatBuff) bool {
		if b.Duration <= 0 {
			return false
		}
		if b.StateID == t225StStun || b.StateID == 50999602 {
			return true
		}
		if mgr != nil {
			if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil {
				if cfg.Influence == BuffInfluenceStun || cfg.Influence == BuffInfluenceDowntime {
					return true
				}
			}
		}
		return false
	})
}

// t225ReplaceLabelBuff 按 label 移除本文件挂的同源 buff（叠层/开回合挂点的刷新与恢复）。
func t225ReplaceLabelBuff(e *CombatEngine, f *CombatFighter, label string) {
	if f == nil || label == "" {
		return
	}
	e.removeFighterBuffsLocked(f, "t225_replace_label", func(b *CombatBuff) bool {
		return b.Label == label
	})
}

// t225CDCut 目标技能冷却（限 set 内技能），下限 0。
func t225CDCut(f *CombatFighter, set map[int32]bool, n int32) {
	if f == nil || n <= 0 {
		return
	}
	for _, sk := range f.Skills {
		if sk == nil || !set[sk.OverviewID] {
			continue
		}
		if sk.CurrentCD > 0 {
			sk.CurrentCD -= n
			if sk.CurrentCD < 0 {
				sk.CurrentCD = 0
			}
		}
	}
}

// t225CDReset 重置目标技能冷却（set 内技能 CurrentCD=0）。
func t225CDReset(f *CombatFighter, set map[int32]bool) {
	if f == nil {
		return
	}
	for _, sk := range f.Skills {
		if sk == nil || !set[sk.OverviewID] {
			continue
		}
		sk.CurrentCD = 0
	}
}

// t225HighestAtkAllyExclSelf 除自身外攻击力最高的存活友军（15100407-09 口径）。
func t225HighestAtkAllyExclSelf(e *CombatEngine, holder *CombatFighter) *CombatFighter {
	if e == nil || holder == nil {
		return nil
	}
	team := e.teamForSideLocked(holder.Side)
	var best *CombatFighter
	for _, pos := range combatPositions() {
		a := team[pos]
		if a == nil || a == holder || a.IsDead {
			continue
		}
		if best == nil || a.EffectiveAtk() > best.EffectiveAtk() {
			best = a
		}
	}
	return best
}

// t225ShortenDebuffs 缩短有限减益 1 回合，到期移除；原永久实例保持不变。
func t225ShortenDebuffs(f *CombatFighter) {
	t225ShortenDebuffsLocked(nil, f)
}

func t225ShortenDebuffsLocked(e *CombatEngine, f *CombatFighter) {
	if f == nil {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	e.removeFighterBuffsLocked(f, "t225_shorten_debuff", func(b *CombatBuff) bool {
		if b.Duration <= 0 {
			return false
		}
		cfg, ok := mgr.GetBuffState(b.StateID)
		if ok && cfg != nil && cfg.Type != 3 && (cfg.Type == 2 || cfg.Type == 4 || isControlBuffState(b.StateID)) {
			b.Duration--
			return b.Duration == 0
		}
		return false
	})
}

// t225DirectDamageLocked 无视防御的当前生命百分比伤害（贯穿：不走减伤；护盾吸收、致死、宕机解除与伤害统计走统一链路）。
// [CALIBRATED-USER-AUTH-20261208] HOLD-ENG-05.
func t225DirectDamageLocked(e *CombatEngine, holder, target *CombatFighter, pctMilli int32) {
	if e == nil || holder == nil || target == nil || target.IsDead || pctMilli <= 0 {
		return
	}
	if target.HP <= 0 || target.EffectiveMaxHP() <= 0 {
		return
	}
	if e.damageNullifiedLocked(target) || e.supportDamageImmuneLocked(target) {
		return
	}
	dmg := int32(int64(target.HP) * int64(pctMilli) / 100000)
	if dmg < 1 {
		dmg = 1
	}
	hpBefore := target.HP
	shieldAbsorb, hpDmg := e.absorbShieldLocked(target, dmg, "t225_direct")
	loss := settleDamage(target.HP, hpDmg)
	hpDmg = loss.effective()
	if hpDmg > 0 {
		target.HP = loss.After
		if target.HP == 0 {
			wasAlive := !target.IsDead
			target.IsDead = true
			counted := e.registerKillLocked(target, wasAlive)
			e.finishDeathLocked(target, wasAlive, counted)
		} else {
			e.removeDowntimeOnDamageLocked(target)
		}
	}
	if dealt := shieldAbsorb + hpDmg; dealt > 0 {
		e.ensureDamageTelLocked().RecordDamage(holder, target, int64(dealt))
		e.ensureDamageTelLocked().UpdateDead(target, target.IsDead)
	}
	if shieldAbsorb > 0 && !target.IsDead {
		e.queueStageShieldSyncFallbackLocked(target)
	}
	damageTrace{
		Engine: e, Source: "t225_dmg", Actor: holder, Target: target, DmgType: DmgTypeOrdinary,
		Raw: dmg, ShieldAbsorb: shieldAbsorb, HpBefore: hpBefore, HpAfter: target.HP,
	}.emit()
}

// —— 受击计数子句（由 t12OnHitTriggersLocked 尾部调用；victim=受击者=holder） ——
var t225HitOVs = map[int32]bool{
	115000021: true,
	115000031: true,
	115000034: true,
	115000035: true,
	15102804:  true,
	15103303:  true,
	15901218:  true,
	15004684:  true, 15004685: true, 15006184: true, 15016698: true,
	15016997: true, 15016998: true, 15016999: true,
	15900320: true, 15900321: true,
}

func (e *CombatEngine) t225OnHitCountLocked(victim, attacker *CombatFighter, sk *CombatSkill, nTargets int) {
	if e == nil || victim == nil || victim.IsDead {
		return
	}
	for _, hsk := range victim.Skills {
		if hsk == nil || !t225HitOVs[hsk.OverviewID] {
			continue
		}
		switch hsk.OverviewID {
		case 15102804:
			e.t225Hit15102804(victim, attacker, hsk)
		case 15103303:
			e.t225Hit15103303(victim, attacker, hsk)
		case 15901218:
			e.t225Hit15901218(victim, attacker, sk, hsk)
		case 15004684, 15004685:
			e.t225Hit04685(victim, hsk)
		case 115000021:
			e.t225Hit021(victim, attacker, hsk)
		case 115000031:
			e.t225Hit031(victim, attacker, hsk)
		case 115000034:
			e.t225Hit034(victim, attacker, hsk)
		case 115000035:
			e.t225Hit035(victim, attacker, hsk)
		case 15006184:
			e.t225Hit06184(victim, hsk)
		case 15016698:
			e.t225Hit16698(victim, attacker, hsk)
		case 15016997, 15016998, 15016999:
			e.t225Hit1699x(victim, attacker, sk, hsk, nTargets)
		case 15900320, 15900321:
			e.t225Hit15900320(victim, attacker, hsk)
		}
	}
}

// t225Hit021 只把一次已提交的、真实落地的攻击视为一次“受到攻击”。
// SkillFW 会在同一 CastID 的多个伤害段/重复 observer dispatch 中多次进入
// t225OnHitCountLocked，故先按受击者记录 CastID；同一 CastID 只计一次。
// 额外行动、反击等新的 SkillFW cast 有自己的 CastID，仍会正常累计。
func (e *CombatEngine) t225Hit021(victim, attacker *CombatFighter, hsk *CombatSkill) {
	if e == nil || victim == nil || attacker == nil || hsk == nil || victim.IsDead {
		return
	}
	n, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225EveryHit)
	if !ok || n <= 0 {
		return
	}
	pct, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225PushN)
	if !ok || pct <= 0 {
		return
	}
	if !e.t225ClaimTrueAttackCast(victim, attacker, t225KeyHit021Cast, t225KeyHit021CastH) {
		return
	}
	if t225Bump(victim, t225KeyHitBase+6)%n != 0 {
		return
	}
	e.addProceedingLocked(victim, float32(pct)/100.0)
}

// t225Hit031：自身每受到 5 次真实攻击后，推进自身行动条 20%。
func (e *CombatEngine) t225Hit031(victim, attacker *CombatFighter, hsk *CombatSkill) {
	if e == nil || victim == nil || attacker == nil || hsk == nil || victim.IsDead {
		return
	}
	n, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225EveryHit)
	if !ok || n <= 0 {
		return
	}
	pct, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225PushN)
	if !ok || pct <= 0 {
		return
	}
	if !e.t225ClaimTrueAttackCast(victim, attacker, t225KeyHit031Cast, t225KeyHit031CastH) {
		return
	}
	if t225Bump(victim, t225KeyHitBase+31)%n != 0 {
		return
	}
	e.addProceedingLocked(victim, float32(pct)/100.0)
}

// t225Hit034：同一真实受击计数同时驱动第五次的推条与永久派生属性。
func (e *CombatEngine) t225Hit034(victim, attacker *CombatFighter, hsk *CombatSkill) {
	if e == nil || victim == nil || attacker == nil || hsk == nil || victim.IsDead {
		return
	}
	n, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225EveryHit)
	if !ok || n <= 0 {
		return
	}
	pct, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225PushN)
	if !ok || pct <= 0 {
		return
	}
	if !e.t225ClaimTrueAttackCast(victim, attacker, t225KeyHit034Cast, t225KeyHit034CastH) {
		return
	}
	if t225Bump(victim, t225KeyHitBase+34)%n != 0 {
		return
	}
	e.addProceedingLocked(victim, float32(pct)/100.0)
	e.t225AddSelfDerived(victim, "t225:115000034:hit-cycle",
		AttrModifier{Enum: int32(config.BuffAttrAtkVary), Value: 100},
		AttrModifier{Enum: int32(config.BuffAttrSpdVary), Value: 50},
		AttrModifier{Enum: SkillAllAttrGaugeKnockReduce, Value: 3},
		AttrModifier{Enum: int32(config.BuffAttrRes), Value: 40},
	)
}

// t225Hit035：每次真实受击累计，每第 8 次提升攻击 15% 与状态抗性 6%。
func (e *CombatEngine) t225Hit035(victim, attacker *CombatFighter, hsk *CombatSkill) {
	if e == nil || victim == nil || attacker == nil || hsk == nil || victim.IsDead {
		return
	}
	n, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225EveryHit)
	if !ok || n <= 0 {
		return
	}
	if !e.t225ClaimTrueAttackCast(victim, attacker, t225KeyHit035Cast, t225KeyHit035CastH) {
		return
	}
	if t225Bump(victim, t225KeyHitBase+35)%n != 0 {
		return
	}
	e.t225AddSelfDerived(victim, "t225:115000035:hit-cycle",
		AttrModifier{Enum: int32(config.BuffAttrAtkVary), Value: 150},
		AttrModifier{Enum: int32(config.BuffAttrRes), Value: 60},
	)
}

// t225SetSelfDerived 覆写（或清空）持有者自身指定 tag 的无图标派生修正（SkillAllDerived）。
func t225SetSelfDerived(f *CombatFighter, tag string, mods ...AttrModifier) {
	if f == nil || tag == "" {
		return
	}
	kept := f.SkillAllDerived[:0]
	for _, entry := range f.SkillAllDerived {
		if entry.Key.Tag == tag {
			continue
		}
		kept = append(kept, entry)
	}
	f.SkillAllDerived = kept
	if len(mods) > 0 {
		f.SkillAllDerived = append(f.SkillAllDerived, SkillAllDerivedAttr{
			Key:  SkillAllDerivedKey{Owner: f.skillFWActor, Tag: tag},
			Mods: append([]AttrModifier(nil), mods...),
		})
	}
}

func (e *CombatEngine) t225AddSelfDerived(victim *CombatFighter, tag string, mods ...AttrModifier) {
	if e == nil || victim == nil || victim.IsDead || tag == "" || len(mods) == 0 {
		return
	}
	victim.SkillAllDerived = append(victim.SkillAllDerived, SkillAllDerivedAttr{
		Key:  SkillAllDerivedKey{Owner: victim.skillFWActor, Tag: tag},
		Mods: append([]AttrModifier(nil), mods...),
	})
}

// t225ClaimTrueAttackCast 是受击计数族的真实 cast 去重门。
// SkillFW 会在同一 CastID 的多段伤害/重复 observer dispatch 中多次进入本入口；
// 每个规则保留自己的最近 CastID，因此多段命中只算一次，同一 cast 的重放也不再计入。
// 额外行动、反击等新 cast 会获得新 CastID，仍正常累计。
func (e *CombatEngine) t225ClaimTrueAttackCast(victim, attacker *CombatFighter, castKey, castHighKey int32) bool {
	if e == nil || victim == nil || attacker == nil || victim.IsDead || victim.Side == attacker.Side {
		return false
	}
	rt := e.SkillFWLiveLocked()
	if rt == nil || rt.currentResult == nil || len(rt.currentResult.HitFacts) == 0 {
		return false
	}
	fact := rt.currentResult.HitFacts[len(rt.currentResult.HitFacts)-1]
	if !fact.Attack || !fact.Landed || fact.Actor != attacker.skillFWActor || fact.Target != victim.skillFWActor {
		return false
	}
	castID := rt.currentResult.CastID
	if t225LastAttackCast(victim, castKey, castHighKey) == castID {
		return false
	}
	t225SetAttackCast(victim, castID, castKey, castHighKey)
	return true
}

func t225LastAttackCast(victim *CombatFighter, castKey, castHighKey int32) uint64 {
	if victim == nil || victim.T225Marks == nil {
		return 0
	}
	low, okLow := victim.T225Marks[castKey]
	high, okHigh := victim.T225Marks[castHighKey]
	if !okLow || !okHigh {
		return 0
	}
	return uint64(uint32(high))<<32 | uint64(uint32(low))
}

func t225SetAttackCast(victim *CombatFighter, castID uint64, castKey, castHighKey int32) {
	marks := t225Marks(victim)
	if marks == nil {
		return
	}
	marks[castKey] = int32(uint32(castID))
	marks[castHighKey] = int32(uint32(castID >> 32))
}

func t225SingleTargetAttack(sk *CombatSkill) bool {
	return sk != nil && sk.TargetAmount == 1
}

// t225Hit15901218：自身受到单体攻击后推进 15%。
// 只认 SkillFW 当前真实落地的 attack HitFact；TargetAmount 用于区分单体与群体，
// 同一 CastID 的多段命中只推进一次。原文没有固定状态，本条不创建状态。
func (e *CombatEngine) t225Hit15901218(victim, attacker *CombatFighter, attack *CombatSkill, hsk *CombatSkill) {
	if !t225SingleTargetAttack(attack) {
		return
	}
	pct, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225PushN)
	if !ok || pct <= 0 {
		return
	}
	if !e.t225ClaimTrueAttackCast(victim, attacker, t225KeyHitSingleCast, t225KeyHitSingleCastH) {
		return
	}
	e.addProceedingLocked(victim, float32(pct)/100.0)
}

// t225Hit15103303：每受到 3 次真实攻击，推进 50%。
// 阈值和推进量逐级读原文；同一 CastID 不因多段伤害重复累计。
func (e *CombatEngine) t225Hit15103303(victim, attacker *CombatFighter, hsk *CombatSkill) {
	n, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225EveryHit)
	if !ok || n <= 0 {
		return
	}
	pct, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225PushN)
	if !ok || pct <= 0 {
		return
	}
	if !e.t225ClaimTrueAttackCast(victim, attacker, t225KeyHitEveryThreeCast, t225KeyHitEveryThreeCastH) {
		return
	}
	if t225Bump(victim, t225KeyHitEveryThreeCount)%n != 0 {
		return
	}
	e.addProceedingLocked(victim, float32(pct)/100.0)
}

// t225Hit15102804：每当自身受到真实攻击，赋予 Desc2 50999001 的攻击力上升状态并推进 5%。
// 状态实例、时长、数值全部沿用 ActiveBuffSpecsForSkill 的现有默认；原文未写持续回合，
// 因此这里不另造时长，也不按多段命中重复施加或重复推进。
func (e *CombatEngine) t225Hit15102804(victim, attacker *CombatFighter, hsk *CombatSkill) {
	pct, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225PushN)
	if !ok || pct <= 0 {
		return
	}
	if !e.t225ClaimTrueAttackCast(victim, attacker, t225KeyHitSelfAtkUpCast, t225KeyHitSelfAtkUpCastH) {
		return
	}
	e.t296ApplyAttackedAtkUpLocked(victim, hsk.OverviewID, hsk.SkillLevel, "t225:15102804:atkup")
	e.addProceedingLocked(victim, float32(pct)/100.0)
}

var (
	reT225EveryHit         = regexp.MustCompile("每受到\\s*(\\d+)\\s*次攻击")
	reT225EveryNonBasicHit = regexp.MustCompile("每受到\\s*(\\d+)\\s*次非基础攻击")
)

// t225Hit04685：每受到 N 次攻击（15004685=4 / 15004684=8），获得修罗模式 1 回合
// （bsType=0 天然免驱散/无视不可强化门）：
//   - 50046042（bsInfluence=1001, buffItemShow=50046310, bsIcon=buff_shyura_unchanging）：客户端 6018 Roundendbs 可见图标与攻+30%/速+20% 属性修正；
//   - 50046310（buffItemShow=0 隐藏标记）：保留给 heroBatch06ShuraInMode 与既有状态门控兼容，不会在客户端产生重复图标。
func (e *CombatEngine) t225Hit04685(victim *CombatFighter, hsk *CombatSkill) {
	n, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225EveryHit)
	if !ok || n <= 0 {
		return
	}
	if t225Bump(victim, t225KeyHitBase+1)%n != 0 {
		return
	}
	t225GrantStateExpect(e, victim, t225StAshuraBoss, 1, 0, t225InfAshuraBoss, "t225:15004685:ashura_boss")
	t225GrantStateExpect(e, victim, t225StAshura, 1, 0, t225InfMixed20001, "t225:15004685:ashura")
}

// t225Hit06184：每受到 5 次攻击，获得 1 次额外回合。
func (e *CombatEngine) t225Hit06184(victim *CombatFighter, hsk *CombatSkill) {
	n, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225EveryHit)
	if !ok || n <= 0 {
		return
	}
	if t225Bump(victim, t225KeyHitBase+2)%n != 0 {
		return
	}
	e.t39QueueExtraTurnPostLocked(victim)
}

// t225Hit16698：每受到 6 次攻击，使用 2 技能进行追加攻击。
func (e *CombatEngine) t225Hit16698(victim, attacker *CombatFighter, hsk *CombatSkill) {
	n, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225EveryHit)
	if !ok || n <= 0 {
		return
	}
	if t225Bump(victim, t225KeyHitBase+3)%n != 0 {
		return
	}
	if attacker == nil || attacker.IsDead {
		return
	}
	slot := int32(0)
	for s, sk := range victim.Skills {
		if sk != nil && !sk.IsPassive && sk.SkillPos == 2 {
			if slot == 0 || s < slot {
				slot = s
			}
		}
	}
	if slot == 0 {
		return
	}
	e.t35RunExtraLocked(t35ExtraReq{actor: victim.ID, actorRef: t35ActorRefForEngineLocked(e, victim), actorRefRequired: true, slot: slot, targetPos: attacker.Position,
		key: t35EventKey("t225:16698", victim.ID, attacker.ID)})
}

// t225Hit1699x：每受到 4 次非基础攻击的单体攻击，降低攻击者防御 2 回合。
func (e *CombatEngine) t225Hit1699x(victim, attacker *CombatFighter, atkSk, hsk *CombatSkill, nTargets int) {
	n, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225EveryNonBasicHit)
	if !ok || n <= 0 {
		return
	}
	if atkSk == nil || atkSk.IsPassive || atkSk.SkillPos == 1 {
		return
	}
	if nTargets != 1 {
		return
	}
	if attacker == nil || attacker.IsDead {
		return
	}
	if t225Bump(victim, t225KeyHitBase+4)%n != 0 {
		return
	}
	// 15016997..15016999 原文：每受到4次非基础攻击的单体攻击后，赋予自身 防御力下降 状态，持续 2 回合。
	t225GrantStateExpect(e, victim, t225StDefDown, 2, 2, t225InfDefDown, "t225:1501699x:defdown")
}

// t225Hit15900320：每受到 4 次（321 为 3 次）攻击，缩短自身减益 1 回合。
func (e *CombatEngine) t225Hit15900320(victim, attacker *CombatFighter, hsk *CombatSkill) {
	n, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225EveryHit)
	if !ok || n <= 0 {
		return
	}
	if t225Bump(victim, t225KeyHitBase+5)%n != 0 {
		return
	}
	t225ShortenDebuffsLocked(e, victim)
}

// —— 施放观测子句（由 engine_skill.go 施放点调用；调用方已保证 !isExtraAction） ——
var t225CastOVs = map[int32]bool{
	15010604: true, 15014002: true, 15014004: true,
	15107316: true, 15107317: true, 15107318: true, 15900310: true,
}

func (e *CombatEngine) t225OnCastLocked(caster *CombatFighter, sk *CombatSkill) {
	if e == nil || caster == nil || caster.IsDead || sk == nil {
		return
	}
	isAttack := sk.BoxType == 1
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			holder := team[pos]
			if holder == nil || holder.IsDead || len(holder.Skills) == 0 {
				continue
			}
			for _, hsk := range holder.Skills {
				if hsk == nil || !t225CastOVs[hsk.OverviewID] {
					continue
				}
				switch hsk.OverviewID {
				case 15010604:
					if holder == caster {
						t225Marks(holder)[t225KeyCastBase] = 1
					}
				case 15014002, 15014004:
					e.t225Cast14002(holder, caster, hsk, sk, isAttack)
				case 15107316, 15107317, 15107318:
					e.t225Cast151073(holder, hsk)
				case 15900310:
					e.t225Cast15900310(holder, caster, hsk, sk)
				}
			}
		}
	}
}

// t225Cast14002：自身使用攻击技能后叠层（+N% 攻击 / +M% 暴伤，上限 4 层）；队友攻击后推进自身。
func (e *CombatEngine) t225Cast14002(holder, caster *CombatFighter, hsk, castSk *CombatSkill, isAttack bool) {
	if !isAttack {
		return
	}
	if holder == caster {
		atkMilli, ok1 := t225PctMilli(hsk.OverviewID, hsk.SkillLevel, reT225AtkStack)
		critMilli, ok2 := t225PctMilli(hsk.OverviewID, hsk.SkillLevel, reT225CritDmgPct)
		if !ok1 && !ok2 {
			return
		}
		key := t225KeyStackBase + 1
		layers := t225Count(holder, key) + 1
		if layers > 4 {
			layers = 4
		}
		t225Marks(holder)[key] = layers
		t225ReplaceLabelBuff(e, holder, "t225:15014002:stack")
		mods := []AttrModifier{}
		if ok1 {
			mods = append(mods, AttrModifier{Enum: int32(config.BuffAttrAtkVary), Value: atkMilli / 100 * layers})
		}
		if ok2 {
			mods = append(mods, AttrModifier{Enum: int32(config.BuffAttrCritMul), Value: critMilli / 100 * layers})
		}
		// 写入无图标 SkillAllDerived（而非可见增益 50001310），避免污染可见增益计数与驱散。
		t225SetSelfDerived(holder, "t225:15014002:atk", mods...)
		return
	}
	if caster.Side != holder.Side {
		return
	}
	n, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225PushN)
	if !ok || n <= 0 {
		return
	}
	e.addProceedingLocked(holder, float32(n)/100.0)
}

// t225Cast151073：任意角色释放技能后计数；每 N 次：猫球炸弹可用则追加，不可用则全体冷却 -1。
func (e *CombatEngine) t225Cast151073(holder *CombatFighter, hsk *CombatSkill) {
	n, ok := t114MatchInt(hsk.OverviewID, hsk.SkillLevel, reT225EveryCast)
	if !ok || n <= 0 {
		return
	}
	key := t225KeyCastBase + 73
	if t225Bump(holder, key)%n != 0 {
		return
	}
	slot := t225SkillSlot(holder, t225MaoQiu)
	if slot != 0 {
		if csk := holder.Skills[slot]; csk != nil && csk.CurrentCD <= 0 {
			target := t225FirstLiveFoe(e, holder)
			if target != nil {
				e.t35RunExtraLocked(t35ExtraReq{actor: holder.ID, actorRef: t35ActorRefForEngineLocked(e, holder), actorRefRequired: true, slot: slot, targetPos: target.Position,
					key: t35EventKey("t225:151073", holder.ID, target.ID)})
				return
			}
		}
	}
	t12ReduceAllCooldownsLocked(holder, 1)
}

// t225Cast15900310：自身使用晨星黯淡之时后，叠层并降低 20%/层暴击率（回合结束恢复）。
func (e *CombatEngine) t225Cast15900310(holder, caster *CombatFighter, hsk, castSk *CombatSkill) {
	if holder != caster {
		return
	}
	if castSk == nil || !t225ChenXing[castSk.OverviewID] {
		return
	}
	key := t225KeyCastBase + 10
	layers := t225Count(holder, key) + 1
	t225Marks(holder)[key] = layers
	t225ReplaceLabelBuff(e, holder, "t225:15900310:critdown")
	spec := BuffSpecFromConfig(t225StCritUp, 0)
	if spec == nil {
		spec = &BuffSpec{StateID: t225StCritUp, Duration: 0}
	}
	spec.Mods = []AttrModifier{{Enum: int32(config.BuffAttrCrit), Value: -2000 * layers}}
	spec.Label = "t225:15900310:critdown"
	spec.SourceSide = holder.Side
	spec.SourcePos = holder.Position
	e.applyBuffLocked(holder.Side, holder.Position, spec)
}

// t225FirstLiveFoe 持有人敌对阵营第一个存活目标（确定性：combatPositions 升序）。
func t225FirstLiveFoe(e *CombatEngine, holder *CombatFighter) *CombatFighter {
	if e == nil || holder == nil {
		return nil
	}
	foes := e.teamForSideLocked(t225FoeSide(e, holder))
	for _, pos := range combatPositions() {
		if t := foes[pos]; t != nil && !t.IsDead {
			return t
		}
	}
	return nil
}
