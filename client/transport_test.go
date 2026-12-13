package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTimeoutTransport(t *testing.T) {
	release := make(chan struct{})

	// The headers arrive in time, the body does not.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.(http.Flusher).Flush()
		<-release
	}))
	defer server.Close()
	defer close(release)

	httpClient := &http.Client{Transport: timeoutTransport{inner: http.DefaultTransport, timeout: 50 * time.Millisecond}}

	if _, err := httpClient.Get(server.URL); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestRetryAfter(t *testing.T) {
	for header, want := range map[string]time.Duration{
		"":     maxRetryAfter,
		"soon": maxRetryAfter,
		"-1":   maxRetryAfter,
		"0":    time.Millisecond,
		"5":    5 * time.Second,
		"3600": maxRetryAfter,
	} {
		response := &http.Response{Header: http.Header{"Retry-After": {header}}}

		if got, _, ok := retryAfter(response); !ok || got != want {
			t.Errorf("Retry-After %q: got %s, want %s", header, got, want)
		}
	}
}
