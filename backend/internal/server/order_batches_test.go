package server

import (
	"bytes"
	"fmt"
	"net/url"
	"slices"
	"sync"
	"testing"

	"github.com/myonku/lens-qs-api/internal/ledger"
)

type formReport struct {
	Form    ledger.FormRegistration `json:"form_registration"`
	Batches []struct {
		Lot    ledger.ProductLot `json:"product_lot"`
		Groups []ledger.ReportGroup
	} `json:"order_batches"`
	Summary []ledger.Aggregate
	AsOf    string `json:"as_of"`
	Through int64  `json:"through_event_id"`
}

func TestOrderBatchAllocationAndHistoricalTrace(t *testing.T) {
	f := newAPI(t)
	form := f.registerForm("QS-TWO-ORDERS", sample05, 1000)
	formPath := "/form-registrations/" + form.ID
	reportPath := "/reports" + formPath
	loadForm := func() ledger.FormRegistration {
		t.Helper()
		var current ledger.FormRegistration
		decode(t, f.call("GET", formPath, "", 200).Data, &current)
		return current
	}
	checkAllocation := func(total, allocated, remaining int64, status string) ledger.FormRegistration {
		t.Helper()
		current := loadForm()
		if current.TotalQty != total || current.AllocatedQty != allocated || current.RemainingQty != remaining || current.AllocationStatus != status {
			t.Fatal("unexpected allocation", current)
		}
		return current
	}
	checkAllocation(1000, 0, 1000, "OPEN")
	f.call("PATCH", formPath, `{"expected_version":1,"reason":"手动闭合","allocation_status":"CLOSED"}`, 400)
	var candidates struct {
		Items []ledger.ProductLot
		Total int
	}
	candidatePath := "/api/v2/order-batches?form_registration_id=" + form.ID + "&shared_form_no=QS-TWO"
	decode(t, f.request("GET", candidatePath, "", f.token, "", 200).Data, &candidates)
	if candidates.Total != 0 || len(candidates.Items) != 0 {
		t.Fatal("form without orders produced fill candidates", candidates)
	}

	first := f.addOrder(form.ID, 500)
	if first.OrderBatchNo != "1" || first.RegistrationID != form.ID || first.SampleIdentity != drawing05 {
		t.Fatal("first order did not inherit the form", first)
	}
	checkAllocation(1000, 500, 500, "OPEN")
	opA, opB := f.op("A"), f.op("B")
	groupA1 := f.group(first.ID, opA, f.token)
	firstSplit := f.save(groupA1.ID, `{"counts":{"total_qty":300,"qualified_qty":280},"lines":[{"seq":1,"defects":{"test-prick":{"concave":20}}}]}`)
	saveAttempt := func(group string, qty int, status int) apiResponse {
		t.Helper()
		return f.call("POST", "/submissions", fmt.Sprintf(`{"operation_group_id":%q,"content":{"counts":{"total_qty":%d}}}`, group, qty), status)
	}
	requireReason(t, saveAttempt(groupA1.ID, 201, 422), "total_qty_exceeds_order_batch_qty")
	secondSplit := f.save(groupA1.ID, `{"counts":{"total_qty":200,"qualified_qty":190},"lines":[{"seq":1,"defects":{"test-prick":{"concave":10}}}]}`)
	if *firstSplit.Submission.BatchNo != "1" || *secondSplit.Submission.BatchNo != "2" {
		t.Fatal("unexpected split numbering", firstSplit.Submission, secondSplit.Submission)
	}
	saved := f.call("GET", reportPath, "", 200).Data
	var early formReport
	decode(t, saved, &early)
	if len(early.Batches) != 1 || early.Form.RemainingQty != 500 || len(early.Batches[0].Groups) != 1 ||
		early.Batches[0].Groups[0].Group.State != "CLOSED" || *early.Batches[0].Groups[0].Completion.TargetQty != 500 {
		t.Fatal("initial report missed the only active order and its target", early)
	}
	fixed := fmt.Sprintf("%s?as_of=%s&through_event_id=%d", reportPath, url.QueryEscape(early.AsOf), early.Through)

	second := f.addOrder(form.ID, 500)
	if second.OrderBatchNo != "2" || second.ID == first.ID || second.SampleIdentity != drawing05 {
		t.Fatal("second order identity", second)
	}
	checkAllocation(1000, 1000, 0, "CLOSED")
	want := f.request("GET", candidatePath, "", f.token, "", 200).Data
	if got := f.request("GET", candidatePath, "", f.sampling, "", 200).Data; !bytes.Equal(got, want) {
		t.Fatal("normal and sampling candidates differ")
	}
	decode(t, want, &candidates)
	if candidates.Total != 2 || len(candidates.Items) != 2 {
		t.Fatal("shared list did not return two orders", candidates)
	}
	candidateNumbers := map[string]string{}
	for _, candidate := range candidates.Items {
		candidateNumbers[candidate.ID] = candidate.OrderBatchNo
	}
	if candidateNumbers[first.ID] != "01" || candidateNumbers[second.ID] != "02" {
		t.Fatal("candidate batch numbers must use at least two digits", candidateNumbers)
	}
	if got := f.call("GET", "/product-lots?form_registration_id="+form.ID+"&shared_form_no=QS-TWO", "", 200).Data; !bytes.Equal(got, want) {
		t.Fatal("candidate alias returned different batch numbers or IDs", string(got))
	}
	f.call("GET", fmt.Sprintf("/reports/product-lots/%s?as_of=%s&through_event_id=%d", second.ID, url.QueryEscape(early.AsOf), early.Through), "", 404)

	groupA2 := f.group(second.ID, opA, f.token)
	groupB2 := f.group(second.ID, opB, f.token)
	d := f.save(groupA2.ID, `{"counts":{"total_qty":70,"qualified_qty":60},"lines":[{"seq":1,"defects":{"test-prick":{"concave":10}}}]}`)
	if *d.Submission.BatchNo != "1" {
		t.Fatal("inspection split numbering leaked across orders", d.Submission)
	}
	requireReason(t, saveAttempt(groupB2.ID, 61, 422), "total_qty_exceeds_previous_operation_qualified_qty")
	sampling := f.group(second.ID, opA, f.sampling)
	samplingBody := fmt.Sprintf(`{"operation_group_id":%q,"content":{"counts":{"total_qty":700,"qualified_qty":690},"lines":[{"seq":1,"defects":{"test-prick":{"concave":10}}}]}}`, sampling.ID)
	var sampled ledger.Detail
	decode(t, f.request("POST", "/api/v2/submissions", samplingBody, f.sampling, "order-sampling", 201).Data, &sampled)
	if *sampled.Submission.BatchNo != "1" {
		t.Fatal("sampling split numbering was not independent", sampled.Submission)
	}
	requireReason(t, f.call("POST", "/submissions", samplingBody, 403), "inspection_kind_forbidden")

	orderPath := "/order-batches/" + first.ID
	const shrink = `{"expected_version":1,"order_batch_qty":300,"reason":"按实调低订单数量"}`
	conflict := f.call("PATCH", orderPath, shrink, 422)
	requireReason(t, conflict, "total_qty_exceeds_order_batch_qty")
	if conflict.Details["order_batch_id"] != first.ID || conflict.Details["total_qty"] != float64(500) {
		t.Fatal("resize did not report blocking order and quantity", conflict)
	}
	requireReason(t, f.call("PATCH", formPath, `{"expected_version":3,"form_total_qty":800,"reason":"预先改总数"}`, 422), "form_total_below_allocated_qty")
	checkAllocation(1000, 1000, 0, "CLOSED")
	f.call("POST", "/submissions/"+secondSplit.Submission.ID+"/cancel", `{"expected_version":1,"reason":"作废拆分"}`, 200)
	var resized ledger.ProductLot
	decode(t, f.call("PATCH", orderPath, shrink, 200).Data, &resized)
	if resized.Version != 2 || resized.Quantity != 300 || resized.OrderBatchNo != "1" {
		t.Fatal("resize changed order identity or failed to advance version", resized)
	}
	checkAllocation(1000, 800, 200, "OPEN")
	f.call("PATCH", formPath, `{"expected_version":4,"form_total_qty":800,"reason":"核对表单实际配额"}`, 200)
	checkAllocation(800, 800, 0, "CLOSED")
	requireReason(t, f.call("PATCH", orderPath, shrink, 409), "version_conflict")

	var current formReport
	decode(t, f.call("GET", reportPath+"?inspection_kind=ALL", "", 200).Data, &current)
	if len(current.Batches) != 2 || current.Form.RemainingQty != 0 || current.Batches[0].Lot.Quantity != 300 ||
		current.Batches[0].Groups[0].Progress.Cancelled != 1 || *current.Batches[0].Groups[0].Completion.TargetQty != 300 {
		t.Fatal("current form report did not include revised allocation, cancelled evidence and target", current)
	}
	totals := map[string]int64{}
	for _, entry := range current.Summary {
		if *entry.Key["operation_id"] == opA {
			totals[*entry.Key["inspection_kind"]] = entry.Counts.Total.KnownSum
		}
	}
	if totals["NORMAL"] != 370 || totals["SAMPLING"] != 700 {
		t.Fatal("form summaries mixed types or included cancelled quantity", totals)
	}
	var batchStats ledger.SummaryResult
	filter := fmt.Sprintf("form_registration_id=%s&order_batch_no=%s&order_batch_id=%s", form.ID, candidateNumbers[first.ID], first.ID)
	decode(t, f.call("GET", "/stats/summary?group_by=form_registration_id,order_batch_id,order_batch_no&"+filter, "", 200).Data, &batchStats)
	if len(batchStats.Groups) != 1 || batchStats.Groups[0].Count != 1 || batchStats.Groups[0].Counts.Total.KnownSum != 300 {
		t.Fatal("order batch filters did not isolate its effective records", batchStats)
	}

	f.call("PATCH", formPath, `{"expected_version":5,"form_total_qty":850,"reason":"追加配额"}`, 200)
	checkAllocation(850, 800, 50, "OPEN")
	f.call("PATCH", orderPath, `{"expected_version":2,"order_batch_qty":350,"reason":"追加订单数量"}`, 200)
	checkAllocation(850, 850, 0, "CLOSED")
	var group ledger.GroupDetail
	decode(t, f.call("GET", "/operation-groups/"+groupA1.ID, "", 200).Data, &group)
	if group.Group.State != "OPEN" || group.Completion == nil || *group.Completion.TargetQty != 350 {
		t.Fatal("increase did not reopen the completed original group", group)
	}
	if got := f.call("GET", fixed, "", 200).Data; !bytes.Equal(got, saved) {
		t.Fatal("later orders, corrections or cancellation changed the first snapshot")
	}
}

func TestConcurrentOrderAllocationAndReplay(t *testing.T) {
	f := newAPI(t)
	form := f.registerForm("QS-ALLOCATE-RACE", sample05, 1000)
	first := f.addOrder(form.ID, 500)
	if first.OrderBatchNo != "1" {
		t.Fatal(first)
	}
	path := "/api/v2/form-registrations/" + form.ID + "/order-batches"
	const input = `{"order_batch_qty":500}`
	keys := []string{"allocate-a", "allocate-b"}
	codes := make([]int, len(keys))
	var outcome [2][]byte
	start := make(chan struct{})
	var workers sync.WaitGroup
	for i, key := range keys {
		workers.Go(func() {
			<-start
			w := f.serve("POST", path, input, f.token, key)
			codes[i], outcome[i] = w.Code, w.Body.Bytes()
		})
	}
	close(start)
	workers.Wait()
	sorted := slices.Clone(codes)
	slices.Sort(sorted)
	if !slices.Equal(sorted, []int{201, 422}) {
		t.Fatalf("oversubscribed allocation: %v, %s, %s", codes, outcome[0], outcome[1])
	}
	winner := slices.Index(codes, 201)
	var firstResult apiResponse
	decode(t, outcome[winner], &firstResult)
	replay := f.request("POST", path, input, f.token, keys[winner], 201)
	var batch ledger.ProductLot
	decode(t, replay.Data, &batch)
	if !replay.Replay || !bytes.Equal(replay.Data, firstResult.Data) || batch.OrderBatchNo != "2" {
		t.Fatal("concurrent allocation or replay changed batch", batch, replay)
	}
	f.call("PATCH", "/form-registrations/"+form.ID, `{"expected_version":3,"form_total_qty":1500,"reason":"补充配额"}`, 200)
	if third := f.addOrder(form.ID, 500); third.OrderBatchNo != "3" {
		t.Fatal("failed allocation consumed an order batch number", third)
	}
	other := f.register("QS-OWN-SEQUENCE", sample06, 5)
	if other.OrderBatchNo != "1" {
		t.Fatal("another form did not start its own sequence", other)
	}
}
