package handler

import (
	"sort"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

// mapBattleDamageInfos converts model.BattleDamageRecord entries into wire *pb.DemageInfo.
// When wantType >= 0, only records matching r.Type == wantType are included; wantType < 0 includes all.
// When no entries are produced, emptyNonNil chooses between a non-nil empty slice and nil.
func mapBattleDamageInfos(records []model.BattleDamageRecord, wantType int32, emptyNonNil bool) []*pb.DemageInfo {
	if len(records) == 0 {
		if emptyNonNil {
			return []*pb.DemageInfo{}
		}
		return nil
	}
	out := make([]*pb.DemageInfo, 0, len(records))
	for _, r := range records {
		if wantType >= 0 && r.Type != wantType {
			continue
		}
		displayID := r.DisplayID
		if displayID <= 0 {
			displayID = r.ID
		}
		out = append(out, &pb.DemageInfo{
			Id:     proto.Int32(displayID),
			Demage: proto.Int32(int32(r.Damage)),
			Suffer: proto.Int32(int32(r.Suffer)),
			Resume: proto.Int32(int32(r.Resume)),
			Type:   proto.Int32(r.Type),
			Pos:    proto.Int32(r.Pos),
			Die:    proto.Int32(r.Die),
		})
	}
	if len(out) == 0 && !emptyNonNil {
		return nil
	}
	return out
}

// mergeRewardsByDefID aggregates positive-count rewards sharing the same DefId.
// When sortByID is true, entries are ordered by DefId ascending; otherwise first-seen order is preserved.
func mergeRewardsByDefID(in []*pb.Reward, sortByID bool) []*pb.Reward {
	if len(in) == 0 {
		return nil
	}
	totals := make(map[int32]int32, len(in))
	ids := make([]int32, 0, len(in))
	for _, rw := range in {
		if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
			continue
		}
		id := rw.GetDefId()
		if _, exists := totals[id]; !exists {
			ids = append(ids, id)
		}
		totals[id] += rw.GetCount()
	}
	if len(ids) == 0 {
		return nil
	}
	if sortByID {
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	}
	out := make([]*pb.Reward, 0, len(ids))
	for _, id := range ids {
		out = append(out, &pb.Reward{
			DefId: proto.Int32(id),
			Count: proto.Int32(totals[id]),
		})
	}
	return out
}

// armorGirlFromMadeRobot builds a transient model.ArmorGirl from an ArenamaderobotData row
// with normalized minimum level/star (>= 1), shared by Arena NPC combat power and Guild GVG shadow units.
func armorGirlFromMadeRobot(made *config.ArenaMadeRobotConfig, guid int32, skills []*model.ArmorGirlSkill) *model.ArmorGirl {
	if made == nil {
		return nil
	}
	level := made.AgLevel
	if level <= 0 {
		level = 1
	}
	star := made.AgStar
	if star <= 0 {
		star = 1
	}
	return &model.ArmorGirl{
		GUID:       guid,
		TableID:    made.ArmorGirlID,
		Level:      level,
		Star:       star,
		AwakeLevel: made.AgAwake,
		Rank:       made.AgRank,
		Skills:     skills,
	}
}
