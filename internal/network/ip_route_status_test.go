package network

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestDownloadIPWaitsOnlyForActiveColdSelection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s IPSelector
		const ip = "192.0.2.5"
		ctx := context.Background()
		start := time.Now()
		if got := s.WaitForDownloadIP(ctx); got != "" || s.IsSelecting() || !time.Now().Equal(start) {
			t.Fatal("an idle download started a new test or waited")
		}
		job := s.beginSelectionLocked(ctx)
		cancelled, cancel := context.WithCancel(ctx)
		time.AfterFunc(10*time.Millisecond, cancel)
		start = time.Now()
		if got := s.WaitForDownloadIP(cancelled); got != "" || time.Since(start) != 10*time.Millisecond || job.ctx.Err() != nil {
			t.Fatal("cancelling a download did not release only its waiter")
		}
		time.AfterFunc(6*time.Second, func() {
			if _, err := s.finishSelection(job, []routeResult{{ip: ip, speed: 12}}); err != nil {
				t.Error(err)
			}
		})
		start = time.Now()
		if got := s.WaitForDownloadIP(ctx); got != ip || time.Since(start) != 6*time.Second {
			t.Fatal("download did not adopt a completed probe immediately")
		}
		start = time.Now()
		s.beginSelectionLocked(ctx)
		if got := s.WaitForDownloadIP(ctx); got != ip || !time.Now().Equal(start) {
			t.Fatal("retention of a valid cached route failed during refresh")
		}
		s.ApplySettings(true, "192.0.2.6", "")
		if got := s.WaitForDownloadIP(ctx); got != "192.0.2.6" || !time.Now().Equal(start) {
			t.Fatal("fixed IP should be available immediately")
		}
		s.ApplySettings(false, "192.0.2.6", "")
		if got := s.WaitForDownloadIP(ctx); got != "" || !time.Now().Equal(start) {
			t.Fatal("disabled optimization should use DNS immediately")
		}
	})
}

func TestRuntimeRouteReuseAndFailure(t *testing.T) {
	const ip = "23.59.72.59"
	s := IPSelector{cachedBestIP: ip, lastCheck: time.Now().Add(-24 * time.Hour)}
	refresh := func() IPOption {
		t.Helper()
		option, err := s.RefreshRouteContext(context.Background(), false, func() {
			t.Fatal("automatic refresh started unexpectedly")
		})
		if err != nil {
			t.Fatal(err)
		}
		return option
	}
	if refresh().IP != ip || s.GetBestIP("") != ip {
		t.Fatal("runtime result was discarded")
	}
	s.MarkFailed(ip)
	if refresh().IP != "" || s.RouteStatus().State != "fallback" {
		t.Fatal("automatic refresh bypassed the retry delay")
	}
}

func TestDownloadWaitsForFailedProbeThenFallsBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s IPSelector
		ctx := context.Background()
		job := s.beginSelectionLocked(ctx)
		time.AfterFunc(4*time.Second, func() {
			if _, err := s.finishSelection(job, nil); err == nil {
				t.Error("empty probe succeeded")
			}
		})
		if got := s.WaitForDownloadIP(ctx); got != "" || s.RouteStatus().State != "fallback" {
			t.Fatal("download did not wait for DNS fallback")
		}
	})
}

func TestProbeUsesOnePrimaryAndTwoFallbackSamples(t *testing.T) {
	if len(probeFiles) != 3 || probeFiles[0] != steamCDNSpeedTestURL {
		t.Fatal(probeFiles)
	}
	for success := range probeFiles {
		calls := 0
		routes := measureRoutes(context.Background(), []IPOption{{IP: "192.0.2.1", Recommend: "移动"}}, "移动", nil,
			func(_ context.Context, ip, sample string) (float64, time.Duration, error) {
				if sample != probeFiles[calls] {
					t.Error("unexpected sample order")
				}
				calls++
				if calls <= success {
					return 0, 0, errors.New("sample unavailable")
				}
				return 10, time.Millisecond, nil
			})
		if len(routes) != 1 || calls != success+1 {
			t.Fatalf("success index %d: %d calls, routes %v", success, calls, routes)
		}
	}
}

func TestSelectionRechecksFailuresAndKeepsBackupOnRetestError(t *testing.T) {
	var s IPSelector
	job := s.beginSelectionLocked(context.Background())
	s.MarkFailed("23.59.72.59")
	best, err := s.finishSelection(job, []routeResult{
		{ip: "23.59.72.59", speed: 30}, {ip: "23.59.72.42", speed: 20}, {ip: "23.206.175.162", speed: 10},
	})
	if err != nil || best.IP != "23.59.72.42" {
		t.Fatalf("failed address reinstated: %+v, %v", best, err)
	}
	if _, err := s.finishSelection(s.beginSelectionLocked(context.Background()), nil); err == nil {
		t.Fatal("empty retest was treated as success")
	}
	s.MarkFailed(best.IP)
	if s.GetCachedBestIP() != "23.206.175.162" || s.GetCachedSpeed() != 10 {
		t.Fatal("previous backup lost after failed refresh")
	}
	s.ApplySettings(false, "23.59.72.59", "")
	if newWorkshopThumbnailProxy(&s).imageIP() != "" || s.GetCachedBestIP() != "" || s.GetFixedIP() == "" {
		t.Fatal("disable should bypass, but retain, the fixed preference")
	}
}

func TestRuntimeRouteAndImageFallback(t *testing.T) {
	const ip = "192.0.2.10"
	s := IPSelector{cachedBestIP: ip, cachedBestCategory: "test", cachedSpeed: 20, latencyMS: 25, lastCheck: time.Now()}
	thumbs := newWorkshopThumbnailProxy(&s)
	if got := s.RouteStatus(); got.Option.IP != ip || got.Speed != 20 || got.LatencyMS != 25 || thumbs.imageIP() != ip {
		t.Fatal(got)
	}
	thumbs.imageFailed(ip)
	if thumbs.imageIP() != "" || s.GetCachedBestIP() != ip {
		t.Fatal("image failure affected download route")
	}
	s.backups = []routeResult{{ip: "192.0.2.11", speed: 12, latency: 30 * time.Millisecond}}
	s.MarkFailed(ip)
	if got := s.RouteStatus(); got.Option.IP != "192.0.2.11" || got.Speed != 12 || thumbs.imageIP() != got.Option.IP {
		t.Fatal(got)
	}
	s.MarkFailed("192.0.2.11")
	if s.RouteStatus().State != "fallback" || thumbs.imageIP() != "" {
		t.Fatal("did not fall back")
	}
}

func TestRouteStatusOnlyShowsValidSelection(t *testing.T) {
	var s IPSelector
	if s.RouteStatus().State != "idle" {
		t.Fatal("new selector should not report success")
	}
	s.selection = &ipSelection{}
	if s.RouteStatus().State != "selecting" {
		t.Fatal("probe not visible")
	}
	s.selection = nil
	s.retryAt = time.Now().Add(time.Minute)
	if s.RouteStatus().State != "fallback" {
		t.Fatal("DNS fallback not visible")
	}
	s.retryAt = time.Time{}
	s.cachedBestIP, s.cachedBestCategory = "192.0.2.1", "test"
	s.lastCheck = time.Now()
	if route := s.RouteStatus(); route.State != "ready" || route.Option.IP != s.cachedBestIP || route.Option.Category != "test" {
		t.Fatal(route)
	}
}
