package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDownloadLimitMigrationAndZero(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"migrationVersion":7,"theme":"dark"}`), 0600); err != nil {
		t.Fatal(err)
	}
	a := &App{configDir: dir}
	a.loadConfig()
	stale := a.GetAppConfig()
	if stale.MaxConcurrentDownloads != 5 || stale.MigrationVersion != configMigrationVersion {
		t.Fatal("old config did not migrate to 5")
	}
	if err := a.SetMaxConcurrentDownloads(0); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveAppConfig(stale); err != nil {
		t.Fatal(err)
	}
	restarted := &App{configDir: dir}
	restarted.loadConfig()
	if cfg := restarted.GetAppConfig(); cfg.MaxConcurrentDownloads != 0 || cfg.Theme != "dark" {
		t.Fatal("explicit unlimited setting or existing preferences lost")
	}
	if err := restarted.SetMaxConcurrentDownloads(-1); err == nil {
		t.Fatal("accepted negative limit")
	}
	restarted.configPath = dir
	if err := restarted.SetMaxConcurrentDownloads(2); err == nil || restarted.GetAppConfig().MaxConcurrentDownloads != 0 {
		t.Fatal("failed write changed active limit")
	}
}

func TestDownloadQueueMixedSources(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	a := newPersistentDownloadTestApp(t.TempDir(), t.TempDir())
	requests := make(chan string, 20)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.URL.Path
		<-r.Context().Done()
	}))
	defer server.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.pauseDownloadsForExit(ctx); err != nil {
			t.Error(err)
			server.CloseClientConnections()
		}
	}()
	var ids []string
	for i := 0; i < 9; i++ {
		id := fmt.Sprint(100000 + i)
		var remote *ServerSyncMap
		if i%3 == 0 {
			remote = &ServerSyncMap{ID: id}
		} else if i%3 == 1 {
			id = "direct-" + id
		}
		details := WorkshopFileDetails{PublishedFileId: id, FileUrl: fmt.Sprintf("%s/%d", server.URL, i), Filename: id + ".vpk", FileSize: "1024"}
		ids = append(ids, a.createDownloadTask(details, false, remote != nil, remote, a.rootDir, false))
	}
	expectRequests := func(paths ...string) {
		t.Helper()
		want := make(map[string]bool)
		for _, path := range paths {
			want[path] = true
		}
		for len(want) > 0 {
			select {
			case path := <-requests:
				if !want[path] {
					t.Fatalf("unexpected download %q; waiting for %v", path, want)
				}
				delete(want, path)
			case <-time.After(5 * time.Second):
				t.Fatalf("missing downloads %v", want)
			}
		}
	}
	expectRequests("/0", "/1", "/2", "/3", "/4")
	if len(a.GetDownloadTasks()) != len(ids) {
		t.Fatal("missing queued tasks")
	}
	for _, id := range ids[5:] {
		if task := pauseTestSnapshot(t, id); task.Status != "pending" {
			t.Fatalf("expected queued task: %s", task.Status)
		}
	}
	if err := a.PauseDownloadTask(ids[5]); err != nil {
		t.Fatal(err)
	}
	waitPauseTestTask(t, ids[5], func(task DownloadTask) bool { return task.Status == "paused" })
	if err := a.CancelDownloadTask(ids[6]); err != nil {
		t.Fatal(err)
	}
	waitPauseTestTask(t, ids[6], func(task DownloadTask) bool { return task.Status == "cancelled" })
	if err := a.ResumeDownloadTask(ids[5]); err != nil {
		t.Fatal(err)
	}
	if err := a.RetryDownloadTask(ids[6]); err != nil {
		t.Fatal(err)
	}
	if err := a.CancelDownloadTask(ids[0]); err != nil {
		t.Fatal(err)
	}
	expectRequests("/7")
	if err := a.SetMaxConcurrentDownloads(6); err != nil {
		t.Fatal(err)
	}
	expectRequests("/8")
	if err := a.SetMaxConcurrentDownloads(2); err != nil {
		t.Fatal(err)
	}
	if err := a.CancelDownloadTask(ids[1]); err != nil {
		t.Fatal(err)
	}
	waitPauseTestTask(t, ids[1], func(task DownloadTask) bool { return task.Status == "cancelled" })
	for _, i := range []int{2, 3, 4, 7, 8} {
		if task := pauseTestSnapshot(t, ids[i]); task.Status != "downloading" {
			t.Fatalf("limit reduction interrupted %d: %s", i, task.Status)
		}
	}
	select {
	case p := <-requests:
		t.Fatalf("started %s above lowered limit", p)
	case <-time.After(50 * time.Millisecond):
	}
	if err := a.SetMaxConcurrentDownloads(0); err != nil {
		t.Fatal(err)
	}
	expectRequests("/5", "/6")
}
