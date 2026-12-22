package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"go.yaml.in/yaml/v3"
	"golang.org/x/net/idna"
)

type Config struct {
	Version int `json:"version" yaml:"version"`
	Server  struct {
		Web    bool   `json:"web_enabled" yaml:"web_enabled"`
		Listen string `json:"listen" yaml:"listen"`
		Zone   string `json:"timezone" yaml:"timezone"`
	} `json:"server" yaml:"server"`
	Auth struct {
		TTL     string   `json:"cookie_ttl" yaml:"cookie_ttl"`
		Allow   []string `json:"allowed_ips" yaml:"allowed_ips"`
		Proxies []string `json:"trusted_proxies" yaml:"trusted_proxies"`
	} `json:"auth" yaml:"auth"`
	Triggers []Trigger   `json:"triggers" yaml:"triggers"`
	Mode     string      `json:"mode" yaml:"mode"`
	Node     NodeOptions `json:"node" yaml:"node"`
	Opt      Options     `json:"optimization" yaml:"optimization"`
	DNS      struct {
		Cards []Card `json:"records" yaml:"records"`
	} `json:"dns" yaml:"dns"`
	Logging struct {
		Level string `json:"level" yaml:"level"`
	} `json:"logging" yaml:"logging"`
	Retention struct {
		Logs    int `json:"logs_days" yaml:"logs_days"`
		History int `json:"history_days" yaml:"history_days"`
	} `json:"retention" yaml:"retention"`
}
type Trigger struct {
	ID       string `json:"id" yaml:"id"`
	Enabled  bool   `json:"enabled" yaml:"enabled"`
	Type     string `json:"type" yaml:"type"`
	Time     string `json:"time" yaml:"time"`
	Interval string `json:"interval" yaml:"interval"`
	Days     []int  `json:"weekdays" yaml:"weekdays"`
	Action   string `json:"action" yaml:"action"`
}
type Endpoint struct {
	ID   string `json:"id" yaml:"id"`
	Kind string `json:"kind" yaml:"kind"`
	URL  string `json:"value" yaml:"value"`
}
type Options struct {
	Endpoints []Endpoint `json:"endpoints" yaml:"endpoints"`
	Count     int        `json:"download_count" yaml:"download_count"`
	Min       int        `json:"min_average_latency_ms" yaml:"min_average_latency_ms"`
	Max       int        `json:"max_average_latency_ms" yaml:"max_average_latency_ms"`
	Threshold float64    `json:"trigger_latency_threshold_ms" yaml:"trigger_latency_threshold_ms"`
	Speed     float64    `json:"min_download_speed_mb_per_sec" yaml:"min_download_speed_mb_per_sec"`
	Seconds   int        `json:"download_time_seconds" yaml:"download_time_seconds"`
	Loss      float64    `json:"max_loss_percent" yaml:"max_loss_percent"`
	Custom    []string   `json:"custom_ip_ranges" yaml:"custom_ip_ranges"`
}
type NodeOptions struct {
	Options `yaml:",inline"`
	Proxy   string  `json:"proxy" yaml:"proxy"`
	Maximum float64 `json:"max_download_speed_mb_per_sec" yaml:"max_download_speed_mb_per_sec"`
}

func (c Config) options() Options {
	if c.Mode == "node" {
		return c.Node.Options
	}
	return c.Opt
}

type Card struct {
	ID       string   `json:"id" yaml:"id"`
	Provider string   `json:"provider" yaml:"provider"`
	Token    string   `json:"api_token" yaml:"api_token"`
	Key      string   `json:"access_key_id" yaml:"access_key_id"`
	Secret   string   `json:"access_key_secret" yaml:"access_key_secret"`
	TTL      string   `json:"ttl" yaml:"ttl"`
	Line     string   `json:"line" yaml:"line"`
	Domains  []string `json:"domains" yaml:"domains"`
}

var presets = []string{
	"https://download.blender.org/demo/movies/ToS/tears_of_steel_720p.mov",
	"https://cdn.cloudflare.steamstatic.com/steam/apps/256843155/movie_max.mp4",
	"https://download.parallels.com/desktop/v17/17.1.1-51537/ParallelsDesktop-17.1.1-51537.dmg",
	"https://cloudflare.cdn.openbsd.org/pub/OpenBSD/7.3/alpha/install73.iso",
}

func defaults() Config {
	var c Config
	c.Version = 1
	c.Server.Web = true
	c.Server.Listen = "127.0.0.1:8080"
	c.Server.Zone = "Asia/Singapore"
	c.Auth.TTL = "168h"
	c.Auth.Allow = []string{}
	c.Auth.Proxies = []string{}
	c.Logging.Level = "info"
	c.Retention.Logs = 30
	c.Retention.History = 90
	c.Triggers = []Trigger{}
	c.DNS.Cards = []Card{}
	c.Opt = Options{Count: 10, Max: 9999, Threshold: 200, Seconds: 10, Loss: 100, Custom: []string{}}
	for i, s := range presets {
		c.Opt.Endpoints = append(c.Opt.Endpoints, Endpoint{fmt.Sprintf("url-%d", i+1), "builtin", s})
	}
	c.Mode = "cfst"
	c.Node.Options = c.Opt
	c.Node.Threshold = 1000
	c.Node.Endpoints = slices.Clone(c.Opt.Endpoints)
	for i := range c.Node.Endpoints {
		c.Node.Endpoints[i].ID = "node-" + c.Node.Endpoints[i].ID
	}
	return c
}
func checkURL(s string) (*url.URL, error) {
	u, e := url.Parse(s)
	if e != nil || u.User != nil || u.Hostname() == "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") || len(s) > 2048 {
		return nil, errors.New("请填写有效的 HTTP 或 HTTPS 地址")
	}
	if p := u.Port(); p != "" {
		n, _ := strconv.Atoi(p)
		if n < 1 || n > 65535 {
			return nil, errors.New("端口无效")
		}
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !public(ip) {
		return nil, errors.New("仅支持公网 IPv4")
	}
	return u, nil
}
func domain(s string) (string, error) {
	v, e := idna.Lookup.ToASCII(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), ".")))
	if e != nil || len(v) > 253 || !strings.Contains(v, ".") || net.ParseIP(v) != nil {
		return "", errors.New("域名无效")
	}
	for _, part := range strings.Split(v, ".") {
		if len(part) < 1 || len(part) > 63 {
			return "", errors.New("域名无效")
		}
	}
	return v, nil
}
func prefix(s string) (netip.Prefix, error) {
	if !strings.Contains(s, "/") {
		s += "/32"
	}
	return netip.ParsePrefix(s)
}
func (c *Config) validate() error {
	if c.Version != 1 {
		return errors.New("配置版本不受支持")
	}
	if _, e := time.LoadLocation(c.Server.Zone); e != nil || c.Server.Zone == "" {
		return errors.New("请填写有效时区")
	}
	host, port, e := net.SplitHostPort(c.Server.Listen)
	n, _ := strconv.Atoi(port)
	if e != nil || net.ParseIP(host).To4() == nil || n < 1 || n > 65535 {
		return errors.New("监听地址格式应为 IP:端口")
	}
	for _, s := range slices.Concat(c.Auth.Allow, c.Auth.Proxies) {
		if p, e := prefix(s); e != nil || !p.Addr().Is4() {
			return errors.New("访问列表应为 IPv4 或 CIDR")
		}
	}
	if d, e := time.ParseDuration(c.Auth.TTL); e != nil || d < time.Minute || d > 365*24*time.Hour {
		return errors.New("登录有效期应在 1 分钟到 365 天之间")
	}
	if !slices.Contains(levels, c.Logging.Level) || c.Retention.History < 1 || c.Retention.Logs < 1 || c.Retention.Logs > 36500 || c.Retention.History > 36500 {
		return errors.New("日志级别或保留天数无效")
	}
	ids := map[string]bool{}
	invalid := func(id string) bool { bad := strings.TrimSpace(id) == "" || ids[id]; ids[id] = true; return bad }
	for i, t := range c.Triggers {
		if t.Type == "weekly" && len(t.Time) == 5 {
			t.Time += ":00"
			c.Triggers[i].Time = t.Time
		}
		bad := invalid(t.ID) || len(t.Days) == 0 || (t.Action != "ip_check" && t.Action != "optimize")
		for _, d := range t.Days {
			bad = bad || d < 1 || d > 7
		}
		switch t.Type {
		case "weekly":
			_, e := time.Parse("15:04:05", t.Time)
			bad = bad || e != nil || len(t.Time) != 8
		case "interval":
			d, e := time.ParseDuration(t.Interval)
			bad = bad || e != nil || d < time.Second || d%time.Second != 0
		default:
			bad = true
		}
		if bad {
			return fmt.Errorf("触发器 %d 时间、类型或日期无效", i+1)
		}
		if t.Enabled && len(c.DNS.Cards) == 0 {
			return errors.New("启用触发器前请先配置解析域名")
		}
	}
	if c.Mode != "cfst" && c.Mode != "node" {
		return errors.New("优选类型应为 cfst 或 node")
	}
	if c.Mode == "node" || c.Node.Proxy != "" {
		if _, err := parseProxy(c.Node.Proxy); err != nil {
			return err
		}
	}
	if !validMetric(c.Node.Maximum) || c.Node.Maximum > 0 && c.Node.Maximum < c.Node.Speed {
		return errors.New("节点下载速度上限应为 0 或不小于下限")
	}
	for _, o := range []Options{c.Opt, c.Node.Options} {
		if len(o.Endpoints) == 0 || o.Count < 1 || o.Min < 0 || o.Max < o.Min || o.Threshold < 0 || o.Speed < 0 || o.Loss < 0 || o.Loss > 100 || o.Seconds < 1 || o.Seconds > 3600 {
			return errors.New("优选参数无效，请检查地址、数量、延迟范围、测速时间和丢包率")
		}
		if _, e := json.Marshal(o); e != nil {
			return errors.New("优选参数应为有限数值")
		}
		endpointIDs := map[string]bool{}
		for i, v := range o.Endpoints {
			if strings.TrimSpace(v.ID) == "" || endpointIDs[v.ID] || !(v.Kind == "custom" || v.Kind == "builtin" && slices.Contains(presets, v.URL)) {
				return fmt.Errorf("测速地址 %d 类型或 ID 无效", i+1)
			}
			endpointIDs[v.ID] = true
			if _, e := checkURL(v.URL); e != nil {
				return e
			}
		}
		if _, e := candidates("", o.Custom); e != nil {
			return e
		}
	}
	seen := map[string]bool{}
	for i := range c.DNS.Cards {
		d := &c.DNS.Cards[i]
		if invalid(d.ID) || len(d.Domains) == 0 {
			return fmt.Errorf("解析卡片 %d 缺少域名或 ID 重复", i+1)
		}
		if d.TTL == "" {
			d.TTL = "auto"
		}
		if d.TTL != "auto" {
			n, e := strconv.Atoi(d.TTL)
			if e != nil || n < 1 || d.Provider == "cloudflare" && (n < 30 || n > 86400) {
				return errors.New("TTL 请填有效秒数或 auto")
			}
		}
		switch d.Provider {
		case "cloudflare":
			d.Line = ""
			d.Key = ""
			d.Secret = ""
			if strings.TrimSpace(d.Token) == "" {
				return errors.New("请填写 Cloudflare API Token")
			}
		case "aliyun":
			d.Token = ""
			if d.Line == "" {
				d.Line = "default"
			}
			if d.Key == "" || d.Secret == "" {
				return errors.New("请填写阿里云 AccessKey 和 Secret")
			}
		default:
			return errors.New("不支持的解析服务商")
		}
		for j, s := range d.Domains {
			v, e := domain(s)
			if e != nil {
				return fmt.Errorf("解析卡片 %d 第 %d 行域名无效", i+1, j+1)
			}
			key := d.Provider + "/" + d.Line + "/" + v
			if seen[key] {
				return errors.New("解析目标重复 " + v)
			}
			seen[key] = true
			d.Domains[j] = v
		}
	}
	return nil
}
func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func readConfig(file string) (Config, []byte, error) {
	b, e := os.ReadFile(file)
	c := defaults()
	if e != nil {
		return c, nil, e
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if e = dec.Decode(&c); e != nil {
		return c, nil, errors.New("YAML 字段或格式错误，请检查配置")
	}
	if dec.Decode(new(any)) != io.EOF {
		return c, nil, errors.New("仅允许一个 YAML 文档")
	}
	return c, b, c.validate()
}
func writeFile(path string, b []byte) error {
	dir := filepath.Dir(path)
	f, e := os.CreateTemp(dir, ".save-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	if err := f.Close(); e == nil {
		e = err
	}
	if e != nil {
		return e
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}
func inheritComments(a, b *yaml.Node) {
	if a.Kind != b.Kind {
		return
	}
	b.HeadComment = a.HeadComment
	b.LineComment = a.LineComment
	b.FootComment = a.FootComment
	if b.Kind == yaml.MappingNode {
		for i := 0; i < len(b.Content); i += 2 {
			for j := 0; j < len(a.Content); j += 2 {
				if b.Content[i].Value == a.Content[j].Value {
					inheritComments(a.Content[j], b.Content[i])
					inheritComments(a.Content[j+1], b.Content[i+1])
					break
				}
			}
		}
	} else {
		for i, n := range b.Content {
			if i < len(a.Content) {
				inheritComments(a.Content[i], n)
			}
		}
	}
}
func marshalConfig(c Config, old []byte) ([]byte, error) {
	var a, b yaml.Node
	if e := b.Encode(c); e != nil {
		return nil, e
	}
	if len(old) > 0 && yaml.Unmarshal(old, &a) == nil && len(a.Content) > 0 {
		inheritComments(a.Content[0], &b)
	}
	return yaml.Marshal(&b)
}
