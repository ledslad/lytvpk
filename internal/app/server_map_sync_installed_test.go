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
