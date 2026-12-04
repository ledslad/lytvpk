package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeSyncTrashFixture(t *testing.T, root string) string {
	t.Helper()
	for _, name := range []string{"old.vpk", "old.meta", "old.png"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(filepath.Join(root, "old.vpk"))
	if err != nil {
		t.Fatal(err)
	}
	dir, _, err := quarantineSyncMaps(root, []ServerSyncLocal{{Name: "old.vpk", Size: info.Size(), Modified: info.ModTime().UnixNano()}})
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSyncTrashDeletesOnlyRecordedSyncFiles(t *testing.T) {
	root := t.TempDir()
	dir := makeSyncTrashFixture(t, root)
	protected := []string{filepath.Join(root, "current.vpk"), filepath.Join(root, "disabled", "other.vpk")}
	for _, path := range protected {
		if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a := &App{rootDir: root}
	preview, err := a.PreviewServerMapSyncTrash()
	if err != nil || preview.Maps != 1 || preview.Files != 3 || preview.Bytes != 22 || preview.Batches != 1 {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	result, err := a.ClearServerMapSyncTrash(preview.ID)
	if err != nil || result.Files != 3 || result.Bytes != 22 || len(result.Errors) != 0 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("batch not removed: %v", err)
	}
	for _, path := range protected {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "keep" {
			t.Fatalf("unrelated file changed: %v", err)
		}
	}
}

func TestSyncTrashRestoresOnlySelectedMapAndItsSidecar(t *testing.T) {
	root := t.TempDir()
	var selected []ServerSyncLocal
	for _, name := range []string{"first.vpk", "second.vpk"} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		if err := SaveWorkshopMeta(path, WorkshopFileDetails{Title: name + " title"}); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		selected = append(selected, ServerSyncLocal{Name: name, Size: info.Size(), Modified: info.ModTime().UnixNano()})
	}
	dir, _, err := quarantineSyncMaps(root, selected)
	if err != nil {
		t.Fatal(err)
	}
	a := &App{rootDir: root}
	preview, err := a.PreviewServerMapSyncTrash()
	if err != nil || len(preview.Entries) != 2 || preview.Entries[1].Title != "second.vpk title" {
		t.Fatalf("preview: %+v, %v", preview, err)
	}
	if err := os.WriteFile(filepath.Join(root, "second.vpk"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RestoreServerMapSyncTrashEntry(preview.ID, filepath.Base(dir), "second.vpk"); err == nil {
		t.Fatal("restored over an existing VPK")
	}
	if err := os.Remove(filepath.Join(root, "second.vpk")); err != nil {
		t.Fatal(err)
	}
	if count, err := a.RestoreServerMapSyncTrashEntry(preview.ID, filepath.Base(dir), "second.vpk"); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	for _, path := range []string{filepath.Join(dir, "first.vpk"), filepath.Join(dir, "first.meta"), filepath.Join(root, "second.vpk"), filepath.Join(root, "second.meta")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(path, err)
		}
	}
	if _, err := a.RestoreServerMapSyncTrashEntry(preview.ID, filepath.Base(dir), "first.vpk"); err == nil {
		t.Fatal("accepted a stale recycle bin preview")
	}
	updated, err := a.PreviewServerMapSyncTrash()
	if err != nil || len(updated.Entries) != 1 || updated.Entries[0].Name != "first.vpk" {
		t.Fatalf("updated preview: %+v, %v", updated, err)
	}
}

func TestSyncTrashRejectsChangesAndDirectorySwitch(t *testing.T) {
	root := t.TempDir()
	dir := makeSyncTrashFixture(t, root)
	a := &App{rootDir: root}
	preview, err := a.PreviewServerMapSyncTrash()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "old.vpk"), []byte("changed map"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ClearServerMapSyncTrash(preview.ID); err == nil {
		t.Fatal("changed backup was deleted")
	}
	preview, err = a.PreviewServerMapSyncTrash()
	if err != nil {
		t.Fatal(err)
	}
	a.rootDir = t.TempDir()
	if _, err := a.ClearServerMapSyncTrash(preview.ID); err == nil {
		t.Fatal("directory switch did not invalidate confirmation")
	}
	if _, err := os.Stat(filepath.Join(dir, "old.meta")); err != nil {
		t.Fatal("original backup was removed", err)
	}
}

func TestSyncTrashPreservesUnrecognizedBatches(t *testing.T) {
	for _, mode := range []string{"extra-file", "subdirectory", "bad-record", "traversal", "unrelated", "link"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			dir := makeSyncTrashFixture(t, root)
			var err error
			switch mode {
			case "extra-file":
				err = os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("keep"), 0600)
			case "subdirectory":
				err = os.Mkdir(filepath.Join(dir, "nested"), 0700)
			case "bad-record":
				err = os.WriteFile(filepath.Join(dir, "restore.json"), []byte("invalid"), 0600)
			case "traversal":
				err = os.WriteFile(filepath.Join(dir, "restore.json"), []byte(`["../other.vpk"]`), 0600)
			case "unrelated":
				err = os.WriteFile(filepath.Join(dir, "restore.json"), []byte(`["old.vpk","other.txt"]`), 0600)
			case "link":
				if err := os.Remove(filepath.Join(dir, "old.png")); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink(filepath.Join(root, "outside.png"), filepath.Join(dir, "old.png"))
				if err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			a := &App{rootDir: root}
			preview, err := a.PreviewServerMapSyncTrash()
			if err != nil || preview.Skipped != 1 || preview.Files != 0 {
				t.Fatalf("preview=%+v err=%v", preview, err)
			}
			if result, err := a.ClearServerMapSyncTrash(preview.ID); err != nil || result.Files != 0 {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "old.vpk")); err != nil {
				t.Fatal("map was removed from unrecognized batch", err)
			}
		})
	}
}

func TestSyncTrashRemovesEmptyRestoredBatchAndInvalidatesSyncPlan(t *testing.T) {
	root := t.TempDir()
	dir := makeSyncTrashFixture(t, root)
	a := &App{rootDir: root, mapSyncPlan: &serverMapSyncPlan{}}
	if count, err := a.RestoreLastServerMapSync(); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	preview, err := a.PreviewServerMapSyncTrash()
	if err != nil || preview.Files != 0 || preview.Batches != 1 {
		t.Fatal(preview, err)
	}
	if _, err := a.ClearServerMapSyncTrash(preview.ID); err != nil {
		t.Fatal(err)
	}
	if a.mapSyncPlan != nil {
		t.Fatal("old sync preview still valid")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("empty batch not removed", err)
	}
	if _, err := os.Stat(filepath.Join(root, "old.vpk")); err != nil {
		t.Fatal("restored map removed", err)
	}
}

func TestSyncTrashDoesNotDeleteWhileDownloadWorkerIsActive(t *testing.T) {
	root := t.TempDir()
	dir := makeSyncTrashFixture(t, root)
	a := &App{rootDir: root}
	preview, err := a.PreviewServerMapSyncTrash()
	if err != nil {
		t.Fatal(err)
	}
	taskManager.mu.Lock()
	taskManager.tasks["trash-test"] = &DownloadTask{Status: "cancelled", workerActive: true}
	taskManager.mu.Unlock()
	t.Cleanup(func() {
		taskManager.mu.Lock()
		delete(taskManager.tasks, "trash-test")
		taskManager.mu.Unlock()
	})
	if _, err := a.ClearServerMapSyncTrash(preview.ID); err == nil {
		t.Fatal("active download worker did not block deletion")
	}
	if _, err := os.Stat(filepath.Join(dir, "old.vpk")); err != nil {
		t.Fatal("backup deleted during download", err)
	}
}

func TestSyncDoesNotTreatManuallyDisabledPartsAsRecycleBin(t *testing.T) {
	root := t.TempDir()
	disabled := filepath.Join(root, "disabled")
	if err := os.Mkdir(disabled, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"123456782.vpk", "123456782.meta", "123456782.png"} {
		if err := os.WriteFile(filepath.Join(disabled, name), []byte("manual disabled file"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	local, err := scanSyncLocal(root)
	if err != nil || len(local) != 0 {
		t.Fatal(local, err)
	}
	a := &App{rootDir: root}
	preview, err := a.PreviewServerMapSyncTrash()
	if err != nil || preview.Files != 0 || preview.Batches != 0 {
		t.Fatal(preview, err)
	}
	result, err := a.ClearServerMapSyncTrash(preview.ID)
	if err != nil || result.Files != 0 || len(result.Errors) != 0 {
		t.Fatal(result, err)
	}
	for _, name := range []string{"123456782.vpk", "123456782.meta", "123456782.png"} {
		if _, err := os.Stat(filepath.Join(disabled, name)); err != nil {
			t.Fatal("manual file removed", name, err)
		}
	}
}

func TestSyncTrashRestoresAllBatchesAndPreservesConflicts(t *testing.T) {
	root := t.TempDir()
	older := filepath.Join(root, "disabled", "server-sync-20261201-000000-old")
	newer := filepath.Join(root, "disabled", "server-sync-20261202-000000-new")
	for _, fixture := range []struct {
		dir   string
		files map[string]string
	}{
		{older, map[string]string{"old.vpk": "old map", "shared.vpk": "older", "shared.meta": "old meta"}},
		{newer, map[string]string{"shared.vpk": "newer", "shared.meta": "new meta", "blocked.vpk": "quarantined", "blocked.png": "keep cover"}},
	} {
		if err := os.MkdirAll(fixture.dir, 0755); err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(fixture.files))
		for name, data := range fixture.files {
			names = append(names, name)
			if err := os.WriteFile(filepath.Join(fixture.dir, name), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		record, err := json.Marshal(names)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fixture.dir, "restore.json"), record, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "blocked.vpk"), []byte("installed"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &App{rootDir: root}
	preview, err := a.PreviewServerMapSyncTrash()
	if err != nil || preview.Maps != 4 {
		t.Fatalf("preview=%+v, err=%v", preview, err)
	}
	if _, err := a.RestoreServerMapSyncTrashAll("stale"); err == nil {
		t.Fatal("stale preview accepted")
	}
	result, err := a.RestoreServerMapSyncTrashAll(preview.ID)
	if err != nil || result.Restored != 2 || len(result.Errors) != 2 || !strings.Contains(strings.Join(result.Errors, " "), "已存在") {
		t.Fatalf("result=%+v, err=%v", result, err)
	}
	for path, expected := range map[string]string{
		filepath.Join(root, "old.vpk"):      "old map",
		filepath.Join(root, "shared.vpk"):   "newer",
		filepath.Join(root, "shared.meta"):  "new meta",
		filepath.Join(root, "blocked.vpk"):  "installed",
		filepath.Join(older, "shared.vpk"):  "older",
		filepath.Join(older, "shared.meta"): "old meta",
		filepath.Join(newer, "blocked.png"): "keep cover",
	} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != expected {
			t.Fatalf("%s: got %q, want %q, err=%v", path, data, expected, err)
		}
	}
}
