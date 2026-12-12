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
	"strings"

	"vpk-manager/internal/platform/protocol"
)

const syncChecksumsURL = communityMapWebsite + "/api/v1/map-checksums"

type syncChecksumEntry struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type syncChecksumIndex map[string]syncChecksumEntry

func fetchSyncChecksums(client *http.Client) (syncChecksumIndex, error) {
	var index struct {
		Files []syncChecksumEntry `json:"files"`
	}
	if err := syncJSON(client, syncChecksumsURL, &index); err != nil {
		return nil, fmt.Errorf("无法获取成都下载站的地图校验清单：%w", err)
	}
	if index.Files == nil {
		return nil, errors.New("成都下载站返回的地图校验清单不完整")
	}
	byName := make(syncChecksumIndex, len(index.Files))
	for _, file := range index.Files {
		key := strings.ToLower(file.Name)
		if _, exists := byName[key]; exists {
			file = syncChecksumEntry{}
		}
		byName[key] = file
	}
	return byName, nil
}

func (index syncChecksumIndex) digest(id string, size int64) string {
	file := index[strings.ToLower(id+".vpk")]
	decoded, err := hex.DecodeString(file.SHA256)
	if err != nil || len(decoded) != sha256.Size || size <= 0 || file.Size != size {
		return ""
	}
	return hex.EncodeToString(decoded)
}

func attachServerMapChecksums(client *http.Client, manifest *serverSyncManifest) error {
	for i := range manifest.Maps {
		manifest.Maps[i].SHA256 = ""
	}
	if len(manifest.Maps) == 0 {
		return nil
	}
	index, err := fetchSyncChecksums(client)
	for i := range manifest.Maps {
		remote := &manifest.Maps[i]
		remote.SHA256 = index.digest(remote.ID, remote.Size)
		if remote.DownloadURL == "" {
			continue
		}
		if remote.SHA256 != "" {
			remote.DownloadURL += "?sha256=" + remote.SHA256
			continue
		}
		remote.DownloadURL = ""
		remote.SourceProblem = "成都下载站暂无该版本的有效校验值"
	}
	return err
}

type syncFileDigest struct {
	size, modified int64
	sum            string
}

type syncFileDigests map[string]syncFileDigest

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

func (plan *serverMapSyncPlan) addVerifiedMap(remote ServerSyncMap, existing ServerSyncLocal, cache syncFileDigests) {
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
		record("unavailable")
		return
	}
	if existing.Size == remote.Size {
		if item, ok := cache[existing.Name]; ok && item.sum == "" && item.size == existing.Size && item.modified == existing.Modified {
			record("checking")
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
	if p.Server != defaultMapSyncServer || p.AllowlistEnabled {
		return invalid
	}
	var download *ServerSyncMap
	var local *ServerSyncLocal
	for i := range p.Missing {
		m := &p.Missing[i]
		if m.ID == id {
			if download != nil || m.DownloadURL == "" || (p.VerifyMapContents && m.SHA256 == "") {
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
