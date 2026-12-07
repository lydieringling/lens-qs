package store

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/myonku/lens-qs-api/data"
)

func TestUpgradeFromTwelveReleasesSamplingOnlyLock(t *testing.T) {
	db, driver := FixtureDB(t, false)
	ctx := context.Background()
	if _, err := migrate(ctx, db, driver, 12, true); err != nil {
		t.Fatal(err)
	}
	var samples int
	if err := db.Get(&samples, `SELECT COUNT(*) FROM sample_types`); err != nil || samples != 18 {
		t.Fatal("fixture must have the original catalog", samples, err)
	}
	setup, err := BeginWrite(ctx, db, "", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer setup.Close()
	for _, stmt := range []string{
		`INSERT INTO users(id,username,password_hash,created_at,updated_at) VALUES('legacy','legacy','fixture-hash','2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`,
		`INSERT INTO dict_items(id,category,code,label,active,created_at,updated_at) VALUES('op','inspection_operation','A','A',1,'2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`,
		`INSERT INTO product_lots(id,shared_form_no,sample_identity,sample_identity_key,version,created_by,created_at,sample_type_id,initial_qty,initial_qty_locked)
			VALUES('sampled','SAMPLED','X','X',1,'legacy','2026-11-05T00:00:00Z','sample-type-05',100,1),
			('normal','NORMAL','X','X',1,'legacy','2026-11-05T00:00:00Z','sample-type-05',100,1)`,
		`INSERT INTO operation_groups(id,product_lot_id,operation_id,operation_code,operation_label,inspection_kind,template_version,reporting_state,batch_mode,version,created_by,created_at)
			VALUES('sampled-group','sampled','op','A','A','SAMPLING','general-1','CLOSED','EMPTY',2,'legacy','2026-11-05T00:00:00Z'),
			('normal-group','normal','op','A','A','NORMAL','general-1','OPEN','EMPTY',2,'legacy','2026-11-05T00:00:00Z')`,
		`INSERT INTO inspection_submissions(id,operation_group_id,scope,inspection_kind,state,version,current_revision_id,created_by,created_at,last_saved_by,last_saved_at)
			VALUES('normal-sub','normal-group','WHOLE','NORMAL','CANCELLED',2,'normal-rev','legacy','2026-11-05T00:00:00Z','legacy','2026-11-05T00:00:00Z')`,
		`INSERT INTO submission_revisions(id,submission_id,revision_no,template_version,content_schema_version,content_json,saved_by,saved_actor_name,saved_at,is_complete,missing_fields)
			VALUES('normal-rev','normal-sub',1,'general-1','2','{}','legacy','legacy','2026-11-05T00:00:00Z',0,'[]')`,
	} {
		if _, err := setup.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err = setup.Event("lock_initial_qty", "product_lot", "sampled", nil, json.RawMessage(`{"id":"sampled","initial_qty_locked":true,"version":1}`), nil); err != nil {
		t.Fatal(err)
	}
	if err = setup.Event("state", "operation_group", "sampled-group", nil, json.RawMessage(`{"id":"sampled-group","reporting_state":"CLOSED","version":2}`), nil); err != nil {
		t.Fatal(err)
	}
	if err = setup.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err = migrate(ctx, db, driver, 14, true); err != nil {
		t.Fatal(err)
	}
	var sampled, normal, events int
	var state string
	if err = db.QueryRow(`SELECT p.initial_qty_locked,n.initial_qty_locked,g.reporting_state,
		(SELECT COUNT(*) FROM business_events WHERE
			(action='release_sampling_quantity_lock' AND before_json LIKE '%true%') OR
			(action='disable_sampling_completion' AND before_json LIKE '%CLOSED%'))
		FROM product_lots p CROSS JOIN product_lots n CROSS JOIN operation_groups g
		WHERE p.id='sampled' AND n.id='normal' AND g.id='sampled-group'`).Scan(&sampled, &normal, &state, &events); err != nil || sampled != 0 || normal != 1 || state != "OPEN" || events != 2 {
		t.Fatal("upgrade did not preserve normal lock or audit sampling changes", sampled, normal, state, events, err)
	}
}

func TestUpgradeFromElevenLoadsReferenceSampleTypes(t *testing.T) {
	db, driver := FixtureDB(t, false)
	ctx := context.Background()
	if _, err := migrate(ctx, db, driver, 11, true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users(id,username,password_hash,created_at,updated_at) VALUES('kept','kept','fixture-hash','2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	inv, err := Inspect(ctx, db, driver)
	if err != nil || inv.Version != 11 || inv.Counts["product_lots"] != 0 || inv.Counts["inspection_submissions"] != 0 {
		t.Fatal("expected schema 0011 with no inspection data", inv, err)
	}
	if err = Upgrade(ctx, db, driver, inv.Fingerprint); err != nil {
		t.Fatal(err)
	}
	if err = CheckReady(ctx, db, driver); err != nil {
		t.Fatal(err)
	}
	var samples []data.SampleType
	err = db.Select(&samples, `SELECT id,seq_no,drawing_no,sample_model,sample_spec,sample_size,sample_side FROM sample_types ORDER BY seq_no`)
	want, readErr := data.ReferenceSampleTypes()
	if err != nil || readErr != nil || len(samples) != 29 || !reflect.DeepEqual(samples, want) {
		t.Fatal("upgraded sample catalog does not match the CSV", samples, err, readErr)
	}
	var user, hash string
	if err = db.QueryRow(`SELECT username,password_hash FROM users WHERE id='kept'`).Scan(&user, &hash); err != nil || user != "kept" || hash != "fixture-hash" {
		t.Fatal("upgrade changed existing account", user, err)
	}
	insert := db.Rebind(`INSERT INTO form_registrations(id,shared_form_no,sample_type_id,form_total_qty,version,created_by,created_at) VALUES(?,'UNIQUE-FORM',?,0,1,'kept','2026-11-05T00:00:00Z')`)
	if _, err = db.Exec(insert, "form-1", samples[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(insert, "form-2", samples[1].ID); err == nil {
		t.Fatal("schema allowed a duplicate form number across sample types")
	}
}

func TestUpgradeFromSeventeenAppendsVID2ReferenceDrawings(t *testing.T) {
	db, driver := FixtureDB(t, false)
	ctx := context.Background()
	if _, err := migrate(ctx, db, driver, 17, true); err != nil {
		t.Fatal(err)
	}
	var before []data.SampleType
	const catalog = `SELECT id,seq_no,drawing_no,sample_model,sample_spec,sample_size,sample_side FROM sample_types ORDER BY seq_no`
	if err := db.Select(&before, catalog); err != nil || len(before) != 22 {
		t.Fatal("schema 0017 must retain the original 22 entries", len(before), err)
	}
	for _, query := range []string{
		`INSERT INTO users(id,username,password_hash,created_at,updated_at) VALUES('kept','kept','hash','2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`,
		`INSERT INTO form_registrations(id,shared_form_no,sample_type_id,form_total_qty,version,created_by,created_at) VALUES('form','EXISTING','sample-type-10',1,1,'kept','2026-11-05T00:00:00Z')`,
		`INSERT INTO sample_drawings(id,seq_no,drawing_no,active,note,created_at,updated_at) VALUES
			('manual-drawing','90','S1 - MD - R - VID2',0,'preserved','2026-11-05T00:00:00Z','2026-11-05T00:00:00Z'),
			('manual-sequence','28','Other drawing',1,'preserved','2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	inv, err := Inspect(ctx, db, driver)
	if err != nil {
		t.Fatal(err)
	}
	if err := Upgrade(ctx, db, driver, inv.Fingerprint); err != nil {
		t.Fatal(err)
	}
	var after []data.SampleType
	if err := db.Select(&after, catalog); err != nil || len(after) != 29 || !reflect.DeepEqual(before, after[:len(before)]) {
		t.Fatal("upgrade must append seven types and preserve existing rows", len(after), err)
	}
	for _, query := range []string{
		`SELECT COUNT(*) FROM form_registrations WHERE id='form' AND sample_type_id='sample-type-10'`,
		`SELECT COUNT(*) FROM sample_drawings WHERE id='manual-drawing' AND drawing_no='S1 - MD - R - VID2' AND seq_no='90' AND active=0 AND note='preserved'`,
		`SELECT COUNT(*) FROM sample_drawings WHERE id='manual-sequence' AND drawing_no='Other drawing' AND seq_no='28' AND active=1`,
		`SELECT COUNT(*) FROM sample_drawings WHERE drawing_no='S1 - MD - L - VID2' AND seq_no IS NULL AND model_code='VID2' AND spec_code='S1' AND size_code='MD' AND side_code='L'`,
		`SELECT COUNT(*) FROM shared_catalog_state WHERE id=1 AND version=2`,
	} {
		var count int
		if err := db.Get(&count, query); err != nil || count != 1 {
			t.Fatal("migration preservation check failed", query, count, err)
		}
	}
}

func TestUpgradeFromTenKeepsExistingPermissions(t *testing.T) {
	db, driver := FixtureDB(t, false)
	ctx := context.Background()
	if _, err := migrate(ctx, db, driver, 10, true); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO dict_items(id,category,code,label,created_at,updated_at) VALUES('op','inspection_operation','A','A','2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`,
		`INSERT INTO users(id,username,password_hash,is_admin,operation_id,created_at,updated_at) VALUES('u','legacy','original-hash',1,'op','2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`,
		`INSERT INTO user_operations(user_id,operation_id) VALUES('u','op')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	inv, err := Inspect(ctx, db, driver)
	if err != nil {
		t.Fatal(err)
	}
	if err = Upgrade(ctx, db, driver, inv.Fingerprint); err != nil {
		t.Fatal(err)
	}
	if err = CheckReady(ctx, db, driver); err != nil {
		t.Fatal(err)
	}
	var admin, readOnly int
	var passwordHash, operationID string
	err = db.QueryRow(`SELECT u.is_admin,u.is_read_only,u.password_hash,o.operation_id FROM users u JOIN user_operations o ON o.user_id=u.id WHERE u.id='u'`).Scan(&admin, &readOnly, &passwordHash, &operationID)
	if err != nil || admin != 1 || readOnly != 0 || passwordHash != "original-hash" || operationID != "op" {
		t.Fatalf("existing user changed after upgrade: %v", err)
	}
}

func TestUpgradeFromNinePreservesAssignedOperation(t *testing.T) {
	db, driver := FixtureDB(t, false)
	ctx := context.Background()
	if _, err := migrate(ctx, db, driver, 9, true); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO dict_items(id,category,code,label,created_at,updated_at) VALUES('op','inspection_operation','A','A','2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`,
		`INSERT INTO users(id,username,password_hash,operation_id,created_at,updated_at) VALUES('u','legacy','original-hash','op','2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	inv, err := Inspect(ctx, db, driver)
	if err != nil {
		t.Fatal(err)
	}
	if err = Upgrade(ctx, db, driver, inv.Fingerprint); err != nil {
		t.Fatal(err)
	}
	var operationID string
	if err = db.Get(&operationID, `SELECT operation_id FROM user_operations WHERE user_id='u'`); err != nil || operationID != "op" {
		t.Fatal("assigned operation not migrated", operationID, err)
	}
}

func TestUpgradeFromEightLeavesUsersUnassigned(t *testing.T) {
	db, driver := FixtureDB(t, false)
	ctx := context.Background()
	if _, err := migrate(ctx, db, driver, 8, true); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO users(id,username,password_hash,created_at,updated_at) VALUES('u','legacy','original-hash','2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`,
		`INSERT INTO v2_idempotency_requests VALUES('u','old','fingerprint',201,'{}','2026-11-05T00:00:00Z','2030-01-01T00:00:00Z')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	inv, err := Inspect(ctx, db, driver)
	if err != nil {
		t.Fatal(err)
	}
	if err = Upgrade(ctx, db, driver, inv.Fingerprint); err != nil {
		t.Fatal(err)
	}
	if err = CheckReady(ctx, db, driver); err != nil {
		t.Fatal(err)
	}
	var hash string
	var operationID *string
	if err = db.QueryRow(`SELECT password_hash,operation_id FROM users WHERE id='u'`).Scan(&hash, &operationID); err != nil || hash != "original-hash" || operationID != nil {
		t.Fatal("unexpected migrated user", err)
	}
	var count int
	if err = db.Get(&count, `SELECT COUNT(*) FROM v2_idempotency_requests WHERE actor_id='u'`); err != nil || count != 0 {
		t.Fatal("old retry survived migration", err)
	}
}

func TestG2UpgradePreservesDataAndRollback(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		t.Run(map[bool]string{false: "preserve", true: "rollback"}[duplicate], func(t *testing.T) {
			db, driver := FixtureDB(t, false)
			ctx := context.Background()
			if _, e := migrate(ctx, db, driver, 7, true); e != nil {
				t.Fatal(e)
			}
			statements := []string{`INSERT INTO users(id,username,password_hash,created_at,updated_at) VALUES('u','original','unchanged-hash','2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`, `INSERT INTO sample_drawings(id,seq_no,drawing_no,is_rx,created_at,updated_at) VALUES('d1','1','D1',0,'2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`, `INSERT INTO sample_parse_cache(id,raw_key,raw_sample,parsed,verified_by,verified_at,created_at,updated_at) VALUES('m','key','raw','{"is_rx":null}','u','2026-11-05T00:00:00Z','2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`}
			if duplicate {
				statements = append(statements, `INSERT INTO sample_drawings(id,seq_no,drawing_no,is_rx,created_at,updated_at) VALUES('d2','1','D2',1,'2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`)
			}
			for _, s := range statements {
				if _, e := db.Exec(s); e != nil {
					t.Fatal(e)
				}
			}
			inv, e := Inspect(ctx, db, driver)
			if e != nil {
				t.Fatal(e)
			}
			if e = Upgrade(ctx, db, driver, "wrong"); e == nil {
				t.Fatal("wrong target accepted")
			}
			e = Upgrade(ctx, db, driver, inv.Fingerprint)
			if duplicate {
				if e == nil {
					t.Fatal("duplicate sequence accepted")
				}
				after, err := Inspect(ctx, db, driver)
				if err != nil || after.Fingerprint != inv.Fingerprint {
					t.Fatal("partial upgrade", err)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			if e = CheckReady(ctx, db, driver); e != nil {
				t.Fatal(e)
			}
			var hash, raw string
			if e = db.Get(&hash, `SELECT password_hash FROM users WHERE id='u'`); e != nil || hash != "unchanged-hash" {
				t.Fatal("account changed", e)
			}
			if e = db.Get(&raw, `SELECT parsed FROM sample_parse_cache WHERE id='m'`); e != nil || raw != `{"is_rx":null}` {
				t.Fatal("manual mapping changed", e)
			}
			if _, e = db.Exec(`INSERT INTO sample_drawings(id,drawing_no,is_rx,created_at,updated_at) VALUES('unknown','unknown',NULL,'2026-11-05T00:00:00Z','2026-11-05T00:00:00Z')`); e != nil {
				t.Fatal("unknown Rx unsupported", e)
			}
			after, e := Inspect(ctx, db, driver)
			if e != nil {
				t.Fatal(e)
			}
			if e = Upgrade(ctx, db, driver, after.Fingerprint); e != nil {
				t.Fatal("upgrade retry", e)
			}
			if driver == "sqlite" {
				var filename string
				db.Get(&filename, `SELECT file FROM pragma_database_list WHERE name='main'`)
				receipt, e := BackupSQLite(ctx, filename, filepath.Join(t.TempDir(), "v8.db"))
				if e != nil || receipt.SourceDigest != receipt.RestoredDigest {
					t.Fatal("v8 backup restore", e)
				}
			}
		})
	}
}
