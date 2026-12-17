package combat

// t235：6018 cdlist 条目的 `pos` 必须是**行动者站位**，而不是技能槽位键。
//
// 缺陷（t233 实测 / t234 合同，已证实）：15002502 击杀归零、15021802 友方归零、
// 以及 appendCastCooldownLocked（每次常规施法）三处都直接复用 BuildSkillListPb 的条目，
// 而那份条目的 Pos 是**技能槽位键**（skills.go:334，6014/6016 单位包语义）。
// 客户端消费 6018 cdlist 是两段式：
//
//	CombatMainController.lua:907-918（准备阶段）/ :1249-1252（回合末）
//	local actor = (side and playerActorTable or enemyActorTable)[skillinfo.pos]
//	actor:RefreshSkill(skillinfo)   -- CombatActorBase.lua:264-303 再按 skillovid 命中技能
//
// 而 playerActorTable 的键是 indexposition（CombatMainController.lua:409/500）⇒ pos 必须是站位。
// 槽位≠站位时旧条目会落到**隔壁单位**身上：那个单位没有这个 skillovid，
// RefreshSkill:266-285 的 fallback 又要求 inheritCD==1 且 skillPos==收到的 pos ⇒ 静默丢弃；
// 若恰好有技能满足该 fallback，则会把它写成错误的 cd（§未证）。
//
// 修复范围（本文件 + engine_skill.go 三个写点）：只换「条目怎么造」，不改任何数值口径。
//   - 新增本文件的 buildCdlistEntry：字段与 BuildSkillListPb 的对应条目逐项相同
//     （Side / SkillOvID / CD / SkillLv / SumID / Marklist），**唯一差别**是 Pos = f.Position。
//   - BuildSkillListPb 原样保留（6014/6016 单位包的真源，pos=槽位语义不动）。
//   - 每处都现场新建对象，不原地改 SkillListPb 里的共享条目（避免浅拷贝副作用）。
//   - t221 暴击减冷却门（crit_cd_t213.go 的 critCooldownEntry）本来就取 actor.Position，
//     本任务不改它；它缺 Marklist 是既有事实（RefreshSkill 不读该字段），另记不顺手改。
//   - cdlist 的 skillovid 去重语义（appendCastCooldownLocked:1207-1211）一字未动。
//   - 无环境开关：这是把「一个字段取错来源」改成取正确来源，不是行为灰度。
//     同一字段两套语义比缺陷更难维护（t234 §5 同意）。
//
// 不在本文件处理（保持未知，不顺手重构）：
//   - 敌方侧（enemyActorTable[pos]）同构缺陷未实测，按代码同构推断。
//   - inheritCD==1 被 fallback 命中后「把 cd 写到无关单位」的错误数值路径未在客户端实测。
//   - 「同一 skillovid 出现在两个单位/两个槽的同一包」去重键只含 skillovid 的合并语义未构造场景。
//   - 真机/多波次未验证（本任务不用真机）。

import (
	"google.golang.org/protobuf/proto"

	"server/pb"
)

// buildCdlistEntry 生成一条 6018 cdlist 条目。
//
// 字段与 BuildSkillListPb（skills.go:332-340）对同一槽位生成的条目逐项相同：
// Side=作用于该条目的单位侧、SkillOvID=技能 overview id、CD=该技能当前冷却、
// SkillLv=配表等级（<=0 归一为 1）、SumID=装配 sum、Marklist=TargetMarkList；
// **唯一差别**是 Pos 取 f.Position（行动者站位），而不是技能槽位键。
//
// 返回 nil 表示「不该为这次调用生成条目」：参数非法，或 sk 不是 f 的槽位技能。
// 后者是在保持旧行为——BuildSkillListPb 只产出 f.Skills 里的槽位条目，
// 由 overview id 现解析出来的合成技能（engine_skill.go:138-147 的 skillIdx>10000000 分支）
// 本来就不在技能列表里，凭空补一条会往客户端并不持有的 skillovid 上刷冷却，
// 反而更容易踩 RefreshSkill 的 inheritCD==1 fallback（§未证第 2 条）。
func buildCdlistEntry(f *CombatFighter, sk *CombatSkill, players, enemies map[int32]*CombatFighter) *pb.SkillInfoDataBag {
	if f == nil || sk == nil || !ownsSkillSlot(f, sk) {
		return nil
	}
	lv := sk.SkillLevel
	if lv <= 0 {
		lv = 1
	}
	return &pb.SkillInfoDataBag{
		Side:      proto.String(string(f.Side)),
		Pos:       proto.Int32(f.Position), // ← 与 BuildSkillListPb 的唯一差别（那里是技能槽位键）
		Skillovid: proto.Int32(sk.OverviewID),
		Cd:        proto.Int32(sk.CurrentCD),
		Skilllv:   proto.Int32(lv),
		Sumid:     proto.Int32(effectiveSkillListSumID(f, sk)),
		Marklist:  TargetMarkList(sk, f.Side, f.Position, players, enemies),
	}
}

// ownsSkillSlot 判断 sk 是否是 f 的槽位技能（指针同一性）。
// 用指针而不是 overview id：同一位单位可能有两个槽配同一 overview（本任务不裁决该场景），
// 指针判断与 BuildSkillListPb 的产出集合严格一致。
func ownsSkillSlot(f *CombatFighter, sk *CombatSkill) bool {
	if f == nil || sk == nil {
		return false
	}
	for _, slotSkill := range f.Skills {
		if slotSkill == sk {
			return true
		}
	}
	return false
}
