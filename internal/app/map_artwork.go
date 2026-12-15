package app

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
	"golang.org/x/sync/singleflight"
	"vpk-manager/internal/network"
	"vpk-manager/internal/parser"
	"vpk-manager/internal/platform/protocol"
)

type mapArtwork struct {
	once      sync.Once
	requests  *lru.Cache[string, artRequest]
	store     network.MapCoverStore
	flights   singleflight.Group
	readers   chan struct{}
	downloads chan struct{}
	read      func(string) ([]byte, error)
}

type artRequest struct {
	root, server, id, preview, steam, version string
	files                                     []string
}

func (s *mapArtwork) init() {
	s.once.Do(func() {
		s.requests, _ = lru.New[string, artRequest](8192)
		s.read = parser.ReadMapCover
		s.store = network.NewMapCoverStore()
		s.readers = make(chan struct{}, 2)
		s.downloads = make(chan struct{}, 4)
	})
}

// Index names and sidecar identities only. Steam subscriptions are visual
// candidates and never enter scanSyncLocal or the sync approval.
type artIndex struct{ names, ids map[string]string }

func indexArt(root string) artIndex {
	idx := artIndex{map[string]string{}, map[string]string{}}
	for _, dir := range []string{root, filepath.Join(root, "workshop")} {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		entries, _ := os.ReadDir(dir)
		metaFiles := make(map[string]bool)
		for _, entry := range entries {
			if entry.Type().IsRegular() && strings.EqualFold(filepath.Ext(entry.Name()), ".meta") {
				metaFiles[strings.ToLower(entry.Name())] = true
			}
		}
		for _, entry := range entries {
			ext := filepath.Ext(entry.Name())
			if !strings.EqualFold(ext, ".vpk") || !entry.Type().IsRegular() {
				continue
			}
			name := strings.TrimSuffix(entry.Name(), ext)
			path := filepath.Join(dir, entry.Name())
			id := name
			if dir == root {
				idx.names[strings.ToLower(name)] = path
				if !protocol.IsValidWorkshopID(id) && metaFiles[strings.ToLower(filepath.Base(GetMetaFilePath(path)))] {
					if meta, err := LoadWorkshopMeta(path); err == nil && meta != nil {
						id = meta.WorkshopID
					}
				}
			}
			if protocol.IsValidWorkshopID(id) {
				if _, seen := idx.ids[id]; seen && dir == root {
					idx.ids[id] = ""
				} else if !seen || idx.ids[id] == "" {
					idx.ids[id] = path
				}
			}
		}
	}
	return idx
}

func (idx artIndex) file(id, workshop string) string {
	if path := idx.names[strings.ToLower(id)]; path != "" {
		return path
	}
	if workshop == "" && protocol.IsValidWorkshopID(id) {
		workshop = id
	}
	return idx.ids[workshop]
}

var artVolume = regexp.MustCompile(`(?i)^_[0-9]{3,}\.vpk$`)

func artFingerprint(path string) [32]byte {
	var buf strings.Builder
	fmt.Fprintf(&buf, "map-v1\x00%s", path)
	for _, ext := range []string{filepath.Ext(path), ".jpg", ".png", ".jpeg", ".gif"} {
		p := strings.TrimSuffix(path, filepath.Ext(path)) + ext
		if st, err := os.Lstat(p); err == nil {
			fmt.Fprintf(&buf, "\x00%s:%d:%d:%d", ext, st.Size(), st.ModTime().UnixNano(), st.Mode())
		}
	}
	if strings.HasSuffix(strings.ToLower(path), "_dir.vpk") {
		prefix := strings.TrimSuffix(strings.ToLower(filepath.Base(path)), "_dir.vpk")
		entries, _ := os.ReadDir(filepath.Dir(path))
		for _, item := range entries {
			tail, ok := strings.CutPrefix(strings.ToLower(item.Name()), prefix)
			if !ok || !artVolume.MatchString(tail) {
				continue
			}
			if st, err := item.Info(); err == nil {
				fmt.Fprintf(&buf, "\x00%s:%d:%d", tail, st.Size(), st.ModTime().UnixNano())
			}
		}
	}
	return sha256.Sum256([]byte(buf.String()))
}

func (s *mapArtwork) register(root, server string, cards []SyncMapCard) {
	if !filepath.IsAbs(root) || len(cards) == 0 {
		return
	}
	s.init()
	idx := indexArt(root)
	parts := map[string][]string{}
	for _, c := range cards {
		if c.Role == "dependency" && c.GroupID != "" {
			if file := idx.file(c.ID, c.Workshop); file != "" {
				parts[c.GroupID] = append(parts[c.GroupID], file)
			}
		}
	}
	for i, c := range cards {
		if !validArtID(c.ID) {
			continue
		}
		src := artRequest{root: root, server: server, id: c.ID, steam: c.Cover, preview: c.PreviewURL, version: c.ThumbnailVersion}
		if file := idx.file(c.ID, c.Workshop); file != "" {
			src.files = []string{file}
		}
		if c.Role == "main" && c.GroupID == c.ID {
			src.files = append(src.files, parts[c.ID]...)
		}
		hash := sha256.New()
		fmt.Fprintf(hash, "%q %q %q %q %q", root, server, c.ID, src.preview, src.version)
		for _, file := range src.files {
			fp := artFingerprint(file)
			hash.Write(fp[:])
		}
		path := fmt.Sprintf("/map-covers/%x", hash.Sum(nil))
		s.requests.Add(path, src)
		cards[i].Artwork = path
	}
}

func validArtID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\\x00") && len(id) <= 1024
}

// Only keys registered by the catalog or one of the two fixed live servers
// may resolve artwork. A webview URL never supplies a filesystem path.
func MapImages(a *App) http.Handler {
	official := CampaignImages(a.GetRootDirectory)
	s := &a.mapArt
	s.init()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/campaigns/") {
			official.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		root := a.GetRootDirectory()
		src, ok := s.requests.Get(r.URL.Path)
		if strings.HasPrefix(r.URL.Path, "/map-current/") {
			host, id, found := strings.Cut(strings.TrimPrefix(r.URL.Path, "/map-current/"), "/")
			if found && (host == communityMapServer || host == "gd.fastbot.top") && validArtID(id) {
				src = artRequest{server: host, id: id, root: root}
				if filepath.IsAbs(root) {
					if file := indexArt(root).file(id, ""); file != "" {
						src.files = []string{file}
					}
				}
				ok = true
			}
		}
		var data []byte
		ref := root + "\x00" + r.URL.Path
		if ok && src.root == root {
			data = s.resolve(src, ref)
		} else if strings.HasPrefix(r.URL.Path, "/map-covers/") {
			data = s.store.Lookup(ref)
		}
		if len(data) <= 1 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Set("Content-Type", http.DetectContentType(data))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Write(data)
	})
}

func (s *mapArtwork) resolve(src artRequest, ref string) []byte {
	for _, path := range src.files {
		key := artFingerprint(path)
		data, _, _ := s.flights.Do(string(key[:]), func() (any, error) {
			if cached := s.store.Load(key, 0); cached != nil {
				return cached, nil
			}
			s.readers <- struct{}{}
			defer func() { <-s.readers }()
			if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
				return nil, nil
			}
			img, err := s.read(path)
			if err != nil || artFingerprint(path) != key {
				return nil, err
			}
			if len(img) == 0 {
				img = []byte{0}
			}
			s.store.Save(key, img)
			return img, nil
		})
		if img, _ := data.([]byte); len(img) > 1 {
			s.store.Reference(ref, key)
			return img
		}
	}
	liveRef := src.root + "\x00/map-current/" + src.server + "/" + src.id
	if ref == liveRef {
		if prior := s.store.LookupRecent(liveRef, 24*time.Hour); len(prior) > 1 {
			return prior
		}
	}
	key := sha256.Sum256([]byte(fmt.Sprintf("remote-v1 %q %q %q %q", src.server, src.id, src.version, src.preview)))
	data, _, _ := s.flights.Do(string(key[:]), func() (any, error) {
		var age time.Duration
		if src.version == "" && src.preview == "" {
			age = 24 * time.Hour
		}
		if cached := s.store.Load(key, age); cached != nil {
			return cached, nil
		}
		missing := sha256.Sum256(append([]byte("missing:"), key[:]...))
		if s.store.Load(missing, time.Hour) != nil {
			return nil, nil
		}
		s.downloads <- struct{}{}
		defer func() { <-s.downloads }()
		client := syncSourceClient(12 * time.Second)
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		target := "https://" + src.server + publicMapsPath + "/" + url.PathEscape(src.id) + "/thumbnail"
		if src.version != "" {
			target += "?v=" + url.QueryEscape(src.version)
		}
		for _, addr := range []string{src.steam, target} {
			if addr == "" {
				continue
			}
			resp, err := client.Get(addr)
			if err != nil {
				continue
			}
			img, err := io.ReadAll(io.LimitReader(resp.Body, (512<<10)+1))
			resp.Body.Close()
			if addr == target && resp.StatusCode == http.StatusNotFound && src.steam == "" {
				s.store.Save(missing, []byte{0})
			}
			if err != nil || resp.StatusCode != http.StatusOK || len(img) > 512<<10 {
				continue
			}
			cfg, format, err := image.DecodeConfig(bytes.NewReader(img))
			if err != nil || (format != "jpeg" && format != "png" && format != "gif") || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 512 || cfg.Height > 512 {
				continue
			}
			s.store.Save(key, img)
			return img, nil
		}
		return nil, nil
	})
	img, _ := data.([]byte)
	if len(img) > 1 {
		s.store.Reference(ref, key)
		if ref != liveRef {
			s.store.Reference(liveRef, key)
		}
	}
	return img
}
