package skilltext

// t103：技能文案「…造成…伤害，推进自身 N% 行动条」的**严格**原文消费。
//
// 【为什么需要】t108 精读确认：15000301 L1–L6 原文分别是「对单体敌方目标造成 116.6%/122.4%/
// 122.4%/134.1%/134.1%/151.6% 攻击力的伤害，推进自身 8%/8%/11%/11%/15%/15% 行动条」，
// 而冻结源里**没有任何非测试代码引用该技能 id**，也没有从 lvNDesc 抽行动条百分比的通用
// parser ⇒ 这是「原文写明、生产缺机制」，不是「证据不足」。
//
// 【量纲已确证】combat/engine_timeline.go:216-246 addProceedingLocked(actor, amount
// float32) 直接 actor.Proceeding += amount 并钳到 [0,1]（满条 = 1.0，与自然跑条同一量纲）；
// 下发走 proceedingEffectID=51158241（buffeffectData 里 beInfluence==1 的行），客户端
// CombatActorBase.lua:1403-1404 按 beInfluence==1 读 parameter1 并**直接设为绝对**
// self.proceeding。⇒ 「N% 行动条」= amount = N/100。
//
// 【t136 F2】新增 B 序「推进自身行动条 N%」（15005302 金辉普照 L1–L6:25%，后段烧伤
// 概率不管辖推进段）与可选「的」（推进自身 N% 的行动条），严格门不变：
//   - 同句必须同时含「造成」与「伤害」（本技能自身效果，不是被动/触发段）；
//   - 效果段禁 最多/至多/上限/每、概率/随机、存在/成功/具名「、条件词（strip 后）；
//   - F1 上下文继承（t113ScopeBlocked）：前段条件词（成功/若/使用…后/每…）辖域覆盖
//     其后各段 ⇒ 该句跳过（它句独立判定）；后段条件词仅在其引用 gauge 效果（翻倍类，如 15004201）
//     时回溯管辖；后段它效果的条件（如金辉普照烧伤概率）不连坐；
//   - 同一文本出现两个不同百分比 ⇒ 歧义 ⇒ 整行不接管；
//   - 百分比必须在 (0,100]；
//   - 精确等级：Lookup（不 Near），超等级/无文案直接不可用。
//
// 未写明的细节（例如「未命中目标时是否仍推进」）不在本文件伪造：它由调用点固定为
// 「常规行动施放完成即推进」，且额外行动（追击/援助/反击）走独立判定域，见 combat 侧。

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// t103SelfPushRe 「推进自身 N% (的)行动条」（允许「自身」与数字之间的空格与可选「的」）。
var t103SelfPushRe = regexp.MustCompile("推进自身\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*(?:的\\s*)?行动条")

// t103SelfPushReB 「推进自身(的)行动条 N%」（F2 B 序，15005302 类）。
var t103SelfPushReB = regexp.MustCompile("推进自身\\s*(的\\s*)?行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")

var t103SelfPushCache sync.Map

// SelfGaugePushFor 返回该技能该等级原文里**明确、无条件、同句攻击伤害**的
// 「推进自身 N% 行动条」比例（0.08 = 8%）。ok=false 时调用方必须保持现状。
func SelfGaugePushFor(ovID, level int32) (float64, bool) {
	if ovID <= 0 || level <= 0 {
		return 0, false
	}
	key := int64(ovID)*100 + int64(level%100)
	if v, ok := t103SelfPushCache.Load(key); ok {
		r := v.(t103SelfPushResult)
		return r.pct, r.ok
	}
	pct, ok := t103SelfPushParse(ovID, level)
	t103SelfPushCache.Store(key, t103SelfPushResult{pct: pct, ok: ok})
	return pct, ok
}

type t103SelfPushResult struct {
	pct float64
	ok  bool
}

// ResetSelfGaugePushCacheForTest 清空缓存（测试切换文案时用）。
func ResetSelfGaugePushCacheForTest() {
	t103SelfPushCache.Range(func(k, _ any) bool {
		t103SelfPushCache.Delete(k)
		return true
	})
}

// statSentenceHasSelfEffect 判断该句是否含「本技能自身效果」子句（伤害或治疗）。
// 只用于 t103 的句级前置门；条件/概率/封顶仍由 t113SegCond / t113SegHasGaugeCap /
// t113ScopeBlocked 等既有守卫判定，不放宽任何守卫。
func statSentenceHasSelfEffect(sent string) bool {
	if strings.Contains(sent, "伤害") && (strings.Contains(sent, "造成") || strings.Contains(sent, "攻击力")) {
		return true
	}
	if strings.Contains(sent, "生命值") && (strings.Contains(sent, "恢复") || strings.Contains(sent, "回复")) {
		return true
	}
	return false
}

// t103StandaloneSelfPushRe 匹配主动首段内紧跟主效果句后的纯独立无条件自推句
// （如 15401304「…造成〈禁制结界〉状态，持续 2 回合。推进自身行动条 30% 。」），
// 严格排除含并列友方推进或条件修饰的句子（如 15100112）。
var t103StandaloneSelfPushRe = regexp.MustCompile(`^推进自身(?:\s*(?:的\s*)?行动条\s*[0-9]+(?:\.[0-9]+)?\s*%|\s*[0-9]+(?:\.[0-9]+)?\s*%\s*(?:的\s*)?行动条)$`)

// t103StandaloneSelfPushIDs 显式收窄跨句独立自推白名单：全库匹配该句型的 8 个 ID 中，
// 15000684（skills_bulk_part01_full_verified）、15014311..14（skillall_part01_rules）、
// 15980336/37（skills_full_mod_part04）均已在 combat 侧持有独立自推规则（无 Replaces），
// 仅 15401304（眼镜晓美焰觉醒 S3）缺失规则，故按白名单放行以杜绝双倍自推。
var t103StandaloneSelfPushIDs = map[int32]bool{
	15401304: true,
}

func t103SelfPushParse(ovID, level int32) (float64, bool) {
	raw, ok := DefaultDescTable().Lookup(ovID, level)
	if !ok || strings.TrimSpace(raw) == "" {
		return 0, false
	}
	text := StripMarkup(raw)
	activePara := text
	if nl := strings.IndexByte(activePara, '\n'); nl >= 0 {
		activePara = activePara[:nl]
	}
	// B-P1-03：过滤掉附带在主动正文换行后的反击子技能定义段（「…」：，如 15012003「接替战斗」反击子技能）与被动段，
	// 防止子技能推条泄漏到主主动技能；同时保留 15005302「金辉普照」等本体即为「…」：的追击技能。
	hasCounterSubSkill := strings.Contains(activePara, "进行反击")
	var activeOnlyLines []string
	for lineIdx, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "被动能力") || strings.HasPrefix(trimmed, "获得被动") ||
			strings.HasPrefix(trimmed, "被动：") || strings.HasPrefix(trimmed, "被动:") {
			break
		}
		if lineIdx > 0 && hasCounterSubSkill {
			compact := strings.ReplaceAll(trimmed, " ", "")
			if strings.HasPrefix(compact, "「") && (strings.Contains(compact, "」：") || strings.Contains(compact, "」:")) {
				continue
			}
		}
		activeOnlyLines = append(activeOnlyLines, trimmed)
	}
	filteredText := strings.Join(activeOnlyLines, "\n")
	activeSents := statSplitSentences(activePara)
	activeHasSelfEffect := false
	for _, s := range activeSents {
		if statSentenceHasSelfEffect(s) {
			activeHasSelfEffect = true
			break
		}
	}
	found := 0
	pct := 0.0
sentLoop:
	for idx, sent := range statSplitSentences(filteredText) {
		// t16(H4)：15010003「…为全体己方目标恢复 35% 自身最大生命值的血量，推进自身行动条 50%，
		// 推进其他友军行动条 15%」——同一句的自我效果是**治疗**而不是伤害，旧门「必须同句含造成+伤害」
		// 把整句跳过（实测 SelfGaugePushFor ok=false）。放宽为「同句含自我效果」：造成+伤害 或 恢复+生命值。
		// 补充：白名单内主动首段若前文已有明确自身效果句，紧随其后的纯独立无条件「推进自身行动条 N%」句
		// （15401304）同样允许通过；概率/条件/封顶守卫一律保留。
		standaloneActivePush := t103StandaloneSelfPushIDs[ovID] && activeHasSelfEffect && idx < len(activeSents) && t103StandaloneSelfPushRe.MatchString(strings.TrimSpace(sent))
		if !statSentenceHasSelfEffect(sent) && !standaloneActivePush {
			continue
		}
		res := []struct {
			re *regexp.Regexp
			vi int
		}{
			{t103SelfPushRe, 1},
			{t103SelfPushReB, 2},
		}
		for _, rr := range res {
			for _, m := range rr.re.FindAllStringSubmatch(sent, -1) {
				seg := statSegmentAt(sent, m[0])
				if t113SegHasGaugeCap(seg) || t113SegCond(seg) {
					return 0, false
				}
				if t113ScopeBlocked(sent, m[0], "self") {
					continue sentLoop
				}
				v, err := strconv.ParseFloat(m[rr.vi], 64)
				if err != nil || v <= 0 || v > 100 {
					return 0, false
				}
				if found > 0 && v != pct {
					return 0, false
				}
				pct = v
				found++
			}
		}
	}
	if found == 0 {
		return 0, false
	}
	return pct / 100.0, true
}
