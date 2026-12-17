package handler

import (
	"sort"
	"time"

	"server/config"
	"server/pb"
	"server/storage"
)

// 本文件是 t2 基础域 S2C 推送（旧基线"未下发"9 条）的载荷构造与下发入口。
//
// 覆盖：2012 DisplayPush / 5004 NoticeMessagePush /
// 5009 GuildEventLogMessagePush / 6030 OfflineBattleEndPush / 6033 BattleFailTipPush /
// 7010 CardCurrencyTransformPush / 10018 GetHandbookPush / 10117 GetRechargeItemPush
// （7006 PoolTypePush 早已由 gacha.go BuildPoolTypePush 提供）。
//
// 【10018 根因登记（t3，2026-11-03）——禁止再删推送、禁止 pcall 掩盖】
// 实机 23:26:08 / 23:30:22 的
// "attempt to call field 'GetHandbook_S2C_Push' (a nil value)"
// （server/logs/client_runtime.log:2721、:3469，chunk 行号 3184）根因在客户端自身：
// DataManager.lua:275 注册 allCallBackFun[CmdDefine_pb.GetHandbookPush] =
// DataManager.OnGetHandbookPush，处理体 DataManager.lua:3232-3237 第 3233 行调用
// PlayerAndMall_pb.GetHandbook_S2C_Push()，而该消息类在本版客户端的 30 个 _pb.lua
// 中从未生成——PlayerAndMall.proto 共 135 个 message，PlayerAndMall_pb.lua 恰好
// 135 处 protobuf.Message 导出（无遗漏），其中只有 GetHandbook_S2C（:5413），
// 没有 Push 变体；docs/agent_cache/cmd_index.json:6072-6094 对该 CmdID 的
// rsp_source 亦为 "unknown"，即这个名字只有客户端 handler 引用、proto 无定义。
// 结论：这是【客户端缺类】的死代码缺陷，不是服务端协议错误。服务端保留 10018
// 的真实推送语义（组列表与登录包 field 23 / 10017 回包同源）：客户端补齐
// GetHandbook_S2C_Push 后即生效；若客户端改为调用既有 GetHandbook_S2C，则改用
// pb.MarshalGetHandbookPush（field 2，server/pb/gap_manual.go:706）编码。
// 详见 docs/agent_cache/module_notes/handbook_push_10018_nil_rootcause.md。
//
// 约定：Build* 返回 (nil, nil) 表示"当前没有可推内容"，调用方不得把 nil 当空包发出；
// 只有协议本身字段为空（6030 OfflineBattleEndPush{}，proto 就是空消息）才返回非 nil
// 的 0 字节载荷。这样既不产生"空 200"，也不臆造业务内容。
//
// 数据源缺口（如实登记，不做静态假数据）：
//   - 5004 NoticeMessagePush：服务端没有公告配表，只能由调用方在真实公告事件到达时
//     用 pb.NoticeMessagePushEntry 构造；没有事件就不推。
//   - 5009 GuildEventLogMessagePush：服务端当前没有公会子系统与公会事件日志配置，
//     同样只能由调用方在真实公会事件发生时构造（tmpId 必须取自配置，不得硬编码）。
//   - 6033 BattleFailTipPush：属性/等级/科技/装备/技能/专属等级数组是"战力差距提示"，
//     需要官方战力评估配表，本服没有；只能由结算侧在确有评估数据时构造。
//   - 7010 CardCurrencyTransformPush：没有卡牌货币转换配表与转换事件源，只能由真实
//     转换发生时构造。
type GapPush struct {
	Cmd  pb.CmdEnum
	Body []byte
}

// displayTypeChapterMain 见 Msg.proto:92-99 DisplayType_CHAPTER_MAIN。
const displayTypeChapterMain int32 = 1

// BuildGetHandbookPush 构造 10018 GetHandbookPush 推送体。
//
// 语义：组列表复用 buildHandbookGroupsFor（195 基线 + 存档时间戳 + 事件组 + 额外 id），
// 与登录包 handbookGroup=23、10017 GetHandbook_S2C 回包同源；推送体没有 errorCode，
// 组直接放在 field 1（GetHandbook_S2C_Push{ repeated HANDBOOKGROUP handbook = 1 }，
// 编码器 pb.MarshalHandbookPush，server/pb/handbook_manual.go:103）。
//
// 【给 Wave 3 客户端的精确 wire 口径（P2-2）】
//
//	10018 GetHandbookPush body:
//	  field 1, wire type 2 (bytes), tag byte 0x0A
//	    = HANDBOOKGROUP { field 1 varint id; field 2 varint time }
//	  无 errorCode、无其它字段；重复组按 field 1 连续出现。
//	10017 GetHandbook_S2C body:
//	  field 1, wire type 0 (varint), tag byte 0x08 = errorCode
//	  field 2, wire type 2 (bytes), tag byte 0x12 = HANDBOOKGROUP（内层同上）
//
// 客户端 DataManager.lua:3238-3242 若补类，**不能**复用 GetHandbook_S2C 解码器
// （那会把 field 1 当 errorCode、field 2 当组）；正确做法是新增
// GetHandbook_S2C_Push{repeated HANDBOOKGROUP handbook = 1} 或按上述 tag 手工解。
//
// 无组时返回 (nil, nil)，调用方不得当空包发出（见文件头"约定"）。
//
// 实机崩点不在此处：客户端 handler 引用了本版客户端从未生成的消息类
// PlayerAndMall_pb.GetHandbook_S2C_Push（根因见文件头）。按用户裁定恢复真实
// 推送语义，缺陷由客户端补齐收敛，服务端不做禁用或 pcall 掩盖。
func BuildGetHandbookPush(uid int32, store *storage.Store, cfg *config.ConfigManager) ([]byte, error) {
	groups := buildHandbookGroupsFor(uid, store, cfg)
	if len(groups) == 0 {
		return nil, nil
	}
	return pb.MarshalHandbookPush(groups)
}

// BuildDisplayPush 构造 2012 DisplayPush（章节/关卡"新内容展示"红点与动画）。
//
// 语义：display=1 表示该章/该关已解锁（有通关记录），displayTime 表示解锁时刻。
// 本服没有独立的"首见动画"配置，故 displayTime 取章节记录的 UpdatedAt，type 固定为主线
// （DisplayType_CHAPTER_MAIN=1）；活动章/塔等其它 DisplayType 由各自模块在真实事件里推。
// 没有任何已通关章节时返回 (nil, nil)。
func BuildDisplayPush(uid int32, store *storage.Store) ([]byte, error) {
	// 登录链路中 2012 DisplayPush 先于 2008 BuildChapterListInfo 构造（http_cmd_login.go:356 / tcp_server.go:1288）；
	// 必须走 GetPlayerPveState 触发按需建档与老档章节/剧情回补，保证 2012 与紧随其后的 2008 严格同口径。
	pve := store.GetPlayerPveState(uid)
	if pve == nil || len(pve.Chapters) == 0 {
		return nil, nil
	}
	ids := make([]int32, 0, len(pve.Chapters))
	for id := range pve.Chapters {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	var chapters []*pb.ChapterDisplayEntry
	for _, id := range ids {
		ch := pve.Chapters[id]
		if ch == nil || len(ch.Sections) == 0 {
			continue
		}
		sectionIDs := make([]int32, 0, len(ch.Sections))
		for sid := range ch.Sections {
			sectionIDs = append(sectionIDs, sid)
		}
		sort.Slice(sectionIDs, func(i, j int) bool { return sectionIDs[i] < sectionIDs[j] })

		sections := make([]*pb.SectionDisplayEntry, 0, len(sectionIDs))
		for _, sid := range sectionIDs {
			sec := ch.Sections[sid]
			if sec == nil {
				continue
			}
			// 【2026-11-04 修复】客户端 APK 运行版 LaySectionCell 开头有
			//   if not ChapterSectionConfigDataManager.CheckIsDisplay(EnumDisplay.MainChapter, sectionId) then return end
			// 而 CheckIsDisplay 对 display==0 直接返回 false ⇒ 该节点连格子都不建。
			// 原实现只给 state==Pass 推 display=1，导致「已解锁但未通关」的下一关（如 1-3）
			// 在客户端永远不显示，玩家卡死在已通关节点上。
			// 正解：已解锁(1)与已通关(2)都可见，未解锁(0)保持不可见（客户端还会再按 state 判锁）。
			display := int32(0)
			if sec.State != 0 {
				display = 1
			}
			sections = append(sections, &pb.SectionDisplayEntry{ID: sid, Display: display})
		}
		// 【2026-11-04 修复】原实现在本章 passed==0（尚无通关关卡）时整章跳过。
		// 客户端 CheckIsDisplayChapter / CheckIsDisplay 对「查不到条目」的默认值是
		// **可见**（ChapterSectionConfigDataManager.lua:74-101 / :108-156），所以整章
		// 缺席 ≠ 隐藏，而是「该章全部节点一览无余」：刚解锁的新章（1 个 Unlock +
		// 其余 Lock）恰好 passed==0，主线渐进显影当场失效，后半程路线一次性暴形。
		// SetUnDisplayData 是整表替换（:12-17）⇒ 这里必须输出**全量**快照，每章必到，
		// 章内每个已建档关卡都带 display（state≠0 ⇒ 1，Lock ⇒ 0）。
		// 【2026-11-04 修复】DisplayTime 置 0（原为 int32(ch.UpdatedAt)）。
		// 客户端 CheckIsDisplayChapter 把 displayTime>0 当作"新鲜度门"：
		//   TimeCenter.Now() >= displayTime 才可见，否则整章（连同全部节点）都不可见。
		// 而 displayTime 在客户端只被这一处使用（全库 grep 仅 CheckIsDisplay）。
		// 结算后立刻重推本章时，若服务器时钟比模拟器快几秒，整章会瞬间被判为不可见，
		// 那一刻重建的章节图就是空的。置 0 直接绕开这个时钟竞态，语义上也不损失任何展示。
		chapters = append(chapters, &pb.ChapterDisplayEntry{
			ID:          id,
			Display:     1,
			Type:        displayTypeChapterMain,
			DisplayTime: 0,
			Sections:    sections,
		})
	}
	if len(chapters) == 0 {
		return nil, nil
	}
	return pb.MarshalDisplayPush(chapters)
}

// BuildNoticeMessagePush 构造 5004 NoticeMessagePush（公告事件到达时调用）。
func BuildNoticeMessagePush(entry *pb.NoticeMessagePushEntry) ([]byte, error) {
	if entry == nil || entry.NoticeID == 0 {
		return nil, nil
	}
	return pb.MarshalNoticeMessagePush(entry)
}

// BuildGuildEventLogPush 构造 5009 GuildEventLogMessagePush（公会事件到达时调用）。
func BuildGuildEventLogPush(entry *pb.GuildEventLogPushEntry) ([]byte, error) {
	if entry == nil || entry.TmpID == "" {
		return nil, nil
	}
	if entry.Time == 0 {
		entry.Time = int32(time.Now().Unix())
	}
	return pb.MarshalGuildEventLogMessagePush(entry)
}

// BuildOfflineBattleEndPush 构造 6030 OfflineBattleEndPush。
//
// 该消息在客户端 proto 里就是空消息（ChatAndBattle.proto:468-469），0 字节载荷即正确语义；
// 触发时机（离线战斗结束）由调用方负责，不在此伪造。
func BuildOfflineBattleEndPush() []byte { return pb.MarshalOfflineBattleEndPush() }

// BuildBattleFailTipPush 构造 6033 BattleFailTipPush（结算侧有真实评估数据时调用）。
func BuildBattleFailTipPush(entry *pb.BattleFailTipPushEntry) ([]byte, error) {
	if entry == nil || entry.BattleID == 0 {
		return nil, nil
	}
	return pb.MarshalBattleFailTipPush(entry)
}

// BuildCardCurrencyTransformPush 构造 7010 CardCurrencyTransformPush（真实转换发生时调用）。
func BuildCardCurrencyTransformPush(trans []*pb.CardCurrencyTransformEntry) ([]byte, error) {
	if len(trans) == 0 {
		return nil, nil
	}
	return pb.MarshalCardCurrencyTransformPush(trans)
}

// BuildGetRechargeItemPush 构造 10117 GetRechargeItemPush（最近一笔充值订单）。
func BuildGetRechargeItemPush(uid int32, store *storage.Store) ([]byte, error) {
	h := NewRechargeHandler(store, nil)
	return h.BuildGetRechargeItemPush(uid)
}

// BuildGapLoginPushes 汇总登录后可推的基础域推送（有内容的才进列表）。
func BuildGapLoginPushes(uid int32, store *storage.Store, cfg *config.ConfigManager) []GapPush {
	var out []GapPush
	if body, err := BuildDisplayPush(uid, store); err == nil && body != nil {
		out = append(out, GapPush{Cmd: pb.CmdEnum(pb.CmdDisplayPush), Body: body})
	}
	// 10018 图鉴推送：组列表与登录包 handbookGroup=23 / 10017 回包同源。
	// 客户端崩点是其自身缺类（见文件头根因登记），按用户裁定恢复真实下发。
	if body, err := BuildGetHandbookPush(uid, store, cfg); err == nil && body != nil {
		out = append(out, GapPush{Cmd: pb.CmdEnum(pb.CmdGetHandbookPush), Body: body})
	}
	if body, err := BuildGetRechargeItemPush(uid, store); err == nil && body != nil {
		out = append(out, GapPush{Cmd: pb.CmdEnum(pb.CmdGetRechargeItemPush), Body: body})
	}
	return out
}

// nowUnix 返回当前 Unix 秒（集中一处便于测试替换）。
func nowUnix() int64 { return time.Now().Unix() }
