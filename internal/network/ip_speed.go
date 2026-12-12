package network

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	steamCDNSpeedTestURL = "https://cdn.steamusercontent.com/ugc/1852675168601248369/F20C8BCDE3535FB6415810D1B0A3BD7B404E4346/"
	ipSpeedWorkers       = 3
	ipSpeedTimeout       = 20 * time.Second
	ipWarmupSize         = 64 * 1024
	ipSampleSize         = 512 * 1024
)

func recommendedForOperator(recommend, operator string) bool {
	if operator == "" {
		return false
	}
	for _, name := range strings.Split(recommend, ",") {
		if strings.TrimSpace(name) == operator {
			return true
		}
	}
	return false
}

type speedProbe func(context.Context, string, string) (float64, time.Duration, error)

func measureRoutes(ctx context.Context, options []IPOption, operator string, ping func(context.Context, string) (time.Duration, error), download speedProbe) []routeResult {
	if ctx.Err() != nil {
		return nil
	}
	var recommended, ordinary []string
	for _, option := range normalizeIPOptions(options) {
		if recommendedForOperator(option.Recommend, operator) {
			recommended = append(recommended, option.IP)
		} else {
			ordinary = append(ordinary, option.IP)
		}
	}
	rankCount := 5
	if len(recommended) > 0 {
		rankCount = 3
	}
	candidates := append(recommended, fastestByLatency(ctx, ordinary, rankCount, ping)...)
	// Compare the same file across nodes. Switch samples only on total failure.
	for _, sample := range probeFiles {
		if len(candidates) == 0 || ctx.Err() != nil {
			break
		}
		if routes := fastestByDownload(ctx, candidates, sample, download); len(routes) > 0 {
			return routes
		}
	}
	return nil
}

func fastestByLatency(ctx context.Context, ips []string, limit int, ping func(context.Context, string) (time.Duration, error)) []string {
	type pingResult struct {
		ip      string
		latency time.Duration
		err     error
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	results := make([]pingResult, len(ips))
	var checks sync.WaitGroup
	for index, ip := range ips {
		checks.Go(func() {
			latency, err := ping(ctx, ip)
			results[index] = pingResult{ip: ip, latency: latency, err: err}
		})
	}
	checks.Wait()
	sort.SliceStable(results, func(i, j int) bool {
		return results[i].latency < results[j].latency
	})
	ranked := make([]string, 0, min(limit, len(results)))
	for _, result := range results {
		if result.err == nil {
			ranked = append(ranked, result.ip)
			if len(ranked) == limit {
				break
			}
		}
	}
	return ranked
}

func pingIP(ctx context.Context, ip string) (time.Duration, error) {
	start := time.Now()
	dialer := net.Dialer{Timeout: 1500 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip, "443"))
	if err != nil {
		return 0, err
	}
	latency := time.Since(start)
	conn.Close()
	return latency, nil
}

func fastestByDownload(ctx context.Context, ips []string, sample string, download speedProbe) []routeResult {
	jobs := make(chan int, len(ips))
	for index := range ips {
		jobs <- index
	}
	close(jobs)
	routes := make([]routeResult, len(ips))
	var workers sync.WaitGroup
	for range min(ipSpeedWorkers, len(ips)) {
		workers.Go(func() {
			for index := range jobs {
				if ctx.Err() != nil {
					return
				}
				nodeCtx, cancel := context.WithTimeout(ctx, ipSpeedTimeout)
				speed, latency, err := download(nodeCtx, ips[index], sample)
				if err == nil && nodeCtx.Err() == nil && speed > 0 {
					routes[index] = routeResult{ip: ips[index], speed: speed, latency: latency}
				}
				cancel()
			}
		})
	}
	workers.Wait()

	valid := routes[:0]
	for _, r := range routes {
		if r.ip != "" {
			valid = append(valid, r)
		}
	}
	sort.SliceStable(valid, func(i, j int) bool { return valid[i].speed > valid[j].speed })
	return valid
}

func testDownloadSpeed(ctx context.Context, ip, downloadURL string) (float64, time.Duration, error) {
	// Recommended nodes skip the ping phase. Time the first successful TCP
	// connection for every node without making an extra request.
	var latency atomic.Int64
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			start := time.Now()
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip, port))
			if err == nil {
				latency.CompareAndSwap(0, int64(time.Since(start)))
			}
			return conn, err
		},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
		DisableCompression:    true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	speed, err := measureIPDownload(ctx, client, downloadURL)
	return speed, time.Duration(latency.Load()), err
}

func measureIPDownload(ctx context.Context, client *http.Client, downloadURL string) (float64, error) {
	if _, _, err := readIPSample(ctx, client, downloadURL, 0, ipWarmupSize); err != nil {
		return 0, err
	}
	written, duration, err := readIPSample(ctx, client, downloadURL, ipWarmupSize, ipSampleSize)
	if err != nil {
		return 0, err
	}
	if written == 0 {
		return 0, errors.New("speed test returned no sample")
	}
	return float64(written) / (1024 * 1024) / max(duration, time.Nanosecond).Seconds(), nil
}

func readIPSample(ctx context.Context, client *http.Client, downloadURL string, offset, size int64) (int64, time.Duration, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return 0, 0, err
	}
	request.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, offset+size-1))
	request.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	response, err := client.Do(request)
	if err != nil {
		return 0, 0, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		return 0, 0, fmt.Errorf("bad status: %d", response.StatusCode)
	}
	mime := strings.ToLower(response.Header.Get("Content-Type"))
	if strings.HasPrefix(mime, "text/") || strings.HasPrefix(mime, "application/json") {
		return 0, 0, errors.New("unexpected probe content")
	}
	start := time.Now()
	written, err := io.Copy(io.Discard, io.LimitReader(response.Body, size))
	return written, time.Since(start), err
}
