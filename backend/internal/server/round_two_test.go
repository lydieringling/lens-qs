package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jmoiron/sqlx"
	"github.com/myonku/lens-qs-api/internal/auth"
	"github.com/myonku/lens-qs-api/internal/dictionary"
	"github.com/myonku/lens-qs-api/internal/formfields"
	"github.com/myonku/lens-qs-api/internal/ledger"
	"github.com/myonku/lens-qs-api/internal/pkg/config"
	"github.com/myonku/lens-qs-api/internal/store"
	"github.com/myonku/lens-qs-api/internal/users"
	"github.com/xuri/excelize/v2"
)

func TestSubmissionExportAndShift(t *testing.T) {
	f := newAPI(t)
	lot := f.lot()
	opA, opB := f.op("A"), f.op("DMC+CNC+LOGO")
	a := f.group(lot.ID, opA, f.token)
	b := f.group(lot.ID, opB, f.token)
	saved := f.save(a.ID, `{"shift":"  夜班 / 特别  ","remark":"旧单据备注","paper_inspected_date":"2026-11-05","counts":{"total_qty":10,"qualified_qty":7,"defect_qty":3},"lines":[{"seq":1,"remark":"明细备注","defects":{"test-prick":{"concave":2,"convex":1},"test-scratch":{"convex":0}}},{"seq":2,"defects":{"test-prick":{"both":1}}}]}`)
	f.save(a.ID, `{"paper_inspected_at":"2026-11-06T09:30:00+08:00","counts":{"total_qty":15,"qualified_qty":8,"defect_qty":7},"lines":[{"seq":1,"defects":{"test-prick":{"convex":5},"test-scratch":{"both":2}}}]}`)
	combined := f.save(b.ID, `{"counts":{"total_qty":9},"lines":[{"seq":1,"defects":{"test-cnc":{"concave":2,"convex":0,"both":3},"test-dmc":{"both":0}}}]}`)
	if combined.Revision.Schema != formfields.CurrentSchemaVersion || *combined.Revision.Content.Lines[0].Defects["test-cnc"].Both != 3 {
		t.Fatal("new defect surfaces were not saved", combined.Revision)
	}
	var current ledger.Detail
	decode(t, f.call("GET", "/submissions/"+saved.Submission.ID, "", 200).Data, &current)
	if current.Revision.Content.Shift == nil || *current.Revision.Content.Shift != "  夜班 / 特别  " {
		t.Fatal("shift did not round trip")
	}
	f.call("PATCH", "/submissions/"+saved.Submission.ID, `{"expected_version":1,"patch":{"shift":null,"remark":"当前单据备注\n第二行"}}`, 200)
	export := func(query string) *excelize.File {
		req := httptest.NewRequest("GET", "/api/v2/submissions/export?"+query, nil)
		req.Header.Set("Authorization", "Bearer "+f.token)
		w := httptest.NewRecorder()
		f.r.ServeHTTP(w, req)
		if w.Code != 200 ||
			w.Header().Get("Content-Disposition") != `attachment; filename="submissions.xlsx"` ||
			w.Header().Get("Content-Type") != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
			t.Fatalf("export: %d %s", w.Code, w.Body)
		}
		book, err := excelize.OpenReader(bytes.NewReader(w.Body.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { book.Close() })
		return book
	}
	book := export("product_lot_id=" + lot.ID)
	if sheets := book.GetSheetList(); len(sheets) != 2 {
		t.Fatal("expected one sheet per operation", sheets)
	}
	aRows, err := book.GetRows(a.OperationLabel)
	if err != nil || len(aRows) != 7 {
		t.Fatal("operation A rows", aRows, err)
	}
	checkCell := func(book *excelize.File, sheet, cell, want string) {
		t.Helper()
		if got, err := book.GetCellValue(sheet, cell); err != nil || got != want {
			t.Fatalf("%s!%s: got %q, want %q (%v)", sheet, cell, got, want, err)
		}
	}
	wantHeaders := []string{"表单号", "样品型号", "检验时间", "检验总数", "合格品", "不合格品", "点伤", "划伤", "CNC缺陷", "DMC", "检验类型", "批次号来源", "备注"}
	remarkCol, err := excelize.ColumnNumberToName(len(wantHeaders))
	if err != nil {
		t.Fatal(err)
	}
	checkCell(book, a.OperationLabel, remarkCol+"2", "")
	for row, firstColumn := range map[int]string{1: "表单号", 3: "订单批次号", 5: "填报批次"} {
		if aRows[row-1][0] != firstColumn || !slices.Equal(aRows[row-1][1:], wantHeaders[1:]) {
			t.Fatalf("unexpected header row %d: %v", row, aRows[row-1])
		}
	}
	for cell, want := range map[string]string{"A2": lot.SharedFormNo, "B2": lot.SampleIdentity, "C2": "-", "D2": "25", "E2": "15", "F2": "10", "G2": "9", "H2": "2"} {
		checkCell(book, a.OperationLabel, cell, want)
	}
	for cell, want := range map[string]string{"A4": lot.OrderBatchNo, "B4": lot.SampleIdentity, "C4": "-", "D4": "25", "E4": "15", "F4": "10", "G4": "9", "H4": "2", remarkCol + "4": ""} {
		checkCell(book, a.OperationLabel, cell, want)
	}
	for _, row := range []int{6, 7} {
		checkCell(book, a.OperationLabel, fmt.Sprintf("B%d", row), lot.SampleIdentity)
		batch := aRows[row-1][0]
		want := map[string][2]string{"1": {"4", "0"}, "2": {"5", "2"}}[batch]
		if want[0] == "" {
			t.Fatalf("unexpected batch %q", batch)
		}
		inspected := map[string]string{"1": "2026-11-05", "2": "2026-11-06T01:30:00Z"}[batch]
		checkCell(book, a.OperationLabel, fmt.Sprintf("C%d", row), inspected)
		checkCell(book, a.OperationLabel, fmt.Sprintf("G%d", row), want[0])
		checkCell(book, a.OperationLabel, fmt.Sprintf("H%d", row), want[1])
		checkCell(book, a.OperationLabel, fmt.Sprintf("%s%d", remarkCol, row), map[string]string{"1": "当前单据备注\n第二行"}[batch])
	}
	for row, wantFill := range map[int][]string{1: {"75BD42"}, 2: {"C9E4B4"}, 3: {"75BD42"}, 4: {"C9E4B4"}, 5: {"75BD42"}, 6: nil, 7: nil} {
		styleID, err := book.GetCellStyle(a.OperationLabel, fmt.Sprintf("A%d", row))
		if err != nil {
			t.Fatal(err)
		}
		style, err := book.GetStyle(styleID)
		if err != nil || style.Alignment == nil || style.Alignment.Horizontal != "center" || style.Alignment.Vertical != "center" || !slices.Equal(style.Fill.Color, wantFill) {
			t.Fatalf("unexpected alignment or fill in row %d: %+v (%v)", row, style, err)
		}
		for col := 2; col <= len(wantHeaders); col++ {
			cell, err := excelize.CoordinatesToCellName(col, row)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := book.GetCellStyle(a.OperationLabel, cell); err != nil || got != styleID {
				t.Fatalf("inconsistent style at %s: %d, want %d (%v)", cell, got, styleID, err)
			}
		}
	}
	bRows, err := book.GetRows(b.OperationLabel)
	if err != nil || len(bRows) != 6 || bRows[1][0] != lot.SharedFormNo || bRows[5][0] != "1" {
		t.Fatal("operation B rows", bRows, err)
	}
	checkCell(book, b.OperationLabel, "D2", "9")
	checkCell(book, b.OperationLabel, "G2", "")
	checkCell(book, b.OperationLabel, "G6", "")
	checkCell(book, b.OperationLabel, "C6", "")
	checkCell(book, b.OperationLabel, "E6", "")
	for label, want := range map[string]string{"CNC缺陷": "5", "DMC": "0"} {
		col, err := excelize.ColumnNumberToName(slices.Index(wantHeaders, label) + 1)
		if err != nil {
			t.Fatal(label, err)
		}
		checkCell(book, b.OperationLabel, col+"5", label)
		checkCell(book, b.OperationLabel, col+"2", want)
		checkCell(book, b.OperationLabel, col+"4", want)
		checkCell(book, b.OperationLabel, col+"6", want)
		checkCell(book, a.OperationLabel, col+"2", "")
	}
	var defects struct{ Defects []ledger.DefectResult }
	decode(t, f.call("GET", "/stats/defects?operation_id="+b.OperationID, "", 200).Data, &defects)
	if len(defects.Defects) != 4 || defects.Defects[2].Surfaces["concave"].KnownSum != 2 || defects.Defects[2].Surfaces["both"].KnownSum != 3 || defects.Defects[3].Surfaces["concave"].UnknownCount != 1 {
		t.Fatal("new defects did not aggregate by surface", defects.Defects)
	}
	pagedQuery := "operation_id=" + a.OperationID + "&page=2&page_size=1"
	var page ledger.ListResult
	decode(t, f.call("GET", "/submissions?"+pagedQuery, "", 200).Data, &page)
	for _, flag := range []string{"", "&all=false", "&-all=false"} {
		paged := export(pagedQuery + flag)
		rows, err := paged.GetRows(a.OperationLabel)
		if err != nil || len(rows) != 6 || len(page.Items) != 1 || rows[5][0] != *page.Items[0].Submission.BatchNo {
			t.Fatalf("export and list pagination differ for %q: %d rows (%v)", flag, len(rows), err)
		}
		checkCell(paged, a.OperationLabel, "D2", rows[5][3])
		checkCell(paged, a.OperationLabel, "D4", rows[5][3])
	}
	for _, flag := range []string{"&all=true", "&-all=true", "&-all"} {
		all := export(pagedQuery + flag)
		if sheets := all.GetSheetList(); len(sheets) != 1 || sheets[0] != a.OperationLabel {
			t.Fatal("all export did not keep the operation filter", sheets)
		}
		rows, err := all.GetRows(a.OperationLabel)
		if err != nil || !slices.EqualFunc(rows, aRows, slices.Equal[[]string]) {
			t.Fatalf("all export did not preserve the full sorted details for %q: %d rows (%v)", flag, len(rows), err)
		}
		checkCell(all, a.OperationLabel, "D2", "25")
	}
	f.call("GET", "/submissions/export?all=invalid", "", 400)
	f.call("GET", "/submissions/export?all=true&-all=false", "", 400)
}

func TestSubmissionExportSeparatesOrderBatches(t *testing.T) {
	f := newAPI(t)
	form := f.registerForm("QS-EXPORT-A", sample05, 100)
	first := f.addOrder(form.ID, 50)
	second := f.addOrder(form.ID, 50)
	other := f.register("QS-EXPORT-B", sample05, 100)
	op := f.op("A")
	a := f.group(first.ID, op, f.token)
	b := f.group(second.ID, op, f.token)
	c := f.group(other.ID, op, f.token)
	f.save(a.ID, `{"counts":{"total_qty":2}}`)
	f.save(b.ID, `{"counts":{"total_qty":5}}`)
	f.save(c.ID, `{"counts":{"total_qty":7}}`)
	f.save(a.ID, `{"counts":{"total_qty":3}}`)
	f.legacySubmission(f.uid, "旧批号", `{"counts":{"total_qty":11}}`)

	response := f.serve("GET", "/api/v2/submissions/export?all=true", "", f.token, "")
	if response.Code != 200 {
		t.Fatalf("export: %d %s", response.Code, response.Body)
	}
	book, err := excelize.OpenReader(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	rows, err := book.GetRows(a.OperationLabel)
	if err != nil || len(rows) != 18 {
		t.Fatalf("unexpected operation rows: %v (%v)", rows, err)
	}
	wantForms := map[string]struct {
		total   string
		batches map[string][]string
	}{
		form.SharedFormNo:  {"10", map[string][]string{first.OrderBatchNo: {"5", "2", "3"}, second.OrderBatchNo: {"5", "5"}}},
		other.SharedFormNo: {"7", map[string][]string{other.OrderBatchNo: {"7", "7"}}},
	}
	row := 0
	for i := 0; i < 2; i++ {
		if i > 0 {
			if len(rows[row]) != 0 {
				t.Fatalf("expected empty spacer at row %d", row+1)
			}
			row++
		}
		formNo := rows[row+1][0]
		want, found := wantForms[formNo]
		if !found || rows[row][0] != "表单号" || rows[row+1][3] != want.total {
			t.Fatalf("unexpected form summary at row %d: %v", row+2, rows[row+1])
		}
		delete(wantForms, formNo)
		row += 2
		for len(want.batches) > 0 {
			batchNo := rows[row+1][0]
			quantities, found := want.batches[batchNo]
			if !found || rows[row][0] != "订单批次号" || rows[row+1][3] != quantities[0] || rows[row+2][0] != "填报批次" {
				t.Fatalf("unexpected batch summary at row %d: %v", row+2, rows[row+1])
			}
			row += 3
			details := make([]string, 0, len(quantities)-1)
			for range quantities[1:] {
				details = append(details, rows[row][3])
				row++
			}
			slices.Sort(details)
			if !slices.Equal(details, quantities[1:]) {
				t.Fatalf("form %s batch %s detail quantities: %v, want %v", formNo, batchNo, details, quantities[1:])
			}
			delete(want.batches, batchNo)
		}
	}
	if row != len(rows) {
		t.Fatalf("unexpected rows after last form: %v", rows[row:])
	}
	legacy, err := book.GetRows("未归组")
	if err != nil || len(legacy) != 4 || legacy[1][3] != "11" || legacy[2][0] != "填报批次" || legacy[3][0] != "旧批号" {
		t.Fatalf("unexpected ungrouped rows: %v (%v)", legacy, err)
	}
}

type apiFixture struct {
	t                    *testing.T
	db                   *sqlx.DB
	r                    http.Handler
	token, sampling, uid string
	n                    int
	testDefects          bool
}
type apiResponse struct {
	Replay  bool            `json:"-"`
	Code    string          `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
	Details map[string]any  `json:"details"`
}

func newAPI(t *testing.T) *apiFixture {
	t.Helper()
	return newAPIWithDefects(t, true)
}

func newAPIWithDefects(t *testing.T, testDefects bool) *apiFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, driver := store.FixtureDB(t, true)
	us := users.NewStore(db, driver)
	u, e := us.Create(context.Background(), users.CreateInput{Username: "normal", Password: "normal-password", IsAdmin: true})
	if e != nil {
		t.Fatal(e)
	}
	_, e = us.Create(context.Background(), users.CreateInput{Username: "sampling", Password: "sampling-password", AccountType: "SAMPLING", IsAdmin: true})
	if e != nil {
		t.Fatal(e)
	}
	svc := auth.NewService(db, us, auth.Config{SessionTTL: time.Hour, SessionIdleTTL: time.Hour}, driver)
	f := &apiFixture{t: t, db: db, uid: u.ID, testDefects: testDefects}
	if testDefects {
		if _, err := db.Exec(`INSERT INTO defect_items(code,label,sort_no,active,legacy,version) VALUES
			('test-prick','点伤',38,1,0,1),('test-scratch','划伤',39,1,0,1),('test-cnc','CNC缺陷',40,1,0,1),('test-dmc','DMC',41,1,0,1)`); err != nil {
			t.Fatal(err)
		}
	}
	f.r = Build(Deps{Cfg: &config.Config{CookieName: "sid", CORSOrigins: []string{"https://allowed.example"}}, Auth: svc, UserStore: us, Dict: dictionary.NewStore(db, driver)})
	for _, name := range []string{"normal", "sampling"} {
		var result struct {
			Token string `json:"token"`
		}
		r := f.request("POST", "/api/v2/auth/login", fmt.Sprintf(`{"username":%q,"password":%q}`, name, name+"-password"), "", "", 200)
		decode(t, r.Data, &result)
		if name == "normal" {
			f.token = result.Token
		} else {
			f.sampling = result.Token
		}
	}
	return f
}
func decode(t *testing.T, raw []byte, dst any) {
	t.Helper()
	if e := json.Unmarshal(raw, dst); e != nil {
		t.Fatal(string(raw), e)
	}
}
func (f *apiFixture) request(method, path, body, token, key string, status int) apiResponse {
	f.t.Helper()
	w := f.serve(method, path, body, token, key)
	if w.Code != status {
		f.t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, status, w.Body)
	}
	var r apiResponse
	decode(f.t, w.Body.Bytes(), &r)
	r.Replay = w.Header().Get("X-Idempotent-Replay") == "true"
	return r
}
func (f *apiFixture) serve(method, path, body, token, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("X-Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	return w
}
func (f *apiFixture) call(method, path, body string, status int) apiResponse {
	f.n++
	return f.request(method, "/api/v2"+path, body, f.token, fmt.Sprint(f.n), status)
}
func (f *apiFixture) lot() ledger.ProductLot {
	var registration ledger.FormRegistration
	decode(f.t, f.call("POST", "/form-registrations", `{"shared_form_no":" QS-001 ","sample_type_id":"sample-type-05","form_total_qty":1000000,"sample_raw":"  原文  ","sample_project":"M2"}`, 201).Data, &registration)
	return f.addOrder(registration.ID, 1000000)
}

func TestUserOperationPermissions(t *testing.T) {
	f := newAPI(t)
	a, b := f.op("A"), f.op("B")
	lot := f.lot()
	groupA, groupB := f.group(lot.ID, a, f.token), f.group(lot.ID, b, f.token)
	sampling := f.group(lot.ID, a, f.sampling)
	f.call("POST", "/users", `{"username":"invalid-op","password":"valid-password","operation_id":"missing"}`, 422)

	var user users.User
	decode(t, f.call("POST", "/users", fmt.Sprintf(`{"username":"inspector","password":"valid-password","operation_id":%q}`, a), 201).Data, &user)
	if user.OperationID == nil || *user.OperationID != a {
		t.Fatal("missing operation assignment", user.OperationID)
	}
	login := func() string {
		var res struct {
			Token string     `json:"token"`
			User  users.User `json:"user"`
		}
		decode(t, f.call("POST", "/auth/login", `{"username":"inspector","password":"valid-password"}`, 200).Data, &res)
		return res.Token
	}
	token := login()
	staff := func(method, path, body string, status int) apiResponse {
		f.n++
		return f.request(method, "/api/v2"+path, body, token, fmt.Sprint(f.n), status)
	}
	create := func(groupID string) string {
		return fmt.Sprintf(`{"operation_group_id":%q,"content":{}}`, groupID)
	}
	staff("POST", "/product-lots/"+lot.ID+"/operation-groups", fmt.Sprintf(`{"operation_id":%q}`, b), 403)
	staff("POST", "/submissions", create(groupB.ID), 403)
	staff("POST", "/submissions", create(sampling.ID), 403)
	f.call("POST", "/submissions", create(sampling.ID), 403)
	var own ledger.Detail
	decode(t, staff("POST", "/submissions", create(groupA.ID), 201).Data, &own)
	other := f.save(groupB.ID, "{}")
	staff("PATCH", "/submissions/"+other.Submission.ID, `{"expected_version":1,"patch":{"remark":"forbidden"}}`, 403)
	staff("POST", "/submissions/"+other.Submission.ID+"/cancel", `{"expected_version":1,"reason":"forbidden"}`, 403)
	staff("POST", "/submissions/batch", fmt.Sprintf(`{"items":[%s,%s]}`, create(groupB.ID), create(groupA.ID)), 403)

	staff("POST", "/submissions", `{"content":{}}`, 422)
	draft := f.legacySubmission(user.ID, "", `{}`)
	staff("PATCH", "/submissions/"+draft.Submission.ID, fmt.Sprintf(`{"expected_version":1,"operation_group_id":%q}`, groupB.ID), 403)
	f.call("PATCH", "/users/"+user.ID, fmt.Sprintf(`{"operation_ids":[%q,"missing"]}`, a), 422)
	staff("GET", "/auth/me", "", 200)
	var updated users.User
	decode(t, f.call("PATCH", "/users/"+user.ID, fmt.Sprintf(`{"operation_ids":[%q,%q]}`, a, b), 200).Data, &updated)
	if len(updated.OperationIDs) != 2 {
		t.Fatal("expected two assigned operations", updated.OperationIDs)
	}
	token = login()
	staff("PATCH", "/submissions/"+own.Submission.ID, `{"expected_version":1,"patch":{"remark":"allowed in A"}}`, 200)
	staff("PATCH", "/submissions/"+other.Submission.ID, `{"expected_version":1,"patch":{"remark":"allowed in B"}}`, 200)
	f.call("PATCH", "/users/"+user.ID, `{"operation_ids":[]}`, 200)
	staff("GET", "/auth/me", "", 401)
	token = login()
	staff("PATCH", "/submissions/"+own.Submission.ID, `{"expected_version":2,"patch":{"remark":"forbidden"}}`, 403)
	staff("POST", "/submissions", create(groupA.ID), 403)
}
func (f *apiFixture) op(code string) string {
	var d dictionary.Item
	decode(f.t, f.call("POST", "/dict/items", fmt.Sprintf(`{"category":"inspection_operation","code":%q,"label":%q}`, code, "工序"+code), 200).Data, &d)
	if f.testDefects {
		if _, err := f.db.Exec(f.db.Rebind(`INSERT INTO operation_defect_configs(operation_id,version) VALUES(?,2) ON CONFLICT(operation_id) DO NOTHING`), d.ID); err != nil {
			f.t.Fatal(err)
		}
		if _, err := f.db.Exec(f.db.Rebind(`INSERT INTO operation_defect_items(operation_id,defect_code) SELECT ?,code FROM defect_items
			WHERE code IN ('test-prick','test-scratch','test-cnc','test-dmc') ON CONFLICT(operation_id,defect_code) DO NOTHING`), d.ID); err != nil {
			f.t.Fatal(err)
		}
	}
	return d.ID
}
func (f *apiFixture) group(lot, op, token string) ledger.Group {
	var g ledger.Group
	f.n++
	decode(f.t, f.request("POST", "/api/v2/product-lots/"+lot+"/operation-groups", fmt.Sprintf(`{"operation_id":%q}`, op), token, fmt.Sprint(f.n), 201).Data, &g)
	return g
}
func (f *apiFixture) save(group, content string) ledger.Detail {
	var d ledger.Detail
	decode(f.t, f.call("POST", "/submissions", fmt.Sprintf(`{"operation_group_id":%q,"content":%s}`, group, content), 201).Data, &d)
	return d
}

const record = `{"paper_unit_text":"片","sample_raw":"  原文  ","sample_project":"M2","paper_inspector":"纸面甲","paper_submitter":"送检甲","paper_machine_operator":"操机甲","paper_handover_by":"交接甲","paper_inspected_date":"2026-11-05","machine_no":"M01","counts":{"total_qty":100,"qualified_qty":96,"defect_qty":4},"lines":[{"seq":1,"total_qty":90,"qualified_qty":85,"defect_qty":5,"defects":{"test-prick":{"concave":2},"test-scratch":{"concave":2}}}],"quantity_changes":[{"kind":"LOSS","direction":"DECREASE","quantity":null,"reason":"待核对"} ]}`

func TestG2WriteLifecycleAndContracts(t *testing.T) {
	f := newAPI(t)
	lot := f.lot()
	a, b := f.op("A"), f.op("B")
	ga := f.group(lot.ID, a, f.token)
	gb := f.group(lot.ID, b, f.token)
	gs := f.group(lot.ID, a, f.sampling)
	if ga.LotID != gs.LotID {
		t.Fatal("types duplicated lot")
	}
	f.save(ga.ID, `{"counts":{"total_qty":100,"qualified_qty":100}}`)
	d := f.save(gb.ID, record)
	if d.Revision.Content.SampleRaw == nil || *d.Revision.Content.SampleRaw != "  原文  " || *d.Derived.PassRate != 96 {
		t.Fatal(d)
	}
	f.call("POST", "/form-registrations", `{"shared_form_no":"QS-001","sample_type_id":"sample-type-06","form_total_qty":100}`, 409)
	f.call("POST", "/product-lots/"+lot.ID+"/operation-groups", fmt.Sprintf(`{"operation_id":%q}`, a), 409)
	body := fmt.Sprintf(`{"operation_group_id":%q,"content":%s}`, ga.ID, record)
	original := f.request("POST", "/api/v2/submissions", body, f.token, "retry-original", 201)
	var originalDetail ledger.Detail
	decode(t, original.Data, &originalDetail)
	again := f.request("POST", "/api/v2/submissions", body, f.token, "retry-original", 201)
	if string(original.Data) != string(again.Data) {
		t.Fatal("replay changed")
	}
	f.request("POST", "/api/v2/submissions", body+" ", f.token, "retry-original", 409)
	f.call("POST", "/submissions", body, 201)
	f.call("POST", "/submissions", fmt.Sprintf(`{"operation_group_id":%q,"content":{}}`, ga.ID), 201)
	f.request("PATCH", "/api/v2/submissions/"+originalDetail.Submission.ID, `{"expected_version":1,"patch":{"remark":"cross"}}`, f.sampling, "cross", 403)
	f.call("PATCH", "/submissions/"+d.Submission.ID, `{"expected_version":1,"patch":{"counts":{"qualified_qty":null},"lines":[]}}`, 200)
	f.call("PATCH", "/submissions/"+d.Submission.ID, `{"expected_version":1,"patch":{"remark":"stale"}}`, 409)
	var changed ledger.Detail
	decode(t, f.call("GET", "/submissions/"+d.Submission.ID, "", 200).Data, &changed)
	if changed.Revision.No != 2 || *changed.Revision.Content.Counts.Total != 100 || len(changed.Revision.Content.Lines) != 0 {
		t.Fatal(changed)
	}
	for _, patch := range []string{`{"declared_counts":{}}`, `{"paper_inspected_raw":"today"}`, `{"derived":{}}`, `{"lines":null}`, `{"counts":{"total_qty":1.5}}`, `{"counts":{"total_qty":0,"total_qty":1}}`} {
		f.call("PATCH", "/submissions/"+d.Submission.ID, fmt.Sprintf(`{"expected_version":2,"patch":%s}`, patch), 400)
	}
	for _, patch := range []string{`{"paper_unit_text":"一厂"}`, `{"paper_inspected_date":"2025-02-29"}`, `{"counts":{"total_qty":-1}}`, `{"lines":[{"seq":1},{"seq":1}]}`} {
		f.call("PATCH", "/submissions/"+d.Submission.ID, fmt.Sprintf(`{"expected_version":2,"patch":%s}`, patch), 422)
	}
	f.call("PATCH", "/submissions/"+d.Submission.ID, fmt.Sprintf(`{"expected_version":2,"operation_group_id":%q}`, gb.ID), 400)
	f.call("PATCH", "/submissions/"+d.Submission.ID, `{"expected_version":2,"patch":{}}`, 400)
	f.request("POST", "/api/v2/submissions", fmt.Sprintf(`{"operation_group_id":%q,"content":%s}`, gs.ID, record), f.sampling, "sampling-loss", 422)
	var sampled ledger.Detail
	decode(t, f.request("POST", "/api/v2/submissions", fmt.Sprintf(`{"operation_group_id":%q,"content":{}}`, gs.ID), f.sampling, "sampling-a", 201).Data, &sampled)
	unassigned := f.legacySubmission(f.uid, "u", `{"sample_raw":"independent"}`)
	f.call("PATCH", "/submissions/"+unassigned.Submission.ID, fmt.Sprintf(`{"expected_version":1,"operation_group_id":%q}`, ga.ID), 200)
	var current ledger.GroupDetail
	decode(t, f.call("GET", "/operation-groups/"+ga.ID, "", 200).Data, &current)
	requireReason(t, f.call("POST", "/operation-groups/"+ga.ID+"/close", fmt.Sprintf(`{"expected_version":%d,"reason":"结束"}`, current.Group.Version), 409), "manual_short_close_requires_predecessor")
	f.call("PATCH", "/submissions/"+originalDetail.Submission.ID, `{"expected_version":1,"patch":{"remark":"corrected"}}`, 200)
	f.call("POST", "/submissions/"+originalDetail.Submission.ID+"/cancel", `{"expected_version":2,"reason":"录错"}`, 200)
	var cancelled ledger.Detail
	decode(t, f.call("GET", "/submissions/"+originalDetail.Submission.ID, "", 200).Data, &cancelled)
	if cancelled.Revision.No != 2 || cancelled.Submission.State != "CANCELLED" {
		t.Fatal(cancelled)
	}
	f.call("POST", "/submissions/"+originalDetail.Submission.ID+"/cancel", `{"expected_version":3,"reason":"重复"}`, 409)
	f.save(ga.ID, `{}`)
	var n int
	f.db.Get(&n, `SELECT COUNT(*) FROM inspection_submissions`)
	before := n
	f.call("POST", "/submissions/batch", fmt.Sprintf(`{"items":[{"operation_group_id":%q,"content":{}},{"operation_group_id":%q,"content":{"counts":{"total_qty":1000001}}}]}`, ga.ID, ga.ID), 422)
	f.db.Get(&n, `SELECT COUNT(*) FROM inspection_submissions`)
	if n != before {
		t.Fatal("batch partially committed")
	}
	f.call("POST", "/submissions/batch", fmt.Sprintf(`{"items":[{"operation_group_id":%q,"content":{}},{"operation_group_id":%q,"content":{}}]}`, ga.ID, ga.ID), 201)
	for _, p := range []string{"/submissions/x/draft", "/submissions/x/publish", "/units"} {
		f.call("POST", p, `{}`, 404)
	}
}
func TestG2QueriesStatisticsAndHistory(t *testing.T) {
	f := newAPI(t)
	lot := f.lot()
	op := f.op("A")
	g := f.group(lot.ID, op, f.token)
	d := f.save(g.ID, record)
	unknown := f.save(g.ID, `{"counts":{"total_qty":0,"qualified_qty":0}}`)
	for _, suffix := range []string{"paper_inspector=" + url.QueryEscape("纸面甲"), "paper_submitter=" + url.QueryEscape("送检甲"), "paper_machine_operator=" + url.QueryEscape("操机甲"), "paper_handover_by=" + url.QueryEscape("交接甲"), "sample_project=M2&batch_no=1", "machine_no=M01", "keyword=" + url.QueryEscape("原文") + "&batch_no=1", "created_by=" + f.uid + "&batch_no=1", "last_saved_by=" + f.uid + "&batch_no=1", "from=2026-11-05&to=2026-11-05", "batch_no_source=AUTO&batch_no=1"} {
		var l struct {
			Items []ledger.Detail `json:"items"`
			Total int             `json:"total"`
		}
		decode(t, f.call("GET", "/submissions?"+suffix, "", 200).Data, &l)
		if l.Total != 1 || l.Items[0].Submission.ID != d.Submission.ID {
			t.Fatal(suffix, l)
		}
	}
	for _, suffix := range []string{"unassigned=true", "incomplete=false&batch_no=2", "sample_project_missing=true&batch_no=2"} {
		var l struct {
			Total int `json:"total"`
		}
		decode(t, f.call("GET", "/submissions?"+suffix, "", 200).Data, &l)
		if l.Total != 0 {
			t.Fatal(suffix, l)
		}
	}
	var summary struct {
		Total struct {
			Counts struct {
				Total struct {
					Value *int64 `json:"value"`
				} `json:"total_qty"`
			} `json:"counts"`
			Rate *float64 `json:"pass_rate"`
		} `json:"total"`
		Included []string `json:"included_revision_ids"`
	}
	decode(t, f.call("GET", "/stats/summary?operation_group_id="+g.ID, "", 200).Data, &summary)
	if summary.Total.Counts.Total.Value == nil || *summary.Total.Counts.Total.Value != 100 || *summary.Total.Rate != 96 || len(summary.Included) != 2 {
		t.Fatal(summary)
	}
	f.call("GET", "/stats/summary?group_by=sample_project,sample_project", "", 400)
	f.call("GET", "/stats/summary?state=CANCELLED", "", 400)
	f.call("GET", "/stats/summary?inspection_kind=SAMPLING&operation_group_id="+g.ID, "", 422)
	var defects struct {
		Defects []struct {
			Code     string `json:"code"`
			Surfaces map[string]struct {
				Known   int64 `json:"known_sum"`
				Unknown int   `json:"unknown_count"`
			} `json:"surfaces"`
		} `json:"defects"`
	}
	decode(t, f.call("GET", "/stats/defects", "", 200).Data, &defects)
	if len(defects.Defects) != 4 || defects.Defects[0].Surfaces["concave"].Known != 2 || defects.Defects[0].Surfaces["concave"].Unknown != 1 {
		t.Fatal(defects)
	}
	var changes struct {
		Groups []struct {
			Count    int `json:"item_count"`
			Quantity struct {
				Value   *int64 `json:"value"`
				Known   int64  `json:"known_sum"`
				Unknown int    `json:"unknown_count"`
			} `json:"quantity"`
		} `json:"groups"`
	}
	decode(t, f.call("GET", "/stats/quantity-changes", "", 200).Data, &changes)
	if len(changes.Groups) != 1 || changes.Groups[0].Count != 1 || changes.Groups[0].Quantity.Value != nil || changes.Groups[0].Quantity.Known != 0 || changes.Groups[0].Quantity.Unknown != 1 {
		t.Fatal("unknown change quantity lost", changes)
	}
	f.call("GET", "/stats/dimensions", "", 200)
	f.call("GET", "/stats/workload?by=created_by", "", 200)
	f.call("GET", "/stats/workload?metric=save_actions&by=saved_by&from=2020-01-01T00:00:00Z&to=2090-01-01T00:00:00Z", "", 200)
	var snapshot struct {
		AsOf    string `json:"as_of"`
		Through int64  `json:"through_event_id"`
		Groups  []struct {
			Submissions []ledger.Detail `json:"submissions"`
		} `json:"groups"`
	}
	decode(t, f.call("GET", "/reports/product-lots/"+lot.ID, "", 200).Data, &snapshot)
	cutoff := fmt.Sprintf("?as_of=%s&through_event_id=%d", url.QueryEscape(snapshot.AsOf), snapshot.Through)
	original := f.call("GET", "/reports/product-lots/"+lot.ID+cutoff, "", 200)
	f.call("PATCH", "/submissions/"+d.Submission.ID, `{"expected_version":1,"patch":{"counts":{"qualified_qty":80},"lines":[{"seq":1,"defects":{"test-prick":{"concave":20}}}]}}`, 200)
	f.call("POST", "/submissions/"+unknown.Submission.ID+"/cancel", `{"expected_version":1,"reason":"录错"}`, 200)
	if string(f.call("GET", "/reports/product-lots/"+lot.ID+cutoff, "", 200).Data) != string(original.Data) {
		t.Fatal("past report changed")
	}
	f.call("GET", "/reports/product-lots/"+lot.ID+"?as_of=2000-01-01T00:00:00Z", "", 422)
	var intermediate int64
	if err := f.db.Get(&intermediate, `SELECT MIN(e.event_id) FROM business_events e JOIN event_transactions t ON t.id=e.transaction_id WHERE t.domain=1 AND e.event_id<t.last_event_id`); err != nil {
		t.Fatal(err)
	}
	f.call("GET", "/reports/product-lots/"+lot.ID+fmt.Sprintf("?as_of=%s&through_event_id=%d", url.QueryEscape(snapshot.AsOf), intermediate), "", 422)
	rangePath := "/reports/operations/" + op + "?from=2026-11-05&to=2026-11-05&page_size=1"
	f.save(g.ID, `{"counts":{"total_qty":0,"qualified_qty":0}}`)
	var report struct {
		Total   int             `json:"total"`
		Unknown int             `json:"unknown_day_count"`
		Summary json.RawMessage `json:"summary"`
	}
	decode(t, f.call("GET", rangePath, "", 200).Data, &report)
	if report.Total != 1 || report.Unknown != 2 {
		t.Fatal(report)
	}
	var rangeSummary struct {
		Notes []string `json:"notes"`
	}
	decode(t, report.Summary, &rangeSummary)
	if !slices.Contains(rangeSummary.Notes, "业务检验日未知的单据中，有效 1 张，已取消 1 张") {
		t.Fatal("unknown inspection days were not split by status", rangeSummary.Notes)
	}
	var report2 struct {
		Summary json.RawMessage `json:"summary"`
	}
	decode(t, f.call("GET", rangePath+"&page=2", "", 200).Data, &report2)
	if string(report.Summary) != string(report2.Summary) {
		t.Fatal("page changed summary")
	}
	f.call("GET", "/submissions/"+d.Submission.ID+"/revisions", "", 200)
	f.call("GET", "/submissions/"+d.Submission.ID+"/revisions/"+d.Revision.ID, "", 200)
	f.call("GET", "/submissions/"+d.Submission.ID+"/revisions/"+unknown.Revision.ID, "", 404)
	var current ledger.Detail
	decode(t, f.call("GET", "/submissions/"+d.Submission.ID, "", 200).Data, &current)
	f.call("GET", "/submissions/"+d.Submission.ID+"/diff?from="+d.Revision.ID+"&to="+current.Revision.ID, "", 200)
	f.call("GET", "/audit-logs?entity=submission&actor_id="+f.uid, "", 200)
	for _, p := range []string{"/submissions?state=bad", "/submissions?unassigned=1", "/submissions?from=invalid", "/submissions?page_size=101", "/stats/summary?group_by=not_a_column", "/submissions?machine_no=M01&machine_no=M02"} {
		status := 400
		if strings.Contains(p, "from=invalid") {
			status = 422
		}
		f.call("GET", p, "", status)
	}
}
func TestG2SharedParsingAndImport(t *testing.T) {
	f := newAPI(t)
	var n int
	f.db.Get(&n, `SELECT COUNT(*) FROM sample_parse_cache`)
	f.call("GET", "/sample/cache?sample_raw=absent", "", 200)
	var after int
	f.db.Get(&after, `SELECT COUNT(*) FROM sample_parse_cache`)
	if after != n {
		t.Fatal("cache GET wrote")
	}
	if err := f.db.Get(&n, `SELECT COUNT(*) FROM sample_drawings`); err != nil {
		t.Fatal(err)
	}
	f.call("POST", "/dict/drawings/import", `{"items":[{"drawing_no":"D1","seq_no":"01","model_code":"VID2","spec_code":"S1","size_code":"MD","side_code":"R"},{"drawing_no":"D2","seq_no":"02","model_code":"VID2","spec_code":"S1","size_code":"MD","side_code":"R"}]}`, 200)
	f.call("POST", "/dict/drawings/import", `{"items":[{"drawing_no":"D3","seq_no":"03"},{"drawing_no":"D4","seq_no":"01"}]}`, 422)
	f.db.Get(&after, `SELECT COUNT(*) FROM sample_drawings`)
	if after != n+2 {
		t.Fatal("import partially committed")
	}
	f.call("POST", "/dict/drawings/import", `{"rows":["bad"]}`, 400)
	f.call("GET", "/dict/drawings?page_size=1&page=2", "", 200)
	var parsed struct {
		Parsed struct {
			Raw     string  `json:"raw"`
			Project *string `json:"project"`
			IsRx    *bool   `json:"is_rx"`
		} `json:"parsed"`
		Candidates []dictionary.Drawing `json:"candidates"`
		Matched    bool                 `json:"matched"`
		Verified   bool                 `json:"verified"`
		FromCache  bool                 `json:"from_cache"`
	}
	raw := " M2 S1 VID2 MD R "
	decode(t, f.call("POST", "/sample/parse", fmt.Sprintf(`{"sample_raw":%q}`, raw), 200).Data, &parsed)
	if parsed.Parsed.Raw != raw || parsed.Parsed.IsRx != nil || parsed.Matched || len(parsed.Candidates) != 3 {
		t.Fatal(parsed)
	}
	f.call("POST", "/sample/confirm", fmt.Sprintf(`{"sample_raw":%q,"project":"M1","is_rx":null}`, raw), 200)
	decode(t, f.call("POST", "/sample/parse", `{"sample_raw":"ｍ２　ｓ１　ｖｉｄ２　ｍｄ　ｒ"}`, 200).Data, &parsed)
	if !parsed.Verified || !parsed.FromCache || *parsed.Parsed.Project != "M1" || parsed.Parsed.Raw != "ｍ２　ｓ１　ｖｉｄ２　ｍｄ　ｒ" {
		t.Fatal(parsed)
	}
	f.call("POST", "/dict/items", `{"category":"sample_model","code":"VID2","meta":{"aliases":["ND2"]}}`, 200)
	f.call("POST", "/sample/parse", `{"sample_raw":"M2 S2 ND2 SMR"}`, 200)
	f.call("GET", "/sample/cache?sample_raw=M2%20S2%20ND2%20SMR", "", 200)
	var conflict struct {
		Parsed struct {
			Project   *string             `json:"project"`
			Conflicts map[string][]string `json:"conflicts"`
		} `json:"parsed"`
	}
	decode(t, f.call("POST", "/sample/parse", `{"sample_raw":"M1 M2 S1"}`, 200).Data, &conflict)
	if conflict.Parsed.Project != nil || len(conflict.Parsed.Conflicts["project"]) != 2 {
		t.Fatal(conflict)
	}
	var missing struct {
		Parsed struct {
			Project *string `json:"project"`
			IsRx    *bool   `json:"is_rx"`
		} `json:"parsed"`
		Reason string `json:"unmatched_reason"`
	}
	decode(t, f.call("POST", "/sample/parse", `{"sample_raw":"S1 MD R VID2"}`, 200).Data, &missing)
	if missing.Parsed.Project != nil || missing.Parsed.IsRx != nil || missing.Reason != "partial" {
		t.Fatal(missing)
	}
	f.db.Get(&after, `SELECT COUNT(*) FROM inspection_submissions`)
	if after != 0 {
		t.Fatal("parse mutated ledger")
	}
	f.call("GET", "/healthz", "", 404)
}
func TestG2ConcurrentHTTPAndHealth(t *testing.T) {
	f := newAPI(t)
	lot := f.lot()
	op := f.op("A")
	g := f.group(lot.ID, op, f.token)
	var wg sync.WaitGroup
	numbers := make(chan string, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := httptest.NewRequest("POST", "/api/v2/submissions", strings.NewReader(fmt.Sprintf(`{"operation_group_id":%q,"content":{}}`, g.ID)))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+f.token)
			req.Header.Set("X-Idempotency-Key", fmt.Sprintf("concurrent-%d", i))
			w := httptest.NewRecorder()
			f.r.ServeHTTP(w, req)
			if w.Code != 201 {
				t.Errorf("concurrent create returned %d: %s", w.Code, w.Body)
				return
			}
			var envelope struct{ Data ledger.Detail }
			if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil || envelope.Data.Submission.BatchNo == nil {
				t.Errorf("missing concurrent batch number: %s (%v)", w.Body, err)
				return
			}
			numbers <- *envelope.Data.Submission.BatchNo
		}(i)
	}
	wg.Wait()
	close(numbers)
	var issued []string
	for number := range numbers {
		issued = append(issued, number)
	}
	slices.Sort(issued)
	if !slices.Equal(issued, []string{"1", "2"}) {
		t.Fatal("concurrent sequence", issued)
	}
	req := httptest.NewRequest("GET", "/healthz", nil)
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	f.db.Close()
	w = httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	if w.Code != 503 {
		t.Fatal("dependency failure health", w.Code, w.Body)
	}
}
