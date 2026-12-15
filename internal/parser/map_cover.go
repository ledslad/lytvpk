package parser

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/image/draw"
	"l4d2-manager-next/pkg/valve/vpk"
)

const (
	maxMapCoverFile    = 8 << 20
	maxMapCoverPixels  = 8 << 20
	maxMapCoverEdge    = 4096
	maxMapCoverTree    = 16 << 20
	maxMapCoverWidth   = 512
	maxMapCoverHeight  = 288
	maxMapCoverArchive = 24 << 20
)

// ReadMapCover returns a JPEG fitted within 512 by 288 pixels. Missing or
// unusable artwork returns nil, nil. File I/O failures can be retried.
func ReadMapCover(filePath string) ([]byte, error) {
	base := strings.TrimSuffix(filePath, filepath.Ext(filePath))
	var readErr error
	for _, ext := range [...]string{".jpg", ".png", ".jpeg", ".gif"} {
		img, err := readMapSidecar(base + ext)
		if img != nil {
			return encodeMapCover(img)
		}
		if err != nil && readErr == nil {
			readErr = err
		}
	}

	opener := vpk.Single(filePath)
	multipart := strings.HasSuffix(strings.ToLower(filePath), "_dir.vpk")
	if multipart {
		opener = vpk.Dir(filePath[:len(filePath)-len("_dir.vpk")])
	}
	defer opener.Close()
	file, err := opener.Dir()
	if err != nil {
		return nil, err
	}
	archive, embedded, err := readMapCoverDirectory(file)
	if err != nil {
		return nil, err
	}
	if archive == nil {
		return nil, readErr
	}
	source := mapCoverSource{
		opener: opener, multipart: multipart, embedded: embedded, readErr: readErr,
		entries: make(map[string]*vpk.File), remaining: maxMapCoverArchive,
	}
	var missions, loading []string
	for i := range archive.Files {
		entry := &archive.Files[i]
		name := mapCoverPath(entry.Name())
		if !isMapCoverEntry(name) {
			continue
		}
		if _, exists := source.entries[name]; exists {
			source.entries[name] = nil
			continue
		}
		source.entries[name] = entry
		switch {
		case strings.HasPrefix(name, "missions/") && strings.HasSuffix(name, ".txt"):
			missions = append(missions, name)
		case strings.HasPrefix(name, "materials/vgui/loadingscreen_"):
			ext := path.Ext(name)
			if (ext == ".vmt" || ext == ".vtf") && path.Dir(name) == "materials/vgui" {
				loading = append(loading, strings.TrimSuffix(name, ext))
			}
		}
	}
	slices.Sort(missions)
	slices.Sort(loading)
	loading = slices.Compact(loading)
	if img := source.findImage(missions, loading); img != nil {
		return encodeMapCover(img)
	}
	return nil, source.readErr
}

func readMapSidecar(path string) (image.Image, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxMapCoverFile {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxMapCoverFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxMapCoverFile {
		return nil, nil
	}
	return decodeMapRaster(data), nil
}

// Only entries reachable by the cover resolver need to be indexed.
func isMapCoverEntry(name string) bool {
	if strings.HasPrefix(name, "missions/") {
		return strings.HasSuffix(name, ".txt")
	}
	if !strings.HasPrefix(name, "materials/") && path.Dir(name) != "." {
		return false
	}
	switch path.Ext(name) {
	case ".jpg", ".jpeg", ".png", ".vmt", ".vtf":
		return true
	}
	return false
}

type mapCoverEmbeddedSection struct {
	start, end int64
}

func readMapCoverDirectory(file *os.File) (*vpk.Archive, mapCoverEmbeddedSection, error) {
	var embedded mapCoverEmbeddedSection
	var header [12]byte
	if _, err := file.ReadAt(header[:], 0); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, embedded, nil
		}
		return nil, embedded, err
	}
	version := binary.LittleEndian.Uint32(header[4:])
	treeSize := int64(binary.LittleEndian.Uint32(header[8:]))
	if binary.LittleEndian.Uint32(header[:]) != vpk.Magic || version < 1 || version > 2 ||
		treeSize == 0 || treeSize > maxMapCoverTree {
		return nil, embedded, nil
	}
	headerSize := int64(len(header))
	if version == 2 {
		headerSize += 16
	}
	info, err := file.Stat()
	if err != nil {
		return nil, embedded, err
	}
	embedded.start = headerSize + treeSize
	embedded.end = info.Size()
	if !info.Mode().IsRegular() || embedded.start > info.Size() {
		return nil, embedded, nil
	}
	if version == 2 {
		var embeddedBytes [4]byte
		if _, err := file.ReadAt(embeddedBytes[:], 12); err != nil {
			return nil, embedded, err
		}
		embedded.end = embedded.start + int64(binary.LittleEndian.Uint32(embeddedBytes[:]))
		if embedded.end > info.Size() {
			return nil, embedded, io.ErrUnexpectedEOF
		}
	}
	// The pinned VPK decoder reads the complete data section for V2. Supply
	// the shared tree format alone and use the original offset for entry I/O.
	binary.LittleEndian.PutUint32(header[4:], 1)
	archive, err := vpk.ReadArchive(io.MultiReader(bytes.NewReader(header[:]), io.NewSectionReader(file, headerSize, treeSize)))
	if err != nil {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			return nil, embedded, err
		}
		return nil, embedded, nil
	}
	return archive, embedded, nil
}

type mapCoverSource struct {
	opener    *vpk.Opener
	multipart bool
	embedded  mapCoverEmbeddedSection
	entries   map[string]*vpk.File
	remaining int64
	volumes   map[uint16]struct{}
	readErr   error
}

func (s *mapCoverSource) read(name string, limit int64) []byte {
	entry := s.entries[name]
	if entry == nil || len(entry.DataLocation) > 64 {
		return nil
	}
	const embedded = 0x7fff
	total := int64(len(entry.Metadata))
	for _, chunk := range entry.DataLocation {
		if chunk.ArchiveIndex > embedded || chunk.ArchiveIndex != embedded && !s.multipart {
			return nil
		}
		total += int64(chunk.EntryLength)
		if total > limit || total > s.remaining {
			return nil
		}
	}
	if total == 0 || total > limit || total > s.remaining {
		return nil
	}
	s.remaining -= total
	data := make([]byte, total)
	used := copy(data, entry.Metadata)
	for _, chunk := range entry.DataLocation {
		if chunk.EntryLength == 0 {
			continue
		}
		if chunk.ArchiveIndex != embedded {
			if s.volumes == nil {
				s.volumes = make(map[uint16]struct{})
			}
			if _, exists := s.volumes[chunk.ArchiveIndex]; !exists && len(s.volumes) >= 64 {
				return nil
			}
			s.volumes[chunk.ArchiveIndex] = struct{}{}
		}
		file, err := s.opener.Archive(int(chunk.ArchiveIndex))
		if err == nil {
			offset := int64(chunk.EntryOffset)
			if chunk.ArchiveIndex == embedded {
				offset += s.embedded.start
				if offset+int64(chunk.EntryLength) > s.embedded.end {
					return nil
				}
			}
			length := int(chunk.EntryLength)
			_, err = file.ReadAt(data[used:used+length], offset)
			used += length
		}
		if err != nil {
			if s.readErr == nil {
				s.readErr = fmt.Errorf("read %s: %w", name, err)
			}
			return nil
		}
	}
	if crc32.ChecksumIEEE(data) != entry.CRC {
		return nil
	}
	return data
}

func (s *mapCoverSource) findImage(missions, loading []string) image.Image {
	for _, base := range [...]string{"addonimage", "addoninfo"} {
		for _, ext := range [...]string{".jpg", ".jpeg", ".png", ".vtf"} {
			if img := s.image(base + ext); img != nil {
				return img
			}
		}
	}
	for _, name := range missions[:min(len(missions), 32)] {
		fields := mapCoverVDFFields(s.read(name, 128<<10), "posterimage_widescreen", "posterimage", "image")
		for _, field := range [...]string{"posterimage_widescreen", "posterimage", "image"} {
			for _, value := range fields[field] {
				if img := s.missionImage(value); img != nil {
					return img
				}
			}
		}
	}
	for _, name := range loading[:min(len(loading), 32)] {
		if strings.HasSuffix(name, "_widescreen") {
			if img := s.materialImage(name); img != nil {
				return img
			}
		}
	}
	for _, name := range loading[:min(len(loading), 32)] {
		if !strings.HasSuffix(name, "_widescreen") {
			if img := s.materialImage(name); img != nil {
				return img
			}
		}
	}
	return nil
}

func (s *mapCoverSource) image(path string) image.Image {
	data := s.read(path, maxMapCoverFile)
	if strings.HasSuffix(path, ".vtf") {
		return decodeMapVTF(data)
	}
	return decodeMapRaster(data)
}

func decodeMapRaster(data []byte) image.Image {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || !mapCoverDimensionsOK(config.Width, config.Height) {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Dx() != config.Width || img.Bounds().Dy() != config.Height {
		return nil
	}
	return img
}

func mapCoverDimensionsOK(width, height int) bool {
	return width > 0 && height > 0 && width <= maxMapCoverEdge && height <= maxMapCoverEdge &&
		width*height <= maxMapCoverPixels
}

func encodeMapCover(img image.Image) ([]byte, error) {
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width > maxMapCoverWidth || height > maxMapCoverHeight {
		if width*maxMapCoverHeight > height*maxMapCoverWidth {
			width, height = maxMapCoverWidth, max(1, height*maxMapCoverWidth/width)
		} else {
			width, height = max(1, width*maxMapCoverHeight/height), maxMapCoverHeight
		}
		out := image.NewRGBA(image.Rect(0, 0, width, height))
		draw.ApproxBiLinear.Scale(out, out.Bounds(), img, bounds, draw.Src, nil)
		img = out
	}
	var jpegData bytes.Buffer
	if err := jpeg.Encode(&jpegData, img, &jpeg.Options{Quality: 83}); err != nil {
		return nil, err
	}
	return jpegData.Bytes(), nil
}
