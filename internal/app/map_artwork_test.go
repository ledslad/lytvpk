package app

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func artFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestMapArtLocalRestartAndDisplayOnly(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "workshop"), 0700); err != nil {
		t.Fatal(err)
	}
	artFile(t, filepath.Join(root, "main.vpk"), "none")
	part := filepath.Join(root, "workshop", "123456789.vpk")
	artFile(t, part, "photo")
	var manifest serverSyncManifest
	if err := json.Unmarshal([]byte(`{"maps":[
 {"id":"main","library":{"role":"single","group_id":"main","sha256":"real"},"display_library":{"role":"main","group_id":"main","sha256":"wrong"}},
 {"id":"123456789","library":{"role":"single","group_id":"123456789"},"display_library":{"role":"dependency","group_id":"main"}}]}`), &manifest); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	create := func() (*App, http.Handler) {
		a := &App{rootDir: root}
		h := MapImages(a)
		a.mapArt.store.Dir = cache
		a.mapArt.read = func(path string) ([]byte, error) {
			reads.Add(1)
			if path == part {
				return os.ReadFile(path)
			}
			return nil, nil
		}
		return a, h
	}
	get := func(h http.Handler, path string) string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Body.String()
	}
	a, h := create()
	cards := a.syncMapCards(communityMapServer, manifest.Maps)
	if !cards[0].DisplayOnly || !cards[1].DisplayOnly || cards[0].SHA256 != "real" {
		t.Fatal(cards)
	}
	p := serverMapSyncPlan{ServerMapSyncPreview: ServerMapSyncPreview{MapCards: cards, Missing: manifest.Maps}}
	if p.selectMissingGroup("main", []string{"main", "123456789"}) == nil {
		t.Fatal("display group authorized download")
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if got := get(h, cards[0].Artwork); got != "photo" {
				t.Errorf("bad artwork %q", got)
			}
		})
	}
	wg.Wait()
	again, h2 := create()
	if get(h2, cards[0].Artwork) != "photo" {
		t.Fatal("offline catalog lost image")
	}
	fresh := again.syncMapCards(communityMapServer, manifest.Maps)
	if get(h2, fresh[0].Artwork) != "photo" || reads.Load() != 2 {
		t.Fatalf("repeat decode, reads %d", reads.Load())
	}
	artFile(t, part, "replacement")
	changed := again.syncMapCards(communityMapServer, manifest.Maps)
	if changed[0].Artwork == fresh[0].Artwork || get(h2, changed[0].Artwork) != "replacement" || reads.Load() != 3 {
		t.Fatal("stale group")
	}
	artFile(t, filepath.Join(root, "main.jpg"), "new")
	if artFingerprint(part) == artFingerprint(filepath.Join(root, "main.vpk")) || again.syncMapCards(communityMapServer, manifest.Maps)[0].Artwork == changed[0].Artwork {
		t.Fatal("sidecar not noticed")
	}
}

type artTransport func(*http.Request) (*http.Response, error)

func (f artTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMapArtRemoteVersionAndOrigin(t *testing.T) {
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 4, 4)), nil); err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	hits := 0
	http.DefaultTransport = artTransport(func(r *http.Request) (*http.Response, error) {
		hits++
		if r.URL.Scheme != "https" || r.URL.Path != "/api/public/maps/test/thumbnail" {
			t.Fatal(r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(jpg.Bytes())), Header: make(http.Header)}, nil
	})
	cache := t.TempDir()
	for _, src := range []artRequest{{server: "a.example", id: "test", version: "v1"}, {server: "a.example", id: "test", version: "v1"}, {server: "a.example", id: "test", version: "v2"}, {server: "b.example", id: "test", version: "v2"}} {
		var s mapArtwork
		s.init()
		s.store.Dir = cache
		if data := s.resolve(src, src.server); !bytes.Equal(data, jpg.Bytes()) {
			t.Fatal("missing remote image")
		}
	}
	if hits != 3 {
		t.Fatalf("got %d requests", hits)
	}
}
