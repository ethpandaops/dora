package handlers

import (
	"net/http"
	"strings"

	"github.com/ethpandaops/dora/analytics"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/templates"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
)

const defaultDuckDBAssetURL = "https://cdn.jsdelivr.net/npm/@duckdb/duckdb-wasm@1.29.0/+esm"

// Analytics renders the columnar Parquet analytics dashboard and opt-in browser
// DuckDB-WASM SQL workbench when analytics.enabled is true.
func Analytics(w http.ResponseWriter, r *http.Request) {
	store := analytics.GetGlobalStore()
	if store == nil || !utils.Config.Api.Enabled {
		NotFound(w, r)
		return
	}

	analyticsTemplateFiles := append(layoutTemplateFiles,
		"analytics/analytics.html",
	)
	pageTemplate := templates.GetTemplate(analyticsTemplateFiles...)
	data := InitPageData(w, r, "blockchain", "/analytics", "Analytics", analyticsTemplateFiles)

	if err := services.GlobalCallRateLimiter.CheckCallLimit(r, 1); err != nil {
		handlePageError(w, r, err)
		return
	}

	page := store.ManifestPage(nil, nil, nil, 1)
	var bytesPerRow uint64
	if page.TotalRows > 0 && page.TotalBytes > 0 {
		bytesPerRow = uint64(page.TotalBytes / page.TotalRows)
	}

	duckURL := strings.TrimSpace(utils.Config.Analytics.DuckDBAssetURL)
	if duckURL == "" {
		duckURL = defaultDuckDBAssetURL
	}

	data.Data = &models.AnalyticsPageData{
		Engine:             page.Engine,
		Prefix:             page.Prefix,
		ManifestKey:        page.ManifestKey,
		Generation:         page.Generation,
		FlushChunkSize:     page.FlushChunkSize,
		CompactTargetSlots: page.CompactTargetSlots,
		RowGroupSize:       uint64(max(page.RowGroupSize, 0)),
		HotBlocks:          uint64(max(page.HotBlocks, 0)),
		TotalFiles:         uint64(max(page.TotalFiles, 0)),
		L1Files:            uint64(max(page.L1Files, 0)),
		L0Files:            uint64(max(page.L0Files, 0)),
		TotalRows:          uint64(max(page.TotalRows, 0)),
		TotalBytes:         uint64(max(page.TotalBytes, 0)),
		BytesPerRow:        bytesPerRow,
		DuckDBAssetURL:     duckURL,
	}

	w.Header().Set("Content-Type", "text/html")
	if handleTemplateError(w, r, "analytics.go", "Analytics", "", pageTemplate.ExecuteTemplate(w, "layout", data)) != nil {
		return
	}
}
