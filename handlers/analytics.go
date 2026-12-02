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
	var bytesPerRow int64
	if page.TotalRows > 0 {
		bytesPerRow = page.TotalBytes / page.TotalRows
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
		RowGroupSize:       page.RowGroupSize,
		HotBlocks:          page.HotBlocks,
		TotalFiles:         page.TotalFiles,
		L1Files:            page.L1Files,
		L0Files:            page.L0Files,
		TotalRows:          page.TotalRows,
		TotalBytes:         page.TotalBytes,
		BytesPerRow:        bytesPerRow,
		DuckDBAssetURL:     duckURL,
	}

	w.Header().Set("Content-Type", "text/html")
	if handleTemplateError(w, r, "analytics.go", "Analytics", "", pageTemplate.ExecuteTemplate(w, "layout", data)) != nil {
		return
	}
}
