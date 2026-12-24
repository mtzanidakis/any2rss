// Package fetch is the HTTP client that all the sources share.
package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxBody = 10 << 20

// Error is a failed request. Reason is short and fit for the user of the feed,
// the full message is for the log.
type Error struct {
	Reason string
	URL    string
	Err    error
}

func (e *Error) Error() string {
	msg := fmt.Sprintf("get %s: %s", e.URL, e.Reason)
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *Error) Unwrap() error { return e.Err }

// Client fetches the documents of the sites.
type Client struct {
	http      *http.Client
	userAgent string
}

// New returns a client that spends at most timeout on one request.
func New(version string, timeout time.Duration) *Client {
	return &Client{
		// The default transport brings the proxy variables and gzip.
		http:      &http.Client{Timeout: timeout},
		userAgent: fmt.Sprintf("any2rss/%s (+https://github.com/mtzanidakis/any2rss)", version),
	}
}

// Get returns the body of u. Every error is an *Error.
func (c *Client) Get(ctx context.Context, u *url.URL) ([]byte, error) {
	fail := func(reason string, err error) ([]byte, error) {
		return nil, &Error{Reason: reason, URL: u.Redacted(), Err: err}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return fail("the request is not valid", err)
	}
	req.Header.Set("User-Agent", c.userAgent)

	resp, err := c.http.Do(req)
	if err != nil {
		return fail(networkReason(err), err)
	}
	defer func() { _ = resp.Body.Close() }()

	if strings.EqualFold(resp.Header.Get("Cf-Mitigated"), "challenge") {
		return fail("the site asks for a Cloudflare challenge, which any2rss cannot pass", nil)
	}
	if resp.StatusCode != http.StatusOK {
		return fail(strings.TrimSpace(fmt.Sprintf("the site answered with status %d %s",
			resp.StatusCode, http.StatusText(resp.StatusCode))), nil)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return fail(networkReason(err), err)
	}
	if len(body) > maxBody {
		return fail(fmt.Sprintf("the response is larger than %d MiB", maxBody>>20), nil)
	}
	return body, nil
}

func networkReason(err error) string {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "the site did not answer in time"
	}
	return "the request to the site failed"
}
