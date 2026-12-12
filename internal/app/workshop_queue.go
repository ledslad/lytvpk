package app

import (
	"container/list"
	"context"
	"fmt"

	"github.com/panjf2000/ants/v2"
)

const defaultDownloadLimit = 5

type downloadQueue struct {
	limit   *int // nil: not configured; explicit zero: unlimited
	running int
	waiting list.List
}

type queuedDownload struct {
	ctx        context.Context
	task       *DownloadTask
	stopCancel func() bool
}

func (q *downloadQueue) fileLimit() int {
	if q.limit == nil || *q.limit < 0 {
		return defaultDownloadLimit
	}
	return *q.limit
}

func (a *App) SetMaxConcurrentDownloads(n int) error {
	if n < 0 {
		return fmt.Errorf("同时下载数量不能为负数")
	}
	a.configWriteMu.Lock()
	a.mu.Lock()
	config := a.snapshotConfigLocked()
	config.MaxConcurrentDownloads = n
	err := a.writeConfigFileLocked(config)
	if err == nil {
		a.downloadQueue.limit = &n
	}
	a.mu.Unlock()
	a.configWriteMu.Unlock()
	if err != nil {
		return fmt.Errorf("保存下载设置失败: %w", err)
	}
	a.dispatchDownloads()
	return nil
}

// Waiting files occupy neither a worker nor a network connection.
func (a *App) enqueueDownload(ctx context.Context, task *DownloadTask) {
	a.mu.Lock()
	job := &queuedDownload{ctx: ctx, task: task}
	elem := a.downloadQueue.waiting.PushBack(job)
	job.stopCancel = context.AfterFunc(ctx, func() {
		a.mu.Lock()
		a.downloadQueue.waiting.Remove(elem)
		a.mu.Unlock()
		a.finishDownloadRun(task)
	})
	a.mu.Unlock()
	a.dispatchDownloads()
}

func (a *App) dispatchDownloads() {
	q := &a.downloadQueue
	for {
		a.mu.Lock()
		limit := q.fileLimit()
		if (limit > 0 && q.running >= limit) || q.waiting.Len() == 0 {
			a.mu.Unlock()
			return
		}
		job := q.waiting.Remove(q.waiting.Front()).(*queuedDownload)
		// Exactly one owner finishes the task: the cancellation callback or the worker.
		if !job.stopCancel() {
			a.mu.Unlock()
			continue
		}
		q.running++
		a.mu.Unlock()
		if err := ants.Submit(func() {
			defer a.releaseDownloadSlot()
			a.processDownloadTask(job.ctx, job.task, job.task.FileUrl)
		}); err != nil {
			taskManager.mu.Lock()
			if job.task.Status == "pending" {
				job.task.Status = "failing"
				job.task.Error = "启动下载失败: " + err.Error()
			}
			taskManager.mu.Unlock()
			a.finishDownloadRun(job.task)
			a.mu.Lock()
			q.running--
			a.mu.Unlock()
		}
	}
}

func (a *App) releaseDownloadSlot() {
	a.mu.Lock()
	a.downloadQueue.running--
	a.mu.Unlock()
	a.dispatchDownloads()
}
