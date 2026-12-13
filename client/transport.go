package client

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"time"
)

const (
	requestTimeout = 30 * time.Second
	// The API allows 120 requests per minute, so a longer wait than a minute is
	// never needed.
	maxRetryAfter = 65 * time.Second
	maxAttempts   = 4
	maxResponse   = 16 << 20
)

// timeoutTransport limits the time of one attempt. The timeout of http.Client
// can not be used for that, because it includes the waits between attempts.
type timeoutTransport struct {
	inner   http.RoundTripper
	timeout time.Duration
}

func (t timeoutTransport) RoundTrip(request *http.Request) (*http.Response, error) {

	ctx, cancel := context.WithTimeout(request.Context(), t.timeout)

	defer cancel()

	response, err := t.inner.RoundTrip(request.WithContext(ctx))

	if err != nil {
		return nil, err
	}

	defer response.Body.Close()

	// Read the body here, it can not be read anymore after cancel.
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponse))

	if err != nil {
		return nil, err
	}

	response.Body = io.NopCloser(bytes.NewReader(data))

	return response, nil
}

// retryConfig retries the requests that the rate limiter refused.
type retryConfig struct{}

func (retryConfig) GetMaxAttempts() int {
	return maxAttempts
}

func (retryConfig) GetRetryCodes() []int {
	return []int{http.StatusTooManyRequests}
}

// retryAfter returns how long the API asks to wait.
func retryAfter(response *http.Response) (time.Duration, string, bool) {

	seconds, err := strconv.Atoi(response.Header.Get("Retry-After"))

	if err != nil || seconds < 0 {
		return maxRetryAfter, "no Retry-After", true
	}

	// The retry transport uses its own delay when this returns zero.
	wait := max(time.Duration(seconds)*time.Second, time.Millisecond)

	return min(wait, maxRetryAfter), "Retry-After", true
}
