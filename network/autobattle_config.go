package network

import (
	"sort"

	"google.golang.org/protobuf/proto"

	"server/combat"
	"server/handler"
	"server/pb"
	"server/storage"
)

// t10：6001 EnterSection 的 BattleSectionInfo.Config 组包。
//
// 客户端字段定义（client_dump/protos/Msg.proto:700-721，与 server/pb/ChatAndBattle.pb.go:628-795
// 的生成类型逐一对应，未臆造字段）：
//
//	AutoConfig  { repeated AUTOSKILL autoSkill = 1; optional int32 bossFilter = 2; optional int32 bossOnly = 3; }
//	AUTOSKILL   { required int32 id = 1(战姬 TableID); required int32 index = 2(方案序号);
//	              repeated SKILLCONFIG skillConfig = 3; optional int32 change = 4;
//	              optional int32 use = 5; optional string name = 6; }
//	SKILLCONFIG { required int32 skillPos = 1; required int32 selectAutoCondition = 2;
//	              required int32 selectAutoPriority = 3; required int32 index = 4; optional int32 skillId = 5; }
//
// AutoSkill 下发每名战姬**全部已保存方案**（storage.GetAutoSkillPlansForSend），并补齐
// index 1..N 的空档（fillAutoSkillIndexGaps）：客户端 UIAutoCombatCtrl.lua:265-266
// 以 autoSkill[k].index 作为 Lua 数组下标赋值，:281-294/293/1234/1673 与
// UIAutoSettingCtrl.lua:1298 直接读 autoSkill[1]，只发一条 index=2/3/4 会让
// autoSkill[1] 为 nil、#autoSkill==0，面板打开即崩/空白，战内切方案也缺档。
// 有选择时（prefer: tableID→planID）该档 use=1，其余 use=0。
// BossFilter 沿用 t9 的 6032 落库值；BossOnly 回填 6032 落库值。
func buildAutoConfig(uid int32, prefer map[int32]int32) *pb.AutoConfig {
	return buildAutoConfigFor(nil, uid, prefer)
}

// buildAutoConfigFor 在 buildAutoConfig 之上补齐**出战战姬的默认档**（2026-11-04 实机修复）。
//
// 为什么必须下发默认档（曾经的线上崩溃）：未保存方案的战姬过去不下发，客户端
// UIAutoCombatCtrl.SetSkillcell :1242 检测到 SkillAgdata[i].autoSkill 为 nil 后走
// :1288 的 else 分支，把 ArmorgirlData.skillInfo 的**配表整行**塞进 skilltable；
// 配表行没有 skillId 字段，:1305 GetExcelData(skilltable[index][1].skillId) 得 nil，
// :1306 tempskilldata.skillIcon 抛
// 「attempt to index local 'tempskilldata' (a nil value)」，战斗内技能面板与
// RefreshSkillCD :368「attempt to index field 'autoSkill' (a nil value)」双双崩溃。
// 只要下发一条 change==0 的 AUTOSKILL，客户端 :280-305 会用 AgData.serverData.skills
// 把每个 skillConfig 的 skillId 回填成该角色**实际装配**的技能 id，两处崩溃同时消失。
//
// 内容取自 handler.DefaultAutoSkillSlots（与 1006 面板同源），因此战斗内面板显示的
// 默认顺序/条件/优先级与编队面板「恢复默认设置」完全一致。
func buildAutoConfigFor(squad *pb.BattleSquad, uid int32, prefer map[int32]int32) *pb.AutoConfig {
	return buildStoreAutoConfig(storage.GetStore(), squad, uid, prefer)
}

func buildStoreAutoConfig(store *storage.Store, squad *pb.BattleSquad, uid int32, prefer map[int32]int32) *pb.AutoConfig {
	if store == nil {
		store = storage.GetStore()
	}
	plans := fillAutoSkillIndexGaps(store.GetAutoSkillPlansForSend(uid, prefer))
	saved := make(map[int32]bool, len(plans))
	for _, plan := range plans {
		// 只要该战姬**已有任何**方案（change==0 基础形态，或 change!=0 变身形态），
		// 就不能再追加默认档：默认档的 TableID 与已存方案相同，两条一起下发会让
		// 客户端 AutoSkill 出现重复项（同一战姬两套技能序，最后一条生效）。
		saved[plan.TableID] = true
	}
	cfg := &pb.AutoConfig{
		BossFilter: proto.Int32(store.GetAutoBattleBossFilter(uid)),
		// BossOnly 回填 6032 落库值（2026-11-03 实机修正）：此前恒发 0，
		// 客户端 UIAutoCombatCtrl.lua:430 用 AllSkillData.bossOnly 回填开关，
		// 于是「必杀只对 BOSS」每次进图都被重置成「直接释放」。
		BossOnly:  proto.Int32(store.GetAutoBattleBossOnly(uid)),
		AutoSkill: make([]*pb.AutoSkill, 0, len(plans)),
	}
	for _, plan := range plans {
		cfg.AutoSkill = append(cfg.AutoSkill, autoSkillFromPlan(plan))
	}
	if squad == nil {
		return cfg
	}
	for _, ag := range squad.GetArmorGirls() {
		if ag == nil || ag.GetBase() == nil {
			continue
		}
		tableID := ag.GetBase().GetTableId()
		if tableID <= 0 || saved[tableID] {
			continue
		}
		// 该战姬没有已保存方案 → 下发默认档。
		//
		// Index 必须固定为 1，不能透传编队槽位的 autoSkillIndex（2026-11-04 复核）：
		// 客户端 SkillAgdata[i].autoSkill 是以 AllSkillData.autoSkill[k].index 为**数组下标**
		// 赋值的（UIAutoCombatCtrl :266），而 :1234 与 :293 都直接读 autoSkill[1].id 与
		// autoSkill[1]（无 nil 守卫）。若只为未保存方案的战姬发 Index=3，autoSkill[1] 仍是
		// nil，两处崩溃照旧。编队槽位的档位选择只对**已保存**的方案有意义，
		// 那一路由 GetAutoSkillPlansForSend(prefer) 处理。
		if def := defaultAutoSkillPlan(tableID, 1, 1); def != nil {
			cfg.AutoSkill = append(cfg.AutoSkill, autoSkillFromPlan(*def))
		}
	}
	return cfg
}

// fillAutoSkillIndexGaps 把每名战姬已保存方案按**形态档位范围**补齐。
//
// 为什么必须连续：客户端把所有 autoSkill[k] 按 `index` 直接当下标写进
// SkillAgdata[i].autoSkill[index]（UIAutoCombatCtrl.lua:265-266），再用
// `for n = 1, #autoSkill` 遍历。Lua 的 # 在 [1]=nil、[2]=表 时返回 0，等于整组方案
// 全部消失；UIAutoSettingCtrl.lua:1298 还会无保护读 autoSkill[1].id。
//
// 形态档位真源（UIAutoSettingCtrl.lua:430-466）：
//   - 基础形态（change=0）只有 4 个方案格，合法 index 1..4；
//   - 变身形态（change=1）使用 index 5..8（`mplanid>4 → x=mplanid-4` 映射回 4 格）。
//
// 因此填洞必须**按形态分桶**：
//   - 基础形态：补齐 1..已存最大基础档（封顶 4），缺档用 change=0 默认方案；
//   - 变身形态：仅当已存方案确实使用 5..8 任一下标时，才补齐 5..已存最大变身档
//     （封顶 8）中缺失项，且默认方案带 change=1；绝不把 5..8 生成成 change=0
//     （否则基础形态界面会多出第 5–8 档，且与变身形态抢同一数组下标）。
//
// 存量 (change, index) 错配（如基础形态 change=0 却用 index=5..8）在入桶前
// 由 storage.ValidAutoSkillPlanForm 过滤，绝不直透 6001；变身形态与基础档
// 同号（例如 change=2,index=3）保留，见该函数的客户端依据。
//
// 已存档位原样保留（含 use 标记）；输出顺序：战姬 TableID 升序（storage 已排序）
// → 同战姬内 (PlanID, Change) 升序。
func fillAutoSkillIndexGaps(plans []combat.AutoSkillPlan) []combat.AutoSkillPlan {
	if len(plans) == 0 {
		return nil
	}
	const (
		baseFormFirstIndex int32 = 1
		baseFormLastIndex  int32 = 4
		altFormFirstIndex  int32 = 5
	)
	byTable := make(map[int32][]combat.AutoSkillPlan, len(plans))
	order := make([]int32, 0, len(plans))
	for _, p := range plans {
		// 防御：只处理客户端可寻址的合法 (形态, 档位) 组合；越界旧档与
		// 存量错形态组合都不触发填洞，也不直透 6001。
		if !storage.ValidAutoSkillPlanForm(p.PlanID, p.Change) {
			continue
		}
		if _, ok := byTable[p.TableID]; !ok {
			order = append(order, p.TableID)
		}
		byTable[p.TableID] = append(byTable[p.TableID], p)
	}
	out := make([]combat.AutoSkillPlan, 0, len(plans))
	for _, tableID := range order {
		group := byTable[tableID]
		// 2026-11-30：分桶必须按 (Change, PlanID)，不能只按 PlanID。
		// 旧实现 haveIndex[p.PlanID]=true 不区分形态：一条 (change=1, planID=2) 会占掉
		// 基础形态的 index=2 档，基础补洞跳过 2 → 客户端 SkillAgdata.autoSkill[2] 为 nil，
		// SetSkillcell 回退方案 1（默认 S3 优先），变成「S3 被错误选中」。
		haveBase := make(map[int32]bool, len(group))
		haveAlt := make(map[int32]bool, len(group))
		var baseMax, altMax int32
		for _, p := range group {
			if p.Change == 0 {
				haveBase[p.PlanID] = true
				if p.PlanID <= baseFormLastIndex && p.PlanID > baseMax {
					baseMax = p.PlanID
				}
				continue
			}
			haveAlt[p.PlanID] = true
			// 只有按钮档 5..8 才推高变身补洞上界；历史 (change!=0, planID=1..4)
			// 保留在 haveAlt 但不改变基础桶，见 ValidAutoSkillPlanForm。
			if p.PlanID > baseFormLastIndex && p.PlanID > altMax {
				altMax = p.PlanID
			}
		}
		// 只有变身档、没有任何基础档时，基础形态仍补齐 1..4：客户端
		// UIAutoSettingCtrl.lua:1298 会无保护读 autoSkill[1].id。
		// 历史 (change!=0, planID=1..4) 同样算「只有变身档」：baseMax 仍为 0，
		// 但必须补齐基础档，不能让 autoSkill[1] 为 nil。
		if baseMax == 0 && (altMax > 0 || len(haveAlt) > 0) {
			baseMax = baseFormLastIndex
		}
		// 基础形态：只补到已存最大基础档（封顶 4），缺档补 change=0 默认方案。
		for planID := baseFormFirstIndex; planID <= baseMax; planID++ {
			if haveBase[planID] {
				continue
			}
			if def := defaultAutoSkillPlan(tableID, planID, 0); def != nil {
				group = append(group, *def)
			}
		}
		// 变身形态：只补到已存最大变身档（封顶 8），默认方案必须是 change=1。
		if altMax > 0 {
			for planID := altFormFirstIndex; planID <= altMax; planID++ {
				if haveAlt[planID] {
					continue
				}
				if def := defaultAutoSkillPlan(tableID, planID, 0); def != nil {
					def.Change = 1
					group = append(group, *def)
				}
			}
		}
		sort.SliceStable(group, func(i, j int) bool {
			if group[i].PlanID != group[j].PlanID {
				return group[i].PlanID < group[j].PlanID
			}
			return group[i].Change < group[j].Change
		})
		out = append(out, group...)
	}
	return out
}

// autoSkillPreferForBattle 返回进图时「编队槽位所选方案」映射（tableID→planID）。
//
// WorldBoss（battleType=14，BattleSquad.Id 是 teamIdx+1 1..3，见
// game/worldboss_score.go:322，与普通编队同号）、猫球难题（battleType=19，
// 使用玩法专属选人阵容）以及所有不绑定普通编队的战斗（squadID<=0，如 GVG/猫球难题）
// 均不应读取普通编队槽位选择：返回 nil 让 storage.effectivePlanLocked 走 Use==1 兜底
// （1007 handler 已按 autoSkillIndex 回填 use=1）。
func autoSkillPreferForBattle(store *storage.Store, uid, battleType, squadID int32) map[int32]int32 {
	if store == nil || autoPlanSquadID(battleType, squadID) == 0 {
		return nil
	}
	return store.SelectedAutoSkillPlanIDs(uid, squadID)
}

// defaultAutoSkillPlan 为一台战姬构造第 planID 档的默认方案（change==0）。
// 无配表技能（skillInfo 为空 / 技能行缺失）时返回 nil —— 此时宁可不下发，
// 也不发空 skillConfig，否则客户端 initData 的 skillConfig 循环拿到空表。
func defaultAutoSkillPlan(tableID, planID, use int32) *combat.AutoSkillPlan {
	if tableID <= 0 || planID <= 0 {
		return nil
	}
	slots := handler.DefaultAutoSkillSlots(tableID)
	if len(slots) == 0 {
		return nil
	}
	return &combat.AutoSkillPlan{
		TableID: tableID,
		PlanID:  planID,
		Change:  0,
		Use:     use,
		Slots:   slots,
	}
}

// autoSkillFromPlan 把服务端技能方案转成 6001 的 AUTOSKILL；
// skillConfig 按释放顺序 index 升序下发（客户端按列表顺序逐个尝试，顺序即优先级）。
//
// Use 透传 plan.Use（2026-11-30 多方案契约）：GetAutoSkillPlansForSend 已把
// effectivePlanLocked 选出的那一套标成 1、其余标成 0，客户端 CombatMainController
// :2276 以 `scheme.use == 1` 优先命中，面板也据此显示当前方案。
// 历史备注：旧实现恒写 1（每个战姬只发一条时「下发即生效」），多方案下发后必须区分，
// 否则客户端 pairs() 遍历时可能命中错误档位。
func autoSkillFromPlan(plan combat.AutoSkillPlan) *pb.AutoSkill {
	msg := &pb.AutoSkill{
		Id:          proto.Int32(plan.TableID),
		Index:       proto.Int32(plan.PlanID),
		Change:      proto.Int32(plan.Change),
		Use:         proto.Int32(plan.Use),
		Name:        proto.String(plan.Name),
		SkillConfig: make([]*pb.SkillConfig, 0, len(plan.Slots)),
	}
	slots := append([]combat.SkillPlanSlot(nil), plan.Slots...)
	sort.SliceStable(slots, func(i, j int) bool {
		if slots[i].Index != slots[j].Index {
			return slots[i].Index < slots[j].Index
		}
		return slots[i].SkillPos < slots[j].SkillPos
	})
	for _, s := range slots {
		msg.SkillConfig = append(msg.SkillConfig, &pb.SkillConfig{
			SkillPos:            proto.Int32(s.SkillPos),
			SelectAutoCondition: proto.Int32(s.Condition),
			SelectAutoPriority:  proto.Int32(s.Priority),
			Index:               proto.Int32(s.Index),
			SkillId:             proto.Int32(s.SkillID),
		})
	}
	return msg
}
