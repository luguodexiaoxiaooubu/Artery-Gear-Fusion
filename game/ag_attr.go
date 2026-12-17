package game

// ============================================================================
// 战姬属性装配（单一入口）
//
// 契约：docs/team/plans/armorgirl-growth.md §1.5.1 / D5
//   lastAttrs / basicAttrs 等全部属性由服务端计算并全量下发，客户端
//   AGData:Init 只做整对象覆盖，不做任何属性计算（C-AG8）。
//
// 通道划分（L1~L4 已接通；L5 经客户端与配表核实无常驻技能属性来源，保持空通道）：
//   L1 等级成长  AgstarData_Xls[ArmorgirlData.star[star]].*Grow + base*   ✅
//   L2 觉醒      AwakeData_Xls main/extra 逐级累加（t240 已接通）          ✅
//   L3 军衔      AgrankData_Xls（t16 已接通，rankAttrChannelLive）         ✅
//   L4 装备/套装 实例口径 + 超级猫球/专武/科研深研（t5/t62 等已接通）       ✅
//   L5 技能/核心 skillAttrChannel（客户端无构造点且技能表无常驻属性列）    —
//
// 每个通道都是一个可替换的函数位；后续切片只补通道，不改 4001 的调用点。
// ============================================================================

import (
	"log"
	"math"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

// 客户端 CONST.AG_ATTR（Common/CONST.lua:616~644）—— 注意 1=ATK, 2=DEF, 3=HP。
const (
	agAttrAtk     int32 = 1
	agAttrDef     int32 = 2
	agAttrHP      int32 = 3
	agAttrSpd     int32 = 4
	agAttrCrit    int32 = 5
	agAttrCmul    int32 = 6
	agAttrAcc     int32 = 7
	agAttrRes     int32 = 8
	agAttrAppend  int32 = 9
	agAttrCounter int32 = 10
	agAttrAtkVary int32 = 14
	agAttrDefVary int32 = 15
	agAttrHPVary  int32 = 16
	agAttrSpdVary int32 = 17
	agAttrBuff    int32 = 18
	agAttrSkill   int32 = 19
	agAttrExpGain int32 = 20
	agAttrRemould int32 = 9999

	// agAttrMaxSlot 覆盖 AG_ATTR 1..28（全部战斗/面板属性枚举）。
	agAttrMaxSlot = config.AGAttrMaxSlot

	// attrVary 对应 Utility.Const.AttrVary（Common/Utility.lua:323）。
	attrVary = config.AGAttrVaryScale
)

// 客户端 CONST.AG_TYPE（work/device_lua_all/mt.lua:1355~1371）。
const (
	AGTypeNormal int32 = 1 // 普通战姬
	AGTypeUpStar int32 = 2 // 升星战姬（阿尔弗斯）
	AGTypeUpExp  int32 = 6 // 经验猫球
)

// IsAllowedUpLevelMaterialType 返回该战姬类型是否允许作为 4001（战姬升级）的消耗素材。
//
// 对齐客户端强化选材界面（UIAGStorageCtrl.lua:850~857 SELECT_MATERIAL_1）：
// 仅过滤自身与升 rank 专用战姬（type 3/4/5）及敌方单位（type 7），
// 普通战姬（type 1，含同名与异名）、升星素材（type 2）与经验猫球（type 6）均可用作升级素材；
// "推荐添加"（UIAGInfo_StrongTabCtrl.lua:187~255）才仅自动挑选经验猫球（type 6）。
func IsAllowedUpLevelMaterialType(agType int32) bool {
	return agType == AGTypeNormal || agType == AGTypeUpStar || agType == AGTypeUpExp
}

// AttrDeps 是外部注入的加成通道；本切片调用方传零值即可。
type AttrDeps struct {
	Tech  map[int32]int32 // L2 觉醒（科技）属性
	Bonus map[int32]int32 // L3~L5 军衔/装备/技能属性
	// WornEquipIDs 是该战姬真实穿戴的装备实例 id，唯一来源是
	// storage.Store.WornEquipIDs（10002 与 4001 共用）。nil 即"无穿戴"。
	// 这里【不再】回退 ag.Equips：存档里那是 [0,0,0,0,0,0] 占位，双源会导致
	// "升级后装备消失"（4001 走存档）或"重登后全空"（10002 走 AgID）。
	WornEquipIDs []int32
	// PlayerEquips 是【同一请求内的装备快照】，只用于 实例 id -> 配表 id 的映射
	// （BuildEquipAttrs 只认 EquiplistData 的配表 id）。
	// 【禁止】用它重新按 AgID 推导归属 —— 归属只认 WornEquipIDs。
	PlayerEquips []*model.PlayerEquip
	// EquipByID 是可选的 实例 id -> *model.PlayerEquip 预建索引（用于登录等批量装配路径）。
	// 非 nil 时 buildInstanceEquipAttrs 直接走 O(1) 查表，避免每名战姬全扫 PlayerEquips；
	// nil 时保持原有 PlayerEquips 扫描路径，完全兼容单体调用方。
	EquipByID map[int32]*model.PlayerEquip
	// SuperCatBall 是该战姬穿戴的超级猫球实例快照（nil 表示未穿戴）。
	SuperCatBall *model.SuperCatBall
	// ExclusiveWeapon 是该战姬专属武装的面板加成（t62）：
	// AG_ATTR 枚举 -> 加成值，由 WeaponPanelBonus 按专武当前等级行换算
	// （固定值直接相加、atkVary/defVary/hpVary/spdVary 千分比走 varyOf 乘区）。
	// nil 即"无专武"，与旧行为逐字节一致。
	ExclusiveWeapon map[int32]int32
	// WearerElement / WearerCareer：穿戴者战姬的属性/职业（ArmorgirlData_Xls），
	// 用于科研舰装备深研（awakeAttr/awakeLevel）加成匹配判定（element/career 一致才生效）。
	WearerElement int32
	WearerCareer  int32
	// HomeRoomID 是该战姬当前驻留的母舰房间 ID（0 表示未在母舰房间中）。
	// 客户端 AGDataManager.CheckStrongMaterialAvailable 与 UIAGSaleCtrl 据此展示「母舰中」并拦截退役/消耗。
	HomeRoomID int32
	// InPVP 表示该战姬是否在演习防守编队（PVP.DefendSet）中（1=防守中，0=未在防守编队）。
	// 客户端 AGDataManager.CheckStrongMaterialAvailable 与 UIAGSaleCtrl 据此展示「防守中」并拦截退役/消耗。
	InPVP int32
}

// 通道函数位。L2（techAttrChannel）、L3（rankAttrChannel）、L4（equipAttrChannel）
// 均已接通；L5（skillAttrChannel）经原版客户端 Lua 与配表核对故意保持返回 nil（等价全 0）：
//   - 客户端 AGData.lua:17 未构造 skillsAttrs，AGDataManager.lua:969-977 CountServerAttr
//     仅对服务端下发数组做纯加法（UIAGInfo_StrongTabCtrl.lua:731 等消费点同）；
//   - 技能配表 SkillsumData_Xls / SkilloverviewData_Xls / SkillintensifyreturnData_Xls /
//     SkillbranchData_Xls 均无「技能→常驻面板属性」映射列（觉醒 main="skill" 只做技能替换），
//     与 ag_core_attr.go SkillAttrsPropVals 同源留空，不编造公式。
//
// L4（装备/套装）已接通：返回 buildInstanceEquipAttrs 的两组属性（装备主属性 +
// 套装属性，固定值 + 百分比），由 applyEquipProps 按战斗口径叠加。
// t5 起为实例口径（实例 MainAttrs/SuitID 为权威，回退真源表与 EquipmakeData）。
var (
	// skillAttrChannel 保留 L5 挂载位；原版客户端与技能配表不含常驻技能面板属性，故恒返回 nil。
	skillAttrChannel = func(ag *model.ArmorGirl) map[int32]int32 { return nil }

	// equipAttrChannel 是 L4 通道（可替换函数位）：装备属性 + 套装属性。
	//
	// t5：改为【实例口径】—— 主属性取实例 MainAttrs（缺失时回退真源表/EquipmakeData），
	// 套装按实例 SuitID 计数。客户端单件面板与 AG 详情加成用的都是这套实例字段
	// （见 server/game/equip_attrs_instance.go 顶部注释）。
	equipAttrChannel = func(deps AttrDeps) (equips, suit []config.PropValue) {
		return buildInstanceEquipAttrs(deps)
	}
)

// ArmorGirlTableType 返回 ArmorgirlData.type（NORMAL/UP_EXP/ENEMY）。
func ArmorGirlTableType(tableID int32) (int32, bool) {
	g, err := config.GetAGGrowth()
	if err != nil || g == nil {
		return 0, false
	}
	meta, ok := g.Meta(tableID)
	if !ok || meta == nil {
		return 0, false
	}
	return meta.Type, true
}

// ArmorGirlMaxExp 是「当前等级升下一级所需经验」的唯一计算入口。
//
// login 的 LevelExp.maxExp 与 4001 的 LevelExp.maxExp 都必须走这里，
// 避免出现 login=100 / 4001=180 的两套口径（F2）。
func ArmorGirlMaxExp(tableID, level int32) (int32, bool) {
	g, err := config.GetAGGrowth()
	if err != nil || g == nil {
		return 0, false
	}
	meta, ok := g.Meta(tableID)
	if !ok || meta == nil {
		return 0, false
	}
	return g.LevelExp(meta.Rare, level)
}

// ArmorGirlLevelExp 装配 LevelExp（maxExp 走 ArmorGirlMaxExp）。
func ArmorGirlLevelExp(ag *model.ArmorGirl) *pb.LevelExp {
	if ag == nil {
		return nil
	}
	maxExp := ag.MaxExp
	if v, ok := ArmorGirlMaxExp(ag.TableID, ag.Level); ok {
		maxExp = v
	}
	return &pb.LevelExp{
		Level:  proto.Int32(ag.Level),
		CurExp: proto.Int32(ag.CurExp),
		MaxExp: proto.Int32(maxExp),
	}
}

// BuildArmorGirlInfo 把 model.ArmorGirl 装配成完整 ArmorGirlInfo。
//
// 这是战姬属性装配的唯一入口：login 与 4001 都必须走这里，避免两套口径。
func BuildArmorGirlInfo(ag *model.ArmorGirl, deps AttrDeps) *pb.ArmorGirlInfo {
	if ag == nil {
		return nil
	}

	var skills []*pb.ArmorGirlSkill
	if len(ag.Skills) > 0 {
		n := 0
		for _, s := range ag.Skills {
			if s != nil {
				n++
			}
		}
		if n > 0 {
			skBacking := make([]pb.ArmorGirlSkill, n)
			skInts := make([]int32, n*2)
			skStrs := make([]string, n)
			skills = make([]*pb.ArmorGirlSkill, n)
			idx := 0
			for _, s := range ag.Skills {
				if s == nil {
					continue
				}
				skInts[idx*2] = s.ID
				skInts[idx*2+1] = s.Level
				skStrs[idx] = s.UpdateTime
				skBacking[idx].Id = &skInts[idx*2]
				skBacking[idx].Level = &skInts[idx*2+1]
				skBacking[idx].UpdateTime = &skStrs[idx]
				skills[idx] = &skBacking[idx]
				idx++
			}
		} else {
			skills = []*pb.ArmorGirlSkill{}
		}
	} else {
		skills = []*pb.ArmorGirlSkill{}
	}

	// 只下发"真实穿戴"的实例 id（B1 同类缺陷），且来源单一：
	// deps.WornEquipIDs 由 storage.Store.WornEquipIDs 产出。本函数同时服务
	// 10002 与 4001，两处口径必须完全一致。
	equips := wornEquipIDsFor(deps)

	attrs := buildArmorGirlAttrs(ag, deps)

	info := &pb.ArmorGirlInfo{
		Id:      proto.Int32(ag.GUID),
		TableId: proto.Int32(ag.TableID),
		IsLock:  proto.Bool(ag.IsLock),
		LevelExp: &pb.LevelExp{
			Level:  proto.Int32(ag.Level),
			CurExp: proto.Int32(ag.CurExp),
			MaxExp: proto.Int32(attrs.MaxExp),
		},
		Star:         proto.Int32(ag.Star),
		Skills:       skills,
		BasicAttrs:   attrs.Basic,
		EquipsAttrs:  propValsOf(attrs.EquipProps),
		SuitAttrs:    propValsOf(attrs.SuitProps),
		CoreAttrs:    CoreAttrsPropVals(ag),
		SkillsAttrs:  SkillAttrsPropVals(ag),
		CurPower:     proto.Int32(ag.CurPower),
		PowerUnixTs:  proto.Int32(int32(ag.GetTime)),
		Equips:       equips,
		Combat:       proto.Int32(CountFightValue(attrs.Last, ag.Level)),
		GetTime:      proto.Int32(int32(ag.GetTime)),
		Favorability: proto.Int32(ag.Favorability),
		LastAttrs:    attrs.Last,
		AwakeLevel:   proto.Int32(ag.AwakeLevel),
		Rank:         proto.Int32(ag.Rank),
		RankAttrs:    attrs.RankAttrs,
		Mask:         proto.Int32(0),
		FashionId:    proto.Int32(ag.FashionID),
		InPVP:        proto.Int32(deps.InPVP),
		HomeRoomId:   proto.Int32(deps.HomeRoomID),
		UpdateTime:   proto.String(ag.UpdateTime),
		FavorAttrs:   propValsOf(attrs.FavorProps),
		// 字段 31 使用原客户端的 FavorProp 消息。
		FavorRemouldAttrs: nil,
		FavorType:         proto.Int32(ag.FavorType),
		FavorTime:         proto.Int32(int32(ag.FavorTime)),
	}
	if ag.SuperCatBallId != 0 {
		info.SuperCatBallId = proto.Int32(ag.SuperCatBallId)
	}
	// 字段 31：誓约洗练词条（FAVORPROP）。放在这里而不是各回包点，是为了让
	// 10002 登录、4001 详情，以及抽卡/PVP/RTA/远征/超猫等所有 ArmorGirlInfo
	// 通道都自动带上，避免"重登恒空"这类单点漏发。
	ApplyFavorRemouldUnknown(info, ag.FavorRemouldAttrs)
	return info
}

// ---------------------------------------------------------------------------
// 誓约洗练词条（ArmorGirlInfo 字段 31 favorRemouldAttrs）的原版编码/解码
// ---------------------------------------------------------------------------

// FavorRemouldWire encodes the original FAVORPROP with the generated schema.
func FavorRemouldWire(fp *model.FavorProp) []byte {
	if fp == nil {
		return nil
	}
	body, err := proto.Marshal(favorPropMessage(fp))
	if err != nil {
		log.Printf("[Game] FavorRemouldWire marshal failed (index=%d): %v", fp.Index, err)
		return nil
	}
	return body
}

func favorPropMessage(fp *model.FavorProp) *pb.FavorProp {
	return &pb.FavorProp{
		Index:   proto.Int32(fp.Index),
		TableId: append([]int32(nil), fp.TableID...),
		IsLock:  append([]bool(nil), fp.IsLock...),
	}
}

func favorPropModel(fp *pb.FavorProp) *model.FavorProp {
	return &model.FavorProp{
		Index:   fp.GetIndex(),
		TableID: append([]int32(nil), fp.GetTableId()...),
		IsLock:  append([]bool(nil), fp.GetIsLock()...),
	}
}

// ParseFavorRemouldAttrs accepts a full info or a partial field-31-only message.
func ParseFavorRemouldAttrs(data []byte) ([]*model.FavorProp, error) {
	info := &pb.ArmorGirlInfo{}
	if err := (proto.UnmarshalOptions{AllowPartial: true}).Unmarshal(data, info); err != nil {
		return nil, err
	}
	var out []*model.FavorProp
	for _, item := range info.GetFavorRemouldAttrs() {
		if item != nil {
			out = append(out, favorPropModel(item))
		}
	}
	return out, nil
}

// ApplyFavorRemouldUnknown preserves the existing API name while filling field 31.
func ApplyFavorRemouldUnknown(info *pb.ArmorGirlInfo, props []*model.FavorProp) {
	if info == nil {
		return
	}
	for _, item := range props {
		if item != nil {
			info.FavorRemouldAttrs = append(info.FavorRemouldAttrs, favorPropMessage(item))
		}
	}
}

// FavorRemouldActiveTableIDs 取「当前生效」的那一组洗练词条的 tableId 列表。
//
// 原版语义（客户端 AGDataManager.lua:251-283 + UIAGInfo_InfoTabCtrl.lua:271-289）：
// 客户端只认 **index == 0** 的那一条 FavorProp 作为当前生效组（锁定/展示都只操作它），
// 其余 index 的历史条目服务端不产生、也不参与属性。因此属性计算必须与客户端同口径，
// 否则会出现"界面显示这组、数值按另一组算"的分裂。
//
// 没有 index==0 的条目时返回 nil（老存档缺该组 ⇒ 零词条，不凭空补）。
func FavorRemouldActiveTableIDs(props []*model.FavorProp) []int32 {
	for _, fp := range props {
		if fp == nil || fp.Index != 0 {
			continue
		}
		out := make([]int32, 0, len(fp.TableID))
		for _, id := range fp.TableID {
			if id > 0 {
				out = append(out, id)
			}
		}
		return out
	}
	return nil
}

// FavorRemouldActiveTableIDsFromPB 从协议层 []*pb.FavorProp 取当前生效（index==0）的词条 tableId 列表。
func FavorRemouldActiveTableIDsFromPB(props []*pb.FavorProp) []int32 {
	for _, fp := range props {
		if fp == nil || fp.GetIndex() != 0 {
			continue
		}
		out := make([]int32, 0, len(fp.GetTableId()))
		for _, id := range fp.GetTableId() {
			if id > 0 {
				out = append(out, id)
			}
		}
		return out
	}
	return nil
}

// ParseFavorPropWire 解析**单条** FAVORPROP 消息体（index=1 / tableId=2 / isLock=3）。
//
// 用于 4064/4065 回包里的字段 4（每条候选词条一段 bytes）与测试往返校验。
func ParseFavorPropWire(body []byte) (*model.FavorProp, error) {
	return parseOneFavorProp(body)
}

func parseOneFavorProp(body []byte) (*model.FavorProp, error) {
	item := &pb.FavorProp{}
	if err := (proto.UnmarshalOptions{AllowPartial: true}).Unmarshal(body, item); err != nil {
		return nil, err
	}
	return favorPropModel(item), nil
}

// wornEquipIDsFor 把调用方注入的穿戴 id 转成下发列表。
//
// 唯一来源是 storage.Store.WornEquipIDs（已含 AgID/ID 双守卫），此处只保留
// 一道剔 0 兜底：客户端对 id=0 没有 nil 守卫，绝不能上线缆。未注入即空切片
// （空 repeated 被客户端 #equips 判空安全跳过）。
//
// 【不得】再加 ag.Equips 回退：那会让 4001 与 10002 变成双源。
func wornEquipIDsFor(deps AttrDeps) []int32 {
	out := make([]int32, 0, len(deps.WornEquipIDs))
	for _, id := range deps.WornEquipIDs {
		if id != 0 {
			out = append(out, id)
		}
	}
	return out
}

// armorGirlAttrs 是面板属性装配的完整产物。
//
// EquipProps / SuitProps 是 config.BuildEquipAttrs 的原始两组属性，
// 供 BuildArmorGirlInfo 填充 EquipsAttrs / SuitAttrs（客户端逐条展示）。
type armorGirlAttrs struct {
	Basic      []*pb.PropVal
	Last       []*pb.PropVal
	RankAttrs  []*pb.PropVal
	MaxExp     int32
	EquipProps []config.PropValue
	SuitProps  []config.PropValue
	FavorProps []config.PropValue
}

type propValPool struct {
	pvs  [39]pb.PropVal
	vals [78]int32
}

func accumMapIntoArr(dst *[agAttrMaxSlot]int32, src map[int32]int32) {
	for k, v := range src {
		if k > 0 && int(k) < len(dst) {
			dst[k] += v
		}
	}
}

func accumPropsIntoArr(dst *[agAttrMaxSlot]int32, props []config.PropValue) {
	for _, p := range props {
		// PropEnum 18(buff) / 19(skill) 承载的是配表 ID 而非可累加数值；
		// 累加进 bonusArr 会把多个 9 位 BuffID 拼成非法和写入 LastAttrs[18]。
		// 战斗侧誓约 buff 词条统一经 SquadUnitInput.OathRippleIDs 原样透传。
		if p.PropEnum == agAttrBuff || p.PropEnum == agAttrSkill {
			continue
		}
		if p.PropEnum > 0 && int(p.PropEnum) < len(dst) {
			dst[p.PropEnum] += p.Value
		}
	}
}

// buildArmorGirlAttrs 汇总军衔、装备、套装和誓约的同区加成。
// 百分比相加后乘基础属性，固定值最后相加，面板和战斗共用结果。
func buildArmorGirlAttrs(ag *model.ArmorGirl, deps AttrDeps) armorGirlAttrs {
	empty := armorGirlAttrs{Basic: []*pb.PropVal{}, Last: []*pb.PropVal{}, RankAttrs: []*pb.PropVal{}}
	if ag == nil {
		return empty
	}
	empty.MaxExp = ag.MaxExp
	g, err := config.GetAGGrowth()
	if err != nil || g == nil {
		return empty
	}
	meta, ok := g.Meta(ag.TableID)
	if !ok || meta == nil {
		return empty
	}

	if deps.WearerElement == 0 && meta.Element > 0 {
		deps.WearerElement = meta.Element
	}
	if deps.WearerCareer == 0 && meta.Career > 0 {
		deps.WearerCareer = meta.Career
	}
	equipProps, suitProps := equipAttrChannel(deps)

	var techArr [agAttrMaxSlot]int32
	var bonusArr [agAttrMaxSlot]int32
	var rankArr [agAttrMaxSlot]int32

	accumMapIntoArr(&techArr, deps.Tech)
	accumAwakeAttrs(ag, &techArr)

	accumMapIntoArr(&bonusArr, deps.Bonus)
	hasRank := accumRankAttrs(ag.TableID, ag.Rank, &rankArr)
	if hasRank {
		for k := int32(1); k < agAttrMaxSlot; k++ {
			bonusArr[k] += rankArr[k]
		}
	}
	if skillMap := skillAttrChannel(ag); len(skillMap) > 0 {
		accumMapIntoArr(&bonusArr, skillMap)
	}
	// t62：专武面板加成进 bonus 乘区（nil map 保持旧行为）。
	accumMapIntoArr(&bonusArr, deps.ExclusiveWeapon)

	var favorProps []config.PropValue
	if ag.FavorTime != 0 {
		favorProps = config.GetFavorManager().GetFavorAttrs(
			ag.TableID, ag.Favorability, ag.FavorTime, FavorRemouldActiveTableIDs(ag.FavorRemouldAttrs))
	}
	accumPropsIntoArr(&bonusArr, equipProps)
	accumPropsIntoArr(&bonusArr, suitProps)
	accumPropsIntoArr(&bonusArr, favorProps)

	level := ag.Level
	if level < 1 {
		level = 1
	}

	var starCfg *config.AGStarConfig
	if ag.Star >= 1 && int(ag.Star) <= len(meta.Star) {
		starCfg, _ = g.Star(meta.Star[ag.Star-1])
	}

	baseAtk := float64(meta.BaseAtk)
	baseDef := float64(meta.BaseDef)
	baseHP := float64(meta.BaseHP)
	baseSpd := float64(meta.Speed)
	if starCfg != nil {
		lvMinus1 := float64(level - 1)
		baseAtk += starCfg.AtkGrow * lvMinus1
		baseDef += starCfg.DefGrow * lvMinus1
		baseHP += starCfg.HPGrow * lvMinus1
	}

	panel := config.ComputeArmorGirlPanelFromInputs(config.AGPanelInputs{
		BaseAtk:     baseAtk,
		BaseDef:     baseDef,
		BaseHP:      baseHP,
		BaseSpd:     baseSpd,
		BaseCrit:    meta.BaseCrit,
		BaseCritMul: meta.BaseCritMul,
		BaseAcc:     meta.BaseAcc,
		BaseRes:     meta.BaseRes,
		BaseAppend:  meta.Append,
		BaseCounter: meta.Counter,
		Tech:        techArr,
		Bonus:       bonusArr,
	})
	basicVals := panel.Basic
	lastVals := panel.Last

	// 超级猫球主属性加成（HP/ATK）
	if deps.SuperCatBall != nil {
		catHP, catATK := config.GetSuperCatManager().GetMainProps(deps.SuperCatBall.TableID, deps.SuperCatBall.Enhanced)
		lastVals[agAttrHP] += catHP
		lastVals[agAttrAtk] += catATK
	}

	pool := new(propValPool)
	basic := make([]*pb.PropVal, 10)
	last := make([]*pb.PropVal, 29)
	for i := 0; i < 10; i++ {
		k := int32(i + 1)
		// Basic entry i
		bIntIdx := i * 2
		pool.vals[bIntIdx] = k
		pool.vals[bIntIdx+1] = basicVals[k]
		pool.pvs[i].PropEnum = &pool.vals[bIntIdx]
		pool.pvs[i].Value = &pool.vals[bIntIdx+1]
		basic[i] = &pool.pvs[i]

		// Last entry i
		lPvIdx := 10 + i
		lIntIdx := lPvIdx * 2
		pool.vals[lIntIdx] = k
		pool.vals[lIntIdx+1] = lastVals[k]
		pool.pvs[lPvIdx].PropEnum = &pool.vals[lIntIdx]
		pool.pvs[lPvIdx].Value = &pool.vals[lIntIdx+1]
		last[i] = &pool.pvs[lPvIdx]
	}
	// 11~20（含 EXP_GAIN=20）与 21~28 全部补 0，保证客户端按下标 diff 时数组完整。
	for k := int32(11); k <= 28; k++ {
		slot := int(k - 1)
		lPvIdx := 10 + slot
		lIntIdx := lPvIdx * 2
		pool.vals[lIntIdx] = k
		pool.vals[lIntIdx+1] = bonusArr[k]
		pool.pvs[lPvIdx].PropEnum = &pool.vals[lIntIdx]
		pool.pvs[lPvIdx].Value = &pool.vals[lIntIdx+1]
		last[slot] = &pool.pvs[lPvIdx]
	}
	const remouldPvIdx = 38
	const remouldIntIdx = remouldPvIdx * 2
	pool.vals[remouldIntIdx] = agAttrRemould
	pool.vals[remouldIntIdx+1] = meta.Remould
	pool.pvs[remouldPvIdx].PropEnum = &pool.vals[remouldIntIdx]
	pool.pvs[remouldPvIdx].Value = &pool.vals[remouldIntIdx+1]
	last[28] = &pool.pvs[remouldPvIdx]

	rankAttrs := []*pb.PropVal{}
	if hasRank {
		rankAttrs = rankPropValsFromArr(&rankArr)
	}

	// maxExp 与 login/4001 同源（ArmorGirlMaxExp），严禁各写一套。
	maxExp := ag.MaxExp
	if need, ok := g.LevelExp(meta.Rare, level); ok {
		maxExp = need
	}
	return armorGirlAttrs{
		Basic:      basic,
		Last:       last,
		RankAttrs:  rankAttrs,
		MaxExp:     maxExp,
		EquipProps: equipProps,
		SuitProps:  suitProps,
		FavorProps: favorProps,
	}
}

// ApplyEquipProps 先汇总装备与套装的百分比和固定值，再对传入基准计算一次。
// 序章试用编队使用此入口，常规面板在同一 bonus 乘区一并汇总其他来源。
func ApplyEquipProps(hp, atk, def, spd int32, groups ...[]config.PropValue) (h, a, d, s int32) {
	var attrs [agAttrMaxSlot]int32
	for _, props := range groups {
		accumPropsIntoArr(&attrs, props)
	}
	apply := func(base, fixed, vary int32) int32 {
		return floorToInt32(float64(base)*(1+float64(attrs[vary])*attrVary) + float64(attrs[fixed]))
	}
	return apply(hp, agAttrHP, agAttrHPVary), apply(atk, agAttrAtk, agAttrAtkVary),
		apply(def, agAttrDef, agAttrDefVary), apply(spd, agAttrSpd, agAttrSpdVary)
}

// propValsOf 把配表属性转成协议 PropVal 列表（EquipsAttrs / SuitAttrs 用）。
func propValsOf(props []config.PropValue) []*pb.PropVal {
	if len(props) == 0 {
		return []*pb.PropVal{}
	}
	pvs := make([]pb.PropVal, len(props))
	ints := make([]int32, len(props)*2)
	out := make([]*pb.PropVal, len(props))
	for i, p := range props {
		ints[i*2] = p.PropEnum
		ints[i*2+1] = p.Value
		pvs[i].PropEnum = &ints[i*2]
		pvs[i].Value = &ints[i*2+1]
		out[i] = &pvs[i]
	}
	return out
}

func floorToInt32(v float64) int32 {
	return int32(math.Floor(v))
}
