package storage

// ============================================================================
// 装备归属的【唯一写入口】。
//
// 为什么不许别处直接改 model.PlayerEquip.AgID：
//   server/storage/equip_store.go:77 的写入契约写明「穿戴/卸下更新必须替换
//   PlayerEquip 指针，不得原地改 pe.AgID」—— 原地改会让任何已取走的快照读到
//   新旧混合状态（WornEquipIDs 的锁内拷值快照就是靠这一点成立）。
//
// 因此 4005（ArmorGirlWearAndTearEquip）以及将来一切穿脱路径都必须调用本函数，
// 由它统一做：存在性校验 → 数量/重复/槽位校验 → 指针替换 → 落盘。
// ============================================================================

import (
	"log"

	"server/config"
	"server/model"
)

// EquipOwnerResult 归属写结果。
type EquipOwnerResult int

const (
	// EquipOwnerOK 成功。
	EquipOwnerOK EquipOwnerResult = iota
	// EquipOwnerEquipMissing 装备不存在。
	EquipOwnerEquipMissing
	// EquipOwnerBadRequest 请求非法（agGUID=0/超槽位/重复/同槽位冲突）。
	EquipOwnerBadRequest
	// EquipOwnerAGMissing 目标战姬不存在。
	EquipOwnerAGMissing
)

// maxWearSlots 是单只战姬的装备槽位数。
const maxWearSlots = 6

// SetEquipOwners 把 wearIDs 这批装备穿戴到 agGUID 上，其余原先穿在该战姬身上的
// 装备自动卸下（AgID 归零）。返回本次真正发生归属变化的装备新对象（供全量同步）
// 与受影响的战姬 GUID（原主人 + 新主人）。
func (s *Store) SetEquipOwners(uid, agGUID int32, wearIDs []int32) (EquipOwnerResult, []*model.PlayerEquip, []int32) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if agGUID == 0 {
		log.Printf("[STORE] 4005 拒绝穿戴：uid=%d agGUID=0 非法请求", uid)
		return EquipOwnerBadRequest, nil, nil
	}
	foundAG := false
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && ag.GUID == agGUID {
			foundAG = true
			break
		}
	}
	if !foundAG {
		return EquipOwnerAGMissing, nil, nil
	}

	if len(wearIDs) > maxWearSlots {
		log.Printf("[STORE] 4005 拒绝穿戴：uid=%d agGUID=%d 超槽位数量 %d > %d", uid, agGUID, len(wearIDs), maxWearSlots)
		return EquipOwnerBadRequest, nil, nil
	}
	// 客户端组装穿戴列表的口径（UI/Misc/UIEquipChangeCtrl.lua:375-390 +
	// Data/EquipDataManager.lua:688-700 GetWearingEquipList）：紧凑列表、按
	// dataConfig.type 升序、不补 0 占位。因此 id<=0 只可能是异常包里的占位，
	// 忽略而不是整包拒绝 —— 一次脏占位不该让玩家的穿戴动作被打回。
	want := make(map[int32]bool, len(wearIDs))
	for _, id := range wearIDs {
		if id <= 0 {
			continue
		}
		if want[id] {
			log.Printf("[STORE] 4005 拒绝穿戴：uid=%d agGUID=%d 重复装备ID equip=%d", uid, agGUID, id)
			return EquipOwnerBadRequest, nil, nil
		}
		want[id] = true
	}
	byID := make(map[int32]*model.PlayerEquip, len(s.playerEquips[uid]))
	for _, e := range s.playerEquips[uid] {
		if e != nil {
			byID[e.ID] = e
		}
	}
	// 槽位类型校验：同一槽位只能穿一件。
	// 客户端 6 个槽位按 EquiplistData.type 区分（1 武器 / 2 能源舱 / 3 复合装甲 /
	// 4 推进器 / 5 瞄具 / 6 芯片），两件同槽会让单件面板重复计属性、套装件数虚高。
	// 配表查不到该装备（如 4014 制造的非 EquiplistData tableId、测试夹具 90000001）
	// 时属于"无从判断"，按既有纪律放行而不是拒绝（见 equip_suit_normalize.go 注释）。
	cfg := config.GetConfigManager()
	type slotOwner struct {
		equipID int32
		tableID int32
	}
	slotSeen := make(map[int32]slotOwner, maxWearSlots)
	for id := range want {
		e := byID[id]
		if e == nil {
			return EquipOwnerEquipMissing, nil, nil
		}
		if cfg == nil {
			continue
		}
		def, ok := cfg.GetEquip(e.TableID)
		if !ok || def == nil || def.Type <= 0 {
			continue
		}
		if prev, dup := slotSeen[def.Type]; dup {
			log.Printf("[STORE] 4005 拒绝穿戴：uid=%d agGUID=%d 槽位 %d 冲突（equip=%d tableId=%d 与 equip=%d tableId=%d）",
				uid, agGUID, def.Type, prev.equipID, prev.tableID, e.ID, e.TableID)
			return EquipOwnerBadRequest, nil, nil
		}
		slotSeen[def.Type] = slotOwner{equipID: e.ID, tableID: e.TableID}
	}

	changed := make([]*model.PlayerEquip, 0, len(want)+maxWearSlots)
	affected := make([]int32, 0, 2)
	seenAG := make(map[int32]bool, 2)
	pushAG := func(g int32) {
		if g != 0 && !seenAG[g] {
			seenAG[g] = true
			affected = append(affected, g)
		}
	}

	out := make([]*model.PlayerEquip, 0, len(s.playerEquips[uid]))
	for _, e := range s.playerEquips[uid] {
		if e == nil {
			continue
		}
		// 作用域隔离（t2 契约，见文件头）：请求里只有 agGUID 自己的 6 个槽位
		// （EquipDataManager.lua:688-700 GetWearingEquipList 只读该战姬 serverData.equips），
		// 别的战姬身上、且不在 want 里的装备不在本次作用域内 —— 必须原样保留。
		// 历史回归：丢掉这条守卫后，给 A 换装会把 B 的装备 AgID 清 0，
		// t2_equip_wear_isolation_test.go 两条用例因此变红（t232 恢复）。
		if !want[e.ID] && e.AgID != agGUID {
			out = append(out, e)
			continue
		}
		target := int32(0)
		if want[e.ID] {
			target = agGUID
		}
		if e.AgID == target {
			out = append(out, e)
			continue
		}
		// 指针替换：绝不原地改 e.AgID（见文件头契约）。
		cp := *e
		pushAG(cp.AgID)
		cp.AgID = target
		cp.UpdateTime = s.NextEquipUpdateTime()
		syncPendingRemouldUpdateTimeLocked(s.players[uid], cp.ID, cp.UpdateTime)
		out = append(out, &cp)
		changed = append(changed, &cp)
	}
	pushAG(agGUID)
	s.playerEquips[uid] = out
	// 穿脱装备直接改变装配 ⇒ 所有受影响的战姬战力同源刷新。
	// affected 已去重（pushAG）；找不到的战姬（已当狗粮）静默跳过。
	//
	// t232：只要归属真的变了，先给战姬抬 updateTime 再重算战力。客户端
	// AGDataManager.lua:217-231 只在 updateTime 严格变大时采用新快照，否则
	// 整条 ArmorGirlInfo 被丢弃 —— 面板表现为「换了装备没有实时更新」。
	// 同值互换（战力不变）也必须抬，因为 ag.equips 槽位内容变了。
	for _, g := range affected {
		if len(changed) > 0 {
			s.bumpArmorGirlUpdateTimeLocked(uid, g)
		}
		s.refreshArmorGirlCombatLocked(uid, g)
	}
	s.savePlayerLocked(uid)
	return EquipOwnerOK, changed, affected
}
