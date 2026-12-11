package server

import (
	"fmt"
	"testing"

	"github.com/myonku/lens-qs-api/internal/ledger"
)

func TestSubmissionDefectCoverage(t *testing.T) {
	f := newAPI(t)
	lot := f.lot()
	op := f.op("A")
	normal := f.group(lot.ID, op, f.token)
	sampling := f.group(lot.ID, op, f.sampling)
	body := func(group ledger.Group, content string) string {
		return fmt.Sprintf(`{"operation_group_id":%q,"content":%s}`, group.ID, content)
	}
	const insufficient = `{"counts":{"total_qty":10,"qualified_qty":7,"defect_qty":1},"lines":[{"seq":1,"defects":{"test-prick":{"concave":2,"convex":0,"both":null}}}]}`
	const enough = `{"counts":{"total_qty":10,"qualified_qty":7},"lines":[{"seq":1,"defects":{"test-prick":{"concave":2,"both":1}}},{"seq":2,"defects":{"test-scratch":{"convex":1}}}]}`
	check := func(r apiResponse, path string, required, recorded float64) {
		t.Helper()
		requireReason(t, r, "insufficient_defect_qty")
		if r.Details["path"] != path || r.Details["required_defect_qty"] != required || r.Details["recorded_defect_qty"] != recorded {
			t.Fatal("unexpected defect coverage details", r)
		}
	}
	check(f.call("POST", "/submissions", body(normal, insufficient), 422), "content.lines", 3, 2)
	check(f.request("POST", "/api/v2/submissions", body(sampling, insufficient), f.sampling, "sample-short", 422), "content.lines", 3, 2)
	batch := f.call("POST", "/submissions/batch", fmt.Sprintf(`{"items":[%s,%s]}`, body(normal, enough), body(normal, insufficient)), 422)
	check(batch, "content.lines", 3, 2)
	if batch.Details["index"] != float64(1) {
		t.Fatal("missing batch item index", batch)
	}
	saved := f.save(normal.ID, enough)
	assertBatchNumber(t, saved, "1")
	path := "/submissions/" + saved.Submission.ID
	check(f.call("PATCH", path, `{"expected_version":1,"patch":{"lines":[]}}`, 422), "patch.lines", 3, 0)
	check(f.call("PATCH", path, `{"expected_version":1,"patch":{"counts":{"qualified_qty":5}}}`, 422), "patch.lines", 5, 4)
	f.call("PATCH", path, `{"expected_version":1,"patch":{"counts":{"qualified_qty":6}}}`, 200)
	f.save(normal.ID, `{"counts":{"total_qty":7}}`)
	f.save(normal.ID, `{"counts":{"total_qty":7,"qualified_qty":7}}`)
}

func TestMeasurementSkipsSubmissionDefectCoverage(t *testing.T) {
	f := newAPI(t)
	ops := f.measurementOperations()
	lot := f.register("QS-MEASURE-DEFECT-COVERAGE", sample05, 20)
	arc := f.group(lot.ID, ops[arcOperation], f.token)
	f.save(arc.ID, qtyContent(20, 20))
	normal := f.group(lot.ID, ops[measureOperation], f.token)
	sampling := f.group(lot.ID, ops[measureOperation], f.sampling)
	combined := f.group(lot.ID, ops[combinedOperation], f.token)

	const content = `{"counts":{"total_qty":10,"qualified_qty":7}}`
	measured := f.save(normal.ID, content)
	path := "/submissions/" + measured.Submission.ID
	f.call("PATCH", path, `{"expected_version":1,"patch":{"counts":{"qualified_qty":5},"lines":[]}}`, 200)
	requireReason(t, f.call("PATCH", path, `{"expected_version":2,"patch":{"counts":{"total_qty":21}}}`, 422), "total_qty_exceeds_order_batch_qty")
	requireReason(t, f.call("PATCH", path, `{"expected_version":2,"patch":{"lines":[{"seq":1,"defects":{"test-prick":{"concave":-1}}}]}}`, 422), "quantity_out_of_range")

	f.request("POST", "/api/v2/submissions/batch",
		fmt.Sprintf(`{"items":[{"operation_group_id":%q,"content":%s}]}`, sampling.ID, content),
		f.sampling, "sampling-measurement-no-defects", 201)
	requireReason(t, f.call("POST", "/submissions",
		fmt.Sprintf(`{"operation_group_id":%q,"content":%s}`, combined.ID, content), 422), "insufficient_defect_qty")
}
