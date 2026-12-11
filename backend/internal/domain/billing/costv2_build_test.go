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

// CacheWrite=0（空价回落口径）必须能往返，不得被当成缺键丢弃。
func TestBuildV2CostTree_ZeroCacheWrite(t *testing.T) {
	in := V2Prices{Input: 1, Output: 2, CacheRead: 0, CacheWrite: 0}
	raw, err := BuildV2CostTree(in)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	got, err := V2PricesFromTree(raw)
	if err != nil || got != in {
		t.Fatalf("zero cache_write 往返不符: got %+v err %v raw %s", got, err, raw)
	}
}

// PreserveMultipliers：旧树有规则时并入新树；旧树无规则/为空时原样返回。
func TestPreserveMultipliers(t *testing.T) {
	newTree, _ := BuildV2CostTree(V2Prices{Input: 1, Output: 2, CacheRead: 0.1})
	oldTree := []byte(`{"text":{"input":{"price":9,"cache":{"read":9}},"output":{"price":9}},"multipliers":[{"id":"night","when":{"utc_hours":{"gte":"22:00"}},"factor":0.5}]}`)
	merged := PreserveMultipliers(newTree, oldTree)
	c, err := ParseV2Cost(merged)
	if err != nil {
		t.Fatalf("merged 应可解析: %v", err)
	}
	if c.Input != 1 || len(c.Multipliers) != 1 {
		t.Fatalf("应保留新价 + 旧规则: input=%v rules=%d", c.Input, len(c.Multipliers))
	}
	// 旧树为空 → 原样返回。
	if string(PreserveMultipliers(newTree, nil)) != string(newTree) {
		t.Fatalf("旧树为空应原样返回")
	}
}
