package storage

import (
	"log"
)

// 自动战斗持久化偏好（t2 引入，2026-11-04 完成入库）。
//
// 权威副本：model.Player.AutobattlePref（三态 0=未写入/1=关/2=开），
// 随 Store -> storeSnapshot(players) -> SQLite kv_docs(domainPlayers) 全量快照落盘，
// 登录/进程重载由 Load 恢复。账号隔离由 players map 的 uid 键天然保证；老存档缺键即 0（默认关）。
//
// 旧版独立 JSON 文件 data/autobattle_pref.json 已彻底下线：运行期不读不写、
// 不再导入（2026-11-04「全面换代」）。
//
// 语义表：
// | 事件 | 连接态 state.autoBattle | 玩家记录 | 说明 |
// | 默认/老文件缺失 | n/a（新连接 false） | 0 | 读回落 false，向后兼容 |
// | 手动开启 6022 auto=1 | true | 2 | 上升沿代打逻辑不动 |
// | 手动关闭 6022 auto=0 | false | 1 | 用户关闭优先，下一关不自动恢复 |
// | 战斗结束/失败退出/主动退出 | 随会话丢弃（内存） | 保持 | 偏好跨结算保留 |
// | 重新进图 sectionId!=0 | 复位后按记录恢复 | 保持 | 6001 现状已接线 |
// | 重连 sectionId==0 | 保留连接态 | 保持 | 偏好不参与 |
// | 进程重启 | 新连接 false -> 6001 恢复 | 从 SQLite 读回 | 单测覆盖写入->冷加载 |

// autobattlePrefCode 把布尔偏好编码为玩家记录三态值（1=关，2=开）。
func autobattlePrefCode(enabled bool) int8 {
	if enabled {
		return 2
	}
	return 1
}

// SetAutobattlePref 把偏好写入玩家记录并随 storeSnapshot 提交（SQLite 持久链）。
// 返回 false 表示该 uid 当前无玩家记录（登录前/测试夹具），本次写入不落库。
func (s *Store) SetAutobattlePref(uid int32, enabled bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.players[uid]
	if !ok {
		return false
	}
	p.AutobattlePref = autobattlePrefCode(enabled)
	s.savePlayerLocked(uid)
	return true
}

// GetAutobattlePref 从玩家记录读取偏好；found=false 表示无玩家记录或老存档未写入（0）。
func (s *Store) GetAutobattlePref(uid int32) (value bool, found bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.players[uid]
	if !ok || p.AutobattlePref == 0 {
		return false, false
	}
	return p.AutobattlePref == 2, true
}

// GetAutobattlePref 读取账号持久偏好（SQLite 快照里的玩家记录）。
// 无记录/未写入一律 false（默认关，老存档兼容）。
// error 返回值保留是为了不改调用方签名：读内存不再有 IO 失败路径。
func GetAutobattlePref(uid int32) (bool, error) {
	v, _ := GetStore().GetAutobattlePref(uid)
	return v, nil
}

// SetAutobattlePref 写入持久偏好（权威副本进玩家记录，随存档快照落 SQLite）。
// 6022 开->true，关->false；战斗结束/重进图不得调用，保持跨关。
// 无玩家记录时不做持久化（旧实现写 JSON 兜底；该兜底已随文件下线，仅记录日志）。
func SetAutobattlePref(uid int32, enabled bool) error {
	if ok := GetStore().SetAutobattlePref(uid, enabled); !ok {
		log.Printf("[STORE] SetAutobattlePref: no player record for uid=%d, preference not persisted", uid)
	}
	return nil
}
