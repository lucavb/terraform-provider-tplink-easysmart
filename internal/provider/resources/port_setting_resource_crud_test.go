package resources

// CRUD-level unit tests for the port setting resource on the fake client
// seam. Pinned bug classes: (1) Read drift mapping from the backup (cfg
// enabled/flow-control + speed from the capability decode), (2) Create happy
// path with exactly one recorded UpdatePortSettings whose pointer args carry
// the planned values, (3) ImportState: the importDisabled shape rejects any
// ID with a diagnostic (pinned in base_guards_test.go), (4) domain
// validation (port id, speed enum 1-6, flow control 0-1) before any write.

import (
	"context"
	"errors"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil/fakeclient"
)

func TestPortSettingReadMapsConfigBackupToState(t *testing.T) {
	ctx := context.Background()

	// The drift read now serves from the unified read seam: the fake's
	// Snapshot returns a reader over the same canned models, which here
	// mirror exactly what a parsed backup contains for port 3 (speed from
	// the cfg capability decode, flow-control off, port administratively
	// down).
	fake := fakeclient.New()
	fake.SetPorts([]model.Port{{ID: 3, Enabled: false, SpeedConfig: 5, FlowControlConfig: 0}})

	settingResource := NewPortSettingResource()
	configureTestResource(t, settingResource, fake)

	stale := crudState(t, settingResource, map[string]tftypesValue{
		"id":                  attrString("3"),
		"port_id":             attrNumber(3),
		"enabled":             attrBool(true),
		"speed_config":        attrNumber(1),
		"flow_control_config": attrNumber(1),
	})
	response := &resource.ReadResponse{State: stale}

	settingResource.Read(ctx, resource.ReadRequest{State: stale}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics: %v", response.Diagnostics)
	}

	var refreshed portSettingResourceModel
	crudDecode(t, ctx, response.State, &refreshed)
	if refreshed.Enabled.ValueBool() {
		t.Errorf("enabled = true, want drifted false from the config backup")
	}
	if got := refreshed.SpeedConfig.ValueInt64(); got != 5 {
		t.Errorf("speed_config = %d, want drifted 5 from cfg.SpdCfg", got)
	}
	if got := refreshed.FlowControlConfig.ValueInt64(); got != 0 {
		t.Errorf("flow_control_config = %d, want drifted 0 from cfg port state", got)
	}

	// Failure path: surface the snapshot error, keep state untouched.
	failingResource := NewPortSettingResource()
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

func TestPortSettingCreateRecordsOneUpdatePortSettings(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.SetPorts([]model.Port{{
		ID:                3,
		Enabled:           true,
		SpeedConfig:       4,
		FlowControlConfig: 1,
	}})

	settingResource := NewPortSettingResource()
	configureTestResource(t, settingResource, fake)

	response := &resource.CreateResponse{State: crudNullState(t, settingResource)}
	settingResource.Create(ctx, resource.CreateRequest{
		Plan: crudPlan(t, settingResource, map[string]tftypesValue{
			"port_id":             attrNumber(3),
			"enabled":             attrBool(true),
			"speed_config":        attrNumber(4),
			"flow_control_config": attrNumber(1),
		}),
	}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Create() diagnostics: %v", response.Diagnostics)
	}

	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodUpdatePortSettings {
		t.Fatalf("recorded writes = %+v, want exactly one UpdatePortSettings", writes)
	}
	call := writes[0]
	if call.Args[0] != 3 {
		t.Errorf("port id arg = %v, want 3", call.Args[0])
	}
	enabled, ok := call.Args[1].(*bool)
	if !ok || enabled == nil || !*enabled {
		t.Errorf("enabled arg = %+v, want non-nil pointer to true", call.Args[1])
	}
	speed, ok := call.Args[2].(*int)
	if !ok || speed == nil || *speed != 4 {
		t.Errorf("speed arg = %+v, want non-nil pointer to 4", call.Args[2])
	}
	flow, ok := call.Args[3].(*int)
	if !ok || flow == nil || *flow != 1 {
		t.Errorf("flow arg = %+v, want non-nil pointer to 1", call.Args[3])
	}

	// State must be refreshed from the canned .htm port table.
	var created portSettingResourceModel
	crudDecode(t, ctx, response.State, &created)
	if !created.Enabled.ValueBool() || created.SpeedConfig.ValueInt64() != 4 || created.FlowControlConfig.ValueInt64() != 1 {
		t.Errorf("created state = enabled %v speed %d flow %d, want refreshed from GetPorts",
			created.Enabled.ValueBool(), created.SpeedConfig.ValueInt64(), created.FlowControlConfig.ValueInt64())
	}
}

func TestPortSettingUpdateSkipsUnchangedFields(t *testing.T) {
	ctx := context.Background()

	planValues := map[string]tftypesValue{
		"id":                  attrString("3"),
		"port_id":             attrNumber(3),
		"enabled":             attrBool(true),
		"speed_config":        attrNumber(4),
		"flow_control_config": attrNumber(1),
	}

	fake := fakeclient.New()
	fake.SetPorts([]model.Port{{
		ID:                3,
		Enabled:           true,
		SpeedConfig:       4,
		FlowControlConfig: 1,
	}})

	settingResource := NewPortSettingResource()
	configureTestResource(t, settingResource, fake)

	prior := crudState(t, settingResource, planValues)
	response := &resource.UpdateResponse{State: prior}
	settingResource.Update(ctx, resource.UpdateRequest{
		State: prior,
		Plan:  crudPlan(t, settingResource, planValues),
	}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Update() diagnostics: %v", response.Diagnostics)
	}

	writes := fake.Writes()
	if len(writes) != 1 {
		t.Fatalf("len(fake.Writes()) = %d, want 1", len(writes))
	}
	call := writes[0]
	if call.Args[1].(*bool) != nil || call.Args[2].(*int) != nil || call.Args[3].(*int) != nil {
		t.Errorf("unchanged Update must send nil pointers for all fields, args = %+v", call.Args)
	}
}

func TestPortSettingValidationRejectsBeforeAnyWrite(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name       string
		speed      int64
		flow       int64
		wantErrors []string
	}{
		{name: "speed out of enum", speed: 7, wantErrors: []string{"Invalid speed_config"}},
		{name: "speed zero", speed: 0, wantErrors: []string{"Invalid speed_config"}},
		{name: "flow control out of range", speed: 4, flow: 2, wantErrors: []string{"Invalid flow_control_config"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			injected := errors.New("any write would be a bug")
			fake := fakeclient.New()
			fake.FailMethod(fakeclient.MethodUpdatePortSettings, injected)

			settingResource := NewPortSettingResource()
			configureTestResource(t, settingResource, fake)

			response := &resource.CreateResponse{State: crudNullState(t, settingResource)}
			settingResource.Create(ctx, resource.CreateRequest{
				Plan: crudPlan(t, settingResource, map[string]tftypesValue{
					"port_id":             attrNumber(3),
					"enabled":             attrBool(true),
					"speed_config":        attrNumber(test.speed),
					"flow_control_config": attrNumber(test.flow),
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
