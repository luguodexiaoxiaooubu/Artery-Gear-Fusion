package storage

import (
	"time"

	"server/config"
	"server/model"
)

// 指挥官体力（1009 能源）随时间自然恢复的懒结算状态机（无后台定时器）。
//
// 原版客户端口径：
//   - 恢复间隔：SystemconfigData_Xls["99900095"].data1 = 300 秒/点（Utility.lua:231）
//   - 自然恢复上限：PlayerlevelData_Xls[level].limit（CoinDataManager.lua:154）
//   - 推送门控：CoinDataManager.SetStrengthData(msg) 仅在 msg.time > 0 时更新
//     客户端体力与 mLastStrengthFreshTime（CoinDataManager.lua:72）。

func powerRecoverParams(level int32) (interval int64, limit int32) {
	interval = int64(config.DefaultRecoverStrengthIntervalSec)
	limit = config.DefaultPlayerPowerLimit
	cfg := config.GetConfigManager()
	if cfg == nil {
		return interval, limit
	}
	if v := cfg.RecoverStrengthIntervalSec(); v > 0 {
		interval = int64(v)
	}
	if l := cfg.PlayerPowerLimit(level); l > 0 {
		limit = l
	}
	return interval, limit
}

// powerRecoverParamsForPlayer 返回叠加 1015 声望上限加成后的恢复参数。
func powerRecoverParamsForPlayer(player *model.Player) (interval int64, limit int32) {
	level := int32(1)
	bonus := int32(0)
	if player != nil {
		if player.Level > 0 {
			level = player.Level
		}
		if player.PowerLimitBonus > 0 {
			bonus = player.PowerLimitBonus
		}
	}
	interval, limit = powerRecoverParams(level)
	limit += bonus
	return interval, limit
}

func computeSettledPlayerPowerWithBonus(
	power int32,
	powerTime int32,
	powerUpdateTime int64,
	level int32,
	limitBonus int32,
	now int64,
) (newPower int32, newAnchor int64, changed bool) {
	if now <= 0 {
		now = time.Now().Unix()
	}
	interval, limit := powerRecoverParams(level)
	if limitBonus > 0 {
		limit += limitBonus
	}

	anchor := int64(powerTime)
	if anchor <= 0 {
		anchor = powerUpdateTime
	}
	if anchor <= 0 || anchor > now {
		anchor = now
	}

	if power >= limit {
		newPower = power
		newAnchor = now
	} else {
		newPower = power
		newAnchor = anchor
		elapsed := now - anchor
		if elapsed >= interval {
			ticks := elapsed / interval
			need := int64(limit - power)
			if ticks >= need {
				newPower = limit
				newAnchor = now
			} else {
				newPower = power + int32(ticks)
				// 精确保留不足 1 周期的余数秒，绝不置 now 吞掉倒计时进度。
				newAnchor = anchor + ticks*interval
			}
		}
	}

	changed = newPower != power || int64(powerTime) != newAnchor || powerUpdateTime != newAnchor
	return newPower, newAnchor, changed
}

// projectPlayerPower 在只读路径（RLock）下返回当前时刻投影结算后的 (power, powerTime)。
// 保证返回的 powerTime > 0，且绝不写入 *model.Player。
func projectPlayerPower(player *model.Player, now int64) (power int32, powerTime int32) {
	if player == nil {
		return 0, 0
	}
	return projectPlayerPowerWithBonus(player, player.PowerLimitBonus, now)
}

func projectPlayerPowerWithBonus(player *model.Player, limitBonus int32, now int64) (power int32, powerTime int32) {
	if player == nil {
		return 0, 0
	}
	if player.PowerLimitBonus > limitBonus {
		limitBonus = player.PowerLimitBonus
	}
	newPower, newAnchor, _ := computeSettledPlayerPowerWithBonus(
		player.Power, player.PowerTime, player.PowerUpdateTime, player.Level, limitBonus, now,
	)
	return newPower, int32(newAnchor)
}

// settlePlayerPowerLocked 在持写锁前提下懒结算玩家体力与恢复锚点。
// 若体力值或锚点发生变更则返回 true。
func settlePlayerPowerLocked(player *model.Player, now int64) bool {
	if player == nil {
		return false
	}
	newPower, newAnchor, changed := computeSettledPlayerPowerWithBonus(
		player.Power, player.PowerTime, player.PowerUpdateTime, player.Level, player.PowerLimitBonus, now,
	)
	if !changed {
		return false
	}
	player.Power = newPower
	player.PowerTime = int32(newAnchor)
	player.PowerUpdateTime = newAnchor
	return true
}

// addPlayerPowerLocked 先懒结算自然恢复，再增加 delta 点体力并维护满体锚点。
// Caller must hold s.mu (write).
func addPlayerPowerLocked(player *model.Player, delta int32, now int64) bool {
	if player == nil {
		return false
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	changed := settlePlayerPowerLocked(player, now)
	if delta <= 0 {
		return changed
	}
	player.Power += delta
	_, limit := powerRecoverParamsForPlayer(player)
	if player.Power >= limit {
		player.PowerTime = int32(now)
		player.PowerUpdateTime = now
	}
	return true
}

// deductPlayerPowerLocked 先判断结算后余额是否充足；若不足则返回 false 且零改动，
// 若充足则提交结算并扣减 cost，并在从满体/溢体跌破上限时重新起算恢复锚点。
// Caller must hold s.mu (write).
func deductPlayerPowerLocked(player *model.Player, cost int32, now int64) bool {
	if player == nil || cost <= 0 {
		return false
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	newPower, newAnchor, _ := computeSettledPlayerPowerWithBonus(
		player.Power, player.PowerTime, player.PowerUpdateTime, player.Level, player.PowerLimitBonus, now,
	)
	if newPower < cost {
		return false
	}
	player.Power = newPower
	player.PowerTime = int32(newAnchor)
	player.PowerUpdateTime = newAnchor

	_, limit := powerRecoverParamsForPlayer(player)
	player.Power -= cost
	if newPower >= limit && player.Power < limit {
		player.PowerTime = int32(now)
		player.PowerUpdateTime = now
	}
	return true
}

// deductPlayerPowerClampedLocked 先懒结算，再扣减 min(player.Power, cost) 体力并维护锚点
// （用于 2003 胜利结算允许低体扣至 0 的口径）。返回实际扣除量。
// Caller must hold s.mu (write).
func deductPlayerPowerClampedLocked(player *model.Player, cost int32, now int64) int32 {
	if player == nil || cost <= 0 {
		return 0
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	settlePlayerPowerLocked(player, now)
	actual := cost
	if player.Power < actual {
		actual = player.Power
	}
	if actual <= 0 {
		return 0
	}
	_, limit := powerRecoverParamsForPlayer(player)
	before := player.Power
	player.Power -= actual
	if before >= limit && player.Power < limit {
		player.PowerTime = int32(now)
		player.PowerUpdateTime = now
	}
	return actual
}

// syncPowerAnchorAfterLevelChangeLocked 在等级或升级回体变动后校验恢复锚点：
// 满体/溢体时锚点泊于 now，未满体但缺锚点时补齐为有效锚点。
func syncPowerAnchorAfterLevelChangeLocked(player *model.Player, now int64) {
	if player == nil {
		return
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	_, limit := powerRecoverParamsForPlayer(player)
	if player.Power >= limit {
		player.PowerTime = int32(now)
		player.PowerUpdateTime = now
		return
	}
	if player.PowerTime <= 0 {
		anchor := player.PowerUpdateTime
		if anchor <= 0 || anchor > now {
			anchor = now
		}
		player.PowerTime = int32(anchor)
		player.PowerUpdateTime = anchor
	}
}

// SettlePlayerPower 在持写锁前提下结算指定玩家的自然恢复体力并在变更时落盘。
// 返回结算后的 (power, powerTime, ok)。
func (s *Store) SettlePlayerPower(uid int32) (power int32, powerTime int32, ok bool) {
	if s == nil || uid <= 0 {
		return 0, 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.players[uid]
	if p == nil {
		return 0, 0, false
	}
	s.syncPlayerPowerBonusLocked(uid)
	if settlePlayerPowerLocked(p, time.Now().Unix()) {
		s.savePlayerLocked(uid)
	}
	return p.Power, p.PowerTime, true
}
