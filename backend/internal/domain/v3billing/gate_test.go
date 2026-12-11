package v3billing

// gate_test.go：结算链路单一路径回归（原 kill-switch 已随 S3 切换移除）。
//
// 历史：2026-11-20 引入 V3_SETTLE_ENABLED kill-switch（默认关，旧链路 settleOneLegacy 兜底）；
// S3 切换后 v2 计价（sale_v2/cost_v2）只有新链路读，双链路并存会让「页面显示 v2 价、
// 实际按旧三段扣费」，kill-switch 于本批移除，新链路成为唯一结算路径。
//
// 测试纪律：随机名（rseg）避免用例特判名字。

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// TestNewPoller_ConstructorShape 构造签名自 kill-switch 移除后不再带模式注入
// （原 SetNewSettleEnabled 已删）；这里钉住 setter 不复活。
func TestNewPoller_ConstructorShape(t *testing.T) {
	p := NewPoller(nil, nil, nil, nil)
	if p == nil || p.interval != 60*time.Second {
		t.Fatalf("构造默认 60s 轮询；got %+v", p)
	}
	var anyType interface{} = p
	if _, ok := anyType.(interface{ SetNewSettleEnabled(bool) }); ok {
		t.Fatalf("SetNewSettleEnabled 已随 kill-switch 移除，不得复活")
	}
}

// TestOnce_AutoDrawerRow_SettlesViaBinding 绑定在抽屉形态（bound_internal_ref=group/auto-<id>），
// req_model 是网关 auto 形态：按绑定候选命中正常结算（原 A/B 用例的「开」侧）。
func TestOnce_AutoDrawerRow_SettlesViaBinding(t *testing.T) {
	reqModel := "auto/" + rseg(t)
	served := "served-" + rseg(t)
	caller := "caller-" + rseg(t)
	rates := map[string]float64{"input": 1, "output": 2, "cache_read": 0.1}
	rowVals := []any{"lg-leg", time.Now(), "prov", served, reqModel, caller,
		int64(7), int64(100), int64(50), int64(0), int64(0), float64(0)}

	f := newFixture(t)
	f.expectOnceRows(rowVals)
	f.expectGroups()
	f.expectToken(caller)
	f.expectCostMiss("prov", served)
	f.expectPriceHit(true, "group/auto-"+strings.TrimPrefix(reqModel, "auto/"), "drawer-ext", rates)
	f.expectSettled("lg-leg", 0)
	if n, err := f.p.Once(context.Background()); err != nil || n != 1 {
		t.Fatalf("Once = (%d, %v)，期望 (1, nil)", n, err)
	}
	reqs := f.rec.reqs
	if len(reqs) != 1 || reqs[0].Fail || reqs[0].ExternalModel != "drawer-ext" {
		t.Fatalf("应按绑定命中结算：reqs=%+v", reqs)
	}
}

// TestOnce_UnknownName_UnpricedFallback 名字查不到落 unpriced 账单（不重试、可补收），
// 毒行不产生第二种账单形态。
func TestOnce_UnknownName_UnpricedFallback(t *testing.T) {
	f := newFixture(t)
	unknown := "no-such-" + rseg(t)
	f.expectOnceRows([]any{"lg-x", time.Now(), "prov", "served-x", unknown, "caller-x",
		int64(0), int64(10), int64(5), int64(0), int64(0), float64(0)})
	f.expectToken("caller-x")
	f.expectCostMiss("prov", "served-x")
	f.expectAllPriceMiss(unknown, "served-x", nil, 0)
	if _, err := f.p.Once(context.Background()); err != nil {
		t.Fatalf("Once 失败：%v", err)
	}
	reqs := f.rec.reqs
	if len(reqs) != 1 || !reqs[0].Fail || reqs[0].Status != "unpriced" {
		t.Fatalf("查不到售价应落 unpriced 账单，reqs=%+v", reqs)
	}
}

// TestRebillEntrance_MultiFormNoSnapshot 补收入口多形态归一（评审 P3）：
// 无组快照桥时，三种调用形态都要能过预检——不再被单形态归一误判成「该组没有售价」。
func TestRebillEntrance_MultiFormNoSnapshot(t *testing.T) {
	ctx := context.Background()
	rates := map[string]float64{"input": 1, "output": 1, "cache_read": 0.1}

	t.Run("裸名输入按抽屉绑定过预检", func(t *testing.T) {
		f := newFixture(t)
		bare := rseg(t)
		f.expectGroups() // 无桥快照
		// refs = [group/<bare>, auto/<bare>, group/auto-<slug(bare)>]。
		// rf1=group/<bare>：非 auto 组 ref 不反推 auto/ → 全 miss；
		// rf2=auto/<bare>：绑定候选 [group/auto-<bare>, auto/<bare>]，第二发命中抽屉绑定。
		f.expectPriceMiss(true, "group/"+bare)
		f.expectPriceMiss(false, "group/"+bare)
		f.expectPriceMiss(true, "group/auto-"+bare)
		f.expectPriceHit(true, "auto/"+bare, "drawer-ext", rates)
		f.expectScan() // 该组没有 unpriced 账单 → 空扫描，预检通过即可
		res, err := f.p.Rebill(ctx, bare)
		if err != nil {
			t.Fatalf("裸名输入无快照应能过预检（修复前 400）：%v", err)
		}
		if res.GroupRef != "group/"+bare || res.Scanned != 0 {
			t.Fatalf("GroupRef=%q Scanned=%d", res.GroupRef, res.Scanned)
		}
	})

	t.Run("auto/<m> 输入按镜像绑定过预检", func(t *testing.T) {
		f := newFixture(t)
		m := rseg(t)
		f.expectGroups()
		// refs 首位 = group/auto-<m>，绑定存镜像形态 → 首发命中。
		f.expectPriceHit(true, "group/auto-"+m, "mirror-ext", rates)
		f.expectScan()
		res, err := f.p.Rebill(ctx, "auto/"+m)
		if err != nil {
			t.Fatalf("auto/<m> 输入无快照应能过预检：%v", err)
		}
		if res.GroupRef != "group/auto-"+m {
			t.Fatalf("GroupRef=%q", res.GroupRef)
		}
	})

	t.Run("slug 输入还原不出非 slug 绑定（已知局限，桥可解）", func(t *testing.T) {
		f := newFixture(t)
		display := "Flash " + rseg(t) // 大小写+空格：非 slug 安全
		slugInput := "auto/" + groupSlug(display)
		f.expectGroups()
		// 绑定真源存的是抽屉原样形态 auto/Flash <seg>；slug 有损，从 slug 串还原不出它。
		// 该形态必须走组快照桥（display_name）——入口多形态只保证无损方向的互认。
		f.expectAllPriceMiss("group/auto-"+groupSlug(display), "", nil, 1)
		f.expectAllPriceMiss(slugInput, "", nil, 1)
		if _, err := f.p.Rebill(ctx, slugInput); !errors.Is(err, ErrRebillGroupUnpriced) {
			t.Fatalf("slug 有损方向的已知局限应整体 400（ErrRebillGroupUnpriced），实际：%v", err)
		}
	})
}
