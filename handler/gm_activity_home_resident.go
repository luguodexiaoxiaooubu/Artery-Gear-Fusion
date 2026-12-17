package handler

import (
	"math"

	"server/config"
	"server/pb"
)

// Resident homepage promotions have stable IDs outside the configured promotion range.
const residentHomePromotionIDBase = 1000000

// applyGMResidentActivityHomeBanners ensures resident activities (isResident == 1,
// IDs 926-995) are never projected as synthetic timed-activity (template=1) rows
// or right-side home carousel banners in 19002. Resident activities belong solely
// to the client's resident replay list (UICopyMainCtrl.RefreshActivityReplay),
// while emitting Open=0 tombstones retracts any stale 1000000+id entry cached on
// already-connected clients.
func applyGMResidentActivityHomeBanners(
	cfg *config.ConfigManager, now int64, grouped map[int32][]int32,
	openByID map[int32]*pb.PromotionInfoWire, tombstoneByID map[int32]struct{},
) {
	_ = now
	for _, activityID := range cfg.AllEventIDs() {
		if len(grouped[activityID]) != 0 || activityID <= 0 || activityID > math.MaxInt32-residentHomePromotionIDBase {
			continue
		}
		activity, ok := cfg.GetActivityEvent(activityID)
		if !ok || activity == nil || activity.IsResident != 1 {
			continue
		}
		promotionID := residentHomePromotionIDBase + activityID
		if _, exists := cfg.GetPromotion(promotionID); exists {
			continue
		}
		delete(openByID, promotionID)
		tombstoneByID[promotionID] = struct{}{}
	}
}
