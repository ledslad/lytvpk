package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"vpk-manager/internal/network"
)

var downloadTaskSequence atomic.Uint64

func downloadWorkerCount(task *DownloadTask, rawURL string, size int64) int {
	limit := 4
	switch {
	case task.serverMap != nil:
		limit = 2
	case network.IsSteamDownloadURL(rawURL), task.WorkshopID != "" && !strings.HasPrefix(task.WorkshopID, "direct-"):
		limit = 8
	}
	return network.CalculateThreadCount(size, limit)
}

func (a *App) downloadRouteIP(ctx context.Context, task *DownloadTask, rawURL, current string) string {
	if task.serverMap != nil || !task.UseOptimizedIP || !network.IsSteamDownloadURL(rawURL) {
		return ""
	}
	if current != "" {
		return current
	}
	selector := network.GlobalIPSelector
	// A startup download can reach the queue before the monitor reserves
	// the probe. If another caller wins the race, join that probe below.
	if selector.RouteStatus().State == "idle" && ctx.Err() == nil {
		settings := a.GetWorkshopIPSettings()
		if settings.Enabled && settings.FixedIP == "" {
			if done, err := a.queueWorkshopIPSelection(settings, selector, false); err == nil {
				select {
				case <-ctx.Done():
					return ""
				case <-done:
				}
			}
		}
	}
	return selector.WaitForDownloadIP(ctx)
}

type ExistingWorkshopFile struct {
	WorkshopID string `json:"workshop_id"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Location   string `json:"location"`
	Size       int64  `json:"size"`
	Enabled    bool   `json:"enabled"`
}

// CheckWorkshopExists 检查指定 workshop ID 是否已存在
func (a *App) CheckWorkshopExists(workshopID string) *ExistingWorkshopFile {
	if workshopID == "" || strings.HasPrefix(workshopID, "direct-") {
		return nil
	}

	rootDirectory := a.GetRootDirectory()
	var existing *ExistingWorkshopFile
	if rootDirectory == "" {
		return nil
	}

	a.vpkCache.Range(func(key, value interface{}) bool {
		cache := value.(*VPKFileCache)
		expectedDirectory := rootDirectory
		switch cache.File.Location {
		case "disabled", "workshop":
			expectedDirectory = filepath.Join(rootDirectory, cache.File.Location)
		case "root":
		default:
			return true
		}
		if !strings.EqualFold(filepath.Dir(cache.File.Path), expectedDirectory) {
			return true
		}
		if cache.File.WorkshopID == workshopID {
			info, err := os.Stat(cache.File.Path)
			if err != nil || !info.Mode().IsRegular() {
				return true
			}
			existing = &ExistingWorkshopFile{
				WorkshopID: cache.File.WorkshopID,
				Name:       cache.File.Name,
				Path:       cache.File.Path,
				Location:   cache.File.Location,
				Size:       info.Size(),
				Enabled:    cache.File.Enabled,
			}
			return false
		}
		return true
	})

	return existing
}

func (a *App) StartDownloadTask(details WorkshopFileDetails, useOptimizedIP bool) string {
	a.mapSyncMu.Lock()
	defer a.mapSyncMu.Unlock()
	return a.startDownloadTask(details, useOptimizedIP, false)
}

func (a *App) startDownloadTask(details WorkshopFileDetails, useOptimizedIP bool, syncDownload bool) string {
	return a.createDownloadTask(details, useOptimizedIP, syncDownload, nil, a.GetRootDirectory(), false)
}

func (a *App) createDownloadTask(details WorkshopFileDetails, useOptimizedIP bool, syncDownload bool, serverMap *ServerSyncMap, rootDirectory string, preserveExisting bool) string {
	return a.createCheckedTask(details, useOptimizedIP, syncDownload, serverMap, rootDirectory, preserveExisting, syncDownloadCheck{})
}

func (a *App) createCheckedTask(details WorkshopFileDetails, useOptimizedIP bool, syncDownload bool, serverMap *ServerSyncMap, rootDirectory string, preserveExisting bool, check syncDownloadCheck) string {
	ctx, cancel := context.WithCancel(context.Background())
	task := newDownloadTask(details, rootDirectory, useOptimizedIP, cancel)
	task.syncCheck = check
	if syncDownload && serverMap == nil {
		task.syncCheck.WorkshopSize = task.TotalSize
	}
	task.syncDownload = syncDownload
	task.preserveExisting = preserveExisting
	task.serverMap = serverMap
	if serverMap != nil {
		task.Filename = serverMap.ID + ".vpk"
		task.UseOptimizedIP = false
	}
	taskID := task.ID

	a.downloadExitMu.Lock()
	exitBlocked := a.downloadExitRequested
	if exitBlocked {
		cancel()
		task.Status = "failed"
		task.Error = "程序正在退出，无法开始新下载"
	} else if existing := activeDownloadID(task); existing != "" {
		a.downloadExitMu.Unlock()
		cancel()
		return existing
	}
	task.workerActive = !exitBlocked
	taskManager.mu.Lock()
	taskManager.tasks[taskID] = task
	taskManager.mu.Unlock()
	if exitBlocked {
		a.downloadExitMu.Unlock()
		a.emitDownloadTaskEvent("task_updated", task)
		return taskID
	}

	// An MCP enqueue can reuse this task only after its save has succeeded.
	err := a.persistDownloadTasksNow()
	if err != nil {
		log.Printf("保存下载任务记录失败: %v", err)
		cancel()
		taskManager.mu.Lock()
		task.Status = "failed"
		task.workerActive = false
		task.Error = "无法保存下载任务记录: " + err.Error()
		taskManager.mu.Unlock()
	}
	a.downloadExitMu.Unlock()

	if err != nil {
		a.emitDownloadTaskEvent("task_updated", task)
	} else {
		a.publishDownloadTask("task_updated", task)
		a.enqueueDownload(ctx, task)
	}
	return taskID
}

func newDownloadTask(details WorkshopFileDetails, rootDir string, useOptimizedIP bool, cancel context.CancelFunc) *DownloadTask {
	filename := workshopDownloadFilename(details.PublishedFileId, details.Filename)
	title := details.Title
	if strings.HasPrefix(details.PublishedFileId, "direct-") {
		title = filename
	}

	return &DownloadTask{
		ID:             fmt.Sprintf("%d-%d", time.Now().UnixNano(), downloadTaskSequence.Add(1)),
		WorkshopID:     details.PublishedFileId,
		Title:          title,
		Filename:       filename,
		PreviewUrl:     details.PreviewUrl,
		FileUrl:        details.FileUrl,
		Description:    details.Description,
		UseOptimizedIP: useOptimizedIP,
		Status:         "pending",
		TotalSize:      parseFileSize(details.FileSize),
		CreatedAt:      time.Now().Format("2006-01-02 15:04:05"),
		cancelFunc:     cancel,
		rootDir:        rootDir,
	}
}

func (a *App) processDownloadTask(ctx context.Context, task *DownloadTask, downloadUrl string) {
	defer a.finishDownloadRun(task)
	downloadRoot := task.rootDir
	if downloadRoot == "" {
		downloadRoot = a.GetRootDirectory()
	}
	updateStatus := func(status string, err string) {
		if status == "failed" && task.serverMap != nil {
			err += "；可前往 " + communityMapWebsite + "/ 手动下载。已隔离的旧图不会自动还原。"
		}
		taskManager.mu.Lock()
		if task.Status != "pausing" && task.Status != "cancelling" && ctx.Err() == nil {
			if status == "downloading" && task.Status == "finalizing" {
				task.Notice = err
			} else {
				if status == "failed" {
					task.Status = "failing"
				} else {
					task.Status = status
				}
				task.Error = err
			}
		}
		taskManager.mu.Unlock()
		a.emitDownloadTaskEvent("task_updated", task)
	}

	if ctx.Err() != nil {
		return
	}
	updateStatus("downloading", "")

	if downloadRoot == "" {
		updateStatus("failed", "Root directory not set")
		return
	}

	if downloadUrl == "" {
		updateStatus("failed", "Download URL is empty")
		return
	}
	if task.policy != "" && !isWorkshopMCPDownloadURL(downloadUrl) {
		updateStatus("failed", errMCPWorkshopDownloadURL.Error())
		return
	}

	// IP Optimization
	// Check global preferred IP setting
	if task.serverMap == nil && a.GetWorkshopPreferredIP() {
		taskManager.mu.Lock()
		task.UseOptimizedIP = true
		taskManager.mu.Unlock()
	}

	bestIP := a.downloadRouteIP(ctx, task, downloadUrl, "")
	if ctx.Err() != nil {
		return
	}

	// Ensure temp directory exists
	tempDir := filepath.Join(downloadRoot, "temp")
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		updateStatus("failed", "Failed to create temp dir: "+err.Error())
		return
	}

	// First, try to get file size via HEAD request for chunked download decision
	totalSize := task.TotalSize
	if totalSize == 0 {
		totalSize = a.getFileSize(ctx, downloadUrl, bestIP, task.policy != "")
		if totalSize > 0 {
			taskManager.mu.Lock()
			task.TotalSize = totalSize
			taskManager.mu.Unlock()
			a.emitDownloadTaskEvent("task_updated", task)
		}
	}
	if ctx.Err() != nil {
		return
	}

	threadCount := downloadWorkerCount(task, downloadUrl, totalSize)

	// Use chunked download if multiple threads are needed
	taskManager.mu.RLock()
	resumeSingle := task.transfer != nil && task.transfer.mode == "single"
	taskManager.mu.RUnlock()
	if !resumeSingle && threadCount > 1 && totalSize > 0 {
		fmt.Printf("[Download] Using %d-thread download for %s (Size: %.2f MB)\n",
			threadCount, task.Filename, float64(totalSize)/1024/1024)

		var finalPath string
		var err error
		for attempt := 0; ; attempt++ {
			bestIP = a.downloadRouteIP(ctx, task, downloadUrl, bestIP)
			finalPath, err = a.processChunkedDownload(ctx, task, downloadUrl, bestIP, totalSize, threadCount, tempDir)
			if !a.retryTransfer(ctx, task, &bestIP, attempt, err) {
				break
			}
		}
		if err != nil {
			// Parallel chunks need a strong file identity. If unavailable,
			// start a fresh single-connection transfer.
			if errors.Is(err, errChunkResumeProbeNotConfirmed) {
				// One probe cannot establish that the old complete blocks are
				// obsolete. Keep them paused for a later explicit retry.
				taskManager.mu.Lock()
				if ctx.Err() == nil && task.Status != "pausing" && task.Status != "cancelling" {
					task.Status = "pausing"
					task.Notice = "服务器暂未确认已有分块的版本，已保留进度；稍后可再试继续"
				}
				taskManager.mu.Unlock()
				return
			} else if errors.Is(err, errRangeNotSupported) {
				if errors.Is(err, errRangeMissingStrongETag) {
					fmt.Printf("[Download] Range response has no strong ETag; downloading from zero with a single connection\n")
				} else {
					fmt.Printf("[Download] Parallel byte-range download unavailable; using a single connection\n")
				}
				// Continue to single-thread download below
			} else if ctx.Err() != nil {
				return
			} else {
				updateStatus("failed", err.Error())
				return
			}
		} else {
			// Chunked download succeeded
			if !a.beginDownloadFinalizing(ctx, task) {
				return
			}
			targetPath := filepath.Join(downloadRoot, filepath.Base(task.Filename))

			// For direct downloads, use timestamp for uniqueness
			if strings.HasPrefix(task.WorkshopID, "direct-") {
				ext := filepath.Ext(task.Filename)
				ms := time.Now().UnixNano() / int64(time.Millisecond)
				newFilename := fmt.Sprintf("%d%s", ms, ext)
				taskManager.mu.Lock()
				task.Filename = newFilename
				taskManager.mu.Unlock()
				targetPath = filepath.Join(downloadRoot, newFilename)
				a.emitDownloadTaskEvent("task_updated", task)
			}

			if err := a.completeDownload(ctx, task, downloadRoot, finalPath, targetPath, updateStatus); err != nil {
				updateStatus("failed", workshopDownloadInstallError(err))
				return
			}

			updateStatus("completed", "")
			return
		}
	}

	// Single-thread download (also used when the server rejects byte ranges).
	var tempPath, cd string
	var err error
	for attempt := 0; ; attempt++ {
		bestIP = a.downloadRouteIP(ctx, task, downloadUrl, bestIP)
		tempPath, cd, err = a.downloadSingle(ctx, task, downloadUrl, bestIP, tempDir)
		if !a.retryTransfer(ctx, task, &bestIP, attempt, err) {
			break
		}
	}
	if err != nil {
		if ctx.Err() == nil {
			updateStatus("failed", err.Error())
		}
		return
	}
	if !a.beginDownloadFinalizing(ctx, task) {
		return
	}
	targetPath := filepath.Join(downloadRoot, filepath.Base(task.Filename))

	// Prefer the filename supplied by the server for direct downloads.
	if cd != "" {
		if _, params, mimeErr := mime.ParseMediaType(cd); mimeErr == nil {
			if filename, ok := params["filename"]; ok && filename != "" {
				filename = workshopDownloadFilename(task.WorkshopID, filename)
				if task.syncDownload && filepath.Ext(filename) != ".vpk" {
					updateStatus("failed", "同步下载返回了非 VPK 文件，未安装："+filename)
					return
				}

				// Response filenames can reveal a real archive extension absent from
				// the API metadata. Keep the actual workshop ID as the basename.
				// A sync task remains pinned to its validated ID.vpk manifest entry.
				if task.policy != "" && filename != task.Filename {
					updateStatus("failed", "工坊下载文件名与已确认的目标不符，请重新解析")
					return
				}
				if !task.syncDownload && task.policy == "" {
					taskManager.mu.Lock()
					task.Filename = filename
					if strings.HasPrefix(task.WorkshopID, "direct-") {
						task.Title = filename
					}
					taskManager.mu.Unlock()
					targetPath = filepath.Join(downloadRoot, filename)
					a.emitDownloadTaskEvent("task_updated", task)
				}
			}
		}
	}
	if !task.syncDownload && (task.Filename == "unknown.vpk" || task.Filename == "") {
		newFilename := fmt.Sprintf("unknown_%d.vpk", time.Now().Unix())
		taskManager.mu.Lock()
		task.Filename = newFilename
		taskManager.mu.Unlock()
		targetPath = filepath.Join(downloadRoot, newFilename)
		a.emitDownloadTaskEvent("task_updated", task)
	}

	// For direct downloads, ALWAYS use timestamp to ensure uniqueness
	if strings.HasPrefix(task.WorkshopID, "direct-") {
		// Use timestamp with ms
		ext := filepath.Ext(task.Filename)
		ms := time.Now().UnixNano() / int64(time.Millisecond)
		newFilename := fmt.Sprintf("%d%s", ms, ext)

		taskManager.mu.Lock()
		task.Filename = newFilename
		// task.Title = newFilename // Keep original title for readability
		taskManager.mu.Unlock()

		targetPath = filepath.Join(downloadRoot, newFilename)
		a.emitDownloadTaskEvent("task_updated", task)
	}

	if err := a.completeDownload(ctx, task, downloadRoot, tempPath, targetPath, updateStatus); err != nil {
		updateStatus("failed", workshopDownloadInstallError(err))
		return
	}
	updateStatus("completed", "")
}

// Single-stream and chunked transfers must enforce the same install policy.
func (a *App) completeDownload(ctx context.Context, task *DownloadTask, root, tempPath, targetPath string, updateStatus func(string, string)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if task.policy != "" {
		if task.syncDownload {
			return errors.New("下载任务不能同时使用同步和 MCP 安装策略")
		}
		if err := a.installDownloadedWorkshopFile(task, root, tempPath, targetPath); err != nil {
			return err
		}
	} else if err := a.commitDownloadFile(ctx, task, tempPath, targetPath); err != nil {
		return err
	}
	taskManager.mu.Lock()
	task.transfer = nil
	taskManager.mu.Unlock()
	if !task.syncDownload {
		a.downloadPreviewImage(task, targetPath)
	}
	targetPath = a.finishWorkshopDownloadInstall(task, targetPath, root)
	a.handleArchiveExtraction(task, targetPath, root, updateStatus)
	setDownloadTaskFilePath(task, targetPath)
	return nil
}

func (a *App) finishWorkshopDownloadInstall(task *DownloadTask, targetPath, downloadRoot string) string {
	if task.syncDownload || a.GetWorkshopMetaEnabled() {
		details := WorkshopFileDetails{
			PublishedFileId: task.WorkshopID,
			Title:           task.Title,
			PreviewUrl:      task.PreviewUrl,
			FileUrl:         task.FileUrl,
			Description:     task.Description,
		}
		var err error
		if task.syncDownload {
			err = saveDownloadMeta(task, targetPath, details)
		} else {
			err = saveWorkshopMeta(targetPath, details, task.policy != mcpWorkshopNoReplace)
		}
		if err != nil {
			log.Printf("保存下载元数据失败 (%s): %v", targetPath, err)
		}
	}
	if task.syncDownload || task.policy == mcpWorkshopNoReplace {
		return targetPath
	}
	return a.replaceExistingMod(targetPath, task.WorkshopID, downloadRoot)
}

func (a *App) findExistingWorkshopModLocked(newFilePath, workshopID, downloadRoot string) (oldFilePath, oldLocation string) {
	if !a.workshopMetaEnabled || workshopID == "" || strings.HasPrefix(workshopID, "direct-") {
		return "", ""
	}

	// Keep automatic replacement limited to the original meta-backed scope.
	a.vpkCache.Range(func(key, value interface{}) bool {
		cache := value.(*VPKFileCache)
		if cache.MetaWorkshopID != workshopID {
			return true
		}
		rel, err := filepath.Rel(downloadRoot, cache.File.Path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && cache.File.WorkshopID == workshopID && cache.File.Path != newFilePath {
			oldFilePath = cache.File.Path
			oldLocation = cache.File.Location
			return false
		}
		return true
	})
	return oldFilePath, oldLocation
}

// replaceExistingMod 下载完成后，查找同workshopId的旧mod并替换
// 将新文件移动到旧mod所在目录，删才旧文件及其关联文件
func (a *App) replaceExistingMod(newFilePath string, workshopID string, downloadRoot string) string {
	a.mu.RLock()
	oldFilePath, oldLocation := a.findExistingWorkshopModLocked(newFilePath, workshopID, downloadRoot)
	a.mu.RUnlock()

	if oldFilePath == "" {
		return newFilePath
	}

	log.Printf("发玏同ID旧Mod: %s (位置: %s)，准勇替换", oldFilePath, oldLocation)

	// 标换旧mod位置确定目录
	var targetDir string
	switch oldLocation {
	case "disabled":
		targetDir = filepath.Join(downloadRoot, "disabled")
	case "workshop":
		targetDir = filepath.Join(downloadRoot, "workshop")
	default:
		targetDir = downloadRoot
	}

	// 删才旧文件及其关联文件（.meta, 预览图）
	oldBase := strings.TrimSuffix(oldFilePath, filepath.Ext(oldFilePath))
	for _, ext := range []string{filepath.Ext(oldFilePath), ".meta", ".jpg", ".png", ".jpeg", ".gif"} {
		if ext == "" {
			continue
		}
		associatePath := oldBase + ext
		if err := os.Remove(associatePath); err != nil && !os.IsNotExist(err) {
			log.Printf("删才旧关联文件失败: %s, %v", associatePath, err)
		}
	}

	// 移动新文件到目录目录
	newFilename := filepath.Base(newFilePath)
	targetPath := filepath.Join(targetDir, newFilename)

	// 如果目录目录与旧mod目录目录目录，无需移动
	if filepath.Dir(newFilePath) == targetDir {
		log.Printf("新文件圂目录目录: %s", targetPath)
		return targetPath
	}

	if err := os.Rename(newFilePath, targetPath); err != nil {
		log.Printf("移动新文件到目彗目录失败: %s -> %s, %v", newFilePath, targetPath, err)
		return newFilePath
	}

	// 同旦移动新文件的关联文件（.meta, 预览图）
	newBase := strings.TrimSuffix(newFilePath, filepath.Ext(newFilePath))
	targetBase := strings.TrimSuffix(targetPath, filepath.Ext(targetPath))
	for _, ext := range []string{".meta", ".jpg", ".png", ".jpeg", ".gif"} {
		srcPath := newBase + ext
		dstPath := targetBase + ext
		if _, err := os.Stat(srcPath); err == nil {
			if err := os.Rename(srcPath, dstPath); err != nil {
				log.Printf("移动关聚文件失败: %s -> %s, %v", srcPath, dstPath, err)
			}
		}
	}

	log.Printf("已替捩旧Mod，新文件位罎: %s", targetPath)
	return targetPath
}
