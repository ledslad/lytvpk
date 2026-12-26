package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"vpk-manager/internal/platform/protocol"
)

const syncChecksumsPath = "/api/v1/map-checksums"
const cloudSyncMessage = "服务器地图正在同步，请稍后重新检查"

type syncChecksumEntry struct {
	CloudSyncing bool   `json:"cloud_syncing"`
	Name         string `json:"name"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
}

type syncChecksumIndex map[string]syncChecksumEntry

func syncSourceClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || req.URL.Scheme != via[0].URL.Scheme || !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			return http.ErrUseLastResponse
		}
		return nil
	}}
}

// A nil manifest means a download just finished. Refresh the active files only,
// without fetching deletion history or using another server's catalog.
func fetchSyncChecksums(client *http.Client, server string, manifest *serverSyncManifest) (syncChecksumIndex, error) {
	host, err := normalizeMapSyncServer(server)
	if err != nil || host != server {
		return nil, errors.New("地图校验来源无效")
	}
	base := "https://" + host
	if manifest == nil {
		current, err := fetchCurrentSyncMaps(client, base)
		if err != nil {
			return nil, err
		}
		manifest = &current
	}
	// Never fill a partial library snapshot from another version or Share.
	library := server == communityMapServer || slices.ContainsFunc(manifest.Maps, func(m ServerSyncMap) bool {
		return m.hasLibrary || m.card.SHA256 != ""
	})
	var separate syncChecksumIndex
	if !library && len(manifest.Maps) > 0 && !slices.ContainsFunc(manifest.Maps, func(m ServerSyncMap) bool { return m.SHA256 != "" }) {
		separate, err = fetchChecksumFiles(client, base)
		if err != nil {
			return nil, err
		}
	}
	current := make(syncChecksumIndex, len(manifest.Maps))
	for _, m := range manifest.Maps {
		sum := m.SHA256
		if library {
			sum = m.card.SHA256
		} else if separate != nil {
			sum = separate.digest(m.ID, m.Size)
		}
		current.add(syncChecksumEntry{Name: m.ID + ".vpk", Size: m.Size, SHA256: sum})
	}
	return current, nil
}

func fetchChecksumFiles(client *http.Client, base string) (syncChecksumIndex, error) {
	var index struct {
		Files []syncChecksumEntry `json:"files"`
	}
	if err := syncJSON(client, base+syncChecksumsPath, &index); err != nil {
		return nil, fmt.Errorf("无法获取地图校验清单：%w", err)
	}
	if index.Files == nil {
		return nil, errors.New("地图校验清单不完整")
	}
	byName := make(syncChecksumIndex, len(index.Files))
	for _, file := range index.Files {
		byName.add(file)
	}
	return byName, nil
}

func (index syncChecksumIndex) add(file syncChecksumEntry) {
	key := strings.ToLower(file.Name)
	if _, exists := index[key]; exists || !validServerMapFilename(file.Name) {
		file = syncChecksumEntry{}
	}
	index[key] = file
}

func (index syncChecksumIndex) digest(id string, size int64) string {
	file := index[strings.ToLower(id+".vpk")]
	decoded, err := hex.DecodeString(file.SHA256)
	if err != nil || len(decoded) != sha256.Size || size <= 0 || file.Size != size {
		return ""
	}
	return hex.EncodeToString(decoded)
}

func attachServerMapChecksums(client *http.Client, server string, manifest *serverSyncManifest) error {
	if len(manifest.Maps) == 0 {
		return nil
	}
	index, err := fetchSyncChecksums(client, server, manifest)
	var share syncChecksumIndex
	if server == communityMapServer && err == nil {
		share, err = fetchChecksumFiles(client, communityMapWebsite)
	}
	applySyncChecksums(manifest, index, share)
	return err
}

func applySyncChecksums(manifest *serverSyncManifest, index, share syncChecksumIndex) {
	for i := range manifest.Maps {
		remote := &manifest.Maps[i]
		remote.SHA256 = index.digest(remote.ID, remote.Size)
		shareSum := share.digest(remote.ID, remote.Size)
		// A pending cloud copy may not yet have the right size or a catalog link.
		switch {
		case share[strings.ToLower(remote.ID+".vpk")].CloudSyncing:
			remote.SourceProblem = cloudSyncMessage
		case remote.DownloadURL == "":
			continue
		case remote.SHA256 == "":
			remote.SourceProblem = "当前服务器未提供有效的地图校验值"
		case shareSum == "":
			remote.SourceProblem = "成都下载站暂无该版本的有效校验值"
		case shareSum != remote.SHA256:
			remote.SourceProblem = "成都下载站与当前服务器的地图版本不一致，暂不自动下载"
		default:
			remote.DownloadURL += "?sha256=" + remote.SHA256
			continue
		}
		remote.DownloadURL = ""
	}
}

type syncFileDigest struct {
	size, modified int64
	sum            string
}

type syncFileDigests map[string]syncFileDigest

// Copy only live file versions. A pending check belongs to its download task,
// never to a cached manifest. The final digest is compared to the current server.
func (cache *syncManifestCache) refreshDigests(local []ServerSyncLocal, tasks []*DownloadTask, includeDownloads bool) {
	next := make(syncFileDigests, len(cache.digests))
	for _, file := range local {
		item, ok := cache.digests[file.Name]
		if ok && item.sum != "" && item.size == file.Size && item.modified == file.Modified {
			next[file.Name] = item
		}
	}
	cache.digests = next
	if !includeDownloads {
		return
	}
	latest := make(map[string]int64)
	for _, task := range tasks {
		c := task.syncCheck
		if task.Status != "completed" || !task.syncDownload || c.Server != cache.server || !strings.EqualFold(task.rootDir, cache.root) ||
			c.CheckedAt < cache.checksSince.UnixNano() || c.CheckedAt <= latest[task.Filename] || (c.digest == "" && c.State != "checking") {
			continue
		}
		latest[task.Filename] = c.CheckedAt
		next[task.Filename] = syncFileDigest{c.Size, c.Modified, c.digest}
	}
}

func (cache syncFileDigests) digest(root string, file ServerSyncLocal) (string, error) {
	if item, ok := cache[file.Name]; ok && item.size == file.Size && item.modified == file.Modified {
		return item.sum, nil
	}
	sum, err := syncFileSHA256(filepath.Join(root, file.Name), &file)
	if err == nil && cache != nil {
		cache[file.Name] = syncFileDigest{file.Size, file.Modified, sum}
	}
	return sum, err
}

type syncVerification struct {
	digests syncFileDigests
	pending *[]syncHashJob
	failed  map[string]bool
}

type syncHashJob struct {
	file   ServerSyncLocal
	remote ServerSyncMap
}

const syncHashLimit = 4

func (v *syncVerification) hashPending(root string, pending []syncHashJob, limit int, report func(syncPreviewUpdate) bool) error {
	type result struct {
		job syncHashJob
		sum string
		err error
	}
	results := make(chan result, limit)
	var workers sync.WaitGroup
	defer workers.Wait()
	v.failed = make(map[string]bool)
	// Only the coordinator touches the cache and emits progress. In-flight reads
	// can always finish into the buffered channel if the preview is superseded.
	for active := 0; active > 0 || len(pending) > 0; {
		for active < limit && len(pending) > 0 {
			job := pending[0]
			pending = pending[1:]
			if report != nil && !report(syncPreviewUpdate{ID: job.remote.ID, State: "checking"}) {
				return errors.New("同步预览已失效")
			}
			active++
			workers.Go(func() {
				sum, err := syncFileSHA256(filepath.Join(root, job.file.Name), &job.file)
				results <- result{job, sum, err}
			})
		}
		r := <-results
		active--
		file, remote := r.job.file, r.job.remote
		state := "unavailable"
		if r.err != nil {
			v.failed[file.Name] = true
		} else {
			v.digests[file.Name] = syncFileDigest{file.Size, file.Modified, r.sum}
			state = syncDigestState(remote, r.sum)
		}
		if report != nil && !report(syncPreviewUpdate{ID: remote.ID, State: state}) {
			return errors.New("同步预览已失效")
		}
	}
	return nil
}

func syncDigestState(remote ServerSyncMap, sum string) string {
	if sum == remote.SHA256 {
		return "verified"
	}
	if remote.SourceProblem == cloudSyncMessage {
		return "syncing"
	}
	return "mismatch"
}

func (plan *serverMapSyncPlan) addVerifiedMap(remote ServerSyncMap, existing ServerSyncLocal, verification syncVerification) {
	cache := verification.digests
	record := func(state string) {
		plan.recordInstalled(remote, existing)
		plan.Installed[len(plan.Installed)-1].Verification = state
	}
	trustedID := existing.WorkshopID == "" || (protocol.IsValidWorkshopID(remote.WorkshopID) && (existing.WorkshopID == remote.ID || existing.WorkshopID == remote.WorkshopID))
	if !trustedID {
		remote.SourceProblem = "本机同名文件的工坊身份不一致，请手动核对"
		plan.Unresolved = append(plan.Unresolved, remote)
		return
	}
	if remote.SHA256 == "" {
		if remote.SourceProblem == cloudSyncMessage {
			record("syncing")
		} else {
			record("unavailable")
		}
		return
	}
	if existing.Size == remote.Size {
		item, ok := cache[existing.Name]
		cached := ok && item.size == existing.Size && item.modified == existing.Modified
		if cached && item.sum == "" {
			record("checking")
			return
		}
		if !cached && verification.pending != nil {
			*verification.pending = append(*verification.pending, syncHashJob{existing, remote})
			record("pending_check")
			return
		}
		if verification.failed[existing.Name] {
			record("unavailable")
			return
		}
		sum, err := cache.digest(plan.Directory, existing)
		if err != nil {
			record("unavailable")
			return
		}
		if sum == remote.SHA256 {
			record("verified")
			return
		}
		plan.localChecksums[existing.Name] = sum
	}
	if remote.SourceProblem == cloudSyncMessage {
		record("syncing")
		return
	}
	if plan.AllowlistEnabled || remote.DownloadURL == "" || !strings.EqualFold(existing.Name, remote.ID+".vpk") {
		record("mismatch")
		return
	}
	plan.Replacements = append(plan.Replacements, existing)
	plan.Missing = append(plan.Missing, remote)
	plan.Bytes += remote.Size
}

// Narrow a copy of the approved plan. Never accept a client-supplied path or URL.
func (p *serverMapSyncPlan) selectRepair(id string) error {
	invalid := errors.New("该地图不可单独替换，请重新检查")
	if p.Server != communityMapServer || p.AllowlistEnabled {
		return invalid
	}
	var download *ServerSyncMap
	var local *ServerSyncLocal
	for i := range p.Missing {
		m := &p.Missing[i]
		if m.ID == id {
			if download != nil || m.DownloadURL == "" || m.SHA256 == "" {
				return invalid
			}
			download = m
		}
	}
	for i := range p.Replacements {
		if strings.EqualFold(p.Replacements[i].Name, id+".vpk") {
			if local != nil {
				return invalid
			}
			local = &p.Replacements[i]
		}
	}
	if local == nil || download == nil {
		return invalid
	}
	p.Missing = []ServerSyncMap{*download}
	p.Replacements = []ServerSyncLocal{*local}
	p.Cleanup = nil
	p.Bytes = download.Size
	return nil
}

func syncFileSHA256(path string, expected *ServerSyncLocal) (string, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !before.Mode().IsRegular() || (expected != nil && (before.Size() != expected.Size || before.ModTime().UnixNano() != expected.Modified)) {
		return "", errors.New("文件已改变或不是普通文件")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !sameSyncFileVersion(before, opened) {
		return "", errors.New("文件在校验前已改变")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	after, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !sameSyncFileVersion(opened, after) {
		return "", errors.New("文件在校验期间已改变")
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func sameSyncFileVersion(a, b os.FileInfo) bool {
	return b.Mode().IsRegular() && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}
