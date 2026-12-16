package main

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"golang.org/x/crypto/argon2"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type obj = map[string]any
type writer = http.ResponseWriter
type request = *http.Request

func send(w writer, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
func fail(w writer, status int, e any) { w.WriteHeader(status); send(w, obj{"error": toString(e)}) }
func toString(v any) string {
	if e, ok := v.(error); ok {
		return e.Error()
	}
	return v.(string)
}
func decode(w writer, r request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		fail(w, 400, "输入不完整或字段类型错误")
		return false
	}
	return true
}
func match(ip string, ranges []string) bool {
	addr, e := netip.ParseAddr(ip)
	if e != nil {
		return false
	}
	for _, v := range ranges {
		if p, e := prefix(v); e == nil && p.Contains(addr.Unmap()) {
			return true
		}
	}
	return false
}
func (a *App) client(r request) (string, bool) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	secure := r.TLS != nil
	if match(ip, a.cfg.Auth.Proxies) {
		secure = secure || r.Header.Get("X-Forwarded-Proto") == "https"
		chain := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
		for i := len(chain) - 1; i >= 0 && match(ip, a.cfg.Auth.Proxies); i-- {
			ip = strings.TrimSpace(chain[i])
		}
	}
	return ip, secure
}
func (a *App) session(r request) string {
	cookie, e := r.Cookie("acf_session")
	if e != nil {
		return ""
	}
	id := digest([]byte(cookie.Value))
	var user string
	a.db.QueryRow("SELECT user FROM admin,sessions WHERE sessions.id=? AND expires>? AND created>?", id, time.Now().Unix(), time.Now().Add(-a.ttl()).Unix()).Scan(&user)
	return user
}
func (a *App) ttl() time.Duration { ttl, _ := time.ParseDuration(a.cfg.Auth.TTL); return ttl }
func password(p, s string) []byte { return argon2.IDKey([]byte(p), []byte(s), 2, 64*1024, 2, 32) }
func (a *App) protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w writer, r request) {
		ip, _ := a.client(r)
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; style-src 'self' 'unsafe-inline'; img-src 'self' data:")
		h.Set("Cache-Control", "no-store")
		if r.URL.Path == "/healthz" {
			send(w, obj{"ok": true})
			return
		}
		if len(a.cfg.Auth.Allow) > 0 && !match(ip, a.cfg.Auth.Allow) {
			fail(w, 403, "来源 IP 无权访问")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if r.Method != "GET" {
				u, e := url.Parse(r.Header.Get("Origin"))
				if r.Header.Get("X-Auto-CFDNS") != "1" || e != nil || (r.Header.Get("Origin") != "" && !strings.EqualFold(u.Host, r.Host)) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
					fail(w, 403, "请通过管理页面操作")
					return
				}
			}
			switch r.URL.Path {
			case "/api/auth/status", "/api/auth/setup", "/api/auth/login":
			default:
				if a.session(r) == "" {
					fail(w, 401, "请重新登录")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

type attempt struct {
	start time.Time
	count int
}

func (a *App) authRoutes(m *http.ServeMux) {
	attempts := map[string]attempt{}
	m.HandleFunc("GET /api/auth/status", func(w writer, r request) {
		var n int
		if e := a.db.QueryRow("SELECT count(*) FROM admin").Scan(&n); e != nil {
			fail(w, 500, "账户数据不可用")
			return
		}
		send(w, obj{"setup": n == 0, "token": n == 0 && a.token != "", "user": a.session(r)})
	})
	for _, action := range []string{"setup", "login", "logout", "password"} {
		m.HandleFunc("POST /api/auth/"+action, func(w writer, r request) {
			a.authMu.Lock()
			defer a.authMu.Unlock()
			ip, secure := a.client(r)
			cookie := &http.Cookie{Name: "acf_session", Path: "/", MaxAge: -1, HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode}
			if action == "logout" {
				if old, e := r.Cookie(cookie.Name); e == nil {
					a.db.Exec("DELETE FROM sessions WHERE id=?", digest([]byte(old.Value)))
				}
				http.SetCookie(w, cookie)
				send(w, obj{"ok": true})
				return
			}
			var form struct{ User, Password, Current, Token string }
			if !decode(w, r, &form) {
				return
			}
			now := time.Now()
			for k, v := range attempts {
				if now.Sub(v.start) > time.Minute {
					delete(attempts, k)
				}
			}
			recent := attempts[ip]
			if recent.count >= 8 {
				fail(w, 429, "尝试过于频繁，请稍后重试")
				return
			}
			if recent.count == 0 {
				recent.start = now
			}
			recent.count++
			attempts[ip] = recent
			var user, salt string
			var hash []byte
			err := a.db.QueryRow("SELECT user,salt,hash FROM admin").Scan(&user, &salt, &hash)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				fail(w, 500, "读取账户失败")
				return
			}
			if action == "setup" {
				if err == nil || a.token != "" && subtle.ConstantTimeCompare([]byte(form.Token), []byte(a.token)) != 1 {
					fail(w, 403, "已初始化或初始化码无效")
					return
				}
			} else {
				p := form.Password
				if action == "password" {
					p = form.Current
				}
				if err != nil || subtle.ConstantTimeCompare(hash, password(p, salt)) != 1 || action == "login" && form.User != user {
					a.log("warn", "", "登录或密码验证失败")
					fail(w, 401, "账户或密码错误")
					return
				}
			}
			if action != "login" {
				user = strings.TrimSpace(form.User)
				if user == "" || len(user) > 64 || len([]rune(form.Password)) < 10 || len(form.Password) > 256 {
					fail(w, 400, "请输入管理员账户及至少 10 位的密码")
					return
				}
				salt = randomID()
				hash = password(form.Password, salt)
				tx, e := a.db.Begin()
				if e != nil {
					fail(w, 500, "写入账户失败")
					return
				}
				defer tx.Rollback()
				q := "INSERT INTO admin VALUES(1,?,?,?)"
				if action == "password" {
					q = "UPDATE admin SET user=?,salt=?,hash=? WHERE id=1"
				}
				_, e = tx.Exec(q, user, salt, hash)
				if e == nil {
					_, e = tx.Exec("DELETE FROM sessions")
				}
				if e != nil || tx.Commit() != nil {
					fail(w, 500, "账户保存失败")
					return
				}
				os.Remove(filepath.Join(a.dir, "setup-token"))
				a.log("info", "", "管理员账户已更新，旧会话已撤销")
			}
			cookie.Value = randomID()
			cookie.MaxAge = int(a.ttl().Seconds())
			_, err = a.db.Exec("INSERT INTO sessions VALUES(?,?,?)", digest([]byte(cookie.Value)), now.Add(a.ttl()).Unix(), now.Unix())
			if err != nil {
				fail(w, 500, "会话创建失败")
				return
			}
			delete(attempts, ip)
			http.SetCookie(w, cookie)
			send(w, obj{"user": user})
		})
	}
}
