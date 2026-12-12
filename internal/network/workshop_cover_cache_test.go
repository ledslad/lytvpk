package network

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"testing"
	"time"
)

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

func TestSelectedRouteExpiryAndFailure(t *testing.T) {
	s := IPSelector{cachedBestIP: "192.0.2.1", lastCheck: time.Now().Add(-31 * time.Minute)}
	if s.GetCachedBestIP() != "" {
		t.Fatal("expired IP selected")
	}
	s.cachedBestIP = "192.0.2.2"
	s.lastCheck = time.Now()
	s.MarkFailed("192.0.2.2")
	if s.GetCachedBestIP() != "" || !s.failedUntil["192.0.2.2"].After(time.Now()) {
		t.Fatal("failed IP reused")
	}
}
