package main

import (
	"context"
	"net/netip"
	"os"
	"testing"
	"time"
)

// Set these only in an isolated integration environment. No live writes in CI.
func TestLiveDNS(t *testing.T) {
	for _, c := range []Card{
		{Provider: "cloudflare", Token: os.Getenv("ACF_CF_TOKEN"), Domains: []string{os.Getenv("ACF_CF_NAME")}, TTL: "auto"},
		{Provider: "aliyun", Key: os.Getenv("ACF_ALI_KEY"), Secret: os.Getenv("ACF_ALI_SECRET"), Domains: []string{os.Getenv("ACF_ALI_NAME")}, Line: "default", TTL: "auto"},
	} {
		t.Run(c.Provider, func(t *testing.T) {
			if c.Domains[0] == "" {
				t.Skip("no integration domain")
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			d, err := connect(ctx, c, c.Domains[0])
			if err != nil {
				t.Fatal(err)
			}
			old, err := d.list(ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Log("matched records", len(old))
			if ip := os.Getenv("ACF_SYNC_IP"); ip != "" {
				if v, err := netip.ParseAddr(ip); err != nil || !public(v) {
					t.Fatal("invalid test IP")
				}
				var change Change
				if err = d.sync(ctx, ip, &change, func() error { return nil }); err != nil {
					t.Fatal(err)
				}
				t.Log("confirmed", ip, "changed", change.Changed, "cleaned", len(change.Deleted))
			}
		})
	}
}

func TestContainerPing(t *testing.T) {
	ip := os.Getenv("ACF_PING_TEST")
	if ip == "" {
		t.Skip("container only")
	}
	p, err := measure(t.Context(), ip)
	t.Logf("sent=%d received=%d loss=%.0f%% latency=%.1fms", p.Sent, p.Received, p.Loss, p.Latency)
	if err != nil || p.Sent != 20 || p.Received == 0 {
		t.Fatal(err, p)
	}
}

// Requires a private node file and local core. Never runs DNS updates.
func TestLiveNode(t *testing.T) {
	path := os.Getenv("ACF_TEST_NODE")
	if path == "" {
		t.Skip("set ACF_TEST_NODE and ACF_TEST_MIHOMO")
	}
	data, e := os.ReadFile(path)
	if e != nil {
		t.Fatal("cannot read node file")
	}
	a := testApp(t)
	a.cfg.Mode = "node"
	a.cfg.Node.Proxy = string(data)
	proxy, e := parseProxy(a.cfg.Node.Proxy)
	if e != nil {
		t.Fatal(e)
	}
	f, e := os.Open(os.Getenv("ACF_TEST_MIHOMO"))
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	tag, e := a.installCore(t.Context(), f)
	if e != nil {
		t.Fatal(e)
	}
	ip := proxy["server"].(string)
	p, e := a.checkNode(t.Context(), ip)
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("mihomo %s, 204 success %d/%d, mean %.2fms", tag, p.Received, p.Sent, p.Latency)
	if p.Received == 0 {
		t.Fatal("no 204 responses")
	}
	client, stop, e := a.startNode(t.Context(), proxy, ip)
	if e != nil {
		t.Fatal(e)
	}
	defer stop()
	speed := downloadFile(t.Context(), client, "https://speed.cloudflare.com/__down?bytes=3000000", 5*time.Second, func(float64) {}).Speed
	t.Logf("download %.3f MB/s", speed)
	if speed <= 0 {
		t.Fatal("no download")
	}
}
