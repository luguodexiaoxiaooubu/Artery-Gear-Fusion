package storage

// 自动战斗「目标优先级策略」持久层（t5 引入，2026-11-04 改为随存档入库）。
//
// 数据落点：AutoBattleConfig.BossFilter（domainAutoBattleConfigs 的一行，dkey=uid），
// 随 storeSnapshot 全量快照进 SQLite；不再写 data/autobattle_target.json。
// 旧 JSON 文件已彻底下线：运行期不读不写、不再导入。
//
// 取值语义与客户端 AutoConf.bossFilter 完全一致（t2 取证 §1.2）：
//
//	0 / 缺键 = 不介入（沿用服务端既有位置升序，行为与 t5 之前完全一致）；
//	1 = 优先头目（Boss/精英）；
//	2 = 优先傀儡群（非 Boss 小兵）。
//
// 非 1/2 的写入一律归一成 0，避免脏值流入战斗选目标。
//
// 接线点：
//  1. 6032 SetAutoConfBoss 分发（handler/autobattle_conf.go）：解析 AutoConf.bossFilter
//     后调用 SetAutoBattleBossFilter(uid, bossFilter)；
//  2. 6001 组包（network/autobattle_config.go）：pb.AutoConfig.BossFilter 回填
//     GetAutoBattleBossFilter(uid)，使进图即恢复玩家上次的选择。

// normalizeBossFilter 把任意脏值归一成 0/1/2 中的合法可执行值。
func normalizeBossFilter(v int32) int32 {
	switch v {
	case 1, 2:
		return v
	default:
		return 0
	}
}

// GetAutoBattleBossFilter 读取账号级目标策略（0=不介入/1=头目/2=傀儡群）。
// 无设置行或字段缺失一律返回 0（默认不介入，行为同 t5 之前）。
func (s *Store) GetAutoBattleBossFilter(uid int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if cfg := s.autoBattleConfigOrNilLocked(uid); cfg != nil {
		return normalizeBossFilter(cfg.BossFilter)
	}
	return 0
}

// SetAutoBattleBossFilter 写入账号级目标策略并标记存档待落库。
// 仅应在 6032 SetAutoConfBoss 处调用；非 1/2 归一成 0。
func (s *Store) SetAutoBattleBossFilter(uid int32, bossFilter int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.autoBattleConfigLocked(uid).BossFilter = normalizeBossFilter(bossFilter)
	s.savePlayerLocked(uid)
}

// GetAutoBattleBossFilter 读取账号级目标策略（全局 store 快捷方式）。
func GetAutoBattleBossFilter(uid int32) int32 {
	return GetStore().GetAutoBattleBossFilter(uid)
}

// SetAutoBattleBossFilter 写入账号级目标策略（全局 store 快捷方式）。
// error 返回值保留是为了不改调用方签名：落库走防抖快照，无同步 IO 失败路径。
func SetAutoBattleBossFilter(uid int32, bossFilter int32) error {
	GetStore().SetAutoBattleBossFilter(uid, bossFilter)
	return nil
}
