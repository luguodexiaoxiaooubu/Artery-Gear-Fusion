package combat

// t221（t213 核实 / t215 裁决的 G2 门）：15002301「光线裂解」暴击后减少自身全部技能冷却。
//
// 【原文（work/device_lua_all/I18nData_Xls.lua，Skilloverview_lv1Desc_15002301 .. lv7Desc，七级逐字）】
//
//	对单体敌方目标造成 84.8% 攻击力的伤害，若触发暴击，则减少自身全部技能 1 回合冷却时间。
//	…（L2 89% / L3 93.3% / L4 97.5% / L5 106% / L6 114.5% / L7 127.2%，只换伤害百分比）
//
// 配表 JSON 的 lvNDesc 七级同构（数字两侧无空格）。⇒ 减速回合数**只从原文取**，
// 本文件不写任何技能系数；名单只是灰度开关（与 t178/t189/t201 同构）。
//
// 【边界（t213 §6.1 / t215 / t221 合同）】
//   - 只覆盖 15002301 这一个技能：不泛化到任何其它「暴击→效果」技能（15002302 追打、
//     15002303 友方减 CD 都因未知未证，本文件一行都不碰）；
//   - 复用**本次施放真实暴击结果**（engine_skill.go 段内那次唯一掷骰的产物），绝不二次掷骰；
//   - 一次施放至多触发一次（多段/多目标都只减一次），常规施放域（!isExtraAction）内生效，
//     额外行动（追击/反击/援助）不触发；
//   - 下界钳 0，不银行化（本就在 0 的槽不记欠账），不改 CP/行动条/目标池/tick；
//   - 原文缺失或条件歧义（同句多值、两通道冲突、数字非正）⇒ 保持旧行为（不减）；
//   - 回滚：把 critCooldownReductionSkills 置空（删除唯一一行）即完全恢复本任务之前的行为。

import (
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/pb"
	"server/skilltext"
)

// critCooldownReductionSkills 是「暴击 → 自身全部技能冷却 -N」的灰度名单（t221）。
//
// 为什么用名单而不是「凡原文含此句的技能都生效」：全表按措辞扫描本句会命中多个技能，
// 但其余技能的等级/时点/是否叠加都未核实；名单是本门唯一的启用面，置空即回滚。
var critCooldownReductionSkills = map[int32]bool{
	15002301: true, // 掌控卡罗琳 S1「光线裂解」（AG 10000023，skillPos=1，maxLevel=7，lvNCD 恒 0）
}

// critCooldownSentenceT221 是最小必要的原句模板。
//
// 逐字依据：I18n 原文「…，若触发暴击，则减少自身全部技能 1 回合冷却时间。」；
// 配表 JSON 同句但数字两侧无空格。两侧 \s* 同时兼容两条通道，[，,] 兼容全/半角逗号。
var critCooldownSentenceT221 = regexp.MustCompile("若触发暴击\\s*[，,]\\s*则减少自身全部技能\\s*([0-9]+)\\s*回合冷却时间")

// critCooldownCandidateTexts 返回该技能该等级可用的原文候选（已去标签、去重、保序）。
//
// 两条通道都是同一份真源：
//  1. I18n 未屏蔽原文 skilltext.DescFor —— **精确等级**（不用 DescForNear：超等级不得
//     借用别级数字，t194/t207 同纪律）；
//  2. 配表 JSON 的 lvNDesc（ActiveDescFor，精确等级优先）。
//
// 之所以要两条：玩家技能的 lvNDesc 只有约一半非空，而 15002301 两处都有；两处都给值时
// 由调用方交叉校验（值冲突即判歧义、保持旧行为）。
func critCooldownCandidateTexts(overviewID, level int32) []string {
	out := make([]string, 0, 2)
	seen := make(map[string]bool, 2)
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	if raw, ok := skilltext.DescFor(overviewID, level); ok {
		add(stripSkillTextTags(raw))
	}
	if mgr := config.GetConfigManager(); mgr != nil {
		if ov, ok := mgr.GetSkillOverview(overviewID); ok && ov != nil {
			// 超等级不得借用别级文案：ActiveDescFor 对 level 越界会回落到「<=n 的最大等级/
			// 最小等级」，那会让一个不存在的等级解析出真实数值。这里先按 MaxLevel 拦掉。
			if level <= ov.MaxLevel {
				add(stripSkillTextTags(ov.ActiveDescFor(level)))
			}
		}
	}
	return out
}

// critCooldownReductionFromTexts 是纯函数形态的解析核心：只吃「候选原文」，不读配表、不写缓存，
// 因此可以用合成文本直接验证歧义/缺失的判定（生产调用见 critCooldownReductionFromText）。
//
// 判定口径（任一不满足即 ok=false，调用方据此保持旧行为）：
//  1. 至少要有一条候选文本；
//  2. 同一段文本里该句只能出现**一次**（多次出现 ⇒ 歧义）；
//  3. N 必须是正整数；
//  4. 多条候选都命中时 N 必须相等（冲突 ⇒ 歧义）。
func critCooldownReductionFromTexts(texts []string) (int32, bool) {
	value := int32(-1)
	hit := false
	for _, text := range texts {
		matches := critCooldownSentenceT221.FindAllStringSubmatch(text, -1)
		if len(matches) == 0 {
			continue // 该通道没有这句（缺文案或措辞不同）⇒ 不据此判歧义
		}
		if len(matches) > 1 {
			return 0, false
		}
		n, err := strconv.Atoi(matches[0][1])
		if err != nil || n <= 0 {
			return 0, false
		}
		if hit && int32(n) != value {
			return 0, false
		}
		value = int32(n)
		hit = true
	}
	if !hit {
		return 0, false
	}
	return value, true
}

// critCooldownReductionFromText 从该技能该等级的原文解析「减少自身全部技能 N 回合冷却时间」的 N。
//
// 取值纪律：原文缺失（DescFor 无该等级）或任何歧义都返回 ok=false，调用方保持旧行为。
func critCooldownReductionFromText(overviewID, level int32) (int32, bool) {
	if overviewID <= 0 || level <= 0 {
		return 0, false
	}
	return critCooldownReductionFromTexts(critCooldownCandidateTexts(overviewID, level))
}

// applyCritCooldownReductionLocked 在常规施放结算末尾按「本次是否真实暴击」减少自身全部技能冷却。
//
// 调用点唯一：engine_skill.go 的 executeSkillInternal 中，常规冷却赋值（sk.CurrentCD =
// sk.Cooldown + 1）与硬编码 switch 之后、appendCastCooldownLocked 之前，且整段位于
// 非额外行动分支内 ⇒ 额外行动天然不触发。
//
// 语义（与 15002502/15021802 的 cdlist 写法同构）：
//   - 只对「本次确实发生了暴击」的施放生效（crit 由段内唯一那次掷骰决定，这里不再掷骰）；
//   - 自身全部技能 = actor.Skills 里全部非被动槽，**含本次施放槽**（X1：301 的 lvNCD 恒 0，
//     该槽数值上无变化；若将来配表给 301 冷却，这里同样会减 N）；
//   - 每个槽 -N 后钳到 0；本就在 0 的槽直接跳过（不产生负值、不银行化）；
//   - 只有**真的变了**的槽才进 6018 的 cdlist，且不重复（同 skillovid 已在队列里则跳过，
//     与 appendCastCooldownLocked 的去重口径一致），不会被后续 append 覆盖成旧值。
func (e *CombatEngine) applyCritCooldownReductionLocked(res *SkillExecutionResult, actor *CombatFighter, sk *CombatSkill, crit bool) {
	if e == nil || res == nil || actor == nil || sk == nil || !crit {
		return
	}
	// B03-G02(lane02) L02-08：15005802 持有者任一攻击暴击 → 全技能 CD-N（与 t221 同域互补）。
	e.b03L02HitoriUnitCDLocked(res, actor, crit)
	e.applyCritCooldownReductionSkillOnlyLocked(res, actor, sk, crit)
}

func (e *CombatEngine) applyCritCooldownReductionSkillOnlyLocked(res *SkillExecutionResult, actor *CombatFighter, sk *CombatSkill, crit bool) {
	if e == nil || res == nil || actor == nil || sk == nil || !crit {
		return
	}
	if sk.IsPassive || !critCooldownReductionSkills[sk.OverviewID] {
		return
	}
	n, ok := critCooldownReductionFromText(sk.OverviewID, sk.SkillLevel)
	if !ok || n <= 0 {
		return
	}
	changed := make(map[int32]bool, len(actor.Skills))
	slots := skillFWLiveFighterSlots(actor)
	for _, sIdx := range slots {
		slot := actor.Skills[sIdx]
		if slot == nil || slot.IsPassive || slot.CurrentCD <= 0 {
			continue
		}
		slot.CurrentCD -= n
		if slot.CurrentCD < 0 {
			slot.CurrentCD = 0
		}
		changed[slot.OverviewID] = true
	}
	if len(changed) == 0 {
		return
	}
	actor.SkillListPb = BuildSkillListPb(actor, e.Players, e.Enemies)
	for _, sIdx := range slots {
		slot := actor.Skills[sIdx]
		if slot == nil || slot.IsPassive || !changed[slot.OverviewID] {
			continue
		}
		if critCooldownAlreadyQueued(res, slot.OverviewID) {
			continue
		}
		res.CooldownUpdates = append(res.CooldownUpdates, critCooldownEntry(actor, slot))
	}
}

// critCooldownEntry 生成一条 cdlist 条目。
//
// **pos 语义（客户端真源，必须逐字对齐）**：6016/6018 的 cdlist 是「先按 side+pos 找行动者、
// 再按 skillovid 找技能」的两段式消费——CombatMainController.lua:907-918 与 :1249-1252 都是
//
//	local actor = (skillcdinfo.side and playerActorTable or enemyActorTable)[skillcdinfo.pos]
//	actor:RefreshSkill(skillcdinfo)   → CombatActorBase.lua:264-303 用 allSkillDict[skillovid] 命中
//
// ⇒ pos 必须是**行动者站位**，否则条目会落到旁边的单位身上被静默丢弃（该单位没有这个 skillovid，
// :266 的 fallback 又要求 inheritCD==1，301/302/303 都是 0）。
//
// 为什么不直接复用 actor.SkillListPb 里的条目：那一份的 Pos 是**技能槽位**（BuildSkillListPb，
// skills.go:334），只适合塞进单位包给 InitSkill 用（InitSkill 按 skillovid 建索引，不读 pos）。
// 本门是第一条「一次施放要下发多条同单位不同技能」的路径，直接复用会把 302/303 的条目挂到
// 站位 2/3 的友方身上。既有 15002502/15021802 的写法本批不动（见报告「未改/发现」）。
func critCooldownEntry(actor *CombatFighter, slot *CombatSkill) *pb.SkillInfoDataBag {
	lv := slot.SkillLevel
	if lv <= 0 {
		lv = 1
	}
	return &pb.SkillInfoDataBag{
		Side:      proto.String(string(actor.Side)),
		Pos:       proto.Int32(actor.Position),
		Skillovid: proto.Int32(slot.OverviewID),
		Cd:        proto.Int32(slot.CurrentCD),
		Skilllv:   proto.Int32(lv),
		Sumid:     proto.Int32(slot.SumID),
	}
}

// critCooldownAlreadyQueued 判断同一技能是否已经在本包的 cdlist 里（先到者优先：
// 15002502 击杀归零这类 cd=0 条目不会被本次减冷却覆盖）。
func critCooldownAlreadyQueued(res *SkillExecutionResult, overviewID int32) bool {
	for _, cd := range res.CooldownUpdates {
		if cd != nil && cd.Skillovid != nil && *cd.Skillovid == overviewID {
			return true
		}
	}
	return false
}
