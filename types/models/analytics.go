package models

// AnalyticsPageData holds server-rendered metadata for the /analytics lakehouse view.
type AnalyticsPageData struct {
	Engine             string
	Prefix             string
	ManifestKey        string
	Generation         uint64
	FlushChunkSize     uint64
	CompactTargetSlots uint64
	RowGroupSize       int
	HotBlocks          int
	TotalFiles         int
	L1Files            int
	L0Files            int
	TotalRows          int64
	TotalBytes         int64
	BytesPerRow        int64
	DuckDBAssetURL     string
}
