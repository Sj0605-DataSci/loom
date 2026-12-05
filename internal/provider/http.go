package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// APIError is an HTTP error from a model API.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	body := e.Body
	if len(body) > 2000 {
		body = body[:2000] + "…"
	}
	return fmt.Sprintf("HTTP %d: %s", e.Status, body)
}

// Retryable reports whether the same request may succeed later.
func (e *APIError) Retryable() bool {
	return e.Status == http.StatusRequestTimeout || e.Status == http.StatusConflict ||
		e.Status == http.StatusTooManyRequests || e.Status >= 500
}

// httpClient posts JSON and retries what a retry can fix: rate limits, overload, a dropped connection.
type httpClient struct {
	client      *http.Client
	maxAttempts int
	backoff     func(attempt int) time.Duration // nil = exponential from 2s
}

// postJSON sends body and decodes the whole response into out.
func (h *httpClient) postJSON(ctx context.Context, url string, headers map[string]string, body, out any) error {
	resp, err := h.post(ctx, url, headers, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}
	return nil
}

// postSSE sends body and hands each server-sent event to onEvent. Retries happen only before the stream starts:
// a stream that breaks midway is an error, since its events were already delivered.
func (h *httpClient) postSSE(ctx context.Context, url string, headers map[string]string, body any,
	onEvent func(event string, data []byte) error) error {
	resp, err := h.post(ctx, url, headers, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return readSSE(resp.Body, onEvent)
}

// post returns a 2xx response, retrying what a retry can fix. The caller closes the body.
func (h *httpClient) post(ctx context.Context, url string, headers map[string]string, body any) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encoding request: %w", err)
	}
	var last error
	for attempt := range h.maxAttempts {
		if attempt > 0 {
			if err := sleep(ctx, h.wait(attempt)); err != nil {
				return nil, err
			}
		}
		resp, err := h.once(ctx, url, headers, raw)
		if err == nil {
			return resp, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var apiErr *APIError
		if errors.As(err, &apiErr) && !apiErr.Retryable() {
			return nil, err
		}
		last = err
	}
	return nil, fmt.Errorf("gave up after %d attempts: %w", h.maxAttempts, last)
}

func (h *httpClient) once(ctx context.Context, url string, headers map[string]string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		return nil, &APIError{Status: resp.StatusCode, Body: string(data)}
	}
	return resp, nil
}

func (h *httpClient) wait(attempt int) time.Duration {
	if h.backoff != nil {
		return h.backoff(attempt)
	}
	return time.Duration(1<<attempt) * time.Second
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
