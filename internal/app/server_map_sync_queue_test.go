package app

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMapSyncCleanupDuringOtherDownloads(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"old.vpk", "busy.vpk"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("local"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	http.DefaultTransport = workshopRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := `{"snapshot_id":"s","complete":true,"maps":[],"generated_at":"` + time.Now().Format(time.RFC3339Nano) + `"}`
		if req.URL.Path == publicMapsPath+"/deleted" {
			body = `{"snapshot_id":"s","complete":true,"total":2,"items":[{"id":"old","status":"removed"},{"id":"busy","status":"removed"}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	a := &App{rootDir: root, mapSyncServer: "sync.example.test"}
	before, err := a.PreviewServerMapSync(false, false)
	if err != nil || len(before.Cleanup) != 2 {
		t.Fatalf("initial preview: %+v %v", before, err)
	}
	task := &DownloadTask{ID: "sync-cleanup-test", rootDir: root, serverMap: &ServerSyncMap{ID: "BUSY"}, Status: "downloading"}
	taskManager.mu.Lock()
	taskManager.tasks[task.ID] = task
	taskManager.mu.Unlock()
	t.Cleanup(func() {
		taskManager.mu.Lock()
		delete(taskManager.tasks, task.ID)
		taskManager.mu.Unlock()
	})
	if _, err := a.StartServerMapSync(before.ID, true, true); err == nil {
		t.Fatal("accepted stale cleanup preview")
	}
	after, err := a.PreviewServerMapSync(false, false)
	if err != nil || after.ID == before.ID || len(after.Cleanup) != 1 || after.Cleanup[0].Name != "old.vpk" || len(after.ProtectedCleanup) != 1 {
		t.Fatalf("filtered preview: %+v %v", after, err)
	}
	result, err := a.StartServerMapSync(after.ID, true, true)
	if err != nil || result.Quarantined != 1 || result.Queued != 0 {
		t.Fatalf("cleanup: %+v %v", result, err)
	}
	for _, path := range []string{filepath.Join(root, "busy.vpk"), filepath.Join(result.QuarantineDirectory, "old.vpk")} {
		if data, err := os.ReadFile(path); err != nil || string(data) != "local" {
			t.Fatalf("unexpected file %s: %v", path, err)
		}
	}
}

func TestMapSyncMovesOnlySkipSameDirectoryTargets(t *testing.T) {
	root := t.TempDir()
	sum := strings.Repeat("a", 64)
	file := ServerSyncMap{ID: "part", DownloadURL: communityMapWebsite + "/d/part.vpk?sha256=" + sum, SHA256: sum, Size: 14}
	build := func(tasks ...*DownloadTask) serverMapSyncPlan {
		p := serverMapSyncPlan{ServerMapSyncPreview: ServerMapSyncPreview{
			ID: "preview", Directory: root, Server: defaultMapSyncServer,
			Cleanup:      []ServerSyncLocal{{Name: "renamed.vpk", WorkshopID: "123456789"}},
			Replacements: []ServerSyncLocal{{Name: "part.vpk"}}, Missing: []ServerSyncMap{file},
		}}
		p.matchDownloads(tasks, []ServerSyncMap{file})
		return p
	}
	other := &DownloadTask{rootDir: t.TempDir(), WorkshopID: "123456789", Filename: "part.vpk", Status: "pending"}
	failed := &DownloadTask{rootDir: root, Filename: "part.vpk", Status: "failed"}
	p := build(other, failed)
	if p.ID != "preview" || len(p.Cleanup) != 1 || p.selectRepair("part") != nil {
		t.Fatalf("unrelated task blocked a move: %+v", p)
	}
	p.Missing[0].SHA256 = ""
	if p.selectRepair("part") == nil {
		t.Fatal("repair without a verified checksum")
	}
	paused := &DownloadTask{rootDir: root, WorkshopID: "123456789", Status: "paused"}
	p = build(paused)
	if len(p.Cleanup) != 0 || len(p.ProtectedCleanup) != 1 || p.selectRepair("part") != nil {
		t.Fatalf("wrong Workshop identity: %+v", p)
	}
	p = build(&DownloadTask{rootDir: root, Filename: "PART.VPK", Status: "finalizing"})
	if len(p.Missing) != 0 || len(p.Replacements) != 0 || len(p.Unresolved) != 1 || p.Bytes != 0 || p.selectRepair("part") == nil {
		t.Fatalf("occupied replacement still actionable: %+v", p)
	}
}

func TestMapSyncQueueUsesPartIdentityAndDirectory(t *testing.T) {
	root := t.TempDir()
	manifest := serverSyncManifest{Maps: []ServerSyncMap{
		{ID: "123456789", WorkshopID: "123456789", Size: 10},
		{ID: "123456790", WorkshopID: "123456789", Size: 20},
		{ID: "123456791", WorkshopID: "123456789", Size: 30},
		{ID: "123456792", WorkshopID: "123456789", Size: 40},
		{ID: "resource", WorkshopID: "123456789", Size: 50},
	}}
	local := []ServerSyncLocal{{Name: "123456789.vpk", WorkshopID: "123456789"}}
	tasks := []*DownloadTask{
		{ID: "running", rootDir: root, WorkshopID: "123456790", Status: "downloading", Progress: 34},
		{ID: "queued", rootDir: root, WorkshopID: "123456791", Status: "pending"},
		{ID: "elsewhere", rootDir: t.TempDir(), WorkshopID: "123456792", Status: "paused"},
		{ID: "broken", rootDir: root, WorkshopID: "123456792", Status: "failed"},
	}
	build := func() serverMapSyncPlan {
		p := buildSyncPlan(defaultMapSyncServer, root, manifest, local)
		p.matchDownloads(tasks, manifest.Maps)
		return p
	}
	p := build()
	if p.Present != 1 || len(p.Unresolved) != 1 || len(p.InProgress) != 2 || p.InProgress[0].Progress != 34 || p.InProgress[1].Status != "pending" || len(p.Missing) != 1 || p.Missing[0].WorkshopID != "123456792" || p.Bytes != 40 || len(p.FailedIDs) != 1 || p.FailedIDs[0] != "123456792" {
		t.Fatalf("incorrect queue: %+v", p)
	}
	tasks[0].Progress = 55
	tasks[1].Status = "paused"
	if build().ID != p.ID {
		t.Fatal("progress or pause invalidated consent")
	}
	tasks[1].Status = "cancelled"
	if build().ID == p.ID {
		t.Fatal("new actionable file did not invalidate consent")
	}
	protected := buildSyncPlanWithProtection(defaultMapSyncServer, root, manifest, nil, false, false, []string{"123456789"})
	if len(protected.Missing) != 0 || len(protected.Unresolved) != 5 {
		t.Fatalf("parent protection bypassed: %+v", protected)
	}
}

func TestMapSyncQueueSuppressesPendingReplacement(t *testing.T) {
	root := t.TempDir()
	file := ServerSyncMap{ID: "custom", Size: 100, DownloadURL: "https://example.test/custom.vpk"}
	manifest := serverSyncManifest{Maps: []ServerSyncMap{file}}
	plan := buildSyncPlan(defaultMapSyncServer, root, manifest, []ServerSyncLocal{{Name: "Custom.vpk", Size: 30}})
	if !plan.RequiresConfirmation || len(plan.Replacements) != 1 {
		t.Fatal("expected website replacement")
	}
	plan.matchDownloads([]*DownloadTask{{ID: "paused", Status: "paused", serverMap: &file, rootDir: root}}, manifest.Maps)
	if len(plan.Missing) != 0 || len(plan.Replacements) != 0 || plan.Bytes != 0 || plan.RequiresConfirmation || len(plan.InProgress) != 1 || !plan.BusyDownloads {
		t.Fatalf("duplicate replacement: %+v", plan)
	}
}

func TestMapSyncCachedManifestStillRescansLocalFiles(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &App{rootDir: root, mapSyncCache: syncManifestCache{root: root, server: defaultMapSyncServer, created: time.Now(), manifest: serverSyncManifest{Maps: []ServerSyncMap{{ID: "123456789", WorkshopID: "123456789"}}}}}
	before, err := a.CheckServerMapSync(false, false)
	if err != nil || len(before.Missing) != 1 {
		t.Fatalf("first check: %+v %v", before, err)
	}
	if err := os.WriteFile(filepath.Join(root, "123456789.vpk"), []byte("resource"), 0600); err != nil {
		t.Fatal(err)
	}
	after, err := a.CheckServerMapSync(false, false)
	if err != nil || after.Present != 1 || len(after.Missing) != 0 || after.ID == before.ID {
		t.Fatalf("stale local snapshot: %+v %v", after, err)
	}
}
