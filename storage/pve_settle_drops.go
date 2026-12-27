package storage

// ============================================================================
// t2 主线掉落：2003 SettleAccounts 通关掉落生成（配表驱动真随机）。
//
// 客户端事实（见本任务《客户端逻辑完整精读核对单》）：
//   - Type3Fresh（UIBattleSettlementCtrl.lua:2122）只展示 S2C.rewards，
//     ItemshowData[defId] 必须存在；背包真正落地靠 10011 的 items/equips 推送。
//   - GetRandomByWeight（Utility.lua:15655）是权重算法的唯一口径，
//     服务端抽取逐字镜像它（见 config.RollRewardPool）。
//
// 服务端规则（全部来自配表，零硬编码）：
//   1. 首通固定：SectionData.firstRewardDisplay 扁平 id 列表，各按 1 个发放。
//   2. 首通池抽：SectionData.residentFirstRewairdId，每池 Roll 一次。
//   3. 通关池抽：SectionData.residentRewairdId，每池 Roll 一次（每次通关）。
//      Skip* 池归扫荡协议（2013）使用，2003 不抽。
//   4. 命中行 rewardId=0（空奖行，如 21007 池 91% 空）即本次无掉落。
//   5. 命中装备 id（EquiplistData 存在）-> 按 EquiplistData 现场 mint 新实例；
//      命中战姬 id（ArmorgirlData 存在）-> 暂跳过并记日志（2003 不处理招募）；
//      其余 -> 道具/货币（货币走 GrantRewardsLocked 账户，道具入背包）。
//   5b. 渲染门控：无 ItemshowData 行的 id 一律跳过（弹窗/背包都落不下，
//      如 10000006 战姬、10080010 经验球），见 grantDrop 内 renderable。
//   5c. 铸装源头守卫（t25）：mint 出的实例 suitId 必须命中 EquipsuitData_Xls。
//      客户端 Utility.FilterEquip（Common/Utility.lua:13095）直接取
//      EquipsuitData_Xls.GetExcelData(suitId).displayOrder，无 nil 守卫；
//      suitId 为空（序章件 41414142/41414143/41414144 的 suitId 是空列表）
//      或不存在的值时，一次点击就能让仓库面板永久卡死（详见
//      equip_suit_normalize.go 文件头）。宁可不掉落，不可铸出崩溃实例。
//   6. 主线旧关（rewardDisplay 有 20 个预览 id 但无任何 resident/Skip 池，如
//      1-1=16100101）按配表本就**没有**可抽的随机池：只发首通固定 + 星奖励。
//   7. 空奖补完（2026-11-04）：早期主线重复通关时首通固定已领、resident* 全空，
//      rewards 为空会让客户端 Type3Fresh 显示「获得 金币 +0 / ※未获得道具」。
//      因此：本次没有任何 1001 金币奖励时，补发 SectionData.exp×10 金币
//      （客户端 ishaveglod==0 时也用同一个 exp×10 显示，服务端补成真实发放）；
//      重复通关且没有任何非货币道具时，从 rewardDisplay（客户端“可能掉落”预览）
//      里筛 Itemshow.type==10 的材料随机补 1 个。首通不套用预览兜底，
//      保持 firstRewardDisplay/residentFirst 的配表口径；rewardDisplay 仍不参与
//      首通/常规掉落池抽取。
//
// 调用方必须已持 s.mu（写锁）。
// ============================================================================

import (
	"log"
	mathrand "math/rand"
	"time"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/game"
	"server/model"
	"server/pb"
)

// SettleGrantDetail 是本次结算实际入包的快照，供网关拼 10011 增量推送。
type SettleGrantDetail struct {
	Currency      []*pb.PlayerChangeReward
	Items         []*model.PlayerItem
	Equips        []*model.PlayerEquip
	ArmorGirls    []*pb.ArmorGirlInfo
	SuperCatBalls []*model.SuperCatBall
	Fashions      []int32
	HeadIcons     []int32
	HeadFrames    []int32
	NameCards     []int32
	CommanderBGs  []int32
	// NewSupports 本次新解锁的支援战姬（t3）：仅增量，网关据此拼 4034 推送。
	// 重复结算幂等时为空（客户端 AddNewSupportAG 纯追加无去重，禁止发全量）。
	NewSupports []*pb.SupportGirl
	// ConsumedCosts 记录本场实际扣除的非体力入场货币/道具（如门票 BOSS 门票、
	// 目标歼灭 1060 定向减能凭证），供 10011 终值查表与 MOH history.cost 回填。
	ConsumedCosts []*pb.Reward
	// PowerCost 记录本场胜利结算实际扣除的体力（1009），由 settleBattleLocked 权威产出，
	// 供 SettleBattleWithReceipt 与 SettleOnHookRound 复用同一实扣口径。
	PowerCost int32
}

// newDropRand 构造本次结算的掉落随机源（真随机；单测注入种子源做确定性断言）。
func newDropRand() *mathrand.Rand {
	return mathrand.New(mathrand.NewSource(time.Now().UnixNano()))
}

// settleDrops 是 buildSettleDropsLocked 的产出：S2C 回包条目 + 入包快照。
type settleDrops struct {
	// rewards 进 2003 S2C.rewards（客户端弹窗展示用）。
	rewards []*pb.Reward
	// itemIDs 需走 GrantRewardsLocked 入账的非装备奖励（货币/道具）。
	itemIDs []*pb.Reward
	// newEquips 本次 mint 的装备实例（直接挂存档；网关用它拼 10011 field 5）。
	newEquips []*model.PlayerEquip
	// newAGs 本次招募的战姬实例（直接挂存档；网关用它拼 10011 field 3）。
	newAGs []*pb.ArmorGirlInfo
	// newSupports 本次新解锁的支援战姬（直接挂 playerSupportGirls；
	// 网关用它拼 4034 SupportArmorGirlPush，禁止进 2003 rewards 当道具展示）。
	newSupports []*pb.SupportGirl
}

// grantSupportUnlocksLocked 按 SupportagData_Xls 发放本关解锁的支援战姬（t3）。
//
// 真源：unlockType==1（主线章节通关解锁）且 unlockParam==sectionID 且 open==1
// 的母表行。showAG 必须命中 ShowagData_Xls，否则客户端
// AGDataManager.InitSupportAGList/AddNewSupportAG 在 showAgXls 取空（无 nil 守卫）。
//
// 幂等：已入库（s.playerSupportGirls）或本批已授的不重复追加；仅返回本次新增，
// 调用方据此拼 4034 增量推送（客户端纯追加语义）。Favorability 新解锁恒 0。
//
// 调用方必须已持 s.mu（写锁）。
func (s *Store) grantSupportUnlocksLocked(uid, sectionID int32, cfg *config.ConfigManager) []*pb.SupportGirl {
	var out []*pb.SupportGirl
	owned := make(map[int32]bool)
	for _, sg := range s.playerSupportGirls[uid] {
		if sg != nil {
			owned[sg.ID] = true
		}
	}
	for _, st := range []int32{1, 2, 3} {
		for _, def := range cfg.SupportsByType(st) {
			if def == nil || def.UnlockType != 1 || def.UnlockParam != sectionID || def.Open != 1 {
				continue
			}
			if owned[def.ID] {
				continue
			}
			if !cfg.HasShowAG(def.ShowAG) {
				log.Printf("[SUPPORT] uid=%d section=%d id=%d showAG=%d 缺 ShowagData 行：客户端无法解析，已跳过", uid, sectionID, def.ID, def.ShowAG)
				continue
			}
			owned[def.ID] = true
			nowMS := time.Now().UnixNano() / int64(time.Millisecond)
			if s.playerSupportGirls == nil {
				s.playerSupportGirls = make(map[int32][]*model.SupportGirl)
			}
			s.playerSupportGirls[uid] = append(s.playerSupportGirls[uid], &model.SupportGirl{
				ID:           def.ID,
				ShowID:       def.ShowAG,
				Favorability: 0,
				GetTime:      nowMS,
			})
			out = append(out, &pb.SupportGirl{
				Id:           proto.Int32(def.ID),
				ShowId:       proto.Int32(def.ShowAG),
				Favorability: proto.Int32(0),
			})
			log.Printf("[SUPPORT] uid=%d section=%d 解锁支援战姬 id=%d showId=%d", uid, sectionID, def.ID, def.ShowAG)
		}
	}
	return out
}

// buildSettleDropsLocked 按配表生成本次通关掉落并完成装备与战姬实例入库。
//
// isFirstPass 为 true 时追加首通固定 + 首通池抽取。道具/货币的实际记账由调用方
// 经 GrantRewardsLocked 统一完成（以便 10011 增量一次拼出）；装备与战姬在这里直接
// 追加进 s.playerEquips 与 s.playerArmorGirls（调用方末尾 saveLocked 统一落盘）。
func (s *Store) buildSettleDropsLocked(uid, sectionID int32, isFirstPass bool, rnd *mathrand.Rand, options ...settleBattleOptions) settleDrops {
	multipleReward := int32(1)
	battleType := int32(0)
	if len(options) > 0 {
		if options[0].multipleReward > 1 {
			multipleReward = options[0].multipleReward
		}
		// 10110 双表同号（数据采集热熔 11 / 人马讨伐 10），掉落真源必须
		// 由玩法类型决定，不能靠 sectionID 查表顺序。
		battleType = options[0].battleType
	}
	out := s.buildSettleDropsRawLocked(uid, sectionID, isFirstPass, rnd, multipleReward, battleType)
	s.applyPrestigeBattleGoldBonusLocked(uid, out.rewards, out.itemIDs)
	return out
}

// applyPrestigeBattleGoldBonusLocked 对本次战斗掉落中的 1001 金币条目叠加 1016 声望加成（+1%..+10%）。
// rewards 与 itemIDs 常共享同一 *pb.Reward 指针，按指针去重确保不会重复乘算。
func (s *Store) applyPrestigeBattleGoldBonusLocked(uid int32, lists ...[]*pb.Reward) {
	if s == nil || uid <= 0 {
		return
	}
	goldBps := s.prestigeBuffBpsLocked(uid, config.PrestigeItemBattleGold)
	if goldBps <= 0 {
		return
	}
	seen := make(map[*pb.Reward]struct{}, 8)
	for _, list := range lists {
		for _, rw := range list {
			if rw == nil || rw.GetDefId() != pb.CoinGold || rw.GetCount() <= 0 {
				continue
			}
			if _, ok := seen[rw]; ok {
				continue
			}
			seen[rw] = struct{}{}
			rw.Count = proto.Int32(applyPrestigePercentBonus(rw.GetCount(), goldBps))
		}
	}
}

func (s *Store) buildSettleDropsRawLocked(uid, sectionID int32, isFirstPass bool, rnd *mathrand.Rand, multipleReward int32, battleType int32) settleDrops {
	out := settleDrops{}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return out
	}
	sec, ok := cfg.GetSection(sectionID)
	if !ok || sec == nil {
		// t43：2003 伪境关卡（CounterfeitcopiesData_Xls）在 SectionData 无行是预期内，
		// 按 ServerRewardID 走伪境独立分支；双表皆无即未知关，失败关闭。
		//
		// 20261129 同号隔离：10110 同时命中 MaterialData / CounterfeitcopiesData /
		// ActivitySpire 三张表。battleType 是上游锁内解析出的**唯一权威玩法**：
		//   - 3（数据采集）只走 MaterialData 热熔觉醒材料池；
		//   - 4（目标歼灭）只走 CounterfeitcopiesData 人马讨伐装备池；
		//   - 9（天刃塔/活动爬塔）跳过同号材料/讨伐表，落到下面 ActivitySpire 真源；
		//   - 0（旧调用点/单测）保持原来「先伪境后数据采集」的兜底序。
		// 费用、任务、推荐战力与进度已经按同一 battleType 消费，掉落不得再按
		// sectionID 查表顺序抢先命中同号讨伐池。
		switch battleType {
		case BattleTypeMaterial:
			if mat, mok := cfg.GetMaterialCopy(sectionID); mok && mat != nil {
				return s.buildMaterialSettleDropsLocked(uid, sectionID, mat, cfg, rnd)
			}
		case BattleTypeCounterfeit:
			if cf, cok := cfg.GetCounterfeitCopy(sectionID); cok && cf != nil {
				return s.buildCounterfeitSettleDropsLocked(uid, sectionID, cf, cfg, rnd)
			}
		case BattleTypeTimeMain:
			// 活动/天刃塔：不能先命中 CounterfeitcopiesData，交给下方活动分支。
		default:
			if cf, cok := cfg.GetCounterfeitCopy(sectionID); cok && cf != nil {
				return s.buildCounterfeitSettleDropsLocked(uid, sectionID, cf, cfg, rnd)
			}
			// t166：数据采集（10010..10046）不在 SectionData_Xls，走 MaterialData.ServerRewardID
			// 独立分支（逐池调用 RollRewardPool 发放觉醒芯片与金币）。
			if mat, mok := cfg.GetMaterialCopy(sectionID); mok && mat != nil {
				return s.buildMaterialSettleDropsLocked(uid, sectionID, mat, cfg, rnd)
			}
		}
		// t237：资源本（EventquestData_Xls，如 11000100「经验1」）同样不在 SectionData，
		// 掉落列是 serverRewardid。此前缺这一支，2003 通关只发星奖励、掉落全空。
		if eq, eok := cfg.GetEventQuest(sectionID); eok && eq != nil {
			return s.buildEventQuestSettleDropsLocked(uid, sectionID, eq, cfg, rnd, multipleReward)
		}
		// 压制暗区（DarkareaData_Xls 1..8）：首通全量发放 rewardId（含头像框 2009/2014..2016 与背景 9001/9002）。
		if da, dok := config.GetDarkAreaLua(sectionID); dok && da != nil {
			return s.buildDarkAreaSettleDropsLocked(uid, sectionID, da, cfg, rnd)
		}
		// 爬塔热熔裂缝（1001..1102）与三色塔（101001..103060）：按 SpireData_Xls 发放首通展示与通关池奖励。
		if sp, sok := config.GetSpireLua(sectionID); sok && sp != nil {
			return s.buildSpireSettleDropsLocked(uid, sectionID, sp, cfg, rnd)
		}
		// 区域探索迷宫（MazeData_Xls 16200101..16200203）：按 ServerRewardID 结算，原版为空则 fail-closed 零掉落。
		if maze, mok := cfg.GetMaze(sectionID); mok && maze != nil {
			return s.buildMazeSettleDropsLocked(uid, sectionID, maze, cfg, rnd)
		}
		if tb, tok := cfg.GetTicketBoss(sectionID); tok && tb != nil {
			return s.buildTicketBossSettleDropsLocked(uid, sectionID, isFirstPass, tb, cfg, rnd)
		}
		if u, uok := cfg.GetUnchainedSection(sectionID); uok && u != nil {
			return s.buildUnchainedSettleDropsLocked(uid, sectionID, isFirstPass, u, cfg, rnd)
		}
		if ab, aok := cfg.GetActivityBoss(sectionID); aok && ab != nil {
			return s.buildActivityBossSettleDropsLocked(uid, sectionID, isFirstPass, ab, cfg, rnd)
		}
		if asp, sok := cfg.GetActivitySpire(sectionID); sok && asp != nil {
			return s.buildActivitySpireSettleDropsLocked(uid, sectionID, isFirstPass, asp, cfg, rnd)
		}
		log.Printf("[DROP] uid=%d section=%d 无 SectionData 行：只发星奖励", uid, sectionID)
		return out
	}
	addReward := func(defID, count int32, isFirst bool) {
		if defID <= 0 || count <= 0 {
			return
		}
		typ := int32(2)
		if isFirst {
			typ = 1
		}
		rw := &pb.Reward{
			DefId: proto.Int32(defID),
			Count: proto.Int32(count),
			IsNew: proto.Bool(typ == 2),
			Type:  proto.Int32(typ),
		}
		out.rewards = append(out.rewards, rw)
		out.itemIDs = append(out.itemIDs, rw)
	}
	addEquip := func(tableID int32, isFirst bool) {
		e := s.mintDropEquipLocked(uid, cfg, tableID, rnd)
		if e == nil {
			return
		}
		out.newEquips = append(out.newEquips, e)
		typ := int32(2)
		if isFirst {
			typ = 1
		}
		out.rewards = append(out.rewards, &pb.Reward{
			DefId:   proto.Int32(tableID),
			Count:   proto.Int32(1),
			IsNew:   proto.Bool(true),
			Type:    proto.Int32(typ),
			Extral:  proto.Int32(e.ID),
			Sold:    proto.Bool(false),
			Quality: proto.Int32(e.Quality),
		})
	}
	addArmorGirl := func(agID int32, isFirst bool) {
		if _, ok := cfg.GetArmorGirl(agID); !ok {
			return
		}
		// t237：**不再按 TableID 去重**。战姬实例以 guid 为键，同一 TableID 允许多只
		// （与抽卡 gacha.go:585 完全一致）；旧去重把资源本的「经验猫球」压成 1 只。
		// owned 只决定回包 IsNew（"NEW" 角标）的展示位，不拦截铸造。
		owned := s.countArmorGirlByTableLocked(uid, agID)
		typ := int32(2)
		if isFirst {
			typ = 1
		}
		// 弹窗展示奖励：
		out.rewards = append(out.rewards, &pb.Reward{
			DefId: proto.Int32(agID),
			Count: proto.Int32(1),
			IsNew: proto.Bool(owned == 0),
			Type:  proto.Int32(typ),
		})
		info := s.mintArmorGirlLocked(uid, agID, sectionID, cfg)
		if info == nil {
			return
		}
		out.newAGs = append(out.newAGs, info)
	}
	// 掉落行分流：装备 -> mint 实例；战姬 -> mint 新战姬/去重；其它 -> 道具/货币。
	//
	// 客户端可渲染门控（HasItemShow）：Type3Fresh 对 rewards[] 里的每个 defId
	// 都读 ItemshowData_Xls[defId].type，无行即 Lua 索引 nil 报错；背包侧
	// SetItemFromPushData 同样要求 Itemlist + Itemshow 双存在才落地。
	// 因此无 Itemshow 行的 id（若缺少展示配置）必须跳过并记日志：发了只会让弹窗报错。
	// 校验表未加载（loaded=false）时同样跳过——缺配表宁可无掉落，不可发崩包。
	renderable := func(rewardID int32) bool {
		ok, loaded := cfg.HasItemShow(rewardID)
		if !loaded || !ok {
			log.Printf("[DROP] uid=%d section=%d id=%d 无 Itemshow 行（loaded=%v）：客户端无法渲染，已跳过", uid, sectionID, rewardID, loaded)
			return false
		}
		return true
	}
	grantDrop := func(rewardID, count int32, isFirst bool) {
		if rewardID <= 0 || count <= 0 {
			return
		}
		// t3：支援战姬 ID（SupportagData_Xls 主键，如 21000001）禁止当普通道具入包。
		// 旧行为会经 addReward 记成背包道具（ItemshowData 恰好有 21xxxxxx 行，
		// renderable 门控拦不住），致支援库存恒空。支援解锁只走下方的
		// grantSupportUnlocksLocked（独立库存 + 4034 推送），此处直接跳过。
		if _, ok := cfg.GetSupportAG(rewardID); ok {
			log.Printf("[DROP] uid=%d section=%d id=%d 是支援战姬：跳过道具路径（走支援解锁）", uid, sectionID, rewardID)
			return
		}
		if _, ok := cfg.GetEquip(rewardID); ok {
			if renderable(rewardID) {
				addEquip(rewardID, isFirst)
			}
			return
		}
		if _, ok := cfg.GetArmorGirl(rewardID); ok {
			if renderable(rewardID) {
				addArmorGirl(rewardID, isFirst)
			}
			return
		}
		if renderable(rewardID) {
			addReward(rewardID, count, isFirst)
		}
	}
	rollPool := func(poolID int32, isFirst bool) {
		if fixedRows, fixed := cfg.FixedRewardPoolRows(poolID); fixed {
			for _, row := range fixedRows {
				if row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
					continue
				}
				grantDrop(row.RewardID, row.RewardValue, isFirst)
			}
			return
		}
		row, ok := cfg.RollRewardPool(poolID, rnd)
		if !ok || row == nil {
			log.Printf("[DROP] uid=%d section=%d 掉落池 %d 无行/权重为零：跳过", uid, sectionID, poolID)
			return
		}
		if row.RewardID == 0 {
			return // 空奖行：本次无掉落（配表权重的一部分）。
		}
		grantDrop(row.RewardID, row.RewardValue, isFirst)
	}
	isActivitySec := sec.Chapter < 30000000
	_, activeEv := resolveActiveEventLocked(s.playerPveStates[uid], sectionID, cfg)
	if isFirstPass {
		if isActivitySec {
			// UILTChapterCtrl.lua:1738-1770: isResident==0 (active event) and isResident==1 (resident replay)
			// have mutually exclusive first-clear rewards; never grant both on the same clear.
			switch {
			case activeEv != nil && activeEv.IsResident == 1:
				for _, poolID := range sec.ResidentFirst {
					rollPool(poolID, true)
				}
			case activeEv != nil && activeEv.IsResident == 0:
				for _, id := range sec.FirstRewardDisplay {
					grantDrop(id, 1, true)
				}
			default:
				if len(sec.ResidentFirst) > 0 {
					for _, poolID := range sec.ResidentFirst {
						rollPool(poolID, true)
					}
				} else {
					for _, id := range sec.FirstRewardDisplay {
						grantDrop(id, 1, true)
					}
				}
			}
		} else {
			if firstPoolID := cfg.MainlineFirstClearPoolID(sectionID); firstPoolID > 0 {
				covered := make(map[int32]bool)
				if rows, fixed := cfg.FixedRewardPoolRows(firstPoolID); fixed {
					for _, row := range rows {
						if row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
							continue
						}
						covered[row.RewardID] = true
						grantDrop(row.RewardID, row.RewardValue, true)
					}
				}
				for _, id := range sec.FirstRewardDisplay {
					if id > 0 && !covered[id] {
						grantDrop(id, 1, true)
					}
				}
			} else {
				for _, id := range sec.FirstRewardDisplay {
					grantDrop(id, 1, true)
				}
			}
			for _, poolID := range sec.ResidentFirst {
				rollPool(poolID, true)
			}
		}
	}
	rolledConfiguredPools := false
	if isActivitySec {
		var regPools []int32
		if activeEv != nil && activeEv.IsResident == 0 {
			// Active limited-time / rerun event: SkipRewardid carries active ticket/coin pools
			// (120 non-resident stages incl. Neptune 16401940/16401941 + 328 dual-pool stages);
			// fall back to ResidentReward only for older events where SkipRewardid is empty.
			if len(sec.SkipRewardID) > 0 {
				regPools = sec.SkipRewardID
			} else if len(sec.ResidentReward) > 0 {
				regPools = sec.ResidentReward
			}
		} else {
			// Resident replay (isResident==1) or sessionless call: prefer ResidentReward,
			// fall back to SkipRewardID when ResidentReward is empty (non-resident stages & 16401811).
			if len(sec.ResidentReward) > 0 {
				regPools = sec.ResidentReward
			} else if len(sec.SkipRewardID) > 0 {
				regPools = sec.SkipRewardID
			}
		}
		if len(regPools) > 0 {
			rolledConfiguredPools = true
			for _, poolID := range regPools {
				rollPool(poolID, false)
			}
		}
	} else if len(sec.ResidentReward) > 0 {
		rolledConfiguredPools = true
		for _, poolID := range sec.ResidentReward {
			rollPool(poolID, false)
		}
	} else if regPools := cfg.MainlineRegularPoolIDs(sectionID); len(regPools) > 0 {
		for _, poolID := range regPools {
			rollPool(poolID, false)
		}
	}
	// 空奖补完：早期主线（无显式 residentRewairdId/SkipRewardid 配置池）重复通关无掉落时补完；
	// 已抽取显式配置常规池的关卡（如全部含 1001 金币池的活动关）绝不触发 exp*10 或预览材料兜底。
	hasGold := false
	hasNonCurrencyItem := false
	for _, rw := range out.rewards {
		if rw == nil {
			continue
		}
		if rw.GetDefId() == pb.CoinGold && rw.GetType() != 1 && rw.GetType() != 3 {
			hasGold = true
			continue
		}
		if !isCurrencyItem(rw.GetDefId()) {
			hasNonCurrencyItem = true
		}
	}
	clearGold := int32(0)
	if !rolledConfiguredPools && !hasGold && sec.SectionType == 1 && sec.Exp > 0 {
		clearGold = sec.Exp * 10
		if clearGold > 2_000_000 {
			clearGold = 2_000_000
		}
		// Type=2 是客户端 Type3Fresh 的「金币文本」分支：Itemshow[1001].type==1 时，
		// reward.type 为 2 才累加进 GlodFont；1/3 会被当成道具格里的金币图标。
		rw := &pb.Reward{
			DefId: proto.Int32(pb.CoinGold),
			Count: proto.Int32(clearGold),
			IsNew: proto.Bool(false),
			Type:  proto.Int32(2),
		}
		out.rewards = append(out.rewards, rw)
		out.itemIDs = append(out.itemIDs, rw)
	}
	fallbackItem := int32(0)
	if !rolledConfiguredPools && !isFirstPass && !hasNonCurrencyItem && sec.SectionType == 1 {
		if fallbackItem = pickRewardDisplayMaterial(cfg, sec, rnd); fallbackItem > 0 {
			grantDrop(fallbackItem, 1, false)
		}
	}
	s.appendActivityEventCoinDropLocked(uid, sectionID, sec.EventCoin, cfg, rnd, &out)
	log.Printf("[DROP] uid=%d section=%d first=%v rewards=%d clearGold=%d fallbackItem=%d",
		uid, sectionID, isFirstPass, len(out.rewards), clearGold, fallbackItem)
	// t3：支援解锁每次胜利结算都幂等授予（调用方仅在胜利时进本函数；重复结算去重，
	// 覆盖首通前已通关的老档）。增量只进 newSupports（4034 推送用），
	// 绝不进 rewards 当道具展示。
	out.newSupports = s.grantSupportUnlocksLocked(uid, sectionID, cfg)
	return out
}

// resolveActiveEventLocked resolves the active TimeeventData row for sectionID
// from ActiveSession.Type1 first, then falls back to an active MOHSession.Type1
// (covering MOH Round 2+ where ActiveSession was freshly re-minted).
func resolveActiveEventLocked(pve *model.PlayerPveState, sectionID int32, cfg *config.ConfigManager) (int32, *config.ActivityEventConfig) {
	if pve == nil || cfg == nil {
		return 0, nil
	}
	var eventID int32
	if pve.ActiveSession != nil && pve.ActiveSession.SectionID == sectionID && pve.ActiveSession.Type1 > 0 {
		eventID = pve.ActiveSession.Type1
	}
	if eventID == 0 && pve.MOHSession != nil &&
		pve.MOHSession.SealedAt == 0 && !pve.MOHSession.LegacyPendingStop &&
		pve.MOHSession.Type1 > 0 &&
		(pve.MOHSession.SectionID == 0 || pve.MOHSession.SectionID == sectionID) {
		eventID = pve.MOHSession.Type1
	}
	if eventID <= 0 {
		return 0, nil
	}
	ev, ok := cfg.GetActivityEvent(eventID)
	if !ok || ev == nil {
		return eventID, nil
	}
	return eventID, ev
}

func (s *Store) appendActivityEventCoinDropLocked(uid, sectionID, eventCoin int32, cfg *config.ConfigManager, rnd *mathrand.Rand, out *settleDrops) {
	if s == nil || cfg == nil || out == nil || eventCoin <= 0 {
		return
	}
	_, ev := resolveActiveEventLocked(s.playerPveStates[uid], sectionID, cfg)
	if ev == nil || ev.IsResident == 1 || ev.CoinID <= 0 {
		return
	}
	s.appendNonSectionDrop(uid, sectionID, cfg, rnd, out, ev.CoinID, eventCoin, false)
}

func (s *Store) rollPoolIntoDropsLocked(uid, sectionID int32, cfg *config.ConfigManager, rnd *mathrand.Rand, out *settleDrops, poolID int32, isFirst bool) {
	if poolID <= 0 || cfg == nil || out == nil {
		return
	}
	if fixedRows, fixed := cfg.FixedRewardPoolRows(poolID); fixed {
		for _, row := range fixedRows {
			if row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
				continue
			}
			s.appendNonSectionDrop(uid, sectionID, cfg, rnd, out, row.RewardID, row.RewardValue, isFirst)
		}
		return
	}
	row, ok := cfg.RollRewardPool(poolID, rnd)
	if !ok || row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
		return
	}
	s.appendNonSectionDrop(uid, sectionID, cfg, rnd, out, row.RewardID, row.RewardValue, isFirst)
}

func (s *Store) buildTicketBossSettleDropsLocked(uid, sectionID int32, isFirstPass bool, tb *config.TicketBossConfig, cfg *config.ConfigManager, rnd *mathrand.Rand) settleDrops {
	out := settleDrops{}
	if tb == nil || cfg == nil {
		return out
	}
	if isFirstPass {
		for _, id := range tb.FirstRewardDisplay {
			s.appendNonSectionDrop(uid, sectionID, cfg, rnd, &out, id, 1, true)
		}
	}
	// TimeeventticketbossbattleData.rewardId holds display item IDs (not RewardpoolData IDs);
	// only roll authoritative ServerRewardID pools.
	for _, poolID := range tb.ServerRewardID {
		s.rollPoolIntoDropsLocked(uid, sectionID, cfg, rnd, &out, poolID, false)
	}
	s.appendActivityEventCoinDropLocked(uid, sectionID, tb.EventCoin, cfg, rnd, &out)
	return out
}

func (s *Store) buildUnchainedSettleDropsLocked(uid, sectionID int32, isFirstPass bool, u *config.UnchainedSectionConfig, cfg *config.ConfigManager, rnd *mathrand.Rand) settleDrops {
	out := settleDrops{}
	if u == nil || cfg == nil {
		return out
	}
	if isFirstPass {
		if len(u.FirstRewardID) > 0 {
			for _, poolID := range u.FirstRewardID {
				s.rollPoolIntoDropsLocked(uid, sectionID, cfg, rnd, &out, poolID, true)
			}
		} else {
			for _, id := range u.FirstRewardDisplay {
				s.appendNonSectionDrop(uid, sectionID, cfg, rnd, &out, id, 1, true)
			}
		}
	}
	for _, poolID := range u.RewardID {
		s.rollPoolIntoDropsLocked(uid, sectionID, cfg, rnd, &out, poolID, false)
	}
	s.appendActivityEventCoinDropLocked(uid, sectionID, u.EventCoin, cfg, rnd, &out)
	return out
}

func (s *Store) buildActivityBossSettleDropsLocked(uid, sectionID int32, isFirstPass bool, b *config.ActivityBossConfig, cfg *config.ConfigManager, rnd *mathrand.Rand) settleDrops {
	out := settleDrops{}
	if b == nil || cfg == nil {
		return out
	}
	if isFirstPass {
		for _, id := range b.FirstRewardDisplay {
			s.appendNonSectionDrop(uid, sectionID, cfg, rnd, &out, id, 1, true)
		}
	}
	// TimeeventbossbattleData.rewardId holds display item IDs (not RewardpoolData IDs);
	// only roll authoritative ServerRewardID pools.
	for _, poolID := range b.ServerRewardID {
		s.rollPoolIntoDropsLocked(uid, sectionID, cfg, rnd, &out, poolID, false)
	}
	s.appendActivityEventCoinDropLocked(uid, sectionID, b.EventCoin, cfg, rnd, &out)
	return out
}

func (s *Store) buildActivitySpireSettleDropsLocked(uid, sectionID int32, isFirstPass bool, sp *config.ActivitySpireConfig, cfg *config.ConfigManager, rnd *mathrand.Rand) settleDrops {
	out := settleDrops{}
	if sp == nil || cfg == nil {
		return out
	}
	if isFirstPass {
		for _, id := range sp.FirstRewardID {
			if fixedRows, fixed := cfg.FixedRewardPoolRows(id); fixed {
				for _, row := range fixedRows {
					if row != nil && row.RewardID > 0 && row.RewardValue > 0 {
						s.appendNonSectionDrop(uid, sectionID, cfg, rnd, &out, row.RewardID, row.RewardValue, true)
					}
				}
			} else if row, ok := cfg.RollRewardPool(id, rnd); ok && row != nil && row.RewardID > 0 && row.RewardValue > 0 {
				s.appendNonSectionDrop(uid, sectionID, cfg, rnd, &out, row.RewardID, row.RewardValue, true)
			} else {
				s.appendNonSectionDrop(uid, sectionID, cfg, rnd, &out, id, 1, true)
			}
		}
	}
	if len(sp.ServerRewardID) > 0 {
		for _, poolID := range sp.ServerRewardID {
			s.rollPoolIntoDropsLocked(uid, sectionID, cfg, rnd, &out, poolID, false)
		}
	} else {
		for _, rw := range sp.RewardDisplay {
			if rw.ItemID > 0 && rw.Num > 0 {
				s.appendNonSectionDrop(uid, sectionID, cfg, rnd, &out, rw.ItemID, rw.Num, false)
			}
		}
	}
	s.appendActivityEventCoinDropLocked(uid, sectionID, sp.EventCoin, cfg, rnd, &out)
	return out
}

// pickRewardDisplayMaterial 从 SectionData.rewardDisplay（客户端「可能掉落」预览）
// 里挑一个 Itemshow.type==10 的可渲染材料，用于重复通关无掉落时的兜底展示。
//
// 只做「预览里本来就可能出现」的 id，绝不编造；返回 0 表示该关没有可用材料。
// 装备/战姬/支援即使恰好也有 Itemshow 行也排除——它们分别走 mint 实例与 4034 解锁，
// 不能当普通道具塞进 rewards。
func pickRewardDisplayMaterial(cfg *config.ConfigManager, sec *config.SectionConfig, rnd *mathrand.Rand) int32 {
	if cfg == nil || sec == nil || len(sec.RewardDisplay) == 0 {
		return 0
	}
	candidates := make([]int32, 0, len(sec.RewardDisplay))
	for _, id := range sec.RewardDisplay {
		if id <= 0 {
			continue
		}
		show, ok := cfg.GetItemShow(id)
		if !ok || show == nil || show.Type != 10 {
			continue
		}
		if _, isEquip := cfg.GetEquip(id); isEquip {
			continue
		}
		if _, isAG := cfg.GetArmorGirl(id); isAG {
			continue
		}
		if _, isSupport := cfg.GetSupportAG(id); isSupport {
			continue
		}
		candidates = append(candidates, id)
	}
	if len(candidates) == 0 {
		return 0
	}
	if rnd == nil {
		return candidates[0]
	}
	return candidates[rnd.Intn(len(candidates))]
}

// buildCounterfeitSettleDropsLocked 按 CounterfeitcopiesData.ServerRewardID 生成
// 2003 伪境普通通关掉落（t43）：GetSection 未命中时的独立分支。
//
// 口径与 2013 SkipReward 单轮完全同源（D1 裁决，见 SkipReward 注释）：逐池
// RollRewardPoolNormal（目标歼灭 B 方案正态，见 config/rewardpool_normal.go），
// rewardId / SkipRewardid 列零消费；装备经 mintDropEquipLocked
// 真实铸造并以 counterfeitEquipReward（Type=11 + extral=实例 id）回填，只进
// rewards，绝不进 itemIDs（实例不是模板道具，GrantRewardsLocked 不得重复记账）；
// 支援战姬跳过（走 4034 解锁）；其余须过 renderable 门控才进 itemIDs。
// 伪境无首通列，isFirstPass 不适用，一律按非首通走。
// Caller must hold s.mu (write)。
func (s *Store) buildCounterfeitSettleDropsLocked(uid, sectionID int32, cf *config.CounterfeitCopyConfig, cfg *config.ConfigManager, rnd *mathrand.Rand) settleDrops {
	out := settleDrops{}
	renderable := func(rewardID int32) bool {
		ok, loaded := cfg.HasItemShow(rewardID)
		if !loaded || !ok {
			log.Printf("[DROP] uid=%d section=%d id=%d 无 Itemshow 行（loaded=%v）：客户端无法渲染，已跳过", uid, sectionID, rewardID, loaded)
			return false
		}
		return true
	}
	for _, poolID := range cf.ServerRewardID {
		if poolID <= 0 {
			continue
		}
		row, ok := cfg.RollRewardPoolNormal(poolID, rnd)
		if !ok || row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
			log.Printf("[DROP] uid=%d section=%d 伪境池 %d 无行：跳过", uid, sectionID, poolID)
			continue
		}
		if _, isEquip := cfg.GetEquip(row.RewardID); isEquip {
			if !renderable(row.RewardID) {
				continue
			}
			e := s.mintDropEquipLocked(uid, cfg, row.RewardID, rnd)
			if e == nil {
				continue
			}
			out.newEquips = append(out.newEquips, e)
			out.rewards = append(out.rewards, counterfeitEquipReward(row.RewardID, e))
			continue
		}
		if _, isSupport := cfg.GetSupportAG(row.RewardID); isSupport {
			log.Printf("[DROP] uid=%d section=%d id=%d 是支援战姬：跳过道具路径（走支援解锁）", uid, sectionID, row.RewardID)
			continue
		}
		if !renderable(row.RewardID) {
			continue
		}
		rwType := rewardTypeOf(row.RewardID)
		if row.RewardID == pb.CoinGold {
			rwType = 2
		}
		rw := &pb.Reward{
			DefId: proto.Int32(row.RewardID),
			Count: proto.Int32(row.RewardValue),
			Type:  proto.Int32(rwType),
		}
		out.rewards = append(out.rewards, rw)
		out.itemIDs = append(out.itemIDs, rw)
	}
	out.newSupports = s.grantSupportUnlocksLocked(uid, sectionID, cfg)
	return out
}

// appendNonSectionDrop 将暗区/爬塔等非 SectionData 关的一条掉落并入 settleDrops，
// 共享装备铸造、战姬铸造、支援跳过与 ItemshowData 可渲染门控，避免多份分支漂移。
func (s *Store) appendNonSectionDrop(uid, sectionID int32, cfg *config.ConfigManager, rnd *mathrand.Rand, out *settleDrops, rewardID, count int32, isFirst bool) {
	if out == nil || rewardID <= 0 || count <= 0 || cfg == nil {
		return
	}
	if _, isSup := cfg.GetSupportAG(rewardID); isSup {
		return
	}
	okShow, loaded := cfg.HasItemShow(rewardID)
	if !loaded || !okShow {
		log.Printf("[DROP] uid=%d section=%d id=%d 无 Itemshow 行（loaded=%v）：已跳过", uid, sectionID, rewardID, loaded)
		return
	}
	if _, isEquip := cfg.GetEquip(rewardID); isEquip {
		for i := int32(0); i < count; i++ {
			e := s.mintDropEquipLocked(uid, cfg, rewardID, rnd)
			if e == nil {
				continue
			}
			out.newEquips = append(out.newEquips, e)
			out.rewards = append(out.rewards, counterfeitEquipReward(rewardID, e))
		}
		return
	}
	if _, isAG := cfg.GetArmorGirl(rewardID); isAG {
		owned := s.countArmorGirlByTableLocked(uid, rewardID)
		for i := int32(0); i < count; i++ {
			info := s.mintArmorGirlLocked(uid, rewardID, sectionID, cfg)
			if info == nil {
				continue
			}
			out.newAGs = append(out.newAGs, info)
			typ := int32(2)
			if isFirst {
				typ = 1
			}
			out.rewards = append(out.rewards, &pb.Reward{
				DefId: proto.Int32(rewardID),
				Count: proto.Int32(1),
				IsNew: proto.Bool(owned == 0 && i == 0),
				Type:  proto.Int32(typ),
			})
		}
		return
	}
	rwType := rewardTypeOf(rewardID)
	if isFirst {
		rwType = 1
	} else if rewardID == pb.CoinGold {
		rwType = 2
	}
	rw := &pb.Reward{
		DefId: proto.Int32(rewardID),
		Count: proto.Int32(count),
		Type:  proto.Int32(rwType),
	}
	out.rewards = append(out.rewards, rw)
	out.itemIDs = append(out.itemIDs, rw)
}

func (s *Store) isDarkAreaClearedLocked(uid, groupID, floorID int32) bool {
	pve := s.playerPveStates[uid]
	if pve == nil || pve.DarkAreas == nil {
		return false
	}
	checkGroup := func(da *model.PlayerDarkArea) bool {
		if da == nil {
			return false
		}
		for _, id := range da.ClearFloors {
			if id == floorID {
				return true
			}
		}
		return false
	}
	if groupID > 0 {
		return checkGroup(pve.DarkAreas[groupID])
	}
	for _, da := range pve.DarkAreas {
		if checkGroup(da) {
			return true
		}
	}
	return false
}

// buildDarkAreaSettleDropsLocked 按 DarkareaData_Xls.rewardId 发放压制暗区首通奖励
// （含 2009/2014..2016 头像框与 9001/9002 背景），重复通关不重复发放。
// Caller must hold s.mu (write) and run before recordDarkAreaClearLocked.
func (s *Store) buildDarkAreaSettleDropsLocked(uid, sectionID int32, da *config.DarkAreaLuaEntry, cfg *config.ConfigManager, rnd *mathrand.Rand) settleDrops {
	out := settleDrops{}
	if da == nil || s.isDarkAreaClearedLocked(uid, da.Group, sectionID) {
		return out
	}
	for _, rw := range da.Rewards {
		s.appendNonSectionDrop(uid, sectionID, cfg, rnd, &out, rw.ItemID, rw.RewardNum, true)
	}
	return out
}

// buildSpireSettleDropsLocked 按 SpireData_Xls 发放热熔裂缝（1001..1102）与
// 三色塔（101001..103060）的 2003 胜利掉落。
//   - 三色塔首通额外发放 FirstRewardDisplay（如 60000201×5），非首通不重复发；
//   - 热熔裂缝首清当日记入 RewardedFloors，避免返回 UITowerCtrl 时 2011 同日重复领奖。
func (s *Store) buildSpireSettleDropsLocked(uid, sectionID int32, sp *config.SpireLuaEntry, cfg *config.ConfigManager, rnd *mathrand.Rand) settleDrops {
	out := settleDrops{}
	if sp == nil || cfg == nil {
		return out
	}
	grp, _ := cfg.GetSpireGroup(sp.Group)
	pve := s.playerPveStates[uid]
	isThreeColor := grp != nil && grp.SpireType == config.SpireTypeThreeColor
	if isThreeColor {
		wasCleared := false
		if pve != nil && pve.ThreeColorTowers != nil {
			if tw := pve.ThreeColorTowers[grp.ID]; tw != nil {
				for _, id := range tw.ClearFloors {
					if id == sectionID {
						wasCleared = true
						break
					}
				}
			}
		}
		if !wasCleared {
			for _, rw := range sp.FirstRewardDisplay {
				s.appendNonSectionDrop(uid, sectionID, cfg, rnd, &out, rw.ItemID, rw.RewardNum, true)
			}
		}
		for _, rw := range sp.RewardID {
			if rw.RewardNum > 0 {
				s.appendNonSectionDrop(uid, sectionID, cfg, rnd, &out, rw.ItemID, rw.RewardNum, false)
			}
		}
		for _, poolID := range sp.ServerRewardID {
			s.rollPoolIntoDropsLocked(uid, sectionID, cfg, rnd, &out, poolID, false)
		}
		return out
	}

	// 热熔裂缝：当日已领过该层则不再重复发放；首通/当日未领则发放并标记 RewardedFloors。
	alreadyRewarded := false
	if pve != nil && pve.Spire != nil {
		for _, id := range pve.Spire.RewardedFloors {
			if id == sectionID {
				alreadyRewarded = true
				break
			}
		}
	}
	if alreadyRewarded {
		return out
	}
	for _, poolID := range sp.ServerRewardID {
		s.rollPoolIntoDropsLocked(uid, sectionID, cfg, rnd, &out, poolID, false)
	}
	for _, rw := range sp.RewardID {
		if rw.RewardNum > 0 {
			s.appendNonSectionDrop(uid, sectionID, cfg, rnd, &out, rw.ItemID, rw.RewardNum, false)
		}
	}
	if pve != nil {
		now := time.Now().Unix()
		if pve.Spire == nil {
			pve.Spire = &model.PlayerSpire{
				ClearFloors:    []int32{},
				RewardedFloors: []int32{},
				DailyResetTime: now,
				Time:           nextDailyResetUnix(now),
			}
		}
		pve.Spire.RewardedFloors = appendUniqueInt32(pve.Spire.RewardedFloors, sectionID)
	}
	return out
}

// buildMaterialSettleDropsLocked 按 MaterialData.ServerRewardID 生成 2003 数据采集普通通关掉落（t166）。
//
// 口径与 buildCounterfeitSettleDropsLocked 完全同构：逐池 RollRewardPool，
// rewardId 预览列零消费；装备走 mintDropEquipLocked，其余经 HasItemShow 门控后
// 进入 rewards 与 itemIDs。
// Caller must hold s.mu (write)。
func (s *Store) buildMaterialSettleDropsLocked(uid, sectionID int32, mat *config.MaterialCopyConfig, cfg *config.ConfigManager, rnd *mathrand.Rand) settleDrops {
	out := settleDrops{}
	renderable := func(rewardID int32) bool {
		ok, loaded := cfg.HasItemShow(rewardID)
		if !loaded || !ok {
			log.Printf("[DROP] uid=%d section=%d id=%d 无 Itemshow 行（loaded=%v）：客户端无法渲染，已跳过", uid, sectionID, rewardID, loaded)
			return false
		}
		return true
	}
	grantMatRow := func(row *config.RewardPoolConfig) {
		if row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
			return
		}
		if _, isEquip := cfg.GetEquip(row.RewardID); isEquip {
			if !renderable(row.RewardID) {
				return
			}
			e := s.mintDropEquipLocked(uid, cfg, row.RewardID, rnd)
			if e == nil {
				return
			}
			out.newEquips = append(out.newEquips, e)
			out.rewards = append(out.rewards, counterfeitEquipReward(row.RewardID, e))
			return
		}
		if _, isSupport := cfg.GetSupportAG(row.RewardID); isSupport {
			log.Printf("[DROP] uid=%d section=%d id=%d 是支援战姬：跳过道具路径（走支援解锁）", uid, sectionID, row.RewardID)
			return
		}
		if !renderable(row.RewardID) {
			return
		}
		rwType := rewardTypeOf(row.RewardID)
		if row.RewardID == pb.CoinGold {
			rwType = 2
		}
		rw := &pb.Reward{
			DefId: proto.Int32(row.RewardID),
			Count: proto.Int32(row.RewardValue),
			Type:  proto.Int32(rwType),
		}
		out.rewards = append(out.rewards, rw)
		out.itemIDs = append(out.itemIDs, rw)
	}
	for _, poolID := range mat.ServerRewardID {
		if poolID <= 0 {
			continue
		}
		if fixedRows, fixed := cfg.FixedRewardPoolRows(poolID); fixed {
			for _, row := range fixedRows {
				grantMatRow(row)
			}
			continue
		}
		row, ok := cfg.RollRewardPool(poolID, rnd)
		if !ok || row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
			log.Printf("[DROP] uid=%d section=%d 数据采集池 %d 无行/权重为零：跳过", uid, sectionID, poolID)
			continue
		}
		grantMatRow(row)
	}
	return out
}

// EquipMintSpec 指定单次铸造装备时的可选权威覆盖（用于动员令商店 goldNumberMin 保底、
// 随机商店 63004001 货架槽位兑现等场景）。零值表示走默认掉落/预设规则。
type EquipMintSpec struct {
	SuitID            int32 // >0 时强制指定套装（须命中 EquiplistData.SuitID 且存在于 EquipsuitData）
	ExactSubAttrCount int   // >0 时按精确条数生成随机副词条
	MinGoldCount      int   // >0 时保底生成至少 MinGoldCount 条 5 档金词条
	ForceRandom       bool  // true 时忽略 ItemshowEquipAttr 预设副词条，强制走随机抽取
}

// mintDropEquipLocked 按 EquiplistData_Xls 现场铸造一件掉落/商店装备并挂入玩家背包。
// 默认走 mintDropEquipWithSpecLocked 的零值规格（有预设 description_ex2 则按原版
// 精确落盘，否则按星级隔离池随机抽取）。
// Caller must hold s.mu (write)。
func (s *Store) mintDropEquipLocked(uid int32, cfg *config.ConfigManager, tableID int32, rnd *mathrand.Rand) *model.PlayerEquip {
	return s.mintDropEquipWithSpecLocked(uid, cfg, tableID, EquipMintSpec{}, rnd)
}

// mintDropEquipWithSpecLocked 按 EquiplistData_Xls 与可选 EquipMintSpec 权威铸造装备实例：
//   - SuitID：spec.SuitID > 0 且命中配表时直接使用，否则在 EquiplistData.SuitID 均匀抽取；
//   - 主属性：InitEquipMainAttrsOnInsertWithRand 统一收口；
//   - 副词条：
//     1. 若 spec 显式要求 ExactSubAttrCount / MinGoldCount / ForceRandom，按 RollInitialSubAttrsWithSpec
//     在装备星级标准池内抽取（排除主属性同枚举）；
//     2. 否则若 ItemshowEquipAttr_Xls 存在非空预设 SubAttrs（竞技场/活动/首通固定词条装备），
//     精确落盘预设的 PropEnum/Intensify/Value，PropID 映射到本星级标准行，全部 Lock=true；
//     3. 否则按 RollInitialSubAttrsForEquipWithRand 在本星级标准池随机生成；
//   - Quality：统一由 game.EquipQualityForSubAttrCount(len(ExtraAttrs)) 算出（0白..4金）。
//
// Caller must hold s.mu (write)。
func (s *Store) mintDropEquipWithSpecLocked(uid int32, cfg *config.ConfigManager, tableID int32, spec EquipMintSpec, rnd *mathrand.Rand) *model.PlayerEquip {
	def, ok := cfg.GetEquip(tableID)
	if !ok || def == nil {
		return nil
	}
	var maxID int32 = 70000000
	for _, e := range s.playerEquips[uid] {
		if e != nil && e.ID > maxID {
			maxID = e.ID
		}
	}
	// 系列抽取：若 spec.SuitID 指定且属于模板合法集合，直接采用；否则在 suitId 列表内等概率选择。
	var suitID int32
	if spec.SuitID > 0 {
		for _, cand := range def.SuitID {
			if cand == spec.SuitID {
				suitID = spec.SuitID
				break
			}
		}
	}
	if suitID == 0 {
		switch len(def.SuitID) {
		case 0:
		case 1:
			suitID = def.SuitID[0]
		default:
			if rnd != nil {
				suitID = def.SuitID[rnd.Intn(len(def.SuitID))]
			} else {
				suitID = def.SuitID[mathrand.Intn(len(def.SuitID))]
			}
		}
	}
	// t25 源头守卫：suitId 必须命中 EquipsuitData_Xls，否则铸出来的实例会让
	// 客户端 Utility.FilterEquip 在 EquipsuitData_Xls.GetExcelData(nil) 上崩。
	// 只堵源头（存量坏档由 NormalizeEquipSuitID 兜），所以这里可以直接拒绝。
	if suitID == 0 {
		log.Printf("[DROP] uid=%d tableId=%d 的 EquiplistData.suitId 为空：客户端 FilterEquip 会 nil 索引崩溃，已拒绝铸造",
			uid, tableID)
		return nil
	}
	if _, ok := cfg.GetEquipSuit(suitID); !ok {
		log.Printf("[DROP] uid=%d tableId=%d suitId=%d 不在 EquipsuitData_Xls：客户端 FilterEquip 会 nil 索引崩溃，已拒绝铸造",
			uid, tableID, suitID)
		return nil
	}
	now := time.Now().Unix()
	e := &model.PlayerEquip{
		ID:           maxID + 1,
		TableID:      tableID,
		SuitID:       suitID,
		Quality:      def.Quality,
		ExtraQuality: def.Star,
		Time:         int32(now),
		UpdateTime:   s.NextEquipUpdateTime(),
	}
	// 主属性走入库统一收口（显式 rnd 全贯穿 suit/主/副；nil 走各全局源，合法随机）。
	InitEquipMainAttrsOnInsertWithRand(e, cfg, rnd)
	mainEnum := int32(0)
	if e.MainAttrs != nil && e.MainAttrs.PropEnum > 0 {
		mainEnum = e.MainAttrs.PropEnum
	}

	useExplicitSpec := spec.ExactSubAttrCount > 0 || spec.MinGoldCount > 0 || spec.ForceRandom
	if useExplicitSpec {
		count := spec.ExactSubAttrCount
		if count <= 0 {
			count = game.RollInitialSubAttrCountWithRand(tableID, rnd)
		}
		if count < spec.MinGoldCount {
			count = spec.MinGoldCount
		}
		if inits := game.RollInitialSubAttrsWithSpec(tableID, mainEnum, count, spec.MinGoldCount, spec.ForceRandom || spec.MinGoldCount > 0, rnd); len(inits) > 0 {
			e.ExtraAttrs = make([]model.EquipSubAttr, 0, len(inits))
			for _, a := range inits {
				e.ExtraAttrs = append(e.ExtraAttrs, model.EquipSubAttr{
					PropEnum:  a.PropEnum,
					PropID:    a.PropID,
					Intensify: a.Intensify,
					Value:     a.Value,
					No:        a.No,
					Lock:      a.Lock,
				})
			}
		}
	} else if showCfg := cfg.GetEquipShowAttr(tableID); showCfg != nil && len(showCfg.SubAttrs) > 0 {
		// 原版固定预设副词条装备（ItemshowData.description_ex2 非空，如竞技场 49053xxx / 活动 49052011 / 首通 41005001）：
		// 精确按预设生成并映射至本星级标准 PropID，+0 时全部 Lock=true（强化 3/6/10/15 依次解锁）。
		e.ExtraAttrs = make([]model.EquipSubAttr, 0, len(showCfg.SubAttrs))
		for _, sa := range showCfg.SubAttrs {
			if len(e.ExtraAttrs) >= game.MaxSubAttrHardCap {
				break
			}
			if sa.PropEnum <= 0 || sa.Value <= 0 {
				continue
			}
			intensify := sa.Intensify
			if intensify < game.SubAttrTierMin {
				intensify = game.SubAttrTierMin
			} else if intensify > game.SubAttrTierMax {
				intensify = game.SubAttrTierMax
			}
			propID, _ := cfg.SubAttrPropIDForStarAndEnum(def.Star, sa.PropEnum)
			e.ExtraAttrs = append(e.ExtraAttrs, model.EquipSubAttr{
				PropEnum:  sa.PropEnum,
				PropID:    propID,
				Intensify: intensify,
				Value:     sa.Value,
				No:        int32(len(e.ExtraAttrs) + 1),
				Lock:      true,
			})
		}
	} else if inits := game.RollInitialSubAttrsForEquipWithRand(tableID, mainEnum, rnd); len(inits) > 0 {
		e.ExtraAttrs = make([]model.EquipSubAttr, 0, len(inits))
		for _, a := range inits {
			e.ExtraAttrs = append(e.ExtraAttrs, model.EquipSubAttr{
				PropEnum:  a.PropEnum,
				PropID:    a.PropID,
				Intensify: a.Intensify,
				Value:     a.Value,
				No:        a.No,
				Lock:      a.Lock,
			})
		}
	}
	// 原版品质口径：Quality = clamp(1 + len(ExtraAttrs), 1, 5)（0白/1绿/2蓝/3紫/4金）。
	e.Quality = game.EquipQualityForSubAttrCount(len(e.ExtraAttrs))
	if s.playerEquips == nil {
		s.playerEquips = make(map[int32][]*model.PlayerEquip)
	}
	s.playerEquips[uid] = append(s.playerEquips[uid], e)
	log.Printf("[DROP] uid=%d mint 装备实例 id=%d tableId=%d suitId=%d quality=%d subAttrs=%d",
		uid, e.ID, e.TableID, e.SuitID, e.Quality, len(e.ExtraAttrs))
	return e
}

// EquipToPb 把存档装备转成协议 Equip（1~18 全字段 + 空词条壳）。
//
// 与 handler/equip.go:equipToPb 同口径的唯一实现：客户端 EquipData.Init
// 整对象重建，缺字段即清零（见 handler 注释），新掉落同样走这里。
func EquipToPb(e *model.PlayerEquip) *pb.Equip {
	if e == nil {
		return nil
	}
	extraQuality := e.ExtraQuality
	if extraQuality <= 0 {
		if cfg := config.GetConfigManager(); cfg != nil {
			if def, ok := cfg.GetEquip(e.TableID); ok && def != nil && def.Star > 0 {
				extraQuality = def.Star
			}
		}
	}
	out := &pb.Equip{
		Id:           proto.Int32(e.ID),
		TableId:      proto.Int32(e.TableID),
		AgId:         proto.Int32(e.AgID),
		Enhanced:     proto.Int32(e.Enhanced),
		SuitId:       proto.Int32(e.SuitID),
		Time:         proto.Int32(e.Time),
		Exp:          proto.Int32(e.Exp),
		IsLock:       proto.Bool(e.IsLock),
		Quality:      proto.Int32(e.Quality),
		UpdateTime:   proto.String(e.UpdateTime),
		ExtraQuality: proto.Int32(extraQuality),
		Mark:         proto.Int32(e.Mark),
		Element:      proto.Int32(e.Element),
		Career:       proto.Int32(e.Career),
		AwakeAttr:    proto.Int32(e.AwakeAttr),
		AwakeLevel:   proto.Int32(e.AwakeLevel),
		MainAttrs:    emptyPropValPb(),
		ExtraAttrs:   []*pb.PropVal{},
	}
	if e.MainAttrs != nil {
		out.MainAttrs = subAttrToPb(e.MainAttrs)
	}
	for i := range e.ExtraAttrs {
		out.ExtraAttrs = append(out.ExtraAttrs, subAttrToPb(&e.ExtraAttrs[i]))
	}
	return out
}

// emptyPropValPb 生成字段齐全的空词条壳（与 handler 空壳同口径）。
func emptyPropValPb() *pb.PropVal {
	return &pb.PropVal{
		PropEnum:  proto.Int32(0),
		Value:     proto.Int32(0),
		Intensify: proto.Int32(0),
		No:        proto.Int32(0),
		Lock:      proto.Bool(false),
		PropId:    proto.Int32(0),
	}
}

// subAttrToPb 把一条词条转成 PropVal（1~6 字段全填，含 lock）。
func subAttrToPb(a *model.EquipSubAttr) *pb.PropVal {
	if a == nil {
		return emptyPropValPb()
	}
	return &pb.PropVal{
		PropEnum:  proto.Int32(a.PropEnum),
		Value:     proto.Int32(a.Value),
		Intensify: proto.Int32(a.Intensify),
		No:        proto.Int32(a.No),
		Lock:      proto.Bool(a.Lock),
		PropId:    proto.Int32(a.PropID),
	}
}
