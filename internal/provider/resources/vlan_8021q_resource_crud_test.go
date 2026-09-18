package resources

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/providerdata"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil/fakeclient"
)

// CRUD-level unit tests for the 802.1Q VLAN resource, built on the fake
// client seam. These pin five settled bug classes:
//  1. Read drift mapping from the binary config backup,
//  2. name validation rejecting >10-byte names before any client write,
//  3. ImportState ID handling,
//  4. VLAN write serialization through the shared mutation lock,
//  5. Delete, apply-failure, refresh-not-found, and vanished-VLAN removal.
//
// Plans, states, and response decodes come from the shared schema-driven
// scaffolding in crud_test_scaffolding_test.go, so assertions run through
// the real Schema() and the production State.Get decode path.

// configuredVLANResource mirrors the production wiring: the provider data
// carries the client and the shared VLAN mutation lock, and Configure copies
// both into the resource, so resource instances created from the same
// providerdata.Data share one mutationMu.
func configuredVLANResource(t *testing.T, providerData *providerdata.Data) *resourceBase[vlan8021qResourceModel] {
	t.Helper()

	vlanResource := NewVLAN8021QResource().(*resourceBase[vlan8021qResourceModel])
	response := &resource.ConfigureResponse{}
	vlanResource.Configure(context.Background(), resource.ConfigureRequest{ProviderData: providerData}, response)
	if response.Diagnostics.HasError() {
		t.Fatalf("Configure() diagnostics: %v", response.Diagnostics)
	}
	return vlanResource
}

// ---- suite 1: drift mapping (Read) -------------------------------------------

func TestVLANReadMapsConfigBackupToState(t *testing.T) {
	ctx := context.Background()

	// The drift read now serves from the unified read seam: the fake's
	// Snapshot returns a reader over the same canned models, which here
	// mirror exactly what a parsed backup contains for VLAN 42.
	fake := fakeclient.New()
	fake.SetVLANTable(model.VLANTable{
		VLANs: []model.VLAN{{
			ID:            42,
			Name:          "office",
			TaggedPorts:   []int{2, 3},
			UntaggedPorts: []int{4},
		}},
	})

	vlanResource := NewVLAN8021QResource()
	configureTestResource(t, vlanResource, fake)

	stale := crudState(t, vlanResource, map[string]tftypesValue{
		"id":             attrString("42"),
		"vlan_id":        attrNumber(42),
		"name":           attrString("stale-name"),
		"tagged_ports":   attrInt64Set(1),
		"untagged_ports": attrInt64Set(5),
	})
	response := &resource.ReadResponse{State: stale}

	vlanResource.Read(ctx, resource.ReadRequest{State: stale}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics: %v", response.Diagnostics)
	}

	refreshed := vlan8021qResourceModel{}
	crudDecode(t, ctx, response.State, &refreshed)
	if got := refreshed.ID.ValueString(); got != "42" {
		t.Errorf("id = %q, want 42", got)
	}
	if got := refreshed.VLANID.ValueInt64(); got != 42 {
		t.Errorf("vlan_id = %d, want 42", got)
	}
	if got := refreshed.Name.ValueString(); got != "office" {
		t.Errorf("name = %q, want the drifted value %q from the config backup", got, "office")
	}

	var tagged []int64
	if diags := refreshed.TaggedPorts.ElementsAs(ctx, &tagged, false); diags.HasError() {
		t.Fatalf("TaggedPorts.ElementsAs() diagnostics: %v", diags)
	}
	if fmt.Sprint(tagged) != fmt.Sprint([]int64{2, 3}) {
		t.Errorf("tagged_ports = %v, want [2 3] decoded from the VLANEntry tag mask", tagged)
	}

	var untagged []int64
	if diags := refreshed.UntaggedPorts.ElementsAs(ctx, &untagged, false); diags.HasError() {
		t.Fatalf("UntaggedPorts.ElementsAs() diagnostics: %v", diags)
	}
	if fmt.Sprint(untagged) != fmt.Sprint([]int64{4}) {
		t.Errorf("untagged_ports = %v, want [4] decoded from the VLANEntry member mask", untagged)
	}
}

func TestVLANReadFailedConfigBackupKeepsStateAndAddsDiagnostic(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.FailSnapshot(errors.New("switch unreachable"))

	vlanResource := NewVLAN8021QResource()
	configureTestResource(t, vlanResource, fake)

	stateBefore := crudState(t, vlanResource, map[string]tftypesValue{
		"id":             attrString("42"),
		"vlan_id":        attrNumber(42),
		"name":           attrString("stale-name"),
		"tagged_ports":   attrInt64Set(1),
		"untagged_ports": attrInt64Set(5),
	})
	response := &resource.ReadResponse{State: stateBefore}

	vlanResource.Read(ctx, resource.ReadRequest{State: stateBefore}, response)

	if !hasErrorWithSummary(response.Diagnostics, "Unable to read config backup") {
		t.Fatalf("Read() diagnostics = %v, want an %q error", response.Diagnostics, "Unable to read config backup")
	}

	if !response.State.Raw.Equal(stateBefore.Raw) {
		t.Errorf("Read() overwrote state on failure: got %v, want unchanged", response.State.Raw)
	}
}

// TestVLANReadRemovesStateWhenVLANVanished pins base.go's silent-removal
// contract: a drifted VLAN ID absent from the canned backup table must
// RemoveResource without any diagnostic.
func TestVLANReadRemovesStateWhenVLANVanished(t *testing.T) {
	ctx := context.Background()

	// The canned backup table no longer contains the state's VLAN 42.
	fake := fakeclient.New()
	fake.SetVLANTable(model.VLANTable{VLANs: []model.VLAN{{ID: 20, Name: "other"}}})

	vlanResource := NewVLAN8021QResource()
	configureTestResource(t, vlanResource, fake)

	stale := crudState(t, vlanResource, map[string]tftypesValue{
		"id":             attrString("42"),
		"vlan_id":        attrNumber(42),
		"name":           attrString("office"),
		"tagged_ports":   attrInt64Set(2),
		"untagged_ports": attrInt64Set(4),
	})
	response := &resource.ReadResponse{State: stale}

	vlanResource.Read(ctx, resource.ReadRequest{State: stale}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics = %v, want silent resource removal", response.Diagnostics)
	}
	// RemoveResource replaces the raw value with a null object: a bare null
	// value, distinct from the all-null-attributes object crudNullState
	// builds for pre-apply states.
	if !response.State.Raw.IsNull() {
		t.Errorf("Read() kept state for the vanished VLAN: %v, want the resource removed", response.State.Raw)
	}
}

// ---- suite 2: validation rejection (Create/Update) ----------------------------

func TestVLANValidationRejectsOverlongNamesBeforeAnyWrite(t *testing.T) {
	ctx := context.Background()
	injected := errors.New("any write would be a bug")

	tests := []struct {
		name     string
		vlanName string
		wantErr  bool
	}{
		{name: "ten ASCII bytes pass", vlanName: "1234567890"},
		{name: "eleven ASCII bytes rejected", vlanName: "12345678901", wantErr: true},
		{name: "six multibyte characters (12 bytes) rejected", vlanName: strings.Repeat("é", 6), wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name+"/create", func(t *testing.T) {
			fake := fakeclient.New()
			// Validation must reject before a client write, so make any
			// attempted write loud by injecting an error.
			if test.wantErr {
				fake.FailUpsertVLAN(injected)
			}
			fake.SetVLANTable(model.VLANTable{VLANs: []model.VLAN{{
				ID:   20,
				Name: test.vlanName,
			}}})
			vlanResource := NewVLAN8021QResource()
			configureTestResource(t, vlanResource, fake)

			response := &resource.CreateResponse{State: crudNullState(t, vlanResource)}
			vlanResource.Create(ctx, resource.CreateRequest{
				Plan: crudPlan(t, vlanResource, map[string]tftypesValue{
					"vlan_id":        attrNumber(20),
					"name":           attrString(test.vlanName),
					"tagged_ports":   attrInt64Set(),
					"untagged_ports": attrInt64Set(),
				}),
			}, response)

			if test.wantErr {
				if !hasErrorWithSummary(response.Diagnostics, "Invalid VLAN name") {
					t.Fatalf("Create() diagnostics = %v, want an %q error", response.Diagnostics, "Invalid VLAN name")
				}
				if got := len(fake.Writes()); got != 0 {
					t.Fatalf("len(fake.Writes()) = %d, want 0: validation must reject before any client write", got)
				}
				return
			}

			if response.Diagnostics.HasError() {
				t.Fatalf("Create() diagnostics: %v", response.Diagnostics)
			}
			writes := fake.Writes()
			if len(writes) != 1 || writes[0].Method != fakeclient.MethodUpsertVLAN {
				t.Fatalf("recorded writes = %+v, want exactly one UpsertVLAN", writes)
			}
			if writes[0].Args[1] != "1234567890" {
				t.Errorf("recorded name = %v, want the passing 10-byte boundary name", writes[0].Args[1])
			}
			// Post-apply refresh must align state with the canned table.
			created := vlan8021qResourceModel{}
			crudDecode(t, ctx, response.State, &created)
			if created.Name.ValueString() != "1234567890" || created.ID.ValueString() != "20" {
				t.Errorf("created state name/id = %q/%q, want refreshed for the 10-byte boundary",
					created.Name.ValueString(), created.ID.ValueString())
			}
		})

		t.Run(test.name+"/update", func(t *testing.T) {
			fake := fakeclient.New()
			if test.wantErr {
				fake.FailUpsertVLAN(injected)
			}
			fake.SetVLANTable(model.VLANTable{VLANs: []model.VLAN{{
				ID:   20,
				Name: "1234567890",
			}}})
			vlanResource := NewVLAN8021QResource()
			configureTestResource(t, vlanResource, fake)

			response := &resource.UpdateResponse{State: crudNullState(t, vlanResource)}
			vlanResource.Update(ctx, resource.UpdateRequest{
				Plan: crudPlan(t, vlanResource, map[string]tftypesValue{
					"vlan_id":        attrNumber(20),
					"name":           attrString(test.vlanName),
					"tagged_ports":   attrInt64Set(),
					"untagged_ports": attrInt64Set(),
				}),
				State: crudState(t, vlanResource, map[string]tftypesValue{
					"id":             attrString("20"),
					"vlan_id":        attrNumber(20),
					"name":           attrString("1234567890"),
					"tagged_ports":   attrInt64Set(),
					"untagged_ports": attrInt64Set(),
				}),
			}, response)

			if test.wantErr {
				if !hasErrorWithSummary(response.Diagnostics, "Invalid VLAN name") {
					t.Fatalf("Update() diagnostics = %v, want an %q error", response.Diagnostics, "Invalid VLAN name")
				}
				if got := len(fake.Writes()); got != 0 {
					t.Fatalf("len(fake.Writes()) = %d, want 0: validation must reject before any client write", got)
				}
				return
			}

			// Mirror the Create assertions: the passing write must carry the
			// resource's UpsertVLAN method and the boundary name.
			writes := fake.Writes()
			if len(writes) != 1 || writes[0].Method != fakeclient.MethodUpsertVLAN {
				t.Fatalf("recorded writes = %+v, want exactly one UpsertVLAN for the passing boundary name", writes)
			}
			if writes[0].Args[1] != "1234567890" {
				t.Errorf("recorded name = %v, want the passing 10-byte boundary name", writes[0].Args[1])
			}
		})
	}
}

// ---- suite 3: ImportState handling ---------------------------------------------

func TestVLANImportState(t *testing.T) {
	ctx := context.Background()
	vlanResource := NewVLAN8021QResource().(resource.ResourceWithImportState)
	configureTestResource(t, vlanResource, fakeclient.New())

	tests := []struct {
		name       string
		importID   string
		wantErrors []string // fragments that must appear in an error
		wantID     *string  // id attribute after the import call
		wantVlanID *int64   // vlan_id attribute after the import call
	}{
		{
			name:       "valid id",
			importID:   "3",
			wantID:     strPtr("3"),
			wantVlanID: int64Ptr(3),
		},
		{
			name:       "zero id rejected",
			importID:   "0",
			wantErrors: []string{"Invalid VLAN ID"},
		},
		{
			name:       "negative id rejected",
			importID:   "-1",
			wantErrors: []string{"Invalid VLAN ID"},
		},
		{
			name:       "non-numeric id rejected",
			importID:   "abc",
			wantErrors: []string{"Invalid import identifier", "base-10 integer"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := &resource.ImportStateResponse{State: crudNullState(t, vlanResource)}
			vlanResource.ImportState(ctx, resource.ImportStateRequest{ID: test.importID}, response)

			for _, fragment := range test.wantErrors {
				if !hasErrorIncluding(response.Diagnostics, fragment) {
					t.Errorf("ImportState(%q) diagnostics = %v, want an error containing %q",
						test.importID, response.Diagnostics, fragment)
				}
			}

			imported := vlan8021qResourceModel{}
			crudDecode(t, ctx, response.State, &imported)
			if test.wantID != nil {
				if response.Diagnostics.HasError() {
					t.Fatalf("ImportState(%q) diagnostics: %v", test.importID, response.Diagnostics)
				}
				if got := imported.ID.ValueString(); got != *test.wantID {
					t.Errorf("id = %q, want %q", got, *test.wantID)
				}
				if got := imported.VLANID.ValueInt64(); got != *test.wantVlanID {
					t.Errorf("vlan_id = %d, want %d", got, *test.wantVlanID)
				}
				return
			}

			// Rejected imports must not set any attributes.
			if !imported.ID.IsNull() {
				t.Errorf("id = %q, want null after a rejected import", imported.ID.ValueString())
			}
			if !imported.VLANID.IsNull() {
				t.Errorf("vlan_id = %d, want null after a rejected import", imported.VLANID.ValueInt64())
			}
		})
	}
}

// ---- suite 4: VLAN write serialization (CRUD-level lock) -----------------------

// TestVLANCreatesSerializeThroughMutationLock pins the shared-VLAN-mutation
// race (b4b6b07 bug class) at CRUD level: N concurrent Create calls on
// distinct VLANs, all running through resource instances wired to one
// provider data (and therefore one mutationMu), must never have two VLAN
// writes in flight at the same time.
func TestVLANCreatesSerializeThroughMutationLock(t *testing.T) {
	creationCount := 5

	fake := fakeclient.New()
	fake.SetWriteDelay(25 * time.Millisecond)

	cannedVLANs := make([]model.VLAN, 0, creationCount)
	for index := range creationCount {
		cannedVLANs = append(cannedVLANs, model.VLAN{ID: 100 + index, Name: "1234567890"})
	}
	fake.SetVLANTable(model.VLANTable{VLANs: cannedVLANs})

	providerData := &providerdata.Data{SwitchClient: fake}
	vlanResource := configuredVLANResource(t, providerData)

	// Build the plans and blank response states up front so the goroutines
	// below only drive Create.
	planValues := make([]map[string]tftypesValue, creationCount)
	for index := range creationCount {
		planValues[index] = map[string]tftypesValue{
			"vlan_id":        attrNumber(int64(100 + index)),
			"name":           attrString("1234567890"),
			"tagged_ports":   attrInt64Set(),
			"untagged_ports": attrInt64Set(),
		}
	}
	blankState := crudNullState(t, vlanResource)

	plans := make([]tfsdk.Plan, creationCount)
	for index := range creationCount {
		plans[index] = crudPlan(t, vlanResource, planValues[index])
	}

	responses := make([]*resource.CreateResponse, creationCount)

	var wg sync.WaitGroup
	for index := range creationCount {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()

			vlanResource := configuredVLANResource(t, providerData)

			responses[index] = &resource.CreateResponse{State: blankState}
			vlanResource.Create(context.Background(), resource.CreateRequest{
				Plan: plans[index],
			}, responses[index])
		}(index)
	}
	wg.Wait()

	for index, response := range responses {
		if response == nil {
			t.Fatalf("Create() for VLAN %d never produced a response", 100+index)
		}
		if response.Diagnostics.HasError() {
			t.Errorf("Create() for VLAN %d diagnostics: %v", 100+index, response.Diagnostics)
		}
	}

	var upsertIDs []int
	for _, call := range fake.Calls() {
		if call.Method != fakeclient.MethodUpsertVLAN {
			continue
		}
		upsertIDs = append(upsertIDs, call.Args[0].(int))
	}
	if len(upsertIDs) != creationCount {
		t.Fatalf("recorded UpsertVLAN calls = %d (%v), want %d", len(upsertIDs), upsertIDs, creationCount)
	}

	seen := make(map[int]bool, creationCount)
	for _, id := range upsertIDs {
		seen[id] = true
	}
	for index := range creationCount {
		if !seen[100+index] {
			t.Errorf("VLAN %d Create was not recorded as an UpsertVLAN call: %v", 100+index, upsertIDs)
		}
	}

	if got := fake.PeakConcurrentWrites(); got != 1 {
		t.Errorf("PeakConcurrentWrites() = %d, want 1: VLAN writes must serialize behind the shared mutation lock", got)
	}
}

// ---- suite 5: apply failure, refresh not found, Delete -----------------------

// TestVLANCreateApplyFailureSurfacesDiagnosticAndKeepsFailedWrite pins the
// UpsertVLAN failure branch: the apply diagnostic carries the injected
// error, the failed write is still recorded (record-then-fail), and state
// stays null.
func TestVLANCreateApplyFailureSurfacesDiagnosticAndKeepsFailedWrite(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.FailUpsertVLAN(errors.New("switch write rejected"))

	vlanResource := NewVLAN8021QResource()
	configureTestResource(t, vlanResource, fake)

	response := &resource.CreateResponse{State: crudNullState(t, vlanResource)}
	vlanResource.Create(ctx, resource.CreateRequest{
		Plan: crudPlan(t, vlanResource, map[string]tftypesValue{
			"vlan_id":        attrNumber(42),
			"name":           attrString("office"),
			"tagged_ports":   attrInt64Set(2),
			"untagged_ports": attrInt64Set(4),
		}),
	}, response)

	if !hasErrorWithSummary(response.Diagnostics, "Unable to apply VLAN") {
		t.Fatalf("Create() diagnostics = %v, want an %q error", response.Diagnostics, "Unable to apply VLAN")
	}
	if !hasErrorIncluding(response.Diagnostics, "switch write rejected") {
		t.Errorf("Create() diagnostics = %v, want the injected UpsertVLAN error in the detail", response.Diagnostics)
	}

	// Record-then-fail: the failed write is still recorded.
	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodUpsertVLAN {
		t.Fatalf("recorded writes = %+v, want exactly one recorded (failed) UpsertVLAN", writes)
	}
	if writes[0].Args[0] != 42 || writes[0].Args[1] != "office" {
		t.Errorf("UpsertVLAN args = %+v, want (42, office, ...)", writes[0].Args)
	}

	created := vlan8021qResourceModel{}
	crudDecode(t, ctx, response.State, &created)
	if !created.ID.IsNull() || !created.VLANID.IsNull() {
		t.Errorf("Create() wrote state despite the apply failure: id/vlan_id = %v/%v, want null",
			created.ID, created.VLANID)
	}
}

// TestVLANCreateRefreshNotFoundSurfacesDiagnostic pins the post-apply
// refresh branch: the write succeeds but the canned table misses the plan's
// VID, so state must stay null with the refresh-not-found diagnostic and
// exactly one recorded write.
func TestVLANCreateRefreshNotFoundSurfacesDiagnostic(t *testing.T) {
	ctx := context.Background()

	// The canned table misses the planned VID 42, so the post-apply refresh
	// cannot find the row.
	fake := fakeclient.New()
	fake.SetVLANTable(model.VLANTable{VLANs: []model.VLAN{{ID: 20, Name: "other"}}})

	vlanResource := NewVLAN8021QResource()
	configureTestResource(t, vlanResource, fake)

	response := &resource.CreateResponse{State: crudNullState(t, vlanResource)}
	vlanResource.Create(ctx, resource.CreateRequest{
		Plan: crudPlan(t, vlanResource, map[string]tftypesValue{
			"vlan_id":        attrNumber(42),
			"name":           attrString("office"),
			"tagged_ports":   attrInt64Set(2),
			"untagged_ports": attrInt64Set(4),
		}),
	}, response)

	if !hasErrorWithSummary(response.Diagnostics, "Unable to refresh VLAN") {
		t.Fatalf("Create() diagnostics = %v, want an %q error", response.Diagnostics, "Unable to refresh VLAN")
	}
	if !hasErrorIncluding(response.Diagnostics, "VLAN 42 was not found after apply.") {
		t.Errorf("Create() diagnostics = %v, want the refresh-not-found detail for VLAN 42", response.Diagnostics)
	}

	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodUpsertVLAN {
		t.Fatalf("recorded writes = %+v, want exactly one UpsertVLAN", writes)
	}
	if writes[0].Args[0] != 42 {
		t.Errorf("UpsertVLAN vlan id arg = %v, want 42", writes[0].Args[0])
	}

	created := vlan8021qResourceModel{}
	crudDecode(t, ctx, response.State, &created)
	if !created.ID.IsNull() || !created.VLANID.IsNull() {
		t.Errorf("Create() wrote state despite the refresh failure: id/vlan_id = %v/%v, want null",
			created.ID, created.VLANID)
	}
}

// TestVLANDeleteRecordsOneDeleteVLAN pins the delete hook: happy-path Delete
// must produce exactly one recorded DeleteVLAN write with the state's VLAN
// ID and no diagnostics.
func TestVLANDeleteRecordsOneDeleteVLAN(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()

	vlanResource := NewVLAN8021QResource()
	configureTestResource(t, vlanResource, fake)

	response := &resource.DeleteResponse{}
	vlanResource.Delete(ctx, resource.DeleteRequest{
		State: crudState(t, vlanResource, map[string]tftypesValue{
			"id":             attrString("42"),
			"vlan_id":        attrNumber(42),
			"name":           attrString("office"),
			"tagged_ports":   attrInt64Set(2),
			"untagged_ports": attrInt64Set(4),
		}),
	}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Delete() diagnostics: %v", response.Diagnostics)
	}

	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodDeleteVLAN {
		t.Fatalf("recorded writes = %+v, want exactly one DeleteVLAN", writes)
	}
	if writes[0].Args[0] != 42 {
		t.Errorf("DeleteVLAN vlan id arg = %v, want 42", writes[0].Args[0])
	}
}

// TestVLANDeleteFailureSurfacesDiagnosticAndKeepsFailedWrite pins the delete
// failure branch: the exact "Unable to delete VLAN" diagnostic, and the
// failed write IS still recorded (record-then-fail).
func TestVLANDeleteFailureSurfacesDiagnosticAndKeepsFailedWrite(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.FailDeleteVLAN(errors.New("switch write rejected"))

	vlanResource := NewVLAN8021QResource()
	configureTestResource(t, vlanResource, fake)

	response := &resource.DeleteResponse{}
	vlanResource.Delete(ctx, resource.DeleteRequest{
		State: crudState(t, vlanResource, map[string]tftypesValue{
			"id":             attrString("42"),
			"vlan_id":        attrNumber(42),
			"name":           attrString("office"),
			"tagged_ports":   attrInt64Set(2),
			"untagged_ports": attrInt64Set(4),
		}),
	}, response)

	if !hasErrorWithSummary(response.Diagnostics, "Unable to delete VLAN") {
		t.Fatalf("Delete() diagnostics = %v, want an %q error", response.Diagnostics, "Unable to delete VLAN")
	}
	if !hasErrorIncluding(response.Diagnostics, "switch write rejected") {
		t.Errorf("Delete() diagnostics = %v, want the injected DeleteVLAN error in the detail", response.Diagnostics)
	}

	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodDeleteVLAN {
		t.Fatalf("recorded writes = %+v, want exactly one recorded (failed) DeleteVLAN", writes)
	}
	if writes[0].Args[0] != 42 {
		t.Errorf("DeleteVLAN vlan id arg = %v, want 42", writes[0].Args[0])
	}
}
