package protocol

import (
	"fmt"
	"net/url"
	"strings"
)

const (
	Scheme = "standreminder"
	Host   = "action"
	// OpenURL opens the desktop control center rather than a browser page.
	OpenURL = Scheme + "://" + Host + "?action=open"
)

func ActionURL(action string) string {
	return fmt.Sprintf("%s://%s?action=%s", Scheme, Host, url.QueryEscape(action))
}

func ParseActionArg(args []string) (string, bool) {
	for _, arg := range args {
		raw := strings.TrimSpace(arg)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		if !strings.EqualFold(u.Scheme, Scheme) || !strings.EqualFold(u.Host, Host) {
			continue
		}
		action := strings.TrimSpace(u.Query().Get("action"))
		if action == "" {
			continue
		}
		return action, true
	}
	return "", false
}
