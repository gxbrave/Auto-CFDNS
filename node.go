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
	"sync"
	"sync/atomic"
	"time"

	"go.yaml.in/yaml/v3"
)

const nodeChecks = 5
const candidateChecks = 3
const probeParallelism = 32
const probeBatchSize = 256
const probe204 = "https://www.google.com/generate_204"

func (a *App) startNode(ctx context.Context, proxy obj, ip string) (*http.Client, func(), error) {
	clients, stop, err := a.startNodeBatch(ctx, proxy, []Result{{IP: ip}})
	if err != nil {
		return nil, nil, err
	}
	return clients[0], stop, nil
}

// Each authenticated local user routes to exactly one independent outbound.
// Batching avoids starting thousands of processes for the 204 phase.
func (a *App) startNodeBatch(ctx context.Context, proxy obj, rows []Result) ([]*http.Client, func(), error) {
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
	proxies := make([]obj, len(rows))
	users := make([]string, len(rows))
	rules := make([]string, len(rows), len(rows)+1)
	clients := make([]*http.Client, len(rows))
	for i, row := range rows {
		name := fmt.Sprintf("acf%d", i)
		p := maps.Clone(proxy)
		p["server"], p["name"] = row.IP, name
		proxies[i] = p
		users[i] = name + ":" + password
		rules[i] = "IN-USER," + name + "," + name
		endpoint := &url.URL{Scheme: "http", Host: addr.String(), User: url.UserPassword(name, password)}
		transport := &http.Transport{Proxy: http.ProxyURL(endpoint), DisableCompression: true, DisableKeepAlives: true}
		clients[i] = &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	cfg := obj{
		"port":           addr.Port,
		"bind-address":   "127.0.0.1",
		"allow-lan":      false,
		"ipv6":           false,
		"authentication": users,
		"mode":           "rule",
		"log-level":      "silent",
		"profile":        obj{"store-selected": false},
		"proxies":        proxies,
		"rules":          append(rules, "MATCH,REJECT"),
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
			ready = true
			return clients, func() {
				for _, client := range clients {
					client.CloseIdleConnections()
				}
				cleanup()
			}, nil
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

// Every TCP candidate gets three independent requests. An unsuccessful request
// cannot win the minimum, and an all-failed IP never enters the download queue.
func probeCandidate(ctx context.Context, row Result, measure func() float64) Result {
	for i := range row.NodeSamples {
		if ctx.Err() != nil {
			break
		}
		delay := measure()
		row.NodeSamples[i] = delay
		if delay > 0 && (row.NodeLatency == 0 || delay < row.NodeLatency) {
			row.NodeLatency = delay
		}
	}
	row.Completed = time.Now().UnixMilli()
	return row
}

func probeBatch(ctx context.Context, rows []Result, clients []*http.Client, record func(int, Result)) {
	type measurement struct {
		index int
		row   Result
	}
	jobs := make(chan int, len(rows))
	for i := range rows {
		jobs <- i
	}
	close(jobs)
	results := make(chan measurement)
	var wg sync.WaitGroup
	for range min(probeParallelism, len(rows)) {
		wg.Go(func() {
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				row := probeCandidate(ctx, rows[i], func() float64 { return nodeDelay(ctx, clients[i]) })
				if ctx.Err() != nil {
					return
				}
				results <- measurement{i, row}
			}
		})
	}
	go func() { wg.Wait(); close(results) }()
	for m := range results {
		record(m.index, m.row)
	}
}

func rankCandidates(rows []Result) []Result {
	ranked := slices.DeleteFunc(rows, func(r Result) bool { return r.NodeLatency <= 0 })
	// Keep CFST's TCP order for equal minimum latencies.
	slices.SortStableFunc(ranked, func(a, b Result) int { return cmp.Compare(a.NodeLatency, b.NodeLatency) })
	return ranked
}

func (a *App) rankNodes(ctx context.Context, proxy obj, rows []Result, p *Progress, publish func(Progress)) ([]Result, error) {
	p.Phase = "节点 204 检测"
	p.Qualified = len(rows)
	p.ProbeRows = make([]Result, 0, len(rows))
	publish(*p)
	for batch := range slices.Chunk(rows, probeBatchSize) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		clients, stop, e := a.startNodeBatch(ctx, proxy, batch)
		if e != nil {
			return nil, e
		}
		// Only the collector mutates progress. Published prefixes remain immutable.
		probeBatch(ctx, batch, clients, func(i int, v Result) {
			batch[i] = v
			v.ProbeOnly = true
			p.ProbeRows = append(p.ProbeRows, v)
			p.ProbeDone++
			if v.NodeLatency > 0 {
				p.ProbePassed++
			}
			publish(*p)
		})
		stop()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	ranked := rankCandidates(rows)
	if len(ranked) == 0 {
		return nil, errors.New("所有候选均未通过节点 204 检测，请检查节点连通性")
	}
	return ranked, nil
}

// Keep a single pass through the ranked IPs. A failed file may fall back on
// this same IP. A positive speed outside the limits simply advances to the next IP.
type nodeFiles struct {
	endpoints []Endpoint
	available map[string]bool
}

func (files *nodeFiles) download(ctx context.Context, client *http.Client, limit time.Duration, p *Progress, publish func(Progress)) float64 {
	// All fallback attempts share one IP's time budget. Keep the task
	// context separate so downloadFile can count bytes at the deadline.
	deadline := time.Now().Add(limit)
	checkCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	for i, ep := range files.endpoints {
		if checkCtx.Err() != nil {
			break
		}
		ok, checked := files.available[ep.URL]
		if !checked {
			_, err := tcping(checkCtx, ep.URL)
			if checkCtx.Err() != nil {
				break
			}
			ok = err == nil
			files.available[ep.URL] = ok
		}
		if !ok {
			continue
		}
		u, _ := url.Parse(ep.URL)
		p.Host = u.Host
		u.RawQuery = ""
		p.Current.Source = u.String()
		p.Current.Speed = 0
		p.Samples = nil
		publish(*p)
		speed := downloadFile(ctx, client, ep.URL, time.Until(deadline), func(v float64) { p.sampleRate(v); publish(*p) }).Speed
		if speed > 0 {
			// Prefer the first usable file for the remaining candidates.
			if i > 0 {
				files.endpoints = slices.Concat([]Endpoint{ep}, files.endpoints[:i], files.endpoints[i+1:])
			}
			return speed
		}
		if !time.Now().Before(deadline) {
			// A stalled first file must not block every subsequent IP.
			files.endpoints = slices.Concat(files.endpoints[i+1:], files.endpoints[:i+1])
			break
		}
	}
	return 0
}

func downloadRanked(ctx context.Context, ranked []Result, p *Progress, publish func(Progress), download func() (float64, error)) ([]Result, error) {
	p.Phase = "节点下载测速"
	var qualified []Result
	for _, row := range ranked {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		row.Completed = 0
		p.Current = row
		publish(*p)
		speed, err := download()
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if p.finishRow(speed) {
			qualified = append(qualified, p.Rows[len(p.Rows)-1])
		}
		publish(*p)
		if len(qualified) >= p.Target {
			break
		}
	}
	slices.SortStableFunc(qualified, func(a, b Result) int { return cmp.Compare(b.Speed, a.Speed) })
	return qualified, nil
}

func (a *App) nodeRound(ctx context.Context, dir string, endpoints []Endpoint, ips map[string]bool, publish func(Progress)) ([]Result, error) {
	o := a.cfg.Node
	proxy, e := parseProxy(o.Proxy)
	if e != nil {
		return nil, e
	}
	var p Progress
	address := endpoints[0].URL
	rows, e := enginePhase(ctx, a.engine, dir, o.Options, address, ips, func(v Progress) { v.Maximum = o.Maximum; p = v; publish(p) }, proxy["port"].(int))
	if e != nil {
		return nil, e
	}
	if len(rows) == 0 {
		return nil, errors.New("节点端口没有通过 TCP 初筛的 IP")
	}
	ranked, e := a.rankNodes(ctx, proxy, rows, &p, publish)
	if e != nil {
		return nil, e
	}
	files := nodeFiles{endpoints: endpoints, available: map[string]bool{address: true}}
	return downloadRanked(ctx, ranked, &p, publish, func() (float64, error) {
		client, stop, err := a.startNode(ctx, proxy, p.Current.IP)
		if err != nil {
			return 0, err
		}
		defer stop()
		return files.download(ctx, client, time.Duration(o.Seconds)*time.Second, &p, publish), nil
	})
}
