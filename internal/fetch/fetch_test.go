package fetch

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

const proxiedURL = "http://news.example.com/feed"

// TestMain sets the proxy before the first request, because net/http reads the
// variables once. Requests to 127.0.0.1 never use a proxy.
func TestMain(m *testing.M) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.String() == proxiedURL {
			_, _ = io.WriteString(w, "from the proxy")
		}
	}))
	for _, name := range []string{"NO_PROXY", "no_proxy", "http_proxy"} {
		_ = os.Unsetenv(name)
	}
	_ = os.Setenv("HTTP_PROXY", proxy.URL)
	code := m.Run()
	proxy.Close()
	os.Exit(code)
}

func serve(t *testing.T, h http.HandlerFunc) *url.URL {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return mustParse(t, srv.URL+"/x?a=b")
}

func mustParse(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func compress(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestGet(t *testing.T) {
	t.Parallel()
	var agent, uri string
	u := serve(t, func(w http.ResponseWriter, r *http.Request) {
		agent, uri = r.UserAgent(), r.URL.RequestURI()
		_, _ = io.WriteString(w, "hello")
	})
	body, err := New("v1.2.3", time.Minute).Get(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "hello" {
		t.Errorf("body = %q", body)
	}
	if want := "any2rss/v1.2.3 (+https://github.com/mtzanidakis/any2rss)"; agent != want {
		t.Errorf("User-Agent = %q, want %q", agent, want)
	}
	if uri != "/x?a=b" {
		t.Errorf("request URI = %q", uri)
	}
}

func TestGetUsesTheProxy(t *testing.T) {
	t.Parallel()
	body, err := New("test", time.Minute).Get(t.Context(), mustParse(t, proxiedURL))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "from the proxy" {
		t.Errorf("body = %q, want the answer of the proxy", body)
	}
}

func TestGetSizeLimit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		size int
		gzip bool
		ok   bool
	}{
		{"at the limit", maxBody, false, true},
		{"over the limit", maxBody + 1, false, false},
		{"compressed at the limit", maxBody, true, true},
		{"compressed over the limit", maxBody + 1, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			payload := make([]byte, tt.size)
			if tt.gzip {
				payload = compress(t, payload)
			}
			u := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				if tt.gzip {
					w.Header().Set("Content-Encoding", "gzip")
				}
				_, _ = w.Write(payload)
			})
			body, err := New("test", time.Minute).Get(t.Context(), u)
			if tt.ok {
				if err != nil || len(body) != tt.size {
					t.Errorf("got %d bytes, %v", len(body), err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "larger than 10 MiB") || body != nil {
				t.Errorf("got %d bytes, %v; want only an error", len(body), err)
			}
		})
	}
}

func TestGetErrors(t *testing.T) {
	t.Parallel()
	status := func(code int, header ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			for i := 0; i < len(header); i += 2 {
				w.Header().Set(header[i], header[i+1])
			}
			w.WriteHeader(code)
			_, _ = io.WriteString(w, "body")
		}
	}
	const challenge = "the site asks for a Cloudflare challenge, which any2rss cannot pass"
	tests := []struct {
		name    string
		handler http.HandlerFunc
		reason  string
	}{
		{"not found", status(http.StatusNotFound), "the site answered with status 404 Not Found"},
		{"server error", status(http.StatusInternalServerError), "the site answered with status 500 Internal Server Error"},
		{"success without a document", status(http.StatusAccepted), "the site answered with status 202 Accepted"},
		{"unknown status", status(520), "the site answered with status 520"},
		{"challenge", status(http.StatusForbidden, "cf-mitigated", "challenge"), challenge},
		{"challenge with status 200", status(http.StatusOK, "cf-mitigated", "challenge"), challenge},
		{"plain 403", status(http.StatusForbidden, "cf-mitigated", "other"), "the site answered with status 403 Forbidden"},
		{
			"truncated body",
			func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "100")
				_, _ = io.WriteString(w, "short")
			},
			"the request to the site failed",
		},
		{
			"closed connection",
			func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
			"the request to the site failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u := serve(t, tt.handler)
			u.User = url.UserPassword("user", "secret")
			body, err := New("test", time.Minute).Get(t.Context(), u)
			var fetchErr *Error
			if !errors.As(err, &fetchErr) || body != nil {
				t.Fatalf("got %q, %v; want an *Error", body, err)
			}
			if fetchErr.Reason != tt.reason {
				t.Errorf("reason = %q, want %q", fetchErr.Reason, tt.reason)
			}
			if !strings.Contains(err.Error(), u.Host) || strings.Contains(err.Error(), "secret") {
				t.Errorf("error %q must have the URL without the password", err)
			}
		})
	}
}

func TestGetTimeout(t *testing.T) {
	t.Parallel()
	for name, partial := range map[string]string{"before the headers": "", "in the body": "partial"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := serve(t, func(w http.ResponseWriter, r *http.Request) {
				if partial != "" {
					_, _ = io.WriteString(w, partial)
					_ = http.NewResponseController(w).Flush()
				}
				<-r.Context().Done()
			})
			_, err := New("test", 50*time.Millisecond).Get(t.Context(), u)
			var fetchErr *Error
			if !errors.As(err, &fetchErr) || fetchErr.Reason != "the site did not answer in time" {
				t.Errorf("err = %v, want a timeout", err)
			}
		})
	}
}

func TestGetCanceled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	u := serve(t, func(http.ResponseWriter, *http.Request) { t.Error("the request was sent") })
	if _, err := New("test", time.Minute).Get(ctx, u); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}
