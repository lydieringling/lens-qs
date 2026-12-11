package server

import (
	"fmt"
	"testing"

	"github.com/myonku/lens-qs-api/internal/ledger"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
)

func TestCurrentInspectionStatus(t *testing.T) {
	f := newAPI(t)
	const includeStatus = "?include_status=true"
	form := f.registerForm("QS-STATUS", sample05, 150)
	empty := f.registerForm("QS-STATUS-EMPTY", sample05, 15)
	first, second := f.addOrder(form.ID, 100), f.addOrder(form.ID, 50)
	formPath := "/form-registrations/" + form.ID
	batchPath := "/order-batches/" + second.ID
	opA, opB := f.op("A"), f.op("B")

	var formDetail ledger.FormRegistration
	decode(t, f.call("GET", formPath, "", 200).Data, &formDetail)
	if formDetail.InspectionStatus != nil || formDetail.AllocationStatus != "CLOSED" {
		t.Fatal("status must be opt-in and independent of the allocation", formDetail)
	}
	f.call("GET", "/order-batches?include_status=1", "", 400)
	f.call("GET", "/form-registrations?include_status=", "", 400)
	f.call("GET", "/order-batches/unknown"+includeStatus, "", 404)

	normalA := f.group(first.ID, opA, f.token)
	closedA := f.save(normalA.ID, `{"counts":{"total_qty":100,"qualified_qty":90},"lines":[{"seq":1,"defects":{"test-prick":{"concave":10}}}]}`)
	var page httpx.Page[ledger.ProductLot]
	decode(t, f.call("GET", "/order-batches?include_status=true&form_registration_id="+form.ID, "", 200).Data, &page)
	if page.Total != 2 || len(page.Items) != 2 {
		t.Fatal("status read changed batch pagination", page)
	}
	for _, lot := range page.Items {
		status := lot.InspectionStatus
		if status == nil || status.Operations == nil {
			t.Fatal("missing batch status", lot)
		}
		if lot.ID == second.ID {
			if status.NormalState != "NOT_STARTED" || len(status.Operations) != 0 {
				t.Fatal("untouched batch has progress", status)
			}
			continue
		}
		if lot.ID != first.ID || lot.OrderBatchNo != "01" || status.NormalState != "IN_PROGRESS" ||
			status.RouteOperationCount != 2 || status.ClosedOperationCount != 1 || len(status.Operations) != 2 {
			t.Fatal("incorrect first batch progress", lot, status)
		}
		a, b := status.Operations[0], status.Operations[1]
		if a.OperationID != opA || a.ReportingState != "CLOSED" || a.RecordedQty != 100 || a.ActiveCount != 1 ||
			b.OperationID != opB || b.ReportingState != "NOT_STARTED" || b.GroupID != nil || b.PreviousOperation == nil || *b.PreviousOperation != opA {
			t.Fatal("missing completed or not-started route step", status.Operations)
		}
	}
	normalB := f.group(first.ID, opB, f.token)
	f.save(normalB.ID, `{"counts":{"total_qty":90,"qualified_qty":89},"lines":[{"seq":1,"defects":{"test-prick":{"concave":1}}}]}`)
	sampling := f.group(second.ID, opA, f.sampling)
	f.request("POST", "/api/v2/submissions", fmt.Sprintf(`{"operation_group_id":%q,"content":{"counts":{"total_qty":200}}}`, sampling.ID), f.sampling, "status-sampling", 201)
	var lot ledger.ProductLot
	decode(t, f.call("GET", batchPath+includeStatus, "", 200).Data, &lot)
	if status := lot.InspectionStatus; status.NormalState != "NOT_STARTED" || len(status.Operations) != 1 ||
		status.Operations[0].Kind != "SAMPLING" || status.Operations[0].ReportingState != "OPEN" || status.Operations[0].RecordedQty != 200 {
		t.Fatal("sampling opened or changed the normal route", status)
	}

	var forms httpx.Page[ledger.FormRegistration]
	decode(t, f.call("GET", "/form-registrations?include_status=true&keyword=QS-STATUS", "", 200).Data, &forms)
	if len(forms.Items) != 2 || forms.Total != 2 {
		t.Fatal("form status changed the listed forms", forms)
	}
	for _, item := range forms.Items {
		status := item.InspectionStatus
		if item.ID == empty.ID {
			if status.NormalState != "NOT_STARTED" || status.BatchCount != 0 || status.Operations == nil || len(status.Operations) != 0 {
				t.Fatal("incorrect status for a form without batches", status)
			}
			continue
		}
		if status.NormalState != "IN_PROGRESS" || status.BatchCount != 2 || status.ClosedBatchCount != 1 || len(status.Operations) != 3 {
			t.Fatal("incorrect form rollup", status)
		}
		for _, op := range status.Operations {
			if op.OperationID == opA && op.Kind == "NORMAL" && (op.RecordedQty != 100 || op.ClosedBatchCount != 1) ||
				op.Kind == "SAMPLING" && (op.RecordedQty != 200 || op.ClosedBatchCount != 0) {
				t.Fatal("form totals crossed inspection types", op)
			}
		}
	}

	nextA := f.group(second.ID, opA, f.token)
	pending := f.save(nextA.ID, `{}`)
	decode(t, f.call("GET", "/product-lots/"+second.ID+includeStatus, "", 200).Data, &lot)
	if step := lot.InspectionStatus.Operations[0]; step.PendingTotalCount != 1 || step.RecordedQty != 0 || step.ReportingState != "OPEN" {
		t.Fatal("missing total handling", step)
	}
	f.call("PATCH", "/submissions/"+pending.Submission.ID, `{"expected_version":1,"patch":{"counts":{"total_qty":50,"qualified_qty":45},"lines":[{"seq":1,"defects":{"test-prick":{"concave":5}}}]}}`, 200)
	nextB := f.group(second.ID, opB, f.token)
	last := f.save(nextB.ID, `{"counts":{"total_qty":45,"qualified_qty":44},"lines":[{"seq":1,"defects":{"test-prick":{"concave":1}}}]}`)
	decode(t, f.call("GET", formPath+includeStatus, "", 200).Data, &formDetail)
	if status := formDetail.InspectionStatus; status.NormalState != "CLOSED" || status.ClosedBatchCount != 2 {
		t.Fatal("form should be closed after both normal routes finish", status)
	}
	f.call("PATCH", formPath, fmt.Sprintf(`{"expected_version":%d,"form_total_qty":160,"reason":"追加配额"}`, formDetail.Version), 200)
	decode(t, f.call("GET", formPath+includeStatus, "", 200).Data, &formDetail)
	if status := formDetail.InspectionStatus; status.NormalState != "IN_PROGRESS" || status.ClosedBatchCount != 2 || formDetail.RemainingQty != 10 {
		t.Fatal("the form has open allocation even with all registered batches complete", formDetail)
	}
	f.call("POST", "/submissions/"+last.Submission.ID+"/cancel", `{"expected_version":1,"reason":"作废"}`, 200)
	decode(t, f.call("GET", batchPath+includeStatus, "", 200).Data, &lot)
	if status := lot.InspectionStatus; status.NormalState != "IN_PROGRESS" || status.ClosedOperationCount != 1 ||
		status.Operations[0].PendingTotalCount != 0 || status.Operations[0].RecordedQty != 50 ||
		status.Operations[1].ReportingState != "OPEN" || status.Operations[1].RecordedQty != 0 || status.Operations[1].ActiveCount != 0 {
		t.Fatal("status did not reflect current revisions and cancellation", status)
	}

	var submissions ledger.ListResult
	decode(t, f.call("GET", "/submissions?form_registration_id="+form.ID+"&order_batch_no=01&operation_id="+opA, "", 200).Data, &submissions)
	if len(submissions.Items) != 1 || submissions.Items[0].Submission.ID != closedA.Submission.ID {
		t.Fatal("padded order filter did not select the intended submission", submissions)
	}
	row := submissions.Items[0]
	if row.Lot == nil || row.Lot.RegistrationID != form.ID || row.Group == nil || row.Group.ID != normalA.ID ||
		row.Group.OperationLabel != normalA.OperationLabel || row.Group.State != "CLOSED" || row.Group.CloseKind != "AUTO" {
		t.Fatal("submission row did not include current lot and group info", row)
	}
	legacy := f.legacySubmission(f.uid, "未归组", `{}`)
	var detail ledger.Detail
	decode(t, f.call("GET", "/submissions/"+legacy.Submission.ID, "", 200).Data, &detail)
	if detail.Lot != nil || detail.Group != nil {
		t.Fatal("unassigned submission showed a lot or operation group", detail)
	}
}
