package storage

// Batch 6B Wave2：GVG 模拟敌方公会的服务端支撑。
//
// 这里只做三件事：
//  1. 把 230020 提交的 ARMORGIRLFORMATION 编队解析成 6001 可消费的
//     「站位 -> 存档战姬 GUID」引用（GvgPendingAttackSlots）；
//  2. 把模拟守军的 GVGARMORGIRLINFO/ArenamaderobotData 转成 6013 的
//     敌方 NPC 战姬规格（BuildGvgShadowBattleSpecs）；
//  3. 记录/消费 6019 的 GVG 战斗结果（RecordGvgBattleResult /
//     ConsumeGvgBattleResult），供 HTTP 230030 精确读取。
//
// 所有读改写都在 store 锁内；返回的切片均为副本。

import (
	"log"
	"sort"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/game"
	"server/model"
	"server/pb"
)

func gvgCloneRaws(src [][]byte) [][]byte {
	if len(src) == 0 {
		return nil
	}
	out := make([][]byte, 0, len(src))
	for _, raw := range src {
		out = append(out, append([]byte(nil), raw...))
	}
	return out
}

// gvgLookupPendingAttack 按进攻者 UID 查找本公会中对应的进攻意图；
// 兼容尚未触发 ensureGvg 迁移的旧版单字段 PendingAttack（仅在 PendingAttacks 为空且归属明确时回退）。
func gvgLookupPendingAttack(g *model.GuildRecord, uid int32) *model.GuildGvgPendingAttack {
	if g == nil || g.Gvg == nil || uid <= 0 {
		return nil
	}
	if pa := g.Gvg.PendingAttacks[uid]; pa != nil {
		return pa
	}
	if len(g.Gvg.PendingAttacks) == 0 && g.Gvg.PendingAttack != nil {
		pa := g.Gvg.PendingAttack
		if pa.AttackerUID == uid || (pa.AttackerUID == 0 && (len(g.Members) == 1 || g.PresidentUID == uid)) {
			return pa
		}
	}
	return nil
}

// GvgPendingAttackSlots 读取本成员 230020 留下的进攻意图并解析出战编队。
//
// 过期/不存在/非本公会 -> ok=false，调用方必须 fail-closed（6001 回 5017），
// 绝不回退默认编队。
func (s *Store) GvgPendingAttackSlots(uid int32) ([]model.SquadSlotRef, int32, bool) {
	if s == nil || uid <= 0 {
		return nil, 0, false
	}
	var (
		raws     [][]byte
		target   int32
		fleetPos int32
		expireAt int64
		ok       bool
	)
	s.GuildRead(func(w *GuildWorld) {
		g := w.GuildOf(uid)
		pa := gvgLookupPendingAttack(g, uid)
		if pa == nil {
			return
		}
		if pa.ExpireAt > 0 && pa.ExpireAt < time.Now().Unix() {
			log.Printf("[GUILDGVG] 进攻意图已过期 uid=%d target=%d fleet=%d expire=%d", uid, pa.TargetUID, pa.FleetPos, pa.ExpireAt)
			return
		}
		raws = gvgCloneRaws(pa.ArmorGirlSet1)
		target = pa.TargetUID
		fleetPos = pa.FleetPos
		expireAt = pa.ExpireAt
		ok = true
	})
	if !ok {
		return nil, 0, false
	}

	slots := make([]model.SquadSlotRef, 0, len(raws))
	usedPos := make(map[int32]bool, len(raws))
	usedGUID := make(map[int32]bool, len(raws))
	for _, raw := range raws {
		var f pb.ArmorGirlFormation
		if err := (proto.UnmarshalOptions{AllowPartial: true}).Unmarshal(raw, &f); err != nil {
			continue
		}
		pos := f.GetPosition()
		guid := f.GetArmorGirlId()
		if pos <= 0 || pos > 8 || guid <= 0 || usedPos[pos] || usedGUID[guid] {
			continue
		}
		usedPos[pos] = true
		usedGUID[guid] = true
		slots = append(slots, model.SquadSlotRef{Position: pos, GUID: guid})
	}
	if len(slots) == 0 {
		log.Printf("[GUILDGVG] 进攻意图无可解析编队 uid=%d target=%d fleet=%d expire=%d", uid, target, fleetPos, expireAt)
		return nil, 0, false
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i].Position < slots[j].Position })
	return slots, fleetPos, true
}

// BuildGvgShadowBattleSpecsForWave 按 230020 的目标守卫构造指定波次（wave=1 一队 / wave=2 二队）
// 的 6013 敌方 NPC 战姬规格（原版 3v3 契约：每队最多 3 人，战斗引擎内站位归一到 1..4）。
//
// 真值链：PendingAttacks[uid].TargetUID -> ShadowSquads[target].Set1/Set2 + ShadowRobotIDs
// -> ArenamaderobotData（等级/星级/觉醒/军衔/技能等级）-> game.BuildArmorGirlInfo
// （与客户端养成面板同源）。若老存档没有 ShadowRobotIDs，则退化为从已保存的
// GVGARMORGIRLINFO 还原基础字段（无军衔/技能等级），仍保证是可渲染的真实 AG。
func (s *Store) BuildGvgShadowBattleSpecsForWave(uid int32, wave int32) []*CatBallBattleUnitSpec {
	if s == nil || uid <= 0 || (wave != 1 && wave != 2) {
		return nil
	}
	var (
		target   int32
		fleetPos int32
		rowIDs   map[int32]int32
		rawUnits [][]byte
		ok       bool
	)
	s.GuildRead(func(w *GuildWorld) {
		g := w.GuildOf(uid)
		pa := gvgLookupPendingAttack(g, uid)
		if pa == nil {
			return
		}
		if pa.ExpireAt > 0 && pa.ExpireAt < time.Now().Unix() {
			return
		}
		sq := g.Gvg.ShadowSquads[pa.TargetUID]
		if sq == nil {
			return
		}
		target = pa.TargetUID
		fleetPos = pa.FleetPos
		if wave == 1 {
			rawUnits = gvgCloneRaws(sq.Set1)
		} else {
			rawUnits = gvgCloneRaws(sq.Set2)
		}
		if len(sq.ShadowRobotIDs) > 0 {
			rowIDs = make(map[int32]int32, len(sq.ShadowRobotIDs))
			for pos, id := range sq.ShadowRobotIDs {
				rowIDs[pos] = id
			}
		}
		ok = true
	})
	if !ok {
		log.Printf("[GUILDGVG] 6013 无模拟守军可构造 uid=%d wave=%d（缺 PendingAttack/ShadowSquads）", uid, wave)
		return nil
	}

	cfg := config.GetConfigManager()
	if cfg == nil {
		return nil
	}

	type parsedUnit struct {
		origPos   int32
		combatPos int32
		gi        *pb.GvgArmorGirlInfo
	}
	parsed := make([]parsedUnit, 0, len(rawUnits))
	seenCombatPos := make(map[int32]bool, 4)
	for _, raw := range rawUnits {
		gi := &pb.GvgArmorGirlInfo{}
		if err := (proto.UnmarshalOptions{AllowPartial: true}).Unmarshal(raw, gi); err != nil {
			continue
		}
		origPos := gi.GetPos()
		tableID := gi.GetTableId()
		if tableID <= 0 || origPos <= 0 || origPos > 8 {
			continue
		}
		combatPos := origPos
		if wave == 1 {
			if origPos > 4 {
				continue
			}
		} else {
			if origPos >= 5 && origPos <= 8 {
				combatPos = origPos - 4
			} else if origPos < 1 || origPos > 4 {
				continue
			}
		}
		if seenCombatPos[combatPos] {
			continue
		}
		seenCombatPos[combatPos] = true
		parsed = append(parsed, parsedUnit{
			origPos:   origPos,
			combatPos: combatPos,
			gi:        gi,
		})
	}
	sort.SliceStable(parsed, func(i, j int) bool { return parsed[i].combatPos < parsed[j].combatPos })
	// 严格遵守原版 GVG 3v3 上限（即便遇到未迁移的老 4+4 存档也只取前 3 人）。
	if len(parsed) > 3 {
		parsed = parsed[:3]
	}

	specs := make([]*CatBallBattleUnitSpec, 0, len(parsed))
	for _, u := range parsed {
		tableID := u.gi.GetTableId()
		agCfg, hasCfg := cfg.GetArmorGirl(tableID)
		if !hasCfg || agCfg == nil || agCfg.ShowAG == 0 {
			log.Printf("[GUILDGVG] 模拟守军跳过不可渲染战姬 target=%d wave=%d pos=%d table=%d", target, wave, u.origPos, tableID)
			continue
		}

		level := u.gi.GetLevel()
		star := u.gi.GetStar()
		awake := u.gi.GetAwake()
		rank := int32(0)
		var skills []*model.ArmorGirlSkill
		if made, hasMade := arenaMadeRobotForPos(rowIDs, u.origPos, cfg); hasMade {
			level = made.AgLevel
			star = made.AgStar
			awake = made.AgAwake
			rank = made.AgRank
			skills = gvgShadowSkills(agCfg, made)
		} else if made, hasMade := arenaMadeRobotForPos(rowIDs, u.combatPos, cfg); hasMade && wave == 2 {
			level = made.AgLevel
			star = made.AgStar
			awake = made.AgAwake
			rank = made.AgRank
			skills = gvgShadowSkills(agCfg, made)
		}
		if level <= 0 {
			level = 1
		}
		if star <= 0 {
			star = 1
		}

		ag := &model.ArmorGirl{
			GUID:       config.GuildGvgShadowUnitGUIDBase + u.origPos*100000 + tableID,
			TableID:    tableID,
			Level:      level,
			Star:       star,
			AwakeLevel: awake,
			Rank:       rank,
			Skills:     skills,
		}
		info := game.BuildArmorGirlInfo(ag, game.AttrDeps{})
		if info == nil || info.GetTableId() <= 0 || info.GetLastAttrs() == nil {
			continue
		}
		specs = append(specs, &CatBallBattleUnitSpec{
			Position: u.combatPos,
			AgInfo:   info,
		})
	}
	if len(specs) == 0 {
		log.Printf("[GUILDGVG] 6013 模拟守军规格为空 uid=%d target=%d fleet=%d wave=%d", uid, target, fleetPos, wave)
		return nil
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Position < specs[j].Position })
	log.Printf("[GUILDGVG] 6013 模拟守军 uid=%d target=%d fleet=%d wave=%d units=%d", uid, target, fleetPos, wave, len(specs))
	return specs
}

func arenaMadeRobotForPos(rowIDs map[int32]int32, pos int32, cfg *config.ConfigManager) (*config.ArenaMadeRobotConfig, bool) {
	if len(rowIDs) == 0 || cfg == nil {
		return nil, false
	}
	made, ok := cfg.ArenaMadeRobot(rowIDs[pos])
	if !ok || made == nil || made.ArmorGirlID <= 0 {
		return nil, false
	}
	return made, true
}

func gvgShadowSkills(agCfg *config.ArmorGirlConfig, made *config.ArenaMadeRobotConfig) []*model.ArmorGirlSkill {
	if agCfg == nil || made == nil || len(agCfg.SkillInfo) == 0 {
		return nil
	}
	out := make([]*model.ArmorGirlSkill, 0, len(agCfg.SkillInfo))
	for i, id := range agCfg.SkillInfo {
		if id <= 0 {
			continue
		}
		lv := int32(1)
		if i < len(made.SkillLevel) && made.SkillLevel[i] > 0 {
			lv = made.SkillLevel[i]
		}
		out = append(out, &model.ArmorGirlSkill{ID: id, Level: lv})
	}
	return out
}

// RecordGvgBattleResult 由 6019 调用，记录本场真实结果（覆盖上一场）。
func (s *Store) RecordGvgBattleResult(uid int32, result model.GvgBattleResult) {
	if s == nil || uid <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gvgBattleResults == nil {
		s.gvgBattleResults = make(map[int32]*model.GvgBattleResult)
	}
	cp := result
	if cp.At == 0 {
		cp.At = time.Now().Unix()
	}
	s.gvgBattleResults[uid] = &cp
	log.Printf("[GUILDGVG] 6019 记录本场结果 uid=%d win=%v draw=%v battle=%d wave=%d team1=%v team2=%v",
		uid, cp.Win, cp.Draw, cp.BattleID, cp.Wave, cp.Team1Alive, cp.Team2Alive)
}

// ConsumeGvgBattleResult 由 230030 调用，原子读取并清空本场结果。
func (s *Store) ConsumeGvgBattleResult(uid int32) (model.GvgBattleResult, bool) {
	if s == nil || uid <= 0 {
		return model.GvgBattleResult{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, ok := s.gvgBattleResults[uid]
	if !ok || res == nil {
		return model.GvgBattleResult{}, false
	}
	delete(s.gvgBattleResults, uid)
	return *res, true
}

// DiscardGvgRoundState 丢弃某 uid 尚未结算的 GVG 局内残留：
// 6019 写入的 GvgBattleResult 与本场伤害遥测。
//
// 调用点：230020 开新局（CreateBattleSessionForChoice 锁内）与 230030 isQuit。
// 两者都必须保证「上一局的结果/遥测绝不劫持下一局」，否则未跑 6019 的
// 230030 会读到上一局的胜利与伤害白拿积分/奖章并误扣据点血量。
func (s *Store) DiscardGvgRoundState(uid int32) {
	if s == nil || uid <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.discardGvgRoundStateLocked(uid)
}

// discardGvgRoundStateLocked 是 DiscardGvgRoundState 的持锁实现。
//
// 只清 GVG 关卡（23999998）的遥测，避免误伤同 uid 其他玩法的战斗遥测；
// 结果槽位按 uid 单值存放，直接删除即可。
//
// Caller must hold s.mu.
func (s *Store) discardGvgRoundStateLocked(uid int32) {
	if s == nil || uid <= 0 {
		return
	}
	_, hadResult := s.gvgBattleResults[uid]
	if s.gvgBattleResults != nil {
		delete(s.gvgBattleResults, uid)
	}
	hadTelemetry := false
	if tel := s.battleTelemetry[uid]; tel != nil && tel.SectionID == config.GuildGvgBattleSectionID {
		delete(s.battleTelemetry, uid)
		hadTelemetry = true
	}
	if hadResult || hadTelemetry {
		log.Printf("[GUILDGVG] 丢弃上一局残留 uid=%d result=%v telemetry=%v", uid, hadResult, hadTelemetry)
	}
}
