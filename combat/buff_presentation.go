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
	if isAutomaticDOTState(stateID) || isDOTBuffState(stateID) || stateID == buffStateCorrosion150980101 {
		return automaticDOTEffectClean
	}
	return automaticDOTEffect
}

// buffStateBagsWithAppliancesLocked 生成状态包，并返回其中 IsNew 事件的完整身份。
// accumulator 非空时合并此前同包的 postbs 快照（追加击杀后重建快照用）。
func (e *CombatEngine) buffStateBagsWithAppliancesLocked(includeNew bool, accumulator map[BuffApplicationKey]struct{}) ([]*pb.UnitBuffStateDataBag, map[BuffApplicationKey]struct{}) {
	var prepared map[BuffApplicationKey]struct{}
	if p := e.pendingSupport; p != nil && p.prepare != nil {
		prepared = p.prepare.appliances
	}
	// 只按已有事件预留。对小集合固定多留 8 项会让单个事件也分配大表。
	// 仍复制到独立集合，不能回写父段或 PREPARE 的冻结快照。
	keys := make(map[BuffApplicationKey]struct{}, len(accumulator)+len(prepared))
	for k := range accumulator {
		keys[k] = struct{}{}
	}
	for k := range prepared {
		keys[k] = struct{}{}
	}
	// PREPARE 已首播的事件只抑制 IsNew。父段累计事件仍按原口径展示。
	bags := e.buffStateBagsForLocked(includeNew, prepared)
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
