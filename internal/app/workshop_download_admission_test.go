package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestDownloadQueueMCPUsesSharedSlotsAndRestoresBothPolicies(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root, config := t.TempDir(), t.TempDir()
	app := newPersistentDownloadTestApp(root, config)
	app.downloadQueue.running = 5 // Occupy all default slots without opening a connection.
	if err := os.WriteFile(filepath.Join(root, "temp"), nil, 0600); err != nil {
		t.Fatal(err) // A worker bypassing the queue must fail before reaching the CDN.
	}
	ctx := context.WithValue(t.Context(), mcpAccessKey{}, &mcpRequestAccess{
		ctx: t.Context(), modDownloadScope: t.Context(), granted: mcpModDownloadPermission, modDownloadClientKey: "queue-test",
	})
	details := WorkshopFileDetails{PublishedFileId: "1234567890", Result: 1, Filename: "campaign", FileUrl: "https://cdn.steamusercontent.com/ugc/test"}
	id, created, err := app.enqueueMCPWorkshopDownload(ctx, details, root, false)
	if err != nil || !created {
		t.Fatalf("MCP enqueue: created=%v err=%v", created, err)
	}
	assertQueued := func() {
		t.Helper()
		task := pauseTestSnapshot(t, id)
		app.mu.RLock()
		defer app.mu.RUnlock()
		if task.Status != "pending" || !task.workerActive || task.policy != mcpWorkshopNoReplace ||
			task.Filename != "1234567890.vpk" || app.downloadQueue.waiting.Len() != 1 || app.downloadQueue.running != 5 {
			t.Fatalf("MCP task did not use shared queue: %+v", task)
		}
	}
	assertQueued()
	if desktopID := app.StartDownloadTask(details, false); desktopID != id {
		t.Fatalf("desktop duplicated pending MCP task: %s", desktopID)
	}
	if err := app.PauseDownloadTask(id); err != nil {
		t.Fatal(err)
	}
	waitPauseTestTask(t, id, func(task DownloadTask) bool { return task.Status == "paused" })
	if err := app.ResumeDownloadTask(id); err != nil {
		t.Fatal(err)
	}
	assertQueued()
	if err := app.CancelDownloadTask(id); err != nil {
		t.Fatal(err)
	}
	waitPauseTestTask(t, id, func(task DownloadTask) bool { return task.Status == "cancelled" })
	if err := app.RetryDownloadTask(id); err != nil {
		t.Fatal(err)
	}
	assertQueued()
	remote := ServerSyncMap{ID: "chapter02", WorkshopID: "2345678901", Size: 42, SHA256: "checksum"}
	syncID := app.startServerMapDownload(remote, root)
	exitCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := app.pauseDownloadsForExit(exitCtx); err != nil {
		t.Fatal(err)
	}
	restartPersistentDownloadTestApp(t, root, config)
	mcpTask, syncTask := pauseTestSnapshot(t, id), pauseTestSnapshot(t, syncID)
	if mcpTask.Status != "paused" || mcpTask.policy != mcpWorkshopNoReplace || mcpTask.syncDownload || mcpTask.workerActive {
		t.Fatalf("restored MCP task: %+v", mcpTask)
	}
	if syncTask.Status != "paused" || syncTask.policy != "" || !syncTask.syncDownload || !syncTask.preserveExisting ||
		syncTask.serverMap == nil || syncTask.serverMap.SHA256 != remote.SHA256 || syncTask.Filename != "chapter02.vpk" || syncTask.UseOptimizedIP {
		t.Fatalf("restored server task: %+v", syncTask)
	}
}

func TestWorkshopDownloadCompletionKeepsSyncAndMCPInstallGuards(t *testing.T) {
	root := t.TempDir()
	app := newPersistentDownloadTestApp(root, t.TempDir())
	task := newDownloadTask(WorkshopFileDetails{PublishedFileId: "1234567890", FileSize: "3"}, root, false, nil)
	task.syncDownload, task.preserveExisting = true, true
	target, incoming := filepath.Join(root, task.Filename), filepath.Join(root, "incoming")
	writeTestVPK(t, incoming, map[string][]byte{"materials/resource.vmt": []byte("new")})
	info, err := os.Stat(incoming)
	if err != nil {
		t.Fatal(err)
	}
	task.TotalSize = info.Size()
	if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := app.completeDownload(t.Context(), task, root, incoming, target, nil); err == nil {
		t.Fatal("sync overwrote existing target")
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
		t.Fatalf("sync changed existing target: %q, %v", got, err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := app.completeDownload(t.Context(), task, root, incoming, target, nil); err != nil {
		t.Fatal(err)
	}
	if meta, err := LoadWorkshopMeta(target); err != nil || meta == nil || meta.WorkshopID != task.WorkshopID {
		t.Fatalf("sync did not write identity with metadata disabled: %+v, %v", meta, err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(incoming, []byte("mcp"), 0600); err != nil {
		t.Fatal(err)
	}
	task.syncDownload, task.preserveExisting, task.policy = false, false, mcpWorkshopNoReplace
	if err := app.completeDownload(t.Context(), task, root, incoming, target, nil); !errors.Is(err, errMCPWorkshopReplacementConfirmation) {
		t.Fatalf("MCP ignored conflicting metadata: %v", err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("MCP installed despite sidecar conflict: %v", err)
	}
}

func TestWorkshopDownloadSingleRejectsUnapprovedMCPRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Error("MCP followed an unapproved redirect")
			return
		}
		http.Redirect(w, r, "/unapproved", http.StatusFound)
	}))
	defer server.Close()
	app := &App{}
	task := &DownloadTask{ID: "123-1", policy: mcpWorkshopNoReplace}
	_, _, err := app.downloadSingle(t.Context(), task, server.URL, "", t.TempDir())
	if !errors.Is(err, errMCPWorkshopDownloadURL) {
		t.Fatalf("single transfer redirect: %v", err)
	}
	if transientDownload(err) {
		t.Fatal("a policy rejection must not retry or invalidate the selected route")
	}
}

func TestWorkshopDownloadAdmissionDeduplicatesAndPersists(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root := t.TempDir()
	app := newPersistentDownloadTestApp(root, t.TempDir())
	details := WorkshopFileDetails{PublishedFileId: "1234567890", Filename: "mod.vpk"}
	type result struct {
		id      string
		created bool
		err     error
	}
	results := make(chan result, 8)
	var submissions sync.WaitGroup
	for range cap(results) {
		submissions.Go(func() {
			task := newDownloadTask(details, root, false, nil)
			task.policy = mcpWorkshopNoReplace
			id, created, err := app.admitMCPWorkshopDownload(context.Background(), task)
			results <- result{id, created, err}
		})
	}
	submissions.Wait()
	close(results)

	var id string
	var creations int
	for submission := range results {
		if submission.err != nil || submission.id == "" {
			t.Fatalf("submit download = %+v", submission)
		}
		if id != "" && id != submission.id {
			t.Fatalf("dedupe returned task %s and %s", id, submission.id)
		}
		id = submission.id
		if submission.created {
			creations++
		}
	}
	if creations != 1 {
		t.Fatalf("created %d tasks, want one", creations)
	}
	records, err := app.readDownloadTaskStore()
	if err != nil || len(records) != 1 || records[0].Task.ID != id || records[0].Policy != mcpWorkshopNoReplace {
		t.Fatalf("persisted task = %+v, error = %v", records, err)
	}

	taskManager.mu.Lock()
	taskManager.tasks[id].Status = "paused"
	taskManager.mu.Unlock()
	if desktopID := app.StartDownloadTask(details, false); desktopID != id {
		t.Fatalf("desktop returned %q for existing MCP task %q", desktopID, id)
	}
}

func TestWorkshopDownloadAdmissionRejectsFailedSaveAndChangedRoot(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(configPath, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	app := newPersistentDownloadTestApp(root, configPath)
	details := WorkshopFileDetails{PublishedFileId: "1234567890", Filename: "mod.vpk"}
	task := newDownloadTask(details, root, false, nil)
	task.policy = mcpWorkshopNoReplace
	if id, created, err := app.admitMCPWorkshopDownload(context.Background(), task); !errors.Is(err, errMCPWorkshopDownloadSave) || created || id != "" {
		t.Fatalf("submit with blocked storage: id=%q created=%v err=%v", id, created, err)
	}
	if tasks := app.GetDownloadTasks(); len(tasks) != 0 {
		t.Fatalf("failed save published tasks: %+v", tasks)
	}

	app.configDir = t.TempDir()
	task.rootDir = t.TempDir()
	if id, created, err := app.admitMCPWorkshopDownload(context.Background(), task); !errors.Is(err, errMCPWorkshopDownloadRootChanged) || created || id != "" {
		t.Fatalf("submit for stale root: id=%q created=%v err=%v", id, created, err)
	}
	task.rootDir = root
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if id, created, err := app.admitMCPWorkshopDownload(ctx, task); !errors.Is(err, context.Canceled) || created || id != "" {
		t.Fatalf("submit with cancelled context: id=%q created=%v err=%v", id, created, err)
	}
	if records, err := app.readDownloadTaskStore(); err != nil || len(records) != 0 {
		t.Fatalf("rejected requests saved tasks: %+v, error %v", records, err)
	}
}

func TestWorkshopDownloadAdmissionRequiresReplacementConsent(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root := t.TempDir()
	app := newPersistentDownloadTestApp(root, t.TempDir())
	details := WorkshopFileDetails{PublishedFileId: "1234567890", Filename: "mod.vpk"}
	task := newDownloadTask(details, root, false, nil)
	task.policy = mcpWorkshopNoReplace
	target := filepath.Join(root, task.Filename)
	if err := os.WriteFile(target, []byte("installed"), 0600); err != nil {
		t.Fatal(err)
	}
	if !app.workshopDownloadReplacementPossible(root, details) {
		t.Fatal("existing target was not reported as a replacement")
	}
	if id, created, err := app.admitMCPWorkshopDownload(context.Background(), task); !errors.Is(err, errMCPWorkshopReplacementConfirmation) || created || id != "" {
		t.Fatalf("submit before replacement confirmation: id=%q created=%v err=%v", id, created, err)
	}

	task.policy = mcpWorkshopAllowReplace
	if id, created, err := app.admitMCPWorkshopDownload(context.Background(), task); id != task.ID || !created || err != nil {
		t.Fatalf("submit with replacement confirmation: id=%q created=%v err=%v", id, created, err)
	}
	tempPath := filepath.Join(root, "incoming")
	if err := os.WriteFile(tempPath, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := app.installDownloadedWorkshopFile(task, root, tempPath, target); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "new" {
		t.Fatalf("installed content = %q, error = %v", data, err)
	}
}

func TestWorkshopDownloadAdmissionRestoresNoReplacePolicy(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root, config := t.TempDir(), t.TempDir()
	app := newPersistentDownloadTestApp(root, config)
	details := WorkshopFileDetails{PublishedFileId: "1234567890", Filename: "mod.vpk"}
	task := newDownloadTask(details, root, false, nil)
	task.policy = mcpWorkshopNoReplace
	id, created, err := app.admitMCPWorkshopDownload(context.Background(), task)
	if err != nil || !created {
		t.Fatalf("submit new download: id=%q created=%v err=%v", id, created, err)
	}
	app = restartPersistentDownloadTestApp(t, root, config)
	restored := pauseTestSnapshot(t, id)
	if restored.Status != "paused" || restored.policy != mcpWorkshopNoReplace {
		t.Fatalf("restored task = %+v", restored)
	}
	target := filepath.Join(root, restored.Filename)
	incoming := filepath.Join(root, "incoming")
	if err := os.WriteFile(target, []byte("added after enqueue"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(incoming, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := app.installDownloadedWorkshopFile(&restored, root, incoming, target); !errors.Is(err, errMCPWorkshopReplacementConfirmation) {
		t.Fatalf("install with a newly existing file: %v", err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "added after enqueue" {
		t.Fatalf("existing content = %q, error = %v", data, err)
	}
	newPath := filepath.Join(root, "free.vpk")
	if err := app.installDownloadedWorkshopFile(&restored, root, incoming, newPath); err != nil {
		t.Fatalf("install at a free target: %v", err)
	}
	if data, err := os.ReadFile(newPath); err != nil || string(data) != "new" {
		t.Fatalf("new content = %q, error = %v", data, err)
	}
}

func TestWorkshopDownloadClientRejectsUnapprovedMCPRedirect(t *testing.T) {
	client := newWorkshopDownloadClient(nil, 0, true)
	request, err := http.NewRequest(http.MethodGet, "http://127.0.0.1/private", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.CheckRedirect(request, nil); !errors.Is(err, errMCPWorkshopDownloadURL) {
		t.Fatalf("unsafe redirect returned %v", err)
	}
	if client := newWorkshopDownloadClient(nil, 0, false); client.CheckRedirect != nil {
		t.Fatal("desktop redirect behavior changed")
	}
}
