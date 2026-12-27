package handler

// ============================================================================
// M25 RTA（实时竞技场）服务端实现
//
// 本域的有效协议（t1 矩阵校准结果）：
//
//	300000 GetRTAServerInfo   C2S（走 HTTP 主链路，DataManager.lua:626 注册回调）
//	300019 SaveIntDatas       C2S（客户端偏好位，PlayerAndMall.proto:778）
//	300020 GetIntDatas        C2S（同上）
//	300004 RTARoom_S2C_Push   S2C 推送
//	300005 RTAMatch_S2C_Push  S2C 推送
//	300015 RTASettlePush      S2C 推送
//	300001~300018 房间/选人会话 C2S（SocketReqCenter.lua:61-197，全部走 battle socket）
//
// 更正（本轮）：300001-300003、300006-300014、300016-300018 曾被 t1 矩阵判为 dead_enum
// （"客户端无发送点"），该结论是漏判。client_dump/lua/Logic/SocketReqCenter.lua 里逐条可见
// SendMsg_RTALogin/RTAMain/RTAMatch/RTACancelMatch/RTAEnterRoom/RTAPreBan/RTAPick/RTABan/
// RTAChangePosition/RTAReconnect/GetRTARankList/GetRTABattleLog/GetHallOfFame/RTAPreliminary，
// 且 DataManager.lua:626-645 有一键注册的对应回调。会话状态机见 handler/rta_session.go。
//
// ---- 关于「本地影子会话」的明确标注 ----
// RTA 的真实对战链路走 socket（SocketReqCenter / RTANetReceiver），本服没有 RTA 对局服进程，
// 也没有第二台客户端可匹配。本实现采用**本地影子会话**：
//   - 300000 下发本服 battle socket 地址（10.0.2.2:40007），客户端据此建立 RTA 长连接；
//   - 匹配时用玩家自己的机库快照合成红方影子（rta_session.go），服务端代打其 ban/pick，
//     使单人可走完 BAN_1→PICK_1..10→BAN_2→TRIM→START；属性全部来自真实存档，不发明数值；
//   - 结算只推进真实计数，不伪造战报；300011 战报如实回空列表。
// 这不是「官方 RTA 业务完整还原」，是本地可运行兼容实现。
// ============================================================================

import (
	"log"
	"sort"
	"sync"
	"time"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// RTAHandler 覆盖 M25 RTA 协议。
type RTAHandler struct {
	store   *storage.Store
	cfg     *config.ConfigManager
	coordMu sync.Mutex
	coord   *RTACoordinator
}

// NewRTAHandler 构造 RTA handler。
func NewRTAHandler(store *storage.Store, cfg *config.ConfigManager) *RTAHandler {
	return &RTAHandler{store: store, cfg: cfg}
}

// rtaBattleEndpoint 返回下发给客户端的战斗服地址（统一由 config.PublicBattleEndpointForUID 解析）。
func rtaBattleEndpoint(uid int32) (string, int32) {
	return config.PublicBattleEndpointForUID(uid)
}

// rtaSessionTTL 是本地会话的排队有效期（秒），超时后 inRoom 自动复位。
const rtaSessionTTL int64 = 300

// rtaCancelMatchTTLSec 读取 RealtimearenasettingData_Xls["cancelMatchTime"]（默认 300s）。
func rtaCancelMatchTTLSec() int64 {
	if vals := config.GetRealtimeArenaSetting("cancelMatchTime"); len(vals) > 0 && vals[0] > 0 {
		return int64(vals[0])
	}
	return rtaSessionTTL
}

// rtaGradeForScore 根据 RealtimearenaData_Xls 积分门槛计算段位 ID。
func rtaGradeForScore(score int32) int32 {
	grades := config.AllRealtimeArenaGrades()
	if len(grades) == 0 {
		return 0
	}
	best := grades[len(grades)-1].ID
	for _, g := range grades {
		if score >= g.GradeUpPoint {
			return g.ID
		}
	}
	return best
}

// rtaGradeForRankAndScore 根据 RealtimearenaData_Xls 的积分门槛与排名门槛计算段位 ID（1..8），
// 对齐客户端 work/device_lua_all/RTADataManager.lua:282-329 GetGradeIdByRankAndScore(rank, score)：
//   - 按段位 ID 升序（最高段位 1 -> 最低段位 8）逐档检查；
//   - 命中条件：score >= gradeUpPoint && (gradeUpRank == 0 || (rank > 0 && rank <= gradeUpRank))；
//   - 无一命中（例如负分）时回退最低段位（最大 ID = 8）。
func rtaGradeForRankAndScore(rank, score int32) int32 {
	raw := config.AllRealtimeArenaGrades()
	if len(raw) == 0 {
		return 0
	}
	grades := make([]config.RealtimeArenaGradeEntry, len(raw))
	copy(grades, raw)
	sort.Slice(grades, func(i, j int) bool {
		return grades[i].ID < grades[j].ID
	})
	for _, g := range grades {
		if score >= g.GradeUpPoint && (g.GradeUpRank == 0 || (rank > 0 && rank <= g.GradeUpRank)) {
			return g.ID
		}
	}
	return grades[len(grades)-1].ID
}

// ---- 300000 GetRTAServerInfo ----

// HandleServerInfo 处理 300000：下发 RTA 战斗服地址与本赛季状态。
//
// 客户端 OnGetRTAServerInfo（DataManager.lua:6538）成功后立刻
// ServerInfoDataManager.SetBattleServer(msg.host, msg.port) 再
// RTADataManager.SetRTAServerInfo(msg)，因此 host/port 是硬要求：
// 成功分支必须写满，失败分支只回 errorCode（客户端会走 ErrorMessageHandler）。
func (h *RTAHandler) HandleServerInfo(uid int32, body []byte) []byte {
	now := time.Now().Unix()
	res := h.resolveRTAState(now)
	// 赛季/段位/积分以存档为准；赛季表 RealtimearenaseasonData_Xls 已转入
	// server/data/config（config/rta_config.go 加载），存档缺赛季时按赛季表补齐；
	// 跨赛季时按 RealtimearenaseasonData.seasonRewardGrade1..8 幂等补发上赛季段位奖励。
	if h.liveCoord() != nil {
		h.ensureInitializedRTA(uid)
	} else {
		h.settleRTASeasonTransitionIfNeeded(uid, now)
	}
	rta, _ := h.rtaSnapshot(uid)
	var seasonID, rank, score int32
	if rta != nil {
		seasonID, rank, score = rta.SeasonID, rta.Rank, rta.Score
	}
	// 赛季必须命中 RealtimearenaseasonData_Xls：客户端 UIRTAPreBanCtrl.lua:88 用
	// seasonId 去查 preBanNum，查不到就是 nil 索引崩溃。存档没记赛季时用当前生效赛季
	// （GM 覆写优先，其次时间窗，否则最大 id）并落库，保证后续 300006/300007 口径一致。
	if seasonID == 0 && res.SeasonID > 0 {
		seasonID = res.SeasonID
		if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
			r := storage.EnsureRTALocked(p)
			if r.SeasonID == 0 {
				r.SeasonID = res.SeasonID
			}
			return nil
		}); err != nil {
			log.Printf("[RTA] 300000 落库赛季失败 uid=%d err=%v", uid, err)
		}
	}
	if rta != nil {
		if rta.InRoom && rta.LastBattleTime != 0 &&
			now-int64(rta.LastBattleTime) > rtaCancelMatchTTLSec() {
			// 排队超时复位：本地会话没有真实对局服负责回收，由读取侧兜底
			if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
				r := storage.EnsureRTALocked(p)
				if r.InRoom && now-int64(r.LastBattleTime) > rtaSessionTTL {
					r.InRoom = false
					r.RoomID = 0
				}
				return nil
			}); err != nil {
				log.Printf("[RTA] 300000 uid=%d 会话超时复位失败 err=%v", uid, err)
			}
		}
	}
	host, port := rtaBattleEndpoint(uid)
	log.Printf("[RTA] 300000 uid=%d 下发本地会话战斗服 %s:%d season=%d open=%v", uid, host, port, seasonID, res.Open)
	return pb.BuildRTAServerInfoS2CWithWindow(int32(pb.Err_Success), host, port, seasonID, rank, score, true,
		int32(res.EffectiveStart), int32(res.EffectiveEnd), h.cfg != nil)
}

func (h *RTAHandler) resolveRTAState(now int64) config.RTASeasonResolution {
	if h == nil || h.cfg == nil {
		return config.RTASeasonResolution{Open: true, Source: "default"}
	}
	return h.cfg.ResolveRTAAt(now)
}

func rtaMatchClosedErrCode(res config.RTASeasonResolution) int32 {
	if res.Source == "closed" {
		return int32(pb.ErrorEnum_ErrorEnum_RTAClose)
	}
	return int32(pb.ErrorEnum_ErrorEnum_RTAMatchClose)
}

func (h *RTAHandler) rtaEffectiveBanList(rta *model.RTAState, res config.RTASeasonResolution) []int32 {
	if h != nil && h.cfg != nil {
		if len(res.BanList) == 0 {
			return nil
		}
		return append([]int32(nil), res.BanList...)
	}
	if rta == nil || len(rta.BanList) == 0 {
		return nil
	}
	return append([]int32(nil), rta.BanList...)
}

func (h *RTAHandler) isTableSystemBanned(systemBans []int32, tableID int32) bool {
	if tableID <= 0 || len(systemBans) == 0 {
		return false
	}
	for _, b := range systemBans {
		if b == tableID {
			return true
		}
		if h != nil && h.cfg != nil && h.cfg.AreArmorGirlsSameAGConflict(b, tableID) {
			return true
		}
	}
	return false
}

// rtaAvailablePickCount 统计玩家剔除系统全局禁选后可供 RTA 上阵的战姬数量。
func (h *RTAHandler) rtaAvailablePickCount(uid int32, systemBans []int32) int {
	if h == nil || h.store == nil || uid <= 0 {
		return 0
	}
	ags := h.store.SnapshotPlayerArmorGirls(uid)
	count := 0
	for _, ag := range ags {
		if ag == nil || ag.TableID <= 0 {
			continue
		}
		if h.cfg != nil {
			if cfgAG, ok := h.cfg.GetArmorGirl(ag.TableID); ok && cfgAG != nil && cfgAG.Type != 1 {
				continue
			}
		}
		if h.isTableSystemBanned(systemBans, ag.TableID) {
			continue
		}
		count++
	}
	return count
}

// rtaSnapshot 读 RTA 状态快照（无则 nil）。
func (h *RTAHandler) rtaSnapshot(uid int32) (*model.RTAState, error) {
	st, ok := h.store.CombatSnapshot(uid)
	if !ok || st == nil {
		return nil, nil
	}
	return st.RTA, nil
}

// settleRTASeasonTransitionIfNeeded 在 RTA 玩家赛季切换时（oldSeasonID > 0 且 != active.ID）
// 原子推进至当前生效赛季，并在锁外幂等发放上赛季 RealtimearenaseasonData.seasonRewardGrade1..8 奖励。
// 若 GM 覆写勾选 ResetScore=true，切换赛季时一并重置积分回初始分与排名清零。
func (h *RTAHandler) settleRTASeasonTransitionIfNeeded(uid int32, now int64) {
	if h == nil || h.store == nil || h.cfg == nil || uid <= 0 {
		return
	}
	res := h.resolveRTAState(now)
	active := res.Season
	if active == nil || active.ID <= 0 {
		return
	}
	var (
		prevSeasonID    int32
		prevScore       int32
		prevRank        int32
		prevPlaceNum    int32
		prevPlaceAll    int32
		didSeasonSwitch bool
	)
	_, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		rta := storage.EnsureRTALocked(p)
		if rta.SeasonID == 0 {
			rta.SeasonID = active.ID
			return nil
		}
		if rta.SeasonID != active.ID {
			didSeasonSwitch = true
			prevSeasonID = rta.SeasonID
			prevScore = rta.Score
			prevRank = rta.Rank
			prevPlaceNum = rta.PlacementNum
			prevPlaceAll = rta.PlacementAll
			rta.SeasonID = active.ID
			rta.WinNum = 0
			rta.LoseNum = 0
			rta.DrawNum = 0
			rta.RepeatedWinNum = 0
			rta.PlacementNum = 0
			if res.ResetScore {
				rta.Score = rtaSettingInt("initPoint", rtaDefaultInitPoint)
				rta.Rank = 0
			}
		}
		return nil
	})
	if err != nil || !didSeasonSwitch || prevSeasonID <= 0 {
		return
	}
	oldSeason, ok := h.cfg.RTASeason(prevSeasonID)
	if !ok || oldSeason == nil {
		return
	}
	grade := rtaGradeForRankAndScore(prevRank, prevScore)
	h.store.SettleRTASeasonGradeRewards(uid, h.cfg, oldSeason, grade, prevPlaceNum, prevPlaceAll)
}

// ---- 300019 SaveIntDatas ----

// HandleSaveIntDatas 处理 300019：保存客户端 integer 偏好位。
//
// 消息定义在 PlayerAndMall.proto:778-792（不在 RTA.proto）：
// SaveIntDatas{repeated int32 datas=1} -> SaveIntDatas_S2C{required errorCode=1}。
// 服务端原样保存整串（客户端 RequestCenter.lua:2480 SendSaveIntDatas(m_List)），
// 不做语义解释——这是客户端自己的位标志数组，篡改语义会破坏客户端状态。
const maxRTAIntDatas = 64

func (h *RTAHandler) HandleSaveIntDatas(uid int32, body []byte) []byte {
	datas, err := pb.SaveIntDatasReq(body)
	if err != nil {
		log.Printf("[RTA] 300019 解码失败 uid=%d err=%v", uid, err)
		return pb.BuildSaveIntDatasS2C(int32(pb.Err_ParamError))
	}
	if len(datas) > maxRTAIntDatas {
		log.Printf("[RTA] 300019 uid=%d datas 长度超限 (%d > %d)，拒绝", uid, len(datas), maxRTAIntDatas)
		return pb.BuildSaveIntDatasS2C(int32(pb.Err_ParamError))
	}
	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		rta := storage.EnsureRTALocked(p)
		rta.IntDatas = append([]int32(nil), datas...)
		return nil
	}); err != nil {
		log.Printf("[RTA] 300019 uid=%d 落盘失败 err=%v", uid, err)
		return pb.BuildSaveIntDatasS2C(int32(pb.Err_ParamError))
	}
	log.Printf("[RTA] 300019 uid=%d 保存 %d 个 int 位", uid, len(datas))
	return pb.BuildSaveIntDatasS2C(int32(pb.Err_Success))
}

// ---- 300020 GetIntDatas ----

// HandleGetIntDatas 处理 300020：读取客户端 integer 偏好位。
//
// 注意字段号与 Save 方向不同：GetIntDatas_S2C{repeated int32 datas=1, required errorCode=2}。
// 从未保存过时如实回空 repeated（客户端按空数组初始化，不会崩）。
func (h *RTAHandler) HandleGetIntDatas(uid int32, body []byte) []byte {
	rta, err := h.rtaSnapshot(uid)
	if err != nil {
		return pb.BuildGetIntDatasS2C(int32(pb.Err_ParamError), nil)
	}
	if rta == nil {
		return pb.BuildGetIntDatasS2C(int32(pb.Err_Success), nil)
	}
	return pb.BuildGetIntDatasS2C(int32(pb.Err_Success), rta.IntDatas)
}

// ---- 300004 / 300005 / 300015 推送构造 ----

// BuildRoomPush 构造 300004 RTARoom_S2C_Push（薄封装，编码统一在 rta_session.go）。
//
// 房间快照包含两方 roomPlayerInfo：BAN_2 读红方 pickList、TRIM 读蓝方 pickList，
// 缺一方客户端就是 nil 索引崩溃，因此不能只放自己。
func (h *RTAHandler) BuildRoomPush(uid int32) []byte {
	rta, _ := h.rtaSnapshot(uid)
	return h.buildRoomPush(uid, rta)
}

// BuildMatchPush 构造 300005 RTAMatch_S2C_Push（薄封装，编码统一在 rta_session.go）。
//
// 更正：RTAMATCH_S2C_PUSH 的 self/opponent 在 RTA.proto 里都是 **required**，
// 旧注释"opponent 缺失是安全的"不成立——缺字段会让客户端解析失败。
// 本地影子会话因此合成一个真实机库快照的对手卡，而不是留空。
func (h *RTAHandler) BuildMatchPush(uid int32) []byte {
	rta, _ := h.rtaSnapshot(uid)
	if rta == nil {
		return nil
	}
	return h.buildMatchPush(uid, rta)
}

// BuildSettlePush 构造 300015 RTASettlePush。
//
// 全部字段 optional（RTA.proto），因此只填真实值：
// score/win/winNum/loseNum/drawNum/rank/placementNum/placementAll 来自存档，
// demageInfo 来自真实伤害遥测（拿不到就留空，不编造战报）。
func (h *RTAHandler) BuildSettlePush(uid, win, scoreDelta int32, demage []*pb.DemageInfo) []byte {
	rta, _ := h.rtaSnapshot(uid)
	if rta == nil {
		return nil
	}
	// 用存档值叠加本次增量，保证推送与落库后的状态一致（不重复落库）
	winNum := rta.WinNum
	loseNum := rta.LoseNum
	repeated := rta.RepeatedWinNum
	drawNum := rta.DrawNum
	nextScore := rta.Score
	if win > 0 && win != 2 {
		winNum++
		repeated++
		nextScore += scoreDelta
	} else if scoreDelta != 0 {
		loseNum++
		repeated = 0
		nextScore += scoreDelta
	}
	if nextScore < 0 {
		nextScore = 0
	}
	delta := nextScore - rta.Score
	rankAfter := rtaGradeForScore(nextScore)
	if rankAfter == 0 {
		rankAfter = rta.Rank
	}
	// 唯一真源 UIRTAoverCtrl.lua:39,49-54,123-125：
	// field 1 (score) = 本场分差 delta（可负），field 10 (allScore) = 结算后总分。
	return pb.BuildRTASettlePush(delta, win, rta.PlacementNum, rta.PlacementAll, repeated, winNum, loseNum,
		demage, rankAfter, nextScore, drawNum, false, rta.LastBattleTime)
}

// rtaPlayerCard 把本服真实存档编码成 RTAPLAYER（全 required，缺一字段客户端解析崩）。
//
// server 字段是客户端用于区分分区/服的字符串；本服单区，用战斗服地址常量，
// 与 300000 下发的地址一致，客户端展示与重连逻辑都自洽。
func (h *RTAHandler) rtaPlayerCard(uid int32) *pb.RTAPlayerData {
	var name string
	var icon, headFrame int32
	if !h.store.WithPlayerRLocked(uid, func(p *model.Player) {
		name = p.Name
		icon = p.Icon
		headFrame = p.HeadFrame
	}) {
		return nil
	}
	rta, _ := h.rtaSnapshot(uid)
	host, _ := rtaBattleEndpoint(uid)
	out := &pb.RTAPlayerData{
		Server: host,
		Name:   name,
		UID:    uid,
		Rank:   0,
		Score:  0,
	}
	if rta != nil {
		out.Rank = rta.Rank
		out.Score = rta.Score
		out.PlacementNum = rta.PlacementNum
		out.PlacementAll = rta.PlacementAll
		if len(rta.RecentBan) > 0 {
			out.RecentBan = append([]int32(nil), rta.RecentBan...)
		} else {
			out.RecentBan = append([]int32(nil), rta.BanList...)
		}
	}
	// 头像/头像框：客户端 UI 显示用存档真实值（RTAPLAYER 只有 head/icon 两个槽）
	out.Icon = icon
	out.Head = headFrame
	return out
}
