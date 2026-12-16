// Package queryretry handles gateway failures while an online query wakes an engine.
package queryretry

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Backoff belongs to one query. The zero value is ready to use.
type Backoff struct {
	deadline time.Time
	delay    time.Duration
}

// IsGatewayError follows ScalingGroup.call's gateway markers. A bare 503 or
// UNAVAILABLE can come from the application, where replay may be unsafe.
func IsGatewayError(message []byte) bool {
	prefix := strings.ToLower(string(message[:min(len(message), 512)]))
	return strings.Contains(prefix, "scaling up from zero") ||
		strings.Contains(prefix, "upstream connect error") ||
		strings.Contains(prefix, "no healthy upstream")
}

// Wait bounds the time to start a retry without shortening a running query.
func (b *Backoff) Wait(ctx context.Context) bool {
	if b.delay == 0 {
		b.deadline = time.Now().Add(time.Minute)
		b.delay = 250 * time.Millisecond
	}
	if time.Until(b.deadline) <= b.delay {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(b.delay):
		b.delay = min(2*b.delay, 5*time.Second)
		return ctx.Err() == nil && time.Now().Before(b.deadline)
	}
}

// Direct reports whether a query bypasses the API server, which owns retries for proxied calls.
func Direct(target, api string) bool {
	u, err := url.Parse(target)
	a, apiErr := url.Parse(api)
	if err != nil || apiErr != nil || u.Hostname() == "" || a.Hostname() == "" || strings.EqualFold(u.Hostname(), "api.chalk.ai") {
		return false
	}
	port := func(v *url.URL) string {
		if v.Port() != "" {
			return v.Port()
		}
		if v.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return !strings.EqualFold(u.Hostname(), a.Hostname()) || port(u) != port(a)
}

// Do retries replayable online queries only. The transport may rewrite the destination.
func Do(do func(*http.Request) (*http.Response, error), req *http.Request, api string) (*http.Response, error) {
	host := req.URL.Host
	var b Backoff
	for {
		res, err := do(req)
		if err != nil || res.StatusCode != http.StatusServiceUnavailable || req.Method != http.MethodPost ||
			(req.URL.Path != "/v1/query/online" && req.URL.Path != "/v1/query/feather") ||
			req.GetBody == nil || req.Header.Get("X-Chalk-Branch-Id") != "" || req.URL.Host != host || !Direct(req.URL.String(), api) {
			return res, err
		}
		if res.Request != nil && res.Request.URL.Host != host {
			return res, nil
		}
		reader := bufio.NewReader(res.Body)
		prefix, _ := reader.Peek(512)
		if !IsGatewayError(prefix) || !b.Wait(req.Context()) {
			if err := req.Context().Err(); err != nil {
				res.Body.Close()
				return nil, err
			}
			res.Body = struct {
				io.Reader
				io.Closer
			}{reader, res.Body}
			return res, nil
		}
		res.Body.Close()
		req = req.Clone(req.Context())
		req.Body, err = req.GetBody()
		if err != nil {
			return nil, err
		}
	}
}
