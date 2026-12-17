package console

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/team/llmgateway/internal/domain/billing"
)

func TestHandleLedgerEntries_FiltersSummaryAndPagination(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	from := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	occurred1 := from.Add(time.Hour)
	occurred2 := from.Add(2 * time.Hour)

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT count(*), COALESCE(sum(cost_credits),0),`)).
		WithArgs(from, to, "openai", "acct-1", "gpt-4o", "led-001").
		WillReturnRows(sqlmock.NewRows([]string{"total", "cost", "tin", "tout"}).
			AddRow(int64(2), 1.23456, int64(1500), int64(500)))

	mock.ExpectQuery(regexp.QuoteMeta(`FROM ledger_entries WHERE occurred_at >= $1 AND occurred_at <= $2`)).
		WithArgs(from, to, "openai", "acct-1", "gpt-4o", "led-001", 2, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "ledger_id", "provider", "provider_account", "model",
			"tokens_in", "tokens_out", "cost_credits", "occurred_at",
		}).
			AddRow(int64(101), "led-001", "openai", "acct-1", "gpt-4o", int64(1000), int64(300), 0.5, occurred1).
			AddRow(int64(102), "led-002", "openai", "acct-1", "gpt-4o", int64(500), int64(200), 0.73456, occurred2))

	admin := NewAdmin(db, billing.NewSqlStore(db), testUserIDFrom)
	admin.now = func() time.Time { return to }

	q := url.Values{}
	q.Set("From", from.Format(time.RFC3339))
	q.Set("To", to.Format(time.RFC3339))
	q.Set("Provider", "openai")
	q.Set("Account", "acct-1")
	q.Set("Model", "gpt-4o")
	q.Set("LedgerID", "led-001")
	q.Set("Limit", "2")
	q.Set("Offset", "1")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/ledger/entries?"+q.Encode(), nil)
	rec := httptest.NewRecorder()
	admin.HandleLedgerEntries(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码应为 200，got %d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data ledgerEntriesResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析响应失败：%v body=%s", err, rec.Body.String())
	}
	got := payload.Data
	if got.Total != 2 || got.TokensIn != 1500 || got.TokensOut != 500 || got.CostTotal != 1.23456 {
		t.Fatalf("汇总不符：%+v", got)
	}
	if len(got.Items) != 2 {
		t.Fatalf("条目数=%d，want 2", len(got.Items))
	}
	if got.Items[0].ID != "101" || got.Items[0].LedgerID != "led-001" || got.Items[0].CostCredits != 0.5 {
		t.Fatalf("首行不符：%+v", got.Items[0])
	}
	if got.Items[1].CostCredits != 0.73456 {
		t.Fatalf("金额应保留 5 位：%+v", got.Items[1])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL 期望未满足：%v", err)
	}
}

func TestHandleLedgerEntries_LedgerIDWithoutRangeSkipsDefaultWindow(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`FROM ledger_entries WHERE ledger_id = $1`)).
		WithArgs("led-old").
		WillReturnRows(sqlmock.NewRows([]string{"total", "cost", "tin", "tout"}).
			AddRow(int64(1), 0.25, int64(10), int64(20)))
	mock.ExpectQuery(regexp.QuoteMeta(`ORDER BY occurred_at ASC, ledger_id ASC LIMIT $2 OFFSET $3`)).
		WithArgs("led-old", 200, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "ledger_id", "provider", "provider_account", "model",
			"tokens_in", "tokens_out", "cost_credits", "occurred_at",
		}).AddRow(int64(1), "led-old", "anthropic", "acct", "claude", int64(10), int64(20), 0.25,
			time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)))

	admin := NewAdmin(db, billing.NewSqlStore(db), testUserIDFrom)
	admin.now = func() time.Time { return time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC) }
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/ledger/entries?LedgerID=led-old", nil)
	rec := httptest.NewRecorder()
	admin.HandleLedgerEntries(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码应为 200，got %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL 期望未满足：%v", err)
	}
}

func TestHandleLedgerEntries_DefaultsLast24h(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	from := now.Add(-24 * time.Hour)

	mock.ExpectQuery(regexp.QuoteMeta(`FROM ledger_entries WHERE occurred_at >= $1 AND occurred_at <= $2`)).
		WithArgs(from, now).
		WillReturnRows(sqlmock.NewRows([]string{"total", "cost", "tin", "tout"}).
			AddRow(int64(0), 0.0, int64(0), int64(0)))
	mock.ExpectQuery(regexp.QuoteMeta(`ORDER BY occurred_at ASC, ledger_id ASC LIMIT $3 OFFSET $4`)).
		WithArgs(from, now, 200, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "ledger_id", "provider", "provider_account", "model",
			"tokens_in", "tokens_out", "cost_credits", "occurred_at",
		}))

	admin := NewAdmin(db, billing.NewSqlStore(db), testUserIDFrom)
	admin.now = func() time.Time { return now }
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/ledger/entries", nil)
	rec := httptest.NewRecorder()
	admin.HandleLedgerEntries(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码应为 200，got %d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data ledgerEntriesResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析响应失败：%v", err)
	}
	if payload.Data.Items == nil {
		t.Fatalf("空结果 Items 应为 [] 而不是 null")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL 期望未满足：%v", err)
	}
}

func TestHandleLedgerEntries_BadParams(t *testing.T) {
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()
	admin := NewAdmin(db, billing.NewSqlStore(db), testUserIDFrom)

	cases := []string{
		"/api/v1/admin/ledger/entries?From=not-a-time",
		"/api/v1/admin/ledger/entries?From=2026-11-16T00:00:00Z&To=2026-11-15T00:00:00Z",
		"/api/v1/admin/ledger/entries?Limit=0",
		"/api/v1/admin/ledger/entries?Offset=-1",
	}
	for _, path := range cases {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		admin.HandleLedgerEntries(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s 应返回 400，got %d body=%s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestHandleLedgerEntries_LimitClamped(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()
	from := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)

	mock.ExpectQuery(regexp.QuoteMeta(`FROM ledger_entries WHERE occurred_at >= $1 AND occurred_at <= $2`)).
		WithArgs(from, to).
		WillReturnRows(sqlmock.NewRows([]string{"total", "cost", "tin", "tout"}).
			AddRow(int64(0), 0.0, int64(0), int64(0)))
	mock.ExpectQuery(regexp.QuoteMeta(`ORDER BY occurred_at ASC, ledger_id ASC LIMIT $3 OFFSET $4`)).
		WithArgs(from, to, ledgerMaxLimit, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "ledger_id", "provider", "provider_account", "model",
			"tokens_in", "tokens_out", "cost_credits", "occurred_at",
		}))

	admin := NewAdmin(db, billing.NewSqlStore(db), testUserIDFrom)
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/admin/ledger/entries?From="+from.Format(time.RFC3339)+"&To="+to.Format(time.RFC3339)+"&Limit=99999", nil)
	rec := httptest.NewRecorder()
	admin.HandleLedgerEntries(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码应为 200，got %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL 期望未满足：%v", err)
	}
}

func TestHandleLedgerSummary(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	from := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	mock.ExpectQuery(regexp.QuoteMeta(`FROM ledger_entries WHERE occurred_at >= $1 AND occurred_at <= $2`)).
		WithArgs(from, to).
		WillReturnRows(sqlmock.NewRows([]string{"total", "cost", "tin", "tout"}).
			AddRow(int64(3), 2.5, int64(300), int64(100)))

	admin := NewAdmin(db, billing.NewSqlStore(db), testUserIDFrom)
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/admin/ledger/summary?From="+from.Format(time.RFC3339)+"&To="+to.Format(time.RFC3339), nil)
	rec := httptest.NewRecorder()
	admin.HandleLedgerSummary(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码应为 200，got %d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析响应失败：%v", err)
	}
	if payload.Data["Total"].(float64) != 3 || payload.Data["CostTotal"].(float64) != 2.5 {
		t.Fatalf("汇总不符：%+v", payload.Data)
	}
}

func TestHandleLedgerStatus(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	now := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	lastOcc := now.Add(-210 * time.Second)
	lastSuccess := now.Add(-time.Minute)

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM sys_configs WHERE key = 'upstream.degrade'`)).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow([]byte(`{"ledger_enabled":false}`)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT max(occurred_at) FROM ledger_entries`)).
		WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(lastOcc))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM reconcile_windows`)).
		WillReturnRows(sqlmock.NewRows([]string{"last_success", "blocked", "err", "pending"}).
			AddRow(lastSuccess, int64(1), int64(2), int64(4000)))

	admin := NewAdmin(db, billing.NewSqlStore(db), testUserIDFrom)
	admin.now = func() time.Time { return now }
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/ledger/status", nil)
	rec := httptest.NewRecorder()
	admin.HandleLedgerStatus(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码应为 200，got %d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data ledgerStatusResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析响应失败：%v body=%s", err, rec.Body.String())
	}
	got := payload.Data
	if got.LastOccurredAt == nil || !got.LastOccurredAt.Equal(lastOcc) {
		t.Fatalf("LastOccurredAt 不符：%+v", got.LastOccurredAt)
	}
	if got.LastSuccessAt == nil || !got.LastSuccessAt.Equal(lastSuccess) {
		t.Fatalf("LastSuccessAt 不符：%+v", got.LastSuccessAt)
	}
	if got.LagSeconds == nil || *got.LagSeconds != 210 {
		t.Fatalf("LagSeconds 应为 210，got %v", got.LagSeconds)
	}
	if got.BlockedWindows != 1 || got.ErrorWindows != 2 || got.PendingOffset != 4000 || !got.BudgetExhausted {
		t.Fatalf("窗口状态不符：%+v", got)
	}
	if got.LedgerEnabled {
		t.Fatalf("配置 ledger_enabled=false 时 LedgerEnabled 应为 false")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL 期望未满足：%v", err)
	}
}

func TestHandleLedgerStatus_EmptyLedger(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM sys_configs WHERE key = 'upstream.degrade'`)).
		WillReturnRows(sqlmock.NewRows([]string{"value"}))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT max(occurred_at) FROM ledger_entries`)).
		WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(nil))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM reconcile_windows`)).
		WillReturnRows(sqlmock.NewRows([]string{"last_success", "blocked", "err", "pending"}).
			AddRow(nil, int64(0), int64(0), int64(0)))

	admin := NewAdmin(db, billing.NewSqlStore(db), testUserIDFrom)
	admin.now = func() time.Time { return time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC) }
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/ledger/status", nil)
	rec := httptest.NewRecorder()
	admin.HandleLedgerStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码应为 200，got %d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data ledgerStatusResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析响应失败：%v", err)
	}
	if payload.Data.LastOccurredAt != nil || payload.Data.LagSeconds != nil || !payload.Data.LedgerEnabled {
		t.Fatalf("空账本状态不符：%+v", payload.Data)
	}
}

func TestHandleReconcileWindows_SkipReasonAndDetail(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	from := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	start := from.Add(10 * time.Minute)

	mock.ExpectQuery(regexp.QuoteMeta(`FROM reconcile_windows`)).
		WithArgs(from, to, 500).
		WillReturnRows(sqlmock.NewRows([]string{
			"window_start", "window_end", "status", "alarm_streak",
			"local_count", "upstream_count", "local_tokens", "upstream_tokens",
			"deviation_rate", "scroll_offset", "checked_at", "detail",
		}).
			AddRow(start, start.Add(time.Minute), "skipped", int16(0), nil, nil, nil, nil, nil, int64(0), start,
				[]byte(`{"skip_reason":"fetch_blocked","reason":"fetch_blocked"}`)).
			AddRow(start.Add(time.Minute), start.Add(2*time.Minute), "skipped", int16(0), nil, nil, nil, nil, nil, int64(0), start,
				[]byte(`{"reason":"ledger_disabled"}`)))

	admin := NewAdmin(db, billing.NewSqlStore(db), testUserIDFrom)
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/admin/ops/reconcile-windows?From="+from.Format(time.RFC3339)+"&To="+to.Format(time.RFC3339), nil)
	rec := httptest.NewRecorder()
	admin.HandleReconcileWindows(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码应为 200，got %d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data struct {
			Items []reconcileWindow `json:"Items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析响应失败：%v body=%s", err, rec.Body.String())
	}
	if len(payload.Data.Items) != 2 {
		t.Fatalf("条目数=%d，want 2", len(payload.Data.Items))
	}
	if payload.Data.Items[0].SkipReason != "fetch_blocked" {
		t.Fatalf("SkipReason=%q，want fetch_blocked", payload.Data.Items[0].SkipReason)
	}
	if payload.Data.Items[0].Detail["skip_reason"] != "fetch_blocked" {
		t.Fatalf("Detail 未透传：%+v", payload.Data.Items[0].Detail)
	}
	if payload.Data.Items[1].SkipReason != "ledger_disabled" {
		t.Fatalf("历史行应回退 detail.reason，got %q", payload.Data.Items[1].SkipReason)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL 期望未满足：%v", err)
	}
}

func TestHandleReconcileWindows_StatusFilter(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	from := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	mock.ExpectQuery(regexp.QuoteMeta(`AND status = $3 ORDER BY window_start DESC LIMIT $4`)).
		WithArgs(from, to, "skipped", 500).
		WillReturnRows(sqlmock.NewRows([]string{
			"window_start", "window_end", "status", "alarm_streak",
			"local_count", "upstream_count", "local_tokens", "upstream_tokens",
			"deviation_rate", "scroll_offset", "checked_at", "detail",
		}))

	admin := NewAdmin(db, billing.NewSqlStore(db), testUserIDFrom)
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/admin/ops/reconcile-windows?From="+from.Format(time.RFC3339)+"&To="+to.Format(time.RFC3339)+"&Status=skipped", nil)
	rec := httptest.NewRecorder()
	admin.HandleReconcileWindows(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码应为 200，got %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL 期望未满足：%v", err)
	}

	req = httptest.NewRequest(http.MethodGet,
		"/api/v1/admin/ops/reconcile-windows?From="+from.Format(time.RFC3339)+"&To="+to.Format(time.RFC3339)+"&Status=bad", nil)
	rec = httptest.NewRecorder()
	admin.HandleReconcileWindows(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("非法 Status 应返回 400，got %d", rec.Code)
	}
}

func TestBuildBillingsFilter_CostSourceAndAttribution(t *testing.T) {
	q := url.Values{}
	q.Set("cost_source", "none")
	q.Set("upstream_provider", "openai")
	q.Set("upstream_account", "acct")
	q.Set("upstream_protocol", "openai")
	q.Set("upstream_model", "gpt-4o")
	q.Set("HasLedger", "false")
	f, err := buildBillingsFilter(q)
	if err != nil {
		t.Fatalf("不应报错：%v", err)
	}
	if f.CostSource != "none" || f.UpstreamProvider != "openai" || f.UpstreamAccount != "acct" ||
		f.UpstreamProtocol != "openai" || f.UpstreamModel != "gpt-4o" ||
		f.HasLedger == nil || *f.HasLedger {
		t.Fatalf("过滤条件未解析：%+v", f)
	}

	q.Set("cost_source", "bad")
	if _, err := buildBillingsFilter(q); err == nil || !strings.Contains(err.Error(), "CostSource") {
		t.Fatalf("非法 CostSource 应报错，got %v", err)
	}
	q.Set("cost_source", "none")
	q.Set("HasLedger", "maybe")
	if _, err := buildBillingsFilter(q); err == nil || !strings.Contains(err.Error(), "HasLedger") {
		t.Fatalf("非法 HasLedger 应报错，got %v", err)
	}
}

func TestFillAttributionAndBillingDetail(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT billing_id,`)).
		WithArgs("b1", "b2").
		WillReturnRows(sqlmock.NewRows([]string{
			"billing_id", "upstream_provider", "upstream_account", "upstream_protocol",
			"upstream_model", "ledger_entry_id", "cost_source",
		}).
			AddRow("b1", "openai", "acct-1", "openai", "gpt-4o", "led-1", "ledger").
			AddRow("b2", "", "", "", "", "", "none"))

	admin := NewAdmin(db, billing.NewSqlStore(db), testUserIDFrom)
	list := []billingListItem{{BillingID: "b1"}, {BillingID: "b2"}}
	admin.fillAttribution(t.Context(), list)
	if list[0].UpstreamProvider != "openai" || list[0].LedgerEntryID != "led-1" || list[0].CostSource != "ledger" {
		t.Fatalf("b1 归因未补齐：%+v", list[0])
	}
	if list[1].CostSource != "none" || list[1].UpstreamProvider != "" {
		t.Fatalf("b2 归因不符：%+v", list[1])
	}

	mock.ExpectQuery(regexp.QuoteMeta(`FROM billing_records WHERE billing_id = $1`)).
		WithArgs("b1").
		WillReturnRows(sqlmock.NewRows([]string{
			"provider", "account", "protocol", "model", "ledger", "cost_source",
		}).AddRow("openai", "acct-1", "openai", "gpt-4o", "led-1", "ledger"))
	p, a, pr, m, lid, cs := admin.billingAttribution(t.Context(), "b1")
	if p != "openai" || a != "acct-1" || pr != "openai" || m != "gpt-4o" || lid != "led-1" || cs != "ledger" {
		t.Fatalf("单条归因不符：%s %s %s %s %s %s", p, a, pr, m, lid, cs)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL 期望未满足：%v", err)
	}
}
