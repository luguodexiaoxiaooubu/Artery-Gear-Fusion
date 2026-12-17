// 委托生成结构体，公会三族：M17 公会（17001-17042）/ M18 公会Boss（20000-20007）/
// M22 公会战（230000-230099），以及 18001/19000 推广与配置。
package pb

import (
	"log"

	"google.golang.org/protobuf/proto"
)

// 公会族 CmdID 别名（CmdDefine.proto 常量名 CmdEnum_*，类型须为 CmdEnum）。
const (
	Cmd_GuildCreate                CmdEnum = CmdEnum_CmdEnum_GuildCreate                // 17001
	Cmd_GuildQuit                  CmdEnum = CmdEnum_CmdEnum_GuildQuit                  // 17002
	Cmd_GuildDisband               CmdEnum = CmdEnum_CmdEnum_GuildDisband               // 17003
	Cmd_GuildBulletinChange        CmdEnum = CmdEnum_CmdEnum_GuildBulletinChange        // 17004
	Cmd_GuildTick                  CmdEnum = CmdEnum_CmdEnum_GuildTick                  // 17005
	Cmd_GuildPermissionChange      CmdEnum = CmdEnum_CmdEnum_GuildPermissionChange      // 17006
	Cmd_GuildRandomList            CmdEnum = CmdEnum_CmdEnum_GuildRandomList            // 17007
	Cmd_GuildSearch                CmdEnum = CmdEnum_CmdEnum_GuildSearch                // 17008
	Cmd_GuildJoinApply             CmdEnum = CmdEnum_CmdEnum_GuildJoinApply             // 17009
	Cmd_GuildChange                CmdEnum = CmdEnum_CmdEnum_GuildChange                // 17012
	Cmd_GuildGetJoinApplyList      CmdEnum = CmdEnum_CmdEnum_GuildGetJoinApplyList      // 17013
	Cmd_GuildPassJoinApply         CmdEnum = CmdEnum_CmdEnum_GuildPassJoinApply         // 17014
	Cmd_GuildRefuseJoinApply       CmdEnum = CmdEnum_CmdEnum_GuildRefuseJoinApply       // 17015
	Cmd_GuildInviteMeList          CmdEnum = CmdEnum_CmdEnum_GuildInviteMeList          // 17016
	Cmd_GuildPassInviteMe          CmdEnum = CmdEnum_CmdEnum_GuildPassInviteMe          // 17017
	Cmd_GuildRefuseInviteMe        CmdEnum = CmdEnum_CmdEnum_GuildRefuseInviteMe        // 17018
	Cmd_GuildInvitePlayer          CmdEnum = CmdEnum_CmdEnum_GuildInvitePlayer          // 17019
	Cmd_GuildSearchPlayerByNotJoin CmdEnum = CmdEnum_CmdEnum_GuildSearchPlayerByNotJoin // 17020
	Cmd_GuildSign                  CmdEnum = CmdEnum_CmdEnum_GuildSign                  // 17021
	Cmd_GuildBuild                 CmdEnum = CmdEnum_CmdEnum_GuildBuild                 // 17022
	Cmd_GuildSupportList           CmdEnum = CmdEnum_CmdEnum_GuildSupportList           // 17023
	Cmd_GuildSupport               CmdEnum = CmdEnum_CmdEnum_GuildSupport               // 17024
	Cmd_GuildPlayerPush            CmdEnum = CmdEnum_CmdEnum_GuildPlayerPush            // 17027
	Cmd_GuildGetTaskReward         CmdEnum = CmdEnum_CmdEnum_GuildGetTaskReward         // 17029
	Cmd_GuildInitSupport           CmdEnum = CmdEnum_CmdEnum_GuildInitSupport           // 17030
	Cmd_GetGuildInfo               CmdEnum = CmdEnum_CmdEnum_GetGuildInfo               // 17031
	Cmd_GuildTaskList              CmdEnum = CmdEnum_CmdEnum_GuildTaskList              // 17034
	Cmd_GuildRedPointPush          CmdEnum = CmdEnum_CmdEnum_GuildRedPointPush          // 17035
	Cmd_GuildBuildList             CmdEnum = CmdEnum_CmdEnum_GuildBuildList             // 17036
	Cmd_GuildMyApplyList           CmdEnum = CmdEnum_CmdEnum_GuildMyApplyList           // 17037
	Cmd_GuildRevokeMyApply         CmdEnum = CmdEnum_CmdEnum_GuildRevokeMyApply         // 17038
	Cmd_GuildGvgInfoGet            CmdEnum = CmdEnum_CmdEnum_GuildGvgInfoGet            // 17039
	Cmd_GuildInfoGetById           CmdEnum = CmdEnum_CmdEnum_GuildInfoGetById           // 17040
	Cmd_GuildGetUnLockIcon         CmdEnum = CmdEnum_CmdEnum_GuildGetUnLockIcon         // 17041
	Cmd_GuildGetUnLockIconFrame    CmdEnum = CmdEnum_CmdEnum_GuildGetUnLockIconFrame    // 17042

	Cmd_GuildBossMain           CmdEnum = CmdEnum_CmdEnum_GuildBossMain           // 20000
	Cmd_BuyChallengeCount       CmdEnum = CmdEnum_CmdEnum_BuyChallengeCount       // 20001
	Cmd_AbandonBoss             CmdEnum = CmdEnum_CmdEnum_AbandonBoss             // 20002
	Cmd_GuildBossTaskList       CmdEnum = CmdEnum_CmdEnum_GuildBossTaskList       // 20003
	Cmd_GuildBossTaskReward     CmdEnum = CmdEnum_CmdEnum_GuildBossTaskReward     // 20004
	Cmd_GuildBossTaskAllRewards CmdEnum = CmdEnum_CmdEnum_GuildBossTaskAllRewards // 20005
	Cmd_NextGuildBossLog        CmdEnum = CmdEnum_CmdEnum_NextGuildBossLog        // 20006
	Cmd_GuildBossSettleAccounts CmdEnum = CmdEnum_CmdEnum_GuildBossSettleAccounts // 20007

	Cmd_GuildGvgGetInfo             CmdEnum = CmdEnum_CmdEnum_GuildGvgGetInfo             // 230001
	Cmd_GuildGvgChangeFaction       CmdEnum = CmdEnum_CmdEnum_GuildGvgChangeFaction       // 230002
	Cmd_GuildGvgChangePolicy        CmdEnum = CmdEnum_CmdEnum_GuildGvgChangePolicy        // 230003
	Cmd_GuildGvgBattleshipConfig    CmdEnum = CmdEnum_CmdEnum_GuildGvgBattleshipConfig    // 230004
	Cmd_GuildGvgGetBattleshipConfig CmdEnum = CmdEnum_CmdEnum_GuildGvgGetBattleshipConfig // 230005
	Cmd_GuildGvgGetSeasonHonor      CmdEnum = CmdEnum_CmdEnum_GuildGvgGetSeasonHonor      // 230006
	Cmd_GuildGvgGetDefensiveSquad   CmdEnum = CmdEnum_CmdEnum_GuildGvgGetDefensiveSquad   // 230007
	Cmd_GuildGvgDefensiveSquad      CmdEnum = CmdEnum_CmdEnum_GuildGvgDefensiveSquad      // 230008
	Cmd_GuildGvgMemberBattleStatus  CmdEnum = CmdEnum_CmdEnum_GuildGvgMemberBattleStatus  // 230009
	Cmd_GuildGvgRoundsBattleStatus  CmdEnum = CmdEnum_CmdEnum_GuildGvgRoundsBattleStatus  // 230010
	Cmd_GuildGvgSeasonRank          CmdEnum = CmdEnum_CmdEnum_GuildGvgSeasonRank          // 230011
	Cmd_GuildGvgGetConfigPlayerInfo CmdEnum = CmdEnum_CmdEnum_GuildGvgGetConfigPlayerInfo // 230012
	Cmd_GuildGvgPosConfigList       CmdEnum = CmdEnum_CmdEnum_GuildGvgPosConfigList       // 230013
	Cmd_GuildGvgGetBattleLog        CmdEnum = CmdEnum_CmdEnum_GuildGvgGetBattleLog        // 230014
	Cmd_GuildGvgGetAttackSquad      CmdEnum = CmdEnum_CmdEnum_GuildGvgGetAttackSquad      // 230017
	Cmd_GuildGvgChoiceSection       CmdEnum = CmdEnum_CmdEnum_GuildGvgChoiceSection       // 230020
	Cmd_GuildGvgMemberSeasonStatus  CmdEnum = CmdEnum_CmdEnum_GuildGvgMemberSeasonStatus  // 230021
	Cmd_GuildGvgMemberLastStatus    CmdEnum = CmdEnum_CmdEnum_GuildGvgMemberLastStatus    // 230022
	Cmd_GuildGvgSettleAccounts      CmdEnum = CmdEnum_CmdEnum_GuildGvgSettleAccounts      // 230030

	// 同族推广与客户端配置（18001 / 19000 段）：t5 一并承载，避免 t10 再改一次 switch。
	Cmd_ClientConfig CmdEnum = CmdEnum_CmdEnum_ClientConfig // 18001
	Cmd_PickCard     CmdEnum = CmdEnum_CmdEnum_PickCard     // 19004
)

func mustMarshalPartial(msg proto.Message) []byte {
	return marshalProtoPartialOrLog("mustMarshalPartial", msg)
}

func unmarshalPartialOptSub[T any, PT interface {
	*T
	proto.Message
}](raw []byte) PT {
	if len(raw) == 0 {
		return nil
	}
	var m T
	if err := protoUnmarshalPartial.Unmarshal(raw, PT(&m)); err != nil {
		return nil
	}
	return PT(&m)
}

func unmarshalPartialReqSub[T any, PT interface {
	*T
	proto.Message
}](raw []byte) PT {
	var m T
	if len(raw) > 0 {
		if err := protoUnmarshalPartial.Unmarshal(raw, PT(&m)); err != nil {
			log.Printf("[PB] unmarshalPartialReqSub %T failed: %v", PT(&m), err)
		}
	}
	return PT(&m)
}

func unmarshalPartialSliceSub[T any, PT interface {
	*T
	proto.Message
}](raws [][]byte) []PT {
	if len(raws) == 0 {
		return nil
	}
	out := make([]PT, 0, len(raws))
	for _, raw := range raws {
		var m T
		if len(raw) > 0 {
			if err := protoUnmarshalPartial.Unmarshal(raw, PT(&m)); err != nil {
				log.Printf("[PB] unmarshalPartialSliceSub %T failed: %v", PT(&m), err)
				continue
			}
		}
		out = append(out, PT(&m))
	}
	return out
}

// GuildPlayerWire 是 GUILDPLAYER 的线格式载体（字段号见 Guild.proto:1-30）。
type GuildPlayerWire struct {
	UID              int32
	GuildID          int32
	PermissionLevel  int32
	CdTime           int64
	Exp              int64
	StatusGuild      int32
	CbVal            int64
	TotalCbVal       int64
	CbRefreshTime    int64
	BuildIDs         []int32
	BuildRefreshTime int32
	NowSupportNum    int32
	MaxSupportNum    int32
	TodaySupportInit int32
	ChatInfo         []byte // required CHATINFO（handler 侧编码）
}

func guildPlayerWireToProto(w *GuildPlayerWire) *GuildPlayer {
	if w == nil {
		w = &GuildPlayerWire{}
	}
	return &GuildPlayer{
		Uid:              proto.Int32(w.UID),
		GuildId:          proto.Int32(w.GuildID),
		PermissionLevel:  proto.Int32(w.PermissionLevel),
		CdTime:           proto.Int64(w.CdTime),
		Exp:              proto.Int64(w.Exp),
		StatusGuild:      proto.Int32(w.StatusGuild),
		CbVal:            proto.Int64(w.CbVal),
		TotalCbVal:       proto.Int64(w.TotalCbVal),
		CbRefreshTime:    proto.Int64(w.CbRefreshTime),
		BuildIds:         w.BuildIDs,
		BuildRefreshTime: proto.Int32(w.BuildRefreshTime),
		NowSupportNum:    proto.Int32(w.NowSupportNum),
		Info:             unmarshalPartialOptSub[ChatInfo](w.ChatInfo),
		MaxSupportNum:    proto.Int32(w.MaxSupportNum),
		TodaySupportInit: proto.Int32(w.TodaySupportInit),
	}
}

// MarshalGuildPlayer 编码 GUILDPLAYER（15 个 required 全写）。
func MarshalGuildPlayer(w *GuildPlayerWire) []byte {
	return mustMarshalPartial(guildPlayerWireToProto(w))
}

// GuildInfoWire 是 GUILDINFO 的线格式载体（22 个字段）。
type GuildInfoWire struct {
	ID               int32
	Name             string
	Badge            int32
	Border           int32
	NowNum           int32
	MaxNum           int32
	Level            int32
	Exp              int64
	Bulletin         string
	Introduction     string
	JoinLevel        int32
	JoinReview       int32
	President        *GuildPlayerWire
	SignRefreshTime  int64
	YesterdaySignNum int32
	SignNum          int32
	CbVal            int64
	TotalCbVal       int64
	CbRefreshTime    int64
	UserInfos        []*GuildPlayerWire
	UpLevelExp       int64
	FreeInfos        []int32 // field22：客户端 GUILDINFO.freeInfos = repeated int32（Guild_pb.lua:677-684）
}

// MarshalGuildInfo 编码 GUILDINFO（所有 required 字段全写）。
func MarshalGuildInfo(w *GuildInfoWire) []byte {
	if w == nil {
		w = &GuildInfoWire{}
	}
	var users []*GuildPlayer
	for _, u := range w.UserInfos {
		if u != nil {
			users = append(users, guildPlayerWireToProto(u))
		}
	}
	return mustMarshalPartial(&GuildInfo{
		Id:               proto.Int32(w.ID),
		Name:             proto.String(w.Name),
		Badge:            proto.Int32(w.Badge),
		Border:           proto.Int32(w.Border),
		NowNum:           proto.Int32(w.NowNum),
		MaxNum:           proto.Int32(w.MaxNum),
		Level:            proto.Int32(w.Level),
		Exp:              proto.Int64(w.Exp),
		Bulletin:         proto.String(w.Bulletin),
		Introduction:     proto.String(w.Introduction),
		JoinLevel:        proto.Int32(w.JoinLevel),
		JoinReview:       proto.Int32(w.JoinReview),
		President:        guildPlayerWireToProto(w.President),
		SignRefreshTime:  proto.Int64(w.SignRefreshTime),
		YesterdaySignNum: proto.Int32(w.YesterdaySignNum),
		SignNum:          proto.Int32(w.SignNum),
		CbVal:            proto.Int64(w.CbVal),
		TotalCbVal:       proto.Int64(w.TotalCbVal),
		CbRefreshTime:    proto.Int64(w.CbRefreshTime),
		UserInfos:        users,
		UpLevelExp:       proto.Int64(w.UpLevelExp),
		FreeInfos:        w.FreeInfos,
	})
}

// GuildSupportInfoWire 是 GUILDSUPPORTINFO 的线格式载体（Guild.proto:31-42）。
type GuildSupportInfoWire struct {
	ID               int32
	GuildID          int32
	GuildPlayer      *GuildPlayerWire
	SupportExclID    int32
	SingleSupportNum int32
	SupportNum       int32
	SupportMaxNum    int32
	State            int32
	ReceivedNum      int32
}

func MarshalGuildSupportInfo(w *GuildSupportInfoWire) []byte {
	if w == nil {
		w = &GuildSupportInfoWire{}
	}
	return mustMarshalPartial(&GuildSupportInfo{
		Id:                 proto.Int32(w.ID),
		GuildId:            proto.Int32(w.GuildID),
		GuildPlayer:        guildPlayerWireToProto(w.GuildPlayer),
		GuildSupportExclId: proto.Int32(w.SupportExclID),
		SingleSupportNum:   proto.Int32(w.SingleSupportNum),
		SupportNum:         proto.Int32(w.SupportNum),
		SupportMaxNum:      proto.Int32(w.SupportMaxNum),
		State:              proto.Int32(w.State),
		ReceivedNum:        proto.Int32(w.ReceivedNum),
	})
}

// GuildTaskInfoWire 是 GUILDTASKINFO 的线格式载体（Guild.proto:44-50）。
type GuildTaskInfoWire struct {
	TaskID      int32
	State       int32
	CurSchedule int32
	MaxSchedule int32
	RefreshTime int64
}

func MarshalGuildTaskInfo(w *GuildTaskInfoWire) []byte {
	if w == nil {
		w = &GuildTaskInfoWire{}
	}
	return mustMarshalPartial(&GuildTaskInfo{
		TaskId:      proto.Int32(w.TaskID),
		State:       proto.Int32(w.State),
		CurSchedule: proto.Int32(w.CurSchedule),
		MaxSchedule: proto.Int32(w.MaxSchedule),
		RefreshTime: proto.Int64(w.RefreshTime),
	})
}

// GuildIconWire 是 GUILDICON 的线格式载体（Guild.proto:52-57）。
type GuildIconWire struct {
	ID       int32
	IsUnLock bool
	IsShow   bool
}

func MarshalGuildIcon(w *GuildIconWire) []byte {
	if w == nil {
		w = &GuildIconWire{}
	}
	return mustMarshalPartial(&GuildIcon{
		Id:       proto.Int32(w.ID),
		IsUnLock: proto.Bool(w.IsUnLock),
		IsShow:   proto.Bool(w.IsShow),
	})
}

// ---- M18 GuildBoss 线格式载体 ----

type GuildBossInfoWire struct {
	TableID    int32
	IsLock     bool
	IsComplete bool
	RemainHP   int64
	RemainTime int64
	LockAG     []int32
	LockEquip  []int32
}

func guildBossInfoWireToProto(w *GuildBossInfoWire) *GuildBossInfo {
	if w == nil {
		w = &GuildBossInfoWire{}
	}
	return &GuildBossInfo{
		TableId:    proto.Int32(w.TableID),
		IsLock:     proto.Bool(w.IsLock),
		IsComplete: proto.Bool(w.IsComplete),
		RemainHP:   proto.Int32(int32(w.RemainHP)),
		RemainTime: proto.Int32(int32(w.RemainTime)),
		LockAG:     w.LockAG,
		LockEquip:  w.LockEquip,
	}
}

func MarshalGuildBossInfo(w *GuildBossInfoWire) []byte {
	return mustMarshalPartial(guildBossInfoWireToProto(w))
}

type GuildBossTaskInfoWire struct {
	TaskID          int32
	State           int32
	CurSchedule     int32
	MaxSchedule     int32
	FirstKillPlayer string
}

func guildBossTaskInfoWireToProto(w *GuildBossTaskInfoWire) *GuildBossTaskInfo {
	if w == nil {
		w = &GuildBossTaskInfoWire{}
	}
	out := &GuildBossTaskInfo{
		TaskId:      proto.Int32(w.TaskID),
		State:       GuildBossTaskEnum(w.State).Enum(),
		CurSchedule: proto.Int32(w.CurSchedule),
		MaxSchedule: proto.Int32(w.MaxSchedule),
	}
	if w.FirstKillPlayer != "" {
		out.FirstKillPlayer = proto.String(w.FirstKillPlayer)
	}
	return out
}

func MarshalGuildBossTaskInfo(w *GuildBossTaskInfoWire) []byte {
	return mustMarshalPartial(guildBossTaskInfoWireToProto(w))
}

type GuildBossLogWire struct {
	UserName string
	BossID   int32
	First    bool
	KillTime int64
}

func MarshalGuildBossLog(w *GuildBossLogWire) []byte {
	if w == nil {
		w = &GuildBossLogWire{}
	}
	return mustMarshalPartial(&GuildBossLog{
		UserName: proto.String(w.UserName),
		BossId:   proto.Int32(w.BossID),
		First:    proto.Bool(w.First),
		KillTime: proto.Int32(int32(w.KillTime)),
	})
}

type GuildBossMainInfoWire struct {
	ActivityID  int32
	FreeCount   int32
	RefreshTime int64
	PayCount    int32
	BuyCount    int32
	BossInfos   []*GuildBossInfoWire
	EndTime     int64
	TaskInfos   []*GuildBossTaskInfoWire
}

func MarshalGuildBossMainInfo(w *GuildBossMainInfoWire) []byte {
	if w == nil {
		w = &GuildBossMainInfoWire{}
	}
	var bosses []*GuildBossInfo
	for _, bi := range w.BossInfos {
		if bi != nil {
			bosses = append(bosses, guildBossInfoWireToProto(bi))
		}
	}
	var tasks []*GuildBossTaskInfo
	for _, ti := range w.TaskInfos {
		if ti != nil {
			tasks = append(tasks, guildBossTaskInfoWireToProto(ti))
		}
	}
	return mustMarshalPartial(&GuildBossMainInfo{
		ActivityId:  proto.Int32(w.ActivityID),
		FreeCount:   proto.Int32(w.FreeCount),
		RefreshTime: proto.Int32(int32(w.RefreshTime)),
		PayCount:    proto.Int32(w.PayCount),
		BuyCount:    proto.Int32(w.BuyCount),
		BossInfo:    bosses,
		EndTime:     proto.Int32(int32(w.EndTime)),
		TaskInfo:    tasks,
	})
}

// ---- M22 GuildGvg 线格式载体 ----

type GvgInfoWire struct {
	ID               int32
	Name             string
	Badge            int32
	Border           int32
	Level            int32
	Score            int32
	Faction          int32
	Policy           string // GUILDGVGINFO.policy:8 是 string（客户端存策略文本/枚举名）
	UpdatePolicyInfo []byte // optional CHATINFO（updatePolicyPlayer:9）
	Rank             int32
	SeasonScore      int32
	AttackMaxNum     int32
	AttackNum        int32
	PosConfigMaxNum  int32
	PosConfigNum     int32
	MyAttackNum      int32
}

func MarshalGvgInfo(w *GvgInfoWire) []byte {
	if w == nil {
		w = &GvgInfoWire{}
	}
	return mustMarshalPartial(&GuildGvgInfo{
		Id:                 proto.Int32(w.ID),
		Name:               proto.String(w.Name),
		Badge:              proto.Int32(w.Badge),
		Border:             proto.Int32(w.Border),
		Level:              proto.Int32(w.Level),
		Score:              proto.Int32(w.Score),
		Faction:            proto.Int32(w.Faction),
		Policy:             proto.String(w.Policy),
		UpdatePolicyPlayer: unmarshalPartialOptSub[ChatInfo](w.UpdatePolicyInfo),
		Rank:               proto.Int32(w.Rank),
		SeasonScore:        proto.Int32(w.SeasonScore),
		AttackMaxNum:       proto.Int32(w.AttackMaxNum),
		AttackNum:          proto.Int32(w.AttackNum),
		PosConfigMaxNum:    proto.Int32(w.PosConfigMaxNum),
		PosConfigNum:       proto.Int32(w.PosConfigNum),
		MyAttackNum:        proto.Int32(w.MyAttackNum),
	})
}

type GvgMeetInfoWire struct {
	MeetID       int32
	MeetName     string
	StartGvgTime int64
	EndGvgTime   int64
}

func MarshalGvgMeetInfo(w *GvgMeetInfoWire) []byte {
	if w == nil {
		w = &GvgMeetInfoWire{}
	}
	return mustMarshalPartial(&GuildGvgMeetInfo{
		MeetId:       proto.Int32(w.MeetID),
		MeetName:     proto.String(w.MeetName),
		StartGvgTime: proto.Int32(int32(w.StartGvgTime)),
		EndGvgTime:   proto.Int32(int32(w.EndGvgTime)),
	})
}

type GvgSeasonInfoWire struct {
	SeasonID       int32
	SeasonName     string
	StartTime      int64
	EndTime        int64
	LastSeasonInfo []byte // optional GUILDGVGSEASONINFO（自嵌套，回显上一赛季）
}

func MarshalGvgSeasonInfo(w *GvgSeasonInfoWire) []byte {
	if w == nil {
		w = &GvgSeasonInfoWire{}
	}
	return mustMarshalPartial(&GuildGvgSeasonInfo{
		SeasonId:       proto.Int32(w.SeasonID),
		SeasonName:     proto.String(w.SeasonName),
		StartTime:      proto.Int32(int32(w.StartTime)),
		EndTime:        proto.Int32(int32(w.EndTime)),
		LastSeasonInfo: unmarshalPartialOptSub[GuildGvgSeasonInfo](w.LastSeasonInfo),
	})
}

type GvgMemberStatusWire struct {
	ChatInfo        []byte // required CHATINFO
	Position        int32
	Blood           int32
	DefendWin       int32
	DefendLose      int32
	DefendEven      int32
	AttackWin       int32
	AttackLose      int32
	AttackEven      int32
	Attacks         int32
	PermissionLevel int32
}

func MarshalGvgMemberStatus(w *GvgMemberStatusWire) []byte {
	if w == nil {
		w = &GvgMemberStatusWire{}
	}
	return mustMarshalPartial(&GuildGvgMemberBattleStatusInfo{
		ChatInfo:        unmarshalPartialReqSub[ChatInfo](w.ChatInfo),
		Position:        proto.Int32(w.Position),
		Blood:           proto.Int32(w.Blood),
		DefendWin:       proto.Int32(w.DefendWin),
		DefendLose:      proto.Int32(w.DefendLose),
		DefendEven:      proto.Int32(w.DefendEven),
		AttackWin:       proto.Int32(w.AttackWin),
		AttackLose:      proto.Int32(w.AttackLose),
		AttackEven:      proto.Int32(w.AttackEven),
		Attacks:         proto.Int32(w.Attacks),
		PermissionLevel: proto.Int32(w.PermissionLevel),
	})
}

type GvgBattleshipWire struct {
	Position    int32
	Blood       int32
	ChatInfo    []byte
	UID         int32
	AttackInfos [][]byte // repeated CHATINFO
	AttackedNum int32
	Raw         []byte // 原始载荷（配置写入时保存，回显优先用它）
}

func MarshalGvgBattleship(w *GvgBattleshipWire) []byte {
	if w == nil {
		w = &GvgBattleshipWire{}
	}
	if len(w.Raw) > 0 {
		return w.Raw
	}
	return mustMarshalPartial(&GuildGvgBattleshipInfo{
		Position:        proto.Int32(w.Position),
		Blood:           proto.Int32(w.Blood),
		ChatInfo:        unmarshalPartialReqSub[ChatInfo](w.ChatInfo),
		Uid:             proto.Int32(w.UID),
		AttackChatInfos: unmarshalPartialSliceSub[ChatInfo](w.AttackInfos),
		AttackedNum:     proto.Int32(w.AttackedNum),
	})
}

type GvgPosConfigWire struct {
	ChatInfo      []byte
	Position      int32
	ArmorGirlSet1 [][]byte // repeated ARMORGIRLFORMATION
	ArmorGirlSet2 [][]byte
}

func MarshalGvgPosConfig(w *GvgPosConfigWire) []byte {
	if w == nil {
		w = &GvgPosConfigWire{}
	}
	return mustMarshalPartial(&GuildGvgPlayerPosConfig{
		ChatInfo:      unmarshalPartialReqSub[ChatInfo](w.ChatInfo),
		Position:      proto.Int32(w.Position),
		ArmorGirlSet1: unmarshalPartialSliceSub[GvgArmorGirlInfo](w.ArmorGirlSet1),
		ArmorGirlSet2: unmarshalPartialSliceSub[GvgArmorGirlInfo](w.ArmorGirlSet2),
	})
}

type GvgBattleLogWire struct {
	WinType  int32
	SeasonID int32
	Rounds   int32
	Guild1   []byte // required GUILDGVGINFO
	Guild2   []byte // required GUILDGVGINFO
}

func MarshalGvgBattleLog(w *GvgBattleLogWire) []byte {
	if w == nil {
		w = &GvgBattleLogWire{}
	}
	return mustMarshalPartial(&GuildGvgBattleLog{
		WinType:  proto.Int32(w.WinType),
		SeasonId: proto.Int32(w.SeasonID),
		Rounds:   proto.Int32(w.Rounds),
		Guild1:   unmarshalPartialReqSub[GuildGvgInfo](w.Guild1),
		Guild2:   unmarshalPartialReqSub[GuildGvgInfo](w.Guild2),
	})
}

type GvgSeasonHonorInfoWire struct {
	SeasonID int32
	Rank     int32
	Score    int32
	GuildID  int32
	Area     string // GUILDGVGSEASONHONORINFO.area:5 是 string（战区名）
	Name     string
	Badge    int32
	Border   int32
}

func gvgSeasonHonorInfoWireToProto(w *GvgSeasonHonorInfoWire) *GuildGvgSeasonHonorInfo {
	if w == nil {
		w = &GvgSeasonHonorInfoWire{}
	}
	return &GuildGvgSeasonHonorInfo{
		SeasonId: proto.Int32(w.SeasonID),
		Rank:     proto.Int32(w.Rank),
		Score:    proto.Int32(w.Score),
		GuildId:  proto.Int32(w.GuildID),
		Area:     proto.String(w.Area),
		Name:     proto.String(w.Name),
		Badge:    proto.Int32(w.Badge),
		Border:   proto.Int32(w.Border),
	}
}

func MarshalGvgSeasonHonor(seasonID int32, infos []*GvgSeasonHonorInfoWire) []byte {
	var list []*GuildGvgSeasonHonorInfo
	for _, i := range infos {
		if i != nil {
			list = append(list, gvgSeasonHonorInfoWireToProto(i))
		}
	}
	return mustMarshalPartial(&GuildGvgSeasonHonor{
		SeasonId: proto.Int32(seasonID),
		Info:     list,
	})
}

// ---- M23 Promotion（19001-19006）线格式载体 ----

type CardWire struct {
	Position int32
	RewardID int32
	Count    int32
	Type     int32
}

func cardWireToProto(w *CardWire) *Card {
	if w == nil {
		w = &CardWire{}
	}
	return &Card{
		Position: proto.Int32(w.Position),
		RewardId: proto.Int32(w.RewardID),
		Count:    proto.Int32(w.Count),
		Type:     proto.Int32(w.Type),
	}
}

type CardGroupWire struct {
	GroupID  int32
	Cards    []*CardWire
	Type     int32
	Status   int32
	LastPick int32
}

func cardGroupWireToProto(w *CardGroupWire) *CardGroup {
	if w == nil {
		w = &CardGroupWire{}
	}
	var cards []*Card
	for _, c := range w.Cards {
		if c != nil {
			cards = append(cards, cardWireToProto(c))
		}
	}
	return &CardGroup{
		GroupId:  proto.Int32(w.GroupID),
		Card:     cards,
		Type:     proto.Int32(w.Type),
		Status:   proto.Int32(w.Status),
		LastPick: proto.Bool(w.LastPick != 0),
	}
}

type CardPromotionWire struct {
	ID     int32
	Groups []*CardGroupWire
}

func MarshalCardPromotion(w *CardPromotionWire) []byte {
	if w == nil {
		w = &CardPromotionWire{}
	}
	var groups []*CardGroup
	for _, g := range w.Groups {
		if g != nil {
			groups = append(groups, cardGroupWireToProto(g))
		}
	}
	return mustMarshalPartial(&CardPromotion{
		Id:    proto.Int32(w.ID),
		Group: groups,
	})
}

// ---- M22 补全（230017 / 230021 / 230022 / 230030）----

type GvgMemberSeasonStatusWire struct {
	Season int32
	Infos  [][]byte // repeated GUILDGVGMEMBERBATTLESTATUSINFO（已编码）
}

func MarshalGvgMemberSeasonStatus(w *GvgMemberSeasonStatusWire) []byte {
	if w == nil {
		w = &GvgMemberSeasonStatusWire{}
	}
	return mustMarshalPartial(&GuildGvgGetMemberSeasonStatusInfo{
		Season: proto.Int32(w.Season),
		Infos:  unmarshalPartialSliceSub[GuildGvgMemberBattleStatusInfo](w.Infos),
	})
}

type GvgSeasonRewardWire struct {
	SeasonID   int32
	Icons      []int32
	IconFrames []int32
	Rank       int32
}

func MarshalGvgSeasonReward(w *GvgSeasonRewardWire) []byte {
	if w == nil {
		w = &GvgSeasonRewardWire{}
	}
	return mustMarshalPartial(&GuildGvgSeasonRewardInfo{
		SeasonId:  proto.Int32(w.SeasonID),
		Icon:      w.Icons,
		IconFrame: w.IconFrames,
		Rank:      proto.Int32(w.Rank),
	})
}

type GvgRoundRewardWire struct {
	WinEnum     int32
	RoundReward [][]byte // repeated REWARD（已编码）
}

func MarshalGvgRoundReward(w *GvgRoundRewardWire) []byte {
	if w == nil {
		w = &GvgRoundRewardWire{}
	}
	return mustMarshalPartial(&GuildGvgRoundRewardInfo{
		WinEnum:     GuildGvgBattleWinEnum(w.WinEnum).Enum(),
		RoundReward: unmarshalPartialSliceSub[REWARD](w.RoundReward),
	})
}

type GvgPlayerInfoWire struct {
	ChatInfo   []byte
	MemberInfo []byte   // GUILDGVGMEMBERBATTLESTATUSINFO
	Set1       [][]byte // repeated GVGARMORGIRLINFO
	Set2       [][]byte
	BattleInfo [][]byte
}

func MarshalGvgPlayerInfo(w *GvgPlayerInfoWire) []byte {
	if w == nil {
		w = &GvgPlayerInfoWire{}
	}
	return mustMarshalPartial(&GuildGvgPlayerInfo{
		ChatInfo:      unmarshalPartialReqSub[ChatInfo](w.ChatInfo),
		MemberInfo:    unmarshalPartialReqSub[GuildGvgMemberBattleStatusInfo](w.MemberInfo),
		ArmorGirlSet1: unmarshalPartialSliceSub[GvgArmorGirlInfo](w.Set1),
		ArmorGirlSet2: unmarshalPartialSliceSub[GvgArmorGirlInfo](w.Set2),
		BattleInfo:    unmarshalPartialSliceSub[GuildGvgRoundsBattleStatusInfo](w.BattleInfo),
	})
}

// GvgRoundsBattleStatusWire 是 GUILDGVGROUNDSBATTLESTATUSINFO 的线格式载体
// （230010 战况页）。required 字段全部强制写出，repeated AG 明细可空。
type GvgRoundsBattleStatusWire struct {
	MyChatInfo     []byte
	EnemyChatInfo  []byte
	WinType        int32
	Battle1        int32
	Battle2        int32
	AttackOrDefend int32
	BattleTime     int32
}

func MarshalGvgRoundsBattleStatus(w *GvgRoundsBattleStatusWire) []byte {
	if w == nil {
		w = &GvgRoundsBattleStatusWire{}
	}
	return mustMarshalPartial(&GuildGvgRoundsBattleStatusInfo{
		MyChatInfo:     unmarshalPartialReqSub[ChatInfo](w.MyChatInfo),
		EnemyChatInfo:  unmarshalPartialReqSub[ChatInfo](w.EnemyChatInfo),
		WinType:        proto.Int32(w.WinType),
		Battle1:        proto.Int32(w.Battle1),
		Battle2:        proto.Int32(w.Battle2),
		AttackOrDefend: proto.Int32(w.AttackOrDefend),
		BattleTime:     proto.Int32(w.BattleTime),
	})
}
