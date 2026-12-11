package server

import (
	"fmt"
	"testing"

	"github.com/myonku/lens-qs-api/internal/ledger"
)

func TestDefectManagementAndRevisionSnapshots(t *testing.T) {
	f := newAPIWithDefects(t, false)
	var catalog struct{ Items []ledger.DefectItem }
	decode(t, f.call("GET", "/defect-items", "", 200).Data, &catalog)
	if len(catalog.Items) != 0 {
		t.Fatal("custom catalog must start empty", catalog)
	}
	decode(t, f.call("GET", "/defect-items?include_legacy=true", "", 200).Data, &catalog)
	if len(catalog.Items) != 37 || catalog.Items[0].Code != "prick" || catalog.Items[0].Active || !catalog.Items[0].Legacy {
		t.Fatal("legacy catalog must be history-only", catalog)
	}
	requireReason(t, f.call("PATCH", "/defect-items/prick", `{"expected_version":1,"active":true}`, 409), "legacy_defect_item")

	a, b := f.op("A"), f.op("B")
	pathA := "/inspection-operations/" + a + "/defect-items"
	pathB := "/inspection-operations/" + b + "/defect-items"
	var config ledger.OperationDefects
	decode(t, f.call("GET", pathA, "", 200).Data, &config)
	if config.Version != 1 || len(config.Items) != 0 || len(config.Codes) != 0 {
		t.Fatal("operation must start without assignments", config)
	}
	for _, user := range []struct {
		name, fields, reason string
	}{
		{"staff", "", "admin_required"},
		{"readonly", `,"is_admin":true,"is_read_only":true`, "read_only"},
	} {
		f.call("POST", "/users", fmt.Sprintf(`{"username":%q,"password":"defect-proof-password"%s}`, user.name, user.fields), 201)
		var session struct{ Token string }
		decode(t, f.call("POST", "/auth/login", fmt.Sprintf(`{"username":%q,"password":"defect-proof-password"}`, user.name), 200).Data, &session)
		f.request("GET", "/api/v2"+pathA, "", session.Token, "", 200)
		requireReason(t, f.request("POST", "/api/v2/defect-items", `{"label":"无权创建"}`, session.Token, "defect-create", 403), user.reason)
		requireReason(t, f.request("PUT", "/api/v2"+pathA, `{"expected_version":1,"defect_codes":[]}`, session.Token, "defect-assign", 403), user.reason)
	}

	create := func(label, key string) (ledger.DefectItem, apiResponse) {
		res := f.request("POST", "/api/v2/defect-items", fmt.Sprintf(`{"label":%q}`, label), f.token, key, 201)
		var item ledger.DefectItem
		decode(t, res.Data, &item)
		return item, res
	}
	item, _ := create("测试划痕", "create-custom")
	if same, replay := create("测试划痕", "create-custom"); !replay.Replay || same != item {
		t.Fatal("defect create was not idempotent", same, replay)
	}
	unused, _ := create("未用项目", "create-unused")
	requireReason(t, f.call("PUT", pathA, `{"expected_version":1,"defect_codes":["prick"]}`, 422), "invalid_defect_assignment")
	put := func(path string, version int, code string, status int) apiResponse {
		return f.call("PUT", path, fmt.Sprintf(`{"expected_version":%d,"defect_codes":[%q]}`, version, code), status)
	}
	put(pathA, 1, item.Code, 200)
	put(pathB, 1, unused.Code, 200)
	f.call("DELETE", "/defect-items/"+unused.Code, `{"expected_version":1}`, 200)
	decode(t, f.call("GET", pathB, "", 200).Data, &config)
	if len(config.Codes) != 0 || config.Version != 3 {
		t.Fatal("deleting an unused assigned item must update the configuration", config)
	}
	requireReason(t, put(pathA, 1, item.Code, 409), "version_conflict")

	lot := f.lot()
	ga := f.group(lot.ID, a, f.token)
	gb := f.group(lot.ID, b, f.sampling)
	content := fmt.Sprintf(`{"counts":{"total_qty":10,"qualified_qty":8},"lines":[{"seq":1,"defects":{%q:{"concave":2,"convex":0}}},{"seq":2}]}`, item.Code)
	samplingBody := fmt.Sprintf(`{"operation_group_id":%q,"content":%s}`, gb.ID, content)
	requireReason(t, f.request("POST", "/api/v2/submissions", samplingBody, f.sampling, "wrong-operation", 422), "defect_not_assigned")
	saved := f.save(ga.ID, content)
	f.save(ga.ID, `{"counts":{"total_qty":8,"qualified_qty":8}}`)
	if saved.Revision.DefectLabels[item.Code] != item.Label || saved.Revision.Content.Lines[0].Defects[item.Code].Convex == nil {
		t.Fatal("revision did not snapshot the item and its zero", saved.Revision)
	}
	f.call("PATCH", "/defect-items/"+item.Code, `{"expected_version":1,"label":"划痕新名称"}`, 200)
	var stats struct{ Defects []ledger.DefectResult }
	decode(t, f.call("GET", "/stats/defects?operation_id="+a, "", 200).Data, &stats)
	if len(stats.Defects) != 1 || stats.Defects[0].Label != "划痕新名称" || stats.Defects[0].ApplicableCount != 2 || stats.Defects[0].Surfaces["concave"].KnownSum != 2 || stats.Defects[0].Surfaces["concave"].UnknownCount != 2 {
		t.Fatal("defects should aggregate by stable code with unknowns counted per revision", stats)
	}
	decode(t, f.call("GET", "/stats/defects?operation_id="+b, "", 200).Data, &stats)
	if len(stats.Defects) != 1 || stats.Defects[0].ApplicableCount != 0 || stats.Defects[0].Surfaces["concave"].Value != nil {
		t.Fatal("an inapplicable item is not a zero", stats)
	}
	requireReason(t, f.call("DELETE", "/defect-items/"+item.Code, `{"expected_version":2}`, 409), "defect_item_in_use")
	f.call("PATCH", "/defect-items/"+item.Code, `{"expected_version":2,"active":false}`, 200)
	decode(t, f.call("GET", pathA, "", 200).Data, &config)
	if len(config.Items) != 0 || len(config.Codes) != 1 {
		t.Fatal("disabled item is retained in configuration but hidden from entry", config)
	}
	body := fmt.Sprintf(`{"operation_group_id":%q,"content":%s}`, ga.ID, content)
	requireReason(t, f.call("POST", "/submissions", body, 422), "defect_not_assigned")
	submissionPath := "/submissions/" + saved.Submission.ID
	correct := fmt.Sprintf(`{"expected_version":1,"patch":{"lines":[{"seq":1,"defects":{%q:{"concave":3,"convex":0}}},{"seq":2}]}}`, item.Code)
	var corrected ledger.Detail
	decode(t, f.call("PATCH", submissionPath, correct, 200).Data, &corrected)
	if corrected.Revision.DefectLabels[item.Code] != item.Label || *corrected.Revision.Content.Lines[0].Defects[item.Code].Concave != 3 {
		t.Fatal("existing retired defect should be correctable on its original line", corrected)
	}
	add := fmt.Sprintf(`{"expected_version":2,"patch":{"lines":[{"seq":2,"defects":{%q:{"concave":3}}}]}}`, item.Code)
	requireReason(t, f.call("PATCH", submissionPath, add, 422), "defect_not_assigned")
	var history struct{ Revision ledger.Revision }
	decode(t, f.call("GET", submissionPath+"/revisions/"+saved.Revision.ID, "", 200).Data, &history)
	if history.Revision.DefectLabels[item.Code] != item.Label || *history.Revision.Content.Lines[0].Defects[item.Code].Concave != 2 {
		t.Fatal("previous revision's names and counts changed", history)
	}
	f.call("GET", "/audit-logs?entity=operation_defects&entity_id="+a, "", 200)
}
