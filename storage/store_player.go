package storage

import (
	"fmt"
	"time"

	"server/config"
	"server/model"
)

// CreatePlayer creates a new player with initial assets
func (s *Store) CreatePlayer(accountID, name string, commanderID int32, channelID string) (*model.Player, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.playerByName[name]; exists {
		return nil, "", fmt.Errorf("player name exists")
	}
	if _, exists := s.playerByAccount[accountID]; exists {
		return nil, "", fmt.Errorf("account already has player")
	}

	if commanderID == 0 {
		commanderID = 17000002 // Default woman commander
	}

	uid := s.allocUID()
	now := time.Now().Unix()
	nowStr := fmt.Sprintf("%d", now*1000)

	var unlockedPlots []int32
	var unlockedDicts []int32
	var inheritedToken string
	if sess, exists := s.tempSessionsByAccount[accountID]; exists && sess != nil {
		sess.Completed = true
		sess.LastActivityAt = time.Now()
		inheritedToken = sess.Token
		for pID := range sess.UnlockedPlots {
			unlockedPlots = append(unlockedPlots, pID)
		}
		for dID := range sess.UnlockedDicts {
			unlockedDicts = append(unlockedDicts, dID)
		}
	}
	// 原版客户端 DataManager.OnCreateCallBack (work/device_lua_all/DataManager.lua:975)
	// 注释掉了 SetToken(msg.token)，创角后整轮首次会话（10002 / 5001 / 后续 HTTP+TCP）
	// 都会继续携带 10000 PlayerLogin 签发的原 token。若服务端此时强行轮换新 token 并
	// 回收旧 tempSession，5001 SocketLogin 与后续请求会全部被拒 1000（客户端弹窗「异地登陆」）。
	// 因此创角必须继承该账号已有会话 token（优先 tempSession.Token，其次持久化 accountTokens/acc.Token），
	// 并立刻回收 tempSession，将其正式升级为该玩家的活跃 token。
	if inheritedToken == "" {
		inheritedToken = s.accountTokens[accountID]
	}
	if inheritedToken == "" {
		if acc, ok := s.accounts[accountID]; ok && acc != nil {
			inheritedToken = acc.Token
		}
	}
	if inheritedToken != "" {
		if existingUID, occupied := s.tokenToUID[inheritedToken]; occupied && existingUID != uid {
			inheritedToken = ""
		}
	}
	s.dropTempSessionsForAccountLocked(accountID)

	initMaxExp, initPower := playerInitialExpAndPower()
	player := &model.Player{
		UID:              uid,
		AccountID:        accountID,
		Name:             name,
		Level:            1,
		CurExp:           0,
		MaxExp:           initMaxExp,
		Power:            initPower,
		PowerTime:        int32(now),
		PowerUpdateTime:  now,
		Gold:             100000,
		Diamond:          1000,
		VDiamond:         0,
		Icon:             4001, // 妮欧
		HeadFrame:        2000, // 默认框
		NameCard:         8001, // 默认名片
		CommanderBG:      9001, // 奥特兰德号-昼
		CommanderID:      commanderID,
		Gender:           1,
		Birthday:         -1, // 未设置生日必须为 -1（客户端 UICommanderInfoCtrl.lua:739 仅在 ==-1 时显示编辑入口）
		Content:          "",
		DefaultFormation: 1,
		ShowDIYGroupID:   1,
		SkinBGDIY:        0,
		PVPSeasonRank:    1,
		ServerID:         1,
		CreatedAt:        now,
		UpdatedAt:        now,
		OwnNameCards:     []int32{8001},
		// BgcaptainData_Xls getRoute=0 默认全部指挥官基础背景（9003..9010）+ 9001 奥特兰德号-昼
		OwnCommanderBGs: []int32{9001, 9003, 9004, 9005, 9006, 9007, 9008, 9009, 9010},
		HeadIcons:       []int32{4001},
		HeadIconFrames:  []int32{2000},
		ShowIDs:         []int32{},
		UnlockedPlots:   unlockedPlots,
		UnlockedDicts:   unlockedDicts,
		Options: map[int32]string{
			1001:                     "0.8",
			OptionKeyRendererEnhance: DefaultRendererEnhanceOptionValue,
			// 1004 = COMBAT_ANIM（战斗动画）：新号默认开（"1"），
			// 与 GetPlayerOptions 的兜底默认同源。
			1004:         "1",
			OptionKeyFPS: DefaultFPSOptionValue, // CONST.SETTING_TYPE.FPS: "1"=30fps, "2"=60fps（默认 60 帧）
			1006:         "0",
			1007:         "0",
		},
		StarterLockNormalized: true,
	}

	// 1. 初始战姬：妮欧(云雀妮欧 10000001) + 布鲁(战斧猫布鲁 10000011)
	//    技能列表取自 ArmorgirlData.skillInfo，不写死；外观取自 showAG。
	starterTableIDs := []int32{10000001, 10000011}
	starterAGs := make([]*model.ArmorGirl, 0, len(starterTableIDs))
	starterGUIDs := make([]int32, 0, len(starterTableIDs))
	for _, tableID := range starterTableIDs {
		agGUID := s.allocAGUID()
		starterGUIDs = append(starterGUIDs, agGUID)

		fashionID := int32(0)
		var skillModels []*model.ArmorGirlSkill
		if agCfg, ok := config.GetConfigManager().GetArmorGirl(tableID); ok {
			fashionID = agCfg.ShowAG
			for _, sid := range agCfg.SkillInfo {
				skillModels = append(skillModels, &model.ArmorGirlSkill{
					ID: sid, Level: 1, UpdateTime: nowStr,
				})
			}
		}
		starterAGs = append(starterAGs, &model.ArmorGirl{
			GUID:       agGUID,
			PlayerUID:  uid,
			TableID:    tableID,
			Star:       3,
			Level:      1,
			CurExp:     0,
			MaxExp:     100,
			AwakeLevel: 0,
			// 数据链必须从 0 起步：客户端全链路用 i <= rank 判定已激活
			// （UIAGRankUpgradeCtrl.lua:741/:476），rank=1 会凭空点亮第 1 格；
			// 且 CheckStrongMaterialAvailable 原版规则（:1518-1519 rank>0 不可作素材）
			// 意味着 rank=1 的新战姬立刻不能当升链素材。零值即正确值，显式写出。
			Rank:         0,
			FashionID:    fashionID,
			Favorability: 0,
			// 战斗效能不写死：历史上的 1200 是假数字（客户端每个面板都直接显示
			// agData.combat，JJC 排序也用它）。真实值由下方 refreshCombatLocked
			// 按 CountFightValue(装配) 算出（此时无装备 = 裸装权威值）。
			Combat:     0,
			CurPower:   0,
			IsLock:     false, // t61：初始战姬默认解锁；true 会让客户端锁图标常亮且强化族全回 4005。
			GetTime:    now,
			UpdateTime: nowStr,
			Skills:     skillModels,
			Equips:     []int32{0, 0, 0, 0, 0, 0},
		})
	}
	s.playerArmorGirls[uid] = starterAGs
	if len(starterGUIDs) > 0 {
		// 展示战姬存的是战姬实例 GUID（非 tableId），建号默认上阵首只初始战姬（妮欧）。
		player.ShowIDs = []int32{starterGUIDs[0]}
	}
	// 建号即把战力算成权威值（创建路径的统一收口，见 combat_init.go）。
	for _, ag := range starterAGs {
		s.refreshCombatLocked(ag)
	}

	// 2. Initial Formations 1~10
	var formations []*model.Formation
	for i := int32(1); i <= 10; i++ {
		f := &model.Formation{
			SquadID:   i,
			SquadName: fmt.Sprintf("小队%d", i),
			Slots:     []*model.FormationSlot{},
			Assist:    []int32{},
		}
		if i == 1 {
			// 小队1 放初始两名战姬（妮欧 + 布鲁）
			for idx, g := range starterGUIDs {
				f.Slots = append(f.Slots, &model.FormationSlot{
					Position:       int32(idx + 1),
					ArmorGirlGUID:  g,
					IsMain:         idx == 0,
					AutoSkillIndex: 0,
				})
			}
		}
		formations = append(formations, f)
	}
	s.playerFormations[uid] = formations

	// 3. Initial 5 DIY Groups (slot 1 unlocked by default; slots 2-5 gated by 99900089.data2)
	var diyGroups []*model.DIYGroup
	for i := int32(1); i <= 5; i++ {
		group := &model.DIYGroup{
			ID:           i,
			Type:         1,
			IsLock:       i > 1,
			Live2D:       false,
			ArmorGirlID:  0,
			FashionID:    0,
			BackgroundID: 0,
			CGID:         0,
			X:            0,
			Y:            0,
		}
		if i == 1 {
			group.ArmorGirlID = 10000001
			group.FashionID = 100000010
		}
		diyGroups = append(diyGroups, group)
	}
	s.playerDIYGroups[uid] = diyGroups

	// Save player index
	s.players[uid] = player
	s.playerByAccount[accountID] = uid
	s.playerByName[name] = uid
	s.playerPveStates[uid] = s.initDefaultPveState(uid)

	// Token：优先沿用 10000 签发的会话 token（避免客户端创角后首次 5001 报 1000 异地登陆）；
	// 仅在无前序登录会话（如直调 CreatePlayer）时新生成。
	token := inheritedToken
	if token == "" {
		token = GenerateToken(accountID)
	}
	s.accountTokens[accountID] = token
	s.tokenToUID[token] = uid
	if acc, ok := s.accounts[accountID]; ok {
		acc.Token = token
		acc.RoleState = 3 // active
		acc.PrologueCompleted = true
		acc.UnlockedPlots = unlockedPlots
		acc.UnlockedDicts = unlockedDicts
	}

	// 新号预置通用图鉴组（99999999：音乐/基础词条/初始 CG）与初始战姬图鉴组。
	s.unlockHandbookLocked(uid, []int32{config.HandbookUniversalGroupID}, false)
	for _, ag := range starterAGs {
		if ag != nil {
			s.unlockAGHandbookLocked(uid, ag.TableID, false)
		}
	}

	s.markGlobalDirtyLocked()
	s.savePlayerLocked(uid)
	return player, token, nil
}

// defaultShowUnlockSections mirrors SystemconfigData_Xls[99900089].data2 when config is absent.
var defaultShowUnlockSections = []int32{16100101, 16100102, 16100103, 16100104}

// defaultCommanderBGs lists BgcaptainData_Xls getRoute=0 base BGs plus 9001.
var defaultCommanderBGs = []int32{9001, 9003, 9004, 9005, 9006, 9007, 9008, 9009, 9010}

// showUnlockSections returns SystemconfigData_Xls[99900089].data2 (slot 2..5 prerequisites).
func showUnlockSections() []int32 {
	if cfg := config.GetConfigManager(); cfg != nil {
		if sc, ok := cfg.GetSystemConfig(99900089); ok && sc != nil {
			if secs := sc.Data2Ints(); len(secs) > 0 {
				return secs
			}
		}
	}
	return defaultShowUnlockSections
}

// isSectionPassedLocked checks whether uid has passed sectionID without acquiring s.mu.
func (s *Store) isSectionPassedLocked(uid, sectionID int32) bool {
	pve := s.playerPveStates[uid]
	if pve == nil || sectionID <= 0 {
		return false
	}
	for _, ch := range pve.Chapters {
		if ch == nil {
			continue
		}
		if sec := ch.Sections[sectionID]; sec != nil && sec.State == model.SectionStatePass {
			return true
		}
	}
	if sec := pve.ActivitySections[sectionID]; sec != nil && sec.State == model.SectionStatePass {
		return true
	}
	return false
}

// unlockedShowSlotsLocked computes the authoritative unlocked show slot count (1..5).
// Caller must hold s.mu.
func (s *Store) unlockedShowSlotsLocked(uid int32) int {
	slots := 1
	for _, secID := range showUnlockSections() {
		if s.isSectionPassedLocked(uid, secID) {
			slots++
		} else {
			break
		}
	}
	if slots > 5 {
		slots = 5
	}
	return slots
}

// NormalizePlayerHomeProfile idempotently repairs legacy player profile home fields:
//   - CreatedAt <= 0: backfills from account.CreatedAt, player.UpdatedAt, or now;
//   - Birthday == 0: normalizes legacy unset 0 to -1 (required by UICommanderInfoCtrl.lua:739);
//   - OwnCommanderBGs: ensures BgcaptainData getRoute=0 base BGs (9003..9010) and 9001 exist;
//   - ShowIDs: clamps/pads to unlocked slot count (1..5), maps legacy 10000001 placeholder
//     to an owned AG GUID when needed, and clears invalid/duplicate GUIDs to 0.
func (s *Store) NormalizePlayerHomeProfile(uid int32) {
	if s == nil || uid <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.normalizePlayerHomeProfileLocked(uid) {
		s.savePlayerLocked(uid)
	}
}

func (s *Store) normalizePlayerHomeProfileLocked(uid int32) bool {
	p := s.players[uid]
	if p == nil {
		return false
	}
	changed := normalizePlayerLevelExpLocked(p)
	if settlePlayerPowerLocked(p, time.Now().Unix()) {
		changed = true
	}

	if p.CreatedAt <= 0 {
		var ts int64
		if acc := s.accounts[p.AccountID]; acc != nil && !acc.CreatedAt.IsZero() && acc.CreatedAt.Unix() > 0 {
			ts = acc.CreatedAt.Unix()
		} else if p.UpdatedAt > 0 {
			ts = p.UpdatedAt
		} else {
			ts = time.Now().Unix()
		}
		p.CreatedAt = ts
		changed = true
	}

	if p.Birthday == 0 {
		p.Birthday = -1
		changed = true
	}

	for _, bgID := range defaultCommanderBGs {
		before := len(p.OwnCommanderBGs)
		p.OwnCommanderBGs = ensureOwnedID(p.OwnCommanderBGs, bgID)
		if len(p.OwnCommanderBGs) != before {
			changed = true
		}
	}

	unlocked := s.unlockedShowSlotsLocked(uid)
	ags := s.playerArmorGirls[uid]
	ownedByGUID := make(map[int32]*model.ArmorGirl, len(ags))
	var nioGUID, firstGUID int32
	for _, ag := range ags {
		if ag == nil || ag.GUID <= 0 {
			continue
		}
		ownedByGUID[ag.GUID] = ag
		if firstGUID == 0 {
			firstGUID = ag.GUID
		}
		if ag.TableID == 10000001 && nioGUID == 0 {
			nioGUID = ag.GUID
		}
	}

	norm := make([]int32, unlocked)
	used := make(map[int32]bool, unlocked)
	for i := 0; i < len(p.ShowIDs) && i < unlocked; i++ {
		v := p.ShowIDs[i]
		if v <= 0 {
			continue
		}
		if ownedByGUID[v] != nil && !used[v] {
			norm[i] = v
			used[v] = true
			continue
		}
		// Legacy CreatePlayer seeded ShowIDs=[10000001] (tableId instead of GUID).
		if i == 0 && v == 10000001 {
			cand := nioGUID
			if cand == 0 {
				cand = firstGUID
			}
			if cand > 0 && !used[cand] {
				norm[i] = cand
				used[cand] = true
			}
		}
	}

	same := len(p.ShowIDs) == len(norm)
	if same {
		for i := range norm {
			if p.ShowIDs[i] != norm[i] {
				same = false
				break
			}
		}
	}
	if !same {
		p.ShowIDs = norm
		changed = true
	}

	if s.ensureDIYGroupsLocked(uid) {
		changed = true
	}

	return changed
}
