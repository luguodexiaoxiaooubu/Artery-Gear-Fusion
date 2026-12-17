package combat

import (
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// combatEnvSwitch caches an environment feature toggle with zero hot-path syscalls in production
// (`sync.Once` + `atomic.Bool`), while reading `os.Getenv` live under `go test` (`testing.Testing()`)
// so all `t.Setenv` / `os.Setenv` tests (including mid-test dynamic toggling) remain 100% compatible.
type combatEnvSwitch struct {
	key   string
	parse func(raw string) bool
	once  sync.Once
	val   atomic.Bool
}

func (s *combatEnvSwitch) enabled() bool {
	if testing.Testing() {
		return s.parse(os.Getenv(s.key))
	}
	return s.enabledCached()
}

func (s *combatEnvSwitch) enabledCached() bool {
	s.once.Do(func() {
		s.val.Store(s.parse(os.Getenv(s.key)))
	})
	return s.val.Load()
}

func parseEnvDefaultOn(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "0", "false", "no", "off", "n", "disable", "disabled":
		return false
	}
	return true
}

func parseEnvExplicitOn(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

func parseEnvT35CPThreshold(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "1", "true", "on", "yes":
		return true
	case "0", "false", "off", "no", "disable", "disabled":
		return false
	}
	// 拼错值或其它杂值：按默认开处理（与「未设置」同路），并在日志留痕便于排查。
	log.Printf("[B03L03] %s=%q 非已知取值，按默认（开）处理", t35CPThresholdEnvKey, raw)
	return true
}

func parseEnvT35PomoPush(raw string) bool {
	switch raw {
	case "1", "true", "TRUE", "on", "ON":
		return true
	}
	return false
}

var (
	envSwitchT35CPThreshold   = &combatEnvSwitch{key: t35CPThresholdEnvKey, parse: parseEnvT35CPThreshold}
	envSwitchFormSplit2701    = &combatEnvSwitch{key: FormSplitEnvKey, parse: parseEnvDefaultOn}
	envSwitchGaugeCooldown113 = &combatEnvSwitch{key: t113SwitchEnv, parse: parseEnvDefaultOn}
	envSwitchGaugePush103     = &combatEnvSwitch{key: t103GaugePushSwitchEnv, parse: parseEnvDefaultOn}
	envSwitchStatScaleText    = &combatEnvSwitch{key: t103StatScaleOffEnv, parse: parseEnvDefaultOn}
	envSwitchSpeedBonus       = &combatEnvSwitch{key: t184SpeedBonusSwitchEnv, parse: parseEnvExplicitOn}
	envSwitchTargetHPMix      = &combatEnvSwitch{key: t103TargetHPMixSwitchEnv, parse: parseEnvDefaultOn}
	envSwitchT31DeHeal        = &combatEnvSwitch{key: T31DeHealEnvKey, parse: parseEnvExplicitOn}
	envSwitchT35PomoPush      = &combatEnvSwitch{key: "AGF_T35_POMO_PUSH", parse: parseEnvT35PomoPush}
)
