package combat

import (
	"log"
	"time"

	"server/config"
	"server/pb"
)

// NewTrialCombatEngine（t3 战姬试用 trail=7）：按 CustommadeagData id 列表建试用队战斗引擎。
// 与 NewPrologueCombatEngine 的区别：不冻结排异（wearyFrozen=false）、不禁用被动（passivesDisabled=false），
// 试用战斗的排异/被动应正常运作。customIDs = [会话SquadID(试用战姬)] + CustommadebattleData.ExConfigure 友军。
func NewTrialCombatEngine(sessionID string, battleID int32, uid int32, customIDs []int32) *CombatEngine {
	e := &CombatEngine{
		SessionID:      sessionID,
		BattleID:       battleID,
		UID:            uid,
		playerSide:     SidePlayerFor(uid),
		Wave:           1,
		TotalWave:      1,
		Round:          1,
		CycleRound:     1,
		State:          StateInit,
		Players:        make(map[int32]*CombatFighter),
		Enemies:        make(map[int32]*CombatFighter),
		actedThisRound: make(map[string]bool),
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}
	for posIdx, customID := range customIDs {
		pos := int32(posIdx + 1)
		spec := BuildTrialUnitSpec(customID, pos, false)
		if spec != nil && spec.Found && spec.Unit != nil {
			if f := buildSquadFighter(spec.Unit, pos, e.playerSide); f != nil {
				e.Players[pos] = f
				continue
			}
		}
		// Fallback for synthetic/test customIDs absent from CustommadeagData_Xls
		// (preserves wave1a / crit_scale test expectations).
		agID := int32(10010001)
		level := int32(60)
		agCfg, _ := config.GetConfigManager().GetArmorGirl(agID)
		hp := int32(8500)
		atk := int32(1250)
		def := int32(980)
		speed := int32(102000)
		showAG := int32(100000010)
		name := "战姬"
		element := int32(0)
		critPermille := int32(120)
		critMul := int32(1500)
		skillsMap := BuildAGSkills(agID, nil)
		if agCfg != nil {
			showAG = agCfg.ShowAG
			element = agCfg.Element
			speed = agCfg.Speed
			name = agCfg.Note
			hp = agCfg.BaseHP * PrologueHPScale
			atk = agCfg.BaseAtk * PrologueAtkScale
			def = agCfg.BaseDef * PrologueDefScale
			if agCfg.BaseCrit > 0 {
				critPermille = agCfg.BaseCrit
			}
			if agCfg.BaseCritMul > 0 {
				critMul = agCfg.BaseCritMul
			}
		}
		if len(skillsMap) == 0 {
			skillsMap = map[int32]*CombatSkill{
				1: {Index: 1, SkillID: agID*100 + 1, Rates: []float64{1.0}, TotalRate: 1.0},
				2: {Index: 2, SkillID: agID*100 + 2, Rates: []float64{1.5}, TotalRate: 1.5},
				3: {Index: 3, SkillID: agID*100 + 3, Rates: []float64{1.0, 1.2}, TotalRate: 2.2, IsAOE: true, TargetAmount: -1},
			}
		}
		e.Players[pos] = &CombatFighter{
			ID:         agID,
			ShowID:     showAG,
			Element:    element,
			GUID:       pos,
			Side:       e.playerSide,
			Position:   pos,
			Name:       name,
			Level:      level,
			HP:         hp,
			MaxHP:      hp,
			Atk:        atk,
			Def:        def,
			Speed:      speed,
			Crit:       critPermille * 10,
			CritMul:    critMul,
			BaseCP:     100,
			CP:         100,
			Proceeding: 0,
			IsDead:     false,
			Skills:     skillsMap,
		}
	}
	e.InitWave(battleID)
	// t5：先装配本场规则再按单次有序入口派发战斗开始被动（含 SkillAll battle-start）。
	e.mu.Lock()
	e.initTeamProceedingLocked(e.playerSide)
	e.SkillFWInstallLiveBattleLocked()
	e.OnBattleStartPassivesLocked()
	e.mu.Unlock()
	e.RefreshSkillListPb()
	e.logSkillLoadout()
	return e
}

// NewPrologueCombatEngine creates and initializes a combat engine for prologue driven by configs.
// uid is the connecting player's uid; every player-side packet carries
// SidePlayerFor(uid) so the client's GetNewID() comparison matches.
func NewPrologueCombatEngine(sessionID string, battleID int32, uid int32) *CombatEngine {
	e := &CombatEngine{
		SessionID:  sessionID,
		BattleID:   battleID,
		UID:        uid,
		playerSide: SidePlayerFor(uid),
		Wave:       1,
		TotalWave:  1,
		Round:      1,
		CycleRound: 1,
		State:      StateInit,
		Players:    make(map[int32]*CombatFighter),
		Enemies:    make(map[int32]*CombatFighter),
		// 回合内已行动标记（AdvanceTimeline 靠它保证"一格一动"）
		actedThisRound: make(map[string]bool),
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}

	cfgMgr := config.GetConfigManager()

	// 1. Trial AGs per SectionData 16000000.exConfigure: 2 battles x 4 slots.
	//    0 是空位；第二战另有四人试用队。与 6001/6014/6021 共用同一配表入口，
	//    避免配表变更后协议队伍和战斗引擎漂移。
	trialCustomIDs := config.PrologueTrialCustomIDsWithFallback(config.PrologueSectionID, battleID)

	for posIdx, customID := range trialCustomIDs {
		pos := int32(posIdx + 1)
		customCfg, _ := cfgMgr.GetCustomMadeAG(customID)

		agID := int32(10010001)
		level := int32(60)
		if customCfg != nil {
			agID = customCfg.ArmorGirlID
			level = customCfg.AGLevel
		}

		agCfg, _ := cfgMgr.GetArmorGirl(agID)
		hp := int32(8500)
		atk := int32(1250)
		def := int32(980)
		speed := int32(102000)
		showAG := int32(100000010)
		name := "战姬"
		element := int32(0)
		critPermille := int32(120)
		critMul := int32(1500)

		// 技能来自配表：ArmorgirlData.skillInfo -> Skilloverview -> Skillsum -> Skillbranch(SkillsSeg 分段倍率)
		var skillLevels []int32
		if customCfg != nil {
			skillLevels = customCfg.SkillLevel
		}
		skillsMap := BuildAGSkills(agID, skillLevels)
		var skillListPb []*pb.SkillInfoDataBag
		if agCfg != nil {
			showAG = agCfg.ShowAG
			element = agCfg.Element
			speed = agCfg.Speed
			name = agCfg.Note
			hp = agCfg.BaseHP * PrologueHPScale
			atk = agCfg.BaseAtk * PrologueAtkScale
			def = agCfg.BaseDef * PrologueDefScale
			if agCfg.BaseCrit > 0 {
				critPermille = agCfg.BaseCrit
			}
			if agCfg.BaseCritMul > 0 {
				critMul = agCfg.BaseCritMul
			}
		}
		// 协议技能列表(fighter 全部建好后按配表统一生成，见 BuildSkillListPb)
		if len(skillsMap) == 0 {
			skillsMap = map[int32]*CombatSkill{
				1: {Index: 1, SkillID: agID*100 + 1, Rates: []float64{1.0}, TotalRate: 1.0},
				2: {Index: 2, SkillID: agID*100 + 2, Rates: []float64{1.5}, TotalRate: 1.5},
				3: {Index: 3, SkillID: agID*100 + 3, Rates: []float64{1.0, 1.2}, TotalRate: 2.2, IsAOE: true, TargetAmount: -1},
			}
		}

		f := &CombatFighter{
			ID:       agID,
			ShowID:   showAG,
			Element:  element,
			GUID:     pos,
			Side:     e.playerSide,
			Position: pos,
			Name:     name,
			Level:    level,
			HP:       hp,
			MaxHP:    hp,
			Atk:      atk,
			Def:      def,
			Speed:    speed,
			Crit:     critPermille * 10, // ArmorgirlData.baseCrit 为千分比，引擎内部统一万分比
			CritMul:  critMul,
			// t52：序章试用队没有 ArmorgirlData 行（属 CustommadeagData），
			// 充能真值无从查表 —— 钉死 100 保持 t52 之前逐字节历史行为。
			BaseCP:      100,
			CP:          100,
			Proceeding:  0, // 随机化 [0, 0.05) 在下方 initTeamProceedingLocked 完成
			IsDead:      false,
			Skills:      skillsMap,
			SkillListPb: skillListPb,
		}
		e.Players[pos] = f
	}

	// 2. Initialize Enemies dynamically from BattleData -> EnemyWaveData -> EnemyData
	//
	// 序章冻结排异（t21）：序章的 6014/6016 历史上 weary 恒 0 且不推进，
	// CombatsectionconfigData 的 battleType=0 行 rejectionAvailable 也是 0，
	// 但直接走公式会得到 -1（客户端显示"已发生排异"文字档），与历史实机
	// 表现不一致。wearyFrozen 让 AdvanceWeary 完全跳过，值保持 0。
	e.wearyFrozen = true
	// t52：序章不装配被动（见 CombatEngine.passivesDisabled 注释），
	// 保持 6014/6016/6018 的 showbufflist 与 t52 之前逐字节一致。
	e.passivesDisabled = true
	e.InitWave(battleID)

	// #2：序章开局我方初始行动条随机 [0, 0.05) 并安装本场 RNG 运行时。
	e.mu.Lock()
	e.initTeamProceedingLocked(e.playerSide)
	e.SkillFWInstallLiveBattleLocked()
	e.mu.Unlock()

	// 2b. 双方技能列表按配表生成（含 skilllv / sumid / marklist），双方都建好后才有正确目标位
	e.RefreshSkillListPb()
	e.logSkillLoadout()

	// 3. 半血剧情触发配置（MapEvent id，客户端 MapeventData_Xls 中定义对应剧情）
	if ev, ok := prologueHalfHPStoryEvent[battleID]; ok {
		e.StoryEventID = ev
	}

	return e
}

// prologueHalfHPStoryEvent: 战斗ID -> BOSS 血量降到 50% 时触发的剧情事件ID
//
// 【已清空 — 配表核查结论 2026-10-19】
// 序章的剧情弧就是"流星雨行动"的 6 个子剧情，配表已全部安排完毕：
//
//	流星雨行动-2 (10100020) -> SectionData.drama      进关时
//	流星雨行动-3 (10100030) -> MapeventData 20000007  第一战后
//	流星雨行动-4 (10100040) -> MapeventData 20000007  第一战后
//	流星雨行动-5 (10100050) -> SectionData.dramaEnd   通关时
//	流星雨行动-6 (10100060) -> SectionData.dramaEnd   通关时
//	流星雨行动-1 (10100010) -> 仅被图鉴引用
//	     (HandbookeventData_Xls / IllustratedbookplotData_Xls)，
//	     没有任何 SectionData / MapeventData 引用它
//
// 结论：序章【没有】"BOSS 半血剧情"这条配置。此前用事件号 20000012 顶替、并借用
// 流星雨行动-1 作为半血剧情是错的，客户端 MapeventData 里那行已撤回。
// 若日后确需半血剧情，必须先在配表里定义 MapeventData 事件行，再把 battleID -> 事件ID 填回这里。
var prologueHalfHPStoryEvent = map[int32]int32{}

// InitWave populates enemy team from static configs
func (e *CombatEngine) InitWave(battleID int32) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.BattleID = battleID
	e.Enemies = make(map[int32]*CombatFighter)
	cfgMgr := config.GetConfigManager()

	var enemyIDs []int32
	// bossMark 是客户端 MapRoleControl 认 Boss 的真源；bossMarkKnown=false 仅出现在
	// wave 配置缺失、走下面历史兜底敌表的路径，此时才回退 EnemyData.isElite==2。
	bossMark := int32(0)
	bossMarkKnown := false

	// 当前波次索引（1 基，相对**本 battleId** 的 enemyWave）。
	//
	// 【为什么是"相对本 battleId"而不是"整条关卡战局序号"】
	// 客户端 MapStateControl.ToBattle 收到 6014 后立刻用
	//   enemyWavelist = BattleData_Xls.GetExcelData(msg.battleId).enemyWave
	//   if #enemyWavelist >= changeSide.wave then ... else return end
	// 做门控：wave 一旦超过该 battleId 的 enemyWave 长度，整个 ToBattle 直接
	// return（不 BattleBorn、不生成敌人），实机表现为"这一波没有敌人"并卡死。
	// 所以这里必须是本 battleId 内的 1..N，不能是跨 battleId 的累计值。
	// 跨 battleId 的"第几战局"由 section 的 allWawe/wawe 表达（见 6001）。
	waveIdx := e.Wave
	if bCfg, ok := cfgMgr.GetBattle(battleID); ok && len(bCfg.EnemyWave) > 0 {
		e.TotalWave = int32(len(bCfg.EnemyWave))
		if waveIdx < 1 {
			waveIdx = 1
		}
		if waveIdx > e.TotalWave {
			// 越界夹到最后一波：宁可复用末波配置，也不要下发空敌人集合。
			log.Printf("[COMBAT] WARN: battleId=%d wave=%d 超出 enemyWave 长度 %d，按末波处理",
				battleID, e.Wave, e.TotalWave)
			waveIdx = e.TotalWave
		}
		e.Wave = waveIdx
		if waveCfg, ok := cfgMgr.GetEnemyWave(bCfg.EnemyWave[waveIdx-1]); ok {
			enemyIDs = waveCfg.EnemyWaveInfo
			bossMark = waveCfg.BossMark
			bossMarkKnown = true
			e.LoseCondition = waveCfg.LoseCondition
			e.LoseParam = waveCfg.LoseParam
			e.LoseConditionS = waveCfg.LoseConditionS
			e.LoseParamS = waveCfg.LoseParamS
		}
	}
	if len(enemyIDs) == 0 {
		if battleID == 23000201 {
			enemyIDs = []int32{20530906}
			e.LoseCondition = 1
			e.LoseParam = []int32{1}
			e.LoseConditionS = 4
			e.LoseParamS = []int32{1, 14000}
		} else {
			enemyIDs = []int32{20530040, 20530041, 20530040, 20530041}
		}
	}
	// 保底确保基多拉 BOSS 战斗的半血特殊胜利配置生效
	if battleID == 23000201 && (e.LoseConditionS == 0 || len(e.LoseParamS) == 0) {
		e.LoseCondition = 1
		e.LoseParam = []int32{1}
		e.LoseConditionS = 4
		e.LoseParamS = []int32{1, 14000}
	}

	bossSpawned := false
	for posIdx, eID := range enemyIDs {
		pos := int32(posIdx + 1)
		eCfg, ok := cfgMgr.GetEnemy(eID)

		// 【不可静默降级】配表查不到这个敌人时，绝不能用 eID 冒充 showid。
		//
		// showid 的语义是 ShowenemyData_Xls 的主键（spine 资源 id），而 eID 是
		// EnemyData_Xls 的主键，两者是不同的 id 空间（例：20201041 -> 20200041）。
		// 用 eID 顶上会让客户端 GetExcelData(showid) 返回 nil，随后
		// MapRoleControl 敌方分支直接索引 _xls.symbol / _xls.bornTime 崩掉，
		// 表现为"这一波没有敌人"并且 6014 回调中断（实机 BATTLE 2/2 事故）。
		//
		// 正确处置：记一条可定位的错误日志（带 battleId/wave/pos，便于反查是哪张表缺行），
		// 然后跳过该单位（宁可少一个敌人，也不要下发毒数据让整场战斗崩在客户端）。
		if !ok || eCfg == nil {
			log.Printf("[COMBAT] ERROR: EnemyData 缺少 enemy id=%d（battleId=%d wave=%d pos=%d）："+
				"该单位不会下发（showid 不可用，禁止用 id 冒充）。请检查 server/data/config/EnemyData_Xls*.json 分片是否齐全",
				eID, battleID, e.Wave, pos)
			continue
		}

		// level 缺省 60：EnemyData 有 level 字段，配表缺失时才回退。
		// （客户端 CombatUnitDataBag.level / BattlePlayerInfo.level 都会展示它）
		level := int32(60)
		hp := int32(1500)
		atk := int32(176)
		def := int32(355)
		speed := int32(79000)
		showEnemy := eID
		name := "傀儡"

		critPermille := int32(500)
		critMul := int32(1500)
		// t46：敌人的效果命中/效果抵抗（AG_ATTR 7/8）。EnemyData 7500 行里
		// 506 行非零，此前从未解析也从未进战斗 —— 敌人「状态命中率提高」这类
		// 配表意图在服务端完全空转。0 是配表的真实值，不做兜底替换。
		acc := eCfg.BaseAcc
		res := eCfg.BaseRes
		// 配表已确认存在（上面 !ok 已 continue），这里不再有 nil 分支。
		// 不直接用 isElite==2：客户端认 Boss 的唯一真源是 EnemywaveData.bossMark，
		// 主线大量 Boss 的 isElite 是 1，用 isElite 会与客户端出现两套 Boss 定义。
		isBoss := isBossForWave(bossMark, bossMarkKnown, pos, eCfg.IsElite)
		hp = eCfg.BaseHP
		atk = eCfg.BaseAtk
		def = eCfg.BaseDef
		speed = eCfg.Speed
		showEnemy = eCfg.ShowEnemy
		name = eCfg.Note
		if eCfg.Level > 0 {
			level = eCfg.Level
		}
		if eCfg.BaseCrit > 0 {
			critPermille = eCfg.BaseCrit
		}
		if eCfg.BaseCritMul > 0 {
			critMul = eCfg.BaseCritMul
		}
		// ShowEnemy 是 ShowenemyData_Xls 的主键；缺列（0）时同样不能下发，
		// 否则回到上面注释里的客户端 nil 索引崩溃路径。
		if showEnemy == 0 {
			log.Printf("[COMBAT] ERROR: EnemyData id=%d 的 ShowEnemy 为 0（battleId=%d wave=%d pos=%d）："+
				"该单位不会下发。请在配表中补齐 ShowEnemy 列", eID, battleID, e.Wave, pos)
			continue
		}

		if bossMarkKnown && bossMark > 0 && pos == bossMark {
			bossSpawned = true
		}

		// 敌人技能来自 EnemyData.admissionSkill -> Skilloverview -> Skillsum -> Skillbranch
		skills := BuildEnemySkills(eID)

		// #6：敌方单位（傀儡/敌方机兵）不产生义肢排异反应；序章 wearyFrozen 保持 0，其余恒 -1。
		enemyWeary := int32(-1)
		if e.wearyFrozen {
			enemyWeary = 0
		}

		e.Enemies[pos] = &CombatFighter{
			ID:           eID,
			ShowID:       showEnemy,
			Element:      eCfg.Element,
			ChangeTarget: eCfg.ChangeTarget,
			Life:         1,
			InnateResist: eCfg.ResistMask(),
			GUID:         pos,
			Side:         SideEnemy,
			Position:     pos,
			Name:         name,
			Level:        level, // 配表 EnemyData.level，缺失回退 60
			HP:           hp,
			MaxHP:        hp,
			Atk:          atk,
			Def:          def,
			Speed:        speed,
			Crit:         critPermille * 10, // EnemyData.baseCrit 为千分比（0..1000），引擎内部统一万分比
			CritMul:      critMul,
			Acc:          acc,
			Res:          res,
			// t15 + Phase1A：EnemyData.counter 为千分比（与玩家面板 AG_ATTR 10 同刻度），
			// CombatFighter.Counter 内部统一万分比，在建战边界统一 ×10。
			Counter:    eCfg.Counter * 10,
			Proceeding: 0,
			IsDead:     false,
			IsBoss:     isBoss,
			Skills:     skills,
			// #6：敌方单位不产生义肢排异反应（除序章 wearyFrozen=0 外恒 -1）。
			Weary: enemyWeary,
		}
	}
	e.initTeamProceedingLocked(SideEnemy)
	if bossMarkKnown && bossMark > 0 && !bossSpawned {
		log.Printf("[COMBAT] WARN: battleId=%d wave=%d bossMark=%d 对应位置没有生成敌人（配表缺行或被跳过），本波无 Boss",
			battleID, e.Wave, bossMark)
	}
	e.wbFieldRuleOnInitWaveLocked(battleID)
	e.arenaFieldRuleOnInitLocked(battleID)
	e.wbEnrageOnResetLocked()
}

// isBossForWave 统一 Boss 判定：正常波次只看 EnemywaveData.bossMark，
// 只有 wave 配置缺失、走了历史兜底敌表时才回退 EnemyData.isElite==2。
// bossMark<=0（-1/0）明确表示本波没有 Boss，与客户端 pos == bossMark 的比较一致。
func isBossForWave(bossMark int32, bossMarkKnown bool, pos, isElite int32) bool {
	if bossMarkKnown {
		return bossMark > 0 && pos == bossMark
	}
	return isElite == 2
}

// LoadBattle 在同一战斗会话内切换到下一场战斗（换 battleId），用于
// 「一张地图里连续多场战斗」的关卡（如 1-1 = 23010101 + 23010102）。
//
// 【为什么需要它】
// 1-1 的两场战斗是**两个不同的 battleId**，各自 EnemyWave 长度都是 1
// （BattleData_Xls: 23010101 note="1章1关1波" enemyWave=[22010101]，
// 23010102 note="1章1关2波" enemyWave=[22010102]）。客户端切波机制
// （MapStateControl.ToBattle 的 "not m_CreateCombat" 分支 -> ForceAllDie(只清敌方)
// -> StartWaveDeadDelay -> BattleBorn -> StartNextCombat）完全依赖服务端再推一包
// 6014 BattleStart_S2C_Push（带新 battleId + changeSide.wave 相对新 battleId = 1）。
// 若服务端不推，客户端只会停在战斗界面等超时，随后发空 body 的 2003 结算包，
// 拿到 isWin=false 后走 OpenLosePanel —— 即实机「第一战打完弹战斗失败」。
//
// 语义与约束：
//   - Players **完全保留**（血量/CP/技能/存活状态延续，切波不清己方）；
//   - Enemies 由 InitWave 按新 battleId 重建；
//   - Wave 复位为 1（changeSide.wave 是相对当前 battleId 的 1 基波次，
//     客户端 ResolveEnemyWave(battleId, wave) 会 assert BattleData[battleId].enemyWave[wave] 存在）；
//   - Round 复位为 1（客户端 StartNextCombat -> CombatMainController.NextWave(_msg.round)
//     会把 currentroundnum 直接赋成这个值）；
//   - actedThisRound / CurrentActor / LastSkillRes 清空（上一场的行动记录不许带过来，
//     否则新一场首回合可能全员"已行动"而卡死）；
//   - BattleType **保留**（否则客户端 BattleBorn 的 type 门控会再次跳过出生逻辑）；
//   - 清空的 StoryTriggered 等半血剧情状态同理复位。
func (e *CombatEngine) LoadBattle(battleID int32) { e.loadBattle(battleID, false) }

// ContinueMapEncounter is only for a confirmed next battle in the same play.
// A fresh load, including a retry of a cleared stage, keeps the old reset behavior.
func (e *CombatEngine) ContinueMapEncounter(battleID int32) {
	if battleID <= 0 {
		return
	}
	e.loadBattle(battleID, true)
}
func (e *CombatEngine) loadBattle(battleID int32, continuing bool) {
	e.mu.Lock()
	var previous *EncounterSnapshot
	if continuing {
		if e.BattleID == battleID {
			e.mu.Unlock()
			return
		}
		previous = e.captureEncounterLocked()
	}
	e.BattleID = battleID
	e.Wave = 1
	// 波次编号从 1 重新开始，保留随编队延续的关卡级标记。
	for key := range e.t216BSDone {
		if key.scope != 'b' {
			delete(e.t216BSDone, key)
		}
	}
	e.Round = 1
	e.CycleRound = 1
	e.State = StateInit
	e.CurrentActor = nil
	e.LastSkillRes = nil
	e.actedThisRound = make(map[string]bool)
	e.currentActorGaugeConsumed = false
	e.extraTurnQueue = nil
	e.traceResetTurns()
	e.currentTurnIsExtra = false
	e.chaseKillCounts = nil
	// #20：新战局重建 Enemies，历史死亡登记（上一局的 pos 会被新敌人复用）随之失效。
	e.reportedDeadUnits = nil
	e.StoryTriggered = false
	e.PendingStory = false
	// 15005314 的累计攻击层数属于单场战斗属性。LoadBattle 是真正新战局边界，
	// 但 Players 指针会跨局保留，因此必须在这里清持有者；AdvanceWave 不经过本函数。
	for _, f := range e.Players {
		if f != nil && hasSkillOverview(f, heroBatch01PavnishBurnPassiveID) {
			f.PavnishBurnAtkStacks = 0
		}
	}
	// t28-F1：换战局（同一会话内切 battleId，tcp_server.go 的 6021 收口后由
	// 6001/再次进图触发）必须清 buff 与待发特效，否则上一局挂的 buff
	// （含排异 50503000 的 -50%）会泄漏到下一局。AdvanceWave（换波）已同口径清理。
	// t55：换场保留排异减益（t40 §6 边界统一），其余 buff 全清。
	e.clearBuffsKeepingRejectionLocked()
	e.wbFieldRuleOnLoadBattleLocked()
	e.arenaFieldRuleOnInitLocked(battleID)
	e.wbEnrageOnResetLocked()
	// t14：换战局（LoadBattle）彻底清理支援在场状态，防止上一战局的浮空支援悬停模型残留及光环跨波泄漏
	e.ResetSupportStateLocked()
	e.UpdatedAt = time.Now()
	e.mu.Unlock()

	// InitWave 自己加锁并重建 e.Enemies，Players 不动。
	e.InitWave(battleID)
	// t52：上一局的 buff 已被 clearBuffsLocked 摘掉，被动技能必须重新挂上
	// （否则换战局后被动图标/特效全部消失，属性修正层也拿不到 buff 实例）。
	e.ReattachPassivesAfterClear()
	e.mu.Lock()
	// 新敌人入场后先装配本场规则，再派发开局被动。
	e.SkillFWInstallLiveBattleLocked()
	if !e.resumeEncounterStatusesLocked(previous) {
		e.applyBattleStartPassivesCore()
	}
	e.restoreEncounterSupportLocked(previous)
	e.mu.Unlock()
}

// GetWave 返回当前波次索引（1 基，相对本 battleId 的 BattleData.enemyWave）。
func (e *CombatEngine) GetWave() int32 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.Wave
}

// GetWaveCount 返回本 battleId 的 enemyWave 总波次（至少 1）。
//
// 数据源是 config.EnemyWaveCountByBattle（BattleData_Xls.enemyWave 长度），
// 而不是 e.TotalWave：TotalWave 只在 InitWave 成功读到配表时刷新，配表缺失时
// 会停留在旧值；这里每次现查，保证"还能不能推进"的判断永远以配表为准。
func (e *CombatEngine) GetWaveCount() int32 {
	e.mu.RLock()
	battleID := e.BattleID
	e.mu.RUnlock()
	return config.GetConfigManager().EnemyWaveCountByBattle(battleID)
}

// SetBattleType 设置本场战斗的玩法类型（EnumBattle 值）。
//
// 6014 BattleStart_S2C_Push.type 唯一来源；默认 0 = EnumBattle.prologue。
// 生产者（network/tcp_server.go 的 6013 分支）用 BattleSession.BattleType 透传，
// 避免把主线战斗也标成序章而使客户端跳过 BattleBorn 出生逻辑。
func (e *CombatEngine) SetBattleType(t int32) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.BattleType = t
}

// GetBattleType 返回本场战斗的玩法类型（EnumBattle 值）。
func (e *CombatEngine) GetBattleType() int32 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.BattleType
}
