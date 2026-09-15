package webui_test

// CI-gated transport-envelope tests: they run real httptest dials, which the
// dev sandbox blocks, but they must compile via vet everywhere. They pin the
// re-login retry contract of the protected-request envelope:
// single re-auth with exactly-once retry, ErrLoginFailed on a rejected
// re-auth, ErrPageReturnedLogin after a retried login page, exactly-once
// write execution, and single-flight under concurrent expirations (-race).

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/webui"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil"
)

// switchSession simulates the switch's session authority: each successful
// logon issues a new epoch-cookie, and the epoch-bump route (/expire, e.g.
// a switch restart or admin logout) invalidates every cookie issued before
// it. Protected routes accept only the current epoch's cookie and answer
// with the login form otherwise. All counters are mutex-guarded.
type switchSession struct {
	mu        sync.Mutex
	epoch     int
	logonHits int
	views     map[string]int
	// bodies of every executed form write at the configured write route,
	// captured server-side; only reached when the session cookie was valid
	// (an intercepted write never appends).
	capturedWriteBodies []string
}

func (s *switchSession) logon() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logonHits
}

func (s *switchSession) viewCount(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.views[path]
}

func (s *switchSession) writeBodies() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.capturedWriteBodies...)
}

func (s *switchSession) handler(loginFailure, loginSuccess, systemInfo string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()

		if s.views == nil {
			s.views = make(map[string]int)
		}
		s.views[r.URL.Path]++

		switch r.URL.Path {
		case "/logon.cgi":
			s.logonHits++
			s.epoch++
			http.SetCookie(w, &http.Cookie{Name: "session", Value: strconv.Itoa(s.epoch), Path: "/"})
			_, _ = w.Write([]byte(loginSuccess))
		case "/expire":
			s.epoch++ // nobody's cookie matches anymore; no logon was called
			_, _ = w.Write([]byte("expired"))
		case "/SystemInfoRpm.htm":
			if got, _ := r.Cookie("session"); got == nil || got.Value != strconv.Itoa(s.epoch) {
				_, _ = w.Write([]byte(loginFailure))
				return
			}
			_, _ = w.Write([]byte(systemInfo))
		default:
			http.NotFound(w, r)
		}
	}
}

func newSwitchTestClient(t *testing.T, server *httptest.Server, username string) *webui.Client {
	t.Helper()

	return webui.New(client.Config{
		BaseURL:  server.URL,
		Username: username,
		Password: "password",
		Timeout:  2 * time.Second,
	})
}

func expireByGET(t *testing.T, server *httptest.Server) {
	t.Helper()

	resp, err := http.Get(server.URL + "/expire")
	if err != nil {
		t.Fatalf("/expire request error = %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
}

func fixture(t *testing.T, parts ...string) string {
	t.Helper()
	return testutil.ReadFixture(t, filepath.Join(parts...))
}

func TestTransportRetriesExpiredSessionOnce(t *testing.T) {
	systemInfo := fixture(t, "internal", "testing", "fixtures", "system_info.html")
	loginPage := fixture(t, "internal", "testing", "fixtures", "login_failure.html")
	logonOK := fixture(t, "internal", "testing", "fixtures", "login_success.html")

	var session switchSession
	server := httptest.NewServer(session.handler(loginPage, logonOK, systemInfo))
	defer server.Close()

	switchClient := newSwitchTestClient(t, server, "admin")

	ctx := context.Background()
	if err := switchClient.Authenticate(ctx); err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}

	// The session works before the out-of-band expiry (as if the switch
	// restarted), and a single re-auth + retry restores it.
	info, err := switchClient.GetSystemInfo(ctx)
	if err != nil {
		t.Fatalf("GetSystemInfo() before expiry error = %v", err)
	}
	if info.Description != "TL-SG108PE" {
		t.Fatalf("GetSystemInfo() before expiry = %q", info.Description)
	}
	expireByGET(t, server)

	info, err = switchClient.GetSystemInfo(ctx)
	if err != nil {
		t.Fatalf("GetSystemInfo() error = %v, want the single re-auth + retry to succeed", err)
	}
	if !strings.Contains(info.Description, "TL-SG108PE") {
		t.Errorf("GetSystemInfo() after retry = %+v, want the protected page through the retried session", info)
	}
	if got := session.logon(); got != 2 {
		t.Fatalf("logon hits = %d, want exactly 2 (initial login + one mid-request re-auth)", got)
	}
	if got := session.viewCount("/SystemInfoRpm.htm"); got != 3 {
		t.Fatalf("protected route views = %d, want exactly 3 (pre-expiry + original + one retry)", got)
	}
}

func TestTransportReauthRejectedReturnsErrLoginFailed(t *testing.T) {
	loginPage := fixture(t, "internal", "testing", "fixtures", "login_failure.html")

	// Both the protected route AND /logon.cgi serve the failing login form:
	// the re-auth is attempted with wrong credentials and must fail.
	var session switchSession
	server := httptest.NewServer(session.handler(loginPage, loginPage, ""))
	defer server.Close()

	switchClient := newSwitchTestClient(t, server, "admin")

	// No upfront Authenticate: the first protected request sees the login
	// page, the re-auth is rejected with the logonInfo failure, and the
	// envelope must surface that error instead of looping.
	_, err := switchClient.GetSystemInfo(context.Background())
	if err == nil {
		t.Fatal("expected the surfaced re-auth failure, got nil")
	}
	if !errors.Is(err, client.ErrLoginFailed) {
		t.Fatalf("error = %v, want an ErrLoginFailed wrap", err)
	}
	if !strings.Contains(err.Error(), "logonInfo=1") {
		t.Fatalf("error = %v, want the logonInfo=1 detail flavor", err)
	}
	if got := session.logon(); got != 1 {
		t.Fatalf("logon hits = %d, want exactly 1 (no retry loop)", got)
	}
	if got := session.viewCount("/SystemInfoRpm.htm"); got != 1 {
		t.Fatalf("protected hits = %d, want exactly 1", got)
	}
}

func TestTransportRetriedRequestStillLoginPageSurfacesErrPageReturnedLogin(t *testing.T) {
	loginPage := fixture(t, "internal", "testing", "fixtures", "login_failure.html")
	logonOK := fixture(t, "internal", "testing", "fixtures", "login_success.html")

	var session switchSession
	server := httptest.NewServer(session.handler(loginPage, logonOK, loginPage))
	defer server.Close()

	switchClient := newSwitchTestClient(t, server, "admin")

	ctx := context.Background()
	if err := switchClient.Authenticate(ctx); err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}

	// The protected route ALWAYS returns the login form here, so even after
	// the re-authentication succeeds the retried request lands again on the
	// login form — the envelope must surface ErrPageReturnedLogin.
	_, err := switchClient.GetSystemInfo(ctx)
	if err == nil {
		t.Fatal("expected ErrPageReturnedLogin after the retried login page, got nil")
	}
	if !errors.Is(err, client.ErrPageReturnedLogin) {
		t.Fatalf("error = %v, want the surfaced ErrPageReturnedLogin", err)
	}
	if got := session.logon(); got != 2 {
		t.Fatalf("logon hits = %d, want exactly 2 (initial login + one re-auth)", got)
	}
}

func TestTransportWriteRetriedExactlyOnce(t *testing.T) {
	portSetting := fixture(t, "internal", "testing", "fixtures", "port_setting.html")
	loginPage := fixture(t, "internal", "testing", "fixtures", "login_failure.html")
	logonOK := fixture(t, "internal", "testing", "fixtures", "login_success.html")

	// Write path: the /vlanPvidSet.cgi route must EXECUTE its op exactly
	// once even when the original attempt is intercepted by a stale session
	// (a login form never runs the code-behind).
	var session switchSession
	var executedWrites int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		session.mu.Lock()
		defer session.mu.Unlock()

		if session.views == nil {
			session.views = make(map[string]int)
		}
		session.views[r.URL.Path]++

		switch r.URL.Path {
		case "/logon.cgi":
			session.logonHits++
			session.epoch++
			http.SetCookie(w, &http.Cookie{Name: "session", Value: strconv.Itoa(session.epoch), Path: "/"})
			_, _ = w.Write([]byte(logonOK))
		case "/expire":
			session.epoch++
			_, _ = w.Write([]byte("expired"))
		case "/vlanPvidSet.cgi":
			if got, _ := r.Cookie("session"); got == nil || got.Value != strconv.Itoa(session.epoch) {
				// Stale session: the switch serves the login form and never
				// executed the write.
				_, _ = w.Write([]byte(loginPage))
				return
			}
			executedWrites++
			_, _ = w.Write([]byte(portSetting))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	switchClient := newSwitchTestClient(t, server, "admin")

	ctx := context.Background()
	if err := switchClient.Authenticate(ctx); err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	expireByGET(t, server)

	if err := switchClient.SetPortPVID(ctx, 2, 5); err != nil {
		t.Fatalf("SetPortPVID() error = %v", err)
	}
	if executedWrites != 1 {
		t.Fatalf("executed writes = %d, want exactly 1 (first attempt was intercepted by the login form)", executedWrites)
	}
	if got := session.viewCount("/vlanPvidSet.cgi"); got != 2 {
		t.Fatalf("write endpoint views = %d, want exactly 2 (intercepted original + one retried execution)", got)
	}
	if got := session.logon(); got != 2 {
		t.Fatalf("logon hits = %d, want exactly 2", got)
	}
}

func TestTransportWriteRetriedFormPreservesBody(t *testing.T) {
	qosBandwidth := fixture(t, "internal", "testing", "fixtures", "qos_bandwidth.html")
	loginPage := fixture(t, "internal", "testing", "fixtures", "login_failure.html")
	logonOK := fixture(t, "internal", "testing", "fixtures", "login_success.html")

	// Form-write path: the /qos_bandwidth_set.cgi POST itself must be the
	// intercepted request, so the retry carries the full form body. The
	// switch state read succeeds first and the server expires the session
	// right after it (as if the switch restarted mid-operation) — the
	// retried write must re-encode the form, not send an empty body.
	var session switchSession
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		session.mu.Lock()
		defer session.mu.Unlock()

		if session.views == nil {
			session.views = make(map[string]int)
		}
		session.views[r.URL.Path]++

		switch r.URL.Path {
		case "/logon.cgi":
			session.logonHits++
			session.epoch++
			http.SetCookie(w, &http.Cookie{Name: "session", Value: strconv.Itoa(session.epoch), Path: "/"})
			_, _ = w.Write([]byte(logonOK))
		case "/QosBandWidthControlRpm.htm":
			if got, _ := r.Cookie("session"); got == nil || got.Value != strconv.Itoa(session.epoch) {
				_, _ = w.Write([]byte(loginPage))
				return
			}
			_, _ = w.Write([]byte(qosBandwidth))
			session.epoch++ // expires the follow-up form write's session
		case "/qos_bandwidth_set.cgi":
			if got, _ := r.Cookie("session"); got == nil || got.Value != strconv.Itoa(session.epoch) {
				// Stale session: the switch serves the login form and never
				// executed the write.
				_, _ = w.Write([]byte(loginPage))
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			session.capturedWriteBodies = append(session.capturedWriteBodies, string(body))
			_, _ = w.Write([]byte(qosBandwidth))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	switchClient := newSwitchTestClient(t, server, "admin")

	ctx := context.Background()
	if err := switchClient.Authenticate(ctx); err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}

	// Port 3, no trunk groups in the fixture → selectedPortsForTrunk
	// returns []int{3}; the form is igrRate/egrRate/applay plus sel_3.
	if err := switchClient.SetPortBandwidthControl(ctx, 3, 1234, 5678); err != nil {
		t.Fatalf("SetPortBandwidthControl() error = %v", err)
	}

	if got := session.logon(); got != 2 {
		t.Fatalf("logon hits = %d, want exactly 2 (initial Authenticate + one mid-request re-auth)", got)
	}
	if got := session.viewCount("/qos_bandwidth_set.cgi"); got != 2 {
		t.Fatalf("write endpoint views = %d, want exactly 2 (intercepted original + one retried execution)", got)
	}

	bodies := session.writeBodies()
	if len(bodies) != 1 {
		t.Fatalf("captured executed form writes = %d (%#v), want exactly 1", len(bodies), bodies)
	}
	wantBody := url.Values{
		"igrRate": []string{"1234"},
		"egrRate": []string{"5678"},
		"applay":  []string{"Apply"},
		"sel_3":   []string{"1"},
	}.Encode()
	if bodies[0] == "" {
		t.Fatalf("captured form body is empty, want the re-encoded form %q", wantBody)
	}
	for _, field := range []string{"igrRate=1234", "egrRate=5678", "applay=Apply", "sel_3=1"} {
		if !strings.Contains(bodies[0], field) {
			t.Errorf("captured form body = %q, missing field %s", bodies[0], field)
		}
	}
	if bodies[0] != wantBody {
		t.Errorf("captured form body = %q, want exactly %q", bodies[0], wantBody)
	}
}

func TestTransportConcurrentExpiredRequestsSingleFlight(t *testing.T) {
	systemInfo := fixture(t, "internal", "testing", "fixtures", "system_info.html")
	loginPage := fixture(t, "internal", "testing", "fixtures", "login_failure.html")
	logonOK := fixture(t, "internal", "testing", "fixtures", "login_success.html")

	var session switchSession
	server := httptest.NewServer(session.handler(loginPage, logonOK, systemInfo))
	defer server.Close()

	switchClient := newSwitchTestClient(t, server, "admin")

	ctx := context.Background()
	if err := switchClient.Authenticate(ctx); err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	expireByGET(t, server)

	const parallel = 6
	var wg sync.WaitGroup
	results := make([]error, parallel)
	for index := range parallel {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, err := switchClient.GetSystemInfo(ctx)
			results[index] = err
		}(index)
	}
	wg.Wait()

	for index, err := range results {
		if err != nil {
			t.Errorf("goroutine %d GetSystemInfo() error = %v, want single-flight success", index, err)
		}
	}

	// One initial logon + exactly one mid-flight renewal despite six
	// concurrent expirations, thanks to the generation single-flight.
	if got := session.logon(); got != 2 {
		t.Fatalf("logon hits = %d, want exactly 2 under %d concurrent expiring requests", got, parallel)
	}
}
