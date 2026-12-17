package network

import (
	"fmt"
	"log"
	"net"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/game"
	"server/pb"
	"server/storage"
)

// 本文件由 tcp_cmd_battle.go 机械切分而来（零语义变更），承载非回合助战追踪、离线/挂机推包与种子会话辅助函数。

type nonTurnSupportTracker struct {
	pending6019     bool
	resumeSameActor bool
}

var (
	nonTurnSupportMu     sync.Mutex
	nonTurnSupportStates = make(map[*tcpConnState]*nonTurnSupportTracker)
)

func markNonTurnSupportPending(state *tcpConnState) {
	if state == nil {
		return
	}
	nonTurnSupportMu.Lock()
	defer nonTurnSupportMu.Unlock()
	tr := nonTurnSupportStates[state]
	if tr == nil {
		tr = &nonTurnSupportTracker{}
		nonTurnSupportStates[state] = tr
	}
	tr.pending6019 = true
}

func consumeNonTurnSupportPending(state *tcpConnState) bool {
	if state == nil {
		return false
	}
	nonTurnSupportMu.Lock()
	defer nonTurnSupportMu.Unlock()
	tr := nonTurnSupportStates[state]
	if tr == nil || !tr.pending6019 {
		return false
	}
	tr.pending6019 = false
	if !tr.resumeSameActor {
		delete(nonTurnSupportStates, state)
	}
	return true
}

func setResumeTurnSameActor(state *tcpConnState, resume bool) {
	if state == nil {
		return
	}
	nonTurnSupportMu.Lock()
	defer nonTurnSupportMu.Unlock()
	if !resume {
		if tr := nonTurnSupportStates[state]; tr != nil {
			tr.resumeSameActor = false
			if !tr.pending6019 {
				delete(nonTurnSupportStates, state)
			}
		}
		return
	}
	tr := nonTurnSupportStates[state]
	if tr == nil {
		tr = &nonTurnSupportTracker{}
		nonTurnSupportStates[state] = tr
	}
	tr.resumeSameActor = true
}

func consumeResumeTurnSameActor(state *tcpConnState) bool {
	if state == nil {
		return false
	}
	nonTurnSupportMu.Lock()
	defer nonTurnSupportMu.Unlock()
	tr := nonTurnSupportStates[state]
	if tr == nil || !tr.resumeSameActor {
		return false
	}
	tr.resumeSameActor = false
	if !tr.pending6019 {
		delete(nonTurnSupportStates, state)
	}
	return true
}

func clearNonTurnSupportState(state *tcpConnState) {
	if state == nil {
		return
	}
	nonTurnSupportMu.Lock()
	delete(nonTurnSupportStates, state)
	nonTurnSupportMu.Unlock()
}

// pushOfflineBattleEnd 下发 6030 OfflineBattleEndPush（消息体为空）。
//
// 为什么必须有这一步（t226 现场 19:57:10 崩溃的根因）：
// 代理作战的「结束」是服务端单方面判定的（打满计划轮次 / 失败且 3002 不自动再战 /
// 有战姬达到满级 / 超过 12 小时），而客户端只会从两个地方得知结束：
//  1. 玩家自己点悬浮窗「停止挂机」→ 本地 MultipleOnHookControl.EndOnHook()；
//  2. 服务端下发 6030 → DataManager.lua:1617-1621 → 同一条 EndOnHook()。
//
// 旧实现只做了第 1 条。于是打满 30 轮时客户端毫不知情：19:56:01 服务端按 count
// 封存会话，19:56:03 客户端又开了第 31 轮（悬浮窗计数只在 6002 回包里刷新）。
// 该轮结束时它仍按「挂机中」走结算动画分支，MapUIControl.lua:521 把一个从未赋值
// 的全局 msg（= nil）传给 GetBattleSettlementShowType → CheckIsOnHooking(:86)
// 直接取 _msg.isWin → 空指针，结算面板再也打不开，画面卡在战场。
//
// EndOnHook() 的副作用正是我们要的收线动作：清 IsOnHooking、把选项 3008 缓存置
// "0"（下次进图不再误判为挂机中）、置 ServerOfflineBattleEnd=true —— 后者让客户端
// 在下一张地图收口时改发 6029（Utility.lua:14751-14753），于是「代理作战结束」
// 面板带着完整战报弹出来。
//
// 顺序要求：必须在 6021 BattleEndPush 之前写同一个 conn（先收线、后报战果），
// 否则客户端会先按「仍在挂机」处理战果，再收到收线信号，仍然多开一轮。
func pushOfflineBattleEnd(conn net.Conn, state *tcpConnState, uid int32, reason string) {
	if _, err := writeTCPPacket(conn, state, int32(pb.Cmd_OfflineBattleEndPush), []byte{}); err != nil {
		log.Printf("[MOH] OfflineBattleEndPush(6030) write failed uid=%d reason=%s: %v", uid, reason, err)
		return
	}
	log.Printf("[MOH] OfflineBattleEndPush(6030) pushed uid=%d reason=%s", uid, reason)
}

// pushOnHookRoundGrant 把代理作战一轮结算真正入账的内容补推成 10011（t235）。
//
// 为什么必须有这一帧：挂机期间客户端整局不发 2003（Utility.lua:14751-14753 把
// 结算入口换成 6029），每轮的钱/道具/装备/战姬全部由 SettleOnHookRound 在服务端
// 内部入账。2003 路径靠 serveSettleAccounts 组装 10011 的 field 3/4/5
// （server/network/http_cmd_battle.go），代理作战这条路此前只推了 levelInfo，
// 于是：
//  1. 玩家背包/货币面板一直不刷新（钱到账了但看不见）；
//  2. 更要命的是 history[].reward 里带的是装备实例 id（Type=11 + Extral），
//     客户端 EquipDataManager 从没收到过这件装备 ⇒ 战报面板 "详细数据" 打开时
//     UIItemSlot.SetPreviewItemCell 先 logErrorReal("EquipDataManager丢数据")
//     再解引用 nil（UIItemSlot.lua:758 在 nil 判断的 else 之外）⇒ LuaException
//     打断 PanelManager 的收尾，_CheckClickMask 不执行，全屏点击遮罩留在激活态，
//     面板可见但「确定」也点不动，只能杀进程（实机 00:23:17/00:24:17/00:30:22 三次）。
//
// 币种只推 AllowedCurrencyID 内的（MarshalPlayerChangeInfo 遇到未知 id 会整帧失败，
// 一旦失败装备也一起发不出去，崩溃就复现了）。
func (s *TCPServer) pushOnHookRoundGrant(conn net.Conn, state *tcpConnState, uid int32, grant *storage.SettleGrantDetail) bool {
	return s.pushOnHookRoundDelta(conn, state, uid, grant, nil, 0)
}

func (s *TCPServer) pushOnHookRoundDelta(conn net.Conn, state *tcpConnState, uid int32, grant *storage.SettleGrantDetail, agExp []*pb.AgExp, heart int32) bool {
	if conn == nil {
		return false
	}
	pc := &pb.PlayerChangeInfo{}
	var grantGirls []*pb.ArmorGirlInfo
	if grant != nil {
		// 10011 currencyInfo 必须携带操作后权威绝对余额终值（客户端 SetDataFromPushData
		// 为覆写语义 mCoinDict[defId].num = count）；严禁直接透传 grant.Currency 的增量 delta。
		// 覆盖核心发放货币（grant.Currency）、非体力入场扣费币种（grant.ConsumedCosts）
		// 以及以背包镜像存储的扩展/活动币种（grant.Items 中命中 AllowedCurrencyID 者）。
		ts := pb.NextSyncUpdateTimeMS()
		seenCurr := make(map[int32]bool)
		addCurrBalance := func(defID int32) {
			if defID <= 0 || seenCurr[defID] || !pb.AllowedCurrencyID(defID) {
				return
			}
			seenCurr[defID] = true
			if s == nil || s.store == nil || uid <= 0 {
				return
			}
			pc.Currency = append(pc.Currency, pb.PlayerChangeReward{
				DefID:      defID,
				Count:      s.store.CurrencyBalance(uid, defID),
				UpdateTime: ts,
			})
		}
		for _, r := range grant.Currency {
			if r != nil {
				addCurrBalance(r.DefID)
			}
		}
		for _, c := range grant.ConsumedCosts {
			if c != nil {
				addCurrBalance(c.GetDefId())
			}
		}
		itemIdx := make(map[int32]int, len(grant.Items))
		for _, it := range grant.Items {
			if it == nil || it.ID <= 0 || it.Count < 0 {
				continue
			}
			entry := pb.PlayerChangeItem{ID: it.ID, Count: it.Count, UpdateTime: it.UpdateTime}
			if idx, ok := itemIdx[it.ID]; ok {
				pc.Items[idx] = entry
			} else {
				itemIdx[it.ID] = len(pc.Items)
				pc.Items = append(pc.Items, entry)
			}
			addCurrBalance(it.ID)
		}
		for _, e := range grant.Equips {
			if e == nil {
				continue
			}
			pc.Equips = append(pc.Equips, storage.EquipToPb(e))
		}
		grantGirls = grant.ArmorGirls
	}
	seenHB := make(map[int32]bool)
	statAfter := make(map[int32]int32)
	for _, ag := range grantGirls {
		if ag == nil {
			continue
		}
		pc.ArmorGirls = append(pc.ArmorGirls, ag)
		if gid, ok := config.HandbookAGGroupIDForTableID(ag.GetTableId()); ok && !seenHB[gid] {
			seenHB[gid] = true
			t := ag.GetGetTime()
			if t <= 0 {
				t = int32(time.Now().Unix())
			}
			pc.Handbook = append(pc.Handbook, pb.PlayerChangeHandbook{ID: gid, Time: t})
		}
		if tid := ag.GetTableId(); tid > 0 && ag.GetStar() > statAfter[tid] {
			statAfter[tid] = ag.GetStar()
		}
	}
	pc.ArmorGirls = buildBattleArmorGirlInfos(s.store, uid, pc.ArmorGirls, agExp, heart)
	if len(pc.Currency) == 0 && len(pc.Items) == 0 && len(pc.Equips) == 0 && len(pc.ArmorGirls) == 0 && len(pc.Handbook) == 0 {
		return false
	}
	// 体力一并带上：挂机每轮扣消耗，不推的话体力条要等下一次 6002/登录才动。
	if num, pt, ok := s.store.PowerSnapshot(uid); ok {
		pc.Power = game.BuildPowerInfo(num, pt)
	}
	payload, err := pb.MarshalPlayerChangeInfo(pc)
	if err != nil || len(payload) == 0 {
		log.Printf("[MOH] skip 10011 round grant push uid=%d: %v", uid, err)
		return false
	}
	if statBytes := marshalPlayerStatDeltaBytes(nil, statAfter); len(statBytes) > 0 {
		payload = append(payload, statBytes...)
	}
	if _, err := writeTCPPacket(conn, state, pb.CmdPlayerChangeInfo, payload); err != nil {
		log.Printf("[MOH] 10011 round grant write failed uid=%d: %v", uid, err)
		return false
	}
	log.Printf("[MOH] round 10011 pushed uid=%d currency=%d items=%d equips=%d ags=%d",
		uid, len(pc.Currency), len(pc.Items), len(pc.Equips), len(pc.ArmorGirls))
	return true
}

func (s *TCPServer) pushOnHookRoundHeart(conn net.Conn, state *tcpConnState, uid int32, agExp []*pb.AgExp, supportIDs []int32, heart int32) bool {
	if conn == nil || heart <= 0 {
		return false
	}
	heartBytes := buildBattleArmorGirlHeartPushBytes(s.store, uid, agExp, supportIDs)
	if len(heartBytes) == 0 {
		return false
	}
	if _, err := writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_ArmorGirlHeartPush), heartBytes); err != nil {
		log.Printf("[MOH] 4017 round heart write failed uid=%d: %v", uid, err)
		return false
	}
	return true
}

// pushPlayerLevelExp 下发 10011 的 levelInfo 段（field 1，t228）。
//
// 为什么必须推：客户端 playerLevelExp 只有两个写入点 —— 登录
// PlayerDataManager.SetPlayerInfo（PlayerDataManager.lua:140）与 10011 的
// OnPlayerInfoChange → SetPlayerLevelExp(msg.levelInfo, msg.powerInfo)
// （DataManager.lua:1048）。挂机每轮都在服务端涨经验、升级，却不推这一段，
// 代理结算面板「指挥官详情」右侧就会一直显示登录那一刻的等级：实机 20:54
// 出现「Lv.44 ▶ 42」——左边是我方 offlineHistory.level（会话起始 44），
// 右边是登录缓存 42，看起来像掉级，服务端其实已经是 46 级。
//
// 必须同时带 powerInfo：客户端 SetPlayerLevelExp 用 tostring(power) 判空，
// nil 会变成字符串 "nil"（长度 3 > 0）通过判断，把 mStrength 直接置 nil。
func (s *TCPServer) pushPlayerLevelExp(conn net.Conn, state *tcpConnState, uid int32) {
	if s == nil || s.store == nil || uid <= 0 {
		return
	}
	level, curExp, maxExp, ok := s.store.PlayerLevelExpSnapshot(uid)
	if !ok || level <= 0 {
		return
	}
	pc := &pb.PlayerChangeInfo{LevelInfo: &pb.LevelExp{
		Level:  proto.Int32(level),
		CurExp: proto.Int32(curExp),
		MaxExp: proto.Int32(maxExp),
	}}
	if power, pt, pok := s.store.PowerSnapshot(uid); pok {
		pc.Power = game.BuildPowerInfo(power, pt)
	}
	raw, err := pb.MarshalPlayerChangeInfo(pc)
	if err != nil || len(raw) == 0 {
		log.Printf("[MOH] player level push marshal failed uid=%d: %v", uid, err)
		return
	}
	if _, err := writeTCPPacket(conn, state, int32(pb.CmdPlayerChangeInfo), raw); err != nil {
		log.Printf("[MOH] player level push write failed uid=%d: %v", uid, err)
		return
	}
	log.Printf("[MOH] player level push uid=%d level=%d exp=%d/%d", uid, level, curExp, maxExp)
}

// nextRunSeedSession 生成无游玩实例路径（序章/试用/无 sectionID 上下文）的下一局
// 战斗种子身份：token + 本连接单调递增 run 序号（#21）。调用点必须马上消费，
// 不允许缓存复用 —— 每次真正构造引擎都取一次新值，保证同 token 重开同一场次
// 不复现同一随机序列。
func (st *tcpConnState) nextRunSeedSession() string {
	st.battleSeedRunSeq++
	return fmt.Sprintf("%s|run-%d", st.token, st.battleSeedRunSeq)
}
