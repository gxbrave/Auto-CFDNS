package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestDownloadWindows(t *testing.T) {
	a := testApp(t)
	rows := []Result{
		{IP: "1.1.1.10", Speed: 4, Latency: 6, Loss: 5, Completed: 1000},
		{IP: "1.1.1.2", Speed: 5, Latency: 7, Loss: 0, Completed: 2000},
		{IP: "1.1.1.3", Speed: 0, Latency: 5, Loss: 25, Completed: 3000},
	}
	p := Progress{Attempt: "one", Minimum: 4.5, Rows: rows, Best: "1.1.1.2"}
	a.last = p
	get := func(q string, status int) []Result {
		t.Helper()
		w := httptest.NewRecorder()
		a.downloads(w, httptest.NewRequest("GET", "/api/tasks/downloads?attempt=one&offset=0&"+q, nil))
		if w.Code != status {
			t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
		}
		var data struct{ Rows []Result }
		if e := json.Unmarshal(w.Body.Bytes(), &data); e != nil {
			t.Fatal(e)
		}
		return data.Rows
	}
	for key, index := range map[string]int{"IP": 0, "Completed": 2, "Speed": 1, "Status": 1, "Latency": 1, "Loss": 2} {
		if got := get("sort="+key+"&desc=1&end=3", 200); got[0] != rows[index] {
			t.Fatal(key, got)
		}
	}
	if got := get("sort=Speed&end=2", 200); len(got) != 2 || got[0] != rows[0] {
		t.Fatal(got)
	}
	get("sort=Unknown&end=3", 400)
	run := &Run{ID: "run", Start: time.Now(), Options: Options{Speed: 4.5}, Results: []Result{{IP: p.Best, Speed: 5, Colo: "HKG"}}, Best: p.Best}
	if err := a.archiveDownloads(run, p); err != nil {
		t.Fatal(err)
	}
	if err := a.saveRun(run); err != nil {
		t.Fatal(err)
	}
	if run.Results[0].Completed != 2000 || len(run.Batches) != 1 {
		t.Fatal(run)
	}
	a.last = Progress{}
	if got := get("run=run&sort=Status&end=3&desc=1", 200); len(got) != 3 || got[0].Colo != "HKG" || got[2].Speed != 0 {
		t.Fatal(got)
	}
	if got := get("paused=1&sort=Completed&end=2&desc=1", 200); len(got) != 2 || got[0].IP != rows[1].IP {
		t.Fatal(got)
	}
	get("run=other&sort=Speed&end=3", 404)
	run.Start = time.Now().AddDate(-1, 0, 0)
	if err := a.saveRun(run); err != nil {
		t.Fatal(err)
	}
	a.clean()
	get("run=run&sort=Status&end=3", 404)
}

func TestDownloadScale(t *testing.T) {
	d := downloadIndex{rows: make([]Result, 100000)}
	for i := range d.rows {
		d.rows[i] = Result{IP: fmt.Sprintf("10.%d.%d.%d", i>>16, i>>8&255, i&255), Speed: float64((i * 5423) % 100000)}
	}
	start := time.Now()
	if got := d.window("Speed", true, 0, len(d.rows)); len(got) != 96 || got[0].Speed != 99999 {
		t.Fatal("global sort")
	}
	t.Log("100k initial speed sort", time.Since(start))
	start = time.Now()
	if got := d.window("Speed", true, 99998, len(d.rows)); len(got) != 2 || got[1].Speed != 0 {
		t.Fatal("last window")
	}
	t.Log("100k cached last window", time.Since(start))
}

func TestCompare(t *testing.T) {
	a := testApp(t)
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"ip":"127.0.0.1","seconds":2,"urls":["https://example.org"]}`, 400},
		{`{"ip":"1.1.1.1","seconds":0,"urls":["https://example.org"]}`, 400},
		{`{"ip":"1.1.1.1","seconds":1,"urls":["file:///tmp"]}`, 400},
		{`{"ip":"1.1.1.1","seconds":1,"urls":["https://example.org"]}`, 409},
	} {
		a.running = true
		w := httptest.NewRecorder()
		a.compareDownloads(w, httptest.NewRequest("POST", "/", strings.NewReader(tc.body)))
		if w.Code != tc.status {
			t.Fatal(w.Code)
		}
	}
	a.running = false
	a.comparing = true
	if a.accept(Trigger{Action: "optimize"}) {
		t.Fatal("competing task accepted")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Host, "test.invalid:") {
			t.Error("Host not preserved")
		}
		switch r.URL.Path {
		case "/fail":
			http.Error(w, "missing", 404)
		case "/redirect":
			http.Redirect(w, r, "https://example.org/", 302)
		case "/slow":
			w.Write(make([]byte, 1024))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			w.Write(make([]byte, 65536))
		}
	}))
	defer server.Close()
	for _, path := range []string{"/fail", "/redirect", "/slow", "/ok"} {
		u, _ := url.Parse(strings.Replace(server.URL, "127.0.0.1", "test.invalid", 1) + path)
		row := downloadOne(context.Background(), "127.0.0.1", u, 300*time.Millisecond)
		if path == "/fail" || path == "/redirect" {
			if row.Error == "" || row.Speed != 0 {
				t.Fatal(row)
			}
		} else if row.Error != "" || row.Speed <= 0 || row.Bytes == 0 || row.Elapsed <= 0 {
			t.Fatal(path, row)
		}
	}
}
