package combat

// t229：15002701「星辰暴君 / 绽放星光」双形态互斥选择。
//
// 原文（work/device_lua_all/I18nData_Xls.lua，Skilloverview_lvNDesc_15002701，六级同构）：
//
//	艾莉卡使用「星辰暴君」发射光粒子流，对单体敌方目标造成 76.3% 攻击力的伤害，
//	有 25% 的概率解除目标 1 个增益状态。若自身存在增益状态，则使用「绽放星光」变为全体攻击。
//
// 配表（SkilloverviewData 15002701 levelN）每个合法等级给两个 sum：
//   - 全体「绽放星光」1100272x：targetOnly=0 / targetAmount=-1，branch 1300272x 段表 {0.2 x5}；
//   - 单体「星辰暴君」1100271x：targetOnly=1 / targetAmount=1，branch 1300271x 段表 {0.5,0.5}。
// 两形态各自段和都是 1.0。config.ResolveSkill（config/skill.go:1274-1295）会取**第一个** sum
// 定目标池、再把**每个** sum 的段表 append 进 Rates ⇒ 段和 2.0、恒全体、每目标恰为原文 2 倍，
// 且注入/移除增益行为完全不变（t212 FORM_CONTRACT.md §4.2 实测矩阵）。
//
// 本文件只做一件事：在**本次施放**里二选一，且只改本次施放的局部量。
//   - 不复制技能对象（t219 R1 否决副本方案）：sk 是槽位指针，下游冷却/充能/行动权全用它，
//     副本会丢有状态写。这里只返回一份只读选择，由 engine_skill.go 覆写 locals
//     rates/amount/targetOnly 与本次 res 的 SkillSumID/SkillBranchID；sk 一个字段都不动。
//   - 一次施放只判一次，判据时点在目标池选择之前（t219 R2）：协议每个 stage 只有一个
//     sumid/branchid（Msg.proto:650-656），逐目标换形态在数据结构上不可表达。
//   - 不改 config/skill.go 的多 sum 累加公共逻辑，因此其余 97 条多 sum 技能行为零变化。
//
// 未证（保持未知，不当已证）：
//   - U2：「增益状态」是否等价于 BuffstateData.bsType==1（配表无字段承载，只有 control_dispel.go:259
//     的注释与 50000371/40901302 实测支持）；bsType==3 全表仅 1 行未明。
//   - U3：判定时点取「本次施放起手、选目标之前」是推断；原文只写「若自身存在」。
//   - U1：原文「有 25% 的概率解除目标 1 个增益状态」——B02-G04 已实装
//     （skills_batch02_lane04.go b02L04EricaS1DispelLocked，逐级原文取概率与个数，
//     对本次实际伤害目标各自掷骰）；本文件仍只管形态选择，不碰驱散。
//   - U4：其余 97 条多 sum 技能是否也该形态互斥未验证，本文件不覆盖、不加名单。
//   - 未在真机/多波次验证客户端播段（客户端按 stage 的 branch 段表切 FinalValue，见 4.3 核对单）。
//
// 回滚（B02-G04 后）：AGF_FORM_SPLIT_2701=0/false/no/off/n/disable/disabled ⇒ 整段跳过，
// 回到改动前行为（段和 2.0、恒全体——该口径与原文冲突，只作复现用）；未设置=开启。
// 名单里删掉 15002701 这一行即彻底移除该技能的特殊路径。

import (
	"server/config"
)

// FormSplitEnvKey 是双形态互斥选择的显式启停开关（t229 / t219 R3）。
//
// 沿用 AGF 既有「显式启用」矩阵（对齐 t197/t201）：只有 1/true/on/yes 才算开启，
// 大小写不敏感、忽略首尾空白；未设置、空串、0、false、off、no、disable、拼错、杂值一律关闭。
// 逐次读环境变量、不做任何缓存，因此同进程内切换立即生效（测试覆盖六步切换）。
const FormSplitEnvKey = "AGF_FORM_SPLIT_2701"

// formSplitOverviewIDs 是白名单：**只有 15002701**。
// 其余 97 条多 sum 技能（15 条不同目标池、83 条同池）一行都不加（t212 §3、t219 R5）。
var formSplitOverviewIDs = map[int32]bool{
	15002701: true, // AG 10000027 槽 1「星辰暴君 / 绽放星光」，maxLevel=6
}

// formChoice 是本次施放选中的形态（只读快照，不含任何指针/状态写）。
type formChoice struct {
	Rates      []float64 // 选中形态的段表（配表 SkillsSeg 原值，不改数值）
	Amount     int32     // 选中形态的 targetAmount（-1 全体 / 1 单体）
	TargetOnly int32     // 选中形态的 targetOnly
	SumID      int32     // 选中形态的 Skillsum id（只写本次 res.SkillSumID）
	BranchID   int32     // 选中形态的 Skillbranch id（只写本次 res.SkillBranchID）
}

// FormSplitEnabled 判断本次施放是否启用双形态互斥选择（默认开启、可显式关闭，无缓存）。
//
// B02-G04 语义翻转（附证据）：t229 落地时按 t197/t201「显式启用制」默认关闭，
// 但关闭态的行为是**配表两个 sum 的段表被首尾累加**——段和 2.0、恒全体、每目标恰为原文 2 倍
// （t229 文件头已写明「实测矩阵」），与原文「单体 76.3% 攻击力，若自身存在增益状态则变为全体攻击」
// 明确冲突。原版明确规则优先于旧默认值，故改为默认开启；保留 0/false/no/off/n/disable/disabled
// 的显式关闭口径，供需要复现旧叠加行为时回滚（每次现读环境变量，不做启动快照）。
func FormSplitEnabled() bool {
	return envSwitchFormSplit2701.enabled()
}

// selfHasGainBuff 判断施法者身上是否存在**增益**状态。
//
// 判据（推断，见文件头 U2）：逐实例查 BuffstateData.bsType，Type==1 才算增益，0/2/3 一律不算。
// 禁止用 len(Buffs)>0 / HasAnyBuff / label 猜测：艾莉卡基线自带两个被动 50027210/50027220，
// 它们的 bsType==0，按「有任意 buff」判会恒真、永远只走全体形态（t212 §7 已证否）。
func selfHasGainBuff(caster *CombatFighter) bool {
	if caster == nil {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range caster.Buffs {
		if b == nil {
			continue
		}
		st, ok := mgr.GetBuffState(b.StateID)
		if !ok || st == nil {
			continue
		}
		if st.Type == 1 {
			return true
		}
	}
	return false
}

// formSelectForCast 为本次施放选出形态。ok=false 表示「本次不接管」——
// 开关关闭、不在名单、等级非法、配表取不到、或两个形态都定位不到时一律回落到旧行为，
// 失败方向是 fail-open（保留改动前的叠加口径），绝不半途改一半。
//
// 形态按**字段**选（全体=targetOnly==0 && targetAmount==-1；单体=targetOnly==1 && targetAmount==1），
// 不按 id 区间拼，因此 L1..L6 自动成立，不会写死 20/10。
func formSelectForCast(caster *CombatFighter, sk *CombatSkill) (formChoice, bool) {
	if sk == nil || !formSplitOverviewIDs[sk.OverviewID] || !FormSplitEnabled() {
		return formChoice{}, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return formChoice{}, false
	}
	ov, ok := mgr.GetSkillOverview(sk.OverviewID)
	if !ok || ov == nil {
		return formChoice{}, false
	}
	lv := sk.SkillLevel
	if lv < 1 || lv > ov.MaxLevel {
		// 合法等级之外不接管：越级/0 级只会取到别级的装配，不猜。
		return formChoice{}, false
	}
	wantAll := selfHasGainBuff(caster)
	for _, sumID := range ov.Level(lv) {
		sum, ok := mgr.GetSkillSum(sumID)
		if !ok || sum == nil {
			continue
		}
		if wantAll {
			if sum.TargetOnly != 0 || sum.TargetAmount != -1 {
				continue
			}
		} else if sum.TargetOnly != 1 || sum.TargetAmount != 1 {
			continue
		}
		br, ok := mgr.GetSkillBranch(sum.FloorBranch)
		if !ok || br == nil || len(br.SkillsSeg) == 0 {
			return formChoice{}, false
		}
		return formChoice{
			Rates:      br.SkillsSeg,
			Amount:     sum.TargetAmount,
			TargetOnly: sum.TargetOnly,
			SumID:      sumID,
			BranchID:   sum.FloorBranch,
		}, true
	}
	return formChoice{}, false
}
