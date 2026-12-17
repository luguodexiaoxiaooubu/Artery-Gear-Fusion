package combat

import (
	"log"

	"server/config"
	"server/pb"
	"server/skilltext"

	"google.golang.org/protobuf/proto"
)

// SkillFromResolved 导出版本的配表技能转战斗技能转换器
func SkillFromResolved(rs *config.ResolvedSkill) *CombatSkill {
	return skillFromResolved(rs)
}

// skillFromResolved 把配表解析结果转成战斗技能
func skillFromResolved(rs *config.ResolvedSkill) *CombatSkill {
	if rs == nil {
		return nil
	}
	return &CombatSkill{
		OverviewID:          rs.OverviewID,
		SkillPos:            rs.SkillPos,
		Name:                rs.Note,
		AutoOrder:           rs.AutoOrder,
		IsCharge:            rs.IsCharge,
		IsPassive:           rs.IsPassive,
		TargetAmount:        rs.TargetAmount,
		TargetOnly:          rs.TargetOnly,
		BoxType:             rs.BoxType,
		SkillLevel:          rs.SkillLevel,
		Rates:               rs.Rates,
		TotalRate:           rs.TotalRate,
		SlotBaseRate:        rs.SlotBaseRate,
		UpgradeFactor:       rs.UpgradeFactor,
		TextRateApplied:     rs.TextRateApplied,
		EnemyPrimaryApplied: rs.EnemyPrimaryApplied,
		TextRatePct:         rs.TextRatePct,
		SegSumRaw:           rs.SegSumRaw,
		Cooldown:            rs.Cooldown,
		InitCD:              rs.InitCD,
		Passives:            rs.Passives,
		CPGain:              rs.CPGain,
		Cost:                rs.Cost,
		SkillType:           rs.SkillType,
		FormSkillIDs:        rs.FormSkillIDs,
		EvolSkillIDs:        rs.EvolSkill,
		EvolInheritLv:       rs.InheritLv,
		EvolInheritCD:       rs.InheritCD,
		SummonSpecs:         rs.SummonSpecs,
		ChaseRandom:         rs.ChaseRandom,
		ReviveHP:            rs.ReviveHP,
		HealRatio:           rs.HealRatio,
		HasHealRatio:        rs.HasHealRatio,
		HealBonus:           rs.HealBonus,
		ShieldBonus:         rs.ShieldBonus,
		Heals:               rs.Heals,
		ScaleByMaxHP:        rs.ScaleByMaxHP,
		ScaleBySpeed:        rs.ScaleBySpeed,
		ScaleByDef:          rs.ScaleByDef,
		// t179：主/附目标两套原文倍率（config 层已按 G1/G7 + 原文门槛裁决，
		// 此处只搬运；Normalize 时百分数转乘区）。
		RateSplit:   rs.TextRateSplit,
		RateMain:    rs.TextRateMainPct / 100.0,
		RateOut:     rs.TextRateOutPct / 100.0,
		SumID:       rs.SumID,
		BranchID:    rs.BranchID,
		SumBranches: rs.SumBranches,
		Index:       rs.SkillPos,
		SkillID:     rs.OverviewID,
		Rate:        float32(rs.TotalRate),
		IsAOE:       rs.TargetAmount == -1,
	}
}

// SkillDamageMultiplier 返回技能的伤害总倍率 = 槽位基准倍率 × 等级增伤系数（t3）。
//
// 0 值语义：SlotBaseRate / UpgradeFactor 为 0 表示该技能未经 config.ResolveSkill 标定
// （engine 兜底技能表、单测手工构造），按 1.0 处理以保持旧口径；槽位倍率**只**在
// config.ResolveSkill 里由 skillPos 推导一次，引擎绝不二次放大（否则 S3 会变成 2.2×2.2）。
func SkillDamageMultiplier(sk *CombatSkill) float64 {
	if sk == nil {
		return 1.0
	}
	// t34/B14b：文案倍率接管时 TotalRate 就是最终倍率（文案当前等级值已含等级成长），
	// 直接返回，绝不再乘 SlotBaseRate/UpgradeFactor —— 否则 S1 普攻会被放大成 1.16×1.30。
	if sk.TextRateApplied && sk.TotalRate > 0 {
		return sk.TotalRate
	}
	// t141：敌人/BOSS 原文主伤害通道同为「TotalRate 已整体替换」，不得再乘槽位基准。
	if sk.EnemyPrimaryApplied && sk.TotalRate > 0 {
		return sk.TotalRate
	}
	// Step3：含前后置子句或同句治疗/护盾/贯穿的精确等级单一主伤害率，保留 ResolveSkill 原诊断字段不破坏已有台账测试。
	if !sk.IsPassive && !sk.RateSplit && sk.OverviewID > 0 && skilltext.TextDamageEnabled() {
		if pct, ok := skilltext.VerifiedPrimaryDamagePctFor(sk.OverviewID, sk.SkillLevel); ok && pct > 0 {
			return pct / 100.0
		}
	}
	mul := 1.0
	if sk.SlotBaseRate > 0 {
		mul *= sk.SlotBaseRate
	}
	if sk.UpgradeFactor > 0 {
		mul *= sk.UpgradeFactor
	}
	return mul
}

func addSkill(out map[int32]*CombatSkill, sk *CombatSkill, fallbackPos int32) {
	if sk == nil {
		return
	}
	pos := sk.SkillPos
	if pos <= 0 {
		pos = fallbackPos
	}
	if pos <= 0 {
		pos = int32(len(out) + 1)
	}
	sk.Index = pos
	out[pos] = sk
}

// applyInitialCooldowns 把配表 initCD 写进开局 CurrentCD（t11/B2 唯一写入点）。
//
// 证据：
//   - 配表 SkilloverviewData.initCD：1364 行里 89 行非零（值域 1..12），其中 80 行
//     initCD == lv1CD，另 9 行 initCD < lv1CD（SP蕾拉 3 技能各 RANK 为 3/3/1/1 而
//     CD 恒 6；一天刃 boss 技能2/3 为 3/6 而 lv1CD 为 4/7）⇒ initCD 是独立的
//     「开局冷却」档位，不是 lvNCD 的派生值。
//   - 客户端没有任何本地 CD 递减：InitSkill 用 skilllist.cd 作初值
//     （work/device_lua_all/CombatActorBase.lua:240），RoundStart 每回合用
//     skilllist.cd 覆盖（:432），6018/6016 的 cdlist 走 RefreshSkill（:287）。
//     因此服务端下发 0 就等于「开局全部可用」，与配表 89 行冲突。
//
// 语义（推断-强）：initCD = 开局该技能已经处于冷却中的回合数，与「刚放完一次」
// 同量纲（Cooldown+1 的起点在 TickCooldowns 后即为 Cooldown）。initCD == lv1CD
// 的 80 行样本正是「开局按刚放过一次算」。若用户在实机验收时认为应是
// 「第 initCD 回合起可用」（即 CurrentCD = initCD-1），只改这一处。
func applyInitialCooldowns(skills map[int32]*CombatSkill) {
	if len(skills) == 0 {
		return
	}
	slots := make([]int32, 0, len(skills))
	for slot := range skills {
		slots = append(slots, slot)
	}
	sortInt32s(slots)
	for _, slot := range slots {
		sk := skills[slot]
		if sk == nil || sk.IsPassive || sk.InitCD <= 0 {
			continue
		}
		if sk.InitCD > sk.CurrentCD {
			sk.CurrentCD = sk.InitCD
		}
	}
}

// BuildAGSkills 从 ArmorgirlData.skillInfo 构建战姬技能组（levels 为各技能等级）
func BuildAGSkills(agID int32, levels []int32) map[int32]*CombatSkill {
	cfgMgr := config.GetConfigManager()
	ag, ok := cfgMgr.GetArmorGirl(agID)
	if !ok || len(ag.SkillInfo) == 0 {
		return nil
	}
	out := make(map[int32]*CombatSkill, len(ag.SkillInfo))
	for i, ovID := range ag.SkillInfo {
		lv := int32(1)
		if i < len(levels) && levels[i] > 0 {
			lv = levels[i]
		}
		addSkill(out, skillFromResolved(cfgMgr.ResolveSkill(ovID, lv)), int32(i+1))
	}
	if len(out) == 0 {
		return nil
	}
	applyInitialCooldowns(out)
	return out
}

// BuildAGSkillsFromIDs 按【显式技能 overview id 列表】构建战姬技能组（t240）。
//
// 与 BuildAGSkills 的唯一差别是 id 来源：4013 觉醒会把某个槽位的技能替换成
// 觉醒版本（如 15000103 → 15000104），此后存档里 ArmorGirl.Skills[i].ID 才是
// 权威；战斗必须消费同一份 id，否则「面板显示已觉醒、战斗仍用旧技能」。
//
// levels 与 ids 按下标对齐（槽位 = i+1）；ids 为空时返回 nil，调用方回退
// BuildAGSkills（配表 skillInfo）。
func BuildAGSkillsFromIDs(ovIDs []int32, levels []int32) map[int32]*CombatSkill {
	if len(ovIDs) == 0 {
		return nil
	}
	cfgMgr := config.GetConfigManager()
	out := make(map[int32]*CombatSkill, len(ovIDs))
	for i, ovID := range ovIDs {
		if ovID <= 0 {
			continue
		}
		lv := int32(1)
		if i < len(levels) && levels[i] > 0 {
			lv = levels[i]
		}
		addSkill(out, skillFromResolved(cfgMgr.ResolveSkill(ovID, lv)), int32(i+1))
	}
	if len(out) == 0 {
		return nil
	}
	applyInitialCooldowns(out)
	return out
}

// EnemyAdmissionSkillLevel 是敌方技能等级，恒 1。
//
// 【这是原版口径，不是缺陷】（t15 取证，纠正「敌人恒 L1 是 bug」的旧说法）：
//   - 客户端设备 Lua MapPreLoadControl.lua:897-901（work/device_lua_all）对敌人
//     逐条预载时为 `SKILLLOAD(_enemyXls.admissionSkill[k], 1, _enemyXls.ShowEnemy)`，
//     等级位**写死 1**；perLoadEnemy（召唤怪）同款写死 1（:923-927）。
//   - 对照玩家侧同一文件 :1461/1473 用的是 `s.skilllv`（存档等级）。
//   - EnemyData_Xls 30 字段穷举无「技能等级」列；EnemyData.level 是单位等级（1..70，
//     进 CombatFighter.Level 用于展示/属性），与技能行等级不是同一口径。
//
// 结论：拿 EnemyData.level 当技能等级会让 Lv60 敌人直接吃 6 级技能，风险远大于收益，
// 按 t5 C4 选项 A 保持恒 1，并在此登记反证方式（若真机看到敌方技能伤害随关卡成长，
// 需新的等级来源，届时改这一个常量即可，不要在调用点散落 magic number）。
const EnemyAdmissionSkillLevel int32 = 1

// BuildEnemySkills 从 EnemyData.admissionSkill 构建敌人技能组
func BuildEnemySkills(enemyID int32) map[int32]*CombatSkill {
	cfgMgr := config.GetConfigManager()
	en, ok := cfgMgr.GetEnemy(enemyID)
	if !ok || len(en.AdmissionSkill) == 0 {
		return nil
	}
	out := make(map[int32]*CombatSkill, len(en.AdmissionSkill))
	for i, ovID := range en.AdmissionSkill {
		addSkill(out, skillFromResolved(cfgMgr.ResolveSkill(ovID, EnemyAdmissionSkillLevel)), int32(i+1))
	}
	if len(out) == 0 {
		return nil
	}
	applyInitialCooldowns(out)
	return out
}

// TargetPoolForBoxType 按 SkillsumData.boxType 定目标池（唯一实现，禁止各处双写）。
//
// boxType==1 = 打敌方（配表 5850 行），boxType 2/3/4 = 作用于己方（配表 668 行，
// 已实测 SkillsumData 无 boxType==0 的行）。"己方" 取施法者同侧，因此敌方施法者
// 的己方池是 enemies。
//
// 该函数同时被 TargetMarkList（marklist 高亮）与 ExecuteSkill（真实结算）使用，
// 两处必须同源，否则会出现「高亮一个目标、结算另一个目标」的双写漂移。
func TargetPoolForBoxType(boxType int32, actorSide UnitSide, players, enemies map[int32]*CombatFighter) map[int32]*CombatFighter {
	if boxType == 1 {
		if actorSide == SideEnemy {
			return players
		}
		return enemies
	}
	if actorSide == SideEnemy {
		return enemies
	}
	return players
}

// IsSelfOnlySkill 判断技能是否为「仅自身（Self-only）」技能（boxType == 3 && targetAmount != -1）。
// 保留怪物唯一群体行 11102909（boxType == 3 && targetAmount == -1）走原群体语义。
func IsSelfOnlySkill(sk *CombatSkill) bool {
	return sk != nil && sk.BoxType == 3 && sk.TargetAmount != -1
}

// ExcludesSelfAllySkill 判断技能是否为「除自身外己方」技能（boxType == 4 && skillType != 5 && targetAmount != -1）。
// 保留复活技能（skillType == 5，如 15012402）与群体行走原有逻辑；
// 对 15006302/15006304 保留 N15-C 的 L1..4 等级门控，避免破坏非法等级不接管契约。
func ExcludesSelfAllySkill(sk *CombatSkill) bool {
	if sk == nil || sk.BoxType != 4 || sk.SkillType == 5 || sk.TargetAmount == -1 {
		return false
	}
	if (sk.OverviewID == n15cAliceOverview || sk.OverviewID == 15006304) && !n15cAliceSkill(sk) {
		return false
	}
	return true
}

// TargetPoolForSkill 按技能与施法者上下文返回收口后的目标池：
//   - IsSelfOnlySkill：仅含施法者自身（若施法者存在且存活）；
//   - ExcludesSelfAllySkill：从同侧友方池中排除施法者自身；
//   - 其余：等价于 TargetPoolForBoxType。
func TargetPoolForSkill(sk *CombatSkill, actorSide UnitSide, actorPos int32, players, enemies map[int32]*CombatFighter) map[int32]*CombatFighter {
	if sk == nil {
		return TargetPoolForBoxType(1, actorSide, players, enemies)
	}
	pool := TargetPoolForBoxType(sk.BoxType, actorSide, players, enemies)
	if sk.BoxType == 1 || actorPos <= 0 {
		return pool
	}
	if IsSelfOnlySkill(sk) {
		if u, ok := pool[actorPos]; ok && u != nil && !u.IsDead {
			return map[int32]*CombatFighter{actorPos: u}
		}
		return pool
	}
	if ExcludesSelfAllySkill(sk) {
		kept := make(map[int32]*CombatFighter, len(pool))
		for pos, u := range pool {
			if pos == actorPos {
				continue
			}
			kept[pos] = u
		}
		return kept
	}
	return pool
}

// resolveNonSelfAllyTargets 解析「除自身外己方」技能（boxType == 4）的施放目标：
//   - 若 targetPos 为有效非自身存活友方，直接选中；
//   - 若 targetPos 指向自身或无效，从非自身存活友方池回退；
//   - 若全队仅剩施法者自身存活，返回 (nil, 0)，不伪造对自身的非自身友方效果。
func resolveNonSelfAllyTargets(pool map[int32]*CombatFighter, actor *CombatFighter, amount, targetOnly, targetPos int32) ([]*CombatFighter, int32) {
	if actor == nil || len(pool) == 0 {
		return nil, 0
	}
	filtered := make(map[int32]*CombatFighter, len(pool))
	for pos, u := range pool {
		if pos == actor.Position {
			continue
		}
		filtered[pos] = u
	}
	if len(SortedAlivePositions(filtered)) == 0 {
		return nil, 0
	}
	effPos := targetPos
	if effPos == actor.Position {
		effPos = 0
	}
	targets := SelectSkillTargets(filtered, amount, targetOnly, effPos)
	if len(targets) == 0 {
		return nil, 0
	}
	return targets, targets[0].Position
}

// SortedAlivePositions 返回池内存活单位的位置下标（升序）。
// 客户端 marklist 与服务端 targetlist 都按位置升序，保证 amount>1 的「前 N 个」
// 在两端选中同一批目标。
func SortedAlivePositions(pool map[int32]*CombatFighter) []int32 {
	if len(pool) == 0 {
		return nil
	}
	keys := make([]int32, 0, len(pool))
	return sortedAlivePositionsInto(pool, keys)
}

func sortedAlivePositionsInto(pool map[int32]*CombatFighter, buf []int32) []int32 {
	keys := buf[:0]
	for k, u := range pool {
		if u != nil && !u.IsDead {
			keys = append(keys, k)
		}
	}
	for i := 1; i < len(keys); i++ {
		v := keys[i]
		j := i
		for j > 0 && keys[j-1] > v {
			keys[j] = keys[j-1]
			j--
		}
		keys[j] = v
	}
	return keys
}

// SelectSkillTargets 在已定好的池里挑出本次结算的目标（唯一实现）。
//
// 规则（与客户端 marklist + 分摊语义对齐）：
//   - amount == -1：全体存活目标（位置升序）；
//   - amount > 1：位置升序取前 amount 个（客户端 marklist 同序，保证两端同批目标）；
//   - targetOnly == 1：只打 targetPos 指定的那一个，打空/已死才 fallback 单目标；
//   - 其余：targetPos 命中且存活则打它，否则 fallback 单目标（保留历史行为）。
func SelectSkillTargets(pool map[int32]*CombatFighter, amount, targetOnly, targetPos int32) []*CombatFighter {
	positions := SortedAlivePositions(pool)
	pick := func(pos int32) []*CombatFighter {
		if u, ok := pool[pos]; ok && u != nil && !u.IsDead {
			return []*CombatFighter{u}
		}
		return nil
	}
	switch {
	case amount == -1:
		out := make([]*CombatFighter, 0, len(positions))
		if targetPos > 0 {
			if u, ok := pool[targetPos]; ok && u != nil && !u.IsDead {
				out = append(out, u)
			}
		}
		for _, pos := range positions {
			if pos == targetPos {
				continue
			}
			out = append(out, pool[pos])
		}
		return out
	case amount > 1:
		n := int(amount)
		if n > len(positions) {
			n = len(positions)
		}
		out := make([]*CombatFighter, 0, n)
		for _, pos := range positions[:n] {
			out = append(out, pool[pos])
		}
		return out
	case targetOnly == 1:
		if ts := pick(targetPos); ts != nil {
			return ts
		}
		return ChooseTargets(pool, 1)
	default:
		if ts := pick(targetPos); ts != nil {
			return ts
		}
		return ChooseTargets(pool, 1)
	}
}

// TargetMarkList 计算技能可选目标位置（客户端 RefreshUIMark 用 marklist 高亮）
// boxType==1 打敌方，否则作用于己方；targetAmount==-1 表示全体可选。
//
// actorPos 是**施法者站位**，只用于「原文写『除自身外 N 名己方目标』的技能把施法者
// 从可选集合里去掉」（15002303/15002304）。传 0 表示调用方不知道施法者站位 ⇒ 不做排除
// （保持既有全池语义）。客户端渲染层本来就预设「施法者不可选」：
// CombatMainController.lua:324-343 的己方分支里，施法者即使不在 marklist 也只进
// whitetable（提亮），只有 marklist[k] 为真的单位才 ShowMark(true,0)。因此这里排除
// 施法者不产生新的 UI 分支，只是让服务端权威表达原文的「除自身外」。
func TargetMarkList(sk *CombatSkill, actorSide UnitSide, actorPos int32, players, enemies map[int32]*CombatFighter) []int32 {
	if sk == nil {
		return nil
	}
	pool := TargetPoolForBoxType(sk.BoxType, actorSide, players, enemies)
	if sk.BoxType == 1 {
		if !t261IsGroupAttack(sk, sk.TargetAmount) {
			pool = t261MaskHiddenPositions(pool)
		}
		return SortedAlivePositions(pool)
	}
	if actorPos <= 0 {
		return SortedAlivePositions(pool)
	}
	if IsSelfOnlySkill(sk) {
		if u, ok := pool[actorPos]; ok && u != nil && !u.IsDead {
			return []int32{actorPos}
		}
		return SortedAlivePositions(pool)
	}
	excludeSelf := ExcludesSelfAllySkill(sk) || l03ExcludesSelfFromMarklist(sk.OverviewID, sk.SkillLevel) || n15cAliceExcludesSelfMarklist(sk) || isChengQingyanS2(sk.OverviewID)
	if !excludeSelf {
		return SortedAlivePositions(pool)
	}
	positions := SortedAlivePositions(pool)
	kept := make([]int32, 0, len(positions))
	for _, pos := range positions {
		if pos == actorPos {
			continue
		}
		kept = append(kept, pos)
	}
	if len(kept) == 0 {
		if u, ok := pool[actorPos]; ok && u != nil && !u.IsDead {
			return []int32{actorPos}
		}
	}
	return kept
}

func targetMarkListInto(sk *CombatSkill, actorSide UnitSide, actorPos int32, alivePlayers, aliveEnemies []int32, players, enemies map[int32]*CombatFighter, buf []int32) []int32 {
	if sk == nil {
		return nil
	}
	var pool map[int32]*CombatFighter
	var alive []int32
	if sk.BoxType == 1 {
		if actorSide == SideEnemy {
			pool, alive = players, alivePlayers
		} else {
			pool, alive = enemies, aliveEnemies
		}
	} else {
		if actorSide == SideEnemy {
			pool, alive = enemies, aliveEnemies
		} else {
			pool, alive = players, alivePlayers
		}
	}
	if sk.BoxType == 1 {
		if len(alive) == 0 {
			return nil
		}
		if !t261IsGroupAttack(sk, sk.TargetAmount) {
			return t261MaskHiddenPositionsInto(pool, alive, buf)
		}
		return append(buf[:0], alive...)
	}
	if actorPos <= 0 {
		if len(alive) == 0 {
			return nil
		}
		return append(buf[:0], alive...)
	}
	if IsSelfOnlySkill(sk) {
		if u, ok := pool[actorPos]; ok && u != nil && !u.IsDead {
			return append(buf[:0], actorPos)
		}
		if len(alive) == 0 {
			return nil
		}
		return append(buf[:0], alive...)
	}
	excludeSelf := ExcludesSelfAllySkill(sk) || l03ExcludesSelfFromMarklist(sk.OverviewID, sk.SkillLevel) || n15cAliceExcludesSelfMarklist(sk) || isChengQingyanS2(sk.OverviewID)
	if !excludeSelf {
		if len(alive) == 0 {
			return nil
		}
		return append(buf[:0], alive...)
	}
	kept := buf[:0]
	for _, pos := range alive {
		if pos == actorPos {
			continue
		}
		kept = append(kept, pos)
	}
	if len(kept) == 0 {
		if u, ok := pool[actorPos]; ok && u != nil && !u.IsDead {
			return append(buf[:0], actorPos)
		}
	}
	return kept
}

func int32SliceEqual(a, b []int32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// effectiveSkillListSumID 计算 6014/6016 SkillInfoDataBag.Sumid 的当前态展示分支。
// P2-D2：15008301 按 HeroBatch01LydiaBasicAOE 同步单体(11008310..15)/全体(11008320..25)；
// 15008303/15008304 直选全体分支(11008330..35 / 11008340..45)，与 6018 实际攻击范围同源。
// B11：15002701（艾莉卡 S1）复用 formSelectForCast，与 6018 单体/全体形态保持同源。
func effectiveSkillListSumID(f *CombatFighter, sk *CombatSkill) int32 {
	if sk == nil {
		return 0
	}
	if sk.OverviewID == 15002701 {
		if choice, ok := formSelectForCast(f, sk); ok && choice.SumID > 0 {
			return choice.SumID
		}
	}
	if len(sk.SumBranches) > 1 {
		switch sk.OverviewID {
		case 15008301:
			wantTA := int32(1)
			if f != nil && HeroBatch01LydiaBasicAOE(f) {
				wantTA = -1
			}
			for _, br := range sk.SumBranches {
				if br.TargetAmount == wantTA && br.SumID > 0 {
					return br.SumID
				}
			}
		case 15008303, 15008304:
			for _, br := range sk.SumBranches {
				if br.TargetAmount == -1 && br.SumID > 0 {
					return br.SumID
				}
			}
		}
	}
	return sk.SumID
}

func skillListPbMatchesWithAlive(f *CombatFighter, slots []int32, alivePlayers, aliveEnemies []int32, players, enemies map[int32]*CombatFighter) bool {
	nonNil := 0
	for _, slot := range slots {
		if f.Skills[slot] != nil {
			nonNil++
		}
	}
	if len(f.SkillListPb) != nonNil {
		return false
	}
	var markBuf [8]int32
	idx := 0
	sideStr := string(f.Side)
	for _, slot := range slots {
		sk := f.Skills[slot]
		if sk == nil {
			continue
		}
		bag := f.SkillListPb[idx]
		idx++
		if bag == nil {
			return false
		}
		lv := sk.SkillLevel
		if lv <= 0 {
			lv = 1
		}
		if bag.GetSide() != sideStr ||
			bag.GetPos() != slot ||
			bag.GetSkillovid() != sk.OverviewID ||
			bag.GetCd() != sk.CurrentCD ||
			bag.GetSkilllv() != lv ||
			bag.GetSumid() != effectiveSkillListSumID(f, sk) {
			return false
		}
		wantMarks := targetMarkListInto(sk, f.Side, f.Position, alivePlayers, aliveEnemies, players, enemies, markBuf[:0])
		if !int32SliceEqual(bag.Marklist, wantMarks) {
			return false
		}
	}
	return true
}

func buildSkillListPbWithAlive(f *CombatFighter, slots []int32, alivePlayers, aliveEnemies []int32, players, enemies map[int32]*CombatFighter) []*pb.SkillInfoDataBag {
	out := make([]*pb.SkillInfoDataBag, 0, len(slots))
	var markBuf [8]int32
	for _, slot := range slots {
		sk := f.Skills[slot]
		if sk == nil {
			continue
		}
		lv := sk.SkillLevel
		if lv <= 0 {
			lv = 1
		}
		marks := targetMarkListInto(sk, f.Side, f.Position, alivePlayers, aliveEnemies, players, enemies, markBuf[:0])
		var markCopy []int32
		if len(marks) > 0 {
			markCopy = make([]int32, len(marks))
			copy(markCopy, marks)
		}
		out = append(out, &pb.SkillInfoDataBag{
			Side:      proto.String(string(f.Side)),
			Pos:       proto.Int32(slot),
			Skillovid: proto.Int32(sk.OverviewID),
			Cd:        proto.Int32(sk.CurrentCD),
			Skilllv:   proto.Int32(lv),
			Sumid:     proto.Int32(effectiveSkillListSumID(f, sk)),
			Marklist:  markCopy,
		})
	}
	return out
}

// BuildSkillListPb 按配表生成协议技能列表（6014/6016/6018 共用）
// 字段语义：skillovid=Skilloverview id，sumid=Skillsum id，skilllv=配表等级，cd=当前冷却
func BuildSkillListPb(f *CombatFighter, players, enemies map[int32]*CombatFighter) []*pb.SkillInfoDataBag {
	if f == nil || len(f.Skills) == 0 {
		return []*pb.SkillInfoDataBag{}
	}
	var slotBuf [8]int32
	slots := skillFWLiveFighterSlotsInto(f, slotBuf[:0])
	var pBuf, eBuf [8]int32
	alivePlayers := sortedAlivePositionsInto(players, pBuf[:0])
	aliveEnemies := sortedAlivePositionsInto(enemies, eBuf[:0])
	return buildSkillListPbWithAlive(f, slots, alivePlayers, aliveEnemies, players, enemies)
}

// RefreshSkillListPb 重新生成单位的协议技能列表（冷却/标记会变）
func (e *CombatEngine) RefreshSkillListPb() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refreshSkillListPbLocked()
}

// refreshSkillListPbLocked refreshes SkillListPb for all players and enemies,
// precomputing alive pools once and skipping fighters whose SkillListPb is
// already byte-for-byte identical. Caller must hold e.mu.
func (e *CombatEngine) refreshSkillListPbLocked() {
	var pBuf, eBuf [8]int32
	alivePlayers := sortedAlivePositionsInto(e.Players, pBuf[:0])
	aliveEnemies := sortedAlivePositionsInto(e.Enemies, eBuf[:0])
	var slotBuf [8]int32
	refreshOne := func(f *CombatFighter) {
		if f == nil {
			return
		}
		if len(f.Skills) == 0 {
			if f.SkillListPb == nil || len(f.SkillListPb) != 0 {
				f.SkillListPb = []*pb.SkillInfoDataBag{}
			}
			return
		}
		slots := skillFWLiveFighterSlotsInto(f, slotBuf[:0])
		if skillListPbMatchesWithAlive(f, slots, alivePlayers, aliveEnemies, e.Players, e.Enemies) {
			return
		}
		f.SkillListPb = buildSkillListPbWithAlive(f, slots, alivePlayers, aliveEnemies, e.Players, e.Enemies)
	}
	for _, f := range e.Players {
		refreshOne(f)
	}
	for _, f := range e.Enemies {
		refreshOne(f)
	}
}

func hasOtherAliveAlly(actor *CombatFighter, allies map[int32]*CombatFighter) bool {
	if actor == nil || len(allies) == 0 {
		return false
	}
	for pos, u := range allies {
		if u != nil && !u.IsDead && pos != actor.Position {
			return true
		}
	}
	return false
}

// ChooseSkillFor 选招：autoOrder 越小越优先；跳过被动；冷却中则顺延
func ChooseSkillFor(f *CombatFighter) *CombatSkill {
	return chooseSkillForWithAllies(f, nil, false, 0)
}

// ChooseSkillForExcluding 与 ChooseSkillFor 同源，但排除指定 SkillPos。
// 当前唯一用途是 6032 的 bossOnly：场上没有存活 Boss 时排除必杀（SkillPos==3）。
// 排除后若没有可用技能，退回非被动普攻（SkillPos==1），与客户端
// CombatMainController.lua:2452-2454 的兜底一致；连普攻都没有才返回 nil。
func ChooseSkillForExcluding(f *CombatFighter, excludeSkillPos int32) *CombatSkill {
	if sk := chooseSkillForWithAllies(f, nil, false, excludeSkillPos); sk != nil {
		return sk
	}
	if excludeSkillPos == 0 {
		return nil
	}
	return chooseBasicAttack(f)
}

// ChooseSkillForWithAllies 在 ChooseSkillFor/ChooseSkillForExcluding 基础上校验己方池，
// 当 ExcludesSelfAllySkill(boxType==4) 且己方除自身外无其他存活队友时跳过该技能。
func ChooseSkillForWithAllies(f *CombatFighter, allies map[int32]*CombatFighter, excludeSkillPos int32) *CombatSkill {
	if sk := chooseSkillForWithAllies(f, allies, allies != nil, excludeSkillPos); sk != nil {
		return sk
	}
	if excludeSkillPos == 0 {
		return nil
	}
	return chooseBasicAttack(f)
}

// IsSPSurielPassiveGatedS2 reports whether overviewID is SP Suriel (10000220) S2
// 「驱逐」 (15022002/04/11..14), which per I18nData_Xls_1.lua:2453-2562 may only be
// cast once after its passive AllyLethalPrevent effect triggers.
func IsSPSurielPassiveGatedS2(overviewID int32) bool {
	switch overviewID {
	case 15022002, 15022004, 15022011, 15022012, 15022013, 15022014:
		return true
	default:
		return false
	}
}

// CanCastSpecialGate reports whether actor currently satisfies non-CD/non-CP
// skill-specific cast preconditions (pure read-only; safe under RLock or unlocked).
func CanCastSpecialGate(actor *CombatFighter, sk *CombatSkill) bool {
	if sk == nil {
		return false
	}
	if IsSPSurielPassiveGatedS2(sk.OverviewID) {
		return actor != nil && actor.SPSurielS2Charges > 0
	}
	return true
}

// skillAffordableForNormalCast reports whether actor f has enough CP to pay sk's
// normal-cast Cost (when Cost > 0 and not suppressed by normalCastSuppressesOverviewCost).
func skillAffordableForNormalCast(f *CombatFighter, sk *CombatSkill) bool {
	if sk == nil || sk.IsPassive {
		return false
	}
	if sk.Cost <= 0 || normalCastSuppressesOverviewCost(sk) {
		return true
	}
	if f == nil {
		return false
	}
	return f.CP >= sk.Cost
}

func chooseSkillForWithAllies(f *CombatFighter, allies map[int32]*CombatFighter, checkAllies bool, excludeSkillPos int32) *CombatSkill {
	if f == nil || len(f.Skills) == 0 {
		return nil
	}
	// t68：5103 技能干扰及 Rogue 106001 下自动选招只保留普攻（SkillPos==1 或 Index==1 的非被动技能）。
	// 无普攻槽时返回 nil（全部调用方均已判空：ai.go / autoplan.go / engine.go）。
	if fighterHasSkillLock(f) || f.RogueBasicOnly {
		for _, slot := range skillFWLiveFighterSlots(f) {
			s := f.Skills[slot]
			if s != nil && !s.IsPassive && !isNonBasicSkill(s) && (excludeSkillPos <= 0 || s.SkillPos != excludeSkillPos) {
				return s
			}
		}
		return nil
	}
	hasOtherAlly := false
	if checkAllies {
		hasOtherAlly = hasOtherAliveAlly(f, allies)
	}
	cands := make([]*CombatSkill, 0, len(f.Skills))
	for _, slot := range skillFWLiveFighterSlots(f) {
		s := f.Skills[slot]
		if s == nil || s.IsPassive || isBattleStartOnlyPseudoActive(s) || (excludeSkillPos > 0 && s.SkillPos == excludeSkillPos) {
			continue
		}
		if checkAllies && ExcludesSelfAllySkill(s) && !hasOtherAlly {
			continue
		}
		cands = append(cands, s)
	}
	if len(cands) == 0 {
		return nil
	}
	for i := 1; i < len(cands); i++ {
		cur := cands[i]
		j := i
		for j > 0 && (cands[j-1].AutoOrder > cur.AutoOrder || (cands[j-1].AutoOrder == cur.AutoOrder && cands[j-1].SkillPos > cur.SkillPos)) {
			cands[j] = cands[j-1]
			j--
		}
		cands[j] = cur
	}
	for _, s := range cands {
		if s.CurrentCD <= 0 && skillAffordableForNormalCast(f, s) && CanCastSpecialGate(f, s) {
			return s
		}
	}
	// t11/B2：全 CD 时不再「硬放 cands[0]」（旧 :352 会把冷却中的技能当可用放出去，
	// 服务端 CD 因此形同虚设，且客户端 6018 里看到的是「没冷却」）。
	//
	// 回落口径（按优先级，全部保留活口，绝不返回 nil）：
	//  1. 普攻槽（SkillPos==1）——客户端自动战斗的兜底也是普攻
	//     （work/device_lua_all/CombatMainController.lua:2452-2454）。
	//  2. 若连普攻都没有（纯 pos2/3 的 boss/活动怪），取「剩余冷却最短」的候选：
	//     这类单位一旦返回 nil，network/tcp_battle_runtime.go:26-29 的
	//     tcpRunEnemyTurn 会直接 return 不推 6018，客户端 netsending 锁永不解除
	//     （CombatDataManager.lua:289 只在收 6018 时解），战斗整场卡死 —— 卡死比
	//     「多放一次技能」危害大得多，所以这里显式选择继续放，并在日志里可辨。
	if s := chooseBasicAttack(f); s != nil && s.SkillPos != excludeSkillPos && skillAffordableForNormalCast(f, s) {
		if s.CurrentCD > 0 {
			log.Printf("[Combat] %s 全技能冷却中，回落普攻 skillPos=%d cd=%d", f.Name, s.SkillPos, s.CurrentCD)
		}
		return s
	}
	var best *CombatSkill
	for _, s := range cands {
		if !skillAffordableForNormalCast(f, s) || !CanCastSpecialGate(f, s) {
			continue
		}
		if best == nil || s.CurrentCD < best.CurrentCD {
			best = s
		}
	}
	if best == nil {
		best = cands[0]
		for _, s := range cands[1:] {
			if s.CurrentCD < best.CurrentCD {
				best = s
			}
		}
	}
	log.Printf("[Combat] %s 全技能冷却中且无普攻槽，取最短冷却 skillPos=%d cd=%d", f.Name, best.SkillPos, best.CurrentCD)
	return best
}

func chooseBasicAttack(f *CombatFighter) *CombatSkill {
	if f == nil {
		return nil
	}
	for _, slot := range skillFWLiveFighterSlots(f) {
		s := f.Skills[slot]
		if s != nil && !s.IsPassive && s.SkillPos == 1 {
			return s
		}
	}
	return nil
}

// ChooseTargets 依据 TargetAmount 选目标：-1=全体，>0=取前 N 个存活单位
func ChooseTargets(units map[int32]*CombatFighter, amount int32) []*CombatFighter {
	keys := make([]int32, 0, len(units))
	for k := range units {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		v := keys[i]
		j := i
		for j > 0 && keys[j-1] > v {
			keys[j] = keys[j-1]
			j--
		}
		keys[j] = v
	}
	out := make([]*CombatFighter, 0, len(keys))
	for _, k := range keys {
		u := units[k]
		if u == nil || u.IsDead {
			continue
		}
		out = append(out, u)
		if amount > 0 && int32(len(out)) >= amount {
			break
		}
	}
	return out
}

// TickCooldowns 回合结束时递减冷却
func TickCooldowns(f *CombatFighter) {
	if f == nil {
		return
	}
	if !fighterHasOverheat(f) {
		for _, s := range f.Skills {
			if s != nil && s.CurrentCD > 0 {
				s.CurrentCD--
			}
		}
	}
	if f.SuperCatCD > 0 {
		f.SuperCatCD--
	}
}
