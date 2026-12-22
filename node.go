package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"go.yaml.in/yaml/v3"
)

const nodeChecks = 5
const probe204 = "https://www.google.com/generate_204"

// Each candidate gets its own process and transport. This avoids reusing
// connections, multiplexer sessions or DNS state from the previous candidate.
func (a *App) startNode(ctx context.Context, proxy obj, ip string) (*http.Client, func(), error) {
	dir, e := os.MkdirTemp(a.dir, ".acf-task-")
	if e != nil {
		return nil, nil, e
	}
	cleanup := func() { os.RemoveAll(dir) }
	ready := false
	defer func() {
		if !ready {
			cleanup()
		}
	}()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, nil, errors.New("无法分配本地 mihomo 端口")
	}
	addr := l.Addr().(*net.TCPAddr)
	password := randomID()
	p := maps.Clone(proxy)
	p["server"] = ip
	cfg := obj{
		"port":           addr.Port,
		"bind-address":   "127.0.0.1",
		"allow-lan":      false,
		"ipv6":           false,
		"authentication": []string{"acf:" + password},
		"mode":           "rule",
		"log-level":      "silent",
		"profile":        obj{"store-selected": false},
		"proxies":        []obj{p},
		"rules":          []string{"MATCH,ACF"},
	}
	body, e := yaml.Marshal(cfg)
	if e == nil {
		e = os.WriteFile(filepath.Join(dir, "config.yaml"), body, 0600)
	}
	l.Close()
	if e != nil {
		return nil, nil, errors.New("无法生成临时节点配置")
	}
	child, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(child, a.corePath(), "-d", dir)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir}
	if cmd.Start() != nil {
		cancel()
		return nil, nil, errors.New("mihomo 启动失败，请检查内核和执行权限")
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	cleanup = func() { cancel(); <-done; os.RemoveAll(dir) }
	wait, cancelWait := context.WithTimeout(child, 5*time.Second)
	defer cancelWait()
	for {
		select {
		case <-wait.Done():
			return nil, nil, errors.New("mihomo 启动超时或已取消")
		case <-done:
			return nil, nil, errors.New("mihomo 无法载入节点，请检查协议、凭据与传输参数")
		case <-time.After(15 * time.Millisecond):
			c, err := (&net.Dialer{}).DialContext(wait, "tcp4", addr.String())
			if err != nil {
				continue
			}
			c.Close()
			endpoint := &url.URL{Scheme: "http", Host: addr.String(), User: url.UserPassword("acf", password)}
			transport := &http.Transport{Proxy: http.ProxyURL(endpoint), DisableCompression: true, DisableKeepAlives: true}
			client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			ready = true
			return client, func() { transport.CloseIdleConnections(); cleanup() }, nil
		}
	}
}

func nodeDelay(ctx context.Context, client *http.Client) float64 {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, probe204, nil)
	start := time.Now()
	res, e := client.Do(req)
	if e != nil {
		return 0
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return 0
	}
	return time.Since(start).Seconds() * 1000
}

func (a *App) checkNode(ctx context.Context, ip string) (Ping, error) {
	var p Ping
	if addr, e := netip.ParseAddr(ip); e != nil || !public(addr) {
		return p, errors.New("当前解析不是可检测的公网 IPv4")
	}
	proxy, e := parseProxy(a.cfg.Node.Proxy)
	if e != nil {
		return p, e
	}
	client, closeNode, e := a.startNode(ctx, proxy, ip)
	if e != nil {
		return p, e
	}
	defer closeNode()
	for i := 1; i <= nodeChecks; i++ {
		a.progress(Progress{Node: true, Phase: fmt.Sprintf("IP 连通性检测 %d / %d", i, nodeChecks), Host: ip})
		delay := nodeDelay(ctx, client)
		if ctx.Err() != nil {
			return p, ctx.Err()
		}
		p.Sent++
		if delay > 0 {
			p.Latency += delay
			p.Received++
		}
	}
	if p.Received > 0 {
		p.Latency /= float64(p.Received)
	}
	p.Loss = 100 * float64(p.Sent-p.Received) / float64(p.Sent)
	return p, nil
}

type byteCount struct{ atomic.Int64 }

func (b *byteCount) Write(data []byte) (int, error) { b.Add(int64(len(data))); return len(data), nil }

func sampleDownload(body io.Reader, sample func(float64)) (int64, error) {
	var b byteCount
	done := make(chan error, 1)
	go func() { _, e := io.Copy(&b, body); done <- e }()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	prev, last := time.Now(), int64(0)
	for {
		select {
		case e := <-done:
			return b.Load(), e
		case now := <-tick.C:
			total := b.Load()
			sample(float64(total-last) / now.Sub(prev).Seconds() / 1048576)
			prev, last = now, total
		}
	}
}

func (a *App) nodeRound(ctx context.Context, dir string, address string, ips map[string]bool, publish func(Progress)) ([]Result, error) {
	o := a.cfg.Node
	proxy, e := parseProxy(o.Proxy)
	if e != nil {
		return nil, e
	}
	var p Progress
	rows, e := enginePhase(ctx, a.engine, dir, o.Options, address, ips, func(v Progress) { v.Maximum = o.Maximum; p = v; publish(p) }, proxy["port"].(int))
	if e != nil {
		return nil, e
	}
	if len(rows) == 0 {
		return nil, errors.New("节点端口没有通过 TCP 初筛的 IP")
	}
	p.Target = min(o.Count, len(rows))
	p.Qualified = len(rows)
	var qualified []Result
	reachable := false
	for _, row := range rows[:p.Target] {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		p.Current = row
		p.Phase = "节点 204 检测"
		publish(p)
		client, stop, e := a.startNode(ctx, proxy, row.IP)
		if e != nil {
			return nil, e
		}
		p.Current.NodeLatency = nodeDelay(ctx, client)
		speed := 0.0
		if p.Current.NodeLatency > 0 && ctx.Err() == nil {
			reachable = true
			p.Phase = "节点下载测速"
			publish(p)
			speed = downloadFile(ctx, client, address, time.Duration(o.Seconds)*time.Second, func(v float64) { p.sampleRate(v); publish(p) }).Speed
		}
		stop()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		p.finishRow(speed)
		if p.Passed > len(qualified) {
			qualified = append(qualified, p.Rows[p.Downloaded-1])
		}
		publish(p)
	}
	if !reachable {
		return nil, errors.New("入围 IP 均未通过节点 204 检测，请检查节点或增加测速数量")
	}
	slices.SortStableFunc(qualified, func(a, b Result) int { return cmp.Compare(b.Speed, a.Speed) })
	return qualified, nil
}
