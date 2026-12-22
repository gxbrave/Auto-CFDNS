package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

var errNode = errors.New("请填写单个有效节点，支持 proxies YAML 或 VLESS、VMess、Trojan、SS 分享链接")

// Only a single outbound is imported. Listener, controller and routing settings
// are always generated locally. Never include parser errors (which echo input).
func parseProxy(raw string) (obj, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 65536 {
		return nil, errNode
	}
	var p obj
	if scheme, _, _ := strings.Cut(raw, "://"); scheme == "vless" || scheme == "vmess" || scheme == "trojan" || scheme == "ss" {
		if strings.ContainsAny(raw, "\r\n") {
			return nil, errNode
		}
		p = shareProxy(raw, scheme)
	} else {
		var doc struct {
			Proxies []obj `yaml:"proxies"`
		}
		d := yaml.NewDecoder(strings.NewReader(raw))
		d.KnownFields(true)
		if d.Decode(&doc) != nil || d.Decode(new(any)) != io.EOF || len(doc.Proxies) != 1 {
			return nil, errNode
		}
		p = doc.Proxies[0]
	}
	host, _ := p["server"].(string)
	port, e := strconv.Atoi(fmt.Sprint(p["port"]))
	if e != nil || port < 1 || port > 65535 || host == "" {
		return nil, errNode
	}
	if net.ParseIP(host) == nil {
		if _, e := domain(host); e != nil {
			return nil, errNode
		}
	}
	for key := range p {
		switch strings.ToLower(key) {
		case "dialer-proxy", "interface-name", "routing-mark", "certificate", "private-key", "ca", "ca-str", "plugin", "plugin-opts", "smux":
			return nil, errors.New("节点包含不支持的链式代理、插件、证书文件或高级拨号设置")
		}
	}
	str := func(key string) string { v, _ := p[key].(string); return v }
	sni := "sni"
	switch str("type") {
	case "vless", "vmess":
		if str("uuid") == "" {
			return nil, errNode
		}
		sni = "servername"
	case "trojan":
		if str("password") == "" {
			return nil, errNode
		}
	case "ss":
		if str("password") == "" || str("cipher") == "" {
			return nil, errNode
		}
	case "http", "socks5":
	default:
		return nil, errNode
	}
	if str(sni) == "" {
		other := "servername"
		if sni == other {
			other = "sni"
		}
		p[sni] = str(other)
		if str(sni) == "" {
			p[sni] = host
		}
	}
	switch str("network") {
	case "", "tcp", "grpc", "http", "h2":
	case "xhttp":
		if str("type") != "vless" {
			return nil, errNode
		}
		opts, _ := p["xhttp-opts"].(obj)
		if opts["download-settings"] != nil {
			return nil, errors.New("XHTTP 不支持单独指定下行节点，请移除 download-settings")
		}
	case "ws", "httpupgrade":
		ws, _ := p["ws-opts"].(obj)
		if ws == nil {
			ws = obj{}
		}
		headers, _ := ws["headers"].(obj)
		if headers == nil {
			headers = obj{}
		}
		present := false
		for k := range headers {
			if strings.EqualFold(k, "host") {
				present = true
			}
		}
		if !present {
			headers["Host"] = p[sni]
		}
		ws["headers"] = headers
		p["ws-opts"] = ws
	default:
		return nil, errors.New("不支持该传输方式，请使用 TCP、WS、XHTTP、HTTP、H2 或 gRPC")
	}
	p["name"] = "ACF"
	p["port"] = port
	return p, nil
}

func decode64(s string) string {
	b, e := base64.RawStdEncoding.DecodeString(strings.NewReplacer("-", "+", "_", "/").Replace(strings.TrimRight(s, "=")))
	if e != nil {
		return ""
	}
	return string(b)
}
func shareProxy(raw, scheme string) obj {
	p := obj{"type": scheme}
	var host, path, network, service string
	if scheme == "vmess" {
		payload, _, _ := strings.Cut(strings.TrimPrefix(raw, "vmess://"), "#")
		var m obj
		if json.Unmarshal([]byte(decode64(payload)), &m) != nil {
			return nil
		}
		get := func(k string) string { v, _ := m[k].(string); return v }
		p["server"], p["port"], p["uuid"] = m["add"], m["port"], m["id"]
		p["cipher"] = get("scy")
		if p["cipher"] == "" {
			p["cipher"] = "auto"
		}
		p["alterId"], _ = strconv.Atoi(fmt.Sprint(m["aid"]))
		p["tls"] = get("tls") == "tls"
		host, path, network, service = get("host"), get("path"), get("net"), get("path")
		p["servername"] = get("sni")
		if p["servername"] == "" {
			p["servername"] = host
		}
		if get("fp") != "" {
			p["client-fingerprint"] = get("fp")
		}
		if get("alpn") != "" {
			p["alpn"] = strings.Split(get("alpn"), ",")
		}
	} else {
		if scheme == "ss" {
			body, _, _ := strings.Cut(raw[5:], "#")
			if !strings.Contains(body, "@") {
				raw = "ss://" + decode64(body)
			}
		}
		u, e := url.Parse(raw)
		if e != nil || u.User == nil || u.User.Username() == "" {
			return nil
		}
		p["server"], p["port"] = u.Hostname(), u.Port()
		q := u.Query()
		if scheme == "ss" {
			if q.Has("plugin") {
				return nil
			}
			method := u.User.Username()
			password, ok := u.User.Password()
			if !ok {
				method, password, _ = strings.Cut(decode64(method), ":")
			}
			p["cipher"], p["password"] = method, password
			return p
		}
		host, path, network, service = q.Get("host"), q.Get("path"), q.Get("type"), q.Get("serviceName")
		sni := q.Get("sni")
		if sni == "" {
			sni = host
		}
		if scheme == "trojan" {
			p["password"], p["sni"] = u.User.Username(), sni
		} else {
			p["uuid"], p["servername"] = u.User.Username(), sni
			if q.Has("encryption") {
				p["encryption"] = q.Get("encryption")
			}
			if network == "xhttp" || network == "splithttp" {
				network = "xhttp"
				opts := obj{"path": path, "host": host, "mode": q.Get("mode")}
				if q.Has("extra") {
					var extra obj
					if json.Unmarshal([]byte(q.Get("extra")), &extra) != nil {
						return nil
					}
					for k, v := range extra {
						key := strings.NewReplacer("HTTP", "Http", "GRPC", "Grpc", "XMUX", "Xmux").Replace(k)
						var b strings.Builder
						for i, c := range key {
							if i != 0 && c >= 'A' && c <= 'Z' {
								b.WriteByte('-')
							}
							b.WriteRune(c)
						}
						name := strings.ToLower(b.String())
						if name == "xmux" {
							name = "reuse-settings"
						}
						opts[name] = v
					}
				}
				p["xhttp-opts"] = opts
			}
			p["tls"] = q.Get("security") == "tls" || q.Get("security") == "reality"
			if q.Get("security") == "reality" {
				p["reality-opts"] = obj{"public-key": q.Get("pbk"), "short-id": q.Get("sid")}
			}
			if q.Has("flow") {
				p["flow"] = q.Get("flow")
			}
		}
		if q.Has("fp") {
			p["client-fingerprint"] = q.Get("fp")
		}
		if q.Has("alpn") {
			p["alpn"] = strings.Split(q.Get("alpn"), ",")
		}
		if q.Get("allowInsecure") == "1" || q.Get("insecure") == "1" {
			p["skip-cert-verify"] = true
		}
	}
	p["network"] = network
	switch network {
	case "ws", "httpupgrade":
		ws := obj{"path": path}
		if host != "" {
			ws["headers"] = obj{"Host": host}
		}
		if network == "httpupgrade" {
			p["network"] = "ws"
			ws["v2ray-http-upgrade"] = true
		}
		p["ws-opts"] = ws
	case "grpc":
		p["grpc-opts"] = obj{"grpc-service-name": service}
	case "h2":
		p["h2-opts"] = obj{"path": path, "host": []string{host}}
	case "http":
		p["http-opts"] = obj{"path": []string{path}, "headers": obj{"Host": []string{host}}}
	}
	return p
}
