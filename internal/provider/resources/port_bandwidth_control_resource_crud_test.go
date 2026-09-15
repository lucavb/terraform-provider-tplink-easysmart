package resources

// CRUD-level unit tests for the port bandwidth-control resource on the fake
// client seam. Pinned bug classes: (1) Read drift mapping from the backup
// (sal_rate ingress/egress tables) and failed-backup behavior, (2) Create
// happy path with exactly one recorded SetPortBandwidthControl, whose
// created state provably comes from the post-apply refresh rather than
// echoing the plan, (3) ImportState ID handling, (4) domain validation
// (port id, 0-1000000 rate range) before any write.

import (
	"context"
	"errors"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil/fakeclient"
)

func TestPortBandwidthControlReadMapsConfigBackupToState(t *testing.T) {
	ctx := context.Background()

	// The drift read now serves from the unified read seam: the fake's
	// Snapshot returns a reader over the same canned models, which here
	// mirror exactly what a parsed backup contains for port 2.
	fake := fakeclient.New()
	fake.SetPortBandwidthControls([]model.PortBandwidthControl{{
		PortID:          2,
		IngressRateKbps: 1024,
		EgressRateKbps:  1984,
	}})

	bandwidthResource := NewPortBandwidthControlResource()
	configureTestResource(t, bandwidthResource, fake)

	stale := crudState(t, bandwidthResource, map[string]tftypesValue{
		"id":                attrString("2"),
		"port_id":           attrNumber(2),
		"ingress_rate_kbps": attrNumber(999999),
		"egress_rate_kbps":  attrNumber(999999),
	})
	response := &resource.ReadResponse{State: stale}

	bandwidthResource.Read(ctx, resource.ReadRequest{State: stale}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics: %v", response.Diagnostics)
	}

	var refreshed portBandwidthControlResourceModel
	crudDecode(t, ctx, response.State, &refreshed)
	if got := refreshed.IngressRateKbps.ValueInt64(); got != 1024 {
		t.Errorf("ingress_rate_kbps = %d, want drifted 1024 from cfg.BandwidthRates", got)
	}
	if got := refreshed.EgressRateKbps.ValueInt64(); got != 1984 {
		t.Errorf("egress_rate_kbps = %d, want drifted 1984 from cfg.BandwidthRates", got)
	}
	if got := refreshed.ID.ValueString(); got != "2" {
		t.Errorf("id = %q, want 2", got)
	}

	// Failure path: surface the snapshot error, keep state untouched.
	failingResource := NewPortBandwidthControlResource()
	failingFake := fakeclient.New()
	failingFake.FailSnapshot(errors.New("switch unreachable"))
	configureTestResource(t, failingResource, failingFake)

	failureResponse := &resource.ReadResponse{State: stale}
	failingResource.Read(ctx, resource.ReadRequest{State: stale}, failureResponse)

	if !hasErrorWithSummary(failureResponse.Diagnostics, "Unable to read config backup") {
		t.Fatalf("Read() diagnostics = %v, want an %q error", failureResponse.Diagnostics, "Unable to read config backup")
	}
	if !failureResponse.State.Raw.Equal(stale.Raw) {
		t.Errorf("Read() overwrote state on failure: got %v, want unchanged", failureResponse.State.Raw)
	}
}

func TestPortBandwidthControlCreateRecordsOneSetPortBandwidthControl(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.SetPortBandwidthControls([]model.PortBandwidthControl{{
		PortID:          2,
		IngressRateKbps: 1024,
		EgressRateKbps:  1984,
	}})

	bandwidthResource := NewPortBandwidthControlResource()
	configureTestResource(t, bandwidthResource, fake)

	response := &resource.CreateResponse{State: crudNullState(t, bandwidthResource)}
	bandwidthResource.Create(ctx, resource.CreateRequest{
		Plan: crudPlan(t, bandwidthResource, map[string]tftypesValue{
			"port_id":           attrNumber(2),
			"ingress_rate_kbps": attrNumber(1024),
			"egress_rate_kbps":  attrNumber(1984),
		}),
	}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Create() diagnostics: %v", response.Diagnostics)
	}

	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodSetPortBandwidthControl {
		t.Fatalf("recorded writes = %+v, want exactly one SetPortBandwidthControl", writes)
	}
	if writes[0].Args[0] != 2 || writes[0].Args[1] != 1024 || writes[0].Args[2] != 1984 {
		t.Errorf("SetPortBandwidthControl args = %+v, want (2, 1024, 1984)", writes[0].Args)
	}

	var created portBandwidthControlResourceModel
	crudDecode(t, ctx, response.State, &created)
	if created.ID.ValueString() != "2" || created.IngressRateKbps.ValueInt64() != 1024 || created.EgressRateKbps.ValueInt64() != 1984 {
		t.Errorf("created state id/ingress/egress = %q/%d/%d, want refreshed from GetPortBandwidthControls",
			created.ID.ValueString(), created.IngressRateKbps.ValueInt64(), created.EgressRateKbps.ValueInt64())
	}
}

// TestPortBandwidthControlCreateServesStateFromPostApplyRefresh pins where
// the created state comes from: with canned rates that DIFFER from the plan,
// the created state must equal the canned values, proving it is the
// post-apply refresh rather than an echo of the plan.
func TestPortBandwidthControlCreateServesStateFromPostApplyRefresh(t *testing.T) {
	ctx := context.Background()

	// Canned 512/512 vs planned 1024/1984 (both inside the 0-1000000 range).
	fake := fakeclient.New()
	fake.SetPortBandwidthControls([]model.PortBandwidthControl{{
		PortID:          2,
		IngressRateKbps: 512,
		EgressRateKbps:  512,
	}})

	bandwidthResource := NewPortBandwidthControlResource()
	configureTestResource(t, bandwidthResource, fake)

	response := &resource.CreateResponse{State: crudNullState(t, bandwidthResource)}
	bandwidthResource.Create(ctx, resource.CreateRequest{
		Plan: crudPlan(t, bandwidthResource, map[string]tftypesValue{
			"port_id":           attrNumber(2),
			"ingress_rate_kbps": attrNumber(1024),
			"egress_rate_kbps":  attrNumber(1984),
		}),
	}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Create() diagnostics: %v", response.Diagnostics)
	}

	// The write must still carry the planned rates.
	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodSetPortBandwidthControl {
		t.Fatalf("recorded writes = %+v, want exactly one SetPortBandwidthControl", writes)
	}
	if writes[0].Args[0] != 2 || writes[0].Args[1] != 1024 || writes[0].Args[2] != 1984 {
		t.Errorf("SetPortBandwidthControl args = %+v, want (2, 1024, 1984)", writes[0].Args)
	}

	var created portBandwidthControlResourceModel
	crudDecode(t, ctx, response.State, &created)
	if created.IngressRateKbps.ValueInt64() != 512 || created.EgressRateKbps.ValueInt64() != 512 {
		t.Errorf("created state ingress/egress = %d/%d, want the canned 512/512 from GetPortBandwidthControls, proving the state is refreshed, not echoed from the plan",
			created.IngressRateKbps.ValueInt64(), created.EgressRateKbps.ValueInt64())
	}
	if created.ID.ValueString() != "2" {
		t.Errorf("created state id = %q, want 2", created.ID.ValueString())
	}
}

func TestPortBandwidthControlImportState(t *testing.T) {
	ctx := context.Background()

	bandwidthResource := NewPortBandwidthControlResource().(resource.ResourceWithImportState)
	configureTestResource(t, bandwidthResource, fakeclient.New())

	tests := []struct {
		name       string
		importID   string
		wantErrors []string
		wantID     *string
		wantPortID *int64
	}{
		{name: "valid id", importID: "2", wantID: strPtr("2"), wantPortID: int64Ptr(2)},
		{name: "zero id rejected", importID: "0", wantErrors: []string{"Invalid port ID"}},
		{name: "negative id rejected", importID: "-1", wantErrors: []string{"Invalid port ID"}},
		{name: "non-numeric id rejected", importID: "abc",
			wantErrors: []string{"Invalid import identifier", "base-10 integer"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := &resource.ImportStateResponse{State: crudNullState(t, bandwidthResource)}
			bandwidthResource.ImportState(ctx, resource.ImportStateRequest{ID: test.importID}, response)

			for _, fragment := range test.wantErrors {
				if !hasErrorIncluding(response.Diagnostics, fragment) {
					t.Errorf("ImportState(%q) diagnostics = %v, want an error containing %q",
						test.importID, response.Diagnostics, fragment)
				}
			}

			var imported portBandwidthControlResourceModel
			crudDecode(t, ctx, response.State, &imported)
			if test.wantID != nil {
				if response.Diagnostics.HasError() {
					t.Fatalf("ImportState(%q) diagnostics: %v", test.importID, response.Diagnostics)
				}
				if got := imported.ID.ValueString(); got != *test.wantID {
					t.Errorf("id = %q, want %q", got, *test.wantID)
				}
				if got := imported.PortID.ValueInt64(); got != *test.wantPortID {
					t.Errorf("port_id = %d, want %d", got, *test.wantPortID)
				}
				return
			}
			if !imported.ID.IsNull() || !imported.PortID.IsNull() {
				t.Errorf("ImportState(%q) set attributes: id=%v port_id=%v, want null",
					test.importID, imported.ID, imported.PortID)
			}
		})
	}
}

func TestPortBandwidthControlValidationRejectsBeforeAnyWrite(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name       string
		ingress    int64
		egress     int64
		wantErrors []string
	}{
		{name: "ingress over maximum", ingress: 1000001, egress: 0, wantErrors: []string{"Invalid ingress rate"}},
		{name: "ingress negative", ingress: -1, egress: 0, wantErrors: []string{"Invalid ingress rate"}},
		{name: "egress over maximum", ingress: 0, egress: 1000001, wantErrors: []string{"Invalid egress rate"}},
		{name: "egress negative", ingress: 0, egress: -5, wantErrors: []string{"Invalid egress rate"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			injected := errors.New("any write would be a bug")
			fake := fakeclient.New()
			fake.FailMethod(fakeclient.MethodSetPortBandwidthControl, injected)

			bandwidthResource := NewPortBandwidthControlResource()
			configureTestResource(t, bandwidthResource, fake)

			response := &resource.CreateResponse{State: crudNullState(t, bandwidthResource)}
			bandwidthResource.Create(ctx, resource.CreateRequest{
				Plan: crudPlan(t, bandwidthResource, map[string]tftypesValue{
					"port_id":           attrNumber(2),
					"ingress_rate_kbps": attrNumber(test.ingress),
					"egress_rate_kbps":  attrNumber(test.egress),
				}),
			}, response)

			for _, fragment := range test.wantErrors {
				if !hasErrorIncluding(response.Diagnostics, fragment) {
					t.Errorf("Create() diagnostics = %v, want an error containing %q", response.Diagnostics, fragment)
				}
			}
			if got := len(fake.Writes()); got != 0 {
				t.Fatalf("len(fake.Writes()) = %d, want 0: validation must reject before any client write", got)
			}
		})
	}
}
