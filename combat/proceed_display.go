package combat

// ---- 行动条（proceeding 进度条）展示投影 ----
//
// 客户端真源（铁律4 已精读，勿重读）：
//   - work/device_now/UICombatCtrl.lua:70 给每个参战单位实例化一张
//     UICombatProceedCell，初始 localPosition.x = -0.5*条宽（最左端）；
//   - work/device_now/CombatActorBase.lua:1306（RefreshPreceedCell）与 :436（RoundEnd）
//     卡片横坐标恒等于 (proceeding - 0.5) * 条宽 —— 位置**完全**由服务端下发的
//     CombatRefreshProceedDataBag.proceedvalue 决定；
//   - 客户端没有任何防重叠/最小间距/碰撞挪位逻辑；卡片宽约条宽的 1/8。
//
// 所以引擎真实进度不能直接上线：
//  1. 双方同号站位的初始进度完全相等（engine.go:93 / :211 都是 float32(pos)*0.1）
//     ⇒ 我方 pos1 与敌方 pos1 的卡片严格重合；
//  2. 速度接近的单位每回合同时推进，天然成簇，两张卡差值 <0.12 条宽就压在一起。
//
// 这里改成「按预计出手顺序排名 + 均分槽位」的**展示投影**：第 k 名（0=最晚出手）
// 落在 (k+0.5)/n，相邻两张卡恒定相隔 1/n 条宽，n<=8 时即不小于卡片宽度。
// 引擎真实的 Proceeding 一个字节都不改，投影只作用于这一个展示字段。

import (
	"sort"
	"strconv"
)

// proceedDisplayEntry 行动条上的一张卡。
type proceedDisplayEntry struct {
	key     string  // actorKey 同款：side#pos
	order   float64 // 越小越先出手（剩余进度 / 每步增量）
	seq     int32   // order 并列时的确定性次序（禁止依赖 map 迭代序）
	support bool    // 支援位不参与行动，恒排在最左
}

// proceedDisplayLocked 生成行动条的展示用 proceedvalue 表。
//
// 返回 key = side#pos（与 actorKey 一致），value ∈ (0,1)。
// 调用方必须已持有 e.mu（读锁即可）。
func (e *CombatEngine) proceedDisplayLocked() map[string]float32 {
	entries := make([]proceedDisplayEntry, 0, len(e.Players)+len(e.Enemies)+len(e.supportUnits))
	seq := int32(0)
	push := func(side UnitSide, pos int32, proc float32, spd int32, _ bool, isSupport bool) {
		seq++
		// 预计还要走多少步才能满 1.0：remaining / rate。
		// 与 engine_timeline.go 的推进口径同源（每步 +Spd/100000*proceedingPerStep）。
		var steps float64
		if proc >= 1.0 {
			// #3：已达或超过 100% 时按真实溢出量降序排在最前（steps 越负越靠前）。
			steps = -float64(proc)
		} else {
			remaining := 1.0 - float64(proc)
			rate := float64(spd) / 100000.0 * proceedingPerStep
			if rate > 0 {
				steps = remaining / rate
			}
		}
		if isSupport {
			// 支援位没有回合，永远不占出手位：钉在最左端，避免它的卡片
			// （6014 里 proceeding=0，原先根本没有 proceedlist 条目）停在最左端与
			// 末位单位重叠，或反过来盖住别人。
			steps += 2e6
		}
		entries = append(entries, proceedDisplayEntry{
			key:     sideKey(side, pos),
			order:   steps,
			seq:     seq,
			support: isSupport,
		})
	}

	for _, pos := range []int32{1, 2, 3, 4} {
		if p, ok := e.Players[pos]; ok && p != nil && !p.IsDead {
			push(p.Side, p.Position, p.Proceeding, p.EffectiveSpd(), e.actedThisRound[actorKey(p)], false)
		}
	}
	for _, pos := range []int32{1, 2, 3, 4} {
		if em, ok := e.Enemies[pos]; ok && em != nil && !em.IsDead {
			push(em.Side, em.Position, em.Proceeding, em.EffectiveSpd(), e.actedThisRound[actorKey(em)], false)
		}
	}
	for _, u := range e.supportUnits {
		if u != nil {
			push(e.playerSide, u.Pos, 0, 0, false, true)
		}
	}

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].order != entries[j].order {
			return entries[i].order < entries[j].order
		}
		return entries[i].seq < entries[j].seq
	})
	n := len(entries)
	out := make(map[string]float32, n)
	for i, it := range entries {
		// i=0 是最先出手的：贴在右端 (n-0.5)/n；最后一个贴左端 0.5/n。
		out[it.key] = float32(float64(n-i)-0.5) / float32(n)
	}
	return out
}

// sideKey 与 actorKey 同构（side#pos），但允许支援位这类非 CombatFighter 单位。
func sideKey(side UnitSide, pos int32) string {
	return string(side) + "#" + strconv.Itoa(int(pos))
}

// displayProceeding 从投影表里取某单位的展示进度；取不到时退回真实进度。
func displayProceeding(disp map[string]float32, f *CombatFighter) float32 {
	if f == nil {
		return 0
	}
	if v, ok := disp[actorKey(f)]; ok {
		return v
	}
	if f.Proceeding > 1.0 {
		return 1.0
	}
	if f.Proceeding < 0 {
		return 0
	}
	return f.Proceeding
}
