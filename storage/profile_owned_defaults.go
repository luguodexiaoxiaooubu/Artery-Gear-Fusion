package storage

// t6：资料族「已拥有列表」的旧档兼容补齐。
//
// 【问题】OwnNameCards / OwnCommanderBGs / HeadIcons / HeadIconFrames 的默认值
// 只在建号时种（store_player.go:72-75）。storage 载入路径此前没有任何补齐，
// 若存量账号的存档早于这些字段引入（JSON 缺键 → nil），10027/10122 会恒回
// ErrProfileNotOwned（客户端表现为「换头像/名片永远失败」）。
//
// 【最小兼容口径】
//  1. 只在列表为 nil（缺键）时种回建号默认值，**不覆盖**已有列表（玩家买过/发过的
//     条目一个不丢，也绝不凭空补发新条目）；
//  2. 把玩家「当前佩戴」的 id 追加进对应列表（只补不删）：旧档若已把 Icon 等
//     设成非默认值，保证再次选择同一 id 时不会被归属校验拒绝。
//
// 默认值出处：storage/store_player.go:72-75（建号种子）。
// 幂等：重复载入不会重复追加（ensureOwnedID 先去重）。

import (
	"server/config"
	"server/model"
)

// profileOwnedDefaults 是建号时种下的四份列表（与 store_player.go 保持一致）。
const (
	legacyDefaultNameCard     = 8001
	legacyDefaultCommanderBG  = 9001
	legacyDefaultCommanderBG2 = 9003
	legacyDefaultHeadIcon     = 4001
	legacyDefaultHeadFrame    = 2000
)

// ensureOwnedID 在 list 中确保 id 出现（id<=0 或已存在时原样返回）。
func ensureOwnedID(list []int32, id int32) []int32 {
	if id <= 0 {
		return list
	}
	for _, v := range list {
		if v == id {
			return list
		}
	}
	return append(list, id)
}

// normalizeLegacyProfileOwned 就地补齐单个玩家的四份已拥有列表。
// 返回 true 表示发生了补齐（用于统计日志）。
func normalizeLegacyProfileOwned(p *model.Player) bool {
	if p == nil {
		return false
	}
	patched := false
	// 注意：判空用 len==0 而不是 ==nil。存档往返（JSON/SQLite）会把 nil 切片
	// 还原成 []（非 nil），只看 nil 会漏掉这类旧档。空列表本身也不是合法状态：
	// 建号即种默认项，玩家不可能「一个头像都没有」。
	if len(p.OwnNameCards) == 0 {
		p.OwnNameCards = []int32{legacyDefaultNameCard}
		patched = true
	}
	if len(p.OwnCommanderBGs) == 0 {
		p.OwnCommanderBGs = []int32{legacyDefaultCommanderBG, legacyDefaultCommanderBG2}
		patched = true
	}
	if len(p.HeadIcons) == 0 {
		p.HeadIcons = []int32{legacyDefaultHeadIcon}
		patched = true
	}
	if len(p.HeadIconFrames) == 0 {
		p.HeadIconFrames = []int32{legacyDefaultHeadFrame}
		patched = true
	}
	// 当前佩戴项必须在「已拥有」里，否则存量号无法再次选择自己正在用的外观。
	if before := len(p.OwnNameCards); before >= 0 {
		p.OwnNameCards = ensureOwnedID(p.OwnNameCards, p.NameCard)
		if len(p.OwnNameCards) != before {
			patched = true
		}
	}
	if before := len(p.OwnCommanderBGs); before >= 0 {
		p.OwnCommanderBGs = ensureOwnedID(p.OwnCommanderBGs, p.CommanderBG)
		if len(p.OwnCommanderBGs) != before {
			patched = true
		}
	}
	if before := len(p.HeadIcons); before >= 0 {
		p.HeadIcons = ensureOwnedID(p.HeadIcons, p.Icon)
		if len(p.HeadIcons) != before {
			patched = true
		}
	}
	if before := len(p.HeadIconFrames); before >= 0 {
		p.HeadIconFrames = ensureOwnedID(p.HeadIconFrames, p.HeadFrame)
		if len(p.HeadIconFrames) != before {
			patched = true
		}
	}
	// Backfill companion HeadIcons (FashionData_Xls.showAvatar) for already-owned fashions idempotently.
	for _, fid := range p.OwnFashions {
		if fd, ok := config.GetFashionData(fid); ok && fd != nil && fd.ShowAvatar > 0 {
			before := len(p.HeadIcons)
			p.HeadIcons = ensureOwnedID(p.HeadIcons, fd.ShowAvatar)
			if len(p.HeadIcons) != before {
				patched = true
			}
		}
	}
	return patched
}

// normalizeAllLegacyProfileOwnedUIDs 对整份玩家表做补齐，返回实际发生补齐的 uid 列表。
func normalizeAllLegacyProfileOwnedUIDs(players map[int32]*model.Player) []int32 {
	var changed []int32
	for uid, p := range players {
		if normalizeLegacyProfileOwned(p) {
			changed = append(changed, uid)
		}
	}
	return changed
}

// normalizeAllLegacyProfileOwned 对整份玩家表做补齐，返回补齐账号数。
func normalizeAllLegacyProfileOwned(players map[int32]*model.Player) int {
	return len(normalizeAllLegacyProfileOwnedUIDs(players))
}
