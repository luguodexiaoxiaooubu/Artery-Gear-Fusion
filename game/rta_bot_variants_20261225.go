package game

import "server/config"

// rtaBotHeroVariant 描述同一战姬的一套额外 100% 合法构筑变体（变体 0 为 rtaBotApexHeroRecipes 主流构筑，
// 变体 >=1 为战前按 MatchSeed 确定性锁定的第二流派，绝不随 BP 中途临时换装作弊）。
type rtaBotHeroVariant struct {
	name      string
	recipe    rtaBotEquipRecipe
	slowBuild bool
}

// rtaBotApexHeroVariants 为 10 名多面手核心战姬提供 2 套合法天梯主流出装（均仅使用 15 套合法 6★ Q5 套装，
// 并经过 botApexEquipRecipeForVariant 的禁暴/必暴/控血三道硬守卫）。
var rtaBotApexHeroVariants = map[int32][]rtaBotHeroVariant{
	10000201: { // 超武装.零四：变体1=爆伤穿透一击核（1211+1218）
		{
			name: "critdmg_pen_nuke",
			recipe: rtaBotEquipRecipe{
				suit4:       1211,
				suit2:       1218,
				slotSuits:   makeSuitLayout4Plus2(1211, 1218),
				slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
				slot4Alt:    agAttrAtkVary,
				subPriority: []int32{agAttrCrit, agAttrCmul, agAttrSpd, agAttrAtkVary, agAttrAtk, agAttrHPVary, agAttrDefVary},
			},
		},
	},
	10000198: { // 超武装.希尔维娅：变体1=反击免疫高防双暴控血（1207+1208，严格 avoidHP）
		{
			name: "counter_immune_def",
			recipe: rtaBotEquipRecipe{
				suit4:       1207,
				suit2:       1208,
				slotSuits:   makeSuitLayout4Plus2(1207, 1208),
				slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrDefVary},
				slot4Alt:    agAttrDefVary,
				subPriority: []int32{agAttrDefVary, agAttrCrit, agAttrCmul, agAttrSpd, agAttrDef, agAttrRes, agAttrAtkVary},
				avoidHP:     true,
			},
		},
	},
	10000217: { // 至暗骑士.维多利亚：变体1=反击免疫高命半肉（1207+1208）
		{
			name:      "counter_immune_bruiser",
			slowBuild: true,
			recipe: rtaBotEquipRecipe{
				suit4:       1207,
				suit2:       1208,
				slotSuits:   makeSuitLayout4Plus2(1207, 1208),
				slotMain:    [7]int32{4: agAttrHPVary, 5: agAttrHPVary, 6: agAttrAcc},
				slot4Alt:    agAttrHPVary,
				subPriority: []int32{agAttrHPVary, agAttrAcc, agAttrDefVary, agAttrHP, agAttrDef, agAttrRes, agAttrSpd},
			},
		},
	},
	10000062: { // 白薇骑士.伊莎贝尔：变体1=高速免疫防控先手（1210+1208）
		{
			name: "speed_immune_stripper",
			recipe: rtaBotEquipRecipe{
				suit4:       1210,
				suit2:       1208,
				slotSuits:   makeSuitLayout4Plus2(1210, 1208),
				slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAcc},
				slot4Alt:    agAttrHPVary,
				subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef, agAttrRes},
			},
		},
	},
	10000068: { // 王牌骑士.杰西：变体1=反击免疫沉底纯肉禁暴（1207+1208，严格 noCrit）
		{
			name:      "counter_immune_wall",
			slowBuild: true,
			recipe: rtaBotEquipRecipe{
				suit4:       1207,
				suit2:       1208,
				slotSuits:   makeSuitLayout4Plus2(1207, 1208),
				slotMain:    [7]int32{4: agAttrHPVary, 5: agAttrHPVary, 6: agAttrRes},
				slot4Alt:    agAttrHPVary,
				subPriority: []int32{agAttrHPVary, agAttrRes, agAttrDefVary, agAttrHP, agAttrDef, agAttrAcc, agAttrAtkVary},
				noCrit:      true,
			},
		},
	},
	10000090: { // 苍蓝明星.希里乌斯：变体1=极速免疫防插队输出（1210+1208）
		{
			name: "speed_immune_burst",
			recipe: rtaBotEquipRecipe{
				suit4:       1210,
				suit2:       1208,
				slotSuits:   makeSuitLayout4Plus2(1210, 1208),
				slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
				slot4Alt:    agAttrAtkVary,
				subPriority: []int32{agAttrSpd, agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrAtk, agAttrHPVary, agAttrDefVary},
			},
		},
	},
	10000081: { // 四天刃.神乐：变体1=高抗反应插队奶（1205+1216）
		{
			name: "res_reaction_healer",
			recipe: rtaBotEquipRecipe{
				suit4:       1205,
				suit2:       1216,
				slotSuits:   makeSuitLayout4Plus2(1205, 1216),
				slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrRes},
				slot4Alt:    agAttrHPVary,
				subPriority: []int32{agAttrRes, agAttrSpd, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef},
			},
		},
	},
	10000063: { // 爱丽丝：变体1=极速反应反插队拉条（1210+1216）
		{
			name: "speed_reaction_opener",
			recipe: rtaBotEquipRecipe{
				suit4:       1210,
				suit2:       1216,
				slotSuits:   makeSuitLayout4Plus2(1210, 1216),
				slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrHPVary},
				slot4Alt:    agAttrHPVary,
				subPriority: []int32{agAttrSpd, agAttrHPVary, agAttrDefVary, agAttrRes, agAttrHP, agAttrDef},
			},
		},
	},
	10000046: { // 三天刃.修罗：变体1=反击免疫残局半肉（1207+1208）
		{
			name:      "counter_immune_bruiser",
			slowBuild: true,
			recipe: rtaBotEquipRecipe{
				suit4:       1207,
				suit2:       1208,
				slotSuits:   makeSuitLayout4Plus2(1207, 1208),
				slotMain:    [7]int32{4: agAttrHPVary, 5: agAttrCmul, 6: agAttrHPVary},
				slot4Alt:    agAttrHPVary,
				subPriority: []int32{agAttrHPVary, agAttrCrit, agAttrCmul, agAttrDefVary, agAttrHP, agAttrRes, agAttrSpd},
			},
		},
	},
	10000130: { // 镰之魔法少女.乌娜：变体1=高抗免疫极限生命禁暴（1205+1208，严格 noCrit）
		{
			name: "res_immune_hp_wall",
			recipe: rtaBotEquipRecipe{
				suit4:       1205,
				suit2:       1208,
				slotSuits:   makeSuitLayout4Plus2(1205, 1208),
				slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrHPVary},
				slot4Alt:    agAttrHPVary,
				subPriority: []int32{agAttrHPVary, agAttrRes, agAttrSpd, agAttrHP, agAttrDefVary, agAttrDef, agAttrAtkVary},
				noCrit:      true,
			},
		},
	},
}

// rtaBotVariantHeroOrder 保证确定性遍历顺序（不依赖 Go map 随机迭代）。
var rtaBotVariantHeroOrder = []int32{
	10000201, 10000198, 10000217, 10000062, 10000068,
	10000090, 10000081, 10000063, 10000046, 10000130,
}

// RTABotBuildVariantCount 返回指定战姬支持的合法构筑总数（1=仅默认主构筑，>=2 含可切换变体）。
func RTABotBuildVariantCount(tableID int32) int {
	return 1 + len(rtaBotApexHeroVariants[tableID])
}

// RTABotBuildVariantSlowBuild 返回指定战姬在 variant 下的慢速/沉底标记（override=true 时应覆盖默认 SlowBuild）。
func RTABotBuildVariantSlowBuild(tableID, variant int32) (slow bool, override bool) {
	if variant <= 0 {
		return false, false
	}
	list := rtaBotApexHeroVariants[tableID]
	idx := int(variant - 1)
	if idx < 0 || idx >= len(list) {
		return false, false
	}
	if list[idx].slowBuild {
		return true, true
	}
	return false, false
}

// RollRTABotBuildVariantsPreBP 在 BP 开始前由 MatchSeed 确定性锁定 10 名多面手战姬的本局出装变体：
//   - matchSeed == 0 时返回 nil（全员默认变体 0，兼容手构确定性单测）；
//   - matchSeed != 0 时约 60% 保持变体 0（主流第一构筑），约 40% 锁定变体 1（合法副流派），
//     整局 BP 到建队全链路只读不变，杜绝后手换装窥牌。
func RollRTABotBuildVariantsPreBP(matchSeed int64) map[int32]int32 {
	if matchSeed == 0 {
		return nil
	}
	out := make(map[int32]int32, len(rtaBotVariantHeroOrder))
	for _, tid := range rtaBotVariantHeroOrder {
		list := rtaBotApexHeroVariants[tid]
		if len(list) == 0 {
			continue
		}
		x := uint64(matchSeed) ^ (uint64(uint32(tid)) * 0x9e3779b97f4a7c15) ^ 0x56415249414e5431
		x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
		x = (x ^ (x >> 27)) * 0x94d049bb133111eb
		x = x ^ (x >> 31)
		if x%100 < 40 {
			out[tid] = int32(1 + (x/100)%uint64(len(list)))
		}
	}
	return out
}

// botApexEquipRecipeForVariant 按战前锁定的 buildVariant 生成 Apex/Mythic 合法装备配方，
// 同样严格经过禁暴/必暴/控血三道硬守卫。
func botApexEquipRecipeForVariant(arch RTABotBuildArchetype, agCfg *config.ArmorGirlConfig, variant int32) rtaBotEquipRecipe {
	if agCfg != nil && variant > 0 {
		if list := rtaBotApexHeroVariants[agCfg.ID]; len(list) > 0 {
			idx := int(variant - 1)
			if idx >= 0 && idx < len(list) {
				recipe := list[idx].recipe
				recipe.subPriority = append([]int32(nil), recipe.subPriority...)
				return applyBotApexRecipeHardGuards(recipe, agCfg)
			}
		}
	}
	return botApexEquipRecipeFor(arch, agCfg)
}
