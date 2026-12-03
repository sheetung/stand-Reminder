//go:build windows

package ipc

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"stand-reminder/internal/app"
	"stand-reminder/internal/config"
	webui "stand-reminder/internal/web"
)

func TestDesktopPipeRequestsAndActions(t *testing.T) {
	t.Setenv("STAND_REMINDER_PIPE", `\\.\pipe\StandReminder-Test-`+strings.ReplaceAll(t.Name(), "/", "-")+time.Now().Format("150405.000000000"))
	application, err := app.New(filepath.Join(t.TempDir(), "desktop-ipc.db"), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer application.Shutdown()
	go func() { _ = Listen(application) }()

	client := connectForTest(t)
	status := requestForTest(t, client, webui.Request{Method: "GET", Path: "/api/status"})
	if status.Status != 200 {
		t.Fatalf("status request: %s", status.Body)
	}
	stats := requestForTest(t, client, webui.Request{Method: "GET", Path: "/api/stats?range=today"})
	if stats.Status != 200 {
		t.Fatalf("stats request: %s", stats.Body)
	}
	locale := requestForTest(t, client, webui.Request{Method: "GET", Path: "/locales/zh.json"})
	if locale.Status != 200 || len(locale.Body) == 0 || locale.Body[0] != '{' {
		t.Fatalf("locale must be returned as a JSON object, got: %.80s", locale.Body)
	}
	if err := SendAction("pause"); err != nil {
		t.Fatal(err)
	}
	if !application.Snapshot().Paused {
		t.Fatal("pipe pause action did not update the application")
	}
	if err := SendAction("resume"); err != nil {
		t.Fatal(err)
	}
	if application.Snapshot().Paused {
		t.Fatal("pipe resume action did not update the application")
	}
	cfg := config.Default()
	cfg.RemindAfterMinutes = 37
	cfg.Theme = "light"
	saved := requestForTest(t, client, webui.Request{Method: "POST", Path: "/api/config", Body: mustJSON(cfg)})
	if saved.Status != 200 || application.Snapshot().Theme != "light" || application.Snapshot().RemindAfterMinutes != 37 {
		t.Fatalf("pipe settings save failed: %s", saved.Body)
	}
	if err := SendAction("break"); err != nil {
		t.Fatal(err)
	}
	if !application.Snapshot().OnBreak {
		t.Fatal("pipe break action did not update the application")
	}
	if err := SendAction("snooze"); err != nil {
		t.Fatal(err)
	}
	missing := requestForTest(t, client, webui.Request{Method: "GET", Path: "/"})
	if missing.Status != 404 {
		t.Fatalf("browser page route must not exist: %s", missing.Body)
	}
}

type testClient struct {
	*os.File
	reader *bufio.Reader
}

func connectForTest(t *testing.T) *testClient {
	t.Helper()
	var client *os.File
	var err error
	for range 30 {
		client, err = openPipe()
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return &testClient{File: client, reader: bufio.NewReader(client)}
}

func requestForTest(t *testing.T, client *testClient, request webui.Request) webui.Response {
	t.Helper()
	if err := json.NewEncoder(client).Encode(request); err != nil {
		t.Fatal(err)
	}
	var response webui.Response
	if err := json.NewDecoder(client.reader).Decode(&response); err != nil {
		t.Fatal(err)
	}
	return response
}
