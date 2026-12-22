package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testNode = "trojan://example-only@origin.example.org:8443?type=ws&path=%2Fpath&host=ws.example.org&sni=tls.example.org"

func TestProxyParsing(t *testing.T) {
	enc := base64.RawURLEncoding.EncodeToString
	for _, raw := range []string{
		testNode,
		"proxies: [{type: vless, server: 1.1.1.1, port: 443, uuid: 12345678-1234-1234-1234-123456789abc, network: xhttp, servername: test.example.org, xhttp-opts: {mode: stream-one, path: /test}}]",
		"vless://12345678-1234-1234-1234-123456789abc@test.example.org:443?security=tls&type=xhttp&mode=stream-one&extra=%7B%22xPaddingBytes%22%3A%22100-200%22%7D",
		"vless://12345678-1234-1234-1234-123456789abc@origin.example.org:443?security=tls&type=grpc&serviceName=rpc",
		"vmess://" + enc([]byte(`{"add":"vm.example.org","port":"443","id":"12345678-1234-1234-1234-123456789abc","net":"ws","tls":"tls"}`)),
		"ss://" + enc([]byte("aes-128-gcm:dummy")) + "@ss.example.org:8388",
		"proxies:\n  - {type: trojan, password: test, server: origin.example.org, port: 443, network: ws}",
	} {
		p, e := parseProxy(raw)
		if e != nil || p["port"].(int) < 1 {
			t.Fatal(e)
		}
		if raw == testNode && (p["sni"] != "tls.example.org" || p["ws-opts"].(obj)["headers"].(obj)["Host"] != "ws.example.org" || p["ws-opts"].(obj)["path"] != "/path") {
			t.Fatal("lost SNI, Host or path")
		}
		if p["network"] == "xhttp" && p["xhttp-opts"].(obj)["mode"] != "stream-one" {
			t.Fatal("xhttp mode missing")
		}
		if strings.HasPrefix(raw, "proxies:") && p["type"] == "trojan" && p["sni"] != "origin.example.org" {
			t.Fatal("missing default SNI")
		}
	}
	for _, raw := range []string{"", testNode + "\n" + testNode, "https://invalid.example.org", "proxies: [{type: direct, server: test.example.org, port: 443}]", "proxies: [{type: http, server: test.example.org, port: 443, dialer-proxy: DIRECT}]", "proxies: [{},{}]", "proxies: [{type: http, server: test.example.org, port: 443}]\nport: 1234", "vmess://bad", "ss://bad"} {
		if _, e := parseProxy(raw); e == nil || strings.Contains(e.Error(), "example-only") {
			t.Error("accepted or leaked invalid node")
		}
	}
}

func TestNodeConfig(t *testing.T) {
	a := testApp(t)
	c := a.cfg
	c.Mode = "node"
	if c.validate() == nil {
		t.Fatal("empty node")
	}
	c.Node.Proxy = testNode
	c.Node.Speed = 2
	c.Node.Maximum = 1
	if c.validate() == nil {
		t.Fatal("invalid bounds")
	}
	c.Node.Maximum = 4
	if c.validate() != nil || c.options().Speed != 2 || c.Opt.Speed != 0 {
		t.Fatal("mode independence")
	}
	b, _ := marshalConfig(c, nil)
	if e := writeFile(a.file, b); e != nil {
		t.Fatal(e)
	}
	w := httptest.NewRecorder()
	a.configAPI(w, httptest.NewRequest("GET", "/api/config", nil))
	var response struct {
		Config  Config
		Rev     string
		HasNode bool
	}
	if json.Unmarshal(w.Body.Bytes(), &response) != nil || !response.HasNode || strings.Contains(w.Body.String(), "example-only") {
		t.Fatal("redaction")
	}
	editor := httptest.NewRecorder()
	a.configAPI(editor, httptest.NewRequest("GET", "/api/config/node", nil))
	var saved struct{ Proxy, Rev string }
	if json.Unmarshal(editor.Body.Bytes(), &saved) != nil || saved.Proxy != testNode || saved.Rev != response.Rev {
		t.Fatal("node editor did not load the saved source")
	}
	body, _ := json.Marshal(response.Config)
	r := httptest.NewRequest("PUT", "/api/config", bytes.NewReader(body))
	r.Header.Set("If-Match", response.Rev)
	w = httptest.NewRecorder()
	a.configAPI(w, r)
	c, _, e := readConfig(a.file)
	if w.Code != 200 || e != nil || c.Node.Proxy != testNode {
		t.Fatal("redacted update lost credentials", e)
	}
	p := Progress{Node: true, Minimum: 2, Maximum: 4}
	for _, v := range []float64{0, 1, 2, 4, 5} {
		p.Current.IP = fmt.Sprint(v)
		p.finishRow(v)
	}
	if p.Passed != 2 || p.Leader.Speed != 4 || len(p.Rows) != 5 || resultLevel(p.Rows[4], "", 2, 4) != 1 {
		t.Fatalf("%+v", p)
	}
	for _, v := range []Ping{{5, 4, 20, 200}, {5, 0, 100, 0}, {5, 5, 0, 201}, {5, 3, 40, 2}} {
		if v.passes(Options{Threshold: 200, Loss: 20}, true) != (v.Received == 4) {
			t.Error(v)
		}
	}
}
func TestCoreReject(t *testing.T) {
	a := testApp(t)
	if e := os.WriteFile(a.corePath(), []byte("previous"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := a.installCore(t.Context(), strings.NewReader("untrusted")); e == nil {
		t.Fatal("untrusted upload")
	}
	b, _ := os.ReadFile(a.corePath())
	if string(b) != "previous" {
		t.Fatal("bad update replaced existing core")
	}
}

func TestNodeProbeResponses(t *testing.T) {
	var n int
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != probe204 {
			t.Fatal("wrong target")
		}
		n++
		return &http.Response{StatusCode: []int{204, 200, 302, 500}[n-1], Body: http.NoBody, Header: http.Header{}}, nil
	})}
	for i := 0; i < 4; i++ {
		if (nodeDelay(t.Context(), client) > 0) != (i == 0) {
			t.Fatal("accepted unexpected response")
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Opt-in test uses the official core, two loopback CF substitutes and a local
// HTTPS origin. No credentials, real DNS writes or external requests.
func TestRealNodeRound(t *testing.T) {
	file := os.Getenv("ACF_TEST_MIHOMO")
	if file == "" {
		t.Skip("set ACF_TEST_MIHOMO to the verified offline .gz")
	}
	a := testApp(t)
	a.engine, _ = filepath.Abs("dist/cfst")
	f, e := os.Open(file)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if _, e = a.installCore(t.Context(), f); e != nil {
		t.Fatal(e)
	}
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"www.google.com", "download.example.org"}}
	der, e := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
	if e != nil {
		t.Fatal(e)
	}
	roots := filepath.Join(a.dir, "ca.pem")
	if e = os.WriteFile(roots, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("SSL_CERT_FILE", roots)
	tlsCfg := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	var probes, files, firstCount, secondCount atomic.Int32
	makeNode := func(blocks int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "CONNECT" {
				t.Errorf("method %s", r.Method)
				return
			}
			raw, _, e := w.(http.Hijacker).Hijack()
			if e != nil {
				return
			}
			defer raw.Close()
			raw.SetDeadline(time.Now().Add(3 * time.Second))
			fmt.Fprint(raw, "HTTP/1.1 200 OK\r\n\r\n")
			conn := tls.Server(raw, tlsCfg)
			defer conn.Close()
			req, e := http.ReadRequest(bufio.NewReader(conn))
			if e != nil {
				t.Log(e)
				return
			}
			if req.Host == "www.google.com" && req.URL.Path == "/generate_204" {
				probes.Add(1)
				if blocks == 12 {
					firstCount.Add(1)
					time.Sleep(50 * time.Millisecond)
				} else {
					secondCount.Add(1)
				}
				fmt.Fprint(conn, "HTTP/1.1 204 No Content\r\n\r\n")
			} else if req.Host == "download.example.org" {
				if probes.Load() != 6 || firstCount.Load() != 3 || secondCount.Load() != 3 {
					t.Error("download started before all IPs completed three probes")
				}
				files.Add(1)
				fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n", blocks*16384)
				for range 12 {
					conn.Write(make([]byte, blocks*16384/12))
					time.Sleep(50 * time.Millisecond)
				}
			} else {
				t.Errorf("unexpected host %s", req.Host)
			}
		}
	}
	first := httptest.NewServer(makeNode(12))
	defer first.Close()
	port := first.Listener.Addr().(*net.TCPAddr).Port
	second := httptest.NewUnstartedServer(makeNode(60))
	second.Listener.Close()
	second.Listener, e = net.Listen("tcp4", fmt.Sprintf("127.0.0.2:%d", port))
	if e != nil {
		t.Fatal(e)
	}
	second.Start()
	defer second.Close()
	a.cfg.Mode = "node"
	a.cfg.Node.Proxy = fmt.Sprintf("proxies: [{name: test, type: http, server: origin.invalid, port: %d}]", port)
	a.cfg.Node.Seconds = 2
	u, _ := url.Parse("https://download.example.org/test")
	ips := map[string]bool{"127.0.0.1": true, "127.0.0.2": true}
	if e = os.WriteFile(filepath.Join(a.dir, "ip.txt"), []byte("127.0.0.1\n127.0.0.2\n"), 0600); e != nil {
		t.Fatal(e)
	}
	var p Progress
	sampled := false
	out, e := a.nodeRound(t.Context(), a.dir, []Endpoint{{URL: u.String()}}, ips, func(v Progress) { p = v; sampled = sampled || len(v.Samples) > 0 })
	if e != nil || len(out) != 2 || !sampled || out[0].IP != "127.0.0.2" || p.Passed != 2 || p.ProbeDone != 2 || p.ProbePassed != 2 || p.Rows[0].IP != "127.0.0.2" || p.Target != 10 || probes.Load() != 6 || files.Load() != 2 {
		t.Fatalf("probes=%d downloads=%d p=%+v %v", probes.Load(), files.Load(), p, e)
	}
	t.Logf("winner %s, latency %.2f, speed %.2f", out[0].IP, out[0].NodeLatency, out[0].Speed)
	run := &Run{ID: randomID(), Mode: "node", Start: time.Now(), Status: "success", Results: out, Best: out[0].IP}
	if err := a.archiveDownloads(run, p); err != nil {
		t.Fatal(err)
	}
	if err := a.saveRun(run); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	a.downloads(w, httptest.NewRequest("GET", "/api/tasks/downloads?run="+run.ID+"&attempt="+p.Attempt+"&offset=0&end=2&sort=NodeLatency", nil))
	var history struct{ Rows []Result }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &history) != nil || len(history.Rows) != 2 || history.Rows[0].NodeLatency <= 0 || history.Rows[0].NodeLatency > history.Rows[1].NodeLatency {
		t.Fatal("invalid archived 204 results")
	}
	w = httptest.NewRecorder()
	a.history(w, httptest.NewRequest("GET", "/api/history/export?format=csv&id="+run.ID, nil))
	if !strings.Contains(w.Body.String(), "Node 204 (ms)") || !strings.Contains(w.Body.String(), out[0].IP) {
		t.Fatal("missing node export")
	}
	proxy, _ := parseProxy(a.cfg.Node.Proxy)
	// Fill one batch with the slower test server. The single candidate in
	// the next batch must still be able to win the global ranking.
	t.Run("across batches", func(t *testing.T) {
		rows := make([]Result, probeBatchSize+1)
		for i := range rows {
			rows[i].IP = "127.0.0.1"
		}
		rows[probeBatchSize].IP = "127.0.0.2"
		var progress Progress
		ranked, err := a.rankNodes(t.Context(), proxy, rows, &progress, func(Progress) {})
		if err != nil || progress.ProbeDone != len(rows) || len(ranked) != len(rows) || ranked[0].IP != "127.0.0.2" || firstCount.Load() != 3+3*probeBatchSize || secondCount.Load() != 6 {
			t.Fatalf("completed=%d ranked=%d first=%d second=%d err=%v", progress.ProbeDone, len(ranked), firstCount.Load(), secondCount.Load(), err)
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	_, stop, e := a.startNode(ctx, proxy, "127.0.0.1")
	if e != nil {
		cancel()
		t.Fatal(e)
	}
	cancel()
	stop()
	if dirs, _ := filepath.Glob(filepath.Join(a.dir, ".acf-task-*")); len(dirs) > 0 {
		t.Error("node left behind secret temporary files")
	}
}

func TestCandidateMinimumAndGlobalOrder(t *testing.T) {
	samples := [][3]float64{{20, 22, 21}, {200, 10, 160}, {0, 0, 0}, {0, 12, 0}, {30, 35, 10}}
	var rows []Result
	for i, trials := range samples {
		n := 0
		row := probeCandidate(t.Context(), Result{IP: fmt.Sprint(i)}, func() float64 { n++; return trials[n-1] })
		if n != 3 || row.NodeSamples != trials {
			t.Fatal("missing probe", row)
		}
		rows = append(rows, row)
	}
	ranked := rankCandidates(rows)
	if len(ranked) != 4 {
		t.Fatal(ranked)
	}
	for i, want := range []string{"1", "4", "3", "0"} {
		if ranked[i].IP != want {
			t.Fatal("expected minimum latency and stable ties", ranked)
		}
	}
}

func TestNodeDownloadsCountPassesNotAttempts(t *testing.T) {
	for _, tc := range []struct{ n, passed, tested int }{{23, 10, 20}, {16, 6, 16}, {10, 0, 10}} {
		t.Run(fmt.Sprint(tc.n), func(t *testing.T) {
			ranked := make([]Result, tc.n)
			for i := range ranked {
				ranked[i] = Result{IP: fmt.Sprint(i + 1), NodeLatency: float64(i + 1)}
			}
			p := Progress{Attempt: "same-run", Node: true, Target: 10, Minimum: 2, Maximum: 11}
			attempts := 0
			results, err := downloadRanked(t.Context(), ranked, &p, func(v Progress) {
				if v.Attempt != "same-run" || v.Downloaded != len(v.Rows) || v.Downloaded > 0 && v.Rows[0].IP != "1" {
					t.Fatalf("lost earlier rows: %+v", v)
				}
			}, func() (float64, error) {
				attempts++
				if p.Current.IP != fmt.Sprint(attempts) {
					t.Fatal("wrong order", p.Current.IP)
				}
				if attempts <= 10 {
					return []float64{0, 1, 12}[attempts%3], nil
				}
				return float64(attempts - 9), nil
			})
			if err != nil || attempts != tc.tested || p.Downloaded != tc.tested || p.Target != 10 || p.Passed != tc.passed || len(results) != tc.passed {
				t.Fatal(err, attempts, p.Passed, len(results))
			}
			if len(results) > 0 && (results[0].IP != fmt.Sprint(tc.tested) || p.Leader != results[0]) {
				t.Error("winner", results[0], p.Leader)
			}
		})
	}
}

func TestNodeFileFallbackKeepsRows(t *testing.T) {
	first := "https://first.example.org/file"
	second := "https://other.example.org/file?token=hidden"
	files := nodeFiles{endpoints: []Endpoint{{URL: first}, {URL: second}}, available: map[string]bool{first: true, second: true}}
	var calls []string
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.Host)
		code := 200
		if r.URL.Host == "first.example.org" && len(calls) > 1 {
			code = 404
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader("file")), Header: http.Header{}}, nil
	})}
	p := Progress{Attempt: "one", Target: 5, Minimum: 1e10}
	publish := func(Progress) {}
	_, err := downloadRanked(t.Context(), []Result{{IP: "a"}, {IP: "b"}, {IP: "c"}}, &p, publish, func() (float64, error) {
		return files.download(t.Context(), client, time.Second, &p, publish), nil
	})
	if err != nil || strings.Join(calls, ",") != "first.example.org,first.example.org,other.example.org,other.example.org" || len(p.Rows) != 3 || p.Rows[0].Source != first || p.Rows[1].Source != "https://other.example.org/file" || p.Passed != 0 {
		t.Fatal(err, calls, p.Rows)
	}
}

func TestNodeFileDeadline(t *testing.T) {
	first, second := "https://first.example.org/file", "https://second.example.org/file"
	files := nodeFiles{endpoints: []Endpoint{{URL: first}, {URL: second}}, available: map[string]bool{first: true, second: true}}
	calls := 0
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	speed := files.download(t.Context(), client, 30*time.Millisecond, &Progress{}, func(Progress) {})
	if calls != 1 || speed != 0 || files.endpoints[0].URL != second {
		t.Fatal("stalled file exceeded one IP budget or blocked fallback", calls, speed)
	}
}

func TestProbeArchiveAndLive(t *testing.T) {
	a := testApp(t)
	run := &Run{ID: "run", Mode: "node", Start: time.Now(), Status: "failed"}
	p := Progress{Node: true, Attempt: "probes", ProbeRows: []Result{
		{IP: "failed", ProbeOnly: true, NodeSamples: [3]float64{}},
		{IP: "slow", ProbeOnly: true, NodeLatency: 30, NodeSamples: [3]float64{30, 40, 0}},
		{IP: "fast", ProbeOnly: true, NodeLatency: 10, NodeSamples: [3]float64{10, 15, 20}},
	}}
	check := func(q string, first string) []Result {
		w := httptest.NewRecorder()
		a.downloads(w, httptest.NewRequest("GET", "/api/tasks/downloads?attempt=probes&offset=0&end=3&"+q, nil))
		var data struct{ Rows []Result }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || len(data.Rows) != 3 || data.Rows[0].IP != first || data.Rows[2].IP != "failed" {
			t.Fatal(q, w.Code, w.Body.String())
		}
		return data.Rows
	}
	a.last = p
	check("sort=NodeLatency", "fast")
	check("sort=NodeLatency&desc=1", "slow")
	p.Rows = []Result{{IP: "fast", NodeLatency: 10, Speed: 15}}
	a.last = p
	for _, n := range []int{1, 0, 1} {
		got := check(fmt.Sprintf("sort=NodeLatency&downloaded=%d", n), "fast")
		if got[0].Speed != float64(n*15) || got[0].ProbeOnly != (n == 0) || got[1].IP != "slow" {
			t.Fatal("merged snapshot", got)
		}
	}
	if err := a.archiveDownloads(run, p); err != nil {
		t.Fatal(err)
	}
	if err := a.saveRun(run); err != nil {
		t.Fatal(err)
	}
	if len(run.Batches) != 1 || run.Batches[0].Count != 3 {
		t.Fatal(run)
	}
	a.last = Progress{}
	if check("sort=NodeLatency&run=run", "fast")[0].Speed != 15 || !check("sort=NodeLatency&paused=1&downloaded=0", "fast")[0].ProbeOnly {
		t.Fatal("history or paused list lost")
	}
}

func TestProbeConcurrencyAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var active, peak atomic.Int32
	started := make(chan bool, probeParallelism)
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for prev := peak.Load(); prev < n; prev = peak.Load() {
			if peak.CompareAndSwap(prev, n) {
				break
			}
		}
		started <- true
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	clients := make([]*http.Client, probeBatchSize)
	for i := range clients {
		clients[i] = client
	}
	done := make(chan bool)
	go func() {
		probeBatch(ctx, make([]Result, len(clients)), clients, func(int, Result) { t.Error("canceled probe published") })
		close(done)
	}()
	for range probeParallelism {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("workers did not start")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("workers still running")
	}
	if peak.Load() != probeParallelism || active.Load() != 0 {
		t.Fatal("unexpected concurrency", peak.Load(), active.Load())
	}
}
