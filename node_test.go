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
	var probes, files atomic.Int32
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
				fmt.Fprint(conn, "HTTP/1.1 204 No Content\r\n\r\n")
			} else if req.Host == "download.example.org" {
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
	out, e := a.nodeRound(t.Context(), a.dir, u.String(), ips, func(v Progress) { p = v; sampled = sampled || len(v.Samples) > 0 })
	if e != nil || len(out) != 2 || !sampled || out[0].IP != "127.0.0.2" || p.Passed != 2 || probes.Load() != 2 || files.Load() != 2 {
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
