package gm

import (
	"context"
	"net/http"
	"strings"

	"server/storage"
)

type gmPlayerEquipView struct {
	storage.GMPlayerEquip
	Name        string `json:"name,omitempty"`
	Slot        int32  `json:"slot,omitempty"`
	SlotName    string `json:"slotName,omitempty"`
	Star        int32  `json:"star,omitempty"`
	SuitName    string `json:"suitName,omitempty"`
	OwnerName   string `json:"ownerName,omitempty"`
	IconURL     string `json:"iconUrl,omitempty"`
	QualityName string `json:"qualityName,omitempty"`
}

type gmReclaimItemHTTPRequest struct {
	ID       int32 `json:"id"`
	Count    int64 `json:"count"`
	ClearAll bool  `json:"clearAll"`
}

type gmReclaimHTTPRequest struct {
	UID            int32                      `json:"uid"`
	Items          []gmReclaimItemHTTPRequest `json:"items"`
	EquipIDs       []int32                    `json:"equipIds"`
	ArmorGirlGUIDs []int32                    `json:"armorGirlGuids"`
	ForceLocked    bool                       `json:"forceLocked"`
	ForceBusy      bool                       `json:"forceBusy"`
	KickAfter      bool                       `json:"kickAfter"`
	Reason         string                     `json:"reason"`
	RequestID      string                     `json:"requestId"`
}

func (s *Server) buildPlayerEquipViews(equips []storage.GMPlayerEquip, agNameByGUID map[int32]string) []gmPlayerEquipView {
	out := make([]gmPlayerEquipView, 0, len(equips))
	for _, eq := range equips {
		view := gmPlayerEquipView{
			GMPlayerEquip: eq,
		}
		if eq.AgID > 0 {
			view.OwnerName = agNameByGUID[eq.AgID]
		}
		if s.cfg != nil {
			if eq.SuitID > 0 {
				view.SuitName = gmEquipSuitName(s.cfg, eq.SuitID)
			}
			if def, ok := s.cfg.GetEquip(eq.TableID); ok && def != nil {
				view.Slot = def.Type
				view.SlotName = gmEquipSlotName(def.Type)
				view.Star = def.Star
				if view.Quality <= 0 {
					view.Quality = def.Quality
				}
				if showID, show, ok := s.cfg.ResolveEquipSuitShow(eq.TableID, eq.SuitID); ok && showID > 0 {
					view.Name = gmResolveEquipItemName(s.cfg, eq.TableID, showID)
					view.IconURL = s.resolveEquipSuitIconURL(showID, show, eq.TableID)
				}
			}
		}
		if view.Name == "" {
			view.Name = resolveGMDisplayName(s.cfg, eq.TableID)
		}
		if view.IconURL == "" {
			view.IconURL = s.resolveIconURL(eq.TableID)
		}
		view.QualityName = gmEquipQualityName(view.Quality)
		out = append(out, view)
	}
	return out
}

func gmEquipQualityName(q int32) string {
	switch q {
	case 5:
		return "金"
	case 4:
		return "紫"
	case 3:
		return "蓝"
	case 2:
		return "绿"
	case 1:
		return "白"
	default:
		return ""
	}
}

func (s *Server) handlePlayerReclaim(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if s == nil || s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "玩家存储不可用")
		return
	}

	var req gmReclaimHTTPRequest
	if err := readJSON(w, r, &req); err != nil {
		writeReadJSONError(w, err)
		return
	}
	if req.UID <= 0 {
		writeError(w, http.StatusBadRequest, "玩家 UID 无效")
		return
	}
	reason, requestID, err := validateGMOperationText(req.Reason, req.RequestID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.store.GMPlayerExists(req.UID) {
		writeError(w, http.StatusNotFound, "玩家不存在")
		return
	}

	items := make([]storage.GMReclaimItemRequest, 0, len(req.Items))
	for _, it := range req.Items {
		items = append(items, storage.GMReclaimItemRequest{
			ID:       it.ID,
			Count:    it.Count,
			ClearAll: it.ClearAll,
		})
	}

	storageReq := storage.GMReclaimRequest{
		UID:            req.UID,
		Items:          items,
		EquipIDs:       req.EquipIDs,
		ArmorGirlGUIDs: req.ArmorGirlGUIDs,
		ForceLocked:    req.ForceLocked,
		ForceBusy:      req.ForceBusy,
		Reason:         reason,
		RequestID:      requestID,
	}

	const action = "assets.reclaim"
	details := map[string]any{
		"requestId":      requestID,
		"reason":         reason,
		"itemsCount":     len(items),
		"equipsCount":    len(req.EquipIDs),
		"girlsCount":     len(req.ArmorGirlGUIDs),
		"forceLocked":    req.ForceLocked,
		"forceBusy":      req.ForceBusy,
		"kickAfter":      req.KickAfter,
		"items":          items,
		"equipIds":       req.EquipIDs,
		"armorGirlGuids": req.ArmorGirlGUIDs,
	}
	if err := s.auditAction(action, req.UID, "attempt", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	// Lock ordering: release LockUID BEFORE NotifyRewards and KickPlayer.
	unlockUID := s.store.LockUID(req.UID)
	result, replayed, reclaimErr := s.store.ReclaimGMPlayerAssets(storageReq)
	unlockUID()

	if reclaimErr != nil {
		details["replayed"] = replayed
		details["error"] = reclaimErr.Error()
		if auditErr := s.auditAction(action, req.UID, "failure", details); auditErr != nil {
			writeError(w, http.StatusInternalServerError, "审计写入失败")
			return
		}
		writeGMMutationError(w, reclaimErr)
		return
	}

	details["reclaimedItems"] = result.Items
	details["reclaimedEquips"] = result.Equips
	details["reclaimedArmorGirls"] = result.ArmorGirls
	details["replayed"] = replayed

	delivery := DeliveryResult{State: "not_needed", ClientApplied: "unknown"}
	if result.LiveSyncReady && s.options.NotifyRewards != nil {
		delivery = s.options.NotifyRewards(context.WithoutCancel(r.Context()), req.UID)
	}

	hasEntityDeletion := len(result.Equips) > 0 || len(result.ArmorGirls) > 0
	kicked := false
	if req.KickAfter && hasEntityDeletion && !replayed && s.options.KickPlayer != nil {
		kickReason := strings.TrimSpace(reason)
		if kickReason == "" {
			kickReason = "GM 回收装备或战姬，请重新登录同步"
		}
		kicked = s.options.KickPlayer(req.UID, kickReason)
	}

	details["kicked"] = kicked
	if err := s.auditAction(action, req.UID, "success", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	writeJSON(w, http.StatusOK, struct {
		Accepted        bool                           `json:"accepted"`
		Replayed        bool                           `json:"replayed"`
		Items           []storage.GMReclaimedItem      `json:"items"`
		Equips          []storage.GMReclaimedEquip     `json:"equips"`
		ArmorGirls      []storage.GMReclaimedArmorGirl `json:"armorGirls"`
		RequiresRelogin bool                           `json:"requiresRelogin"`
		Kicked          bool                           `json:"kicked"`
		Delivery        DeliveryResult                 `json:"delivery"`
	}{
		Accepted:        true,
		Replayed:        replayed,
		Items:           result.Items,
		Equips:          result.Equips,
		ArmorGirls:      result.ArmorGirls,
		RequiresRelogin: hasEntityDeletion && !kicked,
		Kicked:          kicked,
		Delivery:        delivery,
	})
}
