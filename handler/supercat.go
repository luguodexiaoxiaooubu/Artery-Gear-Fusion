package handler

import (
	"errors"
	"log"
	"sort"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

// SuperCatHandler handles the SuperCatBall protocol family (4055-4059).
type SuperCatHandler struct {
	store *storage.Store
	cfg   *config.ConfigManager
}

// NewSuperCatHandler creates a SuperCatHandler.
func NewSuperCatHandler(store *storage.Store, cfg *config.ConfigManager) *SuperCatHandler {
	return &SuperCatHandler{
		store: store,
		cfg:   cfg,
	}
}

func superCatErrorCode(err error) int32 {
	switch {
	case errors.Is(err, storage.ErrSuperCatAGNotFound):
		return int32(pb.ErrorEnum_ErrorEnum_ArmorGirlIsNull)
	case errors.Is(err, storage.ErrSuperCatCareerMismatch):
		return int32(pb.ErrorEnum_ErrorEnum_ArmorGirlLimit)
	case errors.Is(err, storage.ErrSuperCatNotFound):
		return int32(pb.ErrorEnum_ErrorEnum_EquipIsNull)
	case errors.Is(err, storage.ErrSuperCatLevelMax):
		return int32(pb.ErrorEnum_ErrorEnum_ArmorGirlLevelMax)
	case errors.Is(err, storage.ErrSuperCatStarMax):
		return int32(pb.ErrorEnum_ErrorEnum_ArmorGirlStarMax)
	case errors.Is(err, storage.ErrSuperCatLevelNotMax):
		return int32(pb.ErrorEnum_ErrorEnum_ArmorGirlLevelNotMax)
	case errors.Is(err, storage.ErrSuperCatNoGold):
		return int32(pb.ErrorEnum_ErrorEnum_NoGold)
	case errors.Is(err, storage.ErrSuperCatLackOfMaterial):
		return int32(pb.ErrorEnum_ErrorEnum_ArmorGirlLackOfMaterial)
	case errors.Is(err, storage.ErrSuperCatLocked):
		return int32(pb.ErrorEnum_ErrorEnum_ArmorGirlIsLocked)
	case errors.Is(err, storage.ErrSuperCatWorn):
		return int32(pb.ErrorEnum_ErrorEnum_EquipOnArmorGirl)
	case errors.Is(err, storage.ErrSuperCatInvalidStone):
		return int32(pb.ErrorEnum_ErrorEnum_EquipStoneNull)
	default:
		return int32(pb.ErrorEnum_ErrorEnum_SysError)
	}
}

func appendSuperCatDeltaItems(delta *pb.PlayerChangeInfo, items []*model.PlayerItem) {
	if delta == nil {
		return
	}
	for _, it := range items {
		if it == nil {
			continue
		}
		delta.Items = append(delta.Items, pb.PlayerChangeItem{
			ID:         it.ID,
			Count:      it.Count,
			UpdateTime: it.UpdateTime,
		})
	}
}

// HandleWearAndTear (CmdID 4058) handles wearing or taking off a SuperCatBall on an ArmorGirl.
func (h *SuperCatHandler) HandleWearAndTear(uid int32, reqData []byte) ([]byte, *pb.PlayerChangeInfo, error) {
	agID, catBallID, err := pb.UnmarshalArmorGirlWearAndTearCatBallReq(reqData)
	if err != nil {
		log.Printf("[SuperCat] Decode 4058 failed: %v", err)
		rsp, _ := pb.MarshalArmorGirlWearAndTearCatBallRsp(int32(pb.ErrorEnum_ErrorEnum_SysError))
		return rsp, nil, nil
	}

	updatedAG, otherAG, updatedBall, prevBall, err := h.store.WearSuperCatBallFull(uid, agID, catBallID)
	if err != nil {
		log.Printf("[SuperCat] WearSuperCatBall uid=%d agID=%d ballID=%d err: %v", uid, agID, catBallID, err)
		rsp, _ := pb.MarshalArmorGirlWearAndTearCatBallRsp(superCatErrorCode(err))
		return rsp, nil, nil
	}

	rsp, _ := pb.MarshalArmorGirlWearAndTearCatBallRsp(int32(pb.ErrorEnum_ErrorEnum_Success))

	// Delta Sync (10011): sync changed super cat balls and armor girls (including previous wearer if stolen)
	delta := &pb.PlayerChangeInfo{}
	if updatedBall != nil {
		delta.SuperCatBalls = append(delta.SuperCatBalls, game.SuperCatBallToWire(updatedBall))
	}
	if prevBall != nil {
		delta.SuperCatBalls = append(delta.SuperCatBalls, game.SuperCatBallToWire(prevBall))
	}
	if updatedAG != nil {
		delta.ArmorGirls = append(delta.ArmorGirls, buildPlayerArmorGirlInfo(h.store, uid, updatedAG))
	}
	if otherAG != nil {
		delta.ArmorGirls = append(delta.ArmorGirls, buildPlayerArmorGirlInfo(h.store, uid, otherAG))
	}

	return rsp, delta, nil
}

// HandleUpLevel (CmdID 4056) handles upgrading the enhanced level of a SuperCatBall.
func (h *SuperCatHandler) HandleUpLevel(uid int32, reqData []byte) ([]byte, *pb.PlayerChangeInfo, error) {
	id, usedIDs, err := pb.UnmarshalSuperCatBallUpLevelReq(reqData)
	if err != nil {
		log.Printf("[SuperCat] Decode 4056 failed: %v", err)
		rsp, _ := pb.MarshalSuperCatBallUpLevelRsp(int32(pb.ErrorEnum_ErrorEnum_SysError), nil)
		return rsp, nil, nil
	}

	res, err := h.store.UpLevelSuperCatBallWithStones(uid, id, usedIDs)
	if err != nil {
		log.Printf("[SuperCat] UpLevelSuperCatBall uid=%d id=%d err: %v", uid, id, err)
		var oldWire *pb.SuperCatBallWire
		if oldBall, ok := h.store.GetPlayerSuperCatBall(uid, id); ok && oldBall != nil {
			oldWire = game.SuperCatBallToWire(oldBall)
		}
		rsp, _ := pb.MarshalSuperCatBallUpLevelRsp(superCatErrorCode(err), oldWire)
		return rsp, nil, nil
	}

	rsp, _ := pb.MarshalSuperCatBallUpLevelRsp(int32(pb.ErrorEnum_ErrorEnum_Success), game.SuperCatBallToWire(res.OldBall))

	delta := &pb.PlayerChangeInfo{
		Currency:      res.Currencies,
		SuperCatBalls: game.SuperCatBallsToWire([]*model.SuperCatBall{res.NewBall}),
	}
	appendSuperCatDeltaItems(delta, res.ItemUpdates)
	if res.UpdatedAG != nil {
		delta.ArmorGirls = append(delta.ArmorGirls, buildPlayerArmorGirlInfo(h.store, uid, res.UpdatedAG))
	}

	return rsp, delta, nil
}

// HandleUpStar (CmdID 4057) handles breaking through (star upgrade) of a SuperCatBall.
func (h *SuperCatHandler) HandleUpStar(uid int32, reqData []byte) ([]byte, *pb.PlayerChangeInfo, error) {
	id, usedIDs, err := pb.UnmarshalSuperCatBallUpStarReq(reqData)
	if err != nil {
		log.Printf("[SuperCat] Decode 4057 failed: %v", err)
		rsp, _ := pb.MarshalSuperCatBallUpStarRsp(int32(pb.ErrorEnum_ErrorEnum_SysError), nil)
		return rsp, nil, nil
	}

	res, err := h.store.UpStarSuperCatBallFull(uid, id, usedIDs)
	if err != nil {
		log.Printf("[SuperCat] UpStarSuperCatBall uid=%d id=%d err: %v", uid, id, err)
		rsp, _ := pb.MarshalSuperCatBallUpStarRsp(superCatErrorCode(err), nil)
		return rsp, nil, nil
	}

	rsp, _ := pb.MarshalSuperCatBallUpStarRsp(int32(pb.ErrorEnum_ErrorEnum_Success), res.UsedIDs)

	delta := &pb.PlayerChangeInfo{
		Currency:      res.Currencies,
		SuperCatBalls: game.SuperCatBallsToWire([]*model.SuperCatBall{res.NewBall}),
	}
	appendSuperCatDeltaItems(delta, res.ItemUpdates)

	return rsp, delta, nil
}

// BuildAllSuperCatBallPush (CmdID 4055) generates push bytes for all owned SuperCatBalls.
func (h *SuperCatHandler) BuildAllSuperCatBallPush(uid int32) ([]byte, error) {
	balls := h.store.GetPlayerSuperCatBalls(uid)
	return pb.MarshalAllSuperCatBallPush(game.SuperCatBallsToWire(balls), h.store.SuperCatBagSize(uid))
}

// HandleDecompose (CmdID 4059) handles decomposing SuperCatBalls for item rewards.
//
// 客户端链路（本任务《精读核对单》）：
//   - 发包：RequestCenter.SendMsg_SuperCatBallDecompose（RequestCenter.lua:2577-2582）
//     把待分解实例 id 逐位 append 进 SuperCatBallDecompose{id} 后经
//     CmdDefine_pb.SuperCatBallDecompose 下发。
//   - 回包：UIBackpackCtrl.OnSaleSuperCatCallback（UIBackpackCtrl.lua:1813-1829）
//     只读 errorCode + rewards（1 条走单品面板，多条按 defId 排序走聚合面板，
//     随后 RefreshSuperCatBagSize / ClearSell / RefreshSuperCat）；usedId 无消费方，
//     仍按 ArmorGirlAndEquip.proto:603-611 真源照发。
//   - 10011 增量：标准 items-after 口径（SetItemFromPushData upsert，updateTime 必须
//     严格递增否则静默丢弃），绝不携带已删除的 superCatBall（客户端会 upsert 复活）。
//
// 服务端合同（t143）：返还按 SupercatballlistData.decompose 池逐行 RewardID×Value、
// 同 id 跨实例聚合；usedId 精确；内存删除 + saveLocked 落盘（Save/Load 一致）；
// 空单/重复/不存在/锁定/穿戴/无池/非法池行整单拒绝，零副作用、零增量，且不返回
// transport error（错误只走回包 errorCode）。
// superCatDecomposeSelfNum 按 SupercatballstarData_Xls 计算已突破猫球分解应返还的同名猫球数量
// （Q3: 0/1/3/6/10/15，Q4: 0/1/3/6/10，Q5: 0/1/3/6；与 0..star-1 级 breachSelfNum 之和逐行一致）。
func superCatDecomposeSelfNum(scm *config.SuperCatManager, quality, star int32) int32 {
	if scm == nil || quality <= 0 || star <= 0 {
		return 0
	}
	var total int32
	for s := int32(0); s < star; s++ {
		_, breachSelf := scm.GetBreachConfig(quality, s)
		if breachSelf <= 0 {
			break
		}
		total += breachSelf
	}
	return total
}

func (h *SuperCatHandler) HandleDecompose(uid int32, reqData []byte) ([]byte, *pb.PlayerChangeInfo, error) {
	fail := func() ([]byte, *pb.PlayerChangeInfo, error) {
		rsp, _ := pb.MarshalSuperCatBallDecomposeRsp(int32(pb.ErrorEnum_ErrorEnum_SysError), nil, nil)
		return rsp, nil, nil
	}
	ids, err := pb.UnmarshalSuperCatBallDecomposeReq(reqData)
	if err != nil || len(ids) == 0 {
		log.Printf("[SuperCat] Decompose decode/empty uid=%d err=%v", uid, err)
		return fail()
	}
	// 现算返还（fail-closed：任一实例重复/无池/池空/非法行即整单拒绝，存储层未动）。
	scm := config.GetSuperCatManager()
	seenID := make(map[int32]bool, len(ids))
	totals := make(map[int32]int32, len(ids))
	for _, id := range ids {
		if id <= 0 || seenID[id] {
			log.Printf("[SuperCat] Decompose uid=%d bad/dup id=%d", uid, id)
			return fail()
		}
		seenID[id] = true
		scb, ok := h.store.GetPlayerSuperCatBall(uid, id)
		if !ok || scb == nil {
			log.Printf("[SuperCat] Decompose uid=%d id=%d not found", uid, id)
			return fail()
		}
		catCfg, ok := scm.GetSuperCatBallConfig(scb.TableID)
		if !ok || catCfg == nil || catCfg.Decompose <= 0 {
			log.Printf("[SuperCat] Decompose uid=%d id=%d tableId=%d no pool", uid, id, scb.TableID)
			return fail()
		}
		rows := h.cfg.RewardPoolRows(catCfg.Decompose)
		if len(rows) == 0 {
			log.Printf("[SuperCat] Decompose uid=%d pool=%d empty", uid, catCfg.Decompose)
			return fail()
		}
		for _, row := range rows {
			if row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
				log.Printf("[SuperCat] Decompose uid=%d pool=%d bad row", uid, catCfg.Decompose)
				return fail()
			}
			totals[row.RewardID] += row.RewardValue
		}
		if scb.Star > 0 {
			if dupeCount := superCatDecomposeSelfNum(scm, catCfg.Quality, scb.Star); dupeCount > 0 {
				totals[scb.TableID] += dupeCount
			}
		}
	}
	defIDs := make([]int32, 0, len(totals))
	for defID := range totals {
		defIDs = append(defIDs, defID)
	}
	sort.Slice(defIDs, func(i, j int) bool { return defIDs[i] < defIDs[j] })
	rewards := make([]*pb.Reward, 0, len(defIDs))
	for _, defID := range defIDs {
		rwType := int32(2)
		var rwQuality int32
		if h.cfg != nil {
			if show, okShow := h.cfg.GetItemShow(defID); okShow && show != nil {
				if show.Type > 0 {
					rwType = show.Type
				}
				if show.Quality > 0 {
					rwQuality = show.Quality
				}
			}
		}
		rw := &pb.Reward{
			DefId: proto.Int32(defID),
			Count: proto.Int32(totals[defID]),
			IsNew: proto.Bool(true),
			Type:  proto.Int32(rwType),
		}
		if rwQuality > 0 {
			rw.Quality = proto.Int32(rwQuality)
		}
		rewards = append(rewards, rw)
	}
	_, coins, granted, minted, err := h.store.DecomposeSuperCatBallsWithMinted(uid, ids, rewards)
	if err != nil {
		log.Printf("[SuperCat] Decompose uid=%d ids=%v err=%v", uid, ids, err)
		return fail()
	}
	rsp, merr := pb.MarshalSuperCatBallDecomposeRsp(int32(pb.ErrorEnum_ErrorEnum_Success), rewards, ids)
	if merr != nil {
		log.Printf("[SuperCat] Decompose marshal uid=%d err=%v", uid, merr)
		return fail()
	}
	delta := &pb.PlayerChangeInfo{}
	seenCurr := make(map[int32]bool, len(coins))
	for _, c := range coins {
		if c == nil || c.DefID <= 0 || seenCurr[c.DefID] || !pb.AllowedCurrencyID(c.DefID) {
			continue
		}
		seenCurr[c.DefID] = true
		delta.Currency = append(delta.Currency, *c)
		if c.DefID == pb.CoinStrength && delta.Power == nil {
			if _, pt, ok := h.store.PowerSnapshot(uid); ok {
				delta.Power = game.BuildPowerInfo(c.Count, pt)
			}
		}
	}
	appendSuperCatDeltaItems(delta, granted)
	if len(minted) > 0 {
		delta.SuperCatBalls = append(delta.SuperCatBalls, game.SuperCatBallsToWire(minted)...)
	}
	return rsp, delta, nil
}

// HandleLock (CmdID 4060) toggles the lock flag of a SuperCatBall.
//
// 客户端链路（铁律 6 核对单）：
//   - 发包：RequestCenter.SendMsg_SuperCatBallLock(id)（RequestCenter.lua:2656-2660），
//     SuperCatBallLock{id=1}，消息内无目标状态字段 —— 语义是“切换”。
//   - 回包：DataManager.OnSuperCatBallLockCallBack（DataManager.lua:7163-7172）只判
//     errorCode，成功分支空转；UI 在回调里 RefreshEquipLock（UISuperCatStarUpCtrl.lua:487-493）
//     读的是本地 m_CurEquip.lock，因此必须由 10011 携带新 lock 的 superCatBall 落地，
//     否则图标回弹成旧状态。
//   - 失败：只回 errorCode=SysError，不返回 transport error（与 4055-4059 同族一致）。
func (h *SuperCatHandler) HandleLock(uid int32, reqData []byte) ([]byte, *pb.PlayerChangeInfo, error) {
	fail := func() ([]byte, *pb.PlayerChangeInfo, error) {
		rsp, _ := pb.MarshalSuperCatBallLockRsp(int32(pb.ErrorEnum_ErrorEnum_SysError))
		return rsp, nil, nil
	}
	id, err := pb.UnmarshalSuperCatBallLockReq(reqData)
	if err != nil || id <= 0 {
		log.Printf("[SuperCat] Lock decode uid=%d id=%d err=%v", uid, id, err)
		return fail()
	}
	ball, err := h.store.SetSuperCatBallLock(uid, id)
	if err != nil {
		log.Printf("[SuperCat] SetSuperCatBallLock uid=%d id=%d err=%v", uid, id, err)
		return fail()
	}
	rsp, merr := pb.MarshalSuperCatBallLockRsp(int32(pb.ErrorEnum_ErrorEnum_Success))
	if merr != nil {
		log.Printf("[SuperCat] Lock marshal uid=%d err=%v", uid, merr)
		return fail()
	}
	return rsp, &pb.PlayerChangeInfo{SuperCatBalls: game.SuperCatBallsToWire([]*model.SuperCatBall{ball})}, nil
}

// HandleMark (CmdID 4061) toggles the star mark (0/1) of a SuperCatBall.
//
// 客户端链路：本版客户端未挂 4061 收发（全量 lua 检索 SuperCatBallMark 只命中 pb 生成物），
// 因此按同族 Lock 的权威切换语义实现；星标显示依据：
//   - UISuperCatDetailTipsCtrl.lua:139 仅 mark==1 时显示星标
//   - UISuperCatIntensifyCtrl.lua:180 以 mark==0 过滤未星标
//   - 装备星标 4042（equip_ext.go:111-146）同为 mark 0/1
//
// 回包只判 errorCode；新 mark 由 10011 superCatBall.mark 落地；失败零增量、无 transport error。
func (h *SuperCatHandler) HandleMark(uid int32, reqData []byte) ([]byte, *pb.PlayerChangeInfo, error) {
	fail := func() ([]byte, *pb.PlayerChangeInfo, error) {
		rsp, _ := pb.MarshalSuperCatBallMarkRsp(int32(pb.ErrorEnum_ErrorEnum_SysError))
		return rsp, nil, nil
	}
	id, err := pb.UnmarshalSuperCatBallMarkReq(reqData)
	if err != nil || id <= 0 {
		log.Printf("[SuperCat] Mark decode uid=%d id=%d err=%v", uid, id, err)
		return fail()
	}
	ball, err := h.store.ToggleSuperCatBallMark(uid, id)
	if err != nil {
		log.Printf("[SuperCat] ToggleSuperCatBallMark uid=%d id=%d err=%v", uid, id, err)
		return fail()
	}
	rsp, merr := pb.MarshalSuperCatBallMarkRsp(int32(pb.ErrorEnum_ErrorEnum_Success))
	if merr != nil {
		log.Printf("[SuperCat] Mark marshal uid=%d err=%v", uid, merr)
		return fail()
	}
	return rsp, &pb.PlayerChangeInfo{SuperCatBalls: game.SuperCatBallsToWire([]*model.SuperCatBall{ball})}, nil
}

const (
	superCatBagMaximumSystemID int32 = 99900283 // 超级猫球背包上限（data1 = 200）
	superCatBagStepSystemID    int32 = 99900285 // 超级猫球背包每次扩充的大小（data1 = 5）
	superCatBagCostSystemID    int32 = 99900282 // 超级猫球背包扩充消耗主键（data1 = 66003946）
)

// HandleHangarExpansion 处理 4062 SuperCatBallHangarExpansion：times = 购买份数，
// 每份 +5 容量、上限 200，按 99900282 -> Itemcost 66003946（1002 钻 × 30/份）扣款。
func (h *SuperCatHandler) HandleHangarExpansion(uid int32, reqData []byte) ([]byte, *pb.PlayerChangeInfo, error) {
	current := h.store.SuperCatBagSize(uid)
	fail := func(code int32) ([]byte, *pb.PlayerChangeInfo, error) {
		rsp, merr := pb.MarshalSuperCatBallHangarExpansionRsp(code, current)
		if merr != nil {
			log.Printf("[SuperCat] HangarExpansion marshal uid=%d err=%v", uid, merr)
			return nil, nil, merr
		}
		return rsp, nil, nil
	}
	times, err := pb.UnmarshalSuperCatBallHangarExpansionReq(reqData)
	if err != nil || times <= 0 {
		log.Printf("[SuperCat] HangarExpansion uid=%d bad req times=%d err=%v", uid, times, err)
		return fail(int32(pb.ErrorEnum_ErrorEnum_SysError))
	}
	if h.cfg == nil {
		return fail(int32(pb.ErrorEnum_ErrorEnum_SysError))
	}
	maximumRow, hasMaximum := h.cfg.GetSystemConfig(superCatBagMaximumSystemID)
	stepRow, hasStep := h.cfg.GetSystemConfig(superCatBagStepSystemID)
	costRow, hasCost := h.cfg.GetSystemConfig(superCatBagCostSystemID)
	if !hasMaximum || !hasStep || !hasCost || maximumRow == nil || stepRow == nil || costRow == nil {
		return fail(int32(pb.Err_ParamError))
	}
	maximum, step, costID := maximumRow.Data1Int(), stepRow.Data1Int(), costRow.Data1Int()
	growth, gerr := config.GetAGGrowth()
	if gerr != nil {
		return fail(int32(pb.Err_ParamError))
	}
	costs, ok := workshopCostList(growth, costID, times)
	if !ok || maximum <= 0 || step <= 0 {
		log.Printf("[SuperCat] HangarExpansion uid=%d cfg invalid max=%d step=%d cost=%d", uid, maximum, step, costID)
		return fail(int32(pb.Err_ParamError))
	}
	failure, size := h.store.CommitSuperCatBagExpansion(uid, times, step, maximum, costs)
	if failure != storage.WorkshopOK {
		log.Printf("[SuperCat] HangarExpansion uid=%d times=%d failure=%d", uid, times, failure)
		return fail(workshopError(failure))
	}
	rsp, merr := pb.MarshalSuperCatBallHangarExpansionRsp(int32(pb.Err_Success), size)
	if merr != nil {
		log.Printf("[SuperCat] HangarExpansion marshal uid=%d err=%v", uid, merr)
		return nil, nil, merr
	}
	delta := &pb.PlayerChangeInfo{Currency: []pb.PlayerChangeReward{{
		DefID:      pb.CoinDiamond,
		Count:      h.store.CurrencyBalance(uid, pb.CoinDiamond),
		UpdateTime: pb.NextSyncUpdateTimeMS(),
	}}}
	return rsp, delta, nil
}
