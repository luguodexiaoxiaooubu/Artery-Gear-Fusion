package combat

import (
	"log"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/pb"
)

const (
	fActionPrepareBE = 6 // CombatActionDataBag.preparebelist
	fActionPrepareBS = 7 // CombatActionDataBag.preparebslist
	fRoundEndBE      = 8 // CombatRoundDataBag.roundendbe
	fRoundEndBS      = 9 // CombatRoundDataBag.roundendbs

	// CombatStageDataBag（Msg.proto:650-669）的四个表现字段路由键（已直接写入正式 pb 字段）。
	fStagePreBE  = 8  // repeated BUFFEFFECTDATABAG prebe
	fStagePreBS  = 9  // repeated UNITBUFFSTATEDATABAG prebs
	fStagePostBE = 10 // repeated BUFFEFFECTDATABAG postbe
	fStagePostBS = 11 // repeated UNITBUFFSTATEDATABAG postbs
)

// buffEffectWire is the engine's presentation value before protobuf projection.
type buffEffectWire struct {
	Side     string
	Pos      int32
	EffectID int32
	Param1   float32
	Param2   float32
	Param3   float32
}

func (w buffEffectWire) encode() []byte {
	out, err := proto.Marshal(w.message())
	if err != nil {
		log.Printf("[COMBAT] buffEffectWire.encode marshal failed (side=%s pos=%d effectID=%d): %v", w.Side, w.Pos, w.EffectID, err)
		return nil
	}
	return out
}

func (w buffEffectWire) message() *pb.BuffEffectDatabag {
	return &pb.BuffEffectDatabag{
		Side: proto.String(w.Side), Pos: proto.Int32(w.Pos), Buffeffectid: proto.Int32(w.EffectID),
		Parameter1: proto.Float32(w.Param1), Parameter2: proto.Float32(w.Param2), Parameter3: proto.Float32(w.Param3),
	}
}

// attachBuffEffects 把 buff 特效列表写入承载包（CombatActionDataBag / CombatRoundDataBag / CombatStageDataBag）。
func attachBuffEffects(m proto.Message, fieldNum int32, effects []buffEffectWire) {
	if len(effects) == 0 {
		return
	}
	items := make([]*pb.BuffEffectDatabag, 0, len(effects))
	for _, e := range effects {
		items = append(items, e.message())
	}
	switch message := m.(type) {
	case *pb.CombatActionDataBag:
		message.Preparebelist = append(message.Preparebelist, items...)
	case *pb.CombatRoundDataBag:
		message.Roundendbe = append(message.Roundendbe, items...)
	case *pb.CombatStageDataBag:
		if fieldNum == fStagePreBE {
			message.Prebe = append(message.Prebe, items...)
		} else {
			message.Postbe = append(message.Postbe, items...)
		}
	}
}

// cloneUnitBuffStateDataBag clones a UnitBuffStateDataBag without reflect/proto.Clone.
func cloneUnitBuffStateDataBag(s *pb.UnitBuffStateDataBag) *pb.UnitBuffStateDataBag {
	if s == nil || s.Side == nil || s.Pos == nil {
		return nil
	}
	cp := &pb.UnitBuffStateDataBag{
		Side: proto.String(s.GetSide()),
		Pos:  proto.Int32(s.GetPos()),
	}
	if s.Bufflist != nil {
		list := make([]*pb.BuffStateDataBag, len(s.Bufflist))
		for i, item := range s.Bufflist {
			if item == nil {
				continue
			}
			it := &pb.BuffStateDataBag{}
			if item.Id != nil {
				it.Id = proto.Int32(item.GetId())
			}
			if item.Val != nil {
				it.Val = proto.Int32(item.GetVal())
			}
			if item.Buffisnew != nil {
				it.Buffisnew = proto.Bool(item.GetBuffisnew())
			}
			list[i] = it
		}
		cp.Bufflist = list
	}
	return cp
}

// attachBuffStates 把 buff 状态列表写入承载包（CombatActionDataBag / CombatRoundDataBag / CombatStageDataBag）。
func attachBuffStates(m proto.Message, fieldNum int32, states []*pb.UnitBuffStateDataBag) {
	if len(states) == 0 {
		return
	}
	items := make([]*pb.UnitBuffStateDataBag, 0, len(states))
	for _, s := range states {
		if cloned := cloneUnitBuffStateDataBag(s); cloned != nil {
			items = append(items, cloned)
		}
	}
	switch message := m.(type) {
	case *pb.CombatActionDataBag:
		message.Preparebslist = append(message.Preparebslist, items...)
	case *pb.CombatRoundDataBag:
		message.Roundendbs = append(message.Roundendbs, items...)
	case *pb.CombatStageDataBag:
		if fieldNum == fStagePreBS {
			message.Prebs = append(message.Prebs, items...)
		} else {
			message.Postbs = append(message.Postbs, items...)
		}
	}
}

// isDisplayableBuffState 判断一个 buffstateid 能否被客户端的「单位详情面板」完整渲染。
//
// 【t43 崩溃根因】客户端 UICombatSlateCtrl.lua:4-13 在玩家点击单位详情（btn_roleinfodetail
// → UICombatCtrl.RoleSlateOpen）时遍历 showbuff，逐条做：
//
//	local bsxls  = data.showbuff[i].xlsdata            -- BuffstateData_Xls.GetExcelData(buffstateid)
//	local itemxls = ItemshowData_Xls.GetExcelData(bsxls.buffItemShow)
//	table.insert(bufftable, {Icon = bsxls.bsIcon, Title = 'Itemshow_name_' .. itemxls.id})
//
// 第二行对 buffItemShow==0 必然返回 nil（ItemshowData 没有 id=0 的行），第三行立即
// `attempt to index local 'itemxls' (a nil value)` —— 整场战斗 UI 冻结。真机两连崩实证：
// 蓝猫被动 50011210（BuffstateData 里 buffItemShow=0、无 bsIcon）被 lv1Passive 挂上后触发。
//
// 统计口径（Lua 真源 client_dump/lua/Game/Excel/BuffstateData_Xls.lua 6536 行，
// 服务端 JSON 6537 行）：buffItemShow==0 的 3935 行 bsIcon **也全为空**，即这批状态本来
// 就是「无图标、无文案」的纯机制状态。所以判据需要三条才能闭合：
//
//  1. BuffstateData 必须存在（否则客户端 xlsdata 为 nil，走另一条 RefreshBuffShow 崩溃链）
//  2. buffItemShow > 0 且能在 ItemshowData 命中（否则 itemxls 为 nil → 详情面板崩溃）
//  3. bsIcon 非空（否则 RefreshBuffGrid 拿到空精灵名，图标画不出来）
//
// 【t62 P0-1 更正】本函数曾把 bsIcon 排除在判据之外，理由是「客户端对空 icon 只告警不崩，
// 且实测没有『有 itemShow 但没 icon』的行」。t62 全表核对推翻了后半句：buffItemShow>0 的
// 2601 行里确有 **75 行 bsIcon 为空**（区间 50504001-50504014 / 50504101-50504105 /
// 50504201-50504221 / 50506001-50506221），客户端日志实证
// 「你TM在逗我 spritename 是 空」474 次、栈 RefreshBuffGrid ← RefreshBuffShow。
// 不下发这类状态不会损失数值（结算走 Effective* 与下发解耦），却能让玩家不再看到空白图标，
// 故按「宁可不下发」口径（t94）一并拒绝。
//
// 【fail-open】当 ItemshowData 表未加载（HasItemShow 的 loaded=false）时跳过第 2 条判据，
// 与 HasItemShow 的契约一致：不得因可选校验源缺失而误杀全部 buff。第 3 条不依赖任何外部表
// （bsIcon 就在 BuffstateData 行内），因此始终生效。
func isDisplayableBuffState(stateID int32) bool {
	if stateID == 0 {
		return false
	}
	cfgMgr := config.GetConfigManager()
	if snap := getBuffMetaSnapshot(cfgMgr); snap != nil {
		m, ok := snap.byID[stateID]
		return ok && m.isDisplayable
	}
	def, ok := cfgMgr.GetBuffState(stateID)
	if !ok || def == nil {
		return false
	}
	if def.ItemShow <= 0 {
		return false
	}
	if exists, loaded := cfgMgr.HasItemShow(def.ItemShow); loaded && !exists {
		return false
	}
	if strings.TrimSpace(def.Icon) == "" {
		return false
	}
	return true
}

// IsDisplayableBuffState 是 isDisplayableBuffState 的导出包装，仅供 server/tests 等外部包
// 做下发口径断言（combat 包内一律走小写版，避免形成第二判据）。
func IsDisplayableBuffState(stateID int32) bool {
	return isDisplayableBuffState(stateID)
}

// undisplayableBuffStates 记录因不可显示而被下发层过滤掉的 stateID，仅用于诊断日志去重。
var (
	undisplayableBuffMu   sync.Mutex
	undisplayableBuffSeen = map[int32]bool{}
)

// noteUndisplayableBuffState 首次遇到某个被过滤的 stateID 时打一行日志，后续静默。
// 过滤本身是正确行为（buff 数值照常结算），日志只为把「哪些配表状态缺图标」暴露出来。
func noteUndisplayableBuffState(stateID int32) {
	undisplayableBuffMu.Lock()
	defer undisplayableBuffMu.Unlock()
	if undisplayableBuffSeen[stateID] {
		return
	}
	undisplayableBuffSeen[stateID] = true
	log.Printf("[COMBAT] buff 状态 %d 不可在客户端详情面板显示（buffItemShow 缺失），已从 showbufflist 过滤；数值结算不受影响", stateID)
}

// newBuffStateItem 构造客户端要求的 {buffstateid, buffduration, buffisnew}。
// pb.BuffStateDataBag 字段语义：Id 对应 buffstateid，Val 对应 buffduration，Buffisnew 对应 buffisnew。
func newBuffStateItem(stateID, duration int32, isNew bool) *pb.BuffStateDataBag {
	return &pb.BuffStateDataBag{
		Id: proto.Int32(stateID), Val: proto.Int32(duration), Buffisnew: proto.Bool(isNew),
	}
}

// buffStateBag 把一个单位的 buff 列表包成 UnitBuffStateDataBag；无 buff 返回 nil。
// buffStateBagFor 按承载包的语义构造状态列表。suppressNew 只清除「同一施加事件
// 已由本包 postbs 首播」的 buffisnew，状态本身仍随包下发用于刷新图标与回合数。
func (f *CombatFighter) buffStateBagFor(includeNew bool, suppressNew map[BuffApplicationKey]struct{}) *pb.UnitBuffStateDataBag {
	if f == nil {
		return nil
	}
	buffs := f.Buffs
	// The support ledger owns the lifetime and the amount. Include its
	// display in the normal per-state projection without granting a buff.
	if len(f.supportRogueShields) > 0 {
		buffs = buffs[:len(buffs):len(buffs)]
		for _, s := range f.supportRogueShields {
			if supportRogueShieldOwned(s) && s.Turns > 0 && s.Remaining > 0 {
				buffs = append(buffs, &CombatBuff{StateID: buffStateShield, Duration: s.Turns, TickValue: s.Remaining})
			}
		}
	}
	if len(buffs) == 0 {
		return nil
	}
	items := make([]*pb.BuffStateDataBag, 0, len(buffs))
	nonDotIdx := make(map[int32]int, len(f.Buffs))
	// One icon per state. Report the active amount's lifetime rather than
	// borrowing a longer clock from a weaker grant.
	var strongest map[int32]int32
	for _, b := range buffs {
		if b == nil {
			continue
		}
		// t43：过滤掉客户端「单位详情面板」无法渲染的 stateID —— UICombatSlateCtrl.lua:10
		// 对 buffItemShow==0 的行做 ItemshowData 查表会拿到 nil 并 nil 索引，整场 UI 冻结。
		// 只过滤**下发**，不停用 buff 本体：数值/属性修正/特效（另一条承载线 preparebslist）
		// 全部照常，玩家看到的只是少一个图标，与「宁可不下发」的 t94 口径一致。
		if !isDisplayableBuffState(b.StateID) {
			if b.StateID != 0 {
				noteUndisplayableBuffState(b.StateID)
			}
			continue
		}
		duration := b.Duration
		if duration < 0 {
			duration = 0
		}
		isNew := includeNew && b.IsNew
		if _, alreadyShown := suppressNew[b.Application]; alreadyShown && b.Application.Seq != 0 {
			isNew = false
		}
		if !isDOTBuffState(b.StateID) {
			if prevIdx, exists := nonDotIdx[b.StateID]; exists {
				prev := items[prevIdx]
				if amount, shield := strongest[b.StateID]; shield && amount != b.TickValue {
					if b.TickValue > amount {
						prev.Val = proto.Int32(duration)
						strongest[b.StateID] = b.TickValue
					}
				} else if duration > 0 && (prev.GetVal() <= 0 || duration > prev.GetVal()) {
					prev.Val = proto.Int32(duration)
				}
				if isNew {
					prev.Buffisnew = proto.Bool(true)
				}
				continue
			}
			nonDotIdx[b.StateID] = len(items)
			if isShieldBuffState(b.StateID) {
				if strongest == nil {
					strongest = make(map[int32]int32)
				}
				strongest[b.StateID] = b.TickValue
			}
		}
		items = append(items, newBuffStateItem(b.StateID, duration, isNew))
	}
	if len(items) == 0 {
		return nil
	}
	return &pb.UnitBuffStateDataBag{
		Side:     proto.String(string(f.Side)),
		Pos:      proto.Int32(f.Position),
		Bufflist: items,
	}
}

// buffStateBag 保留既有内部调用口径（不抑制首播）。
func (f *CombatFighter) buffStateBag(includeNew bool) *pb.UnitBuffStateDataBag {
	return f.buffStateBagFor(includeNew, nil)
}

// EmptyBuffStateBag 构造一个空 buff 列表。只在"这一刻确实没有 buff"的场合使用：
// 6001 进图面板编队、6021 序章回退编队（这两个包描述的是存档面板，不是战斗会话）。
// 战斗会话内的单位一律走 showBufflistFor。
func EmptyBuffStateBag(side UnitSide, pos int32) *pb.UnitBuffStateDataBag {
	return &pb.UnitBuffStateDataBag{
		Side:     proto.String(string(side)),
		Pos:      proto.Int32(pos),
		Bufflist: []*pb.BuffStateDataBag{},
	}
}

// showBufflistFor 构造 6014/6016/6018 里的 showbufflist：有 buff 就真发，没有就发空列表。
// 客户端 CombatActorBase:RefreshBuffShow（CombatActorBase.lua:1282-1360）遍历 bufflist 画图标，
// 空列表安全；缺包则界面无 buff 栏。
func showBufflistFor(f *CombatFighter) *pb.UnitBuffStateDataBag {
	if f == nil {
		return nil
	}
	if bag := f.buffStateBag(true); bag != nil {
		return bag
	}
	return &pb.UnitBuffStateDataBag{
		Side:     proto.String(string(f.Side)),
		Pos:      proto.Int32(f.Position),
		Bufflist: []*pb.BuffStateDataBag{},
	}
}

// buffStateBags 收集在场单位的完整状态快照（我方+敌方，按 side 再按 pos）。
// 空列表也必须保留该单位：客户端仅对收到的单位重建图标，省略无法清除旧状态。
func (e *CombatEngine) buffStateBagsLocked(includeNew bool) []*pb.UnitBuffStateDataBag {
	return e.buffStateBagsForLocked(includeNew, nil)
}

// buffStateBagsForLocked 与 buffStateBagsLocked 同口径，额外接受本包已首播事件集合。
func (e *CombatEngine) buffStateBagsForLocked(includeNew bool, suppressNew map[BuffApplicationKey]struct{}) []*pb.UnitBuffStateDataBag {
	out := make([]*pb.UnitBuffStateDataBag, 0, 8)
	appendSide := func(m map[int32]*CombatFighter) {
		for _, pos := range combatPositions() {
			f, ok := m[pos]
			if !ok || f == nil {
				continue
			}
			bag := f.buffStateBagFor(includeNew, suppressNew)
			if bag == nil {
				bag = &pb.UnitBuffStateDataBag{
					Side: proto.String(string(f.Side)), Pos: proto.Int32(f.Position),
					Bufflist: []*pb.BuffStateDataBag{},
				}
			}
			out = append(out, bag)
		}
	}
	appendSide(e.Players)
	appendSide(e.Enemies)
	if len(out) == 0 {
		return nil
	}
	return out
}

// emptyBuffStateBag 返回空 buff 状态列表（proto2 required 字段必须显式非 nil）。
func emptyBuffStateBag() *pb.UnitBuffStateDataBag {
	return &pb.UnitBuffStateDataBag{
		Side:     proto.String(""),
		Pos:      proto.Int32(0),
		Bufflist: []*pb.BuffStateDataBag{},
	}
}
