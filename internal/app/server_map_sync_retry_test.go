package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMapSyncWorkshopResponseCannotOverrideSize(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root := t.TempDir()
	a := newPersistentDownloadTestApp(root, t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", "4")
		_, _ = w.Write([]byte("oops"))
	}))
	defer server.Close()
	d := WorkshopFileDetails{PublishedFileId: "123456789", Filename: "123456789.vpk", FileSize: "1024", FileUrl: server.URL + "/file.vpk"}
	id := a.createDownloadTask(d, false, true, nil, root, false)
	task := waitPauseTestTask(t, id, func(s DownloadTask) bool { return s.Status == "failed" || s.Status == "completed" })
	if task.Status != "failed" || task.TotalSize != 1024 || task.syncCheck.WorkshopSize != 1024 || !strings.Contains(task.Error, "1024") {
		t.Fatalf("unexpected response handling: %s, size %d, error %s", task.Status, task.TotalSize, task.Error)
	}
	if _, err := os.Stat(filepath.Join(root, d.Filename)); !os.IsNotExist(err) {
		t.Fatalf("short response installed: %v", err)
	}
}

func TestMapSyncRetryUsesOnlyCurrentRepairSource(t *testing.T) {
	root := t.TempDir()
	const id = "123456789"
	old := ServerSyncMap{ID: id, WorkshopID: id, Size: 512, DownloadURL: communityMapWebsite + "/d/old.vpk"}
	failed := &DownloadTask{ID: "100-1", rootDir: root, Status: "failed", serverMap: &old, WorkshopID: serverMapTaskID(old)}
	preview := func(digest string, tasks ...*DownloadTask) serverMapSyncPlan {
		fresh := ServerSyncMap{ID: id, WorkshopID: id, Size: 1024, DownloadURL: communityMapWebsite + "/d/" + id + ".vpk", SHA256: digest}
		manifest := serverSyncManifest{Maps: []ServerSyncMap{fresh}}
		p := buildSyncPlanWithVerification(defaultMapSyncServer, root, manifest, nil, false, true)
		p.matchDownloads(tasks, manifest.Maps)
		return p
	}
	digest := strings.Repeat("a", 64)
	plain := preview(digest)
	if len(plain.Missing) != 1 || plain.Missing[0].DownloadURL != "" {
		t.Fatal("ordinary missing maps should still default to Steam")
	}
	p := preview(digest, failed)
	if !slices.Equal(p.FailedIDs, []string{id}) || len(p.Missing) != 1 || p.Missing[0].DownloadURL != communityMapWebsite+"/d/"+id+".vpk" || p.Missing[0].SHA256 != digest || p.Bytes != 1024 {
		t.Fatalf("wrong retry plan: %+v", p)
	}
	if p.ID == plain.ID || p.ID == preview(strings.Repeat("b", 64), failed).ID {
		t.Fatal("approval survived a source or checksum change")
	}
	blocked := preview("", failed)
	if len(blocked.Missing) != 0 || blocked.Bytes != 0 || len(blocked.Unresolved) != 1 || blocked.Unresolved[0].SourceProblem == "" {
		t.Fatalf("unverified repair should not fall back to Steam: %+v", blocked)
	}
}

func TestMapSyncRetryCannotDuplicateActiveTarget(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root := t.TempDir()
	a := newPersistentDownloadTestApp(root, t.TempDir())
	a.downloadQueue.running = 5 // Keep all admissions offline.
	const id = "123456789"
	m := ServerSyncMap{ID: id, WorkshopID: id, Size: 1024, DownloadURL: communityMapWebsite + "/d/" + id + ".vpk"}
	old := &DownloadTask{ID: "100-1", rootDir: root, Status: "failed", Filename: id + ".VPK", syncDownload: true, serverMap: &m, WorkshopID: serverMapTaskID(m)}
	taskManager.tasks[old.ID] = old
	fresh := m
	fresh.DownloadURL += "?v=2"
	current := a.startServerMapDownload(fresh, root)
	if err := a.RetryDownloadTask(old.ID); err == nil || old.Status != "failed" {
		t.Fatal("retry admitted duplicate server target")
	}
	steam := WorkshopFileDetails{PublishedFileId: id, Filename: "part.vpk"}
	if got := a.StartDownloadTask(steam, false); got != current || a.downloadQueue.waiting.Len() != 1 {
		t.Fatal("Steam created a second task for the same target")
	}
	old.Status = "paused"
	if err := a.ResumeDownloadTask(old.ID); err == nil || old.Status != "paused" {
		t.Fatal("resume admitted duplicate target")
	}
	if activeDownloadID(&DownloadTask{rootDir: t.TempDir(), WorkshopID: id, Filename: id + ".vpk"}) != "" {
		t.Fatal("blocked another addons directory")
	}
	part := fresh
	part.ID = "123456790"
	if a.startServerMapDownload(part, root) == current || a.downloadQueue.waiting.Len() != 2 {
		t.Fatal("blocked a different part of the same campaign")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := a.pauseDownloadsForExit(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestMapSyncLatestOutcomeAfterRestart(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root, config := t.TempDir(), t.TempDir()
	a := newPersistentDownloadTestApp(root, config)
	m := ServerSyncMap{ID: "123456789", WorkshopID: "123456789", Size: 1024}
	manifest := serverSyncManifest{Maps: []ServerSyncMap{m}}
	failed := &DownloadTask{ID: "200-2", rootDir: root, Status: "failed", serverMap: &m, syncDownload: true, finishedAt: 300}
	done := &DownloadTask{ID: "100-1", rootDir: root, Status: "completed", WorkshopID: m.ID, finishedAt: 400}
	taskManager.tasks[failed.ID], taskManager.tasks[done.ID] = failed, done
	if err := a.persistDownloadTasksNow(); err != nil {
		t.Fatal(err)
	}
	tasks := restartPersistentDownloadTestApp(t, root, config).GetDownloadTasks()
	if len(tasks) != 2 {
		t.Fatalf("restored %d tasks", len(tasks))
	}
	for range 2 {
		p := buildSyncPlan(defaultMapSyncServer, root, manifest, nil)
		p.matchDownloads(tasks, manifest.Maps)
		if len(p.FailedIDs) != 0 || len(p.Missing) != 1 || len(p.Unresolved) != 0 {
			t.Fatalf("older failure overrode later success: %+v", p)
		}
		slices.Reverse(tasks)
	}
	done.finishedAt, failed.finishedAt = 0, 0
	if preferredSyncTask(done, failed) != failed {
		t.Fatal("old task stores must fall back to creation order")
	}
	done.Status = "paused"
	if preferredSyncTask(failed, done) != done {
		t.Fatal("a paused download must take priority over history")
	}
}

func TestMapSyncCancelPausedRetryAfterRestart(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root, config := t.TempDir(), t.TempDir()
	a := newPersistentDownloadTestApp(root, config)
	const id = "123456789"
	taskManager.tasks["100-1"] = &DownloadTask{ID: "100-1", rootDir: root, WorkshopID: id, Status: "paused"}
	taskManager.tasks["200-2"] = &DownloadTask{ID: "200-2", rootDir: root, WorkshopID: id, Status: "failed", finishedAt: 300}
	if err := a.CancelDownloadTask("100-1"); err != nil {
		t.Fatal(err)
	}
	tasks := restartPersistentDownloadTestApp(t, root, config).GetDownloadTasks()
	if len(tasks) != 2 || preferredSyncTask(tasks[0], tasks[1]).Status != "cancelled" {
		t.Fatal("cancelling a paused retry restored an older failure")
	}
}
