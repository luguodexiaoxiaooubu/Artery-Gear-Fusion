package storage

// ============================================================================
// t5 日常作战：猫球难题（Catballproblem*）视图与战斗规格组装层
// （由原 pve_catball.go 拆分：state / builder / actions）
// ============================================================================

import (
	mathrand "math/rand"
	"sort"
	"time"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/game"
	"server/model"
	"server/pb"
)

// catBallNowFn 提供猫球难题的当前时间源（单测可注入固定时钟以验证每日轮换与 04:00-05:00 维护锁窗）。
var catBallNowFn = time.Now

// SetCatBallNowForTest 覆盖猫球难题时间源，返回还原函数（仅供测试使用）。
func SetCatBallNowForTest(t time.Time) func() {
	prev := catBallNowFn
	catBallNowFn = func() time.Time { return t }
	return func() {
		catBallNowFn = prev
	}
}

// catBallDailyKeyCST 返回以北京时间 05:00 为日切边界的 YYYYMMDD 日期键。
func catBallDailyKeyCST(now int64) int32 {
	t := config.UnixCST(now).Add(-dailyResetHour * time.Hour)
	return int32(t.Year()*10000 + int(t.Month())*100 + t.Day())
}

// catBallRareBucket 按客户端 UICatBallProblem_FormationCtrl.IsFull 口径将战姬归入 1(5/6★) / 2(4★) / 3(3★) 稀有度档位。
func catBallRareBucket(cfgMgr *config.ConfigManager, agTableID int32) int {
	if cfgMgr == nil || agTableID <= 0 {
		return 3
	}
	if meta, ok := cfgMgr.GetArmorGirl(agTableID); ok && meta != nil {
		if meta.Rare > 4 {
			return 1
		}
		if meta.Rare > 3 {
			return 2
		}
		return 3
	}
	for _, entry := range cfgMgr.CatballAGs() {
		if entry != nil && entry.AGid == agTableID {
			if entry.Rare > 4 {
				return 1
			}
			if entry.Rare > 3 {
				return 2
			}
			return 3
		}
	}
	return 3
}

// catBallDailyWeightedAGOrder 按 CST 05:00 日切日期键与 CatballproblemagData.Weight
// 对可选战姬池做确定性无放回加权排序，使未拥有试用池逐日轮换且同日内稳定不变。
func catBallDailyWeightedAGOrder(entries []*config.CatballAGConfig, now int64) []*config.CatballAGConfig {
	pool := make([]*config.CatballAGConfig, 0, len(entries))
	for _, e := range entries {
		if e != nil && e.AGid > 0 {
			pool = append(pool, e)
		}
	}
	if len(pool) <= 1 {
		return pool
	}
	dayKey := catBallDailyKeyCST(now)
	seed := int64(dayKey)*1000003 ^ 0x5c47ba11
	rnd := mathrand.New(mathrand.NewSource(seed))

	out := make([]*config.CatballAGConfig, 0, len(pool))
	for len(pool) > 0 {
		var totalW int64
		for _, e := range pool {
			w := int64(e.Weight)
			if w <= 0 {
				w = 1
			}
			totalW += w
		}
		pickIdx := 0
		if totalW > 0 {
			roll := rnd.Int63n(totalW)
			var acc int64
			for i, e := range pool {
				w := int64(e.Weight)
				if w <= 0 {
					w = 1
				}
				acc += w
				if roll < acc {
					pickIdx = i
					break
				}
			}
		}
		out = append(out, pool[pickIdx])
		pool = append(pool[:pickIdx], pool[pickIdx+1:]...)
	}
	return out
}

// ---------------------------------------------------------------------------
// 视图组装（2005 / 各 S2C 的 newGroupIndo 共用）
// ---------------------------------------------------------------------------

// BuildCatBallGroupPB 把存档进度 + 配表装配成 2005 的 catBallGroup。
//
// 字段真源（client_dump/protos/CatBallProblemData.proto:4-14）：
//
//	id(1) curProblemId(2) winCount(3) catBallProblemList(4) selectAGIdInfoList(5)
//	levelAgIdInfoList(6) usedAgIdList(7) problem(8) challengeNum(9)
func (s *Store) BuildCatBallGroupPB(uid int32) *pb.CatBallProblemGroup {
	if uid > 0 {
		s.ensureSuperCatBallsMigrated(uid)
	}
	cfg := config.GetConfigManager()
	now := catBallNowFn().Unix()

	s.mu.RLock()
	defer s.mu.RUnlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.CatBall == nil {
		// 早退（冷态/未迁移）也必须显式带 CurProblemId：
		// 客户端 PveDataManager.lua:204-208 判 `if msg.catBallGroup and msg.catBallGroup.curProblemId then`；
		// Lua 中 0 为真，proto.Int32(0) 会被 wire 显式编码并由客户端正常入库，同时不锁死其他难度。
		groupID := cfg.CatballDefaultGroupID()
		return &pb.CatBallProblemGroup{
			Id:                 proto.Int32(groupID),
			CurProblemId:       proto.Int32(0),
			WinCount:           proto.Int32(0),
			CatBallProblemList: []*pb.CatBallProblemInfo{},
			SelectAGIdInfoList: []int32{},
			LevelAgIdInfoList:  []*pb.LevelAgIdInfo{},
			UsedAgIdList:       []int32{},
			ChallengeNum:       proto.Int32(0),
		}
	}
	cb := pve.CatBall
	groupID := cb.GroupID
	if groupID == 0 {
		groupID = cfg.CatballDefaultGroupID()
	}
	group, _ := cfg.GetCatballGroup(groupID)

	out := &pb.CatBallProblemGroup{
		Id:                 proto.Int32(groupID),
		CurProblemId:       proto.Int32(cb.CurProblemID),
		WinCount:           proto.Int32(cb.WinCount),
		CatBallProblemList: []*pb.CatBallProblemInfo{},
		SelectAGIdInfoList: []int32{},
		LevelAgIdInfoList:  []*pb.LevelAgIdInfo{},
		UsedAgIdList:       append([]int32{}, cb.UsedAGs...),
		ChallengeNum:       proto.Int32(cb.ChallengeNum),
	}
	if out.UsedAgIdList == nil {
		out.UsedAgIdList = []int32{}
	}

	// 1) 关卡网格：CatballproblemgroupData.leves 是关卡 id 列表，按配表顺序下发。
	//    isUnlock：首关默认解锁；后续关卡需前一关曾三胜通关（catBallFlagProblemCleared，跨日永久保留），
	//    或者已是当前进行关/已通关。
	//    canSkip ：已解锁、曾三胜通关该难度（cleared）、当前无进行中轮次且今日仍有挑战次数。
	limit := catBallChallengeLimit(group, cb)
	hasTimes := cb.ChallengeNum < limit
	anyInProgress := catBallAnyRoundInProgress(cfg, cb)
	probs := cfg.CatballProblems(groupID)
	prevCleared := true
	for idx, pid := range probs {
		if pid == nil {
			continue
		}
		lv := cb.Levels[pid.ID]
		cleared := catBallProblemIsCleared(lv)
		unlock := idx == 0 || prevCleared || cleared || (cb.CurProblemID != 0 && pid.ID == cb.CurProblemID)
		roundInProgress := catBallRoundInProgress(lv)
		canSkip := unlock && cleared && hasTimes && !anyInProgress && !roundInProgress
		out.CatBallProblemList = append(out.CatBallProblemList, &pb.CatBallProblemInfo{
			Id:       proto.Int32(pid.ID),
			IsUnlock: proto.Bool(unlock),
			CanSkip:  proto.Bool(canSkip),
		})
		prevCleared = cleared
	}

	// 2) 确定当前展示的目标难题与子关状态源：
	//    - 进行中轮次（cb.CurProblemID != 0）：状态与敌方预览均取 cb.CurProblemID；
	//    - 无进行中轮次但当日有最近完结难题（catBallLastFinishedKey）：状态与敌方预览取该完结难题，
	//      使 CheckFinishRewards 显示 0..3 胜宝箱图、ShowFightPanel 展示「购买挑战次数」/「挑战次数耗尽」、
	//      UICopyMainCtrl 展示 3 场结果；
	//    - 全新一日或 ExtraBuy 后：state 全为 0（ShowFightPanel 展示「前往」），敌方预览取默认起始难题。
	lastFinishedID := catBallLastFinishedProblemID(cb)
	stateProblemID := cb.CurProblemID
	if stateProblemID == 0 && lastFinishedID > 0 {
		stateProblemID = lastFinishedID
	}
	refProblem := cfgCatBallProblem(cfg, stateProblemID)
	if refProblem == nil && group != nil && group.Start != 0 {
		refProblem = cfgCatBallProblem(cfg, group.Start)
	}
	if refProblem == nil && len(probs) > 0 {
		refProblem = probs[0]
	}

	// 3) selectAGIdInfoList：填入当日全部可用候选战姬 TableID（对齐 UICatBallProblemCtrl.RefreshAGInfoGrid + CheckUsedAG）。
	if refProblem != nil {
		candidates := s.catBallCandidatePoolLocked(uid, group, refProblem, now)
		selIDs := make([]int32, 0, len(candidates))
		for _, c := range candidates {
			if c.tpl == nil || c.tpl.AGid <= 0 {
				continue
			}
			if agCfg, ok := cfg.GetArmorGirl(c.tpl.AGid); ok && agCfg != nil {
				selIDs = append(selIDs, c.tpl.AGid)
			}
		}
		out.SelectAGIdInfoList = selIDs
	}

	// 4) levelAgIdInfoList[1..3]：
	//    - state：1=胜 2=负 0=未打；
	//    - agIdList：目标难题第 1/2/3 子关对应的 4 名敌方战姬 TableID（对齐 UICatBallProblemCtrl.LayEnemyInfoCell）。
	var stateLv *model.PlayerCatBallLevelAG
	if stateProblemID > 0 && cb.Levels != nil {
		stateLv = cb.Levels[stateProblemID]
	}
	for i := int32(1); i <= catballLevelCount; i++ {
		st := int32(0)
		if stateLv != nil {
			if sts, ok := catBallLevelState(stateLv, i); ok {
				st = sts
			}
		}
		enemyAGs := make([]int32, 0, 4)
		if refProblem != nil {
			for _, tpl := range catBallPickEnemyTemplatesForSubLevel(cfg, cb, refProblem, i, now) {
				if tpl == nil || tpl.AGid <= 0 {
					continue
				}
				if agCfg, ok := cfg.GetArmorGirl(tpl.AGid); ok && agCfg != nil {
					enemyAGs = append(enemyAGs, tpl.AGid)
				}
			}
		}
		out.LevelAgIdInfoList = append(out.LevelAgIdInfoList, &pb.LevelAgIdInfo{
			LevelId:  proto.Int32(i),
			AgIdList: enemyAGs,
			State:    proto.Int32(st),
		})
	}

	// 5) problem(field 8)：当本轮正在进行（CurProblemID != 0 且未打完 3 子关）时一并下发，
	//    使第 1/2 场结算点「下一步」直回 UICatBallProblem_Formation 时候选战姬与下一场敌方预览完整不为空
	//    （PveDataManager.lua:1498-1500 在 _data.problem ~= nil 时自动调用 SetCurProblem）。
	if cb.CurProblemID != 0 && !catBallRoundFinished(cb.Levels[cb.CurProblemID]) {
		out.Problem = s.buildCatBallProblemLocked(uid, cb, groupID, cb.CurProblemID, now)
	}

	return out
}

// catBallEquipTierForID 按 CatballproblemequipData_Xls 首位前缀（1 / 2 / 3 对应难度 1 / 2 / 3）
// 映射到真实装备星级与强化档位：
//   - 配表依据：EquiplevelData_Xls（4★/5★/6★ 强化 0..15）、SystemconfigData_Xls 99900053(上限 15) 与
//     99900118(档位阈值 [3,6,10,15])、server/game/equip_main_attr_growth.go MainAttrGrowthValue 权威主属性表；
//   - 难度 1（前缀 1，strength=1，AgAwake=0/Rank=0/Ex=0）：4★ +3（首档阈值）；
//   - 难度 2（前缀 2，strength=2，AgAwake=3/Rank=3/Ex=0）：5★ +10（三档阈值）；
//   - 难度 3（前缀 3，strength=3，AgAwake=6/Rank=6/Ex=20）：6★ +15（满级阈值）。
func catBallEquipTierForID(equipID int32) (star int32, enhanceLevel int32) {
	switch equipID / 10000000 {
	case 1:
		return 4, 3
	case 2:
		return 5, 10
	case 3:
		return 6, game.MainAttrMaxLevel
	default:
		return 6, game.MainAttrMaxLevel
	}
}

func catBallEquipBonusAndSuitBuffs(equipID int32) (map[int32]int32, []int32) {
	if equipID <= 0 {
		return nil, nil
	}
	cfgMgr := config.GetConfigManager()
	eq, ok := cfgMgr.GetCatballEquip(equipID)
	if !ok || eq == nil || len(eq.PropID) != 5 {
		return nil, nil
	}
	bonus := map[int32]int32{}
	var suitBuffs []int32

	// propId[0..1] = 两套 EquipsuitData 套装 id（4+2 或 2+2，同套装叠 2+2 时取 4 件档位）。
	suitCounts := map[int32]int{}
	suitOrder := make([]int32, 0, 2)
	for i := 0; i < 2; i++ {
		suitID := eq.PropID[i]
		if suitID <= 0 {
			continue
		}
		if suitCounts[suitID] == 0 {
			suitOrder = append(suitOrder, suitID)
		}
		suitCounts[suitID]++
	}
	for _, suitID := range suitOrder {
		suit, ok := cfgMgr.GetEquipSuit(suitID)
		if !ok || suit == nil || len(suit.PropVal) == 0 {
			continue
		}
		tierIdx := suitCounts[suitID] - 1
		if tierIdx >= len(suit.PropVal) {
			tierIdx = len(suit.PropVal) - 1
		}
		val := suit.PropVal[tierIdx]
		if suit.Prop == "buff" {
			suitBuffs = append(suitBuffs, val)
			continue
		}
		if enum, ok := config.PropStringEnum[suit.Prop]; ok && enum > 0 {
			bonus[enum] += val
		}
	}

	// 左三件（武器=atk(1) / 引擎=hp(3) / 装甲=def(2)）+ 右三件（propId[2..4]），
	// 主属性数值全部直接取自权威成长表 game.MainAttrGrowthValue（已含速度 ×1000、百分比 ×10 存储量纲）。
	star, enhanceLv := catBallEquipTierForID(equipID)
	for _, leftEnum := range []int32{game.RandomMainAttrAtk, game.RandomMainAttrHp, game.RandomMainAttrDef} {
		if v, ok := game.MainAttrGrowthValue(star, leftEnum, enhanceLv); ok && v > 0 {
			bonus[leftEnum] += v
		}
	}
	for i := 2; i < 5; i++ {
		enum := eq.PropID[i]
		if v, ok := game.MainAttrGrowthValue(star, enum, enhanceLv); ok && v > 0 {
			bonus[enum] += v
		}
	}
	return bonus, suitBuffs
}

type CatBallBattleUnitSpec struct {
	Position   int32
	StrengthID int32
	EquipID    int32
	AwakeLevel int32
	AgInfo     *pb.ArmorGirlInfo
	SuitBuffs  []int32
	Weapon     *model.ArmorGirlWeapon
	CatBall    *model.SuperCatBall
}

// catBallBuildUnitLocked 按模板 + 装备 + 玩家超级猫球（若有）构造模型、面板与战斗附加依赖。
// 调用方须持有 s.mu（RLock 或 Lock），且提前调过 ensureSuperCatBallsMigrated。
func (s *Store) catBallBuildUnitLocked(uid int32, tpl *config.CatballStrengthConfig, owned *model.ArmorGirl, equipID int32, includePlayerBall bool, now int64) (*pb.ArmorGirlInfo, []int32, *model.ArmorGirlWeapon, *model.SuperCatBall, int32, int32, int32) {
	if tpl == nil {
		return nil, nil, nil, nil, 0, 0, 0
	}
	cfgMgr := config.GetConfigManager()
	resolvedEquip := catBallResolveEquipID(tpl, equipID)
	bonus, suitBuffs := catBallEquipBonusAndSuitBuffs(resolvedEquip)

	guid := tpl.ID
	fashionID := int32(0)
	var scb *model.SuperCatBall
	if len(tpl.CatBall) > 0 && tpl.CatBall[0] > 0 {
		scb = &model.SuperCatBall{
			TableID:  tpl.CatBall[0],
			Enhanced: tpl.CatBallLevel,
		}
	}
	if owned != nil {
		guid = owned.GUID
		fashionID = owned.FashionID
		if includePlayerBall && scb == nil && uid > 0 {
			if bound := s.superCatBallByAgIDNoLock(uid, owned.GUID); bound != nil {
				scb = bound
			}
		}
	}

	awakeVal := tpl.Awake
	rankVal := tpl.Rank
	var (
		weaponID      int32
		levelID       int32
		levelUnlockID int32
		weaponW       *model.ArmorGirlWeapon
	)
	if owned != nil {
		// HelpData 101402 desc2: 固定 6 星 60 级，但科技（AwakeLevel）、Rank、专武取决于指挥官培养。
		awakeVal = owned.AwakeLevel
		rankVal = owned.Rank
		if uid > 0 {
			if bucket := s.playerArmorGirlWeapons[uid]; bucket != nil {
				if pw := bucket[owned.GUID]; pw != nil && pw.WeaponID > 0 && pw.LevelID > 0 {
					cpy := *pw
					weaponW = &cpy
					weaponID = pw.WeaponID
					levelID = pw.LevelID
					levelUnlockID = pw.LevelUnlockID
				}
			}
		}
	} else {
		weaponID, levelID, levelUnlockID = cfgMgr.ResolveCatballExclusiveWeapon(tpl.AGid, tpl.Exclusive)
		if weaponID > 0 && levelID > 0 {
			weaponW = &model.ArmorGirlWeapon{
				ID:            guid,
				WeaponID:      weaponID,
				LevelID:       levelID,
				LevelUnlockID: levelUnlockID,
			}
		}
	}

	var skills []*model.ArmorGirlSkill
	if agCfg, ok := cfgMgr.GetArmorGirl(tpl.AGid); ok && agCfg != nil {
		for idx, sid := range agCfg.SkillInfo {
			lv := int32(1)
			if idx < len(tpl.SkillLevel) && tpl.SkillLevel[idx] > 0 {
				lv = tpl.SkillLevel[idx]
			}
			skills = append(skills, &model.ArmorGirlSkill{
				ID:         sid,
				Level:      lv,
				UpdateTime: "0",
			})
		}
	}
	if awakeVal > 0 {
		if awakeMgr, err := config.GetAwakeManager(); err == nil && awakeMgr != nil {
			for num := int32(1); num <= awakeVal; num++ {
				row, ok := awakeMgr.Get(tpl.AGid, num)
				if !ok || row == nil || row.Main != "skill" || len(row.MainNum) < 2 {
					continue
				}
				from, to := row.MainNum[0], row.MainNum[1]
				if from <= 0 || to <= 0 || from == to {
					continue
				}
				for _, sk := range skills {
					if sk != nil && sk.ID == from {
						sk.ID = to
						break
					}
				}
			}
		}
	}
	if steps := config.SPRankSkillSteps(tpl.AGid, rankVal); len(steps) > 0 {
		for _, step := range steps {
			for _, sk := range skills {
				if sk != nil && sk.ID == step[0] {
					sk.ID = step[1]
				}
			}
		}
	}

	lvVal := tpl.Level
	if lvVal <= 0 {
		lvVal = 60
	}
	starVal := tpl.Star
	if starVal <= 0 {
		starVal = 6
	}
	synthetic := &model.ArmorGirl{
		GUID:       guid,
		TableID:    tpl.AGid,
		Level:      lvVal,
		Star:       starVal,
		AwakeLevel: awakeVal,
		Rank:       rankVal,
		FashionID:  fashionID,
		IsLock:     true,
		Skills:     skills,
		GetTime:    now,
		UpdateTime: "0",
	}
	if weaponW != nil {
		game.ApplyWeaponSkillToModel(synthetic, weaponW, "0")
	}
	if scb != nil && scb.ID != 0 {
		synthetic.SuperCatBallId = scb.ID
	}
	// 注：game.BuildArmorGirlInfo 内部由 accumAwakeAttrs(synthetic, &techArr) 累加 1..AwakeLevel 科技属性，
	// 此处不额外填 deps.Tech 以避免 L2 科技属性双重计入（与 armorgirl_info.go / combat_init.go 同口径）。
	deps := game.AttrDeps{
		Bonus:           bonus,
		SuperCatBall:    scb,
		ExclusiveWeapon: game.WeaponPanelBonus(tpl.AGid, weaponW),
	}
	info := game.BuildArmorGirlInfo(synthetic, deps)
	return info, suitBuffs, weaponW, scb, weaponID, levelID, levelUnlockID
}

// catBallEquipAGFromStrengthLocked 用猫球战姬模板（CatballproblemstrengthData）造一条完整 EquipAGInfo。
func (s *Store) catBallEquipAGFromStrengthLocked(uid int32, cb *model.PlayerCatBall, tpl *config.CatballStrengthConfig, ag *model.ArmorGirl, includePlayerBall bool, now int64) *pb.EquipAGInfo {
	if tpl == nil {
		return nil
	}
	savedEquip := catBallSavedEquipLocked(cb, tpl.ID)
	equipID := catBallResolveEquipID(tpl, savedEquip)
	if equipID == 0 {
		return nil
	}
	info, _, _, scb, weaponID, levelID, levelUnlockID := s.catBallBuildUnitLocked(uid, tpl, ag, equipID, includePlayerBall, now)
	if info == nil || info.GetTableId() == 0 {
		return nil
	}
	catBallID := int32(0)
	catBallLv := int32(0)
	if scb != nil && scb.TableID > 0 {
		catBallID = scb.TableID
		catBallLv = scb.Enhanced
	}
	return &pb.EquipAGInfo{
		EquipId:       proto.Int32(equipID),
		CatBallId:     proto.Int32(catBallID),
		CatBallLevel:  proto.Int32(catBallLv),
		LevelId:       proto.Int32(levelID),
		WeaponId:      proto.Int32(weaponID),
		LevelUnlockId: proto.Int32(levelUnlockID),
		StrengthId:    proto.Int32(tpl.ID),
		AgInfo:        info,
		EquipIdList:   catBallEquipPresetList(tpl),
	}
}

func catBallHasAGConflict(chosen []*config.CatballStrengthConfig, candAGID int32) bool {
	if candAGID <= 0 {
		return true
	}
	cfgMgr := config.GetConfigManager()
	var candMeta *config.CatballAGConfig
	for _, entry := range cfgMgr.CatballAGs() {
		if entry != nil && entry.AGid == candAGID {
			candMeta = entry
			break
		}
	}
	for _, existing := range chosen {
		if existing == nil {
			continue
		}
		if existing.AGid == candAGID {
			return true
		}
		if candMeta != nil {
			for _, banned := range candMeta.BanAG {
				if banned == existing.AGid {
					return true
				}
			}
		}
		for _, entry := range cfgMgr.CatballAGs() {
			if entry != nil && entry.AGid == existing.AGid {
				for _, banned := range entry.BanAG {
					if banned == candAGID {
						return true
					}
				}
				break
			}
		}
	}
	return false
}

// catBallStrengthMapByAGID 返回指定难度（CatballproblemData.strength -> CatballproblemstrengthData.type）
// 下 AG TableID -> 首条合法强度模板的索引。
func catBallStrengthMapByAGID(cfgMgr *config.ConfigManager, strength int32) map[int32]*config.CatballStrengthConfig {
	byAGID := map[int32]*config.CatballStrengthConfig{}
	if cfgMgr == nil {
		return byAGID
	}
	for _, tpl := range cfgMgr.CatballStrengthsByType(strength) {
		if tpl == nil || tpl.AGid <= 0 || catBallResolveEquipID(tpl, 0) == 0 {
			continue
		}
		if _, exists := byAGID[tpl.AGid]; !exists {
			byAGID[tpl.AGid] = tpl
		}
	}
	return byAGID
}

// catBallGenerateDailyEnemyLineups 按 (groupID, CST 05:00 dayKey) 与 CatballproblemagData.Weight
// 确定性无放回加权选出 3 支互不相同且各自内部无 banAg 冲突的 4 人敌方阵容（对应子关 1 / 2 / 3），
// 再按 problem.Strength 映射到对应难度的强度模板。
// 同一玩法组内第 1/2/3 难题在同日共享完全一致的 3 场敌方战姬名单（仅强度/装备/觉醒/Rank/专武按难度分档），
// 确保组级「难题预览」（CatBallProblemGroup.levelAgIdInfoList）、编队「难题预览」（Problem.levelAGBeans）
// 与 6013/6014 实际进战敌人 100% 一致，且每日 05:00 CST 轮换、同日稳定。
func catBallGenerateDailyEnemyLineups(cfgMgr *config.ConfigManager, problem *config.CatballProblemConfig, dayKey int32) [catballLevelCount][]*config.CatballStrengthConfig {
	var result [catballLevelCount][]*config.CatballStrengthConfig
	if cfgMgr == nil || problem == nil {
		return result
	}
	byAGID := catBallStrengthMapByAGID(cfgMgr, problem.Strength)
	if len(byAGID) == 0 {
		return result
	}

	// 按 AGid 升序构造基础池，保证 type=1/2/3 拥有完全相同的初始次序（与 strengthId 编号无关）。
	pool := make([]*config.CatballStrengthConfig, 0, len(byAGID))
	for _, tpl := range byAGID {
		pool = append(pool, tpl)
	}
	sort.Slice(pool, func(i, j int) bool {
		return pool[i].AGid < pool[j].AGid
	})

	weightByAG := map[int32]int64{}
	for _, entry := range cfgMgr.CatballAGs() {
		if entry != nil && entry.AGid > 0 && entry.Weight > 0 {
			weightByAG[entry.AGid] = int64(entry.Weight)
		}
	}

	groupID := catBallEnemyGroupID(problem)
	seed := int64(dayKey)*1000003 ^ int64(groupID)*0x9e3779b9 ^ 0x456e656d
	rnd := mathrand.New(mathrand.NewSource(seed))

	valid := make([]*config.CatballStrengthConfig, 0, len(pool))
	rem := append([]*config.CatballStrengthConfig(nil), pool...)
	for len(rem) > 0 {
		var totalW int64
		for _, tpl := range rem {
			w := weightByAG[tpl.AGid]
			if w <= 0 {
				w = 100
			}
			totalW += w
		}
		pickIdx := 0
		if totalW > 0 {
			roll := rnd.Int63n(totalW)
			var acc int64
			for i, tpl := range rem {
				w := weightByAG[tpl.AGid]
				if w <= 0 {
					w = 100
				}
				acc += w
				if roll < acc {
					pickIdx = i
					break
				}
			}
		}
		valid = append(valid, rem[pickIdx])
		rem = append(rem[:pickIdx], rem[pickIdx+1:]...)
	}

	usedAcrossSubs := map[int32]bool{}
	for sub := 0; sub < catballLevelCount; sub++ {
		team := make([]*config.CatballStrengthConfig, 0, 4)
		// 第一轮优先选前序子关尚未出场过的战姬，保证 3 场完全互异且无重合。
		for _, tpl := range valid {
			if len(team) >= 4 {
				break
			}
			if usedAcrossSubs[tpl.AGid] || catBallHasAGConflict(team, tpl.AGid) {
				continue
			}
			team = append(team, tpl)
			usedAcrossSubs[tpl.AGid] = true
		}
		// 极小测试池兜底：若不足 4 人，则按不同偏移补充但不破坏本队内部 banAg 互斥。
		if len(team) < 4 {
			start := (sub * 4) % len(valid)
			for offset := 0; offset < len(valid) && len(team) < 4; offset++ {
				tpl := valid[(start+offset)%len(valid)]
				if catBallHasAGConflict(team, tpl.AGid) {
					continue
				}
				team = append(team, tpl)
			}
		}
		result[sub] = team
	}
	return result
}

// catBallPickEnemyTemplatesForSubLevel 返回某难题第 subLevel(1..3) 子关的 4 名敌方模板：
// 优先读与当日 (groupID, dayKey) 绑定的组级敌方 AG 名单缓存并映射到 problem.Strength 强度模板；
// 未缓存或已跨日时按同一确定性算法生成，保证主界面「难题预览」、编队预览与 6013 实战 100% 同源。
func catBallPickEnemyTemplatesForSubLevel(cfgMgr *config.ConfigManager, cb *model.PlayerCatBall, problem *config.CatballProblemConfig, subLevel int32, now int64) []*config.CatballStrengthConfig {
	if problem == nil {
		return nil
	}
	if subLevel < 1 || subLevel > catballLevelCount {
		subLevel = 1
	}
	groupID := catBallEnemyGroupID(problem)
	dayKey := catBallDailyKeyCST(now)
	cacheKey := catBallDailyEnemyAGKey(groupID, subLevel)
	if cb != nil && cb.Levels != nil {
		if rec := cb.Levels[cacheKey]; rec != nil && rec.State == dayKey && len(rec.AGIDs) > 0 {
			byAGID := catBallStrengthMapByAGID(cfgMgr, problem.Strength)
			cached := make([]*config.CatballStrengthConfig, 0, len(rec.AGIDs))
			for _, agID := range rec.AGIDs {
				if tpl, ok := byAGID[agID]; ok && tpl != nil {
					cached = append(cached, tpl)
				}
			}
			if len(cached) == len(rec.AGIDs) {
				return cached
			}
		}
	}
	return catBallGenerateDailyEnemyLineups(cfgMgr, problem, dayKey)[subLevel-1]
}

// catBallEnemyBeansLocked 取目标难题指定子关（1..3）的敌方预览（levelAGBeans）。
//
// 真源：CatballproblemData.strength（1/2/3）对应 CatballproblemstrengthData.type，
// 选出该子关对应的 4 名互不 banAg 冲突的敌方预设战姬。
func (s *Store) catBallEnemyBeansLocked(cb *model.PlayerCatBall, problem *config.CatballProblemConfig, subLevel int32, now int64) []*pb.EquipAGInfo {
	cfgMgr := config.GetConfigManager()
	if problem == nil {
		return []*pb.EquipAGInfo{}
	}
	tpls := catBallPickEnemyTemplatesForSubLevel(cfgMgr, cb, problem, subLevel, now)
	out := make([]*pb.EquipAGInfo, 0, len(tpls))
	for _, tpl := range tpls {
		if bean := s.catBallEquipAGFromStrengthLocked(0, nil, tpl, nil, false, now); bean != nil {
			out = append(out, bean)
		}
	}
	return out
}

type catBallCandidateEntry struct {
	tpl   *config.CatballStrengthConfig
	owned *model.ArmorGirl
}

// catBallCandidatePoolLocked 构造当日玩家可用候选战姬列表（单一真源）：
// 供 BuildCatBallGroupPB.SelectAGIdInfoList、BuildCatBallProblem.PlayerSelectAgBaens 与 CatBallStart 校验共用。
//
// 口径：对齐 CatballproblemgroupData.partakeLimit1/2/3（6/3/3）与 CatballproblemagData_Xls：
//  1. 优先收入玩家自己持有的同名战姬（按战力降序），遵守 banAg 互斥；
//  2. 若高/中/低星稀有度档位不足 partakeLimit1/2/3，则按 CST 05:00 日切种子与 Weight 每日轮换补足未拥有试用战姬池。
func (s *Store) catBallCandidatePoolLocked(uid int32, group *config.CatballGroupConfig, problem *config.CatballProblemConfig, now int64) []catBallCandidateEntry {
	cfgMgr := config.GetConfigManager()
	if problem == nil {
		return nil
	}
	byTable := map[int32]*config.CatballStrengthConfig{}
	for _, tpl := range cfgMgr.CatballStrengthsByType(problem.Strength) {
		if tpl == nil {
			continue
		}
		if _, ok := byTable[tpl.AGid]; !ok {
			byTable[tpl.AGid] = tpl
		}
	}
	if len(byTable) == 0 {
		return nil
	}

	limit1, limit2, limit3 := int32(6), int32(3), int32(3)
	if group != nil {
		if group.PartakeLimit1 > 0 {
			limit1 = group.PartakeLimit1
		}
		if group.PartakeLimit2 > 0 {
			limit2 = group.PartakeLimit2
		}
		if group.PartakeLimit3 > 0 {
			limit3 = group.PartakeLimit3
		}
	}

	var ags []*model.ArmorGirl
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil {
			ags = append(ags, ag)
		}
	}
	sort.Slice(ags, func(i, j int) bool {
		if ags[i].CurPower != ags[j].CurPower {
			return ags[i].CurPower > ags[j].CurPower
		}
		return ags[i].GUID < ags[j].GUID
	})

	chosen := make([]*config.CatballStrengthConfig, 0, limit1+limit2+limit3)
	out := make([]catBallCandidateEntry, 0, limit1+limit2+limit3)
	var cnt1, cnt2, cnt3 int32
	addCount := func(bucket int) {
		switch bucket {
		case 1:
			cnt1++
		case 2:
			cnt2++
		default:
			cnt3++
		}
	}

	// 1. 先加玩家持有战姬（不截断，只要不与已选 banAg 冲突且装备合法）
	for _, ag := range ags {
		tpl, ok := byTable[ag.TableID]
		if !ok || catBallResolveEquipID(tpl, 0) == 0 || catBallHasAGConflict(chosen, tpl.AGid) {
			continue
		}
		chosen = append(chosen, tpl)
		out = append(out, catBallCandidateEntry{tpl: tpl, owned: ag})
		addCount(catBallRareBucket(cfgMgr, tpl.AGid))
	}

	// 2. 按 CST 05:00 日切种子与 CatballproblemagData.Weight 每日轮换补足未拥有试用战姬池至 partakeLimit1/2/3
	for _, entry := range catBallDailyWeightedAGOrder(cfgMgr.CatballAGs(), now) {
		if entry == nil {
			continue
		}
		if cnt1 >= limit1 && cnt2 >= limit2 && cnt3 >= limit3 {
			break
		}
		tpl, ok := byTable[entry.AGid]
		if !ok || catBallResolveEquipID(tpl, 0) == 0 || catBallHasAGConflict(chosen, tpl.AGid) {
			continue
		}
		bucket := catBallRareBucket(cfgMgr, tpl.AGid)
		if (bucket == 1 && cnt1 >= limit1) || (bucket == 2 && cnt2 >= limit2) || (bucket == 3 && cnt3 >= limit3) {
			continue
		}
		chosen = append(chosen, tpl)
		out = append(out, catBallCandidateEntry{tpl: tpl, owned: nil})
		addCount(bucket)
	}
	return out
}

// catBallPlayerBeansLocked 取玩家可选战姬（playerSelectAgBaens）。
func (s *Store) catBallPlayerBeansLocked(uid int32, cb *model.PlayerCatBall, group *config.CatballGroupConfig, problem *config.CatballProblemConfig, now int64) []*pb.EquipAGInfo {
	candidates := s.catBallCandidatePoolLocked(uid, group, problem, now)
	if len(candidates) == 0 {
		return []*pb.EquipAGInfo{}
	}
	out := make([]*pb.EquipAGInfo, 0, len(candidates))
	for _, c := range candidates {
		if bean := s.catBallEquipAGFromStrengthLocked(uid, cb, c.tpl, c.owned, c.owned != nil, now); bean != nil {
			out = append(out, bean)
		}
	}
	return out
}

// buildCatBallProblemLocked 在已持有 s.mu（RLock 或 Lock）时组装 Problem，避免 BuildCatBallGroupPB 递归重入锁。
func (s *Store) buildCatBallProblemLocked(uid int32, cb *model.PlayerCatBall, groupID, problemID int32, now int64) *pb.Problem {
	cfgMgr := config.GetConfigManager()
	if problemID == 0 && cb != nil {
		problemID = cb.CurProblemID
	}
	problem := cfgCatBallProblem(cfgMgr, problemID)
	if problem == nil {
		return nil
	}
	var lv *model.PlayerCatBallLevelAG
	if cb != nil && cb.Levels != nil {
		lv = cb.Levels[problemID]
	}
	curLevel := CatBallCurLevelID(lv)
	if groupID == 0 && cb != nil {
		groupID = cb.GroupID
	}
	if groupID == 0 {
		groupID = cfgMgr.CatballDefaultGroupID()
	}
	group, _ := cfgMgr.GetCatballGroup(groupID)
	return &pb.Problem{
		GroupId:             proto.Int32(groupID),
		ProblemId:           proto.Int32(problem.ID),
		CurLevelId:          proto.Int32(curLevel),
		LevelAGBeans:        s.catBallEnemyBeansLocked(cb, problem, curLevel, now),
		PlayerSelectAgBaens: s.catBallPlayerBeansLocked(uid, cb, group, problem, now),
	}
}

// BuildCatBallProblem 组装 GetCurProblem_S2C.problem（客户端编队面板的唯一数据源）。
func (s *Store) BuildCatBallProblem(uid int32, groupID, problemID int32) *pb.Problem {
	if uid > 0 {
		s.ensureSuperCatBallsMigrated(uid)
	}
	now := catBallNowFn().Unix()

	s.mu.RLock()
	defer s.mu.RUnlock()

	pve := s.playerPveStates[uid]
	var cb *model.PlayerCatBall
	if pve != nil {
		cb = pve.CatBall
	}
	return s.buildCatBallProblemLocked(uid, cb, groupID, problemID, now)
}

func (s *Store) BuildCatBallBattleSpecs(uid int32, sectionID int32) (playerSpecs, enemySpecs []*CatBallBattleUnitSpec, problemID int32) {
	if uid > 0 {
		s.ensureSuperCatBallsMigrated(uid)
	}
	cfgMgr := config.GetConfigManager()
	now := catBallNowFn().Unix()

	s.mu.RLock()
	defer s.mu.RUnlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.CatBall == nil {
		return nil, nil, 0
	}
	cb := pve.CatBall
	pid := sectionID
	if pid <= 0 {
		pid = cb.CurProblemID
	}
	problem := cfgCatBallProblem(cfgMgr, pid)
	if problem == nil {
		return nil, nil, 0
	}
	problemID = problem.ID
	ownedByTable := catBallOwnedAGMapLocked(s.playerArmorGirls[uid])

	subLevel := int32(0)
	if active := cb.Levels[catBallActiveSquadKey]; active != nil {
		if active.State >= 1 && active.State <= catballLevelCount {
			subLevel = active.State
		}
		if len(active.AGIDs) >= 3 {
			for i := 0; i+2 < len(active.AGIDs); i += 3 {
				pos := active.AGIDs[i]
				strengthID := active.AGIDs[i+1]
				equipID := active.AGIDs[i+2]
				tpl, ok := cfgMgr.GetCatballStrength(strengthID)
				if !ok || tpl == nil {
					continue
				}
				if pos <= 0 {
					pos = int32(len(playerSpecs) + 1)
				}
				owned := ownedByTable[tpl.AGid]
				info, suitBuffs, weaponW, scb, _, _, _ := s.catBallBuildUnitLocked(uid, tpl, owned, equipID, true, now)
				if info == nil {
					continue
				}
				playerSpecs = append(playerSpecs, &CatBallBattleUnitSpec{
					Position:   pos,
					StrengthID: strengthID,
					EquipID:    catBallResolveEquipID(tpl, equipID),
					AwakeLevel: info.GetAwakeLevel(),
					AgInfo:     info,
					SuitBuffs:  suitBuffs,
					Weapon:     weaponW,
					CatBall:    scb,
				})
			}
		}
	}
	if subLevel < 1 || subLevel > catballLevelCount {
		subLevel = CatBallCurLevelID(cb.Levels[problem.ID])
	}

	enemyTpls := catBallPickEnemyTemplatesForSubLevel(cfgMgr, cb, problem, subLevel, now)
	for idx, tpl := range enemyTpls {
		if tpl == nil {
			continue
		}
		info, suitBuffs, weaponW, scb, _, _, _ := s.catBallBuildUnitLocked(0, tpl, nil, 0, false, now)
		if info == nil {
			continue
		}
		enemySpecs = append(enemySpecs, &CatBallBattleUnitSpec{
			Position:   int32(idx + 1),
			StrengthID: tpl.ID,
			EquipID:    catBallResolveEquipID(tpl, 0),
			AwakeLevel: info.GetAwakeLevel(),
			AgInfo:     info,
			SuitBuffs:  suitBuffs,
			Weapon:     weaponW,
			CatBall:    scb,
		})
	}
	return playerSpecs, enemySpecs, problemID
}

// CatBallGetCurProblem 处理 320003：设定/返回当前关卡。
//
// 客户端 UICatBallProblemCtrl.lua:654-658 只在 errorCode==Success 时打开编队面板，
// 回包的 Problem 决定编队面板的全部参数（groupData.problemId/curLevelId/levelAGBeans…）。

// ---------------------------------------------------------------------------
// 320000 / 320001：猫球编队的单条战姬详情与装备保存
// ---------------------------------------------------------------------------

// CatBallStrengthArmorGirlInfoWithEquip 按猫球战姬模板 + 指定猫球装备方案造一份完整 ArmorGirlInfo。
func (s *Store) CatBallStrengthArmorGirlInfoWithEquip(uid int32, tpl *config.CatballStrengthConfig, equipID int32) *pb.ArmorGirlInfo {
	if tpl == nil {
		return nil
	}
	if uid > 0 {
		s.ensureSuperCatBallsMigrated(uid)
	}
	now := catBallNowFn().Unix()

	s.mu.RLock()
	defer s.mu.RUnlock()

	var owned *model.ArmorGirl
	if uid > 0 {
		owned = catBallOwnedAGMapLocked(s.playerArmorGirls[uid])[tpl.AGid]
	}
	if equipID == 0 && uid > 0 {
		if pve := s.playerPveStates[uid]; pve != nil && pve.CatBall != nil {
			equipID = catBallSavedEquipLocked(pve.CatBall, tpl.ID)
		}
	}
	info, _, _, _, _, _, _ := s.catBallBuildUnitLocked(uid, tpl, owned, equipID, uid > 0, now)
	return info
}
