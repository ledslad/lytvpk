package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"vpk-manager/internal/network"
)

// Retries and range probes share the same budget as ordinary GETs.
type downloadBudget struct {
	mu   sync.Mutex
	next time.Time
}

var mapBudget = &downloadBudget{}
var workshopBudget = &downloadBudget{}

func (b *downloadBudget) wait(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b.mu.Lock()
		d := time.Until(b.next)
		b.mu.Unlock()
		if d <= 0 {
			return nil
		}
		if err := waitDownload(ctx, d); err != nil {
			return err
		}
	}
}

func waitDownload(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func downloadRequest(client *http.Client, req *http.Request) (*http.Response, error) {
	b := workshopBudget
	if strings.EqualFold(req.URL.Hostname(), "l4d2.fastbot.top") {
		b = mapBudget
	}
	if err := b.wait(req.Context()); err != nil {
		return nil, err
	}
	mapEntry := b == mapBudget && req.URL.Scheme == "https" && strings.HasPrefix(req.URL.Path, "/d/")
	allowLocal := false
	if mapEntry {
		originalRedirect := client.CheckRedirect
		copyClient := *client
		copyClient.CheckRedirect = func(next *http.Request, via []*http.Request) error {
			if len(via) == 1 && next.Response != nil && req.URL.RawQuery == "" {
				allowLocal = next.Response.Header.Get("X-LytVPK-Fallback") == "local"
			}
			if originalRedirect != nil {
				return originalRedirect(next, via)
			}
			if len(via) >= 10 {
				return errors.New("下载跳转次数过多")
			}
			return nil
		}
		client = &copyClient
	}
	resp, err := client.Do(req)
	// Retry only a failed downstream redirect, never an entry-point limit.
	if mapEntry && req.Context().Err() == nil {
		var ue *url.Error
		downstream := false
		if errors.As(err, &ue) {
			u, e := url.Parse(ue.URL)
			downstream = e == nil && u.Host != "" && !strings.EqualFold(u.Host, req.URL.Host)
		}
		if err == nil && resp.Request != nil && !strings.EqualFold(resp.Request.URL.Host, req.URL.Host) && (resp.StatusCode == 403 || resp.StatusCode == 404 || (resp.StatusCode >= 500 && resp.Header.Get("Retry-After") == "")) {
			downstream = true
		}
		if downstream {
			if resp != nil {
				resp.Body.Close()
			}
			if err := b.wait(req.Context()); err != nil {
				return nil, err
			}
			fallback := req.Clone(req.Context())
			if allowLocal {
				fallback.Header.Set("X-LytVPK-Fallback", "local")
			}
			resp, err = client.Do(fallback)
		}
	}
	if err != nil {
		return nil, err
	}
	if mapEntry && resp.StatusCode == http.StatusServiceUnavailable && resp.Header.Get("X-LytVPK-Cloud") == "syncing" && resp.Request != nil && resp.Request.URL.String() == req.URL.String() {
		resp.Body.Close()
		return nil, errors.New(cloudSyncMessage)
	}
	if resp.StatusCode == 429 || resp.StatusCode == 503 {
		delay := 3 * time.Second
		v := resp.Header.Get("Retry-After")
		if n, e := strconv.Atoi(v); e == nil && n > 0 {
			delay = time.Duration(min(n, 3600)) * time.Second
		} else if t, e := http.ParseTime(v); e == nil && t.After(time.Now()) {
			delay = min(time.Until(t), time.Hour)
		}
		b.mu.Lock()
		if until := time.Now().Add(delay); until.After(b.next) {
			b.next = until
		}
		b.mu.Unlock()
	}
	return resp, nil
}

type transferStatus int

func (s transferStatus) Error() string { return fmt.Sprintf("HTTP status: %d", s) }
func transientDownload(err error) bool {
	// A rejected redirect is wrapped in *url.Error, but isn't a route failure.
	if errors.Is(err, errMCPWorkshopDownloadURL) {
		return false
	}
	var status transferStatus
	if errors.As(err, &status) {
		return status == 408 || status == 429 || status >= 500
	}
	var ne net.Error
	return errors.As(err, &ne) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, errSingleDownloadStalled)
}

func (a *App) retryTransfer(ctx context.Context, task *DownloadTask, ip *string, attempt int, err error) bool {
	// Saved-block probes wrap transport errors too. Retry only transient
	// causes; a changed validator or range mismatch still pauses immediately.
	if attempt >= 2 || ctx.Err() != nil || !transientDownload(err) {
		return false
	}
	var status transferStatus
	if !errors.As(err, &status) && *ip != "" && network.GlobalIPSelector.GetFixedIP() == "" {
		network.GlobalIPSelector.MarkFailed(*ip)
		*ip = network.GlobalIPSelector.GetCachedBestIP()
		a.saveWorkshopRoute()
	}
	taskManager.mu.Lock()
	if status == 429 || status == 503 {
		task.Notice = fmt.Sprintf("下载源繁忙，稍后自动重试（%d/2）", attempt+1)
	} else {
		task.Notice = fmt.Sprintf("连接中断，正在恢复下载（%d/2）", attempt+1)
	}
	taskManager.mu.Unlock()
	a.emitDownloadTaskEvent("task_updated", task)
	if waitDownload(ctx, time.Second*(2<<attempt)) != nil {
		return false
	}
	taskManager.mu.Lock()
	task.Notice = ""
	taskManager.mu.Unlock()
	return true
}
