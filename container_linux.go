package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

const serviceID = 10001

// Only operate on the fixed Docker mount, before parsing any application data.
// Keep the directory descriptor open through the changes. Never walk its contents.
func prepareMount() error {
	dir, err := os.OpenFile("/data", os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	if _, err = dir.Readdirnames(1); err == nil {
		return nil // Existing data, including a hidden file, stays untouched.
	} else if !errors.Is(err, io.EOF) {
		return err
	}
	info, err := dir.Stat()
	if err != nil {
		return err
	}
	st := info.Sys().(*syscall.Stat_t)
	if st.Uid != serviceID || st.Gid != serviceID {
		if err = dir.Chown(serviceID, serviceID); err != nil {
			return fmt.Errorf("无法初始化空挂载目录 /data，请检查挂载和共享文件夹权限: %w", err)
		}
	}
	if info.Mode().Perm()&0700 != 0700 {
		return dir.Chmod(info.Mode().Perm() | 0700)
	}
	return nil
}

// Re-exec without root or supplementary groups before opening config, DB or HTTP.
// A user override in Compose skips ownership changes and keeps the requested UID.
func startContainer() error {
	if os.Geteuid() != 0 {
		return nil
	}
	if err := prepareMount(); err != nil {
		return err
	}
	if err := syscall.Setgroups(nil); err != nil {
		return err
	}
	if err := syscall.Setgid(serviceID); err != nil {
		return err
	}
	if err := syscall.Setuid(serviceID); err != nil {
		return err
	}
	if os.Geteuid() != serviceID || os.Getegid() != serviceID {
		return errors.New("无法切换至容器普通用户，停止启动")
	}
	return syscall.Exec("/opt/autocfdns/autocfdns", os.Args, os.Environ())
}
