package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/net/icmp"
	_ "modernc.org/sqlite"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

type App struct {
	dir, file, engine, rev, boot string
	coreMu                       sync.RWMutex
	cfg                          Config
	loc                          *time.Location
	db                           *sql.DB
	start                        time.Time
	mu, edit, authMu, logMu      sync.Mutex
	running, stopping, checking  bool
	cancel                       context.CancelFunc
	pending                      *Trigger
	current, last                Progress
	downloadsView                downloadIndex
	comparing                    bool
	activeID                     string
	next                         map[string]time.Time
	restart                      chan bool
	token                        string
	pingOK                       bool
	probe                        chan bool
	wg                           sync.WaitGroup
	events                       map[chan Entry]bool
}
type Run struct {
	Mode, CoreVersion                                        string
	Maximum                                                  float64
	ID, Source, Action, Status, Message, Old, Best, Endpoint string
	Start, End                                               time.Time
	Ping                                                     Ping
	Options                                                  Options
	Results                                                  []Result
	Batches                                                  []Batch
	Changes                                                  []Change
}
type Entry struct {
	Time                 time.Time
	Level, Task, Message string
}

var levels = []string{"debug", "info", "warn", "error"}

func randomID() string { return rand.Text() }
func openApp(dir, engine string) (*App, error) {
	a := &App{dir: dir, engine: engine, file: filepath.Join(dir, "config.yaml"), boot: randomID(), restart: make(chan bool, 1), next: map[string]time.Time{}, probe: make(chan bool, 1), events: map[chan Entry]bool{}}
	c, b, e := readConfig(a.file)
	if e != nil {
		return nil, e
	}
	a.cfg = c
	a.rev = digest(b)
	a.loc, _ = time.LoadLocation(c.Server.Zone)
	a.start = time.Now().In(a.loc).Truncate(time.Second)
	db, e := sql.Open("sqlite", filepath.Join(dir, "autocfdns.db"))
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	_, e = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000;
 CREATE TABLE IF NOT EXISTS admin (id INTEGER PRIMARY KEY CHECK(id=1), user TEXT UNIQUE, salt TEXT, hash BLOB);
 CREATE TABLE IF NOT EXISTS sessions (id TEXT PRIMARY KEY, expires INTEGER, created INTEGER);
 CREATE TABLE IF NOT EXISTS runs (id TEXT PRIMARY KEY,start INTEGER,day TEXT,status TEXT,best TEXT,body TEXT);
 CREATE TABLE IF NOT EXISTS downloads (id TEXT PRIMARY KEY,run TEXT NOT NULL,body BLOB NOT NULL);
 CREATE INDEX IF NOT EXISTS newest ON runs(start DESC);
 UPDATE runs SET status='interrupted',body=json_set(body,'$.Status','interrupted','$.Message','服务意外退出，请检查解析状态') WHERE status='running';
 PRAGMA user_version=2;`)
	if e != nil {
		db.Close()
		return nil, e
	}
	a.db = db
	if e = os.MkdirAll(filepath.Join(dir, "logs"), 0700); e != nil {
		db.Close()
		return nil, e
	}
	if a.cfg.Mode != "node" {
		if conn, e := icmp.ListenPacket("udp4", "0.0.0.0"); e == nil {
			a.pingOK = true
			conn.Close()
		} else {
			a.log("warn", "", "ICMP 不可用，请检查 net.ipv4.ping_group_range，直接优选仍可使用")
		}
	}
	for _, t := range a.cfg.Triggers {
		if t.Enabled {
			a.next[t.ID] = nextTime(t, a.start, a.start)
		}
	}
	return a, nil
}
func (a *App) log(level, id, msg string) {
	if slices.Index(levels, level) < slices.Index(levels, a.cfg.Logging.Level) {
		return
	}
	a.logMu.Lock()
	defer a.logMu.Unlock()
	row := Entry{time.Now().In(a.loc), level, id, msg}
	path := filepath.Join(a.dir, "logs", row.Time.Format(time.DateOnly)+".jsonl")
	f, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e == nil {
		e = json.NewEncoder(f).Encode(row)
		f.Close()
	}
	if e != nil {
		fmt.Fprintln(os.Stderr, "log:", e)
	}
	for ch := range a.events {
		select {
		case ch <- row:
		default:
		}
	}
}
func (a *App) clean() {
	now := time.Now().In(a.loc)
	a.db.Exec("DELETE FROM sessions WHERE expires<=?", now.Unix())
	a.db.Exec("DELETE FROM runs WHERE start<? AND status!='running'", now.AddDate(0, 0, -a.cfg.Retention.History).UnixMilli())
	a.db.Exec("DELETE FROM downloads WHERE run NOT IN (SELECT id FROM runs)")
	logs, _ := filepath.Glob(filepath.Join(a.dir, "logs", "????-??-??.jsonl"))
	for _, f := range logs {
		if filepath.Base(f) < now.AddDate(0, 0, 1-a.cfg.Retention.Logs).Format(time.DateOnly) {
			os.Remove(f)
		}
	}
}
func (a *App) saveRun(r *Run) error {
	b, e := json.Marshal(r)
	if e != nil {
		return e
	}
	_, e = a.db.Exec("INSERT OR REPLACE INTO runs VALUES(?,?,?,?,?,?)", r.ID, r.Start.UnixMilli(), r.Start.In(a.loc).Format(time.DateOnly), r.Status, r.Best, string(b))
	return e
}
func allowedDay(t Trigger, at time.Time) bool {
	return slices.Contains(t.Days, (int(at.Weekday())+6)%7+1)
}
func nextTime(t Trigger, start, after time.Time) time.Time {
	if t.Type == "interval" {
		step, _ := time.ParseDuration(t.Interval)
		n := after.Sub(start)/step + 1
		for range 370 {
			when := start.Add(n * step)
			if allowedDay(t, when) {
				return when
			}
			tomorrow := time.Date(when.Year(), when.Month(), when.Day()+1, 0, 0, 0, 0, when.Location())
			n = max(n+1, (tomorrow.Sub(start)+step-1)/step)
		}
		return time.Time{}
	}
	at, _ := time.Parse("15:04:05", t.Time)
	for i := 0; i < 15; i++ {
		day := after.AddDate(0, 0, i)
		w := time.Date(day.Year(), day.Month(), day.Day(), at.Hour(), at.Minute(), at.Second(), 0, after.Location())
		if w.After(after) && w.Format(time.TimeOnly) == t.Time && allowedDay(t, w) {
			return w
		}
	}
	return time.Time{}
}
func (a *App) tick(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopping {
		return
	}
	var picked *Trigger
	for _, t := range a.cfg.Triggers {
		n := a.next[t.ID]
		if n.IsZero() || n.After(now) {
			continue
		}
		a.next[t.ID] = nextTime(t, a.start, now)
		if now.Sub(n) >= time.Second {
			continue
		}
		if picked == nil {
			picked = &t
			continue
		}
		if picked.Action == "ip_check" && t.Action == "optimize" {
			a.log("info", picked.ID, "同秒触发，直接优选优先")
			picked = &t
		} else {
			a.log("info", t.ID, "同秒触发，已跳过")
		}
	}
	if picked != nil {
		a.accept(*picked)
	}
}

// Called with mu held. Cancellation and promotion to optimization are serialized.
func (a *App) accept(t Trigger) bool {
	if a.stopping || a.comparing {
		return false
	}
	if a.running {
		if t.Action == "optimize" && a.checking && a.pending == nil {
			a.pending = &t
			a.cancel()
			a.current.Phase = "取消检测"
			return true
		}
		a.log("info", t.ID, "已有任务运行，跳过本次触发")
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	a.running = true
	a.checking = t.Action == "ip_check"
	a.cancel = cancel
	a.activeID = randomID()
	a.last = Progress{}
	a.current = Progress{Phase: "准备优选"}
	if a.checking {
		a.current.Phase = "查询解析"
	}
	a.wg.Add(1)
	go a.execute(ctx, t, a.activeID)
	return true
}
func (a *App) progress(p Progress) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pending == nil {
		a.current = p
	}
}
func (a *App) execute(ctx context.Context, t Trigger, id string) {
	defer a.wg.Done()
	r := &Run{ID: id, Source: t.ID, Action: t.Action, Status: "running", Start: time.Now().UTC(), Mode: a.cfg.Mode, Options: a.cfg.options()}
	if r.Mode == "node" {
		r.Maximum = a.cfg.Node.Maximum
	}
	r.Options.Endpoints = nil
	r.Options.Custom = nil
	a.log("info", id, "任务开始 "+t.Action+" · "+a.cfg.Mode)
	a.log("debug", id, "触发来源 "+t.ID)
	e := a.saveRun(r)
	if e == nil {
		e = a.pipeline(ctx, r)
	}
	a.mu.Lock()
	a.checking = false
	if a.stopping && ctx.Err() == context.Canceled && a.pending == nil {
		r.Status = "interrupted"
		r.Message = "手动重启服务，任务已中断"
		if len(r.Changes) > 0 {
			r.Message += "。部分解析可能已生效，请核对各域名"
		}
	} else if a.pending != nil {
		r.Status = "canceled"
		r.Message = "直接优选已接管"
	} else if e != nil {
		r.Status = "failed"
		r.Message = e.Error()
	} else if r.Status == "running" {
		r.Status = "success"
	}
	r.End = time.Now().UTC()
	if e = a.saveRun(r); e != nil {
		a.log("error", id, "历史保存失败 "+e.Error())
	}
	level := "info"
	if r.Status == "failed" {
		level = "error"
	} else if r.Status == "partial" || r.Status == "interrupted" {
		level = "warn"
	}
	a.log(level, id, "任务结束 "+r.Status+" "+r.Message)
	a.cancel()
	a.running = false
	a.activeID = ""
	a.last = a.current
	a.last.clearSample()
	a.last.Outcome = r.Status
	a.last.Phase = "任务结束"
	a.last.Best = r.Best
	a.current = Progress{}
	if p := a.pending; p != nil {
		a.pending = nil
		a.accept(*p)
	}
	a.mu.Unlock()
}
func (a *App) pipeline(ctx context.Context, r *Run) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cards := a.cfg.DNS.Cards
	if len(cards) == 0 {
		return errors.New("尚未配置解析域名")
	}
	node := a.cfg.Mode == "node"
	if node {
		if !a.coreMu.TryRLock() {
			return errors.New("mihomo 正在更新，请稍后再试")
		}
		defer a.coreMu.RUnlock()
		r.CoreVersion = coreVersion(ctx, a.corePath())
		if r.CoreVersion == "" {
			return errors.New("mihomo 不可用，请先在优选设置中安装内核")
		}
	}
	if r.Action == "ip_check" {
		d, e := connect(ctx, cards[0], cards[0].Domains[0])
		if e != nil {
			return e
		}
		records, e := d.list(ctx)
		if e != nil {
			return e
		}
		if len(records) > 0 {
			r.Old = records[0].IP
			if node {
				r.Ping, e = a.checkNode(ctx, r.Old)
			} else {
				a.progress(Progress{Phase: "Ping 检测"})
				r.Ping, e = measure(ctx, r.Old)
			}
			if e != nil {
				return e
			}
			a.log("debug", r.ID, fmt.Sprintf("检测成功 %d / %d，失败 %.1f%%，平均 %.2f ms", r.Ping.Received, r.Ping.Sent, r.Ping.Loss, r.Ping.Latency))
			if r.Ping.passes(a.cfg.options(), node) {
				r.Message = "检测通过，无需更新"
				return nil
			}
		}
	}
	a.mu.Lock()
	if ctx.Err() != nil {
		a.mu.Unlock()
		return ctx.Err()
	}
	a.checking = false
	a.current = Progress{Phase: "检测测速地址"}
	a.mu.Unlock()
	if e := a.optimize(ctx, r); e != nil {
		return e
	}
	if r.Best == "" {
		return errors.New("无有效候选")
	}
	ok := 0
	changed := false
	for _, c := range cards {
		for _, host := range c.Domains {
			a.mu.Lock()
			if ctx.Err() != nil {
				a.mu.Unlock()
				return ctx.Err()
			}
			a.current.Phase = "更新解析 " + host
			a.current.Best = r.Best
			a.mu.Unlock()
			r.Changes = append(r.Changes, Change{Domain: host, Provider: c.Provider, Line: c.Line})
			ch := &r.Changes[len(r.Changes)-1]
			d, e := connect(ctx, c, host)
			if e == nil {
				e = d.sync(ctx, r.Best, ch, func() error { return a.saveRun(r) })
			}
			if ctx.Err() != nil && e != nil {
				ch.Error = "任务已中断，请核对解析状态"
				return ctx.Err()
			}
			if e != nil {
				ch.Error = e.Error()
				a.log("error", r.ID, host+" "+ch.Error)
			} else {
				ok++
				a.log("info", r.ID, host+" 已确认 "+r.Best)
			}
			changed = changed || ch.Changed
			if e = a.saveRun(r); e != nil {
				return e
			}
		}
	}
	r.Message = fmt.Sprintf("%d / %d 个域名同步成功", ok, len(r.Changes))
	if node {
		r.Message = fmt.Sprintf("下载达标 %d / %d，%s", len(r.Results), r.Options.Count, r.Message)
	}
	if ok < len(r.Changes) {
		r.Status = "partial"
		if ok == 0 && !changed {
			r.Status = "failed"
		}
	}
	return nil
}
func (a *App) schedule(ctx context.Context) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	day := ""
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			now = now.In(a.loc)
			if k := now.Format(time.DateOnly); k != day {
				day = k
				a.clean()
			}
			a.tick(now)
		}
	}
}
