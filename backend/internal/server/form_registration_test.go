package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/myonku/lens-qs-api/data"
	"github.com/myonku/lens-qs-api/internal/dictionary"
	"github.com/myonku/lens-qs-api/internal/ledger"
	"github.com/myonku/lens-qs-api/internal/pkg/id"
	"github.com/myonku/lens-qs-api/internal/store"
	"github.com/myonku/lens-qs-api/internal/users"
	"github.com/xuri/excelize/v2"
)

const sample05 = "sample-type-05"
const sample06 = "sample-type-06"
const drawing05 = "S1 - MD - R - VID2 - MONOC & BINOC"
const drawing06 = "S1 - MD - L - VID2 - MONOC & BINOC"

func (f *apiFixture) legacySubmission(owner, batch, content string) ledger.Detail {
	f.t.Helper()
	w, err := store.BeginWrite(context.Background(), f.db, owner, true, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	defer w.Close()
	s := ledger.Submission{ID: id.New(), CurrentRevisionID: id.New(), Scope: "WHOLE", BatchNoSource: "LEGACY", Kind: w.Actor.Kind, State: "ACTIVE", Version: 1,
		CreatedBy: owner, CreatedAt: w.Time, LastSavedBy: owner, LastSavedAt: w.Time}
	if batch != "" {
		s.BatchNo, s.Scope = &batch, "SPLIT"
	}
	c, err := ledger.Merge(ledger.EmptyContent(), []byte(content), s.Kind)
	if err != nil {
		f.t.Fatal(err)
	}
	d, issues, err := ledger.Derive(c, false, time.Now())
	if err != nil || len(c.Lines) != 0 || len(c.Changes) != 0 {
		f.t.Fatalf("legacy fixture requires header-only content: %v", err)
	}
	raw, _ := json.Marshal(c)
	missing, _ := json.Marshal(d.Missing)
	if _, err = w.NamedExecContext(w.Context, `INSERT INTO inspection_submissions(id,batch_no,scope,inspection_kind,state,version,current_revision_id,created_by,created_at,last_saved_by,last_saved_at)
		VALUES(:id,:batch_no,:scope,:inspection_kind,:state,:version,:current_revision_id,:created_by,:created_at,:last_saved_by,:last_saved_at)`, s); err != nil {
		f.t.Fatal(err)
	}
	if _, err = w.ExecContext(w.Context, w.Rebind(`INSERT INTO submission_revisions(id,submission_id,revision_no,template_version,content_schema_version,content_json,saved_by,saved_actor_name,saved_at,
		total_qty,qualified_qty,defect_qty,sample_raw,sample_project,is_complete,missing_fields) VALUES(?,?,1,'general-1','2',?,?,?,?,?,?,?,?,?,?,?)`),
		s.CurrentRevisionID, s.ID, string(raw), owner, w.Actor.Name, w.Time, c.Counts.Total, c.Counts.Qualified, c.Counts.Defect, c.SampleRaw, c.SampleProject, store.BoolInt(d.Complete), string(missing)); err != nil {
		f.t.Fatal(err)
	}
	if err = w.Event("content_saved", "submission", s.ID, nil, s, nil); err != nil {
		f.t.Fatal(err)
	}
	if err = w.Commit(); err != nil {
		f.t.Fatal(err)
	}
	return ledger.Detail{Submission: s, Derived: d, Issues: issues, Revision: ledger.Revision{ID: s.CurrentRevisionID, No: 1, Content: c}}
}

func (f *apiFixture) register(form, sample string, qty int64) ledger.ProductLot {
	f.t.Helper()
	return f.addOrder(f.registerForm(form, sample, qty).ID, qty)
}

func (f *apiFixture) registerForm(form, sample string, qty int64) ledger.FormRegistration {
	f.t.Helper()
	var registration ledger.FormRegistration
	decode(f.t, f.call("POST", "/form-registrations", fmt.Sprintf(`{"shared_form_no":%q,"sample_type_id":%q,"form_total_qty":%d}`, form, sample, qty), 201).Data, &registration)
	return registration
}

func (f *apiFixture) addOrder(formID string, qty int64) ledger.ProductLot {
	f.t.Helper()
	var lot ledger.ProductLot
	decode(f.t, f.call("POST", "/form-registrations/"+formID+"/order-batches", fmt.Sprintf(`{"order_batch_qty":%d}`, qty), 201).Data, &lot)
	return lot
}

func (f *apiFixture) newAccount(name, options string) (users.User, string) {
	f.t.Helper()
	var user users.User
	decode(f.t, f.call("POST", "/users", fmt.Sprintf(`{"username":%q,"password":"test-account-password"%s}`, name, options), 201).Data, &user)
	var login struct {
		Token string `json:"token"`
	}
	decode(f.t, f.call("POST", "/auth/login", fmt.Sprintf(`{"username":%q,"password":"test-account-password"}`, name), 200).Data, &login)
	return user, login.Token
}

func requireReason(t *testing.T, response apiResponse, want string) {
	t.Helper()
	if response.Details["reason"] != want {
		t.Fatalf("wanted %s, got %+v", want, response)
	}
}

func TestFormRegistrationAdmissionAndPermissions(t *testing.T) {
	f := newAPI(t)
	opA, opB := f.op("A"), f.op("B")
	staff, staffToken := f.newAccount("floor-staff", fmt.Sprintf(`,"operation_ids":[%q]`, opA))
	_, readOnly := f.newAccount("read-only-admin", `,"is_admin":true,"is_read_only":true`)
	var catalog struct{ Items []data.SampleType }
	decode(t, f.request("GET", "/api/v2/dict/sample-types", "", readOnly, "", 200).Data, &catalog)
	if len(catalog.Items) != 29 || catalog.Items[0].ID != sample05 || catalog.Items[0].DrawingNo != drawing05 || catalog.Items[1].ID != sample06 || catalog.Items[1].DrawingNo != drawing06 {
		t.Fatal("full sample types are missing or collapsed", catalog.Items)
	}
	newType := catalog.Items[18]
	if newType.ID != "sample-type-23" || newType.DrawingNo != "S2 - MD - L-SINGLET NON-RX" || newType.Side == nil || *newType.Side != "L" || newType.Model == nil || *newType.Model != "SINGLET" {
		t.Fatal("new drawing was not preserved and classified", newType)
	}

	lot := f.register("\tQS-001 ", sample05, 100)
	other := f.register("QS  002 / C", sample06, 100)
	if lot.SharedFormNo != "QS-001" || other.SharedFormNo != "QS  002 / C" || lot.SampleIdentity != drawing05 || lot.SampleRaw != nil || lot.SampleProject != nil || lot.SampleSide == nil || *lot.SampleSide != "R" {
		t.Fatal("registration did not preserve or derive the expected fields", lot, other)
	}
	duplicate := f.call("POST", "/form-registrations", `{"shared_form_no":"  QS-001  ","sample_type_id":"sample-type-06","form_total_qty":100}`, 409)
	requireReason(t, duplicate, "form_registration_exists")
	if duplicate.Details["form_registration_id"] != lot.RegistrationID {
		t.Fatal("duplicate did not identify existing registration", duplicate)
	}
	requireReason(t, f.call("PATCH", "/form-registrations/"+lot.RegistrationID, `{"expected_version":2,"shared_form_no":"QS  002 / C","reason":"duplicate"}`, 409), "form_registration_exists")

	public := "/api/v2/form-registrations?shared_form_no=QS-001&page=1&page_size=1"
	want := f.request("GET", public, "", f.token, "", 200).Data
	var page struct {
		Items []ledger.FormRegistration `json:"items"`
		Total int                       `json:"total"`
	}
	decode(t, want, &page)
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != lot.RegistrationID || page.Items[0].AllocationStatus != "CLOSED" || page.Items[0].TotalQty != 100 || page.Items[0].AllocatedQty != 100 {
		t.Fatal("public selection or pagination mismatch", page)
	}
	for _, token := range []string{f.sampling, staffToken, readOnly} {
		if got := f.request("GET", public, "", token, "", 200).Data; !bytes.Equal(got, want) {
			t.Fatal("account type or role changed the selection")
		}
	}
	f.request("GET", public, "", "", "", 401)

	for _, account := range []struct{ token, reason string }{{staffToken, "admin_required"}, {readOnly, "read_only"}} {
		create := `{"shared_form_no":"blocked","sample_type_id":"sample-type-05","form_total_qty":100}`
		requireReason(t, f.request("POST", "/api/v2/form-registrations", create, account.token, "register-denied", 403), account.reason)
		requireReason(t, f.request("POST", "/api/v2/form-registrations/"+lot.RegistrationID+"/order-batches", `{"order_batch_qty":1}`, account.token, "order-create-denied", 403), account.reason)
		requireReason(t, f.request("PATCH", "/api/v2/form-registrations/"+lot.RegistrationID, `{"expected_version":2,"reason":"none","sample_raw":"blocked"}`, account.token, "update-denied", 403), account.reason)
		requireReason(t, f.request("PATCH", "/api/v2/order-batches/"+lot.ID, `{"expected_version":1,"reason":"none","order_batch_qty":1}`, account.token, "order-edit-denied", 403), account.reason)
	}
	f.call("POST", "/product-lots", `{"shared_form_no":"without-type"}`, 404)
	f.call("POST", "/form-registrations", `{"shared_form_no":"without-type","sample_identity":"VID2"}`, 422)
	for _, value := range []string{"null", "-1", "0.5", "9007199254740992", `"100"`} {
		f.call("POST", "/form-registrations", `{"shared_form_no":"invalid-qty","sample_type_id":"sample-type-05","form_total_qty":`+value+`}`, 422)
	}
	f.call("POST", "/dict/drawings/import", `{"items":[{"drawing_no":"outside-of-reference-csv","model_code":"VID2"}]}`, 200)
	var imported struct{ Items []dictionary.Drawing }
	decode(t, f.call("GET", "/dict/drawings?keyword=outside-of-reference-csv", "", 200).Data, &imported)
	if len(imported.Items) != 1 {
		t.Fatal("general drawing not imported", imported)
	}
	for _, sample := range []string{"VID2", drawing05, imported.Items[0].ID} {
		requireReason(t, f.call("POST", "/form-registrations", fmt.Sprintf(`{"shared_form_no":"bad-type","sample_type_id":%q,"form_total_qty":100}`, sample), 422), "invalid_sample_type")
	}

	f.call("POST", "/product-lots/"+lot.RegistrationID+"/operation-groups", fmt.Sprintf(`{"operation_id":%q}`, opA), 404)
	requireReason(t, f.call("POST", "/submissions", `{"content":{}}`, 422), "form_registration_required")
	requireReason(t, f.call("POST", "/submissions/batch", `{"items":[{"content":{}}]}`, 422), "form_registration_required")
	groupPath := "/product-lots/" + lot.ID + "/operation-groups"
	requireReason(t, f.call("POST", groupPath, fmt.Sprintf(`{"operation_id":%q,"sample_type_id":"sample-type-06"}`, opA), 422), "form_registration_mismatch")
	normal := f.group(lot.ID, opA, staffToken)
	sampling := f.group(lot.ID, opA, f.sampling)
	otherOperation := f.group(lot.ID, opB, f.token)
	for _, group := range []ledger.Group{normal, sampling, otherOperation} {
		if group.LotID != lot.ID {
			t.Fatal("groups did not share registration", group)
		}
	}
	for _, body := range []string{
		fmt.Sprintf(`{"operation_group_id":%q,"sample_type_id":"sample-type-06","content":{}}`, normal.ID),
		fmt.Sprintf(`{"operation_group_id":%q,"content":{"shared_form_no":"qs-001"}}`, normal.ID),
		fmt.Sprintf(`{"operation_group_id":%q,"content":{"sample_side":"L"}}`, normal.ID),
	} {
		requireReason(t, f.call("POST", "/submissions", body, 422), "form_registration_mismatch")
	}
	requireReason(t, f.call("POST", "/submissions/batch", fmt.Sprintf(`{"items":[{"operation_group_id":%q,"content":{"sample_type_id":"sample-type-06"}}]}`, normal.ID), 422), "form_registration_mismatch")
	var sampled ledger.Detail
	decode(t, f.request("POST", "/api/v2/submissions", fmt.Sprintf(`{"operation_group_id":%q,"content":{"sample_identity":%q}}`, sampling.ID, drawing05), f.sampling, "sampled", 201).Data, &sampled)
	if sampled.Lot == nil || sampled.Lot.ID != lot.ID || *sampled.Revision.Content.SampleTypeID != sample05 {
		t.Fatal("sampling did not inherit canonical type", sampled)
	}

	legacy := f.legacySubmission(staff.ID, "legacy", `{"sample_raw":"old paper entry","counts":{"total_qty":10}}`)
	path := "/api/v2/submissions/" + legacy.Submission.ID
	f.request("GET", path+"/revisions/"+legacy.Revision.ID, "", staffToken, "", 200)
	requireReason(t, f.request("PATCH", path, `{"expected_version":1,"patch":{"remark":"unassigned edit"}}`, staffToken, "no-group", 422), "form_registration_required")
	requireReason(t, f.request("PATCH", path, fmt.Sprintf(`{"expected_version":1,"operation_group_id":%q}`, otherOperation.ID), staffToken, "other-op", 403), "operation_forbidden")
	requireReason(t, f.request("PATCH", path, fmt.Sprintf(`{"expected_version":1,"operation_group_id":%q,"patch":{"sample_raw":"wrong"}}`, normal.ID), staffToken, "wrong-sample", 422), "form_registration_mismatch")
	var bound ledger.Detail
	decode(t, f.request("PATCH", path, fmt.Sprintf(`{"expected_version":1,"operation_group_id":%q,"patch":{"paper_inspector":"人工核对"}}`, normal.ID), staffToken, "bind", 200).Data, &bound)
	if bound.Lot == nil || bound.Lot.ID != lot.ID || bound.Revision.No != 2 || *bound.Revision.Content.SampleTypeID != sample05 || bound.Revision.Content.SampleRaw != nil {
		t.Fatal("legacy bind failed to preserve version and apply registration", bound)
	}
	requireReason(t, f.request("PATCH", path, `{"expected_version":2,"patch":{"sample_type_id":"sample-type-06"}}`, staffToken, "wrong-patch", 422), "form_registration_mismatch")
	toCancel := f.legacySubmission(staff.ID, "cancel-legacy", `{}`)
	f.request("POST", "/api/v2/submissions/"+toCancel.Submission.ID+"/cancel", `{"expected_version":1,"reason":"旧单取消"}`, staffToken, "cancel-legacy", 200)
}

func TestNewVID2DrawingInRegistrationAndPassRateTargets(t *testing.T) {
	f := newAPI(t)
	const sampleID = "sample-type-27"
	const drawing = "S1 - MD - R - VID2"
	batch := f.register("VID2-TEST", sampleID, 10)
	if batch.SampleIdentity != drawing || batch.SampleSide == nil || *batch.SampleSide != "R" ||
		batch.SampleModel == nil || *batch.SampleModel != "VID2" {
		t.Fatal("order batch did not inherit the new VID2 drawing", batch)
	}
	var target ledger.PassRateTarget
	decode(t, f.call("POST", "/pass-rate-targets", fmt.Sprintf(`{"inspection_kind":"NORMAL","operation_id":%q,"sample_type_ids":[%q,%q],"target_percent":98}`, f.op("A"), sample05, sampleID), 201).Data, &target)
	if len(target.SampleTypes) != 2 || target.SampleTypes[0].ID != sample05 || target.SampleTypes[1].ID != sampleID || target.SampleTypes[1].DrawingNo != drawing {
		t.Fatal("target did not keep the new drawing separate from the existing qualified drawing", target)
	}
	var parsed struct{ Candidates []dictionary.Drawing }
	decode(t, f.call("POST", "/sample/parse", `{"sample_raw":"S1 - MD - R - VID2"}`, 200).Data, &parsed)
	for _, candidate := range parsed.Candidates {
		if candidate.DrawingNo == drawing {
			return
		}
	}
	t.Fatal("sample parser did not return the new auxiliary reference drawing", parsed.Candidates)
}

func TestFormRegistrationCorrectionAcrossCurrentAndHistoricalViews(t *testing.T) {
	f := newAPI(t)
	var registration ledger.FormRegistration
	decode(t, f.call("POST", "/form-registrations", `{"shared_form_no":"QS-001","sample_type_id":"sample-type-05","form_total_qty":100,"sample_raw":"  原文  ","sample_project":"M2"}`, 201).Data, &registration)
	lot := f.addOrder(registration.ID, 100)
	op := f.op("A")
	normal := f.group(lot.ID, op, f.token)
	sampling := f.group(lot.ID, op, f.sampling)
	cancelled := f.save(normal.ID, `{"paper_inspected_date":"2026-11-05"}`)
	tested := f.save(normal.ID, record)
	var sampled ledger.Detail
	decode(t, f.request("POST", "/api/v2/submissions", fmt.Sprintf(`{"operation_group_id":%q,"content":{"paper_inspected_date":"2026-11-05","counts":{"total_qty":20,"qualified_qty":18},"lines":[{"seq":1,"defects":{"test-prick":{"concave":2}}}]}}`, sampling.ID), f.sampling, "sampled", 201).Data, &sampled)
	f.call("POST", "/submissions/"+cancelled.Submission.ID+"/cancel", `{"expected_version":1,"reason":"作废"}`, 200)

	reportPath := "/reports/product-lots/" + lot.ID + "?inspection_kind=ALL"
	before := f.call("GET", reportPath, "", 200).Data
	var boundary struct {
		At      string `json:"as_of"`
		Through int64  `json:"through_event_id"`
	}
	decode(t, before, &boundary)
	priorPath := fmt.Sprintf("%s&as_of=%s&through_event_id=%d", reportPath, url.QueryEscape(boundary.At), boundary.Through)
	workload := "/stats/workload?metric=save_actions&inspection_kind=ALL&from=2000-01-01T00:00:00Z&to=2090-01-01T00:00:00Z"
	var beforeWork struct{ Items []json.RawMessage }
	decode(t, f.call("GET", workload, "", 200).Data, &beforeWork)

	const form = "QS-002 / confirmed"
	path := "/api/v2/form-registrations/" + lot.RegistrationID
	body := fmt.Sprintf(`{"expected_version":2,"shared_form_no":%q,"sample_type_id":%q,"sample_raw":null,"sample_project":"M1","reason":"核对登记"}`, form, sample06)
	updated := f.request("PATCH", path, body, f.sampling, "correct-registration", 200)
	replay := f.request("PATCH", path, body, f.sampling, "correct-registration", 200)
	var current ledger.FormRegistration
	decode(t, updated.Data, &current)
	if current.ID != lot.RegistrationID || current.Version != 3 || current.AllocationStatus != "CLOSED" || current.SharedFormNo != form || current.SampleIdentity != drawing06 || current.SampleRaw != nil || !replay.Replay || !bytes.Equal(updated.Data, replay.Data) {
		t.Fatal("correction changed identity, version, allocation or replay", updated, replay)
	}
	requireReason(t, f.request("PATCH", path, body, f.sampling, "stale-update", 409), "version_conflict")
	assertCurrent := func(d ledger.Detail) {
		t.Helper()
		c := d.Revision.Content
		if d.Lot == nil || d.Lot.ID != lot.ID || d.Lot.Version != 1 || c.SharedFormNo == nil || *c.SharedFormNo != form || c.SampleTypeID == nil || *c.SampleTypeID != sample06 || c.SampleIdentity == nil || *c.SampleIdentity != drawing06 || c.SampleSide == nil || *c.SampleSide != "L" || c.SampleRaw != nil || c.SampleProject == nil || *c.SampleProject != "M1" || d.Derived.Complete {
			t.Fatalf("registration correction missing from current detail %+v", d)
		}
	}
	for _, source := range []ledger.Detail{tested, cancelled, sampled} {
		var d ledger.Detail
		decode(t, f.call("GET", "/submissions/"+source.Submission.ID, "", 200).Data, &d)
		assertCurrent(d)
		wantState := "ACTIVE"
		if source.Submission.ID == cancelled.Submission.ID {
			wantState = "CANCELLED"
		}
		if d.Submission.State != wantState || d.Revision.ID != source.Revision.ID {
			t.Fatal("registration update changed the submission or revision", d)
		}
	}
	type listed struct {
		Items []ledger.Detail `json:"items"`
		Total int             `json:"total"`
	}
	var list listed
	filter := "shared_form_no=" + url.QueryEscape(form) + "&sample_type_id=" + sample06 + "&sample_model=VID2&sample_side=L&sample_project=M1"
	decode(t, f.call("GET", "/submissions?"+filter+"&incomplete=true", "", 200).Data, &list)
	if list.Total != 3 {
		t.Fatal("corrected records not found in list", list.Total)
	}
	for _, d := range list.Items {
		assertCurrent(d)
	}
	decode(t, f.call("GET", "/submissions?product_lot_id="+lot.ID+"&sample_type_id="+sample05, "", 200).Data, &list)
	if list.Total != 0 {
		t.Fatal("former sample type still matched current record", list)
	}
	var progress ledger.GroupDetail
	decode(t, f.call("GET", "/operation-groups/"+normal.ID, "", 200).Data, &progress)
	if progress.Progress.Incomplete != 1 || progress.Progress.Cancelled != 1 || progress.Group.State != "CLOSED" {
		t.Fatal("group progress did not use corrected raw sample value", progress)
	}
	var groups struct{ Items []ledger.GroupDetail }
	decode(t, f.call("GET", "/product-lots/"+lot.ID+"/operation-groups?inspection_kind=NORMAL", "", 200).Data, &groups)
	if len(groups.Items) != 1 || !reflect.DeepEqual(groups.Items[0], progress) {
		t.Fatal("group listing and detail disagree on progress", groups, progress)
	}
	var summary ledger.SummaryResult
	decode(t, f.call("GET", "/stats/summary?inspection_kind=ALL&group_by=shared_form_no,sample_type_id,sample_identity,sample_project&"+filter, "", 200).Data, &summary)
	if len(summary.Groups) != 2 || len(summary.Included) != 2 {
		t.Fatal("stats did not partition inspection kinds or exclude cancelled", summary)
	}
	for _, group := range summary.Groups {
		if group.Count != 1 || *group.Key["shared_form_no"] != form || *group.Key["sample_type_id"] != sample06 || *group.Key["sample_identity"] != drawing06 || *group.Key["sample_project"] != "M1" {
			t.Fatal("stale registration in statistical grouping", group)
		}
	}
	var report struct {
		Lot    ledger.ProductLot `json:"product_lot"`
		Groups []ledger.ReportGroup
	}
	decode(t, f.call("GET", reportPath, "", 200).Data, &report)
	if report.Lot.SharedFormNo != form || len(report.Groups) != 2 {
		t.Fatal("current report did not include corrected registration", report)
	}
	for _, group := range report.Groups {
		for _, d := range group.Submissions {
			assertCurrent(d)
		}
	}
	var rangeReport struct {
		Items      []ledger.Detail `json:"items"`
		Incomplete int             `json:"incomplete_count"`
	}
	decode(t, f.call("GET", "/reports/operations/"+op+"?inspection_kind=ALL&from=2026-11-05&to=2026-11-05", "", 200).Data, &rangeReport)
	if len(rangeReport.Items) != 3 || rangeReport.Incomplete != 2 {
		t.Fatal("range report totals or incomplete count mismatch", rangeReport)
	}
	for _, d := range rangeReport.Items {
		assertCurrent(d)
	}
	exported := f.serve("GET", "/api/v2/submissions/export?all=true&"+filter, "", f.token, "")
	if exported.Code != 200 {
		t.Fatal("corrected export failed", exported.Code, exported.Body)
	}
	book, err := excelize.OpenReader(exported.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	if sheets := book.GetSheetList(); !slices.Equal(sheets, []string{normal.OperationLabel}) {
		t.Fatalf("both inspection types should share one operation sheet: %v", sheets)
	}
	rows, err := book.GetRows(normal.OperationLabel)
	if err != nil || len(rows) != 8 || rows[1][0] != form || rows[3][0] != lot.OrderBatchNo {
		t.Fatalf("unexpected corrected export: %v (%v)", rows, err)
	}
	if rows[1][1] != drawing06 || rows[3][1] != drawing06 {
		t.Fatal("corrected drawing missing from summaries")
	}
	kindCol := slices.Index(rows[4], "检验类型")
	if kindCol < 0 {
		t.Fatal("inspection type missing from detail header")
	}
	kinds := make(map[string]int)
	for _, row := range rows[5:] {
		if row[1] != drawing06 {
			t.Fatalf("corrected drawing missing from detail: %v", row)
		}
		kinds[row[kindCol]]++
	}
	if kinds["正常检验"] != 2 || kinds["抽检"] != 1 {
		t.Fatalf("unexpected detail inspection types: %v", kinds)
	}
	var afterWork struct{ Items []json.RawMessage }
	decode(t, f.call("GET", workload, "", 200).Data, &afterWork)
	if !slices.EqualFunc(beforeWork.Items, afterWork.Items, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) }) {
		t.Fatal("registration correction counted as a submission save")
	}
	var audit struct {
		Items []struct {
			Action, Reason string
			Actor          string `json:"actor_id"`
			Time           string `json:"created_at"`
			Before, After  ledger.FormRegistration
		}
	}
	decode(t, f.call("GET", "/audit-logs?entity=form_registration&entity_id="+lot.RegistrationID, "", 200).Data, &audit)
	if len(audit.Items) != 3 || audit.Items[0].Action != "update" || audit.Items[0].Actor == "" || audit.Items[0].Actor == f.uid || audit.Items[0].Time == "" || audit.Items[0].Reason != "核对登记" || audit.Items[0].Before.Version != 2 || audit.Items[0].Before.SharedFormNo != lot.SharedFormNo || audit.Items[0].After.Version != 3 || audit.Items[0].After.SharedFormNo != form || audit.Items[1].Action != "allocation_changed" {
		t.Fatal("registration audit was not recorded independently", audit)
	}
	f.call("PATCH", "/submissions/"+tested.Submission.ID, `{"expected_version":1,"patch":{"counts":{"qualified_qty":92},"lines":[{"seq":1,"defects":{"test-prick":{"concave":8}}}],"remark":"后续更正"}}`, 200)
	if after := f.call("GET", priorPath, "", 200).Data; !bytes.Equal(after, before) {
		t.Fatal("later registration and content updates changed a historical snapshot")
	}
	var original struct{ Revision ledger.Revision }
	decode(t, f.call("GET", "/submissions/"+tested.Submission.ID+"/revisions/"+tested.Revision.ID, "", 200).Data, &original)
	if *original.Revision.Content.SampleTypeID != sample05 || *original.Revision.Content.SharedFormNo != lot.SharedFormNo || *original.Revision.Content.SampleRaw != *lot.SampleRaw || *original.Revision.Content.Counts.Qualified != 96 {
		t.Fatal("stored revision no longer has its saved registration and counts", original)
	}
}

func TestOrderBatchQuantityLimitsAndAtomicRollback(t *testing.T) {
	f := newAPI(t)
	lot := f.addOrder(f.registerForm("QS-QTY", sample05, 100).ID, 90)
	a, b := f.op("A"), f.op("B")
	normal := f.group(lot.ID, a, f.token)
	next := f.group(lot.ID, b, f.token)
	sampling := f.group(lot.ID, a, f.sampling)
	orderPath := "/order-batches/" + lot.ID
	f.call("PATCH", orderPath, `{"expected_version":1,"reason":"更新空组的订单批量","order_batch_qty":100}`, 200)
	item := func(group string, total, qualified int) string {
		return fmt.Sprintf(`{"operation_group_id":%q,"content":%s}`, group, qtyContent(total, qualified))
	}
	batch := func(first, second string) string { return `{"items":[` + first + `,` + second + `]}` }
	counts := func() []int {
		t.Helper()
		out := []int{}
		for _, table := range []string{"inspection_submissions", "submission_slots", "submission_revisions", "business_events", "event_transactions", "v2_idempotency_requests"} {
			var n int
			if err := f.db.Get(&n, `SELECT COUNT(*) FROM `+table); err != nil {
				t.Fatal(err)
			}
			out = append(out, n)
		}
		return out
	}
	before := counts()
	const batchPath = "/api/v2/submissions/batch"
	first := item(normal.ID, 60, 45)
	result := f.request("POST", batchPath, batch(first, item(normal.ID, 41, 30)), f.token, "batch-qty", 422)
	requireReason(t, result, "total_qty_exceeds_order_batch_qty")
	if result.Details["index"] != float64(1) || result.Details["operation_id"] != a || result.Details["operation_group_id"] != normal.ID || result.Details["total_qty"] != float64(101) || result.Details["order_batch_qty"] != float64(100) || !strings.Contains(result.Message, normal.OperationLabel) {
		t.Fatal("batch limit did not report the pending cumulative quantity and operation", result)
	}
	var unchanged ledger.ProductLot
	decode(t, f.call("GET", "/product-lots/"+lot.ID, "", 200).Data, &unchanged)
	if after := counts(); unchanged.Quantity != 100 || unchanged.Version != 2 || !slices.Equal(before, after) {
		t.Fatal("failed batch left quantity changes, data, occupancy, events or retry evidence", unchanged, before, after)
	}
	var group ledger.GroupDetail
	decode(t, f.call("GET", "/operation-groups/"+normal.ID, "", 200).Data, &group)
	if group.Group.Version != 1 || group.Progress.Registered != 0 {
		t.Fatal("failed batch changed group", group)
	}
	pending := f.save(normal.ID, `{}`)
	okBody := batch(first, item(normal.ID, 40, 30))
	ok := f.request("POST", batchPath, okBody, f.token, "batch-qty", 201)
	savedCounts := counts()
	if replay := f.request("POST", batchPath, okBody, f.token, "batch-qty", 201); !replay.Replay || !bytes.Equal(ok.Data, replay.Data) || !slices.Equal(savedCounts, counts()) {
		t.Fatal("successful retry was applied more than once", replay)
	}
	var saved struct{ Items []ledger.Detail }
	decode(t, ok.Data, &saved)
	if len(saved.Items) != 2 || saved.Items[0].Lot.Quantity != 100 || *saved.Items[0].Submission.BatchNo != "2" || *saved.Items[1].Submission.BatchNo != "3" {
		t.Fatal("batch result did not follow input order or quantity", saved)
	}
	requireReason(t, f.call("POST", "/submissions", item(normal.ID, 1, 0), 422), "total_qty_exceeds_order_batch_qty")
	f.request("POST", "/api/v2/submissions", item(sampling.ID, 30, 28), f.sampling, "sample-30", 201)
	f.request("POST", "/api/v2/submissions", item(sampling.ID, 71, 60), f.sampling, "sample-71", 201)
	legacy := f.legacySubmission(f.uid, "legacy", `{"counts":{"total_qty":1}}`)
	legacyPath := "/submissions/" + legacy.Submission.ID
	requireReason(t, f.call("PATCH", legacyPath, fmt.Sprintf(`{"expected_version":1,"operation_group_id":%q}`, normal.ID), 422), "total_qty_exceeds_order_batch_qty")
	var unchangedLegacy ledger.Detail
	decode(t, f.call("GET", legacyPath, "", 200).Data, &unchangedLegacy)
	if unchangedLegacy.Submission.GroupID != nil || unchangedLegacy.Revision.ID != legacy.Revision.ID {
		t.Fatal("failed bind left a version or group", unchangedLegacy)
	}
	pendingPath := "/submissions/" + pending.Submission.ID
	requireReason(t, f.call("PATCH", pendingPath, `{"expected_version":1,"patch":{"counts":{"total_qty":1}}}`, 422), "total_qty_exceeds_order_batch_qty")
	f.call("PATCH", pendingPath, `{"expected_version":1,"patch":{"counts":{"total_qty":0,"qualified_qty":0}}}`, 200)
	decode(t, f.call("GET", "/operation-groups/"+normal.ID, "", 200).Data, &group)
	if group.Group.CloseKind != "AUTO" {
		t.Fatal("filling the final unknown quantity did not close the group", group)
	}
	requireReason(t, f.call("POST", "/submissions", item(next.ID, 76, 75), 422), "total_qty_exceeds_previous_operation_qualified_qty")
	var nextRecord ledger.Detail
	decode(t, f.call("POST", "/submissions", item(next.ID, 75, 75), 201).Data, &nextRecord)
	upstreamCancel := "/submissions/" + saved.Items[0].Submission.ID + "/cancel"
	requireReason(t, f.call("POST", upstreamCancel, `{"expected_version":1,"reason":"释放累计量"}`, 422), "total_qty_exceeds_previous_operation_qualified_qty")
	f.call("POST", "/submissions/"+nextRecord.Submission.ID+"/cancel", `{"expected_version":1,"reason":"后序先撤销"}`, 200)
	f.call("POST", upstreamCancel, `{"expected_version":1,"reason":"释放累计量"}`, 200)
	f.call("PATCH", pendingPath, `{"expected_version":2,"patch":{"counts":{"total_qty":60},"lines":[{"seq":1,"defects":{"test-prick":{"concave":60}}}]}}`, 200)

	zero := f.register("QS-ZERO", sample05, 0)
	zeroGroup := f.group(zero.ID, a, f.token)
	unknown := f.save(zeroGroup.ID, `{}`)
	if unknown.Lot.Quantity != 0 || unknown.Revision.Content.Counts.Total != nil {
		t.Fatal("first unknown quantity was not preserved", unknown)
	}
	zeroPath := "/submissions/" + unknown.Submission.ID
	requireReason(t, f.call("PATCH", zeroPath, `{"expected_version":1,"patch":{"counts":{"total_qty":1}}}`, 422), "total_qty_exceeds_order_batch_qty")
	f.call("POST", zeroPath+"/cancel", `{"expected_version":1,"reason":"全部取消"}`, 200)
	f.call("PATCH", "/form-registrations/"+zero.RegistrationID, `{"expected_version":2,"reason":"更正零量登记","form_total_qty":1,"shared_form_no":"QS-ZERO-NEW","sample_type_id":"sample-type-06"}`, 200)
	f.call("PATCH", "/order-batches/"+zero.ID, `{"expected_version":1,"reason":"更正作废后订单数量","order_batch_qty":1}`, 200)

	maximum := f.register("QS-MAX", sample05, ledger.MaxQuantity)
	maxGroup := f.group(maximum.ID, a, f.token)
	f.save(maxGroup.ID, `{}`)
	f.save(maxGroup.ID, fmt.Sprintf(`{"counts":{"total_qty":%d}}`, ledger.MaxQuantity))
	limit := f.call("POST", "/submissions", item(maxGroup.ID, 1, 0), 422)
	requireReason(t, limit, "total_qty_exceeds_order_batch_qty")
	if limit.Details["total_qty"] != float64(ledger.MaxQuantity+1) {
		t.Fatal("sum crossing the safe integer limit lacks cumulative detail", limit)
	}
}

func TestFormRegistrationConcurrentWriters(t *testing.T) {
	f := newAPI(t)
	type write struct{ method, path, body, token, key string }
	race := func(writes ...write) []int {
		start := make(chan struct{})
		codes := make([]int, len(writes))
		var wg sync.WaitGroup
		for i, w := range writes {
			wg.Go(func() {
				<-start
				codes[i] = f.serve(w.method, w.path, w.body, w.token, w.key).Code
			})
		}
		close(start)
		wg.Wait()
		return codes
	}
	const registrations = "/api/v2/form-registrations"
	duplicate := race(
		write{"POST", registrations, `{"shared_form_no":"QS-RACE","sample_type_id":"sample-type-05","form_total_qty":100}`, f.token, "race-1"},
		write{"POST", registrations, `{"shared_form_no":" QS-RACE ","sample_type_id":"sample-type-06","form_total_qty":100}`, f.sampling, "race-2"},
	)
	slices.Sort(duplicate)
	if !slices.Equal(duplicate, []int{201, 409}) {
		t.Fatal("concurrent duplicate registration outcome", duplicate)
	}
	op := f.op("A")
	lot := f.register("QS-CAPACITY-RACE", sample05, 100)
	g := f.group(lot.ID, op, f.token)
	const submissions = "/api/v2/submissions"
	qty := race(
		write{"POST", submissions, fmt.Sprintf(`{"operation_group_id":%q,"content":{"counts":{"total_qty":60}}}`, g.ID), f.token, "qty-1"},
		write{"POST", submissions, fmt.Sprintf(`{"operation_group_id":%q,"content":{"counts":{"total_qty":41}}}`, g.ID), f.token, "qty-2"},
	)
	slices.Sort(qty)
	if !slices.Equal(qty, []int{201, 422}) {
		t.Fatal("concurrent cumulative limit outcome", qty)
	}
	first := f.register("QS-RESIZE-RACE", sample06, 100)
	fresh := f.group(first.ID, op, f.token)
	resized := race(
		write{"POST", submissions, fmt.Sprintf(`{"operation_group_id":%q,"content":{"counts":{"total_qty":100}}}`, fresh.ID), f.token, "first-save"},
		write{"PATCH", "/api/v2/order-batches/" + first.ID, `{"expected_version":1,"reason":"改量","order_batch_qty":99}`, f.token, "resize"},
	)
	var current ledger.ProductLot
	decode(t, f.call("GET", "/product-lots/"+first.ID, "", 200).Data, &current)
	if resized[0] == 201 && resized[1] == 422 && current.Quantity == 100 {
		return
	}
	if resized[0] != 422 || resized[1] != 200 || current.Quantity != 99 {
		t.Fatal("concurrent quantity adjustment and inspection did not serialize", resized, current)
	}
}
