package parser

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadMapCoverPrefersSidecarThenAddonImage(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "map.vpk")
	red := color.NRGBA{R: 255, A: 255}
	green := color.NRGBA{G: 255, A: 255}
	writeMapCoverFixture(t, file, 1,
		mapCoverFixtureEntry{"addonimage.png", mapCoverPNG(t, 24, 12, green), 0x7fff},
		mapCoverFixtureEntry{"missions/map.txt", []byte("\"mission\" { \"posterImage\" \"poster\" }"), 0x7fff},
		mapCoverFixtureEntry{"materials/vgui/poster.vtf", mapCoverVTF(mapVTFDXT1, 4, 4, []byte{0, 248, 0, 0, 0, 0, 0, 0}), 0x7fff},
	)
	sidecar := filepath.Join(dir, "map.png")
	if err := os.WriteFile(sidecar, mapCoverPNG(t, 1024, 360, red), 0600); err != nil {
		t.Fatal(err)
	}
	checkMapCover(t, file, image.Pt(512, 180), red)
	if err := os.WriteFile(sidecar, []byte("invalid image"), 0600); err != nil {
		t.Fatal(err)
	}
	checkMapCover(t, file, image.Pt(24, 12), green)
}

func TestReadMapCoverMissionResolvesSplitVPK(t *testing.T) {
	file := filepath.Join(t.TempDir(), "map_dir.vpk")
	greenDXT5 := []byte{255, 0, 0, 0, 0, 0, 0, 0, 224, 7, 0, 0, 0, 0, 0, 0}
	writeMapCoverFixture(t, file, 2,
		mapCoverFixtureEntry{"missions/map.txt", []byte("\"mission\" { \"modes\" { \"image\" \"irrelevant\" } \"posterImage\" \"normal\" \"posterImage_widescreen\" \"Wide\" }"), 0x7fff},
		mapCoverFixtureEntry{"materials/VGUI/Wide.vmt", []byte("\"UnlitGeneric\" { \"$baseTexture\" \"vgui\\requiem\" }"), 0x7fff},
		mapCoverFixtureEntry{"materials/vgui/requiem.vtf", mapCoverVTF(mapVTFDXT5, 4, 4, greenDXT5), 0},
		mapCoverFixtureEntry{"materials/vgui/normal.vtf", mapCoverVTF(mapVTFDXT1, 4, 4, []byte{0, 248, 0, 0, 0, 0, 0, 0}), 0x7fff},
	)
	checkMapCover(t, file, image.Pt(4, 4), color.NRGBA{G: 255, A: 255})
	if err := os.Remove(filepath.Join(filepath.Dir(file), "map_000.vpk")); err != nil {
		t.Fatal(err)
	}
	checkMapCover(t, file, image.Pt(4, 4), color.NRGBA{R: 255, A: 255})
}

func TestReadMapCoverFallsBackToLoadingScreen(t *testing.T) {
	file := filepath.Join(t.TempDir(), "map.vpk")
	writeMapCoverFixture(t, file, 1,
		mapCoverFixtureEntry{"missions/map.txt", []byte("\"mission\" { \"posterImage\" \"../outside\" }"), 0x7fff},
		mapCoverFixtureEntry{"materials/vgui/loadingscreen_sample.vtf", mapCoverVTF(mapVTFDXT1, 4, 4, []byte{0, 248, 0, 0, 0, 0, 0, 0}), 0x7fff},
	)
	checkMapCover(t, file, image.Pt(4, 4), color.NRGBA{R: 255, A: 255})
}

func TestReadMapCoverSeparatesNoImageFromIOErrors(t *testing.T) {
	dir := t.TempDir()
	withoutCover := filepath.Join(dir, "map.vpk")
	writeMapCoverFixture(t, withoutCover, 1, mapCoverFixtureEntry{"addonimage.jpg", []byte("invalid"), 0x7fff})
	if data, err := ReadMapCover(withoutCover); err != nil || data != nil {
		t.Fatalf("malformed artwork: returned %d bytes, %v", len(data), err)
	}
	if _, err := ReadMapCover(filepath.Join(dir, "missing.vpk")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing VPK: %v", err)
	}
	file := filepath.Join(dir, "broken_dir.vpk")
	writeMapCoverFixture(t, file, 2,
		mapCoverFixtureEntry{"addonimage.vtf", mapCoverVTF(mapVTFDXT1, 4, 4, []byte{0, 248, 0, 0, 0, 0, 0, 0}), 1},
	)
	if err := os.Remove(filepath.Join(dir, "broken_001.vpk")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadMapCover(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing VPK volume: %v", err)
	}
}

func TestDecodeMapVTFFormatsAndBounds(t *testing.T) {
	for _, tt := range []struct {
		name   string
		format uint32
		pixel  []byte
		want   color.NRGBA
	}{
		{"DXT1", mapVTFDXT1, []byte{0, 248, 0, 0, 0, 0, 0, 0}, color.NRGBA{R: 255, A: 255}},
		{"DXT3", mapVTFDXT3, []byte{5, 0, 0, 0, 0, 0, 0, 0, 0, 0, 224, 7, 170, 0, 0, 0}, color.NRGBA{G: 85, A: 85}},
		{"DXT5", mapVTFDXT5, []byte{255, 0, 2, 0, 0, 0, 0, 0, 31, 0, 0, 0, 0, 0, 0, 0}, color.NRGBA{B: 255, A: 218}},
		{"RGB888", mapVTFRGB888, []byte{1, 2, 3}, color.NRGBA{R: 1, G: 2, B: 3, A: 255}},
		{"BGRA8888", mapVTFBGRA8888, []byte{3, 2, 1, 4}, color.NRGBA{R: 1, G: 2, B: 3, A: 4}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data := mapCoverVTF(tt.format, 1, 1, tt.pixel)
			img, ok := decodeMapVTF(data).(*image.NRGBA)
			if !ok || img.NRGBAAt(0, 0) != tt.want {
				t.Fatalf("decoded texture = %v, want %v", img, tt.want)
			}
			if decodeMapVTF(data[:len(data)-1]) != nil {
				t.Fatal("accepted a truncated VTF")
			}
			binary.LittleEndian.PutUint16(data[16:], 5000)
			if decodeMapVTF(data) != nil {
				t.Fatal("accepted oversized VTF")
			}
		})
	}
}

func TestDecodeMapVTFResourceOffsetAndMipmaps(t *testing.T) {
	base := mapCoverVTF(mapVTFRGB888, 2, 2, nil)
	binary.LittleEndian.PutUint32(base[8:], 4)
	binary.LittleEndian.PutUint32(base[12:], 88)
	base[56] = 2
	binary.LittleEndian.PutUint32(base[68:], 1)
	data := append(base, 0x30, 0, 0, 0, 92, 0, 0, 0, 9, 9, 9, 9)
	data = append(data, 1, 2, 3)
	data = append(data, bytes.Repeat([]byte{20, 40, 60}, 4)...)
	img, ok := decodeMapVTF(data).(*image.NRGBA)
	if !ok || img.NRGBAAt(1, 1) != (color.NRGBA{R: 20, G: 40, B: 60, A: 255}) {
		t.Fatalf("selected wrong resource or mip: %v", img)
	}
}

func TestReadInstalledMapCover(t *testing.T) {
	names := os.Getenv("LYTVPK_TEST_MAP_COVERS")
	if names == "" {
		t.Skip("requires paths to installed map VPKs")
	}
	for _, file := range filepath.SplitList(names) {
		t.Run(filepath.Base(file), func(t *testing.T) {
			data, err := ReadMapCover(file)
			if err != nil {
				t.Fatal(err)
			}
			img, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if err != nil || img.Width > 512 || img.Height > 288 {
				t.Fatalf("thumbnail (%dx%d, %d bytes): %v", img.Width, img.Height, len(data), err)
			}
			t.Logf("thumbnail %dx%d, %d bytes", img.Width, img.Height, len(data))
		})
	}
}

func mapCoverVTF(format uint32, width, height uint16, pixels []byte) []byte {
	data := make([]byte, 80)
	le := binary.LittleEndian
	copy(data, "VTF\x00")
	le.PutUint32(data[4:], 7)
	le.PutUint32(data[8:], 2)
	le.PutUint32(data[12:], uint32(len(data)))
	le.PutUint16(data[16:], width)
	le.PutUint16(data[18:], height)
	le.PutUint16(data[24:], 1)
	le.PutUint32(data[52:], format)
	data[56] = 1
	le.PutUint16(data[63:], 1)
	return append(data, pixels...)
}

func mapCoverPNG(t *testing.T, width, height int, fill color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.SetNRGBA(x, y, fill)
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

type mapCoverFixtureEntry struct {
	name   string
	data   []byte
	volume uint16
}

func writeMapCoverFixture(t *testing.T, file string, version uint32, entries ...mapCoverFixtureEntry) {
	t.Helper()
	var tree bytes.Buffer
	packs := make(map[uint16][]byte)
	type entryData struct {
		CRC     uint32
		Preload uint16
		Volume  uint16
		Offset  uint32
		Length  uint32
		End     uint16
	}
	for _, entry := range entries {
		dir, name := filepath.Split(entry.name)
		if dir == "" {
			dir = " "
		}
		ext := filepath.Ext(name)
		tree.WriteString(ext[1:] + "\x00" + strings.TrimSuffix(dir, "/") + "\x00" + strings.TrimSuffix(name, ext) + "\x00")
		pack := packs[entry.volume]
		meta := entryData{crc32.ChecksumIEEE(entry.data), 0, entry.volume, uint32(len(pack)), uint32(len(entry.data)), 0xffff}
		if err := binary.Write(&tree, binary.LittleEndian, meta); err != nil {
			t.Fatal(err)
		}
		tree.WriteString("\x00\x00")
		packs[entry.volume] = append(pack, entry.data...)
	}
	tree.WriteByte(0)
	var archive bytes.Buffer
	header := []uint32{0x55aa1234, version, uint32(tree.Len())}
	if version == 2 {
		header = append(header, uint32(len(packs[0x7fff])), 0, 0, 0)
	}
	if err := binary.Write(&archive, binary.LittleEndian, header); err != nil {
		t.Fatal(err)
	}
	archive.Write(tree.Bytes())
	archive.Write(packs[0x7fff])
	if err := os.WriteFile(file, archive.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	for volume, data := range packs {
		if volume == 0x7fff {
			continue
		}
		files := [...]string{"_000.vpk", "_001.vpk"}
		if err := os.WriteFile(strings.TrimSuffix(file, "_dir.vpk")+files[volume], data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func checkMapCover(t *testing.T, file string, size image.Point, want color.NRGBA) {
	t.Helper()
	data, err := ReadMapCover(file)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Size() != size {
		t.Fatalf("decoded size %v, want %v", img.Bounds().Size(), size)
	}
	got := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
	closeChannel := func(a, b byte) bool { return -6 <= int(a)-int(b) && int(a)-int(b) <= 6 }
	if !closeChannel(want.R, got.R) || !closeChannel(want.G, got.G) || !closeChannel(want.B, got.B) {
		t.Fatalf("decoded color %v, want %v", got, want)
	}
}
