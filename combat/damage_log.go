package combat

// t225：逐次伤害日志（[DMG]）。
//
// 目的：日志能回答「这一下打了多少、由哪些部分构成」，而不是只有结算面板上的
// 一个总数。每发生一次 HP 变动就写一行，字段全部来自引擎里真实参与运算的量：
//
//	atk        EffectiveAtk（基础攻击 + 特殊生命/防御加成，乘速度加成项）
//	mul        技能总倍率 = 槽位基准倍率 × 等级增伤系数（SkillDamageMultiplier）
//	rates      配表 SkillsSeg 段百分比（客户端切跳字用的同一组数）
//	crit       逐段暴击倍率（1.000 = 未暴击；>1 = 该段暴击）
//	def        目标 EffectiveDef（已含专武贯穿衰减）
//	mit        防御减免后的乘数 = 1 - def/(def+500)（标记已乘入 1.15）
//	mark       是否命中「受到伤害增加15%」标记
//	seg        逐段实发伤害（末段轧差）
//	raw        Σ段（专武追加/猫球加成/减伤之前的基准值）
//	weapon/supercat/reduce/dmgred  四个后置乘区的落点值（括号内为该步增量）
//	shield     护盾吸收量（吸收后余量才进 HP）
//	hp         结算前后 HP；loss 实际扣血
//	reflect    反伤回弹给攻击者的伤害
//
// 开关：环境变量 AGF_LOG_DAMAGE=0/false/off/no 关闭，默认开启。
// 关闭时只做一次环境变量判断，不产生任何字符串拼接开销。

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
)

var (
	damageLogEnvOnce sync.Once
	damageLogEnvOn   = true

	damageLogMu   sync.Mutex
	damageLogSink = func(line string) { log.Println(line) }
)

// damageLogEnabled 报告是否输出 [DMG] 行（默认开启）。
func damageLogEnabled() bool {
	damageLogEnvOnce.Do(func() {
		switch strings.ToLower(strings.TrimSpace(os.Getenv("AGF_LOG_DAMAGE"))) {
		case "0", "false", "off", "no", "n":
			damageLogEnvOn = false
		}
	})
	return damageLogEnvOn
}

// setDamageLogSink 仅供测试替换输出端（返回还原函数）。
func setDamageLogSink(fn func(string)) func() {
	damageLogMu.Lock()
	old := damageLogSink
	if fn != nil {
		damageLogSink = fn
	}
	damageLogMu.Unlock()
	return func() {
		damageLogMu.Lock()
		damageLogSink = old
		damageLogMu.Unlock()
	}
}

func emitDamageLine(line string) {
	damageLogMu.Lock()
	sink := damageLogSink
	damageLogMu.Unlock()
	sink(line)
}

// damageTrace 是一次伤害/治疗结算的成分快照。
type damageTrace struct {
	Engine *CombatEngine
	Source string // skill / reflect / weapon / special / dot / heal / regen
	Actor  *CombatFighter
	Target *CombatFighter
	Skill  *CombatSkill
	BuffID int32 // dot/heal 的 buff EffectID（其余为 0）

	DmgType    int32
	BaseAtk    int64
	SkillMul   float64
	Rates      []float64
	CritMuls   []float64
	SegVals    []int32
	Def        int32
	Mitigation float64
	Marked     bool

	Raw            int32
	AfterWeapon    int32
	AfterSuperCat  int32
	AfterReduce    int32
	AfterDmgReduce int32
	Invincible     bool
	Dodged         bool
	ShieldAbsorb   int32

	HpBefore      int32
	HpAfter       int32
	Reflected     int32
	Heal          bool
	requestedHeal int32
}

func fighterTag(f *CombatFighter) string {
	if f == nil {
		return "nil"
	}
	side := "P"
	if f.Side == SideEnemy {
		side = "E"
	}
	name := strings.ReplaceAll(strings.TrimSpace(f.Name), " ", "_")
	if name == "" {
		return fmt.Sprintf("%s%d#%d[Lv%d]", side, f.Position, f.ID, f.Level)
	}
	return fmt.Sprintf("%s%d#%d[%s/Lv%d]", side, f.Position, f.ID, name, f.Level)
}

func skillTag(sk *CombatSkill) string {
	if sk == nil {
		return "sk=nil"
	}
	name := strings.ReplaceAll(strings.TrimSpace(sk.Name), " ", "_")
	if name == "" {
		return fmt.Sprintf("sk=%d[lv%d]", sk.OverviewID, sk.SkillLevel)
	}
	return fmt.Sprintf("sk=%d[%s/lv%d]", sk.OverviewID, name, sk.SkillLevel)
}

func fmtF(v float64) string {
	return strconv.FormatFloat(v, 'f', 3, 64)
}

func fmtFloats(vs []float64) string {
	parts := make([]string, 0, len(vs))
	for _, v := range vs {
		parts = append(parts, fmtF(v))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func fmtInts(vs []int32) string {
	parts := make([]string, 0, len(vs))
	for _, v := range vs {
		parts = append(parts, strconv.FormatInt(int64(v), 10))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func deltaStr(v, base int32) string {
	return fmt.Sprintf("%+d", v-base)
}

// emit 输出一行 [DMG]（关闭时不产生任何输出）。
func (t damageTrace) emit() {
	if t.Engine != nil && t.Engine.shadowSim {
		return
	}
	t.observe()
	if !damageLogEnabled() {
		return
	}
	var b strings.Builder
	b.WriteString("[DMG]")
	if e := t.Engine; e != nil {
		hasPeer := e.PeerUID > 0 && e.PeerUID != e.UID
		if e.SessionID != "" {
			if hasPeer {
				fmt.Fprintf(&b, " uid=%d peer_uid=%d sid=%s battle=%d w=%d/%d r=%d", e.UID, e.PeerUID, e.SessionID, e.BattleID, e.Wave, e.TotalWave, e.Round)
			} else {
				fmt.Fprintf(&b, " uid=%d sid=%s battle=%d w=%d/%d r=%d", e.UID, e.SessionID, e.BattleID, e.Wave, e.TotalWave, e.Round)
			}
		} else if hasPeer {
			fmt.Fprintf(&b, " uid=%d peer_uid=%d battle=%d w=%d/%d r=%d", e.UID, e.PeerUID, e.BattleID, e.Wave, e.TotalWave, e.Round)
		} else {
			fmt.Fprintf(&b, " uid=%d battle=%d w=%d/%d r=%d", e.UID, e.BattleID, e.Wave, e.TotalWave, e.Round)
		}
	}
	fmt.Fprintf(&b, " src=%s actor=%s target=%s", t.Source, fighterTag(t.Actor), fighterTag(t.Target))
	if t.DmgType > 0 {
		fmt.Fprintf(&b, " type=%d", t.DmgType)
	}
	if t.Source == "dot" || t.Source == "heal" || t.Source == "regen" {
		fmt.Fprintf(&b, " buff=%d", t.BuffID)
	}
	if t.Skill != nil {
		b.WriteString(" " + skillTag(t.Skill))
	}
	if t.BaseAtk > 0 {
		fmt.Fprintf(&b, " atk=%d mul=%s", t.BaseAtk, fmtF(t.SkillMul))
		if len(t.Rates) > 0 {
			fmt.Fprintf(&b, " rates=%s", fmtFloats(t.Rates))
		}
		if len(t.CritMuls) > 0 {
			fmt.Fprintf(&b, " crit=%s", fmtFloats(t.CritMuls))
		}
	}
	if t.Def > 0 || t.Mitigation > 0 {
		fmt.Fprintf(&b, " def=%d mit=%s mark=%t", t.Def, fmtF(t.Mitigation), t.Marked)
	}
	if t.Heal {
		fmt.Fprintf(&b, " | heal=%d hp=%d->%d", t.HpAfter-t.HpBefore, t.HpBefore, t.HpAfter)
		emitDamageLine(b.String())
		return
	}
	if len(t.SegVals) > 0 {
		fmt.Fprintf(&b, " | seg=%s raw=%d", fmtInts(t.SegVals), t.Raw)
	}
	if t.AfterWeapon != 0 || t.AfterSuperCat != 0 || t.AfterReduce != 0 || t.AfterDmgReduce != 0 {
		fmt.Fprintf(&b, " weapon=%d(%s) supercat=%d(%s) reduce=%d(%s) dmgred=%d(%s)",
			t.AfterWeapon, deltaStr(t.AfterWeapon, t.Raw),
			t.AfterSuperCat, deltaStr(t.AfterSuperCat, t.AfterWeapon),
			t.AfterReduce, deltaStr(t.AfterReduce, t.AfterSuperCat),
			t.AfterDmgReduce, deltaStr(t.AfterDmgReduce, t.AfterReduce))
	}
	if t.Invincible {
		b.WriteString(" invincible=true")
	}
	if t.Dodged {
		b.WriteString(" dodged=true")
	}
	loss := t.HpBefore - t.HpAfter
	fmt.Fprintf(&b, " | shield=%d hp=%d->%d loss=%d", t.ShieldAbsorb, t.HpBefore, t.HpAfter, loss)
	if t.Reflected > 0 {
		fmt.Fprintf(&b, " reflect=%d", t.Reflected)
	}
	if t.Target != nil && t.Target.IsDead {
		b.WriteString(" dead=true")
	}
	emitDamageLine(b.String())
}
