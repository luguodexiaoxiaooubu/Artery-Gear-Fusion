package combat

func (e *CombatEngine) t114SnapHitBuffLocked(actor *CombatFighter, sk *CombatSkill, target *CombatFighter, landed bool) {
	if e == nil || actor == nil || sk == nil || target == nil || !landed {
		return
	}
	if sk.OverviewID != t114Chase95 {
		return
	}
	if actor.T114SnapHadBuff == nil {
		actor.T114SnapHadBuff = map[*CombatFighter]bool{}
	}
	actor.T114SnapHadBuff[target] = len(target.Buffs) > 0
}

func t114MainTargetPos(res *SkillExecutionResult) int32 {
	if res == nil || len(res.TargetHits) == 0 {
		return 0
	}
	for _, h := range res.TargetHits {
		if h.MainTarget {
			return h.PosIndex
		}
	}
	return res.TargetHits[0].PosIndex
}

func (e *CombatEngine) t114OnPostCastLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || actor == nil || actor.IsDead || sk == nil {
		return
	}
	// t216：15015612/613/614 施放侧奖励段（12.7% 自身 MaxHP 独立段）+ 施放后清闩。
	e.t216MeiConsumeLocked(actor, sk, res)
	// t216：15011212 施放侧击退 / 逐目标自推 / 额外自推（顺序按原文句子次序）。
	e.t216KnifeConsumeLocked(actor, sk)
	switch sk.OverviewID {
	case t114Chase56, b03L02ChaseBase:
		e.t114Chase56Locked(actor, sk, res)
	case t114Chase95:
		e.t114Chase95Locked(actor, sk, res)
	}
	if t12SkillByOverview(actor, t114Append22) != nil {
		e.t114Append22Locked(actor, sk, res)
	}
	// t16(G6/H7)：原文「并有 N% 概率追加使用「具名技能」」——名字→id 走 I18n 反解并与持有者
	// 技能槽唯一化（t48 §4.1/§4.2），掷骰与追加施放复用 t60Roll/t35RunExtraLocked。
	// G4 五条技能（15100203/15100207/15102908/15107098/15107198）在 ExecuteSkill 中由
	// t182G4AfterCastLocked 独占结算，避免同一施放经 t16+t182G4 双重掷骰。
	if !t182G4ProbChaseSkills[sk.OverviewID] {
		e.t16AppendOnPostCastLocked(actor, sk, res)
	}
}

func (e *CombatEngine) t114Chase56Locked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	pct := int32(5)
	// B03-G02(lane02) L02-02：15005602 本体与 15005604 文本同构，按施放技能解析（觉醒行为不变）。
	if m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT114ChasePct); ok {
		if v, ok := t114GroupInt(m, 1); ok && v > 0 && v <= 100 {
			pct = v
		}
	}
	if !e.rollT60PercentLocked(actor, pct, "t114:chase56:"+itoa32(sk.OverviewID), uint16(actor.Position)) {
		return
	}
	slot := int32(0)
	for _, s := range t114SortedSlots(actor) {
		if ssk := actor.Skills[s]; ssk != nil && ssk.OverviewID == t114Chase56Skill {
			slot = s
			break
		}
	}
	if slot == 0 {
		return
	}
	tpos := t114MainTargetPos(res)
	if tpos == 0 {
		return
	}
	foes := e.Enemies
	if actor.Side == SideEnemy {
		foes = e.Players
	}
	target := foes[tpos]
	if target == nil || target.IsDead || target.HP <= 0 {
		return
	}
	e.t35RunExtraLocked(t35ExtraReq{actor: actor.ID, actorRef: t35ActorRefForEngineLocked(e, actor), actorRefRequired: true, slot: slot, targetPos: tpos,
		key: t35EventKey("chase56", actor.ID, target.ID)})
}

func (e *CombatEngine) t114Chase95Locked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	had := actor.T114SnapHadBuff
	actor.T114SnapHadBuff = nil
	tpos := t114MainTargetPos(res)
	if tpos == 0 {
		return
	}
	foes := e.Enemies
	if actor.Side == SideEnemy {
		foes = e.Players
	}
	target := foes[tpos]
	if target == nil || target.IsDead || target.HP <= 0 || !had[target] {
		return
	}
	ssk := actor.Skills[1]
	if ssk == nil {
		return
	}
	e.t35RunExtraLocked(t35ExtraReq{actor: actor.ID, actorRef: t35ActorRefForEngineLocked(e, actor), actorRefRequired: true, slot: 1, targetPos: tpos,
		key: t35EventKey("chase95", actor.ID, target.ID)})
}

func (e *CombatEngine) t114Append22Locked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if res == nil {
		return
	}
	attack := false
	for _, h := range res.TargetHits {
		if h.DamageValue > 0 && h.DmgType != 5 {
			attack = true
			break
		}
	}
	if !attack {
		return
	}
	// 敌方已全灭（如单敌击杀）时不再触发无意义的「灼心复燃」追击。
	if len(e.t47LivingFoesLocked(actor)) == 0 {
		return
	}
	holder := t12SkillByOverview(actor, t114Append22)
	if holder == nil {
		return
	}
	if !t114StampOK(actor, t114StampAppend22, 2, e.Round) {
		return
	}
	t114StampSet(actor, t114StampAppend22, e.Round)
	shieldPct := int32(55)
	if m, ok := t12Match(t114Append22, holder.SkillLevel, reT114ShieldAtk); ok {
		if v, ok := t114GroupInt(m, 1); ok && v > 0 && v <= 100 {
			shieldPct = v
		}
	}
	sourceAtk := actor.EffectiveAtk()
	shieldVal := boundedHP(int64(sourceAtk) * int64(shieldPct) / 100)
	if shieldVal > 0 {
		e.applyBuffLocked(actor.Side, actor.Position, ShieldBuffSpec(buffStateShield, 2, shieldVal, "t114:append22:shield"))
	}
	for _, pos := range combatPositions() {
		var pool map[int32]*CombatFighter
		if actor.Side == SideEnemy {
			pool = e.Players
		} else {
			pool = e.Enemies
		}
		if foe := pool[pos]; foe != nil && !foe.IsDead {
			spec := BuffSpecFromConfig(t114BurnStateID, 1).WithSourceAtkSnapshot(sourceAtk)
			if spec != nil {
				spec.Label = "t114:append22:burn"
				spec.SourceSide = actor.Side
				spec.SourcePos = actor.Position
				e.applyBuffLocked(foe.Side, foe.Position, spec)
			}
		}
	}
	pushPct := int32(15)
	if m, ok := t12Match(t114Append22, holder.SkillLevel, reT114PostPush); ok {
		if v, ok := t114GroupInt(m, 1); ok && v > 0 && v <= 100 {
			pushPct = v
		}
	}
	e.addProceedingLocked(actor, float32(pushPct)/100.0)
	atkSpec := BuffSpecFromConfig(t114AtkUpStateID, 1)
	if atkSpec != nil {
		atkSpec.Label = "t114:append22:atkup"
		atkSpec.SourceSide = actor.Side
		atkSpec.SourcePos = actor.Position
		e.applyBuffLocked(actor.Side, actor.Position, atkSpec)
	}
	if t61TargetHasDebuff(actor) {
		return
	}
	hasUp := false
	for _, b := range actor.Buffs {
		if b != nil && b.StateID == t114AtkUpStateID && b.Duration > 0 {
			hasUp = true
			break
		}
	}
	if !hasUp {
		return
	}
	bigSpec := BuffSpecFromConfig(t114AtkBigUpStateID, 1)
	if bigSpec != nil {
		bigSpec.Label = "t114:append22:atkbigup"
		bigSpec.SourceSide = actor.Side
		bigSpec.SourcePos = actor.Position
		e.applyBuffLocked(actor.Side, actor.Position, bigSpec)
	}
}
