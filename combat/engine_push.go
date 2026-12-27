package combat

import (
	"log"
	"sort"
	"strconv"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/pb"
)

// cloneSkillListPb deep-clones a fighter's cached SkillListPb slice so callers
// (e.g. RTA side projection) never mutate or race on engine-owned SkillInfoDataBag pointers.
func cloneSkillListPb(in []*pb.SkillInfoDataBag) []*pb.SkillInfoDataBag {
	if in == nil {
		return nil
	}
	out := make([]*pb.SkillInfoDataBag, len(in))
	for i, sk := range in {
		if sk != nil {
			out[i] = proto.Clone(sk).(*pb.SkillInfoDataBag)
		}
	}
	return out
}

// Refresh the cloned skills only. Cached entries may precede the most recent
// cooldown adjustment, including one performed between waves.
func snapshotSkills(f *CombatFighter) []*pb.SkillInfoDataBag {
	return syncSkillListPbFromFighter(f, cloneSkillListPb(f.SkillListPb))
}

// displayMaxHP returns the authoritative MaxHP displayed to the client.
// In Rogue runs (where derived MaxHP blessings/cores keep base f.MaxHP intact
// while scaling f.HP from EffectiveMaxHP), expose EffectiveMaxHP; elsewhere
// preserve base f.MaxHP unless f.HP exceeds it so Hp <= Maxhp always holds.
func (e *CombatEngine) displayMaxHP(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	m := f.MaxHP
	if e != nil && e.rogueMod != nil {
		if eff := f.EffectiveMaxHP(); eff > m {
			m = eff
		}
	}
	if f.HP > m {
		m = f.HP
	}
	return m
}

// BuildBattleStartPush constructs MsgID: 6014
func (e *CombatEngine) BuildBattleStartPush() *pb.BattleStart_S2C_Push {
	e.mu.RLock()
	defer e.mu.RUnlock()

	var units []*pb.CombatUnitDataBag
	// t252：行动条位置 = (proceedvalue-0.5)*条宽（客户端不做防重叠），
	// 真实进度会让同号站位/速度接近的单位卡片重合，这里统一换成均分槽位投影。
	disp := e.proceedDisplayLocked()

	// Players
	for pos := int32(1); pos <= 4; pos++ {
		if p, ok := e.Players[pos]; ok && !p.IsDead {
			units = append(units, &pb.CombatUnitDataBag{
				Side:         proto.String(string(p.Side)),
				Id:           proto.Int32(p.ID),
				Showid:       proto.Int32(p.ShowID),
				Pos:          proto.Int32(p.Position),
				Hp:           proto.Int32(p.HP),
				Maxhp:        proto.Int32(e.displayMaxHP(p)),
				Cp:           proto.Int32(p.CP),
				Shield:       proto.Int32(p.Shield),
				Proceeding:   proto.Float32(displayProceeding(disp, p)),
				Skilllist:    snapshotSkills(p),
				Level:        proto.Int32(p.Level),
				Isag:         proto.Bool(true),
				Iselite:      proto.Bool(false),
				Mask:         proto.Int32(0),
				Weary:        proto.Int32(p.Weary),
				Life:         proto.Int32(fighterLife(p)),
				Showbufflist: showBufflistFor(p),
			})
		}
	}

	// The client creates regular enemy actors at positions 1 through 6.
	for pos := int32(1); pos <= 6; pos++ {
		if em := e.Enemies[pos]; em != nil && !em.IsDead {
			units = append(units, &pb.CombatUnitDataBag{
				Side:         proto.String(string(em.Side)),
				Id:           proto.Int32(em.ID),
				Showid:       proto.Int32(em.ShowID),
				Pos:          proto.Int32(em.Position),
				Hp:           proto.Int32(em.HP),
				Maxhp:        proto.Int32(e.displayMaxHP(em)),
				Cp:           proto.Int32(em.CP),
				Shield:       proto.Int32(em.Shield),
				Proceeding:   proto.Float32(displayProceeding(disp, em)),
				Skilllist:    snapshotSkills(em),
				Level:        proto.Int32(em.Level),
				Isag:         proto.Bool(em.skillsFromPlayerSquad),
				Iselite:      proto.Bool(e.BattleID == 23000201),
				Mask:         proto.Int32(0),
				Weary:        proto.Int32(em.Weary),
				Life:         proto.Int32(fighterLife(em)),
				Showbufflist: showBufflistFor(em),
			})
		}
	}

	// t64：支援位 pos7-9（客户端 CombatMainController.OnFirstWaveReady
	// 把 i>6 的单位建成 CombatSupportBase；缺这三格则援护技能槽全空）。
	for _, u := range e.supportUnits {
		if bag := supportUnitBagLocked(e, u); bag != nil {
			if v, ok := disp[sideKey(e.playerSide, u.Pos)]; ok {
				bag.Proceeding = proto.Float32(v)
			}
			units = append(units, bag)
		}
	}

	return &pb.BattleStart_S2C_Push{
		CombatUnitDataBag: units,
		Round:             proto.Int32(e.Round),
		BattleId:          proto.Int32(e.BattleID),
		Side:              proto.String(string(e.playerSide)),
		// 下发 6014 门控兼容后的玩法类型（t49）：客户端 MapRoleControl.BattleBorn
		// 用 _msg.type 门控整段出生逻辑（详见 ClientBattleType 注释）。
		// 序章保持 0（EnumBattle.prologue）；主线=1、迷宫=2 等由会话透传；
		// spire=5 及其他 >4 类型映射为 1，否则客户端跳过出生整场僵死。
		Type: proto.Int32(ClientBattleType(e.BattleType)),
		// t14 修复（B 项）：energy.girl 是客户端点亮地图上支援位的**唯一入口**。
		// work/device_now/MapRoleControl.lua:906-1022 BattleBorn 内「支援战姬摆放位置」：
		//   for i = 1, #_msg.energy do ... for j = 1, #_energy.girl do
		//     local _supportXls = SupportagData_Xls.GetExcelData(_girl.id)   -- girl.id = SupportagData 主键
		//     local _xls = ShowagData_Xls.GetExcelData(_girl.showId)         -- girl.showId = ShowagData 主键
		//     ... _supportRole:SetActive(_active)                            -- 只有进了这个循环才点亮
		// 旧实现恒发空 Girl ⇒ 循环体一次都不进 ⇒ 三个支援位永远「暂无配置 / SYSTEM OFFLINE」，
		// 即使 6014.combatUnitDataBag 里已经有 pos7-9 的支援单位也无济于事。
		// energy 数值同样必须是真实 supportPt（6013/6016 已在 supportpt 字段下发同一个值），
		// 不能再硬编码 100。
		Energy: e.supportGirlEnergyLocked(),
		// BattlePlayerInfo.maxHp 的语义是"该阵营全体单位的血量总和"，不是单个单位血量。
		// 客户端 CombatMainController.PVPRefreshTop()（CombatMainController.lua:1982-1999）:
		//   playertotalhp = Σ playerActorTable[i]:GetCurrentHp()
		//   ppct = playertotalhp / ainfo.maxHp      -- 因此 maxHp 必须是分母总量
		// 两侧只在 JudgePVP()（arena/GuildGvg/Rta）下被消费，序章/PVE 不读；
		// 但既然下发就必须语义正确，否则 PVP 血条百分比会错。
		// 原先硬编码 32900/6000 与真实编成不符（基多拉 baseHP=28000、傀儡 1500×4）。
		//
		// 【分母必须含死亡单位】客户端分子只累计"存活"单位——DelayDisplayDie
		// (CombatMainController.lua:1000-1015) 会把死亡单位从 playerActorTable /
		// enemyActorTable 里置 nil，后续 pairs() 遍历不到。若分母也跟着跳过死亡
		// 单位，分子分母同步缩小，ppct 恒等于 1.0，PVP 血条将永远满格不下降。
		// 所以这里必须用 totalMaxHPLocked（含死亡单位，见其注释）。
		Info: []*pb.BattlePlayerInfo{
			{Name: proto.String("指挥官"), Side: proto.String(string(e.playerSide)), MaxHp: proto.Int32(e.totalMaxHPLocked(e.Players)), Level: proto.Int32(60)},
			{Name: proto.String("傀儡军团"), Side: proto.String(string(SideEnemy)), MaxHp: proto.Int32(e.totalMaxHPLocked(e.Enemies)), Level: proto.Int32(60)},
		},
		// changeSide.wave = **本 battleId 内**的当前波次（1 基）。
		//
		// 客户端消费链（MapStateControl.ToBattle，铁律4 完整边界）：
		//   MapDataControl.RefChangeSide(msg.changeSide)   -- 存 side -> wave
		//   local _enemyWave = MapDataControl.GetEnemySide()  -- 取 side<0 那一项
		//   MapDataControl.SetWaveCnt(_enemyWave.wave)     -- 刷新 BATTLE x/N
		//   enemyWavelist = BattleData_Xls[battleId].enemyWave
		//   if #enemyWavelist >= _enemyWave.wave then 用 enemyWavelist[wave] 出生
		//   else return end                                 -- 越界直接放弃整包
		// 因此这里必须是 1..N(本 battleId)，硬编码 1 会让多波战斗永远显示
		// 1/N 且卡在首波（这正是本任务要修的显示缺陷）。
		ChangeSide: []*pb.ChangeSide{
			{Side: proto.String(string(SideEnemy)), Wave: proto.Int32(e.currentWaveLocked())},
		},
	}
}

// supportGirlEnergyLocked 构造 6014 的 energy 集合（callers 必须持锁）。
//
// 客户端消费链（work/device_now，铁律4 完整边界）：
//   - MapRoleControl.BattleBorn「支援战姬摆放位置」(:904-1022)：
//     for i = 1, #_msg.energy do
//     local _energy = _msg.energy[i]
//     local _side = _energy.side == _mySide
//     local _supportUsedSet = {}
//     for i = 1, #_energy.used do _supportUsedSet[_energy.used[i]] = true end
//     for j = 1, #_energy.girl do
//     local _girl = _energy.girl[j]
//     local _supportXls = SupportagData_Xls.GetExcelData(_girl.id)
//     ... _supportRole:SetSupportUse(_supportUsedSet[_girl.id] ~= nil)
//     ... _supportRole:SetActive(_active)
//     ⇒ girl[].id 必须是 SupportagData 主键（= SupportUnit.SupportID），
//     girl[].showId 必须是 ShowagData 主键（= SupportUnit.ShowAG），
//     used 里放「已召唤在场」的 SupportID（浮空/设备在场时 supportready=2 才可召回）。
//   - MapDataManager.InitCombatTeamInfo(:617-628)：
//     for i = 1, #msg.energy do if <本方 side> then
//     for j = 1, #assist.girl do table.insert(cb.support, assist.girl[j]) end
//     cb.supportUsed = assist.used
//     end end
//     ⇒ 6.014 之后地图侧 combatTeam.support 也才非空。
//
// 未启用支援（supportEnabled=false 或 supportUnits 为空）时仍下发一条空集合，
// 保持字段必填（side/energy 是 req），避免客户端 #msg.energy 为 0 时缺省分支。
func (e *CombatEngine) supportGirlEnergyLocked() []*pb.SupportGirlEnergy {
	entry := &pb.SupportGirlEnergy{
		Side:   proto.String(string(e.playerSide)),
		Energy: proto.Int32(e.supportPt),
		Girl:   []*pb.SupportGirl{},
		Used:   []int32{},
	}
	if !e.supportEnabled {
		return []*pb.SupportGirlEnergy{entry}
	}
	for _, u := range e.supportUnits {
		if u == nil || u.SupportID == 0 {
			continue
		}
		entry.Girl = append(entry.Girl, &pb.SupportGirl{
			Id:           proto.Int32(u.SupportID),
			ShowId:       proto.Int32(u.ShowAG),
			Favorability: proto.Int32(u.Favorability),
		})
		if u.Active {
			entry.Used = append(entry.Used, u.SupportID)
		}
	}
	return []*pb.SupportGirlEnergy{entry}
}

// totalMaxHPLocked sums MaxHP over ALL of a side's units, DEAD ONES INCLUDED.
//
// BattlePlayerInfo.maxHp is the DENOMINATOR of the team HP bar. The client
// (CombatMainController.PVPRefreshTop, CombatMainController.lua:1980-2006) does:
//
//	for k,v in pairs(playerActorTable) do playertotalhp = playertotalhp + v:GetCurrentHp() end
//	ppct = playertotalhp / ainfo.maxHp
//	... UICombatCtrl.RefreshPVPBar(ppct, epct)
//
// The numerator only counts SURVIVING units: DelayDisplayDie
// (CombatMainController.lua:1000-1015) does `playerActorTable[pos] = nil` /
// `enemyActorTable[pos] = nil` when a unit dies, so it drops out of the map the
// subsequent pairs() walks.
//
// Therefore the denominator MUST stay at the side's initial full total:
//   - counting dead units -> ppct shrinks as the side loses units (correct bar)
//   - skipping dead units -> numerator and denominator shrink together and
//     ppct is pinned at 1.0, i.e. the PVP HP bar never moves
//
// Do not "optimize" this by filtering u.IsDead -- that silently freezes the
// team HP bar.
//
// Callers must already hold e.mu (RLock or Lock).
func (e *CombatEngine) totalMaxHPLocked(units map[int32]*CombatFighter) int32 {
	total := int32(0)
	for _, u := range units {
		if u == nil {
			continue // nil guard only; dead units MUST stay in the sum
		}
		total += e.displayMaxHP(u)
	}
	return total
}

var enemyActorKeys = [13]string{
	"0_-1#0", "0_-1#1", "0_-1#2", "0_-1#3", "0_-1#4", "0_-1#5", "0_-1#6",
	"0_-1#7", "0_-1#8", "0_-1#9", "0_-1#10", "0_-1#11", "0_-1#12",
}

// actorKey uniquely identifies a fighter inside actedThisRound.
func actorKey(f *CombatFighter) string {
	if f == nil {
		return "#0"
	}
	if f.Side == SideEnemy && f.Position >= 0 && int(f.Position) < len(enemyActorKeys) {
		return enemyActorKeys[f.Position]
	}
	return string(f.Side) + "#" + strconv.Itoa(int(f.Position))
}

// actorKeyLocked caches non-enemy actorKey strings on the engine under e.mu.Lock().
func (e *CombatEngine) actorKeyLocked(f *CombatFighter) string {
	if f == nil {
		return "#0"
	}
	if f.Side == SideEnemy && f.Position >= 0 && int(f.Position) < len(enemyActorKeys) {
		return enemyActorKeys[f.Position]
	}
	if e == nil {
		return actorKey(f)
	}
	k := actorPosKey{side: f.Side, pos: f.Position}
	if s, ok := e.actorKeyCache[k]; ok {
		return s
	}
	s := string(f.Side) + "#" + strconv.Itoa(int(f.Position))
	if e.actorKeyCache == nil {
		e.actorKeyCache = make(map[actorPosKey]string, 8)
	}
	e.actorKeyCache[k] = s
	return s
}

// pendingActors returns living units that have not acted yet this round.
// Callers must hold e.mu.
// sortedFighters 按 Position 升序返回一张单位表的快照（确定性遍历）。
//
// t62-info：Go map 迭代序随机，凡是"相等则保留先到者"的挑选
// （highestCharged / fastestPending）都会在不同进程里选出不同单位，
// 表现为同一份存档、同一操作序列打出的战报不一致。所有需要遍历
// 参战单位的判定都必须经过这里，禁止直接 range map。
func fighterSortLess(a, b *CombatFighter) bool {
	if a.Position != b.Position {
		return a.Position < b.Position
	}
	if a.Side != b.Side {
		return a.Side < b.Side
	}
	return a.ID < b.ID
}

func sortedFighters(m map[int32]*CombatFighter) []*CombatFighter {
	if len(m) == 0 {
		return nil
	}
	out := make([]*CombatFighter, 0, len(m))
	for _, f := range m {
		if f != nil {
			out = append(out, f)
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && fighterSortLess(out[j], out[j-1]); j-- {
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out
}

// BuildRoundStartPush constructs MsgID: 6015
func (e *CombatEngine) BuildRoundStartPush() *pb.RoundStart_S2C_Push {
	e.mu.Lock()
	defer e.mu.Unlock()

	actor := e.CurrentActor
	if actor == nil {
		actor = e.Players[1]
	}
	if actor == nil {
		// All units dead / corrupt engine: emit a minimal push instead of
		// panicking the conn loop on actor.Side deref.
		// t12：fallback 的 currentroundactor 必须字段齐全。
		// CombatUnitDataBag 的 side/id/showid/pos/hp/maxhp/cp/shield/proceeding/
		// level/isag/iselite/mask/weary/life 全是 **required**，留空会让
		// proto.Marshal 直接报 "required field ... not set"，而调用点
		// （server/network/tcp_server.go:1772）是 `pushBytes, _ := proto.Marshal(push)`，
		// 错误被丢弃 ⇒ 客户端会收到一包**空 body** 的 6016，比 panic 更难查。
		// 这里下发一个零值但线格式合法的占位单位（side 用本方阵营，id/pos 为 0），
		// 客户端 ReciveRoundStartPush 按字段逐项读取，不会因 nil 崩。
		fallbackBag := &pb.CombatActionDataBag{
			Round: proto.Int32(e.Round),
			Currentroundactor: &pb.CombatUnitDataBag{
				Side:       proto.String(string(e.playerSide)),
				Id:         proto.Int32(0),
				Showid:     proto.Int32(0),
				Pos:        proto.Int32(0),
				Hp:         proto.Int32(0),
				Maxhp:      proto.Int32(0),
				Cp:         proto.Int32(0),
				Shield:     proto.Int32(0),
				Proceeding: proto.Float32(0),
				Skilllist:  []*pb.SkillInfoDataBag{},
				Level:      proto.Int32(0),
				Isag:       proto.Bool(false),
				Iselite:    proto.Bool(false),
				Mask:       proto.Int32(0),
				Weary:      proto.Int32(0),
				Life:       proto.Int32(0),
			},
			Roleproceedlist: []*pb.CombatRefreshProceedDataBag{},
			Skipround:       proto.Int32(0),
			Hasresult:       proto.Bool(false),
			Resultparam:     proto.String(""),
			Deathlist:       []*pb.CombatDeathDataBag{},
			Patchlist:       []*pb.CombatUnitDataBag{},
			Cdlist:          []*pb.SkillInfoDataBag{},
			Battleid:        proto.Int32(e.BattleID),
			Waveindex:       proto.Int32(e.Wave),
			Sideacemetery:   []*pb.CombatUnitDataBag{},
			Sidebcemetery:   []*pb.CombatUnitDataBag{},
			// t64：支援能量/三态必须下发真值 —— 客户端 RefreshSupportPt(:927-939)
			// 用 fill=supportpt/maximumEnergy 画支援条，RefreshSupportBtns(:941-972)
			// 用 suppt<supportCheck 判灰；恒 0 会让支援按钮永远灰色点不动。
			Supportpt:    proto.Int32(e.supportPt),
			Supportready: proto.Int32(e.supportReadyLocked()),
			Sideroundnum: proto.Int32(e.Round),
			Reinlist:     []*pb.CombatUnitDataBag{},
		}
		attachBuffEffects(fallbackBag, fActionPrepareBE, e.pendingEffects)
		attachBuffStates(fallbackBag, fActionPrepareBS, e.buffStateBagsLocked(true))
		return &pb.RoundStart_S2C_Push{CombatActionDataBag: fallbackBag, Timeout: proto.Int32(30)}
	}

	// t252：行动条一律下发均分槽位投影（见 proceed_display.go）。
	// 支援位也进列表：它原先没有条目 ⇒ 卡片永远停在最左端，位置也不受控。
	disp := e.proceedDisplayLocked()
	proceedList := make([]*pb.CombatRefreshProceedDataBag, 0, len(disp))
	for _, pos := range []int32{1, 2, 3, 4} {
		if p, ok := e.Players[pos]; ok && p != nil && !p.IsDead {
			proceedList = append(proceedList, &pb.CombatRefreshProceedDataBag{
				Side:         proto.String(string(p.Side)),
				Pos:          proto.Int32(p.Position),
				Proceedvalue: proto.Float32(displayProceeding(disp, p)),
			})
		}
	}
	for _, pos := range []int32{1, 2, 3, 4} {
		if em, ok := e.Enemies[pos]; ok && em != nil && !em.IsDead {
			proceedList = append(proceedList, &pb.CombatRefreshProceedDataBag{
				Side:         proto.String(string(em.Side)),
				Pos:          proto.Int32(em.Position),
				Proceedvalue: proto.Float32(displayProceeding(disp, em)),
			})
		}
	}
	for _, u := range e.supportUnits {
		if u == nil {
			continue
		}
		if v, ok := disp[sideKey(e.playerSide, u.Pos)]; ok {
			proceedList = append(proceedList, &pb.CombatRefreshProceedDataBag{
				Side:         proto.String(string(e.playerSide)),
				Pos:          proto.Int32(u.Pos),
				Proceedvalue: proto.Float32(v),
			})
		}
	}

	skipRound := int32(0)
	if actor.IsDead {
		skipRound = 9
	} else if IsFighterStunned(actor) {
		skipRound = 1
	}
	hasResult := e.checkVictoryLocked() || e.allPlayersDeadLocked()

	boundaryDeaths := e.drainBoundaryDeathListLocked()
	boundaryPatches := e.drainBoundaryPatchListLocked()
	e.pruneBoundaryPatchedMorphStagesLocked(boundaryPatches)
	prepareEffects := dedupeNonActorCPSyncEffects(e.reconcilePendingSilentHPSyncLocked(e.pendingEffects))
	e.reconcilePrepareShieldsLocked(prepareEffects)

	// t20：preparebelist(6)/preparebslist(7) 在服务端 pb 里缺失，用 unknown-field 注入补齐；
	// 客户端 CombatDataManager.ReciveRoundStartPush（CombatDataManager.lua:160-161）逐字段还原这两个列表。
	startBag := &pb.CombatActionDataBag{
		Round: proto.Int32(e.Round),
		Currentroundactor: &pb.CombatUnitDataBag{
			Side:   proto.String(string(actor.Side)),
			Id:     proto.Int32(actor.ID),
			Showid: proto.Int32(actor.ShowID),
			Pos:    proto.Int32(actor.Position),
			Hp:     proto.Int32(actor.HP),
			Maxhp:  proto.Int32(e.displayMaxHP(actor)),
			Cp:     proto.Int32(actor.CP),
			Shield: proto.Int32(actor.Shield),
			// B8：与 roleproceedlist / 6018 alivelist 用同一个行动条投影。
			// 客户端本版并不读这个字段（CombatActorBase.lua:426 直接置 0，
			// 随后 CombatMainController.lua:820-823 把当前行动者强制成 1），
			// 但同一单位的「原始进度」与「投影进度」混发会让行动条在
			// 6016/6018 之间出现两种坐标系，故统一成投影。
			Proceeding:   proto.Float32(displayProceeding(disp, actor)),
			Skilllist:    snapshotSkills(actor),
			Level:        proto.Int32(actor.Level),
			Isag:         proto.Bool(actor.Side == e.playerSide || actor.skillsFromPlayerSquad),
			Iselite:      proto.Bool(false),
			Mask:         proto.Int32(0),
			Weary:        proto.Int32(actor.Weary),
			Life:         proto.Int32(fighterLife(actor)),
			Showbufflist: showBufflistFor(actor),
		},
		Roleproceedlist: proceedList,
		Skipround:       proto.Int32(skipRound),
		Hasresult:       proto.Bool(hasResult),
		Resultparam:     proto.String(""),
		Deathlist:       boundaryDeaths,
		Patchlist:       boundaryPatches,
		Cdlist:          []*pb.SkillInfoDataBag{},
		Battleid:        proto.Int32(e.BattleID),
		Waveindex:       proto.Int32(e.Wave),
		Sideacemetery:   []*pb.CombatUnitDataBag{},
		Sidebcemetery:   []*pb.CombatUnitDataBag{},
		Supportpt:       proto.Int32(e.supportPt),
		Supportready:    proto.Int32(e.supportReadyLocked()),
		Sideroundnum:    proto.Int32(e.Round),
		Combatdicelist:  e.combatDiceListLocked(),
		Reinlist:        []*pb.CombatUnitDataBag{},
	}
	attachBuffEffects(startBag, fActionPrepareBE, prepareEffects)
	attachBuffStates(startBag, fActionPrepareBS, e.buffStateBagsLocked(true))
	e.captureRoundVitalsLocked()
	return &pb.RoundStart_S2C_Push{
		CombatActionDataBag: startBag,
		Timeout:             proto.Int32(30),
	}
}

// cpOfLocked 返回指定阵营/位置的当前充能值（callers 必须持锁）。
func (e *CombatEngine) recordBoundaryDeathLocked(f *CombatFighter) {
	if e == nil || f == nil || !f.IsDead {
		return
	}
	for _, d := range e.pendingBoundaryDeaths {
		if d.Side == f.Side && d.Pos == f.Position {
			return
		}
	}
	e.pendingBoundaryDeaths = append(e.pendingBoundaryDeaths, DeadUnit{Side: f.Side, Pos: f.Position})
}

func (e *CombatEngine) drainBoundaryDeathListLocked() []*pb.CombatDeathDataBag {
	if e == nil || len(e.pendingBoundaryDeaths) == 0 {
		return []*pb.CombatDeathDataBag{}
	}
	out := make([]*pb.CombatDeathDataBag, 0, len(e.pendingBoundaryDeaths))
	for _, d := range e.pendingBoundaryDeaths {
		out = append(out, &pb.CombatDeathDataBag{
			Side: proto.String(string(d.Side)),
			Pos:  proto.Int32(d.Pos),
		})
	}
	e.pendingBoundaryDeaths = nil
	return out
}

// queueNonActorCPSyncLocked 通过 51999019（beInfluence=11023）同步非行动者 CP 至客户端，
// 若当前队列已存在同目标的 51999019 条目则就地刷新至最新 CP 防重复堆积。
func (e *CombatEngine) queueNonActorCPSyncLocked(f *CombatFighter) {
	if e == nil || f == nil || f.BaseCP <= 0 {
		return
	}
	side := string(f.Side)
	list := &e.pendingEffects
	if e.inStage {
		list = &e.stagePostEffects
	}
	for i := len(*list) - 1; i >= 0; i-- {
		w := &(*list)[i]
		if w.Side == side && w.Pos == f.Position && w.EffectID == b17SayaCPEffectID {
			w.Param2 = float32(f.CP)
			return
		}
	}
	e.queueBuffEffectLocked(buffEffectWire{
		Side:     side,
		Pos:      f.Position,
		EffectID: b17SayaCPEffectID,
		Param2:   float32(f.CP),
	})
}

// dedupeNonActorCPSyncEffects 合并同一批次内同一单位重复的 51999019（beInfluence=11023 绝对 CP 设置）
// 同步条目，仅保留该单位最后一次写入的最新 CP 值（避免 t47AddEnergyLocked 与直写路径重复下发）。
func dedupeNonActorCPSyncEffects(effects []buffEffectWire) []buffEffectWire {
	if len(effects) <= 1 {
		return effects
	}
	lastIdx := make(map[pushUnitKey]int, 4)
	dup := false
	for i, w := range effects {
		if w.EffectID != b17SayaCPEffectID {
			continue
		}
		k := pushUnitKey{side: w.Side, pos: w.Pos}
		if _, seen := lastIdx[k]; seen {
			dup = true
		}
		lastIdx[k] = i
	}
	if !dup {
		return effects
	}
	out := make([]buffEffectWire, 0, len(effects))
	for i, w := range effects {
		if w.EffectID == b17SayaCPEffectID {
			k := pushUnitKey{side: w.Side, pos: w.Pos}
			if lastIdx[k] != i {
				continue
			}
		}
		out = append(out, w)
	}
	return out
}

// cpOfLocked 返回指定阵营/位置的当前充能值（callers 必须持锁）。
// t52：6018 的 actorcp 是真值 = 行动者 CP（客户端 maxcp = ArmorgirlData.baseCP，
// CombatActorBase.lua:209 RefreshRoleCP 只在 maxcp>0 时刷新充能条）。
// 找不到单位（被召支援/已死亡移除）时回退 0，绝不写死 100。
func (e *CombatEngine) cpOfLocked(side UnitSide, pos int32) int32 {
	if pos <= 0 {
		return 0
	}
	var m map[int32]*CombatFighter
	if side == e.playerSide {
		m = e.Players
	} else {
		m = e.Enemies
	}
	if f, ok := m[pos]; ok && f != nil {
		return f.CP
	}
	return 0
}

// currentActorCPLocked 返回当前行动者的充能值（无行动者时回退首个存活我方）。
// 只服务 6018 的 CombatRoundDataBag.maincp（客户端 RefreshRoleCP(maincp, true)
// 走"主行动"帧，带充能条动画）。
//
// t16/B8 纠正：6016 的 CombatActionDataBag **没有** maincp 字段（proto 逐字段核对），
// CP 只经 currentroundactor.cp 下发；本函数的两处调用点（emptyRoundSkillBagLocked、
// BuildRoundSkillPush）都在 6018。旧注释「6016 的 CombatActionDataBag.maincp」是笔误。
func (e *CombatEngine) currentActorCPLocked() int32 {
	if e.CurrentActor != nil {
		return e.CurrentActor.CP
	}
	for pos := int32(1); pos <= int32(len(e.Players))+8; pos++ {
		if p, ok := e.Players[pos]; ok && p != nil && !p.IsDead {
			return p.CP
		}
	}
	return 0
}

// fighterByID returns the living fighter with the given ArmorGirl table ID,
// searching players first, then enemies. Returns nil for unknown IDs or
// dead units (a dead actor must never execute). Callers must hold e.mu.
//
// t61：按位置升序扫描，禁止遍历 map —— 同一波次里可能存在 ID 完全相同的多个单位
// （例：Enemywave 22010201 = [20102041, 20102041]，1-2 第一战的两只同名傀儡），
// 而客户端 6017 只带表 ID、不带位置。map 遍历序随机会让「谁执行这次技能」在两次
// 运行之间漂移，表现为偶发的技能/召唤落到另一只身上（t55 召唤用例 1/N 失败即此因）。
func (e *CombatEngine) fighterByID(agID int32) *CombatFighter {
	if agID == 0 {
		return nil
	}
	if f := fighterByPos(e.Players, agID); f != nil {
		return f
	}
	return fighterByPos(e.Enemies, agID)
}

// fighterByPos 在给定 map 里按位置 1..N 升序找第一个存活的同 ID 单位。
// 位置上限取 len(map)+8，给「位置不连续」的历史数据留余量（与 currentActorCPLocked 同款）。
func fighterByPos(m map[int32]*CombatFighter, agID int32) *CombatFighter {
	for pos := int32(1); pos <= int32(len(m))+8; pos++ {
		if u, ok := m[pos]; ok && u != nil && u.ID == agID && !u.IsDead {
			return u
		}
	}
	return nil
}

// emptyRoundSkillBagLocked 构造「本回合没有技能演出」的 CombatRoundDataBag。
//
// 唯一来源：BuildRoundSkillPush 在 LastSkillRes==nil 时的分支，以及 t10/B1 入口裁决
// 拒绝非法 6017 时补发的解锁包（见 combat/skill_gate.go BuildEmptyRoundSkillPush）。
// 两者必须同形，否则「空包」会变成第二种协议形态，客户端回放路径就无法互证。
//
// 所有 repeated 字段显式给空表：客户端 CombatDataManager.lua:246-286 对本包每个
// list 都做 `for i = 1, #list`，显式空表可避免依赖 protobuf 实现对未上报 repeated
// 字段的默认值行为。
func (e *CombatEngine) emptyRoundSkillBagLocked() *pb.CombatRoundDataBag {
	roundSide := e.playerSide
	if e.CurrentActor != nil && e.CurrentActor.Side != "" {
		roundSide = e.CurrentActor.Side
	}
	return &pb.CombatRoundDataBag{
		Roundnum:       proto.Int32(e.Round),
		Mainskillindex: proto.Int32(1),
		Fightlist:      []*pb.CombatStageDataBag{},
		Cdlist:         []*pb.SkillInfoDataBag{},
		Alivelist:      []*pb.CombatUnitDataBag{},
		Deathlist:      []*pb.CombatDeathDataBag{},
		Patchlist:      []*pb.CombatUnitDataBag{},
		Hasresult:      proto.Bool(false),
		Resultparam:    proto.String(""),
		Maincp:         proto.Int32(e.currentActorCPLocked()),
		Assistsup1:     proto.Int32(0),
		Assistsup2:     proto.Int32(0),
		Battleid:       proto.Int32(e.BattleID),
		Waveindex:      proto.Int32(e.Wave),
		Roundside:      proto.String(string(roundSide)),
	}
}

// BuildRoundSkillPush returns the current round skill push (6018).
func (e *CombatEngine) BuildRoundSkillPush() *pb.RoundSkill_S2C_Push {
	e.mu.Lock()
	defer e.mu.Unlock()
	// The first Project consumed one-shot stage data. Reuse that immutable fact;
	// reading a push must never run or drain the cast a second time.
	if rt, res := e.skillFWLive, e.LastSkillRes; rt != nil && res != nil && res.roundPushCastKey != "" {
		if cached := rt.casts[res.roundPushCastKey]; cached.Native == res && cached.Push != nil {
			return proto.Clone(cached.Push).(*pb.RoundSkill_S2C_Push)
		}
	}
	return e.buildRoundSkillPushLocked()
}

// buildRoundSkillPushLocked 是同形状的锁内构包基元：调用方必须已持 e.mu 独占。
// rt.Project 在锁内构包时只能用它，绝不能再调用会取锁的公开方法。
// 字段与实际消费时点（含 t60 COUNTER/ADDITION 队列的一次性消费）保持不变。
func (e *CombatEngine) buildRoundSkillPushLocked() *pb.RoundSkill_S2C_Push {
	// t60：Fightlist 现在会在打包时消费 COUNTER/ADDITION 队列，必须持写锁。

	res := e.LastSkillRes
	if res == nil {
		return &pb.RoundSkill_S2C_Push{CombatRoundDataBag: e.emptyRoundSkillBagLocked()}
	}

	var targetList []*pb.TargetUnitDataBag
	if n := len(res.TargetHits) + len(res.ShareEchoes); n > 0 {
		targetList = make([]*pb.TargetUnitDataBag, 0, n)
	}
	for _, hit := range res.TargetHits {
		if hit.ViaPostbe && hit.DmgType == 5 {
			continue
		}
		targetList = append(targetList, &pb.TargetUnitDataBag{
			DmgType:     proto.Int32(hit.DmgType),
			FinalValue:  proto.Int32(hit.DamageValue),
			PosIndex:    proto.Int32(hit.PosIndex),
			FinalHp:     proto.Int32(hit.FinalHp),
			NumSide:     proto.String(string(hit.Side)),
			FinalShield: proto.Int32(hit.FinalShield),
			MainTarget:  proto.Bool(hit.MainTarget),
			OrigenIndex: proto.Int32(hit.PosIndex),
		})
	}
	// B26：15401602 常驻友军分担的「分担者 HP/盾」表现层投影（本字段唯一读点）。
	// 不进 res.TargetHits：那条链被 40+ 处效果逻辑读（命中数/反击/onhit/追加判定），
	// 往那里塞条目会改战斗行为；这里只是把已发生的真实 HP/盾变化补成一条表现条目。
	// 同一 cast 里若分担者随后又被 AOE 直接命中，早期快照会把它的 HP 覆盖回去，
	// 所以 FinalHp/FinalShield 一律取**打包时**的当前值 —— 条目顺序不影响最终血量。
	//
	// #25（B6-T1 Option A · 援护格挡换位演出）：5053/5060 的单体主舞台分担 echo 带
	// OriginPos=原受击位。只有 guardSwapOriginForStageLocked 的严格结构白名单通过
	// （单体主舞台、唯一原受击真实伤害条目、唯一挡刀者 echo、同侧 1..6、双方非致死、
	// 双方换位动画完备）才把该 echo 的 OrigenIndex 下发为原受击位，客户端据此播放
	// GoBackBlock/BeBlockAction 挡刀换位；其余一律保持 OrigenIndex == PosIndex 的
	// 既有行为。伤害/血量/盾值与白名单完全无关（20% 分担数值不变）。
	swapOrigin := e.guardSwapOriginForStageLocked(res)
	for _, echo := range res.ShareEchoes {
		finalHp, finalShield := echo.FinalHp, echo.FinalShield
		if f := e.fighterLocked(echo.Side, echo.PosIndex); f != nil {
			finalHp, finalShield = f.HP, f.Shield
		}
		origen := echo.PosIndex
		if swapOrigin > 0 && echo.OriginPos == swapOrigin {
			origen = echo.OriginPos
		}
		targetList = append(targetList, &pb.TargetUnitDataBag{
			DmgType:     proto.Int32(echo.DmgType),
			FinalValue:  proto.Int32(echo.DamageValue),
			PosIndex:    proto.Int32(echo.PosIndex),
			FinalHp:     proto.Int32(finalHp),
			NumSide:     proto.String(string(echo.Side)),
			FinalShield: proto.Int32(finalShield),
			MainTarget:  proto.Bool(false),
			OrigenIndex: proto.Int32(origen),
		})
	}

	var deathList []*pb.CombatDeathDataBag
	if len(res.DeadUnits) > 0 {
		deathList = make([]*pb.CombatDeathDataBag, 0, len(res.DeadUnits))
	}
	for _, d := range res.DeadUnits {
		deathList = append(deathList, &pb.CombatDeathDataBag{
			Side: proto.String(string(d.Side)),
			Pos:  proto.Int32(d.Pos),
		})
	}

	// B8：alivelist 只装「本次演出新入场」的单位（召唤/复活），不是全场存活单位。
	// 客户端把它交给 DelayDisplayPatch = Kill + 重建 + 复活特效，
	// 只在 aliveEvt>0 的演出里触发（见 spawnedUnitBagsLocked 的完整推导）。
	aliveList := e.spawnedUnitBagsLocked()
	// 立刻消费掉登记：同一包里后面追加的支援/浮空支援 stage 不能重复带同一批召唤物
	// （每个 stage 的 alivelist 都会被客户端的 aliveEvt 消费一次）。
	e.clearSpawnedLocked()

	sumID, branchID, ovID := res.SkillSumID, res.SkillBranchID, res.SkillOvID

	// t30 A1：stageparam 由「技能槽位」如实映射，不再恒为 MAIN。
	//
	// 客户端真源（work/device_now/CombatDataManager.lua:238-282 ReciveRoundSkillPush）：
	//
	//	MAIN/APPEND      -> combatfightdata[MAIN] / [APPEND] 单值
	//	PREPARE/COUNTER/ADDITION/SPSKILL -> table.insert(..., combatfightdata[stageparam])
	//
	// 而 StageChecker（CombatMainController.lua:1269-1331）在 STANDBY 时
	// `elseif currentfightdata[CONST.ROUNDSTAGE.MAIN] then RoundMainBegin() else beginWithoutMain()`；
	// 战斗界面内 Subsequent push 走 `currentstage == MAIN or APPEND` 分支，按
	// COUNTER → ADDITION → SPSKILL → RoundEnd 顺序消费。
	// ⇒ 把必杀技的 stage 标成 SPSKILL 后，客户端会走 RoundSPSkillBegin，
	//   该分支同样调 StageReset + ActorStart（CombatMainController.lua:1510-1523），
	//   演出链与 MAIN 完全一致，只是把「本回合最后一个 stage」的语义标出来。
	//
	// 判定用 skillPos 而非 isCharge：SkilloverviewData_Xls 的 isCharge==1 共 188 行，
	// note 全是 boss/航点/讨伐专用技（如 15000682「航点天鹅2技能」），玩家战姬
	// 必杀槽（skillPos==3）的 isCharge 恒为 0 —— 用 isCharge 会把 boss 蓄力技误判成 SPSKILL。
	// t35：stageparam=5 必须同时满足「必杀槽 + 蓄力(isCharge)」；玩家普通 S3
	// 一律保持 MAIN(1)。依据 CombatMainController.lua:1445 TryStartAppend：
	// 只有 currentstage == CONST.ROUNDSTAGE.MAIN 才会排 APPEND 追击。
	stageparam := int32(1) // ROUNDSTAGE.MAIN
	if res.IsSPSkill && res.IsCharge {
		stageparam = int32(5) // ROUNDSTAGE.SPSKILL（Boss 蓄力/特殊支援演播）
	}

	stage := &pb.CombatStageDataBag{
		Stageparam:    proto.Int32(stageparam),
		Actside:       proto.String(string(res.ActorSide)),
		Actpos:        proto.Int32(res.ActorPos),
		Skillsumid:    proto.Int32(sumID),
		Skillbranchid: proto.Int32(branchID),
		Skillovid:     proto.Int32(ovID),
		Targetlist:    targetList,
		Deathlist:     deathList,
		Alivelist:     aliveList,
		Battleid:      proto.Int32(e.BattleID),
		Waveindex:     proto.Int32(e.Wave),
		Supportparam:  proto.Int32(0),
		Supportpt:     proto.Int32(e.supportPt),
		Actorcp:       proto.Int32(e.cpOfLocked(res.ActorSide, res.ActorPos)),
	}

	// t48 P1：CombatStageDataBag 的 prebe(8)/prebs(9)/postbe(10)/postbs(11)。
	// 服务端 pb 无这四列 → unknown-field 注入（Msg.proto:650-669 字段号逐字核对）。
	postEffects := e.stagePostEffectsWithNoSegHealsLocked(res, e.stagePostEffects)
	postEffects = e.reconcileSilentHPSyncEffectsLocked(res, postEffects)
	postEffects = dedupeNonActorCPSyncEffects(postEffects)
	if !e.isProloguePresentationSuppressedLocked() {
		attachBuffEffects(stage, fStagePreBE, e.stagePreEffects)
		attachBuffStates(stage, fStagePreBS, e.stagePreStates)
		attachBuffEffects(stage, fStagePostBE, postEffects)
		mainPostStates := e.stagePostStates
		if len(e.extraStageAppliances) > 0 {
			mainPostStates = e.buffStateBagsForLocked(true, e.extraStageAppliances)
		}
		attachBuffStates(stage, fStagePostBS, mainPostStates)
	}
	// 同一 6018 包里，postbs 已经首播的施加事件不得在 roundendbs 再次标 new。
	// 只按完整事件身份去重：不同来源/目标/叠层或后续新施加仍是合法首播。
	stageAppliances := mergeBuffAppliances(nil, e.stageStateAppliances)
	e.stageStateAppliances = nil
	e.stagePreEffects = nil
	e.stagePreStates = nil
	e.stagePostEffects = nil
	e.stagePostStates = nil

	// t20：roundendbe(8)/roundendbs(9) 服务端 pb 缺失，unknown-field 注入；
	// 客户端 CombatDataManager.lua:283 收 6018 时还原 roundendbs / roundendbe。
	// BUG-MIRROR-01/02：Hasresult 与修罗退出舞台抑制须对双侧全灭对称（保留 res.AllEnemiesDead 的 PVE 语义）。
	battleOver := res.AllEnemiesDead || e.allPlayersDeadLocked()
	roundBag := &pb.CombatRoundDataBag{
		Roundnum:       proto.Int32(e.Round),
		Mainskillindex: proto.Int32(res.SkillIdx),
		Fightlist:      []*pb.CombatStageDataBag{stage},
		Hasresult:      proto.Bool(battleOver),
		Resultparam:    proto.String(""),
		Cdlist:         res.CooldownUpdates,
		Alivelist:      aliveList,
		Deathlist:      []*pb.CombatDeathDataBag{}, // Units killed during skill are already in stage.Deathlist; duplicating here causes client double-kill nil crash in DelayDisplayDie
		// t42：本段新入场单位同时作为 round-end patchlist。客户端在 RoundEnd 调用
		// DelayDisplayPatch 重建角色；与 alivelist 同源、同去重键，绝不另造一份字段。
		Patchlist:  aliveList,
		Maincp:     proto.Int32(e.cpOfLocked(res.ActorSide, res.ActorPos)),
		Battleid:   proto.Int32(e.BattleID),
		Waveindex:  proto.Int32(e.Wave),
		Assistsup1: proto.Int32(0),
		Assistsup2: proto.Int32(0),
		Roundside:  proto.String(string(res.ActorSide)),
	}
	// 追加舞台跨帧护栏：pendingExtraStages 可能在上一次 6018 已发出之后才产生
	// （回合末 DOT 致死触发的追击/协战等）。打包前逐个复核 wave/演员真实存活态，
	// 杜绝把「客户端已删除的死演员」重新下发（StageReset nil 解引用 → 永久卡战斗）。
	// 只拦演员已死/已换波且本舞台 Deathlist 未声明该演员死亡的条目；本段结算致死
	// （Deathlist 含演员自身）仍保留，客户端要播完最后一击再死。
	//
	// BUG-WIRE-01：pendingExtraStages 已在 ExecuteSkill 内更早结算（t1），必须在
	// t60TakeStagesSettledLocked（t2，打包时才真实扣血）之前合入 Fightlist，
	// 否则同 Stageparam 下 t60(t2) 会排在 extra(t1) 之前导致客户端血条倒流，且 t60 击杀
	// 也会误杀早已合法完成的 extra 舞台。t60 结算后再兜底排空一次以承接 t60 死亡触发。
	drainPendingExtra := func() {
		if len(e.pendingExtraStages) > 0 {
			keptExtra := make([]*pb.CombatStageDataBag, 0, len(e.pendingExtraStages))
			for _, st := range e.pendingExtraStages {
				if st == nil {
					continue
				}
				if st.GetWaveindex() > 0 && st.GetWaveindex() != e.Wave {
					log.Printf("[COMBAT] 6018 拦截跨帧死演员 stage=%d battleId=%d wave=%d->%d side=%s pos=%d ov=%d",
						st.GetStageparam(), e.BattleID, st.GetWaveindex(), e.Wave, st.GetActside(), st.GetActpos(), st.GetSkillovid())
					continue
				}
				if st.GetSupportparam() == 0 && st.GetActpos() > 0 && st.GetActpos() <= 6 &&
					!stageDeathDeclares(st.GetDeathlist(), st.GetActside(), st.GetActpos()) &&
					e.pushFighterGoneLocked(st.GetActside(), st.GetActpos()) {
					log.Printf("[COMBAT] 6018 拦截跨帧死演员 stage=%d battleId=%d side=%s pos=%d ov=%d sum=%d branch=%d wave=%d",
						st.GetStageparam(), e.BattleID, st.GetActside(), st.GetActpos(), st.GetSkillovid(), st.GetSkillsumid(), st.GetSkillbranchid(), e.Wave)
					continue
				}
				// #20：攻击型追击/反击段目标全灭校验 —— 所有目标均已死/不可渲染且均非本段
				// 击杀时，客户端没有任何可演出的受击对象，整段安全丢弃；旧实现只校验出手者，
				// 带着客户端已 Kill() 的死目标下发表现为「触发追击的一瞬间敌人模型整片消失」。
				if e.pendingAttackStageTargetsAllGoneLocked(st) {
					log.Printf("[COMBAT] 6018 拦截目标全灭追击段 stage=%d battleId=%d side=%s pos=%d ov=%d sum=%d branch=%d targets=%d",
						st.GetStageparam(), e.BattleID, st.GetActside(), st.GetActpos(), st.GetSkillovid(), st.GetSkillsumid(), st.GetSkillbranchid(), len(st.GetTargetlist()))
					continue
				}
				keptExtra = append(keptExtra, st)
			}
			roundBag.Fightlist = append(roundBag.Fightlist, keptExtra...)
			e.pendingExtraStages = nil
		}
		if len(e.pendingExtraCooldowns) > 0 {
			roundBag.Cdlist = append(roundBag.Cdlist, e.pendingExtraCooldowns...)
			e.pendingExtraCooldowns = nil
		}
		if len(e.extraStageAppliances) > 0 {
			stageAppliances = mergeBuffAppliances(stageAppliances, e.extraStageAppliances)
			e.extraStageAppliances = nil
		}
	}
	drainPendingExtra()
	// t60：同一 6018 包内追加 COUNTER/ADDITION stage；放在先结算的 pendingExtraStages 之后。
	// Keep the combat ordering unchanged. Only the original helper may
	// occupy the client's single APPEND slot after the full list is known.
	soloAssist := len(e.t60Actions) == 1 && e.t60Actions[0].ordinaryAssist
	var helperStage *pb.CombatStageDataBag
	for _, st := range e.t60TakeStagesSettledLocked(res) {
		if soloAssist {
			helperStage = st
		}
		roundBag.Fightlist = append(roundBag.Fightlist, st)
	}
	drainPendingExtra()
	battleOver = res.AllEnemiesDead || e.allPlayersDeadLocked()
	if !battleOver && !e.pendingStrikeAllDead {
		if exitStages := e.heroBatch06ShuraModeExitStagesForPushLocked(res); len(exitStages) > 0 {
			roundBag.Fightlist = append(roundBag.Fightlist, exitStages...)
		}
	}
	e.backfillStageDisplayIDsLocked(stage)
	ensureStageMainTarget(stage)
	kept := roundBag.Fightlist[:1]
	for _, st := range roundBag.Fightlist[1:] {
		if st == nil {
			continue
		}
		e.backfillStageDisplayIDsLocked(st)
		ensureStageMainTarget(st)
		kept = append(kept, st)
	}
	roundBag.Fightlist = kept
	stages := roundBag.Fightlist[1:]
	sort.SliceStable(stages, func(i, j int) bool { return stages[i].GetStageparam() < stages[j].GetStageparam() })
	// changeTarget 形态切换可能在 MAIN 或同回合 t60(COUNTER/ADDITION) 触发，
	// 必须在 t60 结算完后再合并去重，确保 6018.patchlist 下发包尾最新血量/形态/life。
	roundBag.Patchlist = e.drainSkillPatchBagsLocked(aliveList)
	// t64 / BUG-MIRROR-01：辅助段若打死任一方最后存活角色，最终结算标志必须跟着引擎状态走。
	battleOver = res.AllEnemiesDead || e.allPlayersDeadLocked()
	roundBag.Hasresult = proto.Bool(battleOver)
	roundBag.Maincp = proto.Int32(e.cpOfLocked(res.ActorSide, res.ActorPos))
	// 浮空/设备入场不占回合，但必须先于本回合玩家 MAIN 演出：takePendingSupportStageLocked
	// 将 21/31 标为 PREPARE，并追加到这里的同一 CombatRoundDataBag。客户端在 STANDBY
	// 优先消费 PREPARE，结束后继续同一包的 MAIN（CombatMainController.lua:1277-1288）。
	// 独立推空支援包会被 beginWithoutMain 提前结束回合。召回/自动离场/到期离场仍为 SPSKILL。
	//
	// 浮空支援的周期攻击（supportparam=23，APPEND）同样紧跟在这个包里：支援出手
	// 发生在玩家行动之后，一次 6018 消费完，不再单独占一包（旧实现那样做会让客户
	// 端把它当成玩家这一回合的行动）。
	if (e.playerSide != "" && res.ActorSide == e.playerSide) || (e.playerSide == "" && res.ActorSide != SideEnemy) {
		suppress := mergeBuffAppliances(stageAppliances, e.stageStateAppliances)
		pendingStage, priorExit, pendingKeys := e.takePendingSupportStageForPushLocked(suppress)
		if pendingStage != nil && pendingStage.GetStageparam() == SupportStageParamPrepare {
			roundBag.Fightlist = append(roundBag.Fightlist, pendingStage)
			pendingStage = nil
		}
		if e.pendingStrike != nil {
			roundBag.Fightlist = append(roundBag.Fightlist, e.pendingStrike)
			if e.pendingStrikeAllDead {
				roundBag.Hasresult = proto.Bool(true)
			}
			e.pendingStrike = nil
			e.pendingStrikeAllDead = false
		}
		if pendingStage != nil {
			roundBag.Fightlist = append(roundBag.Fightlist, pendingStage)
		}
		if priorExit != nil {
			roundBag.Fightlist = append(roundBag.Fightlist, priorExit)
		}
		if st := e.takePendingSupportEffectStageLocked(); st != nil {
			roundBag.Fightlist = append(roundBag.Fightlist, st)
		}
		if len(pendingKeys) > 0 {
			stageAppliances = mergeBuffAppliances(stageAppliances, pendingKeys)
		}
	}
	// CombatDataManager stores APPEND as a single value and plays it before
	// counters. Never overwrite a device strike or reorder a reaction chain.
	if helperStage != nil && len(roundBag.Fightlist) == 2 && roundBag.Fightlist[1] == helperStage &&
		stage.GetStageparam() == 1 && helperStage.GetStageparam() == 4 &&
		helperStage.GetActpos() >= 1 && helperStage.GetActpos() <= 6 &&
		helperStage.GetActside() == stage.GetActside() && helperStage.GetActpos() != stage.GetActpos() {
		helperStage.Stageparam = proto.Int32(2)
	}
	e.reconcileRoundFightlistLocked(roundBag)
	// A-02：客户端 CombatMainController.lua 仅在 MAIN(1)/APPEND(2) 下消费
	// APPEND(2)/COUNTER(3)/ADDITION(4) 队列；若本包主舞台为 SPSKILL(5) 且存在
	// 存活的 {2,3,4} 追加/反击/协战段，将主舞台提升为 MAIN(1)，避免吞掉反击/追击演出。
	promoteSPSkillMainIfReactionsPresent(roundBag)
	// A-03：将 t60/支援/追加段在 785 行之后写入 e.stageStateAppliances 的已首播键一并并入
	// stageAppliances 并清空，彻底杜绝同一 6018 包内 postbs 与 roundendbs 双标 buffisnew=true。
	stageAppliances = mergeBuffAppliances(stageAppliances, e.stageStateAppliances)
	e.stageStateAppliances = nil
	// roundendbe / roundendbs 放在状态终局变更之后拼装，保证退出修罗模式时已移除的 50046310 不再写入包尾状态。
	roundEndEffects := dedupeNonActorCPSyncEffects(e.pendingEffects)
	roundEndEffects = e.reconcileMainActorRoundEndGaugeLocked(roundBag, res, roundEndEffects)
	attachBuffEffects(roundBag, fRoundEndBE, roundEndEffects)
	attachBuffStates(roundBag, fRoundEndBS, e.buffStateBagsForLocked(true, stageAppliances))
	// BUG-WIRE-01：客户端强制按 PREPARE(6)->MAIN(1)->APPEND(2)->COUNTER(3)->ADDITION(4)->SPSKILL(5)
	// 分桶回放（CombatDataManager.lua:238-282）。当晚结算的 COUNTER(3) 排到早结算的 ADDITION(4)
	// 之前时，按客户端回放顺序反推多段 FinalHp/FinalShield 与段内 HP BuffEffect，保证血条单调且包尾对齐引擎。
	e.reconcileStagePlaybackFinalStateLocked(roundBag)
	e.reconcileRoundVitalsLocked(roundBag)
	// B8：本包已消费掉入场登记 —— 召唤只属于产生它的那一段演出，
	// 下一段不能重复「重新入场」（客户端 DelayDisplayPatch 会再 Kill 一次）。
	e.clearSpawnedLocked()
	return &pb.RoundSkill_S2C_Push{CombatRoundDataBag: roundBag}
}

// guardSwapOriginForStageLocked 是「援护格挡」换位演出（OrigenIndex != PosIndex）的
// 唯一放行门（#25 / B6-T1 §3.5.4 Option A）。返回本 MAIN 舞台唯一允许下发的原受击位；
// 0 = 不放行（所有 echo 保持 OrigenIndex == PosIndex 的既有行为）。
//
// 全部满足才放行（纯结构判定，不认技能 ID 列表）：
//  1. 仅单体主舞台：本舞台恰 1 条原受击【真实伤害】条目（DmgType ∉ {2,5,6}），
//     且非 Boss 蓄力 SPSKILL(stageparam=5)；反击/追加/协战舞台不投影 ShareEchoes，
//     天然不参与；
//  2. 唯一挡刀者：恰 1 条 OriginPos>0 且 !=PosIndex 的 5053/5060 分担 echo
//     （t103/B26/超猫/15400102 的团队分担 echo 一律 OriginPos=0，不在此列）；
//  3. 该 echo 的 OriginPos == 唯一真实伤害条目的 PosIndex 且同侧（挡刀者不是本舞台
//     另一个直接受击目标，AOE 多受击/多挡刀一律不演出，防全队乱跑）；
//  4. 双方位置均在 1..6（支援位 7-9 不在演员表）、双方单位真实在场；
//  5. 双方均非致死（避免死亡演出与 BeBlockAction/GoBackBlock 冲突；106054 客户端
//     HitListener:767 的 nil 保护尚未随包发布，致死场景必须由服务端挡下）；
//  6. 双方 ShowagData 换位动画七列完备（缺 awayAni/awayBackAni 的强化猫球
//     10080001-10080012、猫球兄贵 10060003 等行不演出，防 SetAnimation(0, nil) 异常）；
//  7. 施法者 Actpos 在 1..6（支援位出手不演出）。
//
// 伤害数值（20% 分担）、FinalValue/FinalHp/FinalShield 与本门完全无关：门只裁决
// 表现层 OrigenIndex 一个字段。
func (e *CombatEngine) guardSwapOriginForStageLocked(res *SkillExecutionResult) int32 {
	if e == nil || res == nil {
		return 0
	}
	// Boss 蓄力技走 SPSKILL(stageparam=5) 演播分支，不参与换位。
	if res.IsSPSkill && res.IsCharge {
		return 0
	}
	// 施法者必须占常规站位 1..6（支援位 7-9 不在 playerActorTable/enemyActorTable）。
	if res.ActorPos < 1 || res.ActorPos > 6 {
		return 0
	}
	// 恰 1 条原受击真实伤害条目。
	var originHit *TargetHit
	realDamage := 0
	for i := range res.TargetHits {
		h := &res.TargetHits[i]
		if isNonDamageTargetType(h.DmgType) {
			continue
		}
		realDamage++
		if realDamage > 1 {
			return 0
		}
		originHit = h
	}
	if originHit == nil {
		return 0
	}
	// 恰 1 条带 OriginPos 的挡刀 echo。
	var guardEcho *TargetHit
	guardEchoes := 0
	for i := range res.ShareEchoes {
		ec := &res.ShareEchoes[i]
		if ec.OriginPos <= 0 || ec.OriginPos == ec.PosIndex {
			continue
		}
		guardEchoes++
		if guardEchoes > 1 {
			return 0
		}
		guardEcho = ec
	}
	if guardEcho == nil {
		return 0
	}
	// echo 指向的原受击位必须就是那条真实伤害条目，且挡刀者不在本舞台直接受击集合。
	if guardEcho.OriginPos != originHit.PosIndex || guardEcho.Side != originHit.Side {
		return 0
	}
	if guardEcho.PosIndex < 1 || guardEcho.PosIndex > 6 || originHit.PosIndex < 1 || originHit.PosIndex > 6 {
		return 0
	}
	for i := range res.TargetHits {
		h := &res.TargetHits[i]
		if h.Side == guardEcho.Side && h.PosIndex == guardEcho.PosIndex {
			return 0
		}
	}
	// 双方非致死：死亡演出与 BeBlockAction/GoBackBlock 冲突（且 106054 的
	// HitListener nil 保护未随包发布），致死场景一律退回常规表现。
	if originHit.IsDead || guardEcho.IsDead {
		return 0
	}
	protector := e.fighterLocked(guardEcho.Side, guardEcho.PosIndex)
	origin := e.fighterLocked(originHit.Side, originHit.PosIndex)
	if protector == nil || origin == nil {
		return 0
	}
	// 双方换位动画完备（fail-closed：配表未载入/缺行/缺列一律不放行）。
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	if !mgr.ShowAGSwapAniComplete(protector.ShowID) || !mgr.ShowAGSwapAniComplete(origin.ShowID) {
		return 0
	}
	return guardEcho.OriginPos
}

// isProloguePresentationSuppressedLocked 判断引擎是否处于序章零注入演出模式。
// 仅 NewPrologueCombatEngine 同时冻结排异与禁用被动（wearyFrozen && passivesDisabled）；
// 避免非序章单测临时关闭 passivesDisabled 时误清段包 prebe/prebs/postbe/postbs。
func (e *CombatEngine) isProloguePresentationSuppressedLocked() bool {
	return e != nil && e.wearyFrozen && e.passivesDisabled
}

func (e *CombatEngine) captureStagePreStatesLocked() {
	if e.isProloguePresentationSuppressedLocked() {
		e.stagePreStates = nil
		return
	}
	e.stagePreStates = e.buffStateBagsLocked(false)
}

func (e *CombatEngine) refreshStagePostStatesLocked() {
	if e.isProloguePresentationSuppressedLocked() {
		e.stagePostStates = nil
		return
	}
	e.stagePostStates, e.stageStateAppliances = e.buffStateBagsWithAppliancesLocked(true, e.stageStateAppliances)
}

// ensureStageMainTarget 确保演出舞台的锚点语义（客户端 GetTargetCenterStamp 只用
// MainTarget 求镜头/冲刺/中心特效锚点，缺了会瞄 (0,0,0)）。三态判定（#22 P0-1/P1-1）：
//
// 态 1（存在真实伤害条目，DmgType ∉ {2,5,6}）：严格保持 Batch 4 语义 —— 治疗闪避/形态
// 条目一律不锚，优先保留已有伤害锚点，否则首个伤害条目升锚。SP 蕾拉 S2 的 by_damage
// 自愈条目（5）绝不可能顶掉伤害锚点。
//
// 态 2（无真实伤害条目但 Targetlist 非空）：不留空，按优先级恢复恰好 1 个锚点：
// 已标 MainTarget 的条目 > 首个治疗条目（5，战车戴安娜纯治疗舞台）> 首个非空条目
// （2/6，单体偏斜/必闪舞台）。旧实现在此留空，334 个单体攻击技在目标偏斜/必闪时
// goType=0 冲刺会送模型去世界原点 (0,0,0)。
//
// 态 3（Targetlist 为空）：返回 false，攻击型追击段由调用方识别丢弃；纯 Buff 自身
// 强化主舞台仍正常下发（客户端以 Wave 2 兜底 currentactor 锚点）。
func ensureStageMainTarget(st *pb.CombatStageDataBag) bool {
	if st == nil || st.GetActpos() > 6 || st.GetSupportparam() != 0 {
		return false
	}
	targets := st.GetTargetlist()
	if len(targets) == 0 {
		return false
	}
	hasDamage := false
	for _, t := range targets {
		if t != nil && !isNonDamageTargetType(t.GetDmgType()) {
			hasDamage = true
			break
		}
	}
	if hasDamage {
		// 态 1：只有真实伤害条目才能当主目标（Batch 4 收益零回退）。
		for _, t := range targets {
			if t != nil && t.GetMainTarget() && isNonDamageTargetType(t.GetDmgType()) {
				t.MainTarget = proto.Bool(false)
			}
		}
		for _, t := range targets {
			if t != nil && t.GetMainTarget() {
				return true
			}
		}
		for _, t := range targets {
			// #25（B6-T1 §3.3-4）：挡刀 echo（OrigenIndex != PosIndex）不做镜头/冲刺锚点
			// —— 它的 OrigenIndex 指向原受击者，若被提升为主目标，客户端 GetTargetCenterStamp
			// 会用已死/已移除的原受击者取锚，退化到 (0,0,0) 或 currentactor 兜底。
			if t != nil && !isNonDamageTargetType(t.GetDmgType()) && t.GetOrigenIndex() == t.GetPosIndex() {
				t.MainTarget = proto.Bool(true)
				return true
			}
		}
		return false
	}
	// 态 2：无伤害条目 —— 恢复恰好 1 个锚点，绝不留空。
	anchor := (*pb.TargetUnitDataBag)(nil)
	for _, t := range targets {
		if t != nil && t.GetMainTarget() {
			anchor = t
			break
		}
	}
	if anchor == nil {
		for _, t := range targets {
			if t != nil && t.GetDmgType() == 5 {
				anchor = t
				break
			}
		}
	}
	if anchor == nil {
		for _, t := range targets {
			if t != nil {
				anchor = t
				break
			}
		}
	}
	if anchor == nil {
		return false
	}
	for _, t := range targets {
		if t != nil {
			t.MainTarget = proto.Bool(t == anchor)
		}
	}
	return true
}

// isNonDamageTargetType 报告该 TargetUnitDataBag.DmgType 是否不产生真实伤害。
// 5=治疗、2=闪避、6=旧实现已排除的形态/无伤害标记；它们不参与主目标选择。
func isNonDamageTargetType(dmgType int32) bool {
	switch dmgType {
	case 2, 5, 6:
		return true
	}
	return false
}

func stageHasFriendlyEffectsOrNewStates(st *pb.CombatStageDataBag) bool {
	if st == nil {
		return false
	}
	actSide := st.GetActside()
	for _, be := range st.GetPostbe() {
		if be != nil && be.GetSide() == actSide {
			return true
		}
	}
	for _, bs := range st.GetPostbs() {
		if bs == nil || bs.GetSide() != actSide {
			continue
		}
		for _, item := range bs.GetBufflist() {
			if item != nil && item.GetBuffisnew() {
				return true
			}
		}
	}
	return false
}

func (e *CombatEngine) isEmptyAttackExtraStageLocked(st *pb.CombatStageDataBag) bool {
	if st == nil || st.GetActpos() > 6 || st.GetSupportparam() != 0 {
		return false
	}
	sp := st.GetStageparam()
	if sp != 3 && sp != 4 {
		return false
	}
	if len(st.GetTargetlist()) > 0 {
		// 剔除死目标后若只剩治疗(5)条目，这个「攻击舞台」已经没有任何有效伤害：
		// SP蕾拉 S2 的 by_damage 自愈会留下一条 DmgType=5 的自身治疗 hit。
		// 不得把治疗条目提升成主目标硬播，按空攻击舞台安全丢弃。
		// 注意闪避(2)不算空：那是「目标闪避后追击」的合法演出条目。
		onlyHealTargets := true
		for _, t := range st.GetTargetlist() {
			if t == nil {
				continue
			}
			if t.GetDmgType() != 5 {
				onlyHealTargets = false
				break
			}
		}
		if !onlyHealTargets {
			return false
		}
	}
	if len(st.GetAlivelist()) > 0 || len(st.GetDeathlist()) > 0 {
		return false
	}
	if stageHasFriendlyEffectsOrNewStates(st) {
		return false
	}
	return e.stageIsAttackSkillLocked(st)
}

// stageIsAttackSkillLocked 按配表判定舞台技能是否为「敌方攻击技」：sum 优先
// （BoxType==1 且非特殊类型），缺失时回退 overview 解析（另需 !Heals）。
func (e *CombatEngine) stageIsAttackSkillLocked(st *pb.CombatStageDataBag) bool {
	if st == nil {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	if sumID := st.GetSkillsumid(); sumID > 0 {
		if sum, ok := mgr.GetSkillSum(sumID); ok && sum != nil {
			return sum.BoxType == 1 && !IsSpecialSkillType(sum.SkillType)
		}
	}
	if ovID := st.GetSkillovid(); ovID > 0 {
		if rs := mgr.ResolveSkill(ovID, 1); rs != nil {
			return rs.BoxType == 1 && !rs.Heals && !IsSpecialSkillType(rs.SkillType)
		}
	}
	return false
}

// pendingAttackStageTargetsAllGoneLocked 报告攻击型（boxType==1）COUNTER/ADDITION 段
// 是否所有目标均已死亡/不可渲染且均非本段击杀（#20）。纯增益/治疗/召唤段不在此拦
// （返回 false）；空 Targetlist 交由 reconcile 的 isEmptyAttackExtraStageLocked 精查。
func (e *CombatEngine) pendingAttackStageTargetsAllGoneLocked(st *pb.CombatStageDataBag) bool {
	if st == nil || st.GetSupportparam() != 0 || st.GetActpos() > 6 {
		return false
	}
	// 三层护栏口径对齐（20261201 Batch5 #20 加固）：携带召唤/复活（Alivelist）
	// 或友方新状态/增益的舞台不是纯攻击段，即便目标全部已死也必须保留 ——
	// isEmptyAttackExtraStageLocked(:1019) 与 reconcileRoundFightlistLocked(:1386)
	// 对这类舞台均显式放行，此处不得提前拦截。
	if len(st.GetAlivelist()) > 0 || stageHasFriendlyEffectsOrNewStates(st) {
		return false
	}
	if sp := st.GetStageparam(); sp != 3 && sp != 4 {
		return false
	}
	targets := st.GetTargetlist()
	if len(targets) == 0 {
		return false
	}
	if !e.stageIsAttackSkillLocked(st) {
		return false
	}
	for _, tg := range targets {
		if tg == nil {
			continue
		}
		side, pos := tg.GetNumSide(), tg.GetPosIndex()
		if stageDeathDeclares(st.GetDeathlist(), side, pos) {
			// 本段击杀的目标：舞台开始时仍存活，必须保留播放受击+死亡。
			return false
		}
		if !e.pushFighterGoneLocked(side, pos) {
			return false // 仍有可渲染的存活目标
		}
	}
	return true
}

type pushUnitKey struct {
	side string
	pos  int32
}

func stagePlaybackRank(sp int32) int32 {
	switch sp {
	case 1:
		return 1
	case 2:
		return 2
	case 3:
		return 3
	case 4:
		return 4
	case 5:
		return 5
	case 6:
		return 0
	default:
		return 100 + sp
	}
}

func (e *CombatEngine) fighterBySidePosLocked(side UnitSide, pos int32) *CombatFighter {
	if e == nil || pos <= 0 || side == "" {
		return nil
	}
	team := e.teamForSideLocked(side)
	if team == nil {
		return nil
	}
	return team[pos]
}

// pushFighterGoneLocked 按 6018 舞台里的 side/pos 反查引擎真实单位：
// nil（已被换波/清理）、IsDead、HP<=0 都视为客户端不可渲染。
// 只用于「机制层兜底」，不改变任何战斗数值。
func (e *CombatEngine) pushFighterGoneLocked(side string, pos int32) bool {
	// 只校验常规 1..6 号位；7..9 是浮空/火力/设备支援位，不在这两张 actor 表里，
	// 不能被误判成「已删除」。
	if pos < 1 || pos > 6 {
		return false
	}
	f := e.fighterBySidePosLocked(UnitSide(side), pos)
	return f == nil || f.IsDead || f.HP <= 0
}

// stageDeathDeclares 报告该舞台自己的 Deathlist 是否已声明 (side,pos) 的死亡。
// 这类单位在舞台开始时仍存活，本舞台的伤害/治疗结算才让它阵亡 —— 客户端需要保留
// 该目标条目播放命中与死亡，不能因为打包时引擎已置 IsDead 就剔除。
func stageDeathDeclares(list []*pb.CombatDeathDataBag, side string, pos int32) bool {
	for _, d := range list {
		if d != nil && d.GetSide() == side && d.GetPos() == pos {
			return true
		}
	}
	return false
}

func (e *CombatEngine) backfillStageDisplayIDsLocked(st *pb.CombatStageDataBag) {
	if st == nil || st.GetSkillovid() <= 0 {
		return
	}
	if st.GetSkillsumid() > 0 && st.GetSkillbranchid() > 0 {
		return
	}
	actor := e.fighterBySidePosLocked(UnitSide(st.GetActside()), st.GetActpos())
	sumID, branchID, _, _ := resolveDisplaySkillSpec(actor, st.GetSkillovid(), 0)
	if st.GetSkillsumid() <= 0 && sumID > 0 {
		st.Skillsumid = proto.Int32(sumID)
	}
	if st.GetSkillbranchid() <= 0 && branchID > 0 {
		st.Skillbranchid = proto.Int32(branchID)
	}
}

// reconcileRoundFightlistLocked 按客户端 6018 真实消费顺序（PREPARE(6) -> MAIN(Fightlist[0]) ->
// APPEND(2) -> COUNTER(3) -> ADDITION(4) -> SPSKILL(5)）扫描舞台一致性：
// 1. 纵深补齐并硬性拦截缺失 Skillsumid/Skillbranchid 的附加舞台；
// 2. 追踪前置舞台的复活/召唤（Alivelist 清除死亡标记）与死亡（Deathlist）；
// 3. 拦截已阵亡出手者的后续舞台，剔除 Targetlist 中已阵亡目标并重算 MainTarget；
// 4. 若攻击舞台因目标全死变成空攻击舞台且无友方增益/状态/召唤则跳过（保留合法非攻击舞台）；
// 5. 对同一 6018 内跨舞台的 Deathlist 去重，防止客户端 DelayDisplayDie 对同一角色二次 Kill()。
func (e *CombatEngine) reconcileRoundFightlistLocked(roundBag *pb.CombatRoundDataBag) {
	if e == nil || roundBag == nil || len(roundBag.Fightlist) == 0 {
		return
	}
	n := len(roundBag.Fightlist)
	order := roundPlaybackOrder(roundBag)

	deadSet := make(map[pushUnitKey]bool)
	reportedDead := make(map[pushUnitKey]bool)
	drop := make([]bool, n)

	// 初始死亡集合 = 引擎当前真实阵亡态（通用舞台一致性不变量）。
	//
	// 旧实现只在本包扫描过程中从前面舞台的 Deathlist 建 deadSet，看不到「上一帧 6018
	// 之后才执行、Actor 已阵亡」的追加舞台；客户端早已把该位置从 playerActorTable /
	// enemyActorTable 删除，StageReset 直接 nil 解引用 → 不发 6019 → 永久卡战斗。
	// 这里把 IsDead/HP<=0 全部并入初始 deadSet。
	//
	// 只写 deadSet、不写 reportedDead：本包内某舞台自己造成的击杀仍必须下发 Deathlist
	// （客户端靠它播死亡），不能因为引擎已置 IsDead 就被当成重复 Kill。
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range team {
			if f == nil {
				continue
			}
			if f.IsDead || f.HP <= 0 {
				deadSet[pushUnitKey{side: string(f.Side), pos: f.Position}] = true
			}
		}
	}

	dedupeDeaths := func(list []*pb.CombatDeathDataBag) []*pb.CombatDeathDataBag {
		if len(list) == 0 {
			return list
		}
		out := make([]*pb.CombatDeathDataBag, 0, len(list))
		seen := make(map[pushUnitKey]bool, len(list))
		for _, d := range list {
			if d == nil {
				continue
			}
			dk := pushUnitKey{side: d.GetSide(), pos: d.GetPos()}
			// 20261201 Batch5 #20 加固：历史包已上报（e.reportedDeadUnits）的死亡与
			// 本包已报/本包已见同口径去重。跨包多目标追击段若同时携带「上一包已死
			// 目标 A」与「存活目标 B」，A 已被剔出 Targetlist，Deathlist 再二次下发
			// 会让客户端对已 Kill() 的单位再走一次 GoDie（多 30 tick 死亡延迟演出）。
			// clearRevived 在 idx==0/idx!=0 均先于本函数执行，且 LoadBattle/AdvanceWave/
			// SwapWorldBossPlayerTeam 在位置复用前已清对应登记，不会误吞合法死亡。
			if reportedDead[dk] || e.reportedDeadUnits[dk] || seen[dk] {
				continue
			}
			seen[dk] = true
			out = append(out, d)
		}
		return out
	}

	commitDeaths := func(list []*pb.CombatDeathDataBag) {
		for _, d := range list {
			if d == nil {
				continue
			}
			dk := pushUnitKey{side: d.GetSide(), pos: d.GetPos()}
			deadSet[dk] = true
			reportedDead[dk] = true
			// #20：跨包持久登记 —— 客户端收到死亡即 Kill() 并置 nil 演员表，
			// 后续包的追击段绝不能再把这些目标放进 Targetlist/ownDeaths 放行。
			if e.reportedDeadUnits == nil {
				e.reportedDeadUnits = make(map[pushUnitKey]bool, len(list))
			}
			e.reportedDeadUnits[dk] = true
		}
	}

	clearRevived := func(alive []*pb.CombatUnitDataBag) {
		for _, u := range alive {
			if u == nil {
				continue
			}
			uk := pushUnitKey{side: u.GetSide(), pos: u.GetPos()}
			delete(deadSet, uk)
			delete(reportedDead, uk)
			// #20：复活单位重新可被后续舞台正常锁定/治疗。
			delete(e.reportedDeadUnits, uk)
		}
	}

	// deathsAllReported 报告该 Deathlist 是否全部为本包已报（reportedDead）或历史包
	// 已上报（e.reportedDeadUnits）的死亡 —— 全冗余时舞台无需再下发任何死亡演出。
	deathsAllReported := func(list []*pb.CombatDeathDataBag) bool {
		for _, d := range list {
			if d == nil {
				continue
			}
			dk := pushUnitKey{side: d.GetSide(), pos: d.GetPos()}
			if !reportedDead[dk] && !e.reportedDeadUnits[dk] {
				return false
			}
		}
		return true
	}

	for _, idx := range order {
		st := roundBag.Fightlist[idx]
		if st == nil {
			drop[idx] = true
			continue
		}
		e.backfillStageDisplayIDsLocked(st)
		if idx == 0 {
			dedupeStageTargetlist(st)
			ensureStageMainTarget(st)
			clearRevived(st.GetAlivelist())
			st.Deathlist = dedupeDeaths(st.GetDeathlist())
			commitDeaths(st.GetDeathlist())
			continue
		}
		if st.GetSkillsumid() <= 0 || st.GetSkillbranchid() <= 0 {
			log.Printf("[COMBAT] 6018 兜底拦截缺失 Skillsumid/Skillbranchid 舞台 battleId=%d side=%s pos=%d ov=%d sum=%d branch=%d stageparam=%d",
				e.BattleID, st.GetActside(), st.GetActpos(), st.GetSkillovid(), st.GetSkillsumid(), st.GetSkillbranchid(), st.GetStageparam())
			drop[idx] = true
			continue
		}
		// 本舞台自己的 Deathlist 里声明的死亡属于「本段结算致死」，演员/目标在舞台开始时
		// 仍然存活，必须保留（客户端要播命中/死亡）。ownDeaths 只排除已被前面舞台报过的，
		// 与后面的 dedupeDeaths 同口径；#20：上一包 6018 已上报过的死亡同样绝不计入 ——
		// 否则跨包追击段会带着客户端已 Kill() 并置 nil 的死目标绕过 deadSet 过滤放行。
		ownDeaths := make(map[pushUnitKey]bool, len(st.GetDeathlist()))
		for _, d := range st.GetDeathlist() {
			if d == nil {
				continue
			}
			dk := pushUnitKey{side: d.GetSide(), pos: d.GetPos()}
			if reportedDead[dk] || e.reportedDeadUnits[dk] {
				continue
			}
			ownDeaths[dk] = true
		}
		if st.GetActpos() > 0 && st.GetActpos() <= 6 && st.GetSupportparam() == 0 {
			ak := pushUnitKey{side: st.GetActside(), pos: st.GetActpos()}
			if deadSet[ak] && !ownDeaths[ak] {
				if reportedDead[ak] {
					log.Printf("[COMBAT] 6018 拦截已阵亡出手者舞台 battleId=%d side=%s pos=%d ov=%d stageparam=%d",
						e.BattleID, st.GetActside(), st.GetActpos(), st.GetSkillovid(), st.GetStageparam())
				} else {
					// 不在本包 Deathlist 里、却已在引擎阵亡：跨帧残留舞台。
					log.Printf("[COMBAT] 6018 拦截跨帧死演员 stage=%d battleId=%d side=%s pos=%d ov=%d sum=%d branch=%d",
						st.GetStageparam(), e.BattleID, st.GetActside(), st.GetActpos(), st.GetSkillovid(), st.GetSkillsumid(), st.GetSkillbranchid())
				}
				drop[idx] = true
				continue
			}
			// 真实存活态兜底：deadSet 只覆盖 f.Position 与地图键一致的常规单位；
			// 换波/召唤等场景用 side+pos 反查仍可能命中已死亡/已被替换的旧单位。
			if !deadSet[ak] && !ownDeaths[ak] && e.pushFighterGoneLocked(st.GetActside(), st.GetActpos()) {
				log.Printf("[COMBAT] 6018 拦截跨帧死演员 stage=%d battleId=%d side=%s pos=%d ov=%d sum=%d branch=%d",
					st.GetStageparam(), e.BattleID, st.GetActside(), st.GetActpos(), st.GetSkillovid(), st.GetSkillsumid(), st.GetSkillbranchid())
				drop[idx] = true
				continue
			}
		}

		// 若本段包含复活/召唤，先从死亡集合中移除对应单位再过滤目标池，避免误删同幕复活受疗者。
		clearRevived(st.GetAlivelist())

		origTargets := len(st.GetTargetlist())
		if origTargets > 0 {
			keptTargets := make([]*pb.TargetUnitDataBag, 0, origTargets)
			for _, t := range st.GetTargetlist() {
				if t == nil {
					continue
				}
				tk := pushUnitKey{side: t.GetNumSide(), pos: t.GetPosIndex()}
				if !ownDeaths[tk] && (deadSet[tk] || e.pushFighterGoneLocked(t.GetNumSide(), t.GetPosIndex())) {
					continue
				}
				// #25（B6-T1 §3.3-5）：挡刀 echo 的 OrigenIndex 指向的原受击者已死亡/离场时，
				// 只把 OrigenIndex 安全退化回 PosIndex（不播换位演出），**绝不丢整条承伤
				// echo** —— 挡刀者的 HP/盾条目仍要下发，否则客户端血条与服务端失同步。
				if orig := t.GetOrigenIndex(); orig > 0 && orig != t.GetPosIndex() {
					ok := pushUnitKey{side: t.GetNumSide(), pos: orig}
					if !ownDeaths[ok] && (deadSet[ok] || e.pushFighterGoneLocked(t.GetNumSide(), orig)) {
						t.OrigenIndex = proto.Int32(t.GetPosIndex())
					}
				}
				keptTargets = append(keptTargets, t)
			}
			st.Targetlist = keptTargets
		}
		dedupeStageTargetlist(st)
		ensureStageMainTarget(st)

		keptDeaths := dedupeDeaths(st.GetDeathlist())
		st.Deathlist = keptDeaths

		if e.isEmptyAttackExtraStageLocked(st) ||
			(st.GetActpos() > 6 && origTargets > 0 && len(st.GetTargetlist()) == 0 && len(st.GetAlivelist()) == 0 && (len(keptDeaths) == 0 || deathsAllReported(keptDeaths)) && !stageHasFriendlyEffectsOrNewStates(st)) {
			log.Printf("[COMBAT] 6018 重排后拦截失效攻击舞台 battleId=%d side=%s pos=%d ov=%d stageparam=%d",
				e.BattleID, st.GetActside(), st.GetActpos(), st.GetSkillovid(), st.GetStageparam())
			drop[idx] = true
			continue
		}

		// #20：目标过滤后 COUNTER/ADDITION 攻击段已无可渲染目标，且无复活/召唤/友方
		// 新状态、Deathlist 全为本包/历史包已上报的冗余死亡时整段丢弃（旧实现只拦
		// supportparam==0 且 Deathlist 为空的段；携带冗余 Deathlist 或 supportparam!=0
		// 的空目标攻击段会漏到客户端触发 targetOnly=0 的全场压黑）。
		if sp := st.GetStageparam(); (sp == 3 || sp == 4) && st.GetActpos() <= 6 &&
			len(st.GetTargetlist()) == 0 && len(st.GetAlivelist()) == 0 &&
			!stageHasFriendlyEffectsOrNewStates(st) &&
			deathsAllReported(keptDeaths) && e.stageIsAttackSkillLocked(st) {
			log.Printf("[COMBAT] 6018 拦截空目标追击舞台 stage=%d battleId=%d side=%s pos=%d ov=%d sum=%d branch=%d supportparam=%d deaths=%d",
				sp, e.BattleID, st.GetActside(), st.GetActpos(), st.GetSkillovid(), st.GetSkillsumid(), st.GetSkillbranchid(), st.GetSupportparam(), len(keptDeaths))
			drop[idx] = true
			continue
		}

		commitDeaths(keptDeaths)
	}

	finalList := make([]*pb.CombatStageDataBag, 0, n)
	for i, st := range roundBag.Fightlist {
		if !drop[i] && st != nil {
			finalList = append(finalList, st)
		}
	}
	roundBag.Fightlist = finalList
	if len(roundBag.Deathlist) > 0 {
		roundBag.Deathlist = dedupeDeaths(roundBag.GetDeathlist())
	}
}

func buffEffectHPMutationKind(effID int32) (isHP bool, isHeal bool) {
	if effID <= 0 {
		return false, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false, false
	}
	ecfg, ok := mgr.GetBuffEffect(effID)
	if !ok || ecfg == nil {
		return false, false
	}
	// Matches work/device_lua_all/CombatActorBase.lua:1415-1446 TriggerBuffEffect -> BuffRefreshHpbar.
	switch ecfg.Influence {
	case 2, 4, 10001, 11013, 11025:
		return true, false
	case 3, 5:
		return true, true
	default:
		return false, false
	}
}

// reconcileStagePlaybackFinalStateLocked reconciles FinalHp / FinalShield (and stage Prebe/Postbe
// HP/Shield BuffEffectDatabags) across multi-stage 6018 packets whenever client bucketed playback
// order (PREPARE(6) -> MAIN(1) -> APPEND(2) -> COUNTER(3) -> ADDITION(4) -> SPSKILL(5),
// CombatDataManager.lua:238-282 & CombatMainController.lua:1269-1331) reorders a later-settled
// stage (e.g. COUNTER(3)) ahead of an earlier-settled stage (e.g. ADDITION(4)).
//
// Invariants:
//   - Single-stage packets (len(Fightlist) <= 1) and units touched by only 1 stage are untouched
//     so single-stage skill bugs are never masked.
//   - Units already matching live engine (f.HP, f.Shield) after playback are untouched (no-op).
//   - Units overwritten by Patchlist or Roundendbe HP/Shield effects respect those authoritative
//     round-end writers.
//   - All displayed FinalValue / Param1 damage/heal numbers are preserved verbatim; intermediate
//     FinalHp/FinalShield snapshots are reconstructed backwards from live (f.HP, f.Shield) so
//     client HP/Shield progression stays monotonic and lands on exact engine state.
func (e *CombatEngine) reconcileStagePlaybackFinalStateLocked(roundBag *pb.CombatRoundDataBag) {
	if e == nil || roundBag == nil || len(roundBag.Fightlist) <= 1 {
		return
	}
	order := roundPlaybackOrder(roundBag)

	patched := make(map[pushUnitKey]bool, len(roundBag.GetPatchlist()))
	for _, u := range roundBag.GetPatchlist() {
		if u != nil {
			patched[pushUnitKey{side: u.GetSide(), pos: u.GetPos()}] = true
		}
	}
	roundEndHP := make(map[pushUnitKey]bool)
	roundEndShield := make(map[pushUnitKey]bool)
	for _, ef := range roundBag.GetRoundendbe() {
		if ef == nil {
			continue
		}
		k := pushUnitKey{side: ef.GetSide(), pos: ef.GetPos()}
		if ef.GetBuffeffectid() == PseudoBuffEffectShield {
			roundEndShield[k] = true
			continue
		}
		if isHP, _ := buffEffectHPMutationKind(ef.GetBuffeffectid()); isHP {
			roundEndHP[k] = true
			roundEndShield[k] = true
		}
	}

	const (
		mutTarget = iota
		mutEffectHP
		mutShieldOnly
	)
	type wireMutation struct {
		kind   int
		isHeal bool
		val    int32
		tg     *pb.TargetUnitDataBag
		ef     *pb.BuffEffectDatabag
	}
	type unitTrack struct {
		muts           []wireMutation
		stages         map[int]struct{}
		hasHPWrite     bool
		hasShieldWrite bool
		wireHP         int32
		wireShield     int32
		maxOrigHP      int32
		maxOrigShield  int32
	}
	tracks := make(map[pushUnitKey]*unitTrack)
	ensureTrack := func(k pushUnitKey) *unitTrack {
		tr := tracks[k]
		if tr == nil {
			tr = &unitTrack{stages: make(map[int]struct{})}
			tracks[k] = tr
		}
		return tr
	}
	recordEffect := func(ordIdx int, ef *pb.BuffEffectDatabag) {
		if ef == nil {
			return
		}
		k := pushUnitKey{side: ef.GetSide(), pos: ef.GetPos()}
		if ef.GetBuffeffectid() == PseudoBuffEffectShield {
			tr := ensureTrack(k)
			sh := int32(ef.GetParameter1())
			tr.stages[ordIdx] = struct{}{}
			tr.muts = append(tr.muts, wireMutation{kind: mutShieldOnly, ef: ef})
			tr.hasShieldWrite = true
			tr.wireShield = sh
			if sh > tr.maxOrigShield {
				tr.maxOrigShield = sh
			}
			return
		}
		if isHP, isHeal := buffEffectHPMutationKind(ef.GetBuffeffectid()); isHP {
			tr := ensureTrack(k)
			hp := int32(ef.GetParameter2())
			sh := int32(ef.GetParameter3())
			tr.stages[ordIdx] = struct{}{}
			tr.muts = append(tr.muts, wireMutation{
				kind:   mutEffectHP,
				isHeal: isHeal,
				val:    int32(ef.GetParameter1()),
				ef:     ef,
			})
			tr.hasHPWrite = true
			tr.hasShieldWrite = true
			tr.wireHP = hp
			tr.wireShield = sh
			if hp > tr.maxOrigHP {
				tr.maxOrigHP = hp
			}
			if sh > tr.maxOrigShield {
				tr.maxOrigShield = sh
			}
		}
	}

	for ordIdx, idx := range order {
		st := roundBag.Fightlist[idx]
		if st == nil {
			continue
		}
		for _, ef := range st.GetPrebe() {
			recordEffect(ordIdx, ef)
		}
		for _, tg := range st.GetTargetlist() {
			if tg == nil {
				continue
			}
			k := pushUnitKey{side: tg.GetNumSide(), pos: tg.GetPosIndex()}
			tr := ensureTrack(k)
			hp := tg.GetFinalHp()
			sh := tg.GetFinalShield()
			tr.stages[ordIdx] = struct{}{}
			tr.muts = append(tr.muts, wireMutation{
				kind:   mutTarget,
				isHeal: tg.GetDmgType() == 5,
				val:    tg.GetFinalValue(),
				tg:     tg,
			})
			tr.hasHPWrite = true
			tr.hasShieldWrite = true
			tr.wireHP = hp
			tr.wireShield = sh
			if hp > tr.maxOrigHP {
				tr.maxOrigHP = hp
			}
			if sh > tr.maxOrigShield {
				tr.maxOrigShield = sh
			}
		}
		for _, u := range st.GetAlivelist() {
			if u != nil {
				delete(tracks, pushUnitKey{side: u.GetSide(), pos: u.GetPos()})
			}
		}
		for _, ef := range st.GetPostbe() {
			recordEffect(ordIdx, ef)
		}
		for _, d := range st.GetDeathlist() {
			if d != nil {
				delete(tracks, pushUnitKey{side: d.GetSide(), pos: d.GetPos()})
			}
		}
	}

	for k, tr := range tracks {
		if len(tr.stages) < 2 || patched[k] {
			continue
		}
		f := e.fighterBySidePosLocked(UnitSide(k.side), k.pos)
		if f == nil || f.IsDead {
			continue
		}
		hpMismatch := !roundEndHP[k] && tr.hasHPWrite && tr.wireHP != f.HP
		shieldMismatch := !roundEndShield[k] && tr.hasShieldWrite && tr.wireShield != f.Shield
		if !hpMismatch && !shieldMismatch {
			continue
		}
		if !hpMismatch && shieldMismatch {
			// Only final shield drifted across reordered stages; anchor the last shield writer.
			for i := len(tr.muts) - 1; i >= 0; i-- {
				m := tr.muts[i]
				switch m.kind {
				case mutShieldOnly:
					m.ef.Parameter1 = proto.Float32(float32(f.Shield))
				case mutTarget:
					m.tg.FinalShield = proto.Int32(f.Shield)
				case mutEffectHP:
					m.ef.Parameter3 = proto.Float32(float32(f.Shield))
				}
				break
			}
			continue
		}

		maxSeenHP := f.MaxHP
		if effMax := f.EffectiveMaxHP(); effMax > maxSeenHP {
			maxSeenHP = effMax
		}
		if f.HP > maxSeenHP {
			maxSeenHP = f.HP
		}
		if tr.maxOrigHP > maxSeenHP {
			maxSeenHP = tr.maxOrigHP
		}
		maxSeenShield := f.Shield
		if tr.maxOrigShield > maxSeenShield {
			maxSeenShield = tr.maxOrigShield
		}

		curHP := f.HP
		curShield := f.Shield
		crossedShieldGrant := false
		for i := len(tr.muts) - 1; i >= 0; i-- {
			m := tr.muts[i]
			if m.kind == mutShieldOnly {
				if i == len(tr.muts)-1 && !roundEndShield[k] {
					m.ef.Parameter1 = proto.Float32(float32(curShield))
				} else {
					crossedShieldGrant = true
				}
				continue
			}
			switch m.kind {
			case mutTarget:
				m.tg.FinalHp = proto.Int32(curHP)
				if !roundEndShield[k] && !crossedShieldGrant {
					m.tg.FinalShield = proto.Int32(curShield)
				}
			case mutEffectHP:
				m.ef.Parameter2 = proto.Float32(float32(curHP))
				if !roundEndShield[k] && !crossedShieldGrant {
					m.ef.Parameter3 = proto.Float32(float32(curShield))
				}
			}
			v := m.val
			if v <= 0 {
				continue
			}
			if m.isHeal {
				curHP -= v
				if curHP < 1 {
					curHP = 1
				}
				continue
			}
			if curShield == 0 {
				hpUndo := v
				if room := maxSeenHP - curHP; hpUndo > room {
					hpUndo = room
				}
				if hpUndo < 0 {
					hpUndo = 0
				}
				curHP += hpUndo
				if rem := v - hpUndo; rem > 0 && !crossedShieldGrant {
					curShield += rem
					if curShield > maxSeenShield {
						curShield = maxSeenShield
					}
				}
			} else if !crossedShieldGrant {
				curShield += v
				if curShield > maxSeenShield {
					curShield = maxSeenShield
				}
			}
		}
	}

	// CP playback reconciliation: when a reaction stage (COUNTER/ADDITION/SPSKILL) is built before a
	// main-stage hit reaction drains/updates that same fighter's CP (e.g. Fidy Defense Mode counter
	// built at CP=100 while t67OnHitLocked in MAIN.Postbe drains CP to 90), the later stage's Actorcp
	// would otherwise rewind client CP back to 100. Anchor the final CP writer in client playback order
	// to live f.CP so client CP never rewinds across reordered multi-stage packets.
	type cpWriter struct {
		st *pb.CombatStageDataBag
		ef *pb.BuffEffectDatabag
		cp int32
	}
	lastCP := make(map[pushUnitKey]cpWriter)
	mgr := config.GetConfigManager()
	isCPEffect := func(ef *pb.BuffEffectDatabag) bool {
		if ef == nil || ef.GetBuffeffectid() <= 0 {
			return false
		}
		if ef.GetBuffeffectid() == b17SayaCPEffectID {
			return true
		}
		if mgr != nil {
			if cfg, ok := mgr.GetBuffEffect(ef.GetBuffeffectid()); ok && cfg != nil && cfg.Influence == 11023 {
				return true
			}
		}
		return false
	}
	for _, stIdx := range order {
		st := roundBag.Fightlist[stIdx]
		if st == nil {
			continue
		}
		for _, ef := range st.GetPrebe() {
			if isCPEffect(ef) {
				k := pushUnitKey{side: ef.GetSide(), pos: ef.GetPos()}
				lastCP[k] = cpWriter{ef: ef, cp: int32(ef.GetParameter2())}
			}
		}
		if st.GetSupportparam() == 0 && st.GetActpos() > 0 && st.GetActpos() <= 6 {
			k := pushUnitKey{side: st.GetActside(), pos: st.GetActpos()}
			lastCP[k] = cpWriter{st: st, cp: st.GetActorcp()}
		}
		for _, ef := range st.GetPostbe() {
			if isCPEffect(ef) {
				k := pushUnitKey{side: ef.GetSide(), pos: ef.GetPos()}
				lastCP[k] = cpWriter{ef: ef, cp: int32(ef.GetParameter2())}
			}
		}
	}
	for _, ef := range roundBag.GetRoundendbe() {
		if isCPEffect(ef) {
			k := pushUnitKey{side: ef.GetSide(), pos: ef.GetPos()}
			lastCP[k] = cpWriter{ef: ef, cp: int32(ef.GetParameter2())}
		}
	}
	for k, w := range lastCP {
		if patched[k] {
			continue
		}
		f := e.fighterBySidePosLocked(UnitSide(k.side), k.pos)
		if f == nil || f.IsDead || f.BaseCP <= 0 {
			continue
		}
		if w.cp == f.CP {
			continue
		}
		if w.st != nil {
			w.st.Actorcp = proto.Int32(f.CP)
		} else if w.ef != nil {
			w.ef.Parameter2 = proto.Float32(float32(f.CP))
		}
	}
}

func mergeBuffAppliances(dst, src map[BuffApplicationKey]struct{}) map[BuffApplicationKey]struct{} {
	if len(src) == 0 {
		return dst
	}
	if dst == nil {
		dst = make(map[BuffApplicationKey]struct{}, len(src))
	}
	for k := range src {
		dst[k] = struct{}{}
	}
	return dst
}

// promoteSPSkillMainIfReactionsPresent promotes a leading non-support stageparam=5
// (SPSKILL) main stage (Fightlist[0] with Supportparam==0) to MAIN(1) whenever no
// MAIN(1) stage already exists and surviving APPEND(2)/COUNTER(3)/ADDITION(4) stages
// follow in the same 6018 packet, matching client StageChecker playback transitions.
// Never promotes trailing support SPSKILL(5) stages (e.g. recall/exit) or overwrites
// an existing MAIN(1) stage (client stores combatfightdata[MAIN] as a scalar).
func promoteSPSkillMainIfReactionsPresent(roundBag *pb.CombatRoundDataBag) {
	if roundBag == nil || len(roundBag.Fightlist) <= 1 {
		return
	}
	for _, st := range roundBag.Fightlist {
		if st != nil && st.GetStageparam() == 1 {
			return
		}
	}
	first := roundBag.Fightlist[0]
	if first == nil || first.GetStageparam() != 5 || first.GetSupportparam() != 0 {
		return
	}
	for _, st := range roundBag.Fightlist[1:] {
		if st == nil {
			continue
		}
		if sp := st.GetStageparam(); sp == 2 || sp == 3 || sp == 4 {
			first.Stageparam = proto.Int32(1)
			return
		}
	}
}

// dedupeStageTargetlist prevents client ResetHitTarget overwrites when the same
// (NumSide, PosIndex) receives multiple non-heal hits or mixed damage+heal entries
// within a single stage:
//   - Mixed damage (DmgType!=5) + heal (DmgType=5) on the same unit: keep damage in
//     Targetlist and route the heal via stage.Postbe (beInfluence=3, genericHealBuffEffectID).
//   - Duplicate non-heal entries (e.g. AOE direct hit + ShareEcho or multi-hit aux) on
//     the same unit: merge FinalValue, keep final FinalHp/FinalShield, OR MainTarget,
//     preserve non-default OrigenIndex, and prefer real damage DmgType over aux/dodge.
//   - Pure heal-only multi-entries (e.g. 15012902 B0 + bonus heal, locked by TestT179H3Wire6018)
//     are preserved verbatim.
func dedupeStageTargetlist(st *pb.CombatStageDataBag) {
	if st == nil || len(st.Targetlist) <= 1 {
		return
	}
	nonHealCount := make(map[pushUnitKey]int, len(st.Targetlist))
	healCount := make(map[pushUnitKey]int, len(st.Targetlist))
	lastHp := make(map[pushUnitKey]int32, len(st.Targetlist))
	lastShield := make(map[pushUnitKey]int32, len(st.Targetlist))
	needWork := false
	for _, t := range st.Targetlist {
		if t == nil {
			continue
		}
		k := pushUnitKey{side: t.GetNumSide(), pos: t.GetPosIndex()}
		lastHp[k] = t.GetFinalHp()
		lastShield[k] = t.GetFinalShield()
		if t.GetDmgType() == 5 {
			healCount[k]++
		} else {
			nonHealCount[k]++
		}
		if nonHealCount[k] > 1 || (nonHealCount[k] > 0 && healCount[k] > 0) {
			needWork = true
		}
	}
	if !needWork {
		return
	}

	appendPostbeHeal := func(heal *pb.TargetUnitDataBag, finalHp, finalShield int32) {
		if heal == nil || heal.GetFinalValue() <= 0 {
			return
		}
		side := heal.GetNumSide()
		pos := heal.GetPosIndex()
		p1 := float32(heal.GetFinalValue())
		p2 := float32(finalHp)
		p3 := float32(finalShield)
		for _, pe := range st.Postbe {
			if pe != nil && pe.GetSide() == side && pe.GetPos() == pos &&
				pe.GetBuffeffectid() == genericHealBuffEffectID &&
				pe.GetParameter1() == p1 && pe.GetParameter2() == p2 {
				return
			}
		}
		st.Postbe = append(st.Postbe, &pb.BuffEffectDatabag{
			Side:         proto.String(side),
			Pos:          proto.Int32(pos),
			Buffeffectid: proto.Int32(genericHealBuffEffectID),
			Parameter1:   proto.Float32(p1),
			Parameter2:   proto.Float32(p2),
			Parameter3:   proto.Float32(p3),
		})
	}

	out := make([]*pb.TargetUnitDataBag, 0, len(st.Targetlist))
	nonHealIdx := make(map[pushUnitKey]int, len(st.Targetlist))
	pendingMain := make(map[pushUnitKey]bool)
	for _, cur := range st.Targetlist {
		if cur == nil {
			continue
		}
		k := pushUnitKey{side: cur.GetNumSide(), pos: cur.GetPosIndex()}
		if cur.GetDmgType() == 5 {
			if nonHealCount[k] > 0 {
				appendPostbeHeal(cur, lastHp[k], lastShield[k])
				if cur.GetMainTarget() {
					if idx, ok := nonHealIdx[k]; ok {
						out[idx].MainTarget = proto.Bool(true)
					} else {
						pendingMain[k] = true
					}
				}
				continue
			}
			out = append(out, cur)
			continue
		}
		idx, exists := nonHealIdx[k]
		if !exists {
			if pendingMain[k] {
				cur.MainTarget = proto.Bool(true)
			}
			nonHealIdx[k] = len(out)
			out = append(out, cur)
			continue
		}
		prev := out[idx]
		prev.FinalValue = proto.Int32(prev.GetFinalValue() + cur.GetFinalValue())
		prev.FinalHp = proto.Int32(cur.GetFinalHp())
		prev.FinalShield = proto.Int32(cur.GetFinalShield())
		if cur.GetMainTarget() {
			prev.MainTarget = proto.Bool(true)
		}
		if prev.GetOrigenIndex() == prev.GetPosIndex() && cur.GetOrigenIndex() > 0 && cur.GetOrigenIndex() != cur.GetPosIndex() {
			prev.OrigenIndex = proto.Int32(cur.GetOrigenIndex())
		}
		if isNonDamageTargetType(prev.GetDmgType()) && !isNonDamageTargetType(cur.GetDmgType()) {
			prev.DmgType = proto.Int32(cur.GetDmgType())
		}
	}
	st.Targetlist = out
}

// LiveUnitSyncSnapshot 返回指定阵营/站位单位的只读实时快照（供 6001 RTA 断线重连同步
// Showid/Skilllist/Showbufflist/HP/CP/Shield/IsDead，线程安全）。
func (e *CombatEngine) LiveUnitSyncSnapshot(isFirstSide bool, pos int32) (*pb.CombatUnitDataBag, bool, bool) {
	if e == nil {
		return nil, false, false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	var f *CombatFighter
	if isFirstSide {
		f = e.Players[pos]
	} else {
		f = e.Enemies[pos]
	}
	if f == nil {
		return nil, false, false
	}
	disp := e.proceedDisplayLocked()
	return e.unitBagLocked(f, disp), f.IsDead, true
}

// unitBagLocked 构造一个单位的完整 CombatUnitDataBag（6014/6016/6018 同口径）。
//
// CombatUnitDataBag 的 17 个字段全是 required，少一个 proto.Marshal 就会失败，
// 而调用点常常丢弃 marshal 错误 ⇒ 必须在一个地方统一构造，禁止各处手写。
// 调用方必须已持有 e.mu（读锁即可）。
func (e *CombatEngine) unitBagLocked(f *CombatFighter, disp map[string]float32) *pb.CombatUnitDataBag {
	if f == nil {
		return nil
	}
	// t252：proceeding 一律走行动条投影（客户端 RefreshPreceedCell 直接用这个值
	// 定位卡片，原始进度会让双方同号站位重合）。
	return &pb.CombatUnitDataBag{
		Side:         proto.String(string(f.Side)),
		Id:           proto.Int32(f.ID),
		Showid:       proto.Int32(f.ShowID),
		Pos:          proto.Int32(f.Position),
		Hp:           proto.Int32(f.HP),
		Maxhp:        proto.Int32(e.displayMaxHP(f)),
		Cp:           proto.Int32(f.CP),
		Shield:       proto.Int32(f.Shield),
		Proceeding:   proto.Float32(displayProceeding(disp, f)),
		Skilllist:    snapshotSkills(f),
		Level:        proto.Int32(f.Level),
		Isag:         proto.Bool(f.Side == e.playerSide || f.skillsFromPlayerSquad),
		Iselite:      proto.Bool(f.Side != e.playerSide && e.BattleID == 23000201),
		Mask:         proto.Int32(0),
		Weary:        proto.Int32(f.Weary),
		Life:         proto.Int32(fighterLife(f)),
		Showbufflist: showBufflistFor(f),
	}
}

// noteSpawnedLocked 登记「本次技能演出里新入场的单位」（召唤/复活）。
// 调用方必须已持有写锁（special_skills.summonLocked 在 ExecuteSkill 的写窗口内调用）。
func (e *CombatEngine) noteSpawnedLocked(f *CombatFighter) {
	if f == nil {
		return
	}
	e.stageSpawned = append(e.stageSpawned, actorKey(f))
}

// clearSpawnedLocked 清空入场登记（每个 6018 包构造完成后调用一次）。
func (e *CombatEngine) clearSpawnedLocked() {
	e.stageSpawned = nil
}

// spawnedUnitBagsLocked 构造 6018 的 alivelist —— 只装本段新入场的单位。
//
// 【为什么不是「全场存活单位」】客户端 alivelist 的唯一消费者是
// CombatMainController.lua:751-755 ReviveSummonListener，它把列表交给
// DelayDisplayPatch(:1017-1063)：先对每个单位 Kill()，再由 MapRoleControl.ChangeRole
// 重建并播 CreateReviveEffect。也就是说列表里有什么，客户端就把什么「重新入场」一遍。
// 而该监听器只挂在 aliveEvt>0 的演出上（CombatActorBase.lua:711-713），
// 配表里这样的演出只有 32/1125 行，且全是召唤/复活型（章鱼、铁笼、双子、BOSS 技能6…）。
// 之前下发全量存活单位 ⇒ 这些演出会把场上所有人都杀一次再重建（还都带复活特效）。
//
// 【为什么必须登记召唤】6014 只覆盖开战初始单位，之后新建角色只有这一条路；
// 召唤物不进 alivelist ⇒ 客户端场上根本没有这个单位。
//
// 调用方必须已持有 e.mu（读锁即可）。
func (e *CombatEngine) spawnedUnitBagsLocked() []*pb.CombatUnitDataBag {
	if len(e.stageSpawned) == 0 {
		return []*pb.CombatUnitDataBag{}
	}
	disp := e.proceedDisplayLocked()
	seen := make(map[string]struct{}, len(e.stageSpawned))
	out := make([]*pb.CombatUnitDataBag, 0, len(e.stageSpawned))
	for _, key := range e.stageSpawned {
		if _, dup := seen[key]; dup {
			continue
		}
		f := e.fighterByKeyLocked(key)
		if f == nil || f.IsDead {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, e.unitBagLocked(f, disp))
	}
	return out
}

// fighterByKeyLocked 按 actorKey（side#pos）取存活单位。调用方必须已持锁。
func (e *CombatEngine) fighterByKeyLocked(key string) *CombatFighter {
	if f := e.CurrentActor; f != nil && actorKey(f) == key {
		return f
	}
	for _, m := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for pos := int32(1); pos <= 12; pos++ {
			if f, ok := m[pos]; ok && f != nil && actorKey(f) == key {
				return f
			}
		}
	}
	return nil
}

const (
	// genericHealBuffEffectID 对应 BuffeffectData_Xls[51999998]（beInfluence=3, beAddEffect=7000102）。
	genericHealBuffEffectID int32 = 51999998
	// genericHPCostBuffEffectID 对应 BuffeffectData_Xls[51999003]（beInfluence=2, beAddEffect=0, beFloatText=nil, soundID=0）。
	// 客户端 CombatActorBase.lua:1415-1417 TriggerBuffEffect -> BuffRefreshHpbar(true, p1, p2, p3)
	// 同步 self.hp/self.shield 并显示扣血数，不附带虚假异常特效/飘字。
	genericHPCostBuffEffectID int32 = 51999003
	// genericSilentHPSyncBuffEffectID 对应 BuffeffectData_Xls[51999004]（beInfluence=3, beAddEffect=0, beFloatText=nil, soundID=0）。
	// 客户端 CombatActorBase.lua:1418-1419 -> BuffRefreshHpbar(false, 0, hp, shield)，
	// CombatRoleUIBase.lua:421-424 PrintHitNum 对 hitnum<=0 立即返回且无 PlaySpineHit，
	// 实现静默血条/护盾同步（如 MaxHP 军衔光环随来源阵亡撤销后的 HP 钳位），零虚假受击动作与飘字。
	genericSilentHPSyncBuffEffectID int32 = 51999004
	// margotS2HealBuffEffectBase 对应 BuffeffectData_Xls[51006220..51006225]（Lv1..Lv6，beInfluence=3）。
	margotS2HealBuffEffectBase int32 = 51006220
)

// queueSilentHPSyncWireLocked 以 51999004 (beInfluence=3, Param1=0) 静默同步存活单位的 HP/护盾条。
// 若当前队列已存在同单位的 51999004，就地刷新至最新 HP/Shield 避免重复堆积。
func (e *CombatEngine) queueSilentHPSyncWireLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead {
		return
	}
	side := string(f.Side)
	list := &e.pendingEffects
	if e.inStage {
		list = &e.stagePostEffects
	}
	for i := len(*list) - 1; i >= 0; i-- {
		w := &(*list)[i]
		if w.Side == side && w.Pos == f.Position && w.EffectID == genericSilentHPSyncBuffEffectID {
			w.Param1 = 0
			w.Param2 = float32(f.HP)
			w.Param3 = float32(f.Shield)
			return
		}
	}
	e.queueBuffEffectLocked(buffEffectWire{
		Side:     side,
		Pos:      f.Position,
		EffectID: genericSilentHPSyncBuffEffectID,
		Param1:   0,
		Param2:   float32(f.HP),
		Param3:   float32(f.Shield),
	})
}

// reconcileSilentHPSyncEffectsLocked 收敛 AOE 结算途中（如军衔光环持有者阵亡触发
// recalcRankAuraLocked）产生的 51999004 静默血量同步（B14）：
//   - 单位已死：丢弃，避免对死单位下发旧血量；
//   - 单位已被同段后续 TargetHit 或 HP 变更 Postbe 精准落到最新 (f.HP, f.Shield)：丢弃冗余条目，
//     杜绝旧的 51999004 把后续已受击目标的血条倒流回受击前数值；
//   - 单位未受击或受击后又被光环钳位导致最终血量/护盾不同：将刷新后的 51999004 置于 postEffects 末尾。
func (e *CombatEngine) reconcileSilentHPSyncEffectsLocked(res *SkillExecutionResult, postEffects []buffEffectWire) []buffEffectWire {
	if e == nil || len(postEffects) == 0 {
		return postEffects
	}
	hasSilent := false
	for _, w := range postEffects {
		if w.EffectID == genericSilentHPSyncBuffEffectID {
			hasSilent = true
			break
		}
	}
	if !hasSilent {
		return postEffects
	}

	type unitFinal struct {
		hp, shield int32
		has        bool
	}
	lastHit := make(map[pushUnitKey]unitFinal)
	if res != nil {
		for _, h := range res.TargetHits {
			k := pushUnitKey{side: string(h.Side), pos: h.PosIndex}
			lastHit[k] = unitFinal{hp: h.FinalHp, shield: h.FinalShield, has: true}
		}
	}

	nonSilent := make([]buffEffectWire, 0, len(postEffects))
	silentKeys := make([]pushUnitKey, 0, 4)
	silentSeen := make(map[pushUnitKey]bool, 4)
	lastPostbeHP := make(map[pushUnitKey]unitFinal)
	mgr := config.GetConfigManager()
	for _, w := range postEffects {
		k := pushUnitKey{side: w.Side, pos: w.Pos}
		if w.EffectID == genericSilentHPSyncBuffEffectID {
			if !silentSeen[k] {
				silentSeen[k] = true
				silentKeys = append(silentKeys, k)
			}
			continue
		}
		nonSilent = append(nonSilent, w)
		if w.EffectID > 0 && mgr != nil {
			if ecfg, ok := mgr.GetBuffEffect(w.EffectID); ok && ecfg != nil {
				if ecfg.Influence == BuffInfluenceHPLoss || ecfg.Influence == BuffInfluenceHPLossAlt ||
					ecfg.Influence == BuffInfluenceHPGain || ecfg.Influence == BuffInfluenceHPGainAlt {
					lastPostbeHP[k] = unitFinal{hp: int32(w.Param2), shield: int32(w.Param3), has: true}
				}
			}
		}
	}

	for _, k := range silentKeys {
		f := e.fighterBySidePosLocked(UnitSide(k.side), k.pos)
		if f == nil || f.IsDead {
			continue
		}
		if pbState := lastPostbeHP[k]; pbState.has {
			if pbState.hp == f.HP && pbState.shield == f.Shield {
				continue
			}
		} else if hitState := lastHit[k]; hitState.has {
			if hitState.hp == f.HP && hitState.shield == f.Shield {
				continue
			}
		}
		nonSilent = append(nonSilent, buffEffectWire{
			Side:     k.side,
			Pos:      k.pos,
			EffectID: genericSilentHPSyncBuffEffectID,
			Param1:   0,
			Param2:   float32(f.HP),
			Param3:   float32(f.Shield),
		})
	}
	return nonSilent
}

// reconcileMainActorRoundEndGaugeLocked 在 6018.roundendbe 拼装前对齐主行动者的最终行动条值。
// 客户端按 PREPARE(6)->MAIN(1)->APPEND(2)->COUNTER(3)->ADDITION(4)->SPSKILL(5)->roundendbe
// 依次消费 51158241 并在 RoundEnd() 播放滑条动画。若各 stage.postbe 播完后主行动者已得到
// 与包尾权威值一致的 51158241 且 roundendbe 无冲突条目，则不重复下发；否则去重并补发 1 条
// 终值 51158241，防止清零前受击旧值或跨段顺序差异污染客户端 RoundEnd 滑条。
func (e *CombatEngine) reconcileMainActorRoundEndGaugeLocked(roundBag *pb.CombatRoundDataBag, res *SkillExecutionResult, effects []buffEffectWire) []buffEffectWire {
	if e == nil || roundBag == nil || res == nil || e.isProloguePresentationSuppressedLocked() {
		return effects
	}
	actor := e.fighterBySidePosLocked(res.ActorSide, res.ActorPos)
	if actor == nil || actor.IsDead {
		return effects
	}
	finalVal := actor.Proceeding
	if finalVal < 0 {
		finalVal = 0
	} else if finalVal > 1.0 {
		finalVal = 1.0
	}
	side := string(actor.Side)
	pos := actor.Position

	// 按客户端真实播放顺序计算最后一个 stage.postbe 中针对主行动者的 51158241 落点值。
	stageRank := func(sp int32) int {
		switch sp {
		case 6: // PREPARE
			return 0
		case 1: // MAIN
			return 1
		case 2: // APPEND
			return 2
		case 3: // COUNTER
			return 3
		case 4: // ADDITION
			return 4
		case 5: // SPSKILL
			return 5
		default:
			return 6
		}
	}
	orderedStages := make([]*pb.CombatStageDataBag, 0, len(roundBag.GetFightlist()))
	for _, st := range roundBag.GetFightlist() {
		if st != nil {
			orderedStages = append(orderedStages, st)
		}
	}
	sort.SliceStable(orderedStages, func(i, j int) bool {
		return stageRank(orderedStages[i].GetStageparam()) < stageRank(orderedStages[j].GetStageparam())
	})
	hasStageGauge := false
	var lastStageVal float32
	for _, st := range orderedStages {
		for _, be := range st.GetPrebe() {
			if be != nil && be.GetBuffeffectid() == proceedingEffectID && be.GetSide() == side && be.GetPos() == pos {
				hasStageGauge = true
				lastStageVal = be.GetParameter1()
			}
		}
		for _, be := range st.GetPostbe() {
			if be != nil && be.GetBuffeffectid() == proceedingEffectID && be.GetSide() == side && be.GetPos() == pos {
				hasStageGauge = true
				lastStageVal = be.GetParameter1()
			}
		}
	}

	hasRoundEndGauge := false
	out := make([]buffEffectWire, 0, len(effects)+1)
	for _, w := range effects {
		if w.EffectID == proceedingEffectID && w.Side == side && w.Pos == pos {
			hasRoundEndGauge = true
			continue
		}
		out = append(out, w)
	}

	diff := lastStageVal - finalVal
	stageMatches := hasStageGauge && diff >= -1e-4 && diff <= 1e-4
	if !hasRoundEndGauge && stageMatches {
		return effects
	}
	if !hasRoundEndGauge && !hasStageGauge && finalVal == 0 {
		return effects
	}
	out = append(out, buffEffectWire{
		Side:     side,
		Pos:      pos,
		EffectID: proceedingEffectID,
		Param1:   finalVal,
	})
	return out
}

// Keep intermediate shield changes in order. Only the last absolute value in
// a 6016 prepare queue must agree with the snapshot for this recipient.
func (e *CombatEngine) reconcilePrepareShieldsLocked(effects []buffEffectWire) {
	var seen map[*CombatFighter]bool
	for i := len(effects) - 1; i >= 0; i-- {
		w := &effects[i]
		if w.EffectID != PseudoBuffEffectShield {
			continue
		}
		f := e.fighterBySidePosLocked(UnitSide(w.Side), w.Pos)
		if f == nil || seen[f] {
			continue
		}
		if seen == nil {
			seen = make(map[*CombatFighter]bool)
		}
		seen[f] = true
		w.Param1 = float32(f.Shield)
	}
}

// reconcilePendingSilentHPSyncLocked 在 6016 打包前刷新/剔除已死单位的 51999004 静默血量同步。
func (e *CombatEngine) reconcilePendingSilentHPSyncLocked(effects []buffEffectWire) []buffEffectWire {
	if e == nil || len(effects) == 0 {
		return effects
	}
	hasSilent := false
	for _, w := range effects {
		if w.EffectID == genericSilentHPSyncBuffEffectID {
			hasSilent = true
			break
		}
	}
	if !hasSilent {
		return effects
	}
	out := make([]buffEffectWire, 0, len(effects))
	for _, w := range effects {
		if w.EffectID != genericSilentHPSyncBuffEffectID {
			out = append(out, w)
			continue
		}
		f := e.fighterBySidePosLocked(UnitSide(w.Side), w.Pos)
		if f == nil || f.IsDead {
			continue
		}
		w.Param1 = 0
		w.Param2 = float32(f.HP)
		w.Param3 = float32(f.Shield)
		out = append(out, w)
	}
	return out
}

// pruneBoundaryPatchedMorphStagesLocked 清理已被 6016.Patchlist 完整下发新形态的跨帧纯变身舞台
// （B23：避免回合末变身既经 6016.Patchlist 重建、又在下一帧 6018 重播一次变身或被死演员拦截）。
func (e *CombatEngine) pruneBoundaryPatchedMorphStagesLocked(patches []*pb.CombatUnitDataBag) {
	if e == nil || len(patches) == 0 || len(e.pendingExtraStages) == 0 {
		return
	}
	patched := make(map[pushUnitKey]bool, len(patches))
	for _, u := range patches {
		if u != nil {
			patched[pushUnitKey{side: u.GetSide(), pos: u.GetPos()}] = true
		}
	}
	mgr := config.GetConfigManager()
	kept := e.pendingExtraStages[:0]
	for _, st := range e.pendingExtraStages {
		if st == nil {
			continue
		}
		k := pushUnitKey{side: st.GetActside(), pos: st.GetActpos()}
		if patched[k] && len(st.GetTargetlist()) == 0 && mgr != nil {
			if sumCfg, ok := mgr.GetSkillSum(st.GetSkillsumid()); ok && sumCfg != nil &&
				(sumCfg.SkillType == SkillTypeTransform || sumCfg.SkillType == SkillTypeTransformMulti) {
				continue
			}
		}
		kept = append(kept, st)
	}
	if len(kept) == 0 {
		e.pendingExtraStages = nil
	} else {
		e.pendingExtraStages = kept
	}
}

// queueHPCostWireLocked 为回合开始或段内后置生命消耗（hp_cost）排发 51999003 (beInfluence=2)
// 血条同步效果：段内走 stage.Postbe，段外（回合开始）走 pendingEffects -> 6016.Preparebelist。
func (e *CombatEngine) queueHPCostWireLocked(f *CombatFighter, cost int32) {
	if e == nil || f == nil || cost <= 0 {
		return
	}
	e.queueBuffEffectLocked(buffEffectWire{
		Side:     string(f.Side),
		Pos:      f.Position,
		EffectID: genericHPCostBuffEffectID,
		Param1:   float32(cost),
		Param2:   float32(f.HP),
		Param3:   float32(f.Shield),
	})
}

// queuePreStageHPCostWireLocked 为施法前置生命消耗（CommitCast / t260 / t245）排发 51999003，
// 走 stage.Prebe 保证客户端按「先扣费 → 再伤害/吸血治疗」时序刷新血条，避免 Postbe 倒流。
func (e *CombatEngine) queuePreStageHPCostWireLocked(f *CombatFighter, cost int32) {
	if e == nil || f == nil || cost <= 0 || e.isProloguePresentationSuppressedLocked() {
		return
	}
	if !IsValidBuffEffectID(genericHPCostBuffEffectID) {
		return
	}
	e.stagePreEffects = append(e.stagePreEffects, buffEffectWire{
		Side:     string(f.Side),
		Pos:      f.Position,
		EffectID: genericHPCostBuffEffectID,
		Param1:   float32(cost),
		Param2:   float32(f.HP),
		Param3:   float32(f.Shield),
	})
}

func noSegHealBuffEffectID(ovID int32, skillLv int32) int32 {
	if ovID == 15000602 || ovID == 15000604 {
		lv := skillLv
		if lv < 1 {
			lv = 1
		} else if lv > 6 {
			lv = 6
		}
		return margotS2HealBuffEffectBase + (lv - 1)
	}
	return genericHealBuffEffectID
}

// stagePostEffectsWithNoSegHealsLocked 为 SkillbranchData.SkillsSeg 为空的治疗命中
// （例如玛格特 S2 13000620 / 13000640）以及标注了 ViaPostbe 的攻击段吸血自疗
// （例如 SP 蕾拉 S2 51215200 与通用 by_damage 自疗 51999998）补充 stage.postbe (beInfluence=3) 治疗跳字。
// 原因：客户端 ResetStageHitTargets 对 SkillsSeg 为空时置 hasseg=false，Hit() 提前返回；
// 对有 SkillsSeg 的攻击技能，若把 DmgType=5 放在 targetlist 会导致 HitListener 按攻击段数对施法者播受击特效。
// 二者均必须经 DisplayBuffEffectList(postbe) -> TriggerBuffEffect -> BuffRefreshHpbar 跳绿字并刷新血条。
func (e *CombatEngine) stagePostEffectsWithNoSegHealsLocked(res *SkillExecutionResult, base []buffEffectWire) []buffEffectWire {
	if res == nil || len(res.TargetHits) == 0 {
		return base
	}
	noSeg := false
	noSegEffID := genericHealBuffEffectID
	if res.SkillBranchID > 0 {
		if mgr := config.GetConfigManager(); mgr != nil {
			if br, ok := mgr.GetSkillBranch(res.SkillBranchID); ok && br != nil && len(br.SkillsSeg) == 0 {
				noSeg = true
				var skillLv int32 = 1
				if actor := e.fighterLocked(res.ActorSide, res.ActorPos); actor != nil {
					for _, sk := range actor.Skills {
						if sk != nil && sk.OverviewID == res.SkillOvID && sk.SkillLevel > 0 {
							skillLv = sk.SkillLevel
							break
						}
					}
				}
				noSegEffID = noSegHealBuffEffectID(res.SkillOvID, skillLv)
			}
		}
	}
	var out []buffEffectWire
	for _, h := range res.TargetHits {
		if h.DmgType != 5 || h.DamageValue <= 0 {
			continue
		}
		var effID int32
		if h.ViaPostbe {
			effID = h.PostbeEffectID
			if effID <= 0 {
				effID = genericHealBuffEffectID
			}
		} else if noSeg {
			effID = noSegEffID
		} else {
			continue
		}
		if out == nil {
			out = append([]buffEffectWire(nil), base...)
		}
		sideStr := string(h.Side)
		already := false
		for _, w := range out {
			if w.Side == sideStr && w.Pos == h.PosIndex && (w.EffectID == effID || w.EffectID == genericHealBuffEffectID) {
				already = true
				break
			}
		}
		if already {
			continue
		}
		out = append(out, buffEffectWire{
			Side:     sideStr,
			Pos:      h.PosIndex,
			EffectID: effID,
			Param1:   float32(h.DamageValue),
			Param2:   float32(h.FinalHp),
			Param3:   float32(h.FinalShield),
		})
	}
	if out == nil {
		return base
	}
	return out
}
