package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

var version = "dev"

func dataError(err error) error {
	if errors.Is(err, syscall.EROFS) {
		return fmt.Errorf("%w。数据目录为只读，请检查文件系统和挂载参数，确保数据目录可写", err)
	}
	if errors.Is(err, os.ErrPermission) {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) && filepath.Base(pathErr.Path) == ".lock" {
			if info, statErr := os.Lstat(pathErr.Path); statErr == nil && info.Mode().IsRegular() {
				return fmt.Errorf("%w。当前 UID:GID 为 %d:%d，无法读写已有的 .lock，请停服后检查该文件和数据目录的归属及权限", err, os.Geteuid(), os.Getegid())
			}
		}
		return fmt.Errorf("%w。当前 UID:GID 为 %d:%d，请检查数据目录和已有文件的访问权限。使用 Docker 时，请在宿主机准备可写的挂载目录，详见 README 的「挂载宿主机目录」", err, os.Geteuid(), os.Getegid())
	}
	return err
}

func main() {
	syscall.Umask(0077)
	if os.Getenv("ACF_CONTAINER") == "1" {
		must(dataError(startContainer()))
	}
	dir := flag.String("data", "data", "数据目录")
	token := flag.Bool("setup-token", false, "读取首次初始化码")
	check := flag.Bool("check", false, "校验配置后退出")
	reset := flag.Bool("reset-admin", false, "清空管理员及会话")
	backup := flag.Bool("backup", false, "创建配置与数据库备份")
	ver := flag.Bool("version", false, "显示版本")
	core := flag.String("install-mihomo", "", "安装 mihomo，填 github 或本地官方内核路径")
	flag.Parse()
	if *ver {
		fmt.Println(version)
		return
	}
	root, e := filepath.Abs(*dir)
	must(e)
	must(dataError(os.MkdirAll(root, 0700)))
	file := filepath.Join(root, "config.yaml")
	if *token {
		b, e := os.ReadFile(filepath.Join(root, "setup-token"))
		must(e)
		fmt.Print(string(b))
		return
	}
	if *check {
		_, _, e := readConfig(file)
		must(e)
		fmt.Println("配置有效")
		return
	}
	lock, e := os.OpenFile(filepath.Join(root, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	must(dataError(e))
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			log.Fatal("数据目录已被占用，请检查是否有其他实例正在使用该目录")
		}
		log.Fatalf("无法锁定 %s，%v", lock.Name(), err)
	}
	if *core != "" {
		var src *os.File
		app := App{dir: root}
		var tag string
		if *core == "github" {
			tag, e = app.installCore(context.Background(), nil)
		} else {
			src, e = os.Open(*core)
			must(e)
			defer src.Close()
			tag, e = app.installCore(context.Background(), src)
		}
		must(e)
		fmt.Println("mihomo", tag)
		return
	}
	if _, e := os.Stat(file); os.IsNotExist(e) {
		cfg := defaults()
		if addr := os.Getenv("ACF_INITIAL_LISTEN"); addr != "" {
			cfg.Server.Listen = addr
		}
		b, e := marshalConfig(cfg, nil)
		must(e)
		must(dataError(writeFile(file, b)))
	}
	must(dataError(os.Chmod(file, 0600)))
	for _, p := range []string{".acf-task-*", ".save-*"} {
		paths, _ := filepath.Glob(filepath.Join(root, p))
		for _, f := range paths {
			if info, e := os.Lstat(f); e == nil && ((p == ".acf-task-*" && info.IsDir()) || (p == ".save-*" && info.Mode().IsRegular())) {
				os.RemoveAll(f)
			}
		}
	}
	exe, e := os.Executable()
	must(e)
	a, e := openApp(root, filepath.Join(filepath.Dir(exe), "cfst"))
	must(dataError(e))
	if *reset {
		_, e = a.db.Exec("DELETE FROM admin; DELETE FROM sessions")
		must(e)
		a.db.Close()
		return
	}
	if *backup {
		p := filepath.Join(root, "backups", time.Now().Format("20060102-150405.000"))
		must(os.MkdirAll(p, 0700))
		b, e := os.ReadFile(file)
		must(e)
		must(writeFile(filepath.Join(p, "config.yaml"), b))
		_, e = a.db.Exec("VACUUM INTO ?", filepath.Join(p, "autocfdns.db"))
		must(e)
		a.db.Close()
		fmt.Println(p)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, ReadTimeout: 30 * time.Second}
	if a.cfg.Server.Web {
		addr := a.cfg.Server.Listen
		host, _, _ := net.SplitHostPort(addr)
		var n int
		must(a.db.QueryRow("SELECT COUNT(*) FROM admin").Scan(&n))
		if n == 0 && !net.ParseIP(host).IsLoopback() {
			a.token = randomID()
			must(writeFile(filepath.Join(root, "setup-token"), []byte(a.token+"\n")))
			log.Printf("首次登录需从 %s/setup-token 读取初始化码", root)
		}
		l, e := net.Listen("tcp4", addr)
		must(e)
		// Stop SSE, DNS previews and endpoint probes on shutdown.
		server.BaseContext = func(net.Listener) context.Context { return ctx }
		server.Handler = a.routes()
		go func() {
			if e := server.Serve(l); e != http.ErrServerClosed {
				log.Fatal(e)
			}
		}()
		log.Printf("Auto-CFDNS %s listening on %s", version, addr)
	}
	a.log("info", "", "服务已启动 "+version)
	go a.schedule(ctx)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	restart := false
	for {
		select {
		case sig := <-signals:
			if sig == syscall.SIGHUP {
				if _, _, e = readConfig(file); e != nil {
					a.log("error", "", e.Error())
					continue
				}
				restart = true
			}
		case <-a.restart:
			restart = true
		}
		break
	}
	a.mu.Lock()
	a.stopping = true
	a.mu.Unlock()
	cancel()
	a.wg.Wait()
	a.log("info", "", "服务正在退出")
	timeout, stop := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer stop()
	server.Shutdown(timeout)
	server.Close()
	a.db.Close()
	if restart {
		must(syscall.Exec(exe, os.Args, os.Environ()))
	}
}
func must(e error) {
	if e != nil {
		log.Fatal(e)
	}
}
