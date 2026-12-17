package handler

// Batch 6B Wave2：GVG 单人/小服「模拟敌方公会」支撑。
//
// 本文件集中放置影子公会/影子舰队/影子守军的构造与线格式辅助，避免
// guild_gvg.go 继续膨胀。所有改动遵守三条硬约束：
//  1. 新增 model 字段全部 omitempty，老存档零值反序列化无损；
//  2. Badge/Border 必须取本服 GuildiconData 真实 id，避免客户端查表 nil 崩；
//  3. 奖励/积分/舰队血量全部来自 GuildconfigData/GuildgvgshiptypeData 真值，
//     绝不编造物品 id。

import (
	"fmt"
	"log"
	"os"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/game"
	"server/model"
	"server/pb"
)

const (
	gvgSoloEnv = "AGF_GVG_SOLO"

	// AvatarData_Xls["4001"] 妮欧（isOpen=1）与 AvatarframeData_Xls["2000"] 默认信息框（isOpen=1）。
	// 客户端 RefreshFleet / InitEnemyInfo 无 nil 判空直接索引 AvatarData_Xls[icon].icon，
	// 任何 0 值都会当场 Lua nil index 崩溃。
	gvgDefaultAvatarIcon  int32 = 4001
	gvgDefaultAvatarFrame int32 = 2000
)

// gvgShadowAvatarIcons 全部核对自 client_dump/configs_lua/AvatarData_Xls.lua（isOpen=1）。
var gvgShadowAvatarIcons = []int32{4001, 4005, 4006, 4602, 4603}

func gvgShadowAvatarIconForPos(pos int32) int32 {
	if pos >= 1 && len(gvgShadowAvatarIcons) > 0 {
		return gvgShadowAvatarIcons[int(pos-1)%len(gvgShadowAvatarIcons)]
	}
	return gvgDefaultAvatarIcon
}

// gvgSoloEnabled 报告是否启用「GVG 模拟敌方公会」单机友好化（默认开启）。
// 关闭后退回原 MIN-COMPAT 分支：bye=true、无敌方舰队/守军、230020 不建会话、
// 230030 空结算；已落盘的影子字段保留但不再使用（可无损回滚）。
func gvgSoloEnabled() bool {
	raw, ok := os.LookupEnv(gvgSoloEnv)
	if !ok {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "0", "false", "off", "no":
		return false
	default:
		return true
	}
}

// gvgEnsureShadow 惰性初始化模拟敌方公会、5 个据点和 5 组守军。
//
// 必须在 GuildTx 写锁内调用；只读 config / 纯内存构造，不回调 store。
func gvgEnsureShadow(g *model.GuildRecord, st *model.GuildGvgState, now int64) {
	if g == nil || st == nil {
		return
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return
	}
	if st.ShadowFleets == nil {
		st.ShadowFleets = map[int32]*model.GuildGvgBattleship{}
	}
	if st.ShadowSquads == nil {
		st.ShadowSquads = map[int32]*model.GuildGvgSquad{}
	}
	if st.ShadowGuild == nil {
		icons := config.AllGuildIcons()
		frames := config.AllGuildIconFrames()
		if len(icons) == 0 || len(frames) == 0 {
			log.Printf("[GUILDGVG] 影子公会无法创建：GuildiconData 为空 guild=%d", g.ID)
			return
		}
		// 图标与边框各自独立取模：两表数量将来若不一致也不会越界 panic。
		badgeIdx := int(g.ID % int32(len(icons)))
		if badgeIdx < 0 {
			badgeIdx = 0
		}
		frameIdx := int(g.ID % int32(len(frames)))
		if frameIdx < 0 {
			frameIdx = 0
		}
		faction := int32(1)
		switch st.Faction {
		case 1:
			faction = 2
		case 2:
			faction = 1
		default:
			if g.ID%2 == 0 {
				faction = 2
			}
		}
		level := g.Level
		if level <= 0 {
			level = 1
		}
		st.ShadowGuild = &model.GuildGvgShadowGuild{
			ID:      g.ID + config.GuildGvgShadowGuildIDOffset,
			Name:    g.Name + "·模拟军团",
			Badge:   icons[badgeIdx],
			Border:  frames[frameIdx],
			Level:   level,
			Faction: faction,
		}
	} else {
		// 老存档若本方阵营与影子公会撞阵营（或影子阵营非法），自动校正为对立阵营。
		if !config.IsValidGuildGvgFaction(st.ShadowGuild.Faction) {
			st.ShadowGuild.Faction = 2
		}
		if config.IsValidGuildGvgFaction(st.Faction) && st.ShadowGuild.Faction == st.Faction {
			st.ShadowGuild.Faction = 3 - st.Faction
		}
	}
	for p := int32(1); p <= config.GuildGvgShadowFleetPosMax; p++ {
		guardUID := gvgShadowGuardUID(g.ID, p)
		if fleet := st.ShadowFleets[p]; fleet == nil {
			ship, ok := config.GuildGvgFleetShip(p)
			if !ok {
				continue
			}
			st.ShadowFleets[p] = &model.GuildGvgBattleship{
				Position: p,
				Blood:    ship.ShipHP,
				UID:      guardUID,
				// MIN-COMPAT：单人模式 attacks 计数不参与客户端限制，
				// 230005 恒回 0 以绕开 GuildconfigData 4022=1。
				AttackedNum: 0,
			}
			log.Printf("[GUILDGVG] 影子据点 guild=%d pos=%d uid=%d hp=%d fleetType=%d",
				g.ID, p, guardUID, ship.ShipHP, ship.FleetType)
		}
		sq := st.ShadowSquads[guardUID]
		if sq == nil {
			sq = gvgBuildShadowSquad(g, st, p, guardUID, now, cfg)
			if sq != nil {
				st.ShadowSquads[guardUID] = sq
			}
		} else if gvgShadowSquadNeeds3v3Migration(sq) {
			if migrated := gvgMigrateShadowSquadTo3v3(g, st, p, guardUID, sq, now, cfg); migrated != nil {
				st.ShadowSquads[guardUID] = migrated
			}
		}
	}
}

// gvgShadowGuardUID 返回某据点的守军 uid（同时用于 230005 chatInfo.id/230012 uid）。
func gvgShadowGuardUID(guildID, pos int32) int32 {
	return config.GuildGvgShadowUIDBase + guildID*10 + pos
}

// gvgBuildShadowSquad 按 ArenamaderobotData 生成一组 6 人守军（原版 3v3 契约：
// Set1 pos 1..3 + Set2 pos 5..7；客户端 EnemyConfigurationCtrl.InitEnemyInfo 仅处理 #Team==1/2/3）。
//
// 只选「真实存在且可渲染」的战姬：ArmorgirlData 必须命中且 showAG 非零。
// 等级段限定在中段（25..45），让单人/小服有挑战但可完成；实际等级/星级/
// 觉醒/军衔/技能等级全部取自配表行，绝不手填。
func gvgBuildShadowSquad(g *model.GuildRecord, st *model.GuildGvgState, fleetPos, guardUID int32, now int64, cfg *config.ConfigManager) *model.GuildGvgSquad {
	rows := gvgShadowRobotRows(g.ID, fleetPos, 6, cfg)
	if len(rows) == 0 {
		log.Printf("[GUILDGVG] 影子守军无法生成：ArenamaderobotData 无可用行 guild=%d fleet=%d", g.ID, fleetPos)
		return nil
	}
	sq := &model.GuildGvgSquad{
		UID:            guardUID,
		Position:       fleetPos,
		UpdateAt:       now,
		ShadowRobotIDs: make(map[int32]int32, len(rows)),
	}
	for i, made := range rows {
		var pos int32
		if i < 3 {
			pos = int32(i + 1) // 1..3
		} else {
			pos = int32(i - 3 + 5) // 5..7
		}
		info := gvgShadowArmorGirlInfo(made, cfg, pos)
		if info == nil {
			continue
		}
		raw := gvgMarshalGvgArmorGirlInfo(
			info.GetTableId(), info.GetId(), info.GetLevelExp().GetLevel(),
			info.GetStar(), info.GetAwakeLevel(), pos, info.GetCombat(),
		)
		if i < 3 {
			sq.Set1 = append(sq.Set1, raw)
		} else {
			sq.Set2 = append(sq.Set2, raw)
		}
		sq.ShadowRobotIDs[pos] = made.ID
	}
	if len(sq.Set1) == 0 || len(sq.Set2) == 0 {
		log.Printf("[GUILDGVG] 影子守军生成不完整 guild=%d fleet=%d set1=%d set2=%d",
			g.ID, fleetPos, len(sq.Set1), len(sq.Set2))
		return nil
	}
	return sq
}

// gvgShadowSquadNeeds3v3Migration 检查已落盘的模拟守军是否仍为旧版 4+4（或越界位置）。
func gvgShadowSquadNeeds3v3Migration(sq *model.GuildGvgSquad) bool {
	if sq == nil || len(sq.Set1) == 0 || len(sq.Set2) == 0 || len(sq.Set1) > 3 || len(sq.Set2) > 3 {
		return true
	}
	seen1 := make(map[int32]bool, 3)
	for _, raw := range sq.Set1 {
		var gi pb.GvgArmorGirlInfo
		if err := (proto.UnmarshalOptions{AllowPartial: true}).Unmarshal(raw, &gi); err != nil {
			return true
		}
		p := gi.GetPos()
		if p < 1 || p > 3 || seen1[p] || gi.GetTableId() <= 0 {
			return true
		}
		seen1[p] = true
	}
	seen2 := make(map[int32]bool, 3)
	for _, raw := range sq.Set2 {
		var gi pb.GvgArmorGirlInfo
		if err := (proto.UnmarshalOptions{AllowPartial: true}).Unmarshal(raw, &gi); err != nil {
			return true
		}
		p := gi.GetPos()
		if p < 5 || p > 7 || seen2[p] || gi.GetTableId() <= 0 {
			return true
		}
		seen2[p] = true
	}
	for p := range sq.ShadowRobotIDs {
		if (p < 1 || p > 3) && (p < 5 || p > 7) {
			return true
		}
	}
	return false
}

// gvgMigrateShadowSquadTo3v3 幂等裁剪/迁移旧存档中 4+4=8 的模拟守军至原版 3+3=6
// （保留 pos 1..3 与 5..7 的既有守军与 ShadowRobotIDs，丢弃 pos 4/8；若裁剪后某队为空则重建）。
func gvgMigrateShadowSquadTo3v3(g *model.GuildRecord, st *model.GuildGvgState, fleetPos, guardUID int32, old *model.GuildGvgSquad, now int64, cfg *config.ConfigManager) *model.GuildGvgSquad {
	if old == nil {
		return gvgBuildShadowSquad(g, st, fleetPos, guardUID, now, cfg)
	}
	type parsedAG struct {
		oldPos int32
		gi     *pb.GvgArmorGirlInfo
	}
	parseList := func(raws [][]byte) []parsedAG {
		out := make([]parsedAG, 0, len(raws))
		for _, raw := range raws {
			gi := &pb.GvgArmorGirlInfo{}
			if err := (proto.UnmarshalOptions{AllowPartial: true}).Unmarshal(raw, gi); err != nil {
				continue
			}
			if gi.GetTableId() <= 0 {
				continue
			}
			out = append(out, parsedAG{oldPos: gi.GetPos(), gi: gi})
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].oldPos < out[j].oldPos })
		if len(out) > 3 {
			out = out[:3]
		}
		return out
	}

	s1 := parseList(old.Set1)
	s2 := parseList(old.Set2)
	if len(s1) == 0 || len(s2) == 0 {
		rebuilt := gvgBuildShadowSquad(g, st, fleetPos, guardUID, now, cfg)
		if rebuilt != nil {
			log.Printf("[GUILDGVG] 老影子守军损坏已重建 3+3 guild=%d fleet=%d uid=%d", g.ID, fleetPos, guardUID)
		}
		return rebuilt
	}

	migrated := &model.GuildGvgSquad{
		UID:            guardUID,
		Position:       fleetPos,
		UpdateAt:       old.UpdateAt,
		ShadowRobotIDs: make(map[int32]int32, len(s1)+len(s2)),
	}
	if migrated.UpdateAt == 0 {
		migrated.UpdateAt = now
	}
	for i, item := range s1 {
		newPos := int32(i + 1) // 1..3
		migrated.Set1 = append(migrated.Set1, gvgMarshalGvgArmorGirlInfo(
			item.gi.GetTableId(), item.gi.GetId(), item.gi.GetLevel(),
			item.gi.GetStar(), item.gi.GetAwake(), newPos, item.gi.GetCombat(),
		))
		if rid := old.ShadowRobotIDs[item.oldPos]; rid > 0 {
			migrated.ShadowRobotIDs[newPos] = rid
		}
	}
	for i, item := range s2 {
		newPos := int32(i + 5) // 5..7
		migrated.Set2 = append(migrated.Set2, gvgMarshalGvgArmorGirlInfo(
			item.gi.GetTableId(), item.gi.GetId(), item.gi.GetLevel(),
			item.gi.GetStar(), item.gi.GetAwake(), newPos, item.gi.GetCombat(),
		))
		if rid := old.ShadowRobotIDs[item.oldPos]; rid > 0 {
			migrated.ShadowRobotIDs[newPos] = rid
		}
	}
	log.Printf("[GUILDGVG] 幂等迁移影子守军 4+4->3+3 guild=%d fleet=%d uid=%d set1=%d->%d set2=%d->%d",
		g.ID, fleetPos, guardUID, len(old.Set1), len(migrated.Set1), len(old.Set2), len(migrated.Set2))
	return migrated
}

// gvgShadowRobotRows 从 ArenamaderobotData 确定性地取 n 个可渲染战姬行。
//
// 排序：combat 降序、id 升序；跳过最顶层 64 行（避免单人玩家完全打不过），
// 再按公会 id/据点做稳定偏移。所有行都来自配表，不含任何自造属性。
func gvgShadowRobotRows(guildID, fleetPos int32, n int, cfg *config.ConfigManager) []*config.ArenaMadeRobotConfig {
	if cfg == nil || n <= 0 {
		return nil
	}
	ids := cfg.ArenaMadeRobotIDs()
	candidates := make([]*config.ArenaMadeRobotConfig, 0, len(ids))
	fallback := make([]*config.ArenaMadeRobotConfig, 0, len(ids))
	for _, id := range ids {
		made, ok := cfg.ArenaMadeRobot(id)
		if !ok || made == nil || made.ArmorGirlID <= 0 || made.Combat <= 0 {
			continue
		}
		ag, ok := cfg.GetArmorGirl(made.ArmorGirlID)
		if !ok || ag == nil || ag.ShowAG == 0 {
			continue
		}
		fallback = append(fallback, made)
		if made.AgLevel >= 25 && made.AgLevel <= 45 {
			candidates = append(candidates, made)
		}
	}
	if len(candidates) < n {
		candidates = fallback
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].Combat != candidates[j].Combat {
			return candidates[i].Combat > candidates[j].Combat
		}
		return candidates[i].ID < candidates[j].ID
	})
	start := 64
	if start >= len(candidates) || len(candidates)-start < n {
		start = 0
	}
	span := len(candidates) - start
	offset := int((guildID*131 + fleetPos*17) % int32(span))
	out := make([]*config.ArenaMadeRobotConfig, 0, n)
	used := make(map[int32]bool, n)
	for step := 0; step < len(candidates) && len(out) < n; step++ {
		idx := start + (offset+step)%span
		made := candidates[idx]
		if made == nil || used[made.ID] {
			continue
		}
		used[made.ID] = true
		out = append(out, made)
	}
	return out
}

// gvgShadowArmorGirlInfo 把 ArenamaderobotData 行装配成完整 ArmorGirlInfo。
// 复用 game.BuildArmorGirlInfo（与客户端养成面板同源），而不是另造第二套公式。
func gvgShadowArmorGirlInfo(made *config.ArenaMadeRobotConfig, cfg *config.ConfigManager, pos int32) *pb.ArmorGirlInfo {
	if made == nil || cfg == nil || made.ArmorGirlID <= 0 {
		return nil
	}
	agCfg, ok := cfg.GetArmorGirl(made.ArmorGirlID)
	if !ok || agCfg == nil || agCfg.ShowAG == 0 {
		return nil
	}
	ag := armorGirlFromMadeRobot(
		made,
		config.GuildGvgShadowUnitGUIDBase+pos*100000+made.ArmorGirlID,
		gvgShadowSkillModels(agCfg, made),
	)
	info := game.BuildArmorGirlInfo(ag, game.AttrDeps{})
	if info == nil || info.GetTableId() <= 0 {
		return nil
	}
	return info
}

func gvgShadowSkillModels(agCfg *config.ArmorGirlConfig, made *config.ArenaMadeRobotConfig) []*model.ArmorGirlSkill {
	if agCfg == nil || made == nil || len(agCfg.SkillInfo) == 0 {
		return nil
	}
	out := make([]*model.ArmorGirlSkill, 0, len(agCfg.SkillInfo))
	for i, id := range agCfg.SkillInfo {
		if id <= 0 {
			continue
		}
		lv := int32(1)
		if i < len(made.SkillLevel) && made.SkillLevel[i] > 0 {
			lv = made.SkillLevel[i]
		}
		out = append(out, &model.ArmorGirlSkill{ID: id, Level: lv})
	}
	return out
}

// gvgMarshalGvgArmorGirlInfo 编码 GVGARMORGIRLINFO（230012 客户端契约字段族）。
func gvgMarshalGvgArmorGirlInfo(tableID, id, level, star, awake, pos, combat int32) []byte {
	b := pb.NewWireBuf(48)
	b.Varint(1, int64(tableID))
	if id > 0 {
		b.Varint(2, int64(id))
	}
	b.Varint(3, int64(level))
	b.Varint(4, int64(star))
	b.Varint(5, int64(awake))
	b.Varint(6, int64(pos))
	b.Varint(7, int64(combat))
	return b.Bytes()
}

// gvgShadowGuildInfo 组装 GUILDGVGINFO（模拟敌方公会）。
// UpdatePolicyInfo 同步填入合法头像/头像框的模拟会长 ChatInfo，杜绝任何 icon=0 路径。
func gvgShadowGuildInfo(st *model.GuildGvgState) *pb.GvgInfoWire {
	if st == nil || st.ShadowGuild == nil {
		return nil
	}
	sg := st.ShadowGuild
	presidentUID := sg.ID
	if fleet := st.ShadowFleets[1]; fleet != nil && fleet.UID > 0 {
		presidentUID = fleet.UID
	}
	var ch ChatHandler
	policyChat := ch.EncodeChatInfo(ChatInfoData{
		ID:        presidentUID,
		Icon:      gvgShadowAvatarIconForPos(1),
		Head:      gvgDefaultAvatarFrame,
		Level:     60,
		Name:      "模拟军团长",
		GuildName: sg.Name,
	})
	return &pb.GvgInfoWire{
		ID:               sg.ID,
		Name:             sg.Name,
		Badge:            sg.Badge,
		Border:           sg.Border,
		Level:            sg.Level,
		Score:            0,
		Faction:          sg.Faction,
		Policy:           sg.Policy,
		UpdatePolicyInfo: policyChat,
		Rank:             0,
		SeasonScore:      0,
		AttackMaxNum:     config.GuildGvgAttackMaxNum,
		AttackNum:        0,
		PosConfigMaxNum:  int32(len(st.ShadowSquads)),
		PosConfigNum:     int32(len(st.ShadowSquads)),
		MyAttackNum:      0,
	}
}

// gvgShadowChatInfo 构造模拟守军的 CHATINFO（不查玩家档案，纯合成）。
// Icon 严格取自 AvatarData_Xls 合法行，Head 取自 AvatarframeData_Xls 2000。
func (h *GuildHandler) gvgShadowChatInfo(uid, pos int32, shadow *model.GuildGvgShadowGuild) []byte {
	name := "模拟守军"
	if pos > 0 {
		name = fmt.Sprintf("模拟守军-%02d", pos)
	}
	guildName := ""
	if shadow != nil {
		guildName = shadow.Name
	}
	return h.chat.EncodeChatInfo(ChatInfoData{
		ID:        uid,
		Icon:      gvgShadowAvatarIconForPos(pos),
		Head:      gvgDefaultAvatarFrame,
		Name:      name,
		Level:     60,
		GuildName: guildName,
	})
}

// gvgShadowBattleshipWire 编码模拟据点（230005）。单人模式 attackedNum 恒 0。
func (h *GuildHandler) gvgShadowBattleshipWire(st *model.GuildGvgState, pos int32) []byte {
	if st == nil {
		return nil
	}
	fleet := st.ShadowFleets[pos]
	if fleet == nil {
		return nil
	}
	return pb.MarshalGvgBattleship(&pb.GvgBattleshipWire{
		Position:    fleet.Position,
		Blood:       fleet.Blood,
		UID:         fleet.UID,
		AttackedNum: 0,
		ChatInfo:    h.gvgShadowChatInfo(fleet.UID, pos, st.ShadowGuild),
	})
}

// gvgFriendlyMeetInfo 把已结束的轮次窗口对齐到「当前时刻前后」，避免客户端
// 倒计时归零后把战斗面板锁死。只在 solo + Battle 状态使用。
func gvgFriendlyMeetInfo(now int64, meet *pb.GvgMeetInfoWire) *pb.GvgMeetInfoWire {
	start := now - 60
	end := now + 86400
	if meet == nil {
		return &pb.GvgMeetInfoWire{
			MeetID: 1, MeetName: "GVG", StartGvgTime: start, EndGvgTime: end,
		}
	}
	if meet.EndGvgTime >= now {
		return meet
	}
	return &pb.GvgMeetInfoWire{
		MeetID:       meet.MeetID,
		MeetName:     meet.MeetName,
		StartGvgTime: start,
		EndGvgTime:   end,
	}
}

// gvgCurrentRoundID 返回当前时刻所属的 GuildgvgroundsData 轮次 id；不在任何
// 轮次内时返回 0。用于影子舰队血量与进攻次数的按轮重置。
func gvgCurrentRoundID(now int64) int32 {
	season, _ := gvgActiveSeasonAndStatus(now)
	for _, r := range config.GetGuildGvgRoundsBySeason(season.ID) {
		if now >= r.StartTime && now <= r.EndTime {
			return r.ID
		}
	}
	return 0
}

// gvgRewardBytes 编码单条 REWARD。
func gvgRewardBytes(itemID, count int32) []byte {
	return pb.MarshalReward(&pb.RewardWire{DefID: itemID, Count: count})
}

// gvgBattleRewards 按胜/平/负返回真实奖章奖励（4007/4008/4009）。
// 负局返回 1 条 count=0 占位，满足客户端 RewardData[1].count 的存在性；
// 调用方必须对 count<=0 的条目跳过入包，绝不写 0 数量脏记录。
func gvgBattleRewards(win, draw bool) []*pb.Reward {
	count := config.GuildGvgBattleRewardCount(win, draw)
	return []*pb.Reward{{
		DefId: proto.Int32(config.GuildGvgRewardItemID),
		Count: proto.Int32(count),
	}}
}

// gvgDamageInfo 把战斗遥测按阵营拆成 230030 的 damageInfo/enemyDamageInfo。
func gvgDamageInfo(records []model.BattleDamageRecord, wantType int32) []*pb.DemageInfo {
	return mapBattleDamageInfos(records, wantType, false)
}

// gvgNormalizeChoiceRaws 解析客户端 230020 的 ARMORGIRLFORMATION 编队并规范化。
//
// 客户端当前把两队都放在 armorGirlSet1（position 1..8），armorGirlSet2 在
// 请求构造里被注释；这里同时兼容「set1 带一队（pos 1..4）+ set2 带二队（pos 1..4 或 5..8）」。
// 只保留 position 1..8 / armorGirlId>0 的唯一项，重复位置/战姬跳过。
func gvgNormalizeChoiceRaws(set1, set2 [][]byte) [][]byte {
	out := make([][]byte, 0, len(set1)+len(set2))
	usedPos := make(map[int32]bool, 8)
	usedGUID := make(map[int32]bool, 8)
	add := func(raw []byte, shiftIfTeam2 bool) {
		var f pb.ArmorGirlFormation
		if err := (proto.UnmarshalOptions{AllowPartial: true}).Unmarshal(raw, &f); err != nil {
			return
		}
		pos := f.GetPosition()
		guid := f.GetArmorGirlId()
		if shiftIfTeam2 && pos >= 1 && pos <= 4 {
			pos += 4
		}
		if pos <= 0 || pos > 8 || guid <= 0 || usedPos[pos] || usedGUID[guid] {
			return
		}
		usedPos[pos] = true
		usedGUID[guid] = true
		normalized, err := proto.Marshal(&pb.ArmorGirlFormation{
			Position:    proto.Int32(pos),
			ArmorGirlId: proto.Int32(guid),
		})
		if err != nil {
			return
		}
		out = append(out, normalized)
	}
	for _, raw := range set1 {
		add(raw, false)
	}
	for _, raw := range set2 {
		add(raw, true)
	}
	return out
}
