package combat

import "server/pb"

// currentActionIdentityLocked 给出当前段表现窗口的动作身份。
// 6018 的技能身份优先取 LastSkillRes.SkillOvID；窗口外或非技能施加用 0。
// 调用方已持有 e.mu。
func (e *CombatEngine) currentActionIdentityLocked() int32 {
	if e == nil || !e.inStage {
		return 0
	}
	if e.LastSkillRes == nil {
		return 0
	}
	if e.LastSkillRes.SkillOvID != 0 {
		return e.LastSkillRes.SkillOvID
	}
	return e.LastSkillRes.SkillIdx
}

// automaticDOTEffectForState 返回机制类状态 DOT 的逐跳 wire effect。
// 51000103 是 BuffeffectData 中 beInfluence=2、beFloatType=0、无 beFloatText 的真实行；
// 它保留客户端 HP-loss 血条通道，但不会把「分摊」错当烧伤飘字。
func automaticDOTEffectForState(stateID int32) int32 {
	if isAutomaticDOTState(stateID) || stateID == rogueStateBurnUnchanging || stateID == rogueStateElectricInfectDot {
		return automaticDOTEffectClean
	}
	return automaticDOTEffect
}

// buffStateBagsWithAppliancesLocked 生成状态包，并返回其中 IsNew 事件的完整身份。
// accumulator 非空时合并此前同包的 postbs 快照（追加击杀后重建快照用）。
func (e *CombatEngine) buffStateBagsWithAppliancesLocked(includeNew bool, accumulator map[BuffApplicationKey]struct{}) ([]*pb.UnitBuffStateDataBag, map[BuffApplicationKey]struct{}) {
	keys := make(map[BuffApplicationKey]struct{}, len(accumulator)+8)
	for k := range accumulator {
		keys[k] = struct{}{}
	}
	// 21/31 的 PREPARE 在 cast-open 已冻结首播快照。其后 MAIN 或 23 造成的同一
	// 6018 状态列表仍要携带完整状态，但入场施加事件不能再标 IsNew 首播一次。
	bags := e.buffStateBagsLocked(includeNew)
	if p := e.pendingSupport; p != nil && p.prepare != nil {
		for k := range p.prepare.appliances {
			keys[k] = struct{}{}
		}
		if includeNew {
			bags = e.buffStateBagsForLocked(true, p.prepare.appliances)
		}
	}
	if !includeNew {
		return bags, keys
	}
	for _, m := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range m {
			if f == nil {
				continue
			}
			for _, b := range f.Buffs {
				if b == nil || !b.IsNew || b.Application.Seq == 0 {
					continue
				}
				keys[b.Application] = struct{}{}
			}
		}
	}
	return bags, keys
}
