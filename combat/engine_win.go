package combat

// AdvanceWave 在同一 battleId 内推进到下一波；已是末波时返回 false。
//
// 【背景：这条路径以前完全不存在】
// 旧实现里 InitWave 只取 BattleData.enemyWave[0]，e.Wave 除 LoadBattle 赋 1 之外
// 从不自增，于是 BattleData 中 enemyWave 长度 > 1 的战斗（118 场）打完第一波就被
// 判成"全歼 -> 收口 6021"，后面几波的敌人永远不下发。
//
// 【客户端为什么需要"再推一包 6014"】
// 客户端收到 6014 后走 MapStateControl.ToBattle：
//   - RefChangeSide 记 side->wave，GetEnemySide 取 side<0 的那一项拿到 wave；
//   - SetWaveCnt(wave) 直接刷新 UI 的 BATTLE x/N 显示；
//   - 已经在战斗界面里（m_CreateCombat 非空）时走 ForceAllEnemyDie(只清敌方)
//     -> StartWaveDeadDelay -> BattleBorn，按新 wave 重新生成敌人。
//
// 所以"同一 battleId 的下一波"与"同一 section 的下一场战斗"在客户端是**同一套**
// 处理，区别只在 6014 里的 battleId 换不换、changeSide.wave 是几。
//
// 【保留什么】
//   - Players 完全保留（血量/CP/技能/存活状态延续）；
//   - BattleID 不变（还是这一场战斗）；
//   - BattleType 保留（否则客户端 BattleBorn 的 type 门控会跳过出生逻辑）；
//   - 存档侧"本场已胜"由 6019 清场分支在末波之后才记录，这里不记。
//
// 【重置什么】Round 归 1、行动队列/本回合已行动表清空、半血剧情状态复位、
// Enemies 由 InitWave 按新波次重建 —— 与 LoadBattle 同口径。
func (e *CombatEngine) AdvanceWave() bool {
	e.mu.Lock()
	if !e.SkillFWLiveLocked().BeginWaveLocked() {
		e.mu.Unlock()
		return false
	}
	battleID := e.BattleID
	// #20：换波重建 Enemies（位置被新敌人复用），上一波的历史死亡登记随之失效；
	// 跨波残留舞台由 Waveindex 护栏拦截，不依赖该登记。
	e.reportedDeadUnits = nil
	e.mu.Unlock()

	// InitWave 自己加锁并按 e.Wave 选配表波次；Players 不动。
	e.InitWave(battleID)
	// t52：换波时 buff 被清空，被动随之重挂（与 LoadBattle 同口径）。
	e.ReattachPassivesAfterClear()
	e.mu.Lock()
	// 登记新一波敌人并装配规则，再派发 wave-start。
	// [CALIBRATED-USER-AUTH-20261208] HOLD-ENG-04: 跨波保留首波 1208 免疫与开场护盾类超猫球状态，不剥离也不重复叠加。
	e.SkillFWInstallLiveBattleLocked()
	e.applyWaveAdvanceBattleStartPassivesLocked()
	e.mu.Unlock()
	return true
}

// ClientBattleType 把服务端玩法类型映射为 6014 下发的 wire type（t49）。
//
// 客户端真源（MapRoleControl.lua:653，两构建一致）：
//
//	6014 的出生逻辑只接受 type ∈ {0,1,2,3,4}，体内零内部分支（0..4 出生语义全同）；
//	device 补丁 ToBattle:244 还对 {1,2,3,4} 额外跑 enemyWave 断言。
//
// spire=5 / arena=6 / trail=7 …/ Catball=19 / Rogue=20 若直透，客户端整段跳过
// BattleBorn ⇒ 战场零单位 + 技能盘空槽 + 6014 后零封包（BUG-T40-01 实机取证）。
//
// 映射只发生在 6014 下发这一处：e.BattleType 内部保持原值（排异/支援/会话逻辑
// 按真实玩法查 CombatsectionconfigData），6001 的 info.type（场景/结算路由依据）
// 也不动。0..4 恒等（序章保持 0、主线保持 1，历史实机链路逐字节不变）。
// 选 1 不选 0：info.type=0 在全链条 = "序章玩法"（关排异/关支援/关自动），
// 非序章战斗的 wire type 绝不能是 0；且 type=1 能吃到 device 的 enemyWave 断言。
func ClientBattleType(t int32) int32 {
	return BattleModePolicyFor(t).WireStartType
}

// TotalEnemyKills 返回本条战斗链（跨波次）累计击杀的敌方单位数（t29）。
//
// 数据源是死亡点累加的 e.enemyKills，而不是数 Enemies 里的 IsDead：
// AdvanceWave 会重建 Enemies，事后数只能数到最后一波。
func (e *CombatEngine) TotalEnemyKills() int32 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.enemyKills
}

// TotalBossKills 返回本条战斗链累计击杀的敌方 Boss 数（t224）。
// 不变式 0 <= TotalBossKills() <= TotalEnemyKills()：登记/回滚与 enemyKills
// 严格对称，出口再钳制一次，防未来漏维护的死亡点破坏口径。
func (e *CombatEngine) TotalBossKills() int32 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.bossKills < 0 {
		return 0
	}
	if e.bossKills > e.enemyKills {
		return e.enemyKills
	}
	return e.bossKills
}

func (e *CombatEngine) checkVictoryLocked() bool {
	// 1. 特殊胜负判定（如 EnemywaveData 中基多拉半血：loseConditionS = 4, loseParamS = {1, 14000}）
	if e.LoseConditionS == 4 && len(e.LoseParamS) >= 2 {
		targetPos := e.LoseParamS[0]
		thresholdHP := e.LoseParamS[1]
		if target, ok := e.Enemies[targetPos]; ok && target != nil {
			if target.HP <= thresholdHP || target.IsDead {
				return true
			}
		}
	}

	// 2. 击杀指定目标判定：
	//   - loseCondition = 1, loseParam = {targetPos}（击杀单目标）
	//   - loseCondition = 2, loseParam = {pos1, pos2, ...}（击杀指定目标集合中任一目标即胜；
	//     如主线/活动护送或双头领波次，配表 loseCondition=2 下配多个目标位置）
	// 注：总力战（EnemywaveData loseConditionS=5, loseParamS=[6]）中，目标 Boss 通过
	// EnemyData.changeTarget 经 P1-1..P1-5 -> P2-1..P2-5 -> P3 自指循环原地切形态，
	// 不会保持 IsDead=true，因此不会触发虚假击杀胜利；局末由我方全灭接力或退出结算。
	if (e.LoseCondition == 1 || e.LoseCondition == 2) && len(e.LoseParam) >= 1 {
		for _, targetPos := range e.LoseParam {
			if target, ok := e.Enemies[targetPos]; ok && target != nil {
				if target.IsDead {
					return true
				}
			}
			if e.LoseCondition == 1 {
				break
			}
		}
	}

	// 3. 常规判定：敌方全灭
	for _, em := range e.Enemies {
		if !em.IsDead {
			return false
		}
	}
	return true
}

// CheckBattleVictory reports whether victory conditions are met (thread-safe)
func (e *CombatEngine) CheckBattleVictory() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.checkVictoryLocked()
}

// IsAllEnemiesDead reports whether victory conditions are met
func (e *CombatEngine) IsAllEnemiesDead() bool {
	return e.CheckBattleVictory()
}

// allPlayersDeadLocked 判定我方是否全灭（空地图不算败北）。
func (e *CombatEngine) allPlayersDeadLocked() bool {
	if len(e.Players) == 0 {
		return false
	}
	hasFighter := false
	for _, p := range e.Players {
		if p == nil {
			continue
		}
		hasFighter = true
		if !p.IsDead {
			return false
		}
	}
	return hasFighter
}

// IsAllPlayersDead reports whether every player-side fighter is dead (thread-safe).
func (e *CombatEngine) IsAllPlayersDead() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.allPlayersDeadLocked()
}

// KillAllPlayersForTest marks all player fighters dead with 0 HP (for testing defeat flows).
func (e *CombatEngine) KillAllPlayersForTest() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, f := range e.Players {
		if f != nil {
			f.HP = 0
			f.IsDead = true
		}
	}
}
