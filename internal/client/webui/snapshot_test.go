package webui_test

// Snapshot coverage for the unified read seam's live half: the httptest
// server serves the verified config-backup .bin just like the previous
// GetConfigBackup-path tests served it, and the returned state.Reader must
// map the fixture's decoded state and refuse unsupported domains.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/state"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/webui"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil"
)

const configBackRoute = "/config_back.cgi?btnBackup=Backup+Config"

func TestClient_SnapshotServesBackupReader(t *testing.T) {
	backupBin := testutil.ReadFixture(t, filepath.Join("internal", "client", "parser", "testdata", "config_baseline.bin"))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/config_back.cgi":
			if r.URL.Query().Get("btnBackup") == "" {
				http.NotFound(w, r)
				return
			}
			header := w.Header()
			header.Set("Content-Type", "application/octet-stream")
			header.Set("Content-Length", strconv.Itoa(len(backupBin)))
			_, _ = w.Write([]byte(backupBin))
		default:
			_, _ = w.Write([]byte("Success")) // login page detector: not a login form
		}
	}))
	defer server.Close()

	switchClient := webui.New(client.Config{
		BaseURL:  server.URL,
		Username: "admin",
		Password: "password",
		Timeout:  2 * time.Second,
	})

	// A protected fetch without a session cookie is fine for raw routes:
	// unlike the .htm pages, config_back.cgi has no login-page markup to
	// reject, matching live switch behavior where the cookie is accepted.

	ctx := context.Background()
	reader, err := switchClient.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}

	// A read through the returned Reader must serve the decoded backup.
	table, err := reader.GetVLANs(ctx)
	if err != nil {
		t.Fatalf("reader.GetVLANs() error = %v", err)
	}
	if len(table.VLANs) != 6 {
		t.Fatalf("VLAN count = %d, want 6 from the baseline fixture", len(table.VLANs))
	}
	if want := []int{1, 5, 7, 8}; len(table.VLANs[1].TaggedPorts) != len(want) {
		t.Fatalf("VLAN 4094 tagged ports = %#v, want %v", table.VLANs[1].TaggedPorts, want)
	} else {
		for idx, port := range want {
			if table.VLANs[1].TaggedPorts[idx] != port {
				t.Fatalf("VLAN 4094 tagged ports = %#v, want %v", table.VLANs[1].TaggedPorts, want)
			}
		}
	}

	pvids, err := reader.GetPVIDs(ctx)
	if err != nil {
		t.Fatalf("reader.GetPVIDs() error = %v", err)
	}
	if len(pvids) != 8 || pvids[0].PortID != 1 || pvids[0].PVID != 1 {
		t.Fatalf("unexpected PVIDs from the snapshot reader = %#v", pvids)
	}

	mode, err := reader.GetQoSMode(ctx)
	if err != nil {
		t.Fatalf("reader.GetQoSMode() error = %v", err)
	}
	if mode.ID != "qos" || mode.Mode != 0 {
		t.Fatalf("unexpected QoS mode from the snapshot reader = %+v", mode)
	}

	// Unsupported domains must be refused with the seam's sentinel so
	// callers surface them instead of silently zero-filling.
	if _, err := reader.GetLAGs(ctx); !errors.Is(err, state.ErrUnsupportedRead) {
		t.Fatalf("reader.GetLAGs() error = %v, want ErrUnsupportedRead", err)
	}
	if _, err := reader.GetPortStormControls(ctx); !errors.Is(err, state.ErrUnsupportedRead) {
		t.Fatalf("reader.GetPortStormControls() error = %v, want ErrUnsupportedRead", err)
	}
}

func TestClient_SnapshotSurfacesFetchAndDecodeErrors(t *testing.T) {
	t.Run("login page instead of backup", func(t *testing.T) {
		loginFailure := testutil.ReadFixture(t, filepath.Join("internal", "testing", "fixtures", "login_failure.html"))
		loginSuccess := testutil.ReadFixture(t, filepath.Join("internal", "testing", "fixtures", "login_success.html"))

		// /logon.cgi answers the re-login retry with success so the retried
		// request hits the still-login-page path; the assertion below pins
		// exactly that ErrPageReturnedLogin outcome.
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/logon.cgi" {
				_, _ = w.Write([]byte(loginSuccess))
				return
			}
			_, _ = w.Write([]byte(loginFailure))
		}))
		defer server.Close()

		switchClient := webui.New(client.Config{
			BaseURL:  server.URL,
			Username: "admin",
			Password: "password",
			Timeout:  2 * time.Second,
		})

		reader, err := switchClient.Snapshot(context.Background())
		if err == nil {
			t.Fatal("Snapshot() expected an error when the route returns the login page")
		}
		if reader != nil {
			t.Fatalf("Snapshot() reader = %v, want nil on error", reader)
		}
		if !errors.Is(err, client.ErrPageReturnedLogin) {
			t.Fatalf("Snapshot() error = %v, want the surfaced ErrPageReturnedLogin", err)
		}
	})

	t.Run("undecodable payload", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("not a config backup"))
		}))
		defer server.Close()

		switchClient := webui.New(client.Config{
			BaseURL:  server.URL,
			Username: "admin",
			Password: "password",
			Timeout:  2 * time.Second,
		})

		if _, err := switchClient.Snapshot(context.Background()); err == nil {
			t.Fatal("Snapshot() expected a decode error for garbage payload")
		}
	})
}
