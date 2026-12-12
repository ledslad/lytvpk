package app

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSyncLibraryNoMixedSnapshotFallback(t *testing.T) {
	sum := strings.Repeat("b", 64)
	for _, rows := range []string{
		`[{"id":"a","size_bytes":4,"library":{},"sha256":"` + sum + `"}]`,
		`[{"id":"a","size_bytes":4,"library":{"sha256":"bad"},"sha256":"` + sum + `"}]`,
		`[{"id":"a","size_bytes":4,"sha256":"` + sum + `"},{"id":"b","size_bytes":4,"library":{"sha256":"` + sum + `"}}]`,
	} {
		var m serverSyncManifest
		if err := json.Unmarshal([]byte(rows), &m.Maps); err != nil {
			t.Fatal(err)
		}
		index, err := fetchSyncChecksums(nil, "other.test", &m)
		if err != nil || index.digest("a", 4) != "" || (len(m.Maps) == 2 && index.digest("b", 4) != sum) {
			t.Fatalf("mixed sources: %v %v", index, err)
		}
	}
}

func TestSyncCDDownloadRequiresCurrentLibraryAndShare(t *testing.T) {
	const id = "123456789"
	const link = communityMapWebsite + "/d/" + id + ".vpk"
	next, old := strings.Repeat("a", 64), strings.Repeat("b", 64)
	root := t.TempDir()
	for _, tc := range []struct {
		name, library, share     string
		size                     int64
		cloud, duplicate, noLink bool
	}{
		{"match", strings.ToUpper(next), next, 4, false, false, false},
		{"same-size stale", next, old, 4, false, false, false},
		{"wrong size", next, next, 3, false, false, false},
		{"cloud stale without catalog", next, old, 3, true, false, true},
		{"cloud without digest", next, "", 4, true, false, false},
		{"cloud before Next digest", "", old, 4, true, false, false},
		{"bad Share hash", next, "bad", 4, false, false, false},
		{"bad Next hash", "bad", old, 4, false, false, false},
		{"missing Next hash", "", old, 4, false, false, false},
		{"duplicate", next, next, 4, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote := ServerSyncMap{ID: id, WorkshopID: id, Size: 4, SHA256: old, DownloadURL: link, card: SyncMapCard{SHA256: tc.library}}
			if tc.noLink {
				remote.DownloadURL = ""
			}
			m := serverSyncManifest{Maps: []ServerSyncMap{remote}}
			entry := syncChecksumEntry{Name: id + ".VPK", Size: tc.size, SHA256: tc.share, CloudSyncing: tc.cloud}
			share := syncChecksumIndex{}
			share.add(entry)
			if tc.duplicate {
				entry.Name = id + ".vpk"
				share.add(entry)
			}
			index, err := fetchSyncChecksums(nil, communityMapServer, &m)
			if err != nil {
				t.Fatal(err)
			}
			applySyncChecksums(&m, index, share)
			got := m.Maps[0]
			want := next
			if !strings.EqualFold(tc.library, next) {
				want = ""
			}
			if got.SHA256 != want || (got.SourceProblem == cloudSyncMessage) != tc.cloud {
				t.Fatalf("lost Next authority or cloud state: %+v", got)
			}
			if tc.name == "match" {
				if got.DownloadURL != link+"?sha256="+next {
					t.Fatal("missing hash pin", got)
				}
				return
			}
			if got.DownloadURL != "" || got.SourceProblem == "" {
				t.Fatal("unsafe Share source", got)
			}
			local := []ServerSyncLocal{{Name: id + ".vpk", Size: 4}}
			for _, digest := range []string{next, old} {
				p := buildSyncPlanWithDigests(communityMapServer, root, m, local, false, true, nil, syncFileDigests{id + ".vpk": {size: 4, sum: digest}})
				state := "mismatch"
				switch {
				case digest == want:
					state = "verified"
				case tc.cloud:
					state = "syncing"
				case want == "":
					state = "unavailable"
				}
				if len(p.Replacements)+len(p.Missing) != 0 || len(p.Installed) != 1 || p.Installed[0].Verification != state {
					t.Fatalf("unexpected repair or verification: %+v", p)
				}
			}
			p := buildSyncPlanWithVerification(communityMapServer, root, m, nil, false, true)
			p.matchDownloads([]*DownloadTask{{ID: "1", rootDir: root, Status: "failed", serverMap: &remote}}, m.Maps)
			if len(p.Missing) != 0 || len(p.Unresolved) != 1 {
				t.Fatal("retry restored an untrusted link", p)
			}
		})
	}
}

func TestSyncLibraryApprovalAndPostcheck(t *testing.T) {
	isolatePersistentDownloadTasks(t)
	root := t.TempDir()
	good := fmt.Sprintf("%x", sha256.Sum256([]byte("file")))
	other := strings.Repeat("b", 64)
	next, share, version := good, good, "v1"
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	postcheck := false
	http.DefaultTransport = workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == "https://"+communityMapServer+publicMapsPath+"?"+mapSyncLibraryQuery {
			return workshopJSONResponse(r, fmt.Sprintf(`{"complete":true,"snapshot_id":"stable","generated_at":%q,"maps":[{"id":"part","size_bytes":4,"sha256":%q,"library":{"sha256":%q,"thumbnail_version":%q,"author_name":%q,"title":%q,"preview_url":%q}}]}`, time.Now().Format(time.RFC3339Nano), other, next, version, version, version, version)), nil
		}
		if postcheck {
			t.Fatalf("postcheck requested %s", r.URL)
		}
		switch r.URL.String() {
		case "https://" + communityMapServer + publicMapsPath + "/deleted?limit=1000&offset=0&" + mapSyncLibraryQuery:
			return workshopJSONResponse(r, `{"complete":true,"snapshot_id":"stable","items":[],"total":0}`), nil
		case communityMapCatalogURL:
			return workshopJSONResponse(r, `{"files":[{"id":"part.vpk","name":"part.vpk","category":"maps","size":4,"download_url":"/d/part.vpk"}]}`), nil
		case communityMapWebsite + syncChecksumsPath:
			return workshopJSONResponse(r, fmt.Sprintf(`{"files":[{"name":"part.vpk","size":4,"sha256":%q}]}`, share)), nil
		}
		t.Fatalf("unexpected request %s", r.URL)
		return nil, nil
	})
	a := &App{rootDir: root}
	for _, verify := range []bool{false, true} {
		next, share, version = good, good, "v1"
		preview := func() ServerMapSyncPreview {
			p, err := a.PreviewServerMapSync(false, verify)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
		p := preview()
		if len(p.Missing) != 1 || p.Missing[0].SHA256 != good || p.Missing[0].DownloadURL != communityMapWebsite+"/d/part.vpk?sha256="+good {
			t.Fatal("unpinned download", p)
		}
		version = "v2"
		if q := preview(); q.ID != p.ID || q.MapCards[0].Thumbnail == p.MapCards[0].Thumbnail {
			t.Fatal("display metadata changed authorization")
		}
		next = other
		if result, err := a.DownloadServerMap(p.ID, "part", true); err == nil || result.Queued != 0 {
			t.Fatal("accepted stale download authorization")
		}
		if q := preview(); len(q.Missing)+len(q.Replacements) != 0 || len(q.Unresolved) != 1 {
			t.Fatal("downloadable despite stale Share", q)
		}
		share = other
		if q := preview(); q.ID == p.ID || len(q.Missing) != 1 || q.Missing[0].SHA256 != other {
			t.Fatal("changed digest did not invalidate approval", q)
		}
	}
	postcheck = true
	next = good
	if err := os.WriteFile(filepath.Join(root, "part.vpk"), []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	idx, err := fetchSyncChecksums(syncSourceClient(time.Second), communityMapServer, nil)
	if err != nil {
		t.Fatal(err)
	}
	check := newSyncCheck(communityMapServer, ServerSyncMap{ID: "part", Size: 4})
	check.verify(root, "part.vpk", communityMapServer, idx)
	if check.State != "verified" || check.ExpectedSHA256 != good {
		t.Fatal("postcheck did not use current Next", check)
	}
}
