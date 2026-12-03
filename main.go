package main

import (
	"log"
	"os"
	"path/filepath"

	"stand-reminder/internal/app"
	"stand-reminder/internal/deeplink"
	"stand-reminder/internal/desktop"
	"stand-reminder/internal/ipc"
	"stand-reminder/internal/protocol"
	"stand-reminder/internal/tray"
)

// CurrentVersion can be overridden by the release build linker.
var CurrentVersion = "v0.8.0"

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	if action, ok := protocol.ParseActionArg(os.Args[1:]); ok {
		if err := deeplink.ForwardAction(action); err != nil {
			log.Printf("deeplink action %q failed: %v", action, err)
		}
		return
	}

	// A second launch must not start another reminder engine over the same
	// database. Hand the request to the running instance and exit.
	if !desktop.AcquireSingleInstance() {
		if err := deeplink.ForwardAction("open"); err != nil {
			log.Printf("failed to raise the running instance: %v", err)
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

	go func() {
		log.Printf("desktop IPC ready on local named pipe")
		if err := ipc.Listen(application); err != nil {
			log.Fatalf("desktop IPC failed: %v", err)
		}
	}()

	application.SetControlCenterURL(protocol.OpenURL)
	go func() {
		if err := application.EnsureNotificationShortcut(); err != nil {
			log.Printf("notification shortcut registration: %v", err)
		}
	}()
	go func() {
		if err := application.NotifyStarted(); err != nil {
			log.Printf("failed to send startup notification: %v", err)
		}
	}()

	if err := tray.Run(application.Locale, func() tray.StateInfo {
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
	if err := desktop.Close(); err != nil {
		log.Printf("closing control center: %v", err)
	}
	application.Shutdown()
	log.Println("shutdown complete")
}
