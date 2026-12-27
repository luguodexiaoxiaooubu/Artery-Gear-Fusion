package combat

// t12 / C2：击杀计数与死亡事件的**唯一收口**。
//
// 【为什么要有这个文件】
// 本仓历史上「置 IsDead + 累计 enemyKills/bossKills + 不屈 5004 / 急救 5002 回滚」
// 被手抄在多个伤害结算点里，各点行为不一致：t4 (MECHANICS_AUDIT §4A) 对全仓非测试
// 死亡写入点做了一次穷举，共 9 处：
//
//	1. combat/engine_skill.go      主伤害落地（有计数）
//	2. combat/engine_skill.go      反伤致死（有计数，t224 补）
//	3. combat/exclusive_weapon.go  专武击杀追击 AoE（有计数，t224 补）
//	4. combat/buff_query.go        共感领域反噬（有计数）
//	5. combat/support_ops.go       支援攻击（有计数）
//	6. combat/text_derived_t64.go  文案派生伤害（有计数）
//	7. combat/buff_tick.go         常规 DOT 逐跳结算致死 —— **历史无计数**
//	8. combat/buff_tick.go         机制类状态 DOT（烧伤/腐蚀/感电）致死 —— **历史无计数**
//	9. combat/text_derived_t85.go  5053 伤害分担者致死 —— **历史无计数**
//
// 第 7/8/9 处漏登记的后果是 TotalEnemyKills()/TotalBossKills() 少算
// （下游 funType41 Boss 击杀型结算读它们，见 engine_win.go:91-110），
// 且 5004/5002 救回时没有对称回滚可做。
//
// 【口径边界（t5 A8）】本文件只做「计数 + 致死结算 + 死亡事件派发」。
// DOT/分担致死**是否产 deathlist（6018 DeadUnits）是另一份表现合同（C2b）**，
// 本文件刻意不碰 DeadUnits / res.DeadUnits —— 既有 6 处调用点各自维护自己的死亡名单，
// 时序与去重不变。
//
// 【与 t186 的关系】t224/t186 已经建立的锚不变：
//   - 只有 SideEnemy 才 ++（玩家阵亡不计入敌方击杀）；
//   - IsBoss（EnemyData.isElite==2，spawn 写入）同点位 ++bossKills；
//   - 救回时对称 --，保持 0 <= bossKills <= enemyKills（engine_win.go:98-109 钳制）。

// registerKillLocked 在「存活→死亡」跳变点登记击杀计数。
//
// wasAlive 由调用点在置 IsDead 之前取得；不做二次存活判断，避免各点口径漂移 ——
// 调用点已经用 (HP==0 && !IsDead) 或 (!IsDead) 表达过自己的跳变条件。
// 返回 counted 供 finishDeathLocked 判断是否需要回滚。
func (e *CombatEngine) registerKillLocked(f *CombatFighter, wasAlive bool) bool {
	if e == nil || f == nil || !wasAlive {
		return false
	}
	if f.Side != SideEnemy {
		return false
	}
	e.enemyKills++
	if f.IsBoss {
		e.bossKills++
	}
	return true
}

// rollbackKillLocked 与 registerKillLocked 严格对称（不屈/急救救回路径）。
func (e *CombatEngine) rollbackKillLocked(f *CombatFighter, counted bool) {
	if e == nil || f == nil || !counted {
		return
	}
	if e.enemyKills > 0 {
		e.enemyKills--
		if f.IsBoss && e.bossKills > 0 {
			e.bossKills--
		}
	}
}

// finishDeathLocked 是死亡点唯一的**致死结算**入口：
//  1. 消费不屈 5004 / 急救 5002（resolveFatalOutcomeLocked，唯一实现）；
//  2. 救回时对称回滚本次登记（counted==true 才可能发生）；
//  3. 仍然死亡**且本次是存活→死亡跳变**时派发死亡事件
//     （敌方倒下 / 己方阵亡 / 自身阵亡三类触发面）。
//
// transitioned 必须由调用点按自己的跳变判据传入（wasAlive，或等价的
// 「HP==0 && !IsDead」未进入分支），因为 DOT 结算循环里同一个单位可能被多条
// buff 连续命中，第二次进入时它是「已死」而不是「刚死」——死亡事件只能派发一次，
// 否则 15000703 的减 CD 会在同一回合被重复触发。
//
// 返回最终是否死亡，供调用点决定是否把单位推进自己的死亡名单。
func (e *CombatEngine) finishDeathLocked(f *CombatFighter, transitioned, counted bool) bool {
	if e == nil || f == nil {
		return false
	}
	e.resolveFatalOutcomeLocked(f)
	if f.IsDead && f.ChangeTarget > 0 {
		e.tryChangeTargetOnFatalLocked(f)
	}
	if counted && !f.IsDead {
		e.rollbackKillLocked(f, counted)
	}
	// t268 F1：实际死亡落定即清陈旧回归标记（幂等）。不屈/急救救回（!IsDead）不断
	// 在场连续性，标记保留；波次重建天然无标记；复活恒跟随死亡（已清），无需复活侧再清。
	if f.IsDead {
		f.T226ReturnPending = false
		f.T226ReturnRound = 0
		f.FrozenStacks = 0
	}
	if f.IsDead && transitioned {
		// t12：死亡事件总线。只在「确实死亡」时派发，救回不派发（否则
		// 15005384 的「己方角色死亡时」会在不屈挡下后照样触发，语义反了）。
		e.onUnitDiedLocked(f)
		e.wbFieldRuleOnDeathLocked(f)
		e.skillFWLive.pruneStatusMetaLocked()
	}
	return f.IsDead
}
