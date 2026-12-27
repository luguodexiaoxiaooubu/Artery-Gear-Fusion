package combat

import (
	"fmt"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"server/skilltext"
)

// t35 裂隙箭雨四 profile：15021502 / 15021505 / 15021508 / 15021510。
// 原文（I18n Skilloverview_lvNDesc_*）：「自身将会使用「裂隙箭雨」进行援助攻击和反击。」
// ⇒ 反击/援助时执行的**是本技能**，不是普攻；回血「为自身恢复造成伤害量30%的生命值」是同一段尾句。
var t35LifestealProfiles = map[int32]bool{
	15021502: true,
	15021505: true,
	15021508: true,
	15021510: true,
}

// t35LifestealProfileOverview 返回单位持有的 profile overviewID 与槽位（0 = 未持有）。
func t35LifestealProfileSlot(f *CombatFighter) (int32, int32) {
	if f == nil {
		return 0, 0
	}
	for _, slot := range skillFWLiveFighterSlots(f) {
		sk := f.Skills[slot]
		if sk == nil {
			continue
		}
		if t35LifestealProfiles[sk.OverviewID] {
			return sk.OverviewID, slot
		}
	}
	return 0, 0
}

func t35IsAlive(f *CombatFighter) bool {
	return f != nil && !f.IsDead && f.HP > 0
}

// applyLifestealCounterLocked 反击时用「裂隙箭雨」本体结算（调用方持 e.mu）。
// 用锁内 primitive executeSkillLocked，保证与主施放同一 6018 周期；
// 走 t35RunExtraLocked 的事件队列（无层数上限，同因果事件按 key 幂等）。
func (e *CombatEngine) applyLifestealCounterLocked(victim, attacker *CombatFighter) bool {
	if e == nil || e.passivesDisabled || !t35IsAlive(victim) || !t35IsAlive(attacker) {
		return false
	}
	if e.fighterHasPassiveLockLocked(victim) || t225HasControl(victim) {
		return false
	}
	_, slot := t35LifestealProfileSlot(victim)
	if slot == 0 {
		return false
	}
	// F-36-3：额外施放前落主/附倍率与本次受损增幅（解析失败/回滚时保持原单倍率）。
	if sk := victim.Skills[slot]; sk != nil {
		e.t35ApplyLifestealRatesLocked(victim, sk)
	}
	return e.t35RunExtraLocked(t35ExtraReq{actor: victim.ID, actorRef: t35ActorRefForEngineLocked(e, victim), actorRefRequired: true, slot: slot, targetPos: attacker.Position,
		key: t35EventKey("counter", victim.ID, attacker.ID), stageparam: 3, counter: true})
}

// ---- 援助（stage4）与普攻后追加（35%/70%）----

// t35AppendChance 普攻后「有 N% 概率使用「裂隙箭雨」进行追加攻击」（T43 逐 ID：
// 502=35%，505/508/510=70%）。同 ID 六级同值；一次 cast 只掷一次。
func t35AppendChance(ovID int32) int32 {
	switch ovID {
	case 15021502:
		return 35
	case 15021505, 15021508, 15021510:
		return 70
	}
	return 0
}

// t35AppendRollFn 追加攻击掷骰（测试可替换；默认走 t52Roll，与既有概率口径一致）。
var t35AppendRollFn = t52Roll

// SetT35AppendRollForTest 仅供测试。
func SetT35AppendRollForTest(fn func(pct int32) bool) (restore func()) {
	prev := t35AppendRollFn
	if fn == nil {
		t35AppendRollFn = t52Roll
	} else {
		t35AppendRollFn = fn
	}
	return func() { t35AppendRollFn = prev }
}

// applyLifestealAppendLocked 普攻后追加攻击（调用方持 e.mu）。
// 主体 = 持有 profile 的单位自身；触发条件 = 本次施放是**普通攻击**（槽1），
// 且本次不是 profile 技能本身（防自触发无限链）；概率逐 ID 取 t35AppendChance，一次 cast 一掷。
func (e *CombatEngine) applyLifestealAppendLocked(actor *CombatFighter, sk *CombatSkill) bool {
	if e == nil || e.passivesDisabled || !t35IsAlive(actor) || sk == nil {
		return false
	}
	if e.fighterHasPassiveLockLocked(actor) {
		return false
	}
	if sk.OverviewID != 0 && t35LifestealProfiles[sk.OverviewID] {
		return false // 裂隙箭雨自身不触发「普攻后追加」
	}
	if sk.SkillPos != 1 {
		return false // 只认普通攻击
	}
	ov, slot := t35LifestealProfileSlot(actor)
	if ov == 0 {
		return false
	}
	pct := t35AppendChance(ov)
	if pct <= 0 || !e.rollT35AppendPercentLocked(actor, pct, "t35:append:"+itoa32(ov), uint16(actor.Position)) {
		return false
	}
	// HERO-P1-04: 优先追击本次普攻的实际目标（e.curTargetPos），目标阵亡时回落首个存活敌方。
	var target *CombatFighter
	if e.curTargetPos > 0 {
		oppTeam := e.opposingTeamForSideLocked(actor.Side)
		if cand := oppTeam[e.curTargetPos]; cand != nil && t35IsAlive(cand) {
			target = cand
		}
	}
	if target == nil {
		target = e.t35FirstLivingEnemyLocked(actor)
	}
	if target == nil {
		return false
	}
	// F-36-3：额外施放前落主/附倍率与本次受损增幅（解析失败/回滚时保持原单倍率）。
	if sk := actor.Skills[slot]; sk != nil {
		e.t35ApplyLifestealRatesLocked(actor, sk)
	}
	return e.t35RunExtraLocked(t35ExtraReq{actor: actor.ID, actorRef: t35ActorRefForEngineLocked(e, actor), actorRefRequired: true, slot: slot, targetPos: target.Position,
		key: t35EventKey("append", actor.ID, target.ID)})
}

// applyLifestealAdditionLocked 援助（stage4）：被 1206 类机制选中的援助者若持有 profile，
// 则用「裂隙箭雨」本体执行（原文「自身将会使用裂隙箭雨进行援助攻击」）。
func (e *CombatEngine) applyLifestealAdditionLocked(helper, enemy *CombatFighter) bool {
	if e == nil || e.passivesDisabled || !t35IsAlive(helper) || !t35IsAlive(enemy) {
		return false
	}
	if e.fighterHasPassiveLockLocked(helper) {
		return false
	}
	_, slot := t35LifestealProfileSlot(helper)
	if slot == 0 {
		return false
	}
	// F-36-3：额外施放前落主/附倍率与本次受损增幅（解析失败/回滚时保持原单倍率）。
	if sk := helper.Skills[slot]; sk != nil {
		e.t35ApplyLifestealRatesLocked(helper, sk)
	}
	return e.t35RunExtraLocked(t35ExtraReq{actor: helper.ID, actorRef: t35ActorRefForEngineLocked(e, helper), actorRefRequired: true, slot: slot, targetPos: enemy.Position,
		key: t35EventKey("assist", helper.ID, enemy.ID)})
}

func (e *CombatEngine) t35FirstLivingEnemyLocked(actor *CombatFighter) *CombatFighter {
	if e == nil || actor == nil {
		return nil
	}
	foes := e.Enemies
	if actor.Side == SideEnemy {
		foes = e.Players
	}
	for _, pos := range combatPositions() {
		if f := foes[pos]; t35IsAlive(f) {
			return f
		}
	}
	return nil
}

// ---- F-36-3：主/附目标分流 + 受损增幅（生命周期侧 hook，数值全部来自原文解析） ----
//
// 原文（I18n Skilloverview_lvNDesc_*，四 profile 末行，逐级数字不同）：
// 「「裂隙箭雨」：对主目标造成 M% 攻击力的伤害，对主目标外全体敌方目标造成 O% 攻击力
// 的伤害，自身每损失 1% 生命值，伤害提高 A%。为自身恢复造成伤害量 30% 的生命值。」
// （lv1：M=127.2、O=63.6、A=0.5；T43 token 全 24 行交叉核对。）
//
// 接线方式：额外施放前把解析出的主/附倍率与本次增幅一次性折到该技能实例的
// RateMain/RateOut 上，复用引擎既有的 t179 逐目标乘区（engine_skill.go splitActive
// → targetMul，主目标谓词与 MainTarget 同源）；解析失败或 AGF_SPLIT_MAIN 关闭时
// 保持现状（fail-open：RateSplit 不置位，引擎走原 TotalRate 单倍率）。
// 配置层 ResolveSkill 对此四 ID 明确 fail-open（t179），故供给只能走战斗侧文本解析；
// 被动不接管文案倍率红线（config 层 TextRateApplied）在本路径不触及——改的是单次
// 额外施放实例的逐目标乘区，不是 ResolveSkill 的全局接管。
var (
	reT35LifestealMain = regexp.MustCompile("对主目标造成\\s*(" + t97NumPat + ")\\s*%\\s*攻击力")
	reT35LifestealOut  = regexp.MustCompile("对主目标外[^，。]{0,24}?造成\\s*(" + t97NumPat + ")\\s*%\\s*攻击力")
	reT35LifestealAmp  = regexp.MustCompile("每损失\\s*1\\s*%\\s*生命值[^。]{0,16}?伤害提高\\s*(" + t97NumPat + ")\\s*%")
)

var t35LifestealRatesCache sync.Map // key: t97CacheKey(ovID, level) → t35LifestealRates

type t35LifestealRates struct {
	main, out, amp float64
	ok             bool
}

// t35LifestealDamageRates 解析某 profile 某等级的「裂隙箭雨」主/附倍率与受损增幅。
// main/out 为小数倍率（如 1.272/0.636），amp 为每 1% 损失生命对应的伤害提高小数
// （如 0.005）。多值歧义/缺项 → ok=false（不猜，不取别级回落）。
func t35LifestealDamageRates(ovID, level int32) (main, out, amp float64, ok bool) {
	if ovID <= 0 || level <= 0 {
		return 0, 0, 0, false
	}
	key := t97CacheKey(ovID, level)
	if v, hit := t35LifestealRatesCache.Load(key); hit {
		r := v.(t35LifestealRates)
		return r.main, r.out, r.amp, r.ok
	}
	main, out, amp, ok = t35ParseLifestealRates(t97SkillTexts(ovID, level))
	t35LifestealRatesCache.Store(key, t35LifestealRates{main: main, out: out, amp: amp, ok: ok})
	return main, out, amp, ok
}

// t35ParseLifestealRates 纯函数：从给定文案候选解析主/附/增幅（便于合成文案验证跟随原文）。
func t35ParseLifestealRates(texts []string) (main, out, amp float64, ok bool) {
	mains := map[string]bool{}
	outs := map[string]bool{}
	amps := map[string]bool{}
	for _, text := range texts {
		for _, line := range strings.Split(text, "\n") {
			for _, sentence := range t31SplitSentences(line) {
				if !strings.Contains(sentence, "裂隙箭雨") {
					continue
				}
				for _, m := range reT35LifestealMain.FindAllStringSubmatch(sentence, -1) {
					mains[m[1]] = true
				}
				for _, m := range reT35LifestealOut.FindAllStringSubmatch(sentence, -1) {
					outs[m[1]] = true
				}
				for _, m := range reT35LifestealAmp.FindAllStringSubmatch(sentence, -1) {
					amps[m[1]] = true
				}
			}
		}
	}
	if len(mains) != 1 || len(outs) != 1 || len(amps) != 1 {
		return 0, 0, 0, false
	}
	var ms, os, as string
	for ms = range mains {
	}
	for os = range outs {
	}
	for as = range amps {
	}
	mv, err1 := strconv.ParseFloat(strings.TrimSpace(ms), 64)
	ov, err2 := strconv.ParseFloat(strings.TrimSpace(os), 64)
	av, err3 := strconv.ParseFloat(strings.TrimSpace(as), 64)
	if err1 != nil || err2 != nil || err3 != nil || mv <= 0 || ov <= 0 || av < 0 || mv > 1000 || ov > 1000 {
		return 0, 0, 0, false
	}
	return mv / 100.0, ov / 100.0, av / 100.0, true
}

// t35LifestealAmpFactor 施放瞬间持有者的受损增幅乘子（F-36-3 生命周期侧 amp hook）。
// 损失百分比按整数百分比下取整：lostPct = (MaxHP-HP)*100/MaxHP；factor = 1 + amp*lostPct。
// 满血/零上限 → 1.0（无增幅）。
func t35LifestealAmpFactor(holder *CombatFighter, ampPerLossPct float64) float64 {
	if holder == nil || ampPerLossPct <= 0 || holder.MaxHP <= 0 || holder.HP >= holder.MaxHP {
		return 1.0
	}
	lostPct := (int64(holder.MaxHP-holder.HP) * 100) / int64(holder.MaxHP)
	if lostPct <= 0 {
		return 1.0
	}
	return 1.0 + ampPerLossPct*float64(lostPct)
}

// t35ApplyLifestealRatesLocked 在裂隙箭雨额外施放前，把原文主/附倍率与本次受损增幅
// 落到该技能实例上（调用方持 e.mu）。增幅按施放瞬间持有者已损失生命折入，与主/附同乘区。
func (e *CombatEngine) t35ApplyLifestealRatesLocked(holder *CombatFighter, sk *CombatSkill) {
	if holder == nil || sk == nil || !t35LifestealProfiles[sk.OverviewID] {
		return
	}
	// 回滚口径与 skilltext.SplitDamageEnabled 同源（默认启用；AGF_SPLIT_MAIN=0 整批回退）。
	if !skilltext.SplitDamageEnabled() {
		return
	}
	main, out, amp, ok := t35LifestealDamageRates(sk.OverviewID, sk.SkillLevel)
	if !ok || main <= 0 || out <= 0 {
		t97LogOnce("t35-lifesteal-norate:"+itoa32(sk.OverviewID),
			"[Combat] 裂隙箭雨主/附倍率原文未解析，保持原单倍率")
		return
	}
	factor := t35LifestealAmpFactor(holder, amp)
	sk.RateSplit = true
	sk.RateMain = main * factor
	sk.RateOut = out * factor
}

// t35ExtraReq 一次「额外行动」事件（反击/援助/追加共用）。
// key 是**事件身份**：只对「同一因果事件」去重（同一来源、同一对 actor/target、同一回合），
// 不同合法后续伤害事件（不同 actor/target/来源）各自保留，不做层数裁剪。
type t35ExtraReq struct {
	queuedLife       uint64
	lifeBound        bool
	traceParent      uint64
	actor            int32
	actorRef         SkillFWActorRef
	actorRefRequired bool
	slot             int32
	targetPos        int32
	key              string
	stageparam       int32
	counter          bool
	damageOnly       bool
	spendEnergy      bool
	// Only the awakened 15016004 counter reserves its live skill until execution.
	awake16004Holder *CombatFighter
	awake16004Target *CombatFighter
	// skill 非空时 drain 走 executeSkillWithOverrideLocked，用原文构造的
	// 具名技能 profile 真实施放（灵魂收集 AoE/倍率/速度/暴伤）；为空时
	// 仍按原槽位解析（既有反击/援助/追加路径零改动）。
	skill *CombatSkill
	// t272ForceShock100 scopes Galaxy 15007602->15007601 100% shock override
	// strictly to this queued follow-up stage execution.
	t272ForceShock100 bool
}

func t35ActorRefForEngineLocked(e *CombatEngine, f *CombatFighter) SkillFWActorRef {
	if e == nil || f == nil {
		return SkillFWActorRef{}
	}
	ref, ok := e.SkillFWLiveLocked().LiveActorRefLocked(f)
	if !ok {
		return SkillFWActorRef{}
	}
	return ref
}

func t35EventKey(source string, actor, target int32) string {
	return source + "|" + itoa32(actor) + "|" + itoa32(target)
}

// t35RunExtraLocked 额外行动唯一执行入口（调用方持 e.mu）。
//
// 设计：**迭代事件队列 + 事件身份去重**，取代此前的 depth 上限（depth=2 会真实截断有证合法链，
// 已撤销）。外层调用开启 drain，内层（子 cast 产生的反击/援助/追加）只入队，由外层循环消费，
// 因此不存在递归爆栈，也没有任意层数上限。
// 终止条件（可证）：队列为空。队列不增长的原因是同因果事件 key 去重 —— 同一 (来源,actor,target,回合)
// 只执行一次；不同 actor/target 的新伤害事件会各自入队并各自执行。
// 顶层返回本次排空中是否有施放成功。正在排空时，嵌套调用返回是否成功入队。
func (e *CombatEngine) t35ResolveExtraActorLocked(req t35ExtraReq) (*CombatFighter, bool) {
	if e == nil || req.actor == 0 {
		return nil, false
	}
	if req.actorRef != (SkillFWActorRef{}) {
		actor, ok := e.SkillFWLiveLocked().FighterLocked(req.actorRef)
		if !ok || !t35IsAlive(actor) || actor.ID != req.actor || (req.lifeBound && req.queuedLife != actor.reviveSeq) {
			return nil, false
		}
		return actor, true
	}
	if req.actorRefRequired {
		return nil, false
	}
	actor := e.fighterByID(req.actor)
	if !t35IsAlive(actor) {
		return nil, false
	}
	return actor, true
}

func (e *CombatEngine) t35RunExtraLocked(req t35ExtraReq) bool {
	if e == nil || req.actor == 0 || req.slot == 0 {
		return false
	}
	actor, ok := e.t35ResolveExtraActorLocked(req)
	if !ok {
		return false
	}
	if req.actorRef == (SkillFWActorRef{}) {
		req.actorRef = t35ActorRefForEngineLocked(e, actor)
		if req.actorRef == (SkillFWActorRef{}) {
			return false
		}
	}
	req.queuedLife, req.lifeBound = actor.reviveSeq, true
	if actor.reviveSeq != 0 {
		req.key += fmt.Sprintf("|revive=%d", actor.reviveSeq)
	}
	req.key += fmt.Sprintf("|actor=%d:%d:%d", req.actorRef.Side, req.actorRef.Pos, req.actorRef.Gen)
	// 去重作用域 = **一次 settlement（一次顶层推进）**，不是整个战斗、也不是整个回合：
	// 同一 settlement 内同一因果事件重复投递只执行一次（幂等）；
	// 不同 settlement 中同一对 actor/target 的新伤害事件是**新的合法事件**，必须各自执行。
	// （此前 key 不含作用域，会把后续合法事件误判为重复，已修。）
	if !e.t35Draining {
		e.t35Seen = map[string]bool{}
	}
	if req.awake16004Holder != nil {
		// The head remains in the queue while this request executes, so this also
		// covers reentrant hits during its own AoE. Failed execution can retry.
		for _, pending := range e.t35Queue {
			if pending.awake16004Holder == req.awake16004Holder && pending.slot == req.slot && pending.queuedLife == req.queuedLife {
				e.traceExtra(req, "reserved")
				return false
			}
		}
	} else {
		if e.t35Seen == nil {
			e.t35Seen = make(map[string]bool)
		}
		if e.t35Seen[req.key] {
			e.traceExtra(req, "duplicate")
			return false // 同一 settlement 内同一因果事件重复投递：幂等
		}
		e.t35Seen[req.key] = true
	}
	// 排队捕获 counter 身份：父 191 的 executeExtraSkillStageLocked defer 会在 drain
	// 消费子请求前把 e.executingCounter 还原，故入队时把当前 counter 域固化到 req。
	req.counter = req.counter || e.executingCounter
	req.traceParent = e.traceExtra(req, "queued")
	e.t35Queue = append(e.t35Queue, req)
	if e.t35Draining {
		return true // 由外层 drain 消费
	}
	return e.t35DrainExtraLocked(e.executeExtraSkillStageLocked)
}

// Reentrant attacks append to this FIFO. Only the outer owner drains it.
// Keep the awake16004 head visible until execution returns, as its holder
// guards an entire area attack. An interrupted drain must not feed the next
// chain or trigger another skill while the stack is unwinding.
func (e *CombatEngine) t35DrainExtraLocked(execute func(t35ExtraReq) *SkillExecutionResult) bool {
	var pendingBefore map[SkillFWActorRef]bool
	var chaseBefore map[SkillFWActorRef]uint64
	if t := e.traceBook(); t != nil && len(t.chases) > 0 {
		chaseBefore = maps.Clone(t.chases)
	}
	if st := e.heroAuditState.Load(); st != nil && len(st.ryzaPendingChase) != 0 {
		pendingBefore = maps.Clone(st.ryzaPendingChase)
	}
	e.t35Draining = true
	complete := false
	defer func() {
		e.t35Draining = false
		if !complete {
			e.traceRollbackDrain(chaseBefore)
		}
		e.t35Queue = nil
		if complete {
			// HERO-P2-09: 排空结束后立刻补放期间挂起的莱莎 S2 满能追击。
			e.heroAuditFlushPendingRyzaChaseLocked()
		} else if st := e.heroAuditState.Load(); st != nil {
			clear(st.ryzaPendingChase)
			maps.Copy(st.ryzaPendingChase, pendingBefore)
		}
	}()
	ran := false
	for len(e.t35Queue) > 0 {
		cur := e.t35Queue[0]
		if cur.awake16004Holder == nil {
			e.t35Queue = e.t35Queue[1:]
		}
		res := e.traceRunExtra(cur, execute)
		if cur.awake16004Holder != nil {
			e.t35Queue = e.t35Queue[1:]
		}
		if res != nil {
			if probe := t35ExtraProbeForTest; probe != nil {
				probe.observe(e, res)
			}
			ran = ran || res.ErrorCode == 0
		}
	}
	complete = true
	return ran
}

// The overlay installs an observer during test initialization. A server
// neither retains a battle result nor writes shared state on this path.
var t35ExtraProbeForTest interface {
	observe(*CombatEngine, *SkillExecutionResult)
	last() *SkillExecutionResult
}

// T35LastExtraResForTest returns the last sequential fixture result.
func T35LastExtraResForTest() *SkillExecutionResult {
	if probe := t35ExtraProbeForTest; probe != nil {
		return probe.last()
	}
	return nil
}
