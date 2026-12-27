package handler

import (
	"server/config"
	"server/game"
	"sync"
)

// First five entries are the preferred lineup in draft order. The last
// three are substitutes. Never treat these IDs as a legal-pick whitelist.
type rtaDraftDesign struct {
	id, name, theme string
	tier            rtaBotTier
	units           [8]int32
}

var rtaDraftDesigns = []rtaDraftDesign{
	{"v3_relay", "双拉斩击", "rush", rtaBotTierGrandmaster, [8]int32{10000063, 10000090, 10000079, 10000058, 10000081, 10000037, 10000064, 10000085}},
	{"v3_breach", "破甲齐射", "rush", rtaBotTierGrandmaster, [8]int32{10000094, 10000097, 10000001, 10000007, 10000106, 10000025, 10000048, 10000065}},
	{"v3_assault", "夜袭收割", "rush", rtaBotTierGrandmaster, [8]int32{10000075, 10000059, 10000126, 10000057, 10000093, 10000078, 10000064, 10000086}},
	{"v3_pincer", "飞翼夹击", "rush", rtaBotTierGrandmaster, [8]int32{10000120, 10000013, 10000052, 10000112, 10000034, 10000003, 10000099, 10000019}},
	{"v3_reverb", "击退接力", "control", rtaBotTierGrandmaster, [8]int32{10000042, 10000073, 10000036, 10000119, 10000071, 10000020, 10000041, 10000057}},
	{"v3_quarantine", "冷却封锁", "control", rtaBotTierGrandmaster, [8]int32{10000033, 10000115, 10000067, 10000139, 10000017, 10000080, 10000109, 10000048}},
	{"v3_cage", "双驱围杀", "control", rtaBotTierGrandmaster, [8]int32{10000062, 10000035, 10000027, 10000083, 10000100, 10000044, 10000055, 10000011}},
	{"v3_venom", "腐蚀围猎", "dot", rtaBotTierGrandmaster, [8]int32{10000096, 10000141, 10000012, 10000038, 10000086, 10000024, 10000056, 10000049}},
	{"v3_fuse", "异常引爆", "dot", rtaBotTierGrandmaster, [8]int32{10000056, 10000076, 10000102, 10000047, 10000098, 10000043, 10000026, 10000034}},
	{"v3_arc", "复合异常", "dot", rtaBotTierGrandmaster, [8]int32{10000031, 10000012, 10000007, 10000026, 10000065, 10000096, 10000038, 10000049}},
	{"v3_fort", "铁卫护盾", "wall", rtaBotTierGrandmaster, [8]int32{10000068, 10000093, 10000130, 10000074, 10000081, 10000144, 10000127, 10000021}},
	{"v3_pact", "援护续航", "wall", rtaBotTierGrandmaster, [8]int32{10000107, 10000105, 10000110, 10000104, 10000106, 10000057, 10000051, 10000055}},
	{"v3_revenant", "复苏反击", "revive", rtaBotTierGrandmaster, [8]int32{10000071, 10000070, 10000101, 10000069, 10000097, 10000108, 10000055, 10000060}},
	{"v3_phoenix", "再起突袭", "revive", rtaBotTierGrandmaster, [8]int32{10000004, 10000108, 10000074, 10000078, 10000032, 10000071, 10000064, 10000041}},
	{"v3_ambush", "拦截反打", "react", rtaBotTierGrandmaster, [8]int32{10000016, 10000055, 10000138, 10000057, 10000098, 10000069, 10000083, 10000049}},
	{"v3_thorns", "刃甲反击", "react", rtaBotTierGrandmaster, [8]int32{10000157, 10000068, 10000069, 10000046, 10000106, 10000070, 10000100, 10000073}},
	{"v3_stance", "双形突围", "morph", rtaBotTierGrandmaster, [8]int32{10000046, 10000066, 10000063, 10000080, 10000086, 10000016, 10000058, 10000085}},
	{"v3_duel", "战术变身", "morph", rtaBotTierGrandmaster, [8]int32{10000016, 10000066, 10000037, 10000008, 10000019, 10000009, 10000079, 10000071}},
	{"v3_reserves", "逆风收割", "gamble", rtaBotTierGrandmaster, [8]int32{10000060, 10000046, 10000077, 10000023, 10000101, 10000015, 10000058, 10000081}},
	{"v3_denial", "封核追击", "hunt", rtaBotTierGrandmaster, [8]int32{10000146, 10000002, 10000062, 10000039, 10000098, 10000130, 10000059, 10000065}},
	{"v3_cadence", "轻装轮转", "low", rtaBotTierGrandmaster, [8]int32{10000023, 10000052, 10000098, 10000020, 10000061, 10000079, 10000058, 10000014}},
	{"v3_outpost", "轻装防线", "low", rtaBotTierGrandmaster, [8]int32{10000065, 10000014, 10000064, 10000050, 10000032, 10000030, 10000011, 10000006}},

	{"v3_jetstream", "迅雷穿阵", "rush", rtaBotTierApex, [8]int32{10000191, 10000201, 10000112, 10000090, 10000197, 10000115, 10000193, 10000120}},
	{"v3_comet", "贯穿双核", "rush", rtaBotTierApex, [8]int32{10000221, 10040011, 10000079, 10000097, 10000192, 10000140, 10000126, 10000124}},
	{"v3_talon", "超速追猎", "rush", rtaBotTierApex, [8]int32{10000190, 10000075, 10000126, 10000013, 10000218, 10000090, 10000059, 10000197}},
	{"v3_crescent", "破防横扫", "rush", rtaBotTierApex, [8]int32{10000139, 10040026, 10000193, 10000094, 10000172, 10000062, 10000201, 10000120}},
	{"v3_tide", "退条封锁", "control", rtaBotTierApex, [8]int32{10040012, 10000168, 10000140, 10000112, 10000197, 10040023, 10000162, 10000108}},
	{"v3_eclipse", "驱散延迟", "control", rtaBotTierApex, [8]int32{10000115, 10000161, 10000138, 10000217, 10000098, 10000033, 10000179, 10000067}},
	{"v3_frost", "控制连袭", "control", rtaBotTierApex, [8]int32{10000042, 10000222, 10000048, 10000197, 10040014, 10040015, 10000119, 10000100}},
	{"v3_battery", "异常连爆", "dot", rtaBotTierApex, [8]int32{10040051, 10000076, 10000053, 10000166, 10000185, 10000143, 10000096, 10000129}},
	{"v3_toxin", "持续侵蚀", "dot", rtaBotTierApex, [8]int32{10000143, 10000038, 10000141, 10000026, 10000197, 10000053, 10000056, 10000108}},
	{"v3_storm", "异常重压", "dot", rtaBotTierApex, [8]int32{10040024, 10000056, 10000070, 10000076, 10000192, 10000031, 10040051, 10000098}},
	{"v3_bulwark", "双墙消耗", "wall", rtaBotTierApex, [8]int32{10000198, 10000156, 10000178, 10000193, 10000081, 10000068, 10000130, 10000109}},
	{"v3_citadel", "盾阵破核", "wall", rtaBotTierApex, [8]int32{10000219, 10000130, 10000068, 10000146, 10000170, 10000157, 10000002, 10000128}},
	{"v3_sanctuary", "免疫守势", "wall", rtaBotTierApex, [8]int32{10000172, 10000144, 10000160, 10000147, 10000108, 10000120, 10000183, 10000099}},
	{"v3_echo", "再起协击", "revive", rtaBotTierApex, [8]int32{10000108, 10000217, 10000220, 10000002, 10000124, 10000215, 10000222, 10000197}},
	{"v3_oath", "复活锁血", "revive", rtaBotTierApex, [8]int32{10000215, 10000162, 10000124, 10000185, 10000198, 10000071, 10000060, 10000146}},
	{"v3_ascent", "复苏强攻", "revive", rtaBotTierApex, [8]int32{10000220, 10000004, 10000191, 10040014, 10000101, 10000090, 10000172, 10000071}},
	{"v3_mirror", "闪避狙击", "react", rtaBotTierApex, [8]int32{10040022, 10000190, 10000197, 10000162, 10000156, 10000120, 10000075, 10000139}},
	{"v3_quills", "反击净化", "react", rtaBotTierApex, [8]int32{10000178, 10000216, 10000068, 10000144, 10000185, 10000069, 10000197, 10000008}},
	{"v3_escort", "协战斩首", "assist", rtaBotTierApex, [8]int32{10000217, 10000222, 10000002, 10040021, 10000098, 10000108, 10000059, 10000139}},
	{"v3_salvo", "援护穿甲", "assist", rtaBotTierApex, [8]int32{10000197, 10000002, 10040015, 10000120, 10040011, 10000217, 10000192, 10000090}},
	{"v3_gear", "变身强攻", "morph", rtaBotTierApex, [8]int32{10000066, 10000218, 10000046, 10000191, 10000144, 10000016, 10000192, 10000126}},
	{"v3_finale", "禁复活收割", "hunt", rtaBotTierApex, [8]int32{10000162, 10040022, 10000075, 10000185, 10000198, 10000130, 10000146, 10000002}},
	{"v3_tempo", "再动减冷却", "cycle", rtaBotTierApex, [8]int32{10000218, 10000077, 10000090, 10000185, 10000128, 10000063, 10000098, 10000115}},
	{"v3_reprisal", "反制反击", "safe", rtaBotTierApex, [8]int32{10000112, 10000008, 10000059, 10000120, 10000046, 10000138, 10000009, 10000197}},

	{"v3_zenith", "双速破阵", "rush", rtaBotTierMythic, [8]int32{10000191, 10040014, 10000120, 10000201, 10000221, 10040011, 10000112, 10000185}},
	{"v3_nova", "多核强袭", "rush", rtaBotTierMythic, [8]int32{10000193, 10000090, 10040023, 10000197, 10000190, 10000126, 10000115, 10000124}},
	{"v3_trident", "贯穿接力", "rush", rtaBotTierMythic, [8]int32{10040026, 10000139, 10000097, 10000192, 10000218, 10040041, 10000201, 10000062}},
	{"v3_abyss", "先驱后控", "control", rtaBotTierMythic, [8]int32{10000138, 10040012, 10000115, 10000198, 10000197, 10000161, 10000191, 10000217}},
	{"v3_vortex", "控条追击", "control", rtaBotTierMythic, [8]int32{10000168, 10000192, 10040031, 10000162, 10000185, 10000112, 10040023, 10000139}},
	{"v3_cipher", "驱散强控", "control", rtaBotTierMythic, [8]int32{10000161, 10000191, 10000222, 10040052, 10000178, 10000062, 10000197, 10000217}},
	{"v3_reactor", "多源引爆", "dot", rtaBotTierMythic, [8]int32{10000143, 10040051, 10000076, 10000166, 10000218, 10000056, 10000053, 10000197}},
	{"v3_cascade", "驱散侵蚀", "dot", rtaBotTierMythic, [8]int32{10000053, 10000166, 10000143, 10000185, 10000068, 10000141, 10040051, 10000197}},
	{"v3_bastion", "盾反双核", "wall", rtaBotTierMythic, [8]int32{10000198, 10000068, 10000217, 10000197, 10040016, 10000219, 10000144, 10000216}},
	{"v3_haven", "免疫消耗", "wall", rtaBotTierMythic, [8]int32{10000172, 10000120, 10000219, 10000130, 10000185, 10000160, 10000198, 10000192}},
	{"v3_rebirth", "复活再动", "revive", rtaBotTierMythic, [8]int32{10000124, 10000215, 10000218, 10040011, 10000162, 10000220, 10000197, 10000090}},
	{"v3_immortal", "复苏双核", "revive", rtaBotTierMythic, [8]int32{10000220, 10000108, 10000198, 10000193, 10000221, 10000215, 10000124, 10000197}},
	{"v3_hunter", "闪避反打", "react", rtaBotTierMythic, [8]int32{10000190, 10000216, 10000217, 10000197, 10040022, 10000198, 10000178, 10000185}},
	{"v3_retort", "后手破核", "react", rtaBotTierMythic, [8]int32{10000219, 10040022, 10000068, 10000185, 10000162, 10000215, 10000190, 10000198}},
	{"v3_lance", "援击穿防", "assist", rtaBotTierMythic, [8]int32{10000222, 10000197, 10000201, 10000002, 10000192, 10000217, 10000108, 10040011}},
	{"v3_crossfire", "双援反制", "assist", rtaBotTierMythic, [8]int32{10000108, 10000217, 10000190, 10000138, 10040026, 10000222, 10000198, 10000197}},
	{"v3_shift", "变阵锁血", "morph", rtaBotTierMythic, [8]int32{10000046, 10000162, 10000218, 10000191, 10000215, 10000066, 10000138, 10000192}},
	{"v3_verdict", "多核禁复活", "hunt", rtaBotTierMythic, [8]int32{10000130, 10000162, 10040022, 10000197, 10000139, 10000146, 10000191, 10000002}},
	{"v3_infinity", "连续再动", "cycle", rtaBotTierMythic, [8]int32{10000090, 10000218, 10000063, 10000197, 10000192, 10000124, 10000139, 10000077}},
	{"v3_silence", "压制反击", "safe", rtaBotTierMythic, [8]int32{10000138, 10000115, 10000046, 10000197, 10000126, 10000008, 10000112, 10000192}},
}

type rtaDraftPools struct {
	designs map[string]rtaDraftDesign
	pools   map[rtaBotTier][]string
}

var rtaPoolIndex = func() rtaDraftPools {
	p := rtaDraftPools{designs: make(map[string]rtaDraftDesign), pools: map[rtaBotTier][]string{
		rtaBotTierGrandmaster: append([]string(nil), rtaBotStrategies...),
		rtaBotTierApex:        append([]string(nil), rtaBotApexStrategies...),
	}}
	for _, d := range rtaDraftDesigns {
		p.designs[d.id] = d
		p.pools[d.tier] = append(p.pools[d.tier], d.id)
	}
	return p
}()

func rtaStrategyPool(tier rtaBotTier) []string {
	if pool := rtaPoolIndex.pools[tier]; len(pool) > 0 {
		return pool
	}
	return rtaPoolIndex.pools[rtaBotTierGrandmaster]
}

// The public identity and high-level style follow the parent tactic.
func rtaParentStrategy(id string) string {
	switch rtaPoolIndex.designs[id].theme {
	case "rush":
		return rtaBotStrategyApexSpdCleave
	case "control":
		return rtaBotStrategyApexStripLockdown
	case "assist":
		return rtaBotStrategyApexAssistSnipe
	case "revive":
		return rtaBotStrategyApexImmortalRevive
	case "wall":
		return rtaBotStrategyApexJessieWall
	case "react":
		return rtaBotStrategyApexReactiveCounter
	case "dot":
		return rtaBotStrategyDotDetonate
	case "low":
		return rtaBotStrategyLowStarPerpetual
	case "gamble", "morph":
		return rtaBotStrategyBerserkLowHP
	case "hunt":
		return rtaBotStrategySpeedCleave
	case "safe":
		return rtaBotStrategyCounterBruiser
	case "cycle":
		return rtaBotStrategyTempoControl
	}
	return id
}

var rtaExtendedBlueprints = sync.OnceValue(func() map[string]rtaBotBlueprint {
	cfg := config.GetConfigManager()
	result := make(map[string]rtaBotBlueprint, len(rtaDraftDesigns))
	for _, d := range rtaDraftDesigns {
		b := rtaBotBlueprint{ID: d.id, Name: d.name, Apex: d.tier.isApexOrHigher(), PureLowStar: d.theme == "low"}
		for i, id := range d.units {
			slot := rtaBotBlueprintSlot{TableID: id, Archetype: game.DefaultRTABotArchetypeFor(cfg, id), SpeedPriority: rtaBotDefaultSpeedPriorityForRole(rtaBotRoleOf(cfg, id))}
			if b.Apex {
				slot.Archetype = game.ApexRTABotArchetypeFor(cfg, id)
				slot.SlowBuild = game.ApexRTABotSlowBuildFor(id)
				slot.SpeedPriority = rtaBotDefaultSpeedPriorityForRole(rtaBotApexRoleOf(cfg, id))
				if m, ok := rtaBotApexMetaByID[id]; ok {
					slot.SpeedPriority = m.SpeedPriority
					slot.SlowBuild = slot.SlowBuild || m.SlowBuild
				}
			} else if m, ok := rtaBotMetaByID[id]; ok {
				slot.Archetype = m.Archetype
				slot.SpeedPriority = m.SpeedPriority
			}
			if i < 5 {
				b.Core = append(b.Core, slot)
			} else {
				b.Flex = append(b.Flex, slot)
			}
		}
		result[b.ID] = b
	}
	return result
})
