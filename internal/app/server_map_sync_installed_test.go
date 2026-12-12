package app

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestMapSyncInstalledShowsLocalFilenamesAndSeparateParts(t *testing.T) {
	manifest := serverSyncManifest{Maps: []ServerSyncMap{
		{ID: "123456789", WorkshopID: "123456789", Title: "Campaign", Size: 80},
		{ID: "123456790", WorkshopID: "123456789", Title: "Campaign", Size: 50},
		{ID: "extra", Size: 42}, {ID: "missing", WorkshopID: "333333333"},
	}}
	local := []ServerSyncLocal{
		{Name: "renamed.vpk", WorkshopID: "123456789", Size: 78},
		{Name: "123456790.vpk", WorkshopID: "123456790", Size: 50},
		{Name: "Extra.VPK", Title: "Bonus", Size: 42},
		{Name: "other.vpk", Size: 123},
	}
	p := buildSyncPlan(defaultMapSyncServer, t.TempDir(), manifest, local)
	if p.Present != 3 || len(p.Installed) != 3 || len(p.Missing) != 1 || p.Installed[0].Filename != "renamed.vpk" || p.Installed[0].Size != 78 || p.Installed[1].ID != "123456790" || p.Installed[2].Title != "Bonus" {
		t.Fatalf("wrong installed files: %+v", p)
	}
}

func TestMapSyncInstalledKeepsWorkshopPartTitles(t *testing.T) {
	const campaign = "虚伪黎明(Dawn's Deception)"
	for _, tc := range []struct{ id, localID, remote, local, want string }{
		{"3478461158", "3478461158", "3478461158", campaign + "PART1", campaign + "PART1"},
		{"3478934394", "3478934394", campaign, campaign + "PART2\n", campaign + "PART2"},
		{"3478934394", "3478461158", campaign, campaign + "PART1", campaign},
		{"3478934394", "3478934394", campaign + "PART2", campaign, campaign + "PART2"},
	} {
		var p serverMapSyncPlan
		p.recordInstalled(ServerSyncMap{ID: tc.id, WorkshopID: tc.id, Title: tc.remote}, ServerSyncLocal{WorkshopID: tc.localID, Title: tc.local})
		if p.Installed[0].Title != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.id, p.Installed[0].Title, tc.want)
		}
	}
}

func TestMapSyncInstalledOnlyListsVerifiedFilesAfterHashCheck(t *testing.T) {
	root := t.TempDir()
	var manifest serverSyncManifest
	for _, name := range []string{"ok", "bad"} {
		if err := os.WriteFile(filepath.Join(root, name+".vpk"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		manifest.Maps = append(manifest.Maps, ServerSyncMap{ID: name, Size: int64(len(name)), DownloadURL: "https://example.test/" + name, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("ok")))})
	}
	local, err := scanSyncLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	p := buildSyncPlanWithVerification(defaultMapSyncServer, root, manifest, local, true, true)
	if len(p.Installed) != 1 || p.Installed[0].ID != "ok" || len(p.Replacements) != 1 || p.Replacements[0].Name != "bad.vpk" {
		t.Fatalf("wrong verified list: %+v", p)
	}
}
