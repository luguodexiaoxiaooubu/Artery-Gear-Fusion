package combat

import (
	"math"
)

// 义肢排异（Weary / rejection）——服务端权威倒计时。
//
// ============================ 客户端契约 ============================
//
// 客户端对 weary **不做任何计算**，只逐字段透传 + 按值选一档 UI：
//
//	work/dec_cmc.lua:873-889（CombatMainController.RoundStart，运行时真源）
//	  if weary > 3 or weary < -1      -> 气泡与文字全部隐藏
//	  elseif weary == 0              -> ShowRoleWearyTip(true, str_Card7, skin)
//	                                    + ShowRoleWearyInfo(true, "combatUI_rejection")
//	                                    （「已发生排异反应」）
//	  elseif weary < 0               -> 只显示文字 "combatUI_rejection"
//	  else                            -> ShowRoleWearyInfo(true, "combatUI_rejection_countdown", weary)
//	                                    （「距离排异%d回合」）
//
// 值语义（服务端唯一真源，客户端只显示）：
//
//	weary > 0   剩余回合数（会逐回合递减）
//	weary == 0  本回合刚触发排异（气泡 + 文字）；下一回合服务端置 -1
//	weary == -1 排异已生效 / 该玩法不排异（只显示文字，不再倒计时）
//	weary < -1  隐藏（保留给"无需展示"的特殊玩法）
//
// 数据通道：CombatUnitDataBag.weary（字段 16），6014 BattleStart push 给初值、
// 6016 RoundStart push 逐回合给新值（engine.go 的 BuildBattleStartPush /
// BuildRoundStartPush 都直接写 f.Weary，禁止再出现硬编码 0）。
//
// ============================ 公式（候选C，用户批准） ============================
//
// 【证据等级】这套曲线**不是原服权威数据**，是用户在两个候选曲线之间明确选定
// 的目标（t29，2026-10-26），用来修掉"排异触发过快"的可玩性问题。原服公式
// 至今没有实证：il2cpp/global-metadata 全文件搜索 weary / rejection / 99900119 /
// 50503000 / rejectionAvailable 均 0 命中，客户端 Lua 侧只有显示代码
// （MapDataManager.lua:277 读开关、UI 读值），captures/ 里也没有原服抓包。
// 因此任何"原服就是这个数"的说法都不成立；实机校准仍然是后续可选项。
//
// 【唯一有权威支撑的量化口径】HelpData 100302「战斗信息 / 义肢化率」逐字：
//
//	"义肢化率的高低将会影响AG连续作战的回合数。义肢化率越高，所能连续战斗的
//	 回合数越低。连续作战的回合数按照义肢化率的高低，通常为 15~30 回合。"
//
// 候选C 的设计目标就是让 244 个可用战姬（250 个里扣掉 6 个 remould=-1 哨兵）
// 100% 落进这个 15~30 区间，且义肢化率单调越高、回合数越少。
//
// 【候选C 曲线】WEARY_INITIAL = f(REMOULD)，之后**每完成一次全战场整巡减 1**：
//
//	REMOULD <= 70          -> 30 回合
//	70 < REMOULD < 200     -> round(30 - (R-70)*15/130)，钳制到 [15, 30]
//	REMOULD >= 200         -> 15 回合
//	REMOULD == -1（哨兵）  -> 恒 -1，永不排异（不参与上面的映射）
//
//	样本（与呈报给用户的表逐项一致）：
//	  R=0    -> 30
//	  R=40   -> 30
//	  R=70   -> 30
//	  R=100  -> 27
//	  R=170  -> 18
//	  R=200  -> 15
//	  R=300  -> 15
//	  R=700  -> 15
//	  R=1000 -> 15
//
// 【推进单位：整巡（full battlefield cycle）】用户同时选定了推进单位 = 整巡：
// 场上**所有存活单位各行动过一次**算一个整巡，整巡完成时 weary 才减 1；单次
// 行动、反击/援助/追击（非自身回合）、追加回合都不单独推进。整巡边界就是
// engine.go AdvanceTimeline 里 pendingActors() 为空的那一处（"Everyone alive
// has acted -> new round"），推进在锁内就地完成（见 advanceWearyLocked）。
//
// 【为什么不再是 H1】旧实现 H1 = 初值 50、每回合 step = 1 + floor(R/33)，
// 在 244 个战姬上只有 40 个落在 15~30，133 个不足 15 回合（R>=1000 的 17 个
// 战姬第 2 回合就排异），就是"触发过快"。候选C 把它改成 244/244 全覆盖。
//
// REMOULD = AG_ATTR 9999（client_dump/lua/Common/CONST.lua:643），真源
// ArmorgirlData.remould（server/config/ag_growth.go:71）。实测 250 个战姬分布：
// {0: 71 个, 主流 70~200, 850~1000（17 个 1000）, -1: 6 个}。-1 是"永不排异"
// 哨兵（这些战姬没有义肢，客户端 Utility.lua:1517 把 9999 显示成 "-"）。

const (
	// WearyBaseRounds / WearyDecayParam 是 SystemconfigData 99900119 的原始配表值
	// （data2 = {50, 33}，note「义肢化率参数，（基础回合数，分母参数)」）。
	//
	// **候选C 已不再使用这两个数**：它们是 H1 线性加速公式（初值 50、step = 1 + R/33）
	// 的输入，而 H1 已被用户否决（见文件头注释）。保留常量只为留下配表溯源坐标，
	// 防止后续把 99900119 当成"未使用配置"误删。
	WearyBaseRounds int32 = 50
	WearyDecayParam int32 = 33
	// RejectionBuffStateID 义肢排异 buff 的 BuffstateData 主键。
	//
	// 实测 BuffstateData_Xls.json:3503：
	//   ["50503000"] = {id=50503000, bsType=0, bsInfluence=5997,
	//                   buffItemShow=50999999, bsIcon="debuff_rejection_unchanging",
	//                   bsAddEffect=0, bsSustainEffect=7000601, ...}
	// 施加特效为 0（没有 buffeffectid），持续特效 7000601（"义肢疲劳DeBuff持续"）。
	// 数值效果 -50% atk/def/spd 由 ItemshowData_Xls_1.lua:227 的文案确认：
	//   "义肢排异……攻击力、防御力、速度均下降50%"。
	RejectionBuffStateID int32 = 50503000
)

// WearyInitial 计算一场战斗开局时某个单位的 weary 初值。
//
// remould          = ArmorgirlData.remould（AG_ATTR 9999，-1 = 永不排异哨兵）
// rejectionEnabled = 该玩法是否允许排异（CombatsectionconfigData.rejectionAvailable）
//
// 返回 -1 表示"不会排异"（UI 只显示已发生排异的文字档，不显示倒计时）；
// 返回 15..30 表示候选C 曲线给出的**整巡数**倒计时。序章（battleType=0）的
// rejectionAvailable=0，因此序章单位也走 -1 分支 —— 但序章引擎另有 wearyFrozen
// 保护，会把 -1 再覆盖成 0（与历史行为逐字节一致，见 engine.go）。
//
// 曲线（候选C，用户批准的目标，非原服权威数据）：
//
//	R <= 70        -> 30
//	70 < R < 200   -> round(30 - (R-70)*15/130)，钳制到 [15, 30]
//	R >= 200       -> 15
//	R  < 0（-1）   -> -1（哨兵：该战姬没有义肢，永不排异）
func WearyInitial(remould int32, rejectionEnabled bool) int32 {
	if remould < 0 || !rejectionEnabled {
		return -1
	}
	if remould <= 70 {
		return 30
	}
	if remould >= 200 {
		return 15
	}
	v := int32(math.Round(30 - float64(remould-70)*15/130))
	if v < 15 {
		v = 15
	}
	if v > 30 {
		v = 30
	}
	return v
}

// WearyAdvance 推进一个单位的 weary 一个**整巡**，返回新值。
//
// 候选C 下步长恒为 1：义肢化率只决定"能撑多少个整巡"（由 WearyInitial 决定初值），
// 不再决定每个整巡扣多少 —— 旧 H1 的 step = 1 + R/33 就是"触发过快"的根因。
// 参数 remould 保留在签名里（历史调用点与测试均按二元签名调用，且调用方手里
// 本来就有 Remould），但**候选C 下不参与计算**。
//
// 返回 0 表示"本整巡触发排异"：调用方在这一整巡挂上 RejectionBuffStateID，
// 并把 weary 置 0 让客户端显示气泡；下一个整巡再走 cur<=0 分支转成 -1。
//
// cur < 0  -> 保持 -1（未启用 / 已生效）
// cur == 0 -> 保持 0（触发回合，由调用方在下一整巡转 -1）
func WearyAdvance(cur int32, remould int32) int32 {
	_ = remould
	if cur <= 0 {
		return cur
	}
	if cur-1 <= 0 {
		return 0
	}
	return cur - 1
}

// WearyEvent 记录一次排异推进（用于日志与守护测试）。
type WearyEvent struct {
	Side      UnitSide
	Pos       int32
	Name      string
	Before    int32
	After     int32
	Triggered bool // 本回合新触发排异（After == 0）
	Buffed    bool // 本回合成功挂上 RejectionBuffStateID
}

// SetRejectionEnabled 开关本场战斗的排异，并按开关重算所有单位的初步值。
//
// **只允许在战斗开始前（6013 之后、首回合 6015 之前）调用**：它会覆盖
// 全员 weary（包括从编队快照带进来的值），战斗中调用会把倒计时重置。
func (e *CombatEngine) SetRejectionEnabled(enabled bool) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.rejectionEnabled = enabled
	if e.wearyFrozen {
		return
	}
	for _, f := range e.Players {
		if f != nil {
			f.Weary = WearyInitial(f.Remould, enabled)
		}
	}
	for _, f := range e.Enemies {
		if f != nil {
			// #6：敌方单位（傀儡/敌方机兵）不产生义肢排异反应，恒保持 -1。
			f.Weary = -1
		}
	}
}

// IsRejectionEnabled 返回本场战斗的排异开关状态。
func (e *CombatEngine) IsRejectionEnabled() bool {
	if e == nil {
		return false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.rejectionEnabled
}

// clearBuffsKeepingRejectionLocked 换波/换 battleId 时清 buff，但保留排异减益 50503000。
// t55（t40 §6）：t34 遗留缺陷「多波战 AdvanceWave 清 buff 导致排异 -50% 消失但 weary 恒 -1」
// 的修复点；跨局（6021 战斗结束）仍走 ClearBuffs() 全清，重进图由编队快照
// 按 WearyInitial 重算倒计时。
func (e *CombatEngine) clearBuffsKeepingRejectionLocked() {
	e.clearBuffsKeepLocked(RejectionBuffStateID)
}

// AdvanceWeary 推进所有存活单位的 weary **一个整巡**，返回事件列表。
//
// 【推进时机：整巡，不是行动】候选C 的推进单位是"全战场整巡"：场上所有存活
// 单位各行动过一次（engine.go AdvanceTimeline 里 pendingActors() 为空那一刻）
// 才推进一次。真实推进点是 AdvanceTimeline 在**已持 e.mu 的锁内**直接调用
// advanceWearyLocked()（见 engine.go），不经过本方法 —— 因为本方法自己加锁，
// 在持锁处调用会自死锁。
//
// 本方法 = 加锁 + advanceWearyLocked，保留给：
//   - 6019 RoundEnd 处理的兜底路径（引擎未经由 AdvanceTimeline 推进整巡时）；
//   - 守护测试（直调一步，验证"无条件一步原语"的语义）。
//
// 因此**语义上它必须保持"无条件推进一步"**：是否该推（整巡判定、重复 6019 去重）
// 是调用方/集成边界的责任，不能下沉到这里。
//
// 语义：
//
//   - 序章（wearyFrozen）：完全不碰，weary 恒 0（历史行为零回归）。
//   - 玩法不排异（rejectionEnabled=false）：全员置 -1，不挂 buff。
//   - 玩法排异：逐单位推进；推进结果 0 表示本回合触发 ->
//     挂 RejectionBuffStateID（永久，Duration=0）+ 记 Triggered，
//     weary 保持 0（客户端本回合显示气泡），下回合转 -1。
//   - 已触发过（weary == 0）：转 -1（客户端从气泡降级为文字档）。
//
// 属性 -50% 不在这里算：buff 的 AttrModifier（14/15/17 千分比 -500）由
// t20 的属性修正层 EffectiveAtk/EffectiveDef/EffectiveSpd 生效，这里只负责
// "在正确的回合把 buff 挂到正确的单位身上"。
// MaxCombatPosition 是战斗单位位置号的闭区间上界。
//
// 口径（t30 复核 CombatMainController.lua:1222 / 1541-1545；t15 复核 390-447）：
//
//	1..6  = 常规战斗站位（playerActorTable / enemyActorTable；敌方可达 6）
//	7..9  = 三个支援位（playerSupportTable / enemySupportTable，actpos>6 分支）
//
// 因此遍历位置时上界必须是常量 9，**不能**写成 len(m)+8：
// 旧写法在只有 3 个单位存活时上界为 11、4 个时为 12，既遍历到不存在的 10..12，
// 又在支援位只有 7 号时漏掉 8/9（weary.go 旧 :204 / buff.go 旧 :577 同源缺陷）。
const MaxCombatPosition int32 = 9

// EnemyActorMaxPos 是敌方「战斗 actor」位置上限。
//
// 原证：客户端 CombatMainController.OnFirstWaveReady（work/device_lua_all，
// CombatMainController.lua:390-447）对敌方 for i = 1, #enemysidetable 建
// CombatActorBase，只有 i > 6 才转 CombatSupportBase ⇒ 1..6 全是战斗 actor。
// 配表侧：EnemywaveData 6758 波里 76 波为 5 单位、10 波为 6 单位
// （29910101..29910110 各 6 项，被 23081101 引用）。
const EnemyActorMaxPos int32 = 6

// combatPositions 返回需要遍历的位置序列 1..MaxCombatPosition。
//
// t15 修正：旧实现是 {1,2,3,4,7,8,9}（跳过 5、6），注释断言「5、6 没有任何表持有」，
// 该断言被配表与客户端双双推翻（见 EnemyActorMaxPos 注释）。旧行为的后果是
// 5/6 号敌人「可被选中、计入胜负，但不挂被动、不结算 buff、不下发 6014」的
// 双口径缺陷；统一成 1..9 后，各调用点按 map 命中情况自然跳过空位。
var combatPositionsOrder = [9]int32{1, 2, 3, 4, 5, 6, 7, 8, 9}

func combatPositions() [9]int32 { return combatPositionsOrder }

func (e *CombatEngine) AdvanceWeary() []WearyEvent {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.advanceWearyLocked()
}

// advanceWearyLocked 是 AdvanceWeary 的**不加锁**实现，调用方必须已持 e.mu。
//
// 存在的唯一理由：整巡推进点在 AdvanceTimeline 内部（engine.go:799-802 那段
// "Everyone alive has acted -> new round"），那里已经持锁，若再调 AdvanceWeary
// 会自死锁（sync.Mutex 不可重入）。因此把同一段逻辑抽成 locked 版本就地调用，
// 两条路径共享完全相同的推进/触发语义。
func (e *CombatEngine) advanceWearyLocked() []WearyEvent {
	if e == nil || e.wearyFrozen {
		return nil
	}
	if !e.rejectionEnabled {
		freezeAll := func(m map[int32]*CombatFighter) {
			for _, f := range m {
				if f != nil {
					f.Weary = -1
				}
			}
		}
		freezeAll(e.Players)
		freezeAll(e.Enemies)
		return nil
	}

	var events []WearyEvent
	advance := func(m map[int32]*CombatFighter) {
		for _, pos := range combatPositions() {
			f, ok := m[pos]
			if !ok || f == nil || f.IsDead {
				continue
			}
			before := f.Weary
			// 上一回合刚触发过（0）-> 降级成"已生效"的文字档。
			if before == 0 {
				f.Weary = -1
				events = append(events, WearyEvent{
					Side: f.Side, Pos: f.Position, Name: f.Name, Before: 0, After: -1,
				})
				continue
			}
			after := WearyAdvance(before, f.Remould)
			f.Weary = after
			ev := WearyEvent{Side: f.Side, Pos: f.Position, Name: f.Name, Before: before, After: after}
			if after == 0 && before > 0 {
				ev.Triggered = true
				if !f.HasBuff(RejectionBuffStateID) {
					spec := PercentBuffSpec(RejectionBuffStateID, 0, -500, -500, -500, "rejection")
					if e.applyBuffLocked(f.Side, f.Position, spec) {
						ev.Buffed = true
					}
				}
			}
			if ev.After != ev.Before {
				events = append(events, ev)
			}
		}
	}
	advance(e.Players)
	// #6：敌方单位（傀儡/敌方机兵）与召唤物不产生义肢排异反应。
	for _, pos := range combatPositions() {
		if f := e.Enemies[pos]; f != nil && f.Weary >= 0 {
			f.Weary = -1
		}
	}
	return events
}
