package app

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMapSyncChecksFollowSelectedServer(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "part.vpk"), []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	good := fmt.Sprintf("%x", sha256.Sum256([]byte("file")))
	other := fmt.Sprintf("%x", sha256.Sum256([]byte("diff")))
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	var host string
	http.DefaultTransport = workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != host || r.URL.Scheme != "https" {
			t.Fatalf("cross-source request: %s", r.URL)
		}
		switch r.URL.Path {
		case publicMapsPath:
			if host == "library.test" {
				return workshopJSONResponse(r, fmt.Sprintf(`{"complete":true,"snapshot_id":"s","generated_at":"%s","maps":[{"id":"part","size_bytes":4,"sha256":"%s","library":{"sha256":"%s"}}]}`, time.Now().Format(time.RFC3339Nano), other, strings.ToUpper(good))), nil
			}
			hash := ""
			if host == "inline.test" {
				hash = strings.ToUpper(good)
			}
			return workshopJSONResponse(r, fmt.Sprintf(`{"complete":true,"snapshot_id":"s","generated_at":"%s","maps":[{"id":"part","size_bytes":4,"sha256":"%s","download_url":"https://untrusted.test/part.vpk"}]}`, time.Now().Format(time.RFC3339Nano), hash)), nil
		case publicMapsPath + "/deleted":
			return workshopJSONResponse(r, `{"complete":true,"snapshot_id":"s","items":[],"total":0}`), nil
		case syncChecksumsPath:
			switch host {
			case "separate.test":
				return workshopJSONResponse(r, fmt.Sprintf(`{"files":[{"name":"PART.vpk","size":4,"sha256":"%s"}]}`, other)), nil
			case "legacy.test":
				response := workshopJSONResponse(r, "")
				response.StatusCode = http.StatusNotFound
				return response, nil
			case "redirect.test":
				response := workshopJSONResponse(r, "")
				response.StatusCode = http.StatusFound
				response.Header.Set("Location", communityMapWebsite+syncChecksumsPath)
				return response, nil
			}
		}
		t.Fatalf("unexpected request: %s", r.URL)
		return nil, nil
	})
	a := &App{rootDir: root}
	for _, tc := range []struct{ source, want string }{
		{"library.test", "verified"}, {"inline.test", "verified"}, {"separate.test", "mismatch"}, {"legacy.test", "unavailable"},
		{"redirect.test", "unavailable"}, {"inline.test", "verified"},
	} {
		host, a.mapSyncServer = tc.source, tc.source
		p, err := a.CheckServerMapSync(false, true)
		if err != nil || !p.VerifyMapContents || p.Server != host || len(p.Installed) != 1 || p.Installed[0].Verification != tc.want || len(p.Missing)+len(p.Replacements) != 0 {
			t.Fatalf("%s: %+v, %v", host, p, err)
		}
		index, err := fetchSyncChecksums(syncSourceClient(time.Second), host, nil)
		if (err != nil) != (tc.want == "unavailable") {
			t.Fatalf("%s: unexpected checksum response: %v", host, err)
		}
		check := newSyncCheck(host, ServerSyncMap{ID: "part", Size: 4})
		check.verify(root, "part.vpk", host, index)
		if check.State != tc.want {
			t.Fatalf("post-download on %s: %+v", host, check)
		}
	}
	p, err := a.PreviewServerMapSync(false, false)
	if err != nil || p.VerifyMapContents || len(p.Installed) != 1 || p.Installed[0].Verification != "" {
		t.Fatalf("opt-out ignored: %+v, %v", p, err)
	}
}

func TestMapSyncRejectsAmbiguousOrInvalidInlineHashes(t *testing.T) {
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("file")))
	m := serverSyncManifest{Maps: []ServerSyncMap{
		{ID: "part", Size: 4, SHA256: sum}, {ID: "PART", Size: 4, SHA256: sum},
		{ID: "invalid", Size: 4, SHA256: "bad"}, {ID: "zero", SHA256: sum},
		{ID: "../unsafe", Size: 4, SHA256: sum}, {ID: "missing", Size: 4},
	}}
	if err := attachServerMapChecksums(nil, "inline.test", &m); err != nil {
		t.Fatal(err)
	}
	for _, file := range m.Maps {
		if file.SHA256 != "" {
			t.Fatalf("accepted invalid hash: %+v", file)
		}
	}
}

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

func TestMapSyncCloudVersionPending(t *testing.T) {
	const id = "123456789"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("file")))
	client := &http.Client{Transport: workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return workshopJSONResponse(r, fmt.Sprintf(`{"files":[{"name":"123456789.vpk","size":4,"sha256":"%s","cloud_syncing":true}]}`, sum)), nil
	})}
	m := serverSyncManifest{Maps: []ServerSyncMap{{ID: id, WorkshopID: id, Size: 4, card: SyncMapCard{SHA256: sum}, DownloadURL: communityMapWebsite + "/d/" + id + ".vpk"}}}
	if err := attachServerMapChecksums(client, defaultMapSyncServer, &m); err != nil || m.Maps[0].SHA256 != sum || m.Maps[0].DownloadURL != "" {
		t.Fatalf("syncing source: %+v, %v", m, err)
	}
	root := t.TempDir()
	for digest, want := range map[string]string{"old": "syncing", sum: "verified"} {
		p := buildSyncPlanWithDigests(defaultMapSyncServer, root, m, []ServerSyncLocal{{Name: id + ".vpk", Size: 4}}, false, true, nil, syncFileDigests{id + ".vpk": {size: 4, sum: digest}})
		if len(p.Installed) != 1 || p.Installed[0].Verification != want || len(p.Replacements) != 0 || len(p.Missing) != 0 {
			t.Fatalf("syncing map: %+v", p)
		}
	}
	steam := buildSyncPlanWithVerification(defaultMapSyncServer, root, m, nil, false, true)
	only := buildSyncPlanWithVerification(defaultMapSyncServer, root, m, nil, true, true)
	if len(steam.Missing) != 1 || steam.Missing[0].DownloadURL != "" || len(only.Unresolved) != 1 || only.Unresolved[0].SourceProblem != cloudSyncMessage {
		t.Fatalf("wrong download policy: %+v %+v", steam, only)
	}
}

func TestMapSyncChecksAvailableWithoutDownloadAndFailClosedOnOutage(t *testing.T) {
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("file")))
	client := &http.Client{Transport: workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return workshopJSONResponse(r, fmt.Sprintf(`{"files":[{"name":"map.vpk","size":4,"sha256":"%s"}]}`, sum)), nil
	})}
	manifest := serverSyncManifest{Maps: []ServerSyncMap{{ID: "map", Size: 4, card: SyncMapCard{SHA256: sum}}}}
	if err := attachServerMapChecksums(client, defaultMapSyncServer, &manifest); err != nil || manifest.Maps[0].SHA256 != sum {
		t.Fatal("no comparison without a link", err)
	}
	manifest.Maps[0].DownloadURL = communityMapWebsite + "/d/map.vpk"
	client.Transport = workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) { return nil, fmt.Errorf("offline") })
	if err := attachServerMapChecksums(client, defaultMapSyncServer, &manifest); err == nil || manifest.Maps[0].SHA256 != sum || manifest.Maps[0].DownloadURL != "" {
		t.Fatal("unsafe replacement source after failed check")
	}
}

func TestStreamLibraryPrecedesDeletionHistoryAndCannotApprove(t *testing.T) {
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	for _, verify := range []bool{false, true} {
		a := &App{rootDir: t.TempDir(), mapSyncServer: "library.test"}
		var shown, history bool
		http.DefaultTransport = workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case publicMapsPath:
				return workshopJSONResponse(r, fmt.Sprintf(`{"complete":true,"snapshot_id":"s","generated_at":%q,"maps":[{"id":"a","title":"Map","size_bytes":42,"library":{"role":"main","group_id":"a"}}]}`, time.Now().Format(time.RFC3339Nano))), nil
			case publicMapsPath + "/deleted":
				if !shown {
					t.Fatal("catalog blocked on deletion history")
				}
				history = true
			}
			return nil, fmt.Errorf("offline")
		})
		_, err := a.previewSync(false, verify, false, func(update syncPreviewUpdate) {
			list := update.Library
			if list == nil || list.Server != "library.test" || len(list.Items) != 1 || list.Items[0].Title != "Map" || list.Items[0].Size != 42 || list.Items[0].GroupID != "a" || update.Preview != nil {
				t.Fatal("unexpected early catalog", update)
			}
			shown = true
		})
		if !history || err == nil || a.mapSyncPlan != nil {
			t.Fatal("incomplete snapshot must remain read-only", history, err, a.mapSyncPlan)
		}
	}
}

func TestStreamMapSyncShowsReadOnlyRowsBeforeHashing(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cache := syncManifestCache{root: root, server: defaultMapSyncServer, verify: true, digests: syncFileDigests{}, created: time.Now()}
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("file")))
	for _, id := range []string{"ok", "replace", "gone"} {
		content := "file"
		if id == "replace" {
			content = "diff"
		}
		if err := os.WriteFile(filepath.Join(root, id+".vpk"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		cache.manifest.Maps = append(cache.manifest.Maps, ServerSyncMap{ID: id, Size: 4, SHA256: sum, DownloadURL: communityMapWebsite + "/d/" + id + ".vpk"})
	}
	a := &App{rootDir: root, mapSyncCache: cache}
	var events []string
	final, err := a.previewSync(false, true, true, func(update syncPreviewUpdate) {
		if a.mapSyncPlan != nil {
			t.Fatal("published an executable preview during verification")
		}
		if draft := update.Preview; draft != nil {
			if draft.ID != "" || len(draft.Installed) != 3 || len(draft.Replacements) != 0 {
				t.Fatal("unsafe draft", draft)
			}
			for _, item := range draft.Installed {
				if item.Verification != "pending_check" {
					t.Fatal(item)
				}
			}
			events = append(events, "draft")
			// Losing a file after first paint must not result in a green check.
			if err := os.Remove(filepath.Join(root, "gone.vpk")); err != nil {
				t.Fatal(err)
			}
			return
		}
		events = append(events, update.ID+":"+update.State)
	})
	if err != nil || final.ID == "" || a.mapSyncPlan == nil || len(final.Replacements) != 1 || final.Replacements[0].Name != "replace.vpk" || len(final.Installed) != 2 || final.Installed[1].Verification != "unavailable" {
		t.Fatal(final, err)
	}
	if len(events) != 7 || events[0] != "draft" {
		t.Fatal(events)
	}
	for id, state := range map[string]string{"ok": "verified", "replace": "mismatch", "gone": "unavailable"} {
		start := slices.Index(events, id+":checking")
		if start < 1 || slices.Index(events, id+":"+state) <= start {
			t.Fatal(events)
		}
	}
	next, err := a.previewSync(false, true, true, func(update syncPreviewUpdate) { t.Fatal("rehashing an unchanged file", update) })
	if err != nil || len(next.Replacements) != 1 || len(next.Installed) != 1 || next.Installed[0].Verification != "verified" {
		t.Fatal(next, err)
	}
}

func TestStreamMapSyncSupersededDuringHashing(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cache := syncManifestCache{root: root, server: defaultMapSyncServer, verify: true, created: time.Now()}
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("file")))
	for i := range syncHashLimit + 3 {
		id := fmt.Sprintf("map%d", i)
		if err := os.WriteFile(filepath.Join(root, id+".vpk"), []byte("file"), 0600); err != nil {
			t.Fatal(err)
		}
		cache.manifest.Maps = append(cache.manifest.Maps, ServerSyncMap{ID: id, Size: 4, SHA256: sum})
	}
	a := &App{rootDir: root, mapSyncCache: cache}
	started, finished := 0, 0
	_, err = a.previewSync(false, true, true, func(update syncPreviewUpdate) {
		switch update.State {
		case "checking":
			started++
		case "verified":
			finished++
			a.mapSyncMu.Lock()
			a.resetMapSync()
			a.mapSyncMu.Unlock()
		}
	})
	if err == nil || started != syncHashLimit || finished != 1 || a.mapSyncPlan != nil || len(a.mapSyncCache.digests) != 0 {
		t.Fatal(err, started, finished, a.mapSyncPlan)
	}
}

func BenchmarkMapSyncHash(b *testing.B) {
	root := b.TempDir()
	data := make([]byte, 16<<20)
	var manifest serverSyncManifest
	var local []ServerSyncLocal
	for i := range 16 {
		id := fmt.Sprintf("map%d", i)
		data[0] = byte(i)
		path := filepath.Join(root, id+".vpk")
		if err := os.WriteFile(path, data, 0600); err != nil {
			b.Fatal(err)
		}
		st, err := os.Stat(path)
		if err != nil {
			b.Fatal(err)
		}
		local = append(local, ServerSyncLocal{Name: st.Name(), Size: st.Size(), Modified: st.ModTime().UnixNano()})
		manifest.Maps = append(manifest.Maps, ServerSyncMap{ID: id, Size: st.Size(), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))})
	}
	build := func(v syncVerification) serverMapSyncPlan {
		return assembleSyncPlan(defaultMapSyncServer, root, manifest, local, false, true, nil, v)
	}
	want := build(syncVerification{})
	if want.Present != len(local) {
		b.Fatal(want)
	}
	for _, limit := range []int{1, 2, 4} {
		b.Run(fmt.Sprintf("readers-%d", limit), func(b *testing.B) {
			b.SetBytes(int64(len(data) * len(local)))
			for b.Loop() {
				var jobs []syncHashJob
				v := syncVerification{digests: make(syncFileDigests)}
				build(syncVerification{digests: v.digests, pending: &jobs})
				if limit > 1 {
					if err := v.hashPending(root, jobs, limit, nil); err != nil {
						b.Fatal(err)
					}
				}
				if got := build(v); got.ID != want.ID || len(v.digests) != len(local) {
					b.Fatal(got)
				}
			}
		})
	}
}

func TestMapSyncRefreshReusesInstalledAndDownloadHashesAcrossSnapshots(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const host = "library.test"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("file")))
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	requests := 0
	http.DefaultTransport = workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case publicMapsPath:
			requests++
			return workshopJSONResponse(r, fmt.Sprintf(`{"complete":true,"snapshot_id":"stable","generated_at":%q,"maps":[{"id":"old","size_bytes":4,"sha256":%q},{"id":"new","size_bytes":4,"sha256":%q}]}`, time.Now().Format(time.RFC3339Nano), sum, sum)), nil
		case publicMapsPath + "/deleted":
			return workshopJSONResponse(r, `{"complete":true,"snapshot_id":"stable","items":[],"total":0}`), nil
		}
		return nil, fmt.Errorf("unexpected request %s", r.URL)
	})
	a := &App{rootDir: root, mapSyncServer: host}
	if err := os.WriteFile(filepath.Join(root, "old.vpk"), []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := a.PreviewServerMapSync(false, true)
	if err != nil || len(first.Installed) != 1 || first.Installed[0].Verification != "verified" {
		t.Fatal(first, err)
	}
	path := filepath.Join(root, "new.vpk")
	if err := os.WriteFile(path, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	check := newSyncCheck(host, ServerSyncMap{ID: "new", Size: 4})
	check.recordFile(st, "checking")
	task := &DownloadTask{ID: "finished", rootDir: root, Filename: "new.vpk", Status: "completed", syncDownload: true, syncCheck: check}
	taskManager.mu.Lock()
	taskManager.tasks[task.ID] = task
	taskManager.mu.Unlock()
	noRead := func(update syncPreviewUpdate) {
		if update.Library == nil {
			t.Fatalf("unexpected content read: %+v", update)
		}
	}
	for i, state := range []string{"checking", "verified"} {
		a.mapSyncCache.created = time.Now().Add(-6 * time.Minute)
		if i == 1 {
			taskManager.mu.Lock()
			task.syncCheck.State, task.syncCheck.digest = state, sum
			taskManager.mu.Unlock()
		}
		p, err := a.previewSync(false, true, true, noRead)
		if err != nil || requests != i+2 || len(p.Installed) != 2 || p.Installed[0].Verification != "verified" || p.Installed[1].Verification != state {
			t.Fatal(p, requests, err)
		}
	}
	oldPath := filepath.Join(root, "old.vpk")
	if err := os.Chtimes(oldPath, time.Now(), time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	var reads []string
	track := func(update syncPreviewUpdate) {
		if update.State == "checking" {
			reads = append(reads, update.ID)
		}
	}
	if _, err := a.previewSync(false, true, true, track); err != nil || strings.Join(reads, ",") != "old" {
		t.Fatal("only the changed file needs hashing", reads, err)
	}
	reads = nil
	if _, err := a.previewSync(false, true, false, track); err != nil || strings.Join(reads, ",") != "old,new" {
		t.Fatal("manual recheck must bypass cached results", reads, err)
	}
	off, err := a.previewSync(false, false, true, noRead)
	if err != nil || len(off.Installed) != 2 || off.Installed[0].Verification != "" || off.Installed[1].Verification != "last_verified" || len(a.mapSyncCache.digests) != 0 {
		t.Fatal("disabled verification should only show history", off, err)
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
