package ledger

import (
	"context"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
	"github.com/myonku/lens-qs-api/internal/pkg/id"
	"github.com/myonku/lens-qs-api/internal/store"
)

type DefectItem struct {
	Code    string `db:"code" json:"code"`
	Label   string `db:"label" json:"label"`
	SortNo  int64  `db:"sort_no" json:"sort_no"`
	Active  bool   `db:"active" json:"active"`
	Legacy  bool   `db:"legacy" json:"legacy"`
	Version int64  `db:"version" json:"version"`
}

type OperationDefects struct {
	OperationID string       `db:"operation_id" json:"operation_id"`
	Version     int64        `db:"version" json:"version"`
	Codes       []string     `json:"defect_codes"`
	Items       []DefectItem `json:"items"`
}

const defectColumns = `code,label,sort_no,active,legacy,version`

func selectDefectItems(ctx context.Context, q store.Reader, includeLegacy bool) ([]DefectItem, error) {
	items := []DefectItem{}
	where := ""
	if !includeLegacy {
		where = " WHERE legacy=0"
	}
	err := q.SelectContext(ctx, &items, `SELECT `+defectColumns+` FROM defect_items`+where+` ORDER BY sort_no,code`)
	return items, err
}

func (h HTTP) defectItems(c *gin.Context) {
	if !query(c, "include_legacy") {
		return
	}
	includeLegacy, ok := boolQuery(c, "include_legacy")
	if !ok {
		return
	}
	h.read(c, func(ctx context.Context, q store.Reader, _ store.Snapshot) (any, error) {
		items, err := selectDefectItems(ctx, q, includeLegacy)
		return gin.H{"items": items, "total": len(items)}, err
	})
}

func (h HTTP) createDefectItem(c *gin.Context) {
	var in struct {
		Label  string  `json:"label"`
		Reason *string `json:"reason"`
	}
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 201, defectWrite, func(r *Repository) (Mutation, error) {
		w := r.w
		label, err := r.defectLabel(in.Label, "")
		if err != nil {
			return Mutation{}, err
		}
		item := DefectItem{Code: id.New(), Label: label, Active: true, Version: 1}
		if err = w.GetContext(w.Context, &item.SortNo, `SELECT COALESCE(MAX(sort_no),0)+1 FROM defect_items`); err != nil {
			return Mutation{}, err
		}
		if _, err = w.ExecContext(w.Context, w.Rebind(`INSERT INTO defect_items(code,label,sort_no,active,legacy,version) VALUES(?,?,?,1,0,1)`), item.Code, label, item.SortNo); err != nil {
			return Mutation{}, err
		}
		return Mutation{Defect: &item}, w.Event("create", "defect_item", item.Code, nil, item, in.Reason)
	}, func(m Mutation) any { return m.Defect })
}

func (r *Repository) defectLabel(value, code string) (string, error) {
	label := strings.TrimSpace(value)
	if label == "" || utf8.RuneCountInString(label) > 120 || strings.ContainsFunc(label, unicode.IsControl) {
		return "", httpx.Validation("缺陷项名称须为 1 至 120 个可见字符", gin.H{"reason": "invalid_defect_label", "path": "label"})
	}
	var exists bool
	w := r.w
	if err := w.GetContext(w.Context, &exists, w.Rebind(`SELECT EXISTS(SELECT 1 FROM defect_items WHERE legacy=0 AND label=? AND code<>?)`), label, code); err != nil {
		return "", err
	}
	if exists {
		return "", httpx.Conflict("缺陷项名称已存在", gin.H{"reason": "defect_label_exists"})
	}
	return label, nil
}

func (r *Repository) editableDefect(code string, expected int64) (DefectItem, error) {
	if err := checkExpectedVersion(expected); err != nil {
		return DefectItem{}, err
	}
	w := r.w
	item, err := readOne[DefectItem](w.Context, w, `SELECT `+defectColumns+` FROM defect_items WHERE code=?`, code)
	if err != nil {
		return DefectItem{}, err
	}
	if item.Legacy {
		return DefectItem{}, httpx.Conflict("旧版缺陷项仅用于历史追溯", gin.H{"reason": "legacy_defect_item"})
	}
	if expected != item.Version {
		return DefectItem{}, versionConflict(code, item.Version)
	}
	return item, nil
}

func (h HTTP) updateDefectItem(c *gin.Context) {
	var in struct {
		Expected int64                  `json:"expected_version"`
		Label    httpx.Optional[string] `json:"label"`
		Active   httpx.Optional[bool]   `json:"active"`
		Reason   *string                `json:"reason"`
	}
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 200, defectWrite, func(r *Repository) (Mutation, error) {
		before, err := r.editableDefect(c.Param("code"), in.Expected)
		if err != nil {
			return Mutation{}, err
		}
		if !in.Label.Set && !in.Active.Set || in.Label.Set && in.Label.Value == nil || in.Active.Set && in.Active.Value == nil {
			return Mutation{}, httpx.BadRequest("请提供有效的缺陷项名称或启用状态")
		}
		item := before
		if in.Label.Set {
			item.Label, err = r.defectLabel(*in.Label.Value, item.Code)
			if err != nil {
				return Mutation{}, err
			}
		}
		if in.Active.Set {
			item.Active = *in.Active.Value
		}
		item.Version++
		w := r.w
		if _, err = w.ExecContext(w.Context, w.Rebind(`UPDATE defect_items SET label=?,active=?,version=? WHERE code=?`), item.Label, store.BoolInt(item.Active), item.Version, item.Code); err != nil {
			return Mutation{}, err
		}
		return Mutation{Defect: &item}, w.Event("update", "defect_item", item.Code, before, item, in.Reason)
	}, func(m Mutation) any { return m.Defect })
}

func (h HTTP) deleteDefectItem(c *gin.Context) {
	var in struct {
		Expected int64   `json:"expected_version"`
		Reason   *string `json:"reason"`
	}
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 200, defectWrite, func(r *Repository) (Mutation, error) {
		item, err := r.editableDefect(c.Param("code"), in.Expected)
		if err != nil {
			return Mutation{}, err
		}
		w := r.w
		var used bool
		if err = w.GetContext(w.Context, &used, w.Rebind(`SELECT EXISTS(SELECT 1 FROM revision_defect_items WHERE defect_code=?)`), item.Code); err != nil {
			return Mutation{}, err
		}
		if used {
			return Mutation{}, httpx.Conflict("该缺陷项已被检验记录引用，请停用该项目", gin.H{"reason": "defect_item_in_use"})
		}
		if _, err = w.ExecContext(w.Context, w.Rebind(`UPDATE operation_defect_configs SET version=version+1
			WHERE operation_id IN (SELECT operation_id FROM operation_defect_items WHERE defect_code=?)`), item.Code); err != nil {
			return Mutation{}, err
		}
		if _, err = w.ExecContext(w.Context, w.Rebind(`DELETE FROM defect_items WHERE code=?`), item.Code); err != nil {
			return Mutation{}, err
		}
		return Mutation{Defect: &item}, w.Event("delete", "defect_item", item.Code, item, nil, in.Reason)
	}, func(m Mutation) any { return m.Defect })
}

func selectOperationDefects(ctx context.Context, q store.Reader, operationID string) (OperationDefects, error) {
	set, err := readOne[OperationDefects](ctx, q, `SELECT o.id AS operation_id,COALESCE(c.version,1) AS version
		FROM dict_items o LEFT JOIN operation_defect_configs c ON c.operation_id=o.id WHERE o.id=? AND o.category='inspection_operation'`, operationID)
	if err != nil {
		return set, err
	}
	items := []DefectItem{}
	err = q.SelectContext(ctx, &items, q.Rebind(`SELECT d.* FROM operation_defect_items m JOIN defect_items d ON d.code=m.defect_code
		WHERE m.operation_id=? ORDER BY d.sort_no,d.code`), operationID)
	set.Codes = make([]string, 0, len(items))
	set.Items = []DefectItem{}
	for _, item := range items {
		set.Codes = append(set.Codes, item.Code)
		if item.Active {
			set.Items = append(set.Items, item)
		}
	}
	return set, err
}

func (h HTTP) operationDefects(c *gin.Context) {
	if !query(c) {
		return
	}
	h.read(c, func(ctx context.Context, q store.Reader, _ store.Snapshot) (any, error) {
		return selectOperationDefects(ctx, q, c.Param("operation_id"))
	})
}

func (h HTTP) updateOperationDefects(c *gin.Context) {
	var in struct {
		Expected int64    `json:"expected_version"`
		Codes    []string `json:"defect_codes"`
		Reason   *string  `json:"reason"`
	}
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 200, defectWrite, func(r *Repository) (Mutation, error) {
		set, err := r.replaceOperationDefects(c.Param("operation_id"), in.Expected, in.Codes, in.Reason)
		return Mutation{OperationDefects: &set}, err
	}, func(m Mutation) any { return m.OperationDefects })
}

func (r *Repository) replaceOperationDefects(operationID string, expected int64, codes []string, reason *string) (OperationDefects, error) {
	if err := checkExpectedVersion(expected); err != nil {
		return OperationDefects{}, err
	}
	w := r.w
	before, err := selectOperationDefects(w.Context, w, operationID)
	if err != nil {
		return OperationDefects{}, err
	}
	if expected != before.Version {
		return OperationDefects{}, versionConflict(operationID, before.Version)
	}
	if codes == nil {
		return OperationDefects{}, httpx.BadRequest("defect_codes 必须为数组")
	}
	catalog, err := selectDefectItems(w.Context, w, false)
	if err != nil {
		return OperationDefects{}, err
	}
	available := make(map[string]bool, len(catalog))
	for _, item := range catalog {
		available[item.Code] = item.Active || slices.Contains(before.Codes, item.Code)
	}
	seen := make(map[string]bool, len(codes))
	for _, code := range codes {
		if !available[code] || seen[code] {
			return OperationDefects{}, httpx.Validation("分配的缺陷项须为有效且不重复的项目", gin.H{"reason": "invalid_defect_assignment", "defect_code": code})
		}
		seen[code] = true
	}
	if _, err = w.ExecContext(w.Context, w.Rebind(`INSERT INTO operation_defect_configs(operation_id,version) VALUES(?,?)
		ON CONFLICT(operation_id) DO UPDATE SET version=excluded.version`), operationID, before.Version+1); err != nil {
		return OperationDefects{}, err
	}
	if _, err = w.ExecContext(w.Context, w.Rebind(`DELETE FROM operation_defect_items WHERE operation_id=?`), operationID); err != nil {
		return OperationDefects{}, err
	}
	for _, code := range codes {
		if _, err = w.ExecContext(w.Context, w.Rebind(`INSERT INTO operation_defect_items(operation_id,defect_code) VALUES(?,?)`), operationID, code); err != nil {
			return OperationDefects{}, err
		}
	}
	after, err := selectOperationDefects(w.Context, w, operationID)
	if err != nil {
		return OperationDefects{}, err
	}
	return after, w.Event("update", "operation_defects", operationID, before, after, reason)
}
