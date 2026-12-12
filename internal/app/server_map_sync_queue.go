package app

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"slices"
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

func (p *serverMapSyncPlan) matchDownloads(tasks []*DownloadTask, maps []ServerSyncMap) {
	// A numeric file ID is more specific than a shared parent workshop ID.
	parents := make(map[string]int)
	for _, m := range maps {
		parents[m.WorkshopID]++
	}
	files := make(map[string]*DownloadTask)
	workshop := make(map[string]*DownloadTask)
	targets := make(map[string]bool)
	updating := make(map[string]bool)
	roots := make(map[string]bool)
	for _, t := range tasks {
		active := t.workerActive || t.Status == "paused" || t.Status == "pending" || t.Status == "downloading" || t.Status == "selecting_ip" || t.Status == "finalizing" || t.Status == "pausing" || t.Status == "cancelling"
		p.BusyDownloads = p.BusyDownloads || active
		if !active && t.Status != "failed" {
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
		if old := index[key]; old == nil || old.Status == "failed" || old.Status == "paused" && active {
			index[key] = t
		}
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
		p.ProtectedCleanup = append(p.ProtectedCleanup, ServerSyncMap{ID: file.Name, Title: file.Title, SourceProblem: reason})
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
		if other := workshop[id]; other != nil && (t == nil || t.Status == "failed") {
			t = other
		}
		if t != nil && t.Status != "failed" {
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
		if t != nil {
			p.FailedIDs = append(p.FailedIDs, m.ID)
		}
		remaining = append(remaining, m)
		p.Bytes += m.Size
	}
	p.Missing = remaining
	p.Replacements = slices.DeleteFunc(p.Replacements, func(file ServerSyncLocal) bool { return occupied[strings.ToLower(file.Name)] })
	p.RequiresConfirmation = hasManualSyncDownloads(p.Missing)
	// Invalidate consent if the set of actionable files changes, not on each progress event.
	if len(occupied) > 0 || cleanupCount != len(p.Cleanup) {
		h := sha256.New()
		h.Write([]byte(p.ID))
		for _, m := range p.Missing {
			h.Write([]byte("\x00" + m.ID))
		}
		for _, file := range p.Cleanup {
			h.Write([]byte("\x01" + file.Name))
		}
		p.ID = hex.EncodeToString(h.Sum(nil))
	}
}
