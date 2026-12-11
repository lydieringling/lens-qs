package store

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestDefectUpgradeBackfillsEveryRevision(t *testing.T) {
	for _, mismatch := range []bool{false, true} {
		name := "preserve revisions"
		if mismatch {
			name = "rollback on inconsistent cells"
		}
		t.Run(name, func(t *testing.T) {
			db, driver := FixtureDB(t, false)
			ctx := context.Background()
			if _, err := migrate(ctx, db, driver, 18, true); err != nil {
				t.Fatal(err)
			}
			base := `{"lines":[{"seq":1,"defects":{"prick":{"concave":0,"convex":null,"both":3}}}]}`
			latest := `{"lines":[{"seq":2,"defects":{"cnc_defect":{"concave":null,"convex":1,"both":0}}}]}`
			tx, err := db.BeginTxx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := tx.Exec(tx.Rebind(query), args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO users(id,username,password_hash,created_at,updated_at) VALUES('old','old','test-hash','2026-12-01T00:00:00Z','2026-12-01T00:00:00Z')`)
			exec(`INSERT INTO inspection_submissions(id,scope,inspection_kind,state,version,current_revision_id,created_by,created_at,last_saved_by,last_saved_at) VALUES
				('old-cancelled','WHOLE','NORMAL','CANCELLED',3,'old-2','old','2026-12-01T00:00:00Z','old','2026-12-01T00:00:00Z'),
				('old-empty','WHOLE','SAMPLING','ACTIVE',1,'old-3','old','2026-12-01T00:00:00Z','old','2026-12-01T00:00:00Z')`)
			exec(`INSERT INTO submission_revisions(id,submission_id,revision_no,base_revision_id,template_version,content_schema_version,content_json,saved_by,saved_actor_name,saved_at,is_complete,missing_fields) VALUES
				('old-1','old-cancelled',1,NULL,'general-1','2',?,'old','旧检验员','2026-12-01T00:00:00Z',0,'[]'),
				('old-2','old-cancelled',2,'old-1','general-3','4',?,'old','旧检验员','2026-12-01T00:00:00Z',0,'[]'),
				('old-3','old-empty',1,NULL,'general-2','3','{"lines":null}','old','旧检验员','2026-12-01T00:00:00Z',0,'[]')`, base, latest)
			exec(`INSERT INTO revision_lines(revision_id,seq,prick_concave,prick_both,cnc_defect_convex,cnc_defect_both) VALUES
				('old-1',1,0,?,NULL,NULL),('old-2',2,NULL,NULL,1,0)`, 3+BoolInt(mismatch))
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			before, err := Inspect(ctx, db, driver)
			if err != nil {
				t.Fatal(err)
			}
			err = Upgrade(ctx, db, driver, before.Fingerprint)
			if mismatch {
				if err == nil || !strings.Contains(err.Error(), "legacy projection for revision old-1") {
					t.Fatal("expected historical discrepancy", err)
				}
				after, err := Inspect(ctx, db, driver)
				if err != nil || after.Fingerprint != before.Fingerprint {
					t.Fatal("failed upgrade changed database", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := CheckReady(ctx, db, driver); err != nil {
				t.Fatal(err)
			}
			var saved []string
			if err := db.Select(&saved, `SELECT content_json FROM submission_revisions ORDER BY id`); err != nil || !slices.Equal(saved, []string{base, latest, `{"lines":null}`}) {
				t.Fatal("original contents changed", saved, err)
			}
			var cells []string
			if err := db.Select(&cells, `SELECT revision_id||':'||defect_code||':'||COALESCE(CAST(concave AS TEXT),'?')||':'||COALESCE(CAST(convex AS TEXT),'?')||':'||COALESCE(CAST(both_faces AS TEXT),'?') FROM revision_line_defects ORDER BY revision_id`); err != nil || !slices.Equal(cells, []string{"old-1:prick:0:?:3", "old-2:cnc_defect:?:1:0"}) {
				t.Fatal("lost revision or surface values", cells, err)
			}
			var labels []string
			if err := db.Select(&labels, `SELECT revision_id||':'||label FROM revision_defect_items WHERE defect_code='prick' ORDER BY revision_id`); err != nil || !slices.Equal(labels, []string{"old-1:点伤", "old-2:点伤", "old-3:点伤"}) {
				t.Fatal("historical names differ", labels, err)
			}
			var n int
			if err := db.Get(&n, `SELECT (SELECT COUNT(*) FROM defect_items WHERE active<>0 OR legacy<>1)+(SELECT COUNT(*) FROM operation_defect_items)`); err != nil || n != 0 {
				t.Fatal("available items or assignments were seeded", n, err)
			}
		})
	}
}
