package ledger

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/myonku/lens-qs-api/internal/formfields"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
	"github.com/myonku/lens-qs-api/internal/pkg/id"
	"github.com/myonku/lens-qs-api/internal/store"
)

type Group struct {
	ID             string `db:"id" json:"id"`
	LotID          string `db:"product_lot_id" json:"product_lot_id"`
	OperationID    string `db:"operation_id" json:"operation_id"`
	OperationCode  string `db:"operation_code" json:"operation_code"`
	OperationLabel string `db:"operation_label" json:"operation_label"`
	Kind           string `db:"inspection_kind" json:"inspection_kind"`
	Template       string `db:"template_version" json:"template_version"`
	State          string `db:"reporting_state" json:"reporting_state"`
	CloseKind      string `db:"close_kind" json:"close_kind,omitempty"`
	Mode           string `db:"batch_mode" json:"-"`
	BatchCounter   string `db:"batch_no_counter" json:"-"`
	Version        int64  `db:"version" json:"version"`
	CreatedBy      string `db:"created_by" json:"created_by"`
	CreatedAt      string `db:"created_at" json:"created_at"`
}
type Submission struct {
	ID                string  `db:"id" json:"id"`
	GroupID           *string `db:"operation_group_id" json:"operation_group_id"`
	BatchNo           *string `db:"batch_no" json:"batch_no"`
	BatchNoSource     string  `db:"batch_no_source" json:"batch_no_source"`
	Scope             string  `db:"scope" json:"-"`
	Kind              string  `db:"inspection_kind" json:"inspection_kind"`
	State             string  `db:"state" json:"state"`
	Version           int64   `db:"version" json:"version"`
	CurrentRevisionID string  `db:"current_revision_id" json:"current_revision_id"`
	CreatedBy         string  `db:"created_by" json:"created_by"`
	CreatedAt         string  `db:"created_at" json:"created_at"`
	LastSavedBy       string  `db:"last_saved_by" json:"last_saved_by"`
	LastSavedAt       string  `db:"last_saved_at" json:"last_saved_at"`
	CancelledBy       *string `db:"cancelled_by" json:"cancelled_by"`
	CancelledAt       *string `db:"cancelled_at" json:"cancelled_at"`
	CancelReason      *string `db:"cancel_reason" json:"cancel_reason"`
}

// Earlier events and idempotency responses precede the source marker.
func (s *Submission) UnmarshalJSON(raw []byte) error {
	type submission Submission
	decoded := submission{BatchNoSource: "LEGACY"}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	*s = Submission(decoded)
	return nil
}

type Revision struct {
	changeIDs    []string
	ID           string            `json:"id"`
	SubmissionID string            `json:"submission_id"`
	No           int64             `json:"revision_no"`
	BaseID       *string           `json:"base_revision_id"`
	Template     string            `json:"template_version"`
	Schema       string            `json:"content_schema_version"`
	Content      Content           `json:"content"`
	DefectLabels map[string]string `json:"defect_labels,omitempty"`
	SavedBy      string            `json:"saved_by"`
	SavedName    string            `json:"saved_actor_name"`
	SavedAt      string            `json:"saved_at"`
	Reason       *string           `json:"reason"`
}
type SubmissionGroup struct {
	ID             string `db:"group_id" json:"id"`
	OperationID    string `db:"operation_id" json:"operation_id"`
	OperationCode  string `db:"operation_code" json:"operation_code"`
	OperationLabel string `db:"operation_label" json:"operation_label"`
	Kind           string `db:"inspection_kind" json:"inspection_kind"`
	State          string `db:"reporting_state" json:"reporting_state"`
	CloseKind      string `db:"close_kind" json:"close_kind,omitempty"`
}

type Detail struct {
	Submission Submission       `json:"submission"`
	Revision   Revision         `json:"current_revision"`
	Derived    Derived          `json:"derived"`
	Issues     []Issue          `json:"issues"`
	Lot        *ProductLot      `json:"product_lot,omitempty"`
	Group      *SubmissionGroup `json:"operation_group,omitempty"`
}
type Mutation struct {
	Registration     *FormRegistration `json:"form_registration,omitempty"`
	Lot              *ProductLot       `json:"product_lot,omitempty"`
	Group            *Group            `json:"group,omitempty"`
	Details          []Detail          `json:"details,omitempty"`
	Progress         *Progress         `json:"progress,omitempty"`
	Target           *PassRateTarget   `json:"pass_rate_target,omitempty"`
	Candidate        *PersonCandidate  `json:"person_candidate,omitempty"`
	Completion       *Completion       `json:"completion,omitempty"`
	Defect           *DefectItem       `json:"defect_item,omitempty"`
	OperationDefects *OperationDefects `json:"operation_defects,omitempty"`
}

type writeScope uint8

const (
	inspectionWrite writeScope = iota
	registrationWrite
	targetWrite
	candidateWrite
	defectWrite
)

type Request struct {
	SuccessStatus              int
	ActorID, Key, Method, Path string
	Raw                        []byte
	Scope                      writeScope
}
type Repository struct{ w *store.WriteTx }

func reasonConflict(reason string) error {
	return httpx.Conflict(reason, map[string]string{"reason": reason})
}
func versionConflict(id string, current int64) error {
	return httpx.Conflict("数据已被修改，请刷新核对", map[string]any{"reason": "version_conflict", "entity_id": id, "current_version": current})
}
func checkExpectedVersion(expected int64) error {
	if expected < 1 || expected > MaxQuantity {
		return httpx.BadRequest("expected_version must be a positive safe integer")
	}
	return nil
}
func typeForbidden(expected, target string) error {
	return httpx.NewError(403, "forbidden", "检验类型不允许", map[string]string{"reason": "inspection_kind_forbidden", "expected_kind": expected, "target_kind": target})
}
func Write(ctx context.Context, db *sqlx.DB, req Request, clock func() time.Time, fn func(*Repository) (Mutation, error)) (Mutation, bool, error) {
	if req.SuccessStatus == 0 {
		req.SuccessStatus = 200
	}
	if req.SuccessStatus < 200 || req.SuccessStatus > 299 {
		return Mutation{}, false, httpx.BadRequest("only successful responses can be cached")
	}
	if strings.TrimSpace(req.Key) == "" {
		return Mutation{}, false, httpx.BadRequest("X-Idempotency-Key required")
	}
	w, e := store.BeginWrite(ctx, db, req.ActorID, req.Scope == inspectionWrite || req.Scope == registrationWrite, clock)
	if e != nil {
		return Mutation{}, false, e
	}
	defer w.Close()
	fail := func(e error) (Mutation, bool, error) { return Mutation{}, false, store.StorageError(e) }
	if w.Actor.ID == "" {
		return fail(httpx.Unauthorized(""))
	}
	if w.Actor.ReadOnly {
		return fail(httpx.NewError(403, "forbidden", "当前账户为只读，无法填报", map[string]string{"reason": "read_only"}))
	}
	if req.Scope != inspectionWrite && !w.Actor.Admin {
		return fail(httpx.NewError(403, "forbidden", "需要管理员权限", map[string]string{"reason": "admin_required"}))
	}
	h := sha256.Sum256(append([]byte(req.Method+"\x00"+req.Path+"\x00"+w.Actor.Kind+"\x00"), req.Raw...))
	fingerprint := hex.EncodeToString(h[:])
	var cached struct {
		Fingerprint string `db:"fingerprint"`
		Body        string `db:"response_body"`
		Expires     string `db:"expires_at"`
	}
	e = w.GetContext(w.Context, &cached, w.Rebind(`SELECT fingerprint,response_body,expires_at FROM v2_idempotency_requests WHERE actor_id=? AND idempotency_key=?`), req.ActorID, req.Key)
	if e == nil && cached.Expires > w.Time {
		if cached.Fingerprint != fingerprint {
			return fail(reasonConflict("idempotency_key_reused"))
		}
		var m Mutation
		if e = json.Unmarshal([]byte(cached.Body), &m); e != nil {
			return fail(e)
		}
		return m, true, nil
	}
	if e != nil && e != sql.ErrNoRows {
		return fail(e)
	}
	if _, e = w.ExecContext(w.Context, w.Rebind(`DELETE FROM v2_idempotency_requests WHERE actor_id=? AND idempotency_key=?`), req.ActorID, req.Key); e != nil {
		return fail(e)
	}
	result, e := fn(&Repository{w: w})
	if e != nil {
		return fail(e)
	}
	raw, e := json.Marshal(result)
	if e != nil {
		return fail(e)
	}
	t, _ := time.Parse(time.RFC3339, w.Time)
	if _, e = w.ExecContext(w.Context, w.Rebind(`INSERT INTO v2_idempotency_requests VALUES(?,?,?,?,?,?,?)`), req.ActorID, req.Key, fingerprint, req.SuccessStatus, string(raw), w.Time, t.Add(24*time.Hour).Format(time.RFC3339)); e != nil {
		return fail(e)
	}
	if e = w.Commit(); e != nil {
		return fail(e)
	}
	return result, false, nil
}
func (r *Repository) CreateGroup(lotID, operationID string, echo registrationEcho) (Group, error) {
	w := r.w
	if e := r.checkOperation(operationID); e != nil {
		return Group{}, e
	}
	lot, e := getLot(w.Context, w, lotID)
	if e != nil {
		return Group{}, e
	}
	if lot.ArchivedAt != nil {
		return Group{}, archivedConflict("order_batch", lot.ID)
	}
	if e = lot.checkEcho(echo, "", lot.RegistrationID); e != nil {
		return Group{}, e
	}
	var existing string
	lookupErr := w.GetContext(w.Context, &existing, w.Rebind(`SELECT id FROM operation_groups WHERE product_lot_id=? AND operation_id=? AND inspection_kind=?`), lotID, operationID, w.Actor.Kind)
	if lookupErr == nil {
		return Group{}, httpx.Conflict("工序组已存在", map[string]string{"reason": "operation_group_exists", "operation_group_id": existing})
	}
	if lookupErr != sql.ErrNoRows {
		return Group{}, lookupErr
	}
	var op struct {
		routeOperation
		Active bool `db:"active"`
	}
	if e := w.GetContext(w.Context, &op, w.Rebind(`SELECT id,code,label,active FROM dict_items WHERE id=? AND category='inspection_operation'`), operationID); e != nil {
		if e == sql.ErrNoRows {
			return Group{}, invalid("invalid_operation", "operation_id")
		}
		return Group{}, e
	}
	if !op.Active {
		return Group{}, invalid("inactive_operation", "operation_id")
	}
	if w.Actor.Kind == "SAMPLING" {
		return r.insertGroup(lotID, "SAMPLING", op.routeOperation)
	}
	if err := r.bindNormalRoute(&lot); err != nil {
		return Group{}, err
	}
	route, err := loadNormalRoute(w.Context, w, lot)
	if err != nil {
		return Group{}, err
	}
	step := route.find(operationID)
	if step == nil {
		return Group{}, invalid("operation_outside_normal_route", "operation_id")
	}
	if previous := route.previous(step); previous != nil && previous.groupID() == nil {
		return Group{}, previousOperationRequired(previous)
	}
	if err = r.ensureNormalGroup(lot.ID, step); err != nil {
		return Group{}, err
	}
	if err = r.reconcileNormal(route, step, false, false); err != nil {
		return Group{}, err
	}
	return step.group, nil
}

func (r *Repository) insertGroup(lotID, kind string, op routeOperation) (Group, error) {
	w := r.w
	g := Group{ID: id.New(), LotID: lotID, OperationID: op.ID, OperationCode: op.Code, OperationLabel: op.Label,
		Kind: kind, Template: formfields.CurrentTemplateVersion, State: "OPEN", Mode: "EMPTY", Version: 1, CreatedBy: w.Actor.ID, CreatedAt: w.Time}
	_, e := w.NamedExecContext(w.Context, `INSERT INTO operation_groups(id,product_lot_id,operation_id,operation_code,operation_label,inspection_kind,template_version,reporting_state,batch_mode,version,created_by,created_at) VALUES(:id,:product_lot_id,:operation_id,:operation_code,:operation_label,:inspection_kind,:template_version,:reporting_state,:batch_mode,:version,:created_by,:created_at)`, g)
	if e == nil {
		e = w.Event("create", "operation_group", g.ID, nil, g, nil)
	}
	return g, e
}

func (r *Repository) ensureNormalGroup(lotID string, step *normalStep) error {
	if step.groupID() != nil {
		return nil
	}
	var err error
	step.group, err = r.insertGroup(lotID, "NORMAL", step.routeOperation)
	return err
}
func (r *Repository) group(id string) (Group, error) {
	var row struct {
		Group
		ArchivedAt *string `db:"archived_at"`
	}
	e := r.w.GetContext(r.w.Context, &row, r.w.Rebind(`SELECT g.*,p.archived_at FROM operation_groups g
		JOIN product_lots p ON p.id=g.product_lot_id WHERE g.id=?`), id)
	g := row.Group
	if e == sql.ErrNoRows {
		return g, httpx.NotFound("group")
	}
	if e != nil {
		return g, e
	}
	if g.Kind != r.w.Actor.Kind {
		return g, typeForbidden(r.w.Actor.Kind, g.Kind)
	}
	if e = r.checkOperation(g.OperationID); e != nil {
		return g, e
	}
	if row.ArchivedAt != nil {
		return g, archivedConflict("order_batch", g.LotID)
	}
	return g, nil
}

func (r *Repository) checkOperation(operationID string) error {
	actor := r.w.Actor
	if actor.Admin {
		return nil
	}
	for _, allowed := range actor.OperationIDs {
		if allowed == operationID {
			return nil
		}
	}
	return operationForbidden()
}

func operationForbidden() error {
	return httpx.NewError(403, "forbidden", "当前账户无权填报此工序或记录", map[string]string{"reason": "operation_forbidden"})
}

func (r *Repository) checkUngrouped(createdBy string) error {
	actor := r.w.Actor
	if actor.Admin || len(actor.OperationIDs) > 0 && actor.ID == createdBy {
		return nil
	}
	return operationForbidden()
}

type SaveInput struct {
	ID              string
	ExpectedVersion int64
	GroupID         *string
	GroupSet        bool
	Patch           json.RawMessage
	Reason          *string
	Registration    registrationEcho
}

func incrementBatchNo(value string) (string, error) {
	counter, ok := new(big.Int).SetString(value, 10)
	if !ok || counter.Sign() < 0 || counter.String() != value {
		return "", fmt.Errorf("invalid batch counter")
	}
	return counter.Add(counter, big.NewInt(1)).String(), nil
}
func (r *Repository) Save(in SaveInput) (Detail, error) {
	w := r.w
	s := Submission{ID: id.New(), Kind: w.Actor.Kind, State: "ACTIVE", Version: 1, CreatedBy: w.Actor.ID, CreatedAt: w.Time, LastSavedBy: w.Actor.ID, LastSavedAt: w.Time}
	base := EmptyContent()
	var group Group
	no := int64(1)
	var baseID *string
	var before any
	create := in.ID == ""
	if !create {
		if err := checkExpectedVersion(in.ExpectedVersion); err != nil {
			return Detail{}, err
		}
		if e := w.GetContext(w.Context, &s, w.Rebind(`SELECT * FROM inspection_submissions WHERE id=?`), in.ID); e != nil {
			if e == sql.ErrNoRows {
				return Detail{}, httpx.NotFound("submission")
			}
			return Detail{}, e
		}
		before = s
		if s.Kind != w.Actor.Kind {
			return Detail{}, typeForbidden(w.Actor.Kind, s.Kind)
		}
		if s.GroupID != nil {
			var err error
			group, err = r.group(*s.GroupID)
			if err != nil {
				return Detail{}, err
			}
		} else if e := r.checkUngrouped(s.CreatedBy); e != nil {
			return Detail{}, e
		}
		if s.State != "ACTIVE" {
			return Detail{}, reasonConflict("submission_cancelled")
		}
		if in.ExpectedVersion != s.Version {
			return Detail{}, versionConflict(s.ID, s.Version)
		}
		var raw string
		var revno int64
		if e := w.QueryRowxContext(w.Context, w.Rebind(`SELECT content_json,revision_no FROM submission_revisions WHERE id=? AND submission_id=?`), s.CurrentRevisionID, s.ID).Scan(&raw, &revno); e != nil {
			return Detail{}, e
		}
		if e := json.Unmarshal([]byte(raw), &base); e != nil {
			return Detail{}, e
		}
		v := s.CurrentRevisionID
		baseID = &v
		no = revno + 1
		s.Version++
	}
	if s.GroupID != nil && (in.GroupSet || in.GroupID != nil) {
		return Detail{}, httpx.BadRequest("归组身份不可修改", map[string]string{"reason": "immutable_identity"})
	}
	if !create && in.GroupSet && (in.GroupID == nil || strings.TrimSpace(*in.GroupID) == "") {
		return Detail{}, httpx.BadRequest("绑定组必须非空")
	}
	bindGroup := s.GroupID == nil
	if bindGroup {
		if blank(in.GroupID) {
			return Detail{}, invalid("form_registration_required", "operation_group_id")
		}
		s.GroupID = in.GroupID
		var err error
		group, err = r.group(*s.GroupID)
		if err != nil {
			return Detail{}, err
		}
		var active bool
		if err = w.GetContext(w.Context, &active, w.Rebind(`SELECT active FROM dict_items WHERE id=?`), group.OperationID); err != nil {
			return Detail{}, err
		}
		if !active {
			return Detail{}, invalid("inactive_operation", "operation_group_id")
		}
		if group.Kind == "NORMAL" && group.State == "CLOSED" {
			return Detail{}, httpx.Conflict("工序组已结束填报", map[string]string{"reason": "operation_group_closed", "operation_group_id": group.ID})
		}
	}
	if create {
		number, err := incrementBatchNo(group.BatchCounter)
		if err != nil {
			return Detail{}, err
		}
		s.BatchNo, s.BatchNoSource = &number, "AUTO"
		group.BatchCounter = number
		// Retain the storage constraint inherited from the legacy schema.
		s.Scope = "SPLIT"
	}
	lot, e := getLot(w.Context, w, group.LotID)
	if e != nil {
		return Detail{}, e
	}
	if e = lot.checkEcho(in.Registration, "", lot.RegistrationID); e != nil {
		return Detail{}, e
	}
	if len(in.Patch) == 0 {
		in.Patch = []byte(`{}`)
	}
	var patchObject map[string]json.RawMessage
	if e := httpx.DecodeStrict(in.Patch, &patchObject); e != nil {
		return Detail{}, e
	}
	if !bindGroup && len(patchObject) == 0 {
		return Detail{}, httpx.BadRequest("empty patch")
	}
	content, e := Merge(base, in.Patch, s.Kind)
	if e != nil {
		return Detail{}, e
	}
	var echo registrationEcho
	if e = json.Unmarshal(in.Patch, &echo); e != nil {
		return Detail{}, e
	}
	prefix := "patch."
	if create {
		prefix = "content."
	}
	defectLabels, e := r.prepareDefects(group.OperationID, baseID, base, &content, prefix)
	if e != nil {
		return Detail{}, e
	}
	_, linesProvided := patchObject["lines"]
	totalChanged := !sameValue(content.Counts.Total, base.Counts.Total)
	qualifiedChanged := !sameValue(content.Counts.Qualified, base.Counts.Qualified)
	if group.OperationCode != measureCode && (create || linesProvided || totalChanged || qualifiedChanged) {
		if e = content.validateDefectCoverage(prefix); e != nil {
			return Detail{}, e
		}
	}
	if e = lot.checkEcho(echo, prefix, lot.RegistrationID); e != nil {
		return Detail{}, e
	}
	if e = r.rememberPeople(group.OperationID, group.Kind, base, content, prefix); e != nil {
		return Detail{}, e
	}
	lot.applyTo(&content)
	d, issues, e := Derive(content, true, snapshotNow(w.Time))
	if e != nil {
		return Detail{}, e
	}
	rev := Revision{ID: id.New(), SubmissionID: s.ID, No: no, BaseID: baseID, Template: formfields.CurrentTemplateVersion, Schema: formfields.CurrentSchemaVersion, Content: content, DefectLabels: defectLabels, SavedBy: w.Actor.ID, SavedName: w.Actor.Name, SavedAt: w.Time, Reason: in.Reason}
	s.CurrentRevisionID = rev.ID
	s.LastSavedBy = w.Actor.ID
	s.LastSavedAt = w.Time
	if create {
		_, e = w.NamedExecContext(w.Context, `INSERT INTO inspection_submissions(id,operation_group_id,batch_no,batch_no_source,scope,inspection_kind,state,version,current_revision_id,created_by,created_at,last_saved_by,last_saved_at) VALUES(:id,:operation_group_id,:batch_no,:batch_no_source,:scope,:inspection_kind,:state,:version,:current_revision_id,:created_by,:created_at,:last_saved_by,:last_saved_at)`, s)
	} else {
		var res sql.Result
		res, e = w.ExecContext(w.Context, w.Rebind(`UPDATE inspection_submissions SET operation_group_id=?,version=?,current_revision_id=?,last_saved_by=?,last_saved_at=? WHERE id=? AND version=?`), s.GroupID, s.Version, s.CurrentRevisionID, s.LastSavedBy, s.LastSavedAt, s.ID, in.ExpectedVersion)
		if e == nil {
			n, _ := res.RowsAffected()
			if n != 1 {
				e = reasonConflict("version_conflict")
			}
		}
	}
	if e != nil {
		return Detail{}, e
	}
	if e = r.insertRevision(rev, d); e != nil {
		return Detail{}, e
	}
	output := []Revision{rev}
	if e = attachChangeIDs(w.Context, w, output); e != nil {
		return Detail{}, e
	}
	rev = output[0]
	quantitiesChanged := bindGroup || totalChanged || qualifiedChanged
	if e = r.submissionChanged(group, lot, quantitiesChanged, totalChanged, bindGroup); e != nil {
		return Detail{}, e
	}
	if e = w.Event("content_saved", "submission", s.ID, before, s, in.Reason); e != nil {
		return Detail{}, e
	}
	return Detail{Submission: s, Revision: rev, Derived: d, Issues: issues, Lot: &lot}, nil
}
func (r *Repository) insertRevision(rev Revision, d Derived) error {
	w := r.w
	c := rev.Content
	raw, _ := json.Marshal(c)
	missing, _ := json.Marshal(d.Missing)
	q := `INSERT INTO submission_revisions(id,submission_id,revision_no,base_revision_id,template_version,content_schema_version,content_json,saved_by,saved_actor_name,saved_at,reason,total_qty,qualified_qty,defect_qty,paper_inspected_day,paper_submitted_day,machine_no,paper_inspector,paper_submitter,paper_machine_operator,paper_handover_by,sample_raw,sample_project,sample_model,sample_spec,sample_size,sample_side,is_complete,missing_fields,paper_unit_text) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
	if _, e := w.ExecContext(w.Context, w.Rebind(q), rev.ID, rev.SubmissionID, rev.No, rev.BaseID, rev.Template, rev.Schema, string(raw), rev.SavedBy, rev.SavedName, rev.SavedAt, rev.Reason, c.Counts.Total, c.Counts.Qualified, c.Counts.Defect, d.InspectedDay, d.SubmittedDay, c.MachineNo, c.PaperInspector, c.PaperSubmitter, c.PaperMachineOperator, c.PaperHandoverBy, c.SampleRaw, c.SampleProject, c.SampleModel, c.SampleSpec, c.SampleSize, c.SampleSide, store.BoolInt(d.Complete), string(missing), c.PaperUnitText); e != nil {
		return e
	}
	for code, label := range rev.DefectLabels {
		if _, e := w.ExecContext(w.Context, w.Rebind(`INSERT INTO revision_defect_items(revision_id,defect_code,label) VALUES(?,?,?)`), rev.ID, code, label); e != nil {
			return e
		}
	}
	for _, l := range c.Lines {
		if _, e := w.ExecContext(w.Context, w.Rebind(`INSERT INTO revision_lines(revision_id,seq,total_qty,qualified_qty,defect_qty,remark) VALUES(?,?,?,?,?,?)`), rev.ID, l.Seq, l.Total, l.Qualified, l.Defect, l.Remark); e != nil {
			return e
		}
		for code, cell := range l.Defects {
			if cell.recorded() {
				if _, e := w.ExecContext(w.Context, w.Rebind(`INSERT INTO revision_line_defects(revision_id,seq,defect_code,concave,convex,both_faces) VALUES(?,?,?,?,?,?)`), rev.ID, l.Seq, code, cell.Concave, cell.Convex, cell.Both); e != nil {
					return e
				}
			}
		}
	}
	for _, q := range c.Changes {
		if _, e := w.ExecContext(w.Context, w.Rebind(`INSERT INTO quantity_changes(id,revision_id,kind,direction,quantity,reason,occurred_date,occurred_at) VALUES(?,?,?,?,?,?,?,?)`), id.New(), rev.ID, q.Kind, q.Direction, q.Quantity, q.Reason, q.Date, q.At); e != nil {
			return e
		}
	}
	return nil
}
func (r *Repository) Cancel(id string, expected int64, reason string) (Submission, error) {
	if err := checkExpectedVersion(expected); err != nil {
		return Submission{}, err
	}
	w := r.w
	var s Submission
	if e := w.GetContext(w.Context, &s, w.Rebind(`SELECT * FROM inspection_submissions WHERE id=?`), id); e != nil {
		if e == sql.ErrNoRows {
			return s, httpx.NotFound("单据不存在")
		}
		return s, e
	}
	if s.Kind != w.Actor.Kind {
		return s, typeForbidden(w.Actor.Kind, s.Kind)
	}
	var group Group
	if s.GroupID != nil {
		var e error
		if group, e = r.group(*s.GroupID); e != nil {
			return s, e
		}
	} else if e := r.checkUngrouped(s.CreatedBy); e != nil {
		return s, e
	}
	if s.State != "ACTIVE" {
		return s, reasonConflict("submission_cancelled")
	}
	if s.Version != expected {
		return s, versionConflict(s.ID, s.Version)
	}
	if strings.TrimSpace(reason) == "" {
		return s, invalid("reason_required", "reason")
	}
	before := s
	s.State = "CANCELLED"
	s.Version++
	s.CancelledBy = &w.Actor.ID
	s.CancelledAt = &w.Time
	s.CancelReason = &reason
	if _, e := w.ExecContext(w.Context, w.Rebind(`UPDATE inspection_submissions SET state=?,version=?,cancelled_by=?,cancelled_at=?,cancel_reason=? WHERE id=? AND version=?`), s.State, s.Version, s.CancelledBy, s.CancelledAt, s.CancelReason, id, expected); e != nil {
		return s, e
	}
	if s.GroupID != nil {
		lot, err := getLot(w.Context, w, group.LotID)
		if err != nil {
			return s, err
		}
		if err := r.submissionChanged(group, lot, true, true, true); err != nil {
			return s, err
		}
	}
	return s, w.Event("cancel", "submission", id, before, s, &reason)
}

// CurrentSet fixes a version collection in one SQL statement. Later corrections
// cannot change the selected immutable contents. Round two adds typed filters.
type SelectedRevision struct {
	SubmissionID string `db:"submission_id"`
	RevisionID   string `db:"revision_id"`
	ContentJSON  string `db:"content_json"`
}

func CurrentSet(ctx context.Context, db store.Reader, groupID string) ([]SelectedRevision, error) {
	out := []SelectedRevision{}
	e := db.SelectContext(ctx, &out, db.Rebind(`SELECT s.id AS submission_id,r.id AS revision_id,r.content_json FROM inspection_submissions s JOIN submission_revisions r ON r.id=s.current_revision_id AND r.submission_id=s.id WHERE s.state='ACTIVE' AND s.operation_group_id=? ORDER BY s.id`), groupID)
	return out, e
}
