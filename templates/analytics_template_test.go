package templates

import (
	"bytes"
	"html/template"
	"strings"
	"testing"

	"github.com/ethpandaops/dora/types/models"
)

func TestAnalyticsTemplateRendersCleanly(t *testing.T) {
	body, err := Files.ReadFile("analytics/analytics.html")
	if err != nil {
		t.Fatalf("read analytics/analytics.html: %v", err)
	}

	tmpl, err := template.New("analytics").Funcs(templateFuncs).Parse(string(body))
	if err != nil {
		t.Fatalf("parse analytics/analytics.html: %v", err)
	}

	data := &models.AnalyticsPageData{
		Engine:             "local",
		Prefix:             "/dora-analytics",
		ManifestKey:        "block_metrics/manifest.json",
		Generation:         4,
		FlushChunkSize:     256,
		CompactTargetSlots: 65536,
		RowGroupSize:       1024,
		HotBlocks:          12,
		TotalFiles:         3,
		L1Files:            2,
		L0Files:            1,
		TotalRows:          500,
		TotalBytes:         250000,
		BytesPerRow:        500,
		DuckDBAssetURL:     "https://cdn.jsdelivr.net/npm/@duckdb/duckdb-wasm@1.29.0",
	}

	for _, block := range []string{"page", "js", "css"} {
		var buf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&buf, block, data); err != nil {
			t.Fatalf("ExecuteTemplate(%q): %v", block, err)
		}
		if block == "page" {
			html := buf.String()
			for _, want := range []string{
				"Execution Analytics",
				"DuckDB-WASM SQL Workbench",
				"chart-block-size",
				"https://cdn.jsdelivr.net/npm/@duckdb/duckdb-wasm@1.29.0",
			} {
				if !strings.Contains(html, want) {
					t.Fatalf("rendered page block missing %q", want)
				}
			}
		}
		if block == "js" && !strings.Contains(buf.String(), "/api/v1/analytics/files/") {
			t.Fatalf("rendered js block missing HTTP Range Parquet file endpoint")
		}
	}
}
