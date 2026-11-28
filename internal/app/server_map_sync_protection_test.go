package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestLocalSyncProtectionCoversCleanupDownloadsAndAllReplacements(t *testing.T) {
	root := t.TempDir()
	local := []ServerSyncLocal{{Name: "private.vpk", Size: 1}, {Name: "old.vpk", Size: 1}}
	manifest := serverSyncManifest{
		Maps: []ServerSyncMap{
			{ID: "private", Size: 5, DownloadURL: "https://example.test/private.vpk", SHA256: "checksum"},
			{ID: "workshop-alias", WorkshopID: "1234567890", Size: 7},
			{ID: "fresh", Size: 3, DownloadURL: "https://example.test/fresh.vpk", SHA256: "checksum"},
		},
		Items: []serverSyncDeleted{{ID: "private", Status: "removed"}, {ID: "old", Status: "removed"}},
	}
	protected := []string{"PRIVATE.VPK", "OLD.VPK", "1234567890.VPK"}
	for _, verify := range []bool{false, true} {
		plan := buildSyncPlanWithProtection(defaultMapSyncServer, root, manifest, local, verify, verify, protected)
		if len(plan.Cleanup) != 0 || len(plan.Replacements) != 0 || len(plan.Missing) != 1 || plan.Missing[0].ID != "fresh" || len(plan.Unresolved) != 2 {
			t.Fatalf("verify=%v unsafe plan: %+v", verify, plan.ServerMapSyncPreview)
		}
		if len(plan.ProtectedCleanup) != 1 || plan.ProtectedCleanup[0].ID != "old.vpk" || plan.ProtectedCleanup[0].SourceProblem != "本机保护白名单已保留此文件" {
			t.Fatalf("protected cleanup preview: %+v", plan.ProtectedCleanup)
		}
	}
	manifest.AllowlistEnabled = true
	for _, verify := range []bool{false, true} {
		plan := buildSyncPlanWithVerification(defaultMapSyncServer, root, manifest, local, verify, verify)
		if len(plan.Cleanup) != 0 || len(plan.Replacements) != 0 || len(plan.Missing) != 1 || plan.Missing[0].ID != "fresh" || !plan.AllowlistEnabled {
			t.Fatalf("verify=%v unsafe server allowlist plan: %+v", verify, plan.ServerMapSyncPreview)
		}
	}
}

func TestSyncWorkshopDownloadsResolveInOneRequest(t *testing.T) {
	a := &App{}
	calls := 0
	a.getWorkshopNetworkClients().parser.Transport = workshopRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		var ids []string
		if err := json.NewDecoder(request.Body).Decode(&ids); err != nil || !reflect.DeepEqual(ids, []string{"123", "456"}) {
			t.Errorf("request IDs: %v, %v", ids, err)
		}
		return workshopJSONResponse(request, `[{"publishedfileid":"456","result":1,"filename":"second.vpk","file_url":"https://example.test/second"},{"publishedfileid":"123","result":1,"filename":"first.vpk","file_url":"https://example.test/first"}]`), nil
	})
	details, err := a.resolveSyncWorkshopDownloads([]ServerSyncMap{{WorkshopID: "123"}, {WorkshopID: "456"}})
	if err != nil || calls != 1 || len(details) != 2 || details[0].Filename != "first.vpk" || details[1].Filename != "second.vpk" {
		t.Fatalf("calls=%d, details=%+v, err=%v", calls, details, err)
	}
}

func TestLocalSyncProtectionPersistsAndStopsQueuedDownload(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.json")
	a := &App{configPath: configPath, mapSyncPlan: &serverMapSyncPlan{}}
	files, err := a.SetServerMapSyncFileProtected("Personal", true)
	if err != nil || !reflect.DeepEqual(files, []string{"Personal.vpk"}) || a.mapSyncPlan != nil {
		t.Fatalf("set protection: %v %v", files, err)
	}
	if files, err = a.SetServerMapSyncFileProtected("personal.VPK", true); err != nil || len(files) != 1 {
		t.Fatalf("case-insensitive duplicate: %v %v", files, err)
	}
	if _, err := a.SetServerMapSyncFileProtected("../unexpected.vpk", true); err == nil {
		t.Fatal("accepted a path")
	}
	restarted := &App{configPath: configPath}
	restarted.loadConfig()
	if got := restarted.GetServerMapSyncProtectedFiles(); !reflect.DeepEqual(got, []string{"Personal.vpk"}) {
		t.Fatalf("reloaded protection = %v", got)
	}
	temp, dest := filepath.Join(root, "queued.vpk"), filepath.Join(root, "Personal.vpk")
	for path, data := range map[string]string{temp: "queued download", dest: "player's mod"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	task := &DownloadTask{Filename: "Personal.vpk", rootDir: root, TotalSize: int64(len("queued download")), syncDownload: true}
	if err := restarted.commitDownloadFile(context.Background(), task, temp, dest); err == nil {
		t.Fatal("protected download installed")
	}
	if data, err := os.ReadFile(dest); err != nil || string(data) != "player's mod" {
		t.Fatalf("player's original file changed: %q %v", data, err)
	}
	if files, err := restarted.SetServerMapSyncFileProtected("personal.VPK", false); err != nil || len(files) != 0 {
		t.Fatalf("remove protection: %v %v", files, err)
	}
}

func TestWorkshopProtectionMatchesRenamedFileAndNumericFilenameCanBeChosen(t *testing.T) {
	root := t.TempDir()
	a := &App{rootDir: root, configPath: filepath.Join(root, "config.json")}
	for name, id := range map[string]string{"renamed.vpk": "1234567890", "1234567890.vpk": "2345678901"} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte("map"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := SaveWorkshopMeta(path, WorkshopFileDetails{PublishedFileId: id}); err != nil {
			t.Fatal(err)
		}
	}
	options, err := a.PreviewServerMapSyncProtection("1234567890")
	expected := []ServerMapSyncProtectionCandidate{
		{Value: "1234567890", Matches: []string{"renamed.vpk"}},
		{Value: "1234567890.vpk", Matches: []string{"1234567890.vpk"}},
	}
	if err != nil || !reflect.DeepEqual(options, expected) {
		t.Fatalf("ambiguous protection preview: %+v %v", options, err)
	}
	if _, err := a.SetServerMapSyncFileProtected("001234567890", true); err != nil {
		t.Fatal(err)
	}
	manifest := serverSyncManifest{
		Maps: []ServerSyncMap{
			{ID: "renamed", Size: 10, DownloadURL: "https://example.test/renamed.vpk", SHA256: "checksum"},
			{ID: "fresh", WorkshopID: "1234567890", Size: 10},
		},
		Items: []serverSyncDeleted{{ID: "renamed", Status: "removed"}},
	}
	local, err := scanSyncLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	protected := a.GetServerMapSyncProtectedFiles()
	if !reflect.DeepEqual(protected, []string{"1234567890"}) {
		t.Fatalf("expected normalized Workshop rule, got %v", protected)
	}
	for _, verify := range []bool{false, true} {
		plan := buildSyncPlanWithProtection(defaultMapSyncServer, root, manifest, local, false, verify, protected)
		if len(plan.Cleanup) != 0 || len(plan.Replacements) != 0 || len(plan.Missing) != 0 ||
			len(plan.Unresolved) != 2 || plan.Unresolved[1].SourceProblem != "本机保护白名单已跳过此文件" {
			t.Fatalf("verify=%v unsafe plan: %+v", verify, plan.ServerMapSyncPreview)
		}
	}
	download := &DownloadTask{Filename: "fresh.vpk", syncDownload: true, serverMap: &manifest.Maps[1]}
	if err := a.commitDownloadFile(context.Background(), download, "", ""); err == nil || err.Error() != "本机保护白名单已跳过 fresh.vpk" {
		t.Fatalf("queued website download bypassed Workshop protection: %v", err)
	}
}

func TestServerAllowlistManifestSkipsDeletionRequests(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != publicMapsPath || r.URL.RawQuery != mapSyncAllowlistQuery {
			t.Errorf("unexpected URL: %s", r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(serverSyncManifest{
			SnapshotID: "reviewed", GeneratedAt: time.Now().UTC().Format(time.RFC3339), Complete: true,
			Maps: []ServerSyncMap{}, AllowlistEnabled: true,
		})
	}))
	defer server.Close()
	manifest, err := fetchSyncManifest(server.Client(), server.URL)
	if err != nil || !manifest.AllowlistEnabled || len(manifest.Items) != 0 {
		t.Fatalf("protected manifest = %+v, err = %v", manifest, err)
	}
}

func TestServerProtectionCombinesWithPersonalRules(t *testing.T) {
	manifest := serverSyncManifest{
		ProtectionRules: []string{"1234567890", "shared.vpk"},
		Maps: []ServerSyncMap{
			{ID: "renamed", Size: 10, DownloadURL: "https://example.test/renamed.vpk", SHA256: "checksum"},
			{ID: "shared", Size: 10, DownloadURL: "https://example.test/shared.vpk", SHA256: "checksum"},
			{ID: "personal", Size: 10, DownloadURL: "https://example.test/personal.vpk", SHA256: "checksum"},
			{ID: "fresh", Size: 10, DownloadURL: "https://example.test/fresh.vpk", SHA256: "checksum"},
		},
		Items: []serverSyncDeleted{
			{ID: "renamed", Status: "removed"},
			{ID: "archived", Status: "removed"},
			{ID: "old", Status: "removed"},
		},
	}
	local := []ServerSyncLocal{
		{Name: "renamed.vpk", WorkshopID: "1234567890", Size: 1},
		{Name: "archived.vpk", WorkshopID: "1234567890", Size: 1},
		{Name: "old.vpk", Size: 1},
	}
	for _, verify := range []bool{false, true} {
		plan := buildSyncPlanWithProtection(defaultMapSyncServer, t.TempDir(), manifest, local, verify, verify, []string{"personal.vpk"})
		if len(plan.Cleanup) != 1 || plan.Cleanup[0].Name != "old.vpk" || len(plan.Replacements) != 0 ||
			len(plan.Missing) != 1 || plan.Missing[0].ID != "fresh" || len(plan.Unresolved) != 3 {
			t.Fatalf("protected plan verify=%v: %+v", verify, plan.ServerMapSyncPreview)
		}
		if plan.Unresolved[0].SourceProblem != "服务器同步保护名单已跳过此文件" ||
			plan.Unresolved[2].SourceProblem != "本机保护白名单已跳过此文件" {
			t.Fatalf("unexpected reasons: %+v", plan.Unresolved)
		}
	}
}
