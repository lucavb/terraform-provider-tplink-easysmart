package resources

// CRUD-level unit tests for the LAG resource on the fake client seam.
// LAG deliberately reads live via GetLAGs: the binary config backup has no
// LAG data. Pinned bug classes: (1) Read drift mapping from the canned LAG
// table and failed-read behavior, (2) Create happy path with exactly one
// recorded UpsertLAG carrying the normalized (sorted) port set, (3)
// ImportState ID handling, (4) domain validation (group id, at-least-two
// ports) before any write, (5) Delete recording DeleteLAG with the state's
// group id, including the failure diagnostic.

import (
	"context"
	"errors"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil/fakeclient"
)

func TestLAGReadMapsLiveLAGTableToState(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.SetLAGs(model.LAGInfo{Groups: []model.LAGGroup{{
		GroupID: 2,
		Ports:   []int{6, 7},
	}}})

	res := NewLAGResource()
	configureTestResource(t, res, fake)

	stale := crudState(t, res, map[string]tftypesValue{
		"id":       attrString("2"),
		"group_id": attrNumber(2),
		"ports":    attrInt64Set(1),
	})
	response := &resource.ReadResponse{State: stale}

	res.Read(ctx, resource.ReadRequest{State: stale}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics: %v", response.Diagnostics)
	}

	var refreshed lagResourceModel
	crudDecode(t, ctx, response.State, &refreshed)
	if got := refreshed.GroupID.ValueInt64(); got != 2 {
		t.Errorf("group_id = %d, want 2", got)
	}
	var ports []int64
	if diags := refreshed.Ports.ElementsAs(ctx, &ports, false); diags.HasError() {
		t.Fatalf("Ports.ElementsAs() diagnostics: %v", diags)
	}
	if len(ports) != 2 || ports[0] != 6 || ports[1] != 7 {
		t.Errorf("ports = %v, want [6 7] from the canned GetLAGs group table", ports)
	}

	// Failure path: surface the LAG-table error, keep state untouched.
	failingResource := NewLAGResource()
	failingFake := fakeclient.New()
	failingFake.FailMethod(fakeclient.MethodGetLAGs, errors.New("switch unreachable"))
	configureTestResource(t, failingResource, failingFake)

	failureResponse := &resource.ReadResponse{State: stale}
	failingResource.Read(ctx, resource.ReadRequest{State: stale}, failureResponse)

	if !hasErrorWithSummary(failureResponse.Diagnostics, "Unable to read LAG settings") {
		t.Fatalf("Read() diagnostics = %v, want an %q error", failureResponse.Diagnostics, "Unable to read LAG settings")
	}
	if !failureResponse.State.Raw.Equal(stale.Raw) {
		t.Errorf("Read() overwrote state on failure: got %v, want unchanged", failureResponse.State.Raw)
	}
}

func TestLAGCreateRecordsOneUpsertLAG(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.SetLAGs(model.LAGInfo{Groups: []model.LAGGroup{{
		GroupID: 1,
		Ports:   []int{5, 6},
	}}})

	res := NewLAGResource()
	configureTestResource(t, res, fake)

	response := &resource.CreateResponse{State: crudNullState(t, res)}
	res.Create(ctx, resource.CreateRequest{
		Plan: crudPlan(t, res, map[string]tftypesValue{
			"group_id": attrNumber(1),
			"ports":    attrInt64Set(6, 5), // unsorted on purpose
		}),
	}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Create() diagnostics: %v", response.Diagnostics)
	}

	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodUpsertLAG {
		t.Fatalf("recorded writes = %+v, want exactly one UpsertLAG", writes)
	}
	if writes[0].Args[0] != 1 {
		t.Errorf("group id arg = %v, want 1", writes[0].Args[0])
	}
	ports, ok := writes[0].Args[1].([]int)
	if !ok || len(ports) != 2 || ports[0] != 5 || ports[1] != 6 {
		t.Errorf("ports arg = %+v, want normalized [5 6] regardless of plan order", writes[0].Args[1])
	}

	var created lagResourceModel
	crudDecode(t, ctx, response.State, &created)
	if created.ID.ValueString() != "1" {
		t.Errorf("created state id = %q, want 1", created.ID.ValueString())
	}
	var refreshedPorts []int64
	if diags := created.Ports.ElementsAs(ctx, &refreshedPorts, false); diags.HasError() {
		t.Fatalf("Ports.ElementsAs() diagnostics: %v", diags)
	}
	if len(refreshedPorts) != 2 || refreshedPorts[0] != 5 || refreshedPorts[1] != 6 {
		t.Errorf("created state ports = %v, want refreshed [5 6] from GetLAGs", refreshedPorts)
	}
}

func TestLAGImportState(t *testing.T) {
	ctx := context.Background()

	res := NewLAGResource().(resource.ResourceWithImportState)
	configureTestResource(t, res, fakeclient.New())

	tests := []struct {
		name       string
		importID   string
		wantErrors []string
		wantID     *string
		wantGroup  *int64
	}{
		{name: "valid id", importID: "1", wantID: strPtr("1"), wantGroup: int64Ptr(1)},
		{name: "zero id rejected", importID: "0", wantErrors: []string{"Invalid group ID"}},
		{name: "negative id rejected", importID: "-1", wantErrors: []string{"Invalid group ID"}},
		{name: "non-numeric id rejected", importID: "abc",
			wantErrors: []string{"Invalid import identifier", "base-10 integer"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := &resource.ImportStateResponse{State: crudNullState(t, res)}
			res.ImportState(ctx, resource.ImportStateRequest{ID: test.importID}, response)

			for _, fragment := range test.wantErrors {
				if !hasErrorIncluding(response.Diagnostics, fragment) {
					t.Errorf("ImportState(%q) diagnostics = %v, want an error containing %q",
						test.importID, response.Diagnostics, fragment)
				}
			}

			var imported lagResourceModel
			crudDecode(t, ctx, response.State, &imported)
			if test.wantID != nil {
				if response.Diagnostics.HasError() {
					t.Fatalf("ImportState(%q) diagnostics: %v", test.importID, response.Diagnostics)
				}
				if got := imported.ID.ValueString(); got != *test.wantID {
					t.Errorf("id = %q, want %q", got, *test.wantID)
				}
				if got := imported.GroupID.ValueInt64(); got != *test.wantGroup {
					t.Errorf("group_id = %d, want %d", got, *test.wantGroup)
				}
				return
			}
			if !imported.ID.IsNull() || !imported.GroupID.IsNull() {
				t.Errorf("ImportState(%q) set attributes: id=%v group_id=%v, want null",
					test.importID, imported.ID, imported.GroupID)
			}
		})
	}
}

func TestLAGValidationRejectsBeforeAnyWrite(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name       string
		ports      []int64
		wantErrors []string
	}{
		{name: "single port", ports: []int64{5}, wantErrors: []string{"Invalid LAG ports"}},
		{name: "empty port set", ports: []int64{}, wantErrors: []string{"Invalid LAG ports"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			injected := errors.New("any write would be a bug")
			fake := fakeclient.New()
			fake.FailMethod(fakeclient.MethodUpsertLAG, injected)

			res := NewLAGResource()
			configureTestResource(t, res, fake)

			response := &resource.CreateResponse{State: crudNullState(t, res)}
			res.Create(ctx, resource.CreateRequest{
				Plan: crudPlan(t, res, map[string]tftypesValue{
					"group_id": attrNumber(1),
					"ports":    attrInt64Set(test.ports...),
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

// TestLAGDeleteRecordsOneDeleteLAG pins the delete closure: happy-path
// Delete must produce exactly one recorded DeleteLAG write with the state's
// group id and no diagnostics.
func TestLAGDeleteRecordsOneDeleteLAG(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()

	res := NewLAGResource()
	configureTestResource(t, res, fake)

	response := &resource.DeleteResponse{}
	res.Delete(ctx, resource.DeleteRequest{
		State: crudState(t, res, map[string]tftypesValue{
			"id":       attrString("2"),
			"group_id": attrNumber(2),
			"ports":    attrInt64Set(6, 7),
		}),
	}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Delete() diagnostics: %v", response.Diagnostics)
	}

	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodDeleteLAG {
		t.Fatalf("recorded writes = %+v, want exactly one DeleteLAG", writes)
	}
	if writes[0].Args[0] != 2 {
		t.Errorf("DeleteLAG group id arg = %v, want 2", writes[0].Args[0])
	}
}

// TestLAGDeleteFailureSurfacesDiagnosticAndKeepsFailedWrite pins the delete
// failure branch: the exact "Unable to delete LAG" diagnostic, and the
// failed write IS still recorded (record-then-fail).
func TestLAGDeleteFailureSurfacesDiagnosticAndKeepsFailedWrite(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.FailMethod(fakeclient.MethodDeleteLAG, errors.New("switch write rejected"))

	res := NewLAGResource()
	configureTestResource(t, res, fake)

	response := &resource.DeleteResponse{}
	res.Delete(ctx, resource.DeleteRequest{
		State: crudState(t, res, map[string]tftypesValue{
			"id":       attrString("2"),
			"group_id": attrNumber(2),
			"ports":    attrInt64Set(6, 7),
		}),
	}, response)

	if !hasErrorWithSummary(response.Diagnostics, "Unable to delete LAG") {
		t.Fatalf("Delete() diagnostics = %v, want an %q error", response.Diagnostics, "Unable to delete LAG")
	}
	if !hasErrorIncluding(response.Diagnostics, "switch write rejected") {
		t.Errorf("Delete() diagnostics = %v, want the injected DeleteLAG error in the detail", response.Diagnostics)
	}

	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodDeleteLAG {
		t.Fatalf("recorded writes = %+v, want exactly one recorded (failed) DeleteLAG", writes)
	}
	if writes[0].Args[0] != 2 {
		t.Errorf("DeleteLAG group id arg = %v, want 2", writes[0].Args[0])
	}
}
