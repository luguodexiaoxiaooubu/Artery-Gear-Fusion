package combat

import "sort"

// damageRecordKey 复合主键：按 (Type, ID, Pos) 精确唯一定位战场上的单位槽位。
type damageRecordKey struct {
	Type int32
	ID   int32
	Pos  int32
}

// DamageTelemetry 战斗伤害与承伤遥测聚合器（t8）。
// 负责在战斗进行期间跨波次累加真实战斗伤害、受击承伤、恢复生命与最终阵亡标记，
// 去重不丢失，为结算 DemageInfo 提供权威数据源。
type DamageTelemetry struct {
	records map[damageRecordKey]*FighterDamageRecord
}

// NewDamageTelemetry 创建空的遥测聚合器。
func NewDamageTelemetry() *DamageTelemetry {
	return &DamageTelemetry{
		records: make(map[damageRecordKey]*FighterDamageRecord),
	}
}

// EnsureFighter 保证某战斗单位在遥测表中有一条记录（幂等）。
func (dt *DamageTelemetry) EnsureFighter(f *CombatFighter) *FighterDamageRecord {
	if dt == nil || f == nil {
		return nil
	}
	unitType := int32(1)
	if f.Side == SideEnemy {
		unitType = 2
	}
	key := damageRecordKey{Type: unitType, ID: f.ID, Pos: f.Position}
	rec, ok := dt.records[key]
	if !ok {
		// DisplayID 与 ID 分离：ID 用于服务端去重/记账（战姬 TableID），
		// DisplayID 是客户端 DemageInfo.field 1 查 ShowagData/ShowenemyData 的展示 id。
		// 玩家战姬的 ShowID 由 squad_engine 填入 ShowAG；敌方由 engine 填 ShowEnemy。
		displayID := f.ShowID
		if displayID <= 0 {
			displayID = f.ID
		}
		rec = &FighterDamageRecord{
			Type:      unitType,
			ID:        f.ID,
			DisplayID: displayID,
			Pos:       f.Position,
		}
		dt.records[key] = rec
	}
	if f.IsDead {
		rec.Die = 1
	}
	return rec
}

// Account before revival, without counting overkill or changing combat amounts.
func creditedHit(absorbed, hpBefore, remaining int32) int64 {
	return int64(max(0, absorbed)) + int64(max(0, min(hpBefore, remaining)))
}
func (e *CombatEngine) recordPeriodicDamageLocked(b *CombatBuff, target *CombatFighter, loss int32) {
	if loss <= 0 {
		return
	}
	var src *CombatFighter
	if b.sourceID > 0 && b.SourceSide != "" {
		pos := b.SourcePos
		if b.detachedSourcePos != 0 {
			pos = b.detachedSourcePos
		}
		src = &CombatFighter{ID: b.sourceID, ShowID: b.sourceShowID, Side: b.SourceSide, Position: pos}
	}
	// Unknown casters contribute only to the recipient's damage taken.
	e.ensureDamageTelLocked().RecordDamage(src, target, int64(loss))
}

// RecordDamage 记录一次造成的真实伤害：攻击者累加造成伤害，受击者累加承受伤害。
func (dt *DamageTelemetry) RecordDamage(actor *CombatFighter, target *CombatFighter, damage int64) {
	if dt == nil || damage <= 0 {
		return
	}
	if aRec := dt.EnsureFighter(actor); aRec != nil {
		aRec.Damage += damage
	}
	if tRec := dt.EnsureFighter(target); tRec != nil {
		tRec.Suffer += damage
	}
}

// RecordHeal 记录一次生命恢复：受治疗者累加恢复生命。
func (dt *DamageTelemetry) RecordHeal(actor *CombatFighter, target *CombatFighter, heal int64) {
	if dt == nil || heal <= 0 {
		return
	}
	dt.EnsureFighter(actor)
	if tRec := dt.EnsureFighter(target); tRec != nil {
		tRec.Resume += heal
	}
}

// UpdateDead 同步单位的最新存活/阵亡状态。
func (dt *DamageTelemetry) UpdateDead(f *CombatFighter, isDead bool) {
	if dt == nil || f == nil {
		return
	}
	if rec := dt.EnsureFighter(f); rec != nil {
		if isDead {
			rec.Die = 1
		} else {
			rec.Die = 0
		}
	}
}

// Collect 返回已按 (Type 升序, Pos 升序, ID 升序) 稳定排序的去重明细切片。
func (dt *DamageTelemetry) Collect() []FighterDamageRecord {
	if dt == nil || len(dt.records) == 0 {
		return nil
	}
	out := make([]FighterDamageRecord, 0, len(dt.records))
	for _, r := range dt.records {
		if r != nil {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		if out[i].Pos != out[j].Pos {
			return out[i].Pos < out[j].Pos
		}
		return out[i].ID < out[j].ID
	})
	return out
}
