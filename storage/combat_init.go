package storage

import (
	"log"
	"sort"

	"server/game"
	"server/model"
	"server/pb"
)

// ============================================================================
// 战斗效能（ag.combat）唯一权威口径（t107）
//
// 客户端所有"战力"显示都直接读 agData.combat（UIEquipChangeCtrl.lua:586-588、
// UIAGInfo/*Ctrl.lua、猫球编队求和），并且把它当换装差值的基准
// （UIEquipChangeCtrl.lua:259-260：delta = CountFightValue(newAttr, level) - ag.combat）。
// 因此服务端必须保证：落盘的 combat 与同一份装配算出来的 lastAttrs 同源，
// 否则客户端算出的 +XXX 会系统性偏移。
//
// 历史坑：建号写死 1200、抽卡/掉落/返还全部留 0、所有成长路径都不刷新
// （server/tests/combat_power_*_test.go 的 9 条红测就是这套契约）。
//
// 装配口径：只喂 WornEquipIDs + PlayerEquips —— 与 login 回包、编队快照、
// 以及验收测试里的 want 完全一致。AttrDeps 还支持 SuperCatBall / ExclusiveWeapon，
// 但 login 不传，接进来只会让"存档战力"与"面板战力"分裂成两个数。
// ============================================================================

// combatOfLocked 在已持锁前提下按当前装配重算一只战姬的战力（不写回）。
func (s *Store) combatOfLocked(ag *model.ArmorGirl) int32 {
	if ag == nil {
		return 0
	}
	var weapon *model.ArmorGirlWeapon
	if bucket := s.playerArmorGirlWeapons[ag.PlayerUID]; bucket != nil {
		weapon = bucket[ag.GUID]
	}
	info := game.BuildArmorGirlInfo(ag, game.AttrDeps{
		WornEquipIDs:    WornEquipIDsFrom(s.playerEquips[ag.PlayerUID], ag.GUID),
		PlayerEquips:    s.playerEquips[ag.PlayerUID],
		SuperCatBall:    s.superCatBallByAgIDNoLock(ag.PlayerUID, ag.GUID),
		ExclusiveWeapon: game.WeaponPanelBonus(ag.TableID, weapon),
	})
	return game.CountFightValue(info.GetLastAttrs(), ag.Level)
}

// refreshCombatLocked 重算并写回 ag.Combat / ag.CurPower（需持锁）。
//
// 公式失败（=0，通常意味着配表还没就绪）时保持原值：宁可留着旧数字，
// 也绝不把已知值清零去污染存档。
func (s *Store) refreshCombatLocked(ag *model.ArmorGirl) int32 {
	if ag == nil {
		return 0
	}
	v := s.combatOfLocked(ag)
	if v <= 0 {
		return ag.Combat
	}
	// t232：战力变了必须同时抬 updateTime。
	//
	// 客户端 AGDataManager.lua:217-231 的增量合并是「严格大于才采用」：
	//
	//	if tonumber(_armorGirl.updateTime) > lastUpdateTime then _data:Init(_armorGirl) end
	//
	// 4005 换装/强化（equip_owner.go / equip_store.go / equip_ext_store.go /
	// equip_workshop_store.go）只重算 combat 不抬时间戳时，回包里的 info 会被
	// 客户端静默丢弃 —— 表现就是「换了装备，属性面板和战斗效能还是旧值」。
	// 把递增绑在战力唯一写回点，四条装备路径与全部成长路径一并覆盖。
	if v != ag.Combat {
		ag.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
	}
	ag.Combat = v
	ag.CurPower = v
	return v
}

// refreshArmorGirlCombatLocked 按 GUID 找到战姬并刷新战力（需持锁）。
// 找不到（已作为狗粮被吃掉/已分解）时静默跳过。
func (s *Store) refreshArmorGirlCombatLocked(uid, guid int32) int32 {
	if guid == 0 {
		return 0
	}
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && ag.GUID == guid {
			return s.refreshCombatLocked(ag)
		}
	}
	return 0
}

// RefreshCombat 对外（handler 层）刷新指定战姬战力，返回最新值。
func (s *Store) RefreshCombat(uid, guid int32) int32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshArmorGirlCombatLocked(uid, guid)
}

// ArmorGirlSignature 是一只战姬"会影响客户端显示"的字段指纹，用于 10011 增量差分。
//
// 为什么不用 combat 单字段：4004 技能升级不改变战力，但客户端面板仍要刷新；
// SkillHash 让这类"战力不变、养成变了"的改动也能触发推送。
type ArmorGirlSignature struct {
	Level      int32
	Star       int32
	AwakeLevel int32
	Rank       int32
	Combat     int32
	SkillHash  int32
	UpdateTime string
}

// armorGirlSignatureOf 计算单只战姬指纹（纯函数，不需持锁）。
func armorGirlSignatureOf(ag *model.ArmorGirl) ArmorGirlSignature {
	if ag == nil {
		return ArmorGirlSignature{}
	}
	var hash int32
	for _, sk := range ag.Skills {
		if sk == nil {
			continue
		}
		hash += sk.ID*1000 + sk.Level
	}
	return ArmorGirlSignature{
		Level:      ag.Level,
		Star:       ag.Star,
		AwakeLevel: ag.AwakeLevel,
		Rank:       ag.Rank,
		Combat:     ag.Combat,
		SkillHash:  hash,
		UpdateTime: ag.UpdateTime,
	}
}

// ArmorGirlSignatures 返回该玩家全部战姬的指纹表（10011 差分基准）。
func (s *Store) ArmorGirlSignatures(uid int32) map[int32]ArmorGirlSignature {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.playerArmorGirls[uid]
	if len(list) == 0 {
		return nil
	}
	out := make(map[int32]ArmorGirlSignature, len(list))
	for _, ag := range list {
		if ag == nil {
			continue
		}
		out[ag.GUID] = armorGirlSignatureOf(ag)
	}
	return out
}

// HasArmorGirl reports whether uid owns an ArmorGirl instance with the given GUID.
// Unlike ArmorGirlInfoByGUID, it avoids computing full panel attributes and combat power.
func (s *Store) HasArmorGirl(uid, guid int32) bool {
	if s == nil || uid <= 0 || guid <= 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && ag.GUID == guid {
			return true
		}
	}
	return false
}

// ArmorGirlInfoByGUID 取一只战姬的完整下发快照（与 login 回包同源口径）。
func (s *Store) ArmorGirlInfoByGUID(uid, guid int32) (*pb.ArmorGirlInfo, bool) {
	s.ensureSuperCatBallsMigrated(uid)
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ag := range s.playerArmorGirls[uid] {
		if ag == nil || ag.GUID != guid {
			continue
		}
		var weapon *model.ArmorGirlWeapon
		if bucket := s.playerArmorGirlWeapons[uid]; bucket != nil {
			weapon = bucket[ag.GUID]
		}
		var inPVP int32
		if s.isArmorGirlInPVPDefendLocked(uid, ag.GUID) {
			inPVP = 1
		}
		info := game.BuildArmorGirlInfo(ag, game.AttrDeps{
			WornEquipIDs:    WornEquipIDsFrom(s.playerEquips[uid], ag.GUID),
			PlayerEquips:    s.playerEquips[uid],
			SuperCatBall:    s.superCatBallByAgIDNoLock(uid, ag.GUID),
			ExclusiveWeapon: game.WeaponPanelBonus(ag.TableID, weapon),
			HomeRoomID:      s.armorGirlHomeRoomIDLocked(uid, ag.GUID),
			InPVP:           inPVP,
		})
		return info, true
	}
	return nil, false
}

// ChangedArmorGirlGUIDs 比较前后指纹，返回发生变化的 GUID（升序，保证包体稳定）。
func ChangedArmorGirlGUIDs(before, after map[int32]ArmorGirlSignature) []int32 {
	if len(after) == 0 {
		return nil
	}
	out := make([]int32, 0, len(after))
	for guid, sig := range after {
		if prev, ok := before[guid]; ok && prev == sig {
			continue
		}
		out = append(out, guid)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// RefreshAllCombat 在配表就绪后对全量存量战姬重算一次战力（启动期一次性纠偏）。
//
// 为什么必须由 main 显式调用：storage.GetStore() 的载入早于 config 初始化，
// 加载期的 refresh 只能算 0（公式缺配表），历史坏档（1200/0）就是那时固化的。
// 这里在主属性成长纠正之后跑，保证 combat 用的是纠正后的装配。
func (s *Store) RefreshAllCombat() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := 0
	total := 0
	for uid, list := range s.playerArmorGirls {
		uidChanged := false
		for _, ag := range list {
			if ag == nil {
				continue
			}
			total++
			before := ag.Combat
			if v := s.combatOfLocked(ag); v > 0 {
				ag.Combat = v
				ag.CurPower = v
				if before != v {
					changed++
					uidChanged = true
				}
			}
		}
		if uidChanged {
			s.markPlayerDirtyLocked(uid)
		}
	}
	if changed > 0 {
		s.saveDirtyLocked()
	}
	log.Printf("[STORE] 存量战姬战力重算完成：%d 只中 %d 只被纠正（权威口径 CountFightValue+装配）", total, changed)
	return changed
}
