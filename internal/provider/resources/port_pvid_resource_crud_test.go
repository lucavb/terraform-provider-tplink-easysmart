package resources

// CRUD-level unit tests for the port PVID resource on the fake client seam.
// Pinned bug classes: (1) Read drift mapping from the binary config backup
// (diff-confirmed PVID table) and failed-backup behavior, (2) Create happy
// path with exactly one recorded SetPortPVID, (3) ImportState id handling,
// (4) domain validation (PVID range, VLAN existence) before any write, (5)
// nil-hook Delete (no switch-side PVID delete: zero recorded writes) and
// vanished-port removal on Read.

import (
	"context"
	"errors"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil/fakeclient"
)

func TestPortPVIDReadMapsConfigBackupToState(t *testing.T) {
	ctx := context.Background()

	// The drift read now serves from the unified read seam: the fake's
	// Snapshot returns a reader over the same canned models, which here
	// mirror exactly what a parsed backup contains for port 3.
	fake := fakeclient.New()
	fake.SetPVIDs([]model.PortPVID{{PortID: 3, PVID: 10}})

	pvidResource := NewPortPVIDResource()
	configureTestResource(t, pvidResource, fake)

	stale := crudState(t, pvidResource, map[string]tftypesValue{
		"id":      attrString("3"),
		"port_id": attrNumber(3),
		"pvid":    attrNumber(9),
	})
	response := &resource.ReadResponse{State: stale}

	pvidResource.Read(ctx, resource.ReadRequest{State: stale}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics: %v", response.Diagnostics)
	}

	var refreshed portPVIDResourceModel
	crudDecode(t, ctx, response.State, &refreshed)
	if got := refreshed.PVID.ValueInt64(); got != 10 {
		t.Errorf("pvid = %d, want the drifted value 10 from the config backup PVID table", got)
	}
	if got := refreshed.ID.ValueString(); got != "3" {
		t.Errorf("id = %q, want 3", got)
	}
	if got := refreshed.PortID.ValueInt64(); got != 3 {
		t.Errorf("port_id = %d, want 3", got)
	}

	// Failure path: the snapshot error must surface and not overwrite state.
	failingResource := NewPortPVIDResource()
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

// TestPortPVIDReadRemovesStateWhenPortVanished pins base.go's silent-removal
// contract: a stale port_id absent from the canned PVID table must
// RemoveResource without any diagnostic.
func TestPortPVIDReadRemovesStateWhenPortVanished(t *testing.T) {
	ctx := context.Background()

	// The canned PVID table no longer contains the state's port 9.
	fake := fakeclient.New()
	fake.SetPVIDs([]model.PortPVID{{PortID: 3, PVID: 10}})

	pvidResource := NewPortPVIDResource()
	configureTestResource(t, pvidResource, fake)

	stale := crudState(t, pvidResource, map[string]tftypesValue{
		"id":      attrString("9"),
		"port_id": attrNumber(9),
		"pvid":    attrNumber(10),
	})
	response := &resource.ReadResponse{State: stale}

	pvidResource.Read(ctx, resource.ReadRequest{State: stale}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics = %v, want silent resource removal", response.Diagnostics)
	}
	// RemoveResource replaces the raw value with a null object: a bare null
	// value, distinct from the all-null-attributes object crudNullState
	// builds for pre-apply states.
	if !response.State.Raw.IsNull() {
		t.Errorf("Read() kept state for the vanished port: %v, want the resource removed", response.State.Raw)
	}
}

// TestPortPVIDDeleteIsStateOnlyWithoutSwitchWrites pins the nil delete hook:
// the resource has no switch-side delete, so Delete must return early with
// no diagnostics and zero recorded write calls.
func TestPortPVIDDeleteIsStateOnlyWithoutSwitchWrites(t *testing.T) {
	ctx := context.Background()

	// Canned world present on purpose: with a buggy hook, a delete write
	// against the switch would surface here as a recorded write.
	fake := fakeclient.New()
	fake.SetPVIDs([]model.PortPVID{{PortID: 3, PVID: 10}})

	pvidResource := NewPortPVIDResource()
	configureTestResource(t, pvidResource, fake)

	response := &resource.DeleteResponse{}
	pvidResource.Delete(ctx, resource.DeleteRequest{
		State: crudState(t, pvidResource, map[string]tftypesValue{
			"id":      attrString("3"),
			"port_id": attrNumber(3),
			"pvid":    attrNumber(10),
		}),
	}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Delete() diagnostics: %v", response.Diagnostics)
	}
	if got := len(fake.Writes()); got != 0 {
		t.Fatalf("len(fake.Writes()) = %d, want 0: port PVID delete is state-only (nil delete hook)", got)
	}
}

func TestPortPVIDCreateRecordsOneSetPortPVID(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.SetVLANTable(model.VLANTable{Enabled: true, VLANs: []model.VLAN{{ID: 10, Name: "office"}}})
	fake.SetPVIDs([]model.PortPVID{{PortID: 3, PVID: 10}})

	pvidResource := NewPortPVIDResource()
	configureTestResource(t, pvidResource, fake)

	response := &resource.CreateResponse{State: crudNullState(t, pvidResource)}
	pvidResource.Create(ctx, resource.CreateRequest{
		Plan: crudPlan(t, pvidResource, map[string]tftypesValue{
			"port_id": attrNumber(3),
			"pvid":    attrNumber(10),
		}),
	}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Create() diagnostics: %v", response.Diagnostics)
	}

	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodSetPortPVID {
		t.Fatalf("recorded writes = %+v, want exactly one SetPortPVID", writes)
	}
	if writes[0].Args[0] != 3 || writes[0].Args[1] != 10 {
		t.Errorf("SetPortPVID args = %+v, want (3, 10)", writes[0].Args)
	}

	// State must be refreshed from the canned .htm PVID table.
	var created portPVIDResourceModel
	crudDecode(t, ctx, response.State, &created)
	if created.ID.ValueString() != "3" || created.PVID.ValueInt64() != 10 {
		t.Errorf("created state id/pvid = %q/%d, want refreshed from GetPVIDs", created.ID.ValueString(), created.PVID.ValueInt64())
	}
}

func TestPortPVIDImportState(t *testing.T) {
	ctx := context.Background()

	pvidResource := NewPortPVIDResource().(resource.ResourceWithImportState)
	configureTestResource(t, pvidResource, fakeclient.New())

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
			response := &resource.ImportStateResponse{State: crudNullState(t, pvidResource)}
			pvidResource.ImportState(ctx, resource.ImportStateRequest{ID: test.importID}, response)

			for _, fragment := range test.wantErrors {
				if !hasErrorIncluding(response.Diagnostics, fragment) {
					t.Errorf("ImportState(%q) diagnostics = %v, want an error containing %q",
						test.importID, response.Diagnostics, fragment)
				}
			}

			var imported portPVIDResourceModel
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
			// Rejected imports must set nothing.
			if !imported.ID.IsNull() || !imported.PortID.IsNull() {
				t.Errorf("ImportState(%q) set attributes: id=%v port_id=%v, want null",
					test.importID, imported.ID, imported.PortID)
			}
		})
	}
}

func TestPortPVIDValidationRejectsBeforeAnyWrite(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name       string
		pvid       int64
		vlanTable  model.VLANTable
		wantErrors []string
	}{
		{
			name:       "pvid out of range",
			pvid:       4095,
			wantErrors: []string{"Invalid PVID"},
		},
		{
			name:       "pvid zero",
			pvid:       0,
			wantErrors: []string{"Invalid PVID"},
		},
		{
			name:       "802.1Q VLAN mode disabled",
			pvid:       10,
			vlanTable:  model.VLANTable{Enabled: false, VLANs: []model.VLAN{{ID: 10, Name: "office"}}},
			wantErrors: []string{"802.1Q VLAN mode is disabled"},
		},
		{
			name:       "target VLAN missing",
			pvid:       10,
			vlanTable:  model.VLANTable{Enabled: true},
			wantErrors: []string{"Missing VLAN for PVID"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			injected := errors.New("any write would be a bug")
			fake := fakeclient.New()
			fake.FailMethod(fakeclient.MethodSetPortPVID, injected)
			fake.SetVLANTable(test.vlanTable)

			pvidResource := NewPortPVIDResource()
			configureTestResource(t, pvidResource, fake)

			response := &resource.CreateResponse{State: crudNullState(t, pvidResource)}
			pvidResource.Create(ctx, resource.CreateRequest{
				Plan: crudPlan(t, pvidResource, map[string]tftypesValue{
					"port_id": attrNumber(3),
					"pvid":    attrNumber(test.pvid),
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
