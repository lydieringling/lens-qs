package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"sync"
	"testing"

	"github.com/myonku/lens-qs-api/internal/ledger"
)

const (
	arcOperation      = "ARC镀膜"
	combinedOperation = "DMC+CNC+LOGO"
	measureOperation  = "量测"
	oqcOperation      = "OQC+包装"
)

type completionAudit struct {
	Items []struct {
		Action      string
		Transaction string `json:"transaction_id"`
		Reason      *string
	}
}

func (f *apiFixture) measurementOperations() map[string]string {
	ids := make(map[string]string)
	for _, code := range []string{oqcOperation, measureOperation, combinedOperation, arcOperation} {
		ids[code] = f.op(code)
	}
	return ids
}

func (f *apiFixture) readGroup(g ledger.Group) ledger.GroupDetail {
	f.t.Helper()
	var d ledger.GroupDetail
	decode(f.t, f.call("GET", "/operation-groups/"+g.ID, "", 200).Data, &d)
	return d
}

func (f *apiFixture) lotGroups(lotID string) map[string]ledger.GroupDetail {
	f.t.Helper()
	var resp struct{ Items []ledger.GroupDetail }
	decode(f.t, f.call("GET", "/product-lots/"+lotID+"/operation-groups?inspection_kind=NORMAL", "", 200).Data, &resp)
	groups := make(map[string]ledger.GroupDetail)
	for _, g := range resp.Items {
		groups[g.Group.OperationCode] = g
	}
	return groups
}

func qtyContent(total, qualified int) string {
	return fmt.Sprintf(`{"counts":{"total_qty":%d,"qualified_qty":%d},"lines":[{"seq":1,"defects":{"test-prick":{"concave":%d}}}]}`, total, qualified, max(0, total-qualified))
}

func qtySubmission(group ledger.Group, total, qualified int) string {
	return fmt.Sprintf(`{"operation_group_id":%q,"content":%s}`, group.ID, qtyContent(total, qualified))
}

func TestOQCClosesAtTieredTarget(t *testing.T) {
	f := newAPI(t)
	ops := f.measurementOperations()
	lot := f.register("QS-OQC-TIERED", sample05, 1_250)
	arc := f.group(lot.ID, ops[arcOperation], f.token)
	f.save(arc.ID, qtyContent(1_250, 1_250))
	combined := f.group(lot.ID, ops[combinedOperation], f.token)
	oqc := f.group(lot.ID, ops[oqcOperation], f.token)
	measure := f.group(lot.ID, ops[measureOperation], f.token)
	output := f.save(combined.ID, qtyContent(1_240, 1_201))

	check := func(state string, available, recorded int64, target *int64) {
		t.Helper()
		detail := f.readGroup(oqc)
		p := detail.Completion
		if detail.Group.State != state || (state == "CLOSED" && detail.Group.CloseKind != "AUTO") ||
			p.AvailableQty != available || p.RecordedQty != recorded ||
			(p.TargetQty == nil) != (target == nil) || (target != nil && *p.TargetQty != *target) {
			t.Fatalf("unexpected OQC progress: %+v, completion %+v", detail.Group, p)
		}
	}
	first := f.save(oqc.ID, qtyContent(124, 124))
	check("OPEN", 1_201, 124, nil)
	f.save(measure.ID, qtyContent(10, 10))
	check("OPEN", 1_201, 124, new(int64(125)))
	requireReason(t, f.call("POST", "/submissions", qtySubmission(oqc, 1_078, 1_078), 422), "total_qty_exceeds_previous_operation_qualified_qty")
	last := f.save(oqc.ID, qtyContent(2, 2))
	check("CLOSED", 1_201, 126, new(int64(125)))
	requireReason(t, f.call("POST", "/submissions", qtySubmission(oqc, 1, 1), 409), "operation_group_closed")
	reportPath := "/reports/product-lots/" + lot.ID
	var report struct {
		Groups  []ledger.ReportGroup
		AsOf    string `json:"as_of"`
		Through int64  `json:"through_event_id"`
	}
	decode(t, f.call("GET", reportPath, "", 200).Data, &report)
	reportIndex := slices.IndexFunc(report.Groups, func(group ledger.ReportGroup) bool { return group.Group.ID == oqc.ID })
	if reportIndex < 0 || *report.Groups[reportIndex].Completion.TargetQty != 125 ||
		report.Groups[reportIndex].Completion.AvailableQty != 1_201 {
		t.Fatal("report did not show the OQC target and cap separately", report)
	}
	snapshotPath := fmt.Sprintf("%s?as_of=%s&through_event_id=%d", reportPath, url.QueryEscape(report.AsOf), report.Through)
	snapshot := f.call("GET", snapshotPath, "", 200).Data

	f.call("POST", "/submissions/"+last.Submission.ID+"/cancel", `{"expected_version":1,"reason":"取消末笔"}`, 200)
	check("OPEN", 1_201, 124, new(int64(125)))
	f.call("PATCH", "/submissions/"+output.Submission.ID,
		`{"expected_version":1,"patch":{"counts":{"qualified_qty":1200},"lines":[{"seq":1,"defects":{"test-prick":{"concave":40}}}]}}`, 200)
	check("CLOSED", 1_200, 124, new(int64(100)))
	f.call("PATCH", "/submissions/"+first.Submission.ID,
		`{"expected_version":1,"patch":{"counts":{"total_qty":99,"qualified_qty":99}}}`, 200)
	check("OPEN", 1_200, 99, new(int64(100)))
	f.save(oqc.ID, qtyContent(1, 1))
	check("CLOSED", 1_200, 100, new(int64(100)))
	if !bytes.Equal(snapshot, f.call("GET", snapshotPath, "", 200).Data) {
		t.Fatal("later changes altered the OQC threshold or status at the saved event boundary")
	}
}

func TestMeasurementRouteCompletionAndRollback(t *testing.T) {
	f := newAPI(t)
	ops := f.measurementOperations()
	lot := f.register("QS-MEASUREMENT", sample05, 100)
	arc := f.group(lot.ID, ops[arcOperation], f.token)
	measure := f.group(lot.ID, ops[measureOperation], f.token)
	requireReason(t, f.call("POST", "/product-lots/"+lot.ID+"/operation-groups",
		fmt.Sprintf(`{"operation_id":%q}`, ops[oqcOperation]), 409), "previous_operation_required")
	combined := f.group(lot.ID, ops[combinedOperation], f.token)
	oqc := f.group(lot.ID, ops[oqcOperation], f.token)
	requireReason(t, f.call("POST", "/submissions", qtySubmission(measure, 1, 1), 409), "previous_operation_required")

	arcFirst := f.save(arc.ID, qtyContent(90, 90))
	arcPending := f.save(arc.ID, `{"counts":{"total_qty":10}}`)
	dmc := f.save(combined.ID, qtyContent(50, 46))
	f.save(oqc.ID, qtyContent(46, 45))
	measured := f.save(measure.ID, qtyContent(40, 30))
	measurePending := f.save(measure.ID, `{}`)
	expectOpen := func(group ledger.Group, available, recorded int64, pending int) ledger.GroupDetail {
		t.Helper()
		d := f.readGroup(group)
		p := d.Completion
		if d.Group.State != "OPEN" || p == nil || p.AvailableQty != available ||
			p.RecordedQty != recorded || p.PendingTotalCount != pending {
			t.Fatal("unexpected open quantity or completion", d, p)
		}
		return d
	}
	if p := expectOpen(combined, 90, 90, 1).Completion; p.TargetQty != nil || *p.LinkedOperationGroupID != measure.ID {
		t.Fatal("combined group finalized before ARC output or missed its partner", p)
	}
	if p := expectOpen(oqc, 46, 46, 0).Completion; p.TargetQty != nil {
		t.Fatal("OQC finalized before both branches closed", p)
	}
	f.call("PATCH", "/submissions/"+arcPending.Submission.ID, `{"expected_version":1,"patch":{"counts":{"qualified_qty":10}}}`, 200)
	if p := expectOpen(measure, 100, 90, 1).Completion; p.TargetQty == nil || *p.TargetQty != 100 {
		t.Fatal("ARC final target did not reach both branches", p)
	}
	limit := f.call("POST", "/submissions", qtySubmission(measure, 11, 10), 422)
	requireReason(t, limit, "total_qty_exceeds_order_batch_qty")
	if limit.Details["total_qty"] != float64(101) {
		t.Fatal("expected combined branch total", limit)
	}
	f.call("PATCH", "/submissions/"+measurePending.Submission.ID, `{"expected_version":1,"patch":{"counts":{"total_qty":10,"qualified_qty":4},"lines":[{"seq":1,"defects":{"test-prick":{"concave":6}}}]}}`, 200)
	groups := f.lotGroups(lot.ID)
	for _, code := range []string{combinedOperation, measureOperation, oqcOperation} {
		if g := groups[code].Group; g.State != "CLOSED" || g.CloseKind != "AUTO" {
			t.Fatal("missing coupled or OQC auto-close", code, g)
		}
	}
	if p := groups[oqcOperation].Completion; p.AvailableQty != 46 || *p.TargetQty != 46 {
		t.Fatal("measurement output leaked into OQC", p)
	}
	var current ledger.ProductLot
	decode(t, f.call("GET", "/order-batches/"+lot.ID+"?include_status=true", "", 200).Data, &current)
	if status := current.InspectionStatus; status == nil || status.NormalState != "CLOSED" || status.ClosedOperationCount != 4 || len(status.Operations) != 4 {
		t.Fatal("current status missed completion of the normal route", status)
	}
	for _, step := range current.InspectionStatus.Operations {
		if step.OperationID == ops[combinedOperation] || step.OperationID == ops[measureOperation] {
			if step.RecordedQty != 50 || step.PreviousOperation == nil || *step.PreviousOperation != arc.OperationID {
				t.Fatal("current progress must report each branch's own quantity and ARC predecessor", step)
			}
		}
	}
	var audit [2]completionAudit
	for i, g := range []ledger.Group{combined, measure} {
		decode(t, f.call("GET", "/audit-logs?entity=operation_group&entity_id="+g.ID, "", 200).Data, &audit[i])
	}
	if audit[0].Items[0].Action != "auto_close" || audit[1].Items[0].Action != "auto_close" ||
		audit[0].Items[0].Transaction != audit[1].Items[0].Transaction {
		t.Fatal("automatic closure was not audited as one transaction")
	}

	f.call("PATCH", "/submissions/"+measured.Submission.ID, `{"expected_version":1,"patch":{"counts":{"qualified_qty":40}}}`, 200)
	if p := f.readGroup(oqc).Completion; p.AvailableQty != 46 || *p.TargetQty != 46 {
		t.Fatal("measurement correction changed OQC capacity", p)
	}
	report := "/reports/product-lots/" + lot.ID
	before := f.call("GET", report, "", 200).Data
	for _, rejected := range []struct{ method, path, body string }{
		{"PATCH", arcFirst.Submission.ID, `{"expected_version":1,"patch":{"counts":{"qualified_qty":89},"lines":[{"seq":1,"defects":{"test-prick":{"concave":1}}}]}}`},
		{"POST", arcPending.Submission.ID + "/cancel", `{"expected_version":2,"reason":"前序取消"}`},
		{"PATCH", dmc.Submission.ID, `{"expected_version":1,"patch":{"counts":{"qualified_qty":45},"lines":[{"seq":1,"defects":{"test-prick":{"concave":5}}}]}}`},
		{"POST", dmc.Submission.ID + "/cancel", `{"expected_version":1,"reason":"前序取消"}`},
	} {
		requireReason(t, f.call(rejected.method, "/submissions/"+rejected.path, rejected.body, 422), "total_qty_exceeds_previous_operation_qualified_qty")
	}
	if after := f.call("GET", report, "", 200).Data; !bytes.Equal(reportEvidence(t, before), reportEvidence(t, after)) {
		t.Fatal("rejected quantity or cancellation added business events")
	}

	sampling := f.group(lot.ID, ops[measureOperation], f.sampling)
	var sample ledger.Detail
	decode(t, f.request("POST", "/api/v2/submissions", qtySubmission(sampling, 150, 149), f.sampling, "sampling-measurement", 201).Data, &sample)
	assertBatchNumber(t, sample, "1")
	for _, stat := range []struct {
		kind string
		want int64
	}{{"NORMAL", 50}, {"SAMPLING", 150}} {
		var summary ledger.SummaryResult
		decode(t, f.call("GET", "/stats/summary?inspection_kind="+stat.kind+"&operation_id="+ops[measureOperation], "", 200).Data, &summary)
		if summary.Total == nil || *summary.Total.Counts.Total.Value != stat.want {
			t.Fatal("measurement statistics crossed inspection kinds", stat.kind, summary.Total)
		}
	}
	if f.readGroup(sampling).Completion != nil || f.readGroup(measure).Group.State != "CLOSED" {
		t.Fatal("sampling changed the normal route")
	}
	f.call("POST", "/submissions/"+measurePending.Submission.ID+"/cancel", `{"expected_version":2,"reason":"量测记录作废"}`, 200)
	expectOpen(combined, 100, 90, 0)
	expectOpen(measure, 100, 90, 0)
	if p := expectOpen(oqc, 46, 46, 0).Completion; p.TargetQty != nil {
		t.Fatal("OQC retained a final target after reopening", p)
	}
}

func reportEvidence(t *testing.T, data json.RawMessage) []byte {
	t.Helper()
	var report struct {
		Groups  json.RawMessage
		Through int64 `json:"through_event_id"`
	}
	decode(t, data, &report)
	evidence, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	return evidence
}

func TestMeasurementRouteRaceAndManualCompletion(t *testing.T) {
	f := newAPI(t)
	ops := f.measurementOperations()
	lot := f.register("QS-MEASUREMENT-RACE", sample05, 100)
	arc := f.group(lot.ID, ops[arcOperation], f.token)
	combined := f.group(lot.ID, ops[combinedOperation], f.token)
	_, measurer := f.newAccount("only-measurement", fmt.Sprintf(`,"operation_ids":[%q]`, ops[measureOperation]))
	measure := f.group(lot.ID, ops[measureOperation], measurer)
	f.save(arc.ID, qtyContent(100, 100))
	f.save(combined.ID, qtyContent(50, 46))
	combinedBefore, measureBefore := f.readGroup(combined), f.readGroup(measure)

	var workers sync.WaitGroup
	statuses := make([]int, 2)
	start := make(chan struct{})
	for i, g := range []ledger.Group{combined, measure} {
		workers.Go(func() {
			<-start
			token := []string{f.token, measurer}[i]
			statuses[i] = f.serve("POST", "/api/v2/submissions", qtySubmission(g, 26, 26), token, fmt.Sprintf("race-branch-%d", i)).Code
		})
	}
	close(start)
	workers.Wait()
	slices.Sort(statuses)
	if !slices.Equal(statuses, []int{201, 422}) {
		t.Fatal("shared quantity accepted both writes", statuses)
	}
	combinedNow, measureNow := f.readGroup(combined), f.readGroup(measure)
	if combinedNow.Group.Version <= combinedBefore.Group.Version || measureNow.Group.Version <= measureBefore.Group.Version ||
		combinedNow.Completion.RecordedQty != 76 || measureNow.Completion.RecordedQty != 76 || !measureNow.Completion.CanClose {
		t.Fatal("shared progress or both version tokens did not advance", combinedNow, measureNow)
	}
	action := func(action string, version int64, status int) apiResponse {
		t.Helper()
		return f.request("POST", "/api/v2/operation-groups/"+measure.ID+"/"+action,
			fmt.Sprintf(`{"expected_version":%d,"reason":"确认共同少收量"}`, version), measurer, fmt.Sprintf("%s-%d", action, version), status)
	}
	requireReason(t, action("close", measureBefore.Group.Version, 409), "version_conflict")
	action("close", measureNow.Group.Version, 200)
	closed := f.lotGroups(lot.ID)
	for _, code := range []string{combinedOperation, measureOperation} {
		g := closed[code]
		if g.Group.CloseKind != "MANUAL" || !g.Completion.CanReopen {
			t.Fatal("both sides must close manually", code, g)
		}
	}
	action("reopen", closed[measureOperation].Group.Version, 200)
	var audit [2]completionAudit
	for i, group := range []ledger.Group{combined, measure} {
		if f.readGroup(group).Group.State != "OPEN" {
			t.Fatal("both sides must reopen", group)
		}
		decode(t, f.call("GET", "/audit-logs?entity=operation_group&entity_id="+group.ID, "", 200).Data, &audit[i])
		if len(audit[i].Items) < 2 || audit[i].Items[0].Action != "manual_reopen" || audit[i].Items[1].Action != "manual_close" ||
			*audit[i].Items[1].Reason != "确认共同少收量" {
			t.Fatal("missing part of the linked manual audit", audit[i])
		}
	}
	for i := range 2 {
		if audit[0].Items[i].Transaction != audit[1].Items[i].Transaction {
			t.Fatal("linked actions used separate transactions")
		}
	}
}

func TestMeasurementRouteZeroSideAndSameSideAccumulation(t *testing.T) {
	f := newAPI(t)
	ops := f.measurementOperations()
	for _, receiving := range []string{combinedOperation, measureOperation} {
		t.Run(receiving, func(t *testing.T) {
			lot := f.register("QS-ZERO-SIDE-"+receiving, sample05, 100)
			arc := f.group(lot.ID, ops[arcOperation], f.token)
			active := f.group(lot.ID, ops[receiving], f.token)
			empty := measureOperation
			if receiving == measureOperation {
				empty = combinedOperation
				f.group(lot.ID, ops[empty], f.token)
				f.group(lot.ID, ops[oqcOperation], f.token)
			}
			f.save(arc.ID, qtyContent(100, 100))
			f.save(active.ID, qtyContent(50, 46))
			f.save(active.ID, qtyContent(50, 40))
			groups := f.lotGroups(lot.ID)
			if groups[receiving].Group.CloseKind != "AUTO" || groups[empty].Group.CloseKind != "AUTO" ||
				groups[empty].Progress.Registered != 0 {
				t.Fatal("all units on one side should close both", groups)
			}
			if receiving == measureOperation {
				oqc := groups[oqcOperation]
				if oqc.Group.CloseKind != "AUTO" || oqc.Progress.Active != 0 || *oqc.Completion.TargetQty != 0 {
					t.Fatal("all-measurement route must allow an empty OQC group", oqc)
				}
			}
		})
	}
}
