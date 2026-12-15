package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestMapSyncSteamCoverRequiresExactID(t *testing.T) {
	for _, id := range []string{"2859914637", "3478461158"} {
		client := &http.Client{Transport: workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method != "POST" || r.URL.String() != steamMapCoverEndpoint || r.FormValue("publishedfileids[0]") != "2859914637" {
				t.Fatal("wrong Steam request")
			}
			body := `{"response":{"publishedfiledetails":[{"result":1,"publishedfileid":"` + id + `","preview_url":"cover"}]}}`
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		cover, err := steamMapPreview(client, "2859914637")
		if (err == nil && cover == "cover") != (id == "2859914637") {
			t.Fatal("mismatched ID returned a cover")
		}
	}
}

func TestMapSyncCardsSeparateGroupAndWorkshopTargets(t *testing.T) {
	const parent, part = "2274787444", "2621559814"
	manifest := serverSyncManifest{Maps: []ServerSyncMap{
		{ID: parent, WorkshopID: parent, Size: 100}, {ID: part, WorkshopID: parent, Size: 200, card: SyncMapCard{GroupID: "server-map"}},
	}}
	plan := buildSyncPlan(communityMapServer, t.TempDir(), manifest, nil)
	cards := (&App{}).syncMapCards(communityMapServer, manifest.Maps)
	if len(cards) != 2 || cards[0].GroupID != "" || cards[1].GroupID != "server-map" || cards[1].Workshop != part || plan.Missing[1].WorkshopID != part {
		t.Fatalf("display group changed the download identity: %+v %+v", cards, plan.Missing)
	}
	manifest.Maps[1].card.Author = "new author"
	if buildSyncPlan(communityMapServer, plan.Directory, manifest, nil).ID != plan.ID {
		t.Fatal("display-only metadata invalidated approval")
	}
	if _, err := (&App{}).GetSyncMapCover("../invalid"); err == nil {
		t.Fatal("accepted invalid Workshop ID")
	}
}

func TestSyncLibraryWireAndApprovalIsolation(t *testing.T) {
	client := &http.Client{Transport: workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.RequestURI() != "/api/public/maps?sync_mode=allowlist-v1&sync_protection=v1&library=v1&display_library=v1" {
			t.Fatalf("unexpected request: %s", r.URL)
		}
		return workshopJSONResponse(r, fmt.Sprintf(`{"complete":true,"allowlist_enabled":true,"snapshot_id":"same","generated_at":%q,"maps":[
		{"id":"a #中","workshop_id":"123456789","size_bytes":12,"sha256":"original","library":{"group_id":"map-a","role":"dependency","part":2,"part_total":3,"author_name":"author","campaigns":["name"],"chapter_count":4,"title":"title","preview_url":"https://untrusted.invalid/x","thumbnail_version":"a&b","sha256":"display","cover":"unsafe","id":"forged"}}]}`, time.Now().UTC().Format(time.RFC3339Nano))), nil
	})}
	m, err := fetchSyncManifest(client, "https://gd.fastbot.top")
	if err != nil {
		t.Fatal(err)
	}
	card := (&App{}).syncMapCards("gd.fastbot.top", m.Maps)[0]
	if card.GroupID != "map-a" || card.Role != "dependency" || card.Part != 2 || card.PartTotal != 3 || card.ID != "a #中" || card.Author != "author" || card.Chapters != 4 || len(card.Campaigns) != 1 || card.Title != "title" || card.Cover != "" || card.SHA256 != "display" || card.Thumbnail != "https://gd.fastbot.top/api/public/maps/a%20%23%E4%B8%AD/thumbnail?v=a%26b" {
		t.Fatalf("card: %+v", card)
	}
	data, err := json.Marshal(m.Maps[0])
	if err != nil || strings.Contains(string(data), "library") || m.Maps[0].SHA256 != "original" {
		t.Fatalf("leaked into download: %s, %v", data, err)
	}
	root := t.TempDir()
	m.AllowlistEnabled = false
	before := buildSyncPlan("gd.fastbot.top", root, m, nil)
	m.Maps[0].card = SyncMapCard{SHA256: card.SHA256}
	if len(before.Missing) != 1 || before.ID != buildSyncPlan("gd.fastbot.top", root, m, nil).ID {
		t.Fatal("display fields affected approval")
	}
}

func TestSyncGroupNeverExpandsConsent(t *testing.T) {
	p := serverMapSyncPlan{ServerMapSyncPreview: ServerMapSyncPreview{
		MapCards: []SyncMapCard{{ID: "main", GroupID: "main", Role: "main"}, {ID: "a", GroupID: "main", Role: "dependency"}, {ID: "b", GroupID: "main", Role: "dependency"}, {ID: "c", GroupID: "main", Role: "shared"}, {ID: "d", GroupID: "other", Role: "dependency"}},
		Missing:  []ServerSyncMap{{ID: "main", WorkshopID: "123456789", Size: 10}, {ID: "a", DownloadURL: "https://example.test/a", Size: 20}, {ID: "b"}, {ID: "c"}, {ID: "d"}},
		Cleanup:  []ServerSyncLocal{{Name: "old.vpk"}}, Replacements: []ServerSyncLocal{{Name: "B.vpk"}},
	}}
	for _, ids := range [][]string{nil, {"main"}, {"main", "main"}, {"main", "b"}, {"main", "c"}, {"main", "d"}, {"main", "A"}} {
		copy := p
		if copy.selectMissingGroup("main", ids) == nil {
			t.Fatalf("unsafe group accepted: %v", ids)
		}
	}
	copy := p
	if err := copy.selectMissingGroup("main", []string{"main", "a"}); err != nil || len(copy.Missing) != 2 || copy.Bytes != 30 || len(copy.Cleanup)+len(copy.Replacements) != 0 || requireServerMapSyncConfirmation(copy, false) == nil {
		t.Fatalf("group selection: %+v, %v", copy, err)
	}
	p.MapCards[1].GroupID = "other"
	if p.selectMissingGroup("main", []string{"main", "a"}) == nil {
		t.Fatal("regrouped item still accepted")
	}
}
