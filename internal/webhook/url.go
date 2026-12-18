package webhook

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
)

// MaxURLLength bounds a stored callback URL.
const MaxURLLength = 2048

// ValidateURL checks a callback URL submitted by a client and returns a
// message fit to show them. It catches the obvious mistakes early; the
// client from NewClient still checks every address it connects to,
// because a hostname can resolve to anything at delivery time.
//
// Callbacks must use https unless allowPrivate is set, which is meant
// for local development and tests and also permits http, localhost and
// private addresses.
func ValidateURL(raw string, allowPrivate bool) error {
	if len(raw) > MaxURLLength {
		return fmt.Errorf("callback_url must be at most %d characters", MaxURLLength)
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" {
		return errors.New("callback_url must be an absolute URL")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && allowPrivate:
	default:
		return errors.New("callback_url must use https")
	}
	if u.User != nil {
		return errors.New("callback_url must not contain credentials")
	}
	if u.Fragment != "" {
		return errors.New("callback_url must not contain a fragment")
	}
	if allowPrivate {
		return nil
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return errors.New("callback_url must point to a public host")
	}
	if ip, err := netip.ParseAddr(host); err == nil && !IsPublic(ip) {
		return errors.New("callback_url must point to a public host")
	}
	return nil
}
