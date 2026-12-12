package app

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"vpk-manager/internal/platform/protocol"
)

// Expose only display data; the transfer's signed URL and local paths stay private.
type SyncMapTransfer struct {
	ID         string `json:"id"`
	MapID      string `json:"map_id"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Progress   int    `json:"progress"`
	Downloaded int64  `json:"downloaded_size"`
	Total      int64  `json:"total_size"`
	Speed      string `json:"speed"`
	Notice     string `json:"notice"`
}

func downloadResultTime(t *DownloadTask) int64 {
	if t.finishedAt != 0 {
		return t.finishedAt
	}
	// Older stores have no finish time. IDs start with the creation UnixNano.
	prefix, _, _ := strings.Cut(t.ID, "-")
	stamp, _ := strconv.ParseInt(prefix, 10, 64)
	return stamp
}

func syncTaskRank(t *DownloadTask) int {
	if t.Status == "paused" {
		return 1
	}
	if downloadOccupiesTarget(t) {
		return 2
	}
	return 0
}

func preferredSyncTask(a, b *DownloadTask) *DownloadTask {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	if left, right := syncTaskRank(a), syncTaskRank(b); left != right {
		if right > left {
			return b
		}
		return a
	}
	left, right := downloadResultTime(a), downloadResultTime(b)
	if right > left || right == left && (b.CreatedAt > a.CreatedAt || b.CreatedAt == a.CreatedAt && b.ID > a.ID) {
		return b
	}
	return a
}

func (p *serverMapSyncPlan) matchDownloads(tasks []*DownloadTask, maps []ServerSyncMap) {
	// A numeric file ID is more specific than a shared parent workshop ID.
	parents := make(map[string]int)
	current := make(map[string]ServerSyncMap, len(maps))
	for _, m := range maps {
		parents[m.WorkshopID]++
		current[m.ID] = m
	}
	files := make(map[string]*DownloadTask)
	workshop := make(map[string]*DownloadTask)
	targets := make(map[string]bool)
	updating := make(map[string]bool)
	roots := make(map[string]bool)
	for _, t := range tasks {
		active := downloadOccupiesTarget(t)
		p.BusyDownloads = p.BusyDownloads || active
		if !active && t.Status != "failed" && t.Status != "completed" && t.Status != "cancelled" {
			continue
		}
		if _, ok := roots[t.rootDir]; !ok {
			root := filepath.Clean(t.rootDir)
			if resolved, err := filepath.EvalSymlinks(root); err == nil {
				root = resolved
			}
			roots[t.rootDir] = t.rootDir != "" && strings.EqualFold(root, p.Directory)
		}
		if !roots[t.rootDir] {
			continue
		}
		if active {
			// A Workshop update can also replace a renamed VPK with the same ID.
			if t.serverMap != nil {
				targets[strings.ToLower(t.serverMap.ID+".vpk")] = true
			} else if protocol.IsValidWorkshopID(t.WorkshopID) {
				updating[t.WorkshopID] = true
				targets[t.WorkshopID+".vpk"] = true
			}
			if t.Filename != "" {
				targets[strings.ToLower(filepath.Base(t.Filename))] = true
			}
		}
		index, key := workshop, t.WorkshopID
		if t.serverMap != nil {
			index, key = files, strings.ToLower(t.serverMap.ID)
		} else if !protocol.IsValidWorkshopID(key) {
			continue
		}
		index[key] = preferredSyncTask(index[key], t)
	}
	// Only defer moves that overlap a task in this addons directory.
	conflict := func(file ServerSyncLocal) bool {
		return targets[strings.ToLower(file.Name)] || updating[file.WorkshopID]
	}
	const reason = "下载任务正在使用此文件，已跳过，任务结束后可重新检查"
	cleanupCount := len(p.Cleanup)
	p.Cleanup = slices.DeleteFunc(p.Cleanup, func(file ServerSyncLocal) bool {
		if !conflict(file) {
			return false
		}
		p.ProtectedCleanup = append(p.ProtectedCleanup, ServerSyncMap{ID: file.Name, Title: file.Title, WorkshopID: file.WorkshopID, Size: file.Size, SourceProblem: reason})
		return true
	})
	blocked := make(map[string]bool)
	for _, file := range p.Replacements {
		if conflict(file) {
			blocked[strings.ToLower(file.Name)] = true
		}
	}
	occupied := make(map[string]bool)
	seen := make(map[string]bool)
	retrySourceChanged := false
	remaining := p.Missing[:0]
	p.Bytes = 0
	for _, m := range p.Missing {
		key := strings.ToLower(m.ID)
		t := files[key]
		id := m.WorkshopID
		if m.DownloadURL != "" || p.ServerDownloadOnly {
			if protocol.IsValidWorkshopID(m.ID) {
				id = m.ID
			} else if parents[id] > 1 {
				id = ""
			}
		}
		t = preferredSyncTask(t, workshop[id])
		if t != nil && downloadOccupiesTarget(t) {
			occupied[key+".vpk"] = true
			if !seen[t.ID] {
				seen[t.ID] = true
				p.InProgress = append(p.InProgress, SyncMapTransfer{t.ID, m.ID, defaultString(m.Title, m.ID), t.Status, t.Progress, t.DownloadedSize, t.TotalSize, t.Speed, t.Notice})
			}
			continue
		}
		if blocked[key+".vpk"] {
			occupied[key+".vpk"] = true
			m.SourceProblem = reason
			p.Unresolved = append(p.Unresolved, m)
			continue
		}
		if t != nil && t.Status == "failed" {
			// The old file may already be in the recycle bin. Preserve the
			// source, never the old URL, and bind the new choice to approval.
			if t.serverMap != nil && p.Server == communityMapServer && m.DownloadURL == "" {
				fresh := current[m.ID]
				retrySourceChanged = true
				if fresh.DownloadURL == "" || fresh.Size <= 0 || fresh.SHA256 == "" {
					m.SourceProblem = "上次服务器下载失败，暂时无法确认下载源，请稍后重新检查"
					if !p.VerifyMapContents {
						m.SourceProblem = "上次服务器下载失败，请开启内容校验后重新检查"
					}
					p.Unresolved = append(p.Unresolved, m)
					continue
				}
				m.DownloadURL, m.SHA256 = fresh.DownloadURL, fresh.SHA256
			}
			p.FailedIDs = append(p.FailedIDs, m.ID)
		}
		remaining = append(remaining, m)
		p.Bytes += m.Size
	}
	p.Missing = remaining
	p.Replacements = slices.DeleteFunc(p.Replacements, func(file ServerSyncLocal) bool { return occupied[strings.ToLower(file.Name)] })
	p.RequiresConfirmation = hasManualSyncDownloads(p.Missing)
	// Invalidate consent if the set of actionable files changes, not on each progress event.
	if retrySourceChanged || len(occupied) > 0 || cleanupCount != len(p.Cleanup) {
		h := sha256.New()
		h.Write([]byte(p.ID))
		for _, m := range p.Missing {
			h.Write([]byte("\x00" + m.ID))
			h.Write([]byte("\x02" + m.DownloadURL + "\x03" + m.SHA256))
		}
		for _, file := range p.Cleanup {
			h.Write([]byte("\x01" + file.Name))
		}
		p.ID = hex.EncodeToString(h.Sum(nil))
	}
}
