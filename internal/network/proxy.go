package network

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ImageProxyServer 提供本地图片代理服务
type ImageProxyServer struct {
	server     *http.Server
	port       int
	selector   *IPSelector
	thumbnails *workshopThumbnailProxy
}

func NewImageProxyServer(selector *IPSelector) *ImageProxyServer {
	thumbs := newWorkshopThumbnailProxy(selector)
	thumbs.diskDir = thumbnailDirectory()
	return &ImageProxyServer{
		selector:   selector,
		thumbnails: thumbs,
	}
}

// Start 启动代理服务器
func (s *ImageProxyServer) Start() error {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}

	s.port = listener.Addr().(*net.TCPAddr).Port
	fmt.Printf("[Proxy] Started image proxy on port %d\n", s.port)

	mux := http.NewServeMux()
	mux.HandleFunc("/proxy", s.handleProxy)
	mux.HandleFunc("/thumbnail", s.thumbnails.serve)

	s.server = &http.Server{
		Handler: mux,
	}

	go func() {
		if err := s.server.Serve(listener); err != nil && err != http.ErrServerClosed {
			fmt.Printf("[Proxy] Server error: %v\n", err)
		}
	}()

	return nil
}

// GetProxyUrl 将原始URL转换为代理URL
func (s *ImageProxyServer) GetProxyUrl(originalUrl string) string {
	if s.port == 0 {
		return originalUrl
	}
	return fmt.Sprintf("http://127.0.0.1:%d/proxy?url=%s", s.port, url.QueryEscape(originalUrl))
}

// WorkshopThumbnailURL provides a bounded Steam thumbnail for a list cover.
func (s *ImageProxyServer) WorkshopThumbnailURL(source string, preferIP bool) string {
	return s.thumbnails.url(s.port, source, preferIP)
}

func (s *ImageProxyServer) handleProxy(w http.ResponseWriter, r *http.Request) {
	targetUrlStr := r.URL.Query().Get("url")
	if targetUrlStr == "" {
		http.Error(w, "Missing url parameter", http.StatusBadRequest)
		return
	}

	targetUrl, err := url.Parse(targetUrlStr)
	if err != nil {
		http.Error(w, "Invalid url", http.StatusBadRequest)
		return
	}

	client := &http.Client{Timeout: 30 * time.Second}
	var ip string
	if isWorkshopThumbnailHost(targetUrl.Hostname()) {
		ip = s.thumbnails.imageIP()
		if ip != "" {
			client.Transport = s.thumbnails.transportForPreferredIP(ip)
		}
	}
	req, err := http.NewRequestWithContext(r.Context(), "GET", targetUrlStr, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// 复制请求头
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://steamcommunity.com/")

	// Log the request
	startTime := time.Now()
	fmt.Printf("[Proxy] %s %s -> ", req.Method, targetUrlStr)

	resp, err := client.Do(req)
	if ip != "" && req.Context().Err() == nil && s.selector.GetFixedIP() == "" && (err != nil || resp.StatusCode == 403 || resp.StatusCode >= 500) {
		if resp != nil {
			resp.Body.Close()
		}
		s.thumbnails.imageFailed(ip)
		client.Transport = nil
		resp, err = client.Do(req.Clone(req.Context()))
	}
	if err != nil {
		fmt.Printf("ERROR: %v\n", err)
		http.Error(w, fmt.Sprintf("Proxy error: %v", err), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	fmt.Printf("%d (%v)\n", resp.StatusCode, time.Since(startTime))

	// 复制响应头
	for k, v := range resp.Header {
		// 跳过一些可能引起问题的头
		if strings.EqualFold(k, "Content-Encoding") {
			continue
		}
		for _, val := range v {
			w.Header().Add(k, val)
		}
	}
	w.WriteHeader(resp.StatusCode)

	io.Copy(w, resp.Body)
}
