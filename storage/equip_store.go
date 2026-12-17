package storage

// ============================================================================
// CmdID 4006 装备强化：装备实例持久化 + 严格递增的 updateTime
// ============================================================================

import (
	"strconv"

	"server/config"
	"server/model"
)

// equipUpdateTimeBase 是 updateTime 的基准毫秒时间戳。
//
// 客户端 EquipDataManager.lua:111 的判定是严格大于：
//
//	if tonumber(new.updateTime) > lastUpdateTime then Init
//
// 所以 updateTime 必须在同一秒内多次强化时也严格递增，否则客户端会静默
// 丢弃这次更新（表现为"强化没反应"）。因此绝不能用秒级 os.time()。
const equipUpdateTimeBase int64 = 1700000000000

// NextEquipUpdateTime 返回本次强化使用的 updateTime（毫秒字符串），严格递增。
//
// 实现：以真实毫秒时钟和下界补底值为候选，通过 CAS 单调推进进程内水位，保证：
//   - 严格大于上一次返回值（同秒连续强化也成立）；
//   - 跨进程重启后仍然递增（计数器持久化在存档里）；
//   - 与真实时钟同量级，便于客户端按时间排序。
func (s *Store) NextEquipUpdateTime() string {
	return strconv.FormatInt(s.nextEquipUpdateTimeValue(), 10)
}

// nextEquipUpdateTimeValue 无锁分配一个严格单调的水位。
//
// 不能在这里获取 s.mu：部分生产调用已经持有该锁装配状态。CAS 失败时只重读
// 水位并重新提议，可避免两个并发强化拿到同一毫秒值或把水位写回旧值。
func (s *Store) nextEquipUpdateTimeValue() int64 {
	return nextAtomicWatermark(&s.lastEquipUpdateTime, equipUpdateTimeBase)
}

// equipUpdateTimeWatermark 返回当前进程已分配或已载入的装备时间水位。
func (s *Store) equipUpdateTimeWatermark() int64 {
	return s.lastEquipUpdateTime.Load()
}

// raiseEquipUpdateTimeWatermark 用 CAS 把水位原子抬到 watermark。
//
// 全局快照和多个分片可能同时携带水位；这里只允许升高，避免旧快照或低水位
// 分片覆盖当前值。watermark<=0 表示旧档缺字段，不改变当前水位。
func (s *Store) raiseEquipUpdateTimeWatermark(watermark int64) bool {
	return raiseAtomicWatermark(&s.lastEquipUpdateTime, watermark)
}

// GetPlayerEquips 返回玩家的全部装备实例（只读快照）。
func (s *Store) GetPlayerEquips(uid int32) []*model.PlayerEquip {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*model.PlayerEquip, 0, len(s.playerEquips[uid]))
	for _, e := range s.playerEquips[uid] {
		out = append(out, e)
	}
	return out
}

// WornEquipIDs 返回某只战姬【真实穿戴】的装备实例 id —— 穿戴归属的唯一入口。
//
// agGUID 是战姬【实例 id（model.ArmorGirl.GUID）】，不是 ArmorgirlData_Xls 的
// 配表 id：客户端 EquipDataManager.lua:1281 与 AGDataManager.lua:400 都以实例 id
// 为键，拿配表 id 传进来会"永不命中"（静默返回空）。
//
// 双守卫（调用方不得重复过滤，也不得自行拼装）：
//   - agGUID == 0 直接返回空：0 是 PlayerEquip.AgID 的"未穿戴"哨兵，
//     否则 AgID==0 的全部背包件都会被当成"穿戴在 GUID 0 上"；
//   - pe.AgID == agGUID && pe.ID != 0：实例 id 未分配的脏数据不得下发
//     （客户端 GetEquipById(0) 为 nil，CheckEquipAvailable 取 .dataConfig 会崩）。
//
// 无穿戴返回【空切片（非 nil）】：调用方据此下发空 repeated 是安全的
// （pb 序列化 size=0 即 {}）。
func clonePlayerEquipDeep(src *model.PlayerEquip) *model.PlayerEquip {
	if src == nil {
		return nil
	}
	cp := *src
	if src.MainAttrs != nil {
		ma := *src.MainAttrs
		cp.MainAttrs = &ma
	}
	if src.ExtraAttrs != nil {
		xa := make([]model.EquipSubAttr, len(src.ExtraAttrs))
		copy(xa, src.ExtraAttrs)
		cp.ExtraAttrs = xa
	}
	return &cp
}

// SnapshotPlayerEquips 返回该玩家装备实例的深拷贝快照（只读映射与跨玩家装配用）。
//
// 网关拼 10011 战姬 info 时 AttrDeps.PlayerEquips 需要"同一份快照"做
// 实例 id -> 配表 id 映射（t25 验收 1）。拷贝纪律与 WornEquipIDs 同源，
// 且深拷贝 MainAttrs/ExtraAttrs 避免跨玩家读写竞态。
func (s *Store) SnapshotPlayerEquips(uid int32) []*model.PlayerEquip {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	out := make([]*model.PlayerEquip, 0, len(s.playerEquips[uid]))
	for _, e := range s.playerEquips[uid] {
		if e == nil {
			continue
		}
		out = append(out, clonePlayerEquipDeep(e))
	}
	s.mu.RUnlock()
	return out
}

func (s *Store) WornEquipIDs(uid, agGUID int32) []int32 {
	// 加锁只做快照，推导逻辑委托给纯函数，避免两份实现漂移。
	//
	// 【锁内拷值】快照必须是深拷贝（clonePlayerEquipDeep），不能只拷指针切片：否则解锁后
	// 读 pe.AgID/pe.ID/MainAttrs/ExtraAttrs 会与并发写入竞争。
	// 【写入契约】穿戴/卸下更新必须【替换 PlayerEquip 指针】（见
	// CommitIntensify → replaceEquipLocked），不得原地改 pe.AgID —— 原地改会让
	// 任何已取走的快照读到新旧混合状态。
	s.mu.RLock()
	equips := make([]*model.PlayerEquip, 0, len(s.playerEquips[uid]))
	for _, e := range s.playerEquips[uid] {
		if e == nil {
			continue
		}
		equips = append(equips, clonePlayerEquipDeep(e))
	}
	s.mu.RUnlock()

	ids := WornEquipIDsFrom(equips, agGUID)
	// 两次分配（值快照 + ids）是刻意的：快照保证无 race，ids 是调用方要的结果。
	// login 已不调用本方法（它用同一请求内的快照 + 纯函数），调用频次极低，不优化。
	warnUndisplayableWorn(uid, equips, ids)
	return ids
}

// warnUndisplayableWorn 对"已穿戴但客户端显示不出来"的装备记 error 日志。
//
// 只报信，【不拒绝、不过滤】：过滤会把上游数据问题（装备生成/配表缺行）藏起来，
// 反而让"装备凭空消失"更难排查。
func warnUndisplayableWorn(uid int32, equips []*model.PlayerEquip, wornIDs []int32) {
	if len(wornIDs) == 0 {
		return
	}
	want := make(map[int32]bool, len(wornIDs))
	for _, id := range wornIDs {
		want[id] = true
	}
	worn := make([]*model.PlayerEquip, 0, len(wornIDs))
	for _, e := range equips {
		if e != nil && want[e.ID] {
			worn = append(worn, e)
		}
	}
	// 按 equipID 全局去重：squad 每只战姬都会调一次 WornEquipIDs，
	// 同一件坏装备也只应报一次（不是按调用点去重）。
	config.GetConfigManager().LogEquipDisplayIssues(uid, "[EQUIP]", worn)
}

// WornEquipIDsFrom 是穿戴归属的【纯函数】版本：不加锁、不访问 Store。
//
// 语义与 Store.WornEquipIDs 逐条一致：agGUID == 0 早退（0 是"未穿戴"哨兵）；
// 命中条件 e.AgID == agGUID && e.ID != 0；无穿戴返回非 nil 空切片。
//
// 存在的理由（TOCTOU，reviewer Q2）：10002 的容器与每只战姬的 equips 必须来自
// 【同一份快照】。若每只战姬都回 Store 重新加锁读，并发"新增 + 穿戴"会让
// ag.equips 引用容器里不存在的 id —— 客户端 GetEquipById 返回 nil，正好是
// 本链路要消灭的崩溃类。调用方传入自己的快照即可保证同时刻。
func WornEquipIDsFrom(equips []*model.PlayerEquip, agGUID int32) []int32 {
	out := make([]int32, 0, 6)
	if agGUID == 0 {
		return out
	}
	for _, e := range equips {
		if e == nil || e.AgID != agGUID || e.ID == 0 {
			continue
		}
		out = append(out, e.ID)
	}
	return out
}

// FindEquip 按实例 id 在玩家装备中查找（只读）。
func (s *Store) FindEquip(uid, equipID int32) (*model.PlayerEquip, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, e := range s.playerEquips[uid] {
		if e != nil && e.ID == equipID {
			return e, true
		}
	}
	return nil, false
}

// AddEquip 把一件装备放入玩家背包。
//
// t25：入库前先过 suitId 归一（与 AddPlayerArmorGirl 过 NormalizeArmorGirlStar
// 同构）—— 非法 suitId 会让客户端 Utility.FilterEquip nil 索引崩溃，把仓库
// 面板永久卡死。归一只改数值、不拒绝入库。
func (s *Store) AddEquip(uid int32, e *model.PlayerEquip) {
	if e == nil {
		return
	}
	equipCfg := config.GetConfigManager()
	NormalizeEquipSuitID(e, equipCfg)
	// t5：入库即补齐主属性（配表真源），避免任何"新建却没词条"的空壳实例落盘。
	InitEquipMainAttrsOnInsert(e, equipCfg)
	// t8：入库即补齐副词条星级/ExtraQuality（配表星级真源），确保素材资格与角标对齐。
	NormalizeEquipExtraQuality(e, equipCfg)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.playerEquips[uid] = append(s.playerEquips[uid], e)
	s.savePlayerLocked(uid)
}

// RemoveEquip 从玩家背包移除一件装备（作为材料被吃掉时调用）。
func (s *Store) RemoveEquip(uid, equipID int32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	equips := s.playerEquips[uid]
	for i, e := range equips {
		if e != nil && e.ID == equipID {
			s.playerEquips[uid] = append(equips[:i:i], equips[i+1:]...)
			s.savePlayerLocked(uid)
			return true
		}
	}
	return false
}

// UpdateEquip 就地更新一件装备（强化后写回）。
func (s *Store) UpdateEquip(uid int32, e *model.PlayerEquip) {
	if e == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, cur := range s.playerEquips[uid] {
		if cur != nil && cur.ID == e.ID {
			s.playerEquips[uid][i] = e
			s.savePlayerLocked(uid)
			return
		}
	}
	// 不存在则追加（保证强化后装备一定还在背包里）。
	s.playerEquips[uid] = append(s.playerEquips[uid], e)
	s.savePlayerLocked(uid)
}

// GetStoneCount 返回玩家持有的某种强化石数量（**旧账本口径**）。
//
// 注意：t19/t30 迁移之后强化石就是普通道具，权威在 items 背包；本方法只读
// 迁移前的 playerStones（生产路径已无写入者），仅为迁移期断言与兼容保留。
// 业务判定请用 StoneBalance。
func (s *Store) GetStoneCount(uid, stoneID int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.playerStones[uid][stoneID]
}

// StoneBalanceLocked 返回 uid 对某强化石的【可扣余额】（调用方必须已持锁）。
//
// 口径与登录下发的 BuildLoginItemList（handler/login_items.go）一致：
// items 背包优先、旧账本兜底。
//
// 为什么必须是合并口径：真机点强化返回 4019「该强化石不存在」的根因就是
// 这里只认 playerStones —— 迁移把权威挪到 items 之后，AddStones 在生产路径
// 已无调用者，playerStones 恒为空，于是"客户端界面明明显示有 N 颗晶片、
// 服务端却说没有"。
func (s *Store) StoneBalanceLocked(uid, stoneID int32) int32 {
	if it := s.playerItems[uid][stoneID]; it != nil && it.Count > 0 {
		return it.Count
	}
	return s.playerStones[uid][stoneID]
}

// StoneBalance 返回 uid 对某强化石的可扣余额（同 StoneBalanceLocked 口径）。
func (s *Store) StoneBalance(uid, stoneID int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.StoneBalanceLocked(uid, stoneID)
}

// applyStoneDebitsLocked 按 StoneBalanceLocked 的口径扣减强化石。
//
// 两段式：先对全部 id 做预检并算出"从 items 扣多少、从旧账本扣多少"，
// 全部通过后才落地 —— 保证失败时零改动（调用方因此可以在扣金币之前调用它，
// 不会出现"扣了钱却报石头不足"的半成品）。
// 调用方必须已持写锁。
func (s *Store) applyStoneDebitsLocked(uid int32, use map[int32]int32) bool {
	type take struct{ fromItems, fromLegacy int32 }
	plan := make(map[int32]take, len(use))
	for id, n := range use {
		if n <= 0 {
			continue
		}
		var t take
		if it := s.playerItems[uid][id]; it != nil && it.Count > 0 {
			t.fromItems = it.Count
			if t.fromItems > n {
				t.fromItems = n
			}
		}
		if rest := n - t.fromItems; rest > 0 {
			if s.playerStones[uid][id] < rest {
				return false
			}
			t.fromLegacy = rest
		}
		plan[id] = t
	}

	// 预检全部通过，开始落地。
	for id, t := range plan {
		if t.fromItems > 0 {
			if it := s.playerItems[uid][id]; it != nil {
				it.Count -= t.fromItems
				it.UpdateTime = s.nextItemUpdateTimeLocked()
				if it.Count <= 0 {
					delete(s.playerItems[uid], id)
				}
			}
		}
		if t.fromLegacy > 0 {
			s.playerStones[uid][id] -= t.fromLegacy
		}
	}
	return true
}

// GetStoneMap 返回玩家全部强化石持有量（只读快照）。
//
// 用于"失败请求零资源变化"的逐字段比对：单点 GetStoneCount 只能看到被请求的
// 那几个 id，看不到"被顺手扣掉的其它石头"。
func (s *Store) GetStoneMap(uid int32) map[int32]int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[int32]int32, len(s.playerStones[uid]))
	for id, n := range s.playerStones[uid] {
		out[id] = n
	}
	return out
}

// AddStones 增加玩家的强化石。
func (s *Store) AddStones(uid, stoneID, count int32) {
	if count <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.playerStones[uid] == nil {
		s.playerStones[uid] = map[int32]int32{}
	}
	s.playerStones[uid][stoneID] += count
	s.savePlayerLocked(uid)
}

// EquipInstToModel 把装备运算实例转成可持久化的存档对象。
//
// 之所以放在 storage 层：这是"领域对象 -> 存档对象"的唯一转换点，
// handler 与测试都不得各自拼装。
func EquipInstToModel(e *model.EquipInst) *model.PlayerEquip {
	if e == nil {
		return nil
	}
	out := &model.PlayerEquip{
		ID:           e.ID,
		TableID:      e.TableID,
		AgID:         e.AgID,
		Enhanced:     e.Enhanced,
		Exp:          e.Exp,
		SuitID:       e.SuitID,
		Quality:      e.Quality,
		ExtraQuality: e.ExtraQuality,
		Time:         e.Time,
		UpdateTime:   e.UpdateTime,
		IsLock:       e.IsLock,
		Mark:         e.Mark,
		Element:      e.Element,
		Career:       e.Career,
		AwakeAttr:    e.AwakeAttr,
		AwakeLevel:   e.AwakeLevel,
	}
	if e.MainAttrs != nil {
		m := model.EquipSubAttr{
			PropEnum:  e.MainAttrs.PropEnum,
			PropID:    e.MainAttrs.PropID,
			Intensify: e.MainAttrs.Intensify,
			Value:     e.MainAttrs.Value,
			No:        e.MainAttrs.No,
			Lock:      e.MainAttrs.Lock,
		}
		out.MainAttrs = &m
	}
	for _, a := range e.ExtraAttrs {
		out.ExtraAttrs = append(out.ExtraAttrs, model.EquipSubAttr{
			PropEnum:  a.PropEnum,
			PropID:    a.PropID,
			Intensify: a.Intensify,
			Value:     a.Value,
			No:        a.No,
			Lock:      a.Lock,
		})
	}
	return out
}

// ModelToEquipInst 把存档对象还原成装备运算实例。
func ModelToEquipInst(m *model.PlayerEquip) *model.EquipInst {
	if m == nil {
		return nil
	}
	e := &model.EquipInst{
		ID:           m.ID,
		TableID:      m.TableID,
		AgID:         m.AgID,
		Enhanced:     m.Enhanced,
		Exp:          m.Exp,
		SuitID:       m.SuitID,
		Quality:      m.Quality,
		ExtraQuality: m.ExtraQuality,
		Time:         m.Time,
		UpdateTime:   m.UpdateTime,
		IsLock:       m.IsLock,
		Mark:         m.Mark,
		Element:      m.Element,
		Career:       m.Career,
		AwakeAttr:    m.AwakeAttr,
		AwakeLevel:   m.AwakeLevel,
	}
	if m.MainAttrs != nil {
		e.MainAttrs = &model.SubAttr{
			PropEnum:  m.MainAttrs.PropEnum,
			PropID:    m.MainAttrs.PropID,
			Intensify: m.MainAttrs.Intensify,
			Value:     m.MainAttrs.Value,
			No:        m.MainAttrs.No,
			Lock:      m.MainAttrs.Lock,
		}
	}
	for _, a := range m.ExtraAttrs {
		e.ExtraAttrs = append(e.ExtraAttrs, model.SubAttr{
			PropEnum:  a.PropEnum,
			PropID:    a.PropID,
			Intensify: a.Intensify,
			Value:     a.Value,
			No:        a.No,
			Lock:      a.Lock,
		})
	}
	return e
}

// ============================================================================
// 阶段B：把一次强化的全部扣减与写回收敛到【同一把写锁】内
// ============================================================================

// DebitFailure 描述阶段B 锁内复核的失败原因（DebitOK = 成功）。
//
// storage 不依赖 pb：handler 负责把这里的原因翻成 ErrorDefine 错误码。
type DebitFailure int

const (
	// DebitOK 扣减与写回全部成功。
	DebitOK DebitFailure = iota
	// DebitNoGold 金币不足（锁内复核发现）。
	DebitNoGold
	// DebitNoStone 强化石不足（锁内复核发现）。
	DebitNoStone
	// DebitMissingEquip 目标玩家或材料装备已不存在。
	DebitMissingEquip
	// DebitStale 目标装备在阶段A 之后被别的请求改动过（乐观锁失败）。
	//
	// 审计 N5 的根因：锁内原本只复核"存在性"，两个并发的 4006 都能通过复核，
	// 后提交的那个会用【基于旧版本算出来的弱结果】覆盖先提交的强结果
	// （实证：+9 的强化被基于 +3 算出的写回覆盖回去，玩家的石头/材料已被扣两次）。
	// 现在锁内比对 expectedEnhanced/expectedUpdateTime，不匹配即原子拒绝：
	// 零扣减、零写回、不落盘，客户端重拉一次再重试即可。
	DebitStale
	// DebitPendingRemould 目标装备或材料装备正处于未决重塑（PendingRemouldEquip）状态。
	DebitPendingRemould
)

// IntensifyDebit 一次强化要落库的全部变更（阶段A 算好，阶段B 一次提交）。
type IntensifyDebit struct {
	Gold      int64              // 金币消耗
	StoneUse  map[int32]int32    // 强化石 id -> 消耗数量
	RemoveIDs []int32            // 作为材料被吃掉的装备实例 id（调用方已去重）
	Equip     *model.PlayerEquip // 强化后的装备（就地写回）

	// ExpectedEquipID 是 d.Equip 在【阶段A 读到的】那一版的目标实例 id。
	// 0 表示不做乐观锁复核（历史发放/迁移路径；本 flag 与 ExpectedSet 配套）。
	ExpectedEquipID int32
	// ExpectedEnhanced / ExpectedUpdateTime 是阶段A 读到的旧版本快照。
	// ExpectedSet=true 时锁内逐字段比对，任一不同 -> DebitStale。
	ExpectedSet        bool
	ExpectedEnhanced   int32
	ExpectedUpdateTime string
}

// CommitIntensify 在【同一把写锁内】完成阶段B，顺序严格为：
//
//	复核金币 -> 复核强化石 -> 复核材料 -> 复核目标 -> 算出新背包 -> 扣金币 -> 扣石头 -> 落盘
//
// 任一复核失败 -> 返回对应原因，且【不做任何修改、不落盘】。
// 这是"失败请求仍销毁资源"的最终防线：即使阶段A 与阶段B 之间发生并发，
// 也不会出现"扣了金币却返回错误"的半成品状态。
func (s *Store) CommitIntensify(uid int32, d IntensifyDebit) DebitFailure {
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.players[uid]
	if p == nil {
		return DebitMissingEquip
	}
	// --- 扣减前复核（只读；任一失败立即退出，零改动）---
	if d.Gold > 0 && p.Gold < d.Gold {
		return DebitNoGold
	}
	// 强化石按 items 优先、旧账本兜底复核（见 StoneBalanceLocked）。
	for id, n := range d.StoneUse {
		if n > 0 && s.StoneBalanceLocked(uid, id) < n {
			return DebitNoStone
		}
	}
	for _, id := range d.RemoveIDs {
		if !equipExistsLocked(s.playerEquips[uid], id) {
			return DebitMissingEquip
		}
		if isPendingRemouldEquipLocked(p, id) {
			return DebitPendingRemould
		}
	}
	// 目标装备同样必须复核（审计 N5）：阶段A 与阶段B 之间目标可能已被并发
	// 请求吃掉，此时写回会把一件已不存在的装备"复活"回背包。
	// 目标也不得出现在材料清单里：删材料会先让目标消失，写回必然失败。
	if d.Equip != nil {
		if !equipExistsLocked(s.playerEquips[uid], d.Equip.ID) {
			return DebitMissingEquip
		}
		if isPendingRemouldEquipLocked(p, d.Equip.ID) {
			return DebitPendingRemould
		}
		for _, id := range d.RemoveIDs {
			if id == d.Equip.ID {
				return DebitMissingEquip
			}
		}
		// 审计 N5：乐观锁。阶段A 算出的结果只对"阶段A 读到的那个版本"有效；
		// 锁内版本已被别的请求推进时必须原子拒绝（零扣减、零写回、不落盘），
		// 否则弱结果会覆盖强结果。比对放在任何扣减之前。
		if d.ExpectedSet {
			if err := checkExpectedLocked(s.playerEquips[uid], d); err != DebitOK {
				return err
			}
		}
	}

	// --- 先算出"删材料 + 替换目标"后的背包（仍不落地）---
	// 必须基于【删除后】的切片做替换：用删除前的切片会把材料一并写回。
	nextEquips := s.playerEquips[uid]
	if len(d.RemoveIDs) > 0 {
		nextEquips = removeEquipsLocked(nextEquips, d.RemoveIDs)
	}
	if d.Equip != nil {
		// 只替换、不追加：目标不存在时返回 false（绝不复活）。
		// 复核已保证存在且不在 RemoveIDs 中，故此处失败同样发生在扣减之前。
		replaced := false
		nextEquips, replaced = replaceEquipLocked(nextEquips, d.Equip)
		if !replaced {
			return DebitMissingEquip
		}
	}

	// --- 统一扣减（顺序不可乱：先石头、再钱、最后写回装备）---
	// 石头提到金币之前：applyStoneDebitsLocked 是"全量预检后才落地"的两段式，
	// 失败时零改动即可直接返回，从而杜绝"扣了金币却报石头不足"的半成品状态。
	if !s.applyStoneDebitsLocked(uid, d.StoneUse) {
		return DebitNoStone
	}
	if d.Gold > 0 {
		p.Gold -= d.Gold
	}
	s.playerEquips[uid] = nextEquips
	// 强化抬主属性/副词条 ⇒ 装备正被穿戴时，对应战姬战力必须同源刷新。
	if d.Equip != nil {
		s.refreshArmorGirlCombatLocked(uid, d.Equip.AgID)
	}
	// ---- t29 任务事件：装备强化一定次数（TaskData funType=11）----
	//
	// 放在扣减成功之后：只有真扣了钱的强化才计数，失败的强化不能刷进度。
	// recordTaskEventLocked 是持锁版，本函数已持 s.mu，不会重复取锁；
	// 落盘由下面同一处 saveLocked 覆盖。
	s.recordTaskEventLocked(uid, TaskCounterEquipIntensify, 1)
	if d.Gold > 0 {
		s.recordTaskEventLocked(uid, TaskCounterGoldSpent, int32(d.Gold))
	}
	s.recomputeTaskProgressLocked(uid)
	s.savePlayerLocked(uid)
	return DebitOK
}

// equipExistsLocked 在已持锁的前提下判断某件装备是否还在背包里。
func equipExistsLocked(equips []*model.PlayerEquip, id int32) bool {
	for _, e := range equips {
		if e != nil && e.ID == id {
			return true
		}
	}
	return false
}

// findEquipLocked 在已持锁的前提下取回背包里的装备指针（不存在返回 nil）。
func findEquipLocked(equips []*model.PlayerEquip, id int32) *model.PlayerEquip {
	for _, e := range equips {
		if e != nil && e.ID == id {
			return e
		}
	}
	return nil
}

// checkExpectedLocked 复核目标装备自阶段A 以来没有被别的请求改动过（审计 N5）。
//
// 只比对【真实值】的 Enhanced 与 UpdateTime：
//   - Enhanced 变化 = 已经有人用别的一批材料强化过，本次的结果基于旧等级，
//     写回会把更强的那一版覆盖回弱版本；
//   - UpdateTime 变化 = 装备以任何形式的写回落过盘（强化/合成/穿戴/重铸），
//     本次的阶段A 计算同样已经过期。
//
// 这里刻意用「任一不同即失败」而不是「新的必须更大」：UpdateTime 是字符串
// 毫秒时间戳，只要语义上是"版本号"就能用相等性判断，不引入大小比较的歧义。
func checkExpectedLocked(equips []*model.PlayerEquip, d IntensifyDebit) DebitFailure {
	cur := findEquipLocked(equips, d.Equip.ID)
	if cur == nil {
		return DebitMissingEquip
	}
	if d.ExpectedEquipID != 0 && d.ExpectedEquipID != d.Equip.ID {
		return DebitStale
	}
	if cur.Enhanced != d.ExpectedEnhanced {
		return DebitStale
	}
	if cur.UpdateTime != d.ExpectedUpdateTime {
		return DebitStale
	}
	return DebitOK
}

// removeEquipsLocked 在已持锁的前提下批量删除装备（保持其余元素相对顺序）。
func removeEquipsLocked(equips []*model.PlayerEquip, ids []int32) []*model.PlayerEquip {
	drop := make(map[int32]bool, len(ids))
	for _, id := range ids {
		drop[id] = true
	}
	out := make([]*model.PlayerEquip, 0, len(equips))
	for _, e := range equips {
		if e != nil && drop[e.ID] {
			continue
		}
		out = append(out, e)
	}
	return out
}

// replaceEquipLocked 在已持锁的前提下【只替换】一件已存在的装备。
//
// ok=false 表示目标不在背包里：调用方必须放弃写回，绝不允许追加
// （审计 N5：强化写回一旦走"不存在则追加"，就会把并发删除的装备复活）。
func replaceEquipLocked(equips []*model.PlayerEquip, e *model.PlayerEquip) ([]*model.PlayerEquip, bool) {
	for i, cur := range equips {
		if cur != nil && cur.ID == e.ID {
			equips[i] = e
			return equips, true
		}
	}
	return equips, false
}

// EquipMakeCommitResult 描述单写锁装备制造提交结果。
type EquipMakeCommitResult uint8

const (
	EquipMakeOK EquipMakeCommitResult = iota
	EquipMakeNoPlayer
	EquipMakeBagLimit
	EquipMakeNoItem
)

func clonePlayerEquip(src *model.PlayerEquip) *model.PlayerEquip {
	return clonePlayerEquipDeep(src)
}

// CommitEquipMake 在同一把写锁内完成：背包上限复核 -> 材料余额复核 -> 原子分配装备 ID(maxID+1) ->
// 扣减材料 -> 装备归一并入库 -> 落盘。消除锁外遍历 maxID+1 导致的 ID 碰撞与先发后扣隐患。
func (s *Store) CommitEquipMake(uid, costItemID, costCount int32, template *model.PlayerEquip) (EquipMakeCommitResult, *model.PlayerEquip, *model.PlayerItem) {
	if template == nil {
		return EquipMakeNoPlayer, nil, nil
	}
	equipCfg := config.GetConfigManager()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.players[uid] == nil {
		return EquipMakeNoPlayer, nil, nil
	}
	if int32(len(s.playerEquips[uid])) >= s.equipBagSizeLocked(uid) {
		return EquipMakeBagLimit, nil, nil
	}

	var costItem *model.PlayerItem
	if costItemID > 0 && costCount > 0 {
		bucket := s.playerItems[uid]
		if bucket == nil {
			return EquipMakeNoItem, nil, nil
		}
		it := bucket[costItemID]
		if it == nil || it.Count < costCount {
			return EquipMakeNoItem, nil, nil
		}
		costItem = it
	}

	var maxID int32 = 70000000
	for _, cur := range s.playerEquips[uid] {
		if cur != nil && cur.ID > maxID {
			maxID = cur.ID
		}
	}

	made := clonePlayerEquip(template)
	made.ID = maxID + 1
	made.UpdateTime = s.NextEquipUpdateTime()
	NormalizeEquipSuitID(made, equipCfg)
	InitEquipMainAttrsOnInsert(made, equipCfg)
	NormalizeEquipExtraQuality(made, equipCfg)

	var consumedSnap *model.PlayerItem
	if costItem != nil {
		costItem.Count -= costCount
		costItem.UpdateTime = s.nextItemUpdateTimeLocked()
		rem := costItem.Count
		if rem <= 0 {
			rem = 0
			delete(s.playerItems[uid], costItemID)
		}
		consumedSnap = &model.PlayerItem{
			ID:         costItemID,
			Count:      rem,
			UpdateTime: costItem.UpdateTime,
		}
	}

	s.playerEquips[uid] = append(s.playerEquips[uid], made)
	s.savePlayerLocked(uid)
	return EquipMakeOK, clonePlayerEquip(made), consumedSnap
}
