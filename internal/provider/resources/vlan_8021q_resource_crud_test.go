package resources

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/providerdata"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil/fakeclient"
)

// CRUD-level unit tests for the 802.1Q VLAN resource, built on the fake
// client seam. These pin four settled bug classes:
//  1. Read drift mapping from the binary config backup,
//  2. name validation rejecting >10-byte names before any client write,
//  3. ImportState ID handling,
//  4. VLAN write serialization through the shared mutation lock.
//
// Requests and responses are built by hand the same way vlanConfig() builds
// tfsdk.Config in vlan_8021q_resource_test.go (tftypes values below).

// ---- hand-built tfsdk scaffolding -------------------------------------------

func vlanObjectTypes() tftypes.Object {
	portSetType := tftypes.Set{ElementType: tftypes.Number}
	return tftypes.Object{AttributeTypes: map[string]tftypes.Type{
		"id":             tftypes.String,
		"vlan_id":        tftypes.Number,
		"name":           tftypes.String,
		"tagged_ports":   portSetType,
		"untagged_ports": portSetType,
	}}
}

func vlanSchemaForTest(t *testing.T) resourceschema.Schema {
	t.Helper()

	schemaResponse := resource.SchemaResponse{}
	(&vlan8021qResource{}).Schema(context.Background(), resource.SchemaRequest{}, &schemaResponse)
	return schemaResponse.Schema
}

// vlanRawValue builds the resource's full-object raw value. id == nil makes
// the computed id null, which is what a plan looks like before apply.
func vlanRawValue(id *string, vlanID int64, name string, tagged, untagged []int) tftypes.Value {
	portNumbers := func(ports []int) []tftypes.Value {
		values := make([]tftypes.Value, 0, len(ports))
		for _, port := range ports {
			values = append(values, tftypes.NewValue(tftypes.Number, big.NewFloat(float64(port))))
		}
		return values
	}

	idValue := tftypes.NewValue(tftypes.String, nil)
	if id != nil {
		idValue = tftypes.NewValue(tftypes.String, *id)
	}

	return tftypes.NewValue(vlanObjectTypes(), map[string]tftypes.Value{
		"id":             idValue,
		"vlan_id":        tftypes.NewValue(tftypes.Number, big.NewFloat(float64(vlanID))),
		"name":           tftypes.NewValue(tftypes.String, name),
		"tagged_ports":   tftypes.NewValue(vlanObjectTypes().AttributeTypes["tagged_ports"], portNumbers(tagged)),
		"untagged_ports": tftypes.NewValue(vlanObjectTypes().AttributeTypes["untagged_ports"], portNumbers(untagged)),
	})
}

// nullAttributeObject returns a non-null object whose attributes are all
// null: the safe initial state for hand-driven Import/Create/Update runs.
func nullAttributeObject() tftypes.Value {
	objectTypes := vlanObjectTypes()
	attributes := make(map[string]tftypes.Value, len(objectTypes.AttributeTypes))
	for name, attributeType := range objectTypes.AttributeTypes {
		attributes[name] = tftypes.NewValue(attributeType, nil)
	}
	return tftypes.NewValue(objectTypes, attributes)
}

func vlanPlan(t *testing.T, vlanID int64, name string, tagged, untagged []int) tfsdk.Plan {
	t.Helper()
	return tfsdk.Plan{
		Schema: vlanSchemaForTest(t),
		Raw:    vlanRawValue(nil, vlanID, name, tagged, untagged),
	}
}

func vlanState(t *testing.T, id string, vlanID int64, name string, tagged, untagged []int) tfsdk.State {
	t.Helper()
	return tfsdk.State{
		Schema: vlanSchemaForTest(t),
		Raw:    vlanRawValue(&id, vlanID, name, tagged, untagged),
	}
}

// decodeVLANState decodes a built state into the resource model, so tests
// assert through the same decode path production uses.
func decodeVLANState(t *testing.T, ctx context.Context, state tfsdk.State) vlan8021qResourceModel {
	t.Helper()

	var out vlan8021qResourceModel
	diags := state.Get(ctx, &out)
	if diags.HasError() {
		t.Fatalf("State.Get() diagnostics: %v", diags)
	}
	return out
}

// hasErrorWithSummary/hasErrorIncluding and the strPtr/int64Ptr id helpers
// now live in crud_test_scaffolding_test.go (pure move, assertions unchanged).

// configuredVLANResource mirrors the production wiring: the provider data
// carries the client and the shared VLAN mutation lock, and Configure copies
// both into the resource, so resource instances created from the same
// providerdata.Data share one mutationMu.
func configuredVLANResource(t *testing.T, providerData *providerdata.Data) *vlan8021qResource {
	t.Helper()

	vlanResource := &vlan8021qResource{}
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

	vlanResource := configuredVLANResource(t, &providerdata.Data{SwitchClient: fake})

	// Stale state: the stored view no longer matches the switch backup.
	staleState := vlanState(t, "42", 42, "stale-name", []int{1}, []int{5})
	response := &resource.ReadResponse{State: staleState}

	vlanResource.Read(ctx, resource.ReadRequest{State: staleState}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics: %v", response.Diagnostics)
	}

	refreshed := decodeVLANState(t, ctx, response.State)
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

	vlanResource := configuredVLANResource(t, &providerdata.Data{SwitchClient: fake})

	stateBefore := vlanState(t, "42", 42, "stale-name", []int{1}, []int{5})
	response := &resource.ReadResponse{State: stateBefore}

	vlanResource.Read(ctx, resource.ReadRequest{State: stateBefore}, response)

	if !hasErrorWithSummary(response.Diagnostics, "Unable to read config backup") {
		t.Fatalf("Read() diagnostics = %v, want an %q error", response.Diagnostics, "Unable to read config backup")
	}

	if !response.State.Raw.Equal(stateBefore.Raw) {
		t.Errorf("Read() overwrote state on failure: got %v, want unchanged", response.State.Raw)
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
			vlanResource := configuredVLANResource(t, &providerdata.Data{SwitchClient: fake})

			response := &resource.CreateResponse{
				State: tfsdk.State{Schema: vlanSchemaForTest(t), Raw: nullAttributeObject()},
			}
			vlanResource.Create(ctx, resource.CreateRequest{
				Plan: vlanPlan(t, 20, test.vlanName, []int{}, []int{}),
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
			created := decodeVLANState(t, ctx, response.State)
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
			vlanResource := configuredVLANResource(t, &providerdata.Data{SwitchClient: fake})

			response := &resource.UpdateResponse{
				State: tfsdk.State{Schema: vlanSchemaForTest(t), Raw: nullAttributeObject()},
			}
			vlanResource.Update(ctx, resource.UpdateRequest{
				Plan:  vlanPlan(t, 20, test.vlanName, []int{}, []int{}),
				State: vlanState(t, "20", 20, "1234567890", []int{}, []int{}),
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

			if got := len(fake.Writes()); got != 1 {
				t.Fatalf("len(fake.Writes()) = %d, want 1 for the passing boundary name", got)
			}
		})
	}
}

// ---- suite 3: ImportState handling ---------------------------------------------

func TestVLANImportState(t *testing.T) {
	ctx := context.Background()
	vlanResource := configuredVLANResource(t, &providerdata.Data{SwitchClient: fakeclient.New()})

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
			response := &resource.ImportStateResponse{
				State: tfsdk.State{Schema: vlanSchemaForTest(t), Raw: nullAttributeObject()},
			}
			vlanResource.ImportState(ctx, resource.ImportStateRequest{ID: test.importID}, response)

			for _, fragment := range test.wantErrors {
				if !hasErrorIncluding(response.Diagnostics, fragment) {
					t.Errorf("ImportState(%q) diagnostics = %v, want an error containing %q",
						test.importID, response.Diagnostics, fragment)
				}
			}

			imported := decodeVLANState(t, ctx, response.State)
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

	schema := vlanSchemaForTest(t)
	plans := make([]tfsdk.Plan, creationCount)
	for index := range creationCount {
		plans[index] = tfsdk.Plan{
			Schema: schema,
			Raw:    vlanRawValue(nil, int64(100+index), "1234567890", nil, nil),
		}
	}

	var wg sync.WaitGroup
	responses := make([]*resource.CreateResponse, creationCount)
	for index := range creationCount {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()

			vlanResource := &vlan8021qResource{}
			configureResponse := &resource.ConfigureResponse{}
			vlanResource.Configure(context.Background(),
				resource.ConfigureRequest{ProviderData: providerData}, configureResponse)

			responses[index] = &resource.CreateResponse{
				State: tfsdk.State{Schema: schema, Raw: nullAttributeObject()},
			}
			vlanResource.Create(context.Background(), resource.CreateRequest{Plan: plans[index]}, responses[index])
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
