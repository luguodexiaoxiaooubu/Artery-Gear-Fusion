package storage

// ============================================================================
// 装备实例主属性归一（t5，『主属性 attr_0 / 数值 0』根因修复）
//
// 根因：掉落铸造 mintDropEquipLocked（pve_settle_drops.go）历史上只落
// ID/TableID/SuitID/Quality 四个字段，MainAttrs 留 nil；EquipToPb 于是回退成
// emptyPropValPb()（propEnum=0 / value=0），客户端 I18nUtility.GetAttrName(0)
// 查不到本地化 key 回退原串 'attr_0'、数值显示 0；AG 详情面板的装备加成也一起归零。
//
// 修法（两段）：
//  1. 源头：铸造时按配表真源填 MainAttrs（见 pve_settle_drops.go 的
//     equipMainAttrForMint），配表没给就记一次告警并保持 nil —— 绝不臆造；
//  2. 存量：本文件的 NormalizeEquipMainAttrs 挂在与 NormalizeEquipSuitID 完全
//     相同的三处入口（AddEquip / applySnapshotLocked / mergeShardLocked），
//     加载期把坏档补成配表值，不丢档、幂等、只补空不覆盖已有数值。
//
// 主属性真源：ItemshowData 的 description_ex1（客户端 Utility.ConstructEquip
// 与装备 Tooltip 用的是同一份），由 work/_gen_itemshow_equip_attr.py 从
// client_dump/lua/Game/Excel/ItemshowData_Xls.lua 重建进 server/data/config。
// ============================================================================

import (
	"log"
	"math/rand"
	"sync"
	"sync/atomic"

	"server/config"
	"server/game"
	"server/model"
)

var (
	equipMainAttrNormalizeCount int64
	// 归一失败的告警按 tableId 去重：一个配表没填主属性的 tableId 只报一次，
	// 避免整包存档加载时刷出几百条同样的日志。
	equipMainAttrWarnSeen sync.Map
	// 归一成功的日志预算（首 20 条带实例号，之后只计数），防止刷屏。
	equipMainAttrLogBudget int64 = 20
)

// EquipMainAttrsInvalid 报告一件装备实例是否缺少可用的主属性。
//
// 判定口径与客户端一致：propEnum<=0 会让客户端显示 'attr_0'，value<=0 会显示 0，
// 两者都算坏数据。e 为 nil 时返回 false（无可修）。
func EquipMainAttrsInvalid(e *model.PlayerEquip) bool {
	if e == nil {
		return false
	}
	a := e.MainAttrs
	return a == nil || a.PropEnum <= 0 || a.Value <= 0
}

// equipMainAttrFromConfig 按配表真源解析一件装备应有的主属性实例值。
//
// 取不到（表未加载 / 该 tableId 配表没填 / 槽位 4~6 的随机主属性池）时返回 nil，
// 调用方必须保持原状 —— 服务端不臆造数值。
func equipMainAttrFromConfig(cfg *config.ConfigManager, tableID int32) *model.EquipSubAttr {
	if cfg == nil || tableID <= 0 {
		return nil
	}
	prop, value, ok := cfg.ResolveEquipMainAttr(tableID, nil)
	if !ok || prop <= 0 || value <= 0 {
		return nil
	}
	// PropID 留 0：客户端 EquipData.Init 只用 propEnum/value 求面板属性，
	// PropID 是副词条的随机池 id（主属性没有池）。
	return &model.EquipSubAttr{PropEnum: prop, Value: value}
}

// NormalizeEquipMainAttrs 把缺失/归零的主属性补成配表值；返回是否发生修正。
//
// 幂等且保守：
//   - e == nil / cfg == nil / 配表未加载 → 零改动（"无从判断"不等于坏数据，
//     storage 的 Load 早于 config 初始化）；
//   - MainAttrs 已有合法值 → 零改动（绝不覆盖既有数值，包括玩家已强化过的）；
//   - 配表没有可信主属性 → 只记一条按 tableId 去重的告警，保持原值。
func NormalizeEquipMainAttrs(e *model.PlayerEquip, cfg *config.ConfigManager) bool {
	if e == nil || cfg == nil || !cfg.IsLoaded() {
		return false
	}
	if !EquipMainAttrsInvalid(e) {
		return false
	}
	attr := equipMainAttrFromConfig(cfg, e.TableID)
	if attr == nil {
		if _, seen := equipMainAttrWarnSeen.LoadOrStore(e.TableID, struct{}{}); !seen {
			log.Printf("[STORE] equip 主属性无可信配表来源（ItemshowData 未填主属性 / 槽位4~6随机池），保持原值: tableId=%d（同类告警按 tableId 去重）",
				e.TableID)
		}
		return false
	}
	atomic.AddInt64(&equipMainAttrNormalizeCount, 1)
	if atomic.AddInt64(&equipMainAttrLogBudget, -1) >= 0 {
		log.Printf("[STORE] normalized equip mainAttrs: equip=%d tableId=%d agid=%d prop=%d value=%d",
			e.ID, e.TableID, e.AgID, attr.PropEnum, attr.Value)
	}
	e.MainAttrs = attr
	return true
}

// EnsureEquipMainAttrsNormalized 在配表可用后对【全量存量装备】做一次主属性归一。
//
// 为什么需要它：main.go:45 的 storage.GetStore() 会在任何 config 调用之前载入存档，
// 所以 applySnapshotLocked / mergeShardLocked 里的 NormalizeEquipMainAttrs 只能兜住
// "载入时配表已经就绪"的场景（测试/热重载）；真正启动时那次载入是空转的。
// 本函数由 main 在 GetStore 之后调用，内部才第一次触发 config 懒加载，
// 修复后立即落盘（只补空，绝不覆盖既有数值），并用 swept 标记保证只跑一次。
func (s *Store) EnsureEquipMainAttrsNormalized() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.equipMainAttrSwept {
		return
	}
	cfg := config.GetConfigManager() // 触发配表懒加载（失败即 fail-fast，与既有启动路径一致）
	if cfg == nil || !cfg.IsLoaded() {
		return // 配表没起来：保持未 swept，下次调用再试
	}
	s.equipMainAttrSwept = true
	fixed := 0
	for uid, list := range s.playerEquips {
		uidFixed := false
		for _, e := range list {
			if NormalizeEquipMainAttrs(e, cfg) {
				fixed++
				uidFixed = true
			}
			if normalizeEquipSubAttrLocksWithConfig(e, cfg) {
				uidFixed = true
			}
		}
		if uidFixed {
			s.markPlayerDirtyLocked(uid)
		}
	}
	if fixed > 0 {
		s.saveDirtyLocked()
	}
	if oathFixed := s.normalizeOathRippleSlotsLocked(cfg); oathFixed > 0 {
		log.Printf("[STORE] 存量誓约涟漪槽位归一完成：补齐 %d 名战姬", oathFixed)
	}
	log.Printf("[STORE] 存量装备主属性归一完成：修复 %d 件（attr_0/0 → ItemshowData 真源），累计 %d",
		fixed, EquipMainAttrNormalizeCount())
}

// EquipMainAttrNormalizeCount 返回进程内累计主属性归一成功次数（测试/监控用）。
func EquipMainAttrNormalizeCount() int64 {
	return atomic.LoadInt64(&equipMainAttrNormalizeCount)
}

// EquipMainAttrForTest 暴露配表→实例主属性的解析口径供跨包用例断言（测试支撑面，
// 与 MintDropEquipForTest 同族；生产代码不得调用）。
func EquipMainAttrForTest(cfg *config.ConfigManager, tableID int32) *model.EquipSubAttr {
	return equipMainAttrFromConfig(cfg, tableID)
}

// InitEquipMainAttrsOnInsert 入库/铸造统一收口：幂等补齐主属性，绝不覆盖已有正值。
//
// 规则：MainAttrs 已合法（非 nil 且枚举/数值皆正）→ 零改动直接返回（读档重建稳定）；
// 部位 4/5/6（IsRandomMainAttrSlot）→ 用 game.RollRandomMainAttr 现场 roll 一条
// 合法随机主词条（11 候选/星级基础值/量纲换算）；其余部位 → 复用 NormalizeEquipMainAttrs
// 配表真源（ItemshowData.description_ex1）；历史空壳 {atk,0} 视同缺失一并修复。
// InitEquipMainAttrsOnInsertWithRand 可注入随机源的入库收口（幂等语义与旧版一致）。
//
// EQ-6：优先使用配表显式固定主属性（ItemshowData.description_ex1），确保 115 件固定主属性的
// 槽位 4/5/6 特殊装备（如 49053004..86、49052044..58、49044005）不被随机池覆盖；
// 常规随机槽位 4/5/6 装备的 description_ex1 为空，equipMainAttrFromConfig 返回 nil 后仍走随机池。
func InitEquipMainAttrsOnInsertWithRand(e *model.PlayerEquip, cfg *config.ConfigManager, rnd *rand.Rand) {
	if e == nil || cfg == nil || !cfg.IsLoaded() {
		return
	}
	if !EquipMainAttrsInvalid(e) {
		return
	}
	if attr := equipMainAttrFromConfig(cfg, e.TableID); attr != nil {
		e.MainAttrs = attr
		return
	}
	if def, ok := cfg.GetEquip(e.TableID); ok && def != nil && game.IsRandomMainAttrSlot(def.Type) {
		if enum, v, ok := game.RollRandomMainAttrWithRand(def.Type, def.Star, rnd); ok {
			e.MainAttrs = &model.EquipSubAttr{PropEnum: enum, Value: v}
			return
		}
	}
	NormalizeEquipMainAttrs(e, cfg)
}

// InitEquipMainAttrsOnInsert 入库/铸造统一收口（全局源；显式源用 WithRand 版）。
func InitEquipMainAttrsOnInsert(e *model.PlayerEquip, cfg *config.ConfigManager) {
	InitEquipMainAttrsOnInsertWithRand(e, cfg, nil)
}

// ============================================================================
// 主属性「成长」纠正（t107）：值合法但过期
//
// 与上面 NormalizeEquipMainAttrs 的分工：那个只补 nil/0（空壳），救不了
// 「enhanced 已经 +7、主属性还停在 L0 基础值」的档 —— 现场存档 70000001 就是
// 3★ 攻击 73（L0）却标着 +7，客户端于是显示「攻击 73 ▶ 73」。
//
// 只对 enhanced>0 的装备动手，且只在重算值严格更大时写入：
//   - enhanced==0 的新装备一律不碰（配表值/roll 值都可能合法）；
//   - 重算值更小时保持原值（未来若有 buff/特殊档，绝不降级）。
// ============================================================================

var (
	equipMainAttrGrowthFixCount  int64
	equipMainAttrGrowthLogBudget int64 = 20
)

// NormalizeEquipMainAttrGrowth 按增强等级重算主属性；返回是否发生纠正。
func NormalizeEquipMainAttrGrowth(e *model.PlayerEquip, cfg *config.ConfigManager) bool {
	if e == nil || cfg == nil || !cfg.IsLoaded() || e.Enhanced <= 0 {
		return false
	}
	if EquipMainAttrsInvalid(e) {
		return false // 空壳交给 NormalizeEquipMainAttrs 按配表补
	}
	def, ok := cfg.GetEquip(e.TableID)
	if !ok || def == nil || def.Star <= 0 {
		return false
	}
	inst := ModelToEquipInst(e)
	if inst == nil || inst.MainAttrs == nil {
		return false
	}
	before := inst.MainAttrs.Value
	if game.ApplyMainAttrGrowth(inst, def.Star, e.Enhanced) == 0 {
		return false
	}
	if inst.MainAttrs.Value <= before {
		return false
	}
	e.MainAttrs.Value = inst.MainAttrs.Value
	e.MainAttrs.Intensify = inst.MainAttrs.Intensify
	atomic.AddInt64(&equipMainAttrGrowthFixCount, 1)
	if atomic.AddInt64(&equipMainAttrGrowthLogBudget, -1) >= 0 {
		log.Printf("[STORE] corrected equip mainAttr growth: equip=%d tableId=%d enhanced=%d value %d -> %d",
			e.ID, e.TableID, e.Enhanced, before, inst.MainAttrs.Value)
	}
	return true
}

// EnsureEquipMainAttrGrowthNormalized 在配表可用后对全量存量装备做一次成长纠正。
// 必须在 EnsureEquipMainAttrsNormalized 之后调用（先补空壳，再算成长）。
func (s *Store) EnsureEquipMainAttrGrowthNormalized() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.equipGrowthSwept {
		return
	}
	cfg := config.GetConfigManager()
	if cfg == nil || !cfg.IsLoaded() {
		return // 配表没起来：保持未 swept，下次再试
	}
	s.equipGrowthSwept = true
	fixed := 0
	for uid, list := range s.playerEquips {
		uidFixed := false
		for _, e := range list {
			if NormalizeEquipMainAttrGrowth(e, cfg) {
				fixed++
				uidFixed = true
			}
		}
		if uidFixed {
			s.markPlayerDirtyLocked(uid)
		}
	}
	if fixed > 0 {
		s.saveDirtyLocked()
	}
	log.Printf("[STORE] 存量装备主属性成长纠正完成：%d 件（L0 基础值 → 按 enhanced 重算）", fixed)
}

// ============================================================================
// 装备副词条星级/ExtraQuality 归一（t8，实机素材资格'附加属性为0星'根因修复）
//
// 根因：部分掉落铸造和装备制作未给 ExtraQuality 赋值，默认为 0。
// 客户端在合成（UIEquipBagCtrl:OnEquipCellBtnClick）和强化判定时，
// 依据 equip.extraQuality 校验是否满足 EquipfusionData_Xls 的 changeStar。
// 当 extraQuality == 0 时，客户端报错"该装备附加属性为0星属性，不能作为4星装备的素材使用"，
// 同时 Utility.ConstructEquip 角标会因 extraQuality != star 强制点亮 0 星。
//
// 修复规则：
//   - 幂等保守：仅在 ExtraQuality <= 0 且配表可查时修补为 def.Star；
//   - 已有合法正值绝不修改；
//   - 零改动不触发 saveLocked。
// ============================================================================

var (
	equipExtraQualityNormalizeCount int64
)

// NormalizeEquipExtraQuality 保证装备 ExtraQuality 与配表星级对齐。
func NormalizeEquipExtraQuality(e *model.PlayerEquip, cfg *config.ConfigManager) bool {
	if e == nil || e.ExtraQuality > 0 || cfg == nil {
		return false
	}
	equipCfg, ok := cfg.GetEquip(e.TableID)
	if !ok || equipCfg == nil || equipCfg.Star <= 0 {
		return false
	}
	e.ExtraQuality = equipCfg.Star
	atomic.AddInt64(&equipExtraQualityNormalizeCount, 1)
	return true
}

// ============================================================================
// 装备副词条误锁归一（存量坏档幂等修复）
//
// 根因：历史 4047 EquipRemould 误将洗练锁定写入 PropVal.lock（该字段实际为强化解锁锁），
// 导致已达对应强化解锁等级（SystemconfigData_Xls[99900118].data2={3,6,10,15}）的副词条被
// 永久锁死，在战姬面板与战斗属性计算中被跳过。
//
// 修复规则（严格幂等）：
//   - 仅对 i < len(unlockLvs) && e.Enhanced >= unlockLvs[i] && e.ExtraAttrs[i].Lock == true 恢复为 Lock=false；
//   - 未达解锁等级的 Lock=true 保持不变，绝不越权提前解锁。
// ============================================================================

const sysCfgSubAttrUnlockLevelsStorage int32 = 99900118

func normalizeEquipSubAttrLocksWithLevels(e *model.PlayerEquip, unlockLvs []int32) bool {
	if e == nil || len(e.ExtraAttrs) == 0 || len(unlockLvs) == 0 {
		return false
	}
	changed := false
	for i := range e.ExtraAttrs {
		if i < len(unlockLvs) && e.Enhanced >= unlockLvs[i] && e.ExtraAttrs[i].Lock {
			e.ExtraAttrs[i].Lock = false
			changed = true
		}
	}
	return changed
}

// normalizeEquipSubAttrLocksWithConfig 使用已就绪的 cfg（不触发懒加载）修复误锁副词条，
// 供 Load / applySnapshotLocked / RunDeferredPostLoadConfigRepairs 在持锁路径安全复用。
func normalizeEquipSubAttrLocksWithConfig(e *model.PlayerEquip, cfg *config.ConfigManager) bool {
	if e == nil || len(e.ExtraAttrs) == 0 || cfg == nil || !cfg.IsLoaded() {
		return false
	}
	sc, ok := cfg.GetSystemConfig(sysCfgSubAttrUnlockLevelsStorage)
	if !ok || sc == nil {
		return false
	}
	return normalizeEquipSubAttrLocksWithLevels(e, sc.Data2Ints())
}

// NormalizeEquipSubAttrLocks 幂等修复受损装备上已达解锁强化等级却仍 Lock=true 的副词条。
func NormalizeEquipSubAttrLocks(e *model.PlayerEquip) bool {
	if e == nil || len(e.ExtraAttrs) == 0 {
		return false
	}
	return normalizeEquipSubAttrLocksWithLevels(e, game.SubAttrUnlockLevelsOf())
}
