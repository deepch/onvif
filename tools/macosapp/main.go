// Command onvif is the macOS app entry. It starts the camera program on
// 127.0.0.1:8787 and opens that page. Quit from the Dock stops the program.
// The command-line build does not open a browser by itself.
package main

import (
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	bin := filepath.Join(filepath.Dir(exe), "onvif-ui")
	cmd := exec.Command(bin, "-addr", "127.0.0.1:8787")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		_ = openPage()
		os.Exit(1)
	}

	opened := make(chan struct{})
	go func() {
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			conn, err := net.DialTimeout("tcp", "127.0.0.1:8787", 200*time.Millisecond)
			if err == nil {
				conn.Close()
				_ = openPage()
				close(opened)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		if cmd.Process != nil {
			_ = cmd.Process.Signal(syscall.SIGTERM)
		}
	}()
	started := time.Now()
	_ = cmd.Wait()
	// The page was already open, or this launch found the program already
	// running and its own copy exited at once. Do not open the page again
	// when the user quits a long run.
	if time.Since(started) > 2*time.Second {
		return
	}
	select {
	case <-opened:
	default:
		conn, err := net.DialTimeout("tcp", "127.0.0.1:8787", 300*time.Millisecond)
		if err == nil {
			conn.Close()
			_ = openPage()
		}
	}
}

func openPage() error {
	return exec.Command("open", "http://127.0.0.1:8787").Start()
}
