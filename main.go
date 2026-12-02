package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"stand-reminder/internal/app"
	"stand-reminder/internal/deeplink"
	"stand-reminder/internal/tray"
	webui "stand-reminder/internal/web"
)

const (
	webAddress = "127.0.0.1:47831"
	// CurrentVersion is the application version
	// This is compared with the latest GitHub release to check for updates
	CurrentVersion = "v0.7.9"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	if action, ok := deeplink.ParseActionArg(os.Args[1:]); ok {
		if err := deeplink.ForwardAction("http://"+webAddress, action); err != nil {
			log.Printf("deeplink action %q failed: %v", action, err)
		}
		return
	}

	if err := deeplink.RegisterCurrentExecutable(); err != nil {
		log.Printf("failed to register deeplink handler: %v", err)
	}

	configDir, err := os.UserConfigDir()
	if err != nil {
		log.Fatalf("failed to get config directory: %v", err)
	}
	appDir := filepath.Join(configDir, "Stand Reminder")
	dbPath := filepath.Join(appDir, "stand-reminder.db")
	// STAND_REMINDER_DB overrides the database location; used by tests and
	// smoke runs so they never touch the user's real data.
	if override := os.Getenv("STAND_REMINDER_DB"); override != "" {
		dbPath = override
		log.Printf("using database override: %s", override)
	}

	application, err := app.New(dbPath, CurrentVersion)
	if err != nil {
		log.Fatalf("failed to start app: %v", err)
	}

	go application.Run()
	go application.ConsumeEvents()

	server := &http.Server{Addr: webAddress, Handler: webui.NewServer(application).Handler()}
	go func() {
		log.Printf("web console ready: http://%s", webAddress)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("web server failed: %v", err)
		}
	}()

	controlCenterURL := "http://" + webAddress
	application.SetControlCenterURL(controlCenterURL)
	go func() {
		if err := application.NotifyStarted(controlCenterURL); err != nil {
			log.Printf("failed to send startup notification: %v", err)
		}
	}()

	if err := tray.Run(controlCenterURL, application.Locale, func() tray.StateInfo {
		s := application.Snapshot()
		return tray.StateInfo{
			Status:             s.Status,
			IdleSeconds:        s.IdleSeconds,
			AccumulatedSeconds: s.AccumulatedSeconds,
			RemainingSeconds:   s.RemainingSeconds,
			OnBreak:            s.OnBreak,
			Paused:             s.Paused,
		}
	}); err != nil {
		log.Printf("tray exited with error: %v", err)
	}

	// Graceful shutdown
	log.Println("shutting down...")
	application.Shutdown()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("web server shutdown: %v", err)
	}
	log.Println("shutdown complete")
}
