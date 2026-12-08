// Command ui is a local ONVIF developer program.
// It is a separate module from the library and it is not a library example.
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8787", "loopback listen address")
	saved := flag.String("saved", defaultSavedPath(), "file that keeps the last search results and login (mode 0600); empty saves nothing")
	flag.Parse()

	listen, err := parseLoopback(*addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ui: %v\n", err)
		os.Exit(1)
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ui: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("http://%s\n", ln.Addr().String())

	a := newApp()
	a.savedPath = *saved
	server := &http.Server{
		Handler:           a.handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	// On Ctrl+C or SIGTERM the event pull point is unsubscribed before
	// the program exits.
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		<-stop.Done()
		a.close()
		ctx, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = server.Shutdown(ctx)
	}()

	err = server.Serve(ln)
	if err != nil && err != http.ErrServerClosed {
		a.close()
		fmt.Fprintf(os.Stderr, "ui: %v\n", err)
		os.Exit(1)
	}
	// Serve returned because Shutdown started. Wait for the unsubscribe.
	<-closed
}
