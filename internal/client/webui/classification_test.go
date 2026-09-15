package webui_test

// Direct unit tests for the session classifiers on the transport envelope:
// no HTTP server involved, they run everywhere (not just CI). They pin the
// logonInfo decoding of ClassifyLoginResponse against the real Web UI login
// fixtures, and the marker set of IsLoginPage together with its current
// "any recognized logonInfo counts as a login page" semantics.

import (
	"testing"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/webui"
)

func TestClassifyLoginResponse(t *testing.T) {
	logonOK := fixture(t, "internal", "testing", "fixtures", "login_success.html")
	loginPage := fixture(t, "internal", "testing", "fixtures", "login_failure.html")
	systemInfo := fixture(t, "internal", "testing", "fixtures", "system_info.html")

	tests := []struct {
		name       string
		body       string
		wantStatus webui.LoginStatus
		wantCode   int
	}{
		{
			name:       "success body (logonInfo=0)",
			body:       logonOK,
			wantStatus: webui.LoginStatusSuccess,
			wantCode:   0,
		},
		{
			name:       "rejected body (logonInfo=1)",
			body:       loginPage,
			wantStatus: webui.LoginStatusFailure,
			wantCode:   1,
		},
		{
			name:       "protected page without logonInfo",
			body:       systemInfo,
			wantStatus: webui.LoginStatusUnknown,
			wantCode:   -1,
		},
		{
			// Pins CURRENT behavior: the classifier hardcodes code 1 for
			// any non-zero logonInfo match; -3 is not a code the switch
			// actually sends.
			name:       "hypothetical logonInfo=-3",
			body:       "var logonInfo = new Array(\n-3,\n0,0);",
			wantStatus: webui.LoginStatusFailure,
			wantCode:   1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, code := webui.ClassifyLoginResponse(tt.body)
			if status != tt.wantStatus {
				t.Errorf("ClassifyLoginResponse() status = %v, want %v", status, tt.wantStatus)
			}
			if code != tt.wantCode {
				t.Errorf("ClassifyLoginResponse() code = %d, want %d", code, tt.wantCode)
			}
		})
	}
}

func TestIsLoginPage(t *testing.T) {
	systemInfo := fixture(t, "internal", "testing", "fixtures", "system_info.html")
	logonOK := fixture(t, "internal", "testing", "fixtures", "login_success.html")

	tests := []struct {
		name string
		body string
		want bool
	}{
		{
			name: "login form with quoted action",
			body: `<html><form action="/logon.cgi" method="post"></form></html>`,
			want: true,
		},
		{
			name: "login form with unquoted action",
			body: `<html><form action=/logon.cgi method=post></form></html>`,
			want: true,
		},
		{
			name: "password field with quoted name",
			body: `<html><input type="password" name="password" /></html>`,
			want: true,
		},
		{
			name: "password field with unquoted name",
			body: `<html><input type=password name=password></html>`,
			want: true,
		},
		{
			name: "normal protected page",
			body: systemInfo,
			want: false,
		},
		{
			// Any recognized logonInfo classifies as a login page,
			// including the SUCCESS marker itself — current semantics,
			// folded verbatim from the former internal/client/session
			// package.
			name: "body with the logonInfo success marker",
			body: logonOK,
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := webui.IsLoginPage(tt.body); got != tt.want {
				t.Errorf("IsLoginPage() = %v, want %v", got, tt.want)
			}
		})
	}
}
