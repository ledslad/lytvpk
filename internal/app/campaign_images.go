package app

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/image/draw"
	"l4d2-manager-next/pkg/valve/vpk"
)

// Serve only the 14 known backgrounds from the player's copy of the game.
// No URL component is ever passed to the filesystem.
func CampaignImages(addons func() string) http.Handler {
	names := make(map[string]string)
	for i, name := range strings.Fields("campaign1 darkcarnival swampfever campaign4 theparish thepassing the_sacrifice nomercy crashcourse deathtoll deadair bloodharvest coldstream laststand") {
		if name != "the_sacrifice" {
			name += "_widescreen"
		}
		names[fmt.Sprintf("/campaigns/c%d.jpg", i+1)] = "loadingscreen_" + name
	}
	var mu sync.Mutex
	var root string
	var cache map[string][]byte
	load := func(dir, name string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if root != dir {
			root, cache = dir, make(map[string][]byte)
		}
		if data := cache[name]; data != nil {
			return data, nil
		}
		for _, pack := range []string{"update", "left4dead2_dlc3", "left4dead2_dlc2", "left4dead2_dlc1", "left4dead2"} {
			data, err := campaignTexture(filepath.Join(dir, pack, "pak01"), name)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			cache[name] = data
			return data, nil
		}
		return nil, os.ErrNotExist
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := names[r.URL.Path]
		dir := filepath.Clean(addons())
		if name == "" || r.Method != http.MethodGet || !filepath.IsAbs(dir) || !strings.EqualFold(filepath.Base(dir), "addons") || !strings.EqualFold(filepath.Base(filepath.Dir(dir)), "left4dead2") {
			http.NotFound(w, r)
			return
		}
		data, err := load(filepath.Dir(filepath.Dir(dir)), name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.Write(data)
	})
}

func campaignTexture(prefix, name string) ([]byte, error) {
	pack := vpk.Dir(prefix)
	defer pack.Close()
	archive, err := pack.ReadArchive()
	if err != nil {
		return nil, err
	}
	for _, f := range archive.Files {
		if f.Dir != "materials/vgui" || f.Base != name || f.Ext != "vtf" {
			continue
		}
		if f.Size() < 80 || f.Size() > 4<<20 {
			return nil, errors.New("invalid campaign texture size")
		}
		b, err := f.Bytes(pack)
		if err != nil {
			return nil, err
		}
		if crc32.ChecksumIEEE(b) != f.CRC {
			return nil, errors.New("invalid campaign texture checksum")
		}
		return campaignJPEG(b)
	}
	return nil, os.ErrNotExist
}

func campaignJPEG(b []byte) ([]byte, error) {
	le := binary.LittleEndian
	if len(b) < 80 || string(b[:4]) != "VTF\x00" || le.Uint32(b[52:]) != 13 || le.Uint16(b[24:]) != 1 {
		return nil, errors.New("expected single-frame DXT1 texture")
	}
	w, h := int(le.Uint16(b[16:])), int(le.Uint16(b[18:]))
	if (w != 1024 && w != 2048) || h != 1024 || len(b) < 80+w*h/2 {
		return nil, errors.New("unsupported loading screen dimensions")
	}
	// The largest mip is last in these stock loading screens.
	pixels := b[len(b)-w*h/2:]
	src := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y += 4 {
		for x := 0; x < w; x += 4 {
			decodeCampaignBlock(src, x, y, pixels[:8])
			pixels = pixels[8:]
		}
	}
	dst := image.NewRGBA(image.Rect(0, 0, 960, 464))
	draw.CatmullRom.Scale(dst, image.Rect(0, -36, 960, 504), src, src.Bounds(), draw.Src, nil)
	var out bytes.Buffer
	err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 93})
	return out.Bytes(), err
}

func decodeCampaignBlock(dst *image.RGBA, x, y int, block []byte) {
	var colors [4]color.RGBA
	a, b := binary.LittleEndian.Uint16(block), binary.LittleEndian.Uint16(block[2:])
	for i, c := range [2]uint16{a, b} {
		r, g, bl := uint8(c>>11), uint8(c>>5)&63, uint8(c)&31
		colors[i] = color.RGBA{r<<3 | r>>2, g<<2 | g>>4, bl<<3 | bl>>2, 255}
	}
	mix := func(l, r int) color.RGBA {
		avg := func(a, b uint8) uint8 { return uint8((int(a)*l + int(b)*r) / (l + r)) }
		return color.RGBA{avg(colors[0].R, colors[1].R), avg(colors[0].G, colors[1].G), avg(colors[0].B, colors[1].B), 255}
	}
	if a > b {
		colors[2], colors[3] = mix(2, 1), mix(1, 2)
	} else {
		colors[2], colors[3] = mix(1, 1), color.RGBA{A: 255}
	}
	for j, row := range block[4:8] {
		for i := range 4 {
			dst.SetRGBA(x+i, y+j, colors[(row>>(2*i))&3])
		}
	}
}
