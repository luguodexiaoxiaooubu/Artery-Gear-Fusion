package game

// ============================================================================
// CmdID 4006 装备强化 —— 副词条跳点的唯一收敛点
// 依据：docs/team/plans/equip-subattr-engine.md §10.5 / 施工单 §4
//
// 本文件只放"当前无法实证"的假设逻辑（A1~A4）。协议层、handler、测试都不得
// 直接引用假设常量；日后拿到真机样本，只需替换本文件里的三个 Roll* 与 Max*。
// ============================================================================

import (
	"math/rand"
	"sync"
	"time"

	"server/config"
	"server/model"
)

// NewAttrInitialIntensify 假设 A2 的旧出处：新词条初始档位（t31 起生产新逻辑改用正态采样，
// 本常量仅保留供旧测试引用；intensify 取 0/1 会让客户端崩，合法档位恒为 2..5）。
const NewAttrInitialIntensify int32 = 2

// 用户授权新规则（t31，STANDARD_PARAMETERS.md D-2/D-3，非原版配表参数）：
// 非固定装备新词条档位正态分布。固定模板（extraNum lo==hi，含 {0,0}）旁路本分布。
const (
	SubAttrTierMu    = 3.5 // 正态均值（档位尺度），全局统一
	SubAttrTierSigma = 1.0 // 正态标准差（档位尺度），全局统一
)

// SubAttrTierMin/Max 档位合法区间（与 regionColour 全表值域 {2,3,4,5} 一致，已证实）。
const (
	SubAttrTierMin int32 = 2
	SubAttrTierMax int32 = 5
)

// SubAttrUnlockCrossed 统计 (oldEnhanced, newEnhanced] 内跨过的解锁档位数。
//
// levels 由调用方注入（生产 = SubAttrUnlockLevelsOf()），因此本函数是纯函数：
// 相同入参必得相同结果，测试可用 {3,6} 等不同档位证明行为随配置变化。
func SubAttrUnlockCrossed(levels []int32, oldEnhanced, newEnhanced int32) int32 {
	if newEnhanced <= oldEnhanced {
		return 0
	}
	var crossed int32
	for _, lv := range levels {
		if oldEnhanced < lv && newEnhanced >= lv {
			crossed++
		}
	}
	return crossed
}

// MaxSubAttrHardCap 客户端 extraAttrs 的硬上限（4 条）。
const MaxSubAttrHardCap = 4

type SubAttr = model.SubAttr

// SubAttrEvent 一次词条变化事件；由 applySubAttrEvents 落到装备上。
// IsNew=true 表示新增词条（客户端靠"旧快照中不存在该 propEnum"点亮 New 动画）。
type SubAttrEvent struct {
	PropEnum  int32
	PropID    int32
	Intensify int32
	Value     int32
	IsNew     bool
	Unlock    bool // 纯解锁事件：只清 Lock，档位数值原样保留
}

type EquipInst = model.EquipInst

// --- RNG（测试可固定种子；生产由进程启动时间播种） ---

var (
	subAttrRandMu sync.Mutex
	subAttrRand   = rand.New(rand.NewSource(time.Now().UnixNano()))
)

// SeedSubAttrRand 固定副词条随机种子（仅测试/复现用）。
func SeedSubAttrRand(seed int64) {
	subAttrRandMu.Lock()
	defer subAttrRandMu.Unlock()
	subAttrRand = rand.New(rand.NewSource(seed))
}

// subAttrIntn 返回 [0,n) 的伪随机数；n<=0 返回 0（永不 panic）。
func subAttrIntn(n int) int {
	if n <= 0 {
		return 0
	}
	subAttrRandMu.Lock()
	defer subAttrRandMu.Unlock()
	return subAttrRand.Intn(n)
}

// rollSubAttrTier 正态档位采样（t31 用户新规则 D-2/D-3/D-4/D-6，非原版参数）：
// X ~ N(μ=3.5, σ=1.0)，四舍五入后钳制到 [SubAttrTierMin, SubAttrTierMax]，越界直接钳制。
// r==nil 走锁定全局源（加锁，与 subAttrIntn 同口径），r!=nil 走显式源（调用方负责串行，
// 单测可复现）。每次调用独立采样（D-6 逐词条独立）。X>0 恒成立，int32(X+0.5) 即四舍五入。
func rollSubAttrTier(r *rand.Rand) int32 {
	var x float64
	if r != nil {
		x = SubAttrTierMu + SubAttrTierSigma*r.NormFloat64()
	} else {
		subAttrRandMu.Lock()
		x = SubAttrTierMu + SubAttrTierSigma*subAttrRand.NormFloat64()
		subAttrRandMu.Unlock()
	}
	t := int32(x + 0.5)
	if t < SubAttrTierMin {
		return SubAttrTierMin
	}
	if t > SubAttrTierMax {
		return SubAttrTierMax
	}
	return t
}

// rollAntiNormalCount 反正态条数采样（t31 用户新规则 D-7/D-8，非原版参数）：
// 对称 V 形权重 w(k)=1+|k-mid|，mid=(lo+hi)/2，按 w/Σw 归一掷出。整数实现
// w2(k)=2+|2k-lo-hi|（恒为整数），掷 [0,Σw2) 落点走累计权重。
// lo==hi（固定模板，含 {0,0}）直接返回 lo，旁路分布（D-1/D-8）。
// 调用方须保证 0<=lo<=hi<=MaxSubAttrHardCap（InitialSubAttrCountRange 已保证）。
func rollAntiNormalCount(lo, hi int, r *rand.Rand) int {
	if hi <= lo {
		return lo
	}
	total := 0
	for k := lo; k <= hi; k++ {
		d := 2*k - lo - hi
		if d < 0 {
			d = -d
		}
		total += 2 + d
	}
	draw := subAttrIntnWithRand(r, total)
	for k := lo; k <= hi; k++ {
		d := 2*k - lo - hi
		if d < 0 {
			d = -d
		}
		draw -= 2 + d
		if draw < 0 {
			return k
		}
	}
	return hi // 兜底（数学上不可达）：返回上界，绝不 panic
}

// EquipQualityForSubAttrCount 按原版口径（Help_content_100501 / UIEquipTipCtrl.lua:399 /
// SpecialgoodsData[4] / Systemconfig[99900160]=2）由副词条数量映射整件装备品质：
//
//	0条=1(白) / 1条=2(绿) / 2条=3(蓝) / 3条=4(紫) / 4条=5(金)，钳制在 [1, 5]。
func EquipQualityForSubAttrCount(subAttrCount int) int32 {
	q := int32(1 + subAttrCount)
	if q < 1 {
		return 1
	}
	if q > 5 {
		return 5
	}
	return q
}

// RollSubAttrIntensify 原版纯解锁口径（Help_content_100501 + Systemconfig[99900118]={3,6,10,15}）：
// 副词条在装备获取时已全部生成并锁定，强化跨过 3/6/10/15 档时仅把对应下标已存在的锁定词条
// 置为解锁（Lock=false），绝不向空槽追加新词条，也不改档位/数值/品质。
func RollSubAttrIntensify(e *EquipInst, oldEnhanced, newEnhanced int32) []SubAttrEvent {
	if e == nil || newEnhanced <= oldEnhanced || len(e.ExtraAttrs) == 0 {
		return nil
	}
	// 解锁档位以配表为唯一来源（SystemconfigData_Xls[99900118].data2）。
	// 配表缺失由 config 加载期 fail-fast 拦截，运行期返回 nil 即"无解锁档"。
	levels := SubAttrUnlockLevelsOf()
	if len(levels) == 0 {
		return nil
	}
	var crossed []int
	for i, lv := range levels {
		if oldEnhanced < lv && newEnhanced >= lv {
			crossed = append(crossed, i)
		}
	}
	if len(crossed) == 0 {
		return nil
	}

	evts := make([]SubAttrEvent, 0, len(crossed))
	for _, idx := range crossed {
		if idx < len(e.ExtraAttrs) && e.ExtraAttrs[idx].Lock {
			a := e.ExtraAttrs[idx]
			evts = append(evts, SubAttrEvent{
				PropEnum:  a.PropEnum,
				PropID:    a.PropID,
				Intensify: a.Intensify,
				Value:     a.Value,
				Unlock:    true,
			})
		}
	}
	if len(evts) == 0 {
		return nil
	}
	return evts
}

// subAttrRangeUsable t3 修复：候选行在目标档位必须有【正值】区间才可被抽取。
//
// 配表存在 regionValue=[0,1,1,1,1] 一类退化行，其 2 档区间为 [0,0]：抽中即产出
// value=0 的无效词条（客户端 GetAttrValueString 按 value*0.001*100 渲染为 "0.0%"，
// 实证：PoC 掉落 70000559 atkVary=0）。max<=0 即剔除；min==0 的宽区间掷出 0 的
// 残余概率由各 roll 点重掷兜底（见 rollSubAttrsForStar 的 value<=0 跳过）。
func subAttrRangeUsable(propID, intensify int32) bool {
	_, max, ok := config.GetConfigManager().GetSubAttrRange(propID, intensify)
	if !ok {
		return false
	}
	return max > 0
}

// PickSubAttrPropIDForStarWithRand 在指定星级标准副词条池中，按 targetIntensify 档位与未占用属性集均匀抽一个 propID。
// 与全局 PickSubAttrPropID 不同，本函数严格按星级隔离候选池（config.SubAttrCandidatesForStar），
// 防止 2★~6★ 装备重掷时串星级或抽到 7★/8★、序章/NPC 词条行。
func PickSubAttrPropIDForStarWithRand(star, targetIntensify int32, used map[int32]bool, r *rand.Rand) (propID, propEnum int32, ok bool) {
	cfg := config.GetConfigManager()
	cands := cfg.SubAttrCandidatesForStar(star, targetIntensify)
	if len(cands) == 0 {
		return 0, 0, false
	}
	type eligible struct {
		pid  int32
		enum int32
	}
	pool := make([]eligible, 0, len(cands))
	for _, pid := range cands {
		enum, has := cfg.SubAttrPropEnum(pid)
		if !has {
			continue
		}
		if used != nil && used[enum] {
			continue
		}
		if !subAttrRangeUsable(pid, targetIntensify) {
			continue
		}
		pool = append(pool, eligible{pid: pid, enum: enum})
	}
	if len(pool) == 0 {
		return 0, 0, false
	}
	chosen := pool[subAttrIntnWithRand(r, len(pool))]
	return chosen.pid, chosen.enum, true
}

// PickSubAttrPropIDForStar 从指定星级标准副词条池中均匀抽一个未占用的 propID（全局随机源）。
func PickSubAttrPropIDForStar(star, targetIntensify int32, used map[int32]bool) (propID, propEnum int32, ok bool) {
	return PickSubAttrPropIDForStarWithRand(star, targetIntensify, used, nil)
}

// PickSubAttrPropID 从"RegionColour 覆盖 targetIntensify"的候选池中均匀抽一个 propID。
//
// 【红线 2 的唯一定义处】候选池必须按目标档位过滤（config.SubAttrCandidates）：
// 5 行 [5] 退化配置在 2/3/4 档不可用，否则产出的词条档位与 regionColour 不匹配。
// t3 追加：零值退化行（该档 max<=0）同样不可抽取，见 subAttrRangeUsable。
func PickSubAttrPropID(targetIntensify int32, used map[int32]bool) (propID, propEnum int32, ok bool) {
	cfg := config.GetConfigManager()
	cands := cfg.SubAttrCandidates(targetIntensify)
	if len(cands) == 0 {
		return 0, 0, false
	}
	for attempt := 0; attempt < 32; attempt++ {
		pid := cands[subAttrIntn(len(cands))]
		enum, has := cfg.SubAttrPropEnum(pid)
		if !has {
			continue
		}
		if used != nil && used[enum] {
			continue
		}
		if !subAttrRangeUsable(pid, targetIntensify) {
			continue
		}
		return pid, enum, true
	}
	return 0, 0, false
}

// RollSubAttrValue 假设 A3：在 [RegionValue[i], RegionValue[i+1]-1] 内均匀取整。
// ok=false 表示该 propID 不覆盖该档位，调用方必须跳过。
func RollSubAttrValue(propID, intensify int32) (value int32, ok bool) {
	min, max, ok := config.GetConfigManager().GetSubAttrRange(propID, intensify)
	if !ok {
		return 0, false
	}
	return min + int32(subAttrIntn(int(max-min+1))), true
}

// MaxSubAttrCount 假设 A4：词条数量上限取 EquiplistData_Xls[tableId].extraNum[1]，
// 且不超过客户端硬上限 4。
func MaxSubAttrCount(e *EquipInst) int {
	if e == nil {
		return 0
	}
	cfg, ok := config.GetConfigManager().GetEquip(e.TableID)
	if !ok {
		return 0
	}
	n := 0
	if l := len(cfg.ExtraNum); l >= 2 {
		n = int(cfg.ExtraNum[1])
	} else if l == 1 {
		n = int(cfg.ExtraNum[0])
	}
	if n > MaxSubAttrHardCap {
		n = MaxSubAttrHardCap
	}
	if n < 0 {
		n = 0
	}
	return n
}

// ApplySubAttrEvents 把事件落到装备上：新词条 append 到尾部、no 严格递增，
// 已有词条就地更新且绝不重排（C6）。
func ApplySubAttrEvents(e *EquipInst, evts []SubAttrEvent) {
	if e == nil || len(evts) == 0 {
		return
	}
	nextNo := int32(0)
	for _, a := range e.ExtraAttrs {
		if a.No > nextNo {
			nextNo = a.No
		}
	}
	for _, ev := range evts {
		if ev.IsNew {
			nextNo++
			e.ExtraAttrs = append(e.ExtraAttrs, SubAttr{
				PropEnum:  ev.PropEnum,
				PropID:    ev.PropID,
				Intensify: ev.Intensify,
				Value:     ev.Value,
				No:        nextNo,
			})
			continue
		}
		if ev.Unlock {
			// 纯解锁：只把对应词条由锁定改为解锁，档位数值绝不重掷。
			for i := range e.ExtraAttrs {
				if e.ExtraAttrs[i].PropEnum == ev.PropEnum {
					e.ExtraAttrs[i].Lock = false
					break
				}
			}
			continue
		}
		for i := range e.ExtraAttrs {
			if e.ExtraAttrs[i].PropID == ev.PropID {
				e.ExtraAttrs[i].Intensify = ev.Intensify
				e.ExtraAttrs[i].Value = ev.Value
				break
			}
		}
	}
}

// InitialSubAttrCount 初始副词条条数下限：取 EquiplistData_Xls[tableId].extraNum[0]。
// 配表缺失或无条目返回 0；上限收敛到客户端硬上限 4。
// t3：该值是【下限】而非定值，实际条数见 RollInitialSubAttrCountWithRand。
func InitialSubAttrCount(tableID int32) int {
	lo, _ := InitialSubAttrCountRange(tableID)
	return lo
}

// InitialSubAttrCountRange 初始副词条条数区间 [lo, hi]。
//
// t3 根因：客户端 UIEquipTipCtrl（未解析预览，exrnum==0 分支）按 extraNum[1]/[2]
// 打印 I18n Random_Additional_Attributes_2=「随机获取%s-%s个附加属性」
// （41021012 extraNum=[1,3] 即承诺 1~3 条随机），而服务端恒取下限，导致
// 全库绝大多数掉落恰好 1 条副词条。lo=extraNum[0]，hi=extraNum[1]（缺省时=lo），
// 双双收敛到客户端硬上限 4；lo>hi 的异常配表按 lo 定值处理，绝不 panic。
func InitialSubAttrCountRange(tableID int32) (lo, hi int) {
	def, ok := config.GetConfigManager().GetEquip(tableID)
	if !ok || def == nil || len(def.ExtraNum) == 0 {
		return 0, 0
	}
	clamp := func(v int32) int {
		n := int(v)
		if n < 0 {
			return 0
		}
		if n > MaxSubAttrHardCap {
			return MaxSubAttrHardCap
		}
		return n
	}
	lo = clamp(def.ExtraNum[0])
	hi = lo
	if len(def.ExtraNum) >= 2 {
		hi = clamp(def.ExtraNum[1])
	}
	if hi < lo {
		hi = lo
	}
	return lo, hi
}

// RollInitialSubAttrCountWithRand 掷出本次掉落的初始条数（t31 用户新规则 D-7/D-8）：
// 反正态对称 V 形权重（rollAntiNormalCount），范围沿用 [lo,hi]（InitialSubAttrCountRange，
// clamp 4）；lo==hi 的固定模板直接返回 lo（D-1，含 {0,0} 恒 0 条）。
// r==nil 走锁定全局源，r!=nil 走显式源（口径与 subAttrIntnWithRand 一致）。
func RollInitialSubAttrCountWithRand(tableID int32, r *rand.Rand) int {
	lo, hi := InitialSubAttrCountRange(tableID)
	return rollAntiNormalCount(lo, hi, r)
}

// RollInitialSubAttrs 生成一件新装备的初始副词条，条数 = RollInitialSubAttrCountWithRand(tableID, nil)。
//
// 不变式（对任意 RNG 输出成立）：条数落在 InitialSubAttrCountRange 区间内；
// 全部锁定（Lock=true，增强 0 未到任何解锁档）；档位逐词条独立正态采样∈[2,5]
// （t31 用户新规则，固定模板除外）；No 从 1 严格递增；propEnum 去重；数值落在
// GetSubAttrRange(pid, tier) 区间内且恒>0（t3：零值退化行已剔除）。候选池耗尽时返回已凑条数，
// 绝不臆造非法词条。
// subAttrIntnWithRand 可注入随机源的骰子：r==nil 走锁定全局源（生产合法随机），
// r!=nil 走显式源（调用方负责串行，单测可复现）。n<=0 返回 0 永不 panic。
func subAttrIntnWithRand(r *rand.Rand, n int) int {
	if n <= 0 {
		return 0
	}
	if r != nil {
		return r.Intn(n)
	}
	return subAttrIntn(n)
}

// PickSubAttrPropIDWithRand 可注入随机源的候选抽取（口径与 PickSubAttrPropID 一致）。
func PickSubAttrPropIDWithRand(targetIntensify int32, used map[int32]bool, r *rand.Rand) (propID, propEnum int32, ok bool) {
	cfg := config.GetConfigManager()
	cands := cfg.SubAttrCandidates(targetIntensify)
	if len(cands) == 0 {
		return 0, 0, false
	}
	for attempt := 0; attempt < 32; attempt++ {
		pid := cands[subAttrIntnWithRand(r, len(cands))]
		enum, has := cfg.SubAttrPropEnum(pid)
		if !has {
			continue
		}
		if used != nil && used[enum] {
			continue
		}
		if !subAttrRangeUsable(pid, targetIntensify) {
			continue // t3：零值退化行不可抽取
		}
		return pid, enum, true
	}
	return 0, 0, false
}

// RollSubAttrValueWithRand 可注入随机源的区间掷值（口径与 RollSubAttrValue 一致）。
func RollSubAttrValueWithRand(propID, intensify int32, r *rand.Rand) (value int32, ok bool) {
	min, max, ok := config.GetConfigManager().GetSubAttrRange(propID, intensify)
	if !ok {
		return 0, false
	}
	return min + int32(subAttrIntnWithRand(r, int(max-min+1))), true
}

// rollSubAttrsForStar 在指定星级标准副词条池中生成 n 条互不重复、不与主属性同枚举的初始锁定副词条。
// minGold > 0 时先保底生成 minGold 条 5 档金词条，其余条数按 isFixed（恒 2 档）或正态采样（[2,5]）生成。
func rollSubAttrsForStar(star, mainPropEnum int32, n, minGold int, isFixed bool, r *rand.Rand) []SubAttr {
	if n <= 0 || star <= 0 {
		return nil
	}
	if n > MaxSubAttrHardCap {
		n = MaxSubAttrHardCap
	}
	if minGold < 0 {
		minGold = 0
	}
	if minGold > n {
		minGold = n
	}

	used := make(map[int32]bool, n+1)
	if mainPropEnum > 0 {
		used[mainPropEnum] = true
	}
	attrs := make([]SubAttr, 0, n)

	// 先保底生成 minGold 条 5 档金词条。
	for attempt := 0; len(attrs) < minGold && attempt < 8*minGold+32; attempt++ {
		propID, enum, ok := PickSubAttrPropIDForStarWithRand(star, SubAttrTierMax, used, r)
		if !ok {
			break // 1★ 等星级无正值词条池时直接退出，不串星
		}
		value, ok := RollSubAttrValueWithRand(propID, SubAttrTierMax, r)
		if !ok || value <= 0 {
			continue
		}
		used[enum] = true
		attrs = append(attrs, SubAttr{
			PropEnum:  enum,
			PropID:    propID,
			Intensify: SubAttrTierMax,
			Value:     value,
			No:        int32(len(attrs) + 1),
			Lock:      true,
		})
	}

	// 再生成剩余条数。
	for attempt := 0; len(attrs) < n && attempt < 8*n+32; attempt++ {
		var tier int32
		if isFixed {
			tier = NewAttrInitialIntensify // D-1: 固定词条模板（如 41005001 extraNum=[2,2]）豁免正态采样，初始档位固定为 2
		} else {
			tier = rollSubAttrTier(r) // t31：逐词条独立正态采样（D-2/D-3/D-4/D-6）
		}
		propID, enum, ok := PickSubAttrPropIDForStarWithRand(star, tier, used, r)
		if !ok {
			continue // 该档候选耗尽或该星级无正值行：换下一轮重试，绝不串星
		}
		value, ok := RollSubAttrValueWithRand(propID, tier, r)
		if !ok || value <= 0 {
			continue // t3：零值重掷，绝不落袋无效词条
		}
		used[enum] = true
		attrs = append(attrs, SubAttr{
			PropEnum:  enum,
			PropID:    propID,
			Intensify: tier,
			Value:     value,
			No:        int32(len(attrs) + 1),
			Lock:      true,
		})
	}
	if len(attrs) == 0 {
		return nil
	}
	return attrs
}

// RollInitialSubAttrsForEquipWithRand 按装备模板星级隔离副词条池、并排除主属性同枚举生成初始副词条。
func RollInitialSubAttrsForEquipWithRand(tableID, mainPropEnum int32, r *rand.Rand) []SubAttr {
	def, ok := config.GetConfigManager().GetEquip(tableID)
	if !ok || def == nil || def.Star <= 0 {
		return nil
	}
	n := RollInitialSubAttrCountWithRand(tableID, r)
	if n <= 0 {
		return nil
	}
	lo, hi := InitialSubAttrCountRange(tableID)
	return rollSubAttrsForStar(def.Star, mainPropEnum, n, 0, lo == hi, r)
}

// RollInitialSubAttrsWithSpec 按显式规格（精确条数、保底金词条数、是否强制随机档位）在装备星级池生成初始副词条。
// 供动员令商店（goldNumberMin=2）与随机商店 63004001 货架兑现复用。
func RollInitialSubAttrsWithSpec(tableID, mainPropEnum int32, exactCount, minGold int, forceRandom bool, r *rand.Rand) []SubAttr {
	def, ok := config.GetConfigManager().GetEquip(tableID)
	if !ok || def == nil || def.Star <= 0 {
		return nil
	}
	if exactCount <= 0 {
		return nil
	}
	lo, hi := InitialSubAttrCountRange(tableID)
	isFixed := !forceRandom && minGold <= 0 && lo == hi
	return rollSubAttrsForStar(def.Star, mainPropEnum, exactCount, minGold, isFixed, r)
}

// RollInitialSubAttrsWithRand 可注入随机源的初始副词条生成（严格按装备星级隔离词条池）。
func RollInitialSubAttrsWithRand(tableID int32, r *rand.Rand) []SubAttr {
	return RollInitialSubAttrsForEquipWithRand(tableID, 0, r)
}

// RollInitialSubAttrs 生成一件新装备的初始副词条（全局源；显式源用 WithRand 版）。
func RollInitialSubAttrs(tableID int32) []SubAttr {
	return RollInitialSubAttrsWithRand(tableID, nil)
}
