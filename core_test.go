package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testApp(t *testing.T) *App {
	t.Helper()
	tmp := t.TempDir()
	data, e := marshalConfig(defaults(), nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = writeFile(filepath.Join(tmp, "config.yaml"), data); e != nil {
		t.Fatal(e)
	}
	a, e := openApp(tmp, "")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { a.wg.Wait(); a.db.Close() })
	return a
}
func TestConfig(t *testing.T) {
	c, b, e := readConfig("config.example.yaml")
	if e != nil {
		t.Fatal(e)
	}
	copied, e := marshalConfig(c, b)
	if e != nil || !strings.Contains(string(copied), "示例域名") {
		t.Fatal(e)
	}
	c.Opt.Loss = 101
	if c.validate() == nil {
		t.Error("loss")
	}
	if _, e = checkURL("file:///var/a"); e == nil {
		t.Error("scheme")
	}
	if _, e = checkURL("http://169.254.169.254"); e == nil {
		t.Error("local")
	}
	if _, e = checkURL(presets[0]); e != nil {
		t.Error(e)
	}
}
func TestCandidates(t *testing.T) {
	v, e := candidates(builtinIPs, nil)
	if e != nil || len(v) > 11345 || len(v) < 5955 {
		t.Fatal(len(v), e)
	}
	for _, ip := range strings.Fields(builtinIPs) {
		if !strings.Contains(ip, "/") && !v[ip] {
			t.Fatal(ip)
		}
	}
	v, e = candidates("1.1.1.1/32\r\n1.1.1.1\n1.1.1.0/24", []string{"1.1.1.1", "1.1.2.0/25"})
	if e != nil || !v["1.1.1.1"] || len(v) > 3 || len(v) < 2 {
		t.Fatal(e, v)
	}
}
func TestSchedules(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 9, 20, 0, 0, time.UTC)
	item := Trigger{Days: []int{1, 2, 3, 4, 5}, Type: "interval", Interval: "30m"}
	if nextTime(item, t0, t0) != t0.Add(30*time.Minute) {
		t.Fatal("interval")
	}
	if !nextTime(item, t0, t0.Add(14*time.Hour+30*time.Minute)).Equal(time.Date(2026, 12, 21, 0, 20, 0, 0, time.UTC)) {
		t.Fatal("weekend")
	}
	item.Type = "weekly"
	item.Time = "09:20:00"
	if nextTime(item, t0, t0) != t0.AddDate(0, 0, 3) {
		t.Fatal("weekly")
	}
}
func TestArbitration(t *testing.T) {
	a := testApp(t)
	canceled := false
	a.cancel = func() { canceled = true }
	a.running = true
	check := Trigger{Action: "ip_check"}
	direct := Trigger{Action: "optimize"}
	if a.accept(check) || a.accept(direct) {
		t.Fatal("preempt optimization")
	}
	a.checking = true
	if a.accept(check) || !a.accept(direct) || !canceled || a.pending == nil || a.accept(direct) {
		t.Fatal("preempt check")
	}
}
func TestThresholds(t *testing.T) {
	for _, pair := range []struct {
		received int
		loss     float64
		ok       bool
	}{{20, 0, true}, {16, 20, true}, {15, 20, false}, {0, 100, false}} {
		p := Ping{20, pair.received, float64(20-pair.received) * 5, 120}
		if p.healthy(Options{Loss: pair.loss, Threshold: 120}) != pair.ok {
			t.Fatal(pair)
		}
	}
}
func TestCSV(t *testing.T) {
	const sample = "ip,sent,received,loss,delay,speed,colo\n1.1.1.1,4,4,0,22,15,HKG\n1.1.1.2,4,4,0,25,0,HKG"
	ips := map[string]bool{"1.1.1.1": true, "1.1.1.2": true}
	v, e := parseCSV(strings.NewReader(sample), ips, defaults().Opt)
	if e != nil || len(v) != 1 || v[0].Speed != 15 {
		t.Fatal(e, v)
	}
	if _, e = parseCSV(strings.NewReader(sample+",x"), ips, defaults().Opt); e == nil {
		t.Fatal("corrupt CSV")
	}
}
func TestEngine(t *testing.T) {
	exe, err := filepath.Abs("dist/cfst")
	if err != nil {
		t.Fatal(err)
	}
	if _, e := os.Stat(exe); e != nil {
		t.Skip("build engine to dist/cfst first")
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for range 72 {
			if _, e := w.Write(make([]byte, 32768)); e != nil {
				return
			}
			w.(http.Flusher).Flush()
			time.Sleep(10 * time.Millisecond)
		}
	}))
	defer s.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "ip.txt"), []byte("127.0.0.1\n"), 0600)
	o := defaults().Opt
	o.Seconds = 1
	o.Count = 1
	for range 2 {
		var last Progress
		var sampled bool
		v, e := runEngine(t.Context(), exe, dir, o, strings.Replace(s.URL, "127.0.0.1", "example.org", 1), map[string]bool{"127.0.0.1": true}, func(p Progress) {
			last = p
			if p.Current.IP == "127.0.0.1" && p.Current.Speed > 0 && len(p.Samples) > 0 {
				sampled = true
			}
		})
		if !sampled || last.Downloaded != 1 || last.Passed != 1 || last.Current.IP != "" || len(v) != 1 || last.Rows[0].Speed != v[0].Speed || last.Leader.IP != v[0].IP {
			t.Fatalf("live measurements did not match CSV: %+v, %v", last, e)
		}
		if e != nil || len(v) != 1 || v[0].Speed <= 0 {
			t.Fatal(e, v)
		}
	}
}

type rt func(*http.Request) (*http.Response, error)

func (r rt) RoundTrip(q *http.Request) (*http.Response, error) { return r(q) }
func response(v any) (*http.Response, error) {
	b, e := json.Marshal(v)
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b)))}, e
}
func TestDNS(t *testing.T) {
	for _, provider := range []string{"cloudflare", "aliyun"} {
		for _, scenario := range []string{"new", "update", "mismatch", "mutated", "healthy", "failure"} {
			t.Run(provider+"-"+scenario, func(t *testing.T) {
				cf := provider == "cloudflare"
				d := remote{Card: Card{Provider: provider, Line: "default", TTL: "auto"}, zone: "example.org", rr: "test", host: "test.example.org"}
				best := "1.1.1.1"
				old := Record{ID: "a", IP: "1.1.1.2", Proxied: cf, TTL: 30}
				extra := Record{ID: "b", IP: "1.1.1.3", TTL: 30}
				items := []Record{old, extra}
				if scenario == "new" {
					items = nil
				}
				if scenario == "healthy" {
					items = []Record{{ID: "a", IP: best, TTL: d.ttl()}}
				}
				writes, deletes := 0, 0
				d.client = &http.Client{Transport: rt(func(r *http.Request) (*http.Response, error) {
					action := r.Method
					if !cf {
						r.ParseForm()
						action = r.Form.Get("Action")
						if r.Form.Get("Signature") == "" {
							t.Fatal("signature")
						}
					}
					switch action {
					case "GET", "DescribeSubDomainRecords":
						if scenario == "mutated" && writes > 0 {
							items[1].IP = "1.1.1.4"
						}
						rows := []obj{}
						for _, v := range items {
							rows = append(rows, obj{"id": v.ID, "Name": d.host, "type": "A", "content": v.IP, "proxied": v.Proxied, "ttl": v.TTL, "DomainName": d.zone, "RR": d.rr, "Line": d.Line, "Value": v.IP, "RecordId": v.ID})
						}
						if cf {
							return response(obj{"success": true, "result": rows})
						}
						rows = append(rows, obj{"Line": "other", "Type": "A", "DomainName": d.zone, "RR": d.rr, "Value": best, "RecordId": "other"})
						return response(obj{"TotalCount": len(rows), "DomainRecords": obj{"Record": rows}})
					case "PATCH", "POST", "AddDomainRecord", "UpdateDomainRecord":
						writes++
						if scenario == "failure" {
							return response(obj{"Code": "Denied"})
						}
						if cf {
							var b obj
							json.NewDecoder(r.Body).Decode(&b)
							if b["proxied"] != false || b["content"] != best || b["ttl"] != float64(1) {
								t.Fatal(b)
							}
						} else if r.Form.Get("Line") != "default" || r.Form.Get("TTL") != "600" || r.Form.Get("Value") != best {
							t.Fatal("ali write")
						}
						if scenario != "mismatch" {
							if items == nil {
								items = append(items, Record{})
							}
							items[0] = Record{ID: "a", IP: best, TTL: d.ttl()}
						}
						return response(obj{"success": true, "result": obj{"id": "a"}, "RecordId": "a"})
					case "DELETE", "DeleteDomainRecord":
						if cf && !strings.HasSuffix(r.URL.Path, "/b") || !cf && r.Form.Get("RecordId") != "b" {
							t.Fatal("wrong record")
						}
						deletes++
						items = items[:1]
						return response(obj{"success": true})
					}
					return nil, fmt.Errorf("unexpected %s", action)
				})}
				var log Change
				err := d.sync(context.Background(), best, &log, func() error { return nil })
				fail := scenario == "mismatch" || scenario == "mutated" || scenario == "failure"
				if (err != nil) != fail || (deletes != 0) != (scenario == "update") || (writes == 0) != (scenario == "healthy") {
					t.Fatal(err, log, writes, deletes)
				}
			})
		}
	}
}
func TestRetention(t *testing.T) {
	a := testApp(t)
	old := time.Now().AddDate(0, 0, -100)
	r := Run{Start: old, Status: "success", ID: "old"}
	a.saveRun(&r)
	path := filepath.Join(a.dir, "logs", old.Format(time.DateOnly)+".jsonl")
	os.WriteFile(path, nil, 0600)
	a.clean()
	var n int
	if e := a.db.QueryRow("select count(*) from runs").Scan(&n); e != nil || n != 0 {
		t.Fatal(e)
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("expired logs")
	}
}

func TestLiveDownloads(t *testing.T) {
	a := testApp(t)
	p := Progress{Attempt: "test", Qualified: 30, Minimum: 2}
	for i := 1; i <= 30; i++ {
		ip := fmt.Sprintf("192.0.2.%d", i)
		ips := map[string]bool{ip: true}
		if !p.readEvent("ACF_START "+ip+" 4 3 20", ips) || p.Current.Loss != 25 || len(p.Samples) != 0 {
			t.Fatal(p)
		}
		for j := range 44 {
			p.readEvent(fmt.Sprintf("ACF_RATE %d", j), ips)
		}
		if len(p.Samples) != 40 || p.Current.Speed != 43 || p.readEvent("ACF_RATE NaN", ips) {
			t.Fatal(p)
		}
		if !p.readEvent(fmt.Sprintf("ACF_SPEED %d 1 %d", i, i-1), ips) {
			t.Fatal(p)
		}
	}
	if p.Passed != 28 || p.Leader.Speed != 29 || p.Downloaded != 30 {
		t.Fatal(p)
	}
	a.activeID = "live"
	a.progress(p)
	if b, err := json.Marshal(a.status()); err != nil || strings.Contains(string(b), "192.0.2.11") {
		t.Fatal("list leaked into status", err)
	}
	get := func(query string, code int) []Result {
		w := httptest.NewRecorder()
		a.downloads(w, httptest.NewRequest("GET", "/api/tasks/downloads?"+query, nil))
		if w.Code != code {
			t.Fatal(w.Code)
		}
		var data struct{ Rows []Result }
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return data.Rows
	}
	if rows := get("attempt=test&end=30", 200); len(rows) != 25 || rows[0].Speed != 29 || rows[24].Speed != 5 {
		t.Fatal(rows)
	}
	get("attempt=test&end=-1", 400)
	get("attempt=test&end=31", 400)
	a.activeID = ""
	a.last = p
	if rows := get("attempt=test&end=5", 200); len(rows) != 5 || rows[4].Speed != 0 {
		t.Fatal(rows)
	}
	a.activeID = "new"
	a.progress(Progress{Attempt: "fallback"})
	get("attempt=test&end=1", 409)
}
