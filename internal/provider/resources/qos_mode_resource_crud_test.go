package resources

// CRUD-level unit tests for the QoS mode resource on the fake client seam.
// Pinned bug classes: (1) Read drift mapping from the binary config backup
// (live-poke-proven qosMode = 6 - byte@0x847), (2) Create happy path with
// exactly one recorded UpdateQoSMode carrying the UI enum, (3) ImportState:
// singleton id-locked ("qos"), imports by id, not by mode, (4) domain
// validation of the mode string before any write.

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil/fakeclient"
)

func TestQoSModeReadMapsConfigBackupToState(t *testing.T) {
	ctx := context.Background()

	// The drift read now serves from the unified read seam: the fake's
	// Snapshot returns a reader over the same canned models, which here
	// mirror exactly what a parsed backup contains for the DSCP/802.1P
	// mode capture.
	fake := fakeclient.New()
	fake.SetQoSMode(model.QoSMode{ID: "qos", Mode: 2})

	modeResource := NewQoSModeResource()
	configureTestResource(t, modeResource, fake)

	response := &resource.ReadResponse{State: crudNullState(t, modeResource)}
	modeResource.Read(ctx, resource.ReadRequest{State: crudNullState(t, modeResource)}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics: %v", response.Diagnostics)
	}

	var refreshed qosModeResourceModel
	crudDecode(t, ctx, response.State, &refreshed)
	if refreshed.ID.ValueString() != qosModeID {
		t.Errorf("id = %q, want singleton id %q", refreshed.ID.ValueString(), qosModeID)
	}
	if got := refreshed.Mode.ValueString(); got != "dscp_dot1p_based" {
		t.Errorf("mode = %q, want drifted %q from cfg.QosMode = 2", got, "dscp_dot1p_based")
	}

	// Failure path: surface the snapshot error, keep state untouched.
	failingResource := NewQoSModeResource()
	failingFake := fakeclient.New()
	failingFake.FailSnapshot(errors.New("switch unreachable"))
	configureTestResource(t, failingResource, failingFake)

	blank := crudNullState(t, modeResource)
	failureResponse := &resource.ReadResponse{State: blank}
	failingResource.Read(ctx, resource.ReadRequest{State: blank}, failureResponse)

	if !hasErrorWithSummary(failureResponse.Diagnostics, "Unable to read config backup") {
		t.Fatalf("Read() diagnostics = %v, want an %q error", failureResponse.Diagnostics, "Unable to read config backup")
	}
	if !failureResponse.State.Raw.Equal(blank.Raw) {
		t.Errorf("Read() overwrote state on failure: got %v, want unchanged", failureResponse.State.Raw)
	}
}

func TestQoSModeCreateRecordsOneUpdateQoSMode(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.SetQoSMode(model.QoSMode{Mode: 1})

	modeResource := NewQoSModeResource()
	configureTestResource(t, modeResource, fake)

	response := &resource.CreateResponse{State: crudNullState(t, modeResource)}
	modeResource.Create(ctx, resource.CreateRequest{
		Plan: crudPlan(t, modeResource, map[string]tftypesValue{
			"mode": attrString("dot1p_based"),
		}),
	}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Create() diagnostics: %v", response.Diagnostics)
	}

	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodUpdateQoSMode {
		t.Fatalf("recorded writes = %+v, want exactly one UpdateQoSMode", writes)
	}
	if writes[0].Args[0] != 1 {
		t.Errorf("UpdateQoSMode arg = %v, want the UI enum 1 for dot1p_based", writes[0].Args[0])
	}

	// State must be refreshed from the canned .htm mode read.
	var created qosModeResourceModel
	crudDecode(t, ctx, response.State, &created)
	if created.Mode.ValueString() != "dot1p_based" {
		t.Errorf("created state mode = %q, want refreshed %q", created.Mode.ValueString(), "dot1p_based")
	}
}

func TestQoSModeImportState(t *testing.T) {
	ctx := context.Background()

	modeResource := NewQoSModeResource().(resource.ResourceWithImportState)
	configureTestResource(t, modeResource, fakeclient.New())

	tests := []struct {
		name       string
		importID   string
		wantErrors []string
		wantID     *string
	}{
		{name: "valid sentinel id", importID: qosModeID, wantID: strPtr(qosModeID)},
		{name: "wrong id rejected", importID: "bogus", wantErrors: []string{"Invalid import identifier", qosModeID, fmt.Sprintf("got %q", "bogus")}},
		{name: "numeric id rejected", importID: "0", wantErrors: []string{"Invalid import identifier", qosModeID, fmt.Sprintf("got %q", "0")}},
		{name: "negative id rejected", importID: "-1", wantErrors: []string{"Invalid import identifier", qosModeID, fmt.Sprintf("got %q", "-1")}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := &resource.ImportStateResponse{State: crudNullState(t, modeResource)}
			modeResource.ImportState(ctx, resource.ImportStateRequest{ID: test.importID}, response)

			for _, fragment := range test.wantErrors {
				if !hasErrorIncluding(response.Diagnostics, fragment) {
					t.Errorf("ImportState(%q) diagnostics = %v, want an error containing %q",
						test.importID, response.Diagnostics, fragment)
				}
			}

			var imported qosModeResourceModel
			crudDecode(t, ctx, response.State, &imported)
			if test.wantID != nil {
				if response.Diagnostics.HasError() {
					t.Fatalf("ImportState(%q) diagnostics: %v", test.importID, response.Diagnostics)
				}
				if got := imported.ID.ValueString(); got != *test.wantID {
					t.Errorf("id = %q, want %q", got, *test.wantID)
				}
				return
			}
			if !imported.ID.IsNull() {
				t.Errorf("id = %q, want null after a rejected import", imported.ID.ValueString())
			}
		})
	}
}

func TestQoSModeValidationRejectsUnknownModeBeforeAnyWrite(t *testing.T) {
	ctx := context.Background()

	injected := errors.New("any write would be a bug")
	fake := fakeclient.New()
	fake.FailMethod(fakeclient.MethodUpdateQoSMode, injected)

	modeResource := NewQoSModeResource()
	configureTestResource(t, modeResource, fake)

	response := &resource.CreateResponse{State: crudNullState(t, modeResource)}
	modeResource.Create(ctx, resource.CreateRequest{
		Plan: crudPlan(t, modeResource, map[string]tftypesValue{
			"mode": attrString("bogus"),
		}),
	}, response)

	if !hasErrorWithSummary(response.Diagnostics, "Invalid QoS mode") {
		t.Fatalf("Create() diagnostics = %v, want an %q error", response.Diagnostics, "Invalid QoS mode")
	}
	if got := len(fake.Writes()); got != 0 {
		t.Fatalf("len(fake.Writes()) = %d, want 0: validation must reject before any client write", got)
	}
}
