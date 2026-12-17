package config

func (m *ConfigManager) GetEnemy(id int32) (*EnemyConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.enemies[id]
	return cfg, ok
}

func (m *ConfigManager) GetEnemyWave(id int32) (*EnemyWaveConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.enemyWaves[id]
	return cfg, ok
}

// PatchEnemyWaveEnemiesForTest 临时替换一条 EnemyWaveData 的敌人列表，返回恢复函数。
//
// 仅测试使用：主线第九章 16100811 -> 23081101 是全库唯一的 10 波战斗，但它的
// 敌人是 Lv60、单只 baseHP 两万以上，端到端用例不可能在 30 回合上限内清场。
// 多波推进逻辑（InitWave 取第 N 波 / AdvanceWave 自增 / 6014 changeSide.wave）
// 与"敌人有多强"无关，所以测试把该战斗的 10 条波次敌人换成 1-1 的弱傀儡，
// 保留真实 section/battle/波次结构，只降低击杀代价。
//
// 找不到该波次时返回空恢复函数（调用方无需判断）。
func (m *ConfigManager) PatchEnemyWaveEnemiesForTest(id int32, enemies []int32) func() {
	m.mu.Lock()
	cfg, ok := m.enemyWaves[id]
	if !ok || cfg == nil {
		m.mu.Unlock()
		return func() {}
	}
	old := cfg.EnemyWaveInfo
	cfg.EnemyWaveInfo = enemies
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		cfg.EnemyWaveInfo = old
		m.mu.Unlock()
	}
}

func (m *ConfigManager) GetBattle(id int32) (*BattleConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.battles[id]
	return cfg, ok
}

// ---------------------------------------------------------------------------
// CmdID 4006 装备强化：等级表 / 强化石 / 系统参数
// ---------------------------------------------------------------------------

// GetCombatSectionConfig 取单条玩法规则（CombatsectionconfigData_Xls）。
func (m *ConfigManager) GetCombatSectionConfig(id int32) (*CombatSectionConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.combatSections[id]
	return cfg, ok
}

// RejectionAvailableForBattleType 判定某个玩法类型是否允许义肢排异（weary）推进。
//
// 语义完全对齐客户端：MapDataManager.lua:259 默认 rejectionAvailable=false，
// :277 用 CombatsectionconfigData_Xls.GetExcelData(msg.type) 覆盖；
// 行缺失或 rejectionAvailable != 1 都按 false 处理（不排异）。
//
// 序章 battleType=0 的表行 rejectionAvailable=0 ⇒ 序章恒不排异，与旧行为
// （weary 恒 0、不推进）兼容。
func (m *ConfigManager) RejectionAvailableForBattleType(battleType int32) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.combatSections[battleType]
	if !ok || cfg == nil {
		return false
	}
	return cfg.RejectionAvailable == 1
}

// MapEventTypeCombat 是 MapeventData_Xls.type 里的「战斗」事件类型。
// COMBAT 事件的 eventParam1[0] 就是 BattleData_Xls 的主键（battleId）。
const MapEventTypeCombat int32 = 3

// maxEventJumpHops 是 jumpId 解析的跳数上限。
//
// 真实数据里最长链是 1 跳（t64 实测：1582 张图里 multihop(>1) = 0），
// 上限纯粹是防御策划把 jumpId 配成环时的死循环（客户端同类防护见
// client_dump/lua/Logic/Map/MapEventControl.lua:288 的 _defDict）。
const maxEventJumpHops = 16

// ResolveCombatEvent 沿 jumpId 把任意事件解析成「它最终代表的那场 COMBAT 事件」。
//
// 背景（t59 根因）：MapeventData 里存在 type==12（NOVICEGUIDE，新手引导过场）
// 这类「自己不战斗、只通过 jumpId 指向下一环」的事件。客户端
// MapEventControl.LocalInvokeEvent 对 type==12 只发 6003 并 EndCurrentEvent()，
// 随后 CreateNextEventWithCoord（同文件 :279-303）沿 jumpId 把当前点替换成
// jumpId 指向的事件 —— 也就是说**配表意图是「跳过这一环，接着打下一环」**。
//
// 服务端旧口径只认 type==3，于是：
//   - 16100110（1-10）末点 20011003(type=12, jumpId→20011004 type=3[23011003]) 被整条跳过，
//     BOSS 战 23011003 从未下发，链在 23011002 收口，通关剧情 20011005 永不触发；
//   - 16100104 / 16100108 首点同构，各自漏掉第一场战斗。
//
// 返回 (eventID, battleID)：
//   - 命中 COMBAT ⇒ 返回该 COMBAT 事件 id 与其 eventParam1[0]；
//   - 事件不存在、无 jumpId、跳成环、超过 maxEventJumpHops ⇒ (0, 0)。
//
// 注意：**允许解析结果在同一张图里重复**（16800104 的 evtGroup 第 1 点
// 20010401(jumpId→20010402) 与第 2 点 20010402 本身都解析到 23010401）。
// 调用方 nextBattleAfterClear 的「已战/同战」护栏会自然收口，不需要在这里去重。
func ResolveCombatEvent(events map[int32]*MapEventConfig, eventID int32) (combatEventID int32, battleID int32) {
	cur := eventID
	for hop := 0; hop <= maxEventJumpHops; hop++ {
		if cur == 0 {
			return 0, 0
		}
		me := events[cur]
		if me == nil {
			return 0, 0
		}
		if me.Type == MapEventTypeCombat {
			if len(me.EventParam1) == 0 {
				return 0, 0
			}
			return cur, me.EventParam1[0]
		}
		if me.JumpID <= 0 || me.JumpID == cur {
			return 0, 0
		}
		cur = me.JumpID
	}
	return 0, 0
}

// ResolveCombatEvent 是 ResolveCombatEvent 的持锁包装。
func (m *ConfigManager) ResolveCombatEvent(eventID int32) (combatEventID int32, battleID int32) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return ResolveCombatEvent(m.mapEvents, eventID)
}

// BattleIDForMapEventResolved 返回事件（含 type!=3 的跳转事件）最终代表的 battleId。
//
// 与 BattleIDForMapEvent 的区别只在「非 COMBAT 事件是否跟随 jumpId」。
// BattleIDForMapEvent 保持严格 COMBAT 语义不动 —— AllWaweFromPoints 依赖它
// （COMBAT 不再跟随 jumpId 是波次口径的既有约定，改动会破坏所有关卡的 allWawe）。
func (m *ConfigManager) BattleIDForMapEventResolved(eventID int32) (int32, bool) {
	_, bid := m.ResolveCombatEvent(eventID)
	if bid == 0 {
		return 0, false
	}
	return bid, true
}

// FinalBattleForSection 返回该关卡战斗链上最后一场战斗的 battleId。
// ok=false 表示该 section 没有 MapData 或链上无战斗事件（序章、纯剧情关），
// 调用方应跳过「必须打满整条链」的校验。
//
// t64 起改用 ResolveCombatEvent 口径：链上每个 evtGroup 点都先沿 jumpId 解析出
// 它最终代表的那场战斗，再取最后一个。这样 1-10 的末点 type=12 也能解析出
// BOSS 战 23011003（旧口径只认 type==3，会把 BOSS 整条漏掉）。
func (m *ConfigManager) FinalBattleForSection(sectionID int32) (battleID int32, ok bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	md := m.mapData[sectionID]
	if md == nil {
		return 0, false
	}
	for _, p := range md.EvtGroup {
		if _, bid := ResolveCombatEvent(m.mapEvents, p.Event); bid != 0 {
			battleID = bid
			ok = true
		}
	}
	return battleID, ok
}

// EnemyWaveCountByBattle 返回 #BattleData[battleID].enemyWave 的长度（缺表按 1）。
func (m *ConfigManager) EnemyWaveCountByBattle(battleID int32) int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return enemyWaveCountLocked(m.battles, battleID)
}

func enemyWaveCountLocked(battles map[int32]*BattleConfig, battleID int32) int32 {
	if b, ok := battles[battleID]; ok && b != nil && len(b.EnemyWave) > 0 {
		return int32(len(b.EnemyWave))
	}
	return 1
}

// AllWaweFromPoints 是客户端 GetFightAllWaveCnt 的服务端等价口径（纯函数，便于单测）。
//
//	for each evtGroup point:
//	    if event.type == COMBAT      -> sum += #BattleData[eventParam1[0]].enemyWave
//	    else if event.jumpId > 0     -> 目标是 COMBAT 则 sum += 其波次数，否则 sum += 1
//
// 关键：第二条是 **elseif** —— COMBAT 事件不再跟随 jumpId。
// 所以 20010102(type=3, jumpId=20010103) 只贡献自己的 1 波，不会把 20010103 算进来。
func AllWaweFromPoints(points []MapEvtPoint, events map[int32]*MapEventConfig, waveCount func(int32) int32) int32 {
	total := int32(0)
	for _, p := range points {
		me := events[p.Event]
		if me == nil {
			continue
		}
		if me.Type == MapEventTypeCombat {
			if len(me.EventParam1) > 0 && waveCount != nil {
				total += waveCount(me.EventParam1[0])
			} else {
				total++
			}
			continue
		}
		if me.JumpID > 0 {
			if jm := events[me.JumpID]; jm != nil && jm.Type == MapEventTypeCombat && len(jm.EventParam1) > 0 && waveCount != nil {
				total += waveCount(jm.EventParam1[0])
			} else {
				total++
			}
		}
	}
	if total < 1 {
		return 1
	}
	return total
}

// AllWaweForSection 按 sectionId 算出该关的波次总数（AllWawe）。
// ok=false 表示该 section 没有 MapData（调用方应回退旧逻辑）。
func (m *ConfigManager) AllWaweForSection(sectionID int32) (int32, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	md := m.mapData[sectionID]
	if md == nil {
		return 0, false
	}
	return AllWaweFromPoints(md.EvtGroup, m.mapEvents, func(bid int32) int32 {
		return enemyWaveCountLocked(m.battles, bid)
	}), true
}

// FirstCombatEventInMap 返回该图 evtGroup 中第一个 COMBAT 事件 id（没有则 0）。
func (m *ConfigManager) FirstCombatEventInMap(sectionID int32) int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	md := m.mapData[sectionID]
	if md == nil {
		return 0
	}
	for _, p := range md.EvtGroup {
		if me := m.mapEvents[p.Event]; me != nil && me.Type == MapEventTypeCombat {
			return p.Event
		}
	}
	return 0
}

// CombatEventIndexInMap 返回 eventID 在 evtGroup 的 COMBAT 事件序列中的 **0 基序号**。
//
// 这就是 EnterSection_S2C.Info.wawe（BattleSectionInfo.wawe）的正确口径。
// 客户端把它当「本图已完成的战斗场次数」使用：
//
//	work/device_now/MapDataManager.lua:266        mMapAllData.wawe = msg.wawe
//	work/effective_lua/MapDataControl.lua:1447    GetCurFightCnt() -> m_ServerData.wawe
//	work/effective_lua/MapDataControl.lua:1359    OnBattleEnd(): wawe = wawe + 1（本地自增）
//	work/device_now/CombatMainController.lua:351  ShowWaveAndBattleNumber(..., GetCurFightCnt()+1, GetAllFightCnt())
//
// 战斗内左上角显示的是 GetCurFightCnt()+1，所以首场必须是 "1/N"。
// 服务端旧硬编码发 1 => 首场显示 "2/N"（实机左上 BATTLE 2/2 的根因）。
//
// 采用「事件序号」而非「会话记录已赢几场」的理由：无状态、重连/重进图一致，
// 且与客户端 OnBattleEnd 的本地自增口径完全同源（每胜一场推进一个 COMBAT 事件）。
// ok=false 表示 eventID 不是该图 evtGroup 中的 COMBAT 事件。
func (m *ConfigManager) CombatEventIndexInMap(sectionID, eventID int32) (int32, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	md := m.mapData[sectionID]
	if md == nil || eventID == 0 {
		return 0, false
	}
	idx := int32(0)
	for _, eg := range md.EvtGroup {
		me := m.mapEvents[eg.Event]
		if me == nil || me.Type != MapEventTypeCombat {
			continue
		}
		if eg.Event == eventID {
			return idx, true
		}
		idx++
	}
	return 0, false
}

// NextCombatBattleInMap 返回 evtGroup 中 current 之后下一场战斗的 (事件 id, battleId)。
//
// t64 起「下一场战斗」按 ResolveCombatEvent 口径判定：非 COMBAT 的点只要
// jumpId 链最终落到 COMBAT，它就代表那一场战斗（客户端 CreateNextEventWithCoord
// 正是这种「跳过过场点、接着打下一环」的语义）。
//
// 去重：如果某个点解析出的 battleId 在 current（含）之前的点里已经出现过，
// 该点会被跳过。真实数据里只有 16800104 触发这条（evtGroup 第 1 点
// 20010401(jumpId→20010402) 与第 2 点 20010402 本身都解析到 23010401），
// 跳过它才能保持「打完 23010401 之后接 23010402」的既有行为。
func (m *ConfigManager) NextCombatBattleInMap(sectionID, current int32) (eventID int32, battleID int32) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	md := m.mapData[sectionID]
	if md == nil {
		return 0, 0
	}
	seen := false
	visited := make(map[int32]bool, len(md.EvtGroup))
	for _, p := range md.EvtGroup {
		_, bid := ResolveCombatEvent(m.mapEvents, p.Event)
		if !seen {
			if bid != 0 {
				visited[bid] = true
			}
			if p.Event == current {
				seen = true
			}
			continue
		}
		if bid == 0 || visited[bid] {
			continue
		}
		return p.Event, bid
	}
	return 0, 0
}

// NextCombatEventInMap 返回 evtGroup 中 current 之后的下一个战斗事件 id（没有则 0）。
//
// 这是 FightStart 之后的事件游标推进规则：按 evtGroup 顺序找下一场战斗。
// 口径见 NextCombatBattleInMap（t64 起沿 jumpId 解析、并跳过重复战斗）。
func (m *ConfigManager) NextCombatEventInMap(sectionID, current int32) int32 {
	ev, _ := m.NextCombatBattleInMap(sectionID, current)
	return ev
}

// FirstCombatPointInMap 返回该图 evtGroup 中「第一个代表战斗」的点的事件 id（没有则 0）。
//
// 与 FirstCombatEventInMap 的区别：后者只认 type==3，遇到 1-4 / 1-8 / 1-10 这种
// 「首点或末点是 type=12 过场」的图会直接跳过那一环。进图游标必须用本函数，
// 否则 1-4 的首战会被算成第二场（t64 实测的 23010402）。
//
// FirstCombatEventInMap 保持严格 COMBAT 语义不动（CombatEventIndexInMap 等
// 既有口径依赖它）。
func (m *ConfigManager) FirstCombatPointInMap(sectionID int32) int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	md := m.mapData[sectionID]
	if md == nil {
		return 0
	}
	for _, p := range md.EvtGroup {
		if _, bid := ResolveCombatEvent(m.mapEvents, p.Event); bid != 0 {
			return p.Event
		}
	}
	return 0
}
