package network

import (
	"errors"
	"fmt"
	"log"
	"net"
	"sort"
	"strconv"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"server/combat"
	"server/config"
	"server/game"
	"server/handler"
	"server/model"
	"server/pb"
	"server/storage"
)

// 本文件由 tcp_server.go 机械切分而来（零语义变更），承载战斗回合域：6007/6009/6013/6015/6017/6019/6022/6025/6026/6028/6032。

// prologueForceEndDelay 等待客户端完成 BattleToMap -> RealBattleToMap（CONST.COMBATINOUTDELAY.DELAY=20 帧 * 0.033s = 660ms，
// EnemywaveData_Xls[22000201] 无 deadTime）后再推送 6024 ForceEnd_S2C_Push，避免 RealBattleToMap 内的 PlaySceneBgm() 覆盖剧情 BGM。
var prologueForceEndDelay = 800 * time.Millisecond

func tcpBattleLogCtx(state *tcpConnState) (uid, battleID int32, sid string) {
	if state == nil {
		return 0, 0, ""
	}
	uid = state.uid
	if eng := state.combatEngine; eng != nil {
		battleID = eng.BattleID
		sid = eng.SessionID
	}
	return uid, battleID, sid
}

// isMapCarryoverEligible 判断当前连接上下文是否属于「同图跨坐标多遇敌点续战」玩法：
// 仅涵盖走图多遇敌点玩法（主线普通/困难=1、迷宫=2、限时/常驻活动走图=9）；
// 显式排除序章(0)、Rogue(20，已有独立血量持久化链)、Arena(6)、GVG(15)、
// Catball(19)、Spire(5)、Trial(7)、GuildBoss(12/13)、WorldBoss(14)、材料/讨伐/周本等。
func isMapCarryoverEligible(cfg *config.ConfigManager, state *tcpConnState) bool {
	if state == nil || cfg == nil || state.sectionID == 0 || state.sectionID == prologueSectionID {
		return false
	}
	// 战姬试用/活动试用关（含 SectionType==4 绑定自定义试玩战姬的多场走图关）每场独立起始状态，不跨点续战。
	if len(state.trialCustomIDs) > 0 || cfg.IsTrialSection(state.sectionID) {
		return false
	}
	if sec, sok := cfg.GetSection(state.sectionID); sok && sec != nil && sec.SectionType == 4 && len(sec.ExConfigure) > 0 {
		return false
	}
	switch state.battleType {
	case battleTypeMain, battleTypeMaze, battleTypeTimeMain:
		return isMapEncounterState(cfg, state)
	default:
		return false
	}
}

func combatCarryoverToModel(snap *combat.SquadCarryoverSnapshot) *model.MapCarryoverState {
	if snap == nil {
		return nil
	}
	out := &model.MapCarryoverState{
		EncounterJSON:    snap.EncodeEncounter(),
		SectionID:        snap.SectionID,
		PlaySessionID:    snap.PlaySessionID,
		BattleType:       snap.BattleType,
		RejectionEnabled: snap.RejectionEnabled,
		SupportEnabled:   snap.SupportEnabled,
		SupportPt:        snap.SupportPt,
		SupportMax:       snap.SupportMax,
	}
	if len(snap.Units) > 0 {
		out.Units = make(map[int32]*model.MapUnitCarryover, len(snap.Units))
		for pos, u := range snap.Units {
			if u == nil {
				continue
			}
			mu := &model.MapUnitCarryover{
				Position:            u.Position,
				TableID:             u.TableID,
				GUID:                u.GUID,
				HP:                  u.HP,
				MaxHP:               u.MaxHP,
				CP:                  u.CP,
				IsDead:              u.IsDead,
				Weary:               u.Weary,
				HasRejectionBuff:    u.HasRejectionBuff,
				HasStartedFirstTurn: u.HasStartedFirstTurn,
				T103HPSynced:        u.T103HPSynced,
			}
			if len(u.SkillCDs) > 0 {
				mu.SkillCDs = make([]model.MapSkillCDCarryover, len(u.SkillCDs))
				for i, cd := range u.SkillCDs {
					mu.SkillCDs[i] = model.MapSkillCDCarryover{
						Slot:       cd.Slot,
						OverviewID: cd.OverviewID,
						CurrentCD:  cd.CurrentCD,
					}
				}
			}
			out.Units[pos] = mu
		}
	}
	return out
}

func modelCarryoverToCombat(src *model.MapCarryoverState) *combat.SquadCarryoverSnapshot {
	if src == nil {
		return nil
	}
	out := &combat.SquadCarryoverSnapshot{
		SectionID:        src.SectionID,
		PlaySessionID:    src.PlaySessionID,
		BattleType:       src.BattleType,
		RejectionEnabled: src.RejectionEnabled,
		SupportEnabled:   src.SupportEnabled,
		SupportPt:        src.SupportPt,
		SupportMax:       src.SupportMax,
	}
	if len(src.Units) > 0 {
		out.Units = make(map[int32]*combat.UnitCarryover, len(src.Units))
		for pos, u := range src.Units {
			if u == nil {
				continue
			}
			cu := &combat.UnitCarryover{
				Position:            u.Position,
				TableID:             u.TableID,
				GUID:                u.GUID,
				HP:                  u.HP,
				MaxHP:               u.MaxHP,
				CP:                  u.CP,
				IsDead:              u.IsDead,
				Weary:               u.Weary,
				HasRejectionBuff:    u.HasRejectionBuff,
				HasStartedFirstTurn: u.HasStartedFirstTurn,
				T103HPSynced:        u.T103HPSynced,
			}
			if len(u.SkillCDs) > 0 {
				cu.SkillCDs = make([]combat.SkillCDCarryover, len(u.SkillCDs))
				for i, cd := range u.SkillCDs {
					cu.SkillCDs[i] = combat.SkillCDCarryover{
						Slot:       cd.Slot,
						OverviewID: cd.OverviewID,
						CurrentCD:  cd.CurrentCD,
					}
				}
			}
			out.Units[pos] = cu
		}
	}
	out.DecodeEncounter(src.EncounterJSON)
	return out
}

func (s *TCPServer) clearPersistentMapCarryover(state *tcpConnState) {
	if state != nil {
		state.clearMapCarryover()
	}
	if s != nil && s.store != nil && state != nil && state.uid > 0 {
		s.store.ClearBattleSessionMapCarryover(state.uid, state.playSessionID)
	}
}

// validMapCarryover 校验并返回当前连接可用的同图续战快照。
// 严格绑定 SectionID + BattleType + PlaySessionID，任一不匹配或全员已阵亡则自动作废。
func validMapCarryover(cfg *config.ConfigManager, state *tcpConnState) *combat.SquadCarryoverSnapshot {
	if state == nil || state.mapCarryover == nil {
		return nil
	}
	if state.replaySettlement || !isMapCarryoverEligible(cfg, state) {
		state.clearMapCarryover()
		return nil
	}
	snap := state.mapCarryover
	if snap.SectionID != state.sectionID ||
		snap.BattleType != state.battleType ||
		snap.PlaySessionID != state.playSessionID ||
		!snap.HasAliveUnit() {
		state.clearMapCarryover()
		return nil
	}
	return snap
}

// isFinalMapEncounterBattle 判断 battleID 是否为当前走图关卡的终战。
// 终战收口后本轮走图结束，续战快照必须彻底清空，防止串轮或误带入下一局。
func isFinalMapEncounterBattle(cfg *config.ConfigManager, state *tcpConnState, battleID int32) bool {
	if cfg == nil || state == nil || state.sectionID == 0 {
		return true
	}
	if final, fok := cfg.FinalBattleForSection(state.sectionID); fok && final > 0 {
		return battleID == final
	}
	return true
}

func (s *TCPServer) handleBattleStart(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	bsReq := &pb.BattleStart{}
	// t88：失败门闩——本连接进图曾被 5017 拒绝且尚未合法恢复时，6013
	// 直接复用 EnterSection 错误码拒绝，不建战斗引擎、不推 6014。
	if state.enterRejected {
		log.Printf("[TCP] BattleStart rejected: enterRejected set, no valid entry context")
		resp := &pb.BattleStart_S2C{
			ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
		}
		if b, e := proto.Marshal(resp); e == nil {
			writeTCPPacket(conn, state, pkt.MsgID, b)
		}
		return
	}
	// t93：入口门闩——同连接已收口后、没有一次新的完整合法进图入口时，孤立6013不得重铸实例、不得重建引擎（否则battleEnded被清零，6019重放幂等被破坏导致重复结算）。失败6001从不置位（见6001成功尾）。
	//
	// t15（2026-11-09）：门闩判定下移到 battleId 解析之后 —— 需要按 battleId
	// 判断是否为「本连接已结算战斗的合法重放」（见下方 t15 块）。
	if len(pkt.BodyBytes) > 0 {
		if err := proto.Unmarshal(pkt.BodyBytes, bsReq); err != nil {
			log.Printf("[TCP] Failed to unmarshal BattleStart: %v", err)
		}
	}
	if state.serverType == 5 && s.combat != nil && s.combat.RTA != nil && s.combat.RTA.IsInLiveBattle(state.uid) {
		s.registerRTAConn(state.uid, conn, state)
		if rsp, pushBytes, ok := s.combat.RTA.LiveHandleBattleStart(state.uid); ok {
			writeTCPPacket(conn, state, pkt.MsgID, rsp)
			if len(pushBytes) > 0 {
				writeTCPPacket(conn, state, int32(pb.Cmd_BattleStartPush), pushBytes)
			}
			return
		}
	}
	// battleId 解析顺序（P1 D 项）：
	//   ① 本次 FightStart 已下发的 battleId（游标已在 FightStart 推进，不能再读）
	//   ② 当前事件（若没有 ①，例如先 6013 后 6004 的非标准包序）
	//   ③ 客户端回显的 battleId（仅非序章）
	//   ④ 旧的坐标映射（序章门控期间走这里，行为零变化）
	battleIDInt := state.fightingBattleID
	if battleIDInt == 0 {
		if idStr, ok := battleIDFromEvent(state); ok {
			if v, convErr := strconv.Atoi(idStr); convErr == nil {
				battleIDInt = int32(v)
			}
		}
	}
	if battleIDInt == 0 && state.sectionID != 0 && state.sectionID != prologueSectionID {
		if v, convErr := strconv.Atoi(bsReq.GetBattleId()); convErr == nil && v > 0 {
			battleIDInt = int32(v)
		}
	}
	if battleIDInt == 0 {
		if state.curXY == 102 || state.curXY == 202 || state.curXY == 302 || state.curXY == 402 {
			battleIDInt = int32(23000201)
		} else {
			battleIDInt = int32(23000101)
		}
	}
	log.Printf("[TCP] BattleStart battleId=%d (curXY=%d event=%d battleType=%d)",
		battleIDInt, state.curXY, state.currentEventID, state.battleType)

	// t15：门闩放行判定的唯一窄例外。
	//
	// 现场（2026-11-09 13:34:55，代理作战）：战斗链三场收口、6021 已下发后，
	// 客户端回图自动寻路又把**已清事件**当未打，6004/6013 重新发起；6001 没有
	// 重发，enteredSection 仍为 false，于是 6013 被拒成 5017「没有重连数据」。
	//
	// 条件必须同时满足，绝不全局放行：
	//   ① 门闩确实处于关闭态（没有新的合法 6001）；
	//   ② 6004 已把本场标记为 replayBattleID（见 handleFightStart）；
	//   ③ 本场确实是本连接已收口结算过的战斗（settledBattles）。
	// 放行后建的仍是**合法战斗引擎**（不是伪成功），收口时跳过 MOH 结算与
	// 奖励下发（幂等，见收口段），因此不会重复发奖。
	allowStart := false
	if state.enteredSection {
		allowStart = true
	} else if state.replayBattleID != 0 && state.replayBattleID == battleIDInt && state.isSettled(battleIDInt) {
		state.replaySettlement = true
		allowStart = true
		log.Printf("[TCP] BattleStart: legitimate replay of settled battle %d (uid=%d section=%d), gate opened once, no rewards",
			battleIDInt, state.uid, state.sectionID)
	} else if !state.enterRejected && !state.sectionQuit && state.sectionID != 0 && !state.isSettled(battleIDInt) &&
		battleIDInt != state.lastStartedBattleID {
		// t22：第三态补「这一战本连接还没开过」。
		// 「属于本关」不等于「本次可再开」：同一 battleId 的 6013 重发（期间没有
		// 新的成功 6001）必须回 5017，否则下面会把 battleEnded/lastBattleEndPush/
		// roundEndSettled 清零，6019 重放幂等被破坏（t93/t10 的既有断言）。
		// 合法连续战斗仍走这里：6004 推进到的是**另一个** battleId。
		// 进图后未结束仍须允许合法新战斗：同一张地图探索中的后续合法战斗事件放行，不靠旧快照或固定点位
		cfg := config.GetConfigManager()
		if state.fightingBattleID == battleIDInt || sectionContainsBattleForType(cfg, state.sectionID, battleIDInt, state.battleType) {
			allowStart = true
			log.Printf("[TCP] BattleStart: legitimate next battle %d in active section %d (uid=%d, fromEvent=%v)",
				battleIDInt, state.sectionID, state.uid, state.fightingBattleID == battleIDInt)
		}
	}

	if !allowStart {
		log.Printf("[TCP] BattleStart rejected: no fresh legal EnterSection in this conn (uid=%d section=%d)", state.uid, state.sectionID)
		resp := &pb.BattleStart_S2C{
			ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
		}
		if b, e := proto.Marshal(resp); e == nil {
			writeTCPPacket(conn, state, pkt.MsgID, b)
		}
		return
	}
	// t14：非序章关卡用 6001 定格的存档编队快照造引擎（等级/属性/技能全部
	// 来自玩家面板）；序章没有快照（state.squadSnap == nil），
	// NewCombatEngineFromSquad 内部回退 NewPrologueCombatEngine，逐字节一致。
	// t3 战姬试用（trail=7）：试用队战斗引擎（CustommadeagData 驱动，不冻结排异/不禁用被动）。
	var activeCarryover *combat.SquadCarryoverSnapshot
	if state.battleType == battleTypeTrail {
		// t93：试用关保持2002真实试用路径（6001已透传customAG），不调用三参助手（ErrPlayInstanceTrailNeedsSquad），不覆盖编队。
		// #21：试用关不绑定游玩实例，绝不复用上一关残留的 playSessionID 当种子身份
		// （那会把试用局锁死在旧实例的随机序列上），改用本连接单调 run 序号。
		state.combatEngine = combat.NewTrialCombatEngine(state.nextRunSeedSession(), battleIDInt, state.uid, state.trialCustomIDs)
		state.enteredSection = false
	} else {
		// t81：sectionID==0 表示本连接没有关卡上下文（典型：同连接 SocketLogin 重登把
		// sectionID 清零，而 6004 的 curXY/事件上下文也一起清空）。此时没有可绑定的关卡，
		// 不能调 EnsurePlayInstance(uid,0,...)（必然 "invalid section id" → 6013 回
		// 5017 且不推 6014，客户端读 6014 超时）。跳过绑定，按"无快照"走
		// NewCombatEngineFromSquad 的序章回退引擎，行为与旧链路一致。
		//
		// #21 战斗种子身份（只影响 CombatEngine.SessionID → RNG 种子与
		// BuffApplicationKey 去重；绝不落盘、不参与结算幂等，BattleSession.SessionID
		// 才是持久化身份）：
		//   - 非序章绑定游玩实例后用 token|playSessionID —— 每次 2002 重开都由
		//     CreateBattleSessionForChoice 铸造新 playSessionID，自然 reroll；断线重连
		//     继承同一未结算实例时 playSessionID 不变，同局重连不 reroll；
		//   - 无实例路径（序章/sectionID=0）用 nextRunSeedSession 的 run 序号，
		//     绝不复用上一关残留的旧 playSessionID（否则重开被锁死在旧随机序列）。
		seedSession := ""
		if state.battleType == battleTypeArena {
			// P0-1：演习目标可能是负值（-robotID），EnsurePlayInstance 要求 sectionID>0，
			// 因此优先绑定 2002 铸造的活跃 BattleSession；正值玩家镜像无会话时再走 EnsurePlayInstance。
			if bSess, ok := s.store.GetActiveBattleSessionByUID(state.uid); ok && bSess != nil &&
				bSess.SectionID == state.sectionID && bSess.State != model.BattleSessionSettled {
				state.playSessionID = bSess.SessionID
				if bSess.State != model.BattleSessionInBattle {
					s.store.UpdateBattleSessionState(bSess.SessionID, model.BattleSessionInBattle)
				}
				seedSession = state.token + "|" + bSess.SessionID
			} else if state.sectionID > 0 {
				if inst, instErr := s.store.EnsurePlayInstance(state.uid, state.sectionID, state.battleType); instErr == nil && inst != nil {
					state.playSessionID = inst.SessionID
					if inst.State != model.BattleSessionInBattle {
						s.store.UpdateBattleSessionState(inst.SessionID, model.BattleSessionInBattle)
					}
					seedSession = state.token + "|" + inst.SessionID
				}
			}
		} else if state.sectionID != 0 && state.sectionID != prologueSectionID {
			// t93：持久化游玩实例绑定——无2002直进图铸造，同关未结算继承（重建引擎/失败重试同实例），已结算铸新。助手失败（未知玩家/非法关卡）零副作用，此时不断言成功、不建引擎，门闩保留以便重试。
			inst, instErr := s.store.EnsurePlayInstance(state.uid, state.sectionID, state.battleType)
			if instErr != nil {
				log.Printf("[TCP] BattleStart: EnsurePlayInstance failed uid=%d section=%d: %v", state.uid, state.sectionID, instErr)
				resp := &pb.BattleStart_S2C{
					ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
				}
				if b, e := proto.Marshal(resp); e == nil {
					writeTCPPacket(conn, state, pkt.MsgID, b)
				}
				return
			}
			state.playSessionID = inst.SessionID
			if inst.State != model.BattleSessionInBattle {
				s.store.UpdateBattleSessionState(inst.SessionID, model.BattleSessionInBattle)
			}
			if state.battleType != battleTypeGuildBossSimulate {
				s.store.PatchMOHPlaySessionForSection(state.uid, state.sectionID, state.playSessionID)
			}
			log.Printf("[TCP] BattleStart bound play instance %s (uid=%d section=%d)", inst.SessionID, state.uid, state.sectionID)
			seedSession = state.token + "|" + inst.SessionID
		}
		if seedSession == "" {
			seedSession = state.nextRunSeedSession()
		}
		rejectionOn := config.GetConfigManager().RejectionAvailableForBattleType(state.battleType)
		var catballEnemySnap *combat.SquadInput
		if state.battleType == battleTypeCatball {
			pSpecs, eSpecs, _ := s.store.BuildCatBallBattleSpecs(state.uid, state.sectionID)
			if (state.squadSnap == nil || len(state.squadSnap.Units) == 0) && len(pSpecs) > 0 {
				state.squadSnap, _ = buildCatballSquadFromSpecs(state.uid, combat.SidePlayerFor(state.uid), pSpecs, rejectionOn)
			}
			if len(eSpecs) > 0 {
				catballEnemySnap, _ = buildCatballSquadFromSpecs(state.uid, combat.SideEnemy, eSpecs, rejectionOn)
			}
		}
		// Batch 6B Wave2 + 两队接力：GVG 敌方一队/二队 NPC 来自 PendingAttacks[uid] 目标守军
		// （ShadowSquads.Set1/Set2 -> ArenamaderobotData），每队 3v3，复用猫球动态队伍装配。
		var gvgEnemySnap, gvgEnemyWave2Snap *combat.SquadInput
		if state.battleType == battleTypeGuildGvg {
			specs1 := s.store.BuildGvgShadowBattleSpecsForWave(state.uid, 1)
			if len(specs1) > 0 {
				gvgEnemySnap, _ = buildCatballSquadFromSpecs(state.uid, combat.SideEnemy, specs1, rejectionOn)
			}
			specs2 := s.store.BuildGvgShadowBattleSpecsForWave(state.uid, 2)
			if len(specs2) > 0 {
				gvgEnemyWave2Snap, _ = buildCatballSquadFromSpecs(state.uid, combat.SideEnemy, specs2, rejectionOn)
			}
			if state.squadSnap == nil || len(state.squadSnap.Units) == 0 || gvgEnemySnap == nil || len(gvgEnemySnap.Units) == 0 {
				log.Printf("[TCP] BattleStart: uid=%d section=%d GVG 敌方守军/我方编队为空（specs1=%d specs2=%d），拒绝 5017",
					state.uid, state.sectionID, len(specs1), len(specs2))
				resp := &pb.BattleStart_S2C{
					ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
				}
				if b, e := proto.Marshal(resp); e == nil {
					writeTCPPacket(conn, state, pkt.MsgID, b)
				}
				return
			}
			if sess := getGvgRelaySession(state); sess != nil {
				sess.team2EnemySnap = gvgEnemyWave2Snap
				sess.seedBase = seedSession
				sess.battleID = battleIDInt
				sess.rejectionOn = rejectionOn
				sess.wave = 1
				sess.wave1Done = false
				sess.wave1Win = false
				sess.wave1Damage = nil
				sess.wave1EnemyKills = 0
				sess.wave1BossKills = 0
				sess.wave1Deaths = 0
			}
		}
		if state.squadSnap == nil {
			if trialIDs, isTrialSec := config.GetConfigManager().SectionTrialCustomIDs(state.sectionID); isTrialSec {
				state.squadSnap = combat.BuildTrialSquadInput(state.uid, trialIDs, rejectionOn)
			}
		}
		var arenaEnemySnap *combat.SquadInput
		if state.battleType == battleTypeArena {
			battleIDInt = resolveActiveArenaBattleID(config.GetConfigManager(), handler.PVPNowTime().Unix())
			arenaEnemySnap = buildArenaEnemySquadInput(s.store, state.uid, state.sectionID, rejectionOn)
			if state.squadSnap == nil || len(state.squadSnap.Units) == 0 || arenaEnemySnap == nil || len(arenaEnemySnap.Units) == 0 {
				log.Printf("[TCP] BattleStart: uid=%d target=%d 演习敌方阵容或我方编队为空，拒绝 5017", state.uid, state.sectionID)
				resp := &pb.BattleStart_S2C{
					ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
				}
				if b, e := proto.Marshal(resp); e == nil {
					writeTCPPacket(conn, state, pkt.MsgID, b)
				}
				return
			}
		}
		if state.battleType == battleTypeGuildGvg {
			state.combatEngine = combat.NewRTACombatEngineWithType(seedSession+"|w1", battleIDInt, state.battleType, state.uid, state.squadSnap, gvgEnemySnap)
		} else if state.battleType == battleTypeArena {
			state.combatEngine = combat.NewRTACombatEngineWithType(seedSession, battleIDInt, state.battleType, state.uid, state.squadSnap, arenaEnemySnap)
		} else if state.battleType == battleTypeCatball && state.squadSnap != nil && len(state.squadSnap.Units) > 0 && catballEnemySnap != nil && len(catballEnemySnap.Units) > 0 {
			state.combatEngine = combat.NewRTACombatEngineWithType(seedSession, battleIDInt, state.battleType, state.uid, state.squadSnap, catballEnemySnap)
		} else {
			activeCarryover = validMapCarryover(config.GetConfigManager(), state)
			if activeCarryover != nil {
				state.combatEngine = combat.NewCombatEngineFromSquadWithCarryover(seedSession, battleIDInt, state.uid, state.squadSnap, activeCarryover)
			} else {
				state.combatEngine = combat.NewCombatEngineFromSquad(seedSession, battleIDInt, state.uid, state.squadSnap)
			}
		}
		if state.battleType == battleTypeSpire && state.combatEngine != nil && state.playSessionID != "" {
			if power := s.store.GetBattleSessionSpirePower(state.uid, state.playSessionID); power > 0 {
				state.combatEngine.ApplySpireStimulantBuff(power)
			}
		}
		if state.battleType == battleTypeGuildBoss && state.combatEngine != nil && s.store != nil {
			applyGuildBossPursuitHPOnBattleStart(s.store, state.uid, state.sectionID, state.combatEngine)
		}
		if state.battleType == battleTypeRogue && state.combatEngine != nil {
			installRogueModifiersForBattleStart(s.store, state.uid, state.combatEngine)
		}
		if state.sectionID != prologueSectionID {
			state.enteredSection = false
		} else if battleIDInt == 23000201 {
			// t10: 序章第二战（Boss）启动后消费门闩，防止重发
			state.enteredSection = false
		}
	}
	// t22：记录本连接已成功开过的 battleId（6013 第三态的判据，见 allowStart）。
	state.lastStartedBattleID = battleIDInt
	state.battleEnded = false
	state.lastBattleEndPush = nil
	state.roundEndSettled = false
	state.roundEndSettledRound = 0
	state.actionSkillSettled = false
	state.skillFWCastKey = ""
	clearNonTurnSupportState(state)
	state.roundSkillResponse = nil
	state.skillFWSettlementKey = ""
	state.skillFWSupportKey = ""
	s.registerCombatEngine(state.uid, state.combatEngine)
	// 6014 push.type 经 combat.ClientBattleType 映射后下发（t49）：客户端
	// MapRoleControl.BattleBorn（:653，两构建已核对一致）只接受 {0..4}，
	// spire=5 等直透会整段跳过出生逻辑 => 敌人不显示 + 技能槽全空 + 整场僵死。
	// 序章保持 0（历史链路已实机验证通过），非序章出口一律为 1..4（>4 映射为 1）。
	// 服务端内部 state.battleType 保持原值（排异/支援/会话仍按真实玩法查表）。
	state.combatEngine.SetBattleType(state.battleType)
	// t21：义肢排异开关按玩法类型定（CombatsectionconfigData_Xls.rejectionAvailable）。
	// 必须在这里、首回合 6015 之前调用：它会按 remould 重算全员的 weary 初值
	// （remould<0 或玩法不排异 -> -1；否则 50）。序章引擎内部 wearyFrozen=true，
	// SetRejectionEnabled 不会覆盖它，weary 恒 0 的历史行为保持不变。
	rejectionOn := config.GetConfigManager().RejectionAvailableForBattleType(state.battleType)
	state.combatEngine.SetRejectionEnabled(rejectionOn)
	log.Printf("[TCP] BattleStart 排异开关 battleType=%d rejectionAvailable=%v",
		state.battleType, rejectionOn)

	// t64 支援子域：把支援位（pos7-9）与能量模型装入引擎。
	// 必须赶在 6014 之前 —— 6014 的 unitlist 要带 pos7-9 的支援位单位包，
	// 否则客户端 OnFirstWaveReady 建不出 CombatSupportBase，援护技能槽全空。
	//
	// t70-F1 序章门控：序章的 CombatsectionconfigData(battleType=0) 是
	// supportAvailable=1 / init=10 / max=16（套餐表按玩法给默认值），
	// 而序章试用队没有 Formation.Assist，tcpBuildSupportUnits 会走兜底策略
	// 塞满三类支援 AG ⇒ 序章 16000000 的 6014 凭空多出 pos7-9 三个单位、
	// Supportpt 从 0 变 10（6013/6015 都会看到），破坏「序章逐字节零变化」红线。
	// 因此序章一律不装配支援：支援位/能量只对非序章战斗生效。
	preferredSquadID := int32(0)
	if s.store != nil && state.sectionID != 0 {
		if bSess, ok := s.store.GetActiveBattleSessionByUID(state.uid); ok && bSess != nil && bSess.SectionID == state.sectionID {
			preferredSquadID = bSess.SquadID
		}
	}
	if preferredSquadID <= 0 && state.squadPb != nil && state.squadPb.GetId() > 0 {
		preferredSquadID = state.squadPb.GetId()
	}
	if state.sectionID == prologueSectionID || state.battleType == 0 || !config.GetConfigManager().GetSectionSupportAvailable(state.battleType, state.sectionID) {
		state.combatEngine.ConfigureSupport(nil, 0, 0, 0, false)
	} else if supportUnits, supInit, supGain, supMax, supOn := tcpBuildSupportUnitsForSquad(s.store, state.uid, state.battleType, preferredSquadID, state.sectionID); supOn {
		state.combatEngine.ConfigureSupport(supportUnits, supInit, supGain, supMax, true)
	} else {
		state.combatEngine.ConfigureSupport(nil, 0, 0, 0, false)
	}
	// 必须在 SetRejectionEnabled 与 ConfigureSupport 之后恢复排异(Weary+50503000)与支援能量，
	// 避免被前述两步的默认初值覆写。随后记录开战已阵亡站位供 6019 死亡遥测增量计账。
	if activeCarryover != nil && state.combatEngine != nil {
		state.combatEngine.ApplyPostConfigCarryover(activeCarryover)
	}
	state.recordBattleStartDeadPlayers()

	// 1. Reply BattleStart_S2C (6013)
	resp := &pb.BattleStart_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
	}
	respBytes, err := proto.Marshal(resp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal BattleStart_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, respBytes)

	// 2. Push BattleStart_S2C_Push (6014)
	state.combatEngine.RefreshSkillListPb()
	push := state.combatEngine.BuildBattleStartPush()
	adjustWorldBossInitialPush(state, push)
	adjustGvgBattleStartPush(state, push, 1)
	adjustArenaBattleStartPush(s.store, state, push)
	pushBytes, err := proto.Marshal(push)
	if err != nil {
		log.Printf("[TCP] Failed to marshal BattleStart_S2C_Push: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, int32(pb.Cmd_BattleStartPush), pushBytes)
}

func (s *TCPServer) handleRoundStart(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	rsReq := &pb.RoundStart{}
	if len(pkt.BodyBytes) > 0 {
		if err := proto.Unmarshal(pkt.BodyBytes, rsReq); err != nil {
			log.Printf("[TCP] Failed to unmarshal RoundStart: %v", err)
			if b, e := proto.Marshal(&pb.RoundStart_S2C{ErrorCode: proto.Int32(int32(pb.Err_ParamError))}); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			return
		}
	}
	bUID, bID, bSID := tcpBattleLogCtx(state)
	log.Printf("[TCP] RoundStart uid=%d battleId=%d sid=%s round=%d", bUID, bID, bSID, rsReq.GetRound())

	if state.serverType == 5 && s.combat != nil && s.combat.RTA != nil && s.combat.RTA.IsInLiveBattle(state.uid) {
		s.registerRTAConn(state.uid, conn, state)
		ack := &pb.RoundStart_S2C{ErrorCode: proto.Int32(int32(pb.Err_Success))}
		if ackBytes, err := proto.Marshal(ack); err == nil {
			writeTCPPacket(conn, state, pkt.MsgID, ackBytes)
		}
		s.combat.RTA.LiveHandleRoundStart(state.uid, rsReq.GetRound())
		return
	}
	if state.serverType == 5 {
		log.Printf("[TCP] RTA RoundStart (6015) silently dropped (no active live battle): uid=%d round=%d", state.uid, rsReq.GetRound())
		return
	}

	// 1. Reply RoundStart_S2C (6015)
	resp := &pb.RoundStart_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
	}
	respBytes, err := proto.Marshal(resp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal RoundStart_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, respBytes)

	// 2. Advance Timeline & Push RoundStart_S2C_Push (6016)
	if state.combatEngine != nil {
		// t19：新行动开始 => 上一次行动的 6019 去重标记失效。客户端每个
		// 行动都会先发 6015（CombatMainController.RoundStart），所以这个
		// 复位点与「一次行动」严格一一对应，且换波/换场后同样生效。
		resumedTurn := consumeResumeTurnSameActor(state)
		state.roundEndSettled = false
		state.roundEndSettledRound = 0
		state.actionSkillSettled = false
		state.skillFWCastKey = ""
		state.roundSkillResponse = nil
		state.skillFWSettlementKey = ""
		state.skillFWSupportKey = ""
		var actor *combat.CombatFighter
		if resumedTurn {
			actor = state.combatEngine.ResumeSameActorTurn()
		} else {
			actor = state.combatEngine.AdvanceTimeline()
		}
		state.combatEngine.RefreshSkillListPb()
		push := state.combatEngine.BuildRoundStartPush()
		pushBytes, err := proto.Marshal(push)
		if err != nil {
			log.Printf("[TCP] Failed to marshal RoundStart_S2C_Push: %v", err)
			s.sendTCPError(conn, state, 9998)
			return
		}
		writeTCPPacket(conn, state, int32(pb.Cmd_RoundStartPush), pushBytes)
		tcpConsumeBuffWire(state)

		if push.GetCombatActionDataBag().GetSkipround() == 0 && !push.GetCombatActionDataBag().GetHasresult() {
			// 若当前行动者是敌人，立即执行敌人 AI 并下发 6018（客户端不会为敌人发 RoundSkill）
			if actor != nil && actor.Side == combat.SideEnemy && !actor.IsDead {
				tcpRunEnemyTurnWithStore(s.store, conn, state)
			}
			// 自动战斗开时，我方行动者同样由服务端代打并下发 6018（t32）：
			// 客户端自动模式下不会发 6017，只有服务端推进回合才能避免永久等待。
			//
			// t250：支援优先。自动战斗下客户端 AutoExecuteSkill 的支援分支永远等不到
			// STANDBY 窗口（服务端在 6015 里就把 6018 推出去了，Client 的 15 clock 定时
			// 到点后 currentstage 已不是 STANDBY 直接 return），所以支援只能由服务端
			// 按玩家存档里的 6031 偏好主动释放。火力支援占用本回合行动，放完不再代打。
			mohManualStop := s.store.MOHManualStopBlocks(state.uid, state.playSessionID)
			if mohManualStop {
				log.Printf("[MOH] manual stop: proxy auto turn suppressed uid=%d battle=%d play_session=%s",
					state.uid, state.combatEngine.BattleID, state.playSessionID)
			}
			if state.autoBattle && !mohManualStop && actor != nil && actor.Side != combat.SideEnemy && !actor.IsDead {
				if s.tcpTryAutoSupport(conn, state) {
					return
				}
				tcpRunPlayerAutoTurn(s.store, conn, state, actor)
			}
		}
	}
}

func (s *TCPServer) handleRoundSkill(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	skillReq := &pb.RoundSkill{}
	if len(pkt.BodyBytes) > 0 {
		if err := proto.Unmarshal(pkt.BodyBytes, skillReq); err != nil {
			log.Printf("[TCP] Failed to unmarshal RoundSkill: %v", err)
			writeTCPPacket(conn, state, pkt.MsgID, tcpMarshalRoundSkillRsp(int32(pb.Err_ParamError)))
			if state.combatEngine != nil && !state.battleEnded {
				s.pushEmptyRoundSkill(conn, state)
			}
			return
		}
	}
	bUID, bID, bSID := tcpBattleLogCtx(state)
	log.Printf("[TCP] RoundSkill uid=%d battleId=%d sid=%s agId=%d selectIdx=%d useIdx=%d round=%d",
		bUID, bID, bSID, skillReq.GetAgId(), skillReq.GetSelectIndex(), skillReq.GetUseIndex(), skillReq.GetRound())

	if state.serverType == 5 && s.combat != nil && s.combat.RTA != nil && s.combat.RTA.IsInLiveBattle(state.uid) {
		s.registerRTAConn(state.uid, conn, state)
		if rsp, selfPush, ok := s.combat.RTA.LiveHandleRoundSkill(state.uid, skillReq.GetAgId(), skillReq.GetSelectIndex(), skillReq.GetUseIndex(), skillReq.GetRound()); ok {
			if len(rsp) > 0 {
				writeTCPPacket(conn, state, pkt.MsgID, rsp)
			}
			if len(selfPush) > 0 {
				writeTCPPacket(conn, state, int32(pb.Cmd_RoundSkillPush), selfPush)
			}
			return
		}
	}
	if state.serverType == 5 {
		log.Printf("[TCP] RTA RoundSkill (6017) silently dropped (no active live battle): uid=%d round=%d", state.uid, skillReq.GetRound())
		return
	}

	// 0. t10/B1 入口裁决：非法 6017 在这里收口，绝不进引擎。
	//    拒绝也必须补一包 6018 —— 真机没有 6017 回调，客户端的 netsending 锁
	//    只由 6018 推送解除（证据与规则见 gateRoundSkill 与
	//    docs/analysis/skill_implementation_audit_20261108/B1/CLIENT_READING_CHECKLIST.md）。
	if s.gateRoundSkill(conn, pkt, state, skillReq) {
		return
	}

	// Production always uses this battle's live runtime; the offline bridge
	// registration is not consulted by any production cast entry.

	// 1. Execute Skill first, then reply RoundSkill_S2C (6017) with the real errorCode.
	//    t35：5103 技能干扰 / cost 不足时引擎拒绝，6017 必须回 1001（SysError）。
	//    6017 仍先于 6018 下发；客户端不读 errorCode（DataManager 无 6017 回调），
	//    只由 6018 解锁 netsending，因此拒绝路径也必须继续推空包。
	if state.combatEngine != nil {
		// Note: skillReq.UseIndex is the skill slot (1, 2, 3), selectIndex is the target pos
		var res *combat.SkillExecutionResult
		state.combatEngine.SkillFWWithLive(func(rt *combat.SkillFWLiveRuntime) {
			actor := state.combatEngine.CurrentActor
			actorRef, ok := rt.LiveActorRefLocked(actor)
			if !ok || actor.ID != skillReq.GetAgId() {
				res = &combat.SkillExecutionResult{ErrorCode: 1001}
				return
			}
			if state.skillFWCastKey == "" {
				state.skillFWCastKey = rt.ActionCastKeyForActorLocked(actorRef)
			}
			res = state.combatEngine.SkillFWExecuteCastWithFallbackLocked(rt, state.skillFWCastKey, skillReq.GetAgId(), actorRef, skillReq.GetUseIndex(), skillReq.GetSelectIndex())
		})
		errCode := int32(pb.Err_Success)
		if res != nil && res.ErrorCode != 0 {
			errCode = res.ErrorCode
		}
		// t30-A 诊断：必杀槽（skillPos==3）打出的 stage 会以 stageparam=5(SPSKILL) 下发。
		// 客户端部署版 CombatActorBase:PlaySkillAnimation 已裁掉 skillVideo 播放分支，
		// 所以「有视频却播骨骼」是客户端缺陷、不是服务端缺字段 —— 这里把事实记进日志，
		// 便于真机比对时一眼分清责任方（配表无视频 vs 客户端不播）。
		if res != nil && res.IsSPSkill {
			log.Printf("[COMBAT] 必杀演出 battleId=%d round=%d ov=%d sum=%d branch=%d 配表挂视频=%v",
				state.combatEngine.BattleID, state.combatEngine.Round,
				res.SkillOvID, res.SkillSumID, res.SkillBranchID,
				config.GetConfigManager().SkillHasVideo(res.SkillOvID, res.SkillLevel))
		}
		// t35：被拒绝的施放（5103 技能干扰 / cost 不足）不得复用上一次
		// LastSkillRes 组包（否则会把上一段演出再播一次），只补一包零效果空包
		// 解锁客户端 netsending；正常路径才结算浮空支援并组真实 6018。
		var push *pb.RoundSkill_S2C_Push
		if res != nil && res.ErrorCode != 0 {
			push = state.combatEngine.BuildEmptyRoundSkillPush()
		} else {
			// t252：浮空支援「每4回合一次支援攻击」在玩家行动结算之后、组包之前结算，
			// 结果由 BuildRoundSkillPush 追加进同一个 6018（不再单独占一包）。
			// Floating support and skill lists were settled before the frozen Project.
			push = state.combatEngine.BuildRoundSkillPush()
		}
		s.replyRoundSkill(conn, pkt, state, skillReq, errCode, push)
		tcpConsumeBuffWire(state)
		// 玩家打掉 BOSS 半血也要触发剧情
		tcpPushStoryIfPending(conn, state)
	} else {
		// 无引擎：保持旧行为，只回 ACK。
		writeTCPPacket(conn, state, pkt.MsgID, tcpMarshalRoundSkillRsp(int32(pb.Err_Success)))
	}
}

// This is the frozen wire reply for one admitted manual action, not another
// battle-state ledger. It is released with the existing 6015/action boundary.
type skillFWRoundSkillResponse struct {
	Request   *pb.RoundSkill
	Ack, Push []byte
}

func newSkillFWRoundSkillResponse(req *pb.RoundSkill, code int32, push *pb.RoundSkill_S2C_Push) (*skillFWRoundSkillResponse, error) {
	wire, err := proto.Marshal(push)
	if err != nil {
		return nil, err
	}
	return &skillFWRoundSkillResponse{Request: proto.Clone(req).(*pb.RoundSkill), Ack: tcpMarshalRoundSkillRsp(code), Push: wire}, nil
}

func (reply *skillFWRoundSkillResponse) write(conn net.Conn, state *tcpConnState, msgID int32) {
	writeTCPPacket(conn, state, msgID, reply.Ack)
	writeTCPPacket(conn, state, int32(pb.Cmd_RoundSkillPush), reply.Push)
}

func (s *TCPServer) replyRoundSkill(conn net.Conn, pkt *TCPPacket, state *tcpConnState, req *pb.RoundSkill, code int32, push *pb.RoundSkill_S2C_Push) {
	reply, err := newSkillFWRoundSkillResponse(req, code, push)
	if err != nil {
		log.Printf("[TCP] Failed to marshal RoundSkill_S2C_Push: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	state.roundSkillResponse = reply
	state.actionSkillSettled = true
	state.lastRoundSkillPush = reply.Push
	state.lastRoundSkillPushRound = state.combatEngine.Round
	reply.write(conn, state, pkt.MsgID)
}

// tcpMarshalRoundSkillRsp 编码 RoundSkill_S2C{errorCode}（6017 ACK，只有这一个字段）。
//
// 与 tcpMarshalRoundSupportSkillRsp 同款手写 varint：6017 的 pb 结构只有 errorCode，
// 没必要走 proto.Marshal。
func tcpMarshalRoundSkillRsp(errorCode int32) []byte {
	out := []byte{0x08} // field 1, varint
	v := uint64(uint32(errorCode))
	for v >= 0x80 {
		out = append(out, byte(v)|0x80)
		v >>= 7
	}
	return append(out, byte(v))
}

// gateRoundSkill 是 t10/B1 的 6017 入口裁决。返回 true 表示已回包并拒绝，
// 调用方必须直接 return（不得再进引擎、不得再推第二包）。
//
// 【为什么拒绝也必须推 6018】真机证据链：
//  1. work/device_lua_all/DataManager.lua:228-252 的 allCallBackFun 注册表里
//     **没有 CmdDefine_pb.RoundSkill(6017)**，只有 6014/6016/6018/6020/6021/6028；
//     ⇒ RoundSkill_S2C.errorCode 客户端从不读取，回非 0 既不会提示也不会解锁。
//  2. work/device_lua_all/CombatMainController.lua:1917-1941 OnSelectTarget：
//     发 6017 前先置 netsending=true，之后每次点技能都被 `not netsending` 挡回。
//  3. work/device_lua_all/CombatDataManager.lua:224-290 ReciveRoundSkillPush 末尾
//     (:289) 调 CombatMainController.NetSendCallback() → netsending=false。
//     ⇒ 6018 是**唯一**的解锁通道（6014/6021 只在换波/收口时顺带清）。
//
// 因此每条拒绝路径都保证：要么重放上一包真实 6018（同回合），要么补一包零效果空包，
// 客户端都会按 CombatMainController.lua:1196-1263 正常收尾本回合，不会卡在 STANDBY。
//
// 【本批关闭的漏洞】（均有真机/代码依据，见核对单 §7）
//   - 战斗已收口后仍发 6017（battleEnded）；
//   - 同一次行动重复发 6017 ⇒ 旧实现会二次 ExecuteSkill（重复扣血/重复挂 buff）；
//   - 用敌方单位 agId 让敌方按玩家指定槽位出手（跨阵营代打）。
//
// 旧公开 ExecuteSkill(agID) 继续保留「合法玩家侧非 CurrentActor」语义，
// 供既有兼容调用使用。6017 的原客户端 agId 来自 currentactor，因此网络入口
// 要求本次 CurrentActor 与该 agId 完全相同。
func (s *TCPServer) gateRoundSkill(conn net.Conn, pkt *TCPPacket, state *tcpConnState, req *pb.RoundSkill) bool {
	eng := state.combatEngine
	if eng == nil {
		return false // 无引擎：保持旧行为（只回 ACK、不推包）
	}

	// ① 战斗已收口：6021 之后客户端不再等 6018，只回错误码即可，绝不补推。
	if state.battleEnded {
		log.Printf("[B1] RoundSkill 拒绝：战斗已结束 agId=%d round=%d", req.GetAgId(), req.GetRound())
		writeTCPPacket(conn, state, pkt.MsgID, tcpMarshalRoundSkillRsp(int32(pb.Err_ParamError)))
		return true
	}

	// ② Only identical manual requests replay the original ACK and frozen 6018.
	// Conflicting payloads never overwrite that fact or execute a new cast.
	if state.actionSkillSettled {
		if reply := state.roundSkillResponse; reply != nil && proto.Equal(reply.Request, req) {
			reply.write(conn, state, pkt.MsgID)
		} else {
			fallbackReply, err := newSkillFWRoundSkillResponse(req, int32(pb.ErrorEnum_ErrorEnum_SysError), eng.BuildEmptyRoundSkillPush())
			if err != nil {
				log.Printf("[TCP] Failed to marshal fallback RoundSkill_S2C_Push: %v", err)
				s.sendTCPError(conn, state, 9998)
				return true
			}
			fallbackReply.write(conn, state, pkt.MsgID)
		}
		return true
	}
	// Other creation/section entries also release the existing action flag.
	state.roundSkillResponse = nil

	// ③ 跨阵营代打：6017 只代表玩家侧的行动请求。敌方行动由服务端在 6015 内驱动
	//   （tcpRunEnemyTurn），客户端无权指定敌方单位出手。拒绝 + 补空包，不执行任何数值。
	if side, found := eng.SkillRequestOwner(req.GetAgId()); found && side == combat.SideEnemy {
		log.Printf("[B1] RoundSkill 拒绝：敌方单位 agId=%d 不能由客户端驱动（round=%d）",
			req.GetAgId(), req.GetRound())
		s.replyRoundSkill(conn, pkt, state, req, int32(pb.Err_ParamError), eng.BuildEmptyRoundSkillPush())
		return true
	}

	if !eng.CurrentActorMatchesSkillRequest(req.GetAgId()) {
		log.Printf("[B1] RoundSkill 拒绝：agId=%d 与 currentactor 实例不一致（round=%d）",
			req.GetAgId(), req.GetRound())
		s.replyRoundSkill(conn, pkt, state, req, int32(pb.Err_ParamError), eng.BuildEmptyRoundSkillPush())
		return true
	}

	// ④ t15/B6 控制拦截：若行动者处于眩晕或宕机状态（无法行动），6017 必须拒绝并补空 6018。
	//   依据真机 CombatActorBase.lua:1341 与核对单：客户端 netsending 锁必须由 6018 解除，
	//   补发空 6018 让客户端 beginWithoutMain() 安全收敛本回合，不扣减技能 CD/消耗，不产生伤害。
	if eng.IsActorStunned(req.GetAgId()) {
		log.Printf("[B6] RoundSkill 拒绝：单位 agId=%d 处于眩晕/控制状态无法行动（round=%d）",
			req.GetAgId(), req.GetRound())
		s.replyRoundSkill(conn, pkt, state, req, int32(pb.Err_ParamError), eng.BuildEmptyRoundSkillPush())
		return true
	}

	return false
}

// pushEmptyRoundSkill 补一包「本回合零效果」的 6018，只为解锁客户端 netsending。
//
// 内容全部来自引擎当前状态（Round/BattleID/Wave/currentcp），不构造任何伤害、
// 掉落或胜负字段 —— 见 combat.BuildEmptyRoundSkillPush 的注释。
func (s *TCPServer) pushEmptyRoundSkill(conn net.Conn, state *tcpConnState) {
	if state.combatEngine == nil {
		return
	}
	push := state.combatEngine.BuildEmptyRoundSkillPush()
	if push == nil {
		return
	}
	pushBytes, err := proto.Marshal(push)
	if err != nil {
		log.Printf("[B1] 空 6018 组包失败: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, int32(pb.Cmd_RoundSkillPush), pushBytes)
	state.lastRoundSkillPush = pushBytes
	state.lastRoundSkillPushRound = state.combatEngine.Round
}

func (s *TCPServer) handleRoundSupportSkill(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	// t27 勘误：6017=RoundSkill（出招），6028=RoundSupportSkill（支援），两者勿混。
	// 客户端 SocketReqCenter.lua:285-289 SendMsg_RoundSupportSkill(_supportType)；
	// 回包 RoundSupportSkill_S2C{errorCode}，随后推 RoundSupportSkill_S2C_Push{
	// combatRoundDataBag}（ChatAndBattle.proto:380-390）。
	// t64 已实现支援数值/支援位：能量与三态随 stage.supportpt/supportready 下发；
	// t70 起序章不装配支援（supportpt 恒 0、supportready=1 隐藏按钮）。
	var supportType int32
	if len(pkt.BodyBytes) > 0 {
		if fds, err := pb.ParseFields(pkt.BodyBytes); err == nil {
			supportType = fds.Int32Or(1, 0)
		}
	}
	log.Printf("[TCP] RoundSupportSkill supportType=%d", supportType)
	if state.combatEngine == nil {
		writeTCPPacket(conn, state, pkt.MsgID, tcpMarshalRoundSupportSkillRsp(int32(pb.ErrorEnum_ErrorEnum_SysError)))
		return
	}
	// t250 下发通道：
	//   - type1 火力：技能描述「占用当前行动回合」⇒ MAIN stage（stageparam=1），
	//     BuildSupportPush 同时结算全体敌方伤害，这里立即推 6028；
	//   - type2/3 浮空/设备 + 召回：不占回合 ⇒ 只扣费挂起，等本回合玩家自身
	//     MAIN 的 6018 同一包里追加 APPEND stage（TryStartAppend 只认同包）。
	var bag *pb.CombatRoundDataBag
	var errCode int32
	state.combatEngine.SkillFWWithLive(func(rt *combat.SkillFWLiveRuntime) {
		state.skillFWSupportSeq++
		state.skillFWSupportKey = fmt.Sprintf("support:b%d:n%d:a%d", state.combatEngine.BattleID, state.skillFWSupportSeq, supportType)
		state.skillFWSupportAction = supportType
		bag, errCode = rt.RunSupportLocked(state.skillFWSupportKey, supportType)
	})
	if errCode != int32(pb.Err_Success) {
		log.Printf("[TCP] RoundSupportSkill 拒绝 supportType=%d errCode=%d", supportType, errCode)
		writeTCPPacket(conn, state, pkt.MsgID, tcpMarshalRoundSupportSkillRsp(errCode))
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, tcpMarshalRoundSupportSkillRsp(int32(pb.Err_Success)))
	if bag == nil {
		if immediateBag := state.combatEngine.BuildImmediateSupportRoundBag(); immediateBag != nil {
			markNonTurnSupportPending(state)
			tcpPushSupportStageWithTurn(conn, state, immediateBag, "即时支援入离场", false)
			tcpConsumeBuffWire(state)
			return
		}
		log.Printf("[TCP] RoundSupportSkill 已挂起 supportType=%d（等本回合 MAIN 同包下发 APPEND）", supportType)
		return
	}
	// 火力支援占用本次行动：与 6017 出招同义，标记本回合已结算，
	// 避免玩家在 6022 里开关自动时被服务端再代打一次。
	// 6018 通道（t250 勘误）：真机没有 6028 回调，支援 stage 只能走 RoundSkillPush。
	tcpPushSupportStage(conn, state, bag, "火力支援")
}

func (s *TCPServer) handleRoundEnd(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	reReq := &pb.RoundEnd{}
	if len(pkt.BodyBytes) > 0 {
		if err := proto.Unmarshal(pkt.BodyBytes, reReq); err != nil {
			log.Printf("[TCP] Failed to unmarshal RoundEnd: %v", err)
			if b, e := proto.Marshal(&pb.RoundEnd_S2C{ErrorCode: proto.Int32(int32(pb.Err_ParamError))}); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			return
		}
	}
	bUID, bID, bSID := tcpBattleLogCtx(state)
	log.Printf("[TCP] RoundEnd uid=%d battleId=%d sid=%s round=%d", bUID, bID, bSID, reReq.GetRound())

	if state.serverType == 5 && s.combat != nil && s.combat.RTA != nil && s.combat.RTA.IsInLiveBattle(state.uid) {
		s.registerRTAConn(state.uid, conn, state)
		ack := &pb.RoundEnd_S2C{ErrorCode: proto.Int32(int32(pb.Err_Success))}
		if ackBytes, err := proto.Marshal(ack); err == nil {
			writeTCPPacket(conn, state, pkt.MsgID, ackBytes)
		}
		s.combat.RTA.LiveHandleRoundEnd(state.uid, reReq.GetRound())
		return
	}
	if state.serverType == 5 {
		log.Printf("[TCP] RTA RoundEnd (6019) silently dropped (no active live battle): uid=%d round=%d", state.uid, reReq.GetRound())
		return
	}

	// 1. Reply RoundEnd_S2C (6019)
	// t19-a：ACK 必须**最先**写出——客户端 RealRoundEnd 用 WaitForServer('end')
	// 等这一包，重发超时也靠它收尾。终局重放与「同一次行动的重复 6019」
	// 去重都排在 ACK 之后，绝不能因为去重把 ACK 吞掉。
	resp := &pb.RoundEnd_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
	}
	respBytes, err := proto.Marshal(resp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal RoundEnd_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, respBytes)

	// 幂等防重与终局重传（CombatMainController.lua:1676-1692 / WaitForServer:39-56）：
	// 客户端在收到 6020(hasResult=true) 后会进入 WaitForServer('result') 等待权威 6021。
	// 若首包 6021 丢失或客户端未及时消费，客户端最多会重发 3 次 6019 等待 6021。
	// 服务端收到重复 6019 时必须：
	//  1. 回执 ACK 并重传 6020 (HasResult=true) 与 6021 (BattleEnd_S2C_Push)；
	//  2. 严禁重复推进波次（AdvanceWave）、记胜场（RecordSectionBattleWin）、发奖励或重置状态。
	if state.battleEnded {
		log.Printf("[TCP] RoundEnd idempotent replay: battle already ended for uid=%d (re-pushing 6020/6021)", state.uid)
		rePush := &pb.RoundEnd_S2C_Push{
			Round:     proto.Int32(reReq.GetRound()),
			HasResult: proto.Bool(true),
		}
		if b, err := proto.Marshal(rePush); err == nil {
			writeTCPPacket(conn, state, int32(pb.Cmd_RoundEndPush), b)
		}
		if state.lastBattleEndPush != nil {
			if b, err := proto.Marshal(state.lastBattleEndPush); err == nil {
				writeTCPPacket(conn, state, int32(pb.Cmd_BattleEndPush), b)
			}
		}
		return
	}

	// t19-a：同一次行动的 6019 重发在这里被拦下。排位理由：
	//   * ACK 已先写出（客户端 WaitForServer('end') 等的是它，重发也靠它收尾）；
	//   * battleEnded 重放分支在上面，既有 t3_defeat_closure / autobattle 依赖
	//     「重发恰好重推 1 个 6020/6021」，不能被去重吃掉；
	//   * 结算 tick（CD/buff 时长）在下面，重复 6019 绝不能二次推进。
	// 去重键不能用 reReq.Round：RoundEnd 请求体只有 round 一个字段
	// （server/pb/ChatAndBattle.pb.go 的 RoundEnd），重发与「下一个行动」在
	// wire 上同形，换波后 round 还会回到 1。因此用「6015 清零、6019 置位」
	// 的行动级标记：6015 之后到首次 6019 之前是未结算态，之后再来的 6019
	// 都是同一次行动的重复上报。
	if state.combatEngine != nil && state.roundEndSettled {
		log.Printf("[TCP] RoundEnd duplicate for settled action: battleId=%d round=%d (settled round=%d) — no tick/no weary/no advance",
			state.combatEngine.BattleID, reReq.GetRound(), state.roundEndSettledRound)
		rePush := &pb.RoundEnd_S2C_Push{
			Round:     proto.Int32(reReq.GetRound()),
			HasResult: proto.Bool(false),
		}
		if b, err := proto.Marshal(rePush); err == nil {
			writeTCPPacket(conn, state, int32(pb.Cmd_RoundEndPush), b)
		}
		return
	}

	if state.combatEngine != nil && consumeNonTurnSupportPending(state) {
		state.roundEndSettled = true
		state.roundEndSettledRound = reReq.GetRound()
		setResumeTurnSameActor(state, true)
		state.combatEngine.NextRound()
		endPush := &pb.RoundEnd_S2C_Push{
			Round:     proto.Int32(reReq.GetRound()),
			HasResult: proto.Bool(false),
		}
		if endBytes, err := proto.Marshal(endPush); err == nil {
			writeTCPPacket(conn, state, int32(pb.Cmd_RoundEndPush), endBytes)
		}
		return
	}

	if state.combatEngine != nil {
		// t13：角色自身行动回合结算（自身技能冷却与 buff 持续时间仅在自身行动时推进）。
		// t19-b：没有有效 CurrentActor 时**不再降级到全局 tick**（t15 finding A）。
		// 旧行为会对全体扣 CD/时长，等于一次行动结算了 N 个人的回合；而 6019
		// 到达时 CurrentActor 为 nil 只可能是异常/重放，绝不能借机推进全局状态。
		actor := state.combatEngine.CurrentActor
		if actor != nil {
			// t5：稳定Key按BattleID/Wave/Round/turnID/actor确定性派生；同一次重放派生值相同，
			// 下一行动Round/actor变化即新Key。入口保存首次Key供幂等证据。
			var settled combat.SkillFWLiveRoundEnd
			state.combatEngine.SkillFWWithLive(func(rt *combat.SkillFWLiveRuntime) {
				// The next 6015 resets this identity; a duplicate 6019 retains it.
				if state.skillFWSettlementKey == "" {
					state.skillFWSettlementKey = rt.RoundEndKeyLocked(actor)
				}
				settled = rt.RunActorRoundEndLocked(state.skillFWSettlementKey, actor)
			})
			if len(settled.Wires) > 0 {
				log.Printf("[COMBAT] buff 回合结算 battleId=%d actor=%s pos=%d: %d 条（DOT/HOT）", state.combatEngine.BattleID, actor.Name, actor.Position, len(settled.Wires))
			}
			if len(settled.Expired) > 0 {
				log.Printf("[COMBAT] buff 到期 battleId=%d actor=%s pos=%d: %v", state.combatEngine.BattleID, actor.Name, actor.Position, settled.Expired)
			}
		} else {
			log.Printf("[COMBAT] RoundEnd 无有效 CurrentActor battleId=%d round=%d — 跳过冷却/结算/buff 推进（no-op）",
				state.combatEngine.BattleID, reReq.GetRound())
		}
		// t19-c：义肢排异（weary）**不在这里推进**。它的单位是整巡
		// （场上每个存活单位各行动一次），唯一的真实推进点是
		// combat.AdvanceTimeline 的整巡边界（engine.go，锁内直调
		// advanceWearyLocked）。6019 只代表「一个单位的一次行动结束」，
		// 在 4v4 下把整巡换算成行动会把触发速度放大 5~8 倍——这正是
		// t29 记录的「触发过快」根因。t21 的「推进结果随下一次 6016
		// currentroundactor.weary 下发」「触发回合挂 50503000 永久
		// Duration=0、-50% 由 t20 Effective* 生效」不变。
		state.roundEndSettled = true
		state.roundEndSettledRound = reReq.GetRound()
	}

	// Support energy, stance/guard clock and floating upkeep belong to the
	// single RunActorRoundEndLocked settlement above.

	// 2. Check if wave/battle completed
	if state.combatEngine != nil && state.combatEngine.IsAllEnemiesDead() {
		log.Printf("[TCP] All enemies defeated for battle %d!", state.combatEngine.BattleID)
		bId := state.combatEngine.BattleID
		isBoss := (bId == 23000201)

		// 1. MUST Push RoundEnd_S2C_Push (6020) with HasResult=true first to unblock client's serverWait='end'
		roundEndPush := &pb.RoundEnd_S2C_Push{
			Round:     proto.Int32(reReq.GetRound()),
			HasResult: proto.Bool(true),
		}
		rePushBytes, err := proto.Marshal(roundEndPush)
		if err != nil {
			log.Printf("[TCP] Failed to marshal RoundEnd_S2C_Push(hasResult=true): %v", err)
			s.sendTCPError(conn, state, 9998)
			return
		}
		writeTCPPacket(conn, state, int32(pb.Cmd_RoundEndPush), rePushBytes)

		// GVG 两队接力：一队打完敌方一队后，不结束战斗，切换至我方二队 vs 敌方二队并推第二包 6014。
		if state.battleType == battleTypeGuildGvg && s.tryGvgAdvanceWave2(conn, state, true) {
			return
		}

		// ★同一 battleId 内的下一波（多波战斗）：先推进波次并再推一包 6014，
		// 不收口、不记胜利、不换 battleId。
		//
		// 【为什么需要这条分支】
		// BattleData_Xls 里有 118 场战斗的 enemyWave 长度 > 1（第九章 23081101
		// 是 10 波）。旧实现 InitWave 只取 enemyWave[0]、e.Wave 除 LoadBattle
		// 赋 1 外从不自增，于是这些战斗打完第一波就被当成"全歼"，直接走下面的
		// 6021 收口 —— 第 2 波以后的敌人永远不会下发。
		//
		// 【为什么对客户端只需再推 6014】
		// MapStateControl.ToBattle（client_dump/lua/Logic/Map/MapStateControl.lua:32）
		// 分两路：
		//   * m_CreateCombat 为空（还没进战斗界面）→ ForceAllEnemyDie(只清敌方)
		//     → StartWaveDeadDelay → return（由延迟回调再 BattleBorn）；
		//   * m_CreateCombat 非空（已在战斗界面）→ MapRoleControl.BattleBorn
		//     原地按 changeSide.wave 重建敌人。
		// 两路都用 SetWaveCnt(wave) 刷新 UI。所以「同一 battleId 的下一波」与
		// 「同一 section 的下一场战斗」在客户端是同一套处理，差别只是
		// 6014 里的 battleId 换不换、changeSide.wave 是几。
		//
		// 【顺序为什么必须在 RecordSectionBattleWin 之前】
		// 非末波不是"这场战斗赢了"，若提前记账，2003 的 premature-win 守卫
		// 会看到 LastWonBattle == FinalBattleForSection 而误放行结算。
		if state.battleType != battleTypeGuildGvg && state.battleType != battleTypeArena && state.combatEngine != nil && state.combatEngine.AdvanceWave() {
			state.combatEngine.RefreshSkillListPb()
			push := state.combatEngine.BuildBattleStartPush()
			pushBytes, marshalErr := proto.Marshal(push)
			if marshalErr != nil {
				log.Printf("[TCP] marshal wave %d BattleStartPush error: %v",
					state.combatEngine.GetWave(), marshalErr)
				s.sendTCPError(conn, state, 9998)
				return
			}
			writeTCPPacket(conn, state, int32(pb.Cmd_BattleStartPush), pushBytes)
			log.Printf("[TCP] battle %d wave %d/%d cleared -> next wave %d (section=%d; 6014 pushed, NO BattleEnd)",
				bId, state.combatEngine.GetWave()-1, state.combatEngine.GetWaveCount(),
				state.combatEngine.GetWave(), state.sectionID)
			return
		}

		// 记录本场胜利，供 2003/320005 权威判胜守卫校验「链是否打满」。
		// C-P0-1：猫球（battleType=19）只允许记录 CatballproblemData 的 battleId（如 23999996），
		// 禁止把同号暗区战斗（28810001..28810003）写入 lastWonBattle 账本污染暗区进度。
		if state.battleType == battleTypeGuildBossSimulate {
			// GP-9：公会 Boss 模拟作战不写入胜场账本，避免污染正式讨伐或主线记录。
		} else if state.battleType == battleTypeCatball {
			if cb, ok := config.GetConfigManager().GetCatballProblem(state.sectionID); ok && cb != nil && cb.BattleID == bId {
				s.store.RecordSectionBattleWin(state.uid, state.sectionID, bId)
			} else {
				log.Printf("[TCP] Catball battle %d mismatch for section %d: skip RecordSectionBattleWin to avoid DarkArea ledger pollution", bId, state.sectionID)
			}
		} else {
			s.store.RecordSectionBattleWin(state.uid, state.sectionID, bId)
		}

		// ★同一关卡里的下一场战斗：不发 6021 BattleEnd，改为推第二次 6014。
		//
		// 1-1（section 16100101）的两场战斗是两个不同 battleId
		// （23010101 "1章1关1波" + 23010102 "1章1关2波"，各自 enemyWave 长度 1）。
		// 客户端切波机制完全靠服务端再推一包 6014：
		//   MapStateControl.ToBattle（work/device_now/MapStateControl.lua:265）
		//     if not m_CreateCombat then            -- 已经在战斗界面里
		//         ForceAllDie(false, enemysidechange) -- 只清敌方，不清己方
		//         StartWaveDeadDelay(_msg)           -- -> BattleBorn(新 battleId)
		//         return                             -- 不走 BattleBorn 主路径
		//   StartNextCombat -> CombatMainController.NextWave(_msg.round)
		//     -> OnOtherWaveReady -> 客户端自己发 6015 RoundStart
		// 若服务端在第一场清场后什么都不推（旧行为：只打一条 "waiting for map
		// event chain" 日志），客户端会一直停在战斗界面，超时后发空 body 的
		// 2003 结算包并拿到 isWin=false，走 OpenLosePanel —— 即实机
		// 「第一战打完弹战斗失败」（截图 work/shots/b40.png）。
		//
		// 序章（16000000）**不适用**：它的 battleId 由坐标兜底决定
		// （prologueBattleIDForXY，currentEventID 恒为 0），实机链路已验收通过，
		// 保持原有 6021 + 地图事件推进路径，避免回归。
		// t24：代理作战（MOH）期间不跨地图事件连推 6014。
		//
		// 16110201 的地图事件是 301/501/701 三个独立战斗点（MapData_Xls.evtGroup
		// + MapeventData 21020101/02/03 各绑一个 battleId）。代理作战由服务端逐场
		// 结算（SettleOnHookRound，一回合=一场），客户端会自己走到下一个事件点；
		// 若这里仍按主线切波连推，客户端地图上的 501/701 事件不会被消费，6021 之后
		// 会重复触发已结算的 23100103（2026-11-09 16:07:17 / 16:07:28 两次 replay），
		// 代理作战永远收不了口。
		// t6：必须按**本张图**判定，不能只按 uid（见 IsMOHSessionActiveForSection 注释）。
		// 会话绑 16110201 而玩家在 16100101 打时，旧写法会把主线的第一场清场当成
		// 挂机轮次：6014 切波被跳过、直接推 6021，下一场永远打不开。
		mohActive := s.store.IsMOHSessionActiveForSection(state.uid, state.sectionID)
		mohManualStop := s.store.MOHManualStopBlocks(state.uid, state.playSessionID)
		if mohActive {
			log.Printf("[MOH] battle %d cleared: skip 6014 chain (proxy mode), settle as one round", bId)
		}
		if mohManualStop && !mohActive {
			log.Printf("[MOH] battle %d cleared after manual stop: keep current battle only, skip next 6014/settle", bId)
		}
		// 普通主线 MapData.evtGroup 中位于不同坐标的战斗是独立地图遭遇。
		// nextBattleAfterClear 只允许「本场事件与下一候选事件同坐标」的真实事件链
		// 继续直推 6014；跨坐标必须在此收口 6021，让客户端回到地图并重新发
		// 6004/6013 开启下一点。
		//
		// 同一 BattleData 内的真实多波次仍由上方 AdvanceWave 处理；代理作战
		// （MOH）仍由客户端驱动寻路并在本处抑制连推（t24/t26）。
		nextID, nextEv, hasNext := nextBattleAfterClear(state, bId)
		if hasNext {
			if cfg := config.GetConfigManager(); cfg != nil && isMapEncounterState(cfg, state) {
				srcEv := state.battleEvent(bId)
				if !sameMapPointForEvents(cfg, state.sectionID, srcEv, nextEv) {
					hasNext = false
				}
			}
		}
		if hasNext && !mohActive && !mohManualStop {
			// 同坐标事件链由服务端续推，客户端不会再发 6004，因此游标必须在
			// 这里推进。没有下一场时保持游标不动，交给后续地图事件/6004 校正。
			if advanced := config.GetConfigManager().NextCombatEventInMap(state.sectionID, nextEv); advanced != 0 {
				state.currentEventID = advanced
			}
			// t6：连推之前先把**这一场**对应的地图事件记为已清（持久化）。
			//
			// 收口分支在下面（"记录本场对应的地图事件为「已清」"）做同一件事，
			// 但连推分支提前 return，会漏掉中间每一场：
			//   ① t3 R1 的出口判据要「本图所有 COMBAT 事件都已清」，漏记会让
			//      1-1 连推打完两场后 6003 仍回 eventType=0（玩家卡在地图上）；
			//   ② 重连 6001 下发的已清事件列表少一条，客户端会重触发已完成的
			//      事件（t15 语义：SaveEventIds）。
			if state.sectionID != prologueSectionID && state.sectionID != 0 {
				if ev := state.battleEvent(bId); ev != 0 {
					s.store.RecordSectionClearedEvent(state.uid, state.sectionID, ev)
				}
			}
			// 记入本会话「已下发场次」：打完第三波时若游标失效，
			// 护栏能拦住「回到已胜波次」，直接收口。
			state.markFought(nextID)
			// t15：记下该场对应的地图事件，供收口持久化 SaveEventIds。
			state.noteBattleEvent(nextID, nextEv)
			if isMapCarryoverEligible(config.GetConfigManager(), state) {
				state.combatEngine.ContinueMapEncounter(nextID)
			} else {
				state.combatEngine.LoadBattle(nextID)
			}
			state.fightingBattleID = nextID
			state.battleEnded = false
			state.lastBattleEndPush = nil
			state.roundEndSettled = false
			state.roundEndSettledRound = 0
			state.actionSkillSettled = false
			state.skillFWCastKey = ""
			state.roundSkillResponse = nil
			state.skillFWSettlementKey = ""
			state.skillFWSupportKey = ""
			state.combatEngine.RefreshSkillListPb()
			push := state.combatEngine.BuildBattleStartPush()
			pushBytes, marshalErr := proto.Marshal(push)
			if marshalErr != nil {
				log.Printf("[TCP] marshal next BattleStartPush error: %v", marshalErr)
			} else {
				writeTCPPacket(conn, state, int32(pb.Cmd_BattleStartPush), pushBytes)
			}
			log.Printf("[TCP] Battle %d cleared -> next battle %d in same session (section=%d event=%d->%d, battleType=%d; 6014 pushed, NO BattleEnd)",
				bId, nextID, state.sectionID, nextEv, state.currentEventID, state.combatEngine.GetBattleType())
			return
		}

		// 收口：本图战斗链已打满（没有下一场，或候选都在本会话打过）。
		// 这里只做观测记录，不影响判胜 —— 重刷同一关同样要给奖励，
		// 所以「此前胜过此战」不能当成失败或被拒的理由。
		if s.store.HasWonBattle(state.uid, state.sectionID, bId) {
			log.Printf("[TCP] section %d battle %d 重复挑战（本关最近一胜即此战）", state.sectionID, bId)
		}

		// ---- 星级判定遥测（t18）：6021 收口前统计我方阵亡数 ----
		//
		// 2003 结算要判 type=2「过关时未损失任意战姬」。阵亡只存在于引擎里
		// （Players[*].IsDead），而引擎状态在结算包之后就被下一次进图覆盖，
		// 所以必须在这里（收口时刻）统计并交给 store。
		//
		// 跨波次累计：AdvanceWave 只重建 Enemies，Players 的 IsDead 保留，
		// 因此这里数到的就是整条战斗链的阵亡总数。
		// RecordBattleDeaths 会置 DeathsRecorded=true，2003 才敢承认「0 阵亡」。
		var gvgMergedDamage []model.BattleDamageRecord
		var gvgWave1Done, gvgWave1Win bool
		if state.battleType == battleTypeGuildGvg {
			gvgMergedDamage, gvgWave1Done, gvgWave1Win = collectAndFinishGvgTelemetry(state, state.combatEngine)
		}
		if state.combatEngine != nil {
			var deaths int32
			for pos, p := range state.combatEngine.Players {
				if p != nil && p.IsDead && !state.battleStartDeadPos[pos] {
					deaths++
				}
			}
			dmgRecords := state.combatEngine.CollectDamageRecords()
			enemyKills := state.combatEngine.TotalEnemyKills()
			bossKills := state.combatEngine.TotalBossKills()
			if state.battleType == battleTypeGuildGvg && gvgMergedDamage != nil {
				dmgRecords = gvgMergedDamage
			}
			// ---- t3（t2 R3）：一次收口只提交"这场"增量，链累计由 storage 累加 ----
			//
			// 为什么不再用 RecordBattleDeaths/EnemyKills/BossKills/DamageRecords
			// （覆盖语义）：同一个关卡会收口多次 —— 连推链在一次收口里打完（引擎
			// 已跨波累计），代理作战/走图/重放则在**同一关的同一条进图战斗链**里
			// 收口多场。若直接覆盖，实机 12:55:42 kills=4 会被 12:55:54 的重放
			// kills=2 盖掉（REPORT.md R3），任务计数随之缩水。
			//
			// 顺序不可反（与 t186 钉住的一致）：storage 侧 BossKills 按 EnemyKills
			// 钳制，本方法内部先累加 EnemyKills 再累加 BossKills。
			//
			// replaySettlement（已结算战斗的合法重放）传 replay=true：一个字节都不
			// 写、也不推进 DamageEpoch —— 权威那一次的遥测必须保留下来给 2003 用。
			if state.battleType == battleTypeGuildBossSimulate {
				s.store.RecordBattleDamageRecords(state.uid, state.sectionID, dmgRecords)
			} else {
				s.store.RecordBattleChainTelemetry(
					state.uid, state.sectionID,
					enemyKills,
					bossKills,
					deaths,
					dmgRecords,
					state.replaySettlement,
				)
			}
		}

		// Batch 6B Wave2 + 两队接力：GVG 最终波收口记录真实 win1/win2，供 HTTP 230030 精确判胜/平/负。
		if state.battleType == battleTypeGuildGvg && !state.replaySettlement && state.combatEngine != nil {
			win1, win2 := true, false
			waveNum := int32(1)
			if gvgWave1Done {
				win1 = gvgWave1Win
				win2 = true
				waveNum = 2
			}
			s.store.RecordGvgBattleResult(state.uid, model.GvgBattleResult{
				Win:           win1 && win2,
				Draw:          win1 != win2,
				TwoWave:       true,
				Win1:          win1,
				Win2:          win2,
				BattleID:      bId,
				Wave:          waveNum,
				Team1Alive:    win1,
				Team2Alive:    win2,
				At:            time.Now().Unix(),
				PlaySessionID: state.playSessionID,
			})
			clearGvgRelaySession(state)
		}

		// t15：记录本场对应的地图事件为「已清」（持久化），并标记本场已结算。
		// 前者供重连 6001 的 SaveEventIds，后者供「已结算战斗合法重放」判定。
		if state.sectionID != prologueSectionID && state.sectionID != 0 {
			if ev := state.battleEvent(bId); ev != 0 {
				s.store.RecordSectionClearedEvent(state.uid, state.sectionID, ev)
			}
		}
		state.markSettled(bId)

		// ---- t211：代理作战（MOH）每轮结算 ----
		//
		// 为什么必须在这里发起：挂机期间客户端整局只发一次 6029、零次 2003
		// （client_dump/lua/Common/Utility.lua:14751-14753 把结算入口换成了
		// SendMsg_OfflineSettleAccounts），所以「打一场 = 结算一场 = 记一笔账」
		// 只能由服务端在战斗链收口时驱动。
		//
		// 位置不可上移：SettleBattle 要读本场击杀/阵亡遥测算星级；
		// 也不可下移到 ClearBuffs 之后：那些遥测随 buff 清空而失效。
		// 未开挂机会话时 SettleOnHookRound 是空操作，普通关零影响。
		mohRoundSettled := false
		battleEndIsWin := true
		if state.replaySettlement {
			// t15：合法重放不重复结算/不发奖（幂等），只下发 6021 让客户端出战斗。
			log.Printf("[TCP] replay settlement battle=%d section=%d: skip MOH settle and rewards (idempotent)",
				bId, state.sectionID)
		} else if mohManualStop {
			log.Printf("[MOH] manual stop: skip post-stop round settlement uid=%d section=%d battle=%d",
				state.uid, state.sectionID, bId)
		} else if state.sectionID != 0 && !isBoss && state.battleType != battleTypeGuildGvg && state.battleType != battleTypeArena && state.battleType != battleTypeGuildBossSimulate {
			// 同图代理打完所有必需战斗再结算一轮：
			// 若本关卡有多场战斗，只有打完终战（FinalBattleForSection）才结算 MOH 轮次；
			// 中途各战只记胜场并下发 6021 回图寻路，不提前结算轮次或扣体力发奖。
			isFinalBattle := true
			finalBattleID := int32(0)
			if final, fok := config.GetConfigManager().FinalBattleForSection(state.sectionID); fok && final > 0 && (state.battleType == 0 || state.battleType == 1 || state.battleType == 2 || state.battleType == 9) {
				// 实打地图事件链（非 2013 扫荡）时，无论该关是否支持跳过券（SkipBattle=1），
				// 均须打完终战 FinalBattleForSection 才结算一轮 MOH，避免 16400216 等多战活动关每场战斗重复结算。
				finalBattleID = final
				isFinalBattle = (bId == final)
			}
			if state.battleType == 3 {
				row, ok := config.GetConfigManager().GetMaterialCopy(state.sectionID)
				isFinalBattle = ok && row != nil && row.BattleID > 0 && bId == row.BattleID
			}
			if !isFinalBattle {
				log.Printf("[MOH] battle %d cleared in section %d, not final battle (final=%d) -> wait for map chain to complete before settling MOH round",
					bId, state.sectionID, finalBattleID)
			} else {
				var trainingBefore *handler.TrainingWatch
				if s.store.IsMOHSessionActiveForSection(state.uid, state.sectionID) && s.isLoginInfoServedForState(state, state.uid) {
					trainingBefore = s.experienceHandler.WatchTraining(state.uid, handler.TrainingPVE|handler.TrainingRoster|handler.TrainingEquip)
				}
				result, settleErr := s.store.SettleOnHookRound(state.uid, state.sectionID, true, state.combatEngine.SupportIDs())
				if settleErr != nil {
					log.Printf("[MOH] settle round failed uid=%d section=%d: %v", state.uid, state.sectionID, settleErr)
					battleEndIsWin = false
				} else if result != nil && result.Stopped != "" {
					mohRoundSettled = true
					log.Printf("[MOH] session sealed by %s uid=%d rounds=%d recorded=%v (section=%d)",
						result.Stopped, state.uid, result.Rounds, result.Recorded, state.sectionID)
					// t226：服务端单方面收线，必须先告知客户端（6030 → EndOnHook），
					// 否则它会多开一轮并以「挂机中」状态崩在胜利动画里（见 pushOfflineBattleEnd）。
					// "manual" 不发：那是客户端自己点停止触发的，它本地已经收过线。
					if result.Stopped != "manual" {
						pushOfflineBattleEnd(conn, state, state.uid, result.Stopped)
					}
					// 若本轮因零体力/不足体力/超时/次数已满未被记账结算（!result.Recorded），
					// 不得误推 6021(isWin=true)：按 CDN v106066 MapStateControl.lua:711-718 +
					// Utility.lua:14769-14771，6030 先设 ServerOfflineBattleEnd=true，随后
					// 6021(isWin=false) 解除 serverWait='result' 并直接走 6029 结算终战战报。
					if !result.Recorded {
						battleEndIsWin = false
					}
				}
				// t228：本轮结算会涨指挥官经验（可能升级），必须把 levelInfo 推回客户端，
				// 否则代理结算面板右侧读的还是登录缓存（Lv.44 ▶ 42）。
				if settleErr == nil && result != nil && result.Recorded {
					mohRoundSettled = true
					s.pushPlayerLevelExp(conn, state, state.uid)
					// t235 + MOH 战姬经验/好感实时同步：补齐出战编队 10011.ArmorGirls 与 4017 ArmorGirlHeartPush，
					// 顺序在 6021 之前、与 levelInfo 同批。
					s.pushOnHookRoundDelta(conn, state, state.uid, result.Grant, result.AgExp, result.Heart)
					s.pushOnHookRoundHeart(conn, state, state.uid, result.AgExp, result.Support, result.Heart)
					s.pushTrainingProgress(conn, state, state.uid, trainingBefore)
				}
			}
		}

		// 3. Then Push BattleEnd_S2C_Push (6021) with valid squad to unblock client's serverWait='result'
		// t20：战斗结束清空所有 buff（属性修正层随之失效，避免带进下一场）。
		// 须在 ClearBuffs 之前导出 6021 真实战后 Squad/Energy 与同图非终战续战快照，
		// 以便准确保留永久排异状态 50503000 及真实 HP/CP/CD/阵亡/支援能量。
		if state.battleType == battleTypeRogue && state.combatEngine != nil {
			recordRogueBattleEndOutcome(s.store, state.uid, state.sectionID, bId, true, state.combatEngine)
		}
		clearWorldBossRelayTeams(state)
		endSquad := state.squadForBattleEnd(bId)
		endEnergy := state.supportEnergyForBattleEnd()
		cfg := config.GetConfigManager()
		if !state.replaySettlement && !mohRoundSettled && isMapCarryoverEligible(cfg, state) && !isFinalMapEncounterBattle(cfg, state, bId) {
			if snap := combat.ExportSquadCarryover(state.combatEngine, state.sectionID, state.playSessionID); snap != nil && snap.HasAliveUnit() {
				state.mapCarryover = snap
				endSquad = combat.ApplyCarryoverToBattleSquad(endSquad, snap)
				snap.ApplyMapEnergy(endEnergy)
				if s.store != nil {
					s.store.SaveBattleSessionMapCarryover(state.uid, state.playSessionID, combatCarryoverToModel(snap))
				}
			} else {
				s.clearPersistentMapCarryover(state)
			}
		} else {
			s.clearPersistentMapCarryover(state)
		}
		state.combatEngine.ClearBuffs()
		endPush := &pb.BattleEnd_S2C_Push{
			IsWin:    proto.Bool(battleEndIsWin),
			BattleId: proto.Int32(bId),
			Squad:    endSquad,
			Power:    proto.Int32(0),
			Energy:   endEnergy,
		}
		endBytes, err := proto.Marshal(endPush)
		if err != nil {
			log.Printf("[TCP] Failed to marshal BattleEnd_S2C_Push: %v", err)
			s.sendTCPError(conn, state, 9998)
			return
		}
		writeTCPPacket(conn, state, int32(pb.Cmd_BattleEndPush), endBytes)
		state.lastBattleEndPush = endPush
		state.battleEnded = true
		// t15：重放标记用完即清；门闩保持关闭——下一次没有新 6001 的 6013
		// 仍会被拒（除非又是同一场已结算战斗的合法重放）。
		state.replayBattleID = 0
		state.replaySettlement = false

		if isBoss {
			if state.token != "" {
				s.store.CompleteTempSession(state.token)
			}
			// Delayed ForceEnd must not block the per-connection read loop
			// (heartbeats/pipelined packets would stall for the whole sleep).
			// Bind the timer to both server shutdown and this session's cancellation
			// channel so disconnect or same-conn 5001 relogin cancels it immediately
			// without blocking s.wg.Wait() or leaking 6024 into a closed/new session.
			token := state.token
			sessionDone := state.sessionDoneChan()
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer func() {
					if r := recover(); r != nil {
						log.Printf("[TCP] ForceEnd goroutine panicked (token=%s): %v", token, r)
					}
				}()
				timer := time.NewTimer(prologueForceEndDelay)
				defer timer.Stop()
				select {
				case <-s.quit:
					return
				case <-sessionDone:
					return
				case <-timer.C:
				}
				select {
				case <-s.quit:
					return
				case <-sessionDone:
					return
				default:
				}
				fePush := &pb.ForceEnd_S2C_Push{}
				feBytes, err := proto.Marshal(fePush)
				if err != nil {
					log.Printf("[TCP] Failed to marshal ForceEnd_S2C_Push (token=%s): %v", token, err)
					return
				}
				// 原版客户端 AG_Net.CodeFactory.Decode（libil2cpp.so 0xB4A448: cmp w0, #0x8; b.gt）
				// 以 LastBytes.Count > 8 为拆包循环条件；6024 ForceEnd_S2C_Push 为 0 字节空消息（总长恰为 8B），
				// 单独发送会被卡在客户端缓冲区直到下一次 15s 心跳回包。
				// 在同一次 TCP Write 中紧跟一包战斗服心跳 HeartBeat_S2C(type=2)（DataManager.lua:3301-3313
				// 仅 type==1 校时/刷功能，type==2 为零副作用空操作），将收包缓冲撑到 > 8B 立即解出 6024 并清空缓冲。
				flushHB := &pb.HeartBeat_S2C{
					Time:     proto.Int32(int32(time.Now().Unix())),
					TimeZone: proto.Int32(handler.ServerTimeZoneHours),
					Type:     proto.Int32(2),
				}
				hbBytes, err := proto.Marshal(flushHB)
				if err != nil {
					log.Printf("[TCP] Failed to marshal ForceEnd flush HeartBeat_S2C (token=%s): %v", token, err)
					return
				}
				if !state.isSessionActive(sessionDone) {
					return
				}
				if _, err := writeTCPPacketsIfSessionActive(
					conn, state, sessionDone,
					tcpFrame{msgID: int32(pb.Cmd_ForceEndPush), body: feBytes},
					tcpFrame{msgID: int32(pb.Cmd_HeartBeat), body: hbBytes},
				); err != nil {
					if errors.Is(err, errSessionCancelled) {
						return
					}
					log.Printf("[TCP] ForceEnd write failed (token=%s): %v", token, err)
					return
				}
				log.Printf("[TCP] Prologue boss defeated, ForceEnd+HeartBeatFlush pushed, temp session completed (token=%s)", token)
			}()
		} else {
			log.Printf("[TCP] First battle cleared (battleId=%d), waiting for map event chain to second battle; NOT sending ForceEnd", bId)
			// t10: 序章特有——首战（23000101）清场后，客户端留在地图上推进剧情并传送至第二战（Boss 23000201），
			// 期间不重新发送 6001 EnterSection。在此显式放行门闩，确保第二战 6013 BattleStart 不会被 5017 误拒。
			if state.sectionID == prologueSectionID {
				state.enteredSection = true
			}
			if bId == 23000101 && (state.sectionID == 0 || state.sectionID == prologueSectionID) {
				state.prologueFirstBattleCleared = true
			}
		}
	} else if state.combatEngine != nil && state.combatEngine.IsAllPlayersDead() {
		if s.tryWorldBossRelayOnPlayerDefeat(conn, state, reReq) {
			return
		}
		if state.battleType == battleTypeGuildGvg && gvgHasWave2Pending(state) {
			roundEndPush := &pb.RoundEnd_S2C_Push{
				Round:     proto.Int32(reReq.GetRound()),
				HasResult: proto.Bool(true),
			}
			if rePushBytes, err := proto.Marshal(roundEndPush); err == nil {
				writeTCPPacket(conn, state, int32(pb.Cmd_RoundEndPush), rePushBytes)
			}
			if s.tryGvgAdvanceWave2(conn, state, false) {
				return
			}
		}
		bId := state.combatEngine.BattleID
		log.Printf("[TCP] All players defeated for battle %d -> closing with 6021 isWin=false", bId)
		// 6020 HasResult=true：客户端 ReciveRoundEnd 会把 hasResult 当「等权威 6021」
		// 而不是「isWin」（CombatMainController.lua:1681-1687），必须照发。
		roundEndPush := &pb.RoundEnd_S2C_Push{
			Round:     proto.Int32(reReq.GetRound()),
			HasResult: proto.Bool(true),
		}
		rePushBytes, err := proto.Marshal(roundEndPush)
		if err != nil {
			log.Printf("[TCP] RoundEndPush marshal failed: %v", err)
		} else {
			if _, err := writeTCPPacket(conn, state, int32(pb.Cmd_RoundEndPush), rePushBytes); err != nil {
				log.Printf("[TCP] RoundEndPush write failed: %v", err)
			}
		}

		// 败北收口：不 AdvanceWave、不 RecordSectionBattleWin、不走
		// nextBattleAfterClear、不记 Deaths/EnemyKills（那些都是胜利侧遥测）。
		//
		// t211：代理作战的败北轮次只记账（isWin=false），不结算、不扣体力
		// （用户 m00850 裁决：败北不扣体力）。「失败后自动再次挑战」由客户端
		// 按 3002 自行重开，服务端只需把这一次失败计进 history。
		isBoss := (bId == 23000201) // 与胜利分支 :383 同口径（isBoss 那边是局部变量）
		// Batch 6B Wave2：GVG 败北也记录本场结果（win=false + 两队存活快照），
		// 供 230030 结算 4009 占位/扣据点血量，绝不沿用上一场胜利。
		//
		// Batch 6B Wave1 round1：公会 Boss（battleType=12）败北同样要写入伤害
		// 遥测。20007 的扣血/常规奖励/任务推进全部依赖
		// ConsumeBattleDamageRecords 读到本场真实伤害；漏写会让「未单场击破而团灭」
		// 的多轮磨血闭环整段失效（Boss 不掉血、不发奖、demageInfo 为空）。
		if (state.battleType == battleTypeGuildGvg || state.battleType == battleTypeGuildBoss || state.battleType == battleTypeGuildBossSimulate || state.battleType == battleTypeArena || state.battleType == battleTypeCatball) &&
			!state.replaySettlement && state.combatEngine != nil {
			// 败北分支不走胜利侧遥测（不记 kills/deaths），但 20007/230030 需要
			// damageInfo/enemyDamageInfo，所以只补伤害明细（GVG 合并 Wave1 pos1..4 + Wave2 pos5..8）。
			if state.battleType == battleTypeGuildGvg {
				mergedDamage, wave1Done, wave1Win := collectAndFinishGvgTelemetry(state, state.combatEngine)
				s.store.RecordBattleDamageRecords(state.uid, state.sectionID, mergedDamage)
				win1, win2 := false, false
				waveNum := int32(1)
				if wave1Done {
					win1 = wave1Win
					win2 = false
					waveNum = 2
				}
				s.store.RecordGvgBattleResult(state.uid, model.GvgBattleResult{
					Win:           false,
					Draw:          win1 != win2,
					TwoWave:       true,
					Win1:          win1,
					Win2:          win2,
					BattleID:      bId,
					Wave:          waveNum,
					Team1Alive:    win1,
					Team2Alive:    false,
					At:            time.Now().Unix(),
					PlaySessionID: state.playSessionID,
				})
				clearGvgRelaySession(state)
			} else {
				s.store.RecordBattleDamageRecords(state.uid, state.sectionID, state.combatEngine.CollectDamageRecords())
			}
		}
		if s.store.MOHManualStopBlocks(state.uid, state.playSessionID) {
			log.Printf("[MOH] manual stop: skip post-stop defeat accounting uid=%d section=%d",
				state.uid, state.sectionID)
		} else if state.sectionID != 0 && !isBoss &&
			state.battleType != battleTypeGuildGvg && state.battleType != battleTypeGuildBoss &&
			state.battleType != battleTypeGuildBossSimulate && state.battleType != battleTypeArena &&
			state.battleType != battleTypeCatball && state.battleType != battleTypeRogue {
			result, settleErr := s.store.SettleOnHookRound(state.uid, state.sectionID, false, state.combatEngine.SupportIDs())
			if settleErr != nil {
				log.Printf("[MOH] record defeat failed uid=%d section=%d: %v", state.uid, state.sectionID, settleErr)
			} else if result != nil && result.Stopped != "" {
				log.Printf("[MOH] session sealed by %s uid=%d rounds=%d (section=%d)", result.Stopped, state.uid, result.Rounds, state.sectionID)
				// t226：服务端单方面收线，必须先告知客户端（6030 → EndOnHook），
				// 否则它会多开一轮并以「挂机中」状态崩在胜利动画里（见 pushOfflineBattleEnd）。
				// "manual" 不发：那是客户端自己点停止触发的，它本地已经收过线。
				if result.Stopped != "manual" {
					pushOfflineBattleEnd(conn, state, state.uid, result.Stopped)
				}
			}
		}
		if state.battleType == battleTypeRogue && state.combatEngine != nil {
			recordRogueBattleEndOutcome(s.store, state.uid, state.sectionID, bId, false, state.combatEngine)
		}
		endSquad := state.squadForBattleEnd(bId)
		endEnergy := state.supportEnergyForBattleEnd()
		s.clearPersistentMapCarryover(state)
		state.combatEngine.ClearBuffs()
		endPush := &pb.BattleEnd_S2C_Push{
			IsWin:    proto.Bool(false),
			BattleId: proto.Int32(bId),
			Squad:    endSquad,
			Power:    proto.Int32(0),
			Energy:   endEnergy,
		}
		endBytes, err := proto.Marshal(endPush)
		if err != nil {
			log.Printf("[TCP] BattleEndPush marshal failed: %v", err)
		} else {
			if _, err := writeTCPPacket(conn, state, int32(pb.Cmd_BattleEndPush), endBytes); err != nil {
				log.Printf("[TCP] BattleEndPush write failed: %v", err)
			}
		}
		state.lastBattleEndPush = endPush
		state.battleEnded = true
		return
	} else {
		// Push RoundEnd_S2C_Push (6020)
		if state.combatEngine != nil {
			state.combatEngine.NextRound()
		}
		endPush := &pb.RoundEnd_S2C_Push{
			Round:     proto.Int32(reReq.GetRound()),
			HasResult: proto.Bool(false),
		}
		endBytes, err := proto.Marshal(endPush)
		if err != nil {
			log.Printf("[TCP] Failed to marshal RoundEnd_S2C_Push(hasResult=false): %v", err)
			s.sendTCPError(conn, state, 9998)
			return
		}
		writeTCPPacket(conn, state, int32(pb.Cmd_RoundEndPush), endBytes)
	}
}

// ---- GVG 两队接力会话管理（连接级，与 WorldBoss wbRelayByConn 同模式）----

type gvgRelaySession struct {
	team1PlayerSnap *combat.SquadInput
	team2PlayerSnap *combat.SquadInput
	team1Squad      *pb.BattleSquad
	team2Squad      *pb.BattleSquad
	team2EnemySnap  *combat.SquadInput
	seedBase        string
	battleID        int32
	rejectionOn     bool
	wave            int32
	wave1Done       bool
	wave1Win        bool
	wave1Damage     []model.BattleDamageRecord
	wave1EnemyKills int32
	wave1BossKills  int32
	wave1Deaths     int32
}

var (
	gvgRelayMu     sync.Mutex
	gvgRelayByConn = make(map[*tcpConnState]*gvgRelaySession)
)

func setGvgRelaySession(state *tcpConnState, sess *gvgRelaySession) {
	if state == nil {
		return
	}
	gvgRelayMu.Lock()
	defer gvgRelayMu.Unlock()
	if sess == nil {
		delete(gvgRelayByConn, state)
		return
	}
	gvgRelayByConn[state] = sess
}

func getGvgRelaySession(state *tcpConnState) *gvgRelaySession {
	if state == nil {
		return nil
	}
	gvgRelayMu.Lock()
	defer gvgRelayMu.Unlock()
	return gvgRelayByConn[state]
}

func clearGvgRelaySession(state *tcpConnState) {
	setGvgRelaySession(state, nil)
}

func (sess *gvgRelaySession) hasWave2() bool {
	return sess != nil &&
		sess.team2PlayerSnap != nil && len(sess.team2PlayerSnap.Units) > 0 &&
		sess.team2EnemySnap != nil && len(sess.team2EnemySnap.Units) > 0
}

func gvgHasWave2Pending(state *tcpConnState) bool {
	sess := getGvgRelaySession(state)
	return sess != nil && sess.wave == 1 && sess.hasWave2()
}

// adjustGvgBattleStartPush 为 GVG 的 6014 同步写入己方/敌方双方 ChangeSide（wave=1 或 2）。
// 客户端 MapDataControl.GetEnemySide 在 EnumBattle.GuildGvg 下返回 pairs(m_ChangeSide) 首项，
// MapStateControl.GetSide 依赖双侧同时出现以将 playersidechange 与 enemysidechange 均置 true。
func adjustGvgBattleStartPush(state *tcpConnState, push *pb.BattleStart_S2C_Push, wave int32) {
	if state == nil || push == nil || state.battleType != battleTypeGuildGvg {
		return
	}
	if wave < 1 {
		wave = 1
	}
	playerSide := string(combat.SidePlayerFor(state.uid))
	push.ChangeSide = []*pb.ChangeSide{
		{Side: proto.String(playerSide), Wave: proto.Int32(wave)},
		{Side: proto.String(string(combat.SideEnemy)), Wave: proto.Int32(wave)},
	}
}

// tryGvgAdvanceWave2 在 GVG 第 1 队战斗分出胜负后，将连接无缝切换至第 2 队（Team2 vs Set2）
// 并推送第 2 包 6014 BattleStart_S2C_Push（ChangeSide wave=2）。
func (s *TCPServer) tryGvgAdvanceWave2(conn net.Conn, state *tcpConnState, wave1Win bool) bool {
	if state == nil || state.battleType != battleTypeGuildGvg || state.combatEngine == nil {
		return false
	}
	gvgRelayMu.Lock()
	sess := gvgRelayByConn[state]
	if sess == nil || sess.wave != 1 || !sess.hasWave2() {
		gvgRelayMu.Unlock()
		return false
	}
	sess.wave1Done = true
	sess.wave1Win = wave1Win
	sess.wave1Damage = append([]model.BattleDamageRecord(nil), state.combatEngine.CollectDamageRecords()...)
	sess.wave1EnemyKills = state.combatEngine.TotalEnemyKills()
	sess.wave1BossKills = state.combatEngine.TotalBossKills()
	var d int32
	for _, p := range state.combatEngine.Players {
		if p != nil && p.IsDead {
			d++
		}
	}
	sess.wave1Deaths = d
	sess.wave = 2
	bId := sess.battleID
	if bId == 0 {
		bId = state.combatEngine.BattleID
	}
	seedBase := sess.seedBase
	if seedBase == "" {
		seedBase = state.nextRunSeedSession()
	}
	team2PlayerSnap := sess.team2PlayerSnap
	team2EnemySnap := sess.team2EnemySnap
	team2Squad := sess.team2Squad
	rejectionOn := sess.rejectionOn
	gvgRelayMu.Unlock()

	wave2Engine := combat.NewRTACombatEngine(seedBase+"|w2", bId, state.uid, team2PlayerSnap, team2EnemySnap)
	wave2Engine.Wave = 2
	wave2Engine.SetBattleType(battleTypeGuildGvg)
	wave2Engine.SetRejectionEnabled(rejectionOn)
	wave2Engine.ConfigureSupport(nil, 0, 0, 0, false)
	wave2Engine.RefreshSkillListPb()

	state.combatEngine = wave2Engine
	state.squadSnap = team2PlayerSnap
	if team2Squad != nil {
		state.squadPb = team2Squad
	}
	state.battleEnded = false
	state.lastBattleEndPush = nil
	state.roundEndSettled = false
	state.roundEndSettledRound = 0
	state.actionSkillSettled = false
	state.skillFWCastKey = ""
	clearNonTurnSupportState(state)
	state.roundSkillResponse = nil
	state.skillFWSettlementKey = ""
	state.skillFWSupportKey = ""
	s.registerCombatEngine(state.uid, wave2Engine)

	push := wave2Engine.BuildBattleStartPush()
	adjustGvgBattleStartPush(state, push, 2)
	pushBytes, marshalErr := proto.Marshal(push)
	if marshalErr != nil {
		log.Printf("[TCP] GVG wave 2 BattleStartPush marshal error uid=%d: %v", state.uid, marshalErr)
		s.sendTCPError(conn, state, 9998)
		return true
	}
	writeTCPPacket(conn, state, int32(pb.Cmd_BattleStartPush), pushBytes)
	log.Printf("[TCP] GVG battle %d wave 1 finished (win1=%v) -> wave 2 started (6014 pushed, NO BattleEnd)",
		bId, wave1Win)
	return true
}

// collectAndFinishGvgTelemetry 合并 GVG 两波伤害遥测（Wave 1 保持 pos 1..4，Wave 2 移至 pos 5..8，
// 精确对齐客户端 GuildPVPDataManager.SetBattleAccountRewards 按 pos<=4/>4 拆两队结算面板）。
func collectAndFinishGvgTelemetry(state *tcpConnState, eng *combat.CombatEngine) (merged []model.BattleDamageRecord, wave1Done bool, wave1Win bool) {
	if eng == nil {
		return nil, false, false
	}
	cur := eng.CollectDamageRecords()
	gvgRelayMu.Lock()
	sess := gvgRelayByConn[state]
	if sess != nil && sess.wave1Done {
		wave1Done = true
		wave1Win = sess.wave1Win
		merged = make([]model.BattleDamageRecord, 0, len(sess.wave1Damage)+len(cur))
		merged = append(merged, sess.wave1Damage...)
		for _, r := range cur {
			if r.Pos >= 1 && r.Pos <= 4 {
				r.Pos += 4
			}
			merged = append(merged, r)
		}
		gvgRelayMu.Unlock()
		return merged, true, wave1Win
	}
	gvgRelayMu.Unlock()
	return cur, false, false
}

func (s *TCPServer) handleAutoBattle(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	autoVal := byte(0)
	if len(pkt.BodyBytes) >= 2 && pkt.BodyBytes[0] == 0x08 {
		autoVal = pkt.BodyBytes[1]
	}
	// P2-6：竞技场（battleType=6）按 SystemconfigData[99900205].data1（默认 0）控制局内是否允许切换自动战斗
	// （UIAutoCombatCtrl.lua:92-99,862-870）；关闭时锁定当前状态、不改写全局自动偏好、不触发代打。
	if state.battleType == battleTypeArena {
		allowToggle := false
		if cfg := config.GetConfigManager(); cfg != nil {
			if sc, ok := cfg.GetSystemConfig(99900205); ok && sc != nil && sc.Data1Int() == 1 {
				allowToggle = true
			}
		}
		if !allowToggle {
			curVal := byte(0)
			if state.autoBattle {
				curVal = 1
			}
			writeTCPPacket(conn, state, pkt.MsgID, []byte{0x08, curVal})
			log.Printf("[TCP] AutoBattle (6022) locked in Arena (99900205==0): uid=%d req=%d keep=%d", state.uid, autoVal, curVal)
			return
		}
	}
	// t61：记下自动战斗开关并同步落库（t32 回包格式保持逐字节不变）。
	// 落库失败（缺玩家记录）时不应用请求值：回显安全关值并记错，不静默记成功。
	// 不新增 errorCode 字段（协议无此表达）；true 仅=记录已更新+快照已排队（2s 防抖，非落盘确认）。
	wantAuto := autoVal != 0
	prevAuto := state.autoBattle
	echoVal := autoVal
	if state.battleType == battleTypeRogue {
		// 远途试炼局内 6022 切换自动战斗须同步写入 RogueState.Auto（与 350019 / 6001 口径一致），
		// 避免污染常规 PVE 全局自动偏好或与客户端 RogueDataManager.GetAuto() 失步。
		if _, err := s.store.WithCombat(state.uid, func(cs *model.CombatState, _ *model.Player) error {
			if cs.Rogue == nil {
				cs.Rogue = &model.RogueState{}
			}
			cs.Rogue.Auto = wantAuto
			return nil
		}); err == nil {
			state.autoBattle = wantAuto
		} else {
			log.Printf("[TCP] AutoBattle (6022) rogue persist failed: uid=%d auto=%d err=%v, echo off", state.uid, autoVal, err)
			state.autoBattle = false
			echoVal = 0
		}
	} else if s.store.SetAutobattlePref(state.uid, wantAuto) {
		state.autoBattle = wantAuto
	} else {
		log.Printf("[TCP] AutoBattle (6022) persist failed: uid=%d auto=%d, echo off", state.uid, autoVal)
		state.autoBattle = false
		echoVal = 0
	}
	respBytes := []byte{0x08, echoVal}
	writeTCPPacket(conn, state, pkt.MsgID, respBytes)
	log.Printf("[TCP] AutoBattle (6022) echoed: auto=%d (autoBattle=%v)", echoVal, state.autoBattle)
	// t2：中途开自动补代打 —— 6015 已推 6016、客户端已按热更补丁拦截 6017 的窗口里，
	// 若等下一个 6015 才代打，本回合两端死等（间歇性战斗卡死）。上升沿（关→开）且本行动
	// 未结算、轮到我方存活单位、战斗未终局时，按 6015 同口径立即补一次代打；
	// 已结算（手动 6017 刚打过）/敌方回合/终局不补，避免重复结算同一行动。
	if !prevAuto && state.autoBattle && state.combatEngine != nil && !state.battleEnded && !state.actionSkillSettled &&
		!s.store.MOHManualStopBlocks(state.uid, state.playSessionID) {
		if actor := state.combatEngine.CurrentActor; actor != nil && actor.Side != combat.SideEnemy && !actor.IsDead && !state.combatEngine.IsActorStunned(actor.ID) {
			tcpRunPlayerAutoTurn(s.store, conn, state, actor)
		}
	}
}

func (s *TCPServer) handleSetAutoConfBoss(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	// 客户端 UIAutoCombatCtrl 在战斗内调整「集火偏好 / 必杀限制」后即发本包，
	// 走 Battle 长连接（WriteBattleBuffer → SendAutoAim），不经 HTTP 网关。
	// 服务端此前只有 handler.HandleSetAutoConfBoss 而无分发 case，三个包在
	// tcp_server.go 的 default 分支被丢弃并回 9998 ErrorMsg，客户端的
	// bossFilter/bossOnly 永远到不了服务端代打逻辑。
	// 解析失败时回 FAIL 而不是 return：客户端在等这条 Rsp，静默丢弃会挂住 UI。
	acReq, err := pb.UnmarshalSetAutoConfBossReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal SetAutoConfBossC2S: %v", err)
		if b, e := pb.MarshalSetAutoConfBossRsp(int32(pb.ErrorEnum_ErrorEnum_FAIL)); e == nil {
			writeTCPPacket(conn, state, pkt.MsgID, b)
		}
		return
	}
	acRspBytes, err := s.playerHandler.HandleSetAutoConfBoss(state.uid, acReq)
	if err != nil {
		log.Printf("[TCP] HandleSetAutoConfBoss error: %v", err)
		if b, e := pb.MarshalSetAutoConfBossRsp(int32(pb.ErrorEnum_ErrorEnum_FAIL)); e == nil {
			writeTCPPacket(conn, state, pkt.MsgID, b)
		}
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, acRspBytes)
	log.Printf("[TCP] SetAutoConfBoss (6032) handled: uid=%d bossFilter=%d bossOnly=%d",
		state.uid, acReq.AutoConf.BossFilter, acReq.AutoConf.BossOnly)

	// ── 6007 BattleBuyGoods：地图商店购买 ────────────────────────────────
	// 客户端本版无发送点（SocketReqCenter.SendMsg_BattleBuyGoods 无调用方；地图商店
	// 内容走 6001 EnterSection_S2C.info.store 下发），但协议号仍可能因旧包重发打进
	// battle 连接。服务端此前落 default 回 9998，客户端会弹错误框。
	// 口径：本服务端的进图商店恒为空（6001 只发 BattleStore{id:0, goodsList:[]}），
	// 无可购条目 -> 回 FAIL 并原样回显 flag（回包 errorCode/flag 均 required）。
}

func (s *TCPServer) handleBattleBuyGoods(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	bgFlag := int32(0)
	if bgFields, bgErr := pb.ParseFields(pkt.BodyBytes); bgErr == nil {
		bgFlag = bgFields.Int32(4)
		log.Printf("[TCP] BattleBuyGoods (6007): uid=%d storeId=%d position=%d num=%d",
			state.uid, bgFields.Int32(1), bgFields.Int32(2), bgFields.Int32(3))
	} else {
		log.Printf("[TCP] BattleBuyGoods (6007) 解析失败: %v", bgErr)
	}
	bgRsp := appendVarintInt32(nil, 1, int32(pb.ErrorEnum_ErrorEnum_FAIL))
	bgRsp = protowire.AppendTag(bgRsp, 2, protowire.VarintType)
	bgRsp = protowire.AppendVarint(bgRsp, uint64(uint32(bgFlag)))
	writeTCPPacket(conn, state, pkt.MsgID, bgRsp)

	// ── 6009 SwitchEvent：地图分支事件选择 ──────────────────────────────
	// 唯一发送点 UI/UIMap/UIMapSwitchEventCtrl.lua:76（WriteBattleBuffer -> battle 连接）。
	// 客户端回包处理 DataManager.OnSwitchEventCallBack（DataManager.lua:2788）在
	// errorCode==Success 时走 MapDataManager.UpdateRewardBySwitchEventBack(msg) +
	// MapEventControl.TriggerSwitchEvent(msg.eventId)，因此 eventId/flag 必须回显，
	// eventRewards 可为空（本服务端未接分支事件掉落，宁可空表也不伪造奖励）。
	// 校验：eventId 必须在 MapeventData_Xls 里存在，否则回 FAIL（不静默成功）。
}

func (s *TCPServer) handleSwitchEvent(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	swFields, swErr := pb.ParseFields(pkt.BodyBytes)
	if swErr != nil {
		log.Printf("[TCP] SwitchEvent (6009) 解析失败: %v", swErr)
		s.sendTCPError(conn, state, 9998)
		return
	}
	swEventID := swFields.Int32(1)
	swFlag := swFields.Int32(2)
	swRsp := appendVarintInt32(nil, 1, int32(pb.Err_Success))
	if _, ok := config.GetConfigManager().GetMapEvent(swEventID); !ok {
		log.Printf("[TCP] SwitchEvent (6009): uid=%d eventId=%d 不在 MapeventData", state.uid, swEventID)
		swRsp = appendVarintInt32(nil, 1, int32(pb.ErrorEnum_ErrorEnum_FAIL))
	} else {
		// flag(3) 与 eventId(4) 都是 required，成功分支必须两个都回。
		swRsp = protowire.AppendTag(swRsp, 3, protowire.VarintType)
		swRsp = protowire.AppendVarint(swRsp, uint64(uint32(swFlag)))
		swRsp = protowire.AppendTag(swRsp, 4, protowire.VarintType)
		swRsp = protowire.AppendVarint(swRsp, uint64(uint32(swEventID)))
		log.Printf("[TCP] SwitchEvent (6009): uid=%d eventId=%d flag=%d 已确认", state.uid, swEventID, swFlag)
	}
	writeTCPPacket(conn, state, pkt.MsgID, swRsp)

	// ── 6025 AutoTarget：自动战斗选敌标记 ────────────────────────────────
	// 发送点 Logic/Combat/CombatMainController.lua:1948（battle 连接）。协议无 errorCode，
	// 回包即 AutoTarget_S2C{side,pos}，客户端 DataManager.AutoTarget_S2CCallBack
	// （DataManager.lua:2909）直接 CombatDataManager.SetAutoTarget(msg)——即「服务端确认」。
	// 服务端必须记下这份目标：自动回合由服务端代打（tcpRunPlayerAutoTurn），
	// 后续代打若要按玩家选敌出手就读这两个字段，而不是丢包后自己猜。
}

func (s *TCPServer) handleAutoTarget(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	atFields, atErr := pb.ParseFields(pkt.BodyBytes)
	if atErr != nil {
		log.Printf("[TCP] AutoTarget (6025) 解析失败: %v", atErr)
		s.sendTCPError(conn, state, 9998)
		return
	}
	state.autoTargetSide = atFields.String(1)
	state.autoTargetPos = atFields.Int32(2)
	var atRsp []byte
	atRsp = protowire.AppendTag(atRsp, 1, protowire.BytesType)
	atRsp = protowire.AppendString(atRsp, state.autoTargetSide)
	atRsp = protowire.AppendTag(atRsp, 2, protowire.VarintType)
	atRsp = protowire.AppendVarint(atRsp, uint64(uint32(state.autoTargetPos)))
	writeTCPPacket(conn, state, pkt.MsgID, atRsp)
	log.Printf("[TCP] AutoTarget (6025): uid=%d side=%q pos=%d", state.uid, state.autoTargetSide, state.autoTargetPos)

	// ── 6026 EdoTensei：战败复活（「穢土転生」） ─────────────────────────
	// 客户端 OnReviveCallBack（DataManager.lua:2982）解析 EdoTensei_S2C 后立刻
	// DataManager.HandleEnterSection(ChangeEnterSectionMsgFunction(msg))，因此 info 必填。
	// 本服务端不消耗复活道具（客户端本版无 SendMsg_EdoTensei 调用方，属防御性接线），
	// 只负责把 6001 下发的 info 快照 +1 次复活并置 inBattle=true 送回。
}

func (s *TCPServer) handleEdoTensei(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	etFields, etErr := pb.ParseFields(pkt.BodyBytes)
	if etErr != nil {
		log.Printf("[TCP] EdoTensei (6026) 解析失败: %v", etErr)
		s.sendTCPError(conn, state, 9998)
		return
	}
	wantRevive := etFields.Bool(1)
	if !wantRevive || state.lastSectionInfo == nil {
		log.Printf("[TCP] EdoTensei (6026): uid=%d revive=%v 无进图快照，回 FAIL", state.uid, wantRevive)
		etRsp := appendVarintInt32(nil, 1, int32(pb.ErrorEnum_ErrorEnum_FAIL))
		writeTCPPacket(conn, state, pkt.MsgID, etRsp)
		return
	}
	// proto.Clone 而非结构体浅拷贝：pb.BattleSectionInfo 内嵌 protoimpl.MessageState
	// （含 sync.Mutex），按值复制会触发 vet copylocks，也共享内部并发状态。
	info := proto.Clone(state.lastSectionInfo).(*pb.BattleSectionInfo)
	info.ReviveTimes = proto.Int32(info.GetReviveTimes() + 1)
	info.InBattle = proto.Bool(true)
	etRsp := appendVarintInt32(nil, 1, int32(pb.Err_Success))
	if infoBytes, mErr := proto.Marshal(info); mErr == nil {
		s.clearPersistentMapCarryover(state)
		etRsp = protowire.AppendTag(etRsp, 2, protowire.BytesType)
		etRsp = protowire.AppendBytes(etRsp, infoBytes)
		log.Printf("[TCP] EdoTensei (6026): uid=%d reviveTimes=%d", state.uid, info.GetReviveTimes())
	} else {
		etRsp = appendVarintInt32(nil, 1, int32(pb.ErrorEnum_ErrorEnum_FAIL))
		log.Printf("[TCP] EdoTensei (6026) info 序列化失败: %v", mErr)
	}
	writeTCPPacket(conn, state, pkt.MsgID, etRsp)

	// ── 10034 RecordGuideStep：新手引导打点 ─────────────────────────────
	// 正常路径是 WriteChatSaveBuffer（SocketReqCenter.lua:410-436）包进 9100 SyncPacket，
	// 由 9100 的 inner-command 循环落地（见本文件 SyncLogPacket case）。但 ServerReqSave
	// 重发/旧包可能直接以 10034 到达 battle 连接，这里给直发路径补上同样的落地 + ACK。
}

// buildArenaEnemySquadInput 构造演习（bType=6）6013 敌方队伍快照（combat.SideEnemy）：
//  1. targetID > 0 且为本服真实玩家：读取其 PVP.DefendSet（最多 4 位，含真实装备/套装/专武/超级猫球/军衔光环）；
//     若目标尚未保存防守编队则回退其默认编队；
//  2. targetID < 0（客户端标准机器人/训练 NPC 线号 -robotID）或目标非真实玩家：
//     按 ArenarobotData -> BattleData -> EnemywaveData -> ArenamaderobotData 真值链构造真实 AG 敌方队伍。
func buildArenaEnemySquadInput(store *storage.Store, attackerUID, targetID int32, rejectionOn bool) *combat.SquadInput {
	if targetID == 0 {
		return nil
	}
	if store != nil && targetID > 0 && targetID != attackerUID {
		if store.HasPlayer(targetID) {
			if snap := buildArenaPlayerDefenderSquad(store, targetID, rejectionOn); snap != nil && len(snap.Units) > 0 {
				return snap
			}
		}
	}
	robotID := targetID
	if robotID < 0 {
		robotID = -robotID
	}
	return buildArenaRobotEnemySquad(robotID, rejectionOn)
}

// adjustArenaBattleStartPush 为演习（bType=6）6014 BattleStart_S2C_Push 填入真实攻守指挥官名与等级
// （客户端 UICombatCtrl.lua:670-681 直接展示 BattlePlayerInfo.name 与 level）。
func adjustArenaBattleStartPush(store *storage.Store, state *tcpConnState, push *pb.BattleStart_S2C_Push) {
	if state == nil || push == nil || state.battleType != battleTypeArena || len(push.Info) == 0 {
		return
	}
	playerSide := string(combat.SidePlayerFor(state.uid))
	enemySide := string(combat.SideEnemy)

	var atkName string
	var atkLevel int32
	if store != nil && state.uid > 0 {
		if p, ok := store.GetPlayer(state.uid); ok && p != nil {
			atkName = p.Name
			atkLevel = p.Level
		}
	}

	var oppName string
	var oppLevel int32
	if store != nil && state.sectionID > 0 && state.sectionID != state.uid && store.HasPlayer(state.sectionID) {
		if dp, ok := store.GetPlayer(state.sectionID); ok && dp != nil {
			oppName = dp.Name
			oppLevel = dp.Level
		}
	} else if state.sectionID != 0 {
		absID := state.sectionID
		if absID < 0 {
			absID = -absID
		}
		if cfg := config.GetConfigManager(); cfg != nil {
			if r, ok := cfg.ArenaRobotByID(absID); ok && r != nil {
				oppName = r.Name
				oppLevel = r.ArenaLevel
			}
		}
	}

	for _, bi := range push.Info {
		if bi == nil {
			continue
		}
		switch bi.GetSide() {
		case playerSide:
			if atkName != "" {
				bi.Name = proto.String(atkName)
			}
			if atkLevel > 0 {
				bi.Level = proto.Int32(atkLevel)
			}
		case enemySide:
			if oppName != "" {
				bi.Name = proto.String(oppName)
			}
			if oppLevel > 0 {
				bi.Level = proto.Int32(oppLevel)
			}
		}
	}
}

func buildArenaPlayerDefenderSquad(store *storage.Store, defenderUID int32, rejectionOn bool) *combat.SquadInput {
	snap, _ := buildArenaPlayerDefenderSquadWithPB(store, defenderUID, rejectionOn)
	return snap
}

func rewriteBattleSquadSide(sq *pb.BattleSquad, side combat.UnitSide) {
	if sq == nil {
		return
	}
	sideStr := string(side)
	for _, bag := range sq.GetArmorGirls() {
		if bag == nil || bag.GetAg() == nil {
			continue
		}
		bag.Ag.Side = proto.String(sideStr)
		for _, sk := range bag.Ag.GetSkilllist() {
			if sk != nil {
				sk.Side = proto.String(sideStr)
			}
		}
		// MapDataManager.lua:582 (InitCombatTeamInfo) 无条件读取 _agData.showbufflist.bufflist；
		// buildCatballSquadFromSpecs 产出 nil Showbufflist，而 BuildSquadSnapshotWithSquad 产出 side="player"，
		// 此处统一补齐/改写为目标阵营，避免 6001 预加载真实防守方时客户端 nil 解引用。
		if bag.Ag.Showbufflist == nil {
			bag.Ag.Showbufflist = combat.EmptyBuffStateBag(side, bag.Ag.GetPos())
		} else {
			bag.Ag.Showbufflist.Side = proto.String(sideStr)
		}
	}
}

func buildArenaPlayerDefenderSquadWithPB(store *storage.Store, defenderUID int32, rejectionOn bool) (*combat.SquadInput, *pb.BattleSquad) {
	if store == nil || defenderUID <= 0 {
		return nil, nil
	}
	cfg := config.GetConfigManager()
	cs, _ := store.CombatSnapshot(defenderUID)
	var defendSlots []*model.PVPFormationSlot
	if cs != nil && cs.PVP != nil && len(cs.PVP.DefendSet) > 0 {
		defendSlots = append([]*model.PVPFormationSlot(nil), cs.PVP.DefendSet...)
		sort.SliceStable(defendSlots, func(i, j int) bool { return defendSlots[i].Position < defendSlots[j].Position })
	}
	if len(defendSlots) == 0 {
		snap, pbSq := game.BuildSquadSnapshotWithSquad(store.SnapshotSquadDataSource(), defenderUID, 0, 0, rejectionOn)
		if snap != nil && len(snap.Units) > 0 {
			snap.Side = combat.SideEnemy
			rewriteBattleSquadSide(pbSq, combat.SideEnemy)
			return snap, pbSq
		}
		return nil, nil
	}

	agByGUID := make(map[int32]*model.ArmorGirl)
	for _, ag := range store.SnapshotPlayerArmorGirls(defenderUID) {
		if ag != nil {
			agByGUID[ag.GUID] = ag
		}
	}
	playerEquips := store.SnapshotPlayerEquips(defenderUID)
	eqByID := make(map[int32]*model.PlayerEquip, len(playerEquips))
	for _, eq := range playerEquips {
		if eq != nil {
			eqByID[eq.ID] = eq
		}
	}

	specs := make([]*storage.CatBallBattleUnitSpec, 0, 4)
	usedPos := make(map[int32]bool, 4)
	usedGUID := make(map[int32]bool, 4)
	agMeta := make(map[int32]*model.ArmorGirl, 4)
	for _, slot := range defendSlots {
		if slot == nil || slot.Position < 1 || slot.Position > 4 || slot.ArmorGirlID <= 0 {
			continue
		}
		if usedPos[slot.Position] || usedGUID[slot.ArmorGirlID] {
			continue
		}
		ag := agByGUID[slot.ArmorGirlID]
		if ag == nil {
			continue
		}
		usedPos[slot.Position] = true
		usedGUID[slot.ArmorGirlID] = true

		wornIDs := store.WornEquipIDs(defenderUID, ag.GUID)
		var scb *model.SuperCatBall
		if ag.SuperCatBallId != 0 {
			scb, _ = store.GetPlayerSuperCatBall(defenderUID, ag.SuperCatBallId)
		}
		var weaponW *model.ArmorGirlWeapon
		if w, ok := store.GetArmorGirlWeapon(defenderUID, ag.GUID); ok && w != nil {
			weaponW = w
		}
		deps := game.AttrDeps{
			WornEquipIDs:    wornIDs,
			PlayerEquips:    playerEquips,
			SuperCatBall:    scb,
			ExclusiveWeapon: game.WeaponPanelBonus(ag.TableID, weaponW),
			InPVP:           1,
		}
		info := game.BuildArmorGirlInfo(ag, deps)
		if info == nil || info.GetTableId() <= 0 || info.GetLastAttrs() == nil {
			continue
		}
		var suitIDs []int32
		for _, eid := range wornIDs {
			pe := eqByID[eid]
			if pe == nil {
				continue
			}
			// 与 game.equipSuitIDOf 对齐：优先使用装备实例的 SuitID；仅在实例未落盘 SuitID 时回退配表首个套装。
			// EquiplistData_Xls.suitId 是掉落候选池（多套候选），绝不能遍历激活全部候选套装。
			sid := pe.SuitID
			if sid <= 0 && cfg != nil {
				if eqCfg, ok := cfg.GetEquip(pe.TableID); ok && eqCfg != nil && len(eqCfg.SuitID) > 0 {
					sid = eqCfg.SuitID[0]
				}
			}
			if sid > 0 {
				suitIDs = append(suitIDs, sid)
			}
		}
		specs = append(specs, &storage.CatBallBattleUnitSpec{
			Position:  slot.Position,
			AgInfo:    info,
			SuitBuffs: combat.CalcActiveSuitBuffs(suitIDs),
			Weapon:    weaponW,
			CatBall:   scb,
		})
		agMeta[slot.Position] = ag
		if len(specs) >= 4 {
			break
		}
	}
	if len(specs) == 0 {
		snap, pbSq := game.BuildSquadSnapshotWithSquad(store.SnapshotSquadDataSource(), defenderUID, 0, 0, rejectionOn)
		if snap != nil && len(snap.Units) > 0 {
			snap.Side = combat.SideEnemy
			rewriteBattleSquadSide(pbSq, combat.SideEnemy)
			return snap, pbSq
		}
		return nil, nil
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Position < specs[j].Position })
	snap, pbSq := buildCatballSquadFromSpecs(defenderUID, combat.SideEnemy, specs, rejectionOn)
	if snap != nil {
		snap.Side = combat.SideEnemy
		for i, u := range snap.Units {
			if u == nil || i >= len(specs) {
				continue
			}
			if ag := agMeta[specs[i].Position]; ag != nil {
				u.Rank = ag.Rank
				u.RankAura = append(game.RankAuraSpecs(ag.TableID, ag.Rank), game.AwakeAuraSpecs(ag.TableID, ag.AwakeLevel)...)
				if ag.FavorTime != 0 {
					u.OathRippleIDs = game.FavorRemouldActiveTableIDs(ag.FavorRemouldAttrs)
				}
			}
		}
	}
	rewriteBattleSquadSide(pbSq, combat.SideEnemy)
	return snap, pbSq
}

func buildArenaRobotEnemySquad(robotID int32, rejectionOn bool) *combat.SquadInput {
	cfg := config.GetConfigManager()
	if cfg == nil || robotID <= 0 {
		return nil
	}
	robot, ok := cfg.ArenaRobotByID(robotID)
	if !ok || robot == nil {
		return nil
	}
	battleID := robot.BattleID
	if battleID <= 0 {
		battleID = robot.ID
	}
	battleCfg, ok := cfg.GetBattle(battleID)
	if !ok || battleCfg == nil || len(battleCfg.EnemyWave) == 0 {
		return nil
	}
	waveCfg, ok := cfg.GetEnemyWave(battleCfg.EnemyWave[0])
	if !ok || waveCfg == nil || len(waveCfg.EnemyWaveInfo) == 0 {
		return nil
	}
	specs := make([]*storage.CatBallBattleUnitSpec, 0, 4)
	madeMeta := make(map[int32]*config.ArenaMadeRobotConfig, 4)
	for idx, madeID := range waveCfg.EnemyWaveInfo {
		if madeID <= 0 {
			continue
		}
		pos := int32(idx + 1)
		made, ok := cfg.ArenaMadeRobot(madeID)
		if !ok || made == nil || made.ArmorGirlID <= 0 {
			continue
		}
		agCfg, hasAG := cfg.GetArmorGirl(made.ArmorGirlID)
		if !hasAG || agCfg == nil || agCfg.ShowAG == 0 {
			continue
		}
		level := made.AgLevel
		if level <= 0 {
			level = 1
		}
		star := made.AgStar
		if star <= 0 {
			star = 1
		}
		var skills []*model.ArmorGirlSkill
		for i, skID := range agCfg.SkillInfo {
			if skID <= 0 {
				continue
			}
			skLv := int32(1)
			if i < len(made.SkillLevel) && made.SkillLevel[i] > 0 {
				skLv = made.SkillLevel[i]
			}
			skills = append(skills, &model.ArmorGirlSkill{ID: skID, Level: skLv})
		}
		ag := &model.ArmorGirl{
			GUID:       80000000 + robotID*10 + pos,
			TableID:    made.ArmorGirlID,
			Level:      level,
			Star:       star,
			AwakeLevel: made.AgAwake,
			Rank:       made.AgRank,
			Skills:     skills,
		}
		info := game.BuildArmorGirlInfo(ag, game.AttrDeps{})
		if info == nil || info.GetTableId() <= 0 || info.GetLastAttrs() == nil {
			continue
		}
		specs = append(specs, &storage.CatBallBattleUnitSpec{
			Position: pos,
			AgInfo:   info,
		})
		madeMeta[pos] = made
		if len(specs) >= 4 {
			break
		}
	}
	if len(specs) == 0 {
		return nil
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Position < specs[j].Position })
	snap, _ := buildCatballSquadFromSpecs(0, combat.SideEnemy, specs, rejectionOn)
	if snap != nil {
		snap.Side = combat.SideEnemy
		for i, u := range snap.Units {
			if u == nil || i >= len(specs) {
				continue
			}
			if made := madeMeta[specs[i].Position]; made != nil {
				u.Rank = made.AgRank
				u.RankAura = append(game.RankAuraSpecs(made.ArmorGirlID, made.AgRank), game.AwakeAuraSpecs(made.ArmorGirlID, made.AgAwake)...)
			}
		}
	}
	return snap
}

// applyGuildBossPursuitHPOnBattleStart 在正式公会 Boss（battleType=12）开战时（6014 构造前），
// 若当前指挥官对该难度存在未过期的追击进度（0 < RemainHP < 1000），按千分比缩放 Boss 开场血量，
// 确保战斗中血量与 20000/20007 追击残血一致；非追击态、模拟作战（13）或无公会夹具均为无副作用空操作。
func applyGuildBossPursuitHPOnBattleStart(store *storage.Store, uid, sectionID int32, engine *combat.CombatEngine) {
	if store == nil || engine == nil || uid <= 0 || sectionID <= 0 {
		return
	}
	now := time.Now().Unix()
	var remainMilli int64
	store.GuildRead(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil || g.Boss == nil {
			return
		}
		var e *model.GuildBossEntry
		if prog := g.Boss.PlayerProgress[uid]; prog != nil && prog.Bosses != nil {
			e = prog.Bosses[sectionID]
		} else if !g.Boss.LegacyMigrated && g.Boss.Bosses != nil {
			e = g.Boss.Bosses[sectionID]
		}
		if e == nil || !e.PursuitActive {
			return
		}
		if e.PursuitExpireAt > 0 && now >= e.PursuitExpireAt {
			return
		}
		if e.RemainHP > 0 && e.RemainHP < 1000 {
			remainMilli = e.RemainHP
		}
	})
	if remainMilli <= 0 || remainMilli >= 1000 {
		return
	}
	for _, em := range engine.Enemies {
		if em == nil || em.MaxHP <= 0 {
			continue
		}
		scaled := int32(int64(em.MaxHP) * remainMilli / 1000)
		if scaled < 1 {
			scaled = 1
		}
		if scaled > em.MaxHP {
			scaled = em.MaxHP
		}
		em.HP = scaled
	}
}
