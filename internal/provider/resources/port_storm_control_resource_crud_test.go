package resources

// CRUD-level unit tests for the port storm-control resource on the fake
// client seam. Storm control deliberately reads live via
// GetPortStormControls, NOT the binary config backup: the cfg storm-rate
// array is multicast-only and cannot represent UL/Broadcast storms. Pinned
// bug classes: (1) Read drift mapping from the canned storm table and
// failed-read behavior, (2) Create happy path with exactly one recorded
// SetPortStormControl carrying the decoded storm-type bits, (3) ImportState
// ID handling, (4) rich domain validation (enabled/disabled consistency,
// rate ranges, storm type names) before any write.

import (
	"context"
	"errors"
	"sort"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil/fakeclient"
)

func TestPortStormControlReadMapsLiveStormTableToState(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.SetPortStormControls([]model.PortStormControl{{
		PortID:     3,
		Enabled:    true,
		RateKbps:   3008,
		StormTypes: []int{2, 4}, // multicast + broadcast
	}})

	stormResource := NewPortStormControlResource()
	configureTestResource(t, stormResource, fake)

	stale := crudState(t, stormResource, map[string]tftypesValue{
		"id":          attrString("3"),
		"port_id":     attrNumber(3),
		"enabled":     attrBool(false),
		"rate_kbps":   attrNumber(0),
		"storm_types": attrStringSet(),
	})
	response := &resource.ReadResponse{State: stale}

	stormResource.Read(ctx, resource.ReadRequest{State: stale}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics: %v", response.Diagnostics)
	}

	var refreshed portStormControlResourceModel
	crudDecode(t, ctx, response.State, &refreshed)
	if got := refreshed.ID.ValueString(); got != "3" {
		t.Errorf("id = %q, want 3", got)
	}
	if !refreshed.Enabled.ValueBool() {
		t.Errorf("enabled = false, want drifted true from GetPortStormControls")
	}
	if got := refreshed.RateKbps.ValueInt64(); got != 3008 {
		t.Errorf("rate_kbps = %d, want drifted 3008 from GetPortStormControls", got)
	}
	var stormTypes []string
	if diags := refreshed.StormTypes.ElementsAs(ctx, &stormTypes, false); diags.HasError() {
		t.Fatalf("StormTypes.ElementsAs() diagnostics: %v", diags)
	}
	sort.Strings(stormTypes)
	if len(stormTypes) != 2 || stormTypes[0] != "broadcast" || stormTypes[1] != "multicast" {
		t.Errorf("storm_types = %v, want [broadcast multicast] mapped from value bits [2 4]", stormTypes)
	}

	// Failure path: surface the storm-table error, keep state untouched.
	failingResource := NewPortStormControlResource()
	failingFake := fakeclient.New()
	failingFake.FailMethod(fakeclient.MethodGetPortStormControls, errors.New("switch unreachable"))
	configureTestResource(t, failingResource, failingFake)

	failureResponse := &resource.ReadResponse{State: stale}
	failingResource.Read(ctx, resource.ReadRequest{State: stale}, failureResponse)

	if !hasErrorWithSummary(failureResponse.Diagnostics, "Unable to read storm-control settings") {
		t.Fatalf("Read() diagnostics = %v, want an %q error", failureResponse.Diagnostics, "Unable to read storm-control settings")
	}
	if !failureResponse.State.Raw.Equal(stale.Raw) {
		t.Errorf("Read() overwrote state on failure: got %v, want unchanged", failureResponse.State.Raw)
	}
}

func TestPortStormControlCreateRecordsOneSetPortStormControl(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.SetPortStormControls([]model.PortStormControl{{
		PortID:     3,
		Enabled:    true,
		RateKbps:   3008,
		StormTypes: []int{2, 4},
	}})

	stormResource := NewPortStormControlResource()
	configureTestResource(t, stormResource, fake)

	response := &resource.CreateResponse{State: crudNullState(t, stormResource)}
	stormResource.Create(ctx, resource.CreateRequest{
		Plan: crudPlan(t, stormResource, map[string]tftypesValue{
			"port_id":     attrNumber(3),
			"enabled":     attrBool(true),
			"rate_kbps":   attrNumber(3008),
			"storm_types": attrStringSet("multicast", "broadcast"),
		}),
	}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Create() diagnostics: %v", response.Diagnostics)
	}

	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodSetPortStormControl {
		t.Fatalf("recorded writes = %+v, want exactly one SetPortStormControl", writes)
	}
	call := writes[0]
	if call.Args[0] != 3 {
		t.Errorf("port id arg = %v, want 3", call.Args[0])
	}
	if call.Args[1] != true {
		t.Errorf("enabled arg = %v, want true", call.Args[1])
	}
	if call.Args[2] != 3008 {
		t.Errorf("rate arg = %v, want 3008", call.Args[2])
	}
	typed, ok := call.Args[3].([]int)
	if !ok || len(typed) != 2 || typed[0] != 2 || typed[1] != 4 {
		t.Errorf("storm types arg = %+v, want decoded bits [2 4] (multicast, broadcast)", call.Args[3])
	}

	var created portStormControlResourceModel
	crudDecode(t, ctx, response.State, &created)
	if created.ID.ValueString() != "3" || !created.Enabled.ValueBool() || created.RateKbps.ValueInt64() != 3008 {
		t.Errorf("created state id/enabled/rate = %q/%v/%d, want refreshed from GetPortStormControls",
			created.ID.ValueString(), created.Enabled.ValueBool(), created.RateKbps.ValueInt64())
	}
}

func TestPortStormControlImportState(t *testing.T) {
	ctx := context.Background()

	stormResource := NewPortStormControlResource().(resource.ResourceWithImportState)
	configureTestResource(t, stormResource, fakeclient.New())

	tests := []struct {
		name       string
		importID   string
		wantErrors []string
		wantID     *string
		wantPortID *int64
	}{
		{name: "valid id", importID: "3", wantID: strPtr("3"), wantPortID: int64Ptr(3)},
		{name: "zero id rejected", importID: "0", wantErrors: []string{"Invalid port ID"}},
		{name: "negative id rejected", importID: "-1", wantErrors: []string{"Invalid port ID"}},
		{name: "non-numeric id rejected", importID: "abc",
			wantErrors: []string{"Invalid import identifier", "base-10 integer"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := &resource.ImportStateResponse{State: crudNullState(t, stormResource)}
			stormResource.ImportState(ctx, resource.ImportStateRequest{ID: test.importID}, response)

			for _, fragment := range test.wantErrors {
				if !hasErrorIncluding(response.Diagnostics, fragment) {
					t.Errorf("ImportState(%q) diagnostics = %v, want an error containing %q",
						test.importID, response.Diagnostics, fragment)
				}
			}

			var imported portStormControlResourceModel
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

func TestPortStormControlValidationRejectsBeforeAnyWrite(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name       string
		enabled    bool
		rateKbps   int64
		stormTypes []string
		wantErrors []string
	}{
		{
			name:       "zero rate while enabled",
			enabled:    true,
			rateKbps:   0,
			stormTypes: []string{"multicast"},
			wantErrors: []string{"Invalid storm-control rate"},
		},
		{
			name:       "no storm types while enabled",
			enabled:    true,
			rateKbps:   3008,
			stormTypes: []string{},
			wantErrors: []string{"Missing storm types"},
		},
		{
			name:       "nonzero rate while disabled",
			enabled:    false,
			rateKbps:   3008,
			stormTypes: []string{},
			wantErrors: []string{"Invalid disabled storm-control rate"},
		},
		{
			name:       "storm types while disabled",
			enabled:    false,
			rateKbps:   0,
			stormTypes: []string{"multicast"},
			wantErrors: []string{"Invalid disabled storm types"},
		},
		{
			name:       "unknown storm type name",
			enabled:    true,
			rateKbps:   3008,
			stormTypes: []string{"bogus"},
			wantErrors: []string{"Invalid storm type"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			injected := errors.New("any write would be a bug")
			fake := fakeclient.New()
			fake.FailMethod(fakeclient.MethodSetPortStormControl, injected)

			stormResource := NewPortStormControlResource()
			configureTestResource(t, stormResource, fake)

			response := &resource.CreateResponse{State: crudNullState(t, stormResource)}
			stormResource.Create(ctx, resource.CreateRequest{
				Plan: crudPlan(t, stormResource, map[string]tftypesValue{
					"port_id":     attrNumber(3),
					"enabled":     attrBool(test.enabled),
					"rate_kbps":   attrNumber(test.rateKbps),
					"storm_types": attrStringSet(test.stormTypes...),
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
