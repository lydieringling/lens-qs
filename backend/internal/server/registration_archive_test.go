package server

import (
	"bytes"
	"fmt"
	"net/url"
	"testing"

	"github.com/myonku/lens-qs-api/internal/ledger"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
)

func TestRegistrationArchiveWithoutActiveSubmissions(t *testing.T) {
	f := newAPI(t)
	form := f.registerForm("QS-ARCHIVE", sample05, 100)
	empty := f.addOrder(form.ID, 25)
	batch := f.addOrder(form.ID, 50)
	op := f.op("A")
	group := f.group(batch.ID, op, f.token)
	sampleGroup := f.group(batch.ID, op, f.sampling)
	submission := f.save(group.ID, `{}`)
	var sample ledger.Detail
	decode(t, f.request("POST", "/api/v2/submissions", qtySubmission(sampleGroup, 1, 1), f.sampling, "sample", 201).Data, &sample)
	formPath := "/form-registrations/" + form.ID
	batchPath := "/order-batches/" + batch.ID
	const formArchive = `{"expected_version":3,"reason":"登记归档"}`
	const batchArchive = `{"expected_version":1,"reason":"登记归档"}`

	_, staff := f.newAccount("archive-staff", "")
	_, readOnly := f.newAccount("archive-reviewer", `,"is_admin":true,"is_read_only":true`)
	requireReason(t, f.request("POST", "/api/v2"+formPath+"/archive", formArchive, staff, "archive", 403), "admin_required")
	requireReason(t, f.request("POST", "/api/v2"+batchPath+"/archive", batchArchive, readOnly, "archive", 403), "read_only")
	requireReason(t, f.call("POST", batchPath+"/archive", `{"expected_version":2,"reason":"版本过期"}`, 409), "version_conflict")
	requireReason(t, f.call("POST", formPath+"/archive", `{"expected_version":3,"reason":" "}`, 422), "reason_required")
	requireReason(t, f.call("POST", formPath+"/archive", formArchive, 409), "registration_not_archivable")
	requireReason(t, f.call("POST", batchPath+"/archive", batchArchive, 409), "registration_not_archivable")

	f.call("POST", "/order-batches/"+empty.ID+"/archive", batchArchive, 200)
	f.call("POST", "/submissions/"+submission.Submission.ID+"/cancel", `{"expected_version":1,"reason":"作废"}`, 200)
	requireReason(t, f.call("POST", formPath+"/archive", formArchive, 409), "registration_not_archivable")
	f.request("POST", "/api/v2/submissions/"+sample.Submission.ID+"/cancel", `{"expected_version":1,"reason":"作废"}`, f.sampling, "cancel-sample", 200)

	reportURL := "/reports" + formPath + "?inspection_kind=ALL"
	var prior formReport
	decode(t, f.call("GET", reportURL, "", 200).Data, &prior)
	cutoffURL := fmt.Sprintf("%s&as_of=%s&through_event_id=%d", reportURL, url.QueryEscape(prior.AsOf), prior.Through)
	priorData := f.call("GET", cutoffURL, "", 200).Data
	path := "/api/v2" + formPath + "/archive"
	first := f.request("POST", path, formArchive, f.token, "archive-same", 200)
	replay := f.request("POST", path, formArchive, f.token, "archive-same", 200)
	var archived ledger.FormRegistration
	decode(t, first.Data, &archived)
	if archived.ArchivedAt == nil || archived.Version != 4 || archived.AllocatedQty != 75 || !replay.Replay || !bytes.Equal(first.Data, replay.Data) {
		t.Fatal("archive lost allocation, version, timestamp or replay", archived)
	}

	var current formReport
	decode(t, f.call("GET", reportURL, "", 200).Data, &current)
	if current.Form.ArchivedAt == nil || len(current.Batches) != 2 ||
		current.Batches[0].Lot.ArchivedAt == nil || current.Batches[1].Lot.ArchivedAt == nil ||
		current.Batches[0].Lot.Version != 2 || current.Batches[1].Lot.Version != 2 ||
		!bytes.Equal(priorData, f.call("GET", cutoffURL, "", 200).Data) {
		t.Fatal("archive did not preserve previous history and archive remaining batches", current)
	}
	var lots httpx.Page[ledger.ProductLot]
	lotsPath := "/order-batches?form_registration_id=" + form.ID
	decode(t, f.call("GET", lotsPath, "", 200).Data, &lots)
	if lots.Total != 0 {
		t.Fatal("archived orders appear in default candidates", lots)
	}
	decode(t, f.call("GET", lotsPath+"&include_archived=true", "", 200).Data, &lots)
	if lots.Total != 2 {
		t.Fatal("archived orders missing from requested list", lots)
	}
	var forms httpx.Page[ledger.FormRegistration]
	decode(t, f.call("GET", "/form-registrations", "", 200).Data, &forms)
	if forms.Total != 0 {
		t.Fatal("archived form appears in default list", forms)
	}
	decode(t, f.call("GET", "/form-registrations?include_archived=true", "", 200).Data, &forms)
	if forms.Total != 1 || forms.Items[0].ArchivedAt == nil {
		t.Fatal("archived form missing from requested list", forms)
	}
	f.call("GET", formPath, "", 200)
	f.call("GET", batchPath, "", 200)
	f.call("GET", "/submissions/"+submission.Submission.ID, "", 200)
	requireReason(t, f.call("POST", formPath+"/order-batches", `{"order_batch_qty":1}`, 409), "form_registration_archived")
	requireReason(t, f.call("PATCH", formPath, `{"expected_version":4,"reason":"更正"}`, 409), "form_registration_archived")
	requireReason(t, f.call("PATCH", batchPath, `{"expected_version":2,"order_batch_qty":40,"reason":"更正"}`, 409), "order_batch_archived")
	requireReason(t, f.call("POST", "/product-lots/"+batch.ID+"/operation-groups", fmt.Sprintf(`{"operation_id":%q}`, op), 409), "order_batch_archived")
	requireReason(t, f.call("POST", "/submissions", qtySubmission(group, 1, 1), 409), "order_batch_archived")

	var formEvents, batchEvents completionAudit
	decode(t, f.call("GET", "/audit-logs?entity=form_registration&entity_id="+form.ID, "", 200).Data, &formEvents)
	decode(t, f.call("GET", "/audit-logs?entity=order_batch&entity_id="+batch.ID, "", 200).Data, &batchEvents)
	if formEvents.Items[0].Action != "archive" || batchEvents.Items[0].Action != "archive" || formEvents.Items[0].Transaction != batchEvents.Items[0].Transaction {
		t.Fatal("cascade did not record archive events in the same transaction", formEvents, batchEvents)
	}
}

func TestRegistrationArchiveCompletedWithActiveSubmissions(t *testing.T) {
	f := newAPI(t)
	lot := f.register("QS-ARCHIVE-COMPLETE", sample05, 10)
	opA, opB := f.op("A"), f.op("B")
	first := f.group(lot.ID, opA, f.token)
	initial := f.save(first.ID, qtyContent(10, 9))
	batchPath := "/order-batches/" + lot.ID
	const batchArchive = `{"expected_version":1,"reason":"已完成"}`
	requireReason(t, f.call("POST", batchPath+"/archive", batchArchive, 409), "registration_not_archivable")
	last := f.group(lot.ID, opB, f.token)
	f.save(last.ID, qtyContent(8, 8))
	f.call("POST", "/operation-groups/"+last.ID+"/close",
		fmt.Sprintf(`{"expected_version":%d,"reason":"确认少收"}`, f.readGroup(last).Group.Version), 200)
	if !f.readGroup(last).Completion.CanReopen {
		t.Fatal("manually closed group should be reopenable before archive")
	}
	f.call("POST", batchPath+"/archive", batchArchive, 200)
	f.call("POST", "/form-registrations/"+lot.RegistrationID+"/archive", `{"expected_version":2,"reason":"已完成"}`, 200)
	path := "/submissions/" + initial.Submission.ID
	requireReason(t, f.call("PATCH", path, `{"expected_version":1,"patch":{"remark":"更正"}}`, 409), "order_batch_archived")
	requireReason(t, f.call("POST", path+"/cancel", `{"expected_version":1,"reason":"作废"}`, 409), "order_batch_archived")
	if f.readGroup(last).Completion.CanReopen {
		t.Fatal("archived group still advertises reopening")
	}
	var saved ledger.Detail
	decode(t, f.call("GET", path, "", 200).Data, &saved)
	if saved.Submission.State != "ACTIVE" || saved.Submission.Version != 1 {
		t.Fatal("archive or a rejected write changed the active submission", saved)
	}
	f.call("POST", "/form-registrations/"+lot.RegistrationID+"/unarchive", `{"expected_version":3,"reason":"恢复表单"}`, 200)
	f.call("POST", batchPath+"/unarchive", `{"expected_version":2,"reason":"恢复批次"}`, 200)
	var restored ledger.Detail
	decode(t, f.call("GET", path, "", 200).Data, &restored)
	if restored.Submission.CurrentRevisionID != saved.Submission.CurrentRevisionID || restored.Submission.State != "ACTIVE" ||
		restored.Submission.Version != saved.Submission.Version || !f.readGroup(last).Completion.CanReopen {
		t.Fatal("restoring a batch changed the submission or its group's completion state", restored)
	}
}

func TestRegistrationUnarchiveOnlyRestoresBatchesInItsArchiveTransaction(t *testing.T) {
	f := newAPI(t)
	form := f.registerForm("QS-UNARCHIVE", sample05, 100)
	independent := f.addOrder(form.ID, 40)
	cascaded := f.addOrder(form.ID, 60)
	formPath := "/form-registrations/" + form.ID
	independentPath := "/order-batches/" + independent.ID
	cascadedPath := "/order-batches/" + cascaded.ID
	archiveBody := `{"expected_version":1,"reason":"批次单独归档"}`
	unarchiveBody := `{"expected_version":4,"reason":"恢复生产登记"}`

	// Distinct archive transactions can share a timestamp, including after a second cycle.
	if _, err := f.db.Exec(`UPDATE write_gate SET last_event_time='2099-01-01T00:00:00Z' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	var archivedLot ledger.ProductLot
	decode(t, f.call("POST", independentPath+"/archive", archiveBody, 200).Data, &archivedLot)
	var archived ledger.FormRegistration
	decode(t, f.call("POST", formPath+"/archive", `{"expected_version":3,"reason":"整张表单归档"}`, 200).Data, &archived)
	if archivedLot.ArchivedAt == nil || archived.ArchivedAt == nil || *archivedLot.ArchivedAt != *archived.ArchivedAt {
		t.Fatal("expected archives with the same timestamp", archived, archivedLot)
	}
	for _, path := range []string{independentPath, cascadedPath} {
		requireReason(t, f.call("POST", path+"/unarchive", `{"expected_version":2,"reason":"恢复批次"}`, 409), "form_registration_archived")
	}
	requireReason(t, f.call("POST", formPath+"/unarchive", `{"expected_version":3,"reason":"恢复表单"}`, 409), "version_conflict")

	reportPath := "/reports" + formPath
	var snapshot formReport
	decode(t, f.call("GET", reportPath, "", 200).Data, &snapshot)
	fixedPath := fmt.Sprintf("%s?as_of=%s&through_event_id=%d", reportPath, url.QueryEscape(snapshot.AsOf), snapshot.Through)
	fixed := f.call("GET", fixedPath, "", 200).Data
	path := "/api/v2" + formPath + "/unarchive"
	first := f.request("POST", path, unarchiveBody, f.token, "restore-form", 200)
	replay := f.request("POST", path, unarchiveBody, f.token, "restore-form", 200)
	var restored ledger.FormRegistration
	decode(t, first.Data, &restored)
	if restored.ArchivedAt != nil || restored.Version != 5 || restored.AllocatedQty != 100 || restored.RemainingQty != 0 ||
		!replay.Replay || !bytes.Equal(first.Data, replay.Data) {
		t.Fatal("restore changed allocation or did not replay", restored, replay)
	}

	checkCandidate := func(want ledger.ProductLot, version int64) {
		t.Helper()
		var lots httpx.Page[ledger.ProductLot]
		decode(t, f.call("GET", "/order-batches?form_registration_id="+form.ID, "", 200).Data, &lots)
		if lots.Total != 1 || len(lots.Items) != 1 || lots.Items[0].ID != want.ID || lots.Items[0].Quantity != want.Quantity ||
			lots.Items[0].Version != version || lots.Items[0].ArchivedAt != nil {
			t.Fatal("restored the wrong candidates", lots)
		}
	}
	checkCandidate(cascaded, 3)
	var current formReport
	decode(t, f.call("GET", reportPath, "", 200).Data, &current)
	if current.Form.ArchivedAt != nil || len(current.Batches) != 2 || current.Batches[0].Lot.ArchivedAt == nil ||
		current.Batches[1].Lot.ArchivedAt != nil || !bytes.Equal(fixed, f.call("GET", fixedPath, "", 200).Data) {
		t.Fatal("restore was missing from the current report or changed the fixed history", current)
	}
	var formAudit, batchAudit completionAudit
	decode(t, f.call("GET", "/audit-logs?entity=form_registration&entity_id="+form.ID, "", 200).Data, &formAudit)
	decode(t, f.call("GET", "/audit-logs?entity=order_batch&entity_id="+cascaded.ID, "", 200).Data, &batchAudit)
	if len(formAudit.Items) < 2 || len(batchAudit.Items) < 2 || formAudit.Items[0].Action != "unarchive" || batchAudit.Items[0].Action != "unarchive" ||
		formAudit.Items[0].Transaction != batchAudit.Items[0].Transaction || batchAudit.Items[0].Reason == nil || *batchAudit.Items[0].Reason != "恢复生产登记" {
		t.Fatal("missing restore audit in the same transaction", formAudit, batchAudit)
	}

	// On a later cycle the other batch is the one archived with the form.
	f.call("POST", cascadedPath+"/archive", `{"expected_version":3,"reason":"单独归档"}`, 200)
	f.call("POST", independentPath+"/unarchive", `{"expected_version":2,"reason":"单独恢复"}`, 200)
	f.call("POST", formPath+"/archive", `{"expected_version":5,"reason":"再次归档表单"}`, 200)
	f.call("POST", formPath+"/unarchive", `{"expected_version":6,"reason":"再次恢复表单"}`, 200)
	checkCandidate(independent, 5)
	f.call("PATCH", independentPath, `{"expected_version":5,"order_batch_qty":0,"reason":"释放配额"}`, 200)

	// Losing the latest archive event must not fall back to an older same-second archive.
	f.call("POST", formPath+"/archive", `{"expected_version":8,"reason":"测试缺失归档记录"}`, 200)
	if _, err := f.db.Exec(f.db.Rebind(`DELETE FROM business_events WHERE event_id=(
		SELECT MAX(event_id) FROM business_events WHERE entity='form_registration' AND entity_id=?
	)`), form.ID); err != nil {
		t.Fatal(err)
	}
	requireReason(t, f.call("POST", formPath+"/unarchive", `{"expected_version":9,"reason":"恢复表单"}`, 409), "form_registration_archive_history_missing")
	decode(t, f.call("GET", formPath, "", 200).Data, &archived)
	if archived.ArchivedAt == nil || archived.Version != 9 {
		t.Fatal("a failed restore changed the form", archived)
	}
}

func TestOrderBatchUnarchiveRequiresAdminAndCurrentVersion(t *testing.T) {
	f := newAPI(t)
	lot := f.register("QS-UNARCHIVE-BATCH", sample05, 50)
	batchPath := "/order-batches/" + lot.ID
	unarchivePath := batchPath + "/unarchive"
	const body = `{"expected_version":2,"reason":"撤销误归档"}`
	requireReason(t, f.call("POST", unarchivePath, body, 409), "order_batch_not_archived")
	requireReason(t, f.call("POST", "/form-registrations/"+lot.RegistrationID+"/unarchive", body, 409), "form_registration_not_archived")
	f.call("POST", batchPath+"/archive", `{"expected_version":1,"reason":"测试归档"}`, 200)
	_, staff := f.newAccount("unarchive-staff", "")
	_, readOnly := f.newAccount("unarchive-reviewer", `,"is_admin":true,"is_read_only":true`)
	requireReason(t, f.request("POST", "/api/v2"+unarchivePath, body, staff, "restore-denied", 403), "admin_required")
	requireReason(t, f.request("POST", "/api/v2"+unarchivePath, body, readOnly, "restore-denied", 403), "read_only")
	requireReason(t, f.call("POST", unarchivePath, `{"expected_version":1,"reason":"版本过期"}`, 409), "version_conflict")
	requireReason(t, f.call("POST", unarchivePath, `{"expected_version":2,"reason":" "}`, 422), "reason_required")
	var restored ledger.ProductLot
	decode(t, f.call("POST", unarchivePath, body, 200).Data, &restored)
	if restored.ArchivedAt != nil || restored.Version != 3 || restored.ID != lot.ID || restored.Quantity != lot.Quantity || restored.OrderBatchNo != lot.OrderBatchNo {
		t.Fatal("unexpected restored batch", restored)
	}
	requireReason(t, f.call("POST", unarchivePath, body, 409), "order_batch_not_archived")
}
