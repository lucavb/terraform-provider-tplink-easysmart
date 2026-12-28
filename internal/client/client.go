package client

import (
	"context"
	"net/http"
	"time"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/state"
)

type Config struct {
	BaseURL    string
	Username   string
	Password   string
	Timeout    time.Duration
	HTTPClient *http.Client
}

type Client interface {
	// Read seam. The eleven model-typed switch reads are unified in
	// state.Reader: the live Web UI client serves them from the .htm pages,
	// and the snapshot reader returned by Snapshot serves drift reads from
	// the decoded config backup. Apply-refresh paths may pass the client
	// itself wherever a state.Reader is expected.
	state.Reader

	// Snapshot eagerly fetches and decodes the binary config backup and
	// returns a state.Reader over it (one fetch per call, mirroring the
	// per-Read fetch of the pre-seam code). It is the only deep state read:
	// drift paths serve from the returned snapshot reader, apply-refresh
	// paths read through the client itself. Raw fetch/decode errors are
	// returned unchanged so callers map them to diagnostics instead of
	// silently falling back (ADR-0001).
	Snapshot(context.Context) (state.Reader, error)

	Authenticate(context.Context) error
	UpsertVLAN(context.Context, int, string, []int, []int) error
	DeleteVLAN(context.Context, int) error
	SetVLAN8021QEnabled(context.Context, bool) error
	SetPortPVID(context.Context, int, int) error
	UpdatePortSettings(context.Context, int, *bool, *int, *int) error
	UpdateIGMPSnooping(context.Context, bool, bool) error
	UpsertLAG(context.Context, int, []int) error
	DeleteLAG(context.Context, int) error
	UpdateQoSMode(context.Context, int) error
	SetPortQoSPriority(context.Context, int, int) error
	SetPortBandwidthControl(context.Context, int, int, int) error
	SetPortStormControl(context.Context, int, bool, int, []int) error
}
