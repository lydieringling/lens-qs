package server

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/myonku/lens-qs-api/data"
	"github.com/myonku/lens-qs-api/internal/dictionary"
	"github.com/myonku/lens-qs-api/internal/ledger"
)

func TestPassRateTargetsByInspectionKind(t *testing.T) {
	f := newAPI(t)
	opA, opB, opC := f.op("A"), f.op("B"), f.op("C")
	f.call("PATCH", "/dict/items/"+opC, `{"active":false}`, 200)
	_, staff := f.newAccount("target-staff", fmt.Sprintf(`,"operation_ids":[%q]`, opA))
	_, reader := f.newAccount("target-reader", `,"is_admin":true,"is_read_only":true`)
	const targetPath = "/api/v2/pass-rate-targets"
	const single = `["sample-type-05"]`
	const combo = `["sample-type-05","sample-type-06"]`
	const reversed = `["sample-type-06","sample-type-05"]`
	body := func(kind, op, members, threshold string) string {
		return fmt.Sprintf(`{"inspection_kind":%q,"operation_id":%q,"sample_type_ids":%s,"target_percent":%s}`, kind, op, members, threshold)
	}
	var singleton, combined, sampling, other ledger.PassRateTarget
	singleBody := body("NORMAL", opA, single, "90.25")
	created := f.request("POST", targetPath, singleBody, f.sampling, "single", 201)
	decode(t, created.Data, &singleton)
	replay := f.request("POST", targetPath, singleBody, f.sampling, "single", 201)
	if !replay.Replay || !bytes.Equal(replay.Data, created.Data) || singleton.Version != 1 || singleton.TargetPercent != 90.25 {
		t.Fatal("target creation or idempotency mismatch", singleton, replay)
	}
	decode(t, f.call("POST", "/pass-rate-targets", body("NORMAL", opA, combo, "95.05"), 201).Data, &combined)
	decode(t, f.call("POST", "/pass-rate-targets", body("SAMPLING", opA, reversed, "100"), 201).Data, &sampling)
	decode(t, f.call("POST", "/pass-rate-targets", body("NORMAL", opB, single, "0"), 201).Data, &other)
	if len(combined.SampleTypes) != 2 || combined.SampleTypes[0].ID != sample05 || combined.SampleTypes[0].DrawingNo != drawing05 || combined.SampleTypes[1].ID != sample06 || combined.SampleTypes[1].DrawingNo != drawing06 {
		t.Fatal("target members must be distinct full drawing entries", combined)
	}
	requireReason(t, f.call("POST", "/pass-rate-targets", body("NORMAL", opA, reversed, "90"), 409), "pass_rate_target_exists")
	requireReason(t, f.call("PATCH", "/pass-rate-targets/"+singleton.ID, `{"expected_version":1,"sample_type_ids":`+combo+`}`, 409), "pass_rate_target_exists")
	requireReason(t, f.call("PATCH", "/pass-rate-targets/"+combined.ID, `{"expected_version":2,"target_percent":90}`, 409), "version_conflict")
	updated := f.call("PATCH", "/pass-rate-targets/"+combined.ID, `{"expected_version":1,"target_percent":94.19,"reason":"复核目标"}`, 200)
	decode(t, updated.Data, &combined)
	if combined.Version != 2 || combined.TargetPercent != 94.19 {
		t.Fatal("configuration update did not preserve hundredths or increment version", combined)
	}
	var audit struct {
		Items []struct {
			Action        string
			Reason        string
			Before, After ledger.PassRateTarget
		}
	}
	decode(t, f.call("GET", "/audit-logs?entity=pass_rate_target&entity_id="+combined.ID, "", 200).Data, &audit)
	if len(audit.Items) != 2 || audit.Items[0].Action != "update" || audit.Items[0].Reason != "复核目标" || audit.Items[0].Before.TargetPercent != 95.05 || audit.Items[0].After.TargetPercent != 94.19 {
		t.Fatal("target audit missing configuration change", audit)
	}
	for _, account := range []struct{ token, reason string }{{staff, "admin_required"}, {reader, "read_only"}} {
		requireReason(t, f.request("POST", targetPath, body("SAMPLING", opB, combo, "90"), account.token, "denied-target", 403), account.reason)
		requireReason(t, f.request("PATCH", targetPath+"/"+combined.ID, `{"expected_version":2,"target_percent":90}`, account.token, "denied-patch", 403), account.reason)
	}
	for _, members := range []string{`[]`, `null`, `["sample-type-05","sample-type-05"]`, `["VID2"]`, `["sample-type-99"]`, `["` + drawing05 + `"]`} {
		f.call("POST", "/pass-rate-targets", body("NORMAL", opA, members, "90"), 422)
	}
	for _, percent := range []string{"null", "-1", "100.01", "98.125", `"90.0"`} {
		requireReason(t, f.call("POST", "/pass-rate-targets", body("NORMAL", opA, single, percent), 422), "invalid_target_percent")
	}
	for _, path := range []string{"", "?inspection_kind=ALL", "?inspection_kind=NORMAL&operation_id=" + opA, "?inspection_kind=NORMAL&inspection_kind=SAMPLING"} {
		f.call("GET", "/pass-rate-targets"+path, "", 400)
	}
	f.call("POST", "/pass-rate-targets", body("ALL", opA, single, "90"), 422)
	var project dictionary.Item
	decode(t, f.call("POST", "/dict/items", `{"category":"sample_project","code":"test","label":"test"}`, 200).Data, &project)
	requireReason(t, f.call("POST", "/pass-rate-targets", body("NORMAL", project.ID, single, "90"), 422), "invalid_operation")

	type actual struct {
		Count     int              `json:"submission_count"`
		Total     ledger.CountUnit `json:"total_qty"`
		Qualified ledger.CountUnit `json:"qualified_qty"`
		Rate      *float64         `json:"pass_rate"`
		Reason    *string          `json:"pass_rate_reason"`
	}
	type listedTarget struct {
		ID          string            `json:"id"`
		SampleTypes []data.SampleType `json:"sample_types"`
		Actual      actual            `json:"actual"`
	}
	type listedOperation struct {
		ID      string         `json:"operation_id"`
		Active  bool           `json:"active"`
		Targets []listedTarget `json:"targets"`
	}
	get := func(kind string) map[string]listedTarget {
		t.Helper()
		var raw struct {
			Kind  string            `json:"inspection_kind"`
			Items []listedOperation `json:"items"`
			Total int               `json:"total"`
		}
		decode(t, f.request("GET", targetPath+"?inspection_kind="+kind, "", reader, "", 200).Data, &raw)
		if raw.Kind != kind || raw.Total != 3 || len(raw.Items) != 3 || raw.Items[0].ID != opA || raw.Items[1].ID != opB || raw.Items[2].ID != opC || raw.Items[2].Active || raw.Items[2].Targets == nil || len(raw.Items[2].Targets) != 0 {
			t.Fatal("target query must include all operations, including empty and inactive", raw)
		}
		items := map[string]listedTarget{}
		for _, op := range raw.Items {
			for _, target := range op.Targets {
				items[target.ID] = target
			}
		}
		return items
	}
	assertReason := func(a actual, reason string) {
		t.Helper()
		if a.Rate != nil || a.Reason == nil || *a.Reason != reason {
			t.Fatal("invalid actual rate reason", a, reason)
		}
	}
	assertReason(get("NORMAL")[combined.ID].Actual, "no_records")

	first, second := f.register("TARGET-05", sample05, 50), f.register("TARGET-06", sample06, 100)
	g5, g6 := f.group(first.ID, opA, f.token), f.group(second.ID, opA, f.token)
	gOther := f.group(first.ID, opB, f.token)
	gSample := f.group(first.ID, opA, f.sampling)
	f.save(g5.ID, `{"counts":{"total_qty":10,"qualified_qty":9},"lines":[{"seq":1,"defects":{"test-prick":{"concave":1}}}]}`)
	f.save(g6.ID, `{"counts":{"total_qty":100,"qualified_qty":80},"lines":[{"seq":1,"defects":{"test-prick":{"concave":20}}}]}`)
	f.save(gOther.ID, `{"counts":{"total_qty":0,"qualified_qty":0}}`)
	ignored := f.save(g5.ID, `{"counts":{"total_qty":22,"qualified_qty":0},"lines":[{"seq":1,"defects":{"test-prick":{"concave":22}}}]}`)
	f.call("POST", "/submissions/"+ignored.Submission.ID+"/cancel", `{"expected_version":1,"reason":"样本取消"}`, 200)
	f.request("POST", "/api/v2/submissions", fmt.Sprintf(`{"operation_group_id":%q,"content":{"counts":{"total_qty":40,"qualified_qty":30},"lines":[{"seq":1,"defects":{"test-prick":{"concave":10}}}]}}`, gSample.ID), f.sampling, "sampled-result", 201)
	current := get("NORMAL")
	weighted := current[combined.ID].Actual
	if len(current) != 3 || weighted.Count != 2 || weighted.Rate == nil || *weighted.Rate != 80.91 || weighted.Total.Value == nil || *weighted.Total.Value != 110 || weighted.Qualified.Value == nil || *weighted.Qualified.Value != 89 || weighted.Reason != nil {
		t.Fatal("combined actual should be 89/110", weighted, current)
	}
	if a := current[singleton.ID].Actual; a.Rate == nil || *a.Rate != 90 || a.Count != 1 {
		t.Fatal("singleton did not use its own scope", a)
	}
	assertReason(current[other.ID].Actual, "zero_denominator")
	if s := get("SAMPLING"); len(s) != 1 || s[sampling.ID].Actual.Rate == nil || *s[sampling.ID].Actual.Rate != 75 {
		t.Fatal("sampling did not partition targets and records", s)
	}
	pending := f.save(g5.ID, `{}`)
	assertReason(get("NORMAL")[combined.ID].Actual, "incomplete_denominator")
	path := "/submissions/" + pending.Submission.ID
	f.call("PATCH", path, `{"expected_version":1,"patch":{"counts":{"total_qty":0}}}`, 200)
	assertReason(get("NORMAL")[combined.ID].Actual, "incomplete_numerator")
	f.call("PATCH", path, `{"expected_version":2,"patch":{"counts":{"qualified_qty":1}}}`, 200)
	assertReason(get("NORMAL")[combined.ID].Actual, "incomparable_counts")
	f.call("POST", path+"/cancel", `{"expected_version":3,"reason":"作废"}`, 200)
	f.call("PATCH", "/form-registrations/"+first.RegistrationID, `{"expected_version":2,"sample_type_id":"sample-type-06","reason":"复核目录身份"}`, 200)
	current = get("NORMAL")
	assertReason(current[singleton.ID].Actual, "no_records")
	if a := current[combined.ID].Actual; a.Rate == nil || *a.Rate != 80.91 {
		t.Fatal("registration correction left target actual stale", a)
	}

	// A membership correction moves the target without changing its ID.
	var moved ledger.PassRateTarget
	decode(t, f.call("PATCH", "/pass-rate-targets/"+singleton.ID, `{"expected_version":1,"sample_type_ids":["sample-type-06"]}`, 200).Data, &moved)
	if moved.ID != singleton.ID || moved.Version != 2 || len(moved.SampleTypes) != 1 || moved.SampleTypes[0].ID != sample06 {
		t.Fatal("target membership not updated", moved)
	}
	var boundary struct {
		Total int `json:"total"`
	}
	decode(t, f.call("GET", "/audit-logs?entity=pass_rate_target", "", 200).Data, &boundary)
	if boundary.Total != 6 {
		t.Fatal("failed or replayed target writes created audit events", boundary)
	}
	members := get("NORMAL")[moved.ID].SampleTypes
	if len(members) != 1 || members[0].DrawingNo != drawing06 {
		t.Fatal("query failed to include full drawing text")
	}
}
