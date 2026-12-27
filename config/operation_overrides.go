package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	operationKindPool      = "pool"
	operationKindActivity  = "activity"
	operationKindWorldBoss = "worldboss"

	operationModeAuto   = "auto"
	operationModeOpen   = "open"
	operationModeClosed = "closed"

	operationLegacyOverridesVersion = 1
	operationOverridesVersion       = 2
	operationMaxUnixSeconds         = int64(2147483647)
	operationRevisionTimeShift      = 32
)

// OperationSchedule is the authoritative GM schedule for one pool or activity.
// A zero boundary means no boundary for that side of the window.
type OperationSchedule struct {
	Enabled   bool  `json:"enabled"`
	StartTime int64 `json:"startTime"`
	EndTime   int64 `json:"endTime"`
	BossID    int32 `json:"bossId,omitempty"`
}

type operationOverrideKey struct {
	kind string
	id   int32
}

type operationOverridesEnvelope struct {
	Version     int             `json:"version"`
	Pools       json.RawMessage `json:"pools,omitempty"`
	Activities  json.RawMessage `json:"activities,omitempty"`
	WorldBosses json.RawMessage `json:"worldBosses,omitempty"`
	LegacyModes json.RawMessage `json:"legacyModes,omitempty"`
	FleetPlan   json.RawMessage `json:"fleetPlan,omitempty"`
	FleetSupply json.RawMessage `json:"fleetSupply,omitempty"`
	RTA         json.RawMessage `json:"rta,omitempty"`
}

type operationOverridesDocument struct {
	Version     int                           `json:"version"`
	Pools       map[int32]OperationSchedule   `json:"pools,omitempty"`
	Activities  map[int32]OperationSchedule   `json:"activities,omitempty"`
	WorldBosses map[int32]OperationSchedule   `json:"worldBosses,omitempty"`
	LegacyModes *operationLegacyModesDocument `json:"legacyModes,omitempty"`
	FleetPlan   *FleetPlanOverride            `json:"fleetPlan,omitempty"`
	FleetSupply *FleetSupplyOverride          `json:"fleetSupply,omitempty"`
	RTA         *RTAOperationOverride         `json:"rta,omitempty"`
}

type operationLegacyModesDocument struct {
	Pools       map[int32]string `json:"pools,omitempty"`
	Activities  map[int32]string `json:"activities,omitempty"`
	WorldBosses map[int32]string `json:"worldBosses,omitempty"`
}

type operationLoadState struct {
	schedules   map[operationOverrideKey]OperationSchedule
	modes       map[operationOverrideKey]string
	fleetPlan   *FleetPlanOverride
	fleetSupply *FleetSupplyOverride
	rta         *RTAOperationOverride
	needsWrite  bool
}

var writeOperationOverrides = writeOperationOverridesAtomic

// LoadOperationOverrides loads and, when necessary, atomically migrates the GM
// operation document. The first load captures every known pool and activity's
// original window as the GM snapshot. A partial migration is never published.
func (m *ConfigManager) LoadOperationOverrides(path string) error {
	if m == nil {
		return errors.New("config manager is nil")
	}
	cleanPath := filepath.Clean(path)
	if path == "" || cleanPath == "." {
		return errors.New("operation overrides path is empty")
	}

	m.operationMu.Lock()
	defer m.operationMu.Unlock()

	defaults := m.captureOperationDefaults()
	state, err := m.readOperationOverrides(cleanPath, defaults)
	if err != nil {
		return err
	}
	if state.needsWrite {
		if err := persistOperationOverrides(cleanPath, state.modes, state.schedules, state.fleetPlan, state.fleetSupply, state.rta); err != nil {
			return err
		}
	}

	m.operationPath = cleanPath
	m.operationLoaded = true
	m.operationModes = state.modes
	m.operationSchedules = state.schedules
	m.operationFleetPlanOverride = cloneFleetPlanOverride(state.fleetPlan)
	m.operationFleetSupplyOverride = cloneFleetSupplyOverride(state.fleetSupply)
	m.operationRTAOverride = cloneRTAOperationOverride(state.rta)
	if state.fleetPlan == nil && state.fleetSupply == nil {
		m.operationFleetPlanRevision = 0
	}
	if state.rta == nil {
		m.operationRTARevision = 0
	}
	m.operationRevision++
	return nil
}

// OperationSchedule returns the authoritative loaded schedule.
func (m *ConfigManager) OperationSchedule(kind string, id int32) (OperationSchedule, bool) {
	if m == nil || !validOperationTarget(kind, id) {
		return OperationSchedule{}, false
	}
	m.operationMu.RLock()
	defer m.operationMu.RUnlock()
	if !m.operationLoaded {
		return OperationSchedule{}, false
	}
	schedule, ok := m.operationSchedules[operationOverrideKey{kind: kind, id: id}]
	return schedule, ok
}

// SetOperationSchedule validates and atomically persists a complete schedule
// document before publishing the new in-memory snapshot.
func (m *ConfigManager) SetOperationSchedule(kind string, id int32, schedule OperationSchedule) error {
	if m == nil {
		return errors.New("config manager is nil")
	}
	if !validOperationTarget(kind, id) {
		return fmt.Errorf("invalid operation target %q/%d", kind, id)
	}
	if err := validateOperationSchedule(schedule); err != nil {
		return err
	}
	if !m.operationTargetExists(kind, id) {
		return fmt.Errorf("%s %d does not exist", kind, id)
	}
	if err := m.validateOperationScheduleTarget(kind, id, schedule); err != nil {
		return err
	}

	nextMode := ""
	if kind == operationKindWorldBoss {
		if !schedule.Enabled {
			nextMode = operationModeClosed
		} else if schedule.StartTime == 0 && schedule.EndTime == 0 {
			nextMode = operationModeOpen
		}
	}

	m.operationMu.Lock()
	defer m.operationMu.Unlock()
	if !m.operationLoaded {
		return errors.New("operation overrides must be loaded before writing")
	}

	key := operationOverrideKey{kind: kind, id: id}
	current, currentOK := m.operationSchedules[key]
	if currentOK && current == schedule && m.operationModes[key] == nextMode {
		return nil
	}

	nextModes := cloneOperationModes(m.operationModes)
	if nextMode == "" {
		delete(nextModes, key)
	} else {
		nextModes[key] = nextMode
	}
	nextSchedules := cloneOperationSchedules(m.operationSchedules)
	nextSchedules[key] = schedule
	if err := persistOperationOverrides(m.operationPath, nextModes, nextSchedules, m.operationFleetPlanOverride, m.operationFleetSupplyOverride, m.operationRTAOverride); err != nil {
		return err
	}

	m.operationModes = nextModes
	m.operationSchedules = nextSchedules
	m.operationRevision++
	return nil
}

// DisableAllPoolSchedules atomically disables every card pool while preserving
// each pool's existing StartTime/EndTime boundaries so pools can be selectively
// re-enabled later without re-entering their windows.
func (m *ConfigManager) DisableAllPoolSchedules() (int, int, error) {
	if m == nil {
		return 0, 0, errors.New("config manager is nil")
	}
	return m.disableAllSchedules(operationKindPool, m.CardpoolIDs())
}

// OpenAllPoolSchedules atomically enables every card pool with unbounded
// StartTime/EndTime (常开) so expired historical pools open immediately.
func (m *ConfigManager) OpenAllPoolSchedules() (int, int, error) {
	if m == nil {
		return 0, 0, errors.New("config manager is nil")
	}
	return m.openAllSchedules(operationKindPool, m.CardpoolIDs())
}

// DisableAllActivitySchedules atomically disables every activity (timed and
// resident) while preserving each activity's existing StartTime/EndTime
// boundaries.
func (m *ConfigManager) DisableAllActivitySchedules() (int, int, error) {
	if m == nil {
		return 0, 0, errors.New("config manager is nil")
	}
	return m.disableAllSchedules(operationKindActivity, m.AllEventIDs())
}

// OpenAllActivitySchedules atomically enables every activity (timed and
// resident) with unbounded StartTime/EndTime (常开). Resident activities keep
// mode cleared so they stay playable through the resident list without
// duplicating homepage banners.
func (m *ConfigManager) OpenAllActivitySchedules() (int, int, error) {
	if m == nil {
		return 0, 0, errors.New("config manager is nil")
	}
	return m.openAllSchedules(operationKindActivity, m.AllEventIDs())
}

func (m *ConfigManager) disableAllSchedules(kind string, ids []int32) (int, int, error) {
	m.operationMu.Lock()
	defer m.operationMu.Unlock()
	if !m.operationLoaded {
		return 0, 0, errors.New("operation overrides must be loaded before writing")
	}

	nextModes := cloneOperationModes(m.operationModes)
	nextSchedules := cloneOperationSchedules(m.operationSchedules)
	changed := 0
	for _, id := range ids {
		key := operationOverrideKey{kind: kind, id: id}
		cur, ok := nextSchedules[key]
		if !ok {
			if def, err := m.defaultOperationSchedule(kind, id); err == nil {
				cur = def
			}
		}
		modeChanged := nextModes[key] != ""
		if cur.Enabled || modeChanged || !ok {
			wasEnabled := cur.Enabled
			cur.Enabled = false
			nextSchedules[key] = cur
			delete(nextModes, key)
			if wasEnabled || modeChanged {
				changed++
			}
		}
	}
	if changed == 0 {
		return 0, len(ids), nil
	}
	if err := persistOperationOverrides(m.operationPath, nextModes, nextSchedules, m.operationFleetPlanOverride, m.operationFleetSupplyOverride, m.operationRTAOverride); err != nil {
		return 0, len(ids), err
	}
	m.operationModes = nextModes
	m.operationSchedules = nextSchedules
	m.operationRevision++
	return changed, len(ids), nil
}

func (m *ConfigManager) openAllSchedules(kind string, ids []int32) (int, int, error) {
	m.operationMu.Lock()
	defer m.operationMu.Unlock()
	if !m.operationLoaded {
		return 0, 0, errors.New("operation overrides must be loaded before writing")
	}

	nextModes := cloneOperationModes(m.operationModes)
	nextSchedules := cloneOperationSchedules(m.operationSchedules)
	target := OperationSchedule{Enabled: true}
	changed := 0
	for _, id := range ids {
		key := operationOverrideKey{kind: kind, id: id}
		cur, ok := nextSchedules[key]
		modeChanged := nextModes[key] != ""
		if !ok || cur != target || modeChanged {
			nextSchedules[key] = target
			delete(nextModes, key)
			changed++
		}
	}
	if changed == 0 {
		return 0, len(ids), nil
	}
	if err := persistOperationOverrides(m.operationPath, nextModes, nextSchedules, m.operationFleetPlanOverride, m.operationFleetSupplyOverride, m.operationRTAOverride); err != nil {
		return 0, len(ids), err
	}
	m.operationModes = nextModes
	m.operationSchedules = nextSchedules
	m.operationRevision++
	return changed, len(ids), nil
}

// OperationEnabledAt applies the published GM schedule at a caller-supplied
// time. Before the first successful load, or for a target without a published
// snapshot, the caller's original business result remains authoritative.
func (m *ConfigManager) OperationEnabledAt(kind string, id int32, now int64, defaultOpen bool) bool {
	if m == nil || !validOperationTarget(kind, id) || now < 0 {
		return false
	}

	m.operationMu.RLock()
	defer m.operationMu.RUnlock()
	if !m.operationLoaded {
		return defaultOpen
	}
	schedule, ok := m.operationSchedules[operationOverrideKey{kind: kind, id: id}]
	if !ok {
		return false
	}
	return operationScheduleOpenAt(kind, schedule, now)
}

// OperationMode preserves the legacy string API. Explicit v1 modes keep their
// historical meaning, while a schedule-only v2 entry reports auto.
func (m *ConfigManager) OperationMode(kind string, id int32) string {
	if m == nil {
		return operationModeAuto
	}
	m.operationMu.RLock()
	defer m.operationMu.RUnlock()
	if mode := m.operationModes[operationOverrideKey{kind: kind, id: id}]; mode != "" {
		return mode
	}
	return operationModeAuto
}

// SetOperationMode preserves the old GM API on top of the schedule snapshot.
// Legacy mode state is retained for old callers and for v1 round-trip behavior.
func (m *ConfigManager) SetOperationMode(kind string, id int32, mode string) error {
	if m == nil {
		return errors.New("config manager is nil")
	}
	if !validOperationTarget(kind, id) {
		return fmt.Errorf("invalid operation target %q/%d", kind, id)
	}
	if !validOperationMode(mode) {
		return fmt.Errorf("invalid operation mode %q", mode)
	}
	if !m.operationTargetExists(kind, id) {
		return fmt.Errorf("%s %d does not exist", kind, id)
	}

	m.operationMu.Lock()
	defer m.operationMu.Unlock()
	if !m.operationLoaded {
		return errors.New("operation overrides must be loaded before writing")
	}

	key := operationOverrideKey{kind: kind, id: id}
	currentSchedule, _ := m.operationSchedules[key]
	currentMode, hadMode := m.operationModes[key]
	if !hadMode {
		currentMode = operationModeAuto
	}

	defaultSchedule, err := m.defaultOperationSchedule(kind, id)
	if err != nil {
		return err
	}
	nextSchedule := defaultSchedule
	switch mode {
	case operationModeAuto:
	case operationModeOpen:
		nextSchedule = OperationSchedule{Enabled: true}
	case operationModeClosed:
		nextSchedule.Enabled = false
	}
	if currentMode == mode && currentSchedule == nextSchedule {
		return nil
	}

	nextModes := cloneOperationModes(m.operationModes)
	if mode == operationModeAuto {
		delete(nextModes, key)
	} else {
		nextModes[key] = mode
	}
	nextSchedules := cloneOperationSchedules(m.operationSchedules)
	nextSchedules[key] = nextSchedule
	if err := persistOperationOverrides(m.operationPath, nextModes, nextSchedules, m.operationFleetPlanOverride, m.operationFleetSupplyOverride, m.operationRTAOverride); err != nil {
		return err
	}

	m.operationModes = nextModes
	m.operationSchedules = nextSchedules
	m.operationRevision++
	return nil
}

// OperationEnabled preserves the old API. Explicit legacy modes retain their
// force-open/closed behavior and auto returns the caller's original result.
func (m *ConfigManager) OperationEnabled(kind string, id int32, defaultOpen bool) bool {
	if m == nil || !validOperationTarget(kind, id) {
		return false
	}
	switch m.OperationMode(kind, id) {
	case operationModeOpen:
		return true
	case operationModeClosed:
		return false
	default:
		return defaultOpen
	}
}

// OperationRevision includes schedule-boundary transitions. It therefore
// changes only when GM state changes or time crosses a visible Start/End edge.
func (m *ConfigManager) OperationRevision() uint64 {
	return m.OperationRevisionAt(time.Now().Unix())
}

// OperationRevisionAt is the deterministic form used by tests and callers that
// already have a reference time.
func (m *ConfigManager) OperationRevisionAt(now int64) uint64 {
	if m == nil {
		return 0
	}
	m.operationMu.RLock()
	defer m.operationMu.RUnlock()
	boundaryCount := operationBoundaryCount(m.operationSchedules, now)
	return (m.operationRevision << operationRevisionTimeShift) | boundaryCount
}

func (m *ConfigManager) readOperationOverrides(
	path string,
	defaults map[operationOverrideKey]OperationSchedule,
) (operationLoadState, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return operationLoadState{
			schedules:  defaults,
			modes:      make(map[operationOverrideKey]string),
			needsWrite: true,
		}, nil
	}
	if err != nil {
		return operationLoadState{}, fmt.Errorf("read operation overrides %s: %w", path, err)
	}

	envelope, err := decodeOperationOverridesEnvelope(data)
	if err != nil {
		return operationLoadState{}, fmt.Errorf("parse operation overrides %s: %w", path, err)
	}
	switch envelope.Version {
	case operationLegacyOverridesVersion:
		return m.migrateLegacyOperationOverrides(envelope, defaults)
	case operationOverridesVersion:
		return m.readCurrentOperationOverrides(envelope, defaults)
	default:
		return operationLoadState{}, fmt.Errorf(
			"parse operation overrides %s: unsupported version %d",
			path,
			envelope.Version,
		)
	}
}

func (m *ConfigManager) migrateLegacyOperationOverrides(
	envelope operationOverridesEnvelope,
	defaults map[operationOverrideKey]OperationSchedule,
) (operationLoadState, error) {
	legacyModes, err := decodeLegacyModeMaps(envelope.Pools, envelope.Activities)
	if err != nil {
		return operationLoadState{}, fmt.Errorf("parse v1 operation overrides: %w", err)
	}
	schedules, modes, err := m.applyLegacyModes(defaults, legacyModes)
	if err != nil {
		return operationLoadState{}, err
	}
	return operationLoadState{
		schedules:  schedules,
		modes:      modes,
		needsWrite: true,
	}, nil
}

func (m *ConfigManager) readCurrentOperationOverrides(
	envelope operationOverridesEnvelope,
	defaults map[operationOverrideKey]OperationSchedule,
) (operationLoadState, error) {
	poolSchedules, err := decodeScheduleMap(envelope.Pools)
	if err != nil {
		return operationLoadState{}, fmt.Errorf("parse v2 pool schedules: %w", err)
	}
	activitySchedules, err := decodeScheduleMap(envelope.Activities)
	if err != nil {
		return operationLoadState{}, fmt.Errorf("parse v2 activity schedules: %w", err)
	}
	worldBossSchedules, err := decodeScheduleMap(envelope.WorldBosses)
	if err != nil {
		return operationLoadState{}, fmt.Errorf("parse v2 worldboss schedules: %w", err)
	}

	schedules := cloneOperationSchedules(defaults)
	if err := m.overlaySchedules(schedules, operationKindPool, poolSchedules); err != nil {
		return operationLoadState{}, err
	}
	if err := m.overlaySchedules(schedules, operationKindActivity, activitySchedules); err != nil {
		return operationLoadState{}, err
	}
	if err := m.overlaySchedules(schedules, operationKindWorldBoss, worldBossSchedules); err != nil {
		return operationLoadState{}, err
	}

	legacy, err := decodeLegacyModesDocument(envelope.LegacyModes)
	if err != nil {
		return operationLoadState{}, fmt.Errorf("parse v2 legacy modes: %w", err)
	}
	modes, err := m.validateLegacyModes(legacy)
	if err != nil {
		return operationLoadState{}, err
	}

	fleetPlan, err := m.decodeFleetPlanOverride(envelope.FleetPlan)
	if err != nil {
		return operationLoadState{}, fmt.Errorf("parse v2 fleetPlan: %w", err)
	}
	fleetSupply, err := m.decodeFleetSupplyOverride(envelope.FleetSupply)
	if err != nil {
		return operationLoadState{}, fmt.Errorf("parse v2 fleetSupply: %w", err)
	}
	rtaOverride, err := m.decodeRTAOperationOverride(envelope.RTA)
	if err != nil {
		return operationLoadState{}, fmt.Errorf("parse v2 rta: %w", err)
	}

	needsWrite := !scheduleMapsComplete(defaults, poolSchedules, activitySchedules, worldBossSchedules)
	return operationLoadState{
		schedules:   schedules,
		modes:       modes,
		fleetPlan:   fleetPlan,
		fleetSupply: fleetSupply,
		rta:         rtaOverride,
		needsWrite:  needsWrite,
	}, nil
}

func decodeOperationOverridesEnvelope(data []byte) (operationOverridesEnvelope, error) {
	var envelope operationOverridesEnvelope
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&envelope); err != nil {
		return envelope, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return envelope, errors.New("multiple JSON values")
		}
		return envelope, err
	}
	return envelope, nil
}

func decodeLegacyModeMaps(
	poolsRaw json.RawMessage,
	activitiesRaw json.RawMessage,
) (operationLegacyModesDocument, error) {
	var pools map[int32]string
	if err := decodeJSONValue(poolsRaw, &pools); err != nil {
		return operationLegacyModesDocument{}, err
	}
	var activities map[int32]string
	if err := decodeJSONValue(activitiesRaw, &activities); err != nil {
		return operationLegacyModesDocument{}, err
	}
	return operationLegacyModesDocument{Pools: pools, Activities: activities}, nil
}

func decodeScheduleMap(raw json.RawMessage) (map[int32]OperationSchedule, error) {
	var schedules map[int32]OperationSchedule
	if err := decodeJSONValue(raw, &schedules); err != nil {
		return nil, err
	}
	return schedules, nil
}

func decodeLegacyModesDocument(raw json.RawMessage) (operationLegacyModesDocument, error) {
	var document operationLegacyModesDocument
	if err := decodeJSONValue(raw, &document); err != nil {
		return document, err
	}
	return document, nil
}

func decodeJSONValue(raw json.RawMessage, destination any) error {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

func (m *ConfigManager) applyLegacyModes(
	defaults map[operationOverrideKey]OperationSchedule,
	legacy operationLegacyModesDocument,
) (
	map[operationOverrideKey]OperationSchedule,
	map[operationOverrideKey]string,
	error,
) {
	rawModes := make(map[operationOverrideKey]string)
	for id, mode := range legacy.Pools {
		rawModes[operationOverrideKey{kind: operationKindPool, id: id}] = mode
	}
	for id, mode := range legacy.Activities {
		rawModes[operationOverrideKey{kind: operationKindActivity, id: id}] = mode
	}
	for id, mode := range legacy.WorldBosses {
		rawModes[operationOverrideKey{kind: operationKindWorldBoss, id: id}] = mode
	}

	schedules := cloneOperationSchedules(defaults)
	modes := make(map[operationOverrideKey]string)
	for key, mode := range rawModes {
		if !validOperationTarget(key.kind, key.id) {
			return nil, nil, fmt.Errorf("invalid operation target %q/%d", key.kind, key.id)
		}
		if !validOperationMode(mode) {
			return nil, nil, fmt.Errorf(
				"invalid operation mode %q for %s %d",
				mode,
				key.kind,
				key.id,
			)
		}
		if !m.operationTargetExists(key.kind, key.id) {
			return nil, nil, fmt.Errorf("%s %d does not exist", key.kind, key.id)
		}
		switch mode {
		case operationModeAuto:
			continue
		case operationModeOpen:
			schedules[key] = OperationSchedule{Enabled: true}
		case operationModeClosed:
			schedule := schedules[key]
			schedule.Enabled = false
			schedules[key] = schedule
		}
		modes[key] = mode
	}
	return schedules, modes, nil
}

func (m *ConfigManager) validateLegacyModes(
	legacy operationLegacyModesDocument,
) (map[operationOverrideKey]string, error) {
	modes := make(map[operationOverrideKey]string)
	add := func(kind string, id int32, mode string) error {
		if !validOperationTarget(kind, id) {
			return fmt.Errorf("invalid operation target %q/%d", kind, id)
		}
		if !validOperationMode(mode) {
			return fmt.Errorf("invalid operation mode %q for %s %d", mode, kind, id)
		}
		if !m.operationTargetExists(kind, id) {
			return fmt.Errorf("%s %d does not exist", kind, id)
		}
		if mode != operationModeAuto {
			modes[operationOverrideKey{kind: kind, id: id}] = mode
		}
		return nil
	}
	for id, mode := range legacy.Pools {
		if err := add(operationKindPool, id, mode); err != nil {
			return nil, err
		}
	}
	for id, mode := range legacy.Activities {
		if err := add(operationKindActivity, id, mode); err != nil {
			return nil, err
		}
	}
	for id, mode := range legacy.WorldBosses {
		if err := add(operationKindWorldBoss, id, mode); err != nil {
			return nil, err
		}
	}
	return modes, nil
}

func (m *ConfigManager) overlaySchedules(
	schedules map[operationOverrideKey]OperationSchedule,
	kind string,
	entries map[int32]OperationSchedule,
) error {
	for id, schedule := range entries {
		if !validOperationTarget(kind, id) {
			return fmt.Errorf("invalid operation target %q/%d", kind, id)
		}
		if !m.operationTargetExists(kind, id) {
			return fmt.Errorf("%s %d does not exist", kind, id)
		}
		if err := validateOperationSchedule(schedule); err != nil {
			return fmt.Errorf("validate %s %d schedule: %w", kind, id, err)
		}
		if err := m.validateOperationScheduleTarget(kind, id, schedule); err != nil {
			return fmt.Errorf("validate %s %d schedule: %w", kind, id, err)
		}
		schedules[operationOverrideKey{kind: kind, id: id}] = schedule
	}
	return nil
}

func scheduleMapsComplete(
	defaults map[operationOverrideKey]OperationSchedule,
	pools map[int32]OperationSchedule,
	activities map[int32]OperationSchedule,
	worldBosses map[int32]OperationSchedule,
) bool {
	for key := range defaults {
		switch key.kind {
		case operationKindPool:
			if _, ok := pools[key.id]; !ok {
				return false
			}
		case operationKindActivity:
			if _, ok := activities[key.id]; !ok {
				return false
			}
		case operationKindWorldBoss:
			if _, ok := worldBosses[key.id]; !ok {
				return false
			}
		}
	}
	return true
}

func (m *ConfigManager) captureOperationDefaults() map[operationOverrideKey]OperationSchedule {
	schedules := make(map[operationOverrideKey]OperationSchedule)
	for _, id := range m.CardpoolIDs() {
		key := operationOverrideKey{kind: operationKindPool, id: id}
		schedule, err := m.defaultOperationSchedule(key.kind, key.id)
		if err != nil {
			schedule = OperationSchedule{}
		}
		schedules[key] = schedule
	}
	for _, id := range m.AllEventIDs() {
		key := operationOverrideKey{kind: operationKindActivity, id: id}
		schedule, err := m.defaultOperationSchedule(key.kind, key.id)
		if err != nil {
			schedule = OperationSchedule{}
		}
		schedules[key] = schedule
	}
	for _, season := range m.WorldBossSeasons() {
		if season == nil || season.ID <= 0 {
			continue
		}
		key := operationOverrideKey{kind: operationKindWorldBoss, id: season.ID}
		schedule, err := m.defaultOperationSchedule(key.kind, key.id)
		if err != nil {
			schedule = OperationSchedule{}
		}
		schedules[key] = schedule
	}
	return schedules
}

func (m *ConfigManager) defaultOperationSchedule(kind string, id int32) (OperationSchedule, error) {
	switch kind {
	case operationKindPool:
		pool, ok := m.GetCardpool(id)
		if !ok || pool == nil {
			return OperationSchedule{}, fmt.Errorf("pool %d does not exist", id)
		}
		return defaultPoolOperationSchedule(pool), nil
	case operationKindActivity:
		activity, ok := m.GetActivityEvent(id)
		if !ok || activity == nil {
			return OperationSchedule{}, fmt.Errorf("activity %d does not exist", id)
		}
		if GetActivityFullManager().IsResidentActivity(id) || activityHasRandomGroup(activity) {
			return OperationSchedule{Enabled: true}, nil
		}
		return defaultActivityOperationSchedule(activity), nil
	case operationKindWorldBoss:
		season, ok := m.WorldBossSeasonByID(id)
		if !ok || season == nil {
			return OperationSchedule{}, fmt.Errorf("worldboss %d does not exist", id)
		}
		return defaultWorldBossOperationSchedule(season), nil
	default:
		return OperationSchedule{}, fmt.Errorf("invalid operation kind %q", kind)
	}
}

func defaultWorldBossOperationSchedule(season *WorldBossSeasonConfig) OperationSchedule {
	if season == nil {
		return OperationSchedule{}
	}
	start := int64(season.StartTime)
	end := int64(season.EndTime)
	if start < 0 || end < 0 || start > operationMaxUnixSeconds || end > operationMaxUnixSeconds {
		return OperationSchedule{}
	}
	if start == 0 && end == 0 {
		return OperationSchedule{}
	}
	schedule := OperationSchedule{Enabled: false, StartTime: start, EndTime: end}
	if err := validateOperationSchedule(schedule); err != nil {
		return OperationSchedule{}
	}
	return schedule
}

func defaultPoolOperationSchedule(pool *CardpoolConfig) OperationSchedule {
	start, startUnbounded, startOK := parseOperationPoolBoundary(pool.UpStartTime)
	end, endUnbounded, endOK := parseOperationPoolBoundary(pool.UpLastTime)
	if !startOK || !endOK {
		return OperationSchedule{}
	}
	if endUnbounded {
		return OperationSchedule{Enabled: true}
	}
	if startUnbounded {
		start = 0
	}
	schedule := OperationSchedule{Enabled: true, StartTime: start, EndTime: end}
	if err := validateOperationSchedule(schedule); err != nil {
		return OperationSchedule{}
	}
	return schedule
}

func defaultActivityOperationSchedule(activity *ActivityEventConfig) OperationSchedule {
	if activity == nil {
		return OperationSchedule{}
	}
	start := activity.StartTime
	end := activity.EndTime
	if start < 0 || end < 0 || start > operationMaxUnixSeconds || end > operationMaxUnixSeconds {
		return OperationSchedule{}
	}
	if start == 0 && end == 0 {
		return OperationSchedule{}
	}
	schedule := OperationSchedule{Enabled: true, StartTime: start, EndTime: end}
	if err := validateOperationSchedule(schedule); err != nil {
		return OperationSchedule{}
	}
	return schedule
}

func parseOperationPoolBoundary(raw string) (int64, bool, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, true, true
	}
	if strings.HasPrefix(trimmed, "-") {
		return 0, false, false
	}
	trimmed = strings.TrimPrefix(trimmed, "+")
	if trimmed == "" {
		return 0, false, false
	}
	for _, char := range trimmed {
		if char < '0' || char > '9' {
			return 0, false, false
		}
	}
	value, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || value > operationMaxUnixSeconds {
		return 0, false, false
	}
	if value == 0 {
		return 0, true, true
	}
	return value, false, true
}

func validateOperationSchedule(schedule OperationSchedule) error {
	if schedule.BossID < 0 {
		return fmt.Errorf("bossId %d must be non-negative", schedule.BossID)
	}
	if schedule.StartTime < 0 || schedule.StartTime > operationMaxUnixSeconds {
		return fmt.Errorf("startTime %d is outside int32 unix range", schedule.StartTime)
	}
	if schedule.EndTime < 0 || schedule.EndTime > operationMaxUnixSeconds {
		return fmt.Errorf("endTime %d is outside int32 unix range", schedule.EndTime)
	}
	if schedule.StartTime > 0 && schedule.EndTime > 0 && schedule.EndTime <= schedule.StartTime {
		return fmt.Errorf(
			"endTime %d must be greater than startTime %d",
			schedule.EndTime,
			schedule.StartTime,
		)
	}
	return nil
}

func (m *ConfigManager) validateOperationScheduleTarget(kind string, id int32, schedule OperationSchedule) error {
	if schedule.BossID == 0 {
		return nil
	}
	if kind != operationKindWorldBoss {
		return fmt.Errorf("%s %d does not support bossId %d", kind, id, schedule.BossID)
	}
	season, ok := m.WorldBossSeasonByID(id)
	if !ok || season == nil {
		return fmt.Errorf("worldboss %d does not exist", id)
	}
	for _, bid := range season.BossGroup {
		if bid == schedule.BossID {
			return nil
		}
	}
	return fmt.Errorf("worldboss %d does not contain boss %d", id, schedule.BossID)
}

func operationScheduleOpenAt(kind string, schedule OperationSchedule, now int64) bool {
	if !schedule.Enabled {
		return false
	}
	switch kind {
	case operationKindPool:
		if schedule.StartTime > 0 && now <= schedule.StartTime {
			return false
		}
		if schedule.EndTime > 0 && now >= schedule.EndTime {
			return false
		}
		return true
	case operationKindActivity:
		if schedule.StartTime > 0 && now < schedule.StartTime {
			return false
		}
		if schedule.EndTime > 0 && now > schedule.EndTime {
			return false
		}
		return true
	case operationKindWorldBoss:
		if schedule.StartTime > 0 && now < schedule.StartTime {
			return false
		}
		if schedule.EndTime > 0 && now >= schedule.EndTime {
			return false
		}
		return true
	default:
		return false
	}
}

func operationBoundaryCount(
	schedules map[operationOverrideKey]OperationSchedule,
	now int64,
) uint64 {
	boundaries := make(map[int64]struct{})
	for key, schedule := range schedules {
		if !schedule.Enabled {
			continue
		}
		switch key.kind {
		case operationKindPool:
			if schedule.StartTime > 0 {
				boundaries[schedule.StartTime+1] = struct{}{}
			}
			if schedule.EndTime > 0 {
				boundaries[schedule.EndTime] = struct{}{}
			}
		case operationKindActivity:
			if schedule.StartTime > 0 {
				boundaries[schedule.StartTime] = struct{}{}
			}
			if schedule.EndTime > 0 {
				boundaries[schedule.EndTime+1] = struct{}{}
			}
		case operationKindWorldBoss:
			if schedule.StartTime > 0 {
				boundaries[schedule.StartTime] = struct{}{}
			}
			if schedule.EndTime > 0 {
				boundaries[schedule.EndTime] = struct{}{}
			}
		}
	}
	var count uint64
	for boundary := range boundaries {
		if boundary <= now {
			count++
		}
	}
	return count
}

func validOperationTarget(kind string, id int32) bool {
	return (kind == operationKindPool || kind == operationKindActivity || kind == operationKindWorldBoss) && id > 0
}

func (m *ConfigManager) operationTargetExists(kind string, id int32) bool {
	if !validOperationTarget(kind, id) {
		return false
	}
	switch kind {
	case operationKindPool:
		pool, ok := m.GetCardpool(id)
		return ok && pool != nil
	case operationKindActivity:
		activity, ok := m.GetActivityEvent(id)
		return ok && activity != nil
	case operationKindWorldBoss:
		season, ok := m.WorldBossSeasonByID(id)
		return ok && season != nil
	default:
		return false
	}
}

func validOperationMode(mode string) bool {
	return mode == operationModeAuto || mode == operationModeOpen || mode == operationModeClosed
}

func cloneOperationModes(source map[operationOverrideKey]string) map[operationOverrideKey]string {
	cloned := make(map[operationOverrideKey]string, len(source))
	for key, mode := range source {
		cloned[key] = mode
	}
	return cloned
}

func cloneOperationSchedules(
	source map[operationOverrideKey]OperationSchedule,
) map[operationOverrideKey]OperationSchedule {
	cloned := make(map[operationOverrideKey]OperationSchedule, len(source))
	for key, schedule := range source {
		cloned[key] = schedule
	}
	return cloned
}

func persistOperationOverrides(
	path string,
	modes map[operationOverrideKey]string,
	schedules map[operationOverrideKey]OperationSchedule,
	fleetPlan *FleetPlanOverride,
	fleetSupply *FleetSupplyOverride,
	rta *RTAOperationOverride,
) error {
	if fleetPlan == nil && fleetSupply == nil && rta == nil {
		return writeOperationOverrides(path, modes, schedules)
	}
	return writeOperationOverridesDocumentAtomic(path, modes, schedules, fleetPlan, fleetSupply, rta)
}

func writeOperationOverridesAtomic(
	path string,
	modes map[operationOverrideKey]string,
	schedules map[operationOverrideKey]OperationSchedule,
) error {
	return writeOperationOverridesDocumentAtomic(path, modes, schedules, nil, nil, nil)
}

func writeOperationOverridesDocumentAtomic(
	path string,
	modes map[operationOverrideKey]string,
	schedules map[operationOverrideKey]OperationSchedule,
	fleetPlan *FleetPlanOverride,
	fleetSupply *FleetSupplyOverride,
	rta *RTAOperationOverride,
) error {
	document := operationOverridesDocument{
		Version:     operationOverridesVersion,
		Pools:       make(map[int32]OperationSchedule),
		Activities:  make(map[int32]OperationSchedule),
		WorldBosses: make(map[int32]OperationSchedule),
		FleetPlan:   cloneFleetPlanOverride(fleetPlan),
		FleetSupply: cloneFleetSupplyOverride(fleetSupply),
		RTA:         cloneRTAOperationOverride(rta),
	}
	for key, schedule := range schedules {
		switch key.kind {
		case operationKindPool:
			document.Pools[key.id] = schedule
		case operationKindActivity:
			document.Activities[key.id] = schedule
		case operationKindWorldBoss:
			document.WorldBosses[key.id] = schedule
		default:
			return fmt.Errorf("invalid operation kind %q", key.kind)
		}
	}
	if len(document.WorldBosses) == 0 {
		document.WorldBosses = nil
	}

	legacy := operationLegacyModesDocument{}
	for key, mode := range modes {
		if mode == operationModeAuto {
			continue
		}
		switch key.kind {
		case operationKindPool:
			if legacy.Pools == nil {
				legacy.Pools = make(map[int32]string)
			}
			legacy.Pools[key.id] = mode
		case operationKindActivity:
			if legacy.Activities == nil {
				legacy.Activities = make(map[int32]string)
			}
			legacy.Activities[key.id] = mode
		case operationKindWorldBoss:
			if legacy.WorldBosses == nil {
				legacy.WorldBosses = make(map[int32]string)
			}
			legacy.WorldBosses[key.id] = mode
		default:
			return fmt.Errorf("invalid operation kind %q", key.kind)
		}
	}
	if len(legacy.Pools) > 0 || len(legacy.Activities) > 0 || len(legacy.WorldBosses) > 0 {
		document.LegacyModes = &legacy
	}

	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return fmt.Errorf("encode operation overrides: %w", err)
	}
	data = append(data, '\n')

	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return fmt.Errorf("create operation overrides directory: %w", err)
	}
	tempFile, err := os.CreateTemp(directory, ".operations-*.tmp")
	if err != nil {
		return fmt.Errorf("create operation overrides temporary file: %w", err)
	}
	tempPath := tempFile.Name()
	cleanup := func() {
		_ = tempFile.Close()
		_ = os.Remove(tempPath)
	}

	if err := tempFile.Chmod(0o644); err != nil {
		cleanup()
		return fmt.Errorf("set operation overrides permissions: %w", err)
	}
	if _, err := tempFile.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write operation overrides temporary file: %w", err)
	}
	if err := tempFile.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync operation overrides temporary file: %w", err)
	}
	if err := tempFile.Close(); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("close operation overrides temporary file: %w", err)
	}
	if err := replaceOperationOverridesFile(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("replace operation overrides file: %w", err)
	}
	return nil
}

// OperationOverridesSnapshot captures the full in-memory GM schedule state for test isolation.
type OperationOverridesSnapshot struct {
	path              string
	loaded            bool
	schedules         map[operationOverrideKey]OperationSchedule
	modes             map[operationOverrideKey]string
	revision          uint64
	fleetPlan         *FleetPlanOverride
	fleetSupply       *FleetSupplyOverride
	fleetPlanRevision uint64
	rta               *RTAOperationOverride
	rtaRevision       uint64
}

// SnapshotOperationOverridesForTest returns a defensive copy of the current GM override state.
func (m *ConfigManager) SnapshotOperationOverridesForTest() OperationOverridesSnapshot {
	if m == nil {
		return OperationOverridesSnapshot{}
	}
	m.operationMu.RLock()
	defer m.operationMu.RUnlock()
	return OperationOverridesSnapshot{
		path:              m.operationPath,
		loaded:            m.operationLoaded,
		schedules:         cloneOperationSchedules(m.operationSchedules),
		modes:             cloneOperationModes(m.operationModes),
		revision:          m.operationRevision,
		fleetPlan:         cloneFleetPlanOverride(m.operationFleetPlanOverride),
		fleetSupply:       cloneFleetSupplyOverride(m.operationFleetSupplyOverride),
		fleetPlanRevision: m.operationFleetPlanRevision,
		rta:               cloneRTAOperationOverride(m.operationRTAOverride),
		rtaRevision:       m.operationRTARevision,
	}
}

// RestoreOperationOverridesForTest restores a previously captured GM override snapshot.
func (m *ConfigManager) RestoreOperationOverridesForTest(snap OperationOverridesSnapshot) {
	if m == nil {
		return
	}
	m.operationMu.Lock()
	defer m.operationMu.Unlock()
	m.operationPath = snap.path
	m.operationLoaded = snap.loaded
	m.operationSchedules = cloneOperationSchedules(snap.schedules)
	m.operationModes = cloneOperationModes(snap.modes)
	m.operationRevision = snap.revision
	m.operationFleetPlanOverride = cloneFleetPlanOverride(snap.fleetPlan)
	m.operationFleetSupplyOverride = cloneFleetSupplyOverride(snap.fleetSupply)
	m.operationFleetPlanRevision = snap.fleetPlanRevision
	m.operationRTAOverride = cloneRTAOperationOverride(snap.rta)
	m.operationRTARevision = snap.rtaRevision
}

// ClearOperationOverridesForTest resets GM schedule overrides back to the unloaded config-default state.
func (m *ConfigManager) ClearOperationOverridesForTest() {
	if m == nil {
		return
	}
	m.operationMu.Lock()
	defer m.operationMu.Unlock()
	m.operationPath = ""
	m.operationLoaded = false
	m.operationSchedules = nil
	m.operationModes = nil
	m.operationFleetPlanOverride = nil
	m.operationFleetSupplyOverride = nil
	m.operationRTAOverride = nil
	m.operationRevision++
	m.operationFleetPlanRevision = 0
	m.operationRTARevision = 0
}
