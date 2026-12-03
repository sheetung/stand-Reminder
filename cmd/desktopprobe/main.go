//go:build windows

// desktopprobe checks that the control center can open, close and reopen.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"stand-reminder/internal/desktop"
)

const (
	openTimeout  = 15 * time.Second
	closeTimeout = 5 * time.Second
)

func main() {
	if err := probe(); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("OK: WebView2 opened, reused its window, closed and reopened")
}

func probe() error {
	painted := make(chan string, 2)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<!doctype html><title>Stand Reminder probe</title><h1>WebView2 OK</h1><script>
		requestAnimationFrame(() => requestAnimationFrame(() => {
		  if (!document.hidden && innerWidth > 0 && innerHeight > 0)
		    fetch('/frame' + location.search, {method:'POST'});
		}));</script>`)
	})
	mux.HandleFunc("POST /frame", func(w http.ResponseWriter, r *http.Request) {
		select {
		case painted <- r.URL.Query().Get("open"):
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	probeURL := server.URL + "/?open=first"
	first := desktop.Open(probeURL)
	if err := waitReady(first); err != nil {
		return fmt.Errorf("open window: %w", err)
	}
	if desktop.Open(probeURL) != first {
		return fmt.Errorf("opening again while active did not reuse the window")
	}
	if err := waitFrame(painted, "first"); err != nil {
		return err
	}
	if err := closeWindow(first); err != nil {
		return fmt.Errorf("close window: %w", err)
	}

	second := desktop.Open(server.URL + "/?open=second")
	if second == first {
		return fmt.Errorf("reopening returned the closed window")
	}
	if err := waitReady(second); err != nil {
		return fmt.Errorf("reopen window: %w", err)
	}
	if err := waitFrame(painted, "second"); err != nil {
		return err
	}
	if err := closeWindow(second); err != nil {
		return fmt.Errorf("close reopened window: %w", err)
	}
	return nil
}

func waitFrame(frames <-chan string, want string) error {
	select {
	case got := <-frames:
		if got != want {
			return fmt.Errorf("unexpected frame from %q, want %q", got, want)
		}
		return nil
	case <-time.After(openTimeout):
		return fmt.Errorf("%s window: no visible page frame within %s", want, openTimeout)
	}
}

func waitReady(window *desktop.Window) error {
	ctx, cancel := context.WithTimeout(context.Background(), openTimeout)
	defer cancel()
	return window.WaitReady(ctx)
}

func closeWindow(window *desktop.Window) error {
	select {
	case <-window.Close():
		return nil
	case <-time.After(closeTimeout):
		return context.DeadlineExceeded
	}
}
