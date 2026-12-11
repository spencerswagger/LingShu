package model

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/team/llmgateway/internal/domain/billing"
	"github.com/team/llmgateway/internal/pkg/resp"
)

// fakePricer 是 PriceSource 的测试替身：只关心 ResolveCatalog 的命中结果与入参。
type fakePricer struct {
	price    CatalogPrice
	ok       bool
	provider string
	modelID  string
	name     string
}

func (f *fakePricer) ReferencePrice(string) (PriceRef, bool) { return PriceRef{}, false }
func (f *fakePricer) ResolveCatalog(provider, modelID, externalName string) (CatalogPrice, bool) {
	f.provider, f.modelID, f.name = provider, modelID, externalName
	return f.price, f.ok
}
func (f *fakePricer) SearchPrices(string) []CatalogEntry { return nil }
func (f *fakePricer) LastUpdated() time.Time             { return time.Time{} }

const (
	getByIDQuery = `SELECT ` + cols + ` FROM external_models WHERE id = $1 AND deleted_at IS NULL`
	getSaleV2SQL = `SELECT sale_v2 FROM external_models WHERE id = $1 AND deleted_at IS NULL`
)

// v2TreeArg 断言写入的 JSONB 可被 v2 解析且四段价等于 want。
type v2TreeArg struct{ want billing.V2Prices }

func (a v2TreeArg) Match(v driver.Value) bool {
	b, ok := v.([]byte)
	if !ok {
		return false
	}
	p, err := billing.V2PricesFromTree(b)
	return err == nil && p == a.want
}

func testCatalogPrice() CatalogPrice {
	return CatalogPrice{
		Source: CatalogSourceInfo{Provider: "deepseek", ModelID: "deepseek-chat", InputUSD: 0.27, OutputUSD: 1.1, CacheReadUSD: 0.07},
		Prices: PriceView{Input: 1.836, Output: 7.48, CacheRead: 0.476},
	}
}

// 预览：旧三段口径 → 目录折算，返回 Before/After 且不落库。
func TestApplyCatalog_DryRunLegacy(t *testing.T) {
	s, mock := mockService(t)
	now := time.Now()
	mock.ExpectQuery(regexp.QuoteMeta(getByIDQuery)).WithArgs(int64(1)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "deepseek-chat", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))
	mock.ExpectQuery(regexp.QuoteMeta(getSaleV2SQL)).WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"sale_v2"}).AddRow(nil))

	fp := &fakePricer{price: testCatalogPrice(), ok: true}
	s.SetPriceSource(fp)

	res, err := s.ApplyCatalog(context.Background(), 1, "deepseek", "deepseek-chat", true)
	if err != nil {
		t.Fatalf("apply catalog dry-run: %v", err)
	}
	if !res.DryRun || res.Mode != "legacy" {
		t.Fatalf("期望 dry-run + legacy，got %+v", res)
	}
	if res.Before.Input != 1 || res.Before.Output != 2 || res.Before.CacheRead != 0.1 {
		t.Fatalf("Before 应取旧三段，got %+v", res.Before)
	}
	if res.After != testCatalogPrice().Prices {
		t.Fatalf("After 应取目录折算价，got %+v", res.After)
	}
	if fp.provider != "deepseek" || fp.modelID != "deepseek-chat" {
		t.Fatalf("应把显式条目传给 pricer，got %s/%s", fp.provider, fp.modelID)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("dry-run 不应写库: %v", err)
	}
}

// 当前已是 v2 口径：Before 取 sale_v2 四段价，Mode=v2。
func TestApplyCatalog_BeforeFromV2(t *testing.T) {
	s, mock := mockService(t)
	now := time.Now()
	mock.ExpectQuery(regexp.QuoteMeta(getByIDQuery)).WithArgs(int64(1)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "x", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))
	mock.ExpectQuery(regexp.QuoteMeta(getSaleV2SQL)).WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"sale_v2"}).
			AddRow(`{"text":{"input":{"price":3,"cache":{"read":0.5,"write":0.25}},"output":{"price":4}}}`))

	s.SetPriceSource(&fakePricer{price: testCatalogPrice(), ok: true})
	res, err := s.ApplyCatalog(context.Background(), 1, "", "", true)
	if err != nil {
		t.Fatalf("apply catalog: %v", err)
	}
	if res.Mode != "v2" {
		t.Fatalf("期望 v2 口径，got %s", res.Mode)
	}
	want := PriceView{Input: 3, Output: 4, CacheRead: 0.5, CacheWrite: 0.25}
	if res.Before != want {
		t.Fatalf("Before 应取 sale_v2，got %+v want %+v", res.Before, want)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock: %v", err)
	}
}

// 确认写入：DryRun=false 写 sale_v2（v2 形状可被 ParseV2Cost 复读）。
func TestApplyCatalog_ApplyWritesV2(t *testing.T) {
	s, mock := mockService(t)
	now := time.Now()
	mock.ExpectQuery(regexp.QuoteMeta(getByIDQuery)).WithArgs(int64(1)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "x", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))
	mock.ExpectQuery(regexp.QuoteMeta(getSaleV2SQL)).WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"sale_v2"}).AddRow(nil))
	// 重应用前再读一次旧树（PreserveMultipliers）。
	mock.ExpectQuery(regexp.QuoteMeta(getSaleV2SQL)).WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"sale_v2"}).AddRow(nil))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE external_models SET sale_v2=$1, updated_at=now() WHERE id=$2`)).
		WithArgs(v2TreeArg{want: billing.V2Prices{Input: 1.836, Output: 7.48, CacheRead: 0.476}}, int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	s.SetPriceSource(&fakePricer{price: testCatalogPrice(), ok: true})
	res, err := s.ApplyCatalog(context.Background(), 1, "deepseek", "deepseek-chat", false)
	if err != nil {
		t.Fatalf("apply catalog: %v", err)
	}
	if res.DryRun {
		t.Fatalf("确认应用后 DryRun 应为 false")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock: %v", err)
	}
}

// Recommend 路径：未指定条目时按模型名解析。
func TestApplyCatalog_RecommendByName(t *testing.T) {
	s, mock := mockService(t)
	now := time.Now()
	mock.ExpectQuery(regexp.QuoteMeta(getByIDQuery)).WithArgs(int64(1)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "deepseek-chat", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))
	mock.ExpectQuery(regexp.QuoteMeta(getSaleV2SQL)).WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"sale_v2"}).AddRow(nil))

	fp := &fakePricer{price: testCatalogPrice(), ok: true}
	s.SetPriceSource(fp)
	if _, err := s.ApplyCatalog(context.Background(), 1, "", "", true); err != nil {
		t.Fatalf("apply catalog: %v", err)
	}
	if fp.name != "deepseek-chat" {
		t.Fatalf("应把对外名传给 pricer，got %q", fp.name)
	}
}

// 模型不存在 → 404。
func TestApplyCatalog_ModelNotFound(t *testing.T) {
	s, mock := mockService(t)
	mock.ExpectQuery(regexp.QuoteMeta(getByIDQuery)).WithArgs(int64(9)).WillReturnError(sql.ErrNoRows)
	_, err := s.ApplyCatalog(context.Background(), 9, "p", "m", true)
	assertAPIError(t, err, resp.CodeNotFound)
}

// 目录无参考价 → 404。
func TestApplyCatalog_NoCatalogPrice(t *testing.T) {
	s, mock := mockService(t)
	now := time.Now()
	mock.ExpectQuery(regexp.QuoteMeta(getByIDQuery)).WithArgs(int64(1)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "x", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))
	s.SetPriceSource(&fakePricer{ok: false})
	_, err := s.ApplyCatalog(context.Background(), 1, "", "", true)
	assertAPIError(t, err, resp.CodeNotFound)
}

// v2 模型上改三段价 → 409（避免「页面改了、实际没变」的假改价）。
func TestUpdateModel_V2RejectsLegacyRates(t *testing.T) {
	s, mock := mockService(t)
	now := time.Now()
	mock.ExpectQuery(regexp.QuoteMeta(getByIDQuery)).WithArgs(int64(1)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "x", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))
	mock.ExpectQuery(regexp.QuoteMeta(getSaleV2SQL)).WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"sale_v2"}).
			AddRow(`{"text":{"input":{"price":3,"cache":{"read":0.5}},"output":{"price":4}}}`))

	_, err := s.UpdateModel(context.Background(), 1, ExternalModelInput{
		ExternalName: "x",
		SaleRates:    billing.Rates{"input": 9, "output": 2, "cache_read": 0.1}, // 改了 input
	})
	assertAPIError(t, err, resp.CodeConflict)
}

// v2 模型上走旧「一键应用售价」→ 409（该路径写 sale_rates，对 v2 不生效）。
func TestApplyPrice_V2Rejected(t *testing.T) {
	s, mock := mockService(t)
	mock.ExpectQuery(regexp.QuoteMeta(getSaleV2SQL)).WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"sale_v2"}).
			AddRow(`{"text":{"input":{"price":3,"cache":{"read":0.5}},"output":{"price":4}}}`))
	s.SetPriceSource(&fakePricer{price: testCatalogPrice(), ok: true})
	_, err := s.ApplyPrice(context.Background(), 1)
	assertAPIError(t, err, resp.CodeConflict)
}

// SyncPrices：v2 行跳过，不写三段价。
func TestSyncPrices_SkipsV2Models(t *testing.T) {
	s, mock := mockService(t)
	now := time.Now()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM external_models WHERE sale_v2 IS NOT NULL AND sale_v2 <> 'null'::jsonb AND deleted_at IS NULL`)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT ` + cols + ` FROM external_models WHERE deleted_at IS NULL ORDER BY id ASC`)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "x", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))
	s.SetPriceSource(&fakePricer{price: testCatalogPrice(), ok: true})
	res, err := s.SyncPrices(context.Background())
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if len(res.Updated) != 0 || len(res.Skipped) != 0 {
		t.Fatalf("v2 行应整体跳过，got %+v", res)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("v2 行不得写 sale_rates: %v", err)
	}
}

// 回退：清除 sale_v2，重新读取模型。
func TestRevertSaleV2(t *testing.T) {
	s, mock := mockService(t)
	now := time.Now()
	mock.ExpectQuery(regexp.QuoteMeta(getByIDQuery)).WithArgs(int64(1)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "x", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE external_models SET sale_v2=NULL, updated_at=now() WHERE id=$1`)).
		WithArgs(int64(1)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(getByIDQuery)).WithArgs(int64(1)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "x", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))

	if _, err := s.RevertSaleV2(context.Background(), 1); err != nil {
		t.Fatalf("revert: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock: %v", err)
	}
}

func assertAPIError(t *testing.T, err error, code int) {
	t.Helper()
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != code {
		t.Fatalf("期望 APIError code=%d，got %v", code, err)
	}
}

// 目录缺价段（cache_read=0）不得把已配置的售价清零：只覆盖 >0 段，其余沿用 Before。
func TestApplyCatalog_ZeroSegmentKeepsBefore(t *testing.T) {
	s, mock := mockService(t)
	now := time.Now()
	mock.ExpectQuery(regexp.QuoteMeta(getByIDQuery)).WithArgs(int64(1)).
		WillReturnRows(extRow(&ExternalModel{ID: 1, ExternalName: "x", Enabled: true, SaleRates: saleRates(), CreatedAt: now, UpdatedAt: now}, `{"input":1,"output":2,"cache_read":0.1}`))
	mock.ExpectQuery(regexp.QuoteMeta(getSaleV2SQL)).WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"sale_v2"}).AddRow(nil))
	// 重应用时再读一次旧树（无旧树 → nil）。
	mock.ExpectQuery(regexp.QuoteMeta(getSaleV2SQL)).WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"sale_v2"}).AddRow(nil))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE external_models SET sale_v2=$1, updated_at=now() WHERE id=$2`)).
		WithArgs(v2TreeArg{want: billing.V2Prices{Input: 1.836, Output: 7.48, CacheRead: 0.1}}, int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	fp := &fakePricer{ok: true}
	fp.price = testCatalogPrice()
	fp.price.Prices.CacheRead = 0 // 目录缺缓存读价
	s.SetPriceSource(fp)
	res, err := s.ApplyCatalog(context.Background(), 1, "deepseek", "deepseek-chat", false)
	if err != nil {
		t.Fatalf("apply catalog: %v", err)
	}
	if res.After.CacheRead != 0.1 {
		t.Fatalf("cache_read 应保留 Before 的 0.1，got %v", res.After.CacheRead)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock: %v", err)
	}
}

// input/output 同时为 0 的目录条目拒绝写入（防空价覆盖成免费）。
func TestApplyCatalog_RejectsAllZero(t *testing.T) {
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
	_, err := s.ApplyCatalog(context.Background(), 1, "", "", false)
	assertAPIError(t, err, resp.CodeBadRequest)
}
