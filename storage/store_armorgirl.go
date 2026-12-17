package storage

import (
	"strconv"

	"server/model"
)

func appendUnique(slice []int32, val int32) []int32 {
	for _, v := range slice {
		if v == val {
			return slice
		}
	}
	return append(slice, val)
}

func cloneArmorGirlDeep(ag *model.ArmorGirl) *model.ArmorGirl {
	if ag == nil {
		return nil
	}
	cp := *ag
	if ag.Skills != nil {
		skills := make([]*model.ArmorGirlSkill, 0, len(ag.Skills))
		for _, sk := range ag.Skills {
			if sk == nil {
				continue
			}
			scp := *sk
			skills = append(skills, &scp)
		}
		cp.Skills = skills
	}
	if ag.Equips != nil {
		eq := make([]int32, len(ag.Equips))
		copy(eq, ag.Equips)
		cp.Equips = eq
	}
	if ag.FavorRemouldAttrs != nil {
		fr := make([]*model.FavorProp, 0, len(ag.FavorRemouldAttrs))
		for _, f := range ag.FavorRemouldAttrs {
			if f == nil {
				continue
			}
			fcp := *f
			if f.TableID != nil {
				tid := make([]int32, len(f.TableID))
				copy(tid, f.TableID)
				fcp.TableID = tid
			}
			if f.IsLock != nil {
				lk := make([]bool, len(f.IsLock))
				copy(lk, f.IsLock)
				fcp.IsLock = lk
			}
			fr = append(fr, &fcp)
		}
		cp.FavorRemouldAttrs = fr
	}
	return &cp
}

// GetPlayerArmorGirls returns armor girls of a player
func (s *Store) GetPlayerArmorGirls(uid int32) []*model.ArmorGirl {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.playerArmorGirls[uid]
}

// SnapshotPlayerArmorGirls returns a deep-copied snapshot slice of a player's armor girls
// under s.mu.RLock() so callers can read or sort freely without aliasing live Store state.
func (s *Store) SnapshotPlayerArmorGirls(uid int32) []*model.ArmorGirl {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.playerArmorGirls[uid]
	if list == nil {
		return nil
	}
	out := make([]*model.ArmorGirl, 0, len(list))
	for _, ag := range list {
		if ag == nil {
			continue
		}
		out = append(out, cloneArmorGirlDeep(ag))
	}
	return out
}

// ExpeditionWiresDeps 是 14019 回包 armorGirls 装配所需的一致快照。
//
// 本快照解决的死锁：WithHomeState 写锁闭包内不得调用任何加锁读
// （GetPlayerArmorGirls/WornEquipIDs/GetPlayerEquips 均会 RLock，与已持有的
// 写锁同 goroutine 重入即永久自锁，见 t45）。调用方先完成 WithHomeState 再取
// 本快照，全程无锁装配。
//
// 一致性：AG + 装备 + 穿戴关系在【同一个 RLock 临界区】内一次取齐，避免三次
// 独立锁快照拼接跨时刻状态。嵌套字段全部深拷贝（ArmorGirlSkill/FavorProp/
// EquipSubAttr 均为标量结构体，元素级拷贝即足够；ag.Equips 占位切片与
// FavorRemouldAttrs 内部切片一并复制，装配侧只读快照，解锁后无竞态。
type ExpeditionWiresDeps struct {
	Girls  []*model.ArmorGirl
	Equips []*model.PlayerEquip
	Worn   map[int32][]int32
}

// SnapshotExpeditionWiresDeps 在单个 RLock 内取 uid 的战姬/装备/指定 GUID 穿戴
// 快照。guids 为 14019 结算队伍的战姬实例 id；空则只取 AG+装备。纯函数推导
// 复用 WornEquipIDsFrom，与 WornEquipIDs 同口径（含 agGUID==0/ID==0 守卫）。
func (s *Store) SnapshotExpeditionWiresDeps(uid int32, guids []int32) ExpeditionWiresDeps {
	s.mu.RLock()
	deps := ExpeditionWiresDeps{Worn: make(map[int32][]int32)}
	for _, ag := range s.playerArmorGirls[uid] {
		if ag == nil {
			continue
		}
		deps.Girls = append(deps.Girls, cloneArmorGirlDeep(ag))
	}
	for _, e := range s.playerEquips[uid] {
		if e == nil {
			continue
		}
		deps.Equips = append(deps.Equips, clonePlayerEquipDeep(e))
	}
	for _, guid := range guids {
		deps.Worn[guid] = WornEquipIDsFrom(deps.Equips, guid)
	}
	s.mu.RUnlock()
	for _, guid := range guids {
		warnUndisplayableWorn(uid, deps.Equips, deps.Worn[guid])
	}
	return deps
}

// AddPlayerGuides appends newly completed guide IDs to the player
func (s *Store) AddPlayerGuides(uid int32, guideIDs []int32) {
	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok := s.players[uid]
	if !ok || p == nil {
		return
	}
	existing := make(map[int32]bool)
	for _, g := range p.Guides {
		existing[g] = true
	}
	changed := false
	for _, g := range guideIDs {
		if !existing[g] {
			p.Guides = append(p.Guides, g)
			existing[g] = true
			changed = true
		}
	}
	if changed {
		s.savePlayerLocked(uid)
	}
}

// ============================================================================
// CmdID 4001 战姬升级：战姬实例持久化 + 独立的严格递增 updateTime
// ============================================================================

// armorGirlUpdateTimeBase 是战姬 updateTime 的基准毫秒时间戳。
//
// 客户端 AGDataManager.lua:227 的判定是严格大于：
//
//	if tonumber(_armorGirl.updateTime) > lastUpdateTime then Init
//
// 同毫秒连续升级也必须递增，否则客户端静默丢弃。与装备侧计数器完全独立。
const armorGirlUpdateTimeBase int64 = 1700000000000

// armorGirlUpdateTimeWatermark returns the current atomic ArmorGirl updateTime watermark.
func (s *Store) armorGirlUpdateTimeWatermark() int64 {
	return s.lastArmorGirlUpdateTime.Load()
}

// raiseArmorGirlUpdateTimeWatermark atomically raises the ArmorGirl updateTime watermark.
func (s *Store) raiseArmorGirlUpdateTimeWatermark(watermark int64) bool {
	return raiseAtomicWatermark(&s.lastArmorGirlUpdateTime, watermark)
}

func (s *Store) seedArmorGirlUpdateTimeLocked() {
	if s.lastArmorGirlUpdateTime.Load() > 0 {
		return
	}
	var maxExisting int64
	for _, list := range s.playerArmorGirls {
		for _, ag := range list {
			if ag == nil {
				continue
			}
			if n := parseUpdateTimeInt64(ag.UpdateTime); n > maxExisting {
				maxExisting = n
			}
		}
	}
	raiseAtomicWatermark(&s.lastArmorGirlUpdateTime, maxExisting)
}

// NextArmorGirlUpdateTime 返回本次战姬更新使用的 updateTime（毫秒字符串），严格递增。
//
// 仅在水位尚未播种（== 0）时短持 RLock 扫描存量战姬懒播种，之后全程无锁 CAS 推进，
// 不再抢占 s.mu.Lock()；同时随 kv_meta 持久化并在老档加载时幂等播种。
func (s *Store) NextArmorGirlUpdateTime() string {
	if s.lastArmorGirlUpdateTime.Load() == 0 {
		s.mu.RLock()
		s.seedArmorGirlUpdateTimeLocked()
		s.mu.RUnlock()
	}
	return strconv.FormatInt(nextAtomicWatermark(&s.lastArmorGirlUpdateTime, armorGirlUpdateTimeBase), 10)
}

// nextArmorGirlUpdateTimeLocked 与 NextArmorGirlUpdateTime 同一原子计数器，
// 调用方必须已持有 s.mu（读或写锁均可）。
func (s *Store) nextArmorGirlUpdateTimeLocked() string {
	if s.lastArmorGirlUpdateTime.Load() == 0 {
		s.seedArmorGirlUpdateTimeLocked()
	}
	return strconv.FormatInt(nextAtomicWatermark(&s.lastArmorGirlUpdateTime, armorGirlUpdateTimeBase), 10)
}

// bumpArmorGirlUpdateTimeLocked 把一只战姬的 updateTime 抬到计数器下一值（需持锁）。
//
// 用于「数据变了但战力可能没变」的路径（t232 换装）：客户端只认严格变大的
// updateTime（AGDataManager.lua:217-231），同值互换装备时战力相等，若只靠
// refreshCombatLocked 判定就不会抬时间戳，ag.equips 槽位与面板仍停在旧快照。
func (s *Store) bumpArmorGirlUpdateTimeLocked(uid, guid int32) bool {
	if guid == 0 {
		return false
	}
	ag, ok := s.findPlayerArmorGirlLocked(uid, guid)
	if !ok || ag == nil {
		return false
	}
	ag.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
	return true
}

// findPlayerArmorGirlLocked 按实例 id 查找玩家战姬。调用方必须已持有 s.mu
// （读或写锁均可；结算内 AgExp 循环后重建 granted 快照用，t25）。
func (s *Store) findPlayerArmorGirlLocked(uid, guid int32) (*model.ArmorGirl, bool) {
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && ag.GUID == guid {
			return ag, true
		}
	}
	return nil, false
}

// FindPlayerArmorGirl 按实例 id 查找玩家战姬（只读）。
func (s *Store) FindPlayerArmorGirl(uid, guid int32) (*model.ArmorGirl, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && ag.GUID == guid {
			return ag, true
		}
	}
	return nil, false
}

// AddPlayerArmorGirl 把一只战姬放入玩家机库（测试/后续抽卡复用）。
func (s *Store) AddPlayerArmorGirl(uid int32, ag *model.ArmorGirl) {
	if ag == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ag.GUID == 0 {
		ag.GUID = s.allocAGUID()
	}
	if ag.PlayerUID == 0 {
		ag.PlayerUID = uid
	}
	NormalizeArmorGirlStar(ag)
	NormalizeArmorGirlRank(ag)
	s.playerArmorGirls[uid] = append(s.playerArmorGirls[uid], ag)
	s.unlockAGHandbookLocked(uid, ag.TableID, false)
	s.unlockFavorVoiceHandbookLocked(uid, ag.TableID, ag.TableID, ag.Favorability, false)
	s.savePlayerLocked(uid)
}

// UpLevelCommitResult 是 4001 提交结果（storage 不依赖 pb，由 handler 翻译错误码）。
type UpLevelCommitResult int

const (
	UpLevelCommitOK UpLevelCommitResult = iota
	UpLevelCommitNoGold
	UpLevelCommitFailed
)

type armorGirlDropCheck uint8

const (
	armorGirlDropOK armorGirlDropCheck = iota
	armorGirlDropInvalid
	armorGirlDropWearsEquip
)

// checkArmorGirlDropLocked centralizes the destructive-material checks shared
// by 4001 and the 4013/4015/4036 growth commits. Caller must hold s.mu.
func (s *Store) checkArmorGirlDropLocked(
	uid int32,
	list []*model.ArmorGirl,
	byGUID map[int32]int,
	targetGUID, id int32,
	seen map[int32]bool,
) armorGirlDropCheck {
	if id <= 0 || id == targetGUID || seen[id] {
		return armorGirlDropInvalid
	}
	idx, found := byGUID[id]
	if !found || list[idx] == nil || list[idx].IsLock {
		return armorGirlDropInvalid
	}
	if len(WornEquipIDsFrom(s.playerEquips[uid], id)) > 0 {
		return armorGirlDropWearsEquip
	}
	if s.armorGirlHomeRoomIDLocked(uid, id) > 0 {
		return armorGirlDropInvalid
	}
	if s.isArmorGirlInPVPDefendLocked(uid, id) {
		return armorGirlDropInvalid
	}
	seen[id] = true
	return armorGirlDropOK
}

// CommitArmorGirlUpLevel 在同一把写锁内复核目标/材料/金币并落库：
// 扣金币 -> 写回目标 -> 删除材料。任一复核失败 -> 零改动。
func (s *Store) CommitArmorGirlUpLevel(uid int32, updated *model.ArmorGirl, usedIDs []int32, goldCost int64) UpLevelCommitResult {
	if updated == nil {
		return UpLevelCommitFailed
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	list := s.playerArmorGirls[uid]
	byGUID := make(map[int32]int, len(list))
	for i, ag := range list {
		if ag != nil {
			byGUID[ag.GUID] = i
		}
	}
	targetIdx, found := byGUID[updated.GUID]
	if !found {
		return UpLevelCommitFailed
	}

	drop := make(map[int32]bool, len(usedIDs))
	for _, id := range usedIDs {
		if check := s.checkArmorGirlDropLocked(uid, list, byGUID, updated.GUID, id, drop); check != armorGirlDropOK {
			return UpLevelCommitFailed
		}
	}

	// 金币校验必须在任何写操作之前（不足时零变化）。
	player := s.players[uid]
	if goldCost > 0 {
		if player == nil || player.Gold < goldCost {
			return UpLevelCommitNoGold
		}
	}

	out := make([]*model.ArmorGirl, 0, len(list)-len(drop))
	for i, ag := range list {
		if ag == nil {
			continue
		}
		if i == targetIdx {
			out = append(out, updated)
			continue
		}
		if drop[ag.GUID] {
			continue
		}
		out = append(out, ag)
	}
	s.migrateSuperCatBallsLocked(uid)
	ballByID := s.playerSuperCatBalls[uid]
	weaponsByAG := s.playerArmorGirlWeapons[uid]
	removedTables := make(map[int32]bool, len(drop))
	for _, ag := range list {
		if ag != nil && drop[ag.GUID] {
			removedTables[ag.TableID] = true
			s.unbindSuperCatBallOfAGLocked(ballByID, ag)
			if weaponsByAG != nil {
				delete(weaponsByAG, ag.GUID)
			}
		}
	}

	if goldCost > 0 {
		player.Gold -= goldCost
	}
	// t29：战姬升级事件（TaskData.funType=54「进行一次战姬升级」、
	// funType=23 升星链的前置动作）。计数器是持久事实，进度由它重算。
	// 同一把锁内累加，保证「升级成功」与「任务进度可见」不会分裂成两次落盘。
	s.recordTaskEventLocked(uid, TaskCounterAgLevelUp, 1)
	if goldCost > 0 {
		s.recordTaskEventLocked(uid, TaskCounterGoldSpent, int32(goldCost))
	}
	s.playerArmorGirls[uid] = out
	// 升级抬等级基数 ⇒ 战力同源刷新（回包 Info 直接读 updated.Combat）。
	s.refreshCombatLocked(updated)
	// 材料被吃掉后，编队站位与看板里对它的引用必须同步清空；否则客户端会
	// 出现指向已删除实例的幽灵配置（进战斗取不到战姬 / 看板空引用）。
	s.clearFormationRefsLocked(uid, drop, removedTables)
	s.savePlayerLocked(uid)
	return UpLevelCommitOK
}

// clearFormationRefsLocked 清理所有对已删除战姬的引用：
//   - Formation.Slots：站位置 0（保留 Position）；
//   - DIYGroup.ArmorGirlID：主界面看板引用置 0。
//
// 明确不清 Formation.Assist：客户端 FormationDataManager.lua:270~296 把它当作
// SupportagData / RoguesupportagData 的 supportId，不是玩家战姬实例 GUID；
// 按被删 GUID 过滤会误删合法助战配置。
//
// 注意 DIY 的维度：客户端 DIYDataManager.lua:64/73 与
// UIShowAGEditCtrl.lua:865 写入的是 **tableId**（如 10000001），不是实例 GUID。
// 因此看板清理分两步：
//   - removed[g.ArmorGirlID]：防御性兼容（若某处写了实例 GUID）；
//   - removedTables[g.ArmorGirlID] 且已无同 tableId 的实例存活：才置 0。
//     只要还有另一只同 tableId 的战姬，看板仍然有效，不能误清。
//
// Caller must already hold s.mu.
func (s *Store) clearFormationRefsLocked(uid int32, removed, removedTables map[int32]bool) {
	if len(removed) == 0 && len(removedTables) == 0 {
		return
	}
	keptTables := make(map[int32]bool)
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil {
			keptTables[ag.TableID] = true
		}
	}
	for _, f := range s.playerFormations[uid] {
		if f == nil {
			continue
		}
		for _, slot := range f.Slots {
			if slot != nil && removed[slot.ArmorGirlGUID] {
				slot.ArmorGirlGUID = 0
				slot.IsMain = false
			}
		}
	}
	for _, g := range s.playerDIYGroups[uid] {
		if g == nil || g.ArmorGirlID == 0 {
			continue
		}
		if removed[g.ArmorGirlID] {
			g.ArmorGirlID = 0
			continue
		}
		if removedTables[g.ArmorGirlID] && !keptTables[g.ArmorGirlID] {
			g.ArmorGirlID = 0
		}
	}
	s.clearHomeRoomRefsLocked(uid, removed)
	s.clearPVPDefendRefsLocked(uid, removed)
}
