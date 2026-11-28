package app

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVPKListThumbnailPreservesFullPreview(t *testing.T) {
	var original bytes.Buffer
	if err := jpeg.Encode(&original, image.NewGray(image.Rect(0, 0, 1200, 900)), nil); err != nil {
		t.Fatal(err)
	}
	full := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(original.Bytes())
	directory := t.TempDir()
	name := filepath.Join(directory, "sample.vpk")
	sidecar := filepath.Join(directory, "sample.jpg")
	if err := os.WriteFile(sidecar, original.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	a.vpkCache.Store(name, &VPKFileCache{})

	thumbnail := a.GetVPKListThumbnail(name)
	_, encoded, _ := strings.Cut(thumbnail, ",")
	decoded, _, err := image.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)))
	if err != nil || decoded.Width != 160 || decoded.Height != 120 || len(thumbnail) >= len(full) {
		t.Fatalf("thumbnail size = %dx%d, bytes = %d/%d, err = %v", decoded.Width, decoded.Height, len(thumbnail), len(full), err)
	}
	if a.GetVPKPreviewImage(name) != full || a.GetVPKListThumbnail(name) != thumbnail || a.GetVPKListThumbnail("missing.vpk") != "" {
		t.Fatal("thumbnail changed or full preview was lost")
	}
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	if a.GetVPKPreviewImage(name) != "" || a.GetVPKListThumbnail(name) != "" {
		t.Fatal("preview bytes remained cached after removing the image")
	}
}
