package resources

// CRUD-level unit tests for the port QoS priority resource on the fake
// client seam. Pinned bug classes: (1) Read drift mapping from the backup
// (sal_qos pri table, per-field .htm fallback for undecodable 0), (2) Create
// happy path with exactly one recorded SetPortQoSPriority, (3) ImportState
// ID handling, (4) domain validation (port id, 1-4 priority queue) before
// any write.

import (
	"context"
	"errors"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil/fakeclient"
)

func TestPortQoSPriorityReadMapsConfigBackupToState(t *testing.T) {
	ctx := context.Background()

	// The drift read now serves from the unified read seam: the fake's
	// Snapshot returns a reader over the same canned models, which here
	// mirror exactly what a parsed backup contains for port 4.
	fake := fakeclient.New()
	fake.SetPortQoSPriorities([]model.PortQoSPriority{{PortID: 4, Priority: 3}})

	priorityResource := NewPortQoSPriorityResource()
	configureTestResource(t, priorityResource, fake)

	stale := crudState(t, priorityResource, map[string]tftypesValue{
		"id":       attrString("4"),
		"port_id":  attrNumber(4),
		"priority": attrNumber(1),
	})
	response := &resource.ReadResponse{State: stale}

	priorityResource.Read(ctx, resource.ReadRequest{State: stale}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics: %v", response.Diagnostics)
	}

	var refreshed portQoSPriorityResourceModel
	crudDecode(t, ctx, response.State, &refreshed)
	if got := refreshed.Priority.ValueInt64(); got != 3 {
		t.Errorf("priority = %d, want drifted 3 from cfg.PortPriorities", got)
	}
	if got := refreshed.ID.ValueString(); got != "4" {
		t.Errorf("id = %q, want 4", got)
	}

	// Failure path: surface the snapshot error, keep state untouched.
	failingResource := NewPortQoSPriorityResource()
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

func TestPortQoSPriorityCreateRecordsOneSetPortQoSPriority(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.SetPortQoSPriorities([]model.PortQoSPriority{{PortID: 3, Priority: 2}})

	priorityResource := NewPortQoSPriorityResource()
	configureTestResource(t, priorityResource, fake)

	response := &resource.CreateResponse{State: crudNullState(t, priorityResource)}
	priorityResource.Create(ctx, resource.CreateRequest{
		Plan: crudPlan(t, priorityResource, map[string]tftypesValue{
			"port_id":  attrNumber(3),
			"priority": attrNumber(2),
		}),
	}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Create() diagnostics: %v", response.Diagnostics)
	}

	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodSetPortQoSPriority {
		t.Fatalf("recorded writes = %+v, want exactly one SetPortQoSPriority", writes)
	}
	if writes[0].Args[0] != 3 || writes[0].Args[1] != 2 {
		t.Errorf("SetPortQoSPriority args = %+v, want (3, 2)", writes[0].Args)
	}

	var created portQoSPriorityResourceModel
	crudDecode(t, ctx, response.State, &created)
	if created.ID.ValueString() != "3" || created.Priority.ValueInt64() != 2 {
		t.Errorf("created state id/priority = %q/%d, want refreshed from GetPortQoSPriorities",
			created.ID.ValueString(), created.Priority.ValueInt64())
	}
}

func TestPortQoSPriorityImportState(t *testing.T) {
	ctx := context.Background()

	priorityResource := NewPortQoSPriorityResource().(resource.ResourceWithImportState)
	configureTestResource(t, priorityResource, fakeclient.New())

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
			response := &resource.ImportStateResponse{State: crudNullState(t, priorityResource)}
			priorityResource.ImportState(ctx, resource.ImportStateRequest{ID: test.importID}, response)

			for _, fragment := range test.wantErrors {
				if !hasErrorIncluding(response.Diagnostics, fragment) {
					t.Errorf("ImportState(%q) diagnostics = %v, want an error containing %q",
						test.importID, response.Diagnostics, fragment)
				}
			}

			var imported portQoSPriorityResourceModel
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

func TestPortQoSPriorityValidationRejectsBeforeAnyWrite(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name       string
		priority   int64
		wantErrors []string
	}{
		{name: "priority zero", priority: 0, wantErrors: []string{"Invalid priority"}},
		{name: "priority over queue count", priority: 5, wantErrors: []string{"Invalid priority"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			injected := errors.New("any write would be a bug")
			fake := fakeclient.New()
			fake.FailMethod(fakeclient.MethodSetPortQoSPriority, injected)

			priorityResource := NewPortQoSPriorityResource()
			configureTestResource(t, priorityResource, fake)

			response := &resource.CreateResponse{State: crudNullState(t, priorityResource)}
			priorityResource.Create(ctx, resource.CreateRequest{
				Plan: crudPlan(t, priorityResource, map[string]tftypesValue{
					"port_id":  attrNumber(3),
					"priority": attrNumber(test.priority),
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
