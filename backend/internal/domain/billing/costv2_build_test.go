package billing

import "testing"

// BuildV2CostTree 与 ParseV2Cost 互逆：四段价构造存储树后可原样解析回来。
func TestBuildV2CostTree_RoundTrip(t *testing.T) {
	in := V2Prices{Input: 1.25, Output: 10, CacheRead: 0.1, CacheWrite: 1.875}
	raw, err := BuildV2CostTree(in)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	got, err := V2PricesFromTree(raw)
	if err != nil {
		t.Fatalf("parse back: %v (%s)", err, raw)
	}
	if got != in {
		t.Fatalf("round-trip 不符: got %+v want %+v", got, in)
	}
}

// 四段价非法（负数）时不得构造出库。
func TestBuildV2CostTree_RejectsNegative(t *testing.T) {
	if _, err := BuildV2CostTree(V2Prices{Input: -1}); err == nil {
		t.Fatalf("负价应报错")
	}
}
