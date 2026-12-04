package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vpk-manager/internal/parser"
)

type ServerMapSyncTrashEntry struct {
	Batch      string `json:"batch"`
	Name       string `json:"name"`
	Title      string `json:"title,omitempty"`
	Size       int64  `json:"size"`
	FolderDate string `json:"folder_date,omitempty"`
}

type ServerMapSyncTrashPreview struct {
	ID             string                    `json:"id"`
	Directory      string                    `json:"directory"`
	Maps           int                       `json:"maps"`
	Files          int                       `json:"files"`
	Bytes          int64                     `json:"bytes"`
	Batches        int                       `json:"batches"`
	Skipped        int                       `json:"skipped"`
	SkippedReasons []string                  `json:"skipped_reasons"`
	Entries        []ServerMapSyncTrashEntry `json:"entries"`
}

type ServerMapSyncTrashResult struct {
	Files  int      `json:"files"`
	Bytes  int64    `json:"bytes"`
	Errors []string `json:"errors"`
}

type ServerMapSyncTrashRestoreResult struct {
	Restored int      `json:"restored"`
	Errors   []string `json:"errors"`
}

type syncTrashBatch struct {
	Name     string
	Manifest string
	Files    []ServerSyncLocal
}

// A prefix alone does not establish ownership. Only flat, regular files listed
// in a valid restore record are eligible; unexpected contents preserve a batch.
func readSyncTrashBatch(dir string) (syncTrashBatch, error) {
	batch := syncTrashBatch{Name: filepath.Base(dir), Files: []ServerSyncLocal{}}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return batch, errors.New("回收目录不是普通目录")
	}
	record := filepath.Join(dir, "restore.json")
	info, err = os.Lstat(record)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1024*1024 {
		return batch, errors.New("无效的地图恢复记录")
	}
	f, err := os.Open(record)
	if err != nil {
		return batch, err
	}
	data, err := io.ReadAll(io.LimitReader(f, 1024*1024+1))
	f.Close()
	if err != nil || len(data) > 1024*1024 {
		return batch, errors.New("地图恢复记录读取失败")
	}
	var names []string
	if json.Unmarshal(data, &names) != nil || len(names) == 0 {
		return batch, errors.New("地图恢复记录为空或无效")
	}
	allowed, maps := map[string]bool{}, map[string]bool{}
	for _, name := range names {
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\:") || filepath.Base(name) != name || allowed[name] {
			return batch, errors.New("地图恢复记录包含无效文件名")
		}
		allowed[name] = true
		if strings.EqualFold(filepath.Ext(name), ".vpk") {
			maps[strings.TrimSuffix(name, filepath.Ext(name))] = true
		}
	}
	if len(maps) == 0 {
		return batch, errors.New("恢复记录中没有地图")
	}
	for _, name := range names {
		ext := strings.ToLower(filepath.Ext(name))
		if !maps[strings.TrimSuffix(name, filepath.Ext(name))] || (ext != ".vpk" && ext != ".meta" && ext != ".jpg" && ext != ".jpeg" && ext != ".png" && ext != ".webp" && ext != ".gif") {
			return batch, errors.New("恢复记录包含无关文件")
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return batch, err
	}
	for _, entry := range entries {
		info, err := os.Lstat(filepath.Join(dir, entry.Name()))
		if err != nil || !info.Mode().IsRegular() || (entry.Name() != "restore.json" && !allowed[entry.Name()]) {
			return batch, errors.New("回收目录含未记录文件、子目录或链接，已保留")
		}
		batch.Files = append(batch.Files, ServerSyncLocal{Name: entry.Name(), Size: info.Size(), Modified: info.ModTime().UnixNano()})
	}
	sum := sha256.Sum256(data)
	batch.Manifest = hex.EncodeToString(sum[:])
	return batch, nil
}

func scanSyncTrash(root string) (ServerMapSyncTrashPreview, []syncTrashBatch, error) {
	preview := ServerMapSyncTrashPreview{}
	if root == "" {
		return preview, nil, errors.New("请先选择本机 addons 目录")
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return preview, nil, err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return preview, nil, err
	}
	preview.Directory = root
	disabled := filepath.Join(root, "disabled")
	batches := []syncTrashBatch{}
	info, err := os.Lstat(disabled)
	if err != nil && !os.IsNotExist(err) {
		return preview, nil, err
	}
	if err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return preview, nil, errors.New("disabled 不是普通目录，未清理任何文件")
		}
		entries, err := os.ReadDir(disabled)
		if err != nil {
			return preview, nil, err
		}
		for _, entry := range entries {
			if !strings.HasPrefix(entry.Name(), "server-sync-") {
				continue
			}
			batch, err := readSyncTrashBatch(filepath.Join(disabled, entry.Name()))
			if err != nil {
				preview.Skipped++
				preview.SkippedReasons = append(preview.SkippedReasons, entry.Name()+": "+err.Error())
				continue
			}
			batches = append(batches, batch)
			preview.Batches++
			for _, file := range batch.Files {
				if file.Name == "restore.json" {
					continue
				}
				preview.Files++
				preview.Bytes += file.Size
				if strings.EqualFold(filepath.Ext(file.Name), ".vpk") {
					preview.Maps++
				}
			}
		}
	}
	data, err := json.Marshal(struct {
		Root    string
		Batches []syncTrashBatch
	}{root, batches})
	if err != nil {
		return preview, nil, err
	}
	sum := sha256.Sum256(data)
	preview.ID = hex.EncodeToString(sum[:])
	return preview, batches, nil
}

func (a *App) PreviewServerMapSyncTrash() (ServerMapSyncTrashPreview, error) {
	a.mapSyncMu.Lock()
	defer a.mapSyncMu.Unlock()
	syncFinalizeMu.Lock()
	defer syncFinalizeMu.Unlock()
	preview, batches, err := scanSyncTrash(a.GetRootDirectory())
	if err != nil {
		return preview, err
	}
	preview.Entries = []ServerMapSyncTrashEntry{}
	for i := len(batches) - 1; i >= 0; i-- {
		batch := batches[i]
		var date string
		if key := strings.TrimPrefix(batch.Name, "server-sync-"); len(key) >= len("20060102-150405") {
			if parsed, err := time.ParseInLocation("20060102-150405", key[:len("20060102-150405")], time.Local); err == nil {
				date = parsed.Format(time.RFC3339)
			}
		}
		for _, file := range batch.Files {
			if !strings.EqualFold(filepath.Ext(file.Name), ".vpk") {
				continue
			}
			entry := ServerMapSyncTrashEntry{Batch: batch.Name, Name: file.Name, Size: file.Size, FolderDate: date}
			path := filepath.Join(preview.Directory, "disabled", batch.Name, file.Name)
			if meta, err := LoadWorkshopMeta(path); err == nil && meta != nil {
				entry.Title = strings.TrimSpace(meta.Title)
			}
			if entry.Title == "" {
				if info, err := parser.ReadVPKAddonInfo(path); err == nil {
					entry.Title = strings.TrimSpace(info.Title)
				}
			}
			preview.Entries = append(preview.Entries, entry)
		}
	}
	return preview, nil
}

func (a *App) RestoreServerMapSyncTrashEntry(previewID, batchName, filename string) (int, error) {
	if filename == "" {
		return 0, errors.New("请选择要恢复的 VPK")
	}
	return a.restoreServerMapSyncTrash(previewID, batchName, filename, false)
}

func (a *App) RestoreServerMapSyncTrashBatch(previewID, batchName string) (int, error) {
	return a.restoreServerMapSyncTrash(previewID, batchName, "", false)
}

// RestoreServerMapSyncTrashAll restores newer copies first and keeps any map
// with a destination conflict in the recycle bin, together with its sidecars.
func (a *App) RestoreServerMapSyncTrashAll(previewID string) (ServerMapSyncTrashRestoreResult, error) {
	a.mapSyncMu.Lock()
	defer a.mapSyncMu.Unlock()
	syncFinalizeMu.Lock()
	defer syncFinalizeMu.Unlock()
	result := ServerMapSyncTrashRestoreResult{Errors: []string{}}
	preview, batches, err := a.previewSyncTrashRestore(previewID, false)
	if err != nil {
		return result, err
	}
	a.mapSyncPlan = nil
	for i := len(batches) - 1; i >= 0; i-- {
		batch := batches[i]
		filesByBase := make(map[string][]ServerSyncLocal)
		for _, file := range batch.Files {
			if file.Name == "restore.json" {
				continue
			}
			base := strings.TrimSuffix(file.Name, filepath.Ext(file.Name))
			filesByBase[base] = append(filesByBase[base], file)
		}
		for _, file := range batch.Files {
			ext := filepath.Ext(file.Name)
			if !strings.EqualFold(ext, ".vpk") {
				continue
			}
			base := strings.TrimSuffix(file.Name, ext)
			count, err := restoreSyncTrashFiles(preview.Directory, batch.Name, filesByBase[base])
			if err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("%s：%v", file.Name, err))
				continue
			}
			result.Restored += count
		}
	}
	return result, nil
}

func (a *App) RestoreLastServerMapSync() (int, error) {
	return a.restoreServerMapSyncTrash("", "", "", true)
}

func (a *App) restoreServerMapSyncTrash(previewID, batchName, filename string, latest bool) (int, error) {
	a.mapSyncMu.Lock()
	defer a.mapSyncMu.Unlock()
	syncFinalizeMu.Lock()
	defer syncFinalizeMu.Unlock()
	preview, batches, err := a.previewSyncTrashRestore(previewID, latest)
	if err != nil {
		return 0, err
	}
	for i := len(batches) - 1; i >= 0; i-- {
		batch := batches[i]
		if !latest && batch.Name != batchName {
			continue
		}
		var files []ServerSyncLocal
		maps := make(map[string]bool)
		for _, file := range batch.Files {
			if strings.EqualFold(filepath.Ext(file.Name), ".vpk") && (filename == "" || file.Name == filename) {
				maps[strings.TrimSuffix(file.Name, filepath.Ext(file.Name))] = true
			}
		}
		if len(maps) == 0 {
			continue
		}
		for _, file := range batch.Files {
			if file.Name != "restore.json" && maps[strings.TrimSuffix(file.Name, filepath.Ext(file.Name))] {
				files = append(files, file)
			}
		}
		a.mapSyncPlan = nil
		return restoreSyncTrashFiles(preview.Directory, batch.Name, files)
	}
	return 0, errors.New("没有找到可恢复的同步隔离文件")
}

// Callers hold mapSyncMu and syncFinalizeMu across preview validation and restore.
func (a *App) previewSyncTrashRestore(previewID string, latest bool) (ServerMapSyncTrashPreview, []syncTrashBatch, error) {
	if a.HasActiveDownloads() {
		return ServerMapSyncTrashPreview{}, nil, errors.New("下载进行中，请等待完成或取消并停止任务后再恢复")
	}
	preview, batches, err := scanSyncTrash(a.GetRootDirectory())
	if err != nil {
		return preview, nil, err
	}
	if !latest && (previewID == "" || preview.ID != previewID) {
		return preview, nil, errors.New("本机目录或回收站内容已改变，请刷新回收站")
	}
	return preview, batches, nil
}

func restoreSyncTrashFiles(root, batch string, files []ServerSyncLocal) (int, error) {
	dir := filepath.Join(root, "disabled", batch)
	for _, file := range files {
		if _, err := os.Lstat(filepath.Join(root, file.Name)); err == nil {
			return 0, fmt.Errorf("%s 已存在，请先处理同名文件", file.Name)
		} else if !os.IsNotExist(err) {
			return 0, err
		}
		info, err := os.Lstat(filepath.Join(dir, file.Name))
		if err != nil || !info.Mode().IsRegular() || info.Size() != file.Size || info.ModTime().UnixNano() != file.Modified {
			return 0, fmt.Errorf("回收文件 %s 已改变，请刷新回收站", file.Name)
		}
	}
	count := 0
	for index, file := range files {
		if err := moveSyncFileNoReplace(filepath.Join(dir, file.Name), filepath.Join(root, file.Name)); err != nil {
			var rollback error
			for _, moved := range files[:index] {
				rollback = errors.Join(rollback, moveSyncFileNoReplace(filepath.Join(root, moved.Name), filepath.Join(dir, moved.Name)))
			}
			return 0, errors.Join(err, rollback)
		}
		if strings.EqualFold(filepath.Ext(file.Name), ".vpk") {
			count++
		}
	}
	return count, nil
}

// Delete individual recorded files, never recursively remove disabled or a
// batch. Keep the restore record if any file fails so remaining maps recover.
func (a *App) ClearServerMapSyncTrash(previewID string) (ServerMapSyncTrashResult, error) {
	a.mapSyncMu.Lock()
	defer a.mapSyncMu.Unlock()
	syncFinalizeMu.Lock()
	defer syncFinalizeMu.Unlock()
	result := ServerMapSyncTrashResult{Errors: []string{}}
	if a.HasActiveDownloads() {
		return result, errors.New("下载进行中，请等待完成后再清空地图同步回收站")
	}
	preview, batches, err := scanSyncTrash(a.GetRootDirectory())
	if err != nil {
		return result, err
	}
	if previewID == "" || preview.ID != previewID {
		return result, errors.New("本机目录或回收站内容已改变，请重新点击清空回收站并确认")
	}
	a.mapSyncPlan = nil
	for _, batch := range batches {
		dir := filepath.Join(preview.Directory, "disabled", batch.Name)
		failed := false
		for _, file := range batch.Files {
			if file.Name == "restore.json" {
				continue
			}
			if err := os.Remove(filepath.Join(dir, file.Name)); err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("%s/%s: %v", batch.Name, file.Name, err))
				failed = true
				break
			}
			result.Files++
			result.Bytes += file.Size
		}
		if failed {
			continue
		}
		if err := os.Remove(filepath.Join(dir, "restore.json")); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", batch.Name, err))
			continue
		}
		if err := os.Remove(dir); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", batch.Name, err))
		}
	}
	return result, nil
}
