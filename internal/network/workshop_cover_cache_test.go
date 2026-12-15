package network

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestWorkshopCoverRestartReusesIndexAndImageWithoutNetwork(t *testing.T) {
	dir := t.TempDir()
	instance := func(port int) *ImageProxyServer {
		p := newWorkshopThumbnailProxy(nil)
		p.diskDir = dir
		p.client.Transport = nativeThumbnailRoundTrip(func(r *http.Request) (*http.Response, error) {
			t.Fatal("cache hit attempted to fetch from Steam")
			return nil, nil
		})
		return &ImageProxyServer{port: port, thumbnails: p}
	}
	first := instance(1234)
	first.RememberWorkshopCover("3478461158", nativeThumbnailFixtureURL)
	data := nativeThumbnailGIF(t)
	key := workshopThumbnailCacheKey{url: nativeThumbnailFixtureURL + "?" + workshopThumbnailCDNQuery}
	first.thumbnails.saveThumbnail(key, data)
	second := instance(4321)
	local := second.CachedWorkshopCover("3478461158", true)
	if !strings.HasPrefix(local, "http://127.0.0.1:4321/thumbnail?") || strings.Contains(local, first.thumbnails.token) {
		t.Fatal("did not rebuild proxy URL for new session")
	}
	r := httptest.NewRecorder()
	second.thumbnails.serve(r, httptest.NewRequest(http.MethodGet, local, nil))
	if r.Code != 200 || !bytes.Equal(r.Body.Bytes(), data) {
		t.Fatal("disk thumbnail not served")
	}
	second.RememberWorkshopCover("2859914637", "https://example.invalid/fake.png")
	if second.CachedWorkshopCover("2859914637", false) != "" {
		t.Fatal("untrusted URL cached")
	}
	path, _ := second.thumbnails.coverPath(workshopThumbnailCacheKey{url: "workshop:3478461158"})
	if err := os.WriteFile(path+".url", []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if second.CachedWorkshopCover("3478461158", false) != "" {
		t.Fatal("accepted damaged cover index")
	}
}

func TestWorkshopCoverDiskIntegrity(t *testing.T) {
	p := workshopThumbnailProxy{diskDir: t.TempDir()}
	k := workshopThumbnailCacheKey{url: "cover"}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	p.saveThumbnail(k, buf.Bytes())
	if frame, ok := p.loadThumbnail(k); !ok || frame.mime != "image/png" || !bytes.Equal(frame.data, buf.Bytes()) {
		t.Fatal("disk cache miss")
	}
	path, _ := p.coverPath(k)
	old := time.Now().Add(-15 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.loadThumbnail(k); ok {
		t.Fatal("expired image accepted")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 1
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.loadThumbnail(k); ok {
		t.Fatal("damaged image accepted")
	}
}

func TestSelectedRouteRuntimeReuseAndFailure(t *testing.T) {
	s := IPSelector{cachedBestIP: "192.0.2.1", lastCheck: time.Now().Add(-31 * time.Minute)}
	if s.GetCachedBestIP() != "192.0.2.1" {
		t.Fatal("runtime result expired")
	}
	s.cachedBestIP = "192.0.2.2"
	s.lastCheck = time.Now()
	s.MarkFailed("192.0.2.2")
	if s.GetCachedBestIP() != "" || !s.failedUntil["192.0.2.2"].After(time.Now()) {
		t.Fatal("failed IP reused")
	}
}
