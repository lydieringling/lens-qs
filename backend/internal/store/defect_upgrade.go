package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/jmoiron/sqlx"
	"github.com/myonku/lens-qs-api/internal/formfields"
)

func upgradeDefects(ctx context.Context, tx *sqlx.Tx, driver string) error {
	for i, d := range formfields.DefectGroups {
		if _, err := tx.ExecContext(ctx, tx.Rebind(`INSERT INTO defect_items(code,label,sort_no,active,legacy,version) VALUES(?,?,?,0,1,1)`), d.Code, d.Label, i+1); err != nil {
			return err
		}
	}
	savedLines := `SELECT r.id AS revision_id,CAST(json_extract(l.value,'$.seq') AS BIGINT) AS seq,
		json_extract(l.value,'$.defects') AS cells FROM submission_revisions r CROSS JOIN json_each(r.content_json,'$.lines') l
		WHERE l.type<>'null'`
	quantities := `SELECT l.revision_id,l.seq,d.key AS defect_code,
		CAST(json_extract(d.value,'$.concave') AS BIGINT) AS concave,
		CAST(json_extract(d.value,'$.convex') AS BIGINT) AS convex,
		CAST(json_extract(d.value,'$.both') AS BIGINT) AS both_faces
		FROM saved_lines l CROSS JOIN json_each(l.cells) d`
	readCell := func(code, surface string) string {
		return fmt.Sprintf("CAST(json_extract(s.cells,'$.%s.%s') AS BIGINT)", code, surface)
	}
	if driver == "postgres" {
		savedLines = `SELECT r.id AS revision_id,CAST(l.value->>'seq' AS BIGINT) AS seq,l.value->'defects' AS cells
			FROM submission_revisions r CROSS JOIN LATERAL jsonb_array_elements(NULLIF(r.content_json::jsonb->'lines','null'::jsonb)) l`
		quantities = `SELECT l.revision_id,l.seq,d.key AS defect_code,
			CAST(d.value->>'concave' AS BIGINT) AS concave,CAST(d.value->>'convex' AS BIGINT) AS convex,CAST(d.value->>'both' AS BIGINT) AS both_faces
			FROM saved_lines l CROSS JOIN LATERAL jsonb_each(NULLIF(l.cells,'null'::jsonb)) d`
		readCell = func(code, surface string) string {
			return fmt.Sprintf("CAST(s.cells->'%s'->>'%s' AS BIGINT)", code, surface)
		}
	}
	differences := []string{"s.revision_id IS NULL", "l.revision_id IS NULL"}
	for _, d := range formfields.DefectGroups {
		for _, surface := range formfields.Surfaces {
			differences = append(differences, "l."+d.Code+"_"+surface+" IS DISTINCT FROM "+readCell(d.Code, surface))
		}
	}
	// The former statistics read the wide projection. Reconcile it with the
	// immutable content before replacing it as the source of aggregates.
	var mismatch string
	err := tx.GetContext(ctx, &mismatch, `WITH saved_lines AS (`+savedLines+`)
		SELECT COALESCE(s.revision_id,l.revision_id) FROM saved_lines s FULL JOIN revision_lines l USING(revision_id,seq)
		WHERE `+strings.Join(differences, " OR ")+` LIMIT 1`)
	if err == nil {
		return fmt.Errorf("defects: saved lines differ from legacy projection for revision %s", mismatch)
	}
	if err != sql.ErrNoRows {
		return err
	}
	// The former statistics treated every legacy category as applicable even
	// to a revision with no lines. Keep that unknown-count behavior on upgrade.
	if _, err = tx.ExecContext(ctx, `INSERT INTO revision_defect_items(revision_id,defect_code,label)
		SELECT r.id,d.code,d.label FROM submission_revisions r CROSS JOIN defect_items d`); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `WITH saved_lines AS (`+savedLines+`), quantities AS (`+quantities+`)
		INSERT INTO revision_line_defects(revision_id,seq,defect_code,concave,convex,both_faces)
		SELECT revision_id,seq,defect_code,concave,convex,both_faces FROM quantities
		WHERE concave IS NOT NULL OR convex IS NOT NULL OR both_faces IS NOT NULL`)
	return err
}
