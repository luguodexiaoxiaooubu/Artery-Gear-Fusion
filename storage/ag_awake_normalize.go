package storage

// 存量觉醒技能自愈（t242）。
//
// 背景：4013 的「技能觉醒」是在 t240（2026-11-05 13:08 的二进制）才实现的：
// AwakeData_Xls 里 num>=3 且 main=="skill" 的行，会把 Skills 中 mainNum[0]
// 替换成 mainNum[1]（保留等级）。在此之前的旧进程只推进 AwakeLevel，不换技能 id，
// 于是存档出现「awake_level=3 但技能仍是 15000103」的错位 —— 客户端科技页显示
// 「升级已完成」，技能页却还是觉醒前版本（m04752 现场）。
//
// 本文件在启动期（main.go，配表可用后）按 AwakeLevel 逐级回放替换，修复存量档；
// 对正常档是空操作（mainNum[0] 已不存在，找不到即跳过），因此可重复执行。
// 不放进加载期：storage.GetStore() 早于 config 初始化，读档时配表还没起来。

import (
	"log"
	"sync/atomic"

	"server/config"
	"server/game"
	"server/model"
)

var awakeSkillFixLogBudget int64 = 20

// EnsureAwakeSkillsNormalized 回放所有战姬的觉醒技能与 SP 数据链技能替换，返回修复条数。
//
// 幂等：已替换过的技能其 ID 等于目标技能 ID，不会再命中替换前 ID。
// 跨多个觉醒/Rank 阶段的链式替换按 num 升序处理。
func (s *Store) EnsureAwakeSkillsNormalized() int {
	mgr, err := config.GetAwakeManager()
	if err != nil || mgr == nil {
		log.Printf("[STORE] 觉醒技能自愈跳过：AwakeData 不可用（%v）", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fixed := 0
	if mgr != nil {
		for uid, list := range s.playerArmorGirls {
			uidChanged := false
			for _, ag := range list {
				if ag == nil || ag.AwakeLevel <= 0 || len(ag.Skills) == 0 {
					continue
				}
				for num := int32(1); num <= ag.AwakeLevel; num++ {
					row, ok := mgr.Get(ag.TableID, num)
					if !ok || row == nil || row.Main != "skill" || len(row.MainNum) < 2 {
						continue
					}
					from, to := row.MainNum[0], row.MainNum[1]
					if from <= 0 || to <= 0 || from == to {
						continue
					}
					for _, sk := range ag.Skills {
						if sk == nil || sk.ID != from {
							continue
						}
						sk.ID = to
						sk.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
						fixed++
						uidChanged = true
						if atomic.AddInt64(&awakeSkillFixLogBudget, -1) >= 0 {
							log.Printf("[STORE] 觉醒技能自愈：uid=%d ag=%d table=%d awake=%d num=%d skill %d->%d (lv=%d)",
								uid, ag.GUID, ag.TableID, ag.AwakeLevel, num, from, to, sk.Level)
						}
						break
					}
				}
			}
			if uidChanged {
				s.markPlayerDirtyLocked(uid)
			}
		}
	}
	rankFixed := s.ensureRankSkillsNormalizedLocked()
	weaponFixed := s.ensureWeaponSkillsNormalizedLocked()
	total := fixed + rankFixed + weaponFixed
	if total > 0 {
		s.saveDirtyLocked()
		log.Printf("[STORE] 存量技能自愈完成：觉醒修复 %d 条，SP Rank 修复 %d 条，专武技能修复 %d 条", fixed, rankFixed, weaponFixed)
	}
	return total
}

// ensureWeaponSkillsNormalizedLocked 对所有已解锁专武的战姬幂等补齐当前等阶的专武技能替换（需持 s.mu 写锁）。
func (s *Store) ensureWeaponSkillsNormalizedLocked() int {
	fixed := 0
	for uid, list := range s.playerArmorGirls {
		weapons := s.playerArmorGirlWeapons[uid]
		if len(weapons) == 0 {
			continue
		}
		uidChanged := false
		for _, ag := range list {
			if ag == nil || len(ag.Skills) == 0 {
				continue
			}
			w := weapons[ag.GUID]
			if w == nil {
				continue
			}
			ts := s.nextArmorGirlUpdateTimeLocked()
			if !game.ApplyWeaponSkillToModel(ag, w, ts) {
				continue
			}
			ag.UpdateTime = ts
			s.refreshCombatLocked(ag)
			fixed++
			uidChanged = true
			if atomic.AddInt64(&awakeSkillFixLogBudget, -1) >= 0 {
				log.Printf("[STORE] 专武技能自愈：uid=%d ag=%d table=%d weapon=%d levelId=%d",
					uid, ag.GUID, ag.TableID, w.WeaponID, w.LevelID)
			}
		}
		if uidChanged {
			s.markPlayerDirtyLocked(uid)
		}
	}
	return fixed
}

// ensureRankSkillsNormalizedLocked 对所有 SP 战姬按 Rank 幂等补齐 05..10 Rank 技能替换（需持 s.mu 写锁）。
func (s *Store) ensureRankSkillsNormalizedLocked() int {
	fixed := 0
	for uid, list := range s.playerArmorGirls {
		uidChanged := false
		for _, ag := range list {
			if ag == nil || ag.Rank <= 0 || len(ag.Skills) == 0 {
				continue
			}
			steps := config.SPRankSkillSteps(ag.TableID, ag.Rank)
			if len(steps) == 0 {
				continue
			}
			for _, step := range steps {
				from, to := step[0], step[1]
				for _, sk := range ag.Skills {
					if sk == nil || sk.ID != from {
						continue
					}
					sk.ID = to
					ts := s.nextArmorGirlUpdateTimeLocked()
					sk.UpdateTime = ts
					ag.UpdateTime = ts
					fixed++
					uidChanged = true
					if atomic.AddInt64(&awakeSkillFixLogBudget, -1) >= 0 {
						log.Printf("[STORE] SP Rank 技能自愈：uid=%d ag=%d table=%d rank=%d skill %d->%d (lv=%d)",
							uid, ag.GUID, ag.TableID, ag.Rank, from, to, sk.Level)
					}
					break
				}
			}
		}
		if uidChanged {
			s.markPlayerDirtyLocked(uid)
		}
	}
	return fixed
}

// RestoreArmorGirlRankSkills 在 4028 数据链重置（Rank -> 0）后，按原 Rank 逆序还原 SP 战姬技能并持久化。
func (s *Store) RestoreArmorGirlRankSkills(uid, guid, oldRank int32, updateTime string) *model.ArmorGirl {
	if oldRank <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var target *model.ArmorGirl
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && ag.GUID == guid {
			target = ag
			break
		}
	}
	if target == nil {
		return nil
	}
	steps := config.ReverseSPRankSkillSteps(target.TableID, oldRank, 0)
	if len(steps) == 0 {
		return cloneArmorGirlShallowWithSkills(target)
	}
	ts := updateTime
	if ts == "" {
		ts = s.nextArmorGirlUpdateTimeLocked()
	}
	changed := false
	for _, step := range steps {
		from, to := step[0], step[1]
		for _, sk := range target.Skills {
			if sk == nil || sk.ID != from {
				continue
			}
			sk.ID = to
			sk.UpdateTime = ts
			changed = true
			break
		}
	}
	if changed {
		target.UpdateTime = ts
		s.savePlayerLocked(uid)
	}
	return cloneArmorGirlShallowWithSkills(target)
}

func cloneArmorGirlShallowWithSkills(ag *model.ArmorGirl) *model.ArmorGirl {
	if ag == nil {
		return nil
	}
	cp := *ag
	if len(ag.Skills) > 0 {
		cp.Skills = make([]*model.ArmorGirlSkill, 0, len(ag.Skills))
		for _, sk := range ag.Skills {
			if sk == nil {
				continue
			}
			skCopy := *sk
			cp.Skills = append(cp.Skills, &skCopy)
		}
	}
	return &cp
}
