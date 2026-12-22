package main

import (
	"cmp"
	"encoding/binary"
	"encoding/json"
	"net/netip"
	"slices"
	"strconv"
	"sync"
)

type Batch struct {
	ID, Endpoint string
	Count        int
}

// Store each attempt once, outside the run snapshot rewritten during DNS updates.
func (a *App) archiveDownloads(r *Run, p Progress) error {
	if len(p.Rows) == 0 {
		return nil
	}
	accepted := make(map[string]int, len(r.Results))
	for i, v := range r.Results {
		accepted[v.IP] = i
	}
	rows := slices.Clone(p.Rows)
	for i, v := range rows {
		if j, ok := accepted[v.IP]; ok {
			rows[i].Colo = r.Results[j].Colo
			r.Results[j].Completed = v.Completed
		}
	}
	body, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	if _, err = a.db.Exec("INSERT INTO downloads VALUES(?,?,?)", p.Attempt, r.ID, body); err != nil {
		return err
	}
	r.Batches = append(r.Batches, Batch{p.Attempt, r.Endpoint, len(rows)})
	return nil
}

type downloadIndex struct {
	sync.Mutex
	attempt, key, best, run string
	rows                    []Result
	order                   []int
	minimum, maximum        float64
}

func resultLevel(v Result, best string, minSpeed, maxSpeed float64) int {
	switch {
	case v.IP == best:
		return 3
	case v.Speed <= 0:
		return 0
	case v.Speed < minSpeed || maxSpeed > 0 && v.Speed > maxSpeed:
		return 1
	default:
		return 2
	}
}

// Sort an index, leaving the completion order and the DNS winner unchanged.
// A single cached view bounds memory, even if many browsers open different runs.
func (d *downloadIndex) window(key string, desc bool, offset, count int) []Result {
	if key != "Completed" && (d.key != key || len(d.order) != count) {
		order := make([]int, count)
		values := make([]float64, count)
		for i, v := range d.rows[:count] {
			order[i] = i
			switch key {
			case "IP":
				if ip, e := netip.ParseAddr(v.IP); e == nil && ip.Is4() {
					b := ip.As4()
					values[i] = float64(binary.BigEndian.Uint32(b[:]))
				}
			case "Speed":
				values[i] = v.Speed
			case "NodeLatency":
				values[i] = v.NodeLatency
			case "Latency":
				values[i] = v.Latency
			case "Loss":
				values[i] = v.Loss
			case "Status":
				values[i] = float64(resultLevel(v, d.best, d.minimum, d.maximum))
			}
		}
		slices.SortFunc(order, func(i, j int) int {
			if c := cmp.Compare(values[i], values[j]); c != 0 {
				return c
			}
			return cmp.Compare(i, j)
		})
		d.key, d.order = key, order
	}
	out := make([]Result, 0, min(96, count-offset))
	for i := offset; i < count && len(out) < cap(out); i++ {
		j := i
		if desc {
			j = count - 1 - i
		}
		if key != "Completed" {
			j = d.order[j]
		}
		out = append(out, d.rows[j])
	}
	return out
}

func (a *App) downloadWindow(w writer, r request) {
	q := r.URL.Query()
	key, id := q.Get("sort"), q.Get("attempt")
	offset, e := strconv.Atoi(q.Get("offset"))
	count, err := strconv.Atoi(q.Get("end"))
	if err != nil || e != nil || count < 1 || offset < 0 || offset >= count || id == "" || !slices.Contains([]string{"Completed", "IP", "Speed", "Latency", "NodeLatency", "Loss", "Status"}, key) {
		fail(w, 400, "无效的排序字段或结果范围")
		return
	}
	var p Progress
	run := q.Get("run")
	if run == "" {
		a.mu.Lock()
		p = a.current
		if a.activeID == "" {
			p = a.last
		}
		a.mu.Unlock()
		if p.Attempt != id {
			// A paused list can outlive its endpoint or task.
			if q.Get("paused") != "1" || a.db.QueryRowContext(r.Context(), "SELECT run FROM downloads WHERE id=?", id).Scan(&run) != nil {
				fail(w, 409, "测速任务或地址已切换")
				return
			}
		}
	}
	if run != "" {
		var exists int
		if a.db.QueryRowContext(r.Context(), "SELECT 1 FROM downloads JOIN runs ON runs.id=downloads.run WHERE downloads.id=? AND downloads.run=?", id, run).Scan(&exists) != nil {
			fail(w, 404, "测速记录不存在或已过期")
			return
		}
	}
	d := &a.downloadsView
	d.Lock()
	if run != "" && (d.attempt != id || d.run != run) {
		var body []byte
		var rows []Result
		var best string
		var minimum, maximum float64
		if a.db.QueryRowContext(r.Context(), `SELECT downloads.body, CASE WHEN json_extract(runs.body,'$.Batches[#-1].ID')=downloads.id THEN runs.best ELSE '' END, json_extract(runs.body,'$.Options.min_download_speed_mb_per_sec'),coalesce(json_extract(runs.body,'$.Maximum'),0) FROM downloads JOIN runs ON runs.id=downloads.run WHERE downloads.id=? AND downloads.run=?`, id, run).Scan(&body, &best, &minimum, &maximum) != nil || json.Unmarshal(body, &rows) != nil {
			d.Unlock()
			fail(w, 500, "无法读取下载明细")
			return
		}
		d.attempt, d.rows, d.best, d.minimum, d.maximum, d.key, d.run = id, rows, best, minimum, maximum, "", run
	} else if run == "" {
		if d.attempt != id || d.best != p.Best || d.run != "" {
			d.key = ""
		}
		d.attempt, d.rows, d.best, d.minimum, d.maximum, d.run = id, p.Rows, p.Best, p.Minimum, p.Maximum, ""
	}
	if count > len(d.rows) {
		d.Unlock()
		fail(w, 400, "测速序号无效")
		return
	}
	originalBest := d.best
	if q.Get("paused") == "1" && q.Get("best") == "" && d.best != "" && key == "Status" {
		d.best, d.key = "", ""
	}
	rows := d.window(key, q.Get("desc") == "1", offset, count)
	if d.best != originalBest {
		d.key, d.best = "", originalBest
	}
	d.Unlock()
	send(w, obj{"rows": rows, "offset": offset, "end": count})
}
