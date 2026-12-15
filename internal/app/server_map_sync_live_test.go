//go:build integration

package app

import (
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// No App startup, addons directory, images, deletion history or file transfers.
func TestLiveCDNextShareLibrary(t *testing.T) {
	const base = "https://cd.fastbot.top"
	allowed := map[string]bool{
		base + "/api/public/maps?sync_mode=allowlist-v1&sync_protection=v1&library=v1&display_library=v1": true,
		"https://l4d2.fastbot.top/api/v1/catalog":                                                         true,
		"https://l4d2.fastbot.top/api/v1/map-checksums":                                                   true,
	}
	client := syncSourceClient(30 * time.Second)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.Transport = workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || !allowed[r.URL.String()] {
			return nil, fmt.Errorf("request outside read-only scope: %s %s", r.Method, r.URL)
		}
		delete(allowed, r.URL.String())
		return http.DefaultTransport.RoundTrip(r)
	})
	m, err := fetchCurrentSyncMaps(client, base)
	if err != nil {
		t.Fatal(err)
	}
	index, err := fetchSyncChecksums(client, communityMapServer, &m)
	if err != nil {
		t.Fatal(err)
	}
	attachServerMapDownloads(client, communityMapServer, &m, true)
	share, err := fetchChecksumFiles(client, communityMapWebsite)
	if err != nil {
		t.Fatal(err)
	}
	links := make(map[string]string)
	for _, file := range m.Maps {
		if file.DownloadURL != "" {
			links[file.ID] = file.DownloadURL
		}
	}
	applySyncChecksums(&m, index, share)
	roles := make(map[string]int)
	seen := make(map[string]bool)
	groups := make(map[string][]SyncMapCard)
	for _, card := range (&App{}).syncMapCards(communityMapServer, m.Maps) {
		if card.ID == "" || seen[card.ID] {
			t.Fatalf("missing or duplicate file ID %q", card.ID)
		}
		seen[card.ID] = true
		roles[card.Role]++
		switch card.Role {
		case "main", "dependency":
			groups[card.GroupID] = append(groups[card.GroupID], card)
		case "single", "shared":
			if card.GroupID != card.ID {
				t.Errorf("unexpected standalone group: %q -> %q", card.ID, card.GroupID)
			}
		default:
			t.Fatalf("unknown role %q for %q", card.Role, card.ID)
		}
	}
	for id, group := range groups {
		parts := make(map[int]bool)
		main := 0
		for _, card := range group {
			if card.Role == "main" {
				main++
			}
			if (card.Role == "main") != (card.ID == id) {
				t.Fatalf("group %q: unexpected %s file %q", id, card.Role, card.ID)
			}
			// Explicit dependency groups need not have volume numbers.
			if card.Part == 0 && card.PartTotal == 0 {
				continue
			}
			if card.PartTotal != len(group) || card.Part < 1 || card.Part > len(group) || parts[card.Part] {
				t.Fatalf("group %s (%d files): %s %s part %d/%d", id, len(group), card.Role, card.ID, card.Part, card.PartTotal)
			}
			parts[card.Part] = true
		}
		if main != 1 {
			t.Fatalf("group %q has %d main files", id, main)
		}
		if len(parts) != 0 && len(parts) != len(group) {
			t.Fatalf("group %q has incomplete numbering", id)
		}
		t.Logf("group=%q parts=%d", id, len(group))
	}
	var valid, equal, cloud, pinned int
	for _, file := range m.Maps {
		sum := strings.ToLower(file.card.SHA256)
		if raw, err := hex.DecodeString(sum); err != nil || len(raw) != 32 || file.Size <= 0 {
			sum = ""
		} else {
			valid++
		}
		if file.SHA256 != sum {
			t.Fatalf("%s did not use Next SHA-256", file.ID)
		}
		entry := share[strings.ToLower(file.ID+".vpk")]
		matches := sum != "" && entry.Size == file.Size && strings.EqualFold(entry.SHA256, sum)
		if matches {
			equal++
		}
		if entry.CloudSyncing {
			cloud++
			if file.SourceProblem != cloudSyncMessage {
				t.Fatalf("%s lost cloud status", file.ID)
			}
		}
		want := ""
		if link := links[file.ID]; link != "" && matches && !entry.CloudSyncing {
			want = link + "?sha256=" + sum
			pinned++
		} else {
			t.Logf("blocked=%q NextHash=%t sameVersion=%t cloud=%t", file.ID, sum != "", matches, entry.CloudSyncing)
		}
		if file.DownloadURL != want {
			t.Fatalf("%s incorrect Share admission", file.ID)
		}
	}
	t.Logf("checked=%s Next=%s maps=%d roles=%v groups=%d hashes=%d Share=%d catalogCandidates=%d matched=%d cloud=%d pinned=%d blocked=%d",
		time.Now().Format(time.RFC3339), m.GeneratedAt, len(m.Maps), roles, len(groups), valid, len(share), len(links), equal, cloud, pinned, len(m.Maps)-pinned)
	if len(allowed) != 0 || len(groups) == 0 || roles["dependency"] == 0 || pinned == 0 {
		t.Fatal("live snapshots did not exercise groups and verified downloads")
	}
}
