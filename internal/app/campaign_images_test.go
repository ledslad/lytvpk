package app

import (
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http/httptest"
	"os"
	"testing"
)

func TestCampaignBlockOrientation(t *testing.T) {
	dst := image.NewRGBA(image.Rect(0, 0, 4, 4))
	decodeCampaignBlock(dst, 0, 0, []byte{0, 248, 31, 0, 4, 0, 85, 85})
	red, blue := color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 255, 255}
	if dst.RGBAAt(0, 0) != red || dst.RGBAAt(1, 0) != blue || dst.RGBAAt(0, 3) != blue {
		t.Fatal("incorrect DXT1 pixel order")
	}
	if _, err := campaignJPEG(make([]byte, 79)); err == nil {
		t.Fatal("accepted truncated texture")
	}
}

func TestCampaignImagesLimitPaths(t *testing.T) {
	dir := t.TempDir()
	h := CampaignImages(func() string { return dir })
	for _, path := range []string{"/campaigns/../c1.jpg", "/campaigns/c15.jpg", "/campaigns/c1.jpg", "/other"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 404 {
			t.Fatal(path, w.Code)
		}
	}
}

func TestInstalledCampaignImages(t *testing.T) {
	dir := os.Getenv("LYTVPK_TEST_ADDONS")
	if dir == "" {
		t.Skip("requires local game installation")
	}
	h := CampaignImages(func() string { return dir })
	for n := 1; n <= 14; n++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", fmt.Sprintf("/campaigns/c%d.jpg", n), nil))
		img, err := jpeg.Decode(w.Body)
		if err != nil || img.Bounds() != image.Rect(0, 0, 960, 464) {
			t.Fatalf("campaign %d: %d %v", n, w.Code, err)
		}
	}
}
