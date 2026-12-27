package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"server/config"
	"server/model"
)

// ExportPlayerTransfer exports uid's complete game data (excluding credentials,
// tokens, expired battle receipts, and gacha draw logs) in the requested format.
// Lock order: LockUID(uid) -> s.mu.RLock (snapshot copy only).
func (s *Store) ExportPlayerTransfer(uid int32, format TransferFormat) (*TransferExportResult, error) {
	if s == nil || uid <= 0 {
		return nil, ErrGMPlayerNotFound
	}
	if format == "" {
		format = TransferFormatASCII
	}
	if format != TransferFormatASCII && format != TransferFormatFile {
		return nil, fmt.Errorf("%w: unsupported format %q", ErrSaveTransferInvalid, format)
	}

	unlockUID := s.LockUID(uid)
	defer unlockUID()

	s.mu.RLock()
	p := s.players[uid]
	if p == nil {
		s.mu.RUnlock()
		return nil, ErrGMPlayerNotFound
	}
	rawShard, hasData := s.assemblePlayerShardSnapshotRLocked(uid)
	if !hasData || rawShard == nil {
		s.mu.RUnlock()
		return nil, ErrGMPlayerNotFound
	}
	sourceGuildID := s.playerGuild[uid]
	nickname := p.Name
	// Detach from live store pointers under RLock before heavy encoding/compression.
	cloned, err := cloneSnapshotViaJSON(rawShard)
	s.mu.RUnlock()
	if err != nil {
		return nil, fmt.Errorf("clone player snapshot: %w", err)
	}

	bundle := prepareTransferBundleForExport(uid, sourceGuildID, nickname, cloned)
	return encodeTransferBundle(bundle, format)
}

// PreviewPlayerTransfer parses and validates a transfer carrier (AGF2: or .agfsave)
// strictly read-only without touching Store state or disk.
func (s *Store) PreviewPlayerTransfer(raw []byte) (*TransferPreviewResult, error) {
	bundle, summary, warnings, err := decodeTransferBundle(raw)
	if err != nil {
		return nil, err
	}
	if s != nil && bundle.SourceUID > 0 {
		s.mu.RLock()
		if bundle.SourceGuildID > 0 && s.guilds[bundle.SourceGuildID] == nil {
			warnings = append(warnings, fmt.Sprintf("源存档公会 %d 在本服不存在，导入时将自动清零", bundle.SourceGuildID))
		}
		if name := strings.TrimSpace(bundle.Nickname); name != "" {
			if owner, exists := s.playerByName[name]; exists && owner != bundle.SourceUID {
				warnings = append(warnings, fmt.Sprintf("源存档昵称 %q 与本服其他玩家重复，跨号导入时可能需要保留目标昵称", name))
			}
		}
		s.mu.RUnlock()
	}
	if config.StrictLegalEquipEnabled() {
		if equipCfg := config.GetConfigManager(); equipCfg != nil && equipCfg.IsLoaded() {
			flagged := 0
			for _, eq := range bundle.Equips {
				if eq == nil {
					continue
				}
				cp := *eq
				if eq.MainAttrs != nil {
					ma := *eq.MainAttrs
					cp.MainAttrs = &ma
				}
				if len(eq.ExtraAttrs) > 0 {
					cp.ExtraAttrs = append([]model.EquipSubAttr(nil), eq.ExtraAttrs...)
				}
				if changed, _ := SanitizeEquipStrictLegal(&cp, equipCfg); changed {
					flagged++
				}
			}
			if bundle.Shard != nil && bundle.Shard.Players != nil {
				if p := bundle.Shard.Players[bundle.SourceUID]; p != nil && p.PendingRemouldEquip != nil {
					cp := *p.PendingRemouldEquip
					if p.PendingRemouldEquip.MainAttrs != nil {
						ma := *p.PendingRemouldEquip.MainAttrs
						cp.MainAttrs = &ma
					}
					if len(p.PendingRemouldEquip.ExtraAttrs) > 0 {
						cp.ExtraAttrs = append([]model.EquipSubAttr(nil), p.PendingRemouldEquip.ExtraAttrs...)
					}
					if changed, _ := SanitizeEquipStrictLegal(&cp, equipCfg); changed {
						flagged++
					}
				}
			}
			if flagged > 0 {
				warnings = append(warnings, fmt.Sprintf("严格合法装备模式已开启：检测到 %d 件超模/非法装备，导入时将自动校准至 6★ 合法上限", flagged))
			}
		}
	}
	return &TransferPreviewResult{
		Valid:    true,
		Summary:  summary,
		Warnings: warnings,
	}, nil
}

// ImportPlayerTransfer validates raw, takes a point-in-time backup into backupDir,
// overwrites targetUID's game progress while preserving targetUID's account/credentials/tokens,
// rebuilds derived fields, safely cleans invalid guild references, and persists immediately.
// Lock order: LockUID(targetUID) -> saveMu -> s.mu.
func (s *Store) ImportPlayerTransfer(targetUID int32, raw []byte, backupDir string) (*TransferImportResult, error) {
	if s == nil || targetUID <= 0 {
		return nil, ErrGMPlayerNotFound
	}
	bundle, summary, warnings, err := decodeTransferBundle(raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(backupDir) == "" {
		return nil, fmt.Errorf("%w: backup directory is required", ErrSaveTransferInvalid)
	}

	unlockUID := s.LockUID(targetUID)
	defer unlockUID()

	s.mu.RLock()
	if s.players[targetUID] == nil {
		s.mu.RUnlock()
		return nil, ErrGMPlayerNotFound
	}
	s.mu.RUnlock()

	backupPath, err := s.GMBackupWithOptions(backupDir, GMBackupOptions{
		MaxKeep: defaultGMBackupKeepCount,
		MaxAge:  defaultGMBackupMaxAge,
	})
	if err != nil {
		return nil, fmt.Errorf("backup before import: %w", err)
	}

	now := time.Now().Unix()
	nowMS := strconv.FormatInt(time.Now().UnixMilli(), 10)
	liveSnapPath := snapshotFile()

	s.saveMu.Lock()
	defer s.saveMu.Unlock()

	s.mu.Lock()
	oldPlayer := s.players[targetUID]
	if oldPlayer == nil {
		s.mu.Unlock()
		return nil, ErrGMPlayerNotFound
	}
	targetAccountID := oldPlayer.AccountID
	oldName := oldPlayer.Name

	rekeyedShard := rekeyImportedShard(bundle.Shard, bundle.SourceUID, targetUID)
	if rekeyedShard.Players == nil || rekeyedShard.Players[targetUID] == nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: missing player profile in transfer payload", ErrSaveTransferInvalid)
	}

	// Preserve target credentials and account mapping; resolve nickname safely.
	impPlayer := rekeyedShard.Players[targetUID]
	impPlayer.UID = targetUID
	impPlayer.AccountID = targetAccountID
	impPlayer.UpdatedAt = now
	resolvedName := oldName
	if candidate := strings.TrimSpace(impPlayer.Name); candidate != "" {
		if existingUID, taken := s.playerByName[candidate]; taken && existingUID != targetUID {
			warnings = append(warnings, fmt.Sprintf("源存档昵称 %q 已被 UID %d 占用，已保留目标账号原昵称 %q", candidate, existingUID, oldName))
		} else {
			resolvedName = candidate
		}
	}
	impPlayer.Name = resolvedName
	if resolvedName != oldName {
		if s.playerByName == nil {
			s.playerByName = make(map[string]int32)
		}
		if oldName != "" && s.playerByName[oldName] == targetUID {
			delete(s.playerByName, oldName)
		}
		if resolvedName != "" {
			s.playerByName[resolvedName] = targetUID
		}
		s.markGlobalDirtyLocked()
	}

	// Clear all previous per-UID domains of targetUID so absent domains in source never linger.
	s.clearPlayerDomainsLocked(targetUID)

	// Install rekeyed per-UID domains into Store.
	if domainWarnings := s.installImportedPlayerDomainsLocked(targetUID, rekeyedShard, now, nowMS); len(domainWarnings) > 0 {
		warnings = append(warnings, domainWarnings...)
	}

	// Safely handle cross-server / cross-account guild references.
	if guildWarn := s.reconcileImportedGuildLocked(targetUID, bundle.SourceUID, bundle.SourceGuildID); guildWarn != "" {
		warnings = append(warnings, guildWarn)
	}

	// Raise ID allocators above imported entity IDs and clear transient battle state.
	if s.normalizeIDWatermarksLocked(rekeyedShard) {
		s.markGlobalDirtyLocked()
	}
	s.clearTransientPlayerRuntimeLocked(targetUID)

	s.markPlayerDirtyLocked(targetUID)
	if _, statErr := os.Stat(dbPathFor(liveSnapPath)); os.IsNotExist(statErr) {
		s.markGlobalDirtyLocked()
	}

	var (
		globalEnc *encodedDBSnapshot
		shardEnc  *encodedDBSnapshot
		hasShard  bool
		buildErr  error
	)
	needGlobal := s.globalDirty
	if needGlobal {
		globalEnc, buildErr = s.buildGlobalOnlyEncodedRLocked()
	}
	if buildErr == nil {
		shardEnc, hasShard, buildErr = s.buildPlayerShardEncodedRLocked(targetUID)
	}
	if buildErr == nil {
		if s.dirtyUIDs != nil {
			delete(s.dirtyUIDs, targetUID)
		}
		if needGlobal {
			s.globalDirty = false
		}
	}
	s.mu.Unlock()

	if buildErr != nil {
		return nil, fmt.Errorf("encode imported snapshot: %w", buildErr)
	}

	s.ForgetLoginInfoServed(targetUID)

	if globalEnc != nil {
		if err := saveEncodedDB(dbPathFor(liveSnapPath), globalEnc); err != nil {
			s.mu.Lock()
			s.markGlobalDirtyLocked()
			s.markPlayerDirtyLocked(targetUID)
			s.mu.Unlock()
			return nil, fmt.Errorf("persist global db: %w", err)
		}
	}
	if hasShard && shardEnc != nil {
		shardPath := shardPathForUID(liveSnapPath, targetUID)
		if err := saveEncodedDB(shardPath, shardEnc); err != nil {
			s.mu.Lock()
			s.markPlayerDirtyLocked(targetUID)
			s.mu.Unlock()
			return nil, fmt.Errorf("persist player shard: %w", err)
		}
		rememberShardDigest(shardPath, targetUID, shardEnc.sum)
	}

	return &TransferImportResult{
		TargetUID:     targetUID,
		TargetAccount: targetAccountID,
		Summary:       summary,
		BackupPath:    backupPath,
		Warnings:      warnings,
	}, nil
}

func cloneSnapshotViaJSON(snap *storeSnapshot) (*storeSnapshot, error) {
	raw, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	out := &storeSnapshot{}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, err
	}
	return out, nil
}

// prepareTransferBundleForExport strips credential/index mappings and reconstructible/temporary fields.
func prepareTransferBundleForExport(uid, sourceGuildID int32, nickname string, snap *storeSnapshot) *transferBundle {
	snap.Accounts = nil
	snap.PlayerByAccount = nil
	snap.PlayerByName = nil
	snap.TokenToUID = nil
	snap.AccountTokens = nil

	equips := snap.PlayerEquips[uid]
	snap.PlayerEquips = nil
	for _, e := range equips {
		if e != nil {
			e.UpdateTime = ""
		}
	}

	girls := snap.PlayerArmorGirls[uid]
	snap.PlayerArmorGirls = nil

	if p := snap.Players[uid]; p != nil {
		p.MaxExp = 0
		p.UpdatedAt = 0
		if p.PendingRemouldEquip != nil {
			p.PendingRemouldEquip.UpdateTime = ""
		}
	}
	if pve := snap.PlayerPveStates[uid]; pve != nil {
		pve.SettledReceipts = nil
		pve.ActiveSession = nil
	}
	for _, st := range snap.PlayerGacha[uid] {
		if st != nil {
			st.History = nil
		}
	}
	for _, it := range snap.PlayerItems[uid] {
		if it != nil {
			it.UpdateTime = ""
		}
	}
	for _, scb := range snap.PlayerSuperCatBalls[uid] {
		if scb != nil {
			scb.UpdateTime = ""
		}
	}
	for _, sg := range snap.PlayerSupportGirls[uid] {
		if sg != nil {
			sg.GetTime = 0
		}
	}

	return &transferBundle{
		SourceUID:     uid,
		SourceGuildID: sourceGuildID,
		Nickname:      nickname,
		Equips:        equips,
		ArmorGirls:    girls,
		Shard:         snap,
	}
}

// rekeyImportedShard re-keys all map[int32]V fields in shard from sourceUID to targetUID.
func rekeyImportedShard(shard *storeSnapshot, sourceUID, targetUID int32) *storeSnapshot {
	if shard == nil {
		return &storeSnapshot{}
	}
	if sourceUID == targetUID {
		return shard
	}
	out := &storeSnapshot{}
	srcVal := reflect.ValueOf(shard).Elem()
	dstVal := reflect.ValueOf(out).Elem()
	t := srcVal.Type()

	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		jsonName := jsonFieldName(sf)
		if jsonName == "" || isNonTransferSnapshotField(jsonName) && jsonName != "player_equips" && jsonName != "player_armor_girls" {
			continue
		}
		fv := srcVal.Field(i)
		if fv.Kind() != reflect.Map || fv.Len() == 0 {
			continue
		}
		if fv.Type().Key().Kind() != reflect.Int32 {
			continue
		}
		entry := fv.MapIndex(reflect.ValueOf(sourceUID))
		if !entry.IsValid() {
			// Fallback: if map has exactly 1 key (e.g. missing sourceUID), pick it.
			keys := fv.MapKeys()
			if len(keys) != 1 {
				continue
			}
			entry = fv.MapIndex(keys[0])
		}
		newMap := reflect.MakeMapWithSize(fv.Type(), 1)
		newMap.SetMapIndex(reflect.ValueOf(targetUID), entry)
		dstVal.Field(i).Set(newMap)
	}
	return out
}

// clearPlayerDomainsLocked deletes all per-UID game data for uid without touching
// global account credentials, tokens, or name/account indices. Caller must hold s.mu.
func (s *Store) clearPlayerDomainsLocked(uid int32) {
	delete(s.players, uid)
	delete(s.playerArmorGirls, uid)
	delete(s.playerSupportGirls, uid)
	delete(s.playerFormations, uid)
	delete(s.playerAutoSkillNames, uid)
	delete(s.playerAutoBattleConfigs, uid)
	delete(s.playerFriends, uid)
	delete(s.playerDIYGroups, uid)
	delete(s.powerBuyCounts, uid)
	delete(s.claimedExpTasks, uid)
	delete(s.claimedExpScores, uid)
	delete(s.redPointReads, uid)
	delete(s.playerPveStates, uid)
	delete(s.playerEquips, uid)
	delete(s.playerStones, uid)
	delete(s.playerEquipPreinstalls, uid)
	delete(s.playerSuperCatBalls, uid)
	delete(s.playerArmorGirlWeapons, uid)
	delete(s.playerItems, uid)
	delete(s.playerTasks, uid)
	delete(s.playerMails, uid)
	delete(s.playerHandbook, uid)
	delete(s.playerPurchases, uid)
	delete(s.storeRefreshes, uid)
	delete(s.playerGacha, uid)
	delete(s.homeStates, uid)
	delete(s.playerSigns, uid)
	delete(s.playerPrestiges, uid)
	delete(s.passStates, uid)
	delete(s.activityExtClaims, uid)
	delete(s.nineTaskStates, uid)
	delete(s.activityPvpStates, uid)
	delete(s.agSocialStates, uid)
	delete(s.mallExtStates, uid)
	delete(s.taskCounters, uid)
}

func (s *Store) installImportedPlayerDomainsLocked(uid int32, shard *storeSnapshot, now int64, nowMS string) []string {
	s.ensureShardMergeMaps()
	var warnings []string
	strictLegal := config.StrictLegalEquipEnabled()
	reasonCounts := make(map[string]int)
	sanitizedEquips := 0

	// Merge all per-UID fields (note: shard has no Accounts/PlayerByAccount/PlayerByName/TokenToUID/AccountTokens).
	// Install equips & supercatballs before ArmorGirls so refreshCombatLocked uses the new gear.
	if equips := shard.PlayerEquips[uid]; equips != nil {
		equipCfg := config.GetConfigManager()
		for _, e := range equips {
			if e == nil {
				continue
			}
			e.UpdateTime = s.NextEquipUpdateTime()
			NormalizeEquipSuitID(e, equipCfg)
			NormalizeEquipMainAttrs(e, equipCfg)
			NormalizeEquipExtraQuality(e, equipCfg)
			if strictLegal && equipCfg != nil && equipCfg.IsLoaded() {
				if changed, reasons := SanitizeEquipStrictLegal(e, equipCfg); changed {
					sanitizedEquips++
					for _, r := range reasons {
						reasonCounts[r]++
					}
				}
			}
		}
		s.playerEquips[uid] = equips
	}
	if balls := shard.PlayerSuperCatBalls[uid]; balls != nil {
		for _, scb := range balls {
			if scb != nil && scb.UpdateTime == "" {
				scb.UpdateTime = nowMS
			}
		}
		s.playerSuperCatBalls[uid] = balls
	}

	// 转移存档导入的是玩家导出前的真实状态：标记为已完成初始锁迁移，防止 mergeShardLocked
	// 误把玩家已主动锁定的妮欧(10000001)/布鲁(10000011)重置为解锁。
	if p := shard.Players[uid]; p != nil {
		p.StarterLockNormalized = true
	}

	// Clear equips/balls on shard temporarily or let mergeShardLocked copy everything else cleanly.
	s.mergeShardLocked(shard)

	if p := s.players[uid]; p != nil {
		if p.PendingRemouldEquip != nil {
			if p.PendingRemouldEquip.UpdateTime == "" {
				p.PendingRemouldEquip.UpdateTime = s.NextEquipUpdateTime()
			}
			if strictLegal {
				if equipCfg := config.GetConfigManager(); equipCfg != nil && equipCfg.IsLoaded() {
					if changed, reasons := SanitizeEquipStrictLegal(p.PendingRemouldEquip, equipCfg); changed {
						p.PendingRemouldEquip.UpdateTime = s.NextEquipUpdateTime()
						sanitizedEquips++
						for _, r := range reasons {
							reasonCounts[r]++
						}
					}
				}
			}
		}
		normalizeLegacyProfileOwned(p)
		if !normalizePlayerLevelExpLocked(p) && p.MaxExp == 0 && p.Level <= 1 {
			p.MaxExp = defaultCommanderInitMaxExp
		}
	}
	if sanitizedEquips > 0 {
		warnings = append(warnings, fmt.Sprintf("严格合法装备模式已自动校准 %d 件超模/非法装备至 6★ 合法上限（%s）", sanitizedEquips, summarizeSanitizeReasons(reasonCounts)))
	}
	if pve := s.playerPveStates[uid]; pve != nil {
		pve.UID = uid
	}
	for _, it := range s.playerItems[uid] {
		if it != nil && it.UpdateTime == "" {
			it.UpdateTime = s.nextItemUpdateTimeLocked()
		}
	}
	for _, st := range s.playerGacha[uid] {
		if st != nil && st.History == nil {
			st.History = []GachaHistoryEntry{}
		}
	}
	for _, sg := range s.playerSupportGirls[uid] {
		if sg != nil && sg.GetTime <= 0 {
			sg.GetTime = now
		}
	}

	agGrowth, agGrowthErr := config.GetAGGrowth()
	for _, ag := range s.playerArmorGirls[uid] {
		if ag == nil {
			continue
		}
		ag.PlayerUID = uid
		if ag.GetTime <= 0 {
			ag.GetTime = now
		}
		ts := s.nextArmorGirlUpdateTimeLocked()
		ag.UpdateTime = ts
		for _, sk := range ag.Skills {
			if sk != nil {
				sk.UpdateTime = ts
			}
		}
		NormalizeArmorGirlStar(ag)
		NormalizeArmorGirlRank(ag)

		if agGrowthErr == nil && agGrowth != nil {
			if meta, ok := agGrowth.Meta(ag.TableID); ok && meta != nil {
				maxLv := agGrowth.MaxLevel(ag.Star)
				if maxLv > 0 && ag.Level >= maxLv {
					ag.MaxExp = 0
				} else if need, ok := agGrowth.LevelExp(meta.Rare, ag.Level); ok {
					ag.MaxExp = need
				}
			}
		}
		s.refreshCombatLocked(ag)
		// refreshCombatLocked only updates ag.UpdateTime when combat changes; restore fresh monotonic ts.
		if ag.UpdateTime == "" {
			ag.UpdateTime = ts
		}
	}
	return warnings
}

func (s *Store) reconcileImportedGuildLocked(targetUID, sourceUID, sourceGuildID int32) string {
	oldGuildID := s.playerGuild[targetUID]
	keepExisting := sourceGuildID > 0 &&
		sourceGuildID == oldGuildID &&
		sourceUID == targetUID &&
		s.guilds[sourceGuildID] != nil &&
		s.guilds[sourceGuildID].IsMember(targetUID)
	if keepExisting {
		return ""
	}

	var warn string
	if sourceGuildID > 0 {
		if s.guilds[sourceGuildID] == nil {
			warn = fmt.Sprintf("源存档公会 %d 在本服不存在，已安全清零公会引用", sourceGuildID)
		} else {
			warn = fmt.Sprintf("跨号导入不继承源存档公会 %d 归属，已安全清零公会引用", sourceGuildID)
		}
	}
	if oldGuildID > 0 {
		if s.playerGuild != nil {
			delete(s.playerGuild, targetUID)
		}
		if g := s.guilds[oldGuildID]; g != nil {
			if g.Members != nil {
				delete(g.Members, targetUID)
			}
			if g.Applies != nil {
				delete(g.Applies, targetUID)
			}
			if g.Invites != nil {
				delete(g.Invites, targetUID)
			}
			if len(g.Members) == 0 {
				delete(s.guilds, oldGuildID)
			} else if g.PresidentUID == targetUID {
				var minUID int32
				for mUID := range g.Members {
					if minUID == 0 || mUID < minUID {
						minUID = mUID
					}
				}
				if minUID > 0 {
					g.PresidentUID = minUID
					if m := g.Members[minUID]; m != nil {
						m.PermissionLevel = 1
					}
				}
			}
		}
		s.markGlobalDirtyLocked()
		if warn == "" {
			warn = fmt.Sprintf("已清理目标账号原公会 %d 归属", oldGuildID)
		}
	}
	return warn
}

func (s *Store) clearTransientPlayerRuntimeLocked(uid int32) {
	if s.lastWonBattle != nil {
		delete(s.lastWonBattle, uid)
	}
	if s.battleTelemetry != nil {
		delete(s.battleTelemetry, uid)
	}
	if s.newlyFinishedTasks != nil {
		delete(s.newlyFinishedTasks, uid)
	}
	delete(s.partialTaskIDs, uid)
	for sid, sess := range s.battleSessions {
		if sess != nil && sess.UID == uid {
			delete(s.battleSessions, sid)
		}
	}
}
