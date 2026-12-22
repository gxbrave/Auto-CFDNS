package main

import (
	"bufio"
	"embed"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web/dist
var web embed.FS

func (a *App) status() obj {
	a.mu.Lock()
	defer a.mu.Unlock()
	b, e := os.ReadFile(a.file)
	return obj{"mode": a.cfg.Mode, "id": a.activeID, "comparing": a.comparing, "progress": a.current, "last": a.last, "boot": a.boot, "next": maps.Clone(a.next), "restarting": a.stopping, "pending": e != nil || digest(b) != a.rev, "version": version, "ping": a.pingOK, "zone": a.cfg.Server.Zone}
}

// Fetch a bounded page ending at the requested test number. Older pages
// keep their position even as new measurements arrive.
func (a *App) downloads(w writer, r request) {
	q := r.URL.Query()
	if q.Has("sort") {
		a.downloadWindow(w, r)
		return
	}
	end, err := strconv.Atoi(q.Get("end"))
	a.mu.Lock()
	p := a.current
	if a.activeID == "" {
		p = a.last
	}
	a.mu.Unlock()
	if p.Attempt == "" || q.Get("attempt") != p.Attempt {
		fail(w, 409, "测速任务或地址已切换")
		return
	}
	if err != nil || end < 1 || end > len(p.Rows) {
		fail(w, 400, "测速序号无效")
		return
	}
	rows := slices.Clone(p.Rows[max(0, end-25):end])
	slices.Reverse(rows)
	send(w, obj{"rows": rows, "end": end})
}

func (a *App) stream(w writer, r request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, ok := w.(http.Flusher)
	if !ok {
		return
	}
	ch := make(chan Entry, 64)
	a.logMu.Lock()
	a.events[ch] = true
	a.logMu.Unlock()
	defer func() { a.logMu.Lock(); delete(a.events, ch); a.logMu.Unlock() }()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		var data any
		select {
		case <-r.Context().Done():
			return
		case e := <-ch:
			data = obj{"log": e}
		case <-ticker.C:
			data = obj{"status": a.status()}
		}
		if a.session(r) == "" {
			fmt.Fprint(w, "data: {\"expired\":true}\n\n")
			flusher.Flush()
			return
		}
		b, _ := json.Marshal(data)
		if _, e := fmt.Fprintf(w, "data: %s\n\n", b); e != nil {
			return
		}
		flusher.Flush()
	}
}
func (a *App) configAPI(w writer, r request) {
	a.edit.Lock()
	defer a.edit.Unlock()
	a.mu.Lock()
	stopping := a.stopping
	a.mu.Unlock()
	if stopping && r.Method != "GET" {
		fail(w, 409, "服务正在重启，请稍后重试")
		return
	}
	prev, b, e := readConfig(a.file)
	if e != nil {
		fail(w, 400, e)
		return
	}
	rev := digest(b)
	if r.Method == "GET" {
		// Only the authenticated node editor needs the original YAML or link.
		if r.URL.Path == "/api/config/node" {
			send(w, obj{"proxy": prev.Node.Proxy, "rev": rev})
			return
		}
		for i := range prev.DNS.Cards {
			c := &prev.DNS.Cards[i]
			c.Token = ""
			c.Secret = ""
			c.Key = ""
		}
		configured := prev.Node.Proxy != ""
		prev.Node.Proxy = ""
		send(w, obj{"hasNode": configured, "config": prev, "rev": rev, "presets": presets})
		return
	}
	var c Config
	if !decode(w, r, &c) {
		return
	}
	if r.Header.Get("If-Match") != rev {
		fail(w, 409, "文件已被其他操作修改，请刷新后重试")
		return
	}
	if c.Node.Proxy == "" && r.URL.Query().Get("clear_node") != "1" {
		c.Node.Proxy = prev.Node.Proxy
	}
	for i := range c.DNS.Cards {
		d := &c.DNS.Cards[i]
		for _, p := range prev.DNS.Cards {
			if p.ID == d.ID && d.Provider == p.Provider {
				if d.Token == "" {
					d.Token = p.Token
				}
				if d.Secret == "" {
					d.Secret = p.Secret
				}
				if d.Key == "" {
					d.Key = p.Key
				}
			}
		}
	}
	if e = c.validate(); e != nil {
		fail(w, 400, e)
		return
	}
	if r.URL.Path == "/api/config/validate" {
		send(w, obj{"ok": true})
		return
	}
	body, e := marshalConfig(c, b)
	if e != nil {
		fail(w, 400, e)
		return
	}
	if now, e := os.ReadFile(a.file); e != nil || digest(now) != rev {
		fail(w, 409, "保存期间文件已变更")
		return
	}
	if e = writeFile(a.file, body); e != nil {
		fail(w, 500, e)
		return
	}
	a.log("info", "", "配置已保存，等待重启")
	ip, _ := a.client(r)
	send(w, obj{"hasNode": c.Node.Proxy != "", "rev": digest(body), "lockout": len(c.Auth.Allow) > 0 && !match(ip, c.Auth.Allow)})
}
func (a *App) routes() http.Handler {
	m := http.NewServeMux()
	a.authRoutes(m)
	a.coreRoutes(m)
	for _, pattern := range []string{"GET /api/config", "GET /api/config/node", "PUT /api/config", "POST /api/config/validate"} {
		m.HandleFunc(pattern, a.configAPI)
	}
	for _, path := range []string{"GET /api/status", "GET /api/tasks/current"} {
		m.HandleFunc(path, func(w writer, r request) { send(w, a.status()) })
	}
	m.HandleFunc("GET /api/events", a.stream)
	m.HandleFunc("POST /api/optimizer/download", a.compareDownloads)
	m.HandleFunc("GET /api/tasks/downloads", a.downloads)
	m.HandleFunc("POST /api/system/restart", func(w writer, r request) {
		a.edit.Lock()
		defer a.edit.Unlock()
		if _, _, e := readConfig(a.file); e != nil {
			fail(w, 400, e)
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if !a.stopping {
			a.stopping = true
			// Cancel under the same lock as accept so nothing can take over.
			a.pending = nil
			if a.running {
				a.cancel()
			}
			a.restart <- true
		}
		send(w, obj{"ok": true})
	})
	m.HandleFunc("POST /api/tasks/run", func(w writer, r request) {
		var data struct{ Action string }
		if !decode(w, r, &data) {
			return
		}
		if data.Action != "ip_check" && data.Action != "optimize" {
			fail(w, 400, "任务类型无效")
			return
		}
		if len(a.cfg.DNS.Cards) == 0 {
			fail(w, 400, "请先配置解析域名并重启")
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if !a.accept(Trigger{ID: "manual", Action: data.Action}) {
			fail(w, 409, "已有任务运行，已跳过")
			return
		}
		send(w, obj{"ok": true})
	})
	m.HandleFunc("POST /api/dns/preview", func(w writer, r request) {
		cfg, _, e := readConfig(a.file)
		if e != nil {
			fail(w, 400, e)
			return
		}
		var data struct{ ID string }
		if !decode(w, r, &data) {
			return
		}
		out := []Change{}
		for _, c := range cfg.DNS.Cards {
			if c.ID == data.ID {
				for _, host := range c.Domains {
					if r.Context().Err() != nil {
						return
					}
					ch := Change{Domain: host}
					d, e := connect(r.Context(), c, host)
					if e == nil {
						ch.Before, e = d.list(r.Context())
					}
					if e != nil {
						ch.Error = e.Error()
					}
					out = append(out, ch)
				}
			}
		}
		send(w, out)
	})
	m.HandleFunc("GET /api/optimizer/endpoints", func(w writer, r request) { send(w, presets) })
	m.HandleFunc("POST /api/optimizer/validate-ips", func(w writer, r request) {
		var data struct{ IPs []string }
		if !decode(w, r, &data) {
			return
		}
		ips, e := candidates(builtinIPs, data.IPs)
		if e != nil {
			fail(w, 400, e)
			return
		}
		send(w, obj{"count": len(ips)})
	})
	for _, path := range []string{"test", "test-all"} {
		m.HandleFunc("POST /api/optimizer/endpoints/"+path, func(w writer, r request) {
			select {
			case a.probe <- true:
				defer time.AfterFunc(500*time.Millisecond, func() { <-a.probe })
			default:
				fail(w, 429, "请稍后重试")
				return
			}
			urls := presets
			if path == "test" {
				var data struct{ URL string }
				if !decode(w, r, &data) {
					return
				}
				urls = []string{data.URL}
			}
			res := make([]obj, len(urls))
			var wg sync.WaitGroup
			for i, s := range urls {
				wg.Go(func() {
					ms, e := tcping(r.Context(), s)
					if e != nil {
						res[i] = obj{"url": s, "error": e.Error()}
					} else {
						res[i] = obj{"url": s, "ms": ms}
					}
				})
			}
			wg.Wait()
			send(w, res)
		})
	}
	m.HandleFunc("GET /api/history/", a.history)
	m.HandleFunc("GET /api/logs", a.logs)
	m.HandleFunc("GET /api/logs/export", a.logs)
	sub, _ := fs.Sub(web, "web/dist")
	m.Handle("GET /", http.FileServerFS(sub))
	return a.protect(m)
}
func (a *App) history(w writer, r request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/history/")
	q := r.URL.Query()
	if path == "dates" {
		rows, e := a.db.Query("SELECT DISTINCT day FROM runs ORDER BY day DESC")
		if e != nil {
			fail(w, 500, e)
			return
		}
		defer rows.Close()
		days := []string{}
		for rows.Next() {
			var d string
			rows.Scan(&d)
			days = append(days, d)
		}
		send(w, days)
		return
	}
	if path == "runs" {
		day := q.Get("date")
		page, _ := strconv.Atoi(q.Get("page"))
		rows, e := a.db.Query("SELECT id,start,status,best,day,coalesce(json_extract(body,'$.Mode'),'cfst') FROM runs WHERE day=? OR ?='' ORDER BY start DESC LIMIT 200 OFFSET ?", day, day, max(page, 0)*200)
		if e != nil {
			fail(w, 500, e)
			return
		}
		defer rows.Close()
		data := []obj{}
		for rows.Next() {
			var id, status, best, day, mode string
			var start int64
			rows.Scan(&id, &start, &status, &best, &day, &mode)
			data = append(data, obj{"id": id, "mode": mode, "time": start, "status": status, "best": best, "day": day})
		}
		send(w, data)
		return
	}
	id := strings.TrimPrefix(path, "runs/")
	if path == "export" {
		id = q.Get("id")
	}
	var b string
	if id == "latest" {
		a.db.QueryRow("SELECT body FROM runs ORDER BY (best!='') DESC,start DESC LIMIT 1").Scan(&b)
	} else {
		a.db.QueryRow("SELECT body FROM runs WHERE id=?", id).Scan(&b)
	}
	if b == "" {
		send(w, nil)
		return
	}
	if path != "export" && q.Get("summary") == "1" {
		var run Run
		if json.Unmarshal([]byte(b), &run) == nil && len(run.Batches) > 0 {
			run.Results = nil
			send(w, run)
			return
		}
	}
	if path == "export" && q.Get("format") == "csv" {
		var run Run
		json.Unmarshal([]byte(b), &run)
		w.Header().Set("Content-Disposition", "attachment; filename=speeds.csv")
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		c := csv.NewWriter(w)
		defer c.Flush()
		columns := []string{"IP", "Sent", "Received", "Loss (%)", "Latency (ms)", "Speed (MB/s)", "Completed"}
		if run.Mode == "node" {
			columns = append(columns, "Node 204 (ms)")
		}
		c.Write(columns)
		for _, v := range run.Results {
			completed := ""
			if v.Completed > 0 {
				completed = time.UnixMilli(v.Completed).In(a.loc).Format(time.RFC3339Nano)
			}
			record := []string{v.IP, fmt.Sprint(v.Sent), fmt.Sprint(v.Received), fmt.Sprint(v.Loss), fmt.Sprint(v.Latency), fmt.Sprint(v.Speed), completed}
			if run.Mode == "node" {
				record = append(record, fmt.Sprint(v.NodeLatency))
			}
			c.Write(record)
		}
		return
	}
	if path == "export" {
		w.Header().Set("Content-Disposition", "attachment; filename=run.json")
	}
	send(w, json.RawMessage(b))
}
func (a *App) logs(w writer, r request) {
	q := r.URL.Query()
	day := q.Get("date")
	files, _ := filepath.Glob(filepath.Join(a.dir, "logs", "????-??-??.jsonl"))
	export := strings.HasSuffix(r.URL.Path, "export")
	txt := q.Get("format") == "txt"
	if export {
		ext := "json"
		if txt {
			ext = "txt"
		}
		w.Header().Set("Content-Disposition", "attachment; filename=logs."+ext)
	} else {
		txt = false
	}
	if txt {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, "[")
		defer fmt.Fprint(w, "]")
	}
	count := 0
	entries := []Entry{}
	sendRow := func(v Entry) {
		if txt {
			fmt.Fprintln(w, v.Time.Format(time.RFC3339), v.Level, v.Task, v.Message)
		} else {
			if count > 0 {
				fmt.Fprint(w, ",")
			}
			json.NewEncoder(w).Encode(v)
		}
		count++
	}
	if !export {
		slices.Reverse(files)
	}
	offset, _ := strconv.Atoi(q.Get("page"))
	skip := max(offset, 0) * 200
	for _, name := range files {
		if day != "" && filepath.Base(name) != day+".jsonl" {
			continue
		}
		f, e := os.Open(name)
		if e != nil {
			continue
		}
		scan := bufio.NewScanner(f)
		for scan.Scan() {
			var v Entry
			if json.Unmarshal(scan.Bytes(), &v) != nil || q.Get("level") != "" && v.Level != q.Get("level") || !strings.Contains(strings.ToLower(v.Message+" "+v.Task), strings.ToLower(q.Get("q"))) {
				continue
			}
			if export {
				sendRow(v)
			} else {
				entries = append(entries, v)
			}
		}
		f.Close()
		for i := len(entries) - 1; i >= 0; i-- {
			if skip > 0 {
				skip--
				continue
			}
			sendRow(entries[i])
			if count >= 200 {
				return
			}
		}
		entries = entries[:0]
	}
}
