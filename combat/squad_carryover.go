package combat

import (
	"fmt"
	"log"
	"sort"
	"time"

	"google.golang.org/protobuf/proto"

	"server/pb"
)

// SkillCDCarryover 记录单个技能槽在跨遇敌点续战时需要继承的冷却状态。
// 按 (Slot, OverviewID) 精确匹配，避免形态切换或配置变动时将冷却误套到其他技能。
type SkillCDCarryover struct {
	Slot       int32
	OverviewID int32
	CurrentCD  int32
}

// UnitCarryover 记录单名玩家战姬在同一张走图关卡内跨遇敌点延续的战斗状态。
type UnitCarryover struct {
	Position            int32
	TableID             int32
	GUID                int32
	HP                  int32
	MaxHP               int32
	CP                  int32
	IsDead              bool
	Weary               int32
	HasRejectionBuff    bool
	HasStartedFirstTurn bool
	T103HPSynced        int32
	SkillCDs            []SkillCDCarryover
}

// SquadCarryoverSnapshot 承载同图跨坐标遇敌点的整队续战快照。
// 严格绑定 SectionID + PlaySessionID + BattleType，防止跨关或跨轮污染。
type SquadCarryoverSnapshot struct {
	Encounter        *EncounterSnapshot
	SectionID        int32
	PlaySessionID    string
	BattleType       int32
	RejectionEnabled bool
	SupportEnabled   bool
	SupportPt        int32
	SupportMax       int32
	Units            map[int32]*UnitCarryover
	T216LevelDone    []t216StartStampKey
}

// HasAliveUnit 返回快照中是否至少有一名存活战姬。
func (s *SquadCarryoverSnapshot) HasAliveUnit() bool {
	if s == nil || len(s.Units) == 0 {
		return false
	}
	for _, u := range s.Units {
		if u != nil && !u.IsDead && u.HP > 0 {
			return true
		}
	}
	return false
}

// DeadPositions 返回快照中已阵亡的站位集合副本。
func (s *SquadCarryoverSnapshot) DeadPositions() map[int32]bool {
	if s == nil || len(s.Units) == 0 {
		return nil
	}
	var dead map[int32]bool
	for pos, u := range s.Units {
		if u != nil && (u.IsDead || u.HP <= 0) {
			if dead == nil {
				dead = make(map[int32]bool, 4)
			}
			dead[pos] = true
		}
	}
	return dead
}

// PlayerDeadPositions 返回当前战斗引擎中我方已阵亡的站位集合副本。
func (e *CombatEngine) PlayerDeadPositions() map[int32]bool {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	var dead map[int32]bool
	for pos, f := range e.Players {
		if f != nil && f.IsDead {
			if dead == nil {
				dead = make(map[int32]bool, 4)
			}
			dead[pos] = true
		}
	}
	return dead
}

// ExportSquadCarryover 从刚结束的战斗引擎中导出玩家小队续战快照。
// 必须在 ClearBuffs 之前调用，以便准确捕获永久排异减益 RejectionBuffStateID(50503000)。
func ExportSquadCarryover(e *CombatEngine, sectionID int32, playSessionID string) *SquadCarryoverSnapshot {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()

	units := make(map[int32]*UnitCarryover, len(e.Players))
	for pos := int32(1); pos <= 4; pos++ {
		f, ok := e.Players[pos]
		if !ok || f == nil {
			continue
		}
		isDead := f.IsDead || f.HP <= 0
		hp := f.HP
		cp := f.CP
		if isDead {
			hp = 0
			cp = 0
		} else {
			if cp < 0 {
				cp = 0
			}
			if f.BaseCP > 0 && cp > f.BaseCP {
				cp = f.BaseCP
			}
		}

		slots := make([]int32, 0, len(f.Skills))
		for slot := range f.Skills {
			slots = append(slots, slot)
		}
		sortInt32s(slots)
		cds := make([]SkillCDCarryover, 0, len(slots))
		for _, slot := range slots {
			sk := f.Skills[slot]
			if sk == nil || sk.OverviewID <= 0 {
				continue
			}
			cd := sk.CurrentCD
			if cd < 0 {
				cd = 0
			}
			cds = append(cds, SkillCDCarryover{
				Slot:       slot,
				OverviewID: sk.OverviewID,
				CurrentCD:  cd,
			})
		}

		units[pos] = &UnitCarryover{
			Position:            pos,
			TableID:             f.ID,
			GUID:                f.GUID,
			HP:                  hp,
			MaxHP:               f.MaxHP,
			CP:                  cp,
			IsDead:              isDead,
			Weary:               f.Weary,
			HasRejectionBuff:    !isDead && f.HasBuff(RejectionBuffStateID),
			HasStartedFirstTurn: f.hasStartedFirstTurn,
			T103HPSynced:        f.t103HPSynced,
			SkillCDs:            cds,
		}
	}
	if len(units) == 0 {
		return nil
	}

	var levelDone []t216StartStampKey
	for key := range e.t216BSDone {
		if key.scope == 'b' {
			levelDone = append(levelDone, key)
		}
	}
	sort.Slice(levelDone, func(i, j int) bool {
		if levelDone[i].actor != levelDone[j].actor {
			return levelDone[i].actor < levelDone[j].actor
		}
		if levelDone[i].skillID != levelDone[j].skillID {
			return levelDone[i].skillID < levelDone[j].skillID
		}
		return levelDone[i].wave < levelDone[j].wave
	})

	e.traceEncounterSupportLocked("export", sectionID)
	return &SquadCarryoverSnapshot{
		Encounter:        e.captureEncounterLocked(),
		SectionID:        sectionID,
		PlaySessionID:    playSessionID,
		BattleType:       e.BattleType,
		RejectionEnabled: e.rejectionEnabled,
		SupportEnabled:   e.supportEnabled,
		SupportPt:        e.supportPt,
		SupportMax:       e.supportMax,
		Units:            units,
		T216LevelDone:    levelDone,
	}
}

func carryoverMatchesFighter(cu *UnitCarryover, f *CombatFighter) bool {
	if cu == nil || f == nil {
		return false
	}
	if cu.TableID > 0 && f.ID > 0 && cu.TableID != f.ID {
		return false
	}
	if cu.GUID > 0 && f.GUID > 0 && cu.GUID != f.GUID {
		return false
	}
	return true
}

func lookupCarryoverUnit(carryover *SquadCarryoverSnapshot, f *CombatFighter) *UnitCarryover {
	if carryover == nil || f == nil {
		return nil
	}
	if cu := carryover.Units[f.Position]; carryoverMatchesFighter(cu, f) {
		return cu
	}
	for pos := int32(1); pos <= 4; pos++ {
		if cu := carryover.Units[pos]; cu != nil && cu.GUID > 0 && cu.GUID == f.GUID && (cu.TableID <= 0 || cu.TableID == f.ID) {
			return cu
		}
	}
	return nil
}

// NewCombatEngineFromSquadWithCarryover 在构造新遇敌点的战斗引擎时，将同图上一战的
// 存活/阵亡、血量、CP、技能 CD 及关卡级一次性被动标记在被动挂载与开战被动派发之前精确恢复。
//
// 这样可同时避免：
//  1. 阵亡单位触发或吃到 AttachPassiveSkills / OnBattleStartPassivesLocked；
//  2. 关卡级一次性基础能量（t216 scope='b'）与 15009302 生命比例同步重复生效。
//
// Weary 与 SupportPt 会被随后的 SetRejectionEnabled / ConfigureSupport 重算，
// 调用方须在这两者之后再调用 ApplyPostConfigCarryover 完成最终恢复。
func NewCombatEngineFromSquadWithCarryover(sessionID string, battleID int32, uid int32, snap *SquadInput, carryover *SquadCarryoverSnapshot) *CombatEngine {
	if snap == nil || len(snap.Units) == 0 || carryover == nil || len(carryover.Units) == 0 || !carryover.HasAliveUnit() {
		return NewCombatEngineFromSquad(sessionID, battleID, uid, snap)
	}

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

	side := snap.Side
	if side == "" {
		side = e.playerSide
	}

	if len(carryover.T216LevelDone) > 0 {
		e.t216BSDone = make(map[t216StartStampKey]bool, len(carryover.T216LevelDone))
		for _, key := range carryover.T216LevelDone {
			if key.scope == 'b' {
				e.t216BSDone[key] = true
			}
		}
	}

	preDead := make(map[int32]bool, 4)
	for i, u := range snap.Units {
		if u == nil {
			continue
		}
		pos := int32(i + 1)
		f := buildSquadFighter(u, pos, side)
		if f == nil {
			continue
		}
		if cu := lookupCarryoverUnit(carryover, f); cu != nil {
			if cu.IsDead || cu.HP <= 0 {
				f.IsDead = true
				f.HP = 0
				f.CP = 0
				f.Shield = 0
				f.Proceeding = 0
				preDead[pos] = true
			} else {
				f.t103HPSynced = cu.T103HPSynced
				f.hasStartedFirstTurn = cu.HasStartedFirstTurn
				f.Weary = cu.Weary
				hp := cu.HP
				if hp < 1 {
					hp = 1
				}
				f.HP = hp
				cp := cu.CP
				if cp < 0 {
					cp = 0
				}
				if f.BaseCP > 0 && cp > f.BaseCP {
					cp = f.BaseCP
				}
				f.CP = cp
				for _, scd := range cu.SkillCDs {
					if scd.CurrentCD < 0 {
						continue
					}
					if sk := f.Skills[scd.Slot]; sk != nil && sk.OverviewID == scd.OverviewID {
						sk.CurrentCD = scd.CurrentCD
					}
				}
			}
		}
		e.Players[pos] = f
	}

	e.InitWave(battleID)
	// 被动装配跳过 f.IsDead 单位；存活单位保留 t103HPSynced，不重复放大血量。
	if n := e.AttachPassiveSkills(); n > 0 {
		log.Printf("[COMBAT] 被动装配(续战) battleId=%d 挂载 %d 条（配表 lvNPassive）", battleID, n)
	}

	e.mu.Lock()
	e.initTeamProceedingLocked(side)
	for pos := int32(1); pos <= 4; pos++ {
		if !preDead[pos] {
			continue
		}
		if p := e.Players[pos]; p != nil {
			p.IsDead = true
			p.HP = 0
			p.CP = 0
			p.Shield = 0
			p.Proceeding = 0
		}
	}
	e.SkillFWInstallLiveBattleLocked()
	// A-08：若快照已激活排异减益 50503000，须在 OnBattleStartPassivesLocked 之前预先挂载，
	// 保证开战护盾/被动按排异后的有效攻/血结算（ApplyPostConfigCarryover 保持幂等并在禁用时回滚）。
	if carryover != nil && carryover.RejectionEnabled {
		for pos := int32(1); pos <= 4; pos++ {
			p := e.Players[pos]
			if p == nil || p.IsDead || preDead[pos] {
				continue
			}
			if cu := lookupCarryoverUnit(carryover, p); cu != nil && cu.HasRejectionBuff && !p.HasBuff(RejectionBuffStateID) {
				spec := PercentBuffSpec(RejectionBuffStateID, 0, -500, -500, -500, "rejection")
				e.applyBuffLocked(p.Side, p.Position, spec)
			}
		}
	}
	if !e.resumeEncounterStatusesLocked(carryover.Encounter) {
		e.OnBattleStartPassivesLocked()
	}
	// 防御性收口：确保开战前已阵亡的单位不会被任何开战被动误复活或写回进度，存活单位血量不越有效上限。
	for pos := int32(1); pos <= 4; pos++ {
		p := e.Players[pos]
		if p == nil {
			continue
		}
		if preDead[pos] {
			p.IsDead = true
			p.HP = 0
			p.CP = 0
			p.Shield = 0
			p.Proceeding = 0
			continue
		}
		if !p.IsDead {
			maxHP := p.EffectiveMaxHP()
			if maxHP <= 0 {
				maxHP = p.MaxHP
			}
			if maxHP > 0 && p.HP > maxHP {
				p.HP = maxHP
			}
			if p.HP < 1 {
				p.HP = 1
			}
		}
	}
	e.mu.Unlock()
	e.RefreshSkillListPb()
	e.logSkillLoadout()

	parts := make([]string, 0, len(e.Players))
	for pos := int32(1); pos <= 4; pos++ {
		if p, ok := e.Players[pos]; ok && p != nil {
			parts = append(parts, fmt.Sprintf("#%d %s(table%d) Lv%d hp%d/%d cp%d dead=%v",
				p.Position, p.Name, p.ID, p.Level, p.HP, p.MaxHP, p.CP, p.IsDead))
		}
	}
	log.Printf("[COMBAT] 引擎=续战编队快照 battleId=%d uid=%d 出战 %d 人: %s",
		battleID, uid, len(e.Players), joinWithComma(parts))

	return e
}

// ApplyPostConfigCarryover 在 SetRejectionEnabled 与 ConfigureSupport 之后恢复
// 义肢排异（Weary + 永久排异减益 50503000）以及支援能量（SupportPt）。
func (e *CombatEngine) ApplyPostConfigCarryover(carryover *SquadCarryoverSnapshot) {
	if e == nil || carryover == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	if !e.wearyFrozen && e.rejectionEnabled && carryover.RejectionEnabled {
		for pos := int32(1); pos <= 4; pos++ {
			f := e.Players[pos]
			if f == nil {
				continue
			}
			cu := lookupCarryoverUnit(carryover, f)
			if cu == nil {
				continue
			}
			f.Weary = cu.Weary
			if !f.IsDead && cu.HasRejectionBuff && !f.HasBuff(RejectionBuffStateID) {
				spec := PercentBuffSpec(RejectionBuffStateID, 0, -500, -500, -500, "rejection")
				e.applyBuffLocked(f.Side, f.Position, spec)
			}
		}
	} else if carryover.RejectionEnabled {
		for pos := int32(1); pos <= 4; pos++ {
			if f := e.Players[pos]; f != nil && f.HasBuff(RejectionBuffStateID) {
				e.removeFighterBuffsLocked(f, "carryover_rejection_disabled", func(b *CombatBuff) bool {
					return b.StateID == RejectionBuffStateID
				})
			}
		}
	}

	if e.supportEnabled && carryover.SupportEnabled {
		pt := carryover.SupportPt
		if pt < 0 {
			pt = 0
		}
		if e.supportMax > 0 && pt > e.supportMax {
			pt = e.supportMax
		}
		beforePt := e.supportPt
		e.supportPt = pt
		e.restoreEncounterSupportLocked(carryover.Encounter)
		e.observeSupportLocked("resume", beforePt)
	}
	e.traceEncounterSupportLocked("resume", carryover.SectionID)
}

// Support configuration is logged before the carryover is applied. Record
// the actual state at both boundaries without identifiers from the session.
func (e *CombatEngine) traceEncounterSupportLocked(phase string, sectionID int32) {
	if !e.supportEnabled {
		return
	}
	var active []int32
	for _, u := range e.supportUnits {
		if u != nil && u.Active {
			active = append(active, u.SupportID)
		}
	}
	log.Printf("[COMBAT] encounter=%s section=%d battle=%d round=%d support=%v energy=%d/%d nextStrike=%d", phase, sectionID, e.BattleID, e.Round, active, e.supportPt, e.supportMax, e.supportNextStrikeRound)
}

func rejectionOnlyBuffStateBag(side UnitSide, pos int32, hasRejection bool) *pb.UnitBuffStateDataBag {
	bag := EmptyBuffStateBag(side, pos)
	if hasRejection {
		bag.Bufflist = append(bag.Bufflist, newBuffStateItem(RejectionBuffStateID, 0, false))
	}
	return bag
}

func matchFighterForBattleArmorGirl(e *CombatEngine, bag *pb.BattleArmorGirl) *CombatFighter {
	if e == nil || bag == nil {
		return nil
	}
	pos := int32(0)
	var agTableID, agGUID int32
	if bag.GetAg() != nil {
		pos = bag.GetAg().GetPos()
		agTableID = bag.GetAg().GetId()
	}
	if pos == 0 {
		pos = bag.GetPosition()
	}
	if bag.GetBase() != nil {
		agGUID = bag.GetBase().GetId()
		if agTableID == 0 {
			agTableID = bag.GetBase().GetTableId()
		}
	}
	if f := e.Players[pos]; f != nil {
		if (agTableID == 0 || f.ID == 0 || f.ID == agTableID) && (agGUID == 0 || f.GUID == 0 || f.GUID == agGUID) {
			return f
		}
	}
	for p := int32(1); p <= 4; p++ {
		if f := e.Players[p]; f != nil && agGUID > 0 && f.GUID == agGUID {
			return f
		}
	}
	for p := int32(1); p <= 4; p++ {
		if f := e.Players[p]; f != nil && agTableID > 0 && f.ID == agTableID {
			return f
		}
	}
	return nil
}

func syncSkillListPbFromFighter(f *CombatFighter, dst []*pb.SkillInfoDataBag) []*pb.SkillInfoDataBag {
	if f == nil || len(f.Skills) == 0 {
		return dst
	}
	if len(dst) == 0 && len(f.SkillListPb) > 0 {
		return cloneSkillListPb(f.SkillListPb)
	}
	for _, skPb := range dst {
		if skPb == nil {
			continue
		}
		var matched *CombatSkill
		if sk := f.Skills[skPb.GetPos()]; sk != nil && (skPb.GetSkillovid() == 0 || sk.OverviewID == skPb.GetSkillovid()) {
			matched = sk
		} else if ov := skPb.GetSkillovid(); ov > 0 {
			for _, slot := range skillFWLiveFighterSlots(f) {
				sk := f.Skills[slot]
				if sk != nil && sk.OverviewID == ov {
					matched = sk
					break
				}
			}
		}
		if matched != nil {
			cd := matched.CurrentCD
			if cd < 0 {
				cd = 0
			}
			skPb.Cd = proto.Int32(cd)
		}
	}
	return dst
}

// BuildBattleEndSquad 克隆进图编队快照，并用当前引擎的战后真实 HP/CP/CD/阵亡/排异覆盖，
// 供 6021 BattleEnd_S2C_Push 下发。绝不修改入参 baseSquad 本体。
// 须在 ClearBuffs 之前调用，以保留永久排异状态 50503000 供地图详情 UI 展示。
func BuildBattleEndSquad(baseSquad *pb.BattleSquad, e *CombatEngine) *pb.BattleSquad {
	if baseSquad == nil {
		return nil
	}
	out := proto.Clone(baseSquad).(*pb.BattleSquad)
	if e == nil {
		return out
	}

	e.mu.RLock()
	defer e.mu.RUnlock()

	for _, bag := range out.GetArmorGirls() {
		if bag == nil || bag.GetAg() == nil {
			continue
		}
		f := matchFighterForBattleArmorGirl(e, bag)
		if f == nil {
			continue
		}
		ag := bag.GetAg()
		isDead := f.IsDead || f.HP <= 0
		bag.IsDied = proto.Bool(isDead)
		ag.Shield = proto.Int32(0)
		ag.Weary = proto.Int32(f.Weary)
		if isDead {
			ag.Hp = proto.Int32(0)
			ag.Cp = proto.Int32(0)
			ag.Life = proto.Int32(0)
			ag.Showbufflist = EmptyBuffStateBag(f.Side, f.Position)
		} else {
			ag.Hp = proto.Int32(f.HP)
			if f.MaxHP > 0 {
				ag.Maxhp = proto.Int32(f.MaxHP)
			}
			cp := f.CP
			if cp < 0 {
				cp = 0
			}
			if f.BaseCP > 0 && cp > f.BaseCP {
				cp = f.BaseCP
			}
			ag.Cp = proto.Int32(cp)
			ag.Life = proto.Int32(fighterLife(f))
			ag.Showbufflist = rejectionOnlyBuffStateBag(f.Side, f.Position, f.HasBuff(RejectionBuffStateID))
		}
		ag.Skilllist = syncSkillListPbFromFighter(f, ag.Skilllist)
	}
	return out
}

// ApplyCarryoverToBattleSquad 将续战快照覆盖到一份克隆后的 BattleSquad 上，
// 供同局重连 6001 EnterSection_S2C.Info.Squad 还原地图小队当前状态。
func ApplyCarryoverToBattleSquad(baseSquad *pb.BattleSquad, carryover *SquadCarryoverSnapshot) *pb.BattleSquad {
	if baseSquad == nil || carryover == nil || len(carryover.Units) == 0 {
		return baseSquad
	}
	out := proto.Clone(baseSquad).(*pb.BattleSquad)
	for _, bag := range out.GetArmorGirls() {
		if bag == nil || bag.GetAg() == nil {
			continue
		}
		ag := bag.GetAg()
		pos := ag.GetPos()
		if pos == 0 {
			pos = bag.GetPosition()
		}
		cu := carryover.Units[pos]
		if cu == nil {
			continue
		}
		if cu.TableID > 0 && ag.GetId() > 0 && cu.TableID != ag.GetId() {
			continue
		}
		if cu.GUID > 0 && bag.GetBase() != nil && bag.GetBase().GetId() > 0 && cu.GUID != bag.GetBase().GetId() {
			continue
		}
		isDead := cu.IsDead || cu.HP <= 0
		bag.IsDied = proto.Bool(isDead)
		ag.Shield = proto.Int32(0)
		ag.Weary = proto.Int32(cu.Weary)
		side := UnitSide(ag.GetSide())
		if isDead {
			ag.Hp = proto.Int32(0)
			ag.Cp = proto.Int32(0)
			ag.Life = proto.Int32(0)
			ag.Showbufflist = EmptyBuffStateBag(side, pos)
		} else {
			ag.Hp = proto.Int32(cu.HP)
			if cu.MaxHP > 0 {
				ag.Maxhp = proto.Int32(cu.MaxHP)
			}
			ag.Cp = proto.Int32(cu.CP)
			ag.Life = proto.Int32(1)
			ag.Showbufflist = rejectionOnlyBuffStateBag(side, pos, cu.HasRejectionBuff)
			carryover.projectEncounterPlayer(ag, cu, side, pos)
		}
		for _, skPb := range ag.Skilllist {
			if skPb == nil {
				continue
			}
			for _, scd := range cu.SkillCDs {
				if skPb.GetPos() == scd.Slot && (skPb.GetSkillovid() == 0 || skPb.GetSkillovid() == scd.OverviewID) {
					skPb.Cd = proto.Int32(scd.CurrentCD)
					break
				}
			}
		}
	}
	return out
}

// BuildBattleEndSupportEnergy 构造 6021 BattleEnd_S2C_Push 的 Energy 列表：
// 携带真实战后支援点数 e.supportPt 与已配置的支援战姬列表，Used 清空（回图后支援离场）。
func (e *CombatEngine) BuildBattleEndSupportEnergy() []*pb.SupportGirlEnergy {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()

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
	}
	return []*pb.SupportGirlEnergy{entry}
}

func (s *SquadCarryoverSnapshot) projectEncounterPlayer(ag *pb.CombatUnitDataBag, cu *UnitCarryover, side UnitSide, pos int32) {
	if s.Encounter == nil {
		return
	}
	p, ok := s.Encounter.Players[pos]
	if !ok || p.ID != cu.TableID || p.GUID != cu.GUID {
		return
	}
	var buffs []*CombatBuff
	for _, v := range p.Statuses {
		buffs = append(buffs, v.copyBuff())
	}
	f := &CombatFighter{ID: p.ID, Side: side, Position: pos, Buffs: buffs, supportRogueShields: p.SupportShields}
	ag.Shield = proto.Int32(p.Shield)
	ag.Showbufflist = showBufflistFor(f)
}
