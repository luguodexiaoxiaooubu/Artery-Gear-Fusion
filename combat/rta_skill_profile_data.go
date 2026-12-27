package combat

import "server/config"

// applySkillAllStructuredProfile 直接读取引擎权威的 skillall_* 结构化规则表，为长尾战姬补全
// 精确的驱散/净化/推拉条/追加回合/CD 变动/引爆/状态施加/协战画像，降低对中文文案正则的脆弱依赖。
// 仅解析主动施放期效果（eff.Event == ""），绝不把被动触发误计入主动技画像。
func applySkillAllStructuredProfile(sk *CombatSkill, lv int32, mgr *config.ConfigManager, p *rtaSkillProfile) bool {
	if sk == nil || sk.OverviewID <= 0 || p == nil {
		return false
	}
	return readRTAStructuredEffects(sk, lv, mgr, p, nil)
}

// The draft survey also needs the exact payload of a status. Keep the
// hand-authored tactical override separate from the structured projection.
func readRTAStructuredEffects(sk *CombatSkill, lv int32, mgr *config.ConfigManager, p *rtaSkillProfile, kit *RTADraftKit) bool {
	key := SkillFWLiveSkillKey(false, sk.OverviewID, lv)
	rule, ok := skillAllLookup(key, sk)
	if !ok && lv != 1 {
		rule, ok = skillAllLookup(SkillFWLiveSkillKey(false, sk.OverviewID, 1), sk)
	}
	if !ok || len(rule.Effects) == 0 {
		return false
	}

	isAllyAudience := func(aud string) bool {
		switch aud {
		case "self", "allies", "other-allies", "random-allies", "lowest-hp-ally":
			return true
		case "selected":
			return !p.isEnemyPool
		default:
			return false
		}
	}
	isEnemyAudience := func(aud string) bool {
		switch aud {
		case "enemies", "other-enemies", "random-enemies":
			return true
		case "selected":
			return p.isEnemyPool
		default:
			return false
		}
	}

	classifyState := func(stateID int32, aud string) {
		if stateID <= 0 {
			return
		}
		allyAud := isAllyAudience(aud)
		enemyAud := isEnemyAudience(aud)
		inf := stateID
		typ := int32(0)
		itemShow := int32(0)
		if mgr != nil {
			if meta, has := cachedBuffStateMeta(mgr, stateID); has {
				if meta.influence != 0 {
					inf = meta.influence
				}
				typ = meta.typ
				itemShow = meta.itemShow
			}
		}
		if itemShow == 50999701 || inf == BuffInfluenceShield {
			if allyAud {
				p.grantsShield = true
			}
		}
		if itemShow == 50999551 || inf == BuffInfluenceInvincible || inf == 5047 {
			if allyAud {
				if p.isEnemyPool && aud == "self" {
					p.grantsSelfInvinc = true
				} else {
					p.grantsInvincible = true
				}
			}
		}
		if itemShow == 50999001 {
			if allyAud {
				p.grantsAtkUp = true
				p.grantsAtkSpdBuff = true
				if p.isEnemyPool && (aud == "allies" || aud == "other-allies") {
					p.grantsTeamAtkUp = true
				}
			}
		}
		switch inf {
		case BuffInfluenceImmunity, 5049:
			if allyAud {
				p.grantsImmunity = true
			}
		case BuffInfluenceImmortal, 5048:
			if allyAud && p.isEnemyPool && aud == "allies" {
				p.grantsTeamImmortal = true
			}
		case BuffInfluenceDowntime, BuffInfluenceStun, BuffInfluenceSkillLock, BuffInfluenceTaunt:
			if enemyAud {
				p.appliesHardCC = true
			}
		case autoPrioInfluenceDefDown:
			if enemyAud {
				p.appliesHighDebuff = true
				p.grantsDefDown = true
			}
		case BuffInfluenceBanHeal, BuffInfluenceBanIncrease, BuffInfluenceMark, autoPrioInfluenceSpdDown:
			if enemyAud {
				p.appliesHighDebuff = true
			}
		case 5007:
			if enemyAud {
				p.inflictsCoreBroken = true
			}
		case BuffStateInfluenceCorrosion, BuffStateInfluenceElectric, BuffStateInfluenceBurn:
			if enemyAud {
				p.appliesDOT = true
				if kit != nil {
					switch inf {
					case BuffStateInfluenceBurn:
						kit.Burn = true
					case BuffStateInfluenceElectric:
						kit.Shock = true
					case BuffStateInfluenceCorrosion:
						kit.Corrosion = true
					}
				}
			}
		default:
			if allyAud && !p.isEnemyPool && typ == 1 {
				p.grantsAtkSpdBuff = true
			}
		}
	}

	appliedAny := false
	for i := range rule.Effects {
		eff := &rule.Effects[i]
		// 跳过被动/事件响应条款（如受击触发、队友回合结束触发等），仅提取主动释放效果。
		if eff.Event != "" || eff.Phase == "event" {
			continue
		}
		appliedAny = true

		switch eff.Action {
		case SkillFWOpHeal:
			if isAllyAudience(eff.Audience) {
				p.isHeal = true
			}
		case SkillFWOpShield:
			if isAllyAudience(eff.Audience) {
				p.grantsShield = true
			}
		case SkillFWOpDispel:
			if isEnemyAudience(eff.Audience) {
				p.dispelsEnemy = true
				if eff.Audience == "enemies" && !p.isAOE {
					p.dispelsAllEnemies = true
				}
			}
		case SkillFWOpCleanse:
			if isAllyAudience(eff.Audience) {
				p.cleansesAllies = true
				if eff.Audience == "allies" {
					p.cleansesTeamAll = true
				} else if eff.Audience == "self" && !p.cleansesTeamAll {
					p.cleansesSelfOnly = true
				}
			}
		case SkillFWOpTransferStatus:
			if eff.TransferKind == "buff" && isAllyAudience(eff.Audience) {
				p.dispelsEnemy = true
			} else if eff.TransferKind == "debuff" && isEnemyAudience(eff.Audience) {
				p.cleansesAllies = true
			}
		case SkillFWOpShortenStatus:
			if isEnemyAudience(eff.Audience) && (eff.StatusFilter == "buff" || eff.StatusFilter == "any" || eff.StatusFilter == "") {
				p.dispelsEnemy = true
			}
		case SkillFWOpExtendStatus:
			if isAllyAudience(eff.Audience) && (eff.StatusFilter == "buff" || eff.StatusFilter == "any") {
				p.extendsAllyBuffs = true
			} else if isEnemyAudience(eff.Audience) && (eff.StatusFilter == "debuff" || eff.StatusFilter == "any") {
				p.extendsEnemyDebuffs = true
			}
		case SkillFWOpGauge:
			frac := float32(0)
			if eff.Value.Basis == "flat" && eff.Value.Numerator != 0 {
				den := eff.Value.Denominator
				if den == 0 {
					den = 100
				}
				frac = float32(eff.Value.Numerator) / float32(den)
			}
			if isAllyAudience(eff.Audience) && frac >= 0 {
				p.pushesAllyGauge = true
				if eff.Audience == "self" {
					if frac > p.selfGaugePushPct && frac <= 1.5 {
						p.selfGaugePushPct = frac
					}
				} else if frac > p.allyGaugePushPct && frac <= 1.5 {
					p.allyGaugePushPct = frac
				}
			} else if isEnemyAudience(eff.Audience) && frac <= 0 {
				p.pullsEnemyGauge = true
				pull := -frac
				if pull > p.enemyGaugePullPct && pull <= 1.5 {
					p.enemyGaugePullPct = pull
				}
			}
		case SkillFWOpExtraTurn:
			p.grantsExtraTurn = true
			if eff.Audience == "self" {
				if p.selfExtraTurnMode == rtaSelfExtraNone {
					switch eff.Condition.Kind {
					case "critical":
						p.selfExtraTurnMode = rtaSelfExtraOnCrit
					default:
						p.selfExtraTurnMode = rtaSelfExtraAlways
					}
				}
			} else if isAllyAudience(eff.Audience) {
				p.grantsAllyExtraTurn = true
				if eff.Audience == "other-allies" {
					p.excludesSelfAlly = true
				}
			}
		case SkillFWOpCD:
			if isAllyAudience(eff.Audience) {
				if eff.CDMode == "reset" {
					if eff.Audience != "self" {
						p.reducesAllyCD = 99
					} else {
						p.isSelfOnlyCDCut = true
					}
				} else if eff.Value.Basis == "flat" && eff.Value.Numerator < 0 {
					cut := int32(-eff.Value.Numerator)
					if eff.Value.Denominator > 1 {
						cut = int32(-eff.Value.Numerator / eff.Value.Denominator)
					}
					if eff.Audience == "self" {
						p.isSelfOnlyCDCut = true
					} else if cut > p.reducesAllyCD {
						p.reducesAllyCD = cut
					}
				}
			} else if isEnemyAudience(eff.Audience) && eff.Value.Basis == "flat" && eff.Value.Numerator > 0 {
				ext := int32(eff.Value.Numerator)
				if eff.Value.Denominator > 1 {
					ext = int32(eff.Value.Numerator / eff.Value.Denominator)
				}
				if ext > p.extendsEnemyCD {
					p.extendsEnemyCD = ext
				}
			}
		case SkillFWOpDetonate:
			switch eff.DetonateKind {
			case "burn":
				p.detonatesBurn = true
			case "shock":
				p.detonatesShock = true
			case "any", "":
				p.detonatesAllDOT = true
			}
			if eff.Value.Basis == "flat" && eff.Value.Numerator > 0 && eff.Value.Denominator > 0 {
				if f := float64(eff.Value.Numerator) / float64(eff.Value.Denominator); f > p.detonateFactor {
					p.detonateFactor = f
				}
			}
		case SkillFWOpAllyAssist:
			p.triggersAllyAssist = true
		case SkillFWOpApplyStatus:
			if eff.IgnoreResistance {
				p.ignoresStatusRes = true
			}
			if eff.StateID > 0 {
				classifyState(eff.StateID, eff.Audience)
			}
			for _, sid := range eff.StateChoices {
				classifyState(sid, eff.Audience)
			}
		}
	}
	return appliedAny
}
