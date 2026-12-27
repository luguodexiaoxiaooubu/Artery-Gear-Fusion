package combat

import (
	"log"
	"strings"
	"sync"

	"server/config"
)

// 控制与驱散闭环（t15 / 批次 B6）
//
// 设计要点：
//   1. 眩晕/控制状态族真源依据：
//      - BuffstateData.bsInfluence == 5102（眩晕 debuff_stun，如 50000201）
//      - BuffstateData.bsInfluence == 5101（宕机 debuff_downtime，如 50000221）
//      真机 CombatActorBase.lua:1341 明确将 5101/5102 统一视为 isspidle 动作（无法行动）。
//      只有 Duration > 0 的有效临时 buff 判定为被控，Duration <= 0 视为过期或被动。
//   2. 驱散状态（RemoveBuffsByType）规则：
//      - targetType: 1=增益(Buff), 2=减益(Debuff)。
//      - 严格排除不可驱散状态：
//        a. Duration <= 0 的被动或永久状态（如来自 passive.go 的挂载项）绝对不可驱散；
//        b. 配表 bsIcon 带有 "_unchanging" 后缀的固定不可驱散状态（如 40900405）；
//        c. bsType == 0 的中性/特殊标记状态。
//      - count <= 0 时移除全部符合条件的状态，count > 0 时按 FIFO 移除最多 count 个。
//      - 若移除了护盾 buff（bsInfluence == 5099），联动调用 syncShieldAfterBuffLossLocked 重算盾量。

const (
	// BuffInfluenceDowntime 宕机/瘫痪（无法行动）
	BuffInfluenceDowntime int32 = 5101
	// BuffInfluenceStun 眩晕（无法行动）
	BuffInfluenceStun int32 = 5102

	// BuffEffectDispelBuff 51999005: BuffeffectData 中 beInfluence=11001 的真实效果行（解除强化）
	BuffEffectDispelBuff int32 = 51999005
	// BuffEffectCleanseDebuff 51999007: BuffeffectData 中 beInfluence=11002 的真实效果行（解除弱化）
	BuffEffectCleanseDebuff int32 = 51999007
	// BuffEffectCleanseDebuffAlt 51999026: BuffeffectData 中 beInfluence=11027 的真实效果行（解除弱化）
	BuffEffectCleanseDebuffAlt int32 = 51999026
)

// NewTestCombatEngineForControl 构造用于控制与驱散测试的最小战斗引擎实例。
func NewTestCombatEngineForControl(uid int32) *CombatEngine {
	return &CombatEngine{
		SessionID:      "test-b6-sess",
		BattleID:       99999,
		UID:            uid,
		Round:          1,
		CycleRound:     1,
		playerSide:     SidePlayerFor(uid),
		Players:        make(map[int32]*CombatFighter),
		Enemies:        make(map[int32]*CombatFighter),
		actedThisRound: make(map[string]bool),
	}
}

// isControlBuffState 检查是否属于控制/无法行动类状态（5101 宕机 / 5102 眩晕）。
func isControlBuffState(stateID int32) bool {
	if stateID == BuffInfluenceStun || stateID == BuffInfluenceDowntime || stateID == 50999602 {
		return true
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	if ids := cachedBuffStateIDsForItemShow(mgr, stateID); len(ids) > 0 {
		for _, id := range ids {
			if meta, ok := cachedBuffStateMeta(mgr, id); ok {
				if meta.influence == BuffInfluenceStun || meta.influence == BuffInfluenceDowntime {
					return true
				}
			}
		}
	}
	meta, ok := cachedBuffStateMeta(mgr, stateID)
	if !ok {
		return false
	}
	return meta.influence == BuffInfluenceStun || meta.influence == BuffInfluenceDowntime
}

// removeDowntimeOnDamageLocked 目标实际损失 HP 后解除宕机（bsInfluence 5101，t46-downtime）。
//
// 证据（第一手）：
//   - work/device_lua_all/HelpData_Xls.lua:10 记录 id=100202「弱化效果」
//     content[3] title="特殊弱化" desc1「宕机：持续回合内无法行动，受到攻击时被暴击率上升100%；
//     受到伤害时解除宕机状态」
//   - server/data/config/ItemshowData_Xls_1.json 50999601「宕机」description 同文
//
// 口径（均为实现选择，文本不可证的部分明示）：
//   - 「受到伤害」= 本次**实际 HP 损失 > 0**：0 伤害、纯护盾吸收、未命中/必定闪避、
//     被偏斜打空都不解 —— 文本没有把「被攻击」等同「受伤」，也不把「护盾被打」算受伤
//     （t44 曾建议按 0 伤害也算受伤，无原文依据，未采纳）；
//   - 只解 5101：眩晕 5102 只写「持续回合内无法行动」，封锁 5103、标记等一律不动；
//   - 死亡单位不处理（Buffs 随死亡/ClearBuffs 清理，避免给尸体补下发解除）；
//   - 不改任何 wire 字段：解除后下一次 6018 的 showbufflist 自然不带该状态，
//     不新增 CmdID、不改 TargetUnitDatabag 八字段。
//
// 调用点（四处）：skillfw_live_effects.go 技能命中实际扣血后、buff_tick.go 两条 DOT 结算实际扣血后、
// event_death_t226_family15100.go 反伤实际扣血后、buff_query.go 共感反噬实际扣血后。
// 返回被解除的状态 ID（供测试与日志），wire 层不使用。
func (e *CombatEngine) removeDowntimeOnDamageLocked(f *CombatFighter) []int32 {
	if e == nil || f == nil || f.IsDead || len(f.Buffs) == 0 {
		return nil
	}
	hasDowntime := false
	for _, b := range f.Buffs {
		if b != nil && isDowntimeBuffState(b.StateID) {
			hasDowntime = true
			break
		}
	}
	if !hasDowntime {
		return nil
	}
	kept := make([]*CombatBuff, 0, len(f.Buffs))
	var removed []int32
	for _, b := range f.Buffs {
		if b != nil && isDowntimeBuffState(b.StateID) {
			removed = append(removed, b.StateID)
			e.forgetBuffLocked(b)
			continue
		}
		kept = append(kept, b)
	}
	f.Buffs = kept
	return removed
}

// isDowntimeBuffState 判断某个 buff 实例是否属于宕机（bsInfluence 5101）。
// 同时接受真实 state id（50000221…）与夹具里直接写的 influence 值 5101。
func isDowntimeBuffState(stateID int32) bool {
	if stateID == BuffInfluenceDowntime {
		return true
	}
	meta, ok := cachedBuffStateMeta(config.GetConfigManager(), stateID)
	return ok && meta.influence == BuffInfluenceDowntime
}

// buffStateInfluenceGospel 是「福音」（influence 1014）的语义键（t26/B-1）。
// 载体 itemshow 50003220，文案「梅尔处于充能完成的状态，不能被解除」。
const buffStateInfluenceGospel int32 = 1014

// isUnchangingBuffState 检查是否属于不可驱散状态（t38）。
func isUnchangingBuffState(stateID int32) bool {
	meta, ok := cachedBuffStateMeta(config.GetConfigManager(), stateID)
	return ok && meta.isUnchanging
}

// IsFighterBanHeal 检查战斗单位当前是否处于禁疗状态（无法恢复生命值，Duration > 0，bsInfluence == 5106）（t38）。
// 与 IsFighterStunned / fighterHasSkillLock 同口径范式。
func IsFighterBanHeal(f *CombatFighter) bool {
	if f == nil || f.IsDead || len(f.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if b.StateID == BuffInfluenceBanHeal {
			return true
		}
		if mgr != nil {
			if ids := cachedBuffStateIDsForItemShow(mgr, b.StateID); len(ids) > 0 {
				for _, id := range ids {
					if meta, ok := cachedBuffStateMeta(mgr, id); ok && meta.influence == BuffInfluenceBanHeal {
						return true
					}
				}
			}
			if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok && meta.influence == BuffInfluenceBanHeal {
				return true
			}
		}
	}
	return false
}

// IsBanHeal 便捷方法：判断自身是否处于禁疗状态。
func (f *CombatFighter) IsBanHeal() bool {
	return IsFighterBanHeal(f)
}

// IsFighterStunned 检查战斗单位当前是否处于眩晕或宕机状态（无法行动）。
// 只有 Duration > 0 的有效 buff 才会生效（与 fighterHasSkillLock / fighterHasChainLock 同口径）。
func IsFighterStunned(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if isControlBuffState(b.StateID) {
			return true
		}
	}
	return false
}

// IsStunned 便捷方法：判断自身是否处于眩晕或宕机状态。
func (f *CombatFighter) IsStunned() bool {
	return IsFighterStunned(f)
}

// IsActorStunned 检查指定 agId 对应单位当前是否处于眩晕或宕机状态（线程安全）。
func (e *CombatEngine) IsActorStunned(agID int32) bool {
	if e == nil || agID == 0 {
		return false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, u := range e.Enemies {
		if u != nil && u.ID == agID && !u.IsDead && IsFighterStunned(u) {
			return true
		}
	}
	for _, u := range e.Players {
		if u != nil && u.ID == agID && !u.IsDead && IsFighterStunned(u) {
			return true
		}
	}
	return false
}

// RemoveBuffsByType 按配表 bsType（1=增益, 2=减益）移除目标单位身上最多 count 个非永久状态。
// count <= 0 时移除全部符合条件的状态。线程安全。
func (e *CombatEngine) RemoveBuffsByType(target *CombatFighter, targetType int32, count int) []*CombatBuff {
	if e == nil || target == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.removeFighterBuffsByTypeLocked(target, targetType, count)
}

// RemoveBuffsByType 便捷方法（无锁/单元测试场景使用）。
func (f *CombatFighter) RemoveBuffsByType(targetType int32, count int) []*CombatBuff {
	if f == nil {
		return nil
	}
	return removeFighterBuffsInternal(f, targetType, count, nil)
}

// removeFighterBuffsByTypeLocked 内部持锁实现。
func (e *CombatEngine) removeFighterBuffsByTypeLocked(target *CombatFighter, targetType int32, count int) []*CombatBuff {
	return removeFighterBuffsInternal(target, targetType, count, e)
}

// dispellableBuffConfig 判定单个状态实例是否可被按类型驱散/净化（1=增益, 2=减益）。
// 口径：Duration>0、玩家界面可见（排除 !isDisplayableBuffState 的内部脚本载体）、
// 类型匹配（增益含护盾，减益含控制，排除 bsType==3 标记）且非固定不可解除（!isUnchangingBuffState）。
func dispellableBuffConfig(mgr *config.ConfigManager, b *CombatBuff, targetType int32) (*config.BuffStateConfig, bool) {
	if mgr == nil || b == nil || b.Duration <= 0 {
		return nil, false
	}
	if !isDisplayableBuffState(b.StateID) {
		return nil, false
	}
	cfg, ok := cachedBuffStateConfig(mgr, b.StateID)
	if !ok || cfg == nil {
		return nil, false
	}
	// 注意：配表中防护罩(bsInfluence=5099)的 bsType 为 0，但在玩法语义上属于己方增益，归属 targetType == 1；
	// 弱化状态定义：bsType == 2 (Debuff) 与 bsType == 4 (Control) 或 isControlBuffState；
	// 标记状态定义：bsType == 3 (Mark)，不可驱散，不得误驱。
	var isBuffMatch bool
	if targetType == 1 {
		isBuffMatch = (cfg.Type == 1 || isShieldBuffState(b.StateID)) && cfg.Type != 3
	} else if targetType == 2 {
		isBuffMatch = (cfg.Type == 2 || cfg.Type == 4 || isControlBuffState(b.StateID)) && cfg.Type != 3
	}
	if !isBuffMatch || isUnchangingBuffState(b.StateID) {
		return nil, false
	}
	return cfg, true
}

// removeFighterBuffsInternal 驱散核心实现。
func removeFighterBuffsInternal(target *CombatFighter, targetType int32, count int, eng *CombatEngine) []*CombatBuff {
	if target == nil || len(target.Buffs) == 0 {
		return nil
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil
	}

	var kept []*CombatBuff
	var removed []*CombatBuff
	shieldRemoved := false

	removeAll := count <= 0
	removeLeft := count

	for _, b := range target.Buffs {
		if b == nil {
			continue
		}
		// 1-3. 复用单源驱散资格判定（Duration>0、可见、类型匹配、非不可解除）
		cfg, ok := dispellableBuffConfig(mgr, b, targetType)
		if !ok {
			kept = append(kept, b)
			continue
		}

		// 4. 判断是否还能继续移除
		if removeAll || removeLeft > 0 {
			removed = append(removed, b)
			if !removeAll {
				removeLeft--
			}
			if isShieldBuffState(b.StateID) {
				shieldRemoved = true
			}
			log.Printf("[Combat] %s 驱散状态 target=%s side=%s pos=%d stateId=%d type=%d label=%s",
				combatLogCtx(eng), target.Name, target.Side, target.Position, b.StateID, cfg.Type, b.Label)
			if eng != nil {
				eng.logBuffEventLocked("dispel", target, b, "")
				eng.forgetBuffLocked(b)
			}
		} else {
			kept = append(kept, b)
		}
	}

	target.Buffs = kept
	t85SyncFrozenStacks(target)

	// 5. 若移除了护盾 buff，触发盾量联动重算
	if shieldRemoved && eng != nil {
		eng.syncShieldAfterBuffLossLocked(target)
	}

	return removed
}

// DispelSpec 解析技能文案得到的驱散/净化参数（t38）。
type DispelSpec struct {
	IsDispel   bool  // 是否包含驱散/净化
	TargetType int32 // 1=解除强化(增益), 2=解除弱化(减益)
	Count      int   // 解除数量 (<=0 为全部)
	// Probability 文本明确的触发概率（0/100 都按 100 处理）。
	Probability int32
	// Shorten >0 表示不立即移除，而是缩短目标增益持续时间 N 回合（15001602）。
	Shorten int
}

var dispelDescParseCache sync.Map // string -> DispelSpec

// ParseDispelSpecFromDesc 从技能文案解析驱散与净化要求（t38）。
// 适配原版文案规范（I18nData_Xls）：
//   - 解除/驱散强化状态 => TargetType = 1
//   - 解除/净化弱化状态 => TargetType = 2
//   - 全部/所有 => Count = 0; 1个/2个 => Count = 1/2
func ParseDispelSpecFromDesc(desc string) DispelSpec {
	if desc == "" {
		return DispelSpec{}
	}
	if v, hit := dispelDescParseCache.Load(desc); hit {
		return v.(DispelSpec)
	}
	spec := parseDispelSpecFromDescUncached(desc)
	dispelDescParseCache.Store(desc, spec)
	return spec
}

func stripDispelPassiveAndTurnTriggers(clean string) string {
	lines := strings.Split(strings.ReplaceAll(clean, "\r\n", "\n"), "\n")
	keptLines := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		// B-P0-01 / B-P0-04：截断主动技能后附带的被动段落（保留 15021503/06/07/09 等「使用该技能前」主动正文）。
		if strings.HasPrefix(trimmed, "被动能力") ||
			strings.HasPrefix(trimmed, "获得被动") ||
			strings.HasPrefix(trimmed, "被动：") ||
			strings.HasPrefix(trimmed, "被动:") {
			break
		}
		keptLines = append(keptLines, trimmed)
	}
	joined := strings.Join(keptLines, "\n")
	keptSents := make([]string, 0, 4)
	for _, sent := range strings.FieldsFunc(joined, func(r rune) bool {
		return r == '。' || r == '；' || r == ';' || r == '\n'
	}) {
		s := strings.TrimSpace(sent)
		if s == "" {
			continue
		}
		if strings.Contains(s, "回合开始时") ||
			strings.Contains(s, "回合结束时") ||
			strings.Contains(s, "处于可用状态") ||
			strings.Contains(s, "受到致死攻击时") ||
			strings.Contains(s, "受到攻击时") ||
			strings.Contains(s, "受击时") ||
			strings.Contains(s, "下1次使用") ||
			strings.Contains(s, "下 1 次使用") {
			continue
		}
		keptSents = append(keptSents, s)
	}
	return strings.Join(keptSents, "。")
}

func stripDispelNegatedTokens(s string) string {
	for _, neg := range []string{
		"不可清除", "无法清除", "不能被清除", "无法被清除", "不可被清除",
		"不可解除", "无法解除", "不能被解除", "不能解除",
	} {
		s = strings.ReplaceAll(s, neg, "")
	}
	return s
}

func stripNonGainStateWords(s string) string {
	for _, tok := range []string{"不可强化", "禁止强化", "无法强化"} {
		s = strings.ReplaceAll(s, tok, "")
	}
	return s
}

// stripDispelFlavorWords removes non-dispel flavor phrases containing "净化"
// (e.g. 15002601 "戈雅用烈焰净化邪恶", 15109901/02 "净化者小怪") so legacy purify
// detection never treats attack flavor text as self-cleanse.
func stripDispelFlavorWords(s string) string {
	for _, tok := range []string{"净化邪恶", "净化污秽", "净化者"} {
		s = strings.ReplaceAll(s, tok, "")
	}
	return s
}

func parseDispelSpecFromDescUncached(desc string) DispelSpec {
	clean := stripDispelPassiveAndTurnTriggers(stripSkillTextTags(desc))
	if clean == "" {
		return DispelSpec{}
	}
	spec := DispelSpec{}
	// —— 旧口径逐字保留：解除 / 驱散 / 净化 + 原有短语表 ——
	cleanForLegacy := stripDispelFlavorWords(stripNonGainStateWords(stripDispelNegatedTokens(clean)))
	if strings.Contains(cleanForLegacy, "解除") || strings.Contains(cleanForLegacy, "驱散") || strings.Contains(cleanForLegacy, "净化") {
		if strings.Contains(cleanForLegacy, "解除强化") || strings.Contains(cleanForLegacy, "驱散强化") ||
			strings.Contains(cleanForLegacy, "解除目标强化") || strings.Contains(cleanForLegacy, "解除敌方强化") ||
			strings.Contains(cleanForLegacy, "个强化状态") || strings.Contains(cleanForLegacy, "所有强化状态") ||
			strings.Contains(cleanForLegacy, "全部强化状态") || strings.Contains(cleanForLegacy, "强化状态解除") {
			spec.IsDispel = true
			spec.TargetType = 1
		} else if strings.Contains(cleanForLegacy, "解除弱化") || strings.Contains(cleanForLegacy, "驱散弱化") ||
			strings.Contains(cleanForLegacy, "解除自身弱化") || strings.Contains(cleanForLegacy, "解除我方弱化") ||
			strings.Contains(cleanForLegacy, "个弱化状态") || strings.Contains(cleanForLegacy, "所有弱化状态") ||
			strings.Contains(cleanForLegacy, "全部弱化状态") || strings.Contains(cleanForLegacy, "弱化状态解除") ||
			strings.Contains(cleanForLegacy, "净化") {
			spec.IsDispel = true
			spec.TargetType = 2
		}
	}
	// —— t9/K4（t5 裁决）：补「清除 / 移除 / 消除」三个动词 ——
	//
	// t3 C15 证据：277 技能 / 1038 对文案写「清除…减益」，而通用解析器只认
	// 解除/驱散/净化，于是这些技能一条净化都不做；15003203「清除自身所有减益状态」
	// 实测施放后减益仍在（debuff50000065_still=1）。
	// 判定保持保守：必须是「清除系动词 + 明确弱化/减益或强化/增益」，两个方向同时
	// 出现时与旧口径一致按强化优先；只有动词没有方向词的不算（避免误吃描述性文案）。
	if !spec.IsDispel {
		var hasStrong, hasWeak bool
		for _, cl := range splitDispelClauses(clean) {
			// 必须在同一个子句内同时出现「清除/移除/消除」与方向词（强化/增益 或 弱化/减益），
			// 且排除「延长/缩短」（如 15008102「清除 2 个减益…延长全部增益」），避免跨句误拼为驱散增益。
			// 注：「解除」保留在上方旧短语表（解除强化/弱化），故意不纳入本通用子句，否则会截胡
			// SkillAll 与 15002701/15004802/15004811/15980203 的精确概率/条件/计数消费者。
			if containsAnySub(cl, []string{"延长", "缩短"}) || !containsAnySub(cl, []string{"清除", "移除", "消除"}) {
				continue
			}
			// 跳过「不可清除 / 无法清除 / 不能被清除 / 不可解除 / 无法解除的〈不可强化〉状态」这类修饰语而非主动驱散动词的子句。
			strippedNeg := stripDispelNegatedTokens(cl)
			if !containsAnySub(strippedNeg, []string{"清除", "移除", "消除"}) {
				continue
			}
			// B-P0-01：剥离状态名「不可强化 / 禁止强化 / 无法强化」再检查「强化/增益」（修复 15022002/04/11 误伤）。
			gainChecked := stripNonGainStateWords(strippedNeg)
			if containsAnySub(gainChecked, []string{"强化", "增益"}) {
				hasStrong = true
			}
			if containsAnySub(strippedNeg, []string{"弱化", "减益"}) {
				hasWeak = true
			}
		}
		switch {
		case hasStrong:
			spec.IsDispel = true
			spec.TargetType = 1
		case hasWeak:
			spec.IsDispel = true
			spec.TargetType = 2
		}
	}
	if !spec.IsDispel {
		return DispelSpec{}
	}

	if hasDispelAllClause(clean) {
		spec.Count = 0
	} else if hasDispelCountToken(clean, "2", "两个") || hasDispelCountToken(clean, "2", "二个") {
		spec.Count = 2
	} else if hasDispelCountToken(clean, "3", "三个") {
		spec.Count = 3
	} else if hasDispelCountToken(clean, "4", "四个") {
		spec.Count = 4
	} else {
		spec.Count = 1
	}
	return spec
}

func splitDispelClauses(clean string) []string {
	return strings.FieldsFunc(clean, func(r rune) bool {
		return r == '，' || r == ',' || r == '；' || r == ';' || r == '。' || r == '\n' || r == '\r'
	})
}

func hasDispelVerbInClause(cl string) bool {
	if containsAnySub(cl, []string{"延长", "缩短"}) {
		return false
	}
	stripped := stripDispelFlavorWords(stripDispelNegatedTokens(cl))
	return containsAnySub(stripped, []string{"解除", "驱散", "清除", "移除", "消除", "净化"})
}

func hasDispelAllClause(clean string) bool {
	for _, cl := range splitDispelClauses(clean) {
		if !(strings.Contains(cl, "全部") || strings.Contains(cl, "所有")) {
			continue
		}
		// 仅当同一子句内含驱散/净化动词时才认「全部/所有」（排除「延长全部增益状态」「减少全部技能冷却时间」）。
		if strings.Contains(cl, "冷却") && !containsAnySub(cl, []string{"增益", "减益", "强化", "弱化"}) {
			continue
		}
		if !hasDispelVerbInClause(cl) {
			continue
		}
		return true
	}
	return false
}

func hasDispelCountToken(clean, digit, word string) bool {
	for _, cl := range splitDispelClauses(clean) {
		if !hasDispelVerbInClause(cl) {
			continue
		}
		if strings.Contains(cl, digit+"个") || strings.Contains(cl, word) {
			return true
		}
		// 兼容真机 I18n 剥除 <color> 标签后保留的空白（例如「清除 2 个减益状态」）。
		search := cl
		for {
			idx := strings.Index(search, digit)
			if idx < 0 {
				break
			}
			rest := strings.TrimLeft(search[idx+len(digit):], " \t")
			if strings.HasPrefix(rest, "个") {
				// 确保不是 12 个 / 22 个的多位数尾部。
				if idx == 0 || search[idx-1] < '0' || search[idx-1] > '9' {
					return true
				}
			}
			search = search[idx+len(digit):]
		}
	}
	return false
}

// ExecuteDispelLocked 执行驱散/净化并在成功移除时自动排发对应的 11001/11002 表现（t38）。
// targetType: 1=解除强化, 2=解除弱化。
// count: <=0 为全部。
// 返回实际被驱散移除的 buff 列表。调用方必须持有 e.mu。
func (e *CombatEngine) ExecuteDispelLocked(target *CombatFighter, targetType int32, count int) []*CombatBuff {
	if e == nil || target == nil {
		return nil
	}
	removed := e.removeFighterBuffsByTypeLocked(target, targetType, count)
	if len(removed) > 0 {
		effID := BuffEffectDispelBuff // 51999005: 解除强化 (beInfluence=11001)
		if targetType == 2 {
			effID = BuffEffectCleanseDebuff // 51999007: 解除弱化 (beInfluence=11002)
		}
		e.queueBuffEffectLocked(buffEffectWire{
			Side:     string(target.Side),
			Pos:      target.Position,
			EffectID: effID,
		})
	}
	return removed
}

// hasDispellableBuffOfType 检查目标当前是否至少持有 1 个可被驱散/净化的指定类型状态（1=增益, 2=减益），
// 严格复用 dispellableBuffConfig 的 Duration>0、可见、bsType 与 isUnchangingBuffState 判定。
func hasDispellableBuffOfType(target *CombatFighter, targetType int32) bool {
	if target == nil || len(target.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range target.Buffs {
		if _, ok := dispellableBuffConfig(mgr, b, targetType); ok {
			return true
		}
	}
	return false
}

// dispelSkillIgnoresResist 检查主动技能原文是否明确声明驱散「无视状态抗性 / 无视抗性 / 必定」。
// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-08b
func dispelSkillIgnoresResist(sk *CombatSkill) bool {
	if sk == nil || sk.OverviewID <= 0 {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	ov, ok := mgr.GetSkillOverview(sk.OverviewID)
	if !ok || ov == nil {
		return false
	}
	lv := sk.SkillLevel
	if lv <= 0 {
		lv = 1
	}
	desc := ov.ActiveDescForExactParse(lv)
	if desc == "" {
		desc = ov.ActiveDescForParse(lv)
	}
	if desc == "" {
		return false
	}
	clean := stripDispelPassiveAndTurnTriggers(stripSkillTextTags(desc))
	if clean == "" {
		return false
	}
	if containsAnySub(clean, []string{"无视状态抗性", "无视效果抗性", "无视抗性", "必定解除", "必定清除", "必定驱散", "必定移除"}) {
		return true
	}
	for _, cl := range splitDispelClauses(clean) {
		if !hasDispelVerbInClause(cl) {
			continue
		}
		if strings.Contains(cl, "必定") || (strings.Contains(cl, "无视") && strings.Contains(cl, "抗性")) {
			return true
		}
	}
	return false
}

// hostileDispelResistedLocked 判定敌对主动驱散增益（targetType=1）是否被效果抵抗拦截。
// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-08b：
//   - 同阵营 / 无施法者 / 原文含「无视状态抗性 / 无视抗性 / 必定」不进抵抗门；
//   - 当目标具备有效状态抗性（EffectiveRes + 瞬时抗性 > 0）、FixedResist > 0 或单测显式挂接抵抗钩子时，
//     走统一 stateResistBlockLocked 校验效果命中 vs 状态抗性；
//   - 对零抗性目标（EffectiveRes==0 && FixedResist==0）在未挂测试钩子时不误触 13% 保底抵抗，保持既有零抗驱散契约。
func (e *CombatEngine) hostileDispelResistedLocked(actor, target *CombatFighter, sk *CombatSkill, cause string) bool {
	if e == nil || actor == nil || target == nil || actor.Side == target.Side {
		return false
	}
	if dispelSkillIgnoresResist(sk) {
		return false
	}
	effRes := target.EffectiveRes() + e.heroAuditResBonusPermilleLocked(target)
	if effRes <= 0 && target.FixedResist <= 0 && debuffResistanceHookForTest == nil && !effectHitRollerCustom {
		return false
	}
	return e.stateResistBlockLocked(actor, target, resistGateSpec{LegacyHostile: true}, cause, uint16(target.Position)) != resistNotBlocked
}

// ExecuteHostileDispelWithResistLocked 执行敌对主动驱散增益（targetType=1），
// 除原文明确「无视状态抗性 / 无视抗性 / 必定」或同阵营净化外，统一经 hostileDispelResistedLocked
// 校验效果命中 vs 状态抗性并在抵抗时排发 PseudoBuffEffectResist (-2)。
// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-08b
func (e *CombatEngine) ExecuteHostileDispelWithResistLocked(actor, target *CombatFighter, sk *CombatSkill, count int, cause string) []*CombatBuff {
	if e == nil || target == nil || target.IsDead {
		return nil
	}
	if !hasDispellableBuffOfType(target, 1) {
		return nil
	}
	if e.hostileDispelResistedLocked(actor, target, sk, cause) {
		e.queueBuffEffectLocked(buffEffectWire{
			Side:     string(target.Side),
			Pos:      target.Position,
			EffectID: PseudoBuffEffectResist,
		})
		return nil
	}
	return e.ExecuteDispelLocked(target, 1, count)
}
