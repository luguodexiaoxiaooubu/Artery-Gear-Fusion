package config

// 公会 Boss（GuildBossSection/Task）真源读取辅助。
//
// 背景：GuildbosssectionData/TaskData 由 tools 生成为 systems_full_tables_gen.go
// 的静态行。旧 handler 只用 TableID 当 1..3，且血量写死 1000000；Batch 6B
// Wave1 将关卡/任务全部改为按配表驱动，并新增“当前代”与“Boss 血池”两个
// 只读查询。这里不引入任何手填数值：血池严格沿
// GuildBossSection.BossGroupID -> BattleData.enemyWave -> EnemywaveData.enemyWaveInfo
// -> EnemyData.baseHP 解出。

import "sort"

// GuildBossSectionsByDifficulty 返回某代活动（GuildBossSection.ActivityID）
// 的全部关卡，按 Difficulty 升序（同一难度下按 ID 升序，保证稳定）。
func GuildBossSectionsByDifficulty(activityID int32) []GuildBossSectionEntry {
	rows := AllGuildBossSectionsByActivity(activityID)
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Difficulty != rows[j].Difficulty {
			return rows[i].Difficulty < rows[j].Difficulty
		}
		return rows[i].ID < rows[j].ID
	})
	return rows
}

// CurrentGuildBossStageSetID 返回当前代公会 Boss 的关卡集合 id。
//
// 配表本身没有“当前活动”标记（GuildbosssectionData 只有 activityId 分组），
// 且服务端为单进程本地社区服务器：取 activityId 最大的一代作为当前代（当前为 600，
// 关卡 241..244）。新代活动只需在配表中追加更高 activityId 的行即可自然切换。
func CurrentGuildBossStageSetID() (int32, []GuildBossSectionEntry) {
	var latest int32
	for _, row := range guildBossSectionRows {
		if row.ActivityID > latest {
			latest = row.ActivityID
		}
	}
	if latest == 0 {
		return 0, nil
	}
	return latest, GuildBossSectionsByDifficulty(latest)
}

// GuildBossStageBossHP 返回某关 Boss 的真实血池（EnemyData.baseHP）。
//
// 数据链（与客户端 MapPreLoadControl/MapDataControl 同源）：
//
//	GuildBossSection[sectionID].BossGroupID
//	-> BattleData[bossGroupId].enemyWave[0]
//	-> EnemywaveData[waveId].enemyWaveInfo[0]
//	-> EnemyData[enemyId].baseHP
//
// 任一环节缺失/非正值都返回 ok=false；调用方必须 fail-closed，绝不编造血池。
func GuildBossStageBossHP(sectionID int32) (int64, bool) {
	section, ok := GetGuildBossSection(sectionID)
	if !ok || section.BossGroupID <= 0 {
		return 0, false
	}
	cfg := GetConfigManager()
	if cfg == nil {
		return 0, false
	}
	battle, ok := cfg.GetBattle(section.BossGroupID)
	if !ok || battle == nil || len(battle.EnemyWave) == 0 {
		return 0, false
	}
	wave, ok := cfg.GetEnemyWave(battle.EnemyWave[0])
	if !ok || wave == nil || len(wave.EnemyWaveInfo) == 0 {
		return 0, false
	}
	enemy, ok := cfg.GetEnemy(wave.EnemyWaveInfo[0])
	if !ok || enemy == nil || enemy.BaseHP <= 0 {
		return 0, false
	}
	return int64(enemy.BaseHP), true
}
