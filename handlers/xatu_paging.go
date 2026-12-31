package handlers

import (
	xch "github.com/ethpandaops/xatu/v2/pkg/proto/clickhouse"
)

// xatuPageToken encodes a QueryPaged row offset into a page token for the
// xatu raw table builders. The zero offset must stay an empty token: the
// builders treat "" as page one, and a token of zero would be decoded and
// re-applied as OFFSET 0 anyway.
func xatuPageToken(pageOffset uint32) string {
	if pageOffset == 0 {
		return ""
	}

	return xch.EncodePageToken(pageOffset)
}
