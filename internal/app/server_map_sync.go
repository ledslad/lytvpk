package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"vpk-manager/internal/parser"
	"vpk-manager/internal/platform/protocol"
)

const defaultMapSyncServer = "cd.fastbot.top"
const publicMapsPath = "/api/public/maps"
const mapSyncAllowlistQuery = "sync_mode=allowlist-v1&sync_protection=v1"
const communityStatusURL = "https://l4d2.fastbot.top/api/v1/servers"

type ServerSyncMap struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	WorkshopID    string   `json:"workshop_id"`
	WorkshopIDs   []string `json:"workshop_ids"`
	Size          int64    `json:"size_bytes"`
	DownloadURL   string   `json:"download_url,omitempty"`
	SourceProblem string   `json:"source_problem,omitempty"`
	SHA256        string   `json:"sha256,omitempty"`
}
type serverSyncDeleted struct {
	ID         string `json:"id"`
	WorkshopID string `json:"workshop_id"`
	Status     string `json:"status"`
	HasErrors  bool   `json:"has_errors"`
}
type serverSyncManifest struct {
	SnapshotID       string              `json:"snapshot_id"`
	GeneratedAt      string              `json:"generated_at"`
	Complete         bool                `json:"complete"`
	Maps             []ServerSyncMap     `json:"maps"`
	Items            []serverSyncDeleted `json:"items"`
	Total            int                 `json:"total"`
	NextOffset       *int                `json:"next_offset"`
	AllowlistEnabled bool                `json:"allowlist_enabled"`
	ProtectionRules  []string            `json:"protection_rules"`
}
type ServerSyncLocal struct {
	Name       string `json:"name"`
	Title      string `json:"title,omitempty"`
	Size       int64  `json:"size"`
	Modified   int64  `json:"modified"`
	WorkshopID string `json:"workshop_id"`
}
type ServerMapSyncPreview struct {
	Installed            []SyncInstalledMap `json:"installed"`
	InProgress           []SyncMapTransfer  `json:"in_progress"`
	FailedIDs            []string           `json:"failed_ids"`
	BusyDownloads        bool               `json:"busy_downloads"`
	ServerDownloadOnly   bool               `json:"server_download_only"`
	RequiresConfirmation bool               `json:"requires_confirmation"`
	VerifyMapContents    bool               `json:"verify_map_contents"`
	AllowlistEnabled     bool               `json:"allowlist_enabled"`
	ID                   string             `json:"id"`
	Server               string             `json:"server"`
	Directory            string             `json:"directory"`
	Missing              []ServerSyncMap    `json:"missing"`
	Unresolved           []ServerSyncMap    `json:"unresolved"`
	ProtectedCleanup     []ServerSyncMap    `json:"protected_cleanup"`
	Cleanup              []ServerSyncLocal  `json:"cleanup"`
	Replacements         []ServerSyncLocal  `json:"replacements"`
	Present              int                `json:"present"`
	Bytes                int64              `json:"bytes"`
}

// Return the actual local basename, including files renamed after installation.
type SyncInstalledMap struct {
	Verification string `json:"verification,omitempty"`
	modified     int64
	remoteSize   int64
	ID           string `json:"id"`
	Title        string `json:"title"`
	Filename     string `json:"filename"`
	Size         int64  `json:"size"`
}

func (p *serverMapSyncPlan) recordInstalled(remote ServerSyncMap, file ServerSyncLocal) {
	p.Installed = append(p.Installed, SyncInstalledMap{
		ID: remote.ID, Title: defaultString(strings.TrimSpace(remote.Title), file.Title),
		Filename: file.Name, Size: file.Size, modified: file.Modified, remoteSize: remote.Size,
	})
	p.Present = len(p.Installed)
}

type serverMapSyncPlan struct {
	ServerMapSyncPreview
	Snapshot       string
	Created        time.Time
	localChecksums map[string]string
}
type ServerMapSyncResult struct {
	Queued              int      `json:"queued"`
	AlreadyQueued       int      `json:"already_queued"`
	Quarantined         int      `json:"quarantined"`
	QuarantineDirectory string   `json:"quarantine_directory"`
	Errors              []string `json:"errors"`
}

func normalizeMapSyncServer(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return defaultMapSyncServer, nil
	}
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("请输入服务器域名或 HTTPS 地址，不要包含路径、密码或参数")
	}
	return strings.ToLower(u.Host), nil
}

func syncJSON(client *http.Client, address string, output any) error {
	r, err := client.Get(address)
	if err != nil {
		return fmt.Errorf("查询服务器失败: %w", err)
	}
	defer r.Body.Close()
	if r.StatusCode == 429 {
		return fmt.Errorf("请求过于频繁，请在 %s 秒后重试", defaultString(r.Header.Get("Retry-After"), "60"))
	}
	if r.StatusCode == http.StatusUpgradeRequired {
		return errors.New("服务器要求更新 LytVPK 后才能同步")
	}
	if r.StatusCode != 200 {
		return fmt.Errorf("服务器查询失败（HTTP %d），已停止清理", r.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 16*1024*1024+1))
	if err != nil || len(data) > 16*1024*1024 {
		return errors.New("服务器清单读取失败或过大")
	}
	if err := json.Unmarshal(data, output); err != nil {
		return errors.New("服务器返回了无效的地图清单")
	}
	return nil
}

func fetchSyncManifest(client *http.Client, base string) (serverSyncManifest, error) {
	var current serverSyncManifest
	if err := syncJSON(client, base+publicMapsPath+"?"+mapSyncAllowlistQuery, &current); err != nil {
		return current, err
	}
	stamp, err := time.Parse(time.RFC3339Nano, current.GeneratedAt)
	if err != nil || time.Since(stamp) > 5*time.Minute || time.Until(stamp) > time.Minute || !current.Complete || current.SnapshotID == "" || current.Maps == nil {
		return current, errors.New("服务器地图快照过期或不完整，已停止清理")
	}
	for _, rule := range current.ProtectionRules {
		normalized, err := normalizeSyncProtectionRule(rule)
		if err != nil || normalized != rule {
			return current, errors.New("服务器同步保护名单格式无效，请重新预览")
		}
	}
	current.Items = []serverSyncDeleted{}
	if current.AllowlistEnabled {
		return current, nil
	}
	offset, total := 0, -1
	for page := 0; page < 11; page++ {
		var deleted serverSyncManifest
		if err := syncJSON(client, fmt.Sprintf("%s%s/deleted?limit=1000&offset=%d&%s", base, publicMapsPath, offset, mapSyncAllowlistQuery), &deleted); err != nil {
			return current, err
		}
		if !deleted.Complete || deleted.AllowlistEnabled || deleted.SnapshotID != current.SnapshotID || deleted.Items == nil || deleted.Total < 0 || deleted.Total > 10000 || (total != -1 && total != deleted.Total) {
			return current, errors.New("删除记录与当前清单快照不一致，请稍后重新预览")
		}
		total = deleted.Total
		current.Items = append(current.Items, deleted.Items...)
		if deleted.NextOffset == nil {
			if len(current.Items) != total {
				return current, errors.New("删除记录分页不完整")
			}
			return current, nil
		}
		if *deleted.NextOffset != offset+len(deleted.Items) || *deleted.NextOffset <= offset || *deleted.NextOffset >= total {
			return current, errors.New("删除记录分页无效")
		}
		offset = *deleted.NextOffset
	}
	return current, errors.New("删除记录超过分页限制")
}

func scanSyncLocal(root string) ([]ServerSyncLocal, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	files := []ServerSyncLocal{}
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !strings.EqualFold(filepath.Ext(entry.Name()), ".vpk") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		file := ServerSyncLocal{Name: entry.Name(), Size: info.Size(), Modified: info.ModTime().UnixNano()}
		meta, err := LoadWorkshopMeta(filepath.Join(root, file.Name))
		if err != nil {
			return nil, fmt.Errorf("读取 %s 的元数据失败: %w", file.Name, err)
		}
		if meta != nil {
			file.WorkshopID = meta.WorkshopID
			file.Title = strings.TrimSpace(meta.Title)
		}
		if file.WorkshopID == "" {
			id := strings.TrimSuffix(file.Name, filepath.Ext(file.Name))
			if protocol.IsValidWorkshopID(id) {
				file.WorkshopID = id
			}
		}
		files = append(files, file)
	}
	return files, nil
}

func syncIdentity(file ServerSyncLocal, id, workshop string) bool {
	return (id != "" && strings.EqualFold(strings.TrimSuffix(file.Name, filepath.Ext(file.Name)), id)) || (workshop != "" && file.WorkshopID == workshop)
}

var unsafeMapStem = regexp.MustCompile(`[\x00-\x1f<>:"/\\|?*]+`)
var reservedMapStem = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])$`)

// Follow Manager's VPK filename sanitizer. The API ID is already a stem.
func syncMapStem(stem string) string {
	name := path.Base(strings.ReplaceAll(strings.TrimSpace(stem+".vpk"), "\\", "/"))
	stem = strings.Trim(strings.TrimSuffix(name, ".vpk"), " .")
	stem = strings.ReplaceAll(stem, ".", "-")
	stem = strings.TrimSpace(strings.ReplaceAll(stem+".vpk", "\x00", ""))
	stem = strings.TrimRight(unsafeMapStem.ReplaceAllString(strings.TrimSuffix(stem, ".vpk"), "_"), " .")
	if stem == "" {
		return "downloaded_file"
	}
	if reservedMapStem.MatchString(stem) {
		stem += "_"
	}
	runes := []rune(stem)
	if len(runes) > 180 {
		return string(runes[:180])
	}
	return stem
}

func syncDeletionIdentity(file ServerSyncLocal, id, workshop string) bool {
	// Some older records only store a numeric Workshop ID in the map ID field.
	if workshop == "" && protocol.IsValidWorkshopID(id) {
		workshop = id
	}
	if file.WorkshopID != "" || workshop != "" {
		return file.WorkshopID != "" && file.WorkshopID == workshop
	}
	if id == "" {
		return false
	}
	stem := strings.TrimSuffix(file.Name, filepath.Ext(file.Name))
	if strings.EqualFold(stem, id) {
		return true
	}
	cleanStem, cleanID := syncMapStem(stem), syncMapStem(id)
	// Compare the raw stems too, since truncation can leave a trailing space.
	return strings.EqualFold(cleanStem, cleanID) || strings.EqualFold(cleanStem, id) || strings.EqualFold(stem, cleanID)
}

func syncFileRemoved(file ServerSyncLocal, manifest serverSyncManifest) bool {
	for _, remote := range manifest.Maps {
		// A numeric part can have its own Workshop identity even when the
		// server only lists the campaign's shared ID in workshop_ids.
		if file.WorkshopID == remote.ID && protocol.IsValidWorkshopID(remote.ID) {
			return false
		}
		if syncIdentity(file, remote.ID, remote.WorkshopID) || syncDeletionIdentity(file, remote.ID, remote.WorkshopID) {
			return false
		}
		for _, id := range remote.WorkshopIDs {
			if id != "" && id == file.WorkshopID {
				return false
			}
		}
	}
	for _, record := range manifest.Items {
		if record.Status == "removed" && !record.HasErrors && syncDeletionIdentity(file, record.ID, record.WorkshopID) {
			return true
		}
	}
	return false
}

func buildSyncPlan(server, root string, manifest serverSyncManifest, local []ServerSyncLocal) serverMapSyncPlan {
	return buildSyncPlanWithSource(server, root, manifest, local, false)
}

func buildSyncPlanWithSource(server, root string, manifest serverSyncManifest, local []ServerSyncLocal, serverDownloadOnly bool) serverMapSyncPlan {
	return buildSyncPlanWithVerification(server, root, manifest, local, serverDownloadOnly, false)
}

func buildSyncPlanWithVerification(server, root string, manifest serverSyncManifest, local []ServerSyncLocal, serverDownloadOnly, verifyMapContents bool) serverMapSyncPlan {
	return buildSyncPlanWithProtection(server, root, manifest, local, serverDownloadOnly, verifyMapContents, nil)
}

func buildSyncPlanWithProtection(server, root string, manifest serverSyncManifest, local []ServerSyncLocal, serverDownloadOnly, verifyMapContents bool, protected []string) serverMapSyncPlan {
	return buildSyncPlanWithDigests(server, root, manifest, local, serverDownloadOnly, verifyMapContents, protected, nil)
}

func buildSyncPlanWithDigests(server, root string, manifest serverSyncManifest, local []ServerSyncLocal, serverDownloadOnly, verifyMapContents bool, protected []string, digests syncFileDigests) serverMapSyncPlan {
	plan := serverMapSyncPlan{ServerMapSyncPreview: ServerMapSyncPreview{Server: server, Directory: root, ServerDownloadOnly: serverDownloadOnly, VerifyMapContents: verifyMapContents, Missing: []ServerSyncMap{}, Unresolved: []ServerSyncMap{}, Cleanup: []ServerSyncLocal{}, Replacements: []ServerSyncLocal{}}, Snapshot: manifest.SnapshotID, Created: time.Now()}
	plan.AllowlistEnabled = manifest.AllowlistEnabled
	if verifyMapContents {
		plan.localChecksums = make(map[string]string)
	}
	serverProtectedLocal := protectedSyncFilenames(local, manifest.ProtectionRules)
	protectedLocal := protectedSyncFilenames(local, protected)
	parents := make(map[string]int)
	for _, m := range manifest.Maps {
		if protocol.IsValidWorkshopID(m.WorkshopID) {
			parents[m.WorkshopID]++
		}
	}
	for _, remote := range manifest.Maps {
		serverFilename := remote.ID + ".vpk"
		parent := remote.WorkshopID
		shared := parents[parent] > 1
		if shared && protocol.IsValidWorkshopID(remote.ID) && !serverDownloadOnly {
			remote.WorkshopID = remote.ID
		}
		// A verified server copy is a repair source, not a change of preference for missing maps.
		repair := remote
		if verifyMapContents && !serverDownloadOnly && protocol.IsValidWorkshopID(remote.WorkshopID) {
			remote.DownloadURL, remote.SHA256, remote.SourceProblem = "", "", ""
		}
		target := serverFilename
		if remote.DownloadURL == "" && protocol.IsValidWorkshopID(remote.WorkshopID) && !serverDownloadOnly {
			target = remote.WorkshopID + ".vpk"
		}
		if syncTargetProtected(manifest.ProtectionRules, serverProtectedLocal, target, serverFilename, remote.WorkshopID) || shared && syncFileProtected(manifest.ProtectionRules, serverFilename, parent) {
			remote.SourceProblem = "服务器同步保护名单已跳过此文件"
			plan.Unresolved = append(plan.Unresolved, remote)
			continue
		}
		if syncTargetProtected(protected, protectedLocal, target, serverFilename, remote.WorkshopID) || shared && syncFileProtected(protected, serverFilename, parent) {
			remote.SourceProblem = "本机保护白名单已跳过此文件"
			plan.Unresolved = append(plan.Unresolved, remote)
			continue
		}
		var present *ServerSyncLocal
		manual := !protocol.IsValidWorkshopID(remote.WorkshopID)
		var outdated *ServerSyncLocal
		conflict := false
		workshopID := remote.WorkshopID
		// On the server, each numeric VPK name identifies a separate file,
		// even if several parts share the parent campaign's Workshop ID.
		if serverDownloadOnly || shared {
			workshopID = ""
			if !manual && protocol.IsValidWorkshopID(remote.ID) {
				workshopID = remote.ID
			}
		}
		for _, file := range local {
			if syncIdentity(file, remote.ID, workshopID) {
				if manual && file.WorkshopID != "" {
					conflict = true
					continue
				}
				// Only maps without a Workshop ID use the server's byte size.
				if manual && !verifyMapContents && (remote.Size <= 0 || file.Size != remote.Size) {
					copy := file
					outdated = &copy
					continue
				}
				present = &file
				if strings.EqualFold(file.Name, serverFilename) {
					break
				}
			}
		}
		if conflict {
			remote.SourceProblem = "本机同名文件带有工坊身份，保留文件，请手动核对"
			plan.Unresolved = append(plan.Unresolved, remote)
			continue
		}
		if present != nil {
			if verifyMapContents {
				plan.addVerifiedMap(repair, *present, digests)
			} else {
				plan.recordInstalled(remote, *present)
			}
			continue
		}
		if shared && workshopID == "" && !serverDownloadOnly && remote.DownloadURL == "" {
			remote.SourceProblem = "分卷共用主图工坊 ID，请从服务器下载或手动核对"
			plan.Unresolved = append(plan.Unresolved, remote)
			continue
		}
		if plan.AllowlistEnabled && outdated != nil {
			remote.SourceProblem = "同步白名单保留本机同名文件，请手动核对"
			plan.Unresolved = append(plan.Unresolved, remote)
			continue
		}
		if plan.AllowlistEnabled && remote.DownloadURL == "" && !manual && remote.ID != workshopID {
			remote.SourceProblem = "工坊文件名与白名单上的 VPK 不一致，请手动核对"
			plan.Unresolved = append(plan.Unresolved, remote)
			continue
		}
		if (remote.DownloadURL != "" && remote.Size > 0) || (!manual && !plan.ServerDownloadOnly) {
			plan.Missing = append(plan.Missing, remote)
			plan.Bytes += remote.Size
			if outdated != nil {
				plan.Replacements = append(plan.Replacements, *outdated)
			}
		} else {
			plan.Unresolved = append(plan.Unresolved, remote)
		}
	}
	for _, file := range local {
		// Resource parts often have no missions/chapter metadata. The explicit
		// per-file deletion record, not VPK content classification, proves scope.
		name := strings.ToLower(file.Name)
		if !plan.AllowlistEnabled && syncFileRemoved(file, manifest) {
			if protectedLocal[name] || serverProtectedLocal[name] {
				reason := "本机保护白名单已保留此文件"
				if serverProtectedLocal[name] {
					reason = "服务器同步保护名单已保留此文件"
				}
				plan.ProtectedCleanup = append(plan.ProtectedCleanup, ServerSyncMap{ID: file.Name, Title: file.Title, SourceProblem: reason})
				continue
			}
			if file.Title == "" {
				// A title is display metadata. An unreadable VPK can still be
				// identified by its normalized filename or Workshop ID.
				if info, err := parser.ParseVPKFile(filepath.Join(root, file.Name)); err == nil {
					file.Title = defaultString(strings.TrimSpace(info.Campaign), strings.TrimSpace(info.Title))
				}
			}
			plan.Cleanup = append(plan.Cleanup, file)
		}
	}
	plan.RequiresConfirmation = hasManualSyncDownloads(plan.Missing)
	// A completed background check alone is not a change of consent. Keep
	// file fingerprints, actual mismatches and all proposed moves in the hash.
	approval := plan.ServerMapSyncPreview
	approval.Installed = slices.Clone(approval.Installed)
	for i := range approval.Installed {
		if approval.Installed[i].Verification == "checking" {
			approval.Installed[i].Verification = "verified"
		}
	}
	data, _ := json.Marshal(struct {
		Plan           ServerMapSyncPreview
		Snapshot       string
		Local          []ServerSyncLocal
		LocalChecksums map[string]string
		Protected      []string
	}{approval, plan.Snapshot, local, plan.localChecksums, protected})
	sum := sha256.Sum256(data)
	plan.ID = hex.EncodeToString(sum[:])
	return plan
}

func (a *App) makeSyncPlan(serverDownloadOnly, verifyMapContents bool) (serverMapSyncPlan, error) {
	a.mapSyncCache = syncManifestCache{}
	return a.planFromManifest(serverDownloadOnly, verifyMapContents, &a.mapSyncCache)
}

type syncManifestCache struct {
	server, root string
	serverOnly   bool
	verify       bool
	digests      syncFileDigests
	created      time.Time
	manifest     serverSyncManifest
}

// A new post-download check can observe a server update before the passive
// preview expires. Never compare that file with a superseded checksum list.
func (cache *syncManifestCache) supersededBy(tasks []*DownloadTask) bool {
	for _, task := range tasks {
		c := task.syncCheck
		if !task.syncDownload || task.Status != "completed" || c.ExpectedSHA256 == "" || c.Server != cache.server || c.CheckedAt < cache.created.UnixNano() || !strings.EqualFold(task.rootDir, cache.root) {
			continue
		}
		for _, remote := range cache.manifest.Maps {
			if remote.ID == c.ID && remote.SHA256 != c.ExpectedSHA256 {
				return true
			}
		}
	}
	return false
}

// Only passive checks reuse the server snapshot. Approval always re-fetches it.
func (a *App) planFromManifest(serverDownloadOnly, verifyMapContents bool, cache *syncManifestCache) (serverMapSyncPlan, error) {
	a.mu.RLock()
	root, source := a.rootDir, a.mapSyncServer
	a.mu.RUnlock()
	if root == "" {
		return serverMapSyncPlan{}, errors.New("请先选择本机 addons 目录")
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return serverMapSyncPlan{}, err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return serverMapSyncPlan{}, err
	}
	server, err := normalizeMapSyncServer(source)
	if err != nil {
		return serverMapSyncPlan{}, err
	}
	verifyMapContents = verifyMapContents && server == defaultMapSyncServer
	var manifest serverSyncManifest
	reuse := cache.verify == verifyMapContents && cache.server == server && cache.root == root && cache.serverOnly == serverDownloadOnly && time.Since(cache.created) < 5*time.Minute
	if reuse && verifyMapContents && cache.supersededBy(a.GetDownloadTasks()) {
		reuse = false
	}
	if reuse {
		manifest = cache.manifest
		cache.digests = maps.Clone(cache.digests)
	} else {
		client := &http.Client{Timeout: 90 * time.Second}
		manifest, err = fetchSyncManifest(client, "https://"+server)
		if err != nil {
			return serverMapSyncPlan{}, err
		}
		attachServerMapDownloads(client, server, &manifest, serverDownloadOnly || verifyMapContents)
		*cache = syncManifestCache{server: server, root: root, serverOnly: serverDownloadOnly, verify: verifyMapContents, created: time.Now()}
		if verifyMapContents {
			cache.digests = make(syncFileDigests)
			if err := attachServerMapChecksums(client, &manifest); err != nil {
				log.Printf("地图暂无法校验: %v", err)
				cache.created = time.Time{}
			}
		}
		cache.manifest = manifest
	}
	local, err := scanSyncLocal(root)
	if err != nil {
		return serverMapSyncPlan{}, err
	}
	protected := a.GetServerMapSyncProtectedFiles()
	resolveSyncProtectedLocalIDs(root, local, manifest, protected)
	tasks := a.GetDownloadTasks()
	if reuse && verifyMapContents {
		// Pending checks are transient: never leave a stale "checking" entry after a restart or history removal.
		maps.DeleteFunc(cache.digests, func(_ string, item syncFileDigest) bool { return item.sum == "" })
		for _, task := range tasks {
			c := task.syncCheck
			if task.Status == "completed" && task.syncDownload && c.Server == server && (c.digest != "" || c.State == "checking") && strings.EqualFold(task.rootDir, root) && c.CheckedAt >= cache.created.UnixNano() {
				cache.digests[task.Filename] = syncFileDigest{c.Size, c.Modified, c.digest}
			}
		}
	}
	plan := buildSyncPlanWithDigests(server, root, manifest, local, serverDownloadOnly, verifyMapContents, protected, cache.digests)
	plan.matchDownloads(tasks, manifest.Maps)
	plan.showDownloadChecks(tasks)
	return plan, nil
}

func resolveSyncProtectedLocalIDs(root string, local []ServerSyncLocal, manifest serverSyncManifest, localRules []string) {
	if !slices.ContainsFunc(localRules, protocol.IsValidWorkshopID) && !slices.ContainsFunc(manifest.ProtectionRules, protocol.IsValidWorkshopID) {
		return
	}
	affectedNames := make(map[string]bool, len(manifest.Maps)+len(manifest.Items))
	for _, remote := range manifest.Maps {
		affectedNames[strings.ToLower(remote.ID)+".vpk"] = true
	}
	for _, removed := range manifest.Items {
		if removed.Status == "removed" && !removed.HasErrors {
			affectedNames[strings.ToLower(removed.ID)+".vpk"] = true
		}
	}
	for index := range local {
		file := &local[index]
		if file.WorkshopID != "" || !affectedNames[strings.ToLower(file.Name)] {
			continue
		}
		info, err := parser.ReadVPKAddonInfo(filepath.Join(root, file.Name))
		if err == nil {
			id, _ := protocol.ParseWorkshopID(info.AddonURL0)
			if syncFileProtected(localRules, file.Name, id) || syncFileProtected(manifest.ProtectionRules, file.Name, id) {
				file.WorkshopID = id
				file.Title = defaultString(file.Title, strings.TrimSpace(info.Title))
			}
		}
	}
}

func (a *App) PreviewServerMapSync(serverDownloadOnly, verifyMapContents bool) (ServerMapSyncPreview, error) {
	return a.previewSync(serverDownloadOnly, verifyMapContents, false)
}

func (a *App) CheckServerMapSync(serverDownloadOnly, verifyMapContents bool) (ServerMapSyncPreview, error) {
	return a.previewSync(serverDownloadOnly, verifyMapContents, true)
}

// Caller holds mapSyncMu. Discard checks that were started against old settings.
func (a *App) resetMapSync() {
	a.mapSyncGeneration++
	a.mapSyncCache = syncManifestCache{}
	a.mapSyncPlan = nil
}

func (a *App) previewSync(serverDownloadOnly, verifyMapContents, cached bool) (ServerMapSyncPreview, error) {
	a.mapSyncMu.Lock()
	a.mapSyncGeneration++
	generation := a.mapSyncGeneration
	var cache syncManifestCache
	if cached {
		cache = a.mapSyncCache
	}
	a.mapSyncPlan = nil
	a.mapSyncMu.Unlock()
	// Network I/O and local hashing must not block the download queue or settings.
	plan, err := a.planFromManifest(serverDownloadOnly, verifyMapContents, &cache)
	a.mapSyncMu.Lock()
	defer a.mapSyncMu.Unlock()
	if generation != a.mapSyncGeneration {
		return ServerMapSyncPreview{}, errors.New("同步目录或选项已改变，请重新检查")
	}
	if err != nil {
		return ServerMapSyncPreview{}, err
	}
	a.mapSyncCache = cache
	a.mapSyncPlan = &plan
	return plan.ServerMapSyncPreview, nil
}

// Only website maps that will be downloaded need the extra confirmation.
// Present or unresolved manual maps do not turn a Workshop-only sync into one.
func requireServerMapSyncConfirmation(plan serverMapSyncPlan, confirmed bool) error {
	if !confirmed && hasManualSyncDownloads(plan.Missing) {
		return errors.New("本次包含手动上传的地图，请先确认同步提示后再执行")
	}
	return nil
}

func hasManualSyncDownloads(missing []ServerSyncMap) bool {
	for _, remote := range missing {
		if remote.DownloadURL != "" && !protocol.IsValidWorkshopID(remote.WorkshopID) {
			return true
		}
	}
	return false
}

func (a *App) StartServerMapSync(planID string, cleanup bool, confirmed bool) (ServerMapSyncResult, error) {
	return a.startServerMapSync(planID, cleanup, confirmed, "")
}

func (a *App) RepairServerMap(planID, mapID string, confirmed bool) (ServerMapSyncResult, error) {
	if !confirmed || mapID == "" || !validServerMapFilename(mapID+".vpk") {
		return ServerMapSyncResult{}, errors.New("请确认要替换的地图")
	}
	return a.startServerMapSync(planID, false, confirmed, mapID)
}

func (a *App) startServerMapSync(planID string, cleanup, confirmed bool, only string) (ServerMapSyncResult, error) {
	a.mapSyncMu.Lock()
	defer a.mapSyncMu.Unlock()
	result := ServerMapSyncResult{Errors: []string{}}
	if a.mapSyncPlan == nil || a.mapSyncPlan.ID != planID || time.Since(a.mapSyncPlan.Created) > 10*time.Minute {
		return result, errors.New("预览已过期，请重新预览")
	}
	plan := *a.mapSyncPlan
	if only != "" {
		if err := plan.selectRepair(only); err != nil {
			return result, err
		}
	}
	if len(plan.Replacements) > 0 && !confirmed {
		return result, errors.New("请先确认替换本机地图")
	}
	cleanup = cleanup && !plan.AllowlistEnabled
	if err := requireServerMapSyncConfirmation(plan, confirmed); err != nil {
		return result, err
	}
	workshopMaps := make([]ServerSyncMap, 0, len(plan.Missing))
	seen := make(map[string]bool)
	for _, remote := range plan.Missing {
		if remote.DownloadURL != "" || seen[remote.WorkshopID] {
			continue
		}
		seen[remote.WorkshopID] = true
		if a.hasQueuedMapDownload(remote.WorkshopID, plan.Directory) {
			result.AlreadyQueued++
			continue
		}
		workshopMaps = append(workshopMaps, remote)
	}
	details, err := a.resolveSyncWorkshopDownloads(workshopMaps)
	if err != nil {
		return result, err
	}
	// Check current remote rules and local fingerprints once, after resolving
	// Workshop URLs, so the validation still precedes any filesystem changes.
	latest, err := a.makeSyncPlan(plan.ServerDownloadOnly, plan.VerifyMapContents)
	if err != nil {
		return result, err
	}
	if latest.ID != planID {
		return result, errors.New("服务器清单、本机文件或待处理任务已改变，请重新检查后执行")
	}
	plan = latest
	if only != "" {
		if err := plan.selectRepair(only); err != nil {
			return result, err
		}
	}
	if a.GetRootDirectory() != plan.Directory {
		// Resolve once more: users may switch the active directory during lookup.
		root, err := filepath.EvalSymlinks(a.GetRootDirectory())
		if err != nil || !strings.EqualFold(root, plan.Directory) {
			return result, errors.New("当前目录已切换，请重新预览")
		}
	}
	toIsolate := append([]ServerSyncLocal{}, plan.Replacements...)
	if cleanup {
		toIsolate = append(toIsolate, plan.Cleanup...)
	}
	if len(toIsolate) > 0 {
		// mapSyncMu prevents new admissions; latest already excluded occupied files.
		syncFinalizeMu.Lock()
		dir, count, err := quarantineSyncMaps(plan.Directory, toIsolate)
		syncFinalizeMu.Unlock()
		result.QuarantineDirectory, result.Quarantined = dir, count
		if err != nil {
			return result, err
		}
	}
	// Isolation deliberately precedes downloads. A download failure leaves the
	// recorded backup in place until the user explicitly chooses to restore it.
	for _, remote := range plan.Missing {
		if remote.DownloadURL == "" {
			continue
		}
		if a.hasQueuedMapDownload(serverMapTaskID(remote), plan.Directory) {
			result.AlreadyQueued++
			continue
		}
		a.startServerMapDownload(remote, plan.Directory)
		result.Queued++
	}
	for i, item := range details {
		if a.hasQueuedMapDownload(item.PublishedFileId, plan.Directory) {
			result.AlreadyQueued++
			continue
		}
		a.createCheckedTask(item, a.GetWorkshopPreferredIP(), true, nil, plan.Directory, plan.AllowlistEnabled, newSyncCheck(plan.Server, workshopMaps[i]))
		result.Queued++
	}
	a.mapSyncPlan = nil
	return result, nil
}

func (a *App) resolveSyncWorkshopDownloads(maps []ServerSyncMap) ([]WorkshopFileDetails, error) {
	if len(maps) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(maps))
	for _, remote := range maps {
		ids = append(ids, remote.WorkshopID)
	}
	operation := a.captureAPIOperation()
	ctx, cancel := context.WithTimeout(operation.ctx, workshopParseOperationTimeout)
	defer cancel()
	operation.ctx = ctx
	items, err := a.fetchWorkshopDetailsWithOperation(operation, workshopPayload(ids))
	if err != nil {
		return nil, fmt.Errorf("解析工坊缺图失败: %w", err)
	}
	byID := make(map[string]WorkshopFileDetails, len(items))
	for _, raw := range items {
		item := prepareWorkshopDetail(raw)
		if isDownloadableWorkshopDetail(item) && strings.EqualFold(filepath.Ext(item.Filename), ".vpk") {
			byID[item.PublishedFileId] = item
		}
	}
	details := make([]WorkshopFileDetails, 0, len(maps))
	for _, remote := range maps {
		item, ok := byID[remote.WorkshopID]
		if !ok {
			return nil, fmt.Errorf("缺图 %s 暂无可用 VPK 下载，未执行清理", defaultString(remote.Title, remote.WorkshopID))
		}
		details = append(details, item)
	}
	return details, nil
}

// moveSyncFileNoReplace works within one volume and never overwrites a file
// created between validation and commit. Failure leaves recoverable data.
func moveSyncFileNoReplace(source, destination string) error {
	if err := os.Link(source, destination); err != nil {
		return err
	}
	if err := os.Remove(source); err != nil {
		rollbackErr := os.Remove(destination)
		return fmt.Errorf("移走源文件失败: %v；撤销链接: %v", err, rollbackErr)
	}
	return nil
}

func quarantineSyncMaps(root string, files []ServerSyncLocal) (string, int, error) {
	disabled := filepath.Join(root, "disabled")
	if info, err := os.Lstat(disabled); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.IsDir()) {
		return "", 0, errors.New("disabled 目录不是普通目录")
	}
	if err := os.MkdirAll(disabled, 0755); err != nil {
		return "", 0, err
	}
	dir, err := os.MkdirTemp(disabled, "server-sync-"+time.Now().Format("20060102-150405")+"-")
	if err != nil {
		return "", 0, err
	}
	names := []string{}
	for _, file := range files {
		if filepath.Base(file.Name) != file.Name {
			return dir, 0, errors.New("无效的本机文件名")
		}
		info, err := os.Lstat(filepath.Join(root, file.Name))
		if err != nil || !info.Mode().IsRegular() || info.Size() != file.Size || info.ModTime().UnixNano() != file.Modified {
			return dir, 0, errors.New("本机地图已改变，未移动文件")
		}
		names = append(names, file.Name)
		base := strings.TrimSuffix(file.Name, filepath.Ext(file.Name))
		for _, ext := range []string{".meta", ".jpg", ".jpeg", ".png", ".webp", ".gif"} {
			name := base + ext
			if info, err := os.Lstat(filepath.Join(root, name)); err == nil && info.Mode().IsRegular() {
				names = append(names, name)
			}
		}
	}
	data, _ := json.MarshalIndent(names, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "restore.json"), data, 0600); err != nil {
		return dir, 0, err
	}
	moved := []string{}
	for _, name := range names {
		if err := moveSyncFileNoReplace(filepath.Join(root, name), filepath.Join(dir, name)); err != nil {
			rollback := []string{}
			for i := len(moved) - 1; i >= 0; i-- {
				if e := moveSyncFileNoReplace(filepath.Join(dir, moved[i]), filepath.Join(root, moved[i])); e != nil {
					rollback = append(rollback, e.Error())
				}
			}
			return dir, 0, fmt.Errorf("隔离失败: %v；回退错误: %v；恢复记录: %s", err, rollback, dir)
		}
		moved = append(moved, name)
	}
	return dir, len(files), nil
}

type CommunityServerStatus struct {
	ID           string `json:"id"`
	Online       bool   `json:"online"`
	Name         string `json:"name"`
	ServerName   string `json:"server_name"`
	Map          string `json:"map"`
	MapTitle     string `json:"map_title"`
	Chapter      int    `json:"chapter"`
	ChapterCount int    `json:"chapter_count"`
	Players      int    `json:"players"`
	MaxPlayers   int    `json:"max_players"`
	Ping         int    `json:"ping_ms"`
}
type CommunityServerStatuses struct {
	Servers []CommunityServerStatus `json:"servers"`
}

func (a *App) GetCommunityServerStatuses() (CommunityServerStatuses, error) {
	var data CommunityServerStatuses
	err := syncJSON(&http.Client{Timeout: 15 * time.Second}, communityStatusURL, &data)
	return data, err
}
