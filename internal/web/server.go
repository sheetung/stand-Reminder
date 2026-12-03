// Package web contains the control-center frontend and its desktop RPC API.
// The UI is embedded in the Tauri executable; no HTTP listener is created.
package web

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"strings"

	"stand-reminder/internal/app"
	"stand-reminder/internal/config"
	"stand-reminder/internal/stats"
)

type Request struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body,omitempty"`
}

type Response struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

type Server struct {
	app *app.App
}

type actionRequest struct {
	Action string `json:"action"`
}

type localeRequest struct {
	Locale string `json:"locale"`
}

func NewServer(application *app.App) *Server {
	return &Server{app: application}
}

// Handle is the desktop transport's boundary. It accepts only the routes used
// by the embedded page; tray and notification actions use the same action API.
func (s *Server) Handle(request Request) Response {
	parsed, err := url.ParseRequestURI(request.Path)
	if err != nil {
		return errorResponse(400, "invalid request path")
	}
	method := strings.ToUpper(request.Method)
	if method == "" {
		method = "GET"
	}
	writer := &responseWriter{}
	body := request.Body
	if len(body) == 0 {
		body = json.RawMessage("null")
	}

	switch {
	case parsed.Path == "/api/status" && method == "GET":
		writer.writeJSON(200, s.app.Snapshot())
	case strings.HasPrefix(parsed.Path, "/locales/") && method == "GET":
		s.handleLocale(writer, parsed.Path)
	case parsed.Path == "/api/locale" && method == "POST":
		s.handleLocalePreference(writer, body)
	case parsed.Path == "/api/stats" && method == "GET":
		s.handleStats(writer, parsed.Query().Get("range"))
	case parsed.Path == "/api/app-usage" && method == "GET":
		usage, err := s.app.AppUsage()
		if err != nil {
			return errorResponse(500, err.Error())
		}
		if usage == nil {
			usage = []stats.AppUsage{}
		}
		writer.writeJSON(200, usage)
	case parsed.Path == "/api/app-timeline" && method == "GET":
		timeline, err := s.app.AppTimeline()
		if err != nil {
			return errorResponse(500, err.Error())
		}
		if timeline == nil {
			timeline = []stats.TimelineEntry{}
		}
		writer.writeJSON(200, timeline)
	case parsed.Path == "/api/config" && method == "POST":
		s.handleConfig(writer, body)
	case parsed.Path == "/api/test-notification" && method == "POST":
		if err := s.app.TestNotification(); err != nil {
			return errorResponse(500, err.Error())
		}
		writer.writeJSON(200, map[string]string{"message": "notification sent"})
	case parsed.Path == "/api/action" && method == "POST":
		var action actionRequest
		if !decodeJSON(body, &action, writer) {
			break
		}
		s.handleAction(writer, action.Action)
	default:
		return errorResponse(404, "not found")
	}
	return writer.response()
}

func (s *Server) handleLocale(w *responseWriter, requestPath string) {
	name := path.Base(requestPath)
	if name != "zh.json" && name != "en.json" {
		w.writeJSON(404, map[string]string{"error": "not found"})
		return
	}
	data, err := locales.ReadFile("locales/" + name)
	if err != nil {
		w.writeJSON(500, map[string]string{"error": "failed to load locale"})
		return
	}
	// Write the locale object verbatim. Marshaling the []byte would encode it
	// as a Base64 string and the page would receive no translation keys.
	if !json.Valid(data) {
		w.writeJSON(500, map[string]string{"error": "invalid locale file"})
		return
	}
	w.status = 200
	w.body = json.RawMessage(data)
}

func (s *Server) handleLocalePreference(w *responseWriter, body json.RawMessage) {
	var req localeRequest
	if !decodeJSON(body, &req, w) {
		return
	}
	if err := s.app.SetLocale(req.Locale); err != nil {
		w.writeJSON(500, map[string]string{"error": err.Error()})
		return
	}
	w.writeJSON(200, map[string]string{"locale": s.app.Locale()})
}

func (s *Server) handleStats(w *responseWriter, rangeKey string) {
	summary, err := s.app.Stats(rangeKey)
	if err != nil {
		w.writeJSON(500, map[string]string{"error": err.Error()})
		return
	}
	w.writeJSON(200, summary)
}

func (s *Server) handleConfig(w *responseWriter, body json.RawMessage) {
	var cfg config.Config
	if !decodeJSON(body, &cfg, w) {
		return
	}
	if err := s.app.UpdateConfig(cfg); err != nil {
		w.writeJSON(400, map[string]string{"error": err.Error()})
		return
	}
	w.writeJSON(200, map[string]string{"message": "saved"})
}

func (s *Server) handleAction(w *responseWriter, action string) {
	switch action {
	case "pause":
		w.writeJSON(200, s.app.Pause())
	case "resume":
		w.writeJSON(200, s.app.Resume())
	case "break":
		w.writeJSON(200, s.app.StartBreak())
	case "snooze":
		w.writeJSON(200, s.app.Snooze())
	default:
		w.writeJSON(400, map[string]string{"error": "unknown action"})
	}
}

func decodeJSON(data json.RawMessage, target any, w *responseWriter) bool {
	if err := json.Unmarshal(data, target); err != nil {
		w.writeJSON(400, map[string]string{"error": "invalid json"})
		return false
	}
	return true
}

func errorResponse(status int, message string) Response {
	w := &responseWriter{}
	w.writeJSON(status, map[string]string{"error": message})
	return w.response()
}

type responseWriter struct {
	status int
	body   json.RawMessage
}

func (w *responseWriter) writeJSON(status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		w.status = 500
		w.body, _ = json.Marshal(map[string]string{"error": fmt.Sprintf("json encode failed: %v", err)})
		return
	}
	w.status = status
	w.body = data
}

func (w *responseWriter) response() Response {
	if w.status == 0 {
		w.status = 200
	}
	if len(w.body) == 0 {
		w.body = json.RawMessage("null")
	}
	return Response{Status: w.status, Body: w.body}
}
