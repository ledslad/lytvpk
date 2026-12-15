package network

import (
	"context"
	"errors"
	"time"
)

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
	now := time.Now()
	usable := routes[:0]
	for _, r := range routes {
		if !now.Before(s.failedUntil[r.ip]) {
			usable = append(usable, r)
		}
	}
	if len(usable) == 0 {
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
