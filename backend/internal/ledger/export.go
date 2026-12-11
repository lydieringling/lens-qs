package ledger

import (
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
	"github.com/myonku/lens-qs-api/internal/store"
	"github.com/xuri/excelize/v2"
)

type exportRecord struct {
	OperationID    string  `db:"operation_id"`
	OperationLabel string  `db:"operation_label"`
	Kind           string  `db:"inspection_kind"`
	FormID         string  `db:"form_id"`
	FormNo         string  `db:"form_no"`
	SampleIdentity string  `db:"sample_identity"`
	OrderBatchID   string  `db:"order_batch_id"`
	OrderBatchNo   *string `db:"order_batch_no"`
	BatchNo        *string `db:"batch_no"`
	BatchNoSource  string  `db:"batch_no_source"`
	ContentJSON    string  `db:"content_json"`
}

func (h HTTP) exportSubmissions(c *gin.Context) {
	if !query(c, append(FilterNames(false), "page", "page_size", "all", "-all")...) {
		return
	}
	values := c.Request.URL.Query()
	if values.Has("all") && values.Has("-all") {
		httpx.Fail(c, httpx.BadRequest("重复指定全量导出参数"))
		return
	}
	all := false
	for _, key := range []string{"all", "-all"} {
		if !values.Has(key) {
			continue
		}
		switch values.Get(key) {
		case "", "true":
			all = true
		case "false":
		default:
			httpx.Fail(c, httpx.BadRequest("布尔参数只能 true/false", map[string]string{"parameter": key}))
			return
		}
	}
	if all {
		values.Del("page")
		values.Del("page_size")
	}
	f, err := ParseFilter(values, false)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	var records []exportRecord
	var defects []DefectItem
	ctx := c.Request.Context()
	_, err = store.ReadView(ctx, h.DB, func(q store.Reader, _ store.Snapshot) error {
		where, args := f.where(false)
		order := submissionOrder
		if !all {
			order = submissionPageOrder
			args = append(args, f.Size, (f.Page-1)*f.Size)
		}
		if e := q.SelectContext(ctx, &records, q.Rebind(`SELECT COALESCE(g.operation_id,'') operation_id,
			COALESCE(g.operation_label,'未归组') operation_label, s.inspection_kind,
			COALESCE(f.id,'') form_id, COALESCE(f.shared_form_no,'') form_no,
			COALESCE(t.drawing_no,'') sample_identity, COALESCE(p.id,'') order_batch_id,
			p.order_batch_no, s.batch_no, s.batch_no_source, r.content_json`+joined+where+order), args...); e != nil || len(records) == 0 {
			return e
		}
		return q.SelectContext(ctx, &defects, q.Rebind(`SELECT `+defectColumns+` FROM defect_items WHERE active=1 OR code IN (
			SELECT v.defect_code FROM (SELECT r.id`+joined+where+order+`) selected JOIN revision_line_defects v ON v.revision_id=selected.id
		) ORDER BY sort_no,code`), args...)
	})
	if err != nil {
		httpx.Fail(c, store.StorageError(err))
		return
	}
	book, err := submissionWorkbook(records, defects)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	defer book.Close()
	data, err := book.WriteToBuffer()
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.Header("Content-Disposition", `attachment; filename="submissions.xlsx"`)
	c.Data(200, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", data.Bytes())
}

func submissionWorkbook(records []exportRecord, defects []DefectItem) (*excelize.File, error) {
	book := excelize.NewFile()
	if err := fillSubmissionWorkbook(book, records, defects); err != nil {
		book.Close()
		return nil, err
	}
	return book, nil
}

func groupExportRecords(records []exportRecord, key func(exportRecord) string) [][]exportRecord {
	var groups [][]exportRecord
	indexes := make(map[string]int)
	for _, record := range records {
		value := key(record)
		i, found := indexes[value]
		if !found {
			i = len(groups)
			indexes[value] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], record)
	}
	return groups
}

func fillSubmissionWorkbook(book *excelize.File, records []exportRecord, defects []DefectItem) error {
	if len(records) == 0 {
		return book.SetSheetName("Sheet1", "无匹配数据")
	}
	headers := []string{"订单批次号", "样品型号", "检验时间", "检验总数", "合格品", "不合格品"}
	labelCounts := make(map[string]int, len(defects))
	for _, defect := range defects {
		labelCounts[defect.Label]++
	}
	for _, defect := range defects {
		label := defect.Label
		if defect.Legacy && labelCounts[label] > 1 {
			label += "（旧版）"
		}
		headers = append(headers, label)
	}
	headers = append(headers, "检验类型", "批次号来源", "备注")
	lastCol, err := excelize.ColumnNumberToName(len(headers))
	if err != nil {
		return err
	}
	alignment := &excelize.Alignment{Horizontal: "center", Vertical: "center"}
	headerStyle, err := book.NewStyle(&excelize.Style{
		Alignment: alignment,
		Font:      &excelize.Font{Color: "173619", Bold: true},
		Fill:      excelize.Fill{Type: "pattern", Color: []string{"75BD42"}, Pattern: 1},
	})
	if err != nil {
		return err
	}
	summaryStyle, err := book.NewStyle(&excelize.Style{
		Alignment: alignment,
		Fill:      excelize.Fill{Type: "pattern", Color: []string{"C9E4B4"}, Pattern: 1},
	})
	if err != nil {
		return err
	}
	detailStyle, err := book.NewStyle(&excelize.Style{Alignment: alignment})
	if err != nil {
		return err
	}
	groups := groupExportRecords(records, func(record exportRecord) string { return record.OperationID })
	used := map[string]bool{}
	for i, group := range groups {
		sheet := exportSheetName(group[0].OperationLabel, used)
		var err error
		if i == 0 {
			err = book.SetSheetName("Sheet1", sheet)
		} else {
			_, err = book.NewSheet(sheet)
		}
		if err != nil {
			return err
		}
		for col, header := range headers {
			name, err := excelize.ColumnNumberToName(col + 1)
			if err != nil {
				return err
			}
			width := max(12, 2*utf8.RuneCountInString(header)+3)
			switch name {
			case "B":
				width = max(width, 26)
			case "C":
				width = max(width, 24)
			case lastCol:
				width = max(width, 36)
			}
			if err := book.SetColWidth(sheet, name, name, float64(width)); err != nil {
				return err
			}
		}
		row := 1
		writeRow := func(values any, style int) error {
			start := fmt.Sprintf("A%d", row)
			if err := book.SetSheetRow(sheet, start, values); err != nil {
				return err
			}
			if err := book.SetCellStyle(sheet, start, fmt.Sprintf("%s%d", lastCol, row), style); err != nil {
				return err
			}
			row++
			return nil
		}
		writeHeader := func(label string) error {
			headers[0] = label
			return writeRow(&headers, headerStyle)
		}
		writeDataRow := func(identity []any, contents []Content, kind, source, remark string, style int) error {
			counts, err := AggregateCounts(contents)
			if err != nil {
				return err
			}
			defectCounts, err := exportDefectCounts(contents, defects)
			if err != nil {
				return err
			}
			values := append(identity, cellQuantity(counts.Total.Value), cellQuantity(counts.Qualified.Value), cellQuantity(counts.Defect.Value))
			values = append(values, defectCounts...)
			values = append(values, kind, source, remark)
			return writeRow(&values, style)
		}
		writeSummary := func(label, number, model string, contents []Content) error {
			if err := writeHeader(label); err != nil {
				return err
			}
			return writeDataRow([]any{number, model, "-"}, contents, "", "", "", summaryStyle)
		}
		writeDetails := func(batch []exportRecord, contents []Content) error {
			if err := writeHeader("填报批次"); err != nil {
				return err
			}
			for j, record := range batch {
				content := contents[j]
				model := record.SampleIdentity
				if model == "" {
					model = cellText(content.SampleRaw)
				}
				inspected := content.InspectedAt
				if inspected == nil {
					inspected = content.InspectedDate
				}
				source := "历史"
				if record.BatchNoSource == "AUTO" {
					source = "自动"
				}
				kind := "正常检验"
				if record.Kind == "SAMPLING" {
					kind = "抽检"
				}
				identity := []any{cellText(record.BatchNo), model, cellText(inspected)}
				if err := writeDataRow(identity, contents[j:j+1], kind, source, cellText(content.Remark), detailStyle); err != nil {
					return err
				}
			}
			return nil
		}
		forms := groupExportRecords(group, func(record exportRecord) string { return record.FormID })
		for formIndex, form := range forms {
			if formIndex > 0 {
				row++
			}
			batches := groupExportRecords(form, func(record exportRecord) string { return record.OrderBatchID })
			contents := make([]Content, 0, len(form))
			for _, batch := range batches {
				for _, record := range batch {
					rev, err := (revisionRow{Content: record.ContentJSON}).revision()
					if err != nil {
						return err
					}
					contents = append(contents, rev.Content)
				}
			}
			formNo, model := form[0].FormNo, form[0].SampleIdentity
			if form[0].FormID == "" {
				formNo, model = "总计", "-"
			}
			if err := writeSummary("表单号", formNo, model, contents); err != nil {
				return err
			}
			offset := 0
			for _, batch := range batches {
				batchContents := contents[offset : offset+len(batch)]
				offset += len(batch)
				if batch[0].OrderBatchID != "" {
					if err := writeSummary("订单批次号", cellText(batch[0].OrderBatchNo), model, batchContents); err != nil {
						return err
					}
				}
				if err := writeDetails(batch, batchContents); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// exportDefectCounts sums recorded values across all three surfaces.
// A category without any recorded value is left blank, including for old revisions.
func exportDefectCounts(contents []Content, defects []DefectItem) ([]any, error) {
	values := make([]any, len(defects))
	for i, defect := range defects {
		var sum int64
		recorded := false
		for _, content := range contents {
			for _, line := range content.Lines {
				cell := line.Defects[defect.Code]
				for _, count := range []*int64{cell.Concave, cell.Convex, cell.Both} {
					if count == nil {
						continue
					}
					var err error
					sum, err = Add(sum, *count)
					if err != nil {
						return nil, err
					}
					recorded = true
				}
			}
		}
		if recorded {
			values[i] = sum
		}
	}
	return values, nil
}

func cellText(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func cellQuantity(n *int64) any {
	if n == nil {
		return nil
	}
	return *n
}

func exportSheetName(label string, used map[string]bool) string {
	label = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`[]:*?/\`, r) {
			return '_'
		}
		return r
	}, label)
	label = strings.Trim(strings.TrimSpace(label), "'")
	if label == "" || strings.EqualFold(label, "History") {
		label = "工序"
	}
	for i := 1; ; i++ {
		suffix := ""
		if i > 1 {
			suffix = fmt.Sprintf(" (%d)", i)
		}
		base := label
		for len(utf16.Encode([]rune(base)))+len(suffix) > 31 {
			runes := []rune(base)
			base = string(runes[:len(runes)-1])
		}
		name := strings.TrimRight(base, "'") + suffix
		key := strings.ToLower(name)
		if !used[key] {
			used[key] = true
			return name
		}
	}
}
