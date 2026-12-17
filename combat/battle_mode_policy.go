package combat

// BattleModePolicy centralizes mode-specific combat rules derived from EnumBattle (BattleType).
//
// Original client/config distinctions preserved verbatim:
//   - IsPVP: true PVP modes ({6=arena, 15=GuildGvg, 18=Rta}) for anti-PVP skill clauses (e.g. 15402603).
//     Trail (7) and BattleID==23999999 fallback are NOT treated as IsPVP.
//   - IsExercise: exercise modes ({6=arena, 7=trail, 15=GuildGvg, 18=Rta}) where 1217 侵染武装 is disabled
//     (Help_content_100601). CombatEngine.isExerciseBattle() also preserves the BattleID==23999999 fallback.
//   - SuppressesArenaFieldRule: RTA live (18) suppresses Arena airstrike field rules even on BattleID 23999999.
//   - WireStartType: 6014 BattleStartPush wire type (0..4 preserved verbatim; others mapped to 1 for BattleBorn).
type BattleModePolicy struct {
	BattleType               int32
	WireStartType            int32
	IsPVP                    bool
	IsExercise               bool
	SuppressesArenaFieldRule bool
}

const (
	battleTypeArena    int32 = 6                     // EnumBattle.arena（演习）
	battleTypeTrail    int32 = T68ExerciseBattleType // 7: EnumBattle.trail（体验/演习）
	battleTypeGuildGVG int32 = 15                    // EnumBattle.GuildGvg（联合演习/公会战）
	battleTypeRTA      int32 = 18                    // EnumBattle.Rta（实时演习）
)

// BattleModePolicyFor returns the static combat mode policy for a given EnumBattle BattleType.
func BattleModePolicyFor(t int32) BattleModePolicy {
	wireType := int32(1) // EnumBattle.main：标准 PVE 出生语义
	if t >= 0 && t <= 4 {
		wireType = t
	}
	p := BattleModePolicy{
		BattleType:    t,
		WireStartType: wireType,
	}
	switch t {
	case battleTypeArena, battleTypeGuildGVG:
		p.IsPVP = true
		p.IsExercise = true
	case battleTypeRTA:
		p.IsPVP = true
		p.IsExercise = true
		p.SuppressesArenaFieldRule = true
	case battleTypeTrail:
		p.IsExercise = true
	}
	return p
}

// modePolicy returns the BattleModePolicy for e's BattleType.
func (e *CombatEngine) modePolicy() BattleModePolicy {
	if e == nil {
		return BattleModePolicyFor(0)
	}
	return BattleModePolicyFor(e.BattleType)
}

// isExerciseBattle reports whether e is an exercise/PVP battle where 1217 侵染武装
// does not take effect (Help_content_100601: "在各类演习玩法中不会生效").
// Keeps both BattleType ∈ {6, 7, 15, 18} and BattleID == 23999999 fallback semantics.
func (e *CombatEngine) isExerciseBattle() bool {
	if e == nil {
		return false
	}
	return e.modePolicy().IsExercise || e.BattleID == arenaBattleIDDefault
}
