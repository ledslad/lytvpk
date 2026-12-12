package app

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMapSyncRenamedPartSurvivesOldDeletion(t *testing.T) {
	const parent, part = "123456789", "123456790"
	manifest := serverSyncManifest{Maps: []ServerSyncMap{
		{ID: parent, WorkshopID: parent},
		{ID: part, WorkshopID: parent, WorkshopIDs: []string{parent}, Size: 4, SHA256: "digest"},
	}, Items: []serverSyncDeleted{{ID: part, WorkshopID: part, Status: "removed"}}}
	local := []ServerSyncLocal{{Name: "renamed.vpk", WorkshopID: part, Size: 4, Title: "Resource"}}
	for _, serverOnly := range []bool{false, true} {
		p := buildSyncPlanWithDigests(defaultMapSyncServer, t.TempDir(), manifest, local, serverOnly, true, nil,
			syncFileDigests{"renamed.vpk": {size: 4, sum: "digest"}})
		if len(p.Installed) != 1 || p.Installed[0].Verification != "verified" || len(p.Cleanup) != 0 {
			t.Fatalf("active part in cleanup: %+v", p)
		}
	}
	manifest.Maps = manifest.Maps[:1]
	if !syncFileRemoved(local[0], manifest) {
		t.Fatal("a genuinely removed part should still match its own record")
	}
}

func TestMapSyncBackgroundCheckKeepsApprovalUnlessActionsChange(t *testing.T) {
	root := t.TempDir()
	manifest := serverSyncManifest{Maps: []ServerSyncMap{
		{ID: "part", Size: 4, SHA256: "expected", DownloadURL: communityMapWebsite + "/d/part.vpk"},
		{ID: "123456790", WorkshopID: "123456790", Size: 4},
	}}
	local := []ServerSyncLocal{{Name: "part.vpk", Size: 4}}
	build := func(sum string) serverMapSyncPlan {
		return buildSyncPlanWithDigests(defaultMapSyncServer, root, manifest, local, false, true, nil,
			syncFileDigests{"part.vpk": {size: 4, sum: sum}})
	}
	pending, ok, mismatch := build(""), build("expected"), build("other")
	if pending.Installed[0].Verification != "checking" || ok.Installed[0].Verification != "verified" || pending.ID != ok.ID || len(ok.Missing) != 1 {
		t.Fatal("display state invalidated approval or changed the preview")
	}
	if pending.ID == mismatch.ID || len(mismatch.Replacements) != 1 {
		t.Fatal("a new replacement requires confirmation")
	}
}

func TestMapSyncPostcheckInvalidatesOlderServerDigest(t *testing.T) {
	cache := syncManifestCache{created: time.Now(), root: t.TempDir(), server: defaultMapSyncServer,
		manifest: serverSyncManifest{Maps: []ServerSyncMap{{ID: "map", Size: 4, SHA256: "old"}}}}
	tasks := []*DownloadTask{{syncDownload: true, rootDir: cache.root, Status: "completed", syncCheck: syncDownloadCheck{
		Server: cache.server, ID: "map", ServerSize: 4, CheckedAt: cache.created.UnixNano() + 1, ExpectedSHA256: "new"}}}
	if !cache.supersededBy(tasks) {
		t.Fatal("same-size server update retained the old hash")
	}
	tasks[0].syncCheck.CheckedAt = cache.created.UnixNano() - 1
	if cache.supersededBy(tasks) {
		t.Fatal("an older task must not invalidate a fresh preview")
	}
}

func TestServerMapContentVerificationReplacesSameSizeAndRejectsWrongDownload(t *testing.T) {
	root := t.TempDir()
	filename := "123456789.vpk"
	old := filepath.Join(root, filename)
	writeTestVPK(t, old, map[string][]byte{"materials/test.vmt": []byte("old")})
	correct := filepath.Join(root, "correct.part")
	writeTestVPK(t, correct, map[string][]byte{"materials/test.vmt": []byte("new")})
	bytes, err := os.ReadFile(correct)
	if err != nil {
		t.Fatal(err)
	}
	remote := ServerSyncMap{ID: "123456789", WorkshopID: "123456789", Size: int64(len(bytes)), SHA256: fmt.Sprintf("%x", sha256.Sum256(bytes)), DownloadURL: communityMapWebsite + "/d/" + filename}
	manifest := serverSyncManifest{Maps: []ServerSyncMap{remote}, SnapshotID: "stable"}
	local, err := scanSyncLocal(root)
	if err != nil || len(local) != 1 || local[0].Size != remote.Size {
		t.Fatalf("expected same-sized fixtures: %v %v", local, err)
	}
	plan := buildSyncPlanWithVerification(defaultMapSyncServer, root, manifest, local, true, true)
	if len(plan.Missing) != 1 || len(plan.Replacements) != 1 || plan.Present != 0 || plan.RequiresConfirmation {
		t.Fatalf("expected server replacement: %+v", plan)
	}
	manifest.Maps[0].SHA256 = ""
	unavailable := buildSyncPlanWithVerification(defaultMapSyncServer, root, manifest, local, true, true)
	if len(unavailable.Installed) != 1 || unavailable.Installed[0].Verification != "unavailable" || len(unavailable.Replacements) != 0 || len(unavailable.Missing) != 0 {
		t.Fatalf("missing digest should preserve old map: %+v", unavailable)
	}
	backup, _, err := quarantineSyncMaps(root, plan.Replacements)
	if err != nil {
		t.Fatal(err)
	}
	task := &DownloadTask{serverMap: &remote, Filename: filename, TotalSize: remote.Size, rootDir: root, syncCheck: newSyncCheck(defaultMapSyncServer, remote)}
	if _, err := finalizeSyncDownload(task, filepath.Join(backup, filename)); err == nil {
		t.Fatal("same-size VPK with wrong digest was accepted")
	}
	if _, err := finalizeSyncDownload(task, correct); err != nil {
		t.Fatal(err)
	}
	if task.syncCheck.State != "verified" || task.syncCheck.Size != remote.Size || task.syncCheck.Modified == 0 {
		t.Fatal("installed server download should reuse the verified digest", task.syncCheck)
	}
	local, err = scanSyncLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Maps[0] = remote
	matched := buildSyncPlanWithVerification(defaultMapSyncServer, root, manifest, local, true, true)
	if matched.Present != 1 || len(matched.Missing) != 0 {
		t.Fatalf("new file not matched: %+v", matched)
	}
}

func TestMapSyncSteamMissingAndSingleServerRepair(t *testing.T) {
	root := t.TempDir()
	var manifest serverSyncManifest
	for i, body := range []string{"", "diff", "file", "old"} {
		id := fmt.Sprint(123456780 + i)
		manifest.Maps = append(manifest.Maps, ServerSyncMap{ID: id, WorkshopID: "123456780", Size: 4, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("file"))), DownloadURL: communityMapWebsite + "/d/" + id + ".vpk"})
		if body != "" {
			if err := os.WriteFile(filepath.Join(root, id+".vpk"), []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	local, err := scanSyncLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	plan := buildSyncPlanWithVerification(defaultMapSyncServer, root, manifest, local, false, true)
	if len(plan.Missing) != 3 || plan.Missing[0].DownloadURL != "" || plan.Missing[0].WorkshopID != "123456780" || len(plan.Replacements) != 2 || plan.Present != 1 || plan.Installed[0].Verification != "verified" {
		t.Fatalf("checking changed Steam selection or missed a mismatch: %+v", plan)
	}
	plan.Cleanup = []ServerSyncLocal{{Name: "old.vpk"}}
	copy := plan
	if err := copy.selectRepair("123456781"); err != nil {
		t.Fatal(err)
	}
	if len(copy.Missing) != 1 || copy.Missing[0].DownloadURL == "" || copy.Missing[0].ID != "123456781" || len(copy.Replacements) != 1 || copy.Replacements[0].Name != "123456781.vpk" || len(copy.Cleanup) != 0 || len(plan.Missing) != 3 {
		t.Fatal("repair escaped its row", copy)
	}
	for _, id := range []string{"123456780", "123456782", "other"} {
		if plan.selectRepair(id) == nil {
			t.Fatalf("allowed repair of %s", id)
		}
	}
	plan.AllowlistEnabled = true
	if plan.selectRepair("123456781") == nil {
		t.Fatal("allowed repair despite allowlist")
	}
	if _, err := (&App{}).RepairServerMap(plan.ID, "123456781", false); err == nil {
		t.Fatal("repair without confirmation")
	}
}

func TestMapSyncChecksAvailableWithoutDownloadAndFailClosedOnOutage(t *testing.T) {
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("file")))
	client := &http.Client{Transport: workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return workshopJSONResponse(r, fmt.Sprintf(`{"files":[{"name":"map.vpk","size":4,"sha256":"%s"}]}`, sum)), nil
	})}
	manifest := serverSyncManifest{Maps: []ServerSyncMap{{ID: "map", Size: 4}}}
	if err := attachServerMapChecksums(client, &manifest); err != nil || manifest.Maps[0].SHA256 != sum {
		t.Fatal("no comparison without a link", err)
	}
	manifest.Maps[0].DownloadURL = communityMapWebsite + "/d/map.vpk"
	client.Transport = workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) { return nil, fmt.Errorf("offline") })
	if err := attachServerMapChecksums(client, &manifest); err == nil || manifest.Maps[0].SHA256 != "" || manifest.Maps[0].DownloadURL != "" {
		t.Fatal("unsafe replacement source after failed check")
	}
}

func TestMapSyncCachedVerificationRescansChangedFiles(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "123456789.vpk")
	if err := os.WriteFile(file, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	m := ServerSyncMap{ID: "123456789", WorkshopID: "123456789", Size: 4, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("file"))), DownloadURL: communityMapWebsite + "/d/123456789.vpk"}
	a := &App{rootDir: root, mapSyncCache: syncManifestCache{root: root, server: defaultMapSyncServer, verify: true, digests: syncFileDigests{}, created: time.Now(), manifest: serverSyncManifest{Maps: []ServerSyncMap{m}}}}
	first, err := a.CheckServerMapSync(false, true)
	if err != nil || len(first.Installed) != 1 || first.Installed[0].Verification != "verified" {
		t.Fatal(first, err)
	}
	if err := os.WriteFile(file, []byte("diff"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, time.Now(), time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	next, err := a.CheckServerMapSync(false, true)
	if err != nil || len(next.Replacements) != 1 || next.ID == first.ID {
		t.Fatal("stale hash after local edit", next, err)
	}
	if _, err := a.RepairServerMap(first.ID, m.ID, true); err == nil {
		t.Fatal("stale approval accepted")
	}
}
