package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/myonku/lens-qs-api/internal/ledger"
)

func TestPreviousOperationQuantityLimit(t *testing.T) {
	f := newAPI(t)
	lot := f.register("QS-ROUTE", sample05, 100)
	opA, opB, opC := f.op("A"), f.op("B"), f.op("C")
	groupPath := "/product-lots/" + lot.ID + "/operation-groups"
	requireReason(t, f.call("POST", groupPath, fmt.Sprintf(`{"operation_id":%q}`, opB), 409), "previous_operation_required")

	a := f.group(lot.ID, opA, f.token)
	b := f.group(lot.ID, opB, f.token)
	c := f.group(lot.ID, opC, f.token)
	create := func(groupID string, total, qualified int) string {
		return fmt.Sprintf(`{"operation_group_id":%q,"content":%s}`, groupID, qtyContent(total, qualified))
	}
	group := func(id string) ledger.Group {
		t.Helper()
		var detail ledger.GroupDetail
		decode(t, f.call("GET", "/operation-groups/"+id, "", 200).Data, &detail)
		return detail.Group
	}
	action := func(g ledger.Group, action, reason string, status int) apiResponse {
		t.Helper()
		return f.call("POST", "/operation-groups/"+g.ID+"/"+action, fmt.Sprintf(`{"expected_version":%d,"reason":%q}`, g.Version, reason), status)
	}

	requireReason(t, f.call("POST", "/submissions", create(b.ID, 1, 0), 409), "previous_operation_required")
	requireReason(t, f.call("POST", "/submissions", create(c.ID, 1, 0), 409), "previous_operation_required")
	first := f.save(a.ID, `{"counts":{"total_qty":60,"qualified_qty":55},"lines":[{"seq":1,"defects":{"test-prick":{"concave":5}}}]}`)
	f.save(b.ID, `{"counts":{"total_qty":55,"qualified_qty":50},"lines":[{"seq":1,"defects":{"test-prick":{"concave":5}}}]}`)
	if g := group(b.ID); g.State != "OPEN" {
		t.Fatal("downstream closed against provisional output", g)
	}
	limit := f.call("POST", "/submissions", create(b.ID, 1, 0), 422)
	requireReason(t, limit, "total_qty_exceeds_previous_operation_qualified_qty")
	if limit.Details["operation_group_id"] != b.ID || limit.Details["previous_operation_group_id"] != a.ID ||
		limit.Details["previous_operation_qualified_qty"] != float64(55) || limit.Details["total_qty"] != float64(56) {
		t.Fatal("wrong quantity limit", limit)
	}
	requireReason(t, action(group(b.ID), "close", "收料确认", 409), "manual_short_close_not_available")
	second := f.save(a.ID, `{"counts":{"total_qty":40,"qualified_qty":35},"lines":[{"seq":1,"defects":{"test-prick":{"concave":5}}}]}`)
	if g := group(a.ID); g.State != "CLOSED" || g.CloseKind != "AUTO" {
		t.Fatal("first operation did not close at initial quantity", g)
	}
	f.save(b.ID, `{"counts":{"total_qty":35,"qualified_qty":30},"lines":[{"seq":1,"defects":{"test-prick":{"concave":5}}}]}`)
	if g := group(b.ID); g.State != "CLOSED" || g.CloseKind != "AUTO" {
		t.Fatal("second operation did not close at final predecessor output", g)
	}
	requireReason(t, f.call("POST", "/submissions", create(b.ID, 0, 0), 409), "operation_group_closed")
	requireReason(t, action(group(b.ID), "reopen", "绕过累计限制", 409), "manual_reopen_requires_manual_close")

	reportPath := "/reports/product-lots/" + lot.ID
	snapshot := func() (json.RawMessage, int64) {
		var report struct {
			Groups  json.RawMessage `json:"groups"`
			Through int64           `json:"through_event_id"`
		}
		decode(t, f.call("GET", reportPath, "", 200).Data, &report)
		return report.Groups, report.Through
	}
	report, through := snapshot()
	requireReason(t, f.call("PATCH", "/submissions/"+first.Submission.ID,
		`{"expected_version":1,"patch":{"counts":{"qualified_qty":54},"lines":[{"seq":1,"defects":{"test-prick":{"concave":6}}}]}}`, 422), "total_qty_exceeds_previous_operation_qualified_qty")
	requireReason(t, f.call("POST", "/submissions/"+second.Submission.ID+"/cancel",
		`{"expected_version":1,"reason":"前序数量录错"}`, 422), "total_qty_exceeds_previous_operation_qualified_qty")
	if after, last := snapshot(); !bytes.Equal(report, after) || last != through {
		t.Fatal("failed upstream edit or cancellation changed the report")
	}

	f.save(c.ID, `{"counts":{"total_qty":78,"qualified_qty":75},"lines":[{"seq":1,"defects":{"test-prick":{"concave":3}}}]}`)
	if g := group(c.ID); g.State != "OPEN" {
		t.Fatal("shortage should require confirmation", g)
	}
	action(group(c.ID), "close", "上道合格 80 片，实收 78 片", 200)
	if g := group(c.ID); g.State != "CLOSED" || g.CloseKind != "MANUAL" {
		t.Fatal("shortage was not manually confirmed", g)
	}
	var audit struct {
		Items []struct{ Action, Reason string }
	}
	decode(t, f.call("GET", "/audit-logs?entity=operation_group&entity_id="+c.ID, "", 200).Data, &audit)
	if len(audit.Items) == 0 || audit.Items[0].Action != "manual_close" || audit.Items[0].Reason != "上道合格 80 片，实收 78 片" {
		t.Fatal("shortage confirmation is missing from audit", audit)
	}
	action(group(c.ID), "reopen", "补收两片", 200)
	f.save(c.ID, `{"counts":{"total_qty":2,"qualified_qty":2}}`)
	if g := group(c.ID); g.CloseKind != "AUTO" {
		t.Fatal("reopened group did not close at full receipt", g)
	}
}

func TestPendingPredecessorOutputClosesDownstreamOnLaterEdit(t *testing.T) {
	f := newAPI(t)
	lot := f.register("QS-PENDING", sample05, 100)
	opA, opB := f.op("A"), f.op("B")
	a := f.group(lot.ID, opA, f.token)
	b := f.group(lot.ID, opB, f.token)
	f.save(a.ID, `{"counts":{"total_qty":90,"qualified_qty":80},"lines":[{"seq":1,"defects":{"test-prick":{"concave":10}}}]}`)
	pending := f.save(a.ID, `{"counts":{"total_qty":10}}`)
	f.save(b.ID, `{"counts":{"total_qty":80,"qualified_qty":70},"lines":[{"seq":1,"defects":{"test-prick":{"concave":10}}}]}`)
	getState := func() ledger.Group {
		t.Helper()
		var d ledger.GroupDetail
		decode(t, f.call("GET", "/operation-groups/"+b.ID, "", 200).Data, &d)
		return d.Group
	}
	if g := getState(); g.State != "OPEN" {
		t.Fatal("downstream closed before all predecessor output was known", g)
	}
	f.call("PATCH", "/submissions/"+pending.Submission.ID, `{"expected_version":1,"patch":{"counts":{"qualified_qty":0},"lines":[{"seq":1,"defects":{"test-prick":{"concave":10}}}]}}`, 200)
	if g := getState(); g.CloseKind != "AUTO" {
		t.Fatal("downstream did not close when predecessor output became final", g)
	}
}

func TestSamplingDoesNotUseProductionQuantities(t *testing.T) {
	f := newAPI(t)
	opA, opB := f.op("A"), f.op("B")
	lot := f.register("QS-SAMPLING", "sample-type-23", 100)
	b := f.group(lot.ID, opB, f.sampling)
	for _, key := range []string{"sample-1", "sample-2"} {
		var d ledger.Detail
		decode(t, f.request("POST", "/api/v2/submissions",
			fmt.Sprintf(`{"operation_group_id":%q,"content":{"counts":{"total_qty":150,"qualified_qty":145},"lines":[{"seq":1,"defects":{"test-prick":{"concave":5}}}]}}`, b.ID),
			f.sampling, key, 201).Data, &d)
		if d.Lot.Quantity != 100 || d.Submission.State != "ACTIVE" {
			t.Fatal("sampling altered production quantity", d)
		}
	}
	var gd ledger.GroupDetail
	decode(t, f.call("GET", "/operation-groups/"+b.ID, "", 200).Data, &gd)
	requireReason(t, f.request("POST", "/api/v2/operation-groups/"+b.ID+"/close",
		fmt.Sprintf(`{"expected_version":%d,"reason":"抽检完成"}`, gd.Group.Version), f.sampling, "sample-close", 409), "operation_completion_not_applicable")
	path := "/order-batches/" + lot.ID
	f.call("PATCH", path, `{"expected_version":1,"reason":"核对初始生产量","order_batch_qty":90}`, 200)
	a := f.group(lot.ID, opA, f.token)
	f.save(a.ID, `{"counts":{"total_qty":90,"qualified_qty":80},"lines":[{"seq":1,"defects":{"test-prick":{"concave":10}}}]}`)
	requireReason(t, f.call("PATCH", path, `{"expected_version":2,"reason":"锁定后改量","order_batch_qty":89}`, 422), "total_qty_exceeds_order_batch_qty")
	var audit struct {
		Items []struct{ Action, Reason string }
	}
	decode(t, f.call("GET", "/audit-logs?entity=order_batch&entity_id="+lot.ID, "", 200).Data, &audit)
	if len(audit.Items) != 2 || audit.Items[0].Action != "update" || audit.Items[0].Reason != "核对初始生产量" {
		t.Fatal("sampling-independent quantity change was not audited", audit)
	}
}
