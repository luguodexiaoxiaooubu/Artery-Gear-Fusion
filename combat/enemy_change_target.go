package combat

import (
	"log"
	"strings"

	"server/config"
	"server/pb"
)

// fighterLife 返回下发给客户端 CombatUnitDataBag.life 的生命条数（1 基，未赋值时回退 1）。
// 客户端 UICombatCtrl.WorldBossSetting 展示为 01/02/.../10/11（两位数展示）。
func fighterLife(f *CombatFighter) int32 {
	if f == nil || f.Life <= 0 {
		return 1
	}
	return f.Life
}

// enemyIsTerminalSelfLoop reports whether an enemy fighter is currently on a terminal
// self-looping changeTarget phase (EnemyData.changeTarget == EnemyData.id).
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-01.
func enemyIsTerminalSelfLoop(f *CombatFighter) bool {
	return f != nil && f.usesEnemySkillDefinitions() && f.ChangeTarget > 0 && f.ChangeTarget == f.ID
}

// enemyChainHasTerminalSelfLoop walks an enemy's EnemyData.changeTarget chain (bounded to 16 hops)
// to determine whether the chain ends in a terminal selfLoop (changeTarget == id).
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-01.
func enemyChainHasTerminalSelfLoop(f *CombatFighter) bool {
	if f == nil || f.IsDead || !f.usesEnemySkillDefinitions() || f.ChangeTarget <= 0 {
		return false
	}
	if f.ChangeTarget == f.ID {
		return true
	}
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil {
		return false
	}
	cur := f.ChangeTarget
	for hops := 0; hops < 16 && cur > 0; hops++ {
		cfg, ok := cfgMgr.GetEnemy(cur)
		if !ok || cfg == nil || cfg.ChangeTarget <= 0 {
			return false
		}
		if cfg.ChangeTarget == cfg.ID {
			return true
		}
		cur = cfg.ChangeTarget
	}
	return false
}

// tryChangeTargetOnFatalLocked 在敌方单位因致死判定 IsDead=true 且未被不屈/急救救回时，
// 若其配表带有 EnemyData.changeTarget > 0，则按配表原地切换为下一形态（或自指循环形态）：
//   - 刷新属性（ID/ShowID/Element/HP/MaxHP/Atk/Def/Speed/Crit/CritMul/Acc/Res/Counter/ChangeTarget）
//   - Life 递增（供客户端 6014/6016/6018 下发最新 CombatUnitDataBag.life）
//   - 清除护盾残余与旧形态 passive:* 标记，保留战斗中的增益/减益/状态并重挂新形态被动
//   - 重建 admissionSkill（同名技能保留当前冷却，新技能按配表 initCD 初始化）与 SkillListPb
//   - 重绑 SkillFW 运行时并登记本轮/边界 Patchlist（不进 Deathlist）
//
// 返回 true 表示已成功切换形态并复生（f.IsDead 已置 false）。调用方必须已持有 e.mu。
func (e *CombatEngine) tryChangeTargetOnFatalLocked(f *CombatFighter) bool {
	if e == nil || f == nil || f.HP > 0 || !f.IsDead || !f.usesEnemySkillDefinitions() || f.ChangeTarget <= 0 {
		return false
	}
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil {
		return false
	}
	nextID := f.ChangeTarget
	// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-01: once the 120-field-turn fuse has tripped,
	// refuse further terminal selfLoop revivals so fused bosses cannot loop indefinitely.
	if e.wbEnrageFuseTriggered && nextID == f.ID {
		return false
	}
	nextCfg, ok := cfgMgr.GetEnemy(nextID)
	if !ok || nextCfg == nil || nextCfg.ShowEnemy <= 0 {
		log.Printf("[COMBAT] ERROR: changeTarget 缺少目标配表或 ShowEnemy=0 battleId=%d side=%s pos=%d curId=%d changeTarget=%d",
			e.BattleID, f.Side, f.Position, f.ID, nextID)
		return false
	}

	prevID := f.ID
	prevCD := make(map[int32]int32, len(f.Skills))
	for _, sk := range f.Skills {
		if sk != nil && sk.OverviewID > 0 {
			prevCD[sk.OverviewID] = sk.CurrentCD
		}
	}

	if f.Life <= 0 {
		f.Life = 1
	}
	f.Life++
	f.ID = nextCfg.ID
	f.ShowID = nextCfg.ShowEnemy
	f.Element = nextCfg.Element
	f.ChangeTarget = nextCfg.ChangeTarget
	f.InnateResist = nextCfg.ResistMask()
	if nextCfg.Note != "" {
		f.Name = nextCfg.Note
	}
	if nextCfg.Level > 0 {
		f.Level = nextCfg.Level
	}
	hp := nextCfg.BaseHP
	if hp <= 0 {
		hp = f.MaxHP
	}
	f.MaxHP = hp
	f.HP = hp
	f.Shield = 0
	f.ShieldBuffBacked = 0
	f.IsDead = false
	f.Atk = nextCfg.BaseAtk
	f.Def = nextCfg.BaseDef
	f.Speed = nextCfg.Speed
	critPermille := int32(500)
	if nextCfg.BaseCrit > 0 {
		critPermille = nextCfg.BaseCrit
	}
	f.Crit = critPermille * 10
	critMul := int32(1500)
	if nextCfg.BaseCritMul > 0 {
		critMul = nextCfg.BaseCritMul
	}
	f.CritMul = critMul
	f.Acc = nextCfg.BaseAcc
	f.Res = nextCfg.BaseRes
	f.Counter = nextCfg.Counter * 10
	f.T52ReactionStep = 0

	// 过滤旧被动标记与残留护盾（removeFighterBuffsLocked 写时复制，避免正在迭代旧 slice 的 DOT 循环错位），
	// 同时完整保留玩家施加的破甲/灼烧等异常及 Boss 自身战斗增益。
	e.removeFighterBuffsLocked(f, "change_target_reset", func(b *CombatBuff) bool {
		if strings.HasPrefix(b.Label, "passive:") {
			return true
		}
		if st, ok := cfgMgr.GetBuffState(b.StateID); ok && st != nil && IsShieldInfluence(st.Influence) {
			return true
		}
		return false
	})

	if nextSkills := BuildEnemySkills(nextCfg.ID); len(nextSkills) > 0 {
		for _, sk := range nextSkills {
			if sk != nil {
				if cd, had := prevCD[sk.OverviewID]; had {
					sk.CurrentCD = cd
				}
			}
		}
		f.Skills = nextSkills
	}

	if !e.passivesDisabled {
		e.attachPassivesForLocked(f)
		e.initCritPassivesLocked(f)
		t103SyncHPForMaxHP(f)
		t114ApplyCounterPassiveLocked(f)
	}
	f.SkillListPb = BuildSkillListPb(f, e.Players, e.Enemies)

	if rt := e.skillFWLive; rt != nil && rt.Definitions != nil {
		rt.RefreshBindingLocked(f)
		e.SkillFWInstallLiveBattleLocked()
	}
	e.skillFullRefreshAllPassiveDerivedLocked()
	e.wbEnrageSyncBossLocked(f)
	e.ensureDamageTelLocked().EnsureFighter(f)
	e.recordTransformPatchLocked(f)

	// #21：换形态日志补 resist prev->next，先天免疫口径变化（如破甲免疫 h）可审计。
	prevResist := ""
	if prevCfg, prevOK := cfgMgr.GetEnemy(prevID); prevOK && prevCfg != nil {
		prevResist = prevCfg.Resist
	}
	tier, maxTier := e.wbEnrageTierLocked(), e.wbLoseParamSMaxTierLocked()
	log.Printf("[COMBAT] Boss 阶段切换 changeTarget battleId=%d side=%s pos=%d %d->%d resist=%s->%s life=%d hp=%d nextTarget=%d selfLoop=%v loseParamSTier=%d/%d",
		e.BattleID, f.Side, f.Position, prevID, f.ID, prevResist, nextCfg.Resist, f.Life, f.HP, f.ChangeTarget, enemyIsTerminalSelfLoop(f), tier, maxTier)
	return true
}

func (e *CombatEngine) recordTransformPatchLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead {
		return
	}
	dst := &e.pendingSkillPatches
	if e.inBoundarySettlement {
		dst = &e.pendingBoundaryPatches
	}
	for _, p := range *dst {
		if p.Side == f.Side && p.Pos == f.Position {
			return
		}
	}
	*dst = append(*dst, DeadUnit{Side: f.Side, Pos: f.Position})
}

func (e *CombatEngine) drainBoundaryPatchListLocked() []*pb.CombatUnitDataBag {
	if e == nil || len(e.pendingBoundaryPatches) == 0 {
		return []*pb.CombatUnitDataBag{}
	}
	patches := e.pendingBoundaryPatches
	e.pendingBoundaryPatches = nil
	return e.unitBagsFromDeadUnitsLocked(patches, nil)
}

func (e *CombatEngine) drainSkillPatchBagsLocked(existing []*pb.CombatUnitDataBag) []*pb.CombatUnitDataBag {
	out := make([]*pb.CombatUnitDataBag, 0, len(existing)+len(e.pendingSkillPatches))
	out = append(out, existing...)
	if e == nil || len(e.pendingSkillPatches) == 0 {
		return out
	}
	patches := e.pendingSkillPatches
	e.pendingSkillPatches = nil
	seen := make(map[string]struct{}, len(out))
	for _, bag := range out {
		if bag != nil {
			seen[bag.GetSide()+"#"+itoa32(bag.GetPos())] = struct{}{}
		}
	}
	return append(out, e.unitBagsFromDeadUnitsLocked(patches, seen)...)
}

func (e *CombatEngine) unitBagsFromDeadUnitsLocked(entries []DeadUnit, seen map[string]struct{}) []*pb.CombatUnitDataBag {
	if len(entries) == 0 {
		return nil
	}
	disp := e.proceedDisplayLocked()
	out := make([]*pb.CombatUnitDataBag, 0, len(entries))
	for _, d := range entries {
		f := e.fighterLocked(d.Side, d.Pos)
		if f == nil || f.IsDead {
			continue
		}
		k := actorKey(f)
		if seen != nil {
			if _, dup := seen[k]; dup {
				continue
			}
			seen[k] = struct{}{}
		}
		if bag := e.unitBagLocked(f, disp); bag != nil {
			out = append(out, bag)
		}
	}
	return out
}
