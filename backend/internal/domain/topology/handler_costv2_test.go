package topology

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/team/llmgateway/internal/domain/billing"
)

// PUT /internal-models/{ref}/cost-v2：写入后落库的是可被 v2 解析的树。
func TestHandlePutCostV2_WritesTree(t *testing.T) {
	st := &fakeStore{}
	h := newTestHandler(st, &fakeSource{})

	body := `{"Input":1.5,"Output":3,"CacheRead":0.2,"CacheWrite":0.4}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/internal-models/acme/gpt-x/cost-v2", strings.NewReader(body))
	req.SetPathValue("ref", "acme/gpt-x")
	rec := httptest.NewRecorder()
	h.HandlePutCostV2(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	raw := st.costV2["acme/gpt-x"]
	if len(raw) == 0 {
		t.Fatalf("未写入 cost_v2")
	}
	p, err := billing.V2PricesFromTree(raw)
	if err != nil {
		t.Fatalf("写入形状应可解析: %v (%s)", err, raw)
	}
	want := billing.V2Prices{Input: 1.5, Output: 3, CacheRead: 0.2, CacheWrite: 0.4}
	if p != want {
		t.Fatalf("写入价不符: %+v want %+v", p, want)
	}
}

// PUT cost-v2：负价 → 400，不写库。
func TestHandlePutCostV2_RejectsNegative(t *testing.T) {
	st := &fakeStore{}
	h := newTestHandler(st, &fakeSource{})
	req := httptest.NewRequest(http.MethodPut, "/x", strings.NewReader(`{"Input":-1,"Output":1,"CacheRead":0}`))
	req.SetPathValue("ref", "acme/gpt-x")
	rec := httptest.NewRecorder()
	h.HandlePutCostV2(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d，期望 400", rec.Code)
	}
	if _, ok := st.costV2["acme/gpt-x"]; ok {
		t.Fatalf("负价不得写库")
	}
}

// DELETE cost-v2：清除走 ClearCostV2。
func TestHandleDeleteCostV2(t *testing.T) {
	st := &fakeStore{}
	h := newTestHandler(st, &fakeSource{})
	req := httptest.NewRequest(http.MethodDelete, "/x", nil)
	req.SetPathValue("ref", "acme/gpt-x")
	rec := httptest.NewRecorder()
	h.HandleDeleteCostV2(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(st.clearedCostV2) != 1 || st.clearedCostV2[0] != "acme/gpt-x" {
		t.Fatalf("应清除 ref，got %v", st.clearedCostV2)
	}
}

// HandleGet：HasCostV2 节点下发 PricingMode=v2 与四段 CostPrices。
func TestHandleGet_V2CostView(t *testing.T) {
	tree, err := billing.BuildV2CostTree(billing.V2Prices{Input: 1, Output: 2, CacheRead: 0.1, CacheWrite: 0.3})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	st := &fakeStore{nodes: []Node{{
		Ref: "acme/gpt-x", ProviderRef: "acme", Kind: KindDirect, DisplayName: "gpt-x",
		CostV2: tree, HasCostV2: true,
	}}}
	h := newTestHandler(st, &fakeSource{})
	rec := httptest.NewRecorder()
	h.HandleGet(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/topology", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	var body struct {
		Data struct {
			Items []struct {
				PricingMode string
				CostPrices  *struct {
					Input, Output, CacheRead, CacheWrite float64
				}
			}
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Data.Items) != 1 {
		t.Fatalf("items=%d", len(body.Data.Items))
	}
	it := body.Data.Items[0]
	if it.PricingMode != "v2" || it.CostPrices == nil {
		t.Fatalf("应下发 v2 + CostPrices，got %+v", it)
	}
	if it.CostPrices.Input != 1 || it.CostPrices.CacheWrite != 0.3 {
		t.Fatalf("CostPrices 不符: %+v", it.CostPrices)
	}
}
