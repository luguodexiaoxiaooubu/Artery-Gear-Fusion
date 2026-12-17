package game

// ============================================================================
// CmdID 6001 EnterSection：按玩家存档生成进图编队（P1）
//
// 背景：改造前 EnterSection 的 Squad 写死 buildPrologueSquadForBattle(23000101)，
// 进非序章关卡时客户端拿到的是「序章试用战姬」。本文件用玩家自己的存档
// （player_armor_girls + player_formations）生成 BattleSquad。
//
// 硬约束（红线）：
//   1. 所有 side 必须走 combat.SidePlayerFor(uid) —— 客户端在战斗外会拿
//      GetNewID() 与之严格比较（MapRoleControl / MapHelper），任何漂移都会
//      导致地图上的我方角色挂不上/不响应。
//   2. 字段形状必须与 network.buildPrologueSquadForBattle 的产物一致
//      （Base / Ag / Act / Def / Position 全齐），否则客户端渲染缺字段。
//
// 为什么用接口而不是 *storage.Store：storage 包已经 import 了 game
// （storage.EquipInstToModel 用 game.EquipInst），game 再 import storage 会成环。
// 所以这里只声明「需要什么」，由调用方（network）传入 *storage.Store。
// ============================================================================

import (
	"fmt"
	"log"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"
	"server/combat"
	"server/config"
	"server/model"
	"server/pb"
)

// maxSquadSlots 是战斗编队的站位上限（客户端战斗阵型 1..4）。
const maxSquadSlots = 4

// SquadDataSource 是编队生成所需的存档只读视图（*storage.Store 隐式实现）。
type SquadDataSource interface {
	GetPlayer(uid int32) (*model.Player, bool)
	GetPlayerArmorGirls(uid int32) []*model.ArmorGirl
	GetPlayerFormations(uid int32) []*model.Formation
	GetPlayerEquips(uid int32) []*model.PlayerEquip
	// WornEquipIDs 返回该战姬真实穿戴的装备实例 id。
	// 唯一来源在 storage（*storage.Store 已实现），与 CmdID 10002/4001 共用；
	// 本包禁止再写第三份推导（例如读 ag.Equips —— 存档里那是全 0 占位）。
	WornEquipIDs(uid, agGUID int32) []int32
	GetPlayerSuperCatBall(uid, id int32) (*model.SuperCatBall, bool)
	// GetArmorGirlWeapon 取某战姬的专属武装（t62：技能版本替换与面板注入的输入）。
	GetArmorGirlWeapon(uid, agGUID int32) (*model.ArmorGirlWeapon, bool)
	// GetSupportAuto 读取账号自动支援偏好（supportType, supportEnergy）。
	GetSupportAuto(uid int32) (int32, int32)
}

// BuildSquadForPlayer 由存档生成进图/战斗编队。
//
// 选队规则：player.default_formation -> 该编队的 slots（按 position 升序）
// -> 找不到战姬则用该玩家前 maxSquadSlots 个战姬兜底。
// 返回 nil 表示该玩家没有任何战姬（调用方自行回退，例如序章试用队）。
func BuildSquadForPlayer(src SquadDataSource, uid, sectionID int32) *pb.BattleSquad {
	return BuildSquadForPlayerWithSquad(src, uid, sectionID, 0)
}

// BuildSquadForPlayerWithSquad 与 BuildSquadForPlayer 相同，但允许显式指定编队号。
//
// preferredSquadID 来自 2002 ChoiceSection 的 squadId（服务端存进 BattleSession，
// 6001 进图时取出）。这是「玩家在编队面板里当前选中的那一队」的权威来源：
//   - 客户端 UITeamInfoCtrl.ChoiceSection（UITeamInfoCtrl.lua:336-391）发的
//     第二个参数就是 m_CurTeam；
//   - 服务端 HandleChoiceSection（handler/pve.go:454）把它存进
//     model.BattleSession.SquadID。
//
// 传 0 表示「没有会话（例如测试/脚本直连 6001）」，此时退回
// player.default_formation 的既有规则，行为与改造前逐字节一致。
func BuildSquadForPlayerWithSquad(src SquadDataSource, uid, sectionID, preferredSquadID int32) *pb.BattleSquad {
	if src == nil || uid <= 0 {
		return nil
	}
	return buildSquadForSourceWithSquad(src, uid, sectionID, preferredSquadID)
}

// buildSquadForSourceWithSquad 与 BuildSquadForPlayerWithSquad 逻辑完全一致，
// 但允许非零负 UID（仅由 RTA 内存 Bot SquadDataSource 路径经 BuildRTASquadSnapshotAndPb 调用）。
func buildSquadForSourceWithSquad(src SquadDataSource, uid, sectionID, preferredSquadID int32) *pb.BattleSquad {
	if src == nil || uid == 0 {
		return nil
	}
	side := combat.SidePlayerFor(uid)
	// 装备快照只取一次：既用于"实例 id -> 配表 id"映射（面板 L4），
	// 也保证同一请求内不会出现跨段读（TOCTOU 纪律）。
	playerEquips := src.GetPlayerEquips(uid)

	squadID, pairs := resolveSquadSlots(src, uid, preferredSquadID)
	if len(pairs) == 0 {
		return nil
	}

	agList := make([]*pb.BattleArmorGirl, 0, len(pairs))
	for _, p := range pairs {
		bag := buildBattleArmorGirl(uid, p.ag, p.pos, side, src, playerEquips)
		if bag == nil {
			continue
		}
		agList = append(agList, bag)
	}
	if len(agList) == 0 {
		return nil
	}

	supportType, supportEnergy := src.GetSupportAuto(uid)
	log.Printf("[SQUAD] section=%d uid=%d 编队#%d 出战 %d 人 support=(%d,%d): %s",
		sectionID, uid, squadID, len(agList), supportType, supportEnergy, describeSquad(agList))

	return &pb.BattleSquad{
		Id:            proto.Int32(squadID),
		ArmorGirls:    agList,
		SupportType:   proto.Int32(supportType),
		SupportEnergy: proto.Int32(supportEnergy),
	}
}

type squadSlot struct {
	pos int32
	ag  *model.ArmorGirl
}

// resolveSquadSlots 选出「(站位, 战姬)」列表。
func resolveSquadSlots(src SquadDataSource, uid int32, preferredSquadID int32) (int32, []squadSlot) {
	agByGUID := make(map[int32]*model.ArmorGirl)
	saved := src.GetPlayerArmorGirls(uid)
	ags := make([]*model.ArmorGirl, 0, len(saved))
	for _, ag := range saved {
		if ag != nil {
			if _, exists := agByGUID[ag.GUID]; exists {
				continue
			}
			agByGUID[ag.GUID] = ag
			ags = append(ags, ag)
		}
	}
	if len(agByGUID) == 0 {
		return 0, nil
	}

	f := pickFormation(src, uid, src.GetPlayerFormations(uid), preferredSquadID)
	if f != nil {
		slots := make([]*model.FormationSlot, 0, len(f.Slots))
		for _, s := range f.Slots {
			if s != nil {
				slots = append(slots, s)
			}
		}
		sort.SliceStable(slots, func(i, j int) bool { return slots[i].Position < slots[j].Position })
		out := make([]squadSlot, 0, maxSquadSlots)
		usedGUIDs := make(map[int32]bool, maxSquadSlots)
		usedPositions := make(map[int32]bool, maxSquadSlots)
		for _, s := range slots {
			ag := agByGUID[s.ArmorGirlGUID]
			if ag == nil || usedGUIDs[ag.GUID] {
				continue // 编队里引用了不存在的战姬（脏存档），跳过
			}
			pos := s.Position
			if pos <= 0 || pos > maxSquadSlots {
				pos = 1
				for usedPositions[pos] && pos <= maxSquadSlots {
					pos++
				}
			}
			if pos > maxSquadSlots || usedPositions[pos] {
				continue
			}
			usedGUIDs[ag.GUID] = true
			usedPositions[pos] = true
			out = append(out, squadSlot{pos: pos, ag: ag})
			if len(out) >= maxSquadSlots {
				break
			}
		}
		if len(out) > 0 {
			sort.Slice(out, func(i, j int) bool { return out[i].pos < out[j].pos })
			return f.SquadID, out
		}
	}

	// 兜底：编队为空/全脏 -> 用玩家自己的前几个战姬（按 GUID 升序，稳定）
	sort.Slice(ags, func(i, j int) bool { return ags[i].GUID < ags[j].GUID })
	out := make([]squadSlot, 0, maxSquadSlots)
	for _, ag := range ags {
		out = append(out, squadSlot{pos: int32(len(out) + 1), ag: ag})
		if len(out) >= maxSquadSlots {
			break
		}
	}
	return 1, out
}

// pickFormation 选编队：显式指定（2002 会话）> player.default_formation > squadId=1 > 任一非空编队。
//
// preferredSquadID>0 时优先用它：这正是客户端编队面板里选中的那一队，
// 玩家点「前往作战」时 UITeamInfoCtrl.ChoiceSection 会把它带给服务端。
// 该队为空（脏存档）时再逐级回退，绝不因此让进图失败。
func pickFormation(src SquadDataSource, uid int32, formations []*model.Formation, preferredSquadID int32) *model.Formation {
	if len(formations) == 0 {
		return nil
	}
	want := int32(0)
	if p, ok := src.GetPlayer(uid); ok && p != nil {
		want = p.DefaultFormation
	}
	byID := make(map[int32]*model.Formation, len(formations))
	for _, f := range formations {
		if f != nil {
			byID[f.SquadID] = f
		}
	}
	if f := byID[preferredSquadID]; preferredSquadID > 0 && f != nil && len(f.Slots) > 0 {
		return f
	}
	if f := byID[want]; f != nil && len(f.Slots) > 0 {
		return f
	}
	if f := byID[1]; f != nil && len(f.Slots) > 0 {
		return f
	}
	ids := make([]int32, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		if len(byID[id].Slots) > 0 {
			return byID[id]
		}
	}
	return nil
}

// indexPlayerEquips 建立 装备实例 id -> 存档中的实例（用于取配表 id / 强化等级）。
func indexPlayerEquips(equips []*model.PlayerEquip) map[int32]*model.PlayerEquip {
	out := make(map[int32]*model.PlayerEquip, len(equips))
	for _, e := range equips {
		if e != nil {
			out[e.ID] = e
		}
	}
	return out
}

// buildBattleArmorGirl 把一个存档战姬转成协议 BattleArmorGirl。
//
// 字段形状对齐 network.buildPrologueSquadForBattle：
//
//	Base  —— 战姬面板（客户端地图/编队界面读它）
//	Ag    —— 战斗单位（客户端战斗界面读 hp/maxhp/skilllist）
//	Act/Def/Position —— 战斗侧的直接数值
func buildBattleArmorGirl(uid int32, ag *model.ArmorGirl, pos int32, side combat.UnitSide, src SquadDataSource, playerEquips []*model.PlayerEquip) *pb.BattleArmorGirl {
	if ag == nil {
		return nil
	}
	cfgMgr := config.GetConfigManager()
	agCfg, _ := cfgMgr.GetArmorGirl(ag.TableID)

	showAG := int32(0)
	if agCfg != nil {
		showAG = agCfg.ShowAG
	}
	if ag.FashionID > 0 && cfgMgr.HasShowAG(ag.FashionID) {
		showAG = ag.FashionID
	}

	// 【唯一数值源】战斗直接消费面板（buildArmorGirlAttrs）的结果：
	// 等级成长、科技/军衔/技能、装备/套装全部已经在面板里算好。
	// 这样"战斗 hp=710 / 面板 302"在结构上不可能再出现。
	var scb *model.SuperCatBall
	if ag.SuperCatBallId != 0 {
		scb, _ = src.GetPlayerSuperCatBall(uid, ag.SuperCatBallId)
	}
	// t62：专武拥有状态（无则 nil，保持原生技能与原生面板）。
	var weaponW *model.ArmorGirlWeapon
	if w, ok := src.GetArmorGirlWeapon(uid, ag.GUID); ok && w != nil {
		weaponW = w
	}
	deps := AttrDeps{
		WornEquipIDs:    src.WornEquipIDs(uid, ag.GUID),
		PlayerEquips:    playerEquips,
		SuperCatBall:    scb,
		ExclusiveWeapon: WeaponPanelBonus(ag.TableID, weaponW),
	}
	panel := buildArmorGirlAttrs(ag, deps)
	hp := lastAttrValue(panel.Last, agAttrHP)
	atk := lastAttrValue(panel.Last, agAttrAtk)
	def := lastAttrValue(panel.Last, agAttrDef)
	// 速度/暴击/爆伤/义肢化率不进 BattleArmorGirl 的 Pb 字段，但战斗引擎要用，
	// 由下面的 BuildSquadSnapshot 直接从 panel.Last 取（同源，不重算）。

	// 装备实例 id / 装备属性 / 套装属性：全部取自上面那份面板结果。
	// 不再在这里做第二份"实例 -> 配表"映射或第二套叠加公式。
	// Base.Equips 仍用**实例 id**（与 10002 的 ArmorGirlInfo 同口径）；
	// 客户端无该字段消费者，故不再补 0 到 6（战斗侧 lua 零命中）。
	instIDs := wornEquipIDsFor(deps)
	equipsAttrs := propValsOf(panel.EquipProps)
	suitAttrs := propValsOf(panel.SuitProps)

	// 技能：存档里的技能 id + 等级优先（t240 觉醒会把槽位技能换成觉醒版本，
	// 例如 15000103 → 15000104），sumId 必须是 Skillsum id（客户端用它查
	// SkillsumData 取目标/段数），与序章编队同一套解析。
	skillIDs := make([]int32, 0, len(ag.Skills))
	skillLevels := make([]int32, 0, len(ag.Skills))
	for _, s := range ag.Skills {
		if s != nil {
			skillIDs = append(skillIDs, s.ID)
			skillLevels = append(skillLevels, s.Level)
		}
	}
	// SP 战姬 Rank 技能替换兜底：即使旧存档尚未经历 4015 持久化替换，出战快照仍按 Rank 替换 05..10 并保留技能等级。
	if steps := config.SPRankSkillSteps(ag.TableID, ag.Rank); len(steps) > 0 {
		for _, step := range steps {
			for idx, id := range skillIDs {
				if id == step[0] {
					skillIDs[idx] = step[1]
				}
			}
		}
	}
	skillsMap := combat.BuildAGSkillsFromIDs(skillIDs, skillLevels)
	if len(skillsMap) == 0 {
		// 存档技能 id 缺失（旧存档/异常数据）时回退配表 skillInfo，并再次应用 SP Rank 替换。
		fallbackIDs := make([]int32, 0)
		if cfg := config.GetConfigManager(); cfg != nil {
			if agCfg, ok := cfg.GetArmorGirl(ag.TableID); ok && agCfg != nil && len(agCfg.SkillInfo) > 0 {
				fallbackIDs = append(fallbackIDs, agCfg.SkillInfo...)
				if steps := config.SPRankSkillSteps(ag.TableID, ag.Rank); len(steps) > 0 {
					for _, step := range steps {
						for idx, id := range fallbackIDs {
							if id == step[0] {
								fallbackIDs[idx] = step[1]
							}
						}
					}
				}
				skillsMap = combat.BuildAGSkillsFromIDs(fallbackIDs, skillLevels)
			}
		}
		if len(skillsMap) == 0 {
			skillsMap = combat.BuildAGSkills(ag.TableID, skillLevels)
		}
	}
	// t62：专武技能版本替换（仅有效拥有状态 + 匹配 AG 才有非空映射）。
	// 版本技能按原生技能等级解析（保留技能等级成长 ladder）。
	weaponVersions := WeaponSkillVersion(ag.TableID, weaponW)
	if len(weaponVersions) > 0 {
		for slot, afterOv := range weaponVersions {
			lv := int32(1)
			if old, ok := skillsMap[slot]; ok && old != nil && old.SkillLevel > 0 {
				lv = old.SkillLevel
			}
			if ver := combat.SkillForOverview(afterOv, lv); ver != nil {
				ver.Index = slot
				skillsMap[slot] = ver
			} else {
				log.Printf("[WEAPON] tableID=%d 版本技能 %d lv=%d 解析失败：该槽位保持原生", ag.TableID, afterOv, lv)
			}
		}
	}

	pbSkills := make([]*pb.ArmorGirlSkill, 0, len(ag.Skills))
	skillListPb := make([]*pb.SkillInfoDataBag, 0, len(ag.Skills))
	skillIdx := 0
	for i, s := range ag.Skills {
		if s == nil {
			continue
		}
		slot := int32(i + 1)
		lv := s.Level
		if lv <= 0 {
			lv = 1
		}
		skillOvID := skillIDs[skillIdx]
		skillIdx++
		// t62：专武版本替换的槽位下发版本 overviewID（客户端据此查版本技能展示）。
		if afterOv, ok := weaponVersions[slot]; ok && afterOv > 0 {
			skillOvID = afterOv
		}
		sumID := int32(0)
		if sk, ok := skillsMap[slot]; ok && sk != nil {
			sumID = sk.SumID
			if sk.SkillLevel > 0 {
				lv = sk.SkillLevel
			}
		}
		updateTime := s.UpdateTime
		if updateTime == "" {
			updateTime = "0"
		}
		pbSkills = append(pbSkills, &pb.ArmorGirlSkill{
			Id:         proto.Int32(skillOvID),
			Level:      proto.Int32(lv),
			UpdateTime: proto.String(updateTime),
		})
		skillListPb = append(skillListPb, &pb.SkillInfoDataBag{
			Side:      proto.String(string(side)),
			Pos:       proto.Int32(slot),
			Skillovid: proto.Int32(skillOvID),
			Cd:        proto.Int32(0),
			Skilllv:   proto.Int32(lv),
			Sumid:     proto.Int32(sumID),
		})
	}

	// 属性枚举直接复用面板（与 CmdID 10002 GetArmorGirlInfo 同源，29 条）。
	// AG_ATTR（客户端 CONST.lua / game/ag_attr.go）：1=ATK 2=DEF 3=HP 4=SPD
	// 5=CRIT 6=CMUL 9999=REMOULD。
	//
	// t14 修正：改造前这里手搓 4 条并把枚举当成 1=hp 2=atk 3=def 4=spd，
	// 与客户端/面板枚举完全错位（编队界面里"攻击"其实是血量）。
	// 现在 BasicAttrs/LastAttrs 一律用 panel.Basic / panel.Last；
	// 战斗直接数值（Act/Def/Ag.Hp/Maxhp）仍取 LastAttrs 对应枚举，见上。
	if hp <= 0 {
		hp = 1 // 血量 0 会让客户端血条除零/直接判定阵亡
	}

	base := &pb.ArmorGirlInfo{
		Id:      proto.Int32(ag.GUID),
		TableId: proto.Int32(ag.TableID),
		IsLock:  proto.Bool(ag.IsLock),
		// maxExp 与 login/4001 同源（ArmorGirlMaxExp），禁止再直读 ag.MaxExp。
		LevelExp:     ArmorGirlLevelExp(ag),
		Star:         proto.Int32(ag.Star),
		Skills:       pbSkills,
		BasicAttrs:   panel.Basic,
		EquipsAttrs:  equipsAttrs,
		SuitAttrs:    suitAttrs,
		CoreAttrs:    CoreAttrsPropVals(ag),
		SkillsAttrs:  SkillAttrsPropVals(ag),
		CurPower:     proto.Int32(ag.CurPower),
		PowerUnixTs:  proto.Int32(int32(ag.GetTime)),
		Equips:       instIDs,
		Combat:       proto.Int32(CountFightValue(panel.Last, ag.Level)),
		GetTime:      proto.Int32(int32(ag.GetTime)),
		Favorability: proto.Int32(ag.Favorability),
		LastAttrs:    panel.Last,
		AwakeLevel:   proto.Int32(ag.AwakeLevel),
		Rank:         proto.Int32(ag.Rank),
		RankAttrs:    RankAttrsPropVals(ag),
		Mask:         proto.Int32(0),
		FashionId:    proto.Int32(ag.FashionID),
		InPVP:        proto.Int32(0),
		UpdateTime:   proto.String(updateTimeOrZero(ag.UpdateTime)),
		FavorAttrs:   propValsOf(panel.FavorProps),
		// t84：字段 31 由 game.BuildArmorGirlInfo 的 FAVORPROP 通道负责，见 ag_attr.go。
		FavorRemouldAttrs: nil,
		FavorType:         proto.Int32(ag.FavorType),
		FavorTime:         proto.Int32(int32(ag.FavorTime)),
	}
	// t84：字段 31（FAVORPROP）——编队/战斗预览这条通道不走 BuildArmorGirlInfo，必须单独追加。
	ApplyFavorRemouldUnknown(base, ag.FavorRemouldAttrs)
	if ag.SuperCatBallId != 0 {
		base.SuperCatBallId = proto.Int32(ag.SuperCatBallId)
	}

	initCP := int32(0)
	if cfg := config.GetConfigManager(); cfg != nil {
		if agCfg, ok := cfg.GetArmorGirl(ag.TableID); ok && agCfg != nil {
			if agCfg.BaseCP > 0 {
				initCP = agCfg.CP
				if initCP < 0 {
					initCP = 0
				} else if initCP > agCfg.BaseCP {
					initCP = agCfg.BaseCP
				}
			}
		}
	}
	combatUnit := &pb.CombatUnitDataBag{
		Side:       proto.String(string(side)),
		Id:         proto.Int32(ag.TableID),
		Showid:     proto.Int32(showAG),
		Pos:        proto.Int32(pos),
		Hp:         proto.Int32(hp),
		Maxhp:      proto.Int32(hp),
		Cp:         proto.Int32(initCP),
		Shield:     proto.Int32(0),
		Proceeding: proto.Float32(0.0),
		Skilllist:  skillListPb,
		Level:      proto.Int32(ag.Level),
		Isag:       proto.Bool(true),
		Iselite:    proto.Bool(false),
		Mask:       proto.Int32(0),
		Weary:      proto.Int32(0),
		Life:       proto.Int32(1),
		// 面板快照（非战斗会话）：此刻确实没有 buff，故发空列表。
		// 战斗内单位的 showbufflist 由 combat.showBufflistFor 按真实 buff 状态下发。
		Showbufflist: combat.EmptyBuffStateBag(side, pos),
	}

	return &pb.BattleArmorGirl{
		Base:     base,
		Ag:       combatUnit,
		Act:      proto.Int32(atk),
		Def:      proto.Int32(def),
		Position: proto.Int32(pos),
	}
}

// ============================================================================
// 会话级编队快照（t14）
//
// 6001 EnterSection 时把"这一场要用谁"定格成 combat.SquadInput：
// 数据来源与 10002 GetArmorGirlInfo 完全一致（同一份 panel LastAttrs），
// 之后 6004/6014/6021 全部复用这份快照，战斗中不再回读存档。
// ============================================================================

// BuildSquadSnapshot 生成编队快照，同时返回同一份数据的 Pb 形态（6001 的 Squad）。
// 玩家没有任何战姬时返回 (nil, nil)，调用方回退序章试用队。
func BuildSquadSnapshot(src SquadDataSource, uid, sectionID int32, rejectionEnabled bool) (*combat.SquadInput, *pb.BattleSquad) {
	return BuildSquadSnapshotWithSquad(src, uid, sectionID, 0, rejectionEnabled)
}

// BuildSquadSnapshotWithSquad 是 BuildSquadSnapshot 的「指定编队号」版本。
// 6001 非序章进图必须走这里：编队号取自 2002 的 BattleSession.SquadID，
// 保证玩家在编队面板里选哪队、进图打的就是哪队（t2 实机故障 2）。
func BuildSquadSnapshotWithSquad(src SquadDataSource, uid, sectionID, preferredSquadID int32, rejectionEnabled bool) (*combat.SquadInput, *pb.BattleSquad) {
	squad := BuildSquadForPlayerWithSquad(src, uid, sectionID, preferredSquadID)
	return buildSquadSnapshotFromBags(src, uid, sectionID, squad, rejectionEnabled)
}

const gvgPreloadPosBase int32 = 10

// BuildGvgTeamSnapshotsFromSlots 按 230020 提交的「站位 1..8 -> 玩家存档战姬 GUID」
// 拆分为 GVG 一队/二队战斗快照与 6001 预加载编队（原版 3v3 契约，每队最多 3 人）：
//   - team1Snap / team1Squad：一队（原 pos 1..4，战斗内 pos 1..4）；
//   - team2Snap / team2Squad：二队（原 pos 5..8，战斗内映射为 pos 1..4）；
//   - preloadSquad：供 6001 EnterSection_S2C.info.squad 预加载使用，一队保持 pos 1..4，
//     二队克隆并置于 pos=10,11,12（满足 MapPreLoadControl pos>0 预加载，同时避开
//     MapRoleControl.InitRole 1..6 角色槽与 7..9 支援槽）。
//
// 严格只认传入的 GUID；查不到的战姬跳过，绝不回退默认编队/序章试用队。
func BuildGvgTeamSnapshotsFromSlots(
	src SquadDataSource,
	uid, sectionID int32,
	slots []model.SquadSlotRef,
	rejectionEnabled bool,
) (team1Snap, team2Snap *combat.SquadInput, preloadSquad, team1Squad, team2Squad *pb.BattleSquad) {
	if src == nil || uid <= 0 || len(slots) == 0 {
		return nil, nil, nil, nil, nil
	}
	agByGUID := make(map[int32]*model.ArmorGirl)
	for _, ag := range src.GetPlayerArmorGirls(uid) {
		if ag != nil {
			agByGUID[ag.GUID] = ag
		}
	}
	if len(agByGUID) == 0 {
		return nil, nil, nil, nil, nil
	}
	ordered := append([]model.SquadSlotRef(nil), slots...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Position < ordered[j].Position })

	side := combat.SidePlayerFor(uid)
	playerEquips := src.GetPlayerEquips(uid)
	team1Bags := make([]*pb.BattleArmorGirl, 0, 3)
	team2Bags := make([]*pb.BattleArmorGirl, 0, 3)
	usedPos1 := make(map[int32]bool, 4)
	usedPos2 := make(map[int32]bool, 4)
	usedGUID := make(map[int32]bool, 6)

	for _, slot := range ordered {
		origPos := slot.Position
		if origPos <= 0 || origPos > 8 || slot.GUID <= 0 || usedGUID[slot.GUID] {
			continue
		}
		ag := agByGUID[slot.GUID]
		if ag == nil {
			log.Printf("[SQUAD] GVG 出战编队引用不存在 uid=%d pos=%d guid=%d，跳过", uid, origPos, slot.GUID)
			continue
		}
		if origPos <= 4 {
			if usedPos1[origPos] || len(team1Bags) >= 3 {
				continue
			}
			bag := buildBattleArmorGirl(uid, ag, origPos, side, src, playerEquips)
			if bag == nil {
				continue
			}
			usedPos1[origPos] = true
			usedGUID[slot.GUID] = true
			team1Bags = append(team1Bags, bag)
		} else {
			combatPos := origPos - 4
			if usedPos2[combatPos] || len(team2Bags) >= 3 {
				continue
			}
			bag := buildBattleArmorGirl(uid, ag, combatPos, side, src, playerEquips)
			if bag == nil {
				continue
			}
			usedPos2[combatPos] = true
			usedGUID[slot.GUID] = true
			team2Bags = append(team2Bags, bag)
		}
	}
	if len(team1Bags) == 0 && len(team2Bags) == 0 {
		return nil, nil, nil, nil, nil
	}
	if len(team1Bags) == 0 {
		team1Bags = team2Bags
		team2Bags = nil
	}

	team1Squad = &pb.BattleSquad{
		Id:            proto.Int32(0),
		SupportType:   proto.Int32(0),
		SupportEnergy: proto.Int32(0),
		ArmorGirls:    team1Bags,
	}
	team1Snap, _ = buildSquadSnapshotFromBags(src, uid, sectionID, team1Squad, rejectionEnabled)

	if len(team2Bags) > 0 {
		team2Squad = &pb.BattleSquad{
			Id:            proto.Int32(0),
			SupportType:   proto.Int32(0),
			SupportEnergy: proto.Int32(0),
			ArmorGirls:    team2Bags,
		}
		team2Snap, _ = buildSquadSnapshotFromBags(src, uid, sectionID, team2Squad, rejectionEnabled)
	}

	preloadBags := make([]*pb.BattleArmorGirl, 0, len(team1Bags)+len(team2Bags))
	for _, bag := range team1Bags {
		if cloned, ok := proto.Clone(bag).(*pb.BattleArmorGirl); ok && cloned != nil {
			preloadBags = append(preloadBags, cloned)
		}
	}
	nextPreloadPos := gvgPreloadPosBase
	for _, bag := range team2Bags {
		cloned, ok := proto.Clone(bag).(*pb.BattleArmorGirl)
		if !ok || cloned == nil {
			continue
		}
		cloned.Position = proto.Int32(nextPreloadPos)
		if cloned.Ag != nil {
			cloned.Ag.Pos = proto.Int32(nextPreloadPos)
		}
		nextPreloadPos++
		preloadBags = append(preloadBags, cloned)
	}
	preloadSquad = &pb.BattleSquad{
		Id:            proto.Int32(0),
		SupportType:   proto.Int32(0),
		SupportEnergy: proto.Int32(0),
		ArmorGirls:    preloadBags,
	}

	log.Printf("[SQUAD] GVG section=%d uid=%d 两队出战 team1=%d(%s) team2=%d(%s) preload=%d",
		sectionID, uid, len(team1Bags), describeSquad(team1Bags), len(team2Bags), describeSquad(team2Bags), len(preloadBags))
	return team1Snap, team2Snap, preloadSquad, team1Squad, team2Squad
}

// buildSquadSnapshotFromBags 把已经装配好的 BattleSquad 定格成战斗快照。
//
// 只做搬运，不做任何重算：数值全部来自同一份面板/Bag。调用方必须保证
// squad 非空且至少有一只战姬。
func buildSquadSnapshotFromBags(src SquadDataSource, uid, sectionID int32, squad *pb.BattleSquad, rejectionEnabled bool) (*combat.SquadInput, *pb.BattleSquad) {
	if src == nil || squad == nil || len(squad.GetArmorGirls()) == 0 {
		return nil, squad
	}
	snap := &combat.SquadInput{Side: combat.SidePlayerFor(uid)}
	allAGs := src.GetPlayerArmorGirls(uid)
	agMap := make(map[int32]*model.ArmorGirl, len(allAGs))
	for _, ag := range allAGs {
		if ag != nil {
			agMap[ag.GUID] = ag
		}
	}
	playerEquips := src.GetPlayerEquips(uid)
	equipIndex := indexPlayerEquips(playerEquips)
	cfg := config.GetConfigManager()
	for _, bag := range squad.GetArmorGirls() {
		// t62：快照携带专武装配（技能版本 + WeaponID/Tier；面板数值已在 Bag 内）。
		var weaponW *model.ArmorGirlWeapon
		if bag != nil {
			if w, ok := src.GetArmorGirlWeapon(uid, bag.GetBase().GetId()); ok && w != nil {
				weaponW = w
			}
		}
		var suitBuffs []int32
		if bag != nil && bag.GetBase() != nil {
			wornIDs := bag.GetBase().GetEquips()
			suitIDs := make([]int32, 0, len(wornIDs))
			for _, eqID := range wornIDs {
				if pe := equipIndex[eqID]; pe != nil {
					suitIDs = append(suitIDs, equipSuitIDOf(cfg, pe))
				}
			}
			suitBuffs = combat.CalcActiveSuitBuffs(suitIDs)
		}
		if u := squadUnitFromBag(bag, rejectionEnabled, weaponW, suitBuffs); u != nil {
			// t99：军衔（RANK）光环随快照定格。配表真源 AgrankData.extra1="buff" →
			// BuffseverData，战斗内由 combat.applyRankAuraBuffsCore 按 bsTargetType 结算。
			// 战斗中不回读存档（红线），因此这里必须一次性算好。
			if ag := agMap[u.GUID]; ag != nil {
				u.Rank = ag.Rank
				u.RankAura = append(RankAuraSpecs(ag.TableID, ag.Rank), AwakeAuraSpecs(ag.TableID, ag.AwakeLevel)...)
				if ag.FavorTime != 0 {
					u.OathRippleIDs = FavorRemouldActiveTableIDs(ag.FavorRemouldAttrs)
				} else {
					u.OathRippleIDs = nil
				}
				if ag.SuperCatBallId != 0 {
					if scb, ok := src.GetPlayerSuperCatBall(uid, ag.SuperCatBallId); ok && scb != nil {
						u.SuperCatBallID = scb.TableID
						u.SuperCatSkillLv = config.CalcSuperCatSkillLevel(scb.Enhanced)
					}
				}
			}
			snap.Units = append(snap.Units, u)
		}
	}
	if len(snap.Units) == 0 {
		return nil, squad
	}
	log.Printf("[SQUAD] 快照定格 section=%d uid=%d 出战 %d 人 rejection=%v（整条战斗链复用，战斗内不再回读存档）",
		sectionID, uid, len(snap.Units), rejectionEnabled)
	return snap, squad
}

// squadUnitFromBag 把一张 BattleArmorGirl 摊平成战斗引擎输入。
// 只做搬运，不做任何重算：数值全部来自同一份面板/Bag。
//
// rejectionEnabled 只影响 weary 初值（t21）：排异倒计时是按玩法开关的，
// 关闭时不排异（-1），开启时按 remould 走 WearyInitial（remould 越高越早排异，
// remould=-1 是永不排异哨兵）。
func squadUnitFromBag(bag *pb.BattleArmorGirl, rejectionEnabled bool, w *model.ArmorGirlWeapon, extraSuitBuffs ...[]int32) *combat.SquadUnitInput {
	if bag == nil {
		return nil
	}
	base, ag := bag.GetBase(), bag.GetAg()
	if base == nil || ag == nil {
		return nil
	}
	last := base.GetLastAttrs()
	// t240：存档技能 id 与等级成对取出（觉醒版技能 id 由 4013 写入存档）。
	ids := make([]int32, 0, len(base.GetSkills()))
	levels := make([]int32, 0, len(base.GetSkills()))
	for _, s := range base.GetSkills() {
		if s != nil {
			ids = append(ids, s.GetId())
			levels = append(levels, s.GetLevel())
		}
	}
	// 义肢化率（AG_ATTR 9999）：排异公式的唯一输入。面板缺失时为 0（=每回合 -1），
	// 与旧客户端"没有义肢数据"的观感一致；-1 才是策划标注的"永不排异"。
	remould := lastAttrValue(last, agAttrRemould)
	var suitBuffs []int32
	if len(extraSuitBuffs) > 0 && len(extraSuitBuffs[0]) > 0 {
		suitBuffs = extraSuitBuffs[0]
	}
	u := &combat.SquadUnitInput{
		GUID:    base.GetId(),
		TableID: base.GetTableId(),
		ShowID:  ag.GetShowid(),
		Level:   ag.GetLevel(),
		Rank:    base.GetRank(),
		HP:      ag.GetHp(),
		MaxHP:   ag.GetMaxhp(),
		Atk:     bag.GetAct(),
		Def:     bag.GetDef(),
		Speed:   lastAttrValue(last, agAttrSpd),
		// 面板 attr 5 为千分比（1000 = 100%），在 combat.buildSquadFighter 边界 ×10 转为引擎万分比。
		Crit:    lastAttrValue(last, agAttrCrit),
		CritMul: lastAttrValue(last, agAttrCmul),
		// t46：效果命中/效果抵抗（AG_ATTR 7/8），与面板同源直取，不重算。
		// ArmorgirlData.baseAcc/baseRes 玩家 250 行全 0，但装备（propEnum 7/8）、
		// 套装（1204）、buff 都在这两个属性上，此前 panel -> 战斗的链在这断了。
		Acc: lastAttrValue(last, agAttrAcc),
		Res: lastAttrValue(last, agAttrRes),
		// t16(H8)：AG 属性 9「援护攻击率」直取面板（已含 meta.Append + 装备/套装
		// equipFixedFor），供战斗内「实际援护者本人」的援护概率消费；不在此处另加套装档。
		Append:      lastAttrValue(last, agAttrAppend),
		AppendKnown: true,
		Counter:     lastAttrValue(last, agAttrCounter),
		SuitBuffs:   suitBuffs,
		Remould:     remould,
		// Weary 初值 = H1 公式（t21）：remould<0 或玩法不排异 -> -1，否则 50。
		// 之后由引擎在 6019 回合结束时逐回合推进（combat.AdvanceWeary）。
		Weary:  combat.WearyInitial(remould, rejectionEnabled),
		Skills: weaponSwappedSkills(base.GetTableId(), ids, levels, w),
	}
	// t62：战斗可达装配（技能版本替换 + 武器 ID/等阶透传）。
	if weaponID, tier, ok := WeaponTier(base.GetTableId(), w); ok {
		u.WeaponID = weaponID
		u.WeaponTier = int32(tier)
	}
	if base.GetFavorTime() != 0 {
		u.OathRippleIDs = FavorRemouldActiveTableIDsFromPB(base.GetFavorRemouldAttrs())
	}
	return u
}

func updateTimeOrZero(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

func describeSquad(list []*pb.BattleArmorGirl) string {
	parts := make([]string, 0, len(list))
	for _, ag := range list {
		parts = append(parts, fmt.Sprintf("#%d guid%d table%d",
			ag.GetPosition(), ag.GetBase().GetId(), ag.GetBase().GetTableId()))
	}
	return strings.Join(parts, ", ")
}

// lastAttrValue 从面板 LastAttrs 里取某个属性枚举的值（缺失返回 0）。
// 战斗侧只消费面板结果，避免任何重算。
func lastAttrValue(attrs []*pb.PropVal, enum int32) int32 {
	for _, p := range attrs {
		if p != nil && p.GetPropEnum() == enum {
			return p.GetValue()
		}
	}
	return 0
}
