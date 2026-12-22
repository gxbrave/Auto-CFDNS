package main

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const pinnedVersion = "v1.19.35"
const coreLimit = 100 << 20

var coreHashes = map[string][2]string{
	"amd64": {"798912cbd19709af3851cfa774870c60750f6475d78dbf3379b56c68cd81ed6f", "ca4825ba317d5c3bdc0822e64216c0f103fa58e4d80e1b2ee38f4e6f073526d4"},
	"arm64": {"c905e5b269be631c0b0335ea23e26693d168f01ffc6bedcd818f6e7fa86fcf94", "482a2c247334e892356598d956d492067d100cc7cc874145b0e0c96e4529db13"},
}
var versionPattern = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

func coreAsset(tag string) string {
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch += "-compatible"
	}
	return "mihomo-linux-" + arch + "-" + tag + ".gz"
}
func getRelease(ctx context.Context, address string) (io.ReadCloser, error) {
	req, e := http.NewRequestWithContext(ctx, "GET", address, nil)
	if e != nil {
		return nil, e
	}
	res, e := http.DefaultClient.Do(req)
	if e != nil {
		return nil, errors.New("连接 GitHub 失败，请检查网络或手动上传内核")
	}
	if res.StatusCode != 200 || res.Request.URL.Scheme != "https" {
		res.Body.Close()
		return nil, fmt.Errorf("GitHub 请求失败（HTTP %d），请稍后重试或手动上传", res.StatusCode)
	}
	return res.Body, nil
}
func latestCore(ctx context.Context) (string, string, error) {
	r, e := getRelease(ctx, "https://api.github.com/repos/MetaCubeX/mihomo/releases/latest")
	if e != nil {
		return "", "", e
	}
	defer r.Close()
	var v struct {
		Tag    string `json:"tag_name"`
		Assets []struct{ Name, Digest string }
	}
	if json.NewDecoder(io.LimitReader(r, 4<<20)).Decode(&v) == nil && versionPattern.MatchString(v.Tag) {
		for _, asset := range v.Assets {
			if asset.Name == coreAsset(v.Tag) && strings.HasPrefix(asset.Digest, "sha256:") && len(asset.Digest) == 71 {
				return v.Tag, asset.Digest[7:], nil
			}
		}
	}
	return "", "", errors.New("未找到当前架构的 mihomo 稳定版或官方校验值")
}
func (a *App) corePath() string { return filepath.Join(a.dir, "mihomo") }
func coreVersion(ctx context.Context, path string) string {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-v")
	cmd.Env = []string{"HOME=" + filepath.Dir(path)}
	b, e := cmd.Output()
	fields := strings.Fields(string(b))
	if e != nil || len(fields) < 5 || fields[0] != "Mihomo" || !versionPattern.MatchString(fields[2]) || fields[3] != "linux" || fields[4] != runtime.GOARCH {
		return ""
	}
	return fields[2]
}

func (a *App) installCore(ctx context.Context, src io.Reader) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	hashes, ok := coreHashes[runtime.GOARCH]
	if !ok || runtime.GOOS != "linux" {
		return "", errors.New("仅支持 Linux AMD64 / ARM64")
	}
	tag, expected := pinnedVersion, hashes[0]
	online := src == nil
	if online {
		var e error
		tag, expected, e = latestCore(ctx)
		if e != nil {
			return "", e
		}
		file, e := getRelease(ctx, "https://github.com/MetaCubeX/mihomo/releases/download/"+tag+"/"+coreAsset(tag))
		if e != nil {
			return "", e
		}
		defer file.Close()
		src = file
	}
	// Verify the original asset before unpacking it or executing any code.
	tmp, e := os.CreateTemp(a.dir, ".save-*")
	if e != nil {
		return "", e
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(src, coreLimit+1))
	if e != nil || n > coreLimit || n == 0 {
		return "", errors.New("内核上传或下载不完整，文件应小于 100 MiB")
	}
	actual := fmt.Sprintf("%x", h.Sum(nil))
	raw := actual == hashes[1] && tag == pinnedVersion
	if !raw && actual != expected {
		var magic [2]byte
		tmp.ReadAt(magic[:], 0)
		if !online && magic == [2]byte{0x1f, 0x8b} {
			tag, expected, e = latestCore(ctx)
		}
		if e != nil || actual != expected {
			return "", errors.New("内核 SHA-256 校验失败，请选择当前架构的官方稳定版 .gz 文件")
		}
	}
	if _, e = tmp.Seek(0, 0); e != nil {
		return "", e
	}
	var payload io.Reader = tmp
	if !raw {
		z, e := gzip.NewReader(tmp)
		if e != nil {
			return "", errors.New("内核压缩包无效")
		}
		defer z.Close()
		payload = z
	}
	bin, e := os.CreateTemp(a.dir, ".save-*")
	if e != nil {
		return "", e
	}
	defer os.Remove(bin.Name())
	n, e = io.Copy(bin, io.LimitReader(payload, coreLimit+1))
	if e == nil {
		e = bin.Chmod(0700)
	}
	if e == nil {
		e = bin.Sync()
	}
	closeErr := bin.Close()
	if e != nil || closeErr != nil || n > coreLimit {
		return "", errors.New("无法解压或保存内核，请检查数据目录空间和权限")
	}
	if coreVersion(ctx, bin.Name()) != tag {
		return "", errors.New("内核版本或架构异常，请确认数据目录允许执行文件")
	}
	if e = os.Rename(bin.Name(), a.corePath()); e != nil {
		return "", e
	}
	return tag, nil
}

func (a *App) coreRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/mihomo", func(w writer, r request) {
		send(w, obj{"version": coreVersion(r.Context(), a.corePath()), "arch": runtime.GOARCH, "asset": coreAsset(pinnedVersion), "pinned": pinnedVersion})
	})
	for _, action := range []string{"upload", "update"} {
		m.HandleFunc("POST /api/mihomo/"+action, func(w writer, r request) {
			if !a.coreMu.TryLock() {
				fail(w, 409, "内核正在使用或更新中，请稍后再试")
				return
			}
			defer a.coreMu.Unlock()
			var src io.Reader
			if action == "upload" {
				http.NewResponseController(w).SetReadDeadline(time.Now().Add(3 * time.Minute))
				src = http.MaxBytesReader(w, r.Body, coreLimit)
			}
			tag, e := a.installCore(r.Context(), src)
			if e != nil {
				fail(w, 400, e)
				return
			}
			a.log("info", "", "mihomo 已安装 "+tag)
			send(w, obj{"version": tag})
		})
	}
}
