package queryretry

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	assert "github.com/stretchr/testify/require"
)

func TestGatewayErrors(t *testing.T) {
	t.Parallel()
	for _, msg := range []string{"Upstream connect error or disconnect/reset before headers", "no healthy upstream", "Engine is scaling up from zero."} {
		assert.True(t, IsGatewayError([]byte(msg)))
	}
	assert.False(t, IsGatewayError([]byte("service unavailable")))
	assert.False(t, IsGatewayError([]byte(strings.Repeat("x", 512)+"no healthy upstream")))
}

func TestBackoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var b Backoff
		start := time.Now()
		previous, delay := start, 250*time.Millisecond
		for b.Wait(t.Context()) {
			assert.Equal(t, delay, time.Since(previous))
			assert.True(t, time.Since(start) < time.Minute)
			previous, delay = time.Now(), min(delay*2, 5*time.Second)
		}
		assert.True(t, time.Since(start) >= 55*time.Second)
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		assert.False(t, new(Backoff).Wait(ctx))
		assert.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	})
}

func TestDirectOnly(t *testing.T) {
	assert.False(t, Direct("https://custom.example:443", "https://custom.example/"))
	assert.False(t, Direct("https://api.chalk.ai", "https://grpc.example"))
	assert.True(t, Direct("http://localhost:8081", "http://localhost:8080"))
	for _, tc := range []struct {
		name, path, body string
		proxy            bool
		want             int32
	}{
		{"online", "/v1/query/online", "no healthy upstream", false, 2},
		{"bulk", "/v1/query/feather", "upstream connect error", false, 2},
		{"rewritten to API", "/v1/query/feather", "no healthy upstream", true, 1},
		{"application", "/v1/query/online", "application unavailable", false, 1},
		{"write", "/v1/upload_features", "no healthy upstream", false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.WriteHeader(503)
					_, _ = io.WriteString(w, tc.body)
					return
				}
				_, _ = io.Copy(w, r.Body)
			}))
			defer srv.Close()
			req, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL+tc.path, strings.NewReader("payload"))
			assert.NoError(t, err)
			api := "https://api.chalk.ai"
			if tc.proxy {
				api = "https://grpc.example"
				req.URL.Host = "engine.test"
			}
			resp, err := Do(func(r *http.Request) (*http.Response, error) {
				if tc.proxy {
					r.URL.Host = strings.TrimPrefix(srv.URL, "http://")
				}
				return srv.Client().Do(r)
			}, req, api)
			assert.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			assert.NoError(t, err)
			assert.Equal(t, tc.want, calls.Load())
			if tc.want == 2 {
				assert.Equal(t, "payload", string(body))
			} else {
				assert.Equal(t, tc.body, string(body))
			}
		})
	}
}
