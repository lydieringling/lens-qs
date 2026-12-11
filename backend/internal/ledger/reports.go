package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/myonku/lens-qs-api/internal/middleware"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
	"github.com/myonku/lens-qs-api/internal/store"
)

type DifferenceEntry struct {
	Path string `json:"path"`
	Old  any    `json:"old"`
	New  any    `json:"new"`
}

func compare(path string, a, b any, out *[]DifferenceEntry) {
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok && bok {
		keys := map[string]bool{}
		for k := range am {
			keys[k] = true
		}
		for k := range bm {
			keys[k] = true
		}
		names := []string{}
		for k := range keys {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			p := k
			if path != "" {
				p = path + "." + k
			}
			compare(p, am[k], bm[k], out)
		}
		return
	}
	ar, _ := json.Marshal(a)
	br, _ := json.Marshal(b)
	if string(ar) != string(br) {
		*out = append(*out, DifferenceEntry{path, a, b})
	}
}
func (h HTTP) diff(c *gin.Context) {
	if !query(c, "from", "to") {
		return
	}
	if c.Query("from") == "" || c.Query("to") == "" {
		httpx.Fail(c, httpx.BadRequest("两个版本 ID 必填"))
		return
	}
	h.read(c, func(ctx context.Context, q store.Reader, _ store.Snapshot) (any, error) {
		values := []map[string]any{}
		for _, id := range []string{c.Query("from"), c.Query("to")} {
			row, e := readOne[revisionRow](ctx, q, `SELECT `+revisionColumns+` FROM submission_revisions WHERE id=? AND submission_id=?`, id, c.Param("id"))
			if e != nil {
				return nil, e
			}
			var value map[string]any
			decoder := json.NewDecoder(strings.NewReader(row.Content))
			decoder.UseNumber()
			if e = decoder.Decode(&value); e != nil {
				return nil, e
			}
			values = append(values, value)
		}
		out := []DifferenceEntry{}
		a, b := values[0], values[1]
		al, _ := a["lines"].([]any)
		bl, _ := b["lines"].([]any)
		delete(a, "lines")
		delete(b, "lines")
		compare("", a, b, &out)
		lineMap := func(lines []any) map[string]any {
			m := map[string]any{}
			for _, line := range lines {
				v := line.(map[string]any)
				m[fmt.Sprint(v["seq"])] = v
			}
			return m
		}
		am, bm := lineMap(al), lineMap(bl)
		keys := map[string]bool{}
		for k := range am {
			keys[k] = true
		}
		for k := range bm {
			keys[k] = true
		}
		seqs := []string{}
		for k := range keys {
			seqs = append(seqs, k)
		}
		sort.Slice(seqs, func(i, j int) bool {
			a, _ := strconv.ParseInt(seqs[i], 10, 64)
			b, _ := strconv.ParseInt(seqs[j], 10, 64)
			return a < b
		})
		for _, seq := range seqs {
			compare("lines[seq="+seq+"]", am[seq], bm[seq], &out)
		}
		return gin.H{"from_revision_id": c.Query("from"), "to_revision_id": c.Query("to"), "changes": out}, nil
	})
}

type domainEvent struct {
	Entity   string  `db:"entity"`
	EntityID string  `db:"entity_id"`
	After    *string `db:"after_json"`
}

type ReportGroup struct {
	Group       Group       `json:"group"`
	Submissions []Detail    `json:"submissions"`
	Progress    Progress    `json:"progress"`
	Completion  *Completion `json:"completion,omitempty"`
	Subtotal    Aggregate   `json:"subtotal"`
}

type orderBatchReport struct {
	Lot    *ProductLot   `json:"product_lot"`
	Groups []ReportGroup `json:"groups"`
}

func (h HTTP) productReport(c *gin.Context) {
	h.inspectionReport(c, false)
}

func (h HTTP) registrationReport(c *gin.Context) {
	h.inspectionReport(c, true)
}

func (h HTTP) inspectionReport(c *gin.Context, byForm bool) {
	if !query(c, "inspection_kind", "as_of", "through_event_id") {
		return
	}
	kind := c.DefaultQuery("inspection_kind", "NORMAL")
	if kind != "NORMAL" && kind != "SAMPLING" && kind != "ALL" {
		httpx.Fail(c, httpx.BadRequest("非法 inspection_kind"))
		return
	}
	at := c.Query("as_of")
	if c.Request.URL.Query().Has("as_of") {
		a := &at
		if err := eventDate(new(*string), &a, "as_of"); err != nil {
			httpx.Fail(c, err)
			return
		}
		at = *a
	}
	through := int64(0)
	if c.Request.URL.Query().Has("through_event_id") {
		var err error
		through, err = strconv.ParseInt(c.Query("through_event_id"), 10, 64)
		if err != nil || through < 1 || at == "" {
			httpx.Fail(c, httpx.BadRequest("事件上界需要有效 as_of 和正整数"))
			return
		}
	}
	h.read(c, func(ctx context.Context, q store.Reader, s store.Snapshot) (any, error) {
		if at > s.AsofTime {
			return nil, invalid("future_as_of", "as_of")
		}
		formID, batchID := c.Param("id"), ""
		if byForm {
			if _, err := getRegistration(ctx, q, formID); err != nil {
				return nil, err
			}
		} else {
			batchID = formID
			lot, err := getLot(ctx, q, batchID)
			if err != nil {
				return nil, err
			}
			formID = lot.RegistrationID
		}
		cutoff := at
		if cutoff == "" {
			cutoff = s.AsofTime
		}
		if s.HistoryStartedAt == nil || cutoff < *s.HistoryStartedAt {
			return nil, httpx.Validation("历史不可还原", gin.H{"reason": "history_unavailable", "history_started_at": s.HistoryStartedAt})
		}
		boundary := through
		if boundary > 0 {
			if err := store.Boundary(ctx, q, boundary, cutoff); err != nil {
				return nil, err
			}
		} else if err := q.GetContext(ctx, &boundary, q.Rebind(`SELECT COALESCE(MAX(last_event_id),0)
			FROM event_transactions WHERE domain=1 AND created_at<=?`), cutoff); err != nil {
			return nil, err
		}
		return replayInspectionReport(ctx, q, formID, batchID, kind, cutoff, boundary, s.HistoryStartedAt)
	})
}

func replayInspectionReport(ctx context.Context, q store.Reader, formID, batchID, kind, cutoff string, boundary int64, started *string) (gin.H, error) {
	scope := "p.form_registration_id=?"
	args := []any{formID}
	if batchID != "" {
		scope += " AND p.id=?"
		args = append(args, batchID)
	}
	query := `WITH scoped_batches AS (SELECT p.id FROM product_lots p WHERE ` + scope + `),
		scoped_groups AS (SELECT g.id FROM operation_groups g JOIN scoped_batches b ON b.id=g.product_lot_id)
		SELECT e.entity,e.entity_id,e.after_json FROM business_events e JOIN event_transactions t ON t.id=e.transaction_id
		WHERE t.domain=1 AND e.event_id<=? AND e.created_at<=? AND (
			(e.entity='form_registration' AND e.entity_id=?) OR
			(e.entity='order_batch' AND e.entity_id IN (SELECT id FROM scoped_batches)) OR
			(e.entity='operation_group' AND e.entity_id IN (SELECT id FROM scoped_groups)) OR
			(e.entity='submission' AND e.entity_id IN (
				SELECT s.id FROM inspection_submissions s JOIN scoped_groups g ON g.id=s.operation_group_id
			))
		) ORDER BY e.event_id`
	events := []domainEvent{}
	args = append(args, boundary, cutoff, formID)
	if err := q.SelectContext(ctx, &events, q.Rebind(query), args...); err != nil {
		return nil, err
	}
	var form *FormRegistration
	batches := map[string]*orderBatchReport{}
	groups := map[string]Group{}
	subs := map[string]Submission{}
	for _, event := range events {
		if event.After == nil {
			continue
		}
		var target any
		switch event.Entity {
		case "form_registration":
			form = &FormRegistration{}
			target = form
		case "order_batch":
			lot := &ProductLot{}
			batches[event.EntityID] = &orderBatchReport{Lot: lot, Groups: []ReportGroup{}}
			target = lot
		case "operation_group":
			var group Group
			if err := json.Unmarshal([]byte(*event.After), &group); err != nil {
				return nil, err
			}
			if kind == "ALL" || group.Kind == kind {
				groups[group.ID] = group
			}
		case "submission":
			var sub Submission
			if err := json.Unmarshal([]byte(*event.After), &sub); err != nil {
				return nil, err
			}
			if kind == "ALL" || sub.Kind == kind {
				subs[sub.ID] = sub
			}
		}
		if target != nil {
			if err := json.Unmarshal([]byte(*event.After), target); err != nil {
				return nil, err
			}
		}
	}
	if form == nil {
		return nil, httpx.NotFound("该时点表单登记不存在")
	}
	if batchID != "" && batches[batchID] == nil {
		return nil, httpx.NotFound("该时点订单批次不存在")
	}
	orderedBatches := make([]*orderBatchReport, 0, len(batches))
	for _, batch := range batches {
		batch.Lot.registrationSample = form.registrationSample
		orderedBatches = append(orderedBatches, batch)
	}
	sort.Slice(orderedBatches, func(i, j int) bool {
		a, b := orderedBatches[i].Lot.OrderBatchNo, orderedBatches[j].Lot.OrderBatchNo
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		return a < b
	})
	orderedGroups := make([]Group, 0, len(groups))
	lotsByGroup := make(map[string]*ProductLot, len(groups))
	for _, group := range groups {
		batch := batches[group.LotID]
		if batch == nil {
			return nil, fmt.Errorf("missing order batch event for group %s", group.ID)
		}
		lotsByGroup[group.ID] = batch.Lot
		orderedGroups = append(orderedGroups, group)
	}
	sort.Slice(orderedGroups, func(i, j int) bool {
		a, b := orderedGroups[i], orderedGroups[j]
		if a.OperationCode != b.OperationCode {
			return a.OperationCode < b.OperationCode
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.ID < b.ID
	})
	selected := make([]Submission, 0, len(subs))
	for _, sub := range subs {
		if sub.GroupID != nil {
			selected = append(selected, sub)
		}
	}
	sort.Slice(selected, func(i, j int) bool {
		a, b := selected[i], selected[j]
		if a.CreatedAt != b.CreatedAt {
			return a.CreatedAt > b.CreatedAt
		}
		return a.ID > b.ID
	})
	ds, err := details(ctx, q, selected, snapshotNow(cutoff), lotsByGroup)
	if err != nil {
		return nil, err
	}
	byGroup := map[string][]Detail{}
	for _, detail := range ds {
		id := *detail.Submission.GroupID
		byGroup[id] = append(byGroup[id], detail)
	}
	included := []string{}
	type operationKind struct{ id, kind string }
	formRows := map[operationKind][]statRow{}
	bucketOrder := []operationKind{}
	for _, group := range orderedGroups {
		items := byGroup[group.ID]
		if items == nil {
			items = []Detail{}
		}
		progress := Progress{Registered: len(items)}
		rows := []statRow{}
		for _, detail := range items {
			if detail.Submission.State == "CANCELLED" {
				progress.Cancelled++
				continue
			}
			progress.Active++
			if !detail.Derived.Complete {
				progress.Incomplete++
			}
			counts := detail.Revision.Content.Counts
			rows = append(rows, statRow{Total: counts.Total, Qualified: counts.Qualified, Defect: counts.Defect})
			included = append(included, detail.Revision.ID)
		}
		subtotal, err := aggregateRows(rows, map[string]*string{"operation_id": &group.OperationID, "inspection_kind": &group.Kind})
		if err != nil {
			return nil, err
		}
		batch := batches[group.LotID]
		batch.Groups = append(batch.Groups, ReportGroup{Group: group, Submissions: items, Progress: progress, Subtotal: subtotal})
		if batchID == "" {
			key := operationKind{group.OperationID, group.Kind}
			if _, seen := formRows[key]; !seen {
				bucketOrder = append(bucketOrder, key)
			}
			formRows[key] = append(formRows[key], rows...)
		}
	}
	if kind != "SAMPLING" {
		for _, batch := range orderedBatches {
			if err := reportCompletion(ctx, q, batch); err != nil {
				return nil, err
			}
		}
	}
	sort.Strings(included)
	result := gin.H{
		"form_registration": form, "as_of": cutoff, "through_event_id": boundary, "history_started_at": started,
		"included_revision_ids": included, "notes": []string{"各工序及检验类型独立汇总"},
	}
	if batchID != "" {
		result["product_lot"] = batches[batchID].Lot
		result["groups"] = batches[batchID].Groups
		return result, nil
	}
	summary := make([]Aggregate, 0, len(bucketOrder))
	for _, key := range bucketOrder {
		subtotal, err := aggregateRows(formRows[key], map[string]*string{"operation_id": &key.id, "inspection_kind": &key.kind})
		if err != nil {
			return nil, err
		}
		summary = append(summary, subtotal)
	}
	result["order_batches"] = orderedBatches
	result["summary"] = summary
	return result, nil
}

func reportCompletion(ctx context.Context, q store.Reader, batch *orderBatchReport) error {
	hasNormal := false
	for _, entry := range batch.Groups {
		if entry.Group.Kind == "NORMAL" {
			hasNormal = true
			break
		}
	}
	if !hasNormal {
		return nil
	}
	// Route steps are pinned before the order batch's first normal group.
	route, err := loadRouteSteps(ctx, q, *batch.Lot)
	if err != nil {
		return err
	}
	for _, entry := range batch.Groups {
		if entry.Group.Kind != "NORMAL" {
			continue
		}
		if step := route.find(entry.Group.OperationID); step != nil {
			step.group = entry.Group
			for _, detail := range entry.Submissions {
				if detail.Submission.State == "ACTIVE" {
					counts := detail.Revision.Content.Counts
					step.quantities.add(nullableQuantity(counts.Total), nullableQuantity(counts.Qualified))
				}
			}
		}
	}
	for i := range batch.Groups {
		entry := &batch.Groups[i]
		entry.Completion = route.completion(entry.Group)
	}
	return nil
}

func nullableQuantity(value *int64) sql.NullInt64 {
	if value == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *value, Valid: true}
}

func (h HTTP) operationReport(c *gin.Context) {
	if !query(c, "from", "to", "date_basis", "product_lot_id", "order_batch_id", "order_batch_no", "form_registration_id", "shared_form_no", "inspection_kind", "page", "page_size") {
		return
	}
	if !c.Request.URL.Query().Has("from") || !c.Request.URL.Query().Has("to") {
		httpx.Fail(c, httpx.BadRequest("from/to 两端必填"))
		return
	}
	v := cloneValues(c.Request.URL.Query())
	v.Set("operation_id", c.Param("id"))
	if !v.Has("inspection_kind") {
		v.Set("inspection_kind", "NORMAL")
	}
	f, e := ParseFilter(v, false)
	if e != nil {
		httpx.Fail(c, e)
		return
	}
	h.read(c, func(ctx context.Context, q store.Reader, s store.Snapshot) (any, error) {
		var op struct {
			ID    string `db:"id" json:"id"`
			Code  string `db:"code" json:"code"`
			Label string `db:"label" json:"label"`
		}
		e := q.GetContext(ctx, &op, q.Rebind(`SELECT id,code,label FROM dict_items WHERE id=? AND category='inspection_operation'`), c.Param("id"))
		if e == sql.ErrNoRows {
			return nil, httpx.NotFound("工序不存在")
		}
		if e != nil {
			return nil, e
		}
		l, e := list(ctx, q, f, snapshotTime(s))
		if e != nil {
			return nil, e
		}
		sf := f
		sf.Stats = true
		sf.Page = 1
		sf.Size = 100000000
		by, _ := groupBy("form_registration_id,order_batch_id,inspection_kind", sf.Kind == "ALL")
		summary, e := summary(ctx, q, sf, s, by)
		if e != nil {
			return nil, e
		}
		if l.Unknown > 0 {
			var cancelled int
			where, args := f.where(true)
			if err := q.GetContext(ctx, &cancelled, q.Rebind(`SELECT COUNT(*)`+joined+where+
				` AND r.paper_inspected_day IS NULL AND s.state='CANCELLED'`), args...); err != nil {
				return nil, err
			}
			summary.Notes = append(summary.Notes, fmt.Sprintf("业务检验日未知的单据中，有效 %d 张，已取消 %d 张", l.Unknown-cancelled, cancelled))
		}
		rangeSummary := gin.H{"groups": summary.Groups, "included_revision_ids": summary.Included, "notes": summary.Notes}
		if summary.Total != nil {
			rangeSummary["total"] = summary.Total
		} else {
			rangeSummary["totals"] = summary.Totals
		}
		where, args := f.where(false)
		var counts struct {
			Active     int `db:"active"`
			Cancelled  int `db:"cancelled"`
			Incomplete int `db:"incomplete"`
		}
		e = q.GetContext(ctx, &counts, q.Rebind(`SELECT COALESCE(SUM(CASE WHEN s.state='ACTIVE' THEN 1 ELSE 0 END),0) active,COALESCE(SUM(CASE WHEN s.state='CANCELLED' THEN 1 ELSE 0 END),0) cancelled,COALESCE(SUM(CASE WHEN s.state='ACTIVE' AND `+currentCompletenessSQL+`=0 THEN 1 ELSE 0 END),0) incomplete`+joined+where), args...)
		if e != nil {
			return nil, e
		}
		type listing struct {
			Detail
			LotID          string `json:"product_lot_id"`
			OrderBatchID   string `json:"order_batch_id"`
			OrderBatchNo   string `json:"order_batch_no"`
			RegistrationID string `json:"form_registration_id"`
			Shared         string `json:"shared_form_no"`
			Identity       string `json:"sample_identity"`
			RevisionID     string `json:"listing_revision_id"`
		}
		items := []listing{}
		for _, d := range l.Items {
			lot := d.Lot
			items = append(items, listing{d, lot.ID, lot.ID, lot.OrderBatchNo, lot.RegistrationID, lot.SharedFormNo, lot.SampleIdentity, d.Revision.ID})
		}
		return gin.H{"operation": op, "items": items, "total": l.Total, "page": l.Page, "page_size": l.Size, "summary": rangeSummary, "active_count": counts.Active, "cancelled_count": counts.Cancelled, "incomplete_count": counts.Incomplete, "unknown_day_count": l.Unknown, "date_basis": f.Basis, "from": v.Get("from"), "to": v.Get("to"), "as_of": s.AsofTime, "through_event_id": s.AsofEventID}, nil
	})
}

type evidenceJSON []byte

func (j *evidenceJSON) Scan(v any) error {
	switch x := v.(type) {
	case nil:
		*j = []byte("null")
	case string:
		*j = []byte(x)
	case []byte:
		*j = append((*j)[:0], x...)
	default:
		return fmt.Errorf("invalid evidence JSON type")
	}
	return nil
}
func (j evidenceJSON) MarshalJSON() ([]byte, error) {
	if len(j) == 0 {
		return []byte("null"), nil
	}
	return []byte(j), nil
}

type AuditEntry struct {
	ID          int64        `db:"event_id" json:"event_id"`
	Transaction string       `db:"transaction_id" json:"transaction_id"`
	Actor       string       `db:"actor_id" json:"actor_id"`
	Name        string       `db:"actor_name" json:"actor_name"`
	Action      string       `db:"action" json:"action"`
	Entity      string       `db:"entity" json:"entity"`
	EntityID    string       `db:"entity_id" json:"entity_id"`
	Before      evidenceJSON `db:"before_json" json:"before"`
	After       evidenceJSON `db:"after_json" json:"after"`
	Reason      *string      `db:"reason" json:"reason"`
	Time        string       `db:"created_at" json:"created_at"`
}

func (h HTTP) audit(c *gin.Context) {
	if !query(c, "entity", "entity_id", "actor_id", "from", "to", "page", "page_size") {
		return
	}
	page, size, e := httpx.Pagination(c)
	if e != nil {
		httpx.Fail(c, e)
		return
	}
	entities := map[string]bool{"form_registration": true, "order_batch": true, "product_lot": true, "operation_group": true, "submission": true, "pass_rate_target": true, "person_candidate": true, "defect_item": true, "operation_defects": true, "user": true, "dict_item": true, "sample_cache": true, "auth": true}
	if c.Request.URL.Query().Has("entity") && !entities[c.Query("entity")] {
		httpx.Fail(c, httpx.BadRequest("非法 entity"))
		return
	}
	admin := middleware.IsAdmin(c)
	if !admin && c.Query("entity") == "person_candidate" {
		httpx.Fail(c, httpx.Forbidden("仅管理员可查看人员候选审计"))
		return
	}
	v := cloneValues(c.Request.URL.Query())
	v.Set("date_basis", "created_at")
	if _, e = ParseFilter(v, false); e != nil {
		httpx.Fail(c, e)
		return
	}
	h.read(c, func(ctx context.Context, q store.Reader, _ store.Snapshot) (any, error) {
		where := " WHERE 1=1"
		if !admin {
			where += " AND entity<>'person_candidate'"
		}
		args := []any{}
		for _, key := range []string{"entity", "entity_id", "actor_id"} {
			if v.Has(key) {
				where += " AND " + key + "=?"
				args = append(args, v.Get(key))
			}
		}
		if v.Has("from") {
			where += " AND created_at>=?"
			args = append(args, v.Get("from"))
		}
		if v.Has("to") {
			where += " AND created_at<?"
			args = append(args, v.Get("to"))
		}
		var total int
		if e := q.GetContext(ctx, &total, q.Rebind(`SELECT COUNT(*) FROM business_events`+where), args...); e != nil {
			return nil, e
		}
		items := []AuditEntry{}
		args = append(args, size, (page-1)*size)
		e := q.SelectContext(ctx, &items, q.Rebind(`SELECT event_id,transaction_id,actor_id,actor_name,action,entity,entity_id,COALESCE(before_json,'null') before_json,COALESCE(after_json,'null') after_json,reason,created_at FROM business_events`+where+` ORDER BY event_id DESC LIMIT ? OFFSET ?`), args...)
		return httpx.NewPage(items, total, page, size), e
	})
}
func (h HTTP) saveActions(c *gin.Context) {
	scope := []string{"product_lot_id", "order_batch_id", "order_batch_no", "form_registration_id", "shared_form_no", "operation_id"}
	if !query(c, append(scope, "metric", "by", "from", "to", "inspection_kind", "saved_by", "page", "page_size")...) {
		return
	}
	if c.DefaultQuery("by", "saved_by") != "saved_by" {
		httpx.Fail(c, httpx.BadRequest("非法 by"))
		return
	}
	if !c.Request.URL.Query().Has("from") || !c.Request.URL.Query().Has("to") {
		httpx.Fail(c, httpx.BadRequest("from/to 必填"))
		return
	}
	v := cloneValues(c.Request.URL.Query())
	v.Set("date_basis", "created_at")
	f, e := ParseFilter(v, true)
	if e != nil {
		httpx.Fail(c, e)
		return
	}
	h.read(c, func(ctx context.Context, q store.Reader, s store.Snapshot) (any, error) {
		where := ` WHERE e.action='content_saved' AND e.entity='submission' AND e.created_at>=? AND e.created_at<?`
		args := []any{v.Get("from"), v.Get("to")}
		if v.Has("saved_by") {
			where += ` AND e.actor_id=?`
			args = append(args, v.Get("saved_by"))
		}
		events := []struct {
			Actor string `db:"actor_id"`
			After string `db:"after_json"`
		}{}
		if e := q.SelectContext(ctx, &events, q.Rebind(`SELECT e.actor_id,e.after_json FROM business_events e JOIN event_transactions t ON t.id=e.transaction_id AND t.domain=1`+where), args...); e != nil {
			return nil, e
		}
		var conditions []string
		var groupArgs []any
		for _, name := range scope {
			if v.Has(name) {
				conditions = append(conditions, filterColumns[name]+"=?")
				groupArgs = append(groupArgs, v.Get(name))
			}
		}
		matchingGroups := map[string]bool{}
		if len(conditions) > 0 {
			var ids []string
			query := `SELECT g.id FROM operation_groups g JOIN product_lots p ON p.id=g.product_lot_id
				JOIN form_registrations f ON f.id=p.form_registration_id WHERE ` + strings.Join(conditions, " AND ")
			if err := q.SelectContext(ctx, &ids, q.Rebind(query), groupArgs...); err != nil {
				return nil, err
			}
			for _, id := range ids {
				matchingGroups[id] = true
			}
		}
		type workloadItem struct {
			SavedBy  string `json:"saved_by"`
			Kind     string `json:"inspection_kind"`
			Count    int    `json:"save_count"`
			Distinct int    `json:"distinct_submission_count"`
		}
		buckets := map[string]*workloadItem{}
		sets := map[string]map[string]bool{}
		for _, ev := range events {
			var sub Submission
			if e := json.Unmarshal([]byte(ev.After), &sub); e != nil {
				return nil, e
			}
			if f.Kind != "ALL" && sub.Kind != f.Kind {
				continue
			}
			if len(conditions) > 0 && (sub.GroupID == nil || !matchingGroups[*sub.GroupID]) {
				continue
			}
			key := ev.Actor + "\x00" + sub.Kind
			if buckets[key] == nil {
				buckets[key] = &workloadItem{SavedBy: ev.Actor, Kind: sub.Kind}
				sets[key] = map[string]bool{}
			}
			buckets[key].Count++
			sets[key][sub.ID] = true
		}
		keys := []string{}
		for k := range buckets {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		items := []workloadItem{}
		start := (f.Page - 1) * f.Size
		for i := start; i < len(keys) && i < start+f.Size; i++ {
			k := keys[i]
			buckets[k].Distinct = len(sets[k])
			items = append(items, *buckets[k])
		}
		return gin.H{"metric": "save_actions", "by": "saved_by", "items": items, "total": len(keys), "page": f.Page, "page_size": f.Size, "as_of": s.AsofTime, "through_event_id": s.AsofEventID}, nil
	})
}
