package combat

// t240：15000418/15000420「海妖莺歌」回归后下回合强化（独立 return_boost_v1）。
//
// 原文（I18nData_Xls.lua，逐级已核；两技能 maxLevel 均为 1，lv2-5 文案行为死数据，
// 见下 maxLevel 门）：
// 15000418：「因〈海妖莺歌〉的被动效果 回归战场 时，在自身下回合开始时，
//   分别有 20% 的概率为自身赋予〈攻击力上升〉和〈暴击伤害上升〉状态，持续 2 回合。」
// 15000420：「…赋予…的概率提升，由 20% 的概率提升至 50% 的概率。」（替换基础，
//   不是额外掷骰；持续沿用 418 句的 2 回合，420 自身文本不再写持续。）
//
// 配表载体（tools/query_config.py 实测）：
// 15000418 lv1Passive=[50004440]；15000420 lv1Passive=[50004510,50004480]；
// Desc2 授予状态：15000418 → 40102124（show 50999001 攻击力上升）/
//   40102125（show 50999004 暴击伤害上升），持续均 2 回合（ActiveBuffSpecsForSkill 解析）。
// 50004440/50004480/50004510 系 influence 5999/20001 的被动触发标记位，无数值列，
// 只作持有/合法级判定依据，不直接授予。
//
// 与 t226（active-engineer，event_death_v1 同规则已落实）关系：
// 本文件 t240ReturnProb/t240ReturnSpecs/t240ReturnGrantLocked 逐行复用
// event_death_t226_family15100.go（t226 attempt3 当前 delta）的取数与授予语义，
// 差异仅两处（均有原文/证据依据，下有注）：
//  1. 下回合边界：t240ReturnBoostLocked 要求 e.Round > 置位轮次（原文「下回合」），
//     同轮回合开始保留标记；t226 原版在首次回合开始即结算。
//  2. 非法级门：持有技能等级超过配表 maxLevel 时不置标记、不授予（I18n 存在
//     lv2-5 死文本但 maxLevel=1，不近填）。
// 回归本体（HP/推条/能量/具名CD/6回合间隔）由既有 t114LethalReturnLocked 落地，
// 本族只是在同一回归上打一次性标记，不新造事件、不默认复活。
// 自身增益授予不走抵抗门（与通用非 debuff 路径同口径）。

import (
	"regexp"

	"server/config"
)

var (
	// t240ReturnGrantSkills 15000418（基础 20%）与其 RANK6 升级 15000420（提升至 50%）。
	t240ReturnGrantSkills = []int32{15000418, 15000420}
)

var (
	t240ReRetProb   = regexp.MustCompile(`分别有\s*([0-9]+)\s*%\s*的概率`)
	t240ReRetUpProb = regexp.MustCompile(`由\s*([0-9]+)\s*%\s*的概率提升至\s*([0-9]+)\s*%`)
	t240ReRetDur    = regexp.MustCompile(`持续\s*([0-9]+)\s*回合`)
)

// t240Joined 用 exact-level 原文拼成一段（t12SkillTexts 精确等级，不近填）。
func t240Joined(overviewID, level int32) string {
	joined := ""
	for _, s := range t12SkillTexts(overviewID, level) {
		joined += s
	}
	return joined
}

// t240LevelLegal 持有技能等级合法：不超过配表 maxLevel（maxLevel<=0 视为未约束）。
// 15000418/15000420 maxLevel 均为 1——I18n/config 的 lv2-5 行是死数据，不得用其文本近填。
func t240LevelLegal(f *CombatFighter, ov int32) (*CombatSkill, bool) {
	sk := t12SkillByOverview(f, ov)
	if sk == nil {
		return nil, false
	}
	if mgr := config.GetConfigManager(); mgr != nil {
		if ovRow, ok := mgr.GetSkillOverview(ov); ok && ovRow != nil && ovRow.MaxLevel > 0 {
			if sk.SkillLevel > ovRow.MaxLevel {
				return nil, false
			}
		}
	}
	return sk, true
}

// t240ReturnProb 「回归战场」后下回合授予的概率：15000418 原文 20%；持 15000420
// 时按其原文「提升至 50%」。两者都按持有者的实际等级取文本（t240LevelLegal 已门）。
func t240ReturnProb(f *CombatFighter) (int32, bool) {
	if f == nil {
		return 0, false
	}
	base := int32(0)
	up := int32(0)
	for _, ov := range t240ReturnGrantSkills {
		sk, ok := t240LevelLegal(f, ov)
		if !ok {
			continue
		}
		joined := t240Joined(sk.OverviewID, sk.SkillLevel)
		if m := t240ReRetProb.FindStringSubmatch(joined); m != nil && base == 0 {
			base = parseT12Int(m[1], 0)
		}
		if m := t240ReRetUpProb.FindStringSubmatch(joined); m != nil && up == 0 {
			up = parseT12Int(m[2], 0)
		}
	}
	if up > 0 {
		return up, true
	}
	if base > 0 {
		return base, true
	}
	return 0, false
}

// t240ReturnSpecs 「〈攻击力上升〉和〈暴击伤害上升〉」的状态与持续：
// 状态取 15000418 的 Desc2（40102124/40102125），缺失时回落 15000420 的 Desc2；
// 持续取原文「持续 N 回合」（两档共享同一句，420 自身文本不再写持续）。
func t240ReturnSpecs(f *CombatFighter) ([]ActiveBuffSpec, int32) {
	if f == nil {
		return nil, 0
	}
	dur := int32(0)
	for _, ov := range t240ReturnGrantSkills {
		sk, ok := t240LevelLegal(f, ov)
		if !ok {
			continue
		}
		if m := t240ReRetDur.FindStringSubmatch(t240Joined(sk.OverviewID, sk.SkillLevel)); m != nil && dur == 0 {
			dur = parseT12Int(m[1], 0)
		}
	}
	for _, ov := range t240ReturnGrantSkills {
		sk, ok := t240LevelLegal(f, ov)
		if !ok {
			continue
		}
		specs := ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel)
		if len(specs) == 0 {
			continue
		}
		if dur == 0 {
			dur = specs[0].Duration
		}
		return specs, dur
	}
	return nil, dur
}

// t240ReturnGrantLocked 自身回合开始时消费「回归战场」标记：
// 每个标记只结算一次；两个状态分别掷骰（原文「分别有 N% 的概率」），
// 走 t52Roll（可注入 fixed roller），不因一个成功就白送另一个。
func (e *CombatEngine) t240ReturnGrantLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead || !f.T226ReturnPending {
		return
	}
	specs, dur := t240ReturnSpecs(f)
	prob, ok := t240ReturnProb(f)
	if !ok || len(specs) == 0 || dur <= 0 {
		return
	}
	// 标记一次性：无论本次掷骰通过与否，都在结算轮消费掉。
	f.T226ReturnPending = false
	for idx, sp := range specs {
		if !e.rollT52PercentLocked(f, prob, "t240:return:"+itoa32(sp.StateID), uint16(idx)) {
			continue
		}
		spec := BuffSpecFromConfig(sp.StateID, dur)
		if spec == nil {
			continue
		}
		spec.Label = "t240:return:" + itoa32(sp.StateID)
		spec.SourceSide = f.Side
		spec.SourcePos = f.Position
		e.applyBuffLocked(f.Side, f.Position, spec)
	}
}

// t240ReturnBoostLocked 下回合边界守卫（t240 相对 t226 的硬化）：
// 仅当进入新的 e.Round（严格大于置位轮次）才结算；同轮回合开始保留标记。
// 由 onActorTurnStartLocked 调用。
func (e *CombatEngine) t240ReturnBoostLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead || !f.T226ReturnPending {
		return
	}
	if e.Round <= f.T226ReturnRound {
		return
	}
	e.t240ReturnGrantLocked(f)
}
