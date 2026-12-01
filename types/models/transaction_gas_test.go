package models

import (
	"math"
	"strings"
	"testing"
)

func TestTransactionPageDataGasBreakdown(t *testing.T) {
	tests := []struct {
		name           string
		page           *TransactionPageData
		wantHas        bool
		wantKeys       []string
		wantSumGas     uint64
		wantLimitSum   float64 // expected sum of LimitPct
		wantDetailSub  string
		wantTooltipSub string
	}{
		{
			name: "plain transfer has no breakdown",
			page: &TransactionPageData{
				GasLimit:   21_000,
				GasUsed:    21_000,
				GasUsedPct: 100.0,
			},
			wantHas:  false,
			wantKeys: nil,
		},
		{
			name: "pending tx with calldata exposes floor comparison without gas segments",
			page: &TransactionPageData{
				GasLimit:               300_000,
				GasUsed:                0,
				CalldataTotalBytes:     512,
				CalldataAmsterdamFloor: 53_768,
				CalldataFloorGas:       53_768,
			},
			wantHas:  true,
			wantKeys: nil,
		},
		{
			name: "frame tx floor-bound with state gas and limit scaling",
			page: &TransactionPageData{
				IsFrameTx:              true,
				FrameCount:             2,
				FrameExecGasUsed:       10_000,
				FrameStateGasUsed:      15_000,
				GasLimit:               600_000,
				GasUsed:                300_000,
				GasUsedPct:             50.0,
				CalldataTotalBytes:     4228,
				CalldataZeroBytes:      64,
				CalldataNonZeroBytes:   4164,
				CalldataStandardGas:    80_000,
				CalldataAmsterdamFloor: 285_000,
				CalldataFloorGas:       285_000,
				FloorBound:             true,
				FloorWasteGas:          195_000,
			},
			wantHas:      true,
			wantKeys:     []string{"intrinsic", "exec", "state", "floor"},
			wantSumGas:   300_000,
			wantLimitSum: 50.0,
		},
		{
			name: "non-frame floor-bound tx",
			page: &TransactionPageData{
				GasLimit:               200_000,
				GasUsed:                100_000,
				GasUsedPct:             50.0,
				CalldataTotalBytes:     1200,
				CalldataStandardGas:    40_000,
				CalldataAmsterdamFloor: 100_000,
				CalldataFloorGas:       100_000,
				FloorBound:             true,
			},
			wantHas:        true,
			wantKeys:       []string{"intrinsic", "floor"},
			wantSumGas:     100_000,
			wantLimitSum:   50.0,
			wantTooltipSub: "non-frame receipts",
		},
		{
			name: "non-frame execution-bound tx",
			page: &TransactionPageData{
				GasLimit:            200_000,
				GasUsed:             150_000,
				GasUsedPct:          75.0,
				CalldataTotalBytes:  100,
				CalldataStandardGas: 22_000,
				FloorBound:          false,
			},
			wantHas:      true,
			wantKeys:     []string{"intrinsic", "exec"},
			wantSumGas:   150_000,
			wantLimitSum: 75.0,
		},
		{
			name: "frame tx missing per-frame receipts uses distinct tooltip",
			page: &TransactionPageData{
				IsFrameTx:           true,
				FrameResultsMissing: true,
				GasLimit:            400_000,
				GasUsed:             200_000,
				GasUsedPct:          50.0,
				CalldataTotalBytes:  3000,
				CalldataStandardGas: 60_000,
				CalldataFloorGas:    200_000,
				FloorBound:          true,
			},
			wantHas:        true,
			wantKeys:       []string{"intrinsic", "floor"},
			wantSumGas:     200_000,
			wantLimitSum:   50.0,
			wantTooltipSub: "per-frame receipts unavailable",
		},
		{
			name: "refund clamp notes net of gas refunds",
			page: &TransactionPageData{
				GasLimit:            100_000,
				GasUsed:             25_000,
				GasUsedPct:          25.0,
				CalldataTotalBytes:  100,
				CalldataStandardGas: 35_000,
			},
			wantHas:       true,
			wantKeys:      []string{"intrinsic"},
			wantSumGas:    25_000,
			wantLimitSum:  25.0,
			wantDetailSub: "net of gas refunds",
		},
		{
			name: "frame tx with leftover unattributed gas uses neutral other key",
			page: &TransactionPageData{
				IsFrameTx:           true,
				FrameCount:          1,
				FrameExecGasUsed:    10_000,
				GasLimit:            100_000,
				GasUsed:             50_000,
				GasUsedPct:          50.0,
				CalldataTotalBytes:  64,
				CalldataStandardGas: 20_000,
			},
			wantHas:      true,
			wantKeys:     []string{"intrinsic", "exec", "other"},
			wantSumGas:   50_000,
			wantLimitSum: 50.0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.page.HasGasBreakdown(); got != tc.wantHas {
				t.Fatalf("HasGasBreakdown() = %v, want %v", got, tc.wantHas)
			}
			segs := tc.page.GasBreakdown()
			if len(segs) != len(tc.wantKeys) {
				t.Fatalf("len(GasBreakdown()) = %d (%+v), want %d (%v)", len(segs), segs, len(tc.wantKeys), tc.wantKeys)
			}
			var sumGas uint64
			var sumPct, sumLimit float64
			foundDetail := tc.wantDetailSub == ""
			foundTooltip := tc.wantTooltipSub == ""
			for i, s := range segs {
				if s.Key != tc.wantKeys[i] {
					t.Fatalf("segment[%d].Key = %q, want %q", i, s.Key, tc.wantKeys[i])
				}
				sumGas += s.Gas
				sumPct += s.Pct
				sumLimit += s.LimitPct
				if tc.wantDetailSub != "" && strings.Contains(s.Detail, tc.wantDetailSub) {
					foundDetail = true
				}
				if tc.wantTooltipSub != "" && strings.Contains(s.Tooltip, tc.wantTooltipSub) {
					foundTooltip = true
				}
			}
			if len(segs) > 0 {
				if sumGas != tc.wantSumGas {
					t.Fatalf("sum gas = %d, want %d", sumGas, tc.wantSumGas)
				}
				if math.Abs(sumPct-100.0) > 0.01 {
					t.Fatalf("sum Pct = %.4f, want 100.0", sumPct)
				}
				if math.Abs(sumLimit-tc.wantLimitSum) > 0.01 {
					t.Fatalf("sum LimitPct = %.4f, want %.4f", sumLimit, tc.wantLimitSum)
				}
			}
			if !foundDetail {
				t.Fatalf("expected detail containing %q in %+v", tc.wantDetailSub, segs)
			}
			if !foundTooltip {
				t.Fatalf("expected tooltip containing %q in %+v", tc.wantTooltipSub, segs)
			}
			if label := tc.page.GasBreakdownAriaLabel(); label == "" {
				t.Fatalf("GasBreakdownAriaLabel() returned empty string")
			}
		})
	}
}
