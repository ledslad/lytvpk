package network

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func thumbnailDirectory() string {
	base, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	dir := filepath.Join(base, "LytVPK", "covers-v1")
	if os.MkdirAll(dir, 0700) != nil {
		return ""
	}
	return dir
}

// 1024 bounded slots, no directory sweeps. A collision is a cache miss.
func (s *workshopThumbnailProxy) coverPath(k workshopThumbnailCacheKey) (string, [32]byte) {
	digest := sha256.Sum256([]byte(k.url))
	return filepath.Join(s.diskDir, fmt.Sprintf("%03x.cover", binary.BigEndian.Uint16(digest[:2])%1024)), digest
}

func (s *workshopThumbnailProxy) loadThumbnail(k workshopThumbnailCacheKey) (workshopThumbnailFrame, bool) {
	var empty workshopThumbnailFrame
	path, key := s.coverPath(k)
	data := s.readCoverRecord(path, key, workshopThumbnailFrameOutput, 14*24*time.Hour)
	if data == nil {
		return empty, false
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || max(cfg.Width, cfg.Height) > workshopThumbnailEdge || (format != "jpeg" && format != "png" && format != "gif") {
		return empty, false
	}
	return workshopThumbnailFrame{mime: http.DetectContentType(data), data: data, expires: time.Now().Add(workshopThumbnailCacheAge)}, true
}

func (s *workshopThumbnailProxy) readCoverRecord(path string, key [32]byte, limit int64, age time.Duration) []byte {
	if s.diskDir == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || time.Since(st.ModTime()) > age || st.Size() <= 64 || st.Size() > limit+64 {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, st.Size()))
	if err != nil || int64(len(raw)) != st.Size() || !bytes.Equal(raw[:32], key[:]) {
		return nil
	}
	data := raw[64:]
	digest := sha256.Sum256(data)
	if !bytes.Equal(raw[32:64], digest[:]) {
		return nil
	}
	return data
}

func (s *workshopThumbnailProxy) saveThumbnail(k workshopThumbnailCacheKey, data []byte) {
	if s.diskDir == "" || len(data) > workshopThumbnailFrameOutput {
		return
	}
	path, key := s.coverPath(k)
	s.writeCoverRecord(path, key, data)
}

func (s *workshopThumbnailProxy) writeCoverRecord(path string, key [32]byte, data []byte) {
	digest := sha256.Sum256(data)
	f, err := os.CreateTemp(s.diskDir, ".cover-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(append(key[:], digest[:]...), data...))
	if f.Close() != nil || err != nil {
		return
	}
	// Cache writes are optional; use an atomic replacement even on collisions.
	_ = os.Rename(f.Name(), path)
}

// Keep only Steam URLs, never the process-specific localhost port or token.
func (s *ImageProxyServer) CachedWorkshopCover(id string, preferIP bool) string {
	path, key := s.thumbnails.coverPath(workshopThumbnailCacheKey{url: "workshop:" + id})
	source := s.thumbnails.readCoverRecord(path+".url", key, 512, 14*24*time.Hour)
	return s.WorkshopThumbnailURL(string(source), preferIP)
}

func (s *ImageProxyServer) RememberWorkshopCover(id, source string) {
	canonical, ok := canonicalWorkshopThumbnailURL(source)
	if !ok || s.thumbnails.diskDir == "" || id == "" {
		return
	}
	path, key := s.thumbnails.coverPath(workshopThumbnailCacheKey{url: "workshop:" + id})
	if string(s.thumbnails.readCoverRecord(path+".url", key, 512, 14*24*time.Hour)) != canonical.String() {
		s.thumbnails.writeCoverRecord(path+".url", key, []byte(canonical.String()))
	}
}

func (s *workshopThumbnailProxy) imageIP() string {
	if s.selector == nil {
		return ""
	}
	ip := s.selector.GetCachedBestIP()
	if ip == "" || ip == s.selector.GetFixedIP() {
		return ip
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ip == s.failedImageIP && time.Now().Before(s.imageRetryAt) {
		return ""
	}
	return ip
}

func (s *workshopThumbnailProxy) imageFailed(ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failedImageIP, s.imageRetryAt = ip, time.Now().Add(10*time.Minute)
}
