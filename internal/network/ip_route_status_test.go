package network

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestRestoredRouteCheckedOnceForMatchingOperator(t *testing.T) {
	const ip = "23.59.72.59"
	path := filepath.Join(t.TempDir(), "route.json")
	original := IPSelector{operator: "移动", cachedBestIP: ip, lastCheck: time.Now(), cachedSpeed: 10}
	if err := original.SaveRoute(path); err != nil {
		t.Fatal(err)
	}
	var s IPSelector
	s.ApplySettings(true, "", "联通")
	if err := s.RestoreRoute(path); err != nil || s.GetCachedBestIP() != "" {
		t.Fatalf("operator mismatch was not ignored: %v", err)
	}
	s.ApplySettings(true, "", "移动")
	if err := s.RestoreRoute(path); err != nil {
		t.Fatal(err)
	}
	// No live network: the only candidate is in cooldown.
	s.SetIPOptions([]IPOption{{IP: "23.59.72.42", Recommend: "移动"}})
	s.MarkFailed("23.59.72.42")
	thumbs := newWorkshopThumbnailProxy(&s)
	started := 0
	refresh := func() (IPOption, error) {
		return s.RefreshRouteContext(context.Background(), false, func() {
			started++
			if status := s.RouteStatus(); status.State != "ready" || !status.Selecting || s.GetBestIP("") != ip || thumbs.imageIP() != ip {
				t.Fatalf("background refresh hid usable route: %+v", status)
			}
			if _, err := s.RetestBestIP(context.Background(), func() { t.Fatal("duplicate started") }); err == nil {
				t.Fatal("manual test overlapped startup")
			}
		})
	}
	if _, err := refresh(); err == nil || s.GetCachedBestIP() != ip {
		t.Fatal("failed check discarded valid cache or never ran")
	}
	if option, err := refresh(); err != nil || option.IP != ip || started != 1 {
		t.Fatalf("legacy startup repeated probe: %+v, %v, calls=%d", option, err, started)
	}
	s.MarkFailed(ip)
	if option, err := refresh(); err != nil || option.IP != "" || started != 1 || s.RouteStatus().State != "fallback" {
		t.Fatal("automatic refresh bypassed the retry delay")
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

func TestRouteCacheAndImageFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "route.json")
	s := IPSelector{cachedBestIP: "192.0.2.10", cachedBestCategory: "test", cachedSpeed: 20, latencyMS: 25, lastCheck: time.Now()}
	if err := s.SaveRoute(path); err != nil {
		t.Fatal(err)
	}
	var restored IPSelector
	if err := restored.RestoreRoute(path); err != nil {
		t.Fatal(err)
	}
	thumbs := newWorkshopThumbnailProxy(&restored)
	if got := restored.RouteStatus(); got.Option.IP != s.cachedBestIP || got.Speed != 20 || got.LatencyMS != 25 || thumbs.imageIP() != s.cachedBestIP {
		t.Fatal(got)
	}
	thumbs.imageFailed(s.cachedBestIP)
	if thumbs.imageIP() != "" || restored.GetCachedBestIP() != s.cachedBestIP {
		t.Fatal("image failure affected download route")
	}
	restored.backups = []routeResult{{ip: "192.0.2.11", speed: 12, latency: 30 * time.Millisecond}}
	restored.MarkFailed(s.cachedBestIP)
	if got := restored.RouteStatus(); got.Option.IP != "192.0.2.11" || got.Speed != 12 || thumbs.imageIP() != got.Option.IP {
		t.Fatal(got)
	}
	restored.MarkFailed("192.0.2.11")
	if restored.RouteStatus().State != "fallback" || thumbs.imageIP() != "" {
		t.Fatal("did not fall back")
	}
}

func TestRouteCacheRejectsExpiredAndPrivateAddresses(t *testing.T) {
	for _, tc := range []struct {
		ip  string
		age time.Duration
	}{{"192.0.2.1", 31 * time.Minute}, {"10.0.0.1", time.Minute}, {"192.0.2.1", -time.Minute}} {
		path := filepath.Join(t.TempDir(), "route.json")
		s := IPSelector{cachedBestIP: tc.ip, lastCheck: time.Now().Add(-tc.age)}
		if err := s.SaveRoute(path); err != nil {
			t.Fatal(err)
		}
		var restored IPSelector
		if err := restored.RestoreRoute(path); err != nil || restored.GetCachedBestIP() != "" {
			t.Fatalf("accepted %v: %v", tc, err)
		}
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
	s.lastCheck = time.Now().Add(-31 * time.Minute)
	if s.GetCachedBestIPOption().IP != "" || s.RouteStatus().State != "idle" {
		t.Fatal("expired address still visible")
	}
}
