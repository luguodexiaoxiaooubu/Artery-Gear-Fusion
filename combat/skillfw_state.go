package combat

import (
	"fmt"
	"sync"
)

// SkillFW state kernel — L4 独立战斗内存模型与唯一写门载体。
//
// 本文件组拥有新引擎唯一的战斗可变实例（SkillFWBattleState /
// SkillFWUnitState），与旧 CombatEngine / CombatFighter 及一切包级可变
// 全局变量完全隔离：只引用本包 SkillFW 值类型与标准库，不 import network，
// 不读写任何旧引擎字段。唯一状态变更入口是 SkillFWStateWriter 三方法
// （CommitCast / ApplyDelta / ResolveFatal，分别见 skillfw_commit.go /
// skillfw_delta.go / skillfw_fatal.go）与 SkillFWTickLifecycle
// （见 skillfw_lifecycle.go）。只读观察经 SkillFWUnitView 等拷贝视图进行，
// 调用方拿不到内部可变指针。
//
// 生命周期时钟口径与致命顺序遵循 state/STATE_CONTRACT.md §5/§7；未知策略
// （叠层上限、取整、同族跨 StateID 互顶、施加者已死递减）不造值，见
// IMPLEMENTATION_STATE.md “未知事项”节。

// SkillFWLifecyclePhase 生命周期推进相位。仅实现持有者时钟与全局回合末
// 时钟；施加者端时钟（需施加者已死递减口径，原版未证）显式不支持。
type SkillFWLifecyclePhase string

const (
	// SkillFWPhaseRoundEndSettle 回合末结算相：DOT/HOT 先于递减执行。
	SkillFWPhaseRoundEndSettle SkillFWLifecyclePhase = "round_end_settle"
	// SkillFWPhaseRoundEndTick 回合末递减相：Duration--、CD--、到期移除。
	SkillFWPhaseRoundEndTick SkillFWLifecyclePhase = "round_end_tick"
	// SkillFWPhaseOwnerTurnEnd 持有者回合结束相：作用域内单位时钟递减一次。
	SkillFWPhaseOwnerTurnEnd SkillFWLifecyclePhase = "owner_turn_end"
	// SkillFWPhaseOwnerTurnStart 持有者回合开始相：作用域内单位时钟递减一次。
	SkillFWPhaseOwnerTurnStart SkillFWLifecyclePhase = "owner_turn_start"
	// SkillFWPhaseWaveClear 换波清理相：清临时态与护盾，永久态保留。
	SkillFWPhaseWaveClear SkillFWLifecyclePhase = "wave_clear"
)

// SkillFWLifecycleOutcome 生命周期推进结果（只读统计 + 结构问题）。
type SkillFWLifecycleOutcome struct {
	Phase   SkillFWLifecyclePhase
	Ticked  int
	Expired int
	Settled int
	Issues  []SkillFWIssue
}

// SkillFWUnitState 新引擎单位可变实例。与 CombatFighter 无任何共享字段
// 或指针；挂身集合只收 SpaceBuffState，严禁塞入 BuffSever / BuffEffect。
type SkillFWUnitState struct {
	Ref     SkillFWActorRef
	TableID int32
	IsBoss  bool
	IsDead  bool

	HP               int32
	MaxHP            int32
	Shield           int32
	ShieldBuffBacked int32
	CP               int32
	BaseCP           int32
	Proceeding       float32

	CoreBroken     bool
	ActedThisRound bool
	SkillCD        map[int32]int32
	Statuses       []*SkillFWStatusInstance
}

// skillFWSlotKey 入场槽位（Side/Pos），Gen 序列按槽独立单调分配。
type skillFWSlotKey struct {
	Side int8
	Pos  int8
}

// skillFWIdemRecord 已落账的幂等记录：原始增量 + 当时判定结果。
type skillFWIdemRecord struct {
	Delta   SkillFWStateDelta
	Outcome SkillFWDeltaOutcome
}

// skillFWCommitRecord 已落账的费用提交：原始提交 + 当时判定结果。
type skillFWCommitRecord struct {
	Commit  SkillFWCastCommit
	Outcome SkillFWCommitOutcome
}

// SkillFWBattleState 新引擎战斗可变根实例。零值不可用，必须经
// SkillFWNewBattleState 构造；所有变更经写门方法串行执行（内含互斥）。
type SkillFWBattleState struct {
	mu            sync.Mutex
	battleID      int64
	round         int32
	wave          int32
	enemyKills    int32
	bossKills     int32
	supportEnergy int32
	units         map[SkillFWActorRef]*SkillFWUnitState
	genSeq        map[skillFWSlotKey]uint32
	idem          map[string]skillFWIdemRecord
	commits       map[uint64]skillFWCommitRecord
	castActors    map[uint64]SkillFWActorRef
	events        []SkillFWEventRecord
	eventSeq      int64
	snapSeq       uint64
	commandSeq    uint32
	buffApplySeq  uint64
}

// SkillFWBattleState 实现 L4 唯一写能力契约。
var _ SkillFWStateWriter = (*SkillFWBattleState)(nil)

// SkillFWNewBattleState 构造一场空战斗。单位须经 SkillFWAddUnit 逐个加入。
func SkillFWNewBattleState(battleID int64) *SkillFWBattleState {
	return &SkillFWBattleState{
		battleID:   battleID,
		units:      make(map[SkillFWActorRef]*SkillFWUnitState),
		genSeq:     make(map[skillFWSlotKey]uint32),
		idem:       make(map[string]skillFWIdemRecord),
		commits:    make(map[uint64]skillFWCommitRecord),
		castActors: make(map[uint64]SkillFWActorRef),
	}
}

// SkillFWAddUnit 加入一个单位。ref.Gen == 0 时按槽分配新世代（召唤 / 同位
// 重入 / 多波重建）；复活复用原 ref（Gen 不变），调用方传回原 ref 即可。
// 同一完整 ref 已存在时返回 false，不覆盖。
func (b *SkillFWBattleState) SkillFWAddUnit(ref SkillFWActorRef, maxHP, baseCP int32) (SkillFWActorRef, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	slot := skillFWSlotKey{Side: ref.Side, Pos: ref.Pos}
	if ref.Gen == 0 {
		b.genSeq[slot]++
		if b.genSeq[slot] == 0 {
			b.genSeq[slot] = 1
		}
		ref.Gen = b.genSeq[slot]
	} else if ref.Gen > b.genSeq[slot] {
		b.genSeq[slot] = ref.Gen
	}
	if _, dup := b.units[ref]; dup {
		return ref, false
	}
	if maxHP < 1 {
		maxHP = 1
	}
	if baseCP < 0 {
		baseCP = 0
	}
	b.units[ref] = &SkillFWUnitState{
		Ref:     ref,
		HP:      maxHP,
		MaxHP:   maxHP,
		CP:      baseCP,
		BaseCP:  baseCP,
		SkillCD: make(map[int32]int32),
	}
	return ref, true
}

// SkillFWNoteCastActor 绑定某 CastID 的费用归属单位。CommitCast 凭此把
// CastCommit 的费用行落到具体单位；未绑定时 CommitCast 只做一次性账记录
// （见 skillfw_commit.go）。绑定本身不扣费、不改状态。
func (b *SkillFWBattleState) SkillFWNoteCastActor(castID uint64, actor SkillFWActorRef) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.castActors[castID] = actor
}

// SkillFWUnitView 返回某单位的深拷贝只读视图。调用方修改返回值不影响
// 战斗内部状态；第二个返回值为 false 表示该 ref 不在场（含 Gen 已更替）。
func (b *SkillFWBattleState) SkillFWUnitView(ref SkillFWActorRef) (SkillFWUnitState, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, ok := b.units[ref]
	if !ok {
		return SkillFWUnitState{}, false
	}
	cp := *u
	cp.SkillCD = make(map[int32]int32, len(u.SkillCD))
	for k, v := range u.SkillCD {
		cp.SkillCD[k] = v
	}
	cp.Statuses = make([]*SkillFWStatusInstance, len(u.Statuses))
	for i, s := range u.Statuses {
		if s == nil {
			continue
		}
		dup := *s
		dup.Mods = append([]AttrModifier(nil), s.Mods...)
		cp.Statuses[i] = &dup
	}
	return cp, true
}

// SkillFWKillCounts 返回战斗累计击杀（敌方倒数 / 其中 Boss），跨波不清零。
func (b *SkillFWBattleState) SkillFWKillCounts() (enemy, boss int32) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.enemyKills, b.bossKills
}

// SkillFWEventCount 返回 L4 追加的死亡 / 复活事实事件数。重放命中不追加。
func (b *SkillFWBattleState) SkillFWEventCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.events)
}

// SkillFWSupportEnergy 返回战斗级支援能量池（CommitCast 支援费唯一扣减点）。
func (b *SkillFWBattleState) SkillFWSupportEnergy() int32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.supportEnergy
}

// SkillFWSetSupportEnergy 设定支援池初值（开战装配用，非战斗中费用口）。
func (b *SkillFWBattleState) SkillFWSetSupportEnergy(v int32) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if v < 0 {
		v = 0
	}
	b.supportEnergy = v
}

// skillFWBattleIdemString 幂等键规范串：全部键域参与，缺一即不同键。
func skillFWBattleIdemString(k SkillFWDeltaIdemKey) string {
	return fmt.Sprintf("%d|%d|%s|%s|%d|%d|%d|%d|%d|%d",
		k.BattleID, k.CastOrSettlementID, k.Scope,
		string(k.Effect.Skill.Space), k.Effect.Skill.ID, k.Effect.Skill.Level, k.Effect.Slot,
		k.InvocationID, int64(k.Target.Side)<<32|int64(k.Target.Pos)<<16|int64(k.Target.Gen), int64(k.BatchSeq))
}

// SkillFWHead 返回最新已签发的快照引用与命令序号（只读，不签发新引用）。
// 投影上下文的 Snapshot 来源；尚无写入时返回零值，调用方按零值处理。
func (b *SkillFWBattleState) SkillFWHead() (SkillFWSnapshotRef, uint32) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return SkillFWSnapshotRef{ID: b.snapSeq}, b.commandSeq
}

// skillFWNextSnapLocked 签发一个单调快照引用。调用方须已持锁。
func (b *SkillFWBattleState) skillFWNextSnapLocked() SkillFWSnapshotRef {
	b.snapSeq++
	return SkillFWSnapshotRef{ID: b.snapSeq}
}

// skillFWShieldBackedLocked 统计挂身盾背书总量。调用方须已持锁。
// 盾背书约定：EffectRef 为 {buffeffect, -1}（伪效果 -1 即盾，见核心契约
// 测试对 -1..-4 的合法性界定）的挂身态才计入背书；其余挂身态不碰盾账。
func skillFWShieldBackedLocked(u *SkillFWUnitState) int32 {
	var sum int32
	for _, s := range u.Statuses {
		sum = boundedHP(int64(sum) + int64(boundedHP(statusShieldAmount(s))))
	}
	return sum
}

// skillFWSyncShieldLocked 重算盾背书字段。不变量由各更新点以增量维护
// （Shield 总量变化与背书总量变化同步），本函数只按挂身态重算背书，
// 不调整总量。调用方须已持锁。
func (b *SkillFWBattleState) skillFWSyncShieldLocked(u *SkillFWUnitState) {
	u.ShieldBuffBacked = skillFWShieldBackedLocked(u)
}
