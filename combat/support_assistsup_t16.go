package combat

// t16(B 组)：assistsup1 / assistsup2 —— CombatRoundDataBag 上的 required int32 字段
// （ChatAndBattle.proto:365-366）。原先服务端三处硬编码 0（engine_push.go 两个 round bag
// 构造点、support_ops.go 的支援伤害包），客户端整条演出分支因此永久短路。
//
// 语义（t141 客户端实录 + 逐行读码）：
//   · assistsup1 = 本包 Roundside 一侧的标志，assistsup2 = 另一侧；
//   · >0 ⇒ 该侧 type3（设备型）支援在本 stage 生效；客户端 CombatMainController.lua:1389-1429
//     只在该标志 >0 时给本 stage targetlist 里该侧演员套 SpecialRefreshSustain(spEffect/spEndEffect)，
//     同侧其余演员清 nil，其他侧不动；
//   · >0 时客户端会解引用该侧 pos9 支援与 SupportassistagData ⇒ **没有 type3 的一侧必须发 0**。
//
// 取值：>0 即生效，服务端取 1。原抓包具体数值无源 ⇒ 协议等价 encode（工程编码选择），
// 不是臆造业务数值；客户端只判 >0（CombatMainController.lua:1394-1427）。

// deviceSupportActiveLocked 本场玩家侧是否有生效中的 type3（设备型）支援。
func (e *CombatEngine) deviceSupportActiveLocked() bool {
	if e == nil {
		return false
	}
	// 时序：必须有入场记录（supportAssistEnterRound>0），且**同回合起**即可发 —— 因为
	// 入场幕（15500x01）与生效幕（15500x02）现在同包、且入场幕在前（engine_push.go
	// MAIN→SPSKILL 链），客户端处理到生效幕时 pos9 已 ready。
	// 入场之前（enterRound==0）一律 0：不能让客户端解引用还没进场的 pos9 支援位。
	if e.supportAssistEnterRound <= 0 || e.Round < e.supportAssistEnterRound {
		return false
	}
	if e.supportGuard.stateID != 0 {
		return true
	}
	if u := e.supportUnitByTypeLocked(3); u != nil && u.Active {
		return true
	}
	return false
}

// hasActiveSupportLocked 报告当前是否存在在场生效中的支援（浮空 supportType=2 或设备 supportType=3 立场）。
// 在场支援存在期间战术点停止自然回能；离场、召回或立场到期后恢复。
func (e *CombatEngine) hasActiveSupportLocked() bool {
	if e == nil {
		return false
	}
	if u := e.supportUnitByTypeLocked(2); u != nil && u.Active {
		return true
	}
	if e.supportGuard.stateID != 0 && (e.supportGuard.invincibleRounds > 0 || e.supportGuard.immunityRounds > 0) {
		return true
	}
	return e.deviceSupportActiveLocked()
}

// assistSupFlagsLocked 按本包 Roundside 给出 (assistsup1, assistsup2)。
// 没有生效中的 type3 时两侧都必须发 0（否则客户端解引用空支援位）。
func (e *CombatEngine) assistSupFlagsLocked(roundSide UnitSide) (int32, int32) {
	if !e.deviceSupportActiveLocked() {
		return 0, 0
	}
	// 支援位只挂在玩家侧（SupportagData 的 supportType 1/2/3 都属玩家编队），敌人侧恒无。
	if roundSide == e.playerSide {
		return 1, 0
	}
	return 0, 1
}
