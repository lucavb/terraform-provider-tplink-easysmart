package resources

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/providerdata"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil/fakeclient"
)

func TestVLAN8021QModeReadMapsLiveVLANTableToState(t *testing.T) {
	ctx := context.Background()

	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("enabled=%t", enabled), func(t *testing.T) {
			fake := fakeclient.New()
			fake.SetVLANTable(model.VLANTable{Enabled: enabled})

			modeResource := NewVLAN8021QModeResource()
			configureTestResource(t, modeResource, fake)

			stale := crudState(t, modeResource, map[string]tftypesValue{
				"id":      attrString(vlan8021QModeID),
				"enabled": attrBool(!enabled),
			})
			response := &resource.ReadResponse{State: stale}

			modeResource.Read(ctx, resource.ReadRequest{State: stale}, response)

			if response.Diagnostics.HasError() {
				t.Fatalf("Read() diagnostics: %v", response.Diagnostics)
			}

			var refreshed vlan8021QModeResourceModel
			crudDecode(t, ctx, response.State, &refreshed)
			if refreshed.ID.ValueString() != vlan8021QModeID {
				t.Errorf("id = %q, want %q", refreshed.ID.ValueString(), vlan8021QModeID)
			}
			if refreshed.Enabled.ValueBool() != enabled {
				t.Errorf("enabled = %t, want %t from live GetVLANs", refreshed.Enabled.ValueBool(), enabled)
			}
		})
	}

	// Failure path: surface the live GetVLANs error and keep state untouched.
	failingFake := fakeclient.New()
	failingFake.FailGetVLANs(errors.New("switch unreachable"))
	failingResource := NewVLAN8021QModeResource()
	configureTestResource(t, failingResource, failingFake)

	stale := crudState(t, failingResource, map[string]tftypesValue{
		"id":      attrString(vlan8021QModeID),
		"enabled": attrBool(true),
	})
	failureResponse := &resource.ReadResponse{State: stale}
	failingResource.Read(ctx, resource.ReadRequest{State: stale}, failureResponse)

	if !hasErrorWithSummary(failureResponse.Diagnostics, "Unable to read 802.1Q VLAN mode") {
		t.Fatalf("Read() diagnostics = %v, want %q error", failureResponse.Diagnostics, "Unable to read 802.1Q VLAN mode")
	}
	if !failureResponse.State.Raw.Equal(stale.Raw) {
		t.Errorf("Read() overwrote state on failure: got %v, want unchanged", failureResponse.State.Raw)
	}
}

func TestVLAN8021QModeCreateAndUpdateRecordWrite(t *testing.T) {
	ctx := context.Background()

	t.Run("create", func(t *testing.T) {
		fake := fakeclient.New()
		fake.SetVLANTable(model.VLANTable{Enabled: false})

		modeResource := NewVLAN8021QModeResource()
		configureTestResource(t, modeResource, fake)

		response := &resource.CreateResponse{State: crudNullState(t, modeResource)}
		modeResource.Create(ctx, resource.CreateRequest{
			Plan: crudPlan(t, modeResource, map[string]tftypesValue{"enabled": attrBool(false)}),
		}, response)

		if response.Diagnostics.HasError() {
			t.Fatalf("Create() diagnostics: %v", response.Diagnostics)
		}

		writes := fake.Writes()
		if len(writes) != 1 || writes[0].Method != fakeclient.MethodSetVLAN8021QEnabled {
			t.Fatalf("recorded writes = %+v, want exactly one SetVLAN8021QEnabled", writes)
		}
		if writes[0].Args[0] != false {
			t.Errorf("SetVLAN8021QEnabled arg = %v, want false", writes[0].Args[0])
		}

		var created vlan8021QModeResourceModel
		crudDecode(t, ctx, response.State, &created)
		if created.ID.ValueString() != vlan8021QModeID || created.Enabled.ValueBool() {
			t.Errorf("created state = %+v, want id=%q enabled=false", created, vlan8021QModeID)
		}
	})

	t.Run("update", func(t *testing.T) {
		fake := fakeclient.New()
		fake.SetVLANTable(model.VLANTable{Enabled: true})

		modeResource := NewVLAN8021QModeResource()
		configureTestResource(t, modeResource, fake)

		response := &resource.UpdateResponse{State: crudNullState(t, modeResource)}
		modeResource.Update(ctx, resource.UpdateRequest{
			State: crudState(t, modeResource, map[string]tftypesValue{
				"id":      attrString(vlan8021QModeID),
				"enabled": attrBool(false),
			}),
			Plan: crudPlan(t, modeResource, map[string]tftypesValue{"enabled": attrBool(true)}),
		}, response)

		if response.Diagnostics.HasError() {
			t.Fatalf("Update() diagnostics: %v", response.Diagnostics)
		}

		writes := fake.Writes()
		if len(writes) != 1 || writes[0].Method != fakeclient.MethodSetVLAN8021QEnabled {
			t.Fatalf("recorded writes = %+v, want exactly one SetVLAN8021QEnabled", writes)
		}
		if writes[0].Args[0] != true {
			t.Errorf("SetVLAN8021QEnabled arg = %v, want true", writes[0].Args[0])
		}

		var updated vlan8021QModeResourceModel
		crudDecode(t, ctx, response.State, &updated)
		if updated.ID.ValueString() != vlan8021QModeID || !updated.Enabled.ValueBool() {
			t.Errorf("updated state = %+v, want id=%q enabled=true", updated, vlan8021QModeID)
		}
	})
}

func TestVLAN8021QModeApplyFailureSurfacesDiagnostic(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.FailSetVLAN8021QEnabled(errors.New("switch write rejected"))

	modeResource := NewVLAN8021QModeResource()
	configureTestResource(t, modeResource, fake)

	response := &resource.CreateResponse{State: crudNullState(t, modeResource)}
	modeResource.Create(ctx, resource.CreateRequest{
		Plan: crudPlan(t, modeResource, map[string]tftypesValue{"enabled": attrBool(false)}),
	}, response)

	if !hasErrorWithSummary(response.Diagnostics, "Unable to apply 802.1Q VLAN mode") {
		t.Fatalf("Create() diagnostics = %v, want %q error", response.Diagnostics, "Unable to apply 802.1Q VLAN mode")
	}
	if !hasErrorIncluding(response.Diagnostics, "switch write rejected") {
		t.Errorf("Create() diagnostics = %v, want injected error detail", response.Diagnostics)
	}
	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodSetVLAN8021QEnabled {
		t.Fatalf("recorded writes = %+v, want one failed SetVLAN8021QEnabled", writes)
	}
}

func TestVLAN8021QModeDeleteIsStateOnlyWithoutSwitchWrites(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.SetVLANTable(model.VLANTable{Enabled: true})

	modeResource := NewVLAN8021QModeResource()
	configureTestResource(t, modeResource, fake)

	response := &resource.DeleteResponse{}
	modeResource.Delete(ctx, resource.DeleteRequest{
		State: crudState(t, modeResource, map[string]tftypesValue{
			"id":      attrString(vlan8021QModeID),
			"enabled": attrBool(true),
		}),
	}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Delete() diagnostics: %v", response.Diagnostics)
	}
	if got := len(fake.Writes()); got != 0 {
		t.Fatalf("len(fake.Writes()) = %d, want 0: delete is state-only", got)
	}
}

func TestVLAN8021QModeImportState(t *testing.T) {
	ctx := context.Background()

	modeResource := NewVLAN8021QModeResource().(resource.ResourceWithImportState)
	configureTestResource(t, modeResource, fakeclient.New())

	tests := []struct {
		name       string
		importID   string
		wantErrors []string
		wantID     *string
	}{
		{name: "valid sentinel id", importID: vlan8021QModeID, wantID: strPtr(vlan8021QModeID)},
		{name: "wrong id rejected", importID: "bogus", wantErrors: []string{"Invalid import identifier", vlan8021QModeID, fmt.Sprintf("got %q", "bogus")}},
		{name: "numeric id rejected", importID: "0", wantErrors: []string{"Invalid import identifier", vlan8021QModeID, fmt.Sprintf("got %q", "0")}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := &resource.ImportStateResponse{State: crudNullState(t, modeResource)}
			modeResource.ImportState(ctx, resource.ImportStateRequest{ID: test.importID}, response)

			for _, fragment := range test.wantErrors {
				if !hasErrorIncluding(response.Diagnostics, fragment) {
					t.Errorf("ImportState(%q) diagnostics = %v, want error containing %q",
						test.importID, response.Diagnostics, fragment)
				}
			}

			var imported vlan8021QModeResourceModel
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
				t.Errorf("id = %q, want null after rejected import", imported.ID.ValueString())
			}
		})
	}
}

func TestVLAN8021QModeSerializesWithVLANMutationLock(t *testing.T) {
	fake := fakeclient.New()
	fake.SetWriteDelay(25 * time.Millisecond)
	fake.SetVLANTable(model.VLANTable{
		Enabled: true,
		VLANs:   []model.VLAN{{ID: 42, Name: "office"}},
	})

	providerData := &providerdata.Data{SwitchClient: fake}

	modeResource := NewVLAN8021QModeResource().(*resourceBase[vlan8021QModeResourceModel])
	vlanResource := configuredVLANResource(t, providerData)

	cfgResp := &resource.ConfigureResponse{}
	modeResource.Configure(context.Background(), resource.ConfigureRequest{ProviderData: providerData}, cfgResp)
	if cfgResp.Diagnostics.HasError() {
		t.Fatalf("Configure() diagnostics: %v", cfgResp.Diagnostics)
	}

	modePlan := crudPlan(t, modeResource, map[string]tftypesValue{"enabled": attrBool(true)})
	vlanPlan := crudPlan(t, vlanResource, map[string]tftypesValue{
		"vlan_id":        attrNumber(42),
		"name":           attrString("office"),
		"tagged_ports":   attrInt64Set(),
		"untagged_ports": attrInt64Set(),
	})

	modeResp := &resource.CreateResponse{State: crudNullState(t, modeResource)}
	vlanResp := &resource.CreateResponse{State: crudNullState(t, vlanResource)}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		modeResource.Create(context.Background(), resource.CreateRequest{Plan: modePlan}, modeResp)
	}()
	go func() {
		defer wg.Done()
		vlanResource.Create(context.Background(), resource.CreateRequest{Plan: vlanPlan}, vlanResp)
	}()
	wg.Wait()

	if modeResp.Diagnostics.HasError() {
		t.Errorf("mode Create() diagnostics: %v", modeResp.Diagnostics)
	}
	if vlanResp.Diagnostics.HasError() {
		t.Errorf("vlan Create() diagnostics: %v", vlanResp.Diagnostics)
	}
	if got := len(fake.Writes()); got != 2 {
		t.Fatalf("len(fake.Writes()) = %d, want 2: %+v", got, fake.Writes())
	}
	if got := fake.PeakConcurrentWrites(); got != 1 {
		t.Errorf("PeakConcurrentWrites() = %d, want 1: mode and VLAN writes must share the mutation lock", got)
	}
}
