package app

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"vpk-manager/internal/network"
)

func TestDownloadRouteRechecksOnlyEligibleSteamConnections(t *testing.T) {
	a := &App{}
	old := network.GlobalIPSelector
	t.Cleanup(func() { network.GlobalIPSelector = old })
	network.GlobalIPSelector = &network.IPSelector{}
	const steam = "https://cdn.steamusercontent.com/ugc/test"
	const ip = "192.0.2.4"
	task := &DownloadTask{UseOptimizedIP: true}
	ctx := context.Background()
	if got := a.downloadRouteIP(ctx, task, steam, ""); got != "" {
		t.Fatal("unexpected cold route", got)
	}
	network.GlobalIPSelector.ApplySettings(true, ip, "")
	if got := a.downloadRouteIP(ctx, task, steam, ""); got != ip {
		t.Fatal("retry did not pick up available route", got)
	}
	if got := a.downloadRouteIP(ctx, task, steam, "192.0.2.3"); got != "192.0.2.3" {
		t.Fatal("changed active route", got)
	}
	if got := a.downloadRouteIP(ctx, task, "https://example.com/file", ""); got != "" {
		t.Fatal("third party download used Steam route", got)
	}
	task.serverMap = &ServerSyncMap{}
	if got := a.downloadRouteIP(ctx, task, steam, ""); got != "" {
		t.Fatal("website map used Steam route", got)
	}
	task.serverMap, task.UseOptimizedIP = nil, false
	if got := a.downloadRouteIP(ctx, task, steam, ""); got != "" {
		t.Fatal("disabled task used Steam route", got)
	}
}

func TestDownloadWorkerCount(t *testing.T) {
	const steam = "https://cdn.steamusercontent.com/ugc/test"
	const other = "https://example.com/file"
	const large = 100 << 20
	workshop := &DownloadTask{WorkshopID: "123"}
	direct := &DownloadTask{WorkshopID: "direct-1"}
	for _, tc := range []struct {
		task *DownloadTask
		url  string
		size int64
		want int
	}{
		{workshop, steam, large, 8},
		{workshop, steam, 6 << 20, 2},
		{workshop, steam, 0, 1},
		{direct, steam, large, 8},
		{direct, other, large, 4},
		{&DownloadTask{serverMap: &ServerSyncMap{}}, other, large, 2},
	} {
		if got := downloadWorkerCount(tc.task, tc.url, tc.size); got != tc.want {
			t.Errorf("workers for %s (%d): got %d, want %d", tc.url, tc.size, got, tc.want)
		}
	}
}

func TestMapBudgetSyncingDoesNotBlockOtherMaps(t *testing.T) {
	old := mapBudget
	t.Cleanup(func() { mapBudget = old })
	mapBudget = &downloadBudget{}
	client := &http.Client{Transport: workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{Request: r, StatusCode: 503, Header: http.Header{"X-Lytvpk-Cloud": {"syncing"}, "Retry-After": {"5"}}, Body: http.NoBody}, nil
	})}
	req, _ := http.NewRequest("GET", communityMapWebsite+"/d/a.vpk", nil)
	if _, err := downloadRequest(client, req); err == nil || err.Error() != cloudSyncMessage || transientDownload(err) || !mapBudget.next.IsZero() {
		t.Fatalf("unexpected sync response: %v, cooldown %v", err, mapBudget.next)
	}
}

func TestMapBudgetRedirectAndLimit(t *testing.T) {
	old := mapBudget
	t.Cleanup(func() { mapBudget = old })
	mapBudget = &downloadBudget{}
	req, _ := http.NewRequest("GET", "https://l4d2.fastbot.top/d/test.vpk", nil)
	req.Header.Set("Range", "bytes=1-2")
	calls := 0
	client := &http.Client{Transport: workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		resp := &http.Response{Request: r, Header: make(http.Header), Body: http.NoBody}
		switch calls {
		case 1:
			resp.StatusCode = 302
			resp.Header.Set("X-LytVPK-Fallback", "local")
			resp.Header.Set("Location", "https://cloud.example/map")
		case 2:
			resp.StatusCode = 403
		case 3:
			if r.URL.Host != req.URL.Host || r.Header.Get("X-LytVPK-Fallback") != "local" || r.Header.Get("Range") != "bytes=1-2" {
				t.Fatal("wrong fallback")
			}
			resp.StatusCode = 206
		case 4:
			resp.StatusCode = 429
			resp.Header.Set("Retry-After", "8")
		default:
			t.Fatalf("unexpected call %d", calls)
		}
		return resp, nil
	})}
	resp, err := downloadRequest(client, req)
	if err != nil || resp.StatusCode != 206 {
		t.Fatalf("fallback %v %v", resp, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := downloadRequest(client, req.Clone(ctx)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	resp.Body.Close()
	resp, err = downloadRequest(client, req)
	if err != nil || resp.StatusCode != 429 || calls != 4 || time.Until(mapBudget.next) < 7*time.Second {
		t.Fatalf("limit %v %v", resp, err)
	}
	resp.Body.Close()
}

func TestCloudOnlyRetriesEntryWithoutLocalHeader(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://l4d2.fastbot.top/d/test.vpk", nil)
	calls := 0
	client := &http.Client{Transport: workshopRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("X-LytVPK-Fallback") != "" {
			t.Fatal("cloud-only request asked for local data")
		}
		resp := &http.Response{Request: r, Header: make(http.Header), Body: http.NoBody, StatusCode: 200}
		switch calls {
		case 1:
			resp.StatusCode = 302
			resp.Header.Set("Location", "https://cloud.example/expired")
		case 2:
			resp.StatusCode = 403
		case 3:
			if r.URL.Host != req.URL.Host {
				t.Fatal("did not retry original URL")
			}
		}
		return resp, nil
	})}
	resp, err := downloadRequest(client, req)
	if err != nil || calls != 3 || resp.StatusCode != 200 {
		t.Fatalf("retry: %v %v", resp, err)
	}
	resp.Body.Close()
}

func TestDownloadBudgetWaitOnlyOnServerBackoff(t *testing.T) {
	var budget downloadBudget
	if err := budget.wait(context.Background()); err != nil || !budget.next.IsZero() {
		t.Fatalf("normal requests should not create a cooldown: %v, %v", err, budget.next)
	}
	budget.next = time.Now().Add(time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := budget.wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("scheduled cooldown not respected: %v", err)
	}
}
