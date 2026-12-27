package combat

import (
	"log"
	"sort"

	"server/config"
	"strings"
)

func init() {
	enemyCatballChaseGoalInstall()
}

// ============================================================================
// 特殊 skillType 直译（t55 / 批次B-P3）
// ============================================================================
//
// 真源：SkillsumData_Xls.skillType + stParam。t42 已对 0(30行)/2+3(58行)/4(48行)/
// 5(7行)/6(29行) 做全量抽样，结构全部实锤（docs/AGFREVIVAL/t42-batch-b-prereqs.md §3）：
//
//	skillType 0 (30行)  敌方普攻：stParam=null，boxType=1，floorBranch 直连「id+2000000」。
//	                    → 走既有伤害路径，本文件不介入（零回归，见 TestEnemyBasicSkillTypeZeroUnchanged）。
//	skillType 1 (6346行) 普通技能：同上。
//	skillType 2/3(58行) 变身族：stParam=[[0,0,<Skilloverview id 列表>]]
//	                    → 变形 = 把该单位的 skilllist 整体换成形态技能（与客户端
//	                      ChangeFormSkill 的 evolSkill 链同构）。本文件 morphLocked。
//	skillType 4 (48行)  boss 追击：stParam={"Random":N(1..4),"ReviveHP":0.1..1}
//	                    → 随机 N 个目标造成伤害（**不致死**，HP 保底 1）+ 自身按
//	                      MaxHP*ReviveHP 回血（dmgtype=5 绿字）。
//	skillType 5 (7行)   比例回血：stParam="0.3"/"1"（字符串）
//	                    → 对技能目标按 MaxHP*ratio 回血（dmgtype=5，治疗天然不致死）。
//	skillType 6 (29行)  召唤：stParam=[{"SummonID":id,"PosIndex":1..3,"Replace":0|1}]
//	                    → 在**施法者阵营**的 PosIndex 落位生成单位。
//
// 【红线】
//   - 蓝图 §7「不做清单」零触碰：不碰 Skillshow 演出、CombateffectData 特效、
//     reinlist（召唤物是否进 6016.reinlist 属批次D）、floorBranch 多分支条件。
//   - 治疗口径沿用 t43：dmgtype=5，客户端走绿字分支，不产生死亡。
//   - 序章零变化：序章技能全部是 skillType 0/1（CustommadeagData 的试用技能），
//     本文件的入口只对 2..6 触发。
const (
	// SkillTypeEnemyBasic 敌方普攻（无 stParam，走标准 Skillbranch 链）。
	SkillTypeEnemyBasic int32 = 0
	// SkillTypeNormal 普通技能（与 0 同路径）。
	SkillTypeNormal int32 = 1
	// SkillTypeTransform 变身族（t42：56 行）+ SkillTypeTransformMulti 多阶段变身（2 行）。
	SkillTypeTransform      int32 = 2
	SkillTypeTransformMulti int32 = 3
	// SkillTypeBossChase boss 追击：随机 N 目标 + 比例回血。
	SkillTypeBossChase int32 = 4
	// SkillTypeHealRatio 字符串比例回血。
	SkillTypeHealRatio int32 = 5
	// SkillTypeSummon 召唤。
	SkillTypeSummon int32 = 6
)

// Both compilation and execution use this family. Multi-stage forms
// retain their original type and payload when the morph handler executes.
func specialSkillFamily(t int32) int32 {
	switch t {
	case SkillTypeTransform, SkillTypeTransformMulti:
		return SkillTypeTransform
	case SkillTypeBossChase, SkillTypeHealRatio, SkillTypeSummon:
		return t
	default:
		return 0
	}
}

// IsSpecialSkillType 判断该 skillType 是否需要走 special_skills.go 的分支。
// 0/1 返回 false（既有路径，零回归）；2..6 返回 true；未知值同样返回 false，
// 让未知类型自然退回伤害路径而不是被静默吞掉。
func IsSpecialSkillType(t int32) bool {
	return specialSkillFamily(t) != 0
}

// isMorphAttackCompositeSkill 判定「变身 + 攻击」复合技能（如修罗 S3 15004603 / 觉醒 15004607）：
// 配表 SkillType=2/3（切换形态），同时 BoxType==1、挂载非空攻击段表 SkillsSeg 且通过 evolSkill 变身。
// 纯变身技（如 15001603/15006602/15017683/15004698 等无攻击段或非敌方攻击池）返回 false。
func isMorphAttackCompositeSkill(sk *CombatSkill, boxType int32, rates []float64, segSum float64) bool {
	if sk == nil || sk.IsPassive || boxType != 1 {
		return false
	}
	if specialSkillFamily(sk.SkillType) != SkillTypeTransform {
		return false
	}
	return len(sk.EvolSkillIDs) > 0 && len(rates) > 0 && segSum > 0
}

// runSpecialSkillLocked 执行特殊 skillType。调用方（engine.executeSkill）必须已持有
// e.mu 且已设置 e.inStage（段表现窗口），返回后由调用方做统一的冷却/收尾。
//
// 返回 true 表示"已由特殊分支处理完"，调用方不得再走伤害循环。
func (e *CombatEngine) runSpecialSkillLocked(actor *CombatFighter, sk *CombatSkill, targetPos int32, res *SkillExecutionResult) bool {
	if actor == nil || sk == nil || res == nil {
		return false
	}
	// t42：主动复活（15010103/15010803）先于通用 skillType 分流。
	if e.runT42ReviveSkillLocked(actor, sk, targetPos, res) {
		return true
	}
	switch specialSkillFamily(sk.SkillType) {
	case SkillTypeTransform:
		return e.morphLocked(actor, sk, res)
	case SkillTypeSummon:
		return e.summonLocked(actor, sk, res)
	case SkillTypeBossChase:
		return e.bossChaseLocked(actor, sk, res)
	case SkillTypeHealRatio:
		return e.healRatioLocked(actor, sk, targetPos, res)
	}
	return false
}

// ---------------------------------------------------------------------------
// skillType 2/3：变身（换 skilllist）
// ---------------------------------------------------------------------------

// morphLocked 把施法者的技能表整体替换为形态技能（t25/B11）。
//
// 唯一真源是**客户端** ChangeFormSkill（work/device_lua_all/CombatActorBase.lua:317-413）：
// 它遍历当前每个技能、取该技能自己的 evolSkill 数组，逐条生成形态技能，然后
// **整体替换** allSkillDict/showSkillDict。四条硬语义（逐行对应 Lua）：
//
//	evollv      = (形态.inheritLv==1) ? 原技能.lv : 1     -- :365-367
//	evolcd      = (形态.inheritCD==1) ? 原技能.cd : 形态.initCD -- :368-373
//	形态槽位     = 形态技能自己的 skillPos                 -- :390-392
//	无 evolSkill 的技能不再存在                            -- :402-403（整体替换）
//
// 旧实现（t55）读的是 SkillsumData.stParam 的形态 id 列表、槽位用列表下标 i+1、
// 等级一律沿用施法者技能等级、冷却一律 0 —— 与上面四条全部冲突：
// 配表里玩家侧三条链（10000016/10000046/10000066）全是 inheritCD=1，
// 旧写法会让形态技能免冷却（刚变完立刻再变/立刻放）。
//
// 冷却：变身技自身 Cooldown>0 时引擎会在本函数返回后把**旧**技能写成 Cooldown+1，
// 但旧技能已不在表内 ⇒ 这里预先按同一口径把冷却落到继承槽（客户端
// CombatActorBase.lua:270-287 收到 cdlist 的旧 ovid 时也是这样反查覆盖新形态槽的）。
// t15/P2-2：额外行动不占用常规回合（engine_skill.go:197-204），不得预落 Cooldown+1；
// 由于不改 engine_skill.go，以下用只读的 morphExtraActionLocked 探测该状态。
//
// 被动技能：若原技能没有 evolSkill，则**保留**（唯一偏离客户端整体替换之处）。
// 理由：服务端 actor.Skills 里的被动项是 attachPassivesForLocked /
// ReattachPassivesAfterClear（passive.go:82-110 / :191-…）的载荷来源，删掉会让
// 单位在换波清 buff 之后永久失去被动；客户端 allSkillDict 只是 UI/冷却字典。
// 主动技能没有 evolSkill 时按客户端口径丢弃（实测 18 个 owner 里为 0 例）。
func (e *CombatEngine) morphLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) bool {
	if actor == nil || sk == nil {
		return false
	}
	extraAction := e.morphExtraActionLocked(actor, sk)
	// t286：15017683 原文「解除自身全部减益，恢复自身 70% 最大生命值，并变形为…」，
	// 属施法技能在变形前生效的效果（形态技能 15017693 只有全体伤害+复活）。
	// 复用既有通道：ExecuteDispelLocked(弱化=2, count=0 即全部) + HealAmountForSkill(t97/t244 文案系数)，
	// 不新增平行治疗/净化通道；变形失败或等级非法时效果仍按原句先结算。
	// t286：15017683「解除自身全部减益，恢复自身 70% 最大生命值，并变形为…」与觉醒修罗 15004607
	// 「清除自身全部减益状态，进入「修罗模式」…」只在原文显式包含自净条款时才触发；
	// 其余变身技（如未觉醒修罗 15004603）不得无条件清减益。
	if sk.OverviewID != 15902005 && t286SelfDispelClause(sk.OverviewID, sk.SkillLevel) {
		if removed := e.ExecuteDispelLocked(actor, 2, 0); len(removed) > 0 {
			log.Printf("[COMBAT] 变身自净 battleId=%d side=%s pos=%d skillOv=%d 解除弱化=%d", e.BattleID, actor.Side, actor.Position, sk.OverviewID, len(removed))
		}
	}
	// B24：莱莎克拉肯 4 层变身技 15017687 原文（I18nData_Xls_1.lua:790）：
	// 「解除自身全部减益状态，根据自身生命值为自身赋予不可解除的防护罩状态后，为自身恢复 70% 最大生命值，使自身形态改变」。
	// 严格使用 BuffstateData[50176911]（bsType=0, bsInfluence=5099, bsIcon=buff_shield_unchanging），
	// 盾量经统一通道 ShieldAmountForSkill（配表与 I18n 无百分比列时为 0，零伪造系数）。
	if sk.OverviewID == 15017687 && !actor.IsDead {
		if mgr := config.GetConfigManager(); mgr != nil {
			if _, ok := mgr.GetBuffState(50176911); ok {
				shieldAmt := ShieldAmountForSkill(actor, sk)
				e.applyBuffLocked(actor.Side, actor.Position, ShieldBuffSpec(50176911, 0, shieldAmt, "morph_shield_50176911"))
			}
		}
	}
	if amount, ok := t286MorphSelfHeal(actor, sk); sk.OverviewID != 15902005 && ok && amount > 0 && !actor.IsDead {
		healed, _ := e.applyFighterHealLocked(actor, actor, sk, amount, "morph_heal")
		e.ensureDamageTelLocked().RecordHeal(actor, actor, int64(healed))
		if healed > 0 {
			// B24：13017683/13017687 等纯变身分支 SkillsSeg 为空，必须走 Postbe/Preparebelist
			// 51999998 (beInfluence=3) 同步治疗飘字与最新血量至客户端。
			e.queueBuffEffectLocked(buffEffectWire{
				Side:     string(actor.Side),
				Pos:      actor.Position,
				EffectID: genericHealBuffEffectID,
				Param1:   float32(healed),
				Param2:   float32(actor.HP),
				Param3:   float32(actor.Shield),
			})
		}
		maxHP := actor.EffectiveMaxHP()
		if maxHP <= 0 {
			maxHP = actor.MaxHP
		}
		log.Printf("[COMBAT] 变身自愈 battleId=%d side=%s pos=%d skillOv=%d heal=%d hp=%d/%d", e.BattleID, actor.Side, actor.Position, sk.OverviewID, healed, actor.HP, maxHP)
	}
	castSkill := sk.OverviewID
	next, carriedPassives := buildFormSkillsWithExtraActionLocked(actor, sk, extraAction)
	// t31：Form-only 形态（原表 stParam 三目标、evolSkill 为空）不走 evol 构建，
	// 而「只保留被动」的 next 又会让旧 len(next)==0 兜底永不触发。这里按本次
	// 施放已冻结的 cast program 目标列表补齐主动形态槽，被动原实例原样保留。
	if formIDs := e.morphFrozenFormIDsLocked(actor, sk); len(formIDs) > 0 && !hasActiveFormSkill(next) {
		forms := make(map[int32]*CombatSkill, len(formIDs))
		cfgMgr := config.GetConfigManager()
		for i, ovID := range formIDs {
			form := formSkillFromIDs(cfgMgr, sk, sk, ovID, extraAction)
			if form == nil || (form.SumID <= 0 && !form.IsPassive) {
				log.Printf("[COMBAT] 变身 Form-only 形态无合法 skillsumid ovID=%d sum=%d：跳过", ovID, formSumID(form))
				continue
			}
			addSkill(forms, form, int32(i+1))
		}
		if len(forms) == 0 {
			log.Printf("[COMBAT] 变身 Form-only 形态目标全部缺行 skillOv=%d castSkill=%d extra=%v ids=%v：不改写技能表",
				sk.OverviewID, castSkill, extraAction, formIDs)
			return true
		}
		for slot, form := range forms {
			if prev, dup := next[slot]; dup && prev != nil && prev.OverviewID != form.OverviewID {
				log.Printf("[COMBAT] 变身 Form-only 槽位冲突 pos=%d keep=%d drop=%d（fromOv=%d）",
					slot, prev.OverviewID, form.OverviewID, sk.OverviewID)
				continue
			}
			form.Index = slot
			next[slot] = form
		}
		log.Printf("[COMBAT] 变身 Form-only 形态（冻结 stParam 列表）castSkill=%d extra=%v ids=%v -> %d 个形态技能",
			castSkill, extraAction, formIDs, len(forms))
	} else if len(next) == 0 {
		// 兜底：配表 evolSkill 全空（或全部解析失败）时才回退 stParam 形态列表，
		// 并保留 t55 的槽位/等级口径，让旧数据仍能变身而不是静默无效。
		next = formSkillsFromStParam(sk)
		if len(next) == 0 {
			log.Printf("[COMBAT] 变身无可用形态表 skillOv=%d castSkill=%d extra=%v actor=%s pos=%d evol/stParam 均为空：按无效果处理",
				sk.OverviewID, castSkill, extraAction, actor.Side, actor.Position)
			return true
		}
		log.Printf("[COMBAT] 变身 evolSkill 为空，回退 stParam 形态列表 skillOv=%d castSkill=%d extra=%v ids=%v",
			sk.OverviewID, castSkill, extraAction, sk.FormSkillIDs)
	}
	oldPassiveIDs := make(map[int32]bool)
	for _, oldSk := range actor.Skills {
		if oldSk != nil && oldSk.IsPassive && oldSk.OverviewID > 0 {
			oldPassiveIDs[oldSk.OverviewID] = true
		}
	}
	// t21 组06 + B6 + B8：
	// - 首次进入变身形态时快照原技能表供退变身/复活恢复，并按 ShowagData/ShowenemyData.hensinForm 切换 ShowID；
	// - 双向切换形态（如辛迪 15006624->15006614、十章双子黑白互切）切回原技能表时清除 MorphOriginSkills
	//   并还原基础 ShowID，避免重连或状态判断滞留变身态。
	returnedToBase := actor.MorphOriginSkills != nil && morphSkillsMatchOrigin(next, actor.MorphOriginSkills)
	if returnedToBase {
		actor.MorphOriginSkills = nil
		if baseShow := e.resolveBaseShowIDLocked(actor); baseShow > 0 {
			actor.ShowID = baseShow
		}
	} else {
		if actor.MorphOriginSkills == nil {
			actor.MorphOriginSkills = b06SnapshotSkills(actor.Skills)
		}
		if !e.isMorphedShowIDLocked(actor) {
			if cfgMgr := config.GetConfigManager(); cfgMgr != nil {
				isAG := actor.Side == e.playerSide || actor.skillsFromPlayerSquad
				if nextShow := cfgMgr.GetShowHensinForm(actor.ShowID, isAG); nextShow > 0 {
					actor.ShowID = nextShow
				}
			}
		}
	}
	actor.Skills = next
	e.syncMorphPassiveBuffsLocked(actor, oldPassiveIDs)
	// 6018 的 fightlist/skilllist 与下一回合 6016 的 skilllist 都读 SkillListPb，
	// 不重建会让客户端继续显示旧形态的技能槽。
	actor.SkillListPb = BuildSkillListPb(actor, e.Players, e.Enemies)
	// t31：真实换槽后走既有 binding 通道记录新 Gen 并重装冻结程序/Registry/FinalBinding，
	// 让新形态技能在本场同一套规则下立即可施放；重放不进入执行，故不会重复变形。
	if rt := e.skillFWLive; rt != nil && rt.Definitions != nil {
		rt.RefreshBindingLocked(actor)
		e.SkillFWInstallLiveBattleLocked()
	}
	// B23：若本次变身发生在回合边界结算（AdvanceTimeline，如夜魔女回合末 HP==1 变身），
	// 登记 6016.Patchlist 补丁，避免变身滞留跨帧 pendingExtraStages 导致客户端不同步。
	if e.inBoundarySettlement {
		e.recordTransformPatchLocked(actor)
	}
	e.b04TwinWhiteToBlackAfterMorphLocked(actor, sk)
	log.Printf("[COMBAT] 变身 battleId=%d side=%s pos=%d skillOv=%d castSkill=%d extra=%v showID=%d returnedBase=%v -> %d 个形态技能 保留被动=%d slots=%v",
		e.BattleID, actor.Side, actor.Position, sk.OverviewID, castSkill, extraAction, actor.ShowID, returnedToBase,
		len(next), carriedPassives, skillSlotsOf(next))
	// 变身本身不产生伤害/治疗：res.TargetHits 保持空，客户端按表现层播变形动画。
	return true
}

func morphSkillsMatchOrigin(next, origin map[int32]*CombatSkill) bool {
	if len(origin) == 0 || len(next) == 0 {
		return false
	}
	originCount := 0
	for slot, origSk := range origin {
		if origSk == nil {
			continue
		}
		originCount++
		cur := next[slot]
		if cur == nil || cur.OverviewID != origSk.OverviewID {
			return false
		}
	}
	nextCount := 0
	for _, sk := range next {
		if sk != nil {
			nextCount++
		}
	}
	return originCount > 0 && originCount == nextCount
}

func (e *CombatEngine) isMorphedShowIDLocked(f *CombatFighter) bool {
	if e == nil || f == nil || f.ShowID <= 0 {
		return false
	}
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil {
		return false
	}
	isAG := f.Side == e.playerSide || f.skillsFromPlayerSquad
	if isAG {
		if agCfg, ok := cfgMgr.GetArmorGirl(f.ID); ok && agCfg != nil && f.ShowID == agCfg.ShowAG {
			return false
		}
		if cfgMgr.GetShowAGBaseFromHensin(f.ShowID) > 0 {
			return true
		}
		if back := cfgMgr.GetShowAGHensinForm(f.ShowID); back > 0 && cfgMgr.GetShowAGHensinForm(back) == f.ShowID && f.ShowID > back {
			return true
		}
		return false
	}
	if enCfg, ok := cfgMgr.GetEnemy(f.ID); ok && enCfg != nil && enCfg.ShowEnemy > 0 {
		return f.ShowID != enCfg.ShowEnemy
	}
	if cfgMgr.GetShowEnemyBaseFromHensin(f.ShowID) > 0 {
		return true
	}
	if back := cfgMgr.GetShowEnemyHensinForm(f.ShowID); back > 0 && cfgMgr.GetShowEnemyHensinForm(back) == f.ShowID && f.ShowID > back {
		return true
	}
	return false
}

func (e *CombatEngine) resolveBaseShowIDLocked(f *CombatFighter) int32 {
	if e == nil || f == nil || f.ShowID <= 0 {
		return 0
	}
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil {
		return f.ShowID
	}
	isAG := f.Side == e.playerSide || f.skillsFromPlayerSquad
	if isAG {
		if !e.isMorphedShowIDLocked(f) {
			return f.ShowID
		}
		if back := cfgMgr.GetShowAGHensinForm(f.ShowID); back > 0 {
			return back
		}
		if back := cfgMgr.GetShowAGBaseFromHensin(f.ShowID); back > 0 {
			return back
		}
		return f.ShowID
	}
	if enCfg, ok := cfgMgr.GetEnemy(f.ID); ok && enCfg != nil && enCfg.ShowEnemy > 0 {
		return enCfg.ShowEnemy
	}
	if !e.isMorphedShowIDLocked(f) {
		return f.ShowID
	}
	if back := cfgMgr.GetShowEnemyBaseFromHensin(f.ShowID); back > 0 {
		return back
	}
	if back := cfgMgr.GetShowEnemyHensinForm(f.ShowID); back > 0 {
		return back
	}
	return f.ShowID
}

// revertFighterMorphToBaseLocked 将处于变身形态的单位还原回基础技能表与基础 ShowID：
// 从 f.MorphOriginSkills 恢复各槽技能（冷却随槽位保留）、清空 MorphOriginSkills、
// 还原基础 ShowID、同步形态被动载荷、重建 SkillListPb 并刷新 SkillFW 实时绑定。
// 供修罗退模式、菲蒂护卫模式退出（B2）与死亡复活形态重置（B7）统一复用；调用方须已持有 e.mu。
func (e *CombatEngine) revertFighterMorphToBaseLocked(f *CombatFighter) bool {
	if e == nil || f == nil || len(f.MorphOriginSkills) == 0 {
		return false
	}
	oldPassiveIDs := make(map[int32]bool)
	for _, oldSk := range f.Skills {
		if oldSk != nil && oldSk.IsPassive && oldSk.OverviewID > 0 {
			oldPassiveIDs[oldSk.OverviewID] = true
		}
	}
	restored := make(map[int32]*CombatSkill, len(f.MorphOriginSkills))
	for slot, sk := range f.MorphOriginSkills {
		if sk == nil {
			continue
		}
		cp := *sk
		if cur := f.Skills[slot]; cur != nil {
			cp.CurrentCD = cur.CurrentCD
		}
		restored[slot] = &cp
	}
	if len(restored) == 0 {
		return false
	}
	f.Skills = restored
	f.MorphOriginSkills = nil
	if baseShow := e.resolveBaseShowIDLocked(f); baseShow > 0 {
		f.ShowID = baseShow
	}
	e.syncMorphPassiveBuffsLocked(f, oldPassiveIDs)
	f.SkillListPb = BuildSkillListPb(f, e.Players, e.Enemies)
	if rt := e.skillFWLive; rt != nil && rt.Definitions != nil {
		rt.RefreshBindingLocked(f)
		e.SkillFWInstallLiveBattleLocked()
	}
	return true
}

// syncMorphPassiveBuffsLocked reconciles passive.* permanent buffs after actor.Skills
// has been replaced by morphLocked: removes passive buffs owned by replaced passives
// (preserving 15902005/15902007 whose Phase-2 form keeps 150902006 Immortal until minions die)
// and mounts any newly acquired passive skills' lvNPassive payloads.
func (e *CombatEngine) syncMorphPassiveBuffsLocked(actor *CombatFighter, oldPassiveIDs map[int32]bool) {
	if e == nil || actor == nil {
		return
	}
	newPassiveIDs := make(map[int32]bool, len(actor.Skills))
	for _, sk := range actor.Skills {
		if sk != nil && sk.IsPassive && sk.OverviewID > 0 {
			newPassiveIDs[sk.OverviewID] = true
		}
	}
	if len(oldPassiveIDs) > 0 && len(actor.Buffs) > 0 {
		dropLabels := make(map[string]bool)
		for ovID := range oldPassiveIDs {
			if newPassiveIDs[ovID] || ovID == 15902005 || ovID == 15902007 {
				continue
			}
			dropLabels["passive:"+itoa32(ovID)] = true
		}
		if len(dropLabels) > 0 {
			e.removeFighterBuffsLocked(actor, "morph_sync_passive", func(b *CombatBuff) bool {
				return dropLabels[b.Label]
			})
		}
	}
	if !e.passivesDisabled {
		e.attachPassivesForLocked(actor)
	}
}

// morphExtraActionLocked 是 t15/P2-2 的只读额外行动探测，不修改 engine_skill.go。
// executeSkillInternal 对普通行动设置 CurrentActor=actor 且 actedThisRound=true；
// ExecuteExtraSkill 保持 prevActor / 不置位 actedThisRound，并在特殊技分支恢复 prevActor。
// 因此两种状态同时满足时才保守判为常规行动；边界不全时一律按额外行动处理，避免多写 CD。
func (e *CombatEngine) morphExtraActionLocked(actor *CombatFighter, sk *CombatSkill) bool {
	if e == nil || actor == nil || sk == nil || e.CurrentActor != actor {
		return true
	}
	return !e.actedThisRound[actorKey(actor)] && !e.isCurrentExtraTurnActorLocked(actor)
}

// MorphFormBuildForTest 是 server/tests 包的只读测试桥：以常规/额外行动模式构建形态表。
// 生产代码不调用，协议与引擎状态不受影响。
func MorphFormBuildForTest(actor *CombatFighter, castSkill *CombatSkill, extraAction bool) (map[int32]*CombatSkill, int) {
	return buildFormSkillsWithExtraActionLocked(actor, castSkill, extraAction)
}

// buildFormSkillsLocked 按客户端 ChangeFormSkill 的规则重建技能表。
// 返回形态技能表（槽位 -> 技能）与保留下来的被动技能数。
// buildFormSkillsLocked 保留 B11 的二参数调用面，供既有 combat 包测试使用。
func buildFormSkillsLocked(actor *CombatFighter, castSkill *CombatSkill) (map[int32]*CombatSkill, int) {
	return buildFormSkillsWithExtraActionLocked(actor, castSkill, false)
}

// buildFormSkillsWithExtraActionLocked 是 P2-2 的实际实现，额外行动只影响 CD 守卫。
func buildFormSkillsWithExtraActionLocked(actor *CombatFighter, castSkill *CombatSkill, extraAction bool) (map[int32]*CombatSkill, int) {
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil || actor == nil || len(actor.Skills) == 0 {
		return nil, 0
	}
	slots := make([]int32, 0, len(actor.Skills))
	for slot := range actor.Skills {
		slots = append(slots, slot)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })

	next := make(map[int32]*CombatSkill, len(actor.Skills))
	carried := 0
	for _, slot := range slots {
		cur := actor.Skills[slot]
		if cur == nil {
			continue
		}
		if len(cur.EvolSkillIDs) == 0 {
			if cur.IsPassive {
				next[slot] = cur
				carried++
			}
			continue
		}
		for _, evolID := range cur.EvolSkillIDs {
			// B25 / t15/P2-2：15006696 这类 evolSkill=[self] 是配表声明「变身后保持不变的技能」。
			// - 若本次施放技能是另一个变身技（如 15006692），必须保留该自指技能原实例（不重算 CurrentCD、不丢弃被动载荷）；
			// - 若本次施放技能就是该自指技能本身（castSkill == cur，TestMorphSelfReferenceNoop），短路不改写技能表。
			if evolID == cur.OverviewID {
				if castSkill == nil || (cur != castSkill && cur.OverviewID != castSkill.OverviewID) {
					if prev, dup := next[slot]; !dup || prev == nil {
						next[slot] = cur
						if cur.IsPassive {
							carried++
						}
					}
				}
				log.Printf("[COMBAT] 变身自指形态处理 castSkill=%d fromOv=%d evolID=%d extra=%v slot=%d cd=%d",
					castSkillID(castSkill), cur.OverviewID, evolID, extraAction, slot, cur.CurrentCD)
				continue
			}
			form := formSkillFromEvol(cfgMgr, cur, castSkill, evolID, extraAction)
			if form == nil {
				log.Printf("[COMBAT] 变身形态解析失败 evolID=%d fromOv=%d lv=%d：跳过该形态",
					evolID, cur.OverviewID, cur.SkillLevel)
				continue
			}
			// 末端/占位行 level1={} 时 ResolveSkill 的 SumID==0；客户端
			// SetRoundSkillData 用 skillsumid 查表，绝不能伪造 0 或猜测一个 sum。
			// 但 IsPassive=true 的进化后被动形态（如 15902006/15902008）允许 level1={} 且无须作为主动技能下发，必须保留。
			if form.SumID <= 0 && !form.IsPassive {
				log.Printf("[COMBAT] 变身末端行无合法 skillsumid：拒绝生成形态技能 castSkill=%d fromOv=%d evolID=%d sum=%d extra=%v",
					castSkillID(castSkill), cur.OverviewID, evolID, form.SumID, extraAction)
				continue
			}
			pos := form.SkillPos
			if pos <= 0 {
				pos = slot
			}
			if prev, dup := next[pos]; dup && prev != nil && prev.OverviewID != form.OverviewID {
				// 配表实测 0 例（18 个 owner 的 evol 并集无同槽冲突）；真出现时保留先到者，
				// 绝不静默覆盖，便于实机验收时定位配表问题。
				log.Printf("[COMBAT] 变身形态槽位冲突 pos=%d keep=%d drop=%d（fromOv=%d）",
					pos, prev.OverviewID, form.OverviewID, cur.OverviewID)
				continue
			}
			form.Index = pos
			next[pos] = form
		}
	}
	return next, carried
}

// castSkillID 只取日志所需 ID，nil castSkill 返回 0，避免形态构建依赖施法技实例。
func castSkillID(sk *CombatSkill) int32 {
	if sk == nil {
		return 0
	}
	return sk.OverviewID
}

// formSkillFromEvol 生成单个形态技能：等级按形态自己的 inheritLv、冷却按 inheritCD。
func formSkillFromEvol(cfgMgr *config.ConfigManager, cur, castSkill *CombatSkill, evolID int32, extraAction bool) *CombatSkill {
	base := cfgMgr.ResolveSkill(evolID, 1)
	if base == nil {
		return nil
	}
	lv := int32(1)
	if base.InheritLv == 1 && cur.SkillLevel > 0 {
		lv = cur.SkillLevel
	}
	rs := base
	if lv != 1 {
		if re := cfgMgr.ResolveSkill(evolID, lv); re != nil {
			rs = re
		}
	}
	form := skillFromResolved(rs)
	if form == nil {
		return nil
	}
	if form.EvolInheritCD == 1 {
		cd := cur.CurrentCD
		// t15/P2-2：额外行动绝不消费常规回合 CD；只有普通施法才把
		// 即将由 engine_skill.go 写给旧技能的 Cooldown+1 预落到继承槽。
		if !extraAction && castSkill != nil && castSkill == cur && cur.Cooldown > 0 {
			// 引擎在本函数返回后会把旧技能写成 Cooldown（turn-lifecycle：自己回合开始 -1），
			// 旧技能已不在表内 ⇒ 变换口径下同值落到继承槽。
			cd = cur.Cooldown
		}
		form.CurrentCD = cd
	} else {
		form.CurrentCD = form.InitCD
	}
	return form
}

// formSkillsFromStParam 是 t55 的旧口径，仅作 evolSkill 缺失时的兜底。
func formSkillsFromStParam(sk *CombatSkill) map[int32]*CombatSkill {
	if sk == nil {
		return nil
	}
	return formSkillsFromIDs(sk, sk.FormSkillIDs)
}

// formSkillsFromIDs 是 stParam 形态表的唯一构建实现。生产路径由
// morphFrozenFormIDsLocked 传入**本场已冻结 cast program** 的目标列表，作者表或
// 技能实例事后修改不会改变本场目标；槽位/等级/冷却口径与原 t55 一致，缺行
// fail-closed，绝不伪造 SumID 0 的形态。
func formSkillsFromIDs(sk *CombatSkill, ids []int32) map[int32]*CombatSkill {
	if sk == nil || len(ids) == 0 {
		return nil
	}
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil {
		return nil
	}
	out := make(map[int32]*CombatSkill, len(ids))
	for i, ovID := range ids {
		form := formSkillFromIDs(cfgMgr, sk, sk, ovID, false)
		// t15/P2-2：stParam 形态同样不得把 level1={} 的非被动末端行伪装成合法 stage；
		// 被动形态（如 15902006/15902008）允许无 level1 展示行而必须保留在技能表。
		if form == nil || (form.SumID <= 0 && !form.IsPassive) {
			log.Printf("[COMBAT] stParam 形态无合法 skillsumid：拒绝生成形态技能 castSkill=%d ovID=%d sum=%d",
				sk.OverviewID, ovID, formSumID(form))
			continue
		}
		addSkill(out, form, int32(i+1))
	}
	return out
}

// formSkillFromIDs 生成单个 stParam 形态技能，继承口径与 formSkillFromEvol 完全一致：
// 形态 inheritLv==1 ⇒ 沿用原技能等级（否则 1）；inheritCD==1 ⇒ 沿用原技能当前冷却，
// 且常规施放才把即将写给旧技能的 Cooldown+1 预落到继承槽（额外行动不消费常规回合）。
func formSkillFromIDs(cfgMgr *config.ConfigManager, cur, castSkill *CombatSkill, ovID int32, extraAction bool) *CombatSkill {
	if cfgMgr == nil || cur == nil || ovID <= 0 {
		return nil
	}
	base := cfgMgr.ResolveSkill(ovID, 1)
	if base == nil {
		// t10：stParam 里 4 行把 **Skillsum id** 当 overview id 写（天刃修罗两行
		// 11904602/4/5/6、铁笼两行 15200403…）。sum→overview 由 SkilloverviewData.levelN
		// 唯一映射，按属主反查后再解析；无属主保持 fail-closed，不猜。
		owner, ok := cfgMgr.OverviewIDForSkillSum(ovID)
		if !ok {
			return nil
		}
		base = cfgMgr.ResolveSkill(owner, 1)
		if base == nil {
			return nil
		}
		log.Printf("[COMBAT] stParam 形态按 Skillsum 属主反查 castSkill=%d sumID=%d -> ovID=%d",
			castSkillID(castSkill), ovID, owner)
	}
	lv := int32(1)
	if base.InheritLv == 1 && cur.SkillLevel > 0 {
		lv = cur.SkillLevel
	}
	rs := base
	if lv != 1 {
		if re := cfgMgr.ResolveSkill(base.OverviewID, lv); re != nil {
			rs = re
		}
	}
	form := skillFromResolved(rs)
	if form == nil {
		return nil
	}
	if form.EvolInheritCD == 1 {
		cd := cur.CurrentCD
		if !extraAction && castSkill != nil && castSkill == cur && cur.Cooldown > 0 {
			cd = cur.Cooldown
		}
		form.CurrentCD = cd
	} else {
		form.CurrentCD = form.InitCD
	}
	return form
}

// hasActiveFormSkill 判断形态表是否已含主动技能（只有被动不算已成形）。
func hasActiveFormSkill(next map[int32]*CombatSkill) bool {
	for _, s := range next {
		if s != nil && !s.IsPassive {
			return true
		}
	}
	return false
}

// morphFrozenFormIDsLocked 取本次施放技能在**本场已冻结 cast program** 里的形态目标列表。
// 只读 frozen program（Source 指针 + overview/level 匹配），不查可变作者表、不重解析原文；
// 无 live runtime（旧直调/测试）时返回 nil，由调用方退回 stParam 兜底。
func (e *CombatEngine) morphFrozenFormIDsLocked(actor *CombatFighter, sk *CombatSkill) []int32 {
	rt := e.skillFWLive
	if rt == nil || rt.Definitions == nil || actor == nil || sk == nil || sk.OverviewID <= 0 || sk.SkillLevel <= 0 {
		return nil
	}
	// cast 执行面的 sk 可能是冻结 program 的克隆，不保证与 actor.Skills[slot] 同一指针；
	// 因此按 exact key（overview+level）定位持有槽，再要求该槽 program.Source 正是持有的原实例。
	for _, slot := range skillFWLiveFighterSlots(actor) {
		held := actor.Skills[slot]
		if held == nil || held.OverviewID != sk.OverviewID || held.SkillLevel != sk.SkillLevel {
			continue
		}
		program, ok := rt.programs[skillFWLiveProgramKey{actor.skillFWActor, slot}]
		if !ok || program.Source != held || program.Skill.OverviewID != sk.OverviewID || program.Skill.SkillLevel != sk.SkillLevel {
			continue
		}
		if len(program.Skill.FormSkillIDs) > 0 {
			return program.Skill.FormSkillIDs
		}
	}
	return nil
}

// formSumID 只取日志所需 SumID，nil form 返回 0。
func formSumID(sk *CombatSkill) int32 {
	if sk == nil {
		return 0
	}
	return sk.SumID
}

// skillSlotsOf 仅用于日志：按槽位升序返回 overview id。
func skillSlotsOf(skills map[int32]*CombatSkill) []int32 {
	slots := make([]int32, 0, len(skills))
	for slot := range skills {
		slots = append(slots, slot)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	out := make([]int32, 0, len(slots))
	for _, slot := range slots {
		if sk := skills[slot]; sk != nil {
			out = append(out, sk.OverviewID)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// skillType 6：召唤
// ---------------------------------------------------------------------------

// summonLocked 按 stParam 直译生成召唤单位，**归属施法者阵营**（这是本项验收的核心：
// 敌方 boss 的召唤物必须进 e.Enemies，我方召唤必须进 e.Players）。
//
// 实例化优先级：ArmorgirlData（有等级/星级/技能体系的战姬形态召唤物）→ EnemyData。
// 实测（t10 全量重扫 server/data/config，工具见
// docs/analysis/skill_numeric_restoration_20261111/tools/scan_special_types.py）：
// 29 行 / 82 条 stParam 规格 / 55 个唯一 SummonID —— 45 个命中 EnemyData、
// 0 个命中 ArmorgirlData、10 个三表皆无（客户端更新版漂移，清单见 special_types_t10_test.go
// 的 t10KnownMissingSummonIDs）→ 缺行时打 ERROR 日志并跳过该条，绝不生成空壳单位
// （空 showid 会让客户端 MapRoleControl 索引 nil 崩掉，见 InitWave 的同款注释）。
// 早先注释写的「8 个」是抽样漏数，实际 10 个：20415033/20415034/20423033/20423034/
// 20431033/20431034/20439033/20439034/20447033/20447034。
//
// Replace 语义：1 = 覆盖该落位已有单位；0 = 只填空位，落位已被占用则跳过。
func (e *CombatEngine) summonLocked(caster *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) bool {
	specs := sk.SummonSpecs
	if len(specs) == 0 {
		log.Printf("[COMBAT] 召唤技能缺少 stParam skillOv=%d caster=%s pos=%d：按无效果处理",
			sk.OverviewID, caster.Side, caster.Position)
		return true
	}
	sideMap := e.Enemies
	if caster.Side == e.playerSide {
		sideMap = e.Players
	}
	// t182 G6：本次真正建成的召唤单位（配表缺行/落位被占跳过的不入列）。
	var createdByT182 []*CombatFighter
	for _, sp := range specs {
		pos := sp.PosIndex
		if pos <= 0 {
			pos = 1
		}
		if cur, occupied := sideMap[pos]; occupied && cur != nil && !cur.IsDead && sp.Replace == 0 {
			log.Printf("[COMBAT] 召唤落位已被占用且 Replace=0，跳过 side=%s pos=%d summon=%d",
				caster.Side, pos, sp.SummonID)
			continue
		}
		unit := e.buildSummonFighter(caster, sp.SummonID, pos)
		if unit == nil {
			log.Printf("[COMBAT] ERROR: 召唤单位配表缺行 summonId=%d（skillOv=%d side=%s pos=%d）："+
				"该召唤物不下发。请检查 EnemyData/ArmorgirlData 分片", sp.SummonID, sk.OverviewID, caster.Side, pos)
			continue
		}
		if sk != nil && sk.OverviewID == rosePrincessS2P2 {
			unit.SuppressPuppeteerRoundEndBuff = true
		}
		sideMap[pos] = unit
		// B8：召唤物必须进本次 6018 的 alivelist —— 客户端只有
		// ReviveSummonListener → DelayDisplayPatch → MapRoleControl.ChangeRole
		// 这一条路会「新建」场上角色（CombatMainController.lua:751-755/:1017-1063），
		// 6014 只覆盖开战时的初始单位。不登记 = 召唤物在表现层不存在。
		e.noteSpawnedLocked(unit)
		createdByT182 = append(createdByT182, unit)
		log.Printf("[COMBAT] 召唤 battleId=%d side=%s pos=%d summonId=%d name=%s hp=%d replace=%d",
			e.BattleID, caster.Side, pos, sp.SummonID, unit.Name, unit.MaxHP, sp.Replace)
	}
	for _, u := range createdByT182 {
		if !e.passivesDisabled {
			e.attachPassivesForLocked(u)
			e.initCritPassivesLocked(u)
			t103SyncHPForMaxHP(u)
			t114ApplyCounterPassiveLocked(u)
		}
		// 6018 Alivelist 的 CombatUnitDataBag 读取 SkillListPb（CombatActorBase:Init -> InitSkill），
		// 必须与开战/复活同源构建，否则召唤物无 skilllist 且无自身被动状态。
		u.SkillListPb = BuildSkillListPb(u, e.Players, e.Enemies)
	}
	if e.skillFWLive != nil {
		e.skillFWLive.AdmitFormationLocked()
	}
	// t182 G6：原文「并增加傀儡行动条100%」——召唤成功后再推进（新单位初始条=pos*0.1）。
	e.t182G6SummonGaugeLocked(sk, createdByT182)
	// 召唤物不是伤害目标：res.TargetHits 保持空；新单位由下一包 6016/6018 的
	// alivelist 自然带上（服务端不改 reinlist，属批次D）。
	return true
}

// buildSummonFighter 依据配表实例化一个召唤单位（nil = 两张表都缺行 / 敌方 ShowEnemy 为 0）。
//
// 装配口径（t10）：召唤物必须与开战时的正规装配**逐字段同源**，否则召唤出来的是
// 「少一半属性」的单位，而且差异是静默的（客户端照常显示血条与伤害）。
//
//	玩家侧：engine.go:193-217  → Element=ag.Element、Proceeding=pos*0.1、
//	                             暴击缺省 120/1500、不写 Acc/Res
//	敌方侧：engine.go:412-439  → Element=en.Element、Acc=en.BaseAcc、Res=en.BaseRes、
//	                             Proceeding=pos*0.05、暴击缺省 500/1500
//
// 与 engine.go 的两处差异都是**结构差异**，不是取值差异：
//   - GUID 用配表 id（开战装配用站位 pos）：身份键是 actorKey(Side#Position)
//     （engine_push.go:223-225），GUID 只用于展示/日志，用配表 id 便于反查缺行。
//   - IsBoss 传 bossMarkKnown=false：召唤物不受本波 EnemywaveData.bossMark 管辖，
//     走 isBossForWave 的兜底支（isElite==2），与「无波次配置时的历史兜底」同口径
//     （engine.go:450-455）。
//
// 等级缺省 60 与开战装配同名缺省一致（engine.go:145 试用队 / :355 敌方），
// 不是另造的固定值：ArmorgirlData 没有逐单位等级列，EnemyData.level 缺失时才回退。
func (e *CombatEngine) buildSummonFighter(caster *CombatFighter, summonID, pos int32) *CombatFighter {
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil || caster == nil {
		return nil
	}
	// #6：作战机兵/召唤物与敌方单位不产生义肢排异反应（初始 Weary=-1，序章 wearyFrozen 保持 0）。
	weary := int32(-1)
	if e.wearyFrozen {
		weary = 0
	}
	if ag, ok := cfgMgr.GetArmorGirl(summonID); ok && ag != nil {
		// 实测 55 个召唤 id 中 0 个命中 ArmorgirlData（全部来自敌方侧），
		// 本分支是配表扩展位，保持与玩家装配同源以免日后接错。
		critPermille := ag.BaseCrit
		if critPermille <= 0 {
			critPermille = 120
		}
		critMul := ag.BaseCritMul
		if critMul <= 0 {
			critMul = 1500
		}
		return &CombatFighter{
			ID:                    summonID,
			skillsFromPlayerSquad: true,
			ShowID:                ag.ShowAG,
			Element:               ag.Element,
			GUID:                  summonID,
			Side:                  caster.Side,
			Position:              pos,
			Name:                  ag.Note,
			Level:                 60, // 与 engine.go:145 的缺省一致：ArmorgirlData 无逐单位等级列
			HP:                    ag.BaseHP,
			MaxHP:                 ag.BaseHP,
			Atk:                   ag.BaseAtk,
			Def:                   ag.BaseDef,
			Speed:                 ag.Speed,
			Crit:                  critPermille * 10, // ArmorgirlData.baseCrit 为千分比，引擎内部统一万分比
			CritMul:               critMul,
			BaseCP:                ag.BaseCP,
			CP:                    ag.BaseCP,
			Proceeding:            float32(pos) * 0.1,
			IsDead:                false,
			Remould:               0,
			Weary:                 weary,
			Skills:                BuildAGSkills(summonID, nil),
		}
	}
	if en, ok := cfgMgr.GetEnemy(summonID); ok && en != nil {
		if en.ShowEnemy == 0 {
			return nil
		}
		level := en.Level
		if level <= 0 {
			level = 60
		}
		critPermille := en.BaseCrit
		if critPermille <= 0 {
			critPermille = 500
		}
		critMul := en.BaseCritMul
		if critMul <= 0 {
			critMul = 1500
		}
		return &CombatFighter{
			ID:           summonID,
			ShowID:       en.ShowEnemy,
			Element:      en.Element,
			ChangeTarget: en.ChangeTarget,
			Life:         1,
			InnateResist: en.ResistMask(),
			GUID:         summonID,
			Side:         caster.Side,
			Position:     pos,
			Name:         en.Note,
			Level:        level,
			HP:           en.BaseHP,
			MaxHP:        en.BaseHP,
			Atk:          en.BaseAtk,
			Def:          en.BaseDef,
			Speed:        en.Speed,
			Crit:         critPermille * 10, // EnemyData.baseCrit 为千分比，引擎内部统一万分比
			CritMul:      critMul,
			Acc:          en.BaseAcc,
			Res:          en.BaseRes,
			Proceeding:   float32(pos) * 0.05,
			IsDead:       false,
			IsBoss:       isBossForWave(0, false, pos, en.IsElite),
			Remould:      0,
			Weary:        weary,
			Skills:       BuildEnemySkills(summonID),
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// skillType 4：boss 追击（随机 N 目标 + 比例回血）
// ---------------------------------------------------------------------------

// bossChaseLocked 直译 stParam={"Random":N,"ReviveHP":ratio}。
//
// 语义裁定（t55 合同）：随机 N 个目标造成一次伤害 + 施法者按 MaxHP*ReviveHP 回血，
// **伤害不致死**（HP 保底 1）。「不致死」是硬口径：追击是演出型压制技，
// 早期实现直接套用伤害循环会把玩家一击打死，与配表 note「追击」语义不符。
//
// 随机源：确定性 PRNG（seed = battleId*1000003 + round*7919 + actorPos），
// 同一场同一回合结果可复现，便于守护测试与问题复盘。
func (e *CombatEngine) bossChaseLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) bool {
	n := sk.ChaseRandom
	if n <= 0 {
		return true
	}
	pool := TargetPoolForBoxType(sk.BoxType, actor.Side, e.Players, e.Enemies)
	targets := e.randomTargetsLocked(pool, n, actor.Position)
	atk := actor.EffectiveAtk()
	rate := sk.TotalRate
	if rate <= 0 {
		rate = 1.0
	}
	for _, t := range targets {
		out := e.singleHitDamageWithKindLocked(actor, t, atk, rate, sk, e.oathAttackKindLocked(false))
		dmg, dmgType := out.Dmg, out.DmgType
		// t54：Boss 追击也是「受到攻击」，先应用 15007482 的单次伤害上限，
		// 再做下面的「追击不致死」钳制（两条限幅互不替代：上限管幅度、不致死管结局）。
		if capped, applied := e.t54CapIncomingHitLocked(t, dmg); applied {
			dmg = capped
		}
		// t10：无敌（5001）或限次无敌（5051）目标不受追击伤害。
		// t71：设备型支援免伤立场同判（追击也是伤害，原文无类型排除）。
		_, inv := e.buffStateInfluenceLocked(t, IsInvincibleInfluence)
		if !inv && (e.supportDamageImmuneLocked(t) || e.consumeLimitedInvincibleLocked(t)) {
			inv = true
		}
		if inv {
			dmg = 0
		}
		shieldAbsorb, hpDmg := e.absorbShieldLocked(t, dmg, "boss_chase")
		// 不致死：最多打到 1 点血。
		if hpDmg > 0 && t.HP-hpDmg <= 0 {
			hpDmg = t.HP - 1
			if hpDmg < 0 {
				hpDmg = 0
			}
		}
		reportedDmg := shieldAbsorb + hpDmg
		if !inv && reportedDmg < 1 && shieldAbsorb == 0 && t.HP <= 1 {
			reportedDmg = 1
		}
		hpBeforeSpecial := t.HP
		t.HP = settleDamage(t.HP, hpDmg).After
		if t.HP <= 0 {
			// 追击本身不致死（钳 1），但若目标已带不屈/急救，死亡语义归
			// resolveFatalOutcomeLocked 口径：HP=1 或 30% 复活，均视为存活。
			t.HP = 1
		}
		// t225：Boss 追击/特殊技伤害单独成行（组成 = atk × rate × 暴击 × 减免）。
		damageTrace{
			Engine: e, Source: "special", Actor: actor, Target: t, DmgType: dmgType,
			BaseAtk: int64(atk), SkillMul: rate, Raw: reportedDmg, ShieldAbsorb: shieldAbsorb,
			HpBefore: hpBeforeSpecial, HpAfter: t.HP,
		}.emit()
		res.TargetHits = append(res.TargetHits, TargetHit{
			PosIndex:    t.Position,
			DmgType:     dmgType,
			DamageValue: reportedDmg,
			FinalHp:     t.HP,
			FinalShield: t.Shield,
			SegCount:    1,
			SegValues:   []int32{reportedDmg},
			MainTarget:  true,
			Side:        t.Side,
			IsDead:      false,
		})
	}
	if heal := e.selfHealLocked(actor, sk.ReviveHP); heal > 0 {
		res.TargetHits = append(res.TargetHits, e.healHit(actor, heal))
	}
	log.Printf("[COMBAT] boss追击 battleId=%d side=%s pos=%d random=%d 命中 %d 目标 reviveHP=%.3f",
		e.BattleID, actor.Side, actor.Position, n, len(targets), sk.ReviveHP)
	return true
}

// randomTargetsLocked 从存活池里按键随机挑 n 个（不足则全给）。
func (e *CombatEngine) randomTargetsLocked(pool map[int32]*CombatFighter, n int32, actorPos int32) []*CombatFighter {
	if n <= 0 {
		return nil
	}
	positions := SortedAlivePositions(pool)
	if len(positions) == 0 {
		return nil
	}
	rt := e.SkillFWLiveLocked()
	var local [12]SkillFWActorRef
	targets := skillFWTargetPool{local[:0], make(map[SkillFWActorRef]*CombatFighter, len(positions))}
	for _, pos := range positions {
		f := pool[pos]
		targets.add(rt.ActorLocked(f), f)
	}
	// Keep the per-wave/round identity even when selecting the entire pool.
	refs := targets.drawLocked(rt, n, "legacy:random-targets:actor-pos:"+itoa32(actorPos), "legacy:random-targets", 0)
	return targets.fighters(refs)
}

// singleHitOutcome 单段伤害结果：把伤害值与 DmgType（1=普通, 3=暴击）绑定在结构体中，
// 在编译期杜绝 `dmg, _` 丢弃暴击展示类型。
type singleHitOutcome struct {
	Dmg     int32
	DmgType int32
}

// singleHitDamageLocked 单段伤害（与 executeSkill 的段公式同源：atk*rate*暴击*减免）。
func (e *CombatEngine) singleHitDamageLocked(actor, target *CombatFighter, atk int32, rate float64) singleHitOutcome {
	return e.singleHitDamageWithKindLocked(actor, target, atk, rate, nil, e.oathAttackKindLocked(false))
}

func (e *CombatEngine) singleHitDamageWithKindLocked(actor, target *CombatFighter, atk int32, rate float64, sk *CombatSkill, kind oathAttackKind) singleHitOutcome {
	crit := false
	// t7 + 单段暴击规则对齐：禁暴击门控（actor.CritForbidden）、被暴击率（EffectiveCritTaken，宕机+100%）、
	// 属性克制 +15% 暴击率（elemRel==1）均与主链路保持同源万分比口径。
	if actor != nil && target != nil && !actor.CritForbidden {
		eCrit := effectiveHitCritBasisPoints(actor, target, elementRelationFor(actor, target))
		if eCrit > 0 {
			if hook := t39CritRoll; hook != nil {
				crit = hook(eCrit)
			} else if e.rollCriticalLocked(target, eCrit, "single-hit:critical") {
				crit = true
			}
		}
	}
	return e.singleHitDamageWithCritAndKindLocked(actor, target, atk, rate, crit, sk, kind)
}

// singleHitDamageWithCritLocked 是 singleHitDamageLocked 的「暴击已判定」变体（t50）。
//
// 抽出来的唯一理由：t50 的追击链（15900301/15900322）必须**自己**决定这一次追击
// 是否暴击（要用 t39CritRoll 注入 + 原文「每次追击降低自身暴击几率N%」的递减），
// 同时又必须复用同一份减免/易伤/穿透乘区，不能复制第二份公式。
// singleHitDamageLocked 的行为与随机序列消费完全不变（仍是「一次命中一次 rollCrit」）。
func (e *CombatEngine) singleHitDamageWithCritLocked(actor, target *CombatFighter, atk int32, rate float64, crit bool) singleHitOutcome {
	return e.singleHitDamageWithCritAndKindLocked(actor, target, atk, rate, crit, nil, e.oathAttackKindLocked(false))
}

func (e *CombatEngine) singleHitDamageWithCritAndKindLocked(actor, target *CombatFighter, atk int32, rate float64, crit bool, sk *CombatSkill, kind oathAttackKind) singleHitOutcome {
	baseDef := target.EffectiveDef()
	eDef := t61PiercedDef(actor, nil, baseDef)
	if e.rogueMod != nil {
		e.rogueConsume40304PreHitLocked(actor, target)
		eDef = e.rogue40304PiercedDefLocked(actor, target, eDef)
	}
	mitigation := DefenseMitigation(float64(eDef))
	if eDef < baseDef {
		mitigation *= e.arenaFieldRulePiercedAtkMulLocked()
	}
	// t10：标记（5104）同主循环：受到伤害增加15%。
	if _, marked := e.buffStateInfluenceLocked(target, IsMarkInfluence); marked {
		mitigation *= 1.15
	}
	// Phase1B P1-8：单段伤害通道补属性克制增伤（×1.10），与主链路同源且不消耗额外 RNG。
	if actor != nil && target != nil && e.resolveHitElementRelationLocked(&skillFWLiveCastContext{}, actor, target, sk) == 1 {
		mitigation *= elementAdvantageMultiplier()
	}
	mitigation *= t61PeelMultiplier(actor, target)
	guardMul := e.t67GuardDamageMultiplier(target)
	mitigation *= guardMul
	// t114 G3：过载充能档位减伤（与主循环同口径；反击/追击/协战单段伤害同为「受到攻击」）。
	mitigation *= t114OverchargeDRMul(target)
	mitigation *= oathDefenseDamageMultiplier(actor, target, false)
	mitigation *= t261HiddenDamageMultiplier(target, sk, 0)
	oathIsGroup := sk != nil && (sk.TargetAmount == -1 || sk.TargetAmount > 1)
	oathIsSingle := !oathIsGroup && (sk != nil || kind == oathAttackCounter || kind == oathAttackAssist)
	mitigation *= oathOffenseDamageMultiplier(actor, target, sk, oathIsSingle, oathIsGroup, kind)
	fieldAmount := int32(-1)
	if oathIsSingle {
		fieldAmount = 1
	}
	mitigation *= e.arenaFieldRuleDamageAmpWithCounterLocked(actor, target, sk, fieldAmount, kind == oathAttackCounter || e.executingCounter)
	critMul := 1.0
	dmgType := DmgTypeOrdinary
	if actor != nil && actor.CritForbidden {
		crit = false
	}
	if crit {
		critMul = BaseCritMultiplier(actor, target)
		dmgType = DmgTypeCrit
		// t50 组 5：被暴击时受到的伤害减少（15006502 持有者在场，见 trigger_crit_t50.go）。
		critDRMul := e.t50CritReceivedDamageMultiplierLocked(target)
		mitigation *= t67CritDamageAdjustment(target, guardMul, critDRMul)
	}
	isCounter := kind == oathAttackCounter || e.executingCounter
	isAssist := kind == oathAttackAssist || e.executingAssist
	isExtra := isCounter || isAssist || kind == oathAttackFollowup
	var rogueFlatBonus int32
	if e.rogueMod != nil {
		rMul, rFlat := e.rogueDamageAmpWithModeLocked(actor, target, sk, isExtra, isCounter, isAssist, dmgType)
		mitigation *= rMul
		rogueFlatBonus = rFlat
	}
	if rate <= 0 {
		rate = 1.0
	}
	dmg := FinalizeMitigatedDamage(float64(atk)*rate*critMul*mitigation, RoundTrunc, true)
	if rogueFlatBonus > 0 {
		dmg = addHitBonus(dmg, rogueFlatBonus)
	}
	if e.rogueMod != nil {
		if rdr := e.rogueIncomingDRLocked(target, actor); rdr > 0 {
			dmg = max(int32(float64(dmg)*(1.0-rdr)), 1)
		}
		if isExtra {
			e.rogueOnSingleHitExtraLocked(actor, target, sk, dmg, isCounter, isAssist, dmgType == DmgTypeCrit, e.currentCastResultLocked())
		}
	}
	return singleHitOutcome{Dmg: dmg, DmgType: dmgType}
}

// ---------------------------------------------------------------------------
// skillType 5：比例回血
// ---------------------------------------------------------------------------

// healRatioLocked 按 stParam 的字符串比例回血（"0.3" = 30% MaxHP）。
// 目标池与目标选择沿用 t43 的 TargetPoolForBoxType/SelectSkillTargets（唯一实现），
// dmgtype=5（客户端绿字治疗），治疗天然不致死。
func (e *CombatEngine) healRatioLocked(actor *CombatFighter, sk *CombatSkill, targetPos int32, res *SkillExecutionResult) bool {
	ratio := sk.HealRatio
	if !sk.HasHealRatio || ratio <= 0 {
		log.Printf("[COMBAT] 比例回血技能缺少 stParam skillOv=%d：按无效果处理", sk.OverviewID)
		return true
	}
	pool := TargetPoolForBoxType(sk.BoxType, actor.Side, e.Players, e.Enemies)
	targets := SelectSkillTargets(pool, sk.TargetAmount, sk.TargetOnly, targetPos)
	for _, t := range targets {
		maxHP := t.EffectiveMaxHP()
		if maxHP <= 0 {
			maxHP = t.MaxHP
		}
		heal := int32(float64(maxHP) * ratio)
		if heal < 1 {
			heal = 1
		}
		heal = applyHealDoneModifiers(actor, heal)
		// t10：禁疗（5106「无法恢复生命值」）与受疗修正统一走 applyFighterHealLocked；
		// 禁疗时 hit 照发 0，非禁疗时 TargetHit 保持经受疗修正后的数值口径。
		adjustedHeal := int32(0)
		actual, banned := e.applyFighterHealLocked(actor, t, sk, heal, "heal")
		if actual > 0 {
			e.ensureDamageTelLocked().RecordHeal(actor, t, int64(actual))
		}
		if !banned {
			adjustedHeal = e.applyHealReceivedModifiersLocked(t, heal)
			if actual == 0 {
				damageTrace{
					Engine: e, Source: "heal", Actor: actor, Target: t, Skill: sk, DmgType: 5,
					Heal: true, HpBefore: t.HP, HpAfter: t.HP,
				}.emit()
			}
		} else {
			damageTrace{
				Engine: e, Source: "heal", Actor: actor, Target: t, Skill: sk, DmgType: 5,
				Heal: true, HpBefore: t.HP, HpAfter: t.HP,
			}.emit()
		}
		// Phase1C P1-15：TargetHit 写入经治疗接收修正后的数值，与血条变化一致。
		res.TargetHits = append(res.TargetHits, e.healHit(t, adjustedHeal))
	}
	log.Printf("[COMBAT] 比例回血 battleId=%d side=%s pos=%d ratio=%.3f 治疗 %d 目标",
		e.BattleID, actor.Side, actor.Position, ratio, len(targets))
	return true
}

// selfHealLocked 施法者按 MaxHP*ratio 回血，返回实际治疗量（0 = 没回）。
func (e *CombatEngine) selfHealLocked(actor *CombatFighter, ratio float64) int32 {
	if actor == nil || ratio <= 0 || actor.IsDead {
		return 0
	}
	heal := int32(float64(actor.MaxHP) * ratio)
	if heal < 1 {
		heal = 1
	}
	heal = applyHealDoneModifiers(actor, heal)
	actual, _ := e.applyFighterHealLocked(actor, actor, nil, heal, "heal")
	if actual > 0 {
		e.ensureDamageTelLocked().RecordHeal(actor, actor, int64(actual))
	}
	return actual
}

// healHit 构造一条 dmgtype=5 的治疗 TargetHit（t43 口径）。
func (e *CombatEngine) healHit(t *CombatFighter, heal int32) TargetHit {
	return TargetHit{
		PosIndex:    t.Position,
		DmgType:     5,
		DamageValue: heal,
		FinalHp:     t.HP,
		FinalShield: t.Shield,
		SegCount:    1,
		SegValues:   []int32{heal},
		// 治疗条目（DmgType=5）不是伤害主目标：mainTarget 只表达「镜头/命中中心」的
		// 伤害目标。旧实现固定 true，会让追加舞台的镜头中心落到被治疗的己方身上，
		// 还会在 reconcile 剔除死目标后被治疗条目顶成主目标（SP 蕾拉 S2 追击表现）。
		MainTarget: false,
		Side:       t.Side,
		IsDead:     false,
	}
}

// t286MorphSelfHeal：变形技能的自身结算治疗。必须在原文里真有「为自身恢复」句才生效——
// 形态技能 15017693 原文只有「对全体敌方目标造成伤害，使己方死亡目标 复活」，
// 不得把变形前的 70% 最大生命值算到它头上（K2）。仍复用 HealAmountForSkill 单一通道。
func t286MorphSelfHeal(actor *CombatFighter, sk *CombatSkill) (int32, bool) {
	if actor == nil || sk == nil || !t286SelfHealClause(sk.OverviewID, sk.SkillLevel) {
		return 0, false
	}
	return HealAmountForSkill(actor, actor, sk)
}

func t286SelfHealClause(overviewID, level int32) bool {
	for _, t := range t144ExactTexts(overviewID, level) {
		if strings.Contains(t125Strip(t), "为自身恢复") {
			return true
		}
	}
	return false
}

func t286SelfDispelClause(overviewID, level int32) bool {
	for _, t := range t144ExactTexts(overviewID, level) {
		clean := strings.ReplaceAll(t125Strip(t), " ", "")
		if strings.Contains(clean, "解除自身全部减益") || strings.Contains(clean, "清除自身全部减益") {
			return true
		}
	}
	return false
}
