package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/pbergman/http-client-utils"
)

func NewApiClient(config ApiClientConfig) *ApiClient {

	// The key is added below the debug transport, so that it is not logged.
	var transport http.RoundTripper = clientutils.NewTransportHandler(
		http.DefaultTransport,
		func(request *http.Request) error {
			request.Header.Set("Api-Key", config.GetApiKey())
			return nil
		},
	)

	// Is nil when config has no debug settings, which turns logging off.
	debug, _ := config.(clientutils.DebugConfig)

	if debug != nil {
		transport = clientutils.NewDebugTransport(transport, debug)
	}

	transport = clientutils.NewRetryTransport(
		timeoutTransport{inner: transport, timeout: requestTimeout},
		retryConfig{},
		clientutils.NewDebugLogger(debug, clientutils.OutputVerbose),
		retryAfter,
	)

	return &ApiClient{
		client: &http.Client{
			Transport: clientutils.NewTransportHandler(
				transport,
				clientutils.BaseURIModifier(config.GetBaseUri()),
				clientutils.UserAgentModifier[ApiClient](config.GetUserAgent()),
				clientutils.JSONHeadersModifier(),
			),
			// A redirected request goes through the transport again, which
			// would send the API key to the target, even on another host.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

type ApiClient struct {
	client *http.Client
}

func dnsPath(domain string) string {
	return fmt.Sprintf("domains/%s/dns", url.PathEscape(strings.TrimSuffix(domain, ".")))
}

// fetch sends one API request. When in is not nil it is sent as the JSON body,
// when out is not nil the response body is decoded into it.
func (a *ApiClient) fetch(ctx context.Context, method, path string, in, out any) error {

	var body io.Reader

	if in != nil {
		encoded, err := json.Marshal(in)

		if err != nil {
			return err
		}

		body = bytes.NewReader(encoded)
	}

	request, err := http.NewRequestWithContext(ctx, method, path, body)

	if err != nil {
		return err
	}

	response, err := a.client.Do(request)

	if err != nil {
		return err
	}

	defer response.Body.Close()

	data, err := io.ReadAll(response.Body)

	if err != nil {
		return err
	}

	var result status

	if !strings.HasPrefix(response.Header.Get("Content-Type"), "application/json") || json.Unmarshal(data, &result) != nil {
		return &APIError{Code: response.StatusCode, Description: "unexpected response of type " + response.Header.Get("Content-Type")}
	}

	if response.StatusCode != http.StatusOK || result.Status != http.StatusOK {
		code := response.StatusCode

		if code == http.StatusOK {
			code = result.Status
		}

		return &APIError{Code: code, Description: result.StatusDescription}
	}

	// The API answers 200 as well when adding a value that already exists.
	if method == http.MethodPost && isExistsMessage(result.StatusDescription) {
		return &APIError{Code: http.StatusConflict, Description: result.StatusDescription}
	}

	if out == nil {
		return nil
	}

	return json.Unmarshal(data, out)
}
