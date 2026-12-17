// Cmd 12003 / 12000 活动/签到协议包装，内部委托 Activity.pb.go / PveAndTask.pb.go。
package pb

import (
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"
)

// ActivityTaskInfo == Msg.proto TaskInfo（Activity 族专用口径）
type ActivityTaskInfo struct {
	TaskID      int32 // field 1
	CurSchedule int32 // field 2
	MaxSchedule int32 // field 3
	State       int32 // field 4
	Time        int32 // field 5
	Type        int32 // field 6
	OpenTime    int32 // field 7
}

// ActivityStarInfo == Msg.proto StarInfo
type ActivityStarInfo struct {
	TaskID int32 // field 1
	Num    int32 // field 2
}

// ActivityChestInfo == Msg.proto ChestInfo（注意 proto 定义里没有 field 2）
type ActivityChestInfo struct {
	ChestID int32 // field 1
	State   int32 // field 3
}

// ActivitySection == Activity.proto ACTIVITYSECTION
type ActivitySection struct {
	ID          int32               // field 1
	State       int32               // field 2
	BossHP      int32               // field 3
	Tasks       []int32             // field 4 repeated
	Stars       []*ActivityStarInfo // field 5 repeated
	Times       int32               // field 6
	BuyTimes    int32               // field 7
	BossHPSet   bool                // field 3 presence
	TimesSet    bool                // field 6 presence
	BuyTimesSet bool                // field 7 presence
}

// ActivitySectionGroup == Activity.proto ACTIVITYSECTIONGROUP
type ActivitySectionGroup struct {
	ID              int32                // field 1
	ActivitySection []*ActivitySection   // field 2 repeated
	LastSectionID   int32                // field 3
	Chests          []*ActivityChestInfo // field 4 repeated
}

// ActivityChapter == Activity.proto ACTIVITYCHAPTER
type ActivityChapter struct {
	ID                 int32                   // field 1
	Section            []*ActivitySectionGroup // field 2 repeated
	LastSectionGroupID int32                   // field 3
	Type               int32                   // field 4
	State              int32                   // field 5
}

// ActivityGroup == Activity.proto ACTIVITYGROUP
type ActivityGroup struct {
	ID                       int32               // field 1
	Chapter                  []*ActivityChapter  // field 2 repeated
	ActivityDailyTask        []*ActivityTaskInfo // field 3 repeated
	ActivityAchievement      []*ActivityTaskInfo // field 4 repeated
	JigsawInfo               *JigsawInfo         // field 7 optional
	LevelGame                *LevelGameInfo      // field 8 optional
	Sandbox                  *Sandbox            // field 9 optional
	PointRank                []*PointRank        // field 10 repeated
	GlobalBossRedPoint       bool                // field 11
	GlobalBossRewardRedPoint bool                // field 12
	GlobalBossRedPointSet    bool                // field 11 presence
	GlobalBossRewardSet      bool                // field 12 presence
}

// GetActivityReq == Activity.proto GetActivity
type GetActivityReq struct {
	ID int32 // field 1
}

// GetActivityRsp == Activity.proto GetActivity_S2C
type GetActivityRsp struct {
	ErrorCode int32          // field 1
	Activity  *ActivityGroup // field 2（语义上必填）
}

func MarshalGetActivityReq(req *GetActivityReq) ([]byte, error) {
	if req == nil {
		return nil, errors.New("nil GetActivityReq")
	}
	return proto.Marshal(&GetActivity{Id: proto.Int32(req.ID)})
}

func UnmarshalGetActivityReq(data []byte) (*GetActivityReq, error) {
	var m GetActivity
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &GetActivityReq{ID: m.GetId()}, nil
}

func activityTaskInfoToProto(t *ActivityTaskInfo) (*TaskInfo, error) {
	if t == nil {
		return nil, errors.New("nil ActivityTaskInfo")
	}
	return &TaskInfo{
		TaskId:      proto.Int32(t.TaskID),
		CurSchedule: proto.Int32(t.CurSchedule),
		MaxSchedule: proto.Int32(t.MaxSchedule),
		State:       proto.Int32(t.State),
		Time:        proto.Int32(t.Time),
		Type:        proto.Int32(t.Type),
		OpenTime:    proto.Int32(t.OpenTime),
	}, nil
}

func activityTaskInfoFromProto(t *TaskInfo) *ActivityTaskInfo {
	if t == nil {
		return &ActivityTaskInfo{}
	}
	return &ActivityTaskInfo{
		TaskID:      t.GetTaskId(),
		CurSchedule: t.GetCurSchedule(),
		MaxSchedule: t.GetMaxSchedule(),
		State:       t.GetState(),
		Time:        t.GetTime(),
		Type:        t.GetType(),
		OpenTime:    t.GetOpenTime(),
	}
}

func activityStarInfoToProto(s *ActivityStarInfo) (*StarInfo, error) {
	if s == nil {
		return nil, errors.New("nil ActivityStarInfo")
	}
	return &StarInfo{
		TaskId: proto.Int32(s.TaskID),
		Num:    proto.Int32(s.Num),
	}, nil
}

func activityStarInfoFromProto(s *StarInfo) *ActivityStarInfo {
	if s == nil {
		return &ActivityStarInfo{}
	}
	return &ActivityStarInfo{
		TaskID: s.GetTaskId(),
		Num:    s.GetNum(),
	}
}

func activityChestInfoToProto(c *ActivityChestInfo) (*ChestInfo, error) {
	if c == nil {
		return nil, errors.New("nil ActivityChestInfo")
	}
	return &ChestInfo{
		ChestId: proto.Int32(c.ChestID),
		State:   proto.Int32(c.State),
	}, nil
}

func activityChestInfoFromProto(c *ChestInfo) *ActivityChestInfo {
	if c == nil {
		return &ActivityChestInfo{}
	}
	return &ActivityChestInfo{
		ChestID: c.GetChestId(),
		State:   c.GetState(),
	}
}

func activitySectionToProto(s *ActivitySection) (*PBActivitySection, error) {
	if s == nil {
		return nil, errors.New("nil ActivitySection")
	}
	out := &PBActivitySection{
		Id:    proto.Int32(s.ID),
		State: proto.Int32(s.State),
		Tasks: s.Tasks,
	}
	if s.BossHPSet {
		out.BossHp = proto.Int32(s.BossHP)
	}
	for _, st := range s.Stars {
		ps, err := activityStarInfoToProto(st)
		if err != nil {
			return nil, err
		}
		out.Stars = append(out.Stars, ps)
	}
	if s.TimesSet {
		out.Times = proto.Int32(s.Times)
	}
	if s.BuyTimesSet {
		out.BuyTimes = proto.Int32(s.BuyTimes)
	}
	return out, nil
}

func activitySectionFromProto(s *PBActivitySection) *ActivitySection {
	if s == nil {
		return &ActivitySection{}
	}
	out := &ActivitySection{
		ID:    s.GetId(),
		State: s.GetState(),
		Tasks: s.GetTasks(),
	}
	if s.BossHp != nil {
		out.BossHP, out.BossHPSet = *s.BossHp, true
	}
	for _, st := range s.GetStars() {
		out.Stars = append(out.Stars, activityStarInfoFromProto(st))
	}
	if s.Times != nil {
		out.Times, out.TimesSet = *s.Times, true
	}
	if s.BuyTimes != nil {
		out.BuyTimes, out.BuyTimesSet = *s.BuyTimes, true
	}
	return out
}

func activitySectionGroupToProto(g *ActivitySectionGroup) (*PBActivitySectionGroup, error) {
	if g == nil {
		return nil, errors.New("nil ActivitySectionGroup")
	}
	out := &PBActivitySectionGroup{
		Id:            proto.Int32(g.ID),
		LastSectionId: proto.Int32(g.LastSectionID),
	}
	for _, sec := range g.ActivitySection {
		ps, err := activitySectionToProto(sec)
		if err != nil {
			return nil, err
		}
		out.ActivitySection = append(out.ActivitySection, ps)
	}
	for _, c := range g.Chests {
		pc, err := activityChestInfoToProto(c)
		if err != nil {
			return nil, err
		}
		out.Chests = append(out.Chests, pc)
	}
	return out, nil
}

func activitySectionGroupFromProto(g *PBActivitySectionGroup) *ActivitySectionGroup {
	if g == nil {
		return &ActivitySectionGroup{}
	}
	out := &ActivitySectionGroup{
		ID:            g.GetId(),
		LastSectionID: g.GetLastSectionId(),
	}
	for _, sec := range g.GetActivitySection() {
		out.ActivitySection = append(out.ActivitySection, activitySectionFromProto(sec))
	}
	for _, c := range g.GetChests() {
		out.Chests = append(out.Chests, activityChestInfoFromProto(c))
	}
	return out
}

func activityChapterToProto(c *ActivityChapter) (*PBActivityChapter, error) {
	if c == nil {
		return nil, errors.New("nil ActivityChapter")
	}
	out := &PBActivityChapter{
		Id:                 proto.Int32(c.ID),
		LastSectionGroupId: proto.Int32(c.LastSectionGroupID),
		Type:               proto.Int32(c.Type),
		State:              proto.Int32(c.State),
	}
	for _, grp := range c.Section {
		pg, err := activitySectionGroupToProto(grp)
		if err != nil {
			return nil, err
		}
		out.Section = append(out.Section, pg)
	}
	return out, nil
}

func activityChapterFromProto(c *PBActivityChapter) *ActivityChapter {
	if c == nil {
		return &ActivityChapter{}
	}
	out := &ActivityChapter{
		ID:                 c.GetId(),
		LastSectionGroupID: c.GetLastSectionGroupId(),
		Type:               c.GetType(),
		State:              c.GetState(),
	}
	for _, grp := range c.GetSection() {
		out.Section = append(out.Section, activitySectionGroupFromProto(grp))
	}
	return out
}

func activityGroupToProto(g *ActivityGroup) (*PBActivityGroup, error) {
	if g == nil {
		return nil, errors.New("nil ActivityGroup")
	}
	out := &PBActivityGroup{
		Id: proto.Int32(g.ID),
	}
	for _, ch := range g.Chapter {
		pc, err := activityChapterToProto(ch)
		if err != nil {
			return nil, err
		}
		out.Chapter = append(out.Chapter, pc)
	}
	for _, t := range g.ActivityDailyTask {
		pt, err := activityTaskInfoToProto(t)
		if err != nil {
			return nil, err
		}
		out.ActivityDailyTask = append(out.ActivityDailyTask, pt)
	}
	for _, t := range g.ActivityAchievement {
		pt, err := activityTaskInfoToProto(t)
		if err != nil {
			return nil, err
		}
		out.ActivityAchievement = append(out.ActivityAchievement, pt)
	}
	out.JigsawInfo = g.JigsawInfo
	out.LevelGame = g.LevelGame
	out.Sandbox = g.Sandbox
	out.PointRank = g.PointRank
	if g.GlobalBossRedPointSet {
		out.GlobalBossRedPoint = proto.Bool(g.GlobalBossRedPoint)
	}
	if g.GlobalBossRewardSet {
		out.GlobalBossRewardRedPoint = proto.Bool(g.GlobalBossRewardRedPoint)
	}
	return out, nil
}

func activityGroupFromProto(g *PBActivityGroup) *ActivityGroup {
	if g == nil {
		return &ActivityGroup{}
	}
	out := &ActivityGroup{
		ID:         g.GetId(),
		JigsawInfo: g.GetJigsawInfo(),
		LevelGame:  g.GetLevelGame(),
		Sandbox:    g.GetSandbox(),
		PointRank:  g.GetPointRank(),
	}
	for _, ch := range g.GetChapter() {
		out.Chapter = append(out.Chapter, activityChapterFromProto(ch))
	}
	for _, t := range g.GetActivityDailyTask() {
		out.ActivityDailyTask = append(out.ActivityDailyTask, activityTaskInfoFromProto(t))
	}
	for _, t := range g.GetActivityAchievement() {
		out.ActivityAchievement = append(out.ActivityAchievement, activityTaskInfoFromProto(t))
	}
	if g.GlobalBossRedPoint != nil {
		out.GlobalBossRedPoint, out.GlobalBossRedPointSet = *g.GlobalBossRedPoint, true
	}
	if g.GlobalBossRewardRedPoint != nil {
		out.GlobalBossRewardRedPoint, out.GlobalBossRewardSet = *g.GlobalBossRewardRedPoint, true
	}
	return out
}

// MarshalGetActivityRsp 编码 12003 回包。
func MarshalGetActivityRsp(rsp *GetActivityRsp) ([]byte, error) {
	if rsp == nil {
		return nil, errors.New("nil GetActivityRsp")
	}
	msg := &GetActivity_S2C{
		ErrorCode: proto.Int32(rsp.ErrorCode),
	}
	if rsp.Activity != nil {
		act, err := activityGroupToProto(rsp.Activity)
		if err != nil {
			return nil, fmt.Errorf("marshal ActivityGroup: %w", err)
		}
		msg.Activity = act
	}
	return proto.Marshal(msg)
}

// UnmarshalGetActivityRsp 解码 12003 回包。
func UnmarshalGetActivityRsp(data []byte) (*GetActivityRsp, error) {
	var m GetActivity_S2C
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	rsp := &GetActivityRsp{
		ErrorCode: m.GetErrorCode(),
	}
	if m.Activity != nil {
		rsp.Activity = activityGroupFromProto(m.Activity)
	}
	return rsp, nil
}

// SignReq == Activity.proto Sign
type SignReq struct {
	ID  int32 // field 1
	Day int32 // field 2
}

// SignRsp == Activity.proto Sign_S2C
type SignRsp struct {
	ErrorCode int32 // field 1
	Day       int32 // field 2 presence
	ID        int32 // field 3 presence
	DaySet    bool
	IDSet     bool
}

func MarshalSignReq(req *SignReq) ([]byte, error) {
	if req == nil {
		return nil, errors.New("nil SignReq")
	}
	return proto.Marshal(&Sign{
		Id:  proto.Int32(req.ID),
		Day: proto.Int32(req.Day),
	})
}

func UnmarshalSignReq(data []byte) (*SignReq, error) {
	var m Sign
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &SignReq{ID: m.GetId(), Day: m.GetDay()}, nil
}

func MarshalSignRsp(rsp *SignRsp) ([]byte, error) {
	if rsp == nil {
		return nil, errors.New("nil SignRsp")
	}
	msg := &Sign_S2C{
		ErrorCode: proto.Int32(rsp.ErrorCode),
	}
	if rsp.DaySet {
		msg.Day = proto.Int32(rsp.Day)
	}
	if rsp.IDSet {
		msg.Id = proto.Int32(rsp.ID)
	}
	return proto.Marshal(msg)
}

func UnmarshalSignRsp(data []byte) (*SignRsp, error) {
	var m Sign_S2C
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	rsp := &SignRsp{
		ErrorCode: m.GetErrorCode(),
	}
	if m.Day != nil {
		rsp.Day, rsp.DaySet = *m.Day, true
	}
	if m.Id != nil {
		rsp.ID, rsp.IDSet = *m.Id, true
	}
	return rsp, nil
}
