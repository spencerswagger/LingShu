package model

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

// POST /admin/models/{id}/apply-catalog：默认 dry-run 200，返回 Before/After，不写库。
func TestHandleApplyCatalog_DryRun(t *testing.T) {
	s, mock := mockService(t)
	now := time.Now()
	mock.ExpectQuery(regexp.QuoteMeta(getByIDQuery)).WithArgs(int64(1)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "deepseek-chat", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))
	mock.ExpectQuery(regexp.QuoteMeta(getSaleV2SQL)).WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"sale_v2"}).AddRow(nil))
	s.SetPriceSource(&fakePricer{price: testCatalogPrice(), ok: true})

	h := NewHandler(s)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/models/1/apply-catalog", strings.NewReader(`{}`))
	req.SetPathValue("id", "1")
	rec := httptest.NewRecorder()
	h.HandleApplyCatalog(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Code int
		Data struct {
			DryRun bool
			Mode   string
			After  PriceView
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != 0 || !body.Data.DryRun || body.Data.Mode != "legacy" {
		t.Fatalf("期望 code=0 dry-run legacy，got %+v", body)
	}
	if body.Data.After.Input != 1.836 {
		t.Fatalf("After.Input=%v", body.Data.After.Input)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("dry-run 不应写库: %v", err)
	}
}

// 全零目录条目 → 400（dry-run 也拦）。
func TestHandleApplyCatalog_AllZeroRejected(t *testing.T) {
	s, mock := mockService(t)
	now := time.Now()
	mock.ExpectQuery(regexp.QuoteMeta(getByIDQuery)).WithArgs(int64(1)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "x", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))
	mock.ExpectQuery(regexp.QuoteMeta(getSaleV2SQL)).WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"sale_v2"}).AddRow(nil))
	fp := &fakePricer{ok: true}
	fp.price = testCatalogPrice()
	fp.price.Prices.Input, fp.price.Prices.Output = 0, 0
	s.SetPriceSource(fp)

	h := NewHandler(s)
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{}`))
	req.SetPathValue("id", "1")
	rec := httptest.NewRecorder()
	h.HandleApplyCatalog(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s，期望 400", rec.Code, rec.Body.String())
	}
}

// POST /admin/models/{id}/revert-legacy：200 且清除 sale_v2。
func TestHandleRevertSaleV2(t *testing.T) {
	s, mock := mockService(t)
	now := time.Now()
	mock.ExpectQuery(regexp.QuoteMeta(getByIDQuery)).WithArgs(int64(1)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "x", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE external_models SET sale_v2=NULL, updated_at=now() WHERE id=$1`)).
		WithArgs(int64(1)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(getByIDQuery)).WithArgs(int64(1)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "x", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))

	h := NewHandler(s)
	req := httptest.NewRequest(http.MethodPost, "/x", nil)
	req.SetPathValue("id", "1")
	rec := httptest.NewRecorder()
	h.HandleRevertSaleV2(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock: %v", err)
	}
}

// 管理端列表：v2 行下发 PricingMode=v2 与 V2Prices 现价。
func TestHandleListAdmin_V2Prices(t *testing.T) {
	s, mock := mockService(t)
	now := time.Now()
	// List 查询（含 enabled 过滤之外的默认列表）：返回一行。
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT ` + cols + ` FROM external_models WHERE deleted_at IS NULL ORDER BY id ASC`)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "x", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))
	// SaleV2IDs
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM external_models WHERE sale_v2 IS NOT NULL AND sale_v2 <> 'null'::jsonb AND deleted_at IS NULL`)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
	// V2PriceOf
	mock.ExpectQuery(regexp.QuoteMeta(getSaleV2SQL)).WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"sale_v2"}).
			AddRow(`{"text":{"input":{"price":3,"cache":{"read":0.5,"write":0.25}},"output":{"price":4}}}`))

	h := NewHandler(s)
	rec := httptest.NewRecorder()
	h.HandleListAdmin(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/models", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data []struct {
			PricingMode string
			V2Prices    *PriceView
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Data) != 1 || body.Data[0].PricingMode != "v2" || body.Data[0].V2Prices == nil {
		t.Fatalf("应下发 v2 + V2Prices，got %+v", body.Data)
	}
	if body.Data[0].V2Prices.CacheWrite != 0.25 {
		t.Fatalf("V2Prices 不符: %+v", body.Data[0].V2Prices)
	}
}
