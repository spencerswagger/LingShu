package billing

import (
	"strings"
	"testing"
)

func TestRecordWhere_CostSourceAndAttributionFilters(t *testing.T) {
	// 不传新条件时 SQL 形状与参数个数保持不变（9 个基础参数）。
	baseWhere, baseArgs := recordWhereOn("br.", RecordFilter{})
	if len(baseArgs) != 9 {
		t.Fatalf("基础参数个数=%d，want 9", len(baseArgs))
	}
	if strings.Contains(baseWhere, "cost_source") || strings.Contains(baseWhere, "upstream_provider") {
		t.Fatalf("未传条件时不应出现新过滤列：%s", baseWhere)
	}

	where, args := recordWhereOn("br.", RecordFilter{
		CostSource:       "none",
		UpstreamProvider: "openai",
		UpstreamAccount:  "acct-1",
		UpstreamProtocol: "openai",
		UpstreamModel:    "gpt-4o",
	})
	if len(args) != 14 {
		t.Fatalf("参数个数=%d，want 14", len(args))
	}
	for _, want := range []string{
		"br.cost_source = $10",
		"br.upstream_provider = $11",
		"br.upstream_account = $12",
		"br.upstream_protocol = $13",
		"br.upstream_model = $14",
	} {
		if !strings.Contains(where, want) {
			t.Fatalf("缺少条件 %q：%s", want, where)
		}
	}
	if args[9] != "none" || args[10] != "openai" || args[11] != "acct-1" ||
		args[12] != "openai" || args[13] != "gpt-4o" {
		t.Fatalf("参数值不符：%+v", args[9:])
	}

	yes, no := true, false
	whereYes, argsYes := recordWhereOn("br.", RecordFilter{HasLedger: &yes})
	if len(argsYes) != 9 || !strings.Contains(whereYes, "br.ledger_entry_id IS NOT NULL") {
		t.Fatalf("HasLedger=true 条件不符：%s", whereYes)
	}
	whereNo, argsNo := recordWhereOn("br.", RecordFilter{HasLedger: &no})
	if len(argsNo) != 9 || !strings.Contains(whereNo, "br.ledger_entry_id IS NULL") {
		t.Fatalf("HasLedger=false 条件不符：%s", whereNo)
	}
}
