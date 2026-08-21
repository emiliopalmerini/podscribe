package elevenlabs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	el "github.com/emiliopalmerini/elevenlabs-go/elevenlabs"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
	"github.com/emiliopalmerini/podscribe/internal/transcription"
)

const (
	defaultRetryAttempts  = 3
	defaultRetryBaseDelay = 200 * time.Millisecond
	defaultRetryMaxDelay  = 2 * time.Second
)

type Client struct {
	baseURL        string
	apiKey         string
	HTTPClient     *http.Client
	retryAttempts  int
	retryBaseDelay time.Duration
}

var (
	_ transcription.Provider  = (*Client)(nil)
	_ transcription.RawGetter = (*Client)(nil)
)

func NewClient(baseURL, apiKey string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		HTTPClient: &http.Client{
			Timeout: 30 * time.Minute,
		},
		retryAttempts:  defaultRetryAttempts,
		retryBaseDelay: defaultRetryBaseDelay,
	}
}

func (c *Client) Check(ctx context.Context) error {
	client, err := c.sdkClient()
	if err != nil {
		return err
	}
	if _, _, err := client.Models.List(ctx); err != nil {
		return wrapSDKError(err, "")
	}
	return nil
}

func (c *Client) UserID(ctx context.Context) (string, error) {
	client, err := c.sdkClient()
	if err != nil {
		return "", err
	}
	user, _, err := client.User.GetUser(ctx)
	if err != nil {
		return "", wrapSDKError(err, "")
	}
	if user == nil {
		return "", apperr.New(apperr.CodeAPI, "ElevenLabs user response was empty")
	}
	if strings.TrimSpace(user.UserID) == "" {
		return "", apperr.New(apperr.CodeAPI, "ElevenLabs user response did not include user_id")
	}
	return user.UserID, nil
}

func (c *Client) CreateTranscript(ctx context.Context, req el.CreateTranscriptRequest) (*el.Transcript, error) {
	client, err := c.sdkClient()
	if err != nil {
		return nil, err
	}
	transcript, _, err := client.STT.CreateTranscript(ctx, req)
	if err != nil {
		return nil, wrapSDKError(err, "could not parse ElevenLabs transcript response")
	}
	if transcript == nil {
		return nil, apperr.New(apperr.CodeAPI, "ElevenLabs transcript response was empty")
	}
	return transcript, nil
}

func (c *Client) SubmitTranscriptWebhook(ctx context.Context, req el.CreateTranscriptRequest) (*el.TranscriptWebhookResponse, error) {
	client, err := c.sdkClient()
	if err != nil {
		return nil, err
	}
	response, _, err := client.STT.SubmitTranscriptWebhook(ctx, req)
	if err != nil {
		return nil, wrapSDKError(err, "could not parse ElevenLabs webhook response")
	}
	if response == nil {
		return nil, apperr.New(apperr.CodeAPI, "ElevenLabs webhook response was empty")
	}
	return response, nil
}

func (c *Client) GetTranscript(ctx context.Context, id string) (*el.Transcript, error) {
	client, err := c.sdkClient()
	if err != nil {
		return nil, err
	}
	transcript, _, err := client.STT.GetTranscript(ctx, id)
	if err != nil {
		return nil, wrapSDKError(err, "could not parse ElevenLabs transcript response")
	}
	if transcript == nil {
		return nil, apperr.New(apperr.CodeAPI, "ElevenLabs transcript response was empty")
	}
	return transcript, nil
}

func (c *Client) DeleteTranscript(ctx context.Context, id string) error {
	client, err := c.sdkClient()
	if err != nil {
		return err
	}
	_, err = client.STT.DeleteTranscript(ctx, id)
	if err != nil {
		return wrapSDKError(err, "")
	}
	return nil
}

func (c *Client) sdkClient() (*el.Client, error) {
	if strings.TrimSpace(c.apiKey) == "" {
		return nil, apperr.New(apperr.CodeAuth, "missing ElevenLabs API key")
	}
	if err := validateBaseURL(c.baseURL); err != nil {
		return nil, err
	}
	client, err := el.NewClient(
		el.WithAuthToken(c.apiKey),
		el.WithBaseURL(strings.TrimRight(c.baseURL, "/")),
		el.WithHTTPClient(c.httpClient()),
		el.WithRetryConfig(c.sdkRetryConfig()),
	)
	if err != nil {
		return nil, wrapSDKError(err, "")
	}
	return client, nil
}

func (c *Client) httpClient() *http.Client {
	base := c.HTTPClient
	if base == nil {
		base = http.DefaultClient
	}
	client := *base
	configuredCheck := base.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 && !sameOrigin(req.URL, via[0].URL) {
			return errors.New("refusing cross-origin API redirect")
		}
		if configuredCheck != nil {
			return configuredCheck(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &client
}

func (c *Client) sdkRetryConfig() el.RetryConfig {
	baseDelay := c.retryBaseDelay
	maxDelay := defaultRetryMaxDelay
	if baseDelay <= 0 {
		baseDelay = time.Nanosecond
		maxDelay = time.Nanosecond
	}
	return el.RetryConfig{
		MaxAttempts: c.attempts(),
		BaseDelay:   baseDelay,
		MaxDelay:    maxDelay,
	}
}

func OpenTranscriptFile(path, uploadName string) (*el.File, func() error, int64, error) {
	file, size, err := openMediaFile(path)
	if err != nil {
		return nil, nil, 0, err
	}
	return &el.File{
		Name:      uploadName,
		Reader:    file,
		SizeBytes: size,
	}, file.Close, size, nil
}

func openMediaFile(path string) (*os.File, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not open media file %s", path), err)
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, 0, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not inspect media file %s", path), err)
	}
	return file, info.Size(), nil
}

func RawGetClient(baseURL, apiKey string) *Client {
	return NewClient(baseURL, apiKey)
}

func (c *Client) RawGet(ctx context.Context, path string) ([]byte, error) {
	if c.apiKey == "" {
		return nil, apperr.New(apperr.CodeAuth, "missing ElevenLabs API key")
	}
	if !strings.HasPrefix(path, "/v1/") {
		return nil, apperr.New(apperr.CodeInvalidInput, "raw GET path must start with /v1/")
	}
	if strings.Contains(path, "://") || strings.HasPrefix(path, "//") {
		return nil, apperr.New(apperr.CodeInvalidInput, "raw GET path must be a relative API path")
	}
	endpoint, err := c.endpoint(path)
	if err != nil {
		return nil, err
	}
	return c.do(ctx, func(ctx context.Context) (*http.Request, error) {
		return c.newAPIRequest(ctx, http.MethodGet, endpoint, "could not build raw GET request")
	})
}

func (c *Client) newAPIRequest(ctx context.Context, method, endpoint, buildError string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidInput, buildError, err)
	}
	req.Header.Set("xi-api-key", c.apiKey)
	return req, nil
}

func (c *Client) endpoint(path string) (string, error) {
	if err := validateBaseURL(c.baseURL); err != nil {
		return "", err
	}
	return strings.TrimRight(c.baseURL, "/") + path, nil
}

func validateBaseURL(baseURL string) error {
	if strings.TrimSpace(baseURL) == "" {
		return apperr.New(apperr.CodeConfig, "missing ElevenLabs base URL")
	}
	base, err := url.Parse(baseURL)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return apperr.New(apperr.CodeConfig, "invalid ElevenLabs base URL")
	}
	if base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Path != "" && base.Path != "/") {
		return apperr.New(apperr.CodeConfig, "invalid ElevenLabs base URL")
	}
	if base.Scheme != "https" && !(base.Scheme == "http" && isLoopbackHost(base.Hostname())) {
		return apperr.New(apperr.CodeConfig, "ElevenLabs base URL must use HTTPS")
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func (c *Client) do(ctx context.Context, buildRequest func(context.Context) (*http.Request, error)) ([]byte, error) {
	httpClient := c.httpClient()
	attempts := c.attempts()
	for attempt := 1; attempt <= attempts; attempt++ {
		req, err := buildRequest(ctx)
		if err != nil {
			return nil, err
		}
		res, err := httpClient.Do(req)
		if err != nil {
			if !isRetryableConnectionError(err) || ctx.Err() != nil || attempt == attempts {
				return nil, apperr.Wrap(apperr.CodeNetwork, "request to ElevenLabs failed", err)
			}
			if err := sleepContext(ctx, c.retryDelay(attempt)); err != nil {
				return nil, apperr.Wrap(apperr.CodeNetwork, "request to ElevenLabs failed", err)
			}
			continue
		}
		body, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeNetwork, "could not read ElevenLabs response", err)
		}
		if shouldRetryRateLimit(res.StatusCode, attempt, attempts) {
			if err := sleepContext(ctx, c.rateLimitRetryDelay(res.Header.Get("retry-after"), attempt)); err != nil {
				return nil, apperr.Wrap(apperr.CodeNetwork, "request to ElevenLabs failed", err)
			}
			continue
		}
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return nil, newAPIError(res, body)
		}
		return body, nil
	}
	return nil, apperr.New(apperr.CodeNetwork, "request to ElevenLabs failed")
}

func wrapSDKError(err error, parseMessage string) error {
	if err == nil {
		return nil
	}
	if apiErr, ok := errors.AsType[*el.APIError](err); ok {
		return newAPIErrorFromSDK(apiErr)
	}
	if parseMessage != "" && strings.Contains(err.Error(), "decode response") {
		return apperr.Wrap(apperr.CodeAPI, parseMessage, err)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || isNetworkError(err) {
		return apperr.Wrap(apperr.CodeNetwork, "request to ElevenLabs failed", err)
	}
	if strings.Contains(err.Error(), "base url") {
		return apperr.Wrap(apperr.CodeConfig, "invalid ElevenLabs base URL", err)
	}
	if strings.Contains(err.Error(), "required") || strings.Contains(err.Error(), "audio source") {
		return apperr.Wrap(apperr.CodeInvalidInput, err.Error(), err)
	}
	return apperr.Wrap(apperr.CodeUnexpected, "ElevenLabs SDK request failed", err)
}

func shouldRetryRateLimit(statusCode, attempt, attempts int) bool {
	return statusCode == http.StatusTooManyRequests && attempt < attempts
}

func (c *Client) attempts() int {
	if c.retryAttempts > 0 {
		return c.retryAttempts
	}
	return defaultRetryAttempts
}

func (c *Client) retryDelay(attempt int) time.Duration {
	if c.retryBaseDelay <= 0 {
		return 0
	}
	delay := c.retryBaseDelay
	for i := 1; i < attempt; i++ {
		if delay >= defaultRetryMaxDelay/2 {
			return defaultRetryMaxDelay
		}
		delay *= 2
	}
	if delay > defaultRetryMaxDelay {
		return defaultRetryMaxDelay
	}
	return delay
}

func (c *Client) rateLimitRetryDelay(retryAfter string, attempt int) time.Duration {
	if delay, ok := parseRetryAfter(retryAfter, time.Now()); ok {
		return delay
	}
	return c.retryDelay(attempt)
}

func parseRetryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds < 0 {
			return 0, false
		}
		return time.Duration(seconds) * time.Second, true
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	if !when.After(now) {
		return 0, true
	}
	return when.Sub(now), true
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func isNetworkError(err error) bool {
	if _, ok := errors.AsType[*url.Error](err); ok {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

func isRetryableConnectionError(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if urlErr, ok := errors.AsType[*url.Error](err); ok {
		err = urlErr.Err
	}
	if _, ok := errors.AsType[*net.OpError](err); ok {
		return true
	}
	if _, ok := errors.AsType[net.Error](err); ok {
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func compactBody(body []byte) string {
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return ""
	}
	if len(body) > 4096 {
		body = body[:4096]
	}
	return string(body)
}
