// Package unsubscribe implements one-click list unsubscription (RFC 8058).
package unsubscribe

import (
	"context"
	"fmt"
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
	// maxRedirects bounds how often a moved endpoint is followed.
	maxRedirects = 3
	oneClickBody = "List-Unsubscribe=One-Click"
)

// Client posts one-click unsubscribe requests. It carries no cookie jar and
// never renders or fetches a page: a moved endpoint gets the same bare POST
// again, so the request proves only what the list already knows (that this
// address received its mail) and nothing about the reader.
type Client struct {
	http *http.Client
}

// NewClient returns a one-click unsubscribe client.
func NewClient() ports.UnsubscribeClient {
	return newClient(&http.Client{Timeout: requestTimeout})
}

// newClient hardens an HTTP client for unsubscribing: the client itself
// follows no redirects (OneClick decides what a redirect means) and keeps no
// cookie jar.
func newClient(client *http.Client) *Client {
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	client.Jar = nil
	return &Client{http: client}
}

// OneClick sends the RFC 8058 POST to an https URL. RFC 8058 forbids the
// list to redirect, yet lists do; the answer is read as HTTP defines it:
//   - 2xx: done;
//   - 303 See Other: the POST was processed and the result page is elsewhere,
//     which is not fetched: done;
//   - 301, 302, 307 and 308: the endpoint moved, so the same POST goes to the
//     new https address (at most maxRedirects times);
//   - anything else is a failure that names the host and the status.
func (c *Client) OneClick(ctx context.Context, target string) error {
	parsed, err := parseHTTPS(target)
	if err != nil {
		return err
	}
	for hop := 0; ; hop++ {
		status, location, err := c.post(ctx, parsed)
		if err != nil {
			return err
		}
		switch {
		case status >= 200 && status <= 299, status == http.StatusSeeOther:
			return nil
		case isMoved(status):
			if hop >= maxRedirects {
				return errors.Errorf("%s keeps redirecting the unsubscribe request", parsed.Host)
			}
			next, err := parsed.Parse(location)
			if err != nil || location == "" {
				return errors.Errorf("%s redirected the unsubscribe request without a usable address", parsed.Host)
			}
			if parsed, err = parseHTTPS(next.String()); err != nil {
				return errors.Errorf("%s redirected the unsubscribe request to a non-https address", next.Host)
			}
		default:
			return &StatusError{Host: parsed.Host, Status: status}
		}
	}
}

// StatusError is a list's refusal of the one-click request.
type StatusError struct {
	Host   string
	Status int
}

// Error reads `list.example answered 404 Not Found`.
func (e *StatusError) Error() string {
	if text := http.StatusText(e.Status); text != "" {
		return fmt.Sprintf("%s answered %d %s", e.Host, e.Status, text)
	}
	return fmt.Sprintf("%s answered HTTP %d", e.Host, e.Status)
}

// post sends one bare POST and returns the status and the Location header.
func (c *Client) post(ctx context.Context, target *url.URL) (int, string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), strings.NewReader(oneClickBody))
	if err != nil {
		return 0, "", errors.Wrap(err, "build unsubscribe request")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("User-Agent", "Postero")

	response, err := c.http.Do(request)
	if err != nil {
		return 0, "", errors.Wrapf(err, "send unsubscribe request to %s", target.Host)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBytes))
	return response.StatusCode, response.Header.Get("Location"), nil
}

func isMoved(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

func parseHTTPS(target string) (*url.URL, error) {
	parsed, err := url.Parse(target)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" {
		return nil, errors.Errorf("refusing to unsubscribe via %q: only https URLs are used", target)
	}
	return parsed, nil
}
