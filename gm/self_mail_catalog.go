package gm

import (
	"net/http"
	"strconv"
	"strings"
	"sync"

	"server/config"
	"server/pb"
	"server/storage"
)

// SelfMailCatalogItem represents one mail-allowed item exposed to the player self-mail portal.
type SelfMailCatalogItem struct {
	ID           int32  `json:"id"`
	Name         string `json:"name"`
	Quality      int32  `json:"quality"`
	Category     string `json:"category"`
	CategoryName string `json:"categoryName"`
	Description  string `json:"description,omitempty"`
	IconURL      string `json:"iconUrl,omitempty"`
}

// SelfMailCategoryFacet counts mail-allowed items per category.
type SelfMailCategoryFacet struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// SelfMailCatalogPage is the paginated response for GET /mail/api/items.
type SelfMailCatalogPage struct {
	Items      []SelfMailCatalogItem   `json:"items"`
	Total      int                     `json:"total"`
	Offset     int                     `json:"offset"`
	Limit      int                     `json:"limit"`
	Categories []SelfMailCategoryFacet `json:"categories"`
}

// SelfMailCatalog caches the mail-allowed item catalog and icon registry for the self-mail portal.
// It strictly exposes only items where storage.Store.IsGMMailAttachmentID returns true.
type SelfMailCatalog struct {
	mu          sync.RWMutex
	iconDir     string
	iconsLoaded bool
	icons       *iconRegistry
	cachedCfg   *config.ConfigManager
	items       []gmCatalogItem
	byID        map[int32]SelfMailCatalogItem
	categories  []SelfMailCategoryFacet
}

// NewSelfMailCatalog creates a lazy-loaded mail-allowed catalog backed by the given GM icon dir/zip.
func NewSelfMailCatalog(iconDir string) *SelfMailCatalog {
	return &SelfMailCatalog{iconDir: strings.TrimSpace(iconDir)}
}

// SetIconDir updates the icon archive/directory source and resets cached icon URLs.
func (c *SelfMailCatalog) SetIconDir(iconDir string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	trimmed := strings.TrimSpace(iconDir)
	if trimmed == c.iconDir && c.iconsLoaded {
		return
	}
	if c.icons != nil {
		_ = c.icons.Close()
	}
	c.iconDir = trimmed
	c.iconsLoaded = false
	c.icons = nil
	c.cachedCfg = nil
	c.items = nil
	c.byID = nil
	c.categories = nil
}

func (c *SelfMailCatalog) ensureIconsLocked() *iconRegistry {
	if !c.iconsLoaded {
		c.icons = loadIconRegistry(c.iconDir)
		c.iconsLoaded = true
	}
	return c.icons
}

func (c *SelfMailCatalog) ensureCatalogLocked(cfg *config.ConfigManager, policy *storage.Store) {
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	if cfg == nil || !cfg.IsLoaded() || policy == nil {
		return
	}
	if c.cachedCfg == cfg && len(c.items) > 0 {
		return
	}
	candidates, err := cfg.GMRewardCatalogCandidates(pb.AllCurrencyIDs)
	if err != nil {
		return
	}
	reg := c.ensureIconsLocked()
	full := buildGMItemCatalog(candidates, cfg, policy)
	mailOnly := make([]gmCatalogItem, 0, len(full))
	byID := make(map[int32]SelfMailCatalogItem, len(full))
	catCounts := make(map[string]int)

	for _, item := range full {
		if !item.MailAllowed {
			continue
		}
		if reg != nil {
			if fn, ok := reg.byID[item.ID]; ok && fn != "" {
				item.IconURL = "/mail/icons/" + fn
			}
		}
		mailOnly = append(mailOnly, item)
		catCounts[item.Category]++
		byID[item.ID] = SelfMailCatalogItem{
			ID:           item.ID,
			Name:         item.Name,
			Quality:      item.Quality,
			Category:     item.Category,
			CategoryName: item.CategoryName,
			Description:  item.Description,
			IconURL:      item.IconURL,
		}
	}

	cats := make([]SelfMailCategoryFacet, 0, len(catCounts))
	for _, def := range config.GMRewardCatalogCategories() {
		if cnt := catCounts[def.ID]; cnt > 0 {
			cats = append(cats, SelfMailCategoryFacet{
				ID:    def.ID,
				Name:  def.Name,
				Count: cnt,
			})
		}
	}

	c.cachedCfg = cfg
	c.items = mailOnly
	c.byID = byID
	c.categories = cats
}

// Categories returns the non-empty categories of mail-allowed items.
func (c *SelfMailCatalog) Categories(cfg *config.ConfigManager, policy *storage.Store) []SelfMailCategoryFacet {
	if c == nil {
		return []SelfMailCategoryFacet{}
	}
	c.mu.Lock()
	c.ensureCatalogLocked(cfg, policy)
	out := append([]SelfMailCategoryFacet(nil), c.categories...)
	c.mu.Unlock()
	if out == nil {
		return []SelfMailCategoryFacet{}
	}
	return out
}

// LookupByID returns one mail-allowed catalog item by its config ID.
func (c *SelfMailCatalog) LookupByID(cfg *config.ConfigManager, policy *storage.Store, id int32) (SelfMailCatalogItem, bool) {
	if c == nil || id <= 0 {
		return SelfMailCatalogItem{}, false
	}
	c.mu.Lock()
	c.ensureCatalogLocked(cfg, policy)
	item, ok := c.byID[id]
	c.mu.Unlock()
	return item, ok
}

// Query searches mail-allowed items by Chinese name, aliases, ID, and optional category.
func (c *SelfMailCatalog) Query(cfg *config.ConfigManager, policy *storage.Store, search, category string, offset, limit int) SelfMailCatalogPage {
	if limit <= 0 {
		limit = 24
	}
	if limit > 60 {
		limit = 60
	}
	if offset < 0 {
		offset = 0
	}
	if c == nil {
		return SelfMailCatalogPage{Items: []SelfMailCatalogItem{}, Limit: limit, Categories: []SelfMailCategoryFacet{}}
	}

	c.mu.Lock()
	c.ensureCatalogLocked(cfg, policy)
	items := c.items
	cats := append([]SelfMailCategoryFacet(nil), c.categories...)
	c.mu.Unlock()

	query := gmCatalogQuery{
		Search:   strings.TrimSpace(search),
		Category: strings.ToLower(strings.TrimSpace(category)),
		Offset:   offset,
		Limit:    limit,
	}

	filtered := make([]SelfMailCatalogItem, 0, min(len(items), limit))
	total := 0
	for _, item := range items {
		if !gmCatalogItemMatches(item, query, "") {
			continue
		}
		if total >= offset && len(filtered) < limit {
			filtered = append(filtered, SelfMailCatalogItem{
				ID:           item.ID,
				Name:         item.Name,
				Quality:      item.Quality,
				Category:     item.Category,
				CategoryName: item.CategoryName,
				Description:  item.Description,
				IconURL:      item.IconURL,
			})
		}
		total++
	}
	if cats == nil {
		cats = []SelfMailCategoryFacet{}
	}
	return SelfMailCatalogPage{
		Items:      filtered,
		Total:      total,
		Offset:     offset,
		Limit:      limit,
		Categories: cats,
	}
}

// ServeIcon serves static item icon assets under /mail/icons/<filename> or /mail/icons/by-id/<id>
// using the same path-traversal and filename-allowlist defenses as the GM icon handler.
func (c *SelfMailCatalog) ServeIcon(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if c == nil || hasUnsafeIconRawPath(r) || !strings.HasPrefix(r.URL.Path, "/mail/icons/") {
		http.NotFound(w, r)
		return
	}

	c.mu.Lock()
	reg := c.ensureIconsLocked()
	c.mu.Unlock()
	if reg == nil || !reg.hasSource() {
		http.NotFound(w, r)
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/mail/icons/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}

	var filename string
	if strings.HasPrefix(rest, "by-id/") {
		rawID := strings.TrimPrefix(rest, "by-id/")
		if !iconPositiveRe.MatchString(rawID) {
			http.NotFound(w, r)
			return
		}
		id64, err := strconv.ParseInt(rawID, 10, 32)
		if err != nil || id64 <= 0 {
			http.NotFound(w, r)
			return
		}
		fn, ok := reg.byID[int32(id64)]
		if !ok {
			http.NotFound(w, r)
			return
		}
		filename = fn
	} else {
		if !isSafeManifestIconFilename(rest) {
			http.NotFound(w, r)
			return
		}
		if _, ok := reg.files[rest]; !ok {
			http.NotFound(w, r)
			return
		}
		filename = rest
	}

	data, err := reg.readAsset(filename)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	contentType := "image/webp"
	if strings.HasSuffix(strings.ToLower(filename), ".png") {
		contentType = "image/png"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=604800, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}
