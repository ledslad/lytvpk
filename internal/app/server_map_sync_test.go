package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMapSyncPlanProtectsInstalledDependenciesAndOnlyCleansExplicitMaps(t *testing.T) {
	local := []ServerSyncLocal{
		{Name: "old.vpk", WorkshopID: "123456789", Size: 10},
		{Name: "dependency.vpk", WorkshopID: "234567890", Size: 10},
		{Name: "failed.vpk", WorkshopID: "345678901", Size: 10},
		{Name: "unlisted.vpk", Size: 10},
		{Name: "resource-part.vpk", WorkshopID: "456789012", Size: 10},
	}
	manifest := serverSyncManifest{SnapshotID: "snapshot", Maps: []ServerSyncMap{
		{ID: "dependency", WorkshopID: "234567890", Size: 20},
		{ID: "new", WorkshopID: "567890123", Size: 30},
		{ID: "manual", Size: 40},
	}, Items: []serverSyncDeleted{
		{ID: "old", WorkshopID: "123456789", Status: "removed"},
		{ID: "dependency", WorkshopID: "234567890", Status: "removed"},
		{ID: "failed", WorkshopID: "345678901", Status: "removed", HasErrors: true},
		{ID: "resource-part", WorkshopID: "456789012", Status: "removed"},
	}}
	p := buildSyncPlan(defaultMapSyncServer, t.TempDir(), manifest, local)
	if len(p.Cleanup) != 2 || p.Cleanup[0].Name != "old.vpk" || p.Cleanup[1].Name != "resource-part.vpk" {
		t.Fatalf("清理范围错误: %+v", p.Cleanup)
	}
	if p.Present != 1 || len(p.Missing) != 1 || len(p.Unresolved) != 1 {
		t.Fatalf("缺图识别错误: %+v", p)
	}
	manifest.Maps = append(manifest.Maps, ServerSyncMap{ID: "reinstalled", WorkshopID: "123456789", Size: 999})
	p2 := buildSyncPlan(defaultMapSyncServer, p.Directory, manifest, local)
	for _, file := range p2.Cleanup {
		if file.Name == "old.vpk" {
			t.Fatal("已重新安装的图被清理")
		}
	}
	if p2.ID == p.ID {
		t.Fatal("变化的计划没有失效")
	}
}

func TestMapSyncCleanupMatchesManualDotsAndPrefersWorkshopIDs(t *testing.T) {
	file := ServerSyncLocal{Name: "地图 v2.0.vpk"}
	manifest := serverSyncManifest{Items: []serverSyncDeleted{{ID: "地图 v2-0", Status: "removed"}}}
	if !syncFileRemoved(file, manifest) {
		t.Fatal("manual file did not match the renamed deletion record")
	}
	manifest.Maps = []ServerSyncMap{{ID: "地图 v2-0"}}
	if syncFileRemoved(file, manifest) {
		t.Fatal("renamed active map must protect the original local filename")
	}
	manifest.Maps = nil
	file.WorkshopID = "123456789"
	if syncFileRemoved(file, manifest) {
		t.Fatal("a manual record cannot delete a workshop map")
	}
	manifest.Items[0] = serverSyncDeleted{ID: "地图 v2.0", WorkshopID: "234567890", Status: "removed"}
	if syncFileRemoved(file, manifest) {
		t.Fatal("an exact filename cannot substitute for a different workshop ID")
	}
	manifest.Items[0] = serverSyncDeleted{ID: "different-name", WorkshopID: file.WorkshopID, Status: "removed"}
	if !syncFileRemoved(file, manifest) {
		t.Fatal("equal Workshop IDs must match across renames")
	}
}

func TestMapSyncCleanupUsesManagerFilenameSanitizer(t *testing.T) {
	longStem := strings.Repeat("图", 179) + " "
	for _, test := range []struct {
		local, recordedID string
	}{
		{"血本无归_ v2-0.VPK", " 血本无归:?? v2.0. "},
		{"虚幻_最终版.vpk", "虚幻\x00\t|*最终版"},
		{"CON_.vpk", "CON"},
		{"lpt9_.vpk", "LPT9"},
		{"城市_ (最终版)!.vpk", "maps/legacy\\城市<> (最终版)!"},
		{longStem + ".vpk", longStem + "附录"},
		{"地图-vpk.vpk", "地图.vpk"},
	} {
		file := ServerSyncLocal{Name: test.local}
		manifest := serverSyncManifest{Items: []serverSyncDeleted{{ID: test.recordedID, Status: "removed"}}}
		if !syncFileRemoved(file, manifest) {
			t.Errorf("%q did not match deletion of %q", test.local, test.recordedID)
		}
		manifest.Maps = []ServerSyncMap{{ID: test.recordedID}}
		if syncFileRemoved(file, manifest) {
			t.Errorf("installed map %q did not protect %q", test.recordedID, test.local)
		}
		manifest.Maps = nil
		manifest.Items[0].HasErrors = true
		if syncFileRemoved(file, manifest) {
			t.Errorf("failed deletion of %q matched %q", test.recordedID, test.local)
		}
	}
}

func TestMapSyncCleanupDisplaysLocalTitles(t *testing.T) {
	root := t.TempDir()
	workshop := filepath.Join(root, "1844063615.vpk")
	if err := os.WriteFile(workshop, []byte("test VPK"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveWorkshopMeta(workshop, WorkshopFileDetails{PublishedFileId: "1844063615", Title: "Land of oblivion"}); err != nil {
		t.Fatal(err)
	}
	writeTestVPK(t, filepath.Join(root, "manual.vpk"), map[string][]byte{
		"addoninfo.txt": []byte("\"AddonInfo\"\n{\n\"addontitle\" \"Manual campaign\"\n}\n"),
	})
	if err := os.WriteFile(filepath.Join(root, "untitled.vpk"), []byte("unreadable VPK"), 0600); err != nil {
		t.Fatal(err)
	}
	local, err := scanSyncLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	manifest := serverSyncManifest{Items: []serverSyncDeleted{
		{ID: "1844063615", Status: "removed"}, {ID: "manual", Status: "removed"}, {ID: "untitled", Status: "removed"},
	}}
	cleanup := buildSyncPlan(defaultMapSyncServer, root, manifest, local).Cleanup
	if len(cleanup) != 3 || cleanup[0].Title != "Land of oblivion" || cleanup[1].Title != "Manual campaign" || cleanup[2].Title != "" {
		t.Fatalf("unexpected cleanup titles: %+v", cleanup)
	}
}

func TestMapSyncRejectsMismatchedSnapshotAndIncompletePages(t *testing.T) {
	for _, mode := range []string{"mismatch", "short", "rate", "ok"} {
		t.Run(mode, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == publicMapsPath {
					json.NewEncoder(w).Encode(serverSyncManifest{SnapshotID: "same", Complete: true, GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano), Maps: []ServerSyncMap{}})
					return
				}
				if mode == "rate" {
					w.Header().Set("Retry-After", "60")
					w.WriteHeader(429)
					return
				}
				d := serverSyncManifest{SnapshotID: "same", Complete: true, Items: []serverSyncDeleted{}, Total: 0}
				if mode == "mismatch" {
					d.SnapshotID = "other"
				}
				if mode == "short" {
					d.Total = 2
				}
				json.NewEncoder(w).Encode(d)
			}))
			defer s.Close()
			_, err := fetchSyncManifest(s.Client(), s.URL)
			if (err == nil) != (mode == "ok") {
				t.Fatalf("mode=%s err=%v", mode, err)
			}
		})
	}
}

func TestMapSyncQuarantineAndRestoreDoesNotOverwrite(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"old.vpk", "old.meta", "old.png"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	info, _ := os.Stat(filepath.Join(root, "old.vpk"))
	files := []ServerSyncLocal{{Name: "old.vpk", Size: info.Size(), Modified: info.ModTime().UnixNano()}}
	dir, count, err := quarantineSyncMaps(root, files)
	if err != nil || count != 1 {
		t.Fatalf("隔离失败 %d %v", count, err)
	}
	if _, err := os.Stat(filepath.Join(root, "old.vpk")); !os.IsNotExist(err) {
		t.Fatal("原文件未移走")
	}
	a := &App{rootDir: root}
	os.WriteFile(filepath.Join(root, "old.vpk"), []byte("new-file"), 0600)
	if _, err := a.RestoreLastServerMapSync(); err == nil {
		t.Fatal("覆盖冲突未拒绝")
	}
	data, _ := os.ReadFile(filepath.Join(root, "old.vpk"))
	if string(data) != "new-file" {
		t.Fatal("已有文件被覆盖")
	}
	os.Remove(filepath.Join(root, "old.vpk"))
	if count, err := a.RestoreLastServerMapSync(); err != nil || count != 1 {
		t.Fatalf("恢复失败 %d %v", count, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "old.meta")); !os.IsNotExist(err) {
		t.Fatal("meta未恢复")
	}
}

func TestMapSyncRejectsChangedFilesAndUnsafeSource(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "map.vpk")
	os.WriteFile(p, []byte("data"), 0600)
	_, _, err := quarantineSyncMaps(root, []ServerSyncLocal{{Name: "map.vpk", Size: 999, Modified: 0}})
	if err == nil {
		t.Fatal("改变的文件仍被隔离")
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("文件丢失")
	}
	// Build a synthetic credential-bearing URL without embedding a secret URL.
	credentialURL := url.URL{Scheme: "https", Host: "example.com", User: url.UserPassword("test-user", "test-password")}
	for _, value := range []string{"http://cd.fastbot.top", credentialURL.String(), "https://cd.fastbot.top/api/maps"} {
		if _, err := normalizeMapSyncServer(value); err == nil {
			t.Fatalf("不安全来源被接受: %s", value)
		}
	}
	if source, err := normalizeMapSyncServer(""); err != nil || source != defaultMapSyncServer {
		t.Fatal(source, err)
	}
}

func TestMapSyncSourcePersistsAndMigratesExistingConfig(t *testing.T) {
	a := newConfigTestApp(t)
	os.WriteFile(a.configPath, []byte(`{"migrationVersion":2,"defaultDirectory":"keep"}`), 0600)
	a.loadConfig()
	c := a.GetAppConfig()
	if c.MapSyncServer != defaultMapSyncServer || c.DefaultDirectory != "keep" || c.MigrationVersion != configMigrationVersion {
		t.Fatalf("迁移错误: %+v", c)
	}
	c.MapSyncServer = "https://gd.fastbot.top/"
	if err := a.SaveAppConfig(c); err != nil {
		t.Fatal(err)
	}
	a.loadConfig()
	if a.GetAppConfig().MapSyncServer != "gd.fastbot.top" {
		t.Fatal("来源未持久化")
	}
}

// Each part has its own explicit removal record; resource-only parts must not
// depend on containing missions or chapters to be quarantined.
func TestMapSyncRemovesAllExplicitPartsWithoutCampaignMetadata(t *testing.T) {
	root := t.TempDir()
	manifest := serverSyncManifest{SnapshotID: "parts", Maps: []ServerSyncMap{}}
	for _, id := range []string{"123456781", "123456782", "123456783", "123456784"} {
		if err := os.WriteFile(filepath.Join(root, id+".vpk"), []byte("resource part, no missions"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := SaveWorkshopMeta(filepath.Join(root, id+".vpk"), WorkshopFileDetails{PublishedFileId: id}); err != nil {
			t.Fatal(err)
		}
		manifest.Items = append(manifest.Items, serverSyncDeleted{ID: id, WorkshopID: id, Status: "removed"})
	}
	local, err := scanSyncLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	plan := buildSyncPlan(defaultMapSyncServer, root, manifest, local)
	if len(plan.Cleanup) != 4 {
		t.Fatalf("parts missed: %+v", plan.Cleanup)
	}
	_, count, err := quarantineSyncMaps(root, plan.Cleanup)
	if err != nil || count != 4 {
		t.Fatal(count, err)
	}
	a := &App{rootDir: root}
	preview, err := a.PreviewServerMapSyncTrash()
	if err != nil || preview.Maps != 4 || preview.Files != 8 {
		t.Fatal(preview, err)
	}
	result, err := a.ClearServerMapSyncTrash(preview.ID)
	if err != nil || result.Files != 8 || len(result.Errors) != 0 {
		t.Fatal(result, err)
	}
	remaining, err := scanSyncLocal(root)
	if err != nil || len(remaining) != 0 {
		t.Fatal(remaining, err)
	}
	preview, err = a.PreviewServerMapSyncTrash()
	if err != nil || preview.Files != 0 || preview.Skipped != 0 {
		t.Fatal(preview, err)
	}
}

func TestMapSyncPresenceUsesIdentityWithoutServerSizeComparison(t *testing.T) {
	local := []ServerSyncLocal{
		{Name: "renamed.vpk", WorkshopID: "123456789", Size: 5},
		{Name: "exact-map.vpk", Size: 9},
		{Name: "unrelated.vpk", WorkshopID: "999999999", Size: 100},
	}
	manifest := serverSyncManifest{SnapshotID: "identity-only", Maps: []ServerSyncMap{
		{ID: "remote-name", WorkshopID: "123456789", Size: 100},
		{ID: "exact-map", Size: 9},
		{ID: "missing", WorkshopID: "234567890", Size: 100},
	}}
	plan := buildSyncPlan(defaultMapSyncServer, t.TempDir(), manifest, local)
	if plan.Present != 2 || len(plan.Missing) != 1 || plan.Missing[0].WorkshopID != "234567890" || len(plan.Unresolved) != 0 {
		t.Fatalf("identity-only presence failed: %+v", plan)
	}
	if plan.Bytes != 100 {
		t.Fatalf("display estimate changed: %d", plan.Bytes)
	}
}
