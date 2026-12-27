package storage

import (
	"log"
	"sort"
	"strconv"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/model"
	"server/pb"
)

// itoa32 仅用于日志/理由拼接，避免为一行格式化引入 fmt。
func itoa32(v int32) string { return strconv.FormatInt(int64(v), 10) }

// 本文件是 2003 结算的**星级判定内核**。
//
// 背景（缺陷）：旧 pve_store.SettleBattle 在 len(tasks)==0 时把 tasks 填成
// [100101,100102,100103] 并据此无条件置位三颗星 —— 而这三个 id 在
// SectionstarData_Xls 里根本不存在（查表返回 null），于是任何胜利都是三星。
//
// 现在的真源：
//
//	SectionData_Xls.sectionStar  -> 本关三颗星的**条件 id**（如 1-2 = 92000001/2/13）
//	SectionstarData_Xls          -> 每个条件 id 的 type/parameter1/parameter2
//	BattleSession.SquadTables/Deaths -> 服务端遥测（谁出战、有没有人倒下）
//	lastWonBattle                -> 「击败全部敌人」的战斗链收口证据
//
// 判定口径（与客户端 UIBattleSettlementCtrl.InitStar 一致）：
//
//	亮星集合 = 已达成星条件 id 集合；
//	2003 回包 tasks = 本关**累计**已达成星条件 id（客户端 DataStar 直接用它对位）。
const (
	starTypeClearAll int32 = 1 // 击败全部敌人
	starTypeNoDeath  int32 = 2 // 过关时未损失任意战姬
	starTypeCareer   int32 = 3 // 带 N 名<职业>战姬过关
	starTypeElement  int32 = 4 // 带 N 名<核心>战姬过关
)

// starVerdict 是单颗星的判定结果（reason 只用于日志与排障）。
type starVerdict struct {
	StarID   int32
	Achieved bool
	Reason   string
}

// sectionStarIDs 取本关的星条件 id 列表。
//
// 配表缺失（无此关 / sectionStar 列为空）时返回 ok=false —— 调用方必须
// **保留存档里原有的星位**而不是编造 id，这是本文件与旧实现的根本区别。
func sectionStarIDs(cfg *config.ConfigManager, sectionID int32) ([]int32, bool) {
	if cfg == nil {
		return nil, false
	}
	return cfg.SectionStarIDs(sectionID)
}

// initSectionStars 构造一关的初始星位（配表顺序，全部未达成）。
//
// 配表缺失（或配置尚未加载）时返回 nil —— **绝不**像旧实现那样写
// [100101,100102,100103] 这类 SectionstarData_Xls 里不存在的幻影 id。
func initSectionStars(sectionID int32) []*model.SectionStarInfo {
	ids, ok := sectionStarIDs(config.GetConfigManager(), sectionID)
	if !ok {
		return nil
	}
	out := make([]*model.SectionStarInfo, 0, len(ids))
	for _, id := range ids {
		out = append(out, &model.SectionStarInfo{StarID: id})
	}
	return out
}

// ensureSectionStarsLocked 把存档里的星位对齐到配表（id 集合与顺序）。
//
// 旧存档/旧初始化写入的是幻影 id [100101,100102,100103]，必须替换；已经
// 达成过的真实 id 会保留 Achieved（跨版本升级不回退玩家进度）。
// Caller must hold s.mu (write)。
func (s *Store) ensureSectionStarsLocked(sec *model.PlayerSection, sectionID int32) bool {
	ids, ok := sectionStarIDs(config.GetConfigManager(), sectionID)
	if !ok || len(ids) == 0 {
		return false
	}
	prev := make(map[int32]bool, len(sec.Stars))
	for _, st := range sec.Stars {
		if st != nil && st.Achieved {
			prev[st.StarID] = true
		}
	}
	if len(sec.Stars) == len(ids) {
		same := true
		for i, id := range ids {
			if sec.Stars[i] == nil || sec.Stars[i].StarID != id {
				same = false
				break
			}
		}
		if same {
			return false
		}
	}
	// 顺序以配表为准（客户端 InitStar 按下标取 sectionStar[i] 的文案与图标，
	// 服务端 Stars 的顺序必须与之一一对应，StarBits 的位号也依赖它）。
	stars := make([]*model.SectionStarInfo, 0, len(ids))
	for _, id := range ids {
		stars = append(stars, &model.SectionStarInfo{StarID: id, Achieved: prev[id]})
	}
	sec.Stars = stars
	// StarBits 按新顺序重算，保证位号与 stars 下标一致。
	bits := int32(0)
	for i, st := range sec.Stars {
		if st.Achieved {
			bits |= 1 << i
		}
	}
	sec.StarBits = bits
	return true
}

// squadTablesLocked 取「本场实际出战编队」的 tableId 列表。
//
// 优先级：
//  1. 本关战斗会话的遥测（6001 EnterSection 定格，最权威 —— 与 6014/6021
//     下发给客户端的编队同源）；
//  2. 存档默认编队（与 game.BuildSquadForPlayer 同规则的回退推导，覆盖
//     「直连调用 2003 / 进程重启后无会话」的场景）；
//  3. 全无 -> nil（调用方据此判 type=3/4 不达成，绝不白送）。
//
// 注意：这里不能调用 Store.GetXxx（它们会 RLock，而调用方已持写锁），
// 必须直接读内部 map。
// Caller must hold s.mu.
func (s *Store) squadTablesLocked(uid, sectionID int32) (tables []int32, source string) {
	if tel := s.battleTelemetry[uid]; tel != nil && (tel.SectionID == 0 || tel.SectionID == sectionID) && len(tel.SquadTables) > 0 {
		return append([]int32(nil), tel.SquadTables...), "telemetry"
	}

	ags := s.playerArmorGirls[uid]
	if len(ags) == 0 {
		return nil, "none"
	}
	byGUID := make(map[int32]*model.ArmorGirl, len(ags))
	for _, ag := range ags {
		if ag != nil {
			byGUID[ag.GUID] = ag
		}
	}
	if len(byGUID) == 0 {
		return nil, "none"
	}

	// 与 game.resolveSquadSlots 同规则：默认编队 -> 按 position 升序 -> 最多 4 人。
	if f := s.pickFormationLocked(uid); f != nil {
		slots := make([]*model.FormationSlot, 0, len(f.Slots))
		for _, slot := range f.Slots {
			if slot != nil {
				slots = append(slots, slot)
			}
		}
		sort.Slice(slots, func(i, j int) bool { return slots[i].Position < slots[j].Position })
		for _, slot := range slots {
			ag := byGUID[slot.ArmorGirlGUID]
			if ag == nil {
				continue
			}
			tables = append(tables, ag.TableID)
			if len(tables) >= 4 {
				break
			}
		}
		if len(tables) > 0 {
			return tables, "formation"
		}
	}

	// 兜底：编队为空/全脏 -> 前 4 只战姬（按 GUID 升序，稳定）
	sorted := append([]*model.ArmorGirl(nil), ags...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].GUID < sorted[j].GUID })
	for _, ag := range sorted {
		if ag == nil {
			continue
		}
		tables = append(tables, ag.TableID)
		if len(tables) >= 4 {
			break
		}
	}
	return tables, "fallback"
}

// pickFormationLocked 选编队：玩家 default_formation 优先，其次 squadId=1，
// 最后任一非空编队（与 game.pickFormation 同语义，但直接读内部 map）。
// Caller must hold s.mu.
func (s *Store) pickFormationLocked(uid int32) *model.Formation {
	formations := s.playerFormations[uid]
	if len(formations) == 0 {
		return nil
	}
	want := int32(0)
	if p := s.players[uid]; p != nil {
		want = p.DefaultFormation
	}
	if want != 0 {
		for _, f := range formations {
			if f != nil && f.SquadID == want {
				return f
			}
		}
	}
	for _, f := range formations {
		if f != nil && f.SquadID == 1 {
			return f
		}
	}
	for _, f := range formations {
		if f != nil {
			return f
		}
	}
	return nil
}

// battleDeathsLocked 取本场战斗的我方阵亡遥测。
// known=false 表示没有可信遥测（无会话 / 会话不是本关 / 6021 未统计过）。
// Caller must hold s.mu.
func (s *Store) battleDeathsLocked(uid, sectionID int32) (deaths int32, known bool) {
	tel := s.battleTelemetry[uid]
	if tel == nil {
		return 0, false
	}
	if tel.SectionID != 0 && tel.SectionID != sectionID {
		return 0, false
	}
	return tel.Deaths, tel.DeathsRecorded
}

// telemetryForWriteLocked 取（必要时创建）该 uid 的遥测槽位。
//
// 换关时清空阵亡与编队信息（避免上一关的「0 阵亡」被下一关继承），
// 同关原样保留（6021 收口与 2003 结算都要读同一份）。
// Caller must hold s.mu (write).
func (s *Store) telemetryForWriteLocked(uid, sectionID int32) *model.BattleTelemetry {
	if s.battleTelemetry == nil {
		s.battleTelemetry = make(map[int32]*model.BattleTelemetry)
	}
	tel := s.battleTelemetry[uid]
	if tel == nil {
		tel = &model.BattleTelemetry{}
		s.battleTelemetry[uid] = tel
	}
	if tel.SectionID != 0 && tel.SectionID != sectionID {
		tel.SquadTables = nil
		tel.Deaths = 0
		tel.DeathsRecorded = false
		tel.EnemyKills = 0
		tel.BossKills = 0
		tel.DamageRecords = nil
		tel.SettledRecords = nil
		tel.DamageEpoch = 0
		tel.SettledEpoch = 0
	}
	tel.SectionID = sectionID
	return tel
}

// evaluateStarLocked 判定一条星条件是否达成。
// Caller must hold s.mu (write) —— 内部会读 lastWonBattle / 遥测 / 玩家编队。
func (s *Store) evaluateStarLocked(uid, sectionID int32, isWin bool, starID int32) starVerdict {
	v := starVerdict{StarID: starID}
	cfg := config.GetConfigManager()
	if cfg == nil {
		v.Reason = "配置管理器未初始化"
		return v
	}
	def, ok := cfg.GetSectionStar(starID)
	if !ok || def == nil {
		v.Reason = "SectionstarData_Xls 无此条件 id（配表缺失，按不达成处理）"
		return v
	}

	if !isWin {
		v.Reason = "本场未胜利"
		return v
	}

	switch def.Type {
	case starTypeClearAll:
		// 「击败全部敌人」= 该关战斗链的最后一场确实由 6019 清场分支记账过。
		//
		// 无账本记录（进程重启 / 直连调用 / 非战斗关）时放行：这与
		// LastWonBattle 自身「ok=false 调用方应放行」的契约一致，也让
		// 无战斗链的剧情关（无 FinalBattle）在胜利即达成。
		final, hasChain := cfg.FinalBattleForSection(sectionID)
		if !hasChain {
			v.Achieved = true
			v.Reason = "该关无战斗链（剧情/跳过关），胜利即达成"
			return v
		}
		last, recorded := int32(0), false
		if bySec, ok := s.lastWonBattle[uid]; ok {
			last, recorded = bySec[sectionID]
		}
		if !recorded {
			v.Achieved = true
			v.Reason = "无战斗账本记录（重启/直连调用），按胜利放行"
			return v
		}
		if last == final {
			v.Achieved = true
			v.Reason = "战斗链已收口"
			return v
		}
		v.Reason = "战斗链未收口（lastWon 与终战不符）"
		return v

	case starTypeNoDeath:
		deaths, known := s.battleDeathsLocked(uid, sectionID)
		if !known {
			v.Reason = "无阵亡遥测（会话缺失或 6021 未统计），不判定为达成"
			return v
		}
		if deaths == 0 {
			v.Achieved = true
			v.Reason = "全程无阵亡"
			return v
		}
		v.Reason = "有战姬阵亡"
		return v

	case starTypeCareer, starTypeElement:
		need := def.Parameter2
		if need <= 0 {
			v.Reason = "配表 parameter2 非法（<=0），按不达成处理"
			return v
		}
		tables, source := s.squadTablesLocked(uid, sectionID)
		if len(tables) == 0 {
			v.Reason = "无编队遥测（会话与存档默认编队都取不到），按不达成处理"
			return v
		}
		hit := int32(0)
		for _, tableID := range tables {
			agCfg, ok := cfg.GetArmorGirl(tableID)
			if !ok || agCfg == nil {
				continue
			}
			if def.Type == starTypeCareer && agCfg.Career == def.Parameter1 {
				hit++
			}
			if def.Type == starTypeElement && agCfg.Element == def.Parameter1 {
				hit++
			}
		}
		if hit >= need {
			v.Achieved = true
			v.Reason = "编队命中 " + itoa32(hit) + " 名（源=" + source + "）"
			return v
		}
		v.Reason = "编队仅命中 " + itoa32(hit) + "/" + itoa32(need) + " 名（源=" + source + "）"
		return v

	default:
		v.Reason = "未知星条件 type=" + itoa32(def.Type) + "（配表新增类型未实现，按不达成处理）"
		return v
	}
}

// starRewardFor 组装一条星奖励（REWARD）。
//
// 数量取 SectionstarData_Xls.rewardcount（当前全表 30），发放物取
// starreward（当前全表 1002 = 锻素结晶，客户端按 ItemshowData 展示图标）。
// Type=3 对应客户端 UIBattleSettlementCtrl.RefreshRewardCell 的「星级奖励」角标
// （Section_gift_threestar / pic_dt_mubiaojiangli），与首通奖励（Type=1）区分。
func starRewardFor(def *config.SectionStarConfig) *pb.Reward {
	if def == nil || def.StarReward == 0 || def.RewardCount == 0 {
		return nil
	}
	return &pb.Reward{
		DefId: proto.Int32(def.StarReward),
		Count: proto.Int32(def.RewardCount),
		Type:  proto.Int32(3),
	}
}

// appendMergedStarReward 把同 DefId + 同 Type 的星级奖励合并为单条累加发放：
// 单场首次达成 3 星 → 1 条 1002×90，2 星 → 1 条 1002×60，1 星 → 1 条 1002×30。
func appendMergedStarReward(dst *[]*pb.Reward, rw *pb.Reward) {
	if dst == nil || rw == nil || rw.GetDefId() == 0 || rw.GetCount() <= 0 {
		return
	}
	for _, existing := range *dst {
		if existing != nil && existing.GetDefId() == rw.GetDefId() && existing.GetType() == rw.GetType() {
			existing.Count = proto.Int32(existing.GetCount() + rw.GetCount())
			return
		}
	}
	*dst = append(*dst, rw)
}

// creditStarRewardLocked 把星奖励记到玩家账上（与 ClaimChapterChest 的
// DefId 约定一致：1001=Gold、1002=Diamond，其余为道具不入账）。
// Caller must hold s.mu (write)。
func (s *Store) creditStarRewardLocked(uid int32, def *config.SectionStarConfig) {
	if def == nil {
		return
	}
	player := s.players[uid]
	if player == nil {
		return
	}
	switch def.StarReward {
	case 1001:
		player.Gold += int64(def.RewardCount)
	case 1002:
		player.Diamond += def.RewardCount
	}
}

// logStarVerdicts 打一条可核对的星级日志（关卡、星 id、是否达成、理由）。
func logStarVerdicts(uid, sectionID int32, verdicts []starVerdict, newly []int32) {
	for _, v := range verdicts {
		log.Printf("[STAR] uid=%d section=%d star=%d achieved=%v reason=%s", uid, sectionID, v.StarID, v.Achieved, v.Reason)
	}
	log.Printf("[STAR] uid=%d section=%d 本次达成 %d 条，新达成 %v", uid, sectionID, len(verdicts), newly)
}

// ---------------------------------------------------------------------------
// 战斗遥测写入（由 network 层在 6001 / 6021 调用）
// ---------------------------------------------------------------------------

// RecordBattleSquadTables 记录本次进图的实际出战编队（tableId 列表）。
//
// 调用点：6001 EnterSection 定格编队之后。写进本关的战斗会话，2003 结算时
// 由 squadTablesLocked 读出，用于 type=3/4「带 N 名<职业/核心>战姬过关」。
// 幂等：重复调用以最后一次为准（同一关重进会重新定格）。
func (s *Store) RecordBattleSquadTables(uid, sectionID int32, tables []int32) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tel := s.telemetryForWriteLocked(uid, sectionID)
	tel.SquadTables = append([]int32(nil), tables...)
	log.Printf("[STAR] 记录出战编队 uid=%d section=%d tables=%v", uid, sectionID, tel.SquadTables)
}

// RecordBattleDeaths 记录本场战斗的我方阵亡数（跨波次累计，由引擎统计）。
//
// 调用点：6021 收口推送之前。写入 DeathsRecorded=true，2003 结算时
// battleDeathsLocked 才会承认「0 阵亡」这个结论。
func (s *Store) RecordBattleDeaths(uid, sectionID, deaths int32) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tel := s.telemetryForWriteLocked(uid, sectionID)
	tel.Deaths = deaths
	tel.DeathsRecorded = true
	log.Printf("[STAR] 记录阵亡遥测 uid=%d section=%d deaths=%d", uid, sectionID, deaths)
}

// RecordBattleEnemyKills 记录本条战斗链累计击杀的敌方单位数（t29）。
//
// 调用点：6021 收口推送之前（与 RecordBattleDeaths 同一处），此时引擎的
// Enemies 还活着，可以数出真实击杀数。
//
// 为什么要走遥测而不是直接发计数器事件：击杀数与「战斗胜利」在语义上是
// 两个独立事实（一场胜利可能一杀都没有），且击杀数需要跨波次累加，
// 由 network 层在收口时刻一次性写死更可靠；2003 结算再把遥测翻译成
// TaskCounterEnemyKill 事件（见 SettleBattle）。
func (s *Store) RecordBattleEnemyKills(uid, sectionID, kills int32) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tel := s.telemetryForWriteLocked(uid, sectionID)
	tel.EnemyKills = kills
	log.Printf("[TASK] 记录击杀遥测 uid=%d section=%d kills=%d", uid, sectionID, kills)
}

// RecordBattleBossKills 记录本条战斗链击杀的 **Boss** 敌方单位数（t186）。
//
// 调用点与 RecordBattleEnemyKills 相同（6021 收口推送之前，tcp_server.go
// 里必须先写 EnemyKills 再写 BossKills）。写入侧按已记录的 EnemyKills
// 钳制：BossKills 恒 <= EnemyKills、且不为负，旧客户端不上报时保持 0。
func (s *Store) RecordBattleBossKills(uid, sectionID, kills int32) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tel := s.telemetryForWriteLocked(uid, sectionID)
	if kills < 0 {
		kills = 0
	}
	if kills > tel.EnemyKills {
		kills = tel.EnemyKills
	}
	tel.BossKills = kills
	log.Printf("[TASK] 记录Boss击杀遥测 uid=%d section=%d bossKills=%d", uid, sectionID, kills)
}

// RecordBattleDamageRecords 记录本条战斗链的伤害/承伤/恢复明细遥测（t24/t37）。
// 调用点：6021 收口推送之前（与 RecordBattleDeaths 同一处）。
// 每次记录推进 DamageEpoch 并明确清理旧 SettledRecords，防止同关二次战斗回退旧战报。
func (s *Store) RecordBattleDamageRecords(uid, sectionID int32, records []model.BattleDamageRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tel := s.telemetryForWriteLocked(uid, sectionID)
	tel.DamageEpoch++
	tel.SettledRecords = nil
	tel.DamageRecords = append([]model.BattleDamageRecord(nil), records...)
	log.Printf("[COMBAT] 记录伤害遥测 uid=%d section=%d epoch=%d records=%d", uid, sectionID, tel.DamageEpoch, len(records))
}

// BattleDamageRecords 读取某 uid 某关卡的当前战斗伤害遥测明细（只读副本，诊断/测试用）。
// 若无遥测、或遥测所属关卡与 sectionID 不匹配，返回 nil。
func (s *Store) BattleDamageRecords(uid, sectionID int32) []model.BattleDamageRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()

	tel := s.battleTelemetry[uid]
	if tel == nil || tel.DamageEpoch == 0 {
		return nil
	}
	if sectionID != 0 && tel.SectionID != 0 && tel.SectionID != sectionID {
		return nil
	}
	if tel.DamageEpoch > tel.SettledEpoch {
		return append([]model.BattleDamageRecord(nil), tel.DamageRecords...)
	}
	if len(tel.SettledRecords) > 0 {
		return append([]model.BattleDamageRecord(nil), tel.SettledRecords...)
	}
	return nil
}

// ConsumeBattleDamageRecords 获取指定关卡的伤害明细遥测并将其置为已消费（清理，t32/t37）。
// 使用 DamageEpoch / SettledEpoch 精确区分新战斗与同次结算重试：
//  1. 若 DamageEpoch > SettledEpoch：本场为新收口战斗，读取 DamageRecords 并更新 SettledEpoch = DamageEpoch，
//     同时暂存至 SettledRecords，清空 DamageRecords；
//  2. 若 DamageEpoch == SettledEpoch 且 DamageEpoch > 0：本关卡结算请求发生重试，幂等返回 SettledRecords；
//  3. 若 DamageEpoch == 0 或 sectionID 不匹配：无有效战斗遥测，返回 nil。
func (s *Store) ConsumeBattleDamageRecords(uid, sectionID int32) []model.BattleDamageRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.consumeBattleDamageRecordsLocked(uid, sectionID)
}

func (s *Store) consumeBattleDamageRecordsLocked(uid, sectionID int32) []model.BattleDamageRecord {

	tel := s.battleTelemetry[uid]
	if tel == nil || tel.DamageEpoch == 0 {
		return nil
	}
	if sectionID != 0 && tel.SectionID != 0 && tel.SectionID != sectionID {
		return nil
	}

	// Case 1: 新战斗收口，首次结算消费
	if tel.DamageEpoch > tel.SettledEpoch {
		tel.SettledEpoch = tel.DamageEpoch
		records := append([]model.BattleDamageRecord(nil), tel.DamageRecords...)
		tel.SettledRecords = append([]model.BattleDamageRecord(nil), records...)
		tel.DamageRecords = nil
		return records
	}

	// Case 2: 同关卡结算请求发生网络重试（同代际重试）
	if tel.DamageEpoch == tel.SettledEpoch && tel.DamageEpoch > 0 {
		if len(tel.SettledRecords) > 0 {
			return append([]model.BattleDamageRecord(nil), tel.SettledRecords...)
		}
		return nil
	}

	return nil
}

// ClearBattleTelemetry 丢弃某 uid 的战斗遥测。
//
// 遥测（编队构成 / 阵亡数）是"这一次进图"的服务端事实，登录换号后必须清空，
// 否则上一号残留的编队/阵亡会被当成本号的星级判定依据（典型症状：假满星、
// 带0名电磁核心却拿到 92000013）。由 network 层 SocketLogin 清理块调用。
func (s *Store) ClearBattleTelemetry(uid int32) {
	if s == nil || uid == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.battleTelemetry == nil {
		return
	}
	delete(s.battleTelemetry, uid)
}

// BattleTelemetrySnapshot 读取某 uid 当前战斗遥测（返回副本；诊断/测试用）。
func (s *Store) BattleTelemetrySnapshot(uid int32) *model.BattleTelemetry {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	tel := s.battleTelemetry[uid]
	if tel == nil {
		return nil
	}
	cp := *tel
	cp.SquadTables = append([]int32(nil), tel.SquadTables...)
	return &cp
}

// ---------------------------------------------------------------------------
// t3（t2 诊断 R3）：进图战斗链级别的遥测累加
// ---------------------------------------------------------------------------
//
// 【为什么需要独立于 RecordBattle* 的入口】
// R2 之后「同一关的两场战斗」不再由服务端连推 6014 塞进同一个战斗引擎，而是
// 两次独立 6013/6019（客户端自己走到下一个地图点）。引擎只统计**本场**，
// 于是每次收口写进来的都是"这一场的数字"；若沿用 RecordBattleEnemyKills 的
// 覆盖语义，第二场会把第一场的击杀数盖掉（实机 12:55:42 kills=4 →
// 12:55:54 kills=2，见 docs/analysis/battle_end_repair_20261111/REPORT.md R3）。
//
// 本方法因此是**累加**语义：调用方每收口一场调用一次，这里负责
//   - EnemyKills / BossKills / Deaths 逐场累加（BossKills 仍按 EnemyKills 钳制）；
//   - 伤害明细按 (Type, Pos) 合并：同一定位跨场相加，Die/ID/DisplayID 取最后一场。
//
// 【Run 边界】ResetBattleChainTelemetry 由 6001 显式进图调用（与
// ClearSectionClearedEvents 同作用域）：一次显式进图 = 一条新的战斗链。
// 不重置的话同一关反复刷会把击杀数无限累加，2003 会把 funType=10/41 的任务
// 计数放大成脏值。
//
// 【重放】replay == true 时**什么都不写**：重放收口本来就跳过奖励与 MOH 结算
// （tcp_cmd_battle.go 的 replaySettlement 分支），遥测必须保留"权威那一次"的
// 数值；同时不得推进 DamageEpoch，否则同一次 2003 会看到新代际并二次消费战报
// （ConsumeBattleDamageRecords 的 Case 1）。
func (s *Store) RecordBattleChainTelemetry(uid, sectionID int32, kills, bossKills, deaths int32, records []model.BattleDamageRecord, replay bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tel := s.telemetryForWriteLocked(uid, sectionID)
	if replay {
		log.Printf("[TELEMETRY] replay 收口不写遥测 uid=%d section=%d（保留 kills=%d bossKills=%d deaths=%d epoch=%d）",
			uid, sectionID, tel.EnemyKills, tel.BossKills, tel.Deaths, tel.DamageEpoch)
		return
	}
	if kills < 0 {
		kills = 0
	}
	if bossKills < 0 {
		bossKills = 0
	}
	if deaths < 0 {
		deaths = 0
	}
	tel.EnemyKills += kills
	if tel.BossKills+bossKills > tel.EnemyKills {
		// 与 RecordBattleBossKills 同一钳制口径：BossKills 恒 <= EnemyKills。
		tel.BossKills = tel.EnemyKills
	} else {
		tel.BossKills += bossKills
	}
	tel.Deaths += deaths
	tel.DeathsRecorded = true
	if len(records) > 0 {
		tel.DamageEpoch++
		tel.SettledRecords = nil
		tel.DamageRecords = mergeBattleDamageRecords(tel.DamageRecords, records)
	}
	log.Printf("[TELEMETRY] 累加收口遥测 uid=%d section=%d 本场(kills=%d bossKills=%d deaths=%d records=%d) -> 链累计(kills=%d bossKills=%d deaths=%d epoch=%d records=%d)",
		uid, sectionID, kills, bossKills, deaths, len(records),
		tel.EnemyKills, tel.BossKills, tel.Deaths, tel.DamageEpoch, len(tel.DamageRecords))
}

// ResetBattleChainTelemetry 开始一条新的进图战斗链：清空链累计遥测。
//
// 只清"跨场可加"的字段（EnemyKills/BossKills/Deaths/DeathsRecorded/伤害明细），
// 不动 DamageEpoch/SettledEpoch —— epoch 必须单调，否则 2003 的"新代际 vs 重试"
// 判定（ConsumeBattleDamageRecords）会把 0 当成"无遥测"。
func (s *Store) ResetBattleChainTelemetry(uid, sectionID int32) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tel := s.telemetryForWriteLocked(uid, sectionID)
	tel.EnemyKills = 0
	tel.BossKills = 0
	tel.Deaths = 0
	tel.DeathsRecorded = false
	tel.DamageRecords = nil
	tel.SettledRecords = nil
}

// mergeBattleDamageRecords 按 (Type, Pos) 合并两条战斗链段的伤害明细。
//
// 同一定位在两张战斗里都存在（我方 pos1..4 必然重复），跨场必须相加而不是各留
// 一行 —— 否则 2003/2010 推送的 DemageInfo 会出现同一单位两行、数值各是一半。
func mergeBattleDamageRecords(acc, add []model.BattleDamageRecord) []model.BattleDamageRecord {
	out := append([]model.BattleDamageRecord(nil), acc...)
	index := make(map[[2]int32]int, len(out))
	for i, r := range out {
		index[[2]int32{r.Type, r.Pos}] = i
	}
	for _, r := range add {
		key := [2]int32{r.Type, r.Pos}
		i, ok := index[key]
		if !ok {
			out = append(out, r)
			index[key] = len(out) - 1
			continue
		}
		out[i].Damage += r.Damage
		out[i].Suffer += r.Suffer
		out[i].Resume += r.Resume
		out[i].Die = r.Die
		if r.ID != 0 {
			out[i].ID = r.ID
		}
		if r.DisplayID != 0 {
			out[i].DisplayID = r.DisplayID
		}
	}
	return out
}
