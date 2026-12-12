package app

import "testing"

func TestMapSyncSingleDownloadScope(t *testing.T) {
	plan := serverMapSyncPlan{ServerMapSyncPreview: ServerMapSyncPreview{
		Missing: []ServerSyncMap{
			{ID: "part2", WorkshopID: "123456789", Size: 45},
			{ID: "site", DownloadURL: "https://example.test/site.vpk", Size: 60},
			{ID: "replace", DownloadURL: "https://example.test/replace.vpk"},
		},
		Replacements: []ServerSyncLocal{{Name: "REPLACE.vpk"}},
		Cleanup:      []ServerSyncLocal{{Name: "old.vpk"}},
	}}
	for _, id := range []string{"", "../part2", "part", "old", "replace", "PART2"} {
		copy := plan
		if copy.selectMissing(id) == nil {
			t.Fatalf("unexpected single download: %q", id)
		}
	}
	for _, id := range []string{"part2", "site"} {
		copy := plan
		if err := copy.selectMissing(id); err != nil || len(copy.Missing) != 1 || copy.Missing[0].ID != id || copy.Bytes != copy.Missing[0].Size || len(copy.Cleanup)+len(copy.Replacements) != 0 {
			t.Fatalf("scope: %+v %v", copy, err)
		}
		if (requireServerMapSyncConfirmation(copy, false) != nil) != (id == "site") {
			t.Fatal("incorrect confirmation scope")
		}
	}
	plan.Missing = append(plan.Missing, plan.Missing[0])
	if plan.selectMissing("part2") == nil {
		t.Fatal("accepted ambiguous map")
	}
}

func TestMapSyncRemovedProtectionScope(t *testing.T) {
	manifest := serverSyncManifest{Items: []serverSyncDeleted{{ID: "old", Status: "removed"}}}
	local := []ServerSyncLocal{{Name: "old.vpk", WorkshopID: "123456789", Size: 99}}
	if syncFileRemoved(local[0], manifest) {
		t.Fatal("filename alone must not mark a Workshop file as removed")
	}
	manifest.Items[0].WorkshopID = local[0].WorkshopID
	for _, tc := range []struct{ rule, scope string }{{"OLD.vpk", "filename"}, {"123456789", "local"}, {"server", "server"}} {
		if tc.scope == "server" {
			manifest.ProtectionRules = []string{"old.vpk"}
		}
		plan := buildSyncPlanWithProtection(defaultMapSyncServer, t.TempDir(), manifest, local, false, false, []string{tc.rule})
		if len(plan.Cleanup) != 0 || len(plan.ProtectedCleanup) != 1 || plan.ProtectedCleanup[0].Protection != tc.scope || plan.ProtectedCleanup[0].Size != 99 {
			t.Fatalf("%s: %+v", tc.scope, plan.ServerMapSyncPreview)
		}
	}
}
