package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
	"github.com/myonku/lens-qs-api/internal/pkg/id"
	"github.com/myonku/lens-qs-api/internal/store"
)

type fixture struct {
	db               *sqlx.DB
	t                *testing.T
	n                int
	lot              ProductLot
	normal, sampling Group
}

func newFixture(t *testing.T) *fixture {
	db, _ := store.FixtureDB(t, true)
	f := &fixture{db: db, t: t}
	for _, kind := range []string{"NORMAL", "SAMPLING"} {
		_, e := db.Exec(db.Rebind(`INSERT INTO users(id,username,display_name,password_hash,account_type,is_admin,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`), kind, kind, "原姓名", "test-hash", kind, store.BoolInt(kind == "NORMAL"), "2026-11-05T00:00:00Z", "2026-11-05T00:00:00Z")
		if e != nil {
			t.Fatal(e)
		}
	}
	_, e := db.Exec(`INSERT INTO dict_items(id,category,code,label,active,created_at,updated_at) VALUES('op','inspection_operation','B','后序',1,'2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(`INSERT INTO user_operations(user_id,operation_id) SELECT id,'op' FROM users`); e != nil {
		t.Fatal(e)
	}
	for _, query := range []string{
		`INSERT INTO defect_items(code,label,sort_no,active,legacy,version) VALUES('test-prick','测试点伤',38,1,0,1)`,
		`INSERT INTO operation_defect_configs(operation_id,version) VALUES('op',2)`,
		`INSERT INTO operation_defect_items(operation_id,defect_code) VALUES('op','test-prick')`,
	} {
		if _, e := db.Exec(query); e != nil {
			t.Fatal(e)
		}
	}
	f.run("NORMAL", func(r *Repository) (Mutation, error) {
		l, e := fixtureOrder(r, " QS-001 ")
		f.lot = l
		return Mutation{Lot: &l}, e
	})
	f.run("NORMAL", func(r *Repository) (Mutation, error) {
		g, e := r.CreateGroup(f.lot.ID, "op", registrationEcho{})
		f.normal = g
		return Mutation{Group: &g}, e
	})
	f.run("SAMPLING", func(r *Repository) (Mutation, error) {
		g, e := r.CreateGroup(f.lot.ID, "op", registrationEcho{})
		f.sampling = g
		return Mutation{Group: &g}, e
	})
	return f
}
func fixtureRegistration(form, sampleType string) registrationInput {
	return registrationInput{registrationEcho: registrationEcho{
		SharedFormNo: httpx.Optional[string]{Set: true, Value: &form},
		SampleTypeID: httpx.Optional[string]{Set: true, Value: &sampleType},
		SampleRaw:    httpx.Optional[string]{Set: true, Value: ptr("  原始 型号  ")},
	}, TotalQty: json.RawMessage("1000")}
}
func fixtureOrder(r *Repository, number string) (ProductLot, error) {
	form, err := r.saveRegistration("", 0, fixtureRegistration(number, "sample-type-05"))
	if err != nil {
		return ProductLot{}, err
	}
	return r.saveOrderBatch(form.ID, "", 0, orderBatchInput{Quantity: json.RawMessage("1000")})
}
func (f *fixture) run(actor string, fn func(*Repository) (Mutation, error)) Mutation {
	f.t.Helper()
	f.n++
	m, _, e := Write(context.Background(), f.db, Request{ActorID: actor, Key: fmt.Sprint(f.n), Method: "POST", Path: "internal", Raw: fmt.Append(nil, f.n)}, nil, fn)
	if e != nil {
		f.t.Fatal(e)
	}
	return m
}
func (f *fixture) save(in SaveInput) Detail {
	f.t.Helper()
	return f.run("NORMAL", func(r *Repository) (Mutation, error) { d, e := r.Save(in); return Mutation{Details: []Detail{d}}, e }).Details[0]
}
func (f *fixture) legacySubmission(raw string) Detail {
	f.t.Helper()
	return f.run("NORMAL", func(r *Repository) (Mutation, error) {
		w := r.w
		s := Submission{ID: id.New(), CurrentRevisionID: id.New(), Scope: "WHOLE", BatchNoSource: "LEGACY", Kind: "NORMAL", State: "ACTIVE", Version: 1,
			CreatedBy: w.Actor.ID, CreatedAt: w.Time, LastSavedBy: w.Actor.ID, LastSavedAt: w.Time}
		c, err := Merge(EmptyContent(), []byte(raw), s.Kind)
		if err != nil {
			return Mutation{}, err
		}
		d, issues, err := Derive(c, false, snapshotNow(w.Time))
		if err != nil {
			return Mutation{}, err
		}
		if _, err = w.NamedExecContext(w.Context, `INSERT INTO inspection_submissions(id,scope,inspection_kind,state,version,current_revision_id,created_by,created_at,last_saved_by,last_saved_at)
			VALUES(:id,:scope,:inspection_kind,:state,:version,:current_revision_id,:created_by,:created_at,:last_saved_by,:last_saved_at)`, s); err != nil {
			return Mutation{}, err
		}
		rev := Revision{ID: s.CurrentRevisionID, SubmissionID: s.ID, No: 1, Template: "general-1", Schema: "2", Content: c, SavedBy: w.Actor.ID, SavedName: w.Actor.Name, SavedAt: w.Time}
		if len(c.Lines) != 0 {
			rev.DefectLabels = map[string]string{"test-prick": "测试点伤"}
		}
		if err = r.insertRevision(rev, d); err != nil {
			return Mutation{}, err
		}
		return Mutation{Details: []Detail{{Submission: s, Revision: rev, Derived: d, Issues: issues}}}, w.Event("content_saved", "submission", s.ID, nil, s, nil)
	}).Details[0]
}
func count(t *testing.T, db *sqlx.DB, table string) int {
	t.Helper()
	var n int
	if e := db.Get(&n, `SELECT COUNT(*) FROM `+table); e != nil {
		t.Fatal(e)
	}
	return n
}

const paper = `{"paper_unit_text":"片","sample_raw":"  原始 型号  ","paper_inspector":"纸面甲","counts":{"total_qty":100,"qualified_qty":96,"defect_qty":4},"lines":[{"seq":1,"total_qty":90,"qualified_qty":85,"defect_qty":5,"defects":{"test-prick":{"concave":4}}}]}`

func TestG1IndependentGroupsHeaderAndLoss(t *testing.T) {
	f := newFixture(t)
	if f.normal.LotID != f.sampling.LotID || f.lot.SharedFormNo != "QS-001" || f.lot.SampleIdentity != "S1 - MD - R - VID2 - MONOC & BINOC" {
		t.Fatal("identity semantics")
	}
	d := f.save(SaveInput{GroupID: &f.normal.ID, Patch: []byte(paper)})
	if *d.Revision.Content.Counts.Qualified != 96 || *d.Derived.PassRate != 96 || *d.Derived.Differences["total_qty"].Difference != 10 || *d.Revision.Content.SampleRaw != "  原始 型号  " {
		t.Fatal(d)
	}
	set, e := CurrentSet(context.Background(), f.db, f.normal.ID)
	if e != nil || len(set) != 1 {
		t.Fatal(set, e)
	}
	newer := f.save(SaveInput{ID: d.Submission.ID, ExpectedVersion: 1, Patch: []byte(`{"lines":[{"seq":2,"total_qty":7,"defects":{"test-prick":{"concave":4}}}]}`)})
	if *newer.Revision.Content.Counts.Total != 100 || newer.Revision.No != 2 {
		t.Fatal(newer)
	}
	var selected Content
	json.Unmarshal([]byte(set[0].ContentJSON), &selected)
	if *selected.Lines[0].Total != 90 {
		t.Fatal("fixed selection mutated")
	}
	before := count(t, f.db, "submission_revisions")
	_, _, e = Write(context.Background(), f.db, Request{ActorID: "SAMPLING", Key: "loss", Method: "POST", Path: "internal"}, nil, func(r *Repository) (Mutation, error) {
		_, e := r.Save(SaveInput{GroupID: &f.sampling.ID, Patch: []byte(`{"quantity_changes":[{"kind":"LOSS","direction":"DECREASE","reason":"原因"}]}`)})
		return Mutation{}, e
	})
	if e == nil || count(t, f.db, "submission_revisions") != before {
		t.Fatal("sampling LOSS wrote")
	}
	// The database itself rejects a current pointer to another submission's revision.
	other := f.legacySubmission(`{"remark":"ungrouped"}`)
	tx, _ := f.db.Beginx()
	_, e = tx.Exec(tx.Rebind(`UPDATE inspection_submissions SET current_revision_id=? WHERE id=?`), other.Revision.ID, d.Submission.ID)
	if e == nil {
		e = tx.Commit()
	} else {
		tx.Rollback()
	}
	if e == nil {
		t.Fatal("cross-submission pointer accepted")
	}
}
func TestG1BindAutoCloseCorrectCancelAndReuse(t *testing.T) {
	f := newFixture(t)
	d := f.legacySubmission(`{"remark":"first"}`)
	if count(t, f.db, "submission_slots") != 0 {
		t.Fatal("ungrouped occupancy")
	}
	d = f.save(SaveInput{ID: d.Submission.ID, ExpectedVersion: 1, GroupID: &f.normal.ID, Patch: []byte(`{"counts":{"total_qty":1000}}`)})
	var group Group
	if err := f.db.Get(&group, f.db.Rebind(`SELECT * FROM operation_groups WHERE id=?`), f.normal.ID); err != nil || group.CloseKind != "AUTO" {
		t.Fatal("binding did not close the group", group, err)
	}
	d = f.save(SaveInput{ID: d.Submission.ID, ExpectedVersion: 2, Patch: []byte(`{"remark":"correct closed submission"}`)})
	versions := count(t, f.db, "submission_revisions")
	f.run("NORMAL", func(r *Repository) (Mutation, error) {
		_, e := r.Cancel(d.Submission.ID, 3, "录错")
		return Mutation{}, e
	})
	if count(t, f.db, "submission_slots") != 0 || count(t, f.db, "submission_revisions") != versions {
		t.Fatal("cancel generated revision or kept occupancy")
	}
	if err := f.db.Get(&group, f.db.Rebind(`SELECT * FROM operation_groups WHERE id=?`), f.normal.ID); err != nil || group.State != "OPEN" {
		t.Fatal("cancel did not reopen the group", group, err)
	}
	f.save(SaveInput{GroupID: &f.normal.ID, Patch: []byte(`{}`)})
}
func TestG1AtomicRetryBoundaryClockAndRollback(t *testing.T) {
	f := newFixture(t)
	req := Request{ActorID: "NORMAL", Key: "retry", Method: "POST", Path: "/submissions", Raw: []byte(paper)}
	clock := func() time.Time { return time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC) }
	fn := func(r *Repository) (Mutation, error) {
		d, e := r.Save(SaveInput{GroupID: &f.normal.ID, Patch: []byte(paper)})
		return Mutation{Details: []Detail{d}}, e
	}
	m, replay, e := Write(context.Background(), f.db, req, clock, fn)
	if e != nil || replay {
		t.Fatal(e)
	}
	before := count(t, f.db, "submission_revisions")
	_, replay, e = Write(context.Background(), f.db, req, clock, func(*Repository) (Mutation, error) { t.Fatal("retry executed"); return Mutation{}, nil })
	if e != nil || !replay || count(t, f.db, "submission_revisions") != before {
		t.Fatal("idempotency", e)
	}
	var ids []int64
	f.db.Select(&ids, `SELECT event_id FROM business_events WHERE entity_id='`+f.normal.ID+`' ORDER BY event_id`)
	last := ids[len(ids)-1]
	if e = store.Boundary(context.Background(), f.db, last, "2030-01-01T00:00:00Z"); e == nil {
		t.Fatal("intermediate event accepted")
	}
	var boundary int64
	f.db.Get(&boundary, `SELECT MAX(last_event_id) FROM event_transactions WHERE domain=1`)
	if e = store.Boundary(context.Background(), f.db, boundary, "2030-01-01T00:00:00Z"); e != nil {
		t.Fatal(e)
	}
	req.Key = "rollback"
	req.Raw = []byte("failure")
	events := count(t, f.db, "business_events")
	_, _, e = Write(context.Background(), f.db, req, nil, func(r *Repository) (Mutation, error) {
		_, e := r.Save(SaveInput{ID: m.Details[0].Submission.ID, ExpectedVersion: 1, Patch: []byte(`{"remark":"rolled back"}`)})
		if e != nil {
			return Mutation{}, e
		}
		return Mutation{}, errors.New("injected failure after versions/events")
	})
	if e == nil || count(t, f.db, "submission_revisions") != before || count(t, f.db, "business_events") != events {
		t.Fatal("partial write")
	}
	req.Key = "clock-back"
	_, _, e = Write(context.Background(), f.db, req, nil, func(r *Repository) (Mutation, error) {
		d, e := r.Save(SaveInput{ID: m.Details[0].Submission.ID, ExpectedVersion: 1, Patch: []byte(`{"remark":"clock back"}`)})
		return Mutation{Details: []Detail{d}}, e
	})
	if e != nil {
		t.Fatal(e)
	}
	var lastTime string
	f.db.Get(&lastTime, `SELECT last_event_time FROM write_gate WHERE id=1`)
	if lastTime != "2030-01-01T00:00:00Z" {
		t.Fatal(lastTime)
	}
}
func TestG1ConcurrentDuplicateBatchesAndBatchRollback(t *testing.T) {
	f := newFixture(t)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, e := Write(context.Background(), f.db, Request{ActorID: "NORMAL", Key: fmt.Sprint("race", i), Method: "POST", Path: "internal"}, nil, func(r *Repository) (Mutation, error) {
				_, e := r.Save(SaveInput{GroupID: &f.normal.ID, Patch: []byte(`{}`)})
				return Mutation{}, e
			})
			errs <- e
		}(i)
	}
	wg.Wait()
	close(errs)
	success := 0
	for e := range errs {
		if e == nil {
			success++
		}
	}
	if success != 2 || count(t, f.db, "submission_slots") != 0 {
		t.Fatal("race", success)
	}
	other := f.run("NORMAL", func(r *Repository) (Mutation, error) {
		lot, err := fixtureOrder(r, "QS-002")
		if err != nil {
			return Mutation{}, err
		}
		group, err := r.CreateGroup(lot.ID, "op", registrationEcho{})
		return Mutation{Group: &group}, err
	}).Group
	before := count(t, f.db, "inspection_submissions")
	_, _, e := Write(context.Background(), f.db, Request{ActorID: "NORMAL", Key: "batch", Method: "POST", Path: "internal"}, nil, func(r *Repository) (Mutation, error) {
		if _, e := r.Save(SaveInput{GroupID: &other.ID, Patch: []byte(`{}`)}); e != nil {
			return Mutation{}, e
		}
		_, e := r.Save(SaveInput{GroupID: &f.normal.ID, Patch: []byte(`{"counts":{"total_qty":1001}}`)})
		return Mutation{}, e
	})
	if e == nil || count(t, f.db, "inspection_submissions") != before {
		t.Fatal("batch partial write")
	}
}

func TestG1SnapshotEvidenceAndMaintenanceReset(t *testing.T) {
	f := newFixture(t)
	d := f.save(SaveInput{GroupID: &f.normal.ID, Patch: []byte(paper)})
	snapshot, e := store.ReadView(context.Background(), f.db, func(reader store.Reader, snapshot store.Snapshot) error {
		var current string
		if e := reader.GetContext(context.Background(), &current, reader.Rebind(`SELECT current_revision_id FROM inspection_submissions WHERE id=?`), d.Submission.ID); e != nil {
			return e
		}
		if current != d.Revision.ID {
			t.Fatal("wrong pinned revision")
		}
		return nil
	})
	if e != nil || snapshot.AsofEventID == 0 {
		t.Fatal(snapshot, e)
	}
	if _, e = f.db.Exec(`UPDATE users SET display_name='后来改名' WHERE id='NORMAL'`); e != nil {
		t.Fatal(e)
	}
	if _, e = f.db.Exec(`UPDATE dict_items SET label='后来工序名' WHERE id='op'`); e != nil {
		t.Fatal(e)
	}
	var name, label string
	f.db.Get(&name, f.db.Rebind(`SELECT saved_actor_name FROM submission_revisions WHERE id=?`), d.Revision.ID)
	f.db.Get(&label, f.db.Rebind(`SELECT operation_label FROM operation_groups WHERE id=?`), f.normal.ID)
	if name != "原姓名" || label != "后序" {
		t.Fatal("historical evidence changed")
	}
	if _, e = f.db.Exec(`INSERT INTO sample_parse_cache(id,raw_key,raw_sample,verified_by,parsed,created_at,updated_at) VALUES('manual','manual','raw','NORMAL','{}','2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	if e = store.ResetInspection(context.Background(), f.db); e != nil {
		t.Fatal(e)
	}
	if count(t, f.db, "inspection_submissions") != 0 || count(t, f.db, "users") != 2 || count(t, f.db, "sample_parse_cache") != 1 {
		t.Fatal("reset preservation")
	}
}
func TestG1AuthorizationBeforeRetryAndVersionConflict(t *testing.T) {
	f := newFixture(t)
	d := f.save(SaveInput{GroupID: &f.normal.ID, Patch: []byte(paper)})
	before := count(t, f.db, "submission_revisions")
	for _, tc := range []struct {
		actor   string
		version int64
	}{{"SAMPLING", 1}, {"NORMAL", 8}} {
		_, _, e := Write(context.Background(), f.db, Request{ActorID: tc.actor, Key: tc.actor + "bad", Method: "PATCH", Path: "internal"}, nil, func(r *Repository) (Mutation, error) {
			_, e := r.Save(SaveInput{ID: d.Submission.ID, ExpectedVersion: tc.version, Patch: []byte(`{"remark":"wrong"}`)})
			return Mutation{}, e
		})
		if e == nil || count(t, f.db, "submission_revisions") != before {
			t.Fatal("forbidden write")
		}
	}
	// Same-body successful retry must still reject a now-disabled account.
	req := Request{ActorID: "NORMAL", Key: "auth-retry", Method: "PATCH", Path: "internal"}
	_, _, e := Write(context.Background(), f.db, req, nil, func(r *Repository) (Mutation, error) {
		_, e := r.Save(SaveInput{ID: d.Submission.ID, ExpectedVersion: 1, Patch: []byte(`{"remark":"saved"}`)})
		return Mutation{}, e
	})
	if e != nil {
		t.Fatal(e)
	}
	f.db.Exec(`UPDATE users SET status='disabled' WHERE id='NORMAL'`)
	if _, _, e = Write(context.Background(), f.db, req, nil, func(*Repository) (Mutation, error) {
		t.Fatal("disabled account reached callback")
		return Mutation{}, nil
	}); e == nil {
		t.Fatal("disabled retry replayed")
	}
}

func TestG1IdentityAndBatchNumbers(t *testing.T) {
	f := newFixture(t)
	// The form number is case-sensitive and unique across sample types.
	f.run("NORMAL", func(r *Repository) (Mutation, error) {
		l, e := r.saveRegistration("", 0, fixtureRegistration("qs-001", "sample-type-06"))
		if e == nil && l.ID == f.lot.RegistrationID {
			t.Fatal("case merged")
		}
		return Mutation{Registration: &l}, e
	})
	_, _, e := Write(context.Background(), f.db, Request{ActorID: "NORMAL", Key: "duplicate-lot", Method: "POST", Path: "internal"}, nil, func(r *Repository) (Mutation, error) {
		_, e := r.saveRegistration("", 0, fixtureRegistration(" QS-001 ", "sample-type-06"))
		return Mutation{}, e
	})
	if e == nil {
		t.Fatal("duplicate identity replaced")
	}
	first := f.save(SaveInput{GroupID: &f.normal.ID, Patch: []byte(`{"counts":{"total_qty":900}}`)})
	if first.Submission.BatchNo == nil || *first.Submission.BatchNo != "1" {
		t.Fatal("first number")
	}
	f.save(SaveInput{GroupID: &f.normal.ID, Patch: []byte(`{"counts":{"total_qty":0}}`)})
	f.save(SaveInput{GroupID: &f.normal.ID, Patch: []byte(`{"counts":{"total_qty":0}}`)})
	changed := f.save(SaveInput{ID: first.Submission.ID, ExpectedVersion: 1, Patch: []byte(`{"remark":"更正"}`)})
	if changed.Submission.BatchNo == nil || *changed.Submission.BatchNo != "1" {
		t.Fatal("correction changed the group number", changed)
	}
	f.run("SAMPLING", func(r *Repository) (Mutation, error) {
		d, e := r.Save(SaveInput{GroupID: &f.sampling.ID, Patch: []byte(`{}`)})
		return Mutation{Details: []Detail{d}}, e
	})
	f.save(SaveInput{ID: first.Submission.ID, ExpectedVersion: 2, Patch: []byte(`{"counts":{"total_qty":1000}}`)})
	unassigned := f.legacySubmission(`{}`)
	for i, in := range []SaveInput{{GroupID: &f.normal.ID, Patch: []byte(`{}`)}, {ID: unassigned.Submission.ID, ExpectedVersion: 1, GroupID: &f.normal.ID, Patch: []byte(`{}`)}} {
		_, _, e = Write(context.Background(), f.db, Request{ActorID: "NORMAL", Key: fmt.Sprint("closed", i), Method: "POST", Path: "internal"}, nil, func(r *Repository) (Mutation, error) { _, e := r.Save(in); return Mutation{}, e })
		if e == nil {
			t.Fatal("closed group accepted new/bind")
		}
	}
}

func TestG1WhitespaceEmptyPatchRejected(t *testing.T) {
	f := newFixture(t)
	d := f.save(SaveInput{GroupID: &f.normal.ID, Patch: []byte(`{}`)})
	_, _, e := Write(context.Background(), f.db, Request{ActorID: "NORMAL", Key: "empty", Method: "PATCH", Path: "internal"}, nil, func(r *Repository) (Mutation, error) {
		_, e := r.Save(SaveInput{ID: d.Submission.ID, ExpectedVersion: 1, Patch: []byte("  { \n }  ")})
		return Mutation{}, e
	})
	if e == nil {
		t.Fatal("whitespace empty patch accepted")
	}
}
