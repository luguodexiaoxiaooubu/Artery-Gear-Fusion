package storage

// 自动战斗「必杀限制」持久层（bossOnly，2026-11-04 改为随存档入库）。
//
// 数据落点：AutoBattleConfig.BossOnly（domainAutoBattleConfigs 的一行，dkey=uid），
// 随 storeSnapshot 全量快照进 SQLite；不再写 data/autobattle_boss_only.json。
// 旧 JSON 文件已彻底下线：运行期不读不写、不再导入。
//
// 取值语义与客户端 AutoConf.bossOnly 完全一致（client_dump/lua/UI/UIMap/UIAutoCombatCtrl.lua:1942
// 的注释「1,boss释放 0直接释放」；消费点在 CombatMainController.lua:2435-2447）：
//
//	0 / 缺键 = 直接释放（必杀不受目标限制，行为与接线前完全一致）；
//	1 = 仅在场上存在存活 BOSS 时才允许释放必杀（skillPos == 3）。
//
// 非 0/1 的写入一律归一成 0，避免脏值流入战斗选招。
//
// 客户端判据（CombatMainController.lua:2347-2356）：遍历敌方 4 个位置，任一
// 存活且 isBoss 即 hasAliveBoss=true；服务端对应判据是 CombatFighter.IsBoss
// （types.go:226，由 engine.go:360 的 isBoss := eCfg.IsElite == 2 填充）与 IsDead，
// 两边同为 EnemyData.isElite==2，未引入新的 boss 判定来源。

// normalizeBossOnly 把任意脏值归一成 0/1。
func normalizeBossOnly(v int32) int32 {
	if v == 1 {
		return 1
	}
	return 0
}

// GetAutoBattleBossOnly 读取账号级必杀限制（0=直接释放 / 1=仅对 BOSS 释放）。
// 无设置行或字段缺失一律返回 0（默认直接释放，行为同接线之前）。
func (s *Store) GetAutoBattleBossOnly(uid int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if cfg := s.autoBattleConfigOrNilLocked(uid); cfg != nil {
		return normalizeBossOnly(cfg.BossOnly)
	}
	return 0
}

// SetAutoBattleBossOnly 写入账号级必杀限制并标记存档待落库。
// 仅应在 6032 SetAutoConfBoss 处调用；非 1 归一成 0。
func (s *Store) SetAutoBattleBossOnly(uid int32, bossOnly int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.autoBattleConfigLocked(uid).BossOnly = normalizeBossOnly(bossOnly)
	s.savePlayerLocked(uid)
}

// GetAutoBattleBossOnly 读取账号级必杀限制（全局 store 快捷方式）。
func GetAutoBattleBossOnly(uid int32) int32 {
	return GetStore().GetAutoBattleBossOnly(uid)
}

// SetAutoBattleBossOnly 写入账号级必杀限制（全局 store 快捷方式）。
// error 返回值保留是为了不改调用方签名：落库走防抖快照，无同步 IO 失败路径。
func SetAutoBattleBossOnly(uid int32, bossOnly int32) error {
	GetStore().SetAutoBattleBossOnly(uid, bossOnly)
	return nil
}
