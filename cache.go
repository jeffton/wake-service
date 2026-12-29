package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type upstream struct {
	client    *http.Client
	userAgent string
	now       func() time.Time

	mu        sync.Mutex
	entries   map[string]upstreamEntry
	pending   map[string]*upstreamCall
	retryAt   map[string]time.Time
	metStarts []time.Time
}

type upstreamEntry struct {
	body     []byte
	modified string
	expires  time.Time
}

type upstreamCall struct {
	done chan struct{}
	body []byte
	err  error
}

func newUpstream(client *http.Client, userAgent string) *upstream {
	return &upstream{
		client: client, userAgent: userAgent, now: time.Now,
		entries: make(map[string]upstreamEntry),
		pending: make(map[string]*upstreamCall),
		retryAt: make(map[string]time.Time),
	}
}

func (u *upstream) get(ctx context.Context, url string) ([]byte, error) {
	u.mu.Lock()
	entry := u.entries[url]
	if u.now().Before(entry.expires) {
		u.mu.Unlock()
		return entry.body, nil
	}
	if call := u.pending[url]; call != nil {
		u.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-call.done:
			return call.body, call.err
		}
	}
	call := &upstreamCall{done: make(chan struct{})}
	u.pending[url] = call
	u.mu.Unlock()

	result, err := u.request(ctx, url, entry)
	u.mu.Lock()
	if err == nil {
		u.store(url, result)
	}
	call.body, call.err = result.body, err
	delete(u.pending, url)
	close(call.done)
	u.mu.Unlock()
	return result.body, err
}

func (u *upstream) store(url string, entry upstreamEntry) {
	now := u.now()
	for key, existing := range u.entries {
		keepUntil := existing.expires
		if existing.modified != "" {
			keepUntil = keepUntil.Add(3 * time.Hour)
		}
		if !now.Before(keepUntil) {
			delete(u.entries, key)
		}
	}
	if entry.expires.IsZero() {
		delete(u.entries, url)
	} else {
		u.entries[url] = entry
	}
}

func (u *upstream) request(ctx context.Context, url string, previous upstreamEntry) (upstreamEntry, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return upstreamEntry{}, err
	}
	req.Header.Set("User-Agent", u.userAgent)
	if previous.modified != "" {
		req.Header.Set("If-Modified-Since", previous.modified)
	}
	if err := u.checkRate(req.URL.Host); err != nil {
		return upstreamEntry{}, err
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return upstreamEntry{}, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusNotModified:
		if previous.modified == "" {
			return upstreamEntry{}, fmt.Errorf("unexpected 304 for %s", req.URL.Path)
		}
		return u.entry(url, resp.Header, previous.body, previous.modified), nil
	case http.StatusNonAuthoritativeInfo:
		log.Printf("Upstream %s%s returned 203: check for product deprecation", req.URL.Host, req.URL.Path)
	case http.StatusUnprocessableEntity:
		if (strings.HasPrefix(url, oceanForecastURL) || strings.HasPrefix(url, nowcastURL)) &&
			strings.EqualFold(resp.Header.Get("X-ErrorClass"), "Outsidegeographicarea") {
			// Cache only Wake's coverage decision (nil), not the no-store HTTP response.
			io.Copy(io.Discard, resp.Body)
			return upstreamEntry{expires: u.now().Add(2 * time.Minute)}, nil
		}
	case http.StatusTooManyRequests:
		u.throttle(req.URL.Host, resp.Header.Get("Retry-After"))
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return upstreamEntry{}, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNonAuthoritativeInfo {
		return upstreamEntry{body: body}, &HTTPStatusError{
			StatusCode: resp.StatusCode,
			Status:     resp.Status,
		}
	}
	return u.entry(url, resp.Header, body, ""), nil
}

func (u *upstream) entry(url string, h http.Header, body []byte, modified string) upstreamEntry {
	if strings.Contains(h.Get("Cache-Control"), "no-store") {
		return upstreamEntry{body: body}
	}
	if value := h.Get("Last-Modified"); value != "" {
		modified = value
	}
	expires, _ := http.ParseTime(h.Get("Expires"))
	now := u.now()
	var minimum time.Time
	switch {
	case strings.HasPrefix(url, weatherForecastURL):
		// MET's complete Nordic forecast includes ensemble percentiles; the global model does not.
		minimum = now.Add(3 * time.Hour)
		if bytes.Contains(body, []byte(`"air_temperature_percentile_10"`)) {
			minimum = now.Add(30 * time.Minute)
		}
	case strings.HasPrefix(url, radarMETBaseURL):
		minimum = now.Truncate(radarMETStep).Add(radarMETStep)
		if strings.Contains(url, ".dods?lwe_precipitation_rate") {
			minimum = now.Add(radarMETForecastN * radarMETStep)
		}
	case strings.HasPrefix(url, openMeteoMarineURL):
		minimum = now.Add(2 * time.Minute)
	case expires.IsZero():
		minimum = now.Add(2 * time.Minute)
	}
	if expires.Before(minimum) {
		expires = minimum
	}
	return upstreamEntry{body: body, modified: modified, expires: expires}
}

func (u *upstream) checkRate(host string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	now := u.now()
	if until := u.retryAt[host]; now.Before(until) {
		return fmt.Errorf("%s throttled (429) until %s", host, until.UTC())
	}
	if host == "api.met.no" {
		for len(u.metStarts) > 0 && now.Sub(u.metStarts[0]) >= time.Second {
			u.metStarts = u.metStarts[1:]
		}
		if len(u.metStarts) >= 19 {
			return fmt.Errorf("MET Weather API traffic limit: keep below 20 requests per second")
		}
		u.metStarts = append(u.metStarts, now)
	}
	return nil
}

func (u *upstream) throttle(host, retryAfter string) {
	until, err := http.ParseTime(retryAfter)
	if err != nil {
		seconds, err := strconv.Atoi(retryAfter)
		if err != nil {
			seconds = 60
		}
		until = u.now().Add(time.Duration(seconds) * time.Second)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if until.After(u.retryAt[host]) {
		u.retryAt[host] = until
	}
	log.Printf("Upstream %s returned 429; pausing requests until %s", host, u.retryAt[host].UTC())
}
