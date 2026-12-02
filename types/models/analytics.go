package models

// AnalyticsPageData holds server-rendered metadata for the /analytics lakehouse view.
type AnalyticsPageData struct {
	Engine             string
	Prefix             string
	ManifestKey        string
	Generation         uint64
	FlushChunkSize     uint64
	CompactTargetSlots uint64
	RowGroupSize       uint64
	HotBlocks          uint64
	TotalFiles         uint64
	L1Files            uint64
	L0Files            uint64
	TotalRows          uint64
	TotalBytes         uint64
	BytesPerRow        uint64
	DuckDBAssetURL     string
}
