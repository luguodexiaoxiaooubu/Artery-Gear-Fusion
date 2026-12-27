package storage

// ============================================================================
// 2003 结算领域收据（t39）—— 转换与深拷贝辅助
//
// 职责边界（本层只做「数据搬运」，**不含任何生产判重逻辑**）：
//   - model.SettleReceipt 是随存档持久化的领域收据，定义在 server/model
//     包内（它挂在 PlayerPveState 上）。model 不得 import pb，也不得反向
//     依赖 storage，所以 pb <-> model 的转换只能放在 storage 侧（本文件）。
//   - 保存与回放都必须是**深拷贝**：收据与存档之间、收据与回包之间绝不
//     共享嵌套指针，否则 handler 改回包内容就会静默改坏存档里的收据。
//
// The production replay gate lives in pve_settle.go's
// SettleBattleWithReceipt, where receipt lookup, settlement mutation, and
// persistence share Store.mu.
// ============================================================================

import (
	"server/model"
	"server/pb"
)

// CloneSettleReceipt 深拷贝一份收据：调用方拿到的是完全独立的值，
// nil 进 nil 出（nil 表示「该 section 无收据」，语义与老存档一致）。
func CloneSettleReceipt(r *model.SettleReceipt) *model.SettleReceipt {
	if r == nil {
		return nil
	}
	out := &model.SettleReceipt{
		DamageRecords: append([]model.BattleDamageRecord(nil), r.DamageRecords...),
		SessionID:     r.SessionID,
		SectionID:     r.SectionID,
		IsWin:         r.IsWin,
		ChapterID:     r.ChapterID,
		Section:       ClonePlayerSection(r.Section),
		PowerCost:     r.PowerCost,
		Exp:           r.Exp,
		CreatedAt:     r.CreatedAt,
	}
	if r.Rewards != nil {
		out.Rewards = make([]model.SettleReceiptReward, len(r.Rewards))
		copy(out.Rewards, r.Rewards)
	}
	if r.AchievedTasks != nil {
		out.AchievedTasks = make([]int32, len(r.AchievedTasks))
		copy(out.AchievedTasks, r.AchievedTasks)
	}
	if r.AgExp != nil {
		out.AgExp = make([]model.SettleReceiptAgExp, len(r.AgExp))
		copy(out.AgExp, r.AgExp)
	}
	return out
}

// ClonePlayerSection 深拷贝关卡进度（含 Stars 切片元素）。
// 收据里的 Section 是历史快照，必须与存档当前值彻底脱钩：若共享
// *SectionStarInfo 指针，后续通关改写星级会连带改掉旧收据。
func ClonePlayerSection(s *model.PlayerSection) *model.PlayerSection {
	if s == nil {
		return nil
	}
	out := &model.PlayerSection{
		SectionID:     s.SectionID,
		ChapterID:     s.ChapterID,
		State:         s.State,
		PassCount:     s.PassCount,
		StarBits:      s.StarBits,
		FirstPassTime: s.FirstPassTime,
		UpdatedAt:     s.UpdatedAt,
	}
	if s.Stars != nil {
		out.Stars = make([]*model.SectionStarInfo, len(s.Stars))
		for i, st := range s.Stars {
			if st == nil {
				continue
			}
			cp := *st
			out.Stars[i] = &cp
		}
	}
	return out
}

// BuildSettleReceipt 把一次成功结算的领域结果装配成持久化收据。
// rewards/agExp 传 nil 即「本次无对应产出」，与空切片区分（omitempty）。
func BuildSettleReceipt(sessionID string, sectionID int32, isWin bool,
	chapterID int32, section *model.PlayerSection,
	rewards []*pb.Reward, achievedTasks []int32, agExp []*pb.AgExp,
	createdAt int64) *model.SettleReceipt {

	rec := &model.SettleReceipt{
		SessionID: sessionID,
		SectionID: sectionID,
		IsWin:     isWin,
		ChapterID: chapterID,
		Section:   ClonePlayerSection(section),
		CreatedAt: createdAt,
	}
	if len(rewards) > 0 {
		rec.Rewards = make([]model.SettleReceiptReward, 0, len(rewards))
		for _, r := range rewards {
			if r == nil {
				continue
			}
			rec.Rewards = append(rec.Rewards, model.SettleReceiptReward{
				DefID:      r.GetDefId(),
				Count:      r.GetCount(),
				IsNew:      r.GetIsNew(),
				Extral:     r.GetExtral(),
				Type:       r.GetType(),
				Sold:       r.GetSold(),
				Quality:    r.GetQuality(),
				UpdateTime: r.GetUpdateTime(),
			})
		}
	}
	if len(achievedTasks) > 0 {
		rec.AchievedTasks = make([]int32, len(achievedTasks))
		copy(rec.AchievedTasks, achievedTasks)
	}
	if len(agExp) > 0 {
		rec.AgExp = make([]model.SettleReceiptAgExp, 0, len(agExp))
		for _, a := range agExp {
			if a == nil {
				continue
			}
			rec.AgExp = append(rec.AgExp, model.SettleReceiptAgExp{
				ID:  a.GetId(),
				Num: a.GetNum(),
				Now: a.GetNow(),
			})
		}
	}
	return rec
}

// ReceiptRewardsToPb 把收据里的奖励投影回 pb.Reward（供重放回包）。
// 每次调用都新建切片与消息体，绝不复用收据内部状态。
func ReceiptRewardsToPb(rs []model.SettleReceiptReward) []*pb.Reward {
	if len(rs) == 0 {
		return nil
	}
	out := make([]*pb.Reward, 0, len(rs))
	for _, r := range rs {
		defID, count := r.DefID, r.Count
		isNew, extral := r.IsNew, r.Extral
		typ, sold, quality := r.Type, r.Sold, r.Quality
		updateTime := r.UpdateTime
		out = append(out, &pb.Reward{
			DefId:      &defID,
			Count:      &count,
			IsNew:      &isNew,
			Extral:     &extral,
			Type:       &typ,
			Sold:       &sold,
			Quality:    &quality,
			UpdateTime: &updateTime,
		})
	}
	return out
}

// ReceiptAgExpToPb 把收据里的战姬经验投影回 pb.AgExp。
func ReceiptAgExpToPb(rs []model.SettleReceiptAgExp) []*pb.AgExp {
	if len(rs) == 0 {
		return nil
	}
	out := make([]*pb.AgExp, 0, len(rs))
	for _, r := range rs {
		id, num, now := r.ID, r.Num, r.Now
		out = append(out, &pb.AgExp{Id: &id, Num: &num, Now: &now})
	}
	return out
}

// ReceiptTasksToPb 复制任务 id 列表（调用方可能原地排序，必须给副本）。
func ReceiptTasksToPb(ids []int32) []int32 {
	if ids == nil {
		return nil
	}
	out := make([]int32, len(ids))
	copy(out, ids)
	return out
}
