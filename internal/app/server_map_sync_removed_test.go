package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestSyncRemovedSnapshotFreshClient(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root := t.TempDir()
	for _, name := range []string{"main", "part", "legacy", "unlisted", "failed"} {
		if err := os.WriteFile(filepath.Join(root, name+".vpk"), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	const main = `{"group_id":"main","group_title":"Old map","role":"main","part":1,"part_total":2,"group_size":2,"title":"Main","group_workshop_id":"123456789"}`
	const part = `{"id":"forged","filename":"unlisted.vpk","group_id":"main","group_title":"Old map","role":"dependency","part":2,"part_total":2,"group_size":2,"title":"Resource"}`
	a, b, active := main, part, `[]`
	http.DefaultTransport = workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Host != "maps.test" {
			t.Fatalf("unexpected source %s", r.URL)
		}
		switch r.URL.RequestURI() {
		case "/api/public/maps?sync_mode=allowlist-v1&sync_protection=v1&library=v1&display_library=v1":
			return workshopJSONResponse(r, fmt.Sprintf(`{"complete":true,"snapshot_id":"stable","generated_at":%q,"maps":%s}`, time.Now().Format(time.RFC3339Nano), active)), nil
		case "/api/public/maps/deleted?limit=1000&offset=0&sync_mode=allowlist-v1&sync_protection=v1&library=v1":
			return workshopJSONResponse(r, fmt.Sprintf(`{"complete":true,"snapshot_id":"stable","total":4,"next_offset":2,"items":[{"id":"main","status":"removed","library":%s},{"id":"legacy","status":"removed"}]}`, a)), nil
		case "/api/public/maps/deleted?limit=1000&offset=2&sync_mode=allowlist-v1&sync_protection=v1&library=v1":
			return workshopJSONResponse(r, fmt.Sprintf(`{"complete":true,"snapshot_id":"stable","total":4,"items":[{"id":"part","status":"removed","library":%s},{"id":"failed","status":"removed","has_errors":true,"library":%s}]}`, b, b)), nil
		}
		t.Fatalf("unexpected request %s", r.URL)
		return nil, nil
	})
	preview := func(protected ...string) ServerMapSyncPreview {
		client := &App{rootDir: root, mapSyncServer: "maps.test", mapSyncProtectedFiles: protected}
		p, err := client.PreviewServerMapSync(false, false)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := preview()
	if len(p.Cleanup) != 3 || len(p.RemovedCards) != 2 || len(p.MapCards) != 0 || len(p.Missing) != 0 {
		t.Fatal(p)
	}
	first, second := p.RemovedCards[0], p.RemovedCards[1]
	if first.GroupTitle != "Old map" || first.GroupWorkshopID != "123456789" || first.GroupSize != 2 || second.Filename != "part.vpk" || second.ID != "part" || second.Part != 2 || second.PartTotal != 2 || second.Title != "Resource" {
		t.Fatal(p.RemovedCards)
	}
	a, b = `{"group_id":"different","part":7,"role":"dependency","group_title":"Changed"}`, `{"part":"broken"}`
	q := preview()
	if q.ID != p.ID || !reflect.DeepEqual(p.Cleanup, q.Cleanup) || len(q.RemovedCards) != 1 {
		t.Fatal("presentation affected approval", q)
	}
	a, b = "null", "null"
	if q = preview(); q.ID != p.ID || len(q.RemovedCards) != 0 || len(q.Cleanup) != 3 {
		t.Fatal("legacy record failed", q)
	}
	a, b = main, part
	if q = preview("main.vpk"); len(q.Cleanup) != 2 || len(q.RemovedCards) != 1 || q.RemovedCards[0].Role != "dependency" || len(q.ProtectedCleanup) != 1 {
		t.Fatal("local protection failed", q)
	}
	active = `[{"id":"part","size_bytes":7,"library":{"group_id":"other","role":"single"}}]`
	if q = preview(); len(q.Cleanup) != 2 || len(q.RemovedCards) != 1 || q.RemovedCards[0].Role != "main" || len(q.Installed) != 1 {
		t.Fatal("reinstalled dependency treated as deleted", q)
	}
	active = `[{"id":"part","size_bytes":7},{"id":"main","size_bytes":7}]`
	if q = preview(); len(q.Cleanup) != 1 || q.Cleanup[0].Name != "legacy.vpk" || len(q.RemovedCards) != 0 {
		t.Fatal("reinstalled group in cleanup", q)
	}
}

func TestSyncRemovedCardsOnlyForUnblockedUniqueFiles(t *testing.T) {
	root := t.TempDir()
	record := serverSyncDeleted{ID: "part", WorkshopID: "123456789", Status: "removed", Library: json.RawMessage(`{"role":"dependency","group_id":"main","group_size":3,"group_workshop_id":"invalid"}`)}
	m := serverSyncManifest{Items: []serverSyncDeleted{record}}
	local := []ServerSyncLocal{{Name: "renamed.vpk", Title: "Part", WorkshopID: record.WorkshopID}}
	p := buildSyncPlan(defaultMapSyncServer, root, m, local)
	cards := syncRemovedCards(p.Cleanup, m.Items)
	if len(cards) != 1 || cards[0].Filename != "renamed.vpk" || cards[0].GroupWorkshopID != "" {
		t.Fatal(cards)
	}
	if len(syncRemovedCards(p.Cleanup, []serverSyncDeleted{record, record})) != 0 {
		t.Fatal("guessed ambiguous history")
	}
	p.matchDownloads([]*DownloadTask{{rootDir: root, WorkshopID: record.WorkshopID, Status: "paused"}}, nil)
	if len(syncRemovedCards(p.Cleanup, m.Items)) != 0 || len(p.ProtectedCleanup) != 1 {
		t.Fatal("queued file visible in retired group", p)
	}
}
