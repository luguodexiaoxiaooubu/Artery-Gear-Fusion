package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ConfigCacheDirEnvKey enables the optional local binary config snapshot cache
// when set to a non-empty directory path. By default (unset/empty) binary caching
// is disabled so server/data/config/ and test temp dirs are never modified.
const ConfigCacheDirEnvKey = "AGF_CONFIG_CACHE_DIR"

const (
	// v3: HOLD-CFG-05/06/08/09 added fields on EnemyConfig, SkillOverviewConfig, SkillSumConfig, GoodsConfig, SectionConfig.
	configBinCacheSchemaVersion uint32 = 3
	configBinCacheMaxPayload    uint64 = 256 << 20 // 256 MiB hard safety cap
	configBinCachePrefix               = "agf_config_cache_"
)

var configBinCacheMagic = [8]byte{'A', 'G', 'F', 'C', 'F', 'G', '0', '1'}

// configBinCachePayload captures the heaviest static JSON tables (~87% of raw
// JSON bytes) in a compact gob snapshot for fast cold restart when
// AGF_CONFIG_CACHE_DIR is explicitly configured.
type configBinCachePayload struct {
	Enemies                map[int32]*EnemyConfig
	EnemyWaves             map[int32]*EnemyWaveConfig
	Battles                map[int32]*BattleConfig
	Sections               map[int32]*SectionConfig
	RewardPools            map[int32]*RewardPoolConfig
	BuffStates             map[int32]*BuffStateConfig
	BuffEffects            map[int32]*BuffEffectConfig
	BuffSevers             map[int32]*BuffSeverConfig
	Equips                 map[int32]*EquipConfig
	EquipExtraProps        map[int32]*EquipExtraPropConfig
	EquipResearchLvs       []*EquipResearchLvConfig
	ItemCosts              map[int32]*ItemCostConfig
	MapData                map[int32]*MapDataConfig
	MapEvents              map[int32]*MapEventConfig
	Skills                 map[int32]*SkillOverviewConfig
	SkillSums              map[int32]*SkillSumConfig
	SkillBranches          map[int32]*SkillBranchConfig
	SkillShows             map[int32]*SkillShowConfig
	ShowAGIDs              map[int32]bool
	ShowAGSwapAni          map[int32]bool
	ShowEnemyIDs           map[int32]bool
	HasItemShow            bool
	ItemShow               map[int32]*ItemShowConfig
	HasGoods               bool
	Goods                  map[int32]*GoodsConfig
	ArenaMadeRobots        map[int32]*ArenaMadeRobotConfig
	EquipShowAttrs         map[int32]*EquipShowAttrConfig
	EquipMainAttrPool      map[int32]*EquipMainAttrPoolConfig
	ExclusiveWeapons       map[int32]*ExclusiveWeaponConfig
	ExclusiveWeaponLevels  map[int32]*ExclusiveWeaponLevelRow
	ExclusiveWeaponUnlocks map[int32]*ExclusiveWeaponLevelUnlockRow
}

// computeConfigDirFingerprint hashes the schema version plus every non-cache
// file's relative path, byte size, and nanosecond modification time under dir.
func computeConfigDirFingerprint(dir string) (string, error) {
	type fileMeta struct {
		rel   string
		size  int64
		mtime int64
	}
	var metas []fileMeta
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		base := d.Name()
		if strings.HasPrefix(base, configBinCachePrefix) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		metas = append(metas, fileMeta{
			rel:   filepath.ToSlash(rel),
			size:  info.Size(),
			mtime: info.ModTime().UnixNano(),
		})
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Slice(metas, func(i, j int) bool { return metas[i].rel < metas[j].rel })

	h := sha256.New()
	var numBuf [32]byte
	h.Write([]byte("schema="))
	h.Write(strconv.AppendUint(numBuf[:0], uint64(configBinCacheSchemaVersion), 10))
	h.Write([]byte{'\n'})
	for _, m := range metas {
		h.Write([]byte(m.rel))
		h.Write([]byte{0})
		h.Write(strconv.AppendInt(numBuf[:0], m.size, 10))
		h.Write([]byte{0})
		h.Write(strconv.AppendInt(numBuf[:0], m.mtime, 10))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func configBinCacheFilePath(cacheDir, fingerprint string) string {
	shortFP := fingerprint
	if len(shortFP) > 16 {
		shortFP = shortFP[:16]
	}
	name := fmt.Sprintf("%sv%d_%s.bin", configBinCachePrefix, configBinCacheSchemaVersion, shortFP)
	return filepath.Join(cacheDir, name)
}

func buildBinCachePayload(staged *ConfigManager, unlocks map[int32]*ExclusiveWeaponLevelUnlockRow) *configBinCachePayload {
	var researchSlice []*EquipResearchLvConfig
	if len(staged.equipResearchLvs) > 0 {
		researchSlice = make([]*EquipResearchLvConfig, 0, len(staged.equipResearchLvs))
		for _, cfg := range staged.equipResearchLvs {
			if cfg != nil {
				researchSlice = append(researchSlice, cfg)
			}
		}
	}
	return &configBinCachePayload{
		Enemies:                staged.enemies,
		EnemyWaves:             staged.enemyWaves,
		Battles:                staged.battles,
		Sections:               staged.sections,
		RewardPools:            staged.rewardPools,
		BuffStates:             staged.buffStates,
		BuffEffects:            staged.buffEffects,
		BuffSevers:             staged.buffSevers,
		Equips:                 staged.equips,
		EquipExtraProps:        staged.equipExtraProps,
		EquipResearchLvs:       researchSlice,
		ItemCosts:              staged.itemCosts,
		MapData:                staged.mapData,
		MapEvents:              staged.mapEvents,
		Skills:                 staged.skills,
		SkillSums:              staged.skillSums,
		SkillBranches:          staged.skillBranches,
		SkillShows:             staged.skillShows,
		ShowAGIDs:              staged.showAGIDs,
		ShowAGSwapAni:          staged.showAGSwapAni,
		ShowEnemyIDs:           staged.showEnemyIDs,
		HasItemShow:            len(staged.itemShow) > 0,
		ItemShow:               staged.itemShow,
		HasGoods:               len(staged.goods) > 0,
		Goods:                  staged.goods,
		ArenaMadeRobots:        staged.arenaMadeRobots,
		EquipShowAttrs:         staged.equipShowAttrs,
		EquipMainAttrPool:      staged.equipMainAttrPool,
		ExclusiveWeapons:       staged.exclusiveWeapons,
		ExclusiveWeaponLevels:  staged.exclusiveWeaponLevels,
		ExclusiveWeaponUnlocks: unlocks,
	}
}

func applyBinCachePayload(staged *ConfigManager, p *configBinCachePayload) map[int32]*ExclusiveWeaponLevelUnlockRow {
	if p.Enemies != nil {
		staged.enemies = p.Enemies
	}
	if p.EnemyWaves != nil {
		staged.enemyWaves = p.EnemyWaves
	}
	if p.Battles != nil {
		staged.battles = p.Battles
	}
	if p.Sections != nil {
		staged.sections = p.Sections
	}
	if p.RewardPools != nil {
		staged.rewardPools = p.RewardPools
	}
	if p.BuffStates != nil {
		staged.buffStates = p.BuffStates
	}
	if p.BuffEffects != nil {
		staged.buffEffects = p.BuffEffects
	}
	if p.BuffSevers != nil {
		staged.buffSevers = p.BuffSevers
	}
	if p.Equips != nil {
		staged.equips = p.Equips
	}
	if p.EquipExtraProps != nil {
		staged.equipExtraProps = p.EquipExtraProps
	}
	if len(p.EquipResearchLvs) > 0 {
		lvs := make(map[equipResearchKey]*EquipResearchLvConfig, len(p.EquipResearchLvs))
		for _, cfg := range p.EquipResearchLvs {
			if cfg == nil {
				continue
			}
			lvs[equipResearchKey{
				equipType:  cfg.EquipType,
				suitType:   cfg.SuitType,
				propType:   cfg.ExtraPropType,
				researchLv: cfg.ResearchLv,
			}] = cfg
		}
		staged.equipResearchLvs = lvs
	}
	if p.ItemCosts != nil {
		staged.itemCosts = p.ItemCosts
	}
	if p.MapData != nil {
		staged.mapData = p.MapData
	}
	if p.MapEvents != nil {
		staged.mapEvents = p.MapEvents
	}
	if p.Skills != nil {
		staged.skills = p.Skills
	}
	if p.SkillSums != nil {
		staged.skillSums = p.SkillSums
	}
	if p.SkillBranches != nil {
		staged.skillBranches = p.SkillBranches
	}
	if p.SkillShows != nil {
		staged.skillShows = p.SkillShows
	}
	staged.showAGIDs = p.ShowAGIDs
	staged.showAGSwapAni = p.ShowAGSwapAni
	staged.showEnemyIDs = p.ShowEnemyIDs
	if p.HasItemShow && p.ItemShow != nil {
		staged.itemShow = p.ItemShow
	}
	if p.HasGoods && p.Goods != nil {
		staged.goods = p.Goods
	}
	if p.ArenaMadeRobots != nil {
		staged.arenaMadeRobots = p.ArenaMadeRobots
	}
	staged.equipShowAttrs = p.EquipShowAttrs
	staged.equipMainAttrPool = p.EquipMainAttrPool
	if p.ExclusiveWeapons != nil {
		staged.exclusiveWeapons = p.ExclusiveWeapons
	}
	if p.ExclusiveWeaponLevels != nil {
		staged.exclusiveWeaponLevels = p.ExclusiveWeaponLevels
	}
	return p.ExclusiveWeaponUnlocks
}

func saveConfigBinCache(cacheDir, fingerprint string, payload *configBinCachePayload) error {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return err
	}
	var payloadBuf bytes.Buffer
	if err := gob.NewEncoder(&payloadBuf).Encode(payload); err != nil {
		return fmt.Errorf("gob encode config cache: %w", err)
	}
	payloadBytes := payloadBuf.Bytes()
	checksum := sha256.Sum256(payloadBytes)

	fpBytes := []byte(fingerprint)
	if len(fpBytes) > 0xFFFF {
		return fmt.Errorf("fingerprint too long: %d", len(fpBytes))
	}

	var header bytes.Buffer
	header.Grow(8 + 4 + 2 + len(fpBytes) + 32 + 8)
	header.Write(configBinCacheMagic[:])
	_ = binary.Write(&header, binary.BigEndian, configBinCacheSchemaVersion)
	_ = binary.Write(&header, binary.BigEndian, uint16(len(fpBytes)))
	header.Write(fpBytes)
	header.Write(checksum[:])
	_ = binary.Write(&header, binary.BigEndian, uint64(len(payloadBytes)))

	tmpFile, err := os.CreateTemp(cacheDir, configBinCachePrefix+"*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(header.Bytes()); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if _, err := tmpFile.Write(payloadBytes); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	dstPath := configBinCacheFilePath(cacheDir, fingerprint)
	if _, statErr := os.Stat(dstPath); statErr == nil {
		// Another goroutine/process already published the cache for this exact
		// fingerprint; never remove dstPath (another reader may hold it open on
		// Windows). Defer cleans up tmpPath.
		return nil
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		// On Windows, concurrent os.Rename onto the same destination can fail
		// if another writer published dstPath or a reader already holds it open.
		// Never remove dstPath; if dstPath now exists, treat as success and let
		// defer clean up tmpPath.
		if _, statErr := os.Stat(dstPath); statErr == nil {
			return nil
		}
		return err
	}
	cleanupTmp = false
	return nil
}

func loadConfigBinCache(cacheDir, expectedFingerprint string) (*configBinCachePayload, bool, error) {
	path := configBinCacheFilePath(cacheDir, expectedFingerprint)
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	corrupt := false
	defer func() {
		_ = f.Close()
		if corrupt {
			_ = os.Remove(path)
		}
	}()

	var magic [8]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		corrupt = true
		return nil, false, fmt.Errorf("read cache magic: %w", err)
	}
	if magic != configBinCacheMagic {
		corrupt = true
		return nil, false, fmt.Errorf("invalid cache magic")
	}

	var schema uint32
	if err := binary.Read(f, binary.BigEndian, &schema); err != nil {
		corrupt = true
		return nil, false, fmt.Errorf("read cache schema: %w", err)
	}
	if schema != configBinCacheSchemaVersion {
		corrupt = true
		return nil, false, fmt.Errorf("cache schema mismatch: got %d want %d", schema, configBinCacheSchemaVersion)
	}

	var fpLen uint16
	if err := binary.Read(f, binary.BigEndian, &fpLen); err != nil {
		corrupt = true
		return nil, false, fmt.Errorf("read cache fingerprint len: %w", err)
	}
	fpBytes := make([]byte, fpLen)
	if _, err := io.ReadFull(f, fpBytes); err != nil {
		corrupt = true
		return nil, false, fmt.Errorf("read cache fingerprint: %w", err)
	}
	if string(fpBytes) != expectedFingerprint {
		corrupt = true
		return nil, false, fmt.Errorf("cache fingerprint mismatch")
	}

	var wantChecksum [32]byte
	if _, err := io.ReadFull(f, wantChecksum[:]); err != nil {
		corrupt = true
		return nil, false, fmt.Errorf("read cache checksum: %w", err)
	}

	var payloadLen uint64
	if err := binary.Read(f, binary.BigEndian, &payloadLen); err != nil {
		corrupt = true
		return nil, false, fmt.Errorf("read cache payload len: %w", err)
	}
	if payloadLen == 0 || payloadLen > configBinCacheMaxPayload {
		corrupt = true
		return nil, false, fmt.Errorf("invalid cache payload length: %d", payloadLen)
	}

	payloadBytes := make([]byte, payloadLen)
	if _, err := io.ReadFull(f, payloadBytes); err != nil {
		corrupt = true
		return nil, false, fmt.Errorf("read cache payload: %w", err)
	}
	// Reject trailing bytes beyond declared payload length.
	var extra [1]byte
	if n, err := f.Read(extra[:]); n > 0 || (err != nil && err != io.EOF) {
		corrupt = true
		return nil, false, fmt.Errorf("unexpected trailing bytes in config cache")
	}

	gotChecksum := sha256.Sum256(payloadBytes)
	if gotChecksum != wantChecksum {
		corrupt = true
		return nil, false, fmt.Errorf("cache payload checksum mismatch")
	}

	var payload configBinCachePayload
	if err := gob.NewDecoder(bytes.NewReader(payloadBytes)).Decode(&payload); err != nil {
		corrupt = true
		return nil, false, fmt.Errorf("gob decode config cache: %w", err)
	}
	return &payload, true, nil
}
