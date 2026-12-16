package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Use the authenticated Web endpoint even when exercising one stage in isolation.
func postRestart(t *testing.T, a *App, want int) {
	t.Helper()
	key := randomID()
	if _, err := a.db.Exec("INSERT OR IGNORE INTO admin(id,user) VALUES(1,'tester')"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	if _, err := a.db.Exec("INSERT INTO sessions VALUES(?,?,?)", digest([]byte(key)), now+60, now); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/system/restart", nil)
	req.Header.Set("X-Auto-CFDNS", "1")
	req.AddCookie(&http.Cookie{Name: "acf_session", Value: key})
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("restart: %d %s", w.Code, w.Body)
	}
}

func TestRestartDiscardsPending(t *testing.T) {
	a := testApp(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.running, a.checking, a.cancel = true, true, cancel
	valid, err := os.ReadFile(a.file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.file, []byte("version: 0"), 0600); err != nil {
		t.Fatal(err)
	}
	postRestart(t, a, 400)
	if a.stopping || ctx.Err() != nil {
		t.Fatal("invalid config canceled the job")
	}
	if err := os.WriteFile(a.file, valid, 0600); err != nil {
		t.Fatal(err)
	}
	direct := Trigger{Action: "optimize"}
	if !a.accept(direct) || a.pending == nil {
		t.Fatal("expected a pending promotion")
	}
	postRestart(t, a, 200)
	postRestart(t, a, 200)
	if !a.stopping || a.pending != nil || a.accept(direct) || len(a.restart) != 1 {
		t.Fatal("restart did not stop task admission")
	}
}

func TestRestartDuringDownload(t *testing.T) {
	exe, err := filepath.Abs("dist/cfst")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(exe); err != nil {
		t.Skip("build engine to dist/cfst first")
	}
	a := testApp(t)
	ctx, cancel := context.WithCancel(t.Context())
	a.running, a.cancel = true, cancel
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()
	defer cancel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ip.txt"), []byte("127.0.0.1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	o := defaults().Opt
	o.Seconds = 60
	done := make(chan error, 1)
	go func() {
		_, err := runEngine(ctx, exe, dir, o, strings.Replace(server.URL, "127.0.0.1", "example.org", 1), map[string]bool{"127.0.0.1": true}, a.progress)
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatal("engine exited early", err)
	case <-time.After(5 * time.Second):
		t.Fatal("download did not start")
	}
	postRestart(t, a, 200)
	select {
	case err := <-done:
		if err == nil || ctx.Err() != context.Canceled {
			t.Fatal("download was not canceled")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("engine did not exit on restart")
	}
}

func TestRestartDuringDNSWrite(t *testing.T) {
	a := testApp(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.running, a.cancel = true, cancel
	calls := 0
	d := remote{Card: Card{Provider: "cloudflare", TTL: "auto"}, host: "example.org", client: &http.Client{Transport: rt(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method == "GET" {
			return response(obj{"success": true, "result": []Record{}})
		}
		postRestart(t, a, 200)
		return nil, req.Context().Err()
	})}}
	err := d.sync(ctx, "1.1.1.1", &Change{}, func() error { return nil })
	if err != context.Canceled || calls != 2 {
		t.Fatalf("unexpected activity after DNS cancellation: %d, %v", calls, err)
	}
}
