package ledger

import (
	"database/sql"

	"github.com/gin-gonic/gin"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
)

type archiveInput struct {
	ExpectedVersion int64   `json:"expected_version"`
	Reason          *string `json:"reason"`
}

func (h HTTP) archiveRegistration(c *gin.Context) {
	var in archiveInput
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 200, registrationWrite, func(r *Repository) (Mutation, error) {
		form, err := r.archiveForm(c.Param("id"), in)
		return Mutation{Registration: &form}, err
	}, func(m Mutation) any { return m.Registration })
}

func (h HTTP) archiveOrderBatch(c *gin.Context) {
	var in archiveInput
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 200, registrationWrite, func(r *Repository) (Mutation, error) {
		lot, err := r.archiveBatch(c.Param("id"), in)
		return Mutation{Lot: &lot}, err
	}, func(m Mutation) any { return m.Lot })
}

func (h HTTP) unarchiveRegistration(c *gin.Context) {
	var in archiveInput
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 200, registrationWrite, func(r *Repository) (Mutation, error) {
		form, err := r.unarchiveForm(c.Param("id"), in)
		return Mutation{Registration: &form}, err
	}, func(m Mutation) any { return m.Registration })
}

func (h HTTP) unarchiveOrderBatch(c *gin.Context) {
	var in archiveInput
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 200, registrationWrite, func(r *Repository) (Mutation, error) {
		lot, err := r.unarchiveBatch(c.Param("id"), in)
		return Mutation{Lot: &lot}, err
	}, func(m Mutation) any { return m.Lot })
}

func archivedConflict(entity, id string) error {
	return httpx.Conflict("登记已归档", gin.H{"reason": entity + "_archived", entity + "_id": id})
}

func notArchivedConflict(entity, id string) error {
	return httpx.Conflict("登记未归档", gin.H{"reason": entity + "_not_archived", entity + "_id": id})
}

// Active submissions require completed normal routes. A form also requires
// closed allocation, consistent with its current normal inspection status.
func (r *Repository) checkArchiveEligibility(id string, byForm, allocationClosed bool) error {
	w := r.w
	column, entity := "p.id", "order_batch"
	if byForm {
		column, entity = "p.form_registration_id", "form_registration"
	}
	var active int
	err := w.GetContext(w.Context, &active, w.Rebind(`SELECT COUNT(*)
		FROM product_lots p JOIN operation_groups g ON g.product_lot_id=p.id
		JOIN inspection_submissions s ON s.operation_group_id=g.id AND s.state='ACTIVE'
		WHERE `+column+`=?`), id)
	if err != nil || active == 0 {
		return err
	}
	if allocationClosed {
		batches, err := loadBatchStatuses(w.Context, w, []string{id}, byForm)
		if err != nil {
			return err
		}
		closed := len(batches) > 0
		for _, batch := range batches {
			closed = closed && batch.NormalState == inspectionClosed
		}
		if closed {
			return nil
		}
	}
	return httpx.Conflict("仍有有效填报且检验未完成，无法归档", gin.H{
		"reason": "registration_not_archivable", entity + "_id": id, "active_submission_count": active,
	})
}

func (r *Repository) archiveForm(id string, in archiveInput) (FormRegistration, error) {
	w := r.w
	form, err := getRegistration(w.Context, w, id)
	if err != nil {
		return form, err
	}
	if form.ArchivedAt != nil {
		return form, archivedConflict("form_registration", id)
	}
	if err = checkRegistrationEdit(id, form.Version, in.ExpectedVersion, in.Reason); err != nil {
		return form, err
	}
	if err = r.checkArchiveEligibility(id, true, form.AllocationStatus == "CLOSED"); err != nil {
		return form, err
	}
	var lots []ProductLot
	if err = w.SelectContext(w.Context, &lots, w.Rebind(`SELECT `+lotColumns+lotTable+
		` WHERE p.form_registration_id=? AND p.archived_at IS NULL ORDER BY p.id`), id); err != nil {
		return form, err
	}
	for _, lot := range lots {
		if _, err = r.recordBatchArchive(lot, &w.Time, in.Reason); err != nil {
			return form, err
		}
	}
	return r.recordFormArchive(form, &w.Time, in.Reason)
}

func (r *Repository) unarchiveForm(id string, in archiveInput) (FormRegistration, error) {
	w := r.w
	form, err := getRegistration(w.Context, w, id)
	if err != nil {
		return form, err
	}
	if form.ArchivedAt == nil {
		return form, notArchivedConflict("form_registration", id)
	}
	if err = checkRegistrationEdit(id, form.Version, in.ExpectedVersion, in.Reason); err != nil {
		return form, err
	}

	// An independently archived batch can have the same timestamp as the form.
	// Only the form's archive transaction identifies its cascade.
	var transactionID string
	err = w.GetContext(w.Context, &transactionID, w.Rebind(`SELECT transaction_id FROM (
		SELECT transaction_id,action,created_at FROM business_events
		WHERE entity='form_registration' AND entity_id=? ORDER BY event_id DESC LIMIT 1
	) latest WHERE action='archive' AND created_at=?`), id, *form.ArchivedAt)
	if err == sql.ErrNoRows {
		return form, httpx.Conflict("找不到表单归档记录，无法确认应恢复的批次", gin.H{
			"reason": "form_registration_archive_history_missing", "form_registration_id": id,
		})
	}
	if err != nil {
		return form, err
	}
	var lots []ProductLot
	if err = w.SelectContext(w.Context, &lots, w.Rebind(`SELECT `+lotColumns+lotTable+`
		WHERE p.form_registration_id=? AND p.archived_at IS NOT NULL AND EXISTS (
			SELECT 1 FROM business_events e WHERE e.entity='order_batch' AND e.entity_id=p.id
				AND e.transaction_id=? AND e.action='archive'
		) ORDER BY p.id`), id, transactionID); err != nil {
		return form, err
	}
	for _, lot := range lots {
		if _, err = r.recordBatchArchive(lot, nil, in.Reason); err != nil {
			return form, err
		}
	}
	return r.recordFormArchive(form, nil, in.Reason)
}

func (r *Repository) recordFormArchive(form FormRegistration, archivedAt, reason *string) (FormRegistration, error) {
	w := r.w
	before := form
	form.ArchivedAt, form.Version = archivedAt, form.Version+1
	if _, err := w.ExecContext(w.Context, w.Rebind(`UPDATE form_registrations SET archived_at=?,version=? WHERE id=?`),
		form.ArchivedAt, form.Version, form.ID); err != nil {
		return form, err
	}
	return form, w.Event(archiveAction(archivedAt), "form_registration", form.ID, before, form, reason)
}

func (r *Repository) archiveBatch(id string, in archiveInput) (ProductLot, error) {
	w := r.w
	lot, err := getLot(w.Context, w, id)
	if err != nil {
		return lot, err
	}
	if lot.ArchivedAt != nil {
		return lot, archivedConflict("order_batch", id)
	}
	if err = checkRegistrationEdit(id, lot.Version, in.ExpectedVersion, in.Reason); err != nil {
		return lot, err
	}
	if err = r.checkArchiveEligibility(id, false, true); err != nil {
		return lot, err
	}
	return r.recordBatchArchive(lot, &w.Time, in.Reason)
}

func (r *Repository) unarchiveBatch(id string, in archiveInput) (ProductLot, error) {
	w := r.w
	lot, err := getLot(w.Context, w, id)
	if err != nil {
		return lot, err
	}
	if lot.ArchivedAt == nil {
		return lot, notArchivedConflict("order_batch", id)
	}
	if err = checkRegistrationEdit(id, lot.Version, in.ExpectedVersion, in.Reason); err != nil {
		return lot, err
	}
	form, err := getRegistration(w.Context, w, lot.RegistrationID)
	if err != nil {
		return lot, err
	}
	if form.ArchivedAt != nil {
		return lot, archivedConflict("form_registration", form.ID)
	}
	return r.recordBatchArchive(lot, nil, in.Reason)
}

func (r *Repository) recordBatchArchive(lot ProductLot, archivedAt, reason *string) (ProductLot, error) {
	w := r.w
	before := lot
	lot.ArchivedAt, lot.Version = archivedAt, lot.Version+1
	if _, err := w.ExecContext(w.Context, w.Rebind(`UPDATE product_lots SET archived_at=?,version=? WHERE id=?`),
		lot.ArchivedAt, lot.Version, lot.ID); err != nil {
		return lot, err
	}
	return lot, w.Event(archiveAction(archivedAt), "order_batch", lot.ID, before, lot, reason)
}

func archiveAction(archivedAt *string) string {
	if archivedAt == nil {
		return "unarchive"
	}
	return "archive"
}
