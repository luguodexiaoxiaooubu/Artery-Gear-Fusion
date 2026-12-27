package combat

// t25：15021904〈夜烬骑士辉锑骑士1技能觉醒〉的**条件目标域 + 倍率/段**选择。
//
// 原文（lane05/runtime/i18n_all_shards.lua:32212-32217，L1..L6 同句，只列 L1）：
//
//	对单体敌方目标造成 53% 攻击力+6.4% 自身最大生命值的伤害，有 25% 概率造成〈攻击力下降〉
//	状态，持续 1 回合。若自身能量小于 60，本技能强化为群体攻击，并为自身增加 5 点能量，
//	若敌方目标数量大于 2 名，额外为自身增加 5 点能量。
//
// 配表（client_dump/configs_lua/SkilloverviewData_Xls.lua:1359，L1..L6 同构）：
//
//	level1={11021940,11021910}  每级给**两套互斥 sum**（不是叠加）：
//	  · 1102194x「1技能觉醒追加-使用2技能表现」targetOnly=0 / targetAmount=-1
//	    → branch 1302194x → Skills={12021920}，SkillsSeg={0.5,0.5}
//	  · 1102191x 基础单体                         targetOnly=1 / targetAmount=1
//	    → branch 1302191x → Skills={12021910}，SkillsSeg={0.5,0.5}
//	（SkillsumData_Xls.lua:4538-4555 / SkillbranchData_Xls.lua:4603-4620 原表；L1 与 L6 只差 id 尾号）
//
// config.ResolveSkill（config/skill.go:1415-1436）取**首套** sum 定形态/目标池，再把**每一套**
// 的段表 append 进 Rates，于是 15021904 的解析结果是「恒全体 + 4 段 + 段和 2.0」：
//
//	实测（t25 探针）L1/L6：targetAmount=-1 targetOnly=0 sum=11021940 rates=[0.5 0.5 0.5 0.5] segSumRaw=2.0
//
// 这个解析结果有两条真实后果，本文件一并修掉：
//  1. 目标域：任何能量都打全体；原文只在「能量小于 60」时才强化为群体攻击。
//  2. 倍率：段和 2.0 让伤害在原文公式上再乘 2（实测 L1 CP50 每目标 185873，≈ 100000 atk × 2.0 × 减免 0.929），
//     并且 t115 原文混合公式门（stat_scale.go「段和≈1」不变量）因此整条拒用 —— 原文
//     「53% 攻击力 + 6.4% 自身最大生命值」根本没被消费（探针：statScale applied=true selfHPMixed=true
//     atk=0.53 maxhp=0.064，但伤害走的是 atk × Σrates）。
//
// 本文件只做一件事：在**本次施放**里按原文条件二选一，并把**选中 branch 自己的段和**交给原文公式门。
// 纪律与 t229/t255/t284 完全同口径：
//   - 不复制技能对象、不改 sk 任何字段（sk 是槽位指针，副本会丢冷却/充能/行动权的有状态写，t219 R1）；
//     只返回一份只读快照，由 engine_skill.go 覆写本次施放的 locals（rates/amount/targetOnly）
//     与本次 res 的 SkillSumID/SkillBranchID（协议每个 stage 只有一个 sumid/branchid，Msg.proto:650-656）。
//   - 判据时点在**目标池生成与段结算之前**（engine_skill.go 覆写点早于 TargetPoolForBoxType/SelectSkillTargets），
//     不做「先按全体取目标再截断」——那样会留下错误的 sum 段表与倍率。
//   - 段和传的是**选中 branch 自己的 SkillsSeg 求和**（两套都是 1.0），不是在 2.0 上做归一化，
//     也不是无条件把两套 sum 叠起来。
//   - 能量条件只取**一次**快照（调用方在施放判定点算好 strong 传进来），目标域与下方 +5/+5 能量句
//     共用同一个值，两次判定之间即使发生充能也不会口径不一致。
//
// 未知（保持未知，不当已证）：
//   - 「强化为群体攻击」时每个目标是否仍吃完整 53%+6.4% 公式（原文只写强化目标域，未写分摊/衰减）；
//     当前按「同一公式 × 每个目标」处理，与原文措辞一致，但不宣称已证实。
//   - 施放判定的具体时刻（起手/选目标前）是推断；与能量句共用同一快照是口径纪律，不是原证。

import (
	"fmt"
	"log"
	"sync"

	"server/config"
)

const (
	// h05PrishiaS1AwakenSkill 普莉西亚（10000219）1 技能觉醒。
	h05PrishiaS1AwakenSkill int32 = 15021904
	// meiyingS3Skill 梅莺（10000172）3 技能：配表每级给双 sum（[1101725x, 1101723x]），
	// 分别对应 100 CP 强化与常规形态，每次施放只走单套 [0.2×5]（SegSum=1.0）。
	meiyingS3Skill int32 = 15017203
)

// meiyingS3BranchGate 为梅莺 S3（15017203）在目标池与公式结算前按本次是否满 100 CP
// 选择单套 sum/branch（单套 SkillsSeg=[0.2×5]、SegSum=1.0），从而让 stat_scale.go 自动按
// 原文 ATK% + MaxHP% 混合公式结算，不再将双 sum 拼接成 10 段 SegSumRaw=2.0。
func meiyingS3BranchGate(actor *CombatFighter, sk *CombatSkill) (h05TargetGate, bool) {
	if actor == nil || sk == nil || sk.OverviewID != meiyingS3Skill || actor.IsDead {
		return h05TargetGate{}, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return h05TargetGate{}, false
	}
	ov, ok := mgr.GetSkillOverview(sk.OverviewID)
	if !ok || ov == nil {
		return h05TargetGate{}, false
	}
	lv := sk.SkillLevel
	if lv < 1 || lv > ov.MaxLevel || lv > 6 {
		return h05TargetGate{}, false
	}
	sums := ov.Level(lv)
	if len(sums) < 2 {
		return h05TargetGate{}, false
	}
	strong := actor.CP >= 100
	pick := sums[1] // 常规形态 1101723x
	if strong {
		pick = sums[0] // 100 CP 强化形态 1101725x
	}
	sum, ok := mgr.GetSkillSum(pick)
	if !ok || sum == nil {
		return h05TargetGate{}, false
	}
	br, ok := mgr.GetSkillBranch(sum.FloorBranch)
	if !ok || br == nil || len(br.SkillsSeg) == 0 {
		return h05TargetGate{}, false
	}
	rates := make([]float64, len(br.SkillsSeg))
	copy(rates, br.SkillsSeg)
	segSum := 0.0
	for _, v := range rates {
		segSum += v
	}
	if segSum <= 0 {
		return h05TargetGate{}, false
	}
	return h05TargetGate{
		Rates:      rates,
		Amount:     sum.TargetAmount,
		TargetOnly: sum.TargetOnly,
		SumID:      pick,
		BranchID:   sum.FloorBranch,
		SegSum:     segSum,
		Strong:     strong,
	}, true
}

// h05TargetGate 是本次施放选中的形态快照（只读，不含任何状态写）。
type h05TargetGate struct {
	Rates      []float64 // 选中 sum 的 branch 段表（配表 SkillsSeg 原值，已拷贝）
	Amount     int32     // 选中 sum 的 targetAmount（-1 全体 / 1 单体）
	TargetOnly int32     // 选中 sum 的 targetOnly
	SumID      int32     // 选中 sum 的 id（只写本次 res.SkillSumID）
	BranchID   int32     // 选中 sum 的 floorBranch（只写本次 res.SkillBranchID）
	SegSum     float64   // 选中 branch 自己的段和（喂给原文公式门的第 3 条不变量）
	Strong     bool      // 本次是否为强化形态（能量 < 60），供能量句复用同一快照
}

// h05PrishiaS1AwakenTargetGate 为本次施放选出形态。
//
// strong 由调用方在施放判定点用 H05PrishiaS1AwakenStrong(actor) 取一次快照后传入。
// ok=false 表示「本次不接管」：开关不需要（条件是原文明示，不作运维开关）、不在名单、
// 等级非法、配表取不到、或两套 sum 的结构不是「恰好一套群体 + 恰好一套单体」时，
// 一律 fail-open 回落到改动前行为（叠加口径），失败方向绝不半途改一半。
func h05PrishiaS1AwakenTargetGate(actor *CombatFighter, sk *CombatSkill, strong bool) (h05TargetGate, bool) {
	if actor == nil || sk == nil || sk.OverviewID != h05PrishiaS1AwakenSkill || actor.IsDead {
		return h05TargetGate{}, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return h05TargetGate{}, false
	}
	ov, ok := mgr.GetSkillOverview(sk.OverviewID)
	if !ok || ov == nil {
		h05GateWarnOnce("ov", sk.SkillLevel, "取不到 Skilloverview %d", sk.OverviewID)
		return h05TargetGate{}, false
	}
	lv := sk.SkillLevel
	if lv < 1 || lv > ov.MaxLevel || lv > 6 {
		// 越级/0 级只会取到别级的装配，不猜（原文只到 L6，配表 maxLevel=6）。
		h05GateWarnOnce("lv", lv, "L%d 不在 1..min(maxLevel=%d,6) 内", lv, ov.MaxLevel)
		return h05TargetGate{}, false
	}
	var groupSum, singleSum int32
	n := 0
	for _, sumID := range ov.Level(lv) {
		sum, ok := mgr.GetSkillSum(sumID)
		if !ok || sum == nil {
			continue
		}
		n++
		switch {
		case sum.TargetOnly == 0 && sum.TargetAmount == -1:
			if groupSum != 0 {
				h05GateWarnOnce("grp", lv, "L%d 出现第二套群体 sum（%d 与 %d），结构不符不猜", lv, groupSum, sumID)
				return h05TargetGate{}, false
			}
			groupSum = sumID
		case sum.TargetOnly == 1 && sum.TargetAmount == 1:
			if singleSum != 0 {
				h05GateWarnOnce("sgl", lv, "L%d 出现第二套单体 sum（%d 与 %d），结构不符不猜", lv, singleSum, sumID)
				return h05TargetGate{}, false
			}
			singleSum = sumID
		default:
			h05GateWarnOnce("shape", lv, "L%d sum %d 形态既非群体也非单体（targetOnly=%d targetAmount=%d）",
				lv, sumID, sum.TargetOnly, sum.TargetAmount)
			return h05TargetGate{}, false
		}
	}
	if n != 2 || groupSum == 0 || singleSum == 0 {
		h05GateWarnOnce("pair", lv, "L%d 未取到恰好一对（群体=%d 单体=%d 共 %d 套），fail-open 保持旧叠加口径",
			lv, groupSum, singleSum, n)
		return h05TargetGate{}, false
	}
	pick := singleSum
	if strong {
		pick = groupSum
	}
	sum, ok := mgr.GetSkillSum(pick)
	if !ok || sum == nil {
		h05GateWarnOnce("sum", lv, "L%d 选中 sum %d 取不到行", lv, pick)
		return h05TargetGate{}, false
	}
	br, ok := mgr.GetSkillBranch(sum.FloorBranch)
	if !ok || br == nil || len(br.SkillsSeg) == 0 {
		h05GateWarnOnce("branch", lv, "L%d 选中 sum %d 的 branch %d 无段表", lv, pick, sum.FloorBranch)
		return h05TargetGate{}, false
	}
	rates := make([]float64, len(br.SkillsSeg))
	copy(rates, br.SkillsSeg)
	segSum := 0.0
	for _, v := range rates {
		segSum += v
	}
	if segSum <= 0 {
		h05GateWarnOnce("segsum", lv, "L%d 选中 branch %d 段和=%.6f", lv, sum.FloorBranch, segSum)
		return h05TargetGate{}, false
	}
	return h05TargetGate{
		Rates:      rates,
		Amount:     sum.TargetAmount,
		TargetOnly: sum.TargetOnly,
		SumID:      pick,
		BranchID:   sum.FloorBranch,
		SegSum:     segSum,
		Strong:     strong,
	}, true
}

var (
	h05GateWarnMu   sync.Mutex
	h05GateWarnSeen = map[string]struct{}{}
)

// h05GateWarnOnce 让 fail-open 原因每次（原因×等级）只记一条，避免每回合刷屏。
func h05GateWarnOnce(key string, lv int32, format string, args ...any) {
	k := fmt.Sprintf("t25-%s-%d", key, lv)
	h05GateWarnMu.Lock()
	if _, seen := h05GateWarnSeen[k]; seen {
		h05GateWarnMu.Unlock()
		return
	}
	h05GateWarnSeen[k] = struct{}{}
	h05GateWarnMu.Unlock()
	log.Printf("[COMBAT] 15021904 目标域选择 fail-open: "+format, args...)
}
