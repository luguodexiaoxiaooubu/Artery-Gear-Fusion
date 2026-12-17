package combat

import (
	"regexp"

	"server/config"
)

// batch17 / task-100：15401502「沙耶香2技能」（AG 10040015 第二槽 isPassive=1）
// 只落一条有明确参数/受众/时点的原句：
//
//	「除自身外的其他角色使用技能后，增加自身 N 能量值并推进自身行动条 M%」
//
// 不新建 typed event/op、不新建 schema、不新增 engine 全局可变 flag/stamp。
// 触发域与既有全局 h2YuiS2OnAnyCastLocked 完全相同：已完成普通 non-extra cast
// （调用点在 skillfw_live_cast.go 的 !isExtraAction && !e.passivesDisabled 域内）。
// extra/counter 是否触发本句缺证 ⇒ Open，不拓域。
// 原技能的满能追加作为独立阶段执行，由 CastCommit 消费配表 cost。
// 开战 50 基础能量已由 t216 通用链接管，不重复。
// batch22（task-118）把 holder 谓词扩到真专武 lv1–9 版 15401511（见下方 b22SayaWeaponOverview）。
const b17SayaOverview int32 = 15401502

// batch22 / task-118：真专武 lv1–9 把本体第二槽换成 15401511
// （ExclusiveweaponlevellinkData_Xls.lua:1745 `4015001` skillChange={15401502,15401511}；
// lv≥10 的 `4015010` 再换 15401512，**不在本单**）。
// B21 六级 diff 已证：15401511 = 15401502 + 「战斗开始时，自身额外获得 15 能量值」一句，
// 而「除自身外的其他角色使用技能后，增加自身 N 能量值并推进自身行动条 M%」
// 两版**同参**（能量 5/6/6/8/8/10、推条 3/3/4/4/6/6%）。该句服务端只有本文件这条 producer，
// 且原谓词只认 15401502 ⇒ 专武持有者一直漏触发。本单只把谓词扩到 15401511，
// 不纳 15401512/13/14，不改 hook 域/时点/参数口径/CP 与推条的绝对回显。
const b22SayaWeaponOverview int32 = 15401511

// p03SayaOtherCastOverviews 是本句「除自身外的其他角色使用技能后，增加自身 N 能量值并推进自身行动条 M%」
// 的**已核持有版本**清单（显式列举，不按 ID 区间泛化；顺序即优先级，本体/11 在前）：
//
//	15401502 本体第二槽；
//	15401511 专武 lv1–9  （tier 4015001 skillChange={15401502,15401511}）；
//	15401512 专武 lv10–19（tier 4015010 skillChange={15401511,15401512}）；
//	15401513 专武 lv20–29（tier 4015020 skillChange={15401512,15401513}）；
//	15401514 专武 lv30+  （tier 4015030 skillChange={15401513,15401514}）。
//
// batch23 逐版核对（**已按原文更正**）：五版 ordinary 资源句的 N/M 六级全一致（5/6/6/8/8/10 与 3/3/4/4/6/6%），
// 但 **15401513 / 15401514 在该句「推进自身行动条 M%」之后还紧跟一句条件句**：
//
//	「此时若自身处于减益状态，额外增加自身 5 能量值」
//
// （02/11/12 六级全无此句；13/14 六级逐级实核 extra 均 5）⇒ 该条件额外 CP 已在本文件按**实际持有版本当级原文**实现，
// 12–14 的前奏解除 2 个减益，14 解除后直接授予三态。

// p03SayaOtherCastSkill 取「本句」在该单位身上的持有技能（按已核版本顺序取第一个命中）。
func p03SayaOtherCastSkill(f *CombatFighter) *CombatSkill {
	// 已核持有版本，显式列举（不按 ID 区间泛化）：15401502 本体 / 15401511 lv1–9 /
	// 15401512 lv10–19 / 15401513 lv20–29 / 15401514 lv30+。顺序即优先级，本体与 11 在前。
	for _, ov := range [...]int32{b17SayaOverview, b22SayaWeaponOverview, 15401512, 15401513, 15401514} {
		if sk := t12SkillByOverview(f, ov); sk != nil {
			return sk
		}
	}
	return nil
}

func isSayaPrelude(overviewID int32) bool {
	switch overviewID {
	case b17SayaOverview, b22SayaWeaponOverview, 15401512, 15401513, 15401514:
		return true
	default:
		return false
	}
}

var (
	reB17SayaEnergy = regexp.MustCompile(`增加自身\s*([0-9]+)\s*能量值`)
	reB17SayaGauge  = regexp.MustCompile(`推进自身行动条\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
	// batch23：13/14 在 ordinary 资源句之后再跟一句条件句「此时若自身处于减益状态，额外增加自身 N 能量值」
	// （02/11/12 六级无此句 ⇒ 解析失败即 0，天然按实际持有版本生效；13/14 六级逐级实核 N 均 5）。
	reB17SayaExtraCP = regexp.MustCompile(`此时若自身处于减益状态[，,]额外增加自身\s*([0-9]+)\s*能量值`)
	// 51999019 为 BuffeffectData_Xls 真行 beInfluence=11023 / beAddEffect=0 /
	// beFloatType=0 / soundID=0（tools/query_config 实测，client_dump/configs_lua
	// BuffeffectData_Xls.lua:32 逐字同）。客户端 CombatActorBase.lua:1425-1428 对
	// 11023 调 RefreshRoleCP(parameter2,false) → :209-217 self.cp=maincp;
	// RefreshCpBar。engine_push.go 的 actorcp/maincp 只带施放者 CP，故非施放者
	// 增量必须经这条既有 postbe 特效随同一 6018 包回显。
	b17SayaCPEffectID int32 = 51999019
)

// p03SayaSelfHasDebuff 与既有「自身存在减益」同口径（boundary_f7f8_t35.go:817-831 的 t35BCondSelfHasDebuff）：
// 只看**已挂载** buff 的 BuffstateData.bsType ∈ {2,4}（2/4 = 减益）；配置缺失不算，不自行猜、不加临时 flag。
func p03SayaSelfHasDebuff(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil && (cfg.Type == 2 || cfg.Type == 4) {
			return true
		}
	}
	return false
}

// After a completed cast, other units grant resources. Any caster can trigger
// an already charged Prelude, including its holder's own ordinary cast.
func (e *CombatEngine) sayaAfterCastLocked(caster *CombatFighter) {
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			holder := team[pos]
			if holder == nil || holder.IsDead {
				continue
			}
			passive := p03SayaOtherCastSkill(holder)
			if passive == nil || passive.SkillLevel <= 0 || !passive.IsPassive {
				continue
			}
			if holder != caster {
				e.sayaGainFromOtherCastLocked(holder, passive)
			}
			e.trySayaPreludeLocked(holder, passive)
		}
	}
}

func (e *CombatEngine) sayaGainFromOtherCastLocked(holder *CombatFighter, passive *CombatSkill) {
	n, ok := t12MatchInt(passive.OverviewID, passive.SkillLevel, reB17SayaEnergy)
	m, gaugeFound := t12Match(passive.OverviewID, passive.SkillLevel, reB17SayaGauge)
	if !ok || n <= 0 || !gaugeFound || len(m) < 2 {
		return
	}
	pct := t275Flt(m[1])
	if pct <= 0 {
		return
	}
	delta := e.t47AddEnergyLocked(holder, n)
	if extra, ok := t12MatchInt(passive.OverviewID, passive.SkillLevel, reB17SayaExtraCP); ok && extra > 0 && p03SayaSelfHasDebuff(holder) {
		delta += e.t47AddEnergyLocked(holder, extra)
	}
	if delta > 0 {
		e.queueBuffEffectLocked(buffEffectWire{
			Side:     string(holder.Side),
			Pos:      holder.Position,
			EffectID: b17SayaCPEffectID,
			Param2:   float32(holder.CP),
		})
	}
	e.addProceedingLocked(holder, float32(pct)/100.0)
}

func (e *CombatEngine) trySayaPreludeLocked(holder *CombatFighter, passive *CombatSkill) {
	if passive.Cost <= 0 || holder.CP < passive.Cost {
		return
	}
	manager := config.GetConfigManager()
	if manager == nil {
		return
	}
	overview, ok := manager.GetSkillOverview(passive.OverviewID)
	if !ok || overview == nil || passive.SkillLevel > overview.MaxLevel {
		return
	}
	branches := overview.Level(passive.SkillLevel)
	if len(branches) == 0 {
		return
	}
	branchIndex := 0
	if len(branches) > 1 && int64(holder.HP)*2 < int64(holder.EffectiveMaxHP()) {
		branchIndex = 1
	}
	sumID := branches[branchIndex]
	sum, ok := manager.GetSkillSum(sumID)
	if !ok || sum == nil || sum.BoxType != 3 {
		return
	}
	cast := skillFWCloneLiveSkill(passive)
	cast.IsPassive, cast.Heals = false, false
	cast.Passives = nil
	cast.SumID, cast.BranchID = sumID, sum.FloorBranch
	part04RunExtraSkill(e, holder, passive.SkillPos, cast, holder.Position, 4, false, false, "saya:prelude")
}

func (e *CombatEngine) applySayaPreludeLocked(actor *CombatFighter, skill *CombatSkill) int {
	// HERO-P1-23: 15401512 与 15401513/14 同样已由 Part04Complex before-hit 独占清 2 减益，
	// 此处仅保留基础/EW+1（15401502/15401511）清 1 减益，防止 15401512 双重净化（清 4 个）。
	switch skill.OverviewID {
	case b17SayaOverview, b22SayaWeaponOverview:
		e.ExecuteDispelLocked(actor, 2, 1)
	}
	// HERO-P2-08: 恰好 50% 血量（2*HP == MaxHP）归入「≥50%」分支，恒享防御上升 + 暴击伤害上升（不再 0 buff 漏掉）。
	hp, maxHP := int64(actor.HP)*2, int64(actor.EffectiveMaxHP())
	all := skill.OverviewID == 15401514
	applied := 0
	for _, spec := range ActiveBuffSpecsForSkill(skill.OverviewID, skill.SkillLevel) {
		switch spec.ItemShowID {
		case 50999002: // defense up (unconditional)
		case 50999004: // critical damage up (>= 50% HP)
			if !all && hp < maxHP {
				continue
			}
		case 50999804: // heal over time (< 50% HP)
			if !all && hp >= maxHP {
				continue
			}
		default:
			continue
		}
		if part04ApplyBuffDirect(e, actor, actor, spec.StateID, 2, "saya:prelude") {
			applied++
		}
	}
	return applied
}
