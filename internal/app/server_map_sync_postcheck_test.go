package app

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMapSyncPostCheckAfterDownload(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root := t.TempDir()
	a := newPersistentDownloadTestApp(root, t.TempDir())
	a.rootDir = root
	_, fixture := syncFinalizeFixture(t, root)
	payload, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	size := int64(len(payload))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(size))
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	index := syncChecksumIndex{}
	var manifest serverSyncManifest
	for i, expected := range [][]byte{payload, []byte("diff"), nil} {
		id := fmt.Sprint(123456789 + i)
		serverSize := size
		if i == 1 {
			serverSize = int64(len(expected)) // A different server version must not block Steam installation.
		}
		manifest.Maps = append(manifest.Maps, ServerSyncMap{ID: id, WorkshopID: id, Size: serverSize})
		if expected != nil {
			index[id+".vpk"] = syncChecksumEntry{Size: serverSize, SHA256: fmt.Sprintf("%x", sha256.Sum256(expected))}
		}
	}
	a.syncChecks.server = defaultMapSyncServer
	a.syncChecks.index = index
	a.syncChecks.expires = time.Now().Add(time.Minute)
	for _, m := range manifest.Maps {
		details := WorkshopFileDetails{PublishedFileId: m.ID, Filename: m.ID + ".vpk", FileUrl: server.URL + "/" + m.ID + ".vpk", FileSize: fmt.Sprint(size)}
		a.createCheckedTask(details, false, true, nil, root, false, newSyncCheck(defaultMapSyncServer, m))
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		tasks := a.GetDownloadTasks()
		a.syncChecks.mu.Lock()
		done := len(tasks) == 3 && !a.syncChecks.running
		a.syncChecks.mu.Unlock()
		for _, task := range tasks {
			if task.Status == "failed" {
				t.Fatalf("download failed: %s", task.Error)
			}
			done = done && task.Status == "completed" && task.syncCheck.State != "checking"
		}
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("post-download verification did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	local, err := scanSyncLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	p := buildSyncPlan(defaultMapSyncServer, root, manifest, local)
	originalID := p.ID
	p.showDownloadChecks(a.GetDownloadTasks())
	if len(p.Installed) != 3 || p.Installed[0].Verification != "last_verified" || p.Installed[1].Verification != "last_mismatch" || p.Installed[2].Verification != "unavailable" {
		t.Fatalf("wrong verification results: %+v", p.Installed)
	}
	if len(p.Missing)+len(p.Replacements)+len(p.Cleanup) != 0 || p.ID != originalID {
		t.Fatal("postcheck changed approved operations")
	}
	if data, err := os.ReadFile(filepath.Join(root, "123456790.vpk")); err != nil || !bytes.Equal(data, payload) {
		t.Fatal("mismatch changed the installed file")
	}
	records, err := a.readDownloadTaskStore()
	if err != nil || len(records) != 3 {
		t.Fatalf("task persistence: %v", err)
	}
	for _, r := range records {
		if r.SyncCheck.ExpectedSHA256 != index[r.SyncCheck.ID+".vpk"].SHA256 || r.SyncCheck.WorkshopSize != size {
			t.Fatal("server digest missing from saved check", r.SyncCheck)
		}
		if r.SyncCheck.CheckedAt == 0 {
			t.Fatal("missing saved verification")
		}
	}
	for i := range records {
		if records[i].SyncCheck.ID == "123456789" {
			records[i].SyncCheck.State = "checking"
		}
	}
	if err := a.writeDownloadTaskStore(records); err != nil {
		t.Fatal(err)
	}
	if err := a.loadDownloadTasks(); err != nil {
		t.Fatal(err)
	}
	restored := buildSyncPlan(defaultMapSyncServer, root, manifest, local)
	restored.showDownloadChecks(a.GetDownloadTasks())
	if restored.Installed[0].Verification != "unavailable" || restored.Installed[1].Verification != "last_mismatch" {
		t.Fatalf("incorrect states after interruption: %+v", restored.Installed)
	}
	local[0].Modified++
	next := buildSyncPlan(defaultMapSyncServer, root, manifest, local)
	next.showDownloadChecks(a.GetDownloadTasks())
	if next.Installed[0].Verification != "" {
		t.Fatal("stale verification used after modification")
	}
}

func TestMapSyncHashNeverUsesAnotherServerOrInvalidIndex(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "part.vpk"), []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("diff")))
	for _, tc := range []struct {
		server     string
		size       int64
		hash, want string
	}{
		{"gd.fastbot.top", 4, digest, "unavailable"}, {defaultMapSyncServer, 4, "invalid", "unavailable"},
		{defaultMapSyncServer, 5, digest, "unavailable"}, {defaultMapSyncServer, 4, digest, "mismatch"},
	} {
		c := newSyncCheck(tc.server, ServerSyncMap{ID: "part", Size: 4})
		c.verify(root, "part.vpk", defaultMapSyncServer, syncChecksumIndex{"part.vpk": {Size: tc.size, SHA256: tc.hash}})
		if c.State != tc.want {
			t.Fatalf("%v: got %s", tc, c.State)
		}
	}
}
