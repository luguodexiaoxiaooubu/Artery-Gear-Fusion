package storage

// ============================================================================
// t91 编队族：1002 改名 / 1004 替换 / 1006 查询预设 / 1008 预设改名。
//
// 三写同源：编队存档（playerFormations）与技能预设名（playerAutoSkillNames）
// 的唯一写入口收敛在本文件（沿 equip_owner / GrowthCommit 先例）。
// handler 只调本文件方法，禁止直写 map；1002/1004/6001/登录快照读同一份存档。
//
// 客户端语义依据（t31 档案，双真源 client_dump + work/device_lua_all）：
//   - FormationDataManager.SetSquadData :105：armorGirlId 是战姬实例 GUID
//     （trueID → AGDataManager.GetAGData 取 tableId），非表 ID。
//   - RequestCenter :204-222：1004 发送侧 squadName 恒填 ""（改名只走 1002），
//     isMain 恒 false，assist 原样透传。
//   - DataManager :1002-1019：1004 失败包走 SetData(msg)，故失败回包也须带
//     编队快照；成功侧 UI 用本地暂存转正（ConfirmFormationReplace）。
//   - TableSkillNameDataManager.AddData：默认 4 档预设（index 1-4，空名）。
// ============================================================================

import (
	"errors"
	"fmt"

	"server/model"
)

// ErrFormationNotFound 编队不存在（1002 改名目标缺失时 fail-closed）。
var ErrFormationNotFound = errors.New("formation squad not found")

// defaultFormationName 新建特殊编队（51+）时的默认名，与种子小队口径一致（store.go）。
func defaultFormationName(squadID int32) string {
	return fmt.Sprintf("小队%d", squadID)
}

// findFormationLocked 按 squadID 找编队；调用方须持有写锁或读锁。
func (s *Store) findFormationLocked(uid, squadID int32) *model.Formation {
	for _, f := range s.playerFormations[uid] {
		if f != nil && f.SquadID == squadID {
			return f
		}
	}
	return nil
}

// SetPlayerFormationsForTest 【仅测试】整体替换玩家编队（含置 nil 模拟上古缺队存档）。
// 生产代码禁止调用；替换后即持久化。
func (s *Store) SetPlayerFormationsForTest(uid int32, fms []*model.Formation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fms == nil {
		delete(s.playerFormations, uid)
	} else {
		s.playerFormations[uid] = fms
	}
	s.savePlayerLocked(uid)
}

// EnsureDefaultFormations 老档兼容（t4）：玩家编队缺失时幂等补齐 1~10 队
// （与 CreatePlayer 同口径：若缺失 1 队则填现有所持战姬、最多 5 个按既有顺序；
// 已有编队包括 51..54 / 61..64 / 71 一律保留不动；DefaultFormation<=0 或越界时置 1）。
// 返回是否发生补齐。仅供登录收敛点（10002）调用。
func (s *Store) EnsureDefaultFormations(uid int32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.players[uid]
	if !ok || p == nil {
		return false
	}

	existing := make(map[int32]*model.Formation, len(s.playerFormations[uid]))
	var extras []*model.Formation
	for _, f := range s.playerFormations[uid] {
		if f == nil || f.SquadID <= 0 {
			continue
		}
		if _, dup := existing[f.SquadID]; dup {
			continue
		}
		existing[f.SquadID] = f
		if f.SquadID > 10 {
			extras = append(extras, f)
		}
	}

	changed := false
	ags := s.playerArmorGirls[uid]
	ordered := make([]*model.Formation, 0, 10+len(extras))
	for i := int32(1); i <= 10; i++ {
		if f, exists := existing[i]; exists {
			ordered = append(ordered, f)
			continue
		}
		changed = true
		f := &model.Formation{
			SquadID:   i,
			SquadName: defaultFormationName(i),
			Slots:     []*model.FormationSlot{},
			Assist:    []int32{},
		}
		if i == 1 {
			for idx, ag := range ags {
				if ag == nil || idx >= 5 {
					continue
				}
				f.Slots = append(f.Slots, &model.FormationSlot{
					Position:       int32(idx + 1),
					ArmorGirlGUID:  ag.GUID,
					IsMain:         idx == 0,
					AutoSkillIndex: 0,
				})
			}
		}
		ordered = append(ordered, f)
	}
	ordered = append(ordered, extras...)

	if changed {
		s.playerFormations[uid] = ordered
	}
	if p.DefaultFormation <= 0 || p.DefaultFormation > 10 {
		p.DefaultFormation = 1
		changed = true
	}
	if changed {
		s.savePlayerLocked(uid)
	}
	return changed
}

// GetFormation 取单队编队（读）。返回内部引用，只读使用。
func (s *Store) GetFormation(uid, squadID int32) (*model.Formation, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	f := s.findFormationLocked(uid, squadID)
	return f, f != nil
}

// EnsureAndRenameFormation 实现 1002（已校验 squadID 合法的分支）：
// 若合法特殊队（如 51..54 / 61..64 / 71）尚未在存档中创建，则按需建空队并命名持久化，
// 避免客户端打开活动/肉鸽/三色塔编队直接改名时误报 ErrFormationNotFound。
func (s *Store) EnsureAndRenameFormation(uid, squadID int32, name string) error {
	if squadID <= 0 {
		return ErrFormationNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.findFormationLocked(uid, squadID)
	if f == nil {
		f = &model.Formation{
			SquadID:   squadID,
			SquadName: name,
			Slots:     []*model.FormationSlot{},
			Assist:    []int32{},
		}
		s.playerFormations[uid] = append(s.playerFormations[uid], f)
	} else {
		f.SquadName = name
	}
	s.savePlayerLocked(uid)
	return nil
}

// preserveSlotAutoSkillIndexes clones incoming slots and preserves the existing
// squad slot's valid AutoSkillIndex (1..MaxAutoSkillPlanID) by ArmorGirlGUID when
// the incoming 1004 request omits it (AutoSkillIndex == 0).
func preserveSlotAutoSkillIndexes(prevSlots, nextSlots []*model.FormationSlot) []*model.FormationSlot {
	prevAutoSkill := make(map[int32]int32, len(prevSlots))
	for _, old := range prevSlots {
		if old != nil && old.ArmorGirlGUID > 0 && validAutoSkillPlanID(old.AutoSkillIndex) {
			prevAutoSkill[old.ArmorGirlGUID] = old.AutoSkillIndex
		}
	}
	out := make([]*model.FormationSlot, 0, len(nextSlots))
	for _, sl := range nextSlots {
		if sl == nil {
			continue
		}
		cp := *sl
		if cp.AutoSkillIndex == 0 {
			if idx, ok := prevAutoSkill[cp.ArmorGirlGUID]; ok {
				cp.AutoSkillIndex = idx
			}
		}
		out = append(out, &cp)
	}
	return out
}

// ReplaceFormationSquad 实现 1004：按 squadID 整体替换 slots+assist。
//
//   - 队名保护：客户端 1004 发送侧 squadName 恒为空（改名只走 1002），
//     故 incoming 为空时保留原名；非空则视为显式改名并采用。
//   - 缺失编队（合法特殊队号 51+ 首次提交，如肉鸽 RogueDataManager :550）
//     按需创建，默认名与种子口径一致。
//   - 选择号继承：客户端 1004 不填槽位 autoSkillIndex（收到 0），原小队同 GUID
//     槽位若已设合法方案号（1..MaxAutoSkillPlanID）则继承保留，防止拖动换位清零选择。
//
// 返回值 created=true 表示新建。
func (s *Store) ReplaceFormationSquad(uid int32, squad *model.Formation) (*model.Formation, bool, error) {
	if squad == nil {
		return nil, false, errors.New("nil formation squad")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.findFormationLocked(uid, squad.SquadID)
	if f == nil {
		nf := &model.Formation{
			SquadID:   squad.SquadID,
			SquadName: squad.SquadName,
			Slots:     preserveSlotAutoSkillIndexes(nil, squad.Slots),
			Assist:    squad.Assist,
		}
		if nf.SquadName == "" {
			nf.SquadName = defaultFormationName(squad.SquadID)
		}
		if nf.Assist == nil {
			nf.Assist = []int32{}
		}
		s.playerFormations[uid] = append(s.playerFormations[uid], nf)
		s.savePlayerLocked(uid)
		return nf, true, nil
	}
	if squad.SquadName != "" {
		f.SquadName = squad.SquadName
	}
	f.Slots = preserveSlotAutoSkillIndexes(f.Slots, squad.Slots)
	f.Assist = squad.Assist
	if f.Assist == nil {
		f.Assist = []int32{}
	}
	s.savePlayerLocked(uid)
	return f, false, nil
}

// SetAutoSkillIndexName 实现 1008：按（战姬表ID，预设序号）持久化预设名。
// 客户端 UIAutoSettingCtrl :506 调用；成功后 UI 本地已乐观更新，回包仅 errorCode。
func (s *Store) SetAutoSkillIndexName(uid, tableID, index int32, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	byUID := s.playerAutoSkillNames[uid]
	if byUID == nil {
		byUID = make(map[int32]map[int32]string)
		s.playerAutoSkillNames[uid] = byUID
	}
	byTable := byUID[tableID]
	if byTable == nil {
		byTable = make(map[int32]string)
		byUID[tableID] = byTable
	}
	byTable[index] = name
	s.savePlayerLocked(uid)
}

// SetFormationSlotAutoSkillIndex 实现 1007 选择号落盘：把某小队中指定战姬
// 实例槽位的 AutoSkillIndex 置为客户端所选方案序号并持久化。
// 1007 SendSkill 每次保存方案都附带 squadId + autoSkillIndex（所选档位）；
// 只存方案不记选择号，重登后编队回读的槽位选择会回退。找不到队/槽位返回
// false，调用方不得因此 fail 整包（1007 主业是存方案）。
func (s *Store) SetFormationSlotAutoSkillIndex(uid, squadID, agGUID, index int32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.findFormationLocked(uid, squadID)
	if f == nil {
		return false
	}
	for _, sl := range f.Slots {
		if sl != nil && sl.ArmorGirlGUID == agGUID {
			sl.AutoSkillIndex = index
			s.savePlayerLocked(uid)
			return true
		}
	}
	return false
}

// SetPVPDefendSlotAutoSkillIndex 实现竞技场防守编队（squadId = -1）的 1007 选择号回写。
//
// 客户端 UIAutoSettingCtrl.SendSkill :1345-1347 在 JJC 防守设置面板里把 squadId 写成 -1，
// 方案本体照常落 AutoSkillPlans，但选择号必须写回 PVP.DefendSet 对应槽位
// （13001 保存防守编队时 DefendSet 存的 armorGirlId 就是战姬实例 GUID，与 1007 的
// agUniqId 同一身份）。找不到该槽位返回 false，调用方不得因此 fail 整包。
func (s *Store) SetPVPDefendSlotAutoSkillIndex(uid, agGUID, index int32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil {
		return false
	}
	ensureCombatLocked(player)
	pvp := EnsurePVPLocked(player)
	for _, sl := range pvp.DefendSet {
		if sl != nil && sl.ArmorGirlID == agGUID {
			sl.AutoSkillIndex = index
			s.savePlayerLocked(uid)
			return true
		}
	}
	return false
}

// GetAllAutoSkillNames 取该玩家**全部战姬**的预设名（uid → tableID → index → name 的深拷贝）。
//
// 供 10002 登录快照 agAutoSkillIndexNames(field 32) 使用：客户端重登后靠它恢复
// 玩家自定义的技能方案名。返回的 map 已与存档隔离，调用方可安全遍历。
// 未设置过任何名字时返回空 map（非 nil），调用方据空表下发空列表。
func (s *Store) GetAllAutoSkillNames(uid int32) map[int32]map[int32]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[int32]map[int32]string, len(s.playerAutoSkillNames[uid]))
	for tableID, byTable := range s.playerAutoSkillNames[uid] {
		names := make(map[int32]string, len(byTable))
		for idx, name := range byTable {
			names[idx] = name
		}
		out[tableID] = names
	}
	return out
}

// GetAutoSkillNames 取某战姬表ID的全部预设名（拷贝；缺失返回空 map）。
func (s *Store) GetAutoSkillNames(uid, tableID int32) map[int32]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[int32]string)
	for idx, name := range s.playerAutoSkillNames[uid][tableID] {
		out[idx] = name
	}
	return out
}
