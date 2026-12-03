//go:build windows

// desktopprobe checks that the control center can open, close and reopen.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"stand-reminder/internal/desktop"
)

const (
	probeURL     = "about:blank"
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
	first := desktop.Open(probeURL)
	if err := waitReady(first); err != nil {
		return fmt.Errorf("open window: %w", err)
	}
	if desktop.Open(probeURL) != first {
		return fmt.Errorf("opening again while active did not reuse the window")
	}
	if err := closeWindow(first); err != nil {
		return fmt.Errorf("close window: %w", err)
	}

	second := desktop.Open(probeURL)
	if second == first {
		return fmt.Errorf("reopening returned the closed window")
	}
	if err := waitReady(second); err != nil {
		return fmt.Errorf("reopen window: %w", err)
	}
	if err := closeWindow(second); err != nil {
		return fmt.Errorf("close reopened window: %w", err)
	}
	return nil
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
