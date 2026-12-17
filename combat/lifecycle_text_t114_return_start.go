package combat

import (
	"regexp"

	"server/config"
)

// t409：15000408/409/410 同槽「海妖莺歌」RANK 形态的回归后自身下回合强化（独立 return_boost_v1）。
//
// 原文（I18n lv1-lv5 逐级同句，lane05 合并分片 :20474-20478 = 15000409、:20485-20489 = 15000410；
// 15000408 同子句）：“…并在自身下回合开始时，分别有 20% 的概率为自身赋予〈攻击力上升〉和
// 〈暴击伤害上升〉状态，持续 2 回合，该效果有 6 回合的触发间隔。”
// 概率/持续逐级取**持有者自己**那一行（同一正则、不写死数值）：409 L1-L5 = 20%/2 回合；
// 410 L1-L5 = 50%/2 回合；408 = 20%/2 回合（query 实测逐级文本）。
//
// 与 t226/t240（418/420 同措辞实例）的关系：t226/t240 只认 418/420 持有，本文件只认
// 「自身文本含本子句」的致死回归族持有者；418/420 的标记与消费者一律不动，不重放、
// 不复制第二份效果。6 回合触发间隔沿用既有 t114StampLethal 门（t114StampOK 的 interval=6），
// 不另设、不改动。
//
// 时点口径：原文「在自身下回合开始时」= 该单位**下一次**自身回合开始，因此不按全局 e.Round 猜：
// 409 自身文本同时写着「推进自身 100% 行动条」，回归后常常在同一个 e.Round 内就再次出手，
// 用全局回合数判会把这次授予整整推迟一轮。本文件用引擎回合序 e.roundStartTurnID（每次
// selectActor 前进一步、只在回合开始分发时读取）作为标记值，仅当进入**另一个**回合开始实例
// 才结算；若标记是在某次回合开始链内被打上（例如回合开始持续伤害致死），该次开始不消费、留给下一次。
//
// 状态载体：409/410 的 Desc2 非空且逐级相同 = “51999001,50999001,50999004”，其中
// 50999001/50999004 与 418 授予链已证载体 40102124（buffItemShow=50999001，攻击力上升）/
// 40102125（buffItemShow=50999004，暴击伤害上升）逐字段吻合（t240 同一 factory 派发）。
// 同名 itemshow 对应多行 stateID，409 自身的确切行 identity 未被原表唯一链证得，
// 按 418 同措辞实例沿用并标注为**推断**（不按同名首行猜）。

var (
	t409ReRetProb       = regexp.MustCompile(`自身下回合开始时，分别有\s*([0-9]+)\s*%\s*的概率`)
	t409ReRetDur        = regexp.MustCompile(`自身下回合开始时，分别有\s*[0-9]+\s*%\s*的概率为自身赋予〈攻击力上升〉和〈暴击伤害上升〉状态，持续\s*([0-9]+)\s*回合`)
	t409StAtkUp   int32 = 40102124
	t409StCritDmg int32 = 40102125
)

// t409ReturnClauseSkill 在持有者的致死回归族技能里挑出「自身文本含本子句」的那一个：
// 不写死 409 一个 id、不按同名 itemshow 首行猜；等级超过配表 maxLevel 视为非法装备。
// 同一槽位合法只有一行，故基础形态优先与否不影响真实装备（同族顺序仅决定扫描次序）。
func t409ReturnClauseSkill(f *CombatFighter) (*CombatSkill, bool) {
	if f == nil {
		return nil, false
	}
	for _, ov := range t114LethalReturnFamily {
		sk := t12SkillByOverview(f, ov)
		if sk == nil || sk.SkillLevel <= 0 {
			continue
		}
		if mgr := config.GetConfigManager(); mgr != nil {
			if row, ok := mgr.GetSkillOverview(ov); ok && row != nil && row.MaxLevel > 0 && sk.SkillLevel > row.MaxLevel {
				continue
			}
		}
		if prob, ok := t409ReturnProb(sk); ok && prob > 0 {
			if dur, ok2 := t409ReturnDur(sk); ok2 && dur > 0 {
				return sk, true
			}
		}
	}
	return nil, false
}

// t409ReturnProb 回归后下回合授予概率（取持有者实际等级文本，逐级解析，不写死 20）。
func t409ReturnProb(sk *CombatSkill) (int32, bool) {
	if sk == nil || sk.SkillLevel <= 0 {
		return 0, false
	}
	m, ok := t12Match(sk.OverviewID, sk.SkillLevel, t409ReRetProb)
	if !ok || len(m) < 2 {
		return 0, false
	}
	v := parseT12Int(m[1], 0)
	if v <= 0 || v > 100 {
		return 0, false
	}
	return v, true
}

// t409ReturnDur 授予持续（取持有者实际等级文本，逐级解析，不写死 2）。
func t409ReturnDur(sk *CombatSkill) (int32, bool) {
	if sk == nil || sk.SkillLevel <= 0 {
		return 0, false
	}
	m, ok := t12Match(sk.OverviewID, sk.SkillLevel, t409ReRetDur)
	if !ok || len(m) < 2 {
		return 0, false
	}
	v := parseT12Int(m[1], 0)
	if v <= 0 || v > 10 {
		return 0, false
	}
	return v, true
}

// t409ReturnBoostLocked 自身回合开始时消费「回归战场」标记（t114StampGamble）：
// 标记值是置位时的 e.roundStartTurnID，只有进入别的回合开始实例才结算（同一次开始内不消费，
// 也不按全局 e.Round 猜下回合）；标记一次性，无论授予与否都清；两种增益分别独立 t52Roll
// （原文「分别有 N% 的概率」），目标仅自身，持续取上式解析值。由 onActorTurnStartLocked 调用。
// 自身增益授予不走抵抗门（与 t240 同口径）。
func (e *CombatEngine) t409ReturnBoostLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead || f.T114Stamps == nil {
		return
	}
	stampTurn, ok := f.T114Stamps[t114StampGamble]
	if !ok || stampTurn == int32(e.roundStartTurnID) {
		return
	}
	delete(f.T114Stamps, t114StampGamble)
	sk, ok := t409ReturnClauseSkill(f)
	if !ok {
		return
	}
	prob, ok := t409ReturnProb(sk)
	if !ok {
		return
	}
	dur, ok := t409ReturnDur(sk)
	if !ok {
		return
	}
	for idx, st := range []int32{t409StAtkUp, t409StCritDmg} {
		if !e.rollT52PercentLocked(f, prob, "t409:return:"+itoa32(st), uint16(idx)) {
			continue
		}
		spec := BuffSpecFromConfig(st, dur)
		if spec == nil {
			continue
		}
		spec.Label = "t409:return:" + itoa32(st)
		spec.SourceSide = f.Side
		spec.SourcePos = f.Position
		e.applyBuffLocked(f.Side, f.Position, spec)
	}
}
