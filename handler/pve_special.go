package handler

// t92 2010 SettleSpecialSection：跳过剧情后的故事节点结算。
//
// 客户端消费面（ChapterSectionDataManager.lua:1052-1087，已精读）：
//   type1 == 0 分支 → UpdateChapterInfo(chapters) + CloseSection +
//   RefreshSectionGrid + InitRewardPanel + rewards[{defId,count}] 展示。
//   因此回包必须带：errorCode=9、chapters（与 2003 同源）、sectionId、
//   rewards；type1 回显请求值（主线发 0 走非战斗分支；LT 活动发 mainId≠0
//   走纯奖励弹窗分支，t104；type1≠0 时客户端忽略 chapters，无错树风险）。
//
// 结算语义：SettleSpecialSection（storage）标记通关 + 星奖励首达入库
// （GrantRewardsLocked 单次，重复 2010 零发放）；网关层拼 2008 trailing
// 推送 + 10011 delta（与 2007 同式）。

import (
	"errors"
	"fmt"
	"math"

	"google.golang.org/protobuf/proto"

	"server/combat"
	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// buildSettleChapters 结算回包章节树（2003/2010 共用，提炼自
// HandleSettleAccounts；只下发 ChapterData_Xls 中存在的章节，非主线或缺失配表返回 nil）。
func buildSettleChapters(cfg *config.ConfigManager, pve *model.PlayerPveState, ch *model.PlayerChapter, settledSectionID int32) []*pb.ChapterInfo {
	if cfg != nil && ch != nil {
		if _, ok := cfg.GetChapter(ch.ChapterID); ok {
			out := []*pb.ChapterInfo{buildChapterInfo(cfg, pve, ch.ChapterID)}
			// 普通主线 1->2..16->17：本次结算命中权威跨章触发点（MapeventData_Xls / I18n，含
			// Ch3->4 仅由 3-故事9 触发、Ch8..16 由末战立即解锁下章）时，在同一个 2003/2010
			// chapters 与 trailing 2008 中一并下发刚开启的新章节（只追加真实存在 Unlock/Pass
			// 的章，不硬造解锁）。
			if nextChapterID, entranceID, ok := storage.MainStoryChapterSuccessor(ch.ChapterID, settledSectionID); ok && nextChapterID >= 30010002 && nextChapterID <= 30010017 && chapterSaveHasPlayable(pve, nextChapterID) && !chapterInfoPresent(out, nextChapterID) {
				if next := pve.Chapters[nextChapterID]; next != nil {
					if entrance := next.Sections[entranceID]; entrance != nil && entrance.State != model.SectionStateLock {
						out = append(out, buildChapterInfo(cfg, pve, nextChapterID))
					}
				}
			}
			// 困难 1-17：本次结算若满足全局开关、本章普通末战或前一困难
			// 末战，刚生成的困难章必须在同一个 2003/2010 chapters 与 trailing
			// 2008 中下发。只追加存档里真实存在 Unlock/Pass 的章。
			for _, hardChapterID := range storage.HardChapterProgressOpenedBy(pve, settledSectionID) {
				if !chapterSaveHasPlayable(pve, hardChapterID) || chapterInfoPresent(out, hardChapterID) {
					continue
				}
				out = append(out, buildChapterInfo(cfg, pve, hardChapterID))
			}
			return out
		}
	}
	return nil
}

func chapterInfoPresent(infos []*pb.ChapterInfo, chapterID int32) bool {
	for _, info := range infos {
		if info != nil && info.GetChapterId() == chapterID {
			return true
		}
	}
	return false
}

func isMainStory2010Node(cfg *config.ConfigManager, sectionID int32) bool {
	if cfg == nil {
		return false
	}
	section, ok := cfg.GetSection(sectionID)
	if !ok || section == nil {
		return false
	}
	chapter, ok := cfg.GetChapter(section.Chapter)
	return ok && chapter != nil && (chapter.Type == 1 || chapter.Type == 2)
}

// chapterSaveHasPlayable 存档侧「该章有可玩关卡」（任一 section state≠0），
// 即客户端 open=true 的服务端侧判据（ChapterSectionDataManager.lua:214）。
func chapterSaveHasPlayable(pve *model.PlayerPveState, chapterID int32) bool {
	if pve == nil {
		return false
	}
	ch := pve.Chapters[chapterID]
	if ch == nil {
		return false
	}
	for _, sec := range ch.Sections {
		if sec != nil && sec.State != model.SectionStateLock {
			return true
		}
	}
	return false
}

// encodeDemageInfoWire 构造与客户端 client_dump/protos/Msg.proto:415 DEMAGEINFO
// 完全同构的 7 字段二进制 wire 载荷（t24 F2 修复）：
//
//	field 1: id (required int32, 展示 id：我方 ShowAG / 敌方 ShowEnemy；旧记录回退 TableID)
//	field 2: demage (required int32, 造成伤害总计)
//	field 3: suffer (required int32, 承受伤害总计)
//	field 4: resume (required int32, 恢复生命总计)
//	field 5: type (required int32, 阵营：1我方 WeData / 2敌方 EnemyData)
//	field 6: pos (required int32, 站位 1..4)
//	field 7: die (optional int32, 阵亡标志：1死亡 / 0存活)
//
// 为什么用 ProtoReflect().SetUnknown 而不填 Items：客户端 PveAndTask_pb.lua:1285 声明
// SETTLEACCOUNTS_S2C_DEMAGEINFO_FIELD.message_type = MSG_PB.DEMAGEINFO，若发 field 1 的子消息
// 会导致客户端将子消息当 varint 解析报类型不匹配错误。
func encodeDemageInfoWire(r combat.FighterDamageRecord) (*pb.DemageInfo, error) {
	if r.Damage < math.MinInt32 || r.Damage > math.MaxInt32 ||
		r.Suffer < math.MinInt32 || r.Suffer > math.MaxInt32 ||
		r.Resume < math.MinInt32 || r.Resume > math.MaxInt32 {
		return nil, fmt.Errorf("damage telemetry overflows client int32 id=%d", r.ID)
	}
	displayID := r.DisplayID
	if displayID <= 0 {
		displayID = r.ID
	}
	return &pb.DemageInfo{
		Id: proto.Int32(displayID), Demage: proto.Int32(int32(r.Damage)),
		Suffer: proto.Int32(int32(r.Suffer)), Resume: proto.Int32(int32(r.Resume)),
		Type: proto.Int32(r.Type), Pos: proto.Int32(r.Pos), Die: proto.Int32(r.Die),
	}, nil
}

func settleDemageInfo(records ...combat.FighterDamageRecord) []*pb.DemageInfo {
	out := make([]*pb.DemageInfo, 0, len(records))
	for _, record := range records {
		// The original wire has only signed int32 counters. Limit only the
		// display copy. Never wrap or discard the other units' valid reports.
		record.Damage = min(record.Damage, math.MaxInt32)
		record.Suffer = min(record.Suffer, math.MaxInt32)
		record.Resume = min(record.Resume, math.MaxInt32)
		item, err := encodeDemageInfoWire(record)
		if err != nil {
			return nil
		}
		out = append(out, item)
	}
	return out
}

// getSpecialSettleDemageRecords 获取 2010 结算的真实伤害遥测明细（t32）：
// 仅当 type1 == 0（非纯奖励弹窗分支）且存在本关战斗遥测时才消费伤害明细；
// type1 != 0 属纯奖励弹窗（无战斗分支），绝对不下发上一场战斗的伤害遥测。
func (h *PveHandler) getSpecialSettleDemageRecords(uid, sectionID, type1 int32) []model.BattleDamageRecord {
	if type1 != 0 || h == nil || h.store == nil {
		return nil
	}
	return h.store.ConsumeBattleDamageRecords(uid, sectionID)
}

// HandleSettleSpecialSection 处理 CmdID 2010。
// 返回 S2C + 2008 trailing 推送体（网关负责发出）。
func (h *PveHandler) HandleSettleSpecialSection(uid int32, req *pb.SpecialSectionSettle) (*pb.SpecialSectionSettle_S2C, *pb.ChapterListPush_S2C, error) {
	if req == nil {
		req = &pb.SpecialSectionSettle{}
	}
	sectionID := req.GetId()
	// Type1 is LTActivityDataManager.GetMainId(); zero is the ordinary main-story
	// route. Reject a non-zero activity route on a main/hard story node so the same
	// story section cannot bypass its authoritative chapter prerequisites.
	if req.GetType1() != 0 && isMainStory2010Node(config.GetConfigManager(), sectionID) {
		return &pb.SpecialSectionSettle_S2C{
			ErrorCode: proto.Int32(int32(pb.Err_Locked)),
			SectionId: proto.Int32(sectionID),
		}, nil, nil
	}
	// 2010 有两条真实分支（t104）：
	//   - type1==0：主线剧情节点结算，只能 sectionType=2；战斗关必须拒绝，
	//     否则客户端可用 2010 跳过战斗并拿星奖励。
	//   - type1!=0：LT 活动纯奖励弹窗，保留旧兼容语义，不在这里改它的结算。
	var ch *model.PlayerChapter
	var rewards []*pb.Reward
	var achievedTasks []int32
	var err error
	if req.GetType1() == 0 {
		ch, rewards, achievedTasks, _, err = h.store.SettleStorySection(uid, sectionID)
	} else {
		ch, rewards, achievedTasks, _, err = h.store.SettleSpecialSectionWithEvent(uid, sectionID, req.GetType1())
	}
	if err != nil {
		if errors.Is(err, storage.ErrHardChapterSectionLocked) || errors.Is(err, storage.ErrSpecialSectionLocked) {
			return &pb.SpecialSectionSettle_S2C{
				ErrorCode: proto.Int32(int32(pb.Err_Locked)),
				SectionId: proto.Int32(sectionID),
			}, nil, nil
		}
		return nil, nil, err
	}
	cfg := config.GetConfigManager()
	pbChapters := buildSettleChapters(cfg, h.store.PeekPlayerPveState(uid), ch, sectionID)
	resp := &pb.SpecialSectionSettle_S2C{
		ErrorCode:        proto.Int32(int32(pb.Err_Success)), // 9
		Chapters:         pbChapters,
		SectionId:        proto.Int32(sectionID),
		Rewards:          rewards,
		Tasks:            achievedTasks,
		UnlockDictionary: []int32{},
		DemageInfo:       settleDemageInfo(h.getSpecialSettleDemageRecords(uid, sectionID, req.GetType1())...),
		Heart:            proto.Int32(0),
		Type:             proto.Int32(0),
		IsWin:            proto.Bool(true),
		Type1:            proto.Int32(req.GetType1()), // t104 回显：0=非战斗分支，≠0=LT纯奖励弹窗
		Type2:            proto.Int32(req.GetType2()),
		Type3:            proto.Int32(req.GetType3()),
	}
	return resp, h.chapterListPush(uid, pbChapters), nil
}
