package network

import (
	"encoding/binary"
	"fmt"
	"log"
	"net"
	"strings"

	"google.golang.org/protobuf/proto"

	"server/combat"
	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// 本文件由 tcp_server.go 机械切分而来（零语义变更），承载战斗运行时辅助（回合驱动/支援单位/buff 线格式/剧情推送）。

// pushEmptyRoundSkill 向客户端下发空 6018 RoundSkill_S2C_Push、消费 buff wire 并置位 actionSkillSettled。
// 眩晕跳过、AI 无可用技能或 ExecuteSkill 返回 nil 时必须统一调用，否则客户端会一直死等 6018 导致战斗永久卡死。
func pushEmptyRoundSkill(conn net.Conn, state *tcpConnState) {
	if state == nil || state.combatEngine == nil {
		return
	}
	push := state.combatEngine.BuildEmptyRoundSkillPush()
	pushBytes, err := proto.Marshal(push)
	if err != nil {
		log.Printf("[TCP] marshal empty RoundSkillPush error: %v", err)
		return
	}
	writeTCPPacket(conn, state, int32(pb.Cmd_RoundSkillPush), pushBytes)
	tcpConsumeBuffWire(state)
	state.actionSkillSettled = true
}

// tcpRunEnemyTurn 敌人 AI 行动：结算并下发 6018，随后检查半血剧情触发
func tcpRunEnemyTurn(conn net.Conn, state *tcpConnState) {
	tcpRunEnemyTurnWithStore(nil, conn, state)
}

// tcpRunEnemyTurnWithStore 敌人 AI 行动；演习真人镜像防守方优先消费防守编队已选 1007 自动技能方案。
func tcpRunEnemyTurnWithStore(store *storage.Store, conn net.Conn, state *tcpConnState) {
	if state == nil || state.combatEngine == nil {
		return
	}
	actor := state.combatEngine.CurrentActor
	if actor != nil && state.combatEngine.IsActorStunned(actor.ID) {
		log.Printf("[B6] Enemy %s(id=%d) is stunned, skipping turn", actor.Name, actor.ID)
		pushEmptyRoundSkill(conn, state)
		return
	}
	var defendSlots []combat.SkillPlanSlot
	if store != nil && actor != nil && state.battleType == battleTypeArena &&
		state.sectionID > 0 && state.sectionID != state.uid && store.HasPlayer(state.sectionID) {
		prefer := store.SelectedPVPDefendAutoSkillPlanIDs(state.sectionID)
		form := combat.CombatFormChange(actor)
		defendSlots = store.GetAutoSkillPlanSlotsSelectedForForm(state.sectionID, actor.ID, prefer[actor.ID], form)
	}
	res := state.combatEngine.EnemyActWithPlan(defendSlots)
	if res == nil {
		log.Printf("[TCP] EnemyAct returned nil -> push empty 6018 to avoid hang")
		pushEmptyRoundSkill(conn, state)
		return
	}
	state.combatEngine.RefreshSkillListPb()
	push := state.combatEngine.BuildRoundSkillPush()
	pushBytes, err := proto.Marshal(push)
	if err != nil {
		log.Printf("[TCP] Failed to marshal EnemyAct RoundSkillPush: %v", err)
		writeTCPPacket(conn, state, int32(pb.Cmd_Error), marshalErrorMsgS2C(9998))
		return
	}
	writeTCPPacket(conn, state, int32(pb.Cmd_RoundSkillPush), pushBytes)
	tcpConsumeBuffWire(state)
	state.actionSkillSettled = true
	log.Printf("[TCP] Enemy acted: hits=%d dead=%d defendPlan=%v", len(res.TargetHits), len(res.DeadUnits), len(defendSlots) > 0)
	tcpPushStoryIfPending(conn, state)
}

// tcpTryAutoSupport 按玩家存档的支援偏好尝试自动释放一次支援（t250）。
//
// 客户端同源逻辑：CombatMainController.lua:2186-2235 AutoExecuteSkill 支援分支 ——
// supportType 1/2/3 → 动作码 11/21/31；supportEnergy 0=不使用、2=满能量才放、
// 1（及其它）=达标(check)即放。这里复用同一套阈值。
//
// 【已知偏差】老存档 supportType>0 但 supportEnergy==0（从未在自动战斗面板设置过）
// 时客户端判定「不使用支援」；服务端按「达标即放」处理并打日志，否则这类存档
// 永远零支援演出。该偏差登记在 t250 文档，实机校准后可按客户端口径收紧。
//
// 返回 true 表示本回合已被支援占用（火力支援占行动回合），调用方不得再代打。
func (s *TCPServer) tcpTryAutoSupport(conn net.Conn, state *tcpConnState) bool {
	if state == nil || state.combatEngine == nil {
		return false
	}
	if s.store.MOHManualStopBlocks(state.uid, state.playSessionID) {
		return false
	}
	eng := state.combatEngine
	enabled, pt, maxPt, check := eng.SupportPolicy()
	if !enabled {
		return false
	}
	supType, supEnergy := s.store.GetSupportPrefs(state.uid)
	if supType <= 0 {
		return false
	}
	// 浮空在场：不重复入场（客户端此时按钮语义是「召回」，自动逻辑不代为召回）。
	if eng.SupportReady() == combat.SupportReadyRecall {
		return false
	}
	threshold := check
	switch supEnergy {
	case 0:
		log.Printf("[TCP] 支援偏好 energy=0 但 type=%d（老存档未设置能量档）→ 按达标即放处理", supType)
	case 2:
		threshold = maxPt
	}
	if check <= 0 || pt < threshold {
		return false
	}
	action := int32(0)
	switch supType {
	case 1:
		action = combat.SupportActionFirepower
	case 2:
		action = combat.SupportActionFloating
	case 3:
		action = combat.SupportActionAssist
	default:
		return false
	}
	bag, errCode := eng.BuildSupportPush(action)
	if errCode != int32(pb.Err_Success) {
		log.Printf("[TCP] 自动支援被拒 type=%d action=%d pt=%d/%d err=%d", supType, action, pt, maxPt, errCode)
		return false
	}
	log.Printf("[TCP] 自动支援 type=%d action=%d pt=%d/%d threshold=%d", supType, action, pt, maxPt, threshold)
	if bag == nil {
		// 入场型：已挂起，等本回合玩家自身 MAIN 的 6018 同包追加 APPEND。
		return false
	}
	// 火力支援「占用当前行动回合」⇒ 本回合不再代打。
	// 6018 通道（t250 勘误）：真机没有 6028 回调，支援 stage 只能走 RoundSkillPush。
	return tcpPushSupportStage(conn, state, bag, "自动支援")
}

// tcpRunPlayerAutoTurn 我方自动战斗出手：替客户端选技能与目标，结算并下发 6018（t32）。
//
// 与 tcpRunEnemyTurn 完全同构，唯一差别是「谁出手」：
//   - 技能：combat.ChooseSkillFor 按 AutoOrder -> SkillPos 取可用技能（与敌人 AI 同一套规则）；
//   - 目标：敌方池里按技能 TargetAmount 选前排（-1 = 全体，见 combat.ChooseTargets）。
//
// 客户端在自动模式下不再发 6017（t28 根因档案），因此这里是唯一能推进回合的地方。
// filterSlotsByBossOnly 落实 6032 的 bossOnly 开关（「必杀只对 BOSS」）。
//
// 客户端同源规则（client_dump/lua/Logic/Combat/CombatMainController.lua:2435-2447）：
//
//	if bossOnly == 1 and sIdx == 3 and not hasAliveBoss then bossAllow = false end
//
// hasAliveBoss 的客户端判据是遍历敌方 4 个位置，任一存活且 isBoss 即为真
// （CombatMainController.lua:2347-2356）。服务端对应判据是 CombatFighter.IsBoss
// （types.go:226，engine.go 由 EnemywaveData.bossMark 填充）与 IsDead —— 同一个
// 真源，未引入新的 boss 判定。
//
// 实现上从方案里剔除 skillPos==3 的槽位而不是改 ChooseSkillForWithPlan 的签名：
// 该函数对「不在方案里的槽位一律禁用」已有明确语义（autoplan.go:281），
// 剔除必杀槽正好复用它，且不影响其余调用点与既有单测。
// 剔除后若方案为空，ChooseSkillForWithPlan 会退回 ChooseSkillFor（即默认
// autoOrder 链，必杀仍可能被选中）—— 所以这里必须保留至少一个非必杀槽位：
// 方案本身就是玩家配置，正常都含普攻；保险起见为空时补一个 skillPos=1 槽位。
func filterSlotsByBossOnly(engine *combat.CombatEngine, bossOnly bool, slots []combat.SkillPlanSlot) []combat.SkillPlanSlot {
	if !bossOnly || len(slots) == 0 {
		return slots
	}
	if engineHasAliveBoss(engine) {
		return slots
	}
	out := make([]combat.SkillPlanSlot, 0, len(slots))
	for _, s := range slots {
		if s.SkillPos == 3 {
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		// 玩家方案里只有必杀：退化成普攻，绝不因本开关而放不出任何技能。
		out = append(out, combat.SkillPlanSlot{SkillPos: 1, Index: 1})
	}
	return out
}

// pickAutoSkill 统一自动选招入口：有保存方案走方案（bossOnly 剔除必杀槽），
// 无方案也必须消费 bossOnly（此前这里直接 ChooseSkillFor，整个开关被绕过）。
// 无 Boss 时排除 SkillPos==3；排除后无技能可用时 ChooseSkillForExcluding 会退回普攻。
//
// 条件求值需要敌我两池（2001xxxx/1008xxxx/1011xxxx 等敌方条件），因此这里把
// engine.Players 与 engine.Enemies 一并传给 ChooseSkillForWithPlan。
func pickAutoSkill(actor *combat.CombatFighter, engine *combat.CombatEngine, bossOnly bool, slots []combat.SkillPlanSlot) *combat.CombatSkill {
	var players, enemies map[int32]*combat.CombatFighter
	if engine != nil {
		players = engine.Players
		enemies = engine.Enemies
	}
	if len(slots) > 0 {
		return combat.ChooseSkillForWithPlan(actor, filterSlotsByBossOnly(engine, bossOnly, slots), players, enemies)
	}
	if bossOnly && !engineHasAliveBoss(engine) {
		return combat.ChooseSkillForWithAllies(actor, players, 3)
	}
	return combat.ChooseSkillForWithAllies(actor, players, 0)
}

// engineHasAliveBoss 判断敌方池里是否还有存活 BOSS（客户端 hasAliveBoss 的服务端同源实现）。
func engineHasAliveBoss(e *combat.CombatEngine) bool {
	if e == nil {
		return false
	}
	for _, en := range e.Enemies {
		if en != nil && !en.IsDead && en.IsBoss {
			return true
		}
	}
	return false
}

// resolveAutoTargetPos 为自动战斗的一次出手选定 targetPos 锚点。
//
// 优先次序（2026-11-30 修复：此前 selectAutoPriority 与 6025 集火完全未接线）：
//
//  1. 6025 手动集火（state.autoTargetSide/autoTargetPos）：仅当该点位于本次技能的
//     合法目标池、阵营字符串匹配且仍存活时采用（客户端 CombatMainController.lua:2487-2495
//     同口径：手动集火优先于所有优先级）；
//  2. 技能槽位 selectAutoPriority > 0：combat.ChooseTargetsBySelectPriority 全表策略
//     （血量比例 / Boss / 站位 / 属性克制 / 增减益与状态等）。己方技能（BoxType != 1）
//     同样按该优先级在友方池里选，治疗技能才能优先残血队友；
//  3. 全局 BossFilter（仅 BoxType == 1 且技能优先级为 0 时兜底，保持 t5 既有行为）；
//  4. 默认顺位（位置升序，沿用 combat.ChooseTargets）。
//
// slots 是本次出手实际使用的方案槽位（已按 bossOnly 过滤；由调用方通过
// storage.GetAutoSkillPlanSlotsSelectedForForm 按战姬当前形态解析），用于取该技能的
// Priority —— 变身后 selectAutoPriority 因此与变身后方案完全同源。
// manualSide/manualPos 为空/<=0 表示玩家没有设置集火。
func resolveAutoTargetPos(engine *combat.CombatEngine, uid int32, actor *combat.CombatFighter, sk *combat.CombatSkill, slots []combat.SkillPlanSlot, manualSide string, manualPos int32) (targetPos, bossFilter int32, prio combat.TargetPriority) {
	targetPos = int32(1)
	if engine == nil || actor == nil || sk == nil {
		return targetPos, 0, combat.TargetPriorityNone
	}
	if combat.IsSelfOnlySkill(sk) {
		return actor.Position, bossFilter, prio
	}
	pool := combat.TargetPoolForSkill(sk, actor.Side, actor.Position, engine.Players, engine.Enemies)
	if sk.BoxType == 1 {
		pool = combat.MaskHiddenTargetPool(sk, pool)
	}
	prio = combat.TargetPriorityNone
	selectPrio := combat.SkillPlanTargetPriority(slots, sk.SkillPos)

	// 1. 6025 手动集火：只认落在本次技能合法目标池、阵营一致且存活的点位。
	if manualPos > 0 && manualSide != "" {
		if u, ok := pool[manualPos]; ok && u != nil && !u.IsDead && string(u.Side) == manualSide {
			log.Printf("[TCP] Player auto: manual focus target applied id=%d skill=%d pos=%d side=%q",
				actor.ID, sk.SkillPos, manualPos, manualSide)
			return u.Position, bossFilter, prio
		}
	}

	// 2. 技能槽位 selectAutoPriority（0 = 未配置，保持旧行为）。
	if selectPrio > 0 {
		if picks := combat.ChooseTargetsBySelectPriority(pool, sk.TargetAmount, selectPrio, actor); len(picks) > 0 && picks[0] != nil {
			log.Printf("[TCP] Player auto: selectAutoPriority applied id=%d skill=%d prio=%d target=%d",
				actor.ID, sk.SkillPos, selectPrio, picks[0].Position)
			return picks[0].Position, bossFilter, prio
		}
	}

	picks := combat.ChooseTargets(pool, sk.TargetAmount)
	// 3. 全局 BossFilter 兜底：仅敌方单体技能且技能自身未配置优先级。
	if sk.BoxType == 1 && selectPrio <= 0 {
		bossFilter = storage.GetAutoBattleBossFilter(uid)
		prio = combat.TargetPriorityFromBossFilter(bossFilter)
		if prio != combat.TargetPriorityNone {
			picks = combat.ChooseTargetsByPriority(pool, sk.TargetAmount, prio)
		}
	}
	// 4. 默认顺位。
	if len(picks) > 0 && picks[0] != nil {
		targetPos = picks[0].Position
	} else if sk.BoxType != 1 {
		targetPos = actor.Position
	}
	return targetPos, bossFilter, prio
}

func tcpRunPlayerAutoTurn(store *storage.Store, conn net.Conn, state *tcpConnState, actor *combat.CombatFighter) {
	if state == nil || state.combatEngine == nil || actor == nil {
		return
	}
	if store == nil {
		return
	}
	if store.MOHManualStopBlocks(state.uid, state.playSessionID) {
		log.Printf("[MOH] manual stop: auto turn suppressed uid=%d actor=%d play_session=%s",
			state.uid, actor.ID, state.playSessionID)
		return
	}
	if actor.IsDead || actor.Side == combat.SideEnemy {
		return
	}
	if state.combatEngine.IsActorStunned(actor.ID) {
		log.Printf("[B6] Player auto: actor %s(id=%d) is stunned, skipping turn", actor.Name, actor.ID)
		pushEmptyRoundSkill(conn, state)
		return
	}
	// t5 代打消费已保存方案：有方案按方案选招（1007 生效），无方案走默认 autoOrder 链。
	// 6032 的 bossOnly 必须两条路径都消费：无方案时此前完全绕过，导致开关打开仍放必杀。
	prefer := autoSkillPreferForBattle(store, state.uid, state.battleType, state.squadPb.GetId())
	// 2026-11-30：按战姬当前形态（combat.CombatFormChange：0=基础/1=变身）取方案。
	// 编队 autoSkillIndex 是客户端原始 planID 1..8，storage 内部先映射 4 格按钮再按
	// form 选 x / x+4；变身后（修罗/菲蒂/辛迪）因此能命中 change=1 方案，
	// resolveAutoTargetPos 的 selectAutoPriority 也来自同一套变身后方案。
	form := combat.CombatFormChange(actor)
	slots := storage.GetAutoSkillPlanSlotsSelectedForForm(state.uid, actor.ID, prefer[actor.ID], form)
	bossOnly := storage.GetAutoBattleBossOnly(state.uid) == 1
	sk := pickAutoSkill(actor, state.combatEngine, bossOnly, slots)
	if sk == nil {
		log.Printf("[TCP] Player auto: no usable skill (id=%d pos=%d) -> push empty 6018", actor.ID, actor.Position)
		pushEmptyRoundSkill(conn, state)
		return
	}
	// 目标：敌方池里按技能 TargetAmount（-1 = 全体，>0 = 前排 N 个）取第一个存活单位
	// 作为 targetPos 交给 ExecuteSkill。真正的多目标分摊由引擎的 SelectSkillTargets
	// 按同一个 sk.TargetAmount 完成，这里只需要一个合法的锚点位置。
	// （与 EnemyAct 同源：那里恒传 1，靠 SelectSkillTargets 的 fallback 兜底；
	//   自动战斗改用 ChooseTargets 显式取存活目标，避免 pos1 阵亡后目标漂移。）
	// t5：6032 AutoConf.bossFilter 在这里真正生效（此前只落库、只回显）。
	// 仅单体目标技能（BoxType==1）按优先级选锚点；AoE/全体技能的 targetPos 不参与
	// 目标分摊（客户端 CombatMainController.lua:2548-2550 同样只在单体技能时改 targetPos）。
	// bossFilter 语义：0=不介入（保持既有位置升序），1=优先头目，2=优先傀儡；
	// 头目判据沿用 CombatFighter.IsBoss（EnemywaveData.bossMark），不引入新来源。
	// 6025 手动集火与技能槽位 selectAutoPriority 在 resolveAutoTargetPos 内优先于 bossFilter。
	targetPos, bossFilter, prio := resolveAutoTargetPos(
		state.combatEngine, state.uid, actor, sk, slots, state.autoTargetSide, state.autoTargetPos)
	res := state.combatEngine.ExecuteSkillForActor(actor, sk.SkillPos, targetPos)
	if (res == nil || res.ErrorCode != 0) && sk.SkillPos != 1 {
		if basic := actor.Skills[1]; basic != nil && !basic.IsPassive {
			fbPos, fbFilter, fbPrio := resolveAutoTargetPos(
				state.combatEngine, state.uid, actor, basic, slots, state.autoTargetSide, state.autoTargetPos)
			log.Printf("[TCP] Player auto: skill %d refused (res=%v) -> fallback to basic skill 1 (id=%d target=%d)",
				sk.SkillPos, res, actor.ID, fbPos)
			if fbRes := state.combatEngine.ExecuteSkillForActor(actor, basic.SkillPos, fbPos); fbRes != nil && fbRes.ErrorCode == 0 {
				sk = basic
				targetPos, bossFilter, prio = fbPos, fbFilter, fbPrio
				res = fbRes
			}
		}
	}
	if res == nil || res.ErrorCode != 0 {
		log.Printf("[TCP] Player auto: skill %d produced no usable result (id=%d res=%v) -> push empty 6018", sk.SkillPos, actor.ID, res)
		pushEmptyRoundSkill(conn, state)
		return
	}
	// t252：浮空支援周期攻击随玩家这一包一起下发（同包 APPEND stage）。
	// The live support operation already ran before the first frozen Project.
	push := state.combatEngine.BuildRoundSkillPush()
	pushBytes, err := proto.Marshal(push)
	if err != nil {
		log.Printf("[TCP] Failed to marshal PlayerAuto RoundSkillPush: %v", err)
		writeTCPPacket(conn, state, int32(pb.Cmd_Error), marshalErrorMsgS2C(9998))
		return
	}
	writeTCPPacket(conn, state, int32(pb.Cmd_RoundSkillPush), pushBytes)
	tcpConsumeBuffWire(state)
	state.actionSkillSettled = true
	log.Printf("[TCP] Player auto acted: id=%d skill=%d hits=%d dead=%d targetPos=%d boxType=%d bossFilter=%d prio=%d",
		actor.ID, sk.SkillPos, len(res.TargetHits), len(res.DeadUnits), targetPos, sk.BoxType, bossFilter, prio)
	tcpPushStoryIfPending(conn, state)
}

// tcpConsumeBuffWire 在 buff 相关 push 真正写出之后调用：
//   - 取走 pendingEffects（t28-F2）：否则下一次 push 构造会把同一批特效
//     preparebelist 再注入一遍，客户端每个 buff 会重复播浮字/特效；
//   - 复位 IsNew（t28-F3）：客户端 dec_cab.lua:1134/1147 用 buffisnew=1 门控
//     「新 buff 播特效」，永不清零会让它每回合重播。
//
// 顺序要求：必须在 conn.Write 之后调用（push 构建时读的是当前累积值），
// 且 6016/6018 两条路径都要覆盖（玩家回合与敌人 AI 回合）。
// tcpBuildSupportUnits 组装本场支援位（pos 7=浮空 type2 / 8=火力 type1 / 9=设备 type3，蓝图 §1.7）。
//
// 携带来源（蓝图 §1.4「编队携带哪个由存档/编队协议决定」）：
//   - 优先 Formation.Assist：客户端 FormationDataManager.lua:267~298 把它当助战位，
//     存的就是 SupportagData（或肉鸽变体）的 supportId，不是战姬 GUID；
//   - Assist 为空时**不再兜底**（t7 根因修复，2026-11-08）：旧兜底每类型取
//     open 最小 id 会下发玩家未拥有的支援 id，客户端 HandleEnterSection
//     （work/device_lua_all/DataManager.lua:2629）GetSupportAG 取空后索引
//     favorability 崩 LuaException，战斗无法加载。2003/6014 只允许出现
//     玩家已解锁（playerSupportGirls = 登录 supportGirl 列表）的 id；无则不装。
//
// overviewID 解析不出 skillsumid 的支援位整只丢弃 —— t64 勘误：绝不下发 0，
// 客户端 SetRoundSkillData 用 skillsumid 取表行，缺行会让整段援护演出静默丢失。
func tcpBuildSupportUnits(store *storage.Store, uid, battleType int32) (units []*combat.SupportUnit, initEnergy, gainEnergy, maxEnergy int32, enabled bool) {
	return tcpBuildSupportUnitsForSquad(store, uid, battleType, 0, 0)
}

func tcpBuildSupportUnitsForSquad(store *storage.Store, uid, battleType, preferredSquadID, sectionID int32) (units []*combat.SupportUnit, initEnergy, gainEnergy, maxEnergy int32, enabled bool) {
	// t70-F1：battleType==0 只可能是序章（非序章在 6001 已兜底成 battleTypeMain）。
	// 调用点已按 sectionID 拦住序章，这里再兜一层，防止将来新增调用点绕过门控。
	if battleType == 0 {
		return nil, 0, 0, 0, false
	}
	cfg := config.GetConfigManager()
	if sectionID > 0 && !cfg.GetSectionSupportAvailable(battleType, sectionID) {
		return nil, 0, 0, 0, false
	}
	csCfg, ok := cfg.GetCombatSectionConfig(battleType)
	if !ok || csCfg.SupportAvailable == 0 {
		return nil, 0, 0, 0, false
	}
	initEnergy, gainEnergy, maxEnergy = csCfg.SupportInitialEnergy, csCfg.SupportGainEnergy, csCfg.MaximumEnergy

	// 1. 选支援 AG：Assist 优先。
	//
	// t7 根因（2026-11-08，实机 01:17:36.284）：2003/6014 下发的 energy[].girl 里
	// 出现客户端 m_SupportAGList 没有的 id 时，客户端 HandleEnterSection
	// （work/device_lua_all/DataManager.lua:2629-2631）直接
	// `local sagData = AGDataManager.GetSupportAG(id)` 后索引
	// `sagData.favorability`（无 nil 守卫）⇒ LuaException 打断整段地图加载回调，
	// 战斗无法进入。客户端 m_SupportAGList 只由两个来源填充：
	//   10002 登录 armorGirls.supportGirl（handler/login.go buildSupportGirlPb，
	//   同源于 store.GetPlayerSupportGirls）；
	//   4034 SupportArmorGirl_S2C_Push → AddNewSupportAG（结算解锁追加）。
	// 即它**只有玩家已拥有的支援战姬**，与 playerSupportGirls 库存同集。
	//
	// 旧代码在此之下的「按类型取 open 最小 id 兜底」会把玩家从未解锁的配表行
	// 塞进编队（uid=100005 支援库存为空、Formation.Assist 为空时即触发，日志
	// 「支援位 3 个」= 兜底三只），客户端无从匹配 ⇒ 必崩。原版口径：支援位随
	// 编队携带，没有就不装（6021 的 defaultSupportGirlEnergy 亦恒发空 girl）。
	// 因此兜底策略整体删除：Assist 为空/不可用 ⇒ 不装配支援位（enabled=false），
	// 禁止下发任何玩家未拥有的支援 id。
	isRogue := battleType == 20 || preferredSquadID == 71
	picked := make([]int32, 0, 3)
	owned := map[int32]*model.SupportGirl{}
	if store != nil {
		for _, sg := range store.GetPlayerSupportGirls(uid) {
			if sg != nil && sg.ID > 0 {
				owned[sg.ID] = sg
			}
		}
		var rawAssist []int32
		if isRogue {
			if cs, ok := store.CombatSnapshot(uid); ok && cs != nil && cs.Rogue != nil && cs.Rogue.SupportID > 0 {
				rawAssist = []int32{cs.Rogue.SupportID}
			}
		}
		if len(rawAssist) == 0 {
			formations := store.GetPlayerFormations(uid)
			if preferredSquadID > 0 {
				for _, f := range formations {
					if f != nil && f.SquadID == preferredSquadID {
						rawAssist = f.Assist
						break
					}
				}
			} else {
				for _, f := range formations {
					if f != nil && len(f.Assist) > 0 {
						rawAssist = f.Assist
						break
					}
				}
			}
		}
		for _, rawID := range rawAssist {
			id := rawID
			if isRogue {
				if rCfg, ok := config.GetRogueSupportAGConfig(id); ok && rCfg != nil && rCfg.SupportAgID > 0 {
					id = rCfg.SupportAgID
				}
				if ag, ok := cfg.GetSupportAG(id); !ok || ag == nil {
					continue
				}
			} else {
				// 三重校验：配表行存在且 open、玩家确实已解锁、id 唯一。
				if _, ok := owned[id]; !ok {
					log.Printf("[TCP] 支援位跳过：id=%d 不在玩家支援库存（客户端 m_SupportAGList 无此 id，下发会崩 loading）", id)
					continue
				}
				if ag, ok := cfg.GetSupportAG(id); !ok || ag.Open == 0 {
					continue
				}
			}
			dup := false
			for _, p := range picked {
				if p == id {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
			picked = append(picked, id)
		}
	}

	// 2. 按类型落到固定槽位（不同支援类型互不占位）。
	supportFavor := map[int32]int32{}
	for id, sg := range owned {
		supportFavor[id] = sg.Favorability
	}

	posByType := map[int32]int32{
		2: combat.SupportPosFloating,
		1: combat.SupportPosFirepower,
		3: combat.SupportPosAssist,
	}
	used := map[int32]bool{}
	for _, id := range picked {
		ag, ok := cfg.GetSupportAG(id)
		if !ok || (!isRogue && ag.Open == 0) {
			continue
		}
		pos, ok := posByType[ag.SupportType]
		if !ok || used[pos] {
			continue
		}
		sumID, ok := cfg.SupportSkillSumID(ag.OverviewID)
		if !ok {
			log.Printf("[TCP] 支援位跳过：overviewID=%d 无对应 skillsumid 支援=%d", ag.OverviewID, ag.ID)
			continue
		}
		branchID, branchOK := cfg.SupportSkillBranchID(ag.OverviewID)
		if !branchOK {
			log.Printf("[TCP] 支援位跳过：overviewID=%d 无对应 floorBranch 支援=%d", ag.OverviewID, ag.ID)
			continue
		}
		u := &combat.SupportUnit{
			Pos:           pos,
			SupportID:     ag.ID,
			SupportType:   ag.SupportType,
			ShowAG:        ag.ShowAG,
			Favorability:  supportFavor[ag.ID],
			OverviewID:    ag.OverviewID,
			SkillSumID:    sumID,
			SkillBranchID: branchID,
			SupportCost:   ag.SupportCost,
			HoldingCost:   ag.HoldingCost,
			SupportCheck:  ag.SupportCheck,
		}
		if ag.SupportType == 2 {
			if aov, asum, abranch, atnum, ok := cfg.SupportFloatingAttackSkill(ag.OverviewID); ok {
				if sumCfg, okSum := cfg.GetSkillSum(asum); okSum && sumCfg != nil && sumCfg.TargetAmount != 0 {
					atnum = sumCfg.TargetAmount
				}
				u.AttackOverviewID = aov
				u.AttackSumID = asum
				u.AttackBranchID = abranch
				u.AttackTargetNum = atnum
			} else {
				log.Printf("[TCP] 浮空支援 %d 无周期攻击技能行（overview=%d），只保留光环不出手（TODO-DEVICE-CALIB）", ag.ID, ag.OverviewID)
			}
		}
		if ag.SupportType == 3 {
			if a, ok := cfg.GetSupportAssist(ag.ID); ok && len(a.EnternalEffect) > 0 {
				u.EternalEffect = a.EnternalEffect[0]
			}
		}
		units = append(units, u)
		used[pos] = true
	}
	if len(units) == 0 {
		return nil, 0, 0, 0, false
	}
	log.Printf("[TCP] 支援装入 battleType=%d 支援位 %d 个 能量 %d/%d +%d", battleType, len(units), initEnergy, maxEnergy, gainEnergy)
	return units, initEnergy, gainEnergy, maxEnergy, true
}

// buildSectionSupportEnergy 组装 2003 EnterSection_S2C.Info.energy。
//
// 客户端 MapPreLoadControl.lua:802-811 只从这条 2003 快照里取支援战姬：
//
//	for i = 1, #msg.energy do
//	    for j = 1, #msg.energy[i].girl do SUPPORTAGLOAD(_girl.showId) ... end
//	end
//
// 若这里下发空 girl 列表，支援 AG 的 spine 不会进入对象池；等到 6014
// 下发 pos7-9 支援单位时预加载已经结束，MapRoleControl.GetSpineFromPool 拿不到
// 骨架，战斗 HUD 的“支援配置”就会显示为未配置。因此 2003 必须和 6014
// 使用同一份支援编队选择结果，而不是只保证 6014 正确。
func buildSectionSupportEnergyForSquad(store *storage.Store, uid, battleType, preferredSquadID, sectionID int32) []*pb.SupportGirlEnergy {
	units, initEnergy, _, _, enabled := tcpBuildSupportUnitsForSquad(store, uid, battleType, preferredSquadID, sectionID)
	entry := &pb.SupportGirlEnergy{
		Side:   proto.String(string(combat.SidePlayerFor(uid))),
		Energy: proto.Int32(initEnergy),
		Girl:   []*pb.SupportGirl{},
		Used:   []int32{},
	}
	if !enabled {
		return []*pb.SupportGirlEnergy{entry}
	}
	for _, u := range units {
		if u == nil || u.SupportID == 0 {
			continue
		}
		entry.Girl = append(entry.Girl, &pb.SupportGirl{
			Id:           proto.Int32(u.SupportID),
			ShowId:       proto.Int32(u.ShowAG),
			Favorability: proto.Int32(u.Favorability),
		})
	}
	return []*pb.SupportGirlEnergy{entry}
}

// tcpMarshalRoundSupportSkillRsp 编码 RoundSupportSkill_S2C{errorCode=1}。
func tcpMarshalRoundSupportSkillRsp(errorCode int32) []byte {
	out := []byte{0x08} // field 1, varint
	v := uint64(errorCode)
	for v >= 0x80 {
		out = append(out, byte(v)|0x80)
		v >>= 7
	}
	return append(out, byte(v))
}

// tcpMarshalRoundSkillPush 编码 6018 RoundSkill_S2C_Push{combatRoundDataBag=1}。
//
// t250 勘误（实机取证）：真机 DataManager.lua 里**没有**
// CmdDefine_pb.RoundSupportSkill(6028) 的回调注册，服务端此前用 6028 下发的
// 支援 stage 全被客户端丢弃 —— 表现就是支援攻击判定已结算、客户端却永远
// 收不到演出，不再发 6019，回合卡死。6018 是客户端唯一在用的战斗 stage
// 下发通道（DataManager.RoundSkill_S2C_PushCallBack → ReciveRoundSkillPush，
// 对所有 stageparam/supportparam 一视同仁）。支援 stage 一律走这里。
func tcpMarshalRoundSkillPush(bag *pb.CombatRoundDataBag) ([]byte, error) {
	if bag == nil {
		return nil, fmt.Errorf("nil combatRoundDataBag")
	}
	return proto.Marshal(&pb.RoundSkill_S2C_Push{CombatRoundDataBag: bag})
}

// tcpPushSupportStage 用 6018 下发一个支援 stage 包，并打印字节数便于真机复验。
// 返回 true 表示已写出（调用方据此判定本回合已被支援占用）。
func tcpPushSupportStage(conn net.Conn, state *tcpConnState, bag *pb.CombatRoundDataBag, tag string) bool {
	return tcpPushSupportStageWithTurn(conn, state, bag, tag, true)
}

func tcpPushSupportStageWithTurn(conn net.Conn, state *tcpConnState, bag *pb.CombatRoundDataBag, tag string, occupiesTurn bool) bool {
	if conn == nil || state == nil || bag == nil {
		return false
	}
	pushBytes, err := tcpMarshalRoundSkillPush(bag)
	if err != nil {
		log.Printf("[TCP] %s 支援 stage 编码失败: %v", tag, err)
		return false
	}
	if occupiesTurn {
		state.actionSkillSettled = true
	}
	if _, err := writeTCPPacket(conn, state, int32(pb.Cmd_RoundSkillPush), pushBytes); err != nil {
		log.Printf("[TCP] %s 支援 stage 写入失败: %v", tag, err)
		return false
	}
	log.Printf("[TCP] %s 已推送 6018 支援 stage %d 字节 round=%d stages=%d mainskillindex=%d",
		tag, len(pushBytes), bag.GetRoundnum(), len(bag.GetFightlist()), bag.GetMainskillindex())
	return true
}

// tcpMarshalRoundSupportSkillPush 编码 6028 RoundSupportSkill_S2C_Push{combatRoundDataBag=1}。
//
// Deprecated: 真机 DataManager.lua 无 6028 回调（t250 勘误），仅供协议对照与
// 历史单测使用；线上支援 stage 一律走 tcpMarshalRoundSkillPush。
func tcpMarshalRoundSupportSkillPush(bag *pb.CombatRoundDataBag) ([]byte, error) {
	if bag == nil {
		return nil, fmt.Errorf("nil combatRoundDataBag")
	}
	body, err := proto.Marshal(bag)
	if err != nil {
		return nil, err
	}
	out := []byte{0x0a} // field 1, wire type 2
	n := uint64(len(body))
	for n >= 0x80 {
		out = append(out, byte(n)|0x80)
		n >>= 7
	}
	out = append(out, byte(n))
	return append(out, body...), nil
}

func tcpConsumeBuffWire(state *tcpConnState) {
	if state == nil || state.combatEngine == nil {
		return
	}
	if n := len(state.combatEngine.ConsumePendingBuffEffects()); n > 0 {
		log.Printf("[COMBAT] buff 特效随包下发 %d 条，pendingEffects 已清空", n)
	}
	state.combatEngine.ClearBuffNewFlags()
}

// tcpPushStoryIfPending 半血剧情触发：下发 MapEvent_S2C(eventType=剧情事件ID)
func tcpPushStoryIfPending(conn net.Conn, state *tcpConnState) {
	if state == nil || state.combatEngine == nil {
		return
	}
	if !state.combatEngine.ConsumePendingStory() {
		return
	}
	ev := &pb.MapEvent_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)),
		Flag:      proto.Int32(1),
		EventType: proto.Int32(state.combatEngine.StoryEventID),
	}
	evBytes, err := proto.Marshal(ev)
	if err != nil {
		log.Printf("[TCP] Failed to marshal half-HP story MapEvent_S2C: %v", err)
		return
	}
	writeTCPPacket(conn, state, int32(pb.Cmd_MapEvent), evBytes)
	log.Printf("[TCP] Half-HP story pushed: MapEvent eventType=%d", state.combatEngine.StoryEventID)
}

// parsePlotSkip extracts {reqID, type, plotOrCriId} from PlayerPlotSkip body.
// PlayerPlotSkip{1:id int64, 2:plotSkip{1:type int32, 2:plotOrCriId int32}}; hand-rolled to avoid adding generated pb.
func parsePlotSkip(body []byte) (int64, int32, int32) {
	var reqID int64
	var skipType, skipID int32
	i := 0
	for i < len(body) {
		tag, tn := binary.Uvarint(body[i:])
		if tn <= 0 {
			break
		}
		i += tn
		field, wire := tag>>3, tag&0x07
		if wire == 0 {
			v, n := binary.Uvarint(body[i:])
			if n <= 0 {
				break
			}
			i += n
			if field == 1 {
				reqID = int64(v)
			}
		} else if wire == 2 {
			l, n := binary.Uvarint(body[i:])
			if n <= 0 || l > uint64(len(body)-i-n) {
				break
			}
			i += n
			sub := body[i : i+int(l)]
			i += int(l)
			if field == 2 {
				j := 0
				for j < len(sub) {
					stag, stn := binary.Uvarint(sub[j:])
					if stn <= 0 {
						break
					}
					j += stn
					sfield, swire := stag>>3, stag&0x07
					if swire != 0 {
						break
					}
					v, vn := binary.Uvarint(sub[j:])
					if vn <= 0 {
						break
					}
					j += vn
					if sfield == 1 {
						skipType = int32(v)
					} else if sfield == 2 {
						skipID = int32(v)
					}
				}
			}
		} else {
			break
		}
	}
	return reqID, skipType, skipID
}

// encodePlotSkipS2C builds PlayerPlotSkip_S2C{1:id int64, 2:errorCode int32}.
func encodePlotSkipS2C(reqID int64, errCode int32) []byte {
	buf := make([]byte, 0, 16)
	tmp := make([]byte, binary.MaxVarintLen64)
	buf = append(buf, 0x08)
	n := binary.PutUvarint(tmp, uint64(reqID))
	buf = append(buf, tmp[:n]...)
	buf = append(buf, 0x10)
	n = binary.PutUvarint(tmp, uint64(uint32(errCode)))
	buf = append(buf, tmp[:n]...)
	return buf
}

// fmtPropList 把协议属性列表格式化成 "enum:value" 便于日志核对
func fmtPropList(list []*pb.PropVal) string {
	if len(list) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(list))
	for _, p := range list {
		parts = append(parts, fmt.Sprintf("%d:%d", p.GetPropEnum(), p.GetValue()))
	}
	return "[" + strings.Join(parts, " ") + "]"
}
