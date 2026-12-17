// ledger.go 是管理端账本流水（/admin/ledger/*）的只读查询接口。
//
// 口径（数据层契约 §6.1）：
//   - 数据源是 ledger_entries（九字段）：ledger_id 是幂等键（唯一索引），同一条目只出现一次；
//   - 翻页固定 occurred_at ASC + ledger_id ASC，避免同一时间戳下翻页抖动；
//   - 金额列 cost_credits 已是积分（不做币种换算）；
//   - 新鲜度卡（L2）把「账本最新入账时间 / 最近成功拉取 / 待补拉窗口 / 开关」分开说，
//     账本关闭时状态接口仍要能返回（页面据此出「账本拉取已关闭」空态）。
package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/team/llmgateway/internal/pkg/decimalx"
	"github.com/team/llmgateway/internal/pkg/resp"
)

const (
	ledgerDefaultLimit = 200
	ledgerMaxLimit     = 1000
)

// ledgerEntryView 是账本流水的一行（字段名与前端 LedgerEntry 契约一致）。
type ledgerEntryView struct {
	ID              string    `json:"ID"`
	LedgerID        string    `json:"LedgerID"`
	Provider        string    `json:"Provider"`
	ProviderAccount string    `json:"ProviderAccount"`
	Model           string    `json:"Model"`
	TokensIn        int64     `json:"TokensIn"`
	TokensOut       int64     `json:"TokensOut"`
	CostCredits     float64   `json:"CostCredits"`
	OccurredAt      time.Time `json:"OccurredAt"`
}

// ledgerEntriesResponse 是 /admin/ledger/entries 的响应。
type ledgerEntriesResponse struct {
	Items     []ledgerEntryView `json:"Items"`
	Total     int64             `json:"Total"`
	CostTotal float64           `json:"CostTotal"`
	TokensIn  int64             `json:"TokensIn"`
	TokensOut int64             `json:"TokensOut"`
}

// ledgerStatusResponse 是 /admin/ledger/status 的响应（新鲜度卡）。
type ledgerStatusResponse struct {
	LastOccurredAt  *time.Time `json:"LastOccurredAt"`
	LastSuccessAt   *time.Time `json:"LastSuccessAt"`
	LagSeconds      *int64     `json:"LagSeconds"`
	BlockedWindows  int64      `json:"BlockedWindows"`
	ErrorWindows    int64      `json:"ErrorWindows"`
	PendingOffset   int64      `json:"PendingOffset"`
	BudgetExhausted bool       `json:"BudgetExhausted"`
	LedgerEnabled   bool       `json:"LedgerEnabled"`
}

// ledgerParam 取查询参数，兼容 PascalCase（前端契约）与 snake_case（外部调用）。
func ledgerParam(q url.Values, names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(q.Get(n)); v != "" {
			return v
		}
	}
	return ""
}

// ledgerFilter 是账本列表/汇总共用的过滤条件。
type ledgerFilter struct {
	From     *time.Time
	To       *time.Time
	Provider string
	Account  string
	Model    string
	LedgerID string
}

// ledgerWhere 构建账本过滤 WHERE 子句与参数（entries 与 summary 共用同一份口径）。
func ledgerWhere(f ledgerFilter) (string, []any) {
	conds := make([]string, 0, 6)
	args := make([]any, 0, 6)
	bind := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if f.From != nil {
		conds = append(conds, "occurred_at >= "+bind(*f.From))
	}
	if f.To != nil {
		conds = append(conds, "occurred_at <= "+bind(*f.To))
	}
	if f.Provider != "" {
		conds = append(conds, "provider = "+bind(f.Provider))
	}
	if f.Account != "" {
		conds = append(conds, "provider_account = "+bind(f.Account))
	}
	if f.Model != "" {
		conds = append(conds, "model = "+bind(f.Model))
	}
	if f.LedgerID != "" {
		conds = append(conds, "ledger_id = "+bind(f.LedgerID))
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// parseLedgerFilter 解析时间/供应商/账号/模型/幂等键过滤与分页。
func parseLedgerFilter(q url.Values, now time.Time) (ledgerFilter, int, int, error) {
	var f ledgerFilter
	fromRaw := ledgerParam(q, "From", "from")
	toRaw := ledgerParam(q, "To", "to")
	hasRange := fromRaw != "" || toRaw != ""
	if fromRaw != "" {
		t, err := parseRFC3339Lenient(fromRaw)
		if err != nil {
			return f, 0, 0, errors.New("From 需为 RFC3339 时间")
		}
		f.From = &t
	}
	if toRaw != "" {
		t, err := parseRFC3339Lenient(toRaw)
		if err != nil {
			return f, 0, 0, errors.New("To 需为 RFC3339 时间")
		}
		f.To = &t
	}
	f.Provider = ledgerParam(q, "Provider", "provider")
	f.Account = ledgerParam(q, "Account", "account")
	f.Model = ledgerParam(q, "Model", "model")
	f.LedgerID = ledgerParam(q, "LedgerID", "ledger_id")

	// 带 ledger_id 精确查且未显式给时间窗时不做默认 24h 截断：
	// 页面从账单详情点过来可能查很久以前的条目（前端也会自动放大到 30 天）。
	if !hasRange && f.LedgerID == "" {
		to := now
		from := now.Add(-24 * time.Hour)
		f.From, f.To = &from, &to
	}
	if f.From != nil && f.To != nil && f.To.Before(*f.From) {
		return f, 0, 0, errors.New("To 不得早于 From")
	}

	limit := ledgerDefaultLimit
	if v := ledgerParam(q, "Limit", "limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return f, 0, 0, errors.New("Limit 需为正整数")
		}
		if n > ledgerMaxLimit {
			n = ledgerMaxLimit
		}
		limit = n
	}
	offset := 0
	if v := ledgerParam(q, "Offset", "offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return f, 0, 0, errors.New("Offset 需为非负整数")
		}
		offset = n
	}
	return f, limit, offset, nil
}

// HandleLedgerEntries GET /api/v1/admin/ledger/entries
// 过滤：From / To（RFC3339）、Provider、Account、Model、LedgerID（幂等键精确查）；
// 分页：Limit（默认 200，上限 1000）、Offset（默认 0）；排序 occurred_at ASC + ledger_id ASC。
func (h *Admin) HandleLedgerEntries(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		resp.Err(w, r, http.StatusInternalServerError, resp.CodeInternalError, "账本查询未装配数据库")
		return
	}
	f, limit, offset, err := parseLedgerFilter(r.URL.Query(), h.now())
	if err != nil {
		resp.Err(w, r, http.StatusBadRequest, resp.CodeBadRequest, err.Error())
		return
	}
	where, args := ledgerWhere(f)

	var (
		total     int64
		costTotal float64
		tokensIn  int64
		tokensOut int64
	)
	if err := h.db.QueryRowContext(r.Context(),
		`SELECT count(*), COALESCE(sum(cost_credits),0),
		        COALESCE(sum(tokens_in),0), COALESCE(sum(tokens_out),0)
		   FROM ledger_entries`+where, args...).
		Scan(&total, &costTotal, &tokensIn, &tokensOut); err != nil {
		resp.Err(w, r, http.StatusInternalServerError, resp.CodeInternalError, "统计账本失败")
		return
	}

	limitArg := len(args) + 1
	offsetArg := len(args) + 2
	pageArgs := append(append([]any{}, args...), limit, offset)
	rows, err := h.db.QueryContext(r.Context(),
		`SELECT id, ledger_id, provider, provider_account, model,
		        tokens_in, tokens_out, cost_credits, occurred_at
		   FROM ledger_entries`+where+
			fmt.Sprintf(` ORDER BY occurred_at ASC, ledger_id ASC LIMIT $%d OFFSET $%d`, limitArg, offsetArg),
		pageArgs...)
	if err != nil {
		resp.Err(w, r, http.StatusInternalServerError, resp.CodeInternalError, "查询账本失败")
		return
	}
	defer rows.Close()

	items := make([]ledgerEntryView, 0, limit)
	for rows.Next() {
		var (
			id   int64
			item ledgerEntryView
		)
		if err := rows.Scan(&id, &item.LedgerID, &item.Provider, &item.ProviderAccount, &item.Model,
			&item.TokensIn, &item.TokensOut, &item.CostCredits, &item.OccurredAt); err != nil {
			resp.Err(w, r, http.StatusInternalServerError, resp.CodeInternalError, "读取账本失败")
			return
		}
		item.ID = strconv.FormatInt(id, 10)
		item.CostCredits = decimalx.Round5(item.CostCredits)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		resp.Err(w, r, http.StatusInternalServerError, resp.CodeInternalError, "遍历账本失败")
		return
	}

	resp.OK(w, r, ledgerEntriesResponse{
		Items:     items,
		Total:     total,
		CostTotal: decimalx.Round5(costTotal),
		TokensIn:  tokensIn,
		TokensOut: tokensOut,
	})
}

// HandleLedgerSummary GET /api/v1/admin/ledger/summary
// 与 entries 共用同一过滤口径，只返回汇总统计（供需要单独取汇总的调用方）。
func (h *Admin) HandleLedgerSummary(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		resp.Err(w, r, http.StatusInternalServerError, resp.CodeInternalError, "账本查询未装配数据库")
		return
	}
	f, _, _, err := parseLedgerFilter(r.URL.Query(), h.now())
	if err != nil {
		resp.Err(w, r, http.StatusBadRequest, resp.CodeBadRequest, err.Error())
		return
	}
	where, args := ledgerWhere(f)
	var (
		total     int64
		costTotal float64
		tokensIn  int64
		tokensOut int64
	)
	if err := h.db.QueryRowContext(r.Context(),
		`SELECT count(*), COALESCE(sum(cost_credits),0),
		        COALESCE(sum(tokens_in),0), COALESCE(sum(tokens_out),0)
		   FROM ledger_entries`+where, args...).
		Scan(&total, &costTotal, &tokensIn, &tokensOut); err != nil {
		resp.Err(w, r, http.StatusInternalServerError, resp.CodeInternalError, "统计账本失败")
		return
	}
	resp.OK(w, r, map[string]any{
		"Total":     total,
		"CostTotal": decimalx.Round5(costTotal),
		"TokensIn":  tokensIn,
		"TokensOut": tokensOut,
	})
}

// HandleLedgerStatus GET /api/v1/admin/ledger/status
// 新鲜度卡：最新入账、最近成功拉取、滞后秒数、blocked/error 窗口与待补拉 offset、账本开关。
func (h *Admin) HandleLedgerStatus(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		resp.Err(w, r, http.StatusInternalServerError, resp.CodeInternalError, "账本查询未装配数据库")
		return
	}
	ctx := r.Context()
	out := ledgerStatusResponse{LedgerEnabled: h.ledgerEnabled(ctx)}

	var lastOcc sql.NullTime
	if err := h.db.QueryRowContext(ctx, `SELECT max(occurred_at) FROM ledger_entries`).Scan(&lastOcc); err != nil {
		resp.Err(w, r, http.StatusInternalServerError, resp.CodeInternalError, "读取账本新鲜度失败")
		return
	}
	if lastOcc.Valid {
		t := lastOcc.Time
		out.LastOccurredAt = &t
		lag := int64(h.now().Sub(t).Seconds())
		if lag < 0 {
			lag = 0
		}
		out.LagSeconds = &lag
	}

	var (
		lastSuccess sql.NullTime
		blocked     int64
		errWin      int64
		pending     int64
	)
	if err := h.db.QueryRowContext(ctx,
		`SELECT COALESCE(
		            max(window_end) FILTER (WHERE status IN ('ok','alarm') AND detail ? 'fetched'),
		            max(window_end) FILTER (WHERE status IN ('ok','alarm')),
		            max(checked_at) FILTER (WHERE status IN ('ok','alarm'))
		        ),
		        count(*) FILTER (WHERE status = 'blocked'),
		        count(*) FILTER (WHERE status = 'error'),
		        COALESCE(sum(scroll_offset) FILTER (WHERE status IN ('blocked','error')), 0)
		   FROM reconcile_windows`).
		Scan(&lastSuccess, &blocked, &errWin, &pending); err != nil {
		resp.Err(w, r, http.StatusInternalServerError, resp.CodeInternalError, "读取对账窗口状态失败")
		return
	}
	if lastSuccess.Valid {
		t := lastSuccess.Time
		out.LastSuccessAt = &t
	}
	out.BlockedWindows = blocked
	out.ErrorWindows = errWin
	out.PendingOffset = pending
	out.BudgetExhausted = blocked > 0

	resp.OK(w, r, out)
}

// ledgerEnabled 读取 sys_configs['upstream.degrade'].ledger_enabled；配置缺失/非法时按开启处理。
func (h *Admin) ledgerEnabled(ctx context.Context) bool {
	if h.db == nil {
		return true
	}
	var raw []byte
	if err := h.db.QueryRowContext(ctx,
		`SELECT value FROM sys_configs WHERE key = 'upstream.degrade'`).Scan(&raw); err != nil {
		return true
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return true
	}
	if b, ok := parsed.(bool); ok {
		return b
	}
	m, ok := parsed.(map[string]any)
	if !ok {
		return true
	}
	v, ok := m["ledger_enabled"]
	if !ok {
		return true
	}
	switch b := v.(type) {
	case bool:
		return b
	case string:
		switch strings.ToLower(strings.TrimSpace(b)) {
		case "false", "0", "off", "no":
			return false
		}
	}
	return true
}
