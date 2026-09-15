package webui

// Transport layer, split from the switch operations in client.go: HTTP
// client/session bootstrapping, the /logon.cgi authentication, and the
// protected-request envelope with its single-flight re-login retry.
// The session classification helpers live here too, folded in from the
// former internal/client/session package.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/state"
)

// ---- session response classification (folded from internal/client/session)

type LoginStatus int

const (
	LoginStatusUnknown LoginStatus = iota
	LoginStatusSuccess
	LoginStatusFailure
)

var logonInfoPattern = regexp.MustCompile(`var\s+logonInfo\s*=\s*new\s+Array\(\s*([0-9-]+)`)

func ClassifyLoginResponse(body string) (LoginStatus, int) {
	matches := logonInfoPattern.FindStringSubmatch(body)
	if len(matches) != 2 {
		return LoginStatusUnknown, -1
	}

	switch matches[1] {
	case "0":
		return LoginStatusSuccess, 0
	default:
		return LoginStatusFailure, 1
	}
}

func IsLoginPage(body string) bool {
	if status, _ := ClassifyLoginResponse(body); status != LoginStatusUnknown {
		return true
	}

	return regexp.MustCompile(`action="/logon\.cgi"|action=/logon\.cgi|name="password"|name=password`).MatchString(body)
}

// ---- client struct and session bootstrapping ------------------------------

type Client struct {
	baseURL    string
	username   string
	password   string
	httpClient *http.Client

	// reauthMu/reauthGen implement the single-flight re-login retry: the
	// generation is bumped after every successful mid-session
	// re-authentication, and only the goroutine whose recorded generation
	// is still current performs the re-login itself.
	reauthMu  sync.Mutex
	reauthGen uint64
}

// The live Get* methods are the live half of the unified read seam; they
// satisfy the state.Reader interface used for both post-apply refreshes
// (via the client itself) and the per-field fallbacks of the snapshot
// adapter.
var _ state.Reader = (*Client)(nil)

func New(cfg client.Config) *Client {
	httpClient := ensureSessionHTTPClient(cfg.HTTPClient, cfg.Timeout)

	return &Client{
		baseURL:    strings.TrimRight(cfg.BaseURL, "/"),
		username:   cfg.Username,
		password:   cfg.Password,
		httpClient: httpClient,
	}
}

// ensureSessionHTTPClient returns an HTTP client that preserves the session
// cookie issued by the switch Web UI during login.
func ensureSessionHTTPClient(httpClient *http.Client, timeout time.Duration) *http.Client {
	if httpClient == nil {
		return newSessionHTTPClient(timeout)
	}

	if httpClient.Jar != nil {
		if httpClient.Timeout == 0 {
			cloned := *httpClient
			cloned.Timeout = defaultHTTPTimeout(timeout)
			return &cloned
		}
		return httpClient
	}

	cloned := *httpClient
	cloned.Jar = newCookieJar()
	cloned.Timeout = defaultHTTPTimeout(cloned.Timeout)
	if cloned.Timeout == 0 {
		cloned.Timeout = defaultHTTPTimeout(timeout)
	}
	return &cloned
}

func newSessionHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: defaultHTTPTimeout(timeout),
		Jar:     newCookieJar(),
	}
}

func newCookieJar() http.CookieJar {
	jar, err := cookiejar.New(nil)
	if err != nil {
		panic(fmt.Sprintf("cookiejar.New: %v", err))
	}
	return jar
}

func defaultHTTPTimeout(timeout time.Duration) time.Duration {
	if timeout == 0 {
		return 10 * time.Second
	}
	return timeout
}

// Authenticate performs the provider's explicit login: a form POST to
// /logon.cgi whose session cookie the HTTP client's jar captures for all
// later requests. It is called once at provider Configure time; the
// mid-plan expiry path re-authenticates through reauth(), not here.
func (c *Client) Authenticate(ctx context.Context) error {
	form := url.Values{
		"username":  []string{c.username},
		"password":  []string{c.password},
		"cpassword": []string{""},
		"logon":     []string{"Login"},
	}

	body, err := c.doForm(ctx, "/logon.cgi", form)
	if err != nil {
		return err
	}

	status, code := ClassifyLoginResponse(body)
	if status != LoginStatusSuccess {
		return fmt.Errorf("%w: logonInfo=%d", client.ErrLoginFailed, code)
	}

	tflog.Debug(ctx, "switch login succeeded", map[string]any{
		"base_url": c.baseURL,
	})

	return nil
}

// ---- protected-request envelope with re-login retry ------------------------

// protectedRequest performs the session-protected request/response round
// trip shared by every switch operation:
//
//  1. send the request,
//  2. if the response is a login page, renew the session (single-flight)
//     and retry the original request exactly once,
//  3. if the retried response is still a login page, fail with
//     client.ErrPageReturnedLogin.
//
// Retry safety: a login-page response means the switch never processed the
// request — the Web UI serves the login form before any page or Set.cgi
// handler runs, so nothing was applied. Retrying the original request
// (including writes) after a successful re-authentication therefore cannot
// double-execute; it can only execute the first time (test (d) pins this by
// counting server-side executions).
func (c *Client) protectedRequest(ctx context.Context, method string, path string, contentType string, body io.Reader) ([]byte, error) {
	var payload []byte
	if body != nil {
		var readErr error
		payload, readErr = io.ReadAll(body)
		if readErr != nil {
			return nil, fmt.Errorf("reading request body: %w", readErr)
		}
	}

	generation := c.generation()
	for attempt := 0; ; attempt++ {
		// Rebuild the body reader per attempt: the previous attempt
		// consumed it to EOF, and reusing the drained reader would
		// send an empty body on the retry, silently dropping form
		// writes (nil keeps GET-style no-body semantics exact).
		var bodyReader io.Reader
		if len(payload) > 0 {
			bodyReader = bytes.NewReader(payload)
		}

		raw, err := c.doRequestRaw(ctx, method, path, contentType, bodyReader)
		if err != nil {
			return nil, err
		}

		if !IsLoginPage(string(raw)) {
			return raw, nil
		}

		if attempt > 0 {
			return nil, client.ErrPageReturnedLogin
		}
		if err := c.reauth(ctx, generation); err != nil {
			return nil, err
		}
	}
}

// reauth renews the session single-flight under the mutex: if gen is still
// the current generation, this goroutine performs the re-login and bumps
// the generation; otherwise another goroutine already renewed the session
// after our first attempt and we simply retry against the fresh cookie.
// A failed re-login surfaces the Authenticate error (ErrLoginFailed
// semantics visible to the caller).
func (c *Client) reauth(ctx context.Context, gen uint64) error {
	c.reauthMu.Lock()
	defer c.reauthMu.Unlock()

	if c.reauthGen != gen {
		return nil
	}
	if err := c.Authenticate(ctx); err != nil {
		return err
	}
	c.reauthGen++
	return nil
}

func (c *Client) generation() uint64 {
	c.reauthMu.Lock()
	defer c.reauthMu.Unlock()
	return c.reauthGen
}

func (c *Client) fetchProtectedPage(ctx context.Context, path string) (string, error) {
	raw, err := c.protectedRequest(ctx, http.MethodGet, path, "", nil)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (c *Client) doProtectedQuery(ctx context.Context, path string, query url.Values) (string, error) {
	raw, err := c.protectedRequest(ctx, http.MethodGet, path+"?"+query.Encode(), "", nil)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (c *Client) doProtectedForm(ctx context.Context, path string, form url.Values) (string, error) {
	raw, err := c.protectedRequest(ctx, http.MethodPost, path, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// fetchProtectedRaw performs a GET against a session-protected route and
// returns the raw response bytes. It delegates to protectedRequest: a
// login-page response triggers the single-flight re-login and exactly one
// retry, and only a still-login-page response after that retry fails with
// client.ErrPageReturnedLogin — so the config-backup fetch it serves can
// trigger a mid-plan re-authentication.
func (c *Client) fetchProtectedRaw(ctx context.Context, path string) ([]byte, error) {
	return c.protectedRequest(ctx, http.MethodGet, path, "", nil)
}

func (c *Client) doForm(ctx context.Context, path string, form url.Values) (string, error) {
	return c.doRequest(ctx, http.MethodPost, path, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
}

// doRequest performs an UNPROTECTED request (the login form itself); only
// protectedRequest wraps requests with login-page detection and retrying.
func (c *Client) doRequest(ctx context.Context, method string, path string, contentType string, body io.Reader) (string, error) {
	raw, err := c.doRequestRaw(ctx, method, path, contentType, body)
	return string(raw), err
}

// doRequestRaw performs an HTTP request using the session-bound client and
// returns the raw response bytes without any text or charset conversion.
func (c *Client) doRequestRaw(ctx context.Context, method string, path string, contentType string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("unexpected status %d from %s", resp.StatusCode, path)
	}

	return raw, nil
}
