package ledger

import (
	"context"
	"fmt"

	"github.com/jmoiron/sqlx"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
	"github.com/myonku/lens-qs-api/internal/store"
)

// prepareDefects is evaluated inside the same write transaction as the revision.
// An older value can be corrected on its original line after its item is retired.
func (r *Repository) prepareDefects(operationID string, baseID *string, base Content, content *Content, path string) (map[string]string, error) {
	w := r.w
	set, err := selectOperationDefects(w.Context, w, operationID)
	if err != nil {
		return nil, err
	}
	var previous Revision
	if baseID != nil {
		revisions := []Revision{{ID: *baseID}}
		if err := attachDefectLabels(w.Context, w, revisions); err != nil {
			return nil, err
		}
		previous = revisions[0]
	}
	previousLines := make(map[int64]Line, len(base.Lines))
	for _, line := range base.Lines {
		previousLines[line.Seq] = line
	}
	active := make(map[string]string, len(set.Items))
	labels := make(map[string]string, len(set.Items))
	for _, item := range set.Items {
		active[item.Code] = item.Label
		labels[item.Code] = item.Label
	}
	for i := range content.Lines {
		line := &content.Lines[i]
		old := previousLines[line.Seq]
		for code, cell := range line.Defects {
			if _, ok := active[code]; ok {
				continue
			}
			if before, wasPresent := old.Defects[code]; wasPresent {
				if !cell.recorded() {
					delete(line.Defects, code)
					continue
				}
				if label, known := previous.DefectLabels[code]; known && before.recorded() {
					labels[code] = label
					continue
				}
			}
			return nil, httpx.Validation("该缺陷项未分配给当前工序，请刷新缺陷列表后重试", map[string]any{
				"reason": "defect_not_assigned", "defect_code": code, "operation_id": operationID,
				"path": fmt.Sprintf("%slines[%d].defects.%s", path, i, code),
			})
		}
		for code := range active {
			if _, ok := line.Defects[code]; !ok {
				line.Defects[code] = Cells{}
			}
		}
	}
	return labels, nil
}

func attachDefectLabels(ctx context.Context, q store.Reader, revisions []Revision) error {
	if len(revisions) == 0 {
		return nil
	}
	ids := make([]string, 0, len(revisions))
	byID := make(map[string]*Revision, len(revisions))
	for i := range revisions {
		r := &revisions[i]
		ids = append(ids, r.ID)
		byID[r.ID] = r
	}
	query, args, err := sqlx.In(`SELECT revision_id,defect_code,label FROM revision_defect_items WHERE revision_id IN (?)`, ids)
	if err != nil {
		return err
	}
	rows, err := q.QueryxContext(ctx, q.Rebind(query), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, code, label string
		if err := rows.Scan(&id, &code, &label); err != nil {
			return err
		}
		rev := byID[id]
		if rev.DefectLabels == nil {
			rev.DefectLabels = make(map[string]string)
		}
		rev.DefectLabels[code] = label
	}
	return rows.Err()
}
