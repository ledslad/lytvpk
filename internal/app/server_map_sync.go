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

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const defaultMapSyncServer = communityMapServer
const publicMapsPath = "/api/public/maps"
const mapSyncAllowlistQuery = "sync_mode=allowlist-v1&sync_protection=v1"
const mapSyncDeletedQuery = mapSyncAllowlistQuery + "&library=v1"
const mapSyncLibraryQuery = mapSyncDeletedQuery + "&display_library=v1"

type ServerSyncMap struct {
	card          SyncMapCard
	hasLibrary    bool
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	WorkshopID    string   `json:"workshop_id"`
	WorkshopIDs   []string `json:"workshop_ids"`
	Size          int64    `json:"size_bytes"`
	DownloadURL   string   `json:"download_url,omitempty"`
	SourceProblem string   `json:"source_problem,omitempty"`
	Protection    string   `json:"protection,omitempty"`
	SHA256        string   `json:"sha256,omitempty"`
}
type serverSyncDeleted struct {
	Library    json.RawMessage `json:"library,omitempty"`
	ID         string          `json:"id"`
	WorkshopID string          `json:"workshop_id"`
	Status     string          `json:"status"`
	HasErrors  bool            `json:"has_errors"`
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
	RemovedCards         []SyncRemovedCard  `json:"removed_cards,omitempty"`
	MapCards             []SyncMapCard      `json:"map_cards,omitempty"`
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
	title := strings.TrimSpace(remote.Title)
	local := strings.TrimSpace(file.Title)
	// Older manifests expose the mission title or just the numeric ID, losing the part suffix.
	sameItem := file.WorkshopID != "" && (file.WorkshopID == remote.ID || file.WorkshopID == remote.WorkshopID)
	shortTitle := title == remote.ID || title == remote.WorkshopID || strings.HasPrefix(strings.ToLower(local), strings.ToLower(title))
	if local != "" && (title == "" || sameItem && shortTitle) {
		title = local
	}
	p.Installed = append(p.Installed, SyncInstalledMap{
		ID: remote.ID, Title: title,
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

func fetchCurrentSyncMaps(client *http.Client, base string) (serverSyncManifest, error) {
	var current serverSyncManifest
	initial := *client
	if initial.Timeout > 15*time.Second {
		initial.Timeout = 15 * time.Second
	}
	if err := syncJSON(&initial, base+publicMapsPath+"?"+mapSyncLibraryQuery, &current); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return current, errors.New("获取地图清单超时，请稍后重试或在同步选项中切换来源")
		}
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
	return current, nil
}

func fetchSyncManifest(client *http.Client, base string) (serverSyncManifest, error) {
	current, err := fetchCurrentSyncMaps(client, base)
	if err != nil {
		return current, err
	}
	return fetchSyncDeletions(client, base, current)
}

func fetchSyncDeletions(client *http.Client, base string, current serverSyncManifest) (serverSyncManifest, error) {
	if current.AllowlistEnabled {
		return current, nil
	}
	offset, total := 0, -1
	for page := 0; page < 11; page++ {
		var deleted serverSyncManifest
		if err := syncJSON(client, fmt.Sprintf("%s%s/deleted?limit=1000&offset=%d&%s", base, publicMapsPath, offset, mapSyncDeletedQuery), &deleted); err != nil {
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
	return assembleSyncPlan(server, root, manifest, local, serverDownloadOnly, verifyMapContents, protected, syncVerification{digests: digests})
}

func assembleSyncPlan(server, root string, manifest serverSyncManifest, local []ServerSyncLocal, serverDownloadOnly, verifyMapContents bool, protected []string, verification syncVerification) serverMapSyncPlan {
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
		if !serverDownloadOnly && protocol.IsValidWorkshopID(remote.WorkshopID) {
			remote.DownloadURL, remote.SourceProblem = "", ""
		}
		target := serverFilename
		if remote.DownloadURL == "" && protocol.IsValidWorkshopID(remote.WorkshopID) && !serverDownloadOnly {
			target = remote.WorkshopID + ".vpk"
		}
		remote.Protection = ""
		if syncTargetProtected(manifest.ProtectionRules, serverProtectedLocal, target, serverFilename, remote.WorkshopID) || shared && syncFileProtected(manifest.ProtectionRules, serverFilename, parent) {
			remote.Protection = "server"
			remote.SourceProblem = "服务器同步保护名单已跳过此文件"
			plan.Unresolved = append(plan.Unresolved, remote)
			continue
		}
		if syncTargetProtected(protected, protectedLocal, target, serverFilename, remote.WorkshopID) || shared && syncFileProtected(protected, serverFilename, parent) {
			remote.Protection = "local"
			if syncFileProtected(protected, serverFilename, "") {
				remote.Protection = "filename"
			}
			remote.SourceProblem = "本机保护白名单已跳过此文件"
			plan.Unresolved = append(plan.Unresolved, remote)
			continue
		}
		var present *ServerSyncLocal
		manual := !protocol.IsValidWorkshopID(remote.WorkshopID)
		useSizeOnly := !verifyMapContents || (remote.SHA256 == "" && server != communityMapServer)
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
				if manual && useSizeOnly && (remote.Size <= 0 || file.Size != remote.Size) {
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
				plan.addVerifiedMap(repair, *present, verification)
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
				reason, protection := "本机保护白名单已保留此文件", "local"
				if serverProtectedLocal[name] {
					reason = "服务器同步保护名单已保留此文件"
					protection = "server"
				} else if syncFileProtected(protected, file.Name, "") {
					protection = "filename"
				}
				plan.ProtectedCleanup = append(plan.ProtectedCleanup, ServerSyncMap{ID: file.Name, Title: file.Title, Size: file.Size, WorkshopID: file.WorkshopID, SourceProblem: reason, Protection: protection})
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

func (a *App) recheckSyncPlan(plan serverMapSyncPlan, cleanup bool) (serverMapSyncPlan, error) {
	// Always renew remote rules and local metadata. Only a download with no
	// moves can reuse hashes of previously verified, unchanged files.
	var cache syncManifestCache
	if plan.VerifyMapContents && len(plan.Replacements) == 0 && (!cleanup || len(plan.Cleanup) == 0) {
		cache = a.mapSyncCache
		cache.digests = make(syncFileDigests)
		for _, file := range plan.Installed {
			if item, ok := a.mapSyncCache.digests[file.Filename]; ok && file.Verification == "verified" && item.sum != "" {
				cache.digests[file.Filename] = item
			}
		}
	}
	latest, err := a.planFromManifest(plan.ServerDownloadOnly, plan.VerifyMapContents, &cache, false, nil)
	if err == nil {
		a.mapSyncCache = cache
	}
	return latest, err
}

type syncManifestCache struct {
	server, root string
	serverOnly   bool
	verify       bool
	digests      syncFileDigests
	created      time.Time
	refreshAfter time.Time
	checksSince  time.Time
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
func (a *App) planFromManifest(serverDownloadOnly, verifyMapContents bool, cache *syncManifestCache, passive bool, report func(syncPreviewUpdate) bool) (serverMapSyncPlan, error) {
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
	var manifest serverSyncManifest
	var cards []SyncMapCard
	sameScope := cache.verify == verifyMapContents && cache.server == server && cache.root == root && cache.serverOnly == serverDownloadOnly
	reuse := passive && sameScope && time.Since(cache.created) < 5*time.Minute && (cache.refreshAfter.IsZero() || time.Now().Before(cache.refreshAfter))
	if reuse && verifyMapContents && cache.supersededBy(a.GetDownloadTasks()) {
		reuse = false
	}
	if reuse {
		manifest = cache.manifest
	} else {
		client := syncSourceClient(90 * time.Second)
		manifest, err = fetchCurrentSyncMaps(client, "https://"+server)
		if err != nil {
			return serverMapSyncPlan{}, err
		}
		// The public catalog can be browsed before deletion history, download
		// sources or local files are available. It never authorizes an action.
		if report != nil {
			cards = a.syncMapCards(server, manifest.Maps)
			items := make([]syncLibraryItem, len(cards))
			for i, card := range cards {
				m := manifest.Maps[i]
				card.Title = defaultString(card.Title, m.Title)
				card.PreviewURL, card.SHA256 = "", ""
				items[i] = syncLibraryItem{SyncMapCard: card, Size: m.Size}
			}
			if !report(syncPreviewUpdate{Library: &syncLibrary{Server: server, Directory: root, Items: items}}) {
				return serverMapSyncPlan{}, errors.New("同步预览已失效")
			}
		}
		manifest, err = fetchSyncDeletions(client, "https://"+server, manifest)
		if err != nil {
			return serverMapSyncPlan{}, err
		}
		needsShare := attachServerMapDownloads(client, server, &manifest, serverDownloadOnly || (verifyMapContents && server == communityMapServer))
		previous := *cache
		*cache = syncManifestCache{server: server, root: root, serverOnly: serverDownloadOnly, verify: verifyMapContents, created: time.Now()}
		if verifyMapContents {
			cache.checksSince = cache.created
			if sameScope {
				// A refreshed remote snapshot does not invalidate local file hashes.
				cache.checksSince = previous.checksSince
				cache.digests = previous.digests
			}
		}
		// Opting out of scanning local files never opts out of pinning a Share download.
		if verifyMapContents || needsShare {
			if err := attachServerMapChecksums(client, server, &manifest); err != nil {
				log.Printf("地图校验来源暂不可用: %v", err)
				// An older source may not expose checksums. Keep passive refreshes
				// from polling it on every task event; explicit checks always retry.
				if server == communityMapServer {
					cache.refreshAfter = time.Now().Add(15 * time.Second)
				}
			} else if slices.ContainsFunc(manifest.Maps, func(m ServerSyncMap) bool { return m.SourceProblem == cloudSyncMessage }) {
				cache.refreshAfter = time.Now().Add(15 * time.Second)
			}
		} else {
			for i := range manifest.Maps {
				manifest.Maps[i].SHA256 = ""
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
	if verifyMapContents {
		cache.refreshDigests(local, tasks, passive && sameScope)
	}
	if cards == nil {
		cards = a.syncMapCards(server, manifest.Maps)
	}
	build := func(verification syncVerification) serverMapSyncPlan {
		plan := assembleSyncPlan(server, root, manifest, local, serverDownloadOnly, verifyMapContents, protected, verification)
		plan.matchDownloads(tasks, manifest.Maps)
		plan.showDownloadChecks(tasks)
		plan.MapCards = cards
		plan.RemovedCards = syncRemovedCards(plan.Cleanup, manifest.Items)
		return plan
	}
	verification := syncVerification{digests: cache.digests}
	if verifyMapContents {
		var pending []syncHashJob
		draft := build(syncVerification{digests: cache.digests, pending: &pending})
		if len(pending) == 0 {
			return draft, nil
		}
		// Display only: no approval ID or stored plan until every local hash is resolved.
		draft.ID = ""
		if report != nil && !report(syncPreviewUpdate{Preview: &draft.ServerMapSyncPreview}) {
			return serverMapSyncPlan{}, errors.New("同步预览已失效")
		}
		if err := verification.hashPending(root, pending, syncHashLimit, report); err != nil {
			return serverMapSyncPlan{}, err
		}
	}
	return build(verification), nil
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
	return a.previewSync(serverDownloadOnly, verifyMapContents, false, nil)
}

func (a *App) CheckServerMapSync(serverDownloadOnly, verifyMapContents bool) (ServerMapSyncPreview, error) {
	return a.previewSync(serverDownloadOnly, verifyMapContents, true, nil)
}

type syncLibraryItem struct {
	SyncMapCard
	Size int64 `json:"size"`
}

type syncLibrary struct {
	Server    string            `json:"server"`
	Directory string            `json:"directory"`
	Items     []syncLibraryItem `json:"items"`
}

type syncPreviewUpdate struct {
	Library *syncLibrary          `json:"library,omitempty"`
	Preview *ServerMapSyncPreview `json:"preview,omitempty"`
	ID      string                `json:"id,omitempty"`
	State   string                `json:"state,omitempty"`
}

// Wails runs the request off the UI thread. Only the returned final plan can be executed.
func (a *App) StreamServerMapSync(serverDownloadOnly, cached bool, request string, verify bool) (ServerMapSyncPreview, error) {
	return a.previewSync(serverDownloadOnly, verify, cached, func(update syncPreviewUpdate) {
		if a.ctx != nil && a.ctx.Value("events") != nil {
			runtime.EventsEmit(a.ctx, "map_sync_preview:"+request, update)
		}
	})
}

// Caller holds mapSyncMu. Discard checks that were started against old settings.
func (a *App) resetMapSync() {
	a.mapSyncGeneration++
	a.mapSyncCache = syncManifestCache{}
	a.mapSyncPlan = nil
}

func (a *App) previewSync(serverDownloadOnly, verifyMapContents, cached bool, emit func(syncPreviewUpdate)) (ServerMapSyncPreview, error) {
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
	var report func(syncPreviewUpdate) bool
	if emit != nil {
		report = func(update syncPreviewUpdate) bool {
			a.mapSyncMu.Lock()
			current := generation == a.mapSyncGeneration
			a.mapSyncMu.Unlock()
			if current {
				emit(update)
			}
			return current
		}
	}
	plan, err := a.planFromManifest(serverDownloadOnly, verifyMapContents, &cache, cached, report)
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
	return a.startServerMapSync(planID, cleanup, confirmed, nil)
}

func (a *App) RepairServerMap(planID, mapID string, confirmed bool) (ServerMapSyncResult, error) {
	if !confirmed || mapID == "" || !validServerMapFilename(mapID+".vpk") {
		return ServerMapSyncResult{}, errors.New("请确认要替换的地图")
	}
	return a.startServerMapSync(planID, false, confirmed, func(p *serverMapSyncPlan) error { return p.selectRepair(mapID) })
}

func (a *App) DownloadServerMap(planID, mapID string, confirmed bool) (ServerMapSyncResult, error) {
	return a.startServerMapSync(planID, false, confirmed, func(p *serverMapSyncPlan) error { return p.selectMissing(mapID) })
}

// Narrow both the preview and the freshly validated plan. A row action never
// inherits cleanup, replacements or downloads from the rest of the list.
func (p *serverMapSyncPlan) selectMissing(id string) error {
	invalid := errors.New("该文件不可单独下载，请重新检查地图")
	if id == "" || !validServerMapFilename(id+".vpk") {
		return invalid
	}
	var selected *ServerSyncMap
	for i := range p.Missing {
		if strings.EqualFold(p.Missing[i].ID, id) {
			if selected != nil || p.Missing[i].ID != id {
				return invalid
			}
			selected = &p.Missing[i]
		}
	}
	if selected == nil || slices.ContainsFunc(p.Replacements, func(f ServerSyncLocal) bool { return strings.EqualFold(f.Name, id+".vpk") }) {
		return invalid
	}
	p.Missing = []ServerSyncMap{*selected}
	p.Replacements, p.Cleanup = nil, nil
	p.Bytes = selected.Size
	p.RequiresConfirmation = hasManualSyncDownloads(p.Missing)
	return nil
}

func (a *App) startServerMapSync(planID string, cleanup, confirmed bool, selectFile func(*serverMapSyncPlan) error) (ServerMapSyncResult, error) {
	a.mapSyncMu.Lock()
	defer a.mapSyncMu.Unlock()
	result := ServerMapSyncResult{Errors: []string{}}
	if a.mapSyncPlan == nil || a.mapSyncPlan.ID != planID || time.Since(a.mapSyncPlan.Created) > 10*time.Minute {
		return result, errors.New("SYNC_PREVIEW_CHANGED: 预览已过期，请重新预览")
	}
	plan := *a.mapSyncPlan
	if selectFile != nil {
		if err := selectFile(&plan); err != nil {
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
	latest, err := a.recheckSyncPlan(plan, cleanup)
	if err != nil {
		return result, err
	}
	if latest.ID != planID {
		a.mapSyncPlan = nil
		return result, errors.New("SYNC_PREVIEW_CHANGED: 服务器清单、本机文件或待处理任务已改变，请重新检查后执行")
	}
	plan = latest
	if selectFile != nil {
		if err := selectFile(&plan); err != nil {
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
		if rollbackErr := os.Remove(destination); rollbackErr != nil {
			return &syncLinkRollbackError{err, rollbackErr}
		}
		return fmt.Errorf("移走源文件失败: %w", err)
	}
	return nil
}

type syncLinkRollbackError struct {
	move, rollback error
}

func (e *syncLinkRollbackError) Error() string {
	return fmt.Sprintf("移走源文件失败: %v；撤销链接失败: %v", e.move, e.rollback)
}

func syncQuarantineError(name, dir string, err, rollback error) error {
	var linkErr *syncLinkRollbackError
	if errors.As(err, &linkErr) {
		rollback = errors.Join(linkErr.rollback, rollback)
		err = linkErr.move
	}
	if rollback != nil {
		return fmt.Errorf("隔离失败: %w；部分文件未能还原，请检查恢复记录: %s；回退错误: %v", err, dir, rollback)
	}
	if isSyncFileInUse(err) {
		return fmt.Errorf("文件「%s」正在被占用。请完全退出《求生之路 2》，再点击「检查地图」重试。若游戏已退出，请关闭占用该文件的其他程序。", name)
	}
	return fmt.Errorf("隔离失败: %w", err)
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
			var rollback error
			for i := len(moved) - 1; i >= 0; i-- {
				rollback = errors.Join(rollback, moveSyncFileNoReplace(filepath.Join(dir, moved[i]), filepath.Join(root, moved[i])))
			}
			return dir, 0, syncQuarantineError(name, dir, err, rollback)
		}
		moved = append(moved, name)
	}
	return dir, len(files), nil
}

type CommunityServerStatus struct {
	Online       bool   `json:"online"`
	Map          string `json:"map"`
	MapID        string `json:"map_id,omitempty"`
	MapTitle     string `json:"map_title"`
	FirstMap     string `json:"campaign_first_map"`
	Chapter      int    `json:"chapter"`
	ChapterCount int    `json:"chapter_count"`
	Players      int    `json:"players"`
	MaxPlayers   int    `json:"max_players"`
}

type CampaignProgress struct {
	FirstMap      string `json:"first_map"`
	Status        string `json:"status"`
	Total         int    `json:"total_chapters"`
	Best          int    `json:"best_chapter"`
	Completed     int    `json:"completed_chapters"`
	BestCompleted int    `json:"best_completed_chapters"`
	LastPlayed    string `json:"last_played_at"`
	LastCompleted string `json:"last_completed_at"`
}

type CommunityMapProgress struct {
	ID        string             `json:"id"`
	Available bool               `json:"play_progress_available"`
	Progress  []CampaignProgress `json:"play_progress"`
}

type CommunityProgress struct {
	Available bool                   `json:"play_progress_available"`
	Maps      []CommunityMapProgress `json:"maps"`
}

func fetchCommunityPlay(server, path string, output any) error {
	host, err := normalizeMapSyncServer(server)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return syncJSON(client, "https://"+host+path, output)
}

func (a *App) GetCommunityServerStatus(server string) (CommunityServerStatus, error) {
	var data CommunityServerStatus
	err := fetchCommunityPlay(server, "/api/public/server/status", &data)
	return data, err
}

func (a *App) GetCommunityMapProgress(server string) (CommunityProgress, error) {
	var data CommunityProgress
	err := fetchCommunityPlay(server, publicMapsPath+"/progress", &data)
	return data, err
}
