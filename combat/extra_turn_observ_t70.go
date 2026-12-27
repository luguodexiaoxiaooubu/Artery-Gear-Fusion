package combat

// t70 / t36-F4：**跨包只读取证入口**。
//
// 背景：t36 的独立复验探针位于 package d1d5verify，只能调导出 API；它只能靠
// 「AdvanceTimeline 连续返回同一单位」间接推断追加回合，而单单位编队下这个判据与
// 「正常回合回绕」不可区分（t36 F4）。这里给出直接快照，供跨包探针/验收脚本使用。
//
// 三条纪律：
//  1. 只读：不改变队列、不触发结算、不加日志（生产路径永不调用）；
//  2. 元素格式 = actorKey = "<side>#<position>"（见 t39QueueExtraTurnLocked / actorKey），
//     因此**多单位编队**下也能精确定位到底是哪个单位拿到了追加回合；
//  3. 与内部字段同源（extraTurnQueue），不引入第二份状态。

import "fmt"

// ExportExtraTurnQueueForTest 返回追加回合队列的只读快照（拷贝）。
func ExportExtraTurnQueueForTest(e *CombatEngine) []string {
	if e == nil {
		return nil
	}
	out := make([]string, len(e.extraTurnQueue))
	for i, q := range e.extraTurnQueue {
		out[i] = q.key
	}
	return out
}

// ExportExtraTurnPendingForTest 报告指定单位是否已在追加回合队列里。
// side/pos 口径与 CombatFighter.Side/Position 一致（即 actorKey 的两段）。
func ExportExtraTurnPendingForTest(e *CombatEngine, side UnitSide, pos int32) bool {
	if e == nil {
		return false
	}
	want := actorKeyFor(side, pos)
	for _, q := range e.extraTurnQueue {
		if q.key == want && q.live(e) {
			return true
		}
	}
	return false
}

// actorKeyFor 与 actorKey 同格式，但允许按 (side,pos) 直接构造，便于跨包断言。
func actorKeyFor(side UnitSide, pos int32) string {
	return fmt.Sprintf("%s#%d", side, pos)
}

// ExportTextCounterCountForTest 返回本场「原文概率反击」成功入队次数（nil 安全）。
func ExportTextCounterCountForTest(e *CombatEngine) int32 {
	if e == nil {
		return 0
	}
	return e.T35TextCounterCount
}

// ExportStageParamsForTest 返回本次战斗里已入队阶段的 Stageparam 序列（只读）。
// 3=反击/追击，4=追加（援助），供多单位编队下区分「反击」与「援助」取证。
func ExportStageParamsForTest(e *CombatEngine) []int32 {
	if e == nil {
		return nil
	}
	out := make([]int32, 0, len(e.t60Actions))
	for i := range e.t60Actions {
		out = append(out, e.t60Actions[i].Stageparam)
	}
	return out
}
