package network

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"time"
)

const routeLifetime = 30 * time.Minute

// Only use fixed public Steam resources, never a user's signed download link.
var probeFiles = []string{
	steamCDNSpeedTestURL,
	"https://cdn.steamusercontent.com/ugc/10630879313735449686/EA95DD369B4DDA7E4D2DB2B7009B629BB042492D/",
	"https://cdn.steamusercontent.com/ugc/18103302877366585120/5D1BCA74A0217F17C21743CA242B53278868D0D9/",
}

type routeResult struct {
	ip      string
	latency time.Duration
	speed   float64
}

func (s *IPSelector) useRouteLocked(r routeResult) {
	s.cachedBestIP, s.cachedBestCategory = r.ip, s.categoryForIPLocked(r.ip)
	s.cachedSpeed, s.latencyMS = r.speed, max(1, r.latency.Milliseconds())
}

func (s *IPSelector) RefreshRoute() {
	s.RefreshRouteContext(context.Background(), false, nil)
}

func (s *IPSelector) executeSelection(selection *ipSelection) (IPOption, error) {
	// API failures supply built-in options. A cancelled previous load, however,
	// must not leave the replacement selection without candidates.
	options, err := s.getCurrentIPOptions(selection.ctx)
	if errors.Is(err, context.Canceled) && selection.ctx.Err() == nil {
		options, _ = s.getCurrentIPOptions(selection.ctx)
	}
	s.mu.RLock()
	available := options[:0]
	for _, option := range options {
		if !time.Now().Before(s.failedUntil[option.IP]) {
			available = append(available, option)
		}
	}
	s.mu.RUnlock()
	routes := measureRoutes(selection.ctx, available, selection.operator, pingIP, testDownloadSpeed)
	return s.finishSelection(selection, routes)
}

func (s *IPSelector) finishSelection(selection *ipSelection, routes []routeResult) (IPOption, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer selection.cancel()
	// Settings can change and start another probe before cancellation returns.
	if s.selection != selection {
		return IPOption{}, errors.New("优选设置已更改，请重试")
	}
	s.selection = nil
	if err := selection.ctx.Err(); err != nil {
		return IPOption{}, err
	}
	s.refreshRestored = false
	now := time.Now()
	usable := routes[:0]
	for _, r := range routes {
		if !now.Before(s.failedUntil[r.ip]) {
			usable = append(usable, r)
		}
	}
	if len(usable) == 0 {
		s.expireSelectionLocked()
		if s.cachedBestIP == "" {
			s.retryAt = now.Add(time.Minute)
		}
		return IPOption{}, errors.New("所有候选节点测速均失败，请重试")
	}
	s.useRouteLocked(usable[0])
	s.backups = usable[1:]
	s.lastCheck, s.retryAt = now, time.Time{}
	return s.cachedOptionLocked(), nil
}

type routeCache struct {
	IPRouteStatus
	Operator string `json:"operator,omitempty"`
}

func (s *IPSelector) RestoreRoute(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var cached routeCache
	if err := json.Unmarshal(data, &cached); err != nil {
		return err
	}
	checked := time.UnixMilli(cached.CheckedAt)
	ip := net.ParseIP(cached.Option.IP)
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || cached.State != "ready" || time.Since(checked) >= routeLifetime || checked.After(time.Now()) {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.disabled && s.fixedIP == "" && s.cachedBestIP == "" && s.operator == cached.Operator && !time.Now().Before(s.failedUntil[cached.Option.IP]) {
		s.cachedBestIP, s.cachedBestCategory = cached.Option.IP, cached.Option.Category
		s.cachedSpeed, s.latencyMS, s.lastCheck = cached.Speed, cached.LatencyMS, checked
		s.refreshRestored = true
	}
	return nil
}

func (s *IPSelector) SaveRoute(path string) error {
	s.routeWriteMu.Lock()
	defer s.routeWriteMu.Unlock()
	s.mu.Lock()
	status := routeCache{IPRouteStatus: s.routeStatusLocked(), Operator: s.operator}
	auto := !s.disabled && s.fixedIP == ""
	s.mu.Unlock()
	if !auto {
		return nil
	}
	status.Selecting = false
	if status.State != "ready" {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	data, err := json.Marshal(status)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".route-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
