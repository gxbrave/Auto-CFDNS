package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Record struct {
	ID       string `json:"id"`
	IP       string `json:"content"`
	TTL      int    `json:"ttl"`
	Proxied  bool   `json:"proxied"`
	Disabled bool
}
type Change struct {
	Domain, Provider, Line, Error string
	Before                        []Record
	Deleted                       []string
	Kept                          string
	Changed                       bool
}
type remote struct {
	Card
	host, zone, rr string
	client         *http.Client
}

var dnsHTTP = &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func escape(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
func signed(key, secret string, params url.Values) string {
	params.Set("AccessKeyId", key)
	params.Set("Version", "2015-01-09")
	params.Set("Format", "JSON")
	params.Set("SignatureMethod", "HMAC-SHA1")
	params.Set("SignatureVersion", "1.0")
	params.Set("SignatureNonce", randomID())
	params.Set("Timestamp", time.Now().UTC().Format("2006-01-02T15:04:05Z"))
	encoded := strings.ReplaceAll(params.Encode(), "+", "%20")
	h := hmac.New(sha1.New, []byte(secret+"&"))
	h.Write([]byte("POST&%2F&" + escape(encoded)))
	return encoded + "&Signature=" + escape(base64.StdEncoding.EncodeToString(h.Sum(nil)))
}
func (d remote) request(ctx context.Context, method, path string, params url.Values, body, out any) error {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var req *http.Request
		if d.Provider == "aliyun" {
			if params == nil {
				params = url.Values{}
			}
			params.Set("Action", path)
			req, _ = http.NewRequestWithContext(ctx, "POST", "https://alidns.aliyuncs.com/", strings.NewReader(signed(d.Key, d.Secret, params)))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			endpoint := "https://api.cloudflare.com/client/v4" + path
			if len(params) > 0 {
				endpoint += "?" + params.Encode()
			}
			var data []byte
			if body != nil {
				data, _ = json.Marshal(body)
			}
			var err error
			req, err = http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(data))
			if err != nil {
				return errors.New("无效的 API 路径")
			}
			req.Header.Set("Authorization", "Bearer "+d.Token)
			req.Header.Set("Content-Type", "application/json")
		}
		res, e := d.client.Do(req)
		if ctx.Err() != nil {
			if res != nil {
				res.Body.Close()
			}
			return ctx.Err()
		}
		retry := false
		if e != nil {
			last = errors.New("DNS API 连接失败")
			retry = true
		} else {
			b, e := io.ReadAll(io.LimitReader(res.Body, 8<<20))
			res.Body.Close()
			var status struct {
				Code    string
				Success bool
				Errors  []struct{ Code int }
			}
			if e != nil || json.Unmarshal(b, &status) != nil {
				last = errors.New("DNS API 响应无效")
				retry = true
			} else if res.StatusCode/100 != 2 || status.Code != "" || d.Provider == "cloudflare" && !status.Success {
				code := status.Code
				if len(status.Errors) > 0 {
					code = strconv.Itoa(status.Errors[0].Code)
				}
				last = fmt.Errorf("%s API HTTP %d %s", d.Provider, res.StatusCode, code)
				retry = res.StatusCode == 429 || res.StatusCode >= 500 || strings.HasPrefix(code, "Throttling")
			} else {
				if out != nil && json.Unmarshal(b, out) != nil {
					return errors.New("DNS API 数据结构异常")
				}
				return nil
			}
		}
		// Uncertain mutations must be reconciled by reading state, never replayed blindly.
		if method != "GET" || !retry {
			break
		}
	}
	return last
}
func connect(ctx context.Context, c Card, host string) (remote, error) {
	d := remote{Card: c, host: host, client: dnsHTTP}
	for name := host; strings.Contains(name, "."); {
		if c.Provider == "cloudflare" {
			var page struct{ Result []struct{ ID, Name string } }
			if e := d.request(ctx, "GET", "/zones", url.Values{"name": {name}}, nil, &page); e != nil {
				return d, e
			}
			for _, z := range page.Result {
				if z.Name == name && z.ID != "" {
					d.zone = z.ID
					return d, nil
				}
			}
		} else {
			var page struct {
				Domains struct{ Domain []struct{ DomainName string } }
			}
			if e := d.request(ctx, "GET", "DescribeDomains", url.Values{"KeyWord": {name}, "SearchMode": {"EXACT"}}, nil, &page); e != nil {
				return d, e
			}
			for _, z := range page.Domains.Domain {
				if strings.EqualFold(z.DomainName, name) {
					d.zone = name
					d.rr = strings.TrimSuffix(host, "."+name)
					if host == name {
						d.rr = "@"
					}
					return d, nil
				}
			}
		}
		_, name, _ = strings.Cut(name, ".")
	}
	return d, errors.New("未找到可访问的托管区域")
}
func (d remote) path() string { return "/zones/" + d.zone + "/dns_records" }
func (d remote) list(ctx context.Context) ([]Record, error) {
	list := []Record{}
	seen := map[string]bool{}
	for page := 1; page <= 100; page++ {
		more := false
		if d.Provider == "cloudflare" {
			var r struct {
				Result []struct {
					Record
					Name, Type string
				}
				Info struct {
					Pages int `json:"total_pages"`
				} `json:"result_info"`
			}
			if e := d.request(ctx, "GET", d.path(), url.Values{"name": {d.host}, "page": {strconv.Itoa(page)}, "per_page": {"100"}}, nil, &r); e != nil {
				return nil, e
			}
			if r.Result == nil {
				return nil, errors.New("缺少解析记录列表")
			}
			for _, v := range r.Result {
				if !strings.EqualFold(v.Name, d.host) {
					continue
				}
				if v.Type == "CNAME" || v.Type == "AAAA" && v.Proxied {
					return nil, errors.New("存在同名 CNAME 或已代理的 AAAA")
				}
				if v.Type == "A" {
					list = append(list, v.Record)
				}
			}
			more = page < r.Info.Pages
		} else {
			var r struct {
				TotalCount    *int
				DomainRecords struct {
					Record []struct {
						RecordId, Value, Line, Type, RR, DomainName, Status string
						TTL                                                 int
					}
				}
			}
			q := url.Values{"DomainName": {d.zone}, "SubDomain": {d.host}, "Type": {"A"}, "Line": {d.Line}, "PageNumber": {strconv.Itoa(page)}, "PageSize": {"100"}}
			if e := d.request(ctx, "GET", "DescribeSubDomainRecords", q, nil, &r); e != nil {
				return nil, e
			}
			if r.TotalCount == nil || *r.TotalCount > (page-1)*100 && len(r.DomainRecords.Record) == 0 {
				return nil, errors.New("解析记录分页不完整")
			}
			for _, v := range r.DomainRecords.Record {
				if v.Line == d.Line && v.Type == "A" && strings.EqualFold(v.RR, d.rr) && strings.EqualFold(v.DomainName, d.zone) {
					list = append(list, Record{v.RecordId, v.Value, v.TTL, false, v.Status == "DISABLE"})
				}
			}
			more = page*100 < *r.TotalCount
		}
		if !more {
			for _, r := range list {
				a, e := netip.ParseAddr(r.IP)
				if e != nil || !a.Is4() || r.ID == "" || seen[r.ID] {
					return nil, errors.New("记录 ID 或地址异常")
				}
				seen[r.ID] = true
			}
			return list, nil
		}
	}
	return nil, errors.New("解析记录分页过多")
}
func (d remote) ttl() int {
	if d.TTL == "auto" {
		if d.Provider == "aliyun" {
			return 600
		}
		return 1
	}
	n, _ := strconv.Atoi(d.TTL)
	return n
}
func (d remote) upsert(ctx context.Context, id, ip string) (string, error) {
	if d.Provider == "cloudflare" {
		body := map[string]any{"type": "A", "name": d.host, "ttl": d.ttl(), "content": ip, "proxied": false}
		method, path := "POST", d.path()
		if id != "" {
			method = "PATCH"
			path += "/" + url.PathEscape(id)
		}
		var res struct{ Result Record }
		e := d.request(ctx, method, path, nil, body, &res)
		return res.Result.ID, e
	}
	q := url.Values{"Type": {"A"}, "RR": {d.rr}, "Value": {ip}, "Line": {d.Line}, "TTL": {strconv.Itoa(d.ttl())}}
	action := "AddDomainRecord"
	if id != "" {
		q.Set("RecordId", id)
		action = "UpdateDomainRecord"
	} else {
		q.Set("DomainName", d.zone)
	}
	var res struct{ RecordId string }
	e := d.request(ctx, "POST", action, q, nil, &res)
	return res.RecordId, e
}
func (d remote) remove(ctx context.Context, id string) error {
	if d.Provider == "aliyun" {
		return d.request(ctx, "POST", "DeleteDomainRecord", url.Values{"RecordId": {id}}, nil, nil)
	}
	return d.request(ctx, "DELETE", d.path()+"/"+url.PathEscape(id), nil, nil, nil)
}

func (d remote) sync(ctx context.Context, ip string, log *Change, save func() error) error {
	original, e := d.list(ctx)
	if e != nil {
		return e
	}
	log.Before = original
	if e = save(); e != nil {
		return e
	}
	var keep Record
	for _, v := range original {
		if keep.ID == "" || v.IP == ip {
			keep = v
		}
		if v.IP == ip {
			break
		}
	}
	want := Record{ID: keep.ID, IP: ip, TTL: d.ttl()}
	if keep.IP != ip || keep.Proxied || keep.TTL != d.ttl() {
		id, err := d.upsert(ctx, keep.ID, ip)
		if err != nil {
			// A timeout may follow a committed write. Check for the exact result.
			now, readErr := d.list(ctx)
			if readErr != nil || keep.ID == "" || !slices.Contains(now, want) {
				return err
			}
			id = keep.ID
		}
		log.Changed = true
		if id == "" || keep.ID != "" && keep.ID != id {
			return errors.New("写入返回的记录 ID 异常")
		}
		want.ID = id
	}
	log.Kept = want.ID
	if keep.Disabled {
		if e = d.request(ctx, "POST", "SetDomainRecordStatus", url.Values{"RecordId": {want.ID}, "Status": {"Enable"}}, nil, nil); e != nil {
			return e
		}
		log.Changed = true
	}
	if e = save(); e != nil {
		return e
	}
	pending := slices.DeleteFunc(slices.Clone(original), func(r Record) bool { return r.ID == want.ID })
	for {
		now, e := d.list(ctx)
		if e != nil {
			return e
		}
		if len(now) != len(pending)+1 || !slices.Contains(now, want) {
			return errors.New("回读不符，已停止清理")
		}
		for _, old := range pending {
			if !slices.Contains(now, old) {
				return errors.New("记录已被外部修改，停止清理")
			}
		}
		if len(pending) == 0 {
			return nil
		}
		id := pending[0].ID
		if e = d.remove(ctx, id); e != nil {
			return e
		}
		log.Deleted = append(log.Deleted, id)
		log.Changed = true
		if e = save(); e != nil {
			return e
		}
		pending = pending[1:]
	}
}
