package storage

// 指挥官等级经验权威结算与存量归一化（真源：PlayerlevelData_Xls）。
//
// 统一接管：
//   - 新号初始化（store_player.go）：Lv1 MaxExp=400、初始体力 Limit=90；
//   - 战斗胜利结算（pve_settle.go）、扫荡（pve_skip.go）、1004 指挥官经验发放
//     （item_reward_router.go / p0_store.go）：全走 addCommanderExpLocked；
//   - 升级连跳（for 循环）与升级回体（按原表 row.LimitUp，对齐 UICommanderLvUpCtrl.lua:71,76）；
//   - 等级封顶：遇到原表 exp == -1（常规路径 Lv70，历史已超 70 级存档在 Lv100）立即停涨并置
//     MaxExp = -1、CurExp = 0（对齐 UIBattleSettlementCtrl.lua:3667-3678 与 UICommanderInfoCtrl.lua:1235）；
//   - 老存档幂等归一化（EnsurePlayerLevelExpNormalized / 登录 / 快照）：不擅自降级已有合法等级，
//     仅对 > 表末上限（100）的越界等级做钳制以防客户端 nil 崩溃，并刷新 MaxExp 对齐原表。

import (
	"log"
	"time"

	"server/config"
	"server/model"
)

const (
	defaultCommanderInitMaxExp int32 = 400 // PlayerlevelData_Xls[1].exp
	defaultCommanderInitPower  int32 = 90  // PlayerlevelData_Xls[1].limit
)

// playerInitialExpAndPower 返回新号 Lv1 的初始 MaxExp 与初始体力（优先读原表）。
func playerInitialExpAndPower() (maxExp int32, power int32) {
	maxExp = defaultCommanderInitMaxExp
	power = defaultCommanderInitPower
	cfg := config.GetConfigManager()
	if cfg == nil {
		return maxExp, power
	}
	if row, ok := cfg.PlayerLevelRow(1); ok {
		if row.Exp > 0 {
			maxExp = row.Exp
		}
		if row.Limit > 0 {
			power = row.Limit
		}
	}
	return maxExp, power
}

// resolvePlayerLevelExpForRead 在不修改内存对象的前提下，返回对外下发（10002/10011）
// 应使用的权威 Level/CurExp/MaxExp。表未加载时保持存档原值。
func resolvePlayerLevelExpForRead(p *model.Player) (level, curExp, maxExp int32) {
	if p == nil {
		return 1, 0, defaultCommanderInitMaxExp
	}
	level, curExp, maxExp = p.Level, p.CurExp, p.MaxExp
	if level <= 0 {
		level = 1
	}
	cfg := config.GetConfigManager()
	if cfg == nil || !cfg.HasPlayerLevelTable() {
		return level, curExp, maxExp
	}
	if highest := cfg.PlayerHighestTableLevel(); highest > 0 && level > highest {
		level = highest
	}
	row, ok := cfg.PlayerLevelRow(level)
	if !ok {
		return level, curExp, maxExp
	}
	if row.Exp < 0 {
		return level, 0, -1
	}
	if curExp < 0 {
		curExp = 0
	}
	return level, curExp, row.Exp
}

// normalizePlayerLevelExpWithConfigLocked 按指定 cfg 的 PlayerlevelData_Xls 幂等校准单个玩家的
// Level/CurExp/MaxExp（绝不触发配表懒加载）。表未加载时返回 false。
//
// Caller must hold s.mu (write).
func normalizePlayerLevelExpWithConfigLocked(p *model.Player, cfg *config.ConfigManager) bool {
	if p == nil || cfg == nil || !cfg.HasPlayerLevelTable() {
		return false
	}
	changed := false
	if p.Level <= 0 {
		p.Level = 1
		changed = true
	}
	if highest := cfg.PlayerHighestTableLevel(); highest > 0 && p.Level > highest {
		p.Level = highest
		changed = true
	}
	row, ok := cfg.PlayerLevelRow(p.Level)
	if !ok {
		return changed
	}
	if row.Exp < 0 {
		if p.MaxExp != -1 {
			p.MaxExp = -1
			changed = true
		}
		if p.CurExp != 0 {
			p.CurExp = 0
			changed = true
		}
		return changed
	}
	if p.MaxExp != row.Exp {
		p.MaxExp = row.Exp
		changed = true
	}
	if p.CurExp < 0 {
		p.CurExp = 0
		changed = true
	}
	return changed
}

// normalizePlayerLevelExpLocked 按 PlayerlevelData_Xls 幂等校准单个玩家的 Level/CurExp/MaxExp。
// 绝不静默降级表内合法等级（如老存档 82 级保持 82 级并校准 MaxExp=74368）；
// 仅钳制 <=0 或 > 表末上限（100）的异常值。表未加载时返回 false。
//
// Caller must hold s.mu (write).
func normalizePlayerLevelExpLocked(p *model.Player) bool {
	if p == nil {
		return false
	}
	return normalizePlayerLevelExpWithConfigLocked(p, config.GetConfigManager())
}

// EnsurePlayerLevelExpNormalized 在启动期配表就绪后，幂等校准所有存量存档的指挥官 MaxExp。
// 返回实际修改并落盘的账号数；正常存档重复调用返回 0（零写入）。
func (s *Store) EnsurePlayerLevelExpNormalized() int {
	cfg := config.GetConfigManager()
	if cfg == nil || !cfg.HasPlayerLevelTable() {
		log.Printf("[STORE] 指挥官等级经验归一化跳过：PlayerlevelData_Xls 不可用")
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fixed := 0
	for uid, p := range s.players {
		if normalizePlayerLevelExpWithConfigLocked(p, cfg) {
			fixed++
			s.markPlayerDirtyLocked(uid)
		}
	}
	if fixed > 0 {
		s.saveDirtyLocked()
		log.Printf("[STORE] 存量指挥官等级经验归一化完成：%d 个账号已对齐 PlayerlevelData_Xls", fixed)
	}
	return fixed
}

// addCommanderExpLocked 为指挥官增加经验并按原版 PlayerlevelData_Xls 处理连续升级与回体。
// 所有获取指挥官经验的入口（2003/6019 战斗结算、2013 扫荡、1004 道具/任务/邮件）统一走此函数。
//
// Caller must hold s.mu (write).
func (s *Store) addCommanderExpLocked(player *model.Player, exp int32) {
	if player == nil || exp <= 0 {
		return
	}
	if player.Level <= 0 {
		player.Level = 1
	}
	now := time.Now().Unix()
	settlePlayerPowerLocked(player, now)

	cfg := config.GetConfigManager()
	if cfg == nil || !cfg.HasPlayerLevelTable() {
		// 极简离线单测未加载配表时的保守回退
		player.CurExp += exp
		for player.MaxExp > 0 && player.CurExp >= player.MaxExp {
			player.Level++
			player.CurExp -= player.MaxExp
			player.MaxExp += 100
			player.Power += 60
		}
		syncPowerAnchorAfterLevelChangeLocked(player, now)
		return
	}

	if highest := cfg.PlayerHighestTableLevel(); highest > 0 && player.Level > highest {
		player.Level = highest
	}
	row, ok := cfg.PlayerLevelRow(player.Level)
	if !ok || row.Exp < 0 {
		player.CurExp = 0
		player.MaxExp = -1
		return
	}
	player.MaxExp = row.Exp
	if player.CurExp < 0 {
		player.CurExp = 0
	}
	player.CurExp += exp

	for row.Exp > 0 && player.CurExp >= row.Exp {
		nextRow, hasNext := cfg.PlayerLevelRow(player.Level + 1)
		if !hasNext {
			player.CurExp = 0
			player.MaxExp = -1
			syncPowerAnchorAfterLevelChangeLocked(player, now)
			return
		}
		player.CurExp -= row.Exp
		if row.LimitUp > 0 {
			player.Power += row.LimitUp
		}
		player.Level++
		row = nextRow
		if row.Exp < 0 {
			player.CurExp = 0
			player.MaxExp = -1
			syncPowerAnchorAfterLevelChangeLocked(player, now)
			return
		}
		player.MaxExp = row.Exp
	}
	syncPowerAnchorAfterLevelChangeLocked(player, now)
}
