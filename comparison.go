package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

type comparisonRow struct {
	NodeLatency float64 `json:",omitempty"`
	Index       int
	Bytes       int64
	Speed       float64
	Elapsed     float64
	Error       string
}

// Dial only the selected IP. Keep the URL's host for HTTP and TLS verification.
func downloadOne(parent context.Context, ip string, u *url.URL, limit time.Duration) (row comparisonRow) {
	target := net.JoinHostPort(ip, portOf(u))
	transport := &http.Transport{
		DisableCompression: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, "tcp4", target)
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return downloadFile(parent, client, u.String(), limit, nil)
}

func downloadFile(parent context.Context, client *http.Client, address string, limit time.Duration, sample func(float64)) (row comparisonRow) {
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	start := time.Now()
	defer func() { row.Elapsed = time.Since(start).Seconds() }()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		row.Error = "地址无效"
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 Auto-CFDNS")
	res, err := client.Do(req)
	if err != nil {
		row.Error = "连接或 TLS 验证失败"
		if ctx.Err() != nil {
			row.Error = "连接超时"
		}
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
		row.Error = fmt.Sprintf("HTTP %d", res.StatusCode)
		return
	}
	if sample == nil {
		row.Bytes, err = io.Copy(io.Discard, res.Body)
	} else {
		row.Bytes, err = sampleDownload(res.Body, sample)
	}
	switch {
	case parent.Err() != nil:
		row.Error = "已取消"
	case row.Bytes == 0:
		row.Error = "没有收到数据"
	case err != nil && ctx.Err() != context.DeadlineExceeded:
		row.Error = "下载中断"
	default:
		row.Speed = float64(row.Bytes) / time.Since(start).Seconds() / 1048576
	}
	return
}

func (a *App) compareDownloads(w writer, r request) {
	var data struct {
		Node    bool
		IP      string
		Seconds int
		URLs    []string
	}
	if !decode(w, r, &data) {
		return
	}
	addr, err := netip.ParseAddr(data.IP)
	if err != nil || !public(addr) {
		fail(w, 400, "请输入单个公网 IPv4 地址")
		return
	}
	if data.Seconds < 1 || data.Seconds > 3600 || len(data.URLs) == 0 {
		fail(w, 400, "请设置测速地址和每个地址的时长（1–3600 秒）")
		return
	}
	urls := make([]*url.URL, len(data.URLs))
	for i, s := range data.URLs {
		u, e := checkURL(s)
		if e != nil {
			fail(w, 400, fmt.Sprintf("测速地址 %d 无效", i+1))
			return
		}
		urls[i] = u
	}
	a.mu.Lock()
	if a.stopping || a.running || a.comparing {
		a.mu.Unlock()
		fail(w, 409, "已有任务运行或服务正在重启")
		return
	}
	a.comparing = true
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.comparing = false; a.mu.Unlock() }()
	var client *http.Client
	var delay float64
	if data.Node {
		if !a.coreMu.TryRLock() {
			fail(w, 409, "mihomo 正在更新")
			return
		}
		defer a.coreMu.RUnlock()
		cfg, _, err := readConfig(a.file)
		if err != nil || cfg.Mode != "node" {
			fail(w, 400, "请先保存节点优选配置")
			return
		}
		proxy, err := parseProxy(cfg.Node.Proxy)
		if err != nil {
			fail(w, 400, err)
			return
		}
		var stop func()
		client, stop, err = a.startNode(r.Context(), proxy, data.IP)
		if err != nil {
			fail(w, 400, err)
			return
		}
		defer stop()
		delay = nodeDelay(r.Context(), client)
		if delay == 0 {
			fail(w, 400, "该 IP 未通过节点 204 检测，请检查节点和内核，或尝试其他 IP")
			return
		}
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("X-Accel-Buffering", "no")
	stream := json.NewEncoder(w)
	flush := http.NewResponseController(w).Flush
	if flush() != nil {
		return
	}
	for i, u := range urls {
		if r.Context().Err() != nil {
			return
		}
		var result comparisonRow
		limit := time.Duration(data.Seconds) * time.Second
		if data.Node {
			result = downloadFile(r.Context(), client, u.String(), limit, nil)
			result.NodeLatency = delay
		} else {
			result = downloadOne(r.Context(), data.IP, u, limit)
		}
		result.Index = i
		if r.Context().Err() != nil || stream.Encode(result) != nil || flush() != nil {
			return
		}
	}
}
