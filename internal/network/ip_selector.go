package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	steamCDNDomain          = "cdn.steamusercontent.com"
	uncategorizedIPCategory = "未分类"
	builtinIPCategory       = "内置"
	customIPCategory        = "自定义"
)

type IPOption struct {
	IP        string `json:"ip"`
	Category  string `json:"category"`
	Recommend string `json:"recommend,omitempty"`
}

// Embedded Steam CDN IP list (Fallback)
var defaultSteamCDNIPs = []string{
	"23.59.72.59",
	"23.59.72.42",
	"23.206.175.162",
	"23.206.175.170",
	"23.55.51.221",
	"23.67.75.74",
}

func defaultIPOptions() []IPOption {
	options := make([]IPOption, 0, len(defaultSteamCDNIPs))
	for _, ip := range defaultSteamCDNIPs {
		options = append(options, IPOption{IP: ip, Category: builtinIPCategory})
	}
	return options
}

func decodeIPOptions(body io.Reader) ([]IPOption, error) {
	var options []IPOption
	if err := json.NewDecoder(body).Decode(&options); err != nil {
		return nil, err
	}
	return normalizeIPOptions(options), nil
}

func normalizeIPOptions(options []IPOption) []IPOption {
	normalized := make([]IPOption, 0, len(options))
	seen := make(map[string]int, len(options))
	for _, option := range options {
		address, err := netip.ParseAddr(strings.TrimSpace(option.IP))
		if err != nil || address.Zone() != "" {
			continue
		}
		option.IP = address.Unmap().String()
		option.Recommend = strings.TrimSpace(option.Recommend)
		if index, exists := seen[option.IP]; exists {
			if option.Recommend != "" {
				previous := &normalized[index]
				previous.Recommend = strings.Trim(previous.Recommend+","+option.Recommend, ",")
			}
			continue
		}

		option.Category = strings.TrimSpace(option.Category)
		if option.Category == "" {
			option.Category = uncategorizedIPCategory
		}
		seen[option.IP] = len(normalized)
		normalized = append(normalized, option)
	}
	return normalized
}

func ipOptionsToIPs(options []IPOption) []string {
	ips := make([]string, 0, len(options))
	for _, option := range options {
		ips = append(ips, option.IP)
	}
	return ips
}

func normalizeIPPoolAPILine(line APILine) APILine {
	normalized, err := NormalizeAPILine(string(line))
	if err != nil {
		return APILinePrimary
	}
	return normalized
}

func newIPPoolClient(line APILine) *http.Client {
	line = normalizeIPPoolAPILine(line)
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Client{
		Timeout: APIRequestTimeout(line, 5*time.Second),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return dialer.DialContext(ctx, "tcp4", addr)
			},
		},
	}
}

func fetchRemoteIPOptionsWithClient(ctx context.Context, domain string, line APILine, client *http.Client) ([]IPOption, error) {
	line = normalizeIPPoolAPILine(line)
	apiURL, err := url.Parse(EndpointsForAPILine(line).IPPoolURL)
	if err != nil {
		return nil, NewAPIRequestError(line, err)
	}
	query := apiURL.Query()
	query.Set("domain", domain)
	query.Set("format", "entries")
	apiURL.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL.String(), nil)
	if err != nil {
		return nil, NewAPIRequestError(line, err)
	}
	resp, err := client.Do(request)
	if err != nil {
		return nil, NewAPIRequestError(line, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, NewAPIStatusError(line, resp.StatusCode, resp.Header.Get("Retry-After"))
	}

	options, err := decodeIPOptions(resp.Body)
	if err != nil {
		return nil, NewAPIRequestError(line, err)
	}
	return options, nil
}

func fetchRemoteIPOptionsForLine(ctx context.Context, domain string, line APILine) ([]IPOption, error) {
	client := newIPPoolClient(line)
	defer client.CloseIdleConnections()
	return fetchRemoteIPOptionsWithClient(ctx, domain, line, client)
}

func fetchRemoteIPOptions(domain string) ([]IPOption, error) {
	return fetchRemoteIPOptionsForLine(context.Background(), domain, GlobalIPSelector.GetAPILine())
}

func fetchRemoteIPs(domain string) ([]string, error) {
	options, err := fetchRemoteIPOptions(domain)
	if err != nil {
		return nil, err
	}
	return ipOptionsToIPs(options), nil
}

func GetSteamCDNIPOptions() []IPOption {
	options, _ := GetSteamCDNIPOptionsContext(context.Background())
	return options
}

// GetSteamCDNIPOptionsContext returns both candidates and an API error when the
// built-in fallback was needed. Reading alone does not retry a failed cache.
func GetSteamCDNIPOptionsContext(ctx context.Context) ([]IPOption, error) {
	return GlobalIPSelector.getCurrentIPOptions(ctx)
}

type ipOptionsLoad struct {
	done    chan struct{}
	options []IPOption
	err     error
}

type ipSelection struct {
	ctx      context.Context
	cancel   context.CancelFunc
	operator string
}

type IPSelector struct {
	cachedBestIP        string
	cachedBestCategory  string
	cachedSpeed         float64 // Cached download speed in MB/s
	latencyMS           int64
	backups             []routeResult
	lastCheck           time.Time
	refreshRestored     bool
	failedUntil         map[string]time.Time
	retryAt             time.Time
	selection           *ipSelection
	disabled            bool
	fixedIP             string
	operator            string
	ipOptions           []IPOption
	ipOptionsLoaded     bool
	apiLine             APILine
	ipOptionsGeneration uint64
	ipOptionsLoad       *ipOptionsLoad
	ipOptionsError      error
	ipCategories        map[string]string
	routeWriteMu        sync.Mutex
	mu                  sync.RWMutex
}

var GlobalIPSelector = &IPSelector{}

// SetAPILine keeps existing best/fixed choices and prevents an in-progress
// selection from saving a result from the previous line.
func (s *IPSelector) SetAPILine(line APILine) {
	line = normalizeIPPoolAPILine(line)
	s.mu.Lock()
	defer s.mu.Unlock()
	if normalizeIPPoolAPILine(s.apiLine) == line {
		return
	}
	s.apiLine = line
	s.invalidateSelectionLocked()
	s.invalidateIPOptionsLocked()
}

func (s *IPSelector) invalidateIPOptionsLocked() {
	s.ipOptionsGeneration++
	s.ipOptions = nil
	s.ipOptionsLoaded = false
	s.ipCategories = nil
	s.ipOptionsLoad = nil
	s.ipOptionsError = nil
}

func (s *IPSelector) GetAPILine() APILine {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return normalizeIPPoolAPILine(s.apiLine)
}

// GetIPOptionsError reports an API failure when built-in candidates were used.
func (s *IPSelector) GetIPOptionsError() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ipOptionsError
}

// InvalidateFailedIPOptions permits a later explicit user request to retry the
// same line. Successful caches and an already running load are left alone.
func (s *IPSelector) InvalidateFailedIPOptions() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ipOptionsLoaded || s.ipOptionsError == nil || s.ipOptionsLoad != nil {
		return
	}
	s.invalidateIPOptionsLocked()
}

func (s *IPSelector) SetFixedIP(ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.applySettingsLocked(!s.disabled, ip, s.operator)
}

// ApplySettings atomically applies the saved modes and invalidates stale work.
func (s *IPSelector) ApplySettings(enabled bool, fixedIP, operator string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.applySettingsLocked(enabled, fixedIP, operator)
}

func (s *IPSelector) applySettingsLocked(enabled bool, fixedIP, operator string) {
	disabled := !enabled
	if disabled == s.disabled && fixedIP == s.fixedIP && operator == s.operator {
		return
	}
	if operator != s.operator || (fixedIP == "" && fixedIP != s.fixedIP) {
		s.clearRouteLocked()
		s.retryAt = time.Time{}
	}
	s.disabled, s.fixedIP, s.operator = disabled, fixedIP, operator
	s.invalidateSelectionLocked()
}

func (s *IPSelector) invalidateSelectionLocked() {
	if s.selection != nil {
		s.selection.cancel()
		s.selection = nil
	}
}

func (s *IPSelector) GetFixedIP() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.fixedIP
}

func (s *IPSelector) IsSelecting() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return !s.disabled && s.fixedIP == "" && s.selection != nil
}

func (s *IPSelector) GetCachedSpeed() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireSelectionLocked()
	return s.cachedSpeed
}

func IsSteamDownloadURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Port() == "" && strings.EqualFold(u.Hostname(), steamCDNDomain)
}

func (s *IPSelector) MarkFailed(ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ip == "" || ip == s.fixedIP {
		return
	}
	if s.failedUntil == nil {
		s.failedUntil = make(map[string]time.Time)
	}
	s.failedUntil[ip] = time.Now().Add(10 * time.Minute)
	if ip == s.cachedBestIP {
		s.cachedBestIP = ""
		s.cachedSpeed = 0
		s.latencyMS = 0
		s.cachedBestCategory = ""
		for len(s.backups) > 0 {
			next := s.backups[0]
			s.backups = s.backups[1:]
			if !time.Now().Before(s.failedUntil[next.ip]) {
				s.useRouteLocked(next)
				break
			}
		}
		if s.cachedBestIP == "" {
			s.retryAt = time.Now().Add(time.Minute)
		}
	}
}

// Request paths never start a test or wait for the background selector.
func (s *IPSelector) GetBestIP(_ string) string {
	return s.GetCachedBestIP()
}

func (s *IPSelector) clearRouteLocked() {
	s.cachedBestIP, s.cachedBestCategory = "", ""
	s.cachedSpeed, s.latencyMS = 0, 0
	s.lastCheck = time.Time{}
	s.refreshRestored = false
	s.backups = nil
}

func (s *IPSelector) expireSelectionLocked() {
	if !s.lastCheck.IsZero() && time.Since(s.lastCheck) >= routeLifetime {
		s.clearRouteLocked()
	}
}

func (s *IPSelector) GetCachedBestIP() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireSelectionLocked()
	if s.disabled {
		return ""
	}
	if s.fixedIP != "" {
		return s.fixedIP
	}
	return s.cachedBestIP
}

func (s *IPSelector) SetIPOptions(options []IPOption) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setIPOptionsLocked(normalizeIPOptions(options))
}

func (s *IPSelector) setIPOptionsForTest(options []IPOption) {
	s.SetIPOptions(options)
}

func (s *IPSelector) GetCachedBestIPOption() IPOption {
	return s.RouteStatus().Option
}

type IPRouteStatus struct {
	Speed     float64  `json:"speed"`
	LatencyMS int64    `json:"latency_ms"`
	CheckedAt int64    `json:"checked_at"`
	Selecting bool     `json:"selecting"`
	State     string   `json:"state"`
	Option    IPOption `json:"option"`
}

// RouteStatus only reads the local selection; opening settings never starts a probe.
func (s *IPSelector) RouteStatus() IPRouteStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.routeStatusLocked()
}

func (s *IPSelector) routeStatusLocked() IPRouteStatus {
	s.expireSelectionLocked()
	switch {
	case s.disabled:
		return IPRouteStatus{State: "idle"}
	case s.fixedIP != "":
		return IPRouteStatus{State: "ready", Option: s.cachedOptionLocked()}
	case s.cachedBestIP != "":
		return IPRouteStatus{State: "ready", Option: s.cachedOptionLocked(), Speed: s.cachedSpeed, LatencyMS: s.latencyMS, CheckedAt: s.lastCheck.UnixMilli(), Selecting: s.selection != nil}
	case s.selection != nil:
		return IPRouteStatus{State: "selecting", Selecting: true}
	case time.Now().Before(s.retryAt):
		return IPRouteStatus{State: "fallback"}
	default:
		return IPRouteStatus{State: "idle"}
	}
}

func (s *IPSelector) cachedOptionLocked() IPOption {
	if s.fixedIP != "" {
		return IPOption{IP: s.fixedIP, Category: s.categoryForIPLocked(s.fixedIP)}
	}
	if s.cachedBestIP == "" {
		return IPOption{}
	}
	category := s.cachedBestCategory
	if category == "" {
		category = s.categoryForIPLocked(s.cachedBestIP)
	}
	return IPOption{IP: s.cachedBestIP, Category: category}
}

func (s *IPSelector) getIPOptions(fetcher func() ([]IPOption, error)) []IPOption {
	options, _ := s.getIPOptionsContext(context.Background(), func(context.Context, APILine) ([]IPOption, error) {
		return fetcher()
	})
	return options
}

func (s *IPSelector) getCurrentIPOptions(ctx context.Context) ([]IPOption, error) {
	return s.getIPOptionsContext(ctx, func(ctx context.Context, line APILine) ([]IPOption, error) {
		return fetchRemoteIPOptionsForLine(ctx, steamCDNDomain, line)
	})
}

// A load belongs to the line and generation observed on entry. Switching lines
// allows a new load immediately; old callers finish without refilling its cache.
func (s *IPSelector) getIPOptionsContext(ctx context.Context, fetcher func(context.Context, APILine) ([]IPOption, error)) ([]IPOption, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.ipOptionsLoaded {
		options := cloneIPOptions(s.ipOptions)
		err := s.ipOptionsError
		s.mu.Unlock()
		return options, err
	}
	if load := s.ipOptionsLoad; load != nil {
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-load.done:
			return cloneIPOptions(load.options), load.err
		}
	}
	line, generation := normalizeIPPoolAPILine(s.apiLine), s.ipOptionsGeneration
	load := &ipOptionsLoad{done: make(chan struct{})}
	s.ipOptionsLoad = load
	s.mu.Unlock()

	options, err := fetcher(ctx, line)
	options = normalizeIPOptions(options)
	if err == nil && len(options) == 0 {
		err = NewAPIRequestError(line, fmt.Errorf("IP pool returned no valid entries"))
	}
	if ctx.Err() != nil {
		options, err = nil, ctx.Err()
	} else if err != nil {
		options = defaultIPOptions()
	}

	s.mu.Lock()
	load.options, load.err = cloneIPOptions(options), err
	if generation == s.ipOptionsGeneration && s.ipOptionsLoad == load {
		if ctx.Err() == nil {
			s.setIPOptionsLocked(options)
			s.ipOptionsError = err
		}
		s.ipOptionsLoad = nil
	}
	close(load.done)
	s.mu.Unlock()
	return cloneIPOptions(options), err
}

func (s *IPSelector) setIPOptionsLocked(options []IPOption) {
	s.ipOptions = cloneIPOptions(options)
	s.ipOptionsLoaded = len(options) > 0
	s.ipCategories = make(map[string]string, len(options))
	for _, option := range options {
		if _, exists := s.ipCategories[option.IP]; !exists {
			s.ipCategories[option.IP] = option.Category
		}
	}
	if s.cachedBestIP != "" && s.cachedBestCategory == "" {
		s.cachedBestCategory = s.categoryForIPLocked(s.cachedBestIP)
	}
}

func (s *IPSelector) categoryForIPLocked(ip string) string {
	if category, ok := s.ipCategories[ip]; ok && category != "" {
		return category
	}
	for _, option := range defaultIPOptions() {
		if option.IP == ip {
			return option.Category
		}
	}
	return customIPCategory
}

func cloneIPOptions(options []IPOption) []IPOption {
	if options == nil {
		return []IPOption{}
	}
	next := make([]IPOption, len(options))
	copy(next, options)
	return next
}

// RetestBestIP refreshes the current line's candidates and tests them even if
// an automatic result is already cached.
func (s *IPSelector) RetestBestIP(ctx context.Context, onStart func()) (IPOption, error) {
	return s.RefreshRouteContext(ctx, true, onStart)
}

// RefreshRouteContext is shared by startup, retries and explicit retests.
// Only the caller that reserved the probe may announce it to the UI.
func (s *IPSelector) RefreshRouteContext(ctx context.Context, force bool, onStart func()) (IPOption, error) {
	s.mu.Lock()
	if s.disabled || s.fixedIP != "" {
		s.mu.Unlock()
		return IPOption{}, errors.New("请开启自动优选 IP 后重试")
	}
	if s.selection != nil {
		s.mu.Unlock()
		return IPOption{}, errors.New("正在优选最佳线路，请稍候")
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return IPOption{}, err
	}
	// The legacy startup setter can run after the monitor already finished.
	// Only a disk hit needs one background check while still fresh.
	s.expireSelectionLocked()
	if !force && !s.refreshRestored && (s.cachedBestIP != "" || time.Now().Before(s.retryAt)) {
		option := s.cachedOptionLocked()
		s.mu.Unlock()
		return option, nil
	}
	if force || s.ipOptionsError != nil {
		s.invalidateIPOptionsLocked()
	}
	selection := s.beginSelectionLocked(ctx)
	s.mu.Unlock()

	if onStart != nil {
		onStart()
	}
	return s.executeSelection(selection)
}

func (s *IPSelector) beginSelectionLocked(ctx context.Context) *ipSelection {
	ctx, cancel := context.WithCancel(ctx)
	selection := &ipSelection{
		ctx: ctx, cancel: cancel, operator: s.operator,
	}
	s.selection = selection
	return selection
}

// CalculateThreadCount determines the number of parallel download workers.
// With dynamic 5MB blocks, worker count is capped by the number of blocks
// (no point spawning more workers than there are tasks).
func CalculateThreadCount(fileSize int64, maxThreads int) int {
	if maxThreads <= 0 {
		maxThreads = 8
	}

	const blockSize = 5 * 1024 * 1024
	if fileSize < blockSize {
		return 1
	}

	numBlocks := int((fileSize + blockSize - 1) / blockSize)
	return min(maxThreads, numBlocks)
}
