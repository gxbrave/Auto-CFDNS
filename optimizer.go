package main

import (
	"bufio"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/binary"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	randv2 "math/rand/v2"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

//go:embed ip.txt
var builtinIPs string

var blocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
}

func public(a netip.Addr) bool {
	if !a.Is4() || !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

func candidates(built string, custom []string) (map[string]bool, error) {
	out := map[string]bool{}
	used := map[netip.Prefix]bool{}
	for _, src := range [][]string{strings.Split(built, "\n"), custom} {
		for i, raw := range src {
			s := strings.TrimSpace(raw)
			if s == "" {
				continue
			}
			p, e := prefix(s)
			if e != nil || !p.Addr().Is4() {
				return nil, fmt.Errorf("IP 列表第 %d 行 IPv4 或 CIDR 无效", i+1)
			}
			p = p.Masked()
			if used[p] {
				continue
			}
			used[p] = true
			if p.Bits() < 12 || !public(p.Addr()) {
				return nil, fmt.Errorf("IP 列表第 %d 行仅允许公网 IPv4，网段不得大于 /12", i+1)
			}
			base := p.Addr().As4()
			start := binary.BigEndian.Uint32(base[:])
			count := 1 << (32 - p.Bits())
			for j := 0; j < count; j += 256 {
				binary.BigEndian.PutUint32(base[:], start+uint32(j+randv2.IntN(min(256, count))))
				ip := netip.AddrFrom4(base)
				if !public(ip) {
					return nil, fmt.Errorf("第 %d 行包含非公网地址", i+1)
				}
				out[ip.String()] = true
				if len(out) > 100000 {
					return nil, errors.New("每轮候选数超过 100000，请缩小输入范围")
				}
			}
		}
	}
	return out, nil
}
func portOf(u *url.URL) string {
	if u.Port() != "" {
		return u.Port()
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}
func tcping(ctx context.Context, s string) (float64, error) {
	u, e := checkURL(s)
	if e != nil {
		return 0, e
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip4", u.Hostname())
	if e != nil {
		return 0, errors.New("测速地址解析失败")
	}
	for _, ip := range ips {
		if !public(ip) {
			continue
		}
		start := time.Now()
		c, e := (&net.Dialer{Timeout: 1500 * time.Millisecond}).DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), portOf(u)))
		if e == nil {
			c.Close()
			return float64(time.Since(start)) / 1e6, nil
		}
	}
	return 0, errors.New("无可用的公网 TCP 连接")
}

type Ping struct {
	Sent, Received int
	Loss, Latency  float64
}

func (p Ping) healthy(o Options) bool {
	return p.passes(o, false)
}
func (p Ping) passes(o Options, node bool) bool {
	expected := 20
	if node {
		expected = nodeChecks
	}
	return p.Sent == expected && p.Received > 0 && p.Loss <= o.Loss && p.Latency <= o.Threshold
}
func measure(ctx context.Context, ip string) (Ping, error) {
	var p Ping
	addr, e := netip.ParseAddr(ip)
	if e != nil || !public(addr) {
		return p, errors.New("当前解析不是可检测的公网 IPv4")
	}
	conn, e := icmp.ListenPacket("udp4", "0.0.0.0")
	if e != nil {
		return p, errors.New("无法打开 ICMP 套接字，请检查 ping_group_range")
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	nonce := make([]byte, 16)
	rand.Read(nonce)
	dst := &net.UDPAddr{IP: net.ParseIP(ip)}
	buf := make([]byte, 1500)
	var sum time.Duration
	for n := 1; n <= 20; n++ {
		if ctx.Err() != nil {
			return p, ctx.Err()
		}
		m := icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{Seq: n, Data: nonce}}
		b, _ := m.Marshal(nil)
		start := time.Now()
		conn.SetDeadline(start.Add(time.Second))
		if _, e = conn.WriteTo(b, dst); e != nil {
			return p, errors.New("ICMP 发送失败")
		}
		p.Sent++
		for {
			size, from, e := conn.ReadFrom(buf)
			if e != nil {
				if errors.Is(e, os.ErrDeadlineExceeded) {
					break
				}
				return p, errors.New("ICMP 接收失败")
			}
			msg, e := icmp.ParseMessage(1, buf[:size])
			if e != nil || msg.Type != ipv4.ICMPTypeEchoReply {
				continue
			}
			echo, ok := msg.Body.(*icmp.Echo)
			if ok && echo.Seq == n && string(echo.Data) == string(nonce) && from.(*net.UDPAddr).IP.Equal(dst.IP) {
				sum += time.Since(start)
				p.Received++
				break
			}
		}
		if n < 20 {
			select {
			case <-ctx.Done():
				return p, ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
	p.Loss = float64(20-p.Received) * 5
	if p.Received > 0 {
		p.Latency = float64(sum) / 1e6 / float64(p.Received)
	}
	return p, nil
}

type Result struct {
	NodeLatency          float64                  `json:",omitempty"`
	NodeSamples          [candidateChecks]float64 `json:",omitzero"`
	Source               string                   `json:",omitempty"`
	ProbeOnly            bool                     `json:",omitempty"`
	Completed            int64
	IP                   string
	Sent, Received       int
	Loss, Latency, Speed float64
	Colo                 string
}

func parseCSV(r io.Reader, ips map[string]bool, o Options) ([]Result, error) {
	return parseEngineCSV(r, ips, o, false)
}
func parseEngineCSV(r io.Reader, ips map[string]bool, o Options, latencyOnly bool) ([]Result, error) {
	reader := csv.NewReader(r)
	reader.FieldsPerRecord = 7
	if _, e := reader.Read(); e != nil {
		return nil, e
	}
	seen := map[string]bool{}
	var rows []Result
	for {
		row, e := reader.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
		v := Result{IP: row[0], Colo: row[6]}
		v.Sent, _ = strconv.Atoi(row[1])
		v.Received, _ = strconv.Atoi(row[2])
		if !ips[v.IP] || seen[v.IP] || v.Sent != 4 || v.Received < 1 || v.Received > v.Sent {
			return nil, errors.New("无效的测速候选或收发包数")
		}
		seen[v.IP] = true
		for i, num := range []*float64{&v.Loss, &v.Latency, &v.Speed} {
			*num, e = strconv.ParseFloat(row[i+3], 64)
			if e != nil || math.IsNaN(*num) || math.IsInf(*num, 0) || *num < 0 {
				return nil, errors.New("测速数值异常")
			}
		}
		v.Loss = 100 * float64(v.Sent-v.Received) / float64(v.Sent)
		if (latencyOnly || v.Speed > 0 && v.Speed >= o.Speed) && v.Loss <= o.Loss && v.Latency >= float64(o.Min) && v.Latency <= float64(o.Max) {
			if len(rows) > 0 && rows[len(rows)-1].Speed < v.Speed {
				return nil, errors.New("测速排序异常")
			}
			rows = append(rows, v)
		}
	}
	return rows, nil
}

type Progress struct {
	Phase                                       string
	Total, Done, Timeout, Qualified, Downloaded int
	Attempt, Host, Best, Outcome                string
	Target, Passed                              int
	Minimum, Maximum                            float64
	Node                                        bool
	ProbeDone, ProbePassed                      int
	ProbeRows                                   []Result `json:"-"`
	Current, Leader                             Result
	Samples                                     []float64
	// Append only. Published snapshots share immutable prefixes. Never stream
	// the entire result list on every heartbeat.
	Rows []Result `json:"-"`
}

func (p *Progress) clearSample() {
	p.Current = Result{}
	p.Samples = nil
}

func (p *Progress) readEvent(line string, ips map[string]bool) bool {
	switch {
	case strings.HasPrefix(line, "ACF_PROGRESS "):
		fmt.Sscanf(line, "ACF_PROGRESS %d %d", &p.Done, &p.Timeout)
	case strings.HasPrefix(line, "ACF_DOWNLOAD "):
		fmt.Sscanf(line, "ACF_DOWNLOAD %d", &p.Qualified)
		if p.Node {
			p.Phase = "节点 204 检测"
		} else {
			p.Target = min(p.Target, p.Qualified)
			p.Phase = "下载测速"
		}
		p.Done = p.Total
	case strings.HasPrefix(line, "ACF_START "):
		var v Result
		if n, _ := fmt.Sscanf(line, "ACF_START %s %d %d %f", &v.IP, &v.Sent, &v.Received, &v.Latency); n != 4 || !ips[v.IP] || v.Sent != 4 || v.Received < 1 || v.Received > v.Sent || !validMetric(v.Latency) {
			return false
		}
		v.Loss = 100 * float64(v.Sent-v.Received) / float64(v.Sent)
		p.Current = v
		p.Samples = nil
	case strings.HasPrefix(line, "ACF_RATE "):
		var rate float64
		if n, _ := fmt.Sscanf(line, "ACF_RATE %f", &rate); n != 1 || !validMetric(rate) || p.Current.IP == "" {
			return false
		}
		p.sampleRate(rate)
	case strings.HasPrefix(line, "ACF_SPEED "):
		var index, positive int
		var speed float64
		n, _ := fmt.Sscanf(line, "ACF_SPEED %d %d %f", &index, &positive, &speed)
		if n != 3 || index != p.Downloaded+1 || index > p.Qualified || !validMetric(speed) || p.Current.IP == "" {
			return false
		}
		p.finishRow(speed)
	default:
		return false
	}
	return true
}

func (p *Progress) sampleRate(rate float64) {
	p.Current.Speed = rate
	p.Samples = append(p.Samples, rate)
	if len(p.Samples) > 40 {
		p.Samples = p.Samples[1:]
	}
}
func (p *Progress) finishRow(speed float64) bool {
	row := p.Current
	row.Speed = speed
	row.Completed = time.Now().UnixMilli()
	p.Rows = append(p.Rows, row)
	p.Downloaded++
	passed := speed > 0 && speed >= p.Minimum && (p.Maximum == 0 || speed <= p.Maximum)
	if passed {
		p.Passed++
		if speed > p.Leader.Speed {
			p.Leader = row
		}
	}
	p.clearSample()
	return passed
}
func validMetric(v float64) bool {
	return v >= 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func runEngine(ctx context.Context, engine, dir string, o Options, s string, ips map[string]bool, progress func(Progress)) ([]Result, error) {
	return enginePhase(ctx, engine, dir, o, s, ips, progress, 0)
}
func enginePhase(ctx context.Context, engine, dir string, o Options, s string, ips map[string]bool, progress func(Progress), nodePort int) ([]Result, error) {
	u, err := checkURL(s)
	if err != nil {
		return nil, err
	}
	port := portOf(u)
	if nodePort != 0 {
		port = strconv.Itoa(nodePort)
		s = u.Scheme + "://" + u.Host // The engine needs only the TCP port in node mode.
	}
	csvFile := filepath.Join(dir, randomID()+".csv")
	cmd := exec.CommandContext(ctx, engine, "-f", filepath.Join(dir, "ip.txt"), "-o", csvFile, "-url", s, "-tp", port, "-tl", fmt.Sprint(o.Max), "-tll", fmt.Sprint(o.Min), "-tlr", fmt.Sprint(o.Loss/100), "-sl", fmt.Sprint(o.Speed), "-dt", fmt.Sprint(o.Seconds), "-dn", fmt.Sprint(o.Count), "-p", "0")
	if nodePort != 0 {
		cmd.Args = append(cmd.Args, "-dd")
	}
	cmd.Dir = dir
	cmd.Env = []string{"ACF_LATENCY=" + filepath.Join(dir, port+".json")}
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		return nil, errors.New("CFST 无法启动，请检查安装")
	}
	p := Progress{Node: nodePort != 0, Phase: "延迟检测", Total: len(ips), Attempt: randomID(), Host: u.Host, Target: o.Count, Minimum: o.Speed}
	progress(p)
	validDownload := false
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		line := scanner.Text()
		if !p.readEvent(line, ips) {
			continue
		}
		if p.Downloaded > 0 && p.Rows[p.Downloaded-1].Speed > 0 {
			validDownload = true
		}
		progress(p)
	}
	if e = cmd.Wait(); e != nil || scanner.Err() != nil || p.Done != len(ips) {
		return nil, errors.New("测速引擎异常或任务超时")
	}
	f, e := os.Open(csvFile)
	if errors.Is(e, os.ErrNotExist) {
		if !validDownload && p.Downloaded > 0 {
			return nil, nil
		}
		return nil, errors.New("未找到符合阈值的 IP")
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	return parseEngineCSV(io.LimitReader(f, 32<<20), ips, o, nodePort != 0)
}
func (a *App) optimize(ctx context.Context, r *Run) error {
	o := a.cfg.options()
	ips, e := candidates(builtinIPs, o.Custom)
	if e != nil {
		return e
	}
	dir, e := os.MkdirTemp(a.dir, ".acf-task-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	var lines strings.Builder
	for ip := range ips {
		lines.WriteString(ip + "\n")
	}
	if e = os.WriteFile(filepath.Join(dir, "ip.txt"), []byte(lines.String()), 0600); e != nil {
		return e
	}
	for index, endpoint := range o.Endpoints {
		s := endpoint.URL
		ms, err := tcping(ctx, s)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			a.log("warn", r.ID, "跳过不可达的测速地址")
			continue
		}
		u, _ := url.Parse(s)
		a.log("debug", r.ID, fmt.Sprintf("TCP %s %.2f ms，候选 %d", u.Host, ms, len(ips)))
		u.RawQuery = ""
		r.Endpoint = u.String()
		a.log("info", r.ID, "使用测速地址 "+u.Host)
		var progress Progress
		publish := func(p Progress) { progress = p; a.progress(p) }
		if a.cfg.Mode == "node" {
			r.Results, e = a.nodeRound(ctx, dir, o.Endpoints[index:], ips, publish)
			if len(r.Results) > 0 {
				r.Endpoint = r.Results[0].Source
			}
		} else {
			r.Results, e = runEngine(ctx, a.engine, dir, o, s, ips, publish)
		}
		if err := a.archiveDownloads(r, progress); err != nil {
			return err
		}
		if e != nil {
			return e
		}
		if a.cfg.Mode == "node" {
			if len(r.Results) == 0 {
				return errors.New("所有候选均已测完，没有符合下载速度要求的 IP，保留原解析")
			}
			if len(r.Results) < o.Count {
				a.log("warn", r.ID, fmt.Sprintf("候选已测完，达标 %d / %d，使用其中最快的 IP", len(r.Results), o.Count))
			}
		}
		if len(r.Results) > 0 {
			r.Best = r.Results[0].IP
			return a.saveRun(r)
		}
		a.log("warn", r.ID, "无有效下载，尝试备用地址")
	}
	return errors.New("没有可用的测速地址或有效下载结果")
}
