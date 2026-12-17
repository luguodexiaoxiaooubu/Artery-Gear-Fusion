package storage

import (
	"server/config"
	"server/pb"
)

// 活动扩展域（M20 解谜 / M23 回归累充累消 / M24 全服Boss+角色任务+奖励树）的持久化。
//
// 设计取舍：这些系统在服务端没有配表（Jigsaw/Alchemy/GlobalBoss/CumRecharge/
// CharacterTask/RewardTree 系列的 *Data_Xls.json 不在 server/data/config 里），
// 因此服务端能保存的"权威事实"只有玩家自己的动作结果：哪块拼图点亮了、哪个
// 小节通关了多少分、哪档累充奖励领过、哪个角色组激活了、哪个树节点领过。
// 统一存成 (kind, id) -> int32 的小整数表：
//   kind 是域内命名空间（如 "jigsaw"），id 是配表实体 id，
//   值语义由各域自定（1=已置位，>1 为数值型事实如最高分）。
// 持久化；老快照无此键 → 空 map（表现为全部未置位）。

// ActivityExtClaims 是单个账号的活动扩展事实表。
type ActivityExtClaims struct {
	Kinds map[string]map[int32]int32 `json:"kinds,omitempty"`
}

func (c *ActivityExtClaims) bucketLocked(kind string) map[int32]int32 {
	if c.Kinds == nil {
		c.Kinds = make(map[string]map[int32]int32, 8)
	}
	m := c.Kinds[kind]
	if m == nil {
		m = make(map[int32]int32, 8)
		c.Kinds[kind] = m
	}
	return m
}

func (s *Store) actExtLocked(uid int32) *ActivityExtClaims {
	if s.activityExtClaims == nil {
		s.activityExtClaims = make(map[int32]*ActivityExtClaims, 8)
	}
	c := s.activityExtClaims[uid]
	if c == nil {
		c = &ActivityExtClaims{Kinds: make(map[string]map[int32]int32, 8)}
		s.activityExtClaims[uid] = c
	}
	return c
}

// ActExtValue 读一条活动扩展事实；未置位返回 0。
func (s *Store) ActExtValue(uid int32, kind string, id int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.actExtReadLocked(uid, kind)[id]
}

// actExtReadLocked 返回内部只读视图，调用方须在持有 s.mu 时使用。
func (s *Store) actExtReadLocked(uid int32, kind string) map[int32]int32 {
	c := s.activityExtClaims[uid]
	if c == nil {
		return nil
	}
	return c.Kinds[kind]
}

// ActExtAll 返回某命名空间下的事实副本。
func (s *Store) ActExtAll(uid int32, kind string) map[int32]int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	values := s.actExtReadLocked(uid, kind)
	out := make(map[int32]int32, len(values))
	for id, v := range values {
		out[id] = v
	}
	return out
}

// ActExtMark 把 (kind,id) 置为 val；已置位则返回 false（幂等，供"重复领取"判定）。
func (s *Store) ActExtMark(uid int32, kind string, id, val int32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.actExtLocked(uid).bucketLocked(kind)
	if m[id] != 0 {
		return false
	}
	if val == 0 {
		val = 1
	}
	m[id] = val
	s.savePlayerLocked(uid)
	return true
}

// ActExtMax 只在 val 大于已存值时写入（用于"最高分"这类事实），返回最终值。
func (s *Store) ActExtMax(uid int32, kind string, id, val int32) int32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.actExtLocked(uid).bucketLocked(kind)
	if val > m[id] {
		m[id] = val
		s.savePlayerLocked(uid)
	}
	return m[id]
}

// ActExtSet 直接设置 (kind, id) 的值为 val。
func (s *Store) ActExtSet(uid int32, kind string, id, val int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.actExtLocked(uid).bucketLocked(kind)
	m[id] = val
	s.savePlayerLocked(uid)
}

// ClaimTreeNodeResult 承载 290002 单锁原子领奖结果。
type ClaimTreeNodeResult struct {
	AlreadyClaimed bool
	MissingPrev    bool
	GrantResult    *GrantResult
	ClaimedIDs     map[int32]int32
}

// ClaimTreeNodeReward 在单把 s.mu 写锁内原子完成积分树节点领奖：
//  1. 校验节点未领取与全部前置 lastNodes 已领取；
//  2. 校验玩家存在并走 GrantRoutedRewardsLocked 发放真实奖励；
//  3. 仅当实际发奖非空（len(res.Rewards) > 0）时才将 nodeID 置为已领并落盘，
//     发奖空/失败时零副作用，绝不永久锁死重试。
func (s *Store) ClaimTreeNodeReward(
	uid int32,
	kind string,
	nodeID int32,
	lastNodes []int32,
	cfg *config.ConfigManager,
	rewards []*pb.Reward,
) ClaimTreeNodeResult {
	cloneMap := func(src map[int32]int32) map[int32]int32 {
		out := make(map[int32]int32, len(src))
		for k, v := range src {
			out[k] = v
		}
		return out
	}
	if s == nil || uid <= 0 || nodeID <= 0 {
		return ClaimTreeNodeResult{ClaimedIDs: map[int32]int32{}}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	existing := s.actExtReadLocked(uid, kind)
	if existing[nodeID] != 0 {
		return ClaimTreeNodeResult{
			AlreadyClaimed: true,
			ClaimedIDs:     cloneMap(existing),
		}
	}
	for _, prev := range lastNodes {
		if existing[prev] == 0 {
			return ClaimTreeNodeResult{
				MissingPrev: true,
				ClaimedIDs:  cloneMap(existing),
			}
		}
	}
	if s.players[uid] == nil || len(rewards) == 0 {
		return ClaimTreeNodeResult{
			ClaimedIDs: cloneMap(existing),
		}
	}
	res := s.GrantRoutedRewardsLocked(uid, cfg, rewards)
	if res == nil || len(res.Rewards) == 0 {
		return ClaimTreeNodeResult{
			GrantResult: res,
			ClaimedIDs:  cloneMap(existing),
		}
	}
	bucket := s.actExtLocked(uid).bucketLocked(kind)
	bucket[nodeID] = 1
	s.savePlayerLocked(uid)
	return ClaimTreeNodeResult{
		GrantResult: res,
		ClaimedIDs:  cloneMap(bucket),
	}
}
