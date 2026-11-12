// Package unsubscribe implements one-click list unsubscription (RFC 8058).
package unsubscribe

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/ports"
)

const (
	requestTimeout = 15 * time.Second
	// maxResponseBytes bounds what is read of the list's answer; only the
	// status code matters.
	maxResponseBytes = 64 << 10
	oneClickBody     = "List-Unsubscribe=One-Click"
)

// Client posts one-click unsubscribe requests. It carries no cookie jar and
// follows no redirects: the request proves only what the list already knows
// (that this address received its mail) and nothing about the reader.
type Client struct {
	http *http.Client
}

// NewClient returns a one-click unsubscribe client.
func NewClient() ports.UnsubscribeClient {
	return newClient(&http.Client{Timeout: requestTimeout})
}

// newClient hardens an HTTP client for unsubscribing: no redirects are
// followed and no cookie jar is kept.
func newClient(client *http.Client) *Client {
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	client.Jar = nil
	return &Client{http: client}
}

// OneClick sends the RFC 8058 POST to an https URL.
func (c *Client) OneClick(ctx context.Context, target string) error {
	parsed, err := url.Parse(target)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" {
		return errors.Errorf("refusing to unsubscribe via %q: only https URLs are used", target)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, parsed.String(), strings.NewReader(oneClickBody))
	if err != nil {
		return errors.Wrap(err, "build unsubscribe request")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("User-Agent", "Postero")

	response, err := c.http.Do(request)
	if err != nil {
		return errors.Wrap(err, "send unsubscribe request")
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBytes))

	if response.StatusCode < 200 || response.StatusCode > 299 {
		return errors.Errorf("the list answered the unsubscribe request with HTTP %d", response.StatusCode)
	}
	return nil
}
