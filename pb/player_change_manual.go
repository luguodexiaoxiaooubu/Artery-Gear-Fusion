// PlayerChangeInfo retains the established delta DTO and validation.
// Serialization uses the generated PlayerChangeInfo_S2C client schema.
package pb

import (
	"errors"
	"fmt"
	"log"
	"strconv"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func marshalProtoOrLog(op string, m proto.Message) []byte {
	b, err := proto.Marshal(m)
	if err != nil {
		log.Printf("[PB] %s (%T) marshal error: %v", op, m, err)
		return nil
	}
	return b
}

func marshalProtoPartialOrLog(op string, m proto.Message) []byte {
	b, err := protoMarshalPartial.Marshal(m)
	if err != nil {
		log.Printf("[PB] %s (%T) marshal error: %v", op, m, err)
		return nil
	}
	return b
}

// 10011 只允许推这五种货币。
//
// 客户端 CoinDataManager.lua:94 是 mCoinDict[defId].updateTime —— defId 不在
// 登录已下发的集合里就是 nil 索引，直接 LuaException。login.go 下发的正是这五个。
// t44：1018 常规任用许可在 CurrencyData_Xls 有行（客户端 Init 即播种 mCoinDict[1018]=0），
// 系隐藏货币（isShow=0），服务端以“货币域镜像 items[1018]”口径下发：登录初值 + 10011 终值。
const (
	CoinGold        int32 = 1001
	CoinDiamond     int32 = 1002
	CoinVDiamond    int32 = 1003
	CoinStrength    int32 = 1009
	CoinTicket      int32 = 1018
	CoinTrainingExp int32 = 1023 // t6：1023 训练点数（规划训练里程碑点数，CurrencyData_Xls 隐藏货币）
	// CoinResearchTicket 是 1601 深研票据：CurrencyData_Xls 有行（id=1601,
	// isShow=0, currencyIcon=spr_currency_point_1601_50），ItemlistData.sellreward
	// 的 "1601|N" 首段即此 id（storage/item_sell.go）；它是一等货币记录
	// model.Player.ResearchTicket，不进 playerItems。
	CoinResearchTicket int32 = 1601
	// t5：1020 特殊任用许可与 1997 AG入伍书（CurrencyData_Xls 货币，客户端 CoinDataManager.Init 播种）。
	// 货币域镜像 items 余额，解决购买后未入库及招募结算/记录不显示问题。
	CoinSpecialTicket int32 = 1020
	CoinAgRecruitBook int32 = 1997
	// t21：1701 舰队计划（新版通行证）经验货币 —— 值取自配表
	// BattlepassnewgroupData_Xls["20221001"].expId=1701，客户端
	// CurrencyData_Xls.lua:210 有行（isShow=0，CoinDataManager.Init 已播种）。
	// 客户端 PAS/等级唯一来源是 CoinDataManager.GetCoin(expId)
	// （NewPassportDataManager.lua:261 GetPassLv），服务端此前只把 1701
	// 当背包道具发（GrantRewardsLocked default 分支），登录与 10011 全不下发
	// 1701 → 领了任务奖励 PAS 仍恒 0/1000（实机 14:58:40 现场）。
	CoinPassExp int32 = 1701
)

// AllowedCurrencyID 报告 defId 是否允许出现在 10011 的 currencyInfo 里。
func AllowedCurrencyID(id int32) bool {
	switch id {
	case CoinGold, CoinDiamond, CoinVDiamond, CoinStrength, CoinTicket, CoinTrainingExp, CoinResearchTicket, CoinWeeklyBossSample, CoinSkipTicket, CoinSpecialTicket, CoinAgRecruitBook, CoinPassExp:
		return true
	}
	return id != CoinCommanderExp && IsCurrencyDataID(id)
}

// PlayerChangeReward 对应客户端 REWARD（Msg.proto:301-310），本切片只用三个字段。
type PlayerChangeReward struct {
	DefID      int32
	Count      int32
	UpdateTime string
}

// PlayerChangeItem 对应客户端 ITEM（Msg.proto:265）：
//
//	message Item { required int32 id = 1; required int32 count = 2; required string updateTime = 3; }
type PlayerChangeItem struct {
	ID         int32
	Count      int32
	UpdateTime string
}

// PlayerChangeHandbook 对应 10011 的 handbook 段元素，与登录包 field 23 同构：
//
//	message HANDBOOKGROUP { optional int32 id = 1; optional int32 time = 2; }
//	（client_dump/protos/Msg.proto:410-413，PlayerAndMall.proto:184 handbook = 18）
//
// 语义（t9）：id = 客户端 UnlockData_Xls 解锁组 id（= 关卡 sectionId），
// time = 解锁时间戳（秒，必须 > 0：客户端 HandbookDataManager.AddData:489 把它
// 直接写成 m_HandbookData[type][contentId] 的值，0 会被图鉴页当成未解锁）。
type PlayerChangeHandbook struct {
	ID   int32
	Time int32
}

// PlayerChangeInfo 是 10011 的手写载荷。
//
// Slice 1 只做货币/体力；t24 追加 items（field 4）：道具增量唯一合法出口。
// 客户端 ItemDataManager.SetItemFromPushData 对每个 id 都要求
// ItemlistData_Xls 与 ItemshowData_Xls 同时存在，否则只 logError 不落地。
type PlayerChangeInfo struct {
	Currency []PlayerChangeReward
	Power    *Power
	// LevelInfo 是指挥官等级经验（levelInfo = field 1，t228）。
	//
	// 为什么必须有：客户端 playerLevelExp 只有两个写入点 —— 登录
	// PlayerDataManager.SetPlayerInfo（PlayerDataManager.lua:140）与 10011 的
	// OnPlayerInfoChange → SetPlayerLevelExp(msg.levelInfo, msg.powerInfo)
	// （DataManager.lua:1048）。服务端此前只推货币/道具，从不推 levelInfo，
	// 客户端等级于是永远停在登录那一刻：实机 20:54 的代理结算面板出现
	// 「Lv.44 ▶ 42」——左侧是我方 offlineHistory.level（会话起始 44），右侧是
	// 登录缓存的 42，看起来像掉级（服务端此刻已是 46 级）。
	//
	// 字段全 required（level=6 / curExp=7 / maxExp=8），漏一个 proto.Marshal 就报错。
	LevelInfo *LevelExp
	Items     []PlayerChangeItem
	// ArmorGirls 是新获得战姬（armorGirlInfo=3，t80 抽卡唯一入包通道）。
	// 客户端 OnPlayerInfoChange：UpdateDataList 照常 + IsNewDrawList 门控下
	// UpdateDrawList（7002/7007/7008 回调置位）。元素为 protoc 生成的
	// ArmorGirlInfo（必填字段由 game.BuildArmorGirlInfo 填好），这里
	// proto.Marshal 后以 field 3 下发。
	ArmorGirls []*ArmorGirlInfo
	// Equips 是新获得装备（equips=5，t2 结算掉落入包通道）。
	// 客户端 OnPlayerInfoChange -> EquipDataManager.SetItemFromPushData 按 id
	// upsert（EquipData.Init 全字段重建，updateTime 需为递增数值串）。
	// 元素为 protoc 生成的 Equip（1~18 全字段由 storage.EquipToPb 填好），
	// 这里 proto.Marshal 后以 field 5 下发。
	Equips []*Equip
	// SuperCatBalls 是超级猫球增量同步（superCatBall=24，Msg.proto:940）。
	SuperCatBalls []*SuperCatBallWire
	// Handbook 是图鉴解锁组增量（handbook=18，t9）：关卡通关后让图鉴 x/y 当帧刷新。
	// 客户端 DataManager.OnPlayerInfoChange（DataManager.lua:1043-1086，:1074）把
	// msg.handbook 交给 HandbookDataManager.UpdateData（:399-431）-> AddData
	// （:435-497）**纯增量 upsert**（只写 m_HandbookData[type][id]，不清表），
	// 因此这里只发本次新解锁的那一组即可，禁止全量重发。
	Handbook []PlayerChangeHandbook
	// ArmorGirlFashions（armorGirlFashion=9）、HeadIcons（headIcon=10）、HeadIconFrames（headIconFrame=11）、
	// NameCards（nameCard=21）、CommanderBGs（commanderBG=22）：仅下发本次新解锁增量。
	// 注意 10/11/21/22 在客户端 PlayerDataManager 中使用 table.insert 追加，禁止发存量，且必须为 unpacked varint。
	ArmorGirlFashions []*ArmorGirlFashion
	HeadIcons         []int32
	HeadIconFrames    []int32
	NameCards         []int32
	CommanderBGs      []int32
	GuildBuff         []*GuildBuff
}

var lastSyncUpdateMS int64

// NextSyncUpdateTimeMS 返回严格递增的毫秒时间戳字符串。
//
// 客户端 CoinDataManager.lua:99 是 tonumber(updateTime) > lastUpdateTime：
// 缺省 -> nil 与 number 比较报错；相等或更小 -> 静默不生效（UI 计数不动）。
func NextSyncUpdateTimeMS() string {
	now := time.Now().UnixMilli()
	for {
		last := atomic.LoadInt64(&lastSyncUpdateMS)
		if now <= last {
			now = last + 1
		}
		if atomic.CompareAndSwapInt64(&lastSyncUpdateMS, last, now) {
			return strconv.FormatInt(now, 10)
		}
	}
}

func appendStringField(b []byte, num protowire.Number, s string) []byte {
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendString(b, s)
}

// MarshalPlayerChangeInfo 编码 10011 载荷（currencyInfo=2, powerInfo=6）。
//
// 非法 defId 直接报错而不是静默丢弃：推一个客户端没有的 id 会让它崩，
// 而悄悄不发只会让"计数不刷新"重新变成难查的悬案。
func MarshalPlayerChangeInfo(m *PlayerChangeInfo) ([]byte, error) {
	if m == nil {
		return nil, errors.New("nil PlayerChangeInfo")
	}
	for _, reward := range m.Currency {
		if !AllowedCurrencyID(reward.DefID) {
			return nil, fmt.Errorf("currency defId=%d not in the client currency catalog", reward.DefID)
		}
	}
	for _, item := range m.Items {
		if item.ID <= 0 || item.Count < 0 {
			return nil, fmt.Errorf("invalid item id=%d count=%d", item.ID, item.Count)
		}
	}
	for _, girl := range m.ArmorGirls {
		if girl == nil {
			return nil, errors.New("nil ArmorGirlInfo in PlayerChangeInfo")
		}
		if err := proto.CheckInitialized(girl); err != nil {
			return nil, fmt.Errorf("invalid ArmorGirlInfo: %w", err)
		}
	}
	for _, equip := range m.Equips {
		if equip == nil {
			return nil, errors.New("nil Equip in PlayerChangeInfo")
		}
		if err := proto.CheckInitialized(equip); err != nil {
			return nil, fmt.Errorf("invalid Equip: %w", err)
		}
	}
	for _, cat := range m.SuperCatBalls {
		if cat == nil {
			return nil, errors.New("nil SuperCatBall in PlayerChangeInfo")
		}
	}
	for _, group := range m.Handbook {
		if group.ID <= 0 || group.Time <= 0 {
			return nil, fmt.Errorf("invalid handbook id=%d time=%d", group.ID, group.Time)
		}
	}
	for _, fashion := range m.ArmorGirlFashions {
		if fashion == nil {
			return nil, errors.New("nil ArmorGirlFashion in PlayerChangeInfo")
		}
		if err := proto.CheckInitialized(fashion); err != nil {
			return nil, fmt.Errorf("invalid ArmorGirlFashion: %w", err)
		}
	}
	for name, ids := range map[string][]int32{
		"headIcon": m.HeadIcons, "headIconFrame": m.HeadIconFrames, "nameCard": m.NameCards, "commanderBG": m.CommanderBGs,
	} {
		for _, id := range ids {
			if id <= 0 {
				return nil, fmt.Errorf("invalid %s id=%d", name, id)
			}
		}
	}
	for name, ids := range map[string][]int32{
		"headIcon": m.HeadIcons, "headIconFrame": m.HeadIconFrames, "nameCard": m.NameCards, "commanderBG": m.CommanderBGs,
	} {
		for _, id := range ids {
			if id <= 0 {
				return nil, fmt.Errorf("invalid %s id=%d", name, id)
			}
		}
	}
	if m.LevelInfo != nil {
		if err := proto.CheckInitialized(m.LevelInfo); err != nil {
			return nil, fmt.Errorf("invalid levelInfo: %w", err)
		}
	}
	if m.Power != nil {
		if err := proto.CheckInitialized(m.Power); err != nil {
			return nil, fmt.Errorf("invalid powerInfo: %w", err)
		}
	}
	out := &PlayerChangeInfo_S2C{
		LevelInfo: m.LevelInfo, ArmorGirlInfo: m.ArmorGirls, Equips: m.Equips, PowerInfo: m.Power,
		ArmorGirlFashion: m.ArmorGirlFashions, HeadIcon: m.HeadIcons, HeadIconFrame: m.HeadIconFrames,
		NameCard: m.NameCards, CommanderBG: m.CommanderBGs, GuildBuff: m.GuildBuff,
	}
	timeOf := func(value string) string {
		if value != "" {
			return value
		}
		return NextSyncUpdateTimeMS()
	}
	for _, reward := range m.Currency {
		out.CurrencyInfo = append(out.CurrencyInfo, &REWARD{
			DefId: proto.Int32(reward.DefID), Count: proto.Int32(reward.Count), UpdateTime: proto.String(timeOf(reward.UpdateTime)),
		})
	}
	for _, item := range m.Items {
		out.Items = append(out.Items, &Item{
			Id: proto.Int32(item.ID), Count: proto.Int32(item.Count), UpdateTime: proto.String(timeOf(item.UpdateTime)),
		})
	}
	for _, cat := range m.SuperCatBalls {
		updateTime := cat.UpdateTime
		if updateTime == "" {
			updateTime = "0"
		}
		out.SuperCatBall = append(out.SuperCatBall, &SuperCatBall{
			Id: proto.Int32(cat.ID), TableId: proto.Int32(cat.TableID), AgId: proto.Int32(cat.AgID),
			Enhanced: proto.Int32(cat.Enhanced), Exp: proto.Int32(cat.Exp), Time: proto.Int32(cat.Time),
			Lock: proto.Bool(cat.Lock), Star: proto.Int32(cat.Star), UpdateTime: proto.String(updateTime), Mark: proto.Int32(cat.Mark),
		})
	}
	for _, group := range m.Handbook {
		_ = group
		out.Handbook = append(out.Handbook, &HandbookGroup{Id: proto.Int32(group.ID), Time: proto.Int32(group.Time)})
	}
	data, err := proto.Marshal(out)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("empty PlayerChangeInfo")
	}
	return data, nil
}

// CmdPlayerChangeInfo CmdID 10011：玩家信息变动推送。
const CmdPlayerChangeInfo int32 = 10011

// TryMarshalFunctionPush 构造 10023 Function_S2C_Push 并返回编码错误。
func TryMarshalFunctionPush(openIDs []int32) ([]byte, error) {
	return proto.Marshal(&Function_S2C_Push{Id: openIDs})
}

// MarshalFunctionPush 构造 10023 Function_S2C_Push（委托 PlayerAndMall.pb.go，repeated int32 id = 1 unpacked varint）。
func MarshalFunctionPush(openIDs []int32) []byte {
	return marshalProtoOrLog("MarshalFunctionPush", &Function_S2C_Push{Id: openIDs})
}

// BuildArmorGirlFashionDelta constructs a single ArmorGirlFashion entry for 10011 incremental push.
func BuildArmorGirlFashionDelta(ownerID, fashionID int32) *ArmorGirlFashion {
	if ownerID <= 0 || fashionID <= 0 {
		return nil
	}
	return &ArmorGirlFashion{
		ArmorGirlId: proto.Int32(ownerID),
		Fashions:    []*Fashion{{Id: proto.Int32(fashionID)}},
	}
}

// HasPlayerChangeDelta reports whether PlayerChangeInfo contains at least one non-empty delta field.
func HasPlayerChangeDelta(pc *PlayerChangeInfo) bool {
	if pc == nil {
		return false
	}
	return len(pc.Currency) > 0 ||
		pc.Power != nil ||
		pc.LevelInfo != nil ||
		len(pc.Items) > 0 ||
		len(pc.ArmorGirls) > 0 ||
		len(pc.Equips) > 0 ||
		len(pc.SuperCatBalls) > 0 ||
		len(pc.Handbook) > 0 ||
		len(pc.ArmorGirlFashions) > 0 ||
		len(pc.HeadIcons) > 0 ||
		len(pc.HeadIconFrames) > 0 ||
		len(pc.NameCards) > 0 ||
		len(pc.CommanderBGs) > 0 ||
		len(pc.GuildBuff) > 0
}
