package resources

// Guard-level unit tests for the generic resource envelope's nil-client and
// import-disabled branches in base.go. These run resources that were never
// Configure()d, so every mutating/refreshing method must short-circuit with
// the "Unconfigured resource client" diagnostic, and the importDisabled
// import shape must reject ImportState without setting any attribute.

import (
	"context"
	"errors"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil/fakeclient"
)

func TestResourceWithoutConfigureReportsUnconfiguredClient(t *testing.T) {
	ctx := context.Background()

	resources := []struct {
		name        string
		target      resource.Resource
		planValues  map[string]tftypesValue
		stateValues map[string]tftypesValue
	}{
		{
			name:        "port_pvid",
			target:      NewPortPVIDResource(),
			planValues:  map[string]tftypesValue{"port_id": attrNumber(3), "pvid": attrNumber(10)},
			stateValues: map[string]tftypesValue{"port_id": attrNumber(3), "pvid": attrNumber(10)},
		},
		{
			name:        "lag",
			target:      NewLAGResource(),
			planValues:  map[string]tftypesValue{"group_id": attrNumber(1), "ports": attrInt64Set(6, 5)},
			stateValues: map[string]tftypesValue{"group_id": attrNumber(1), "ports": attrInt64Set(6, 5)},
		},
	}

	for _, test := range resources {
		t.Run(test.name, func(t *testing.T) {
			state := crudState(t, test.target, test.stateValues)

			createResponse := &resource.CreateResponse{}
			test.target.Create(ctx, resource.CreateRequest{
				Plan: crudPlan(t, test.target, test.planValues),
			}, createResponse)
			if !hasErrorWithSummary(createResponse.Diagnostics, "Unconfigured resource client") {
				t.Errorf("Create() diagnostics = %v, want an %q error", createResponse.Diagnostics, "Unconfigured resource client")
			}

			readResponse := &resource.ReadResponse{State: state}
			test.target.Read(ctx, resource.ReadRequest{State: state}, readResponse)
			if !hasErrorWithSummary(readResponse.Diagnostics, "Unconfigured resource client") {
				t.Errorf("Read() diagnostics = %v, want an %q error", readResponse.Diagnostics, "Unconfigured resource client")
			}

			updateResponse := &resource.UpdateResponse{}
			test.target.Update(ctx, resource.UpdateRequest{
				Plan:  crudPlan(t, test.target, test.planValues),
				State: state,
			}, updateResponse)
			if !hasErrorWithSummary(updateResponse.Diagnostics, "Unconfigured resource client") {
				t.Errorf("Update() diagnostics = %v, want an %q error", updateResponse.Diagnostics, "Unconfigured resource client")
			}

			deleteResponse := &resource.DeleteResponse{}
			test.target.Delete(ctx, resource.DeleteRequest{State: state}, deleteResponse)
			if !hasErrorWithSummary(deleteResponse.Diagnostics, "Unconfigured resource client") {
				t.Errorf("Delete() diagnostics = %v, want an %q error", deleteResponse.Diagnostics, "Unconfigured resource client")
			}
		})
	}
}

// TestPortSettingImportStateIsRejected pins the importDisabled import shape:
// ImportState must add the "Import is not supported" diagnostic and leave
// every state attribute untouched.
func TestPortSettingImportStateIsRejected(t *testing.T) {
	ctx := context.Background()

	settingResource := NewPortSettingResource().(resource.ResourceWithImportState)

	response := &resource.ImportStateResponse{State: crudNullState(t, settingResource)}
	settingResource.ImportState(ctx, resource.ImportStateRequest{ID: "3"}, response)

	if !hasErrorWithSummary(response.Diagnostics, "Import is not supported") {
		t.Fatalf("ImportState(\"3\") diagnostics = %v, want an %q error", response.Diagnostics, "Import is not supported")
	}

	var imported portSettingResourceModel
	crudDecode(t, ctx, response.State, &imported)
	if !imported.ID.IsNull() || !imported.PortID.IsNull() {
		t.Errorf("ImportState(\"3\") set attributes: id=%v port_id=%v, want null", imported.ID, imported.PortID)
	}
}

// applyRefreshSpecs carries, for all nine resources, a valid Create plan and
// the read seam their apply-refresh flows through (the live client, per
// ADR-0001: the post-apply refresh reads live pages, not the snapshot).
var applyRefreshSpecs = []struct {
	name string
	// newResource builds the resource under test.
	newResource func() resource.Resource
	// planValues is a valid Create plan from the resource's crud test.
	planValues map[string]tftypesValue
	// failMethod is the read method the resource's refresh consumes.
	failMethod string
	// readErrorSummary is the scan-level diagnostic the refresh failure
	// must surface.
	readErrorSummary string
	// notFoundSummary is the resource's verbatim notFoundAfterApply
	// summary; empty for the singletons whose reads always report found.
	notFoundSummary string
	// notFoundDetail is the resource's verbatim notFoundAfterApply detail;
	// empty for the singletons.
	notFoundDetail string
	// setup wires any canned world the resource's apply needs before the
	// refresh is exercised (nil for an empty world).
	setup func(fake *fakeclient.Client)
}{
	{
		name:             "vlan_8021q_mode",
		newResource:      NewVLAN8021QModeResource,
		planValues:       map[string]tftypesValue{"enabled": attrBool(true)},
		failMethod:       fakeclient.MethodGetVLANs,
		readErrorSummary: "Unable to read 802.1Q VLAN mode",
	},
	{
		name:             "vlan_8021q",
		newResource:      NewVLAN8021QResource,
		planValues:       map[string]tftypesValue{"vlan_id": attrNumber(42), "name": attrString("office"), "tagged_ports": attrInt64Set(), "untagged_ports": attrInt64Set()},
		failMethod:       fakeclient.MethodGetVLANs,
		readErrorSummary: "Unable to read VLAN table",
		notFoundSummary:  "Unable to refresh VLAN",
		notFoundDetail:   "VLAN 42 was not found after apply.",
	},
	{
		name:             "port_pvid",
		newResource:      NewPortPVIDResource,
		planValues:       map[string]tftypesValue{"port_id": attrNumber(3), "pvid": attrNumber(10)},
		failMethod:       fakeclient.MethodGetPVIDs,
		readErrorSummary: "Unable to read port PVIDs",
		notFoundSummary:  "Unable to refresh port PVID",
		notFoundDetail:   "Port 3 was not found after apply.",
		// applyPortPVID requires 802.1Q mode enabled and the PVID's VLAN to exist before writing.
		setup: func(fake *fakeclient.Client) {
			fake.SetVLANTable(model.VLANTable{Enabled: true, VLANs: []model.VLAN{{ID: 10, Name: "office"}}})
		},
	},
	{
		name:             "port_setting",
		newResource:      NewPortSettingResource,
		planValues:       map[string]tftypesValue{"port_id": attrNumber(3), "enabled": attrBool(true), "speed_config": attrNumber(4), "flow_control_config": attrNumber(1)},
		failMethod:       fakeclient.MethodGetPorts,
		readErrorSummary: "Unable to read ports",
		notFoundSummary:  "Unable to refresh port settings",
		notFoundDetail:   "Port 3 was not found after apply.",
	},
	{
		name:             "lag",
		newResource:      NewLAGResource,
		planValues:       map[string]tftypesValue{"group_id": attrNumber(1), "ports": attrInt64Set(6, 5)},
		failMethod:       fakeclient.MethodGetLAGs,
		readErrorSummary: "Unable to read LAG settings",
		notFoundSummary:  "Unable to refresh LAG",
		notFoundDetail:   "LAG group 1 was not found after apply.",
	},
	{
		name:             "port_qos_priority",
		newResource:      NewPortQoSPriorityResource,
		planValues:       map[string]tftypesValue{"port_id": attrNumber(3), "priority": attrNumber(2)},
		failMethod:       fakeclient.MethodGetPortQoSPriorities,
		readErrorSummary: "Unable to read port QoS priorities",
		notFoundSummary:  "Unable to refresh port QoS priority",
		notFoundDetail:   "Port 3 was not found after apply.",
	},
	{
		name:             "port_bandwidth_control",
		newResource:      NewPortBandwidthControlResource,
		planValues:       map[string]tftypesValue{"port_id": attrNumber(2), "ingress_rate_kbps": attrNumber(1024), "egress_rate_kbps": attrNumber(1984)},
		failMethod:       fakeclient.MethodGetPortBandwidthControls,
		readErrorSummary: "Unable to read bandwidth control settings",
		notFoundSummary:  "Unable to refresh bandwidth control",
		notFoundDetail:   "Port 2 was not found after apply.",
	},
	{
		name:             "port_storm_control",
		newResource:      NewPortStormControlResource,
		planValues:       map[string]tftypesValue{"port_id": attrNumber(3), "enabled": attrBool(true), "rate_kbps": attrNumber(3008), "storm_types": attrStringSet("multicast", "broadcast")},
		failMethod:       fakeclient.MethodGetPortStormControls,
		readErrorSummary: "Unable to read storm-control settings",
		notFoundSummary:  "Unable to refresh storm control",
		notFoundDetail:   "Port 3 was not found after apply.",
	},
	{
		name:             "igmp_snooping",
		newResource:      NewIGMPSnoopingResource,
		planValues:       map[string]tftypesValue{"enabled": attrBool(true), "report_message_suppression": attrBool(false)},
		failMethod:       fakeclient.MethodGetIGMPSnooping,
		readErrorSummary: "Unable to read IGMP snooping settings",
	},
	{
		name:             "qos_mode",
		newResource:      NewQoSModeResource,
		planValues:       map[string]tftypesValue{"mode": attrString("port_based")},
		failMethod:       fakeclient.MethodGetQoSMode,
		readErrorSummary: "Unable to read QoS mode",
	},
}

// TestCreateReadFailureDuringApplyRefreshSurfacesScanDiagnostic pins the
// apply-refresh envelope's error branch: with the write succeeding and the
// post-apply refresh's read failing, Create must surface the scan-level
// diagnostic from the read hook (the refresh is a spec.read call, so the
// failure texts are the hooks' own) and still record exactly one write.
func TestCreateReadFailureDuringApplyRefreshSurfacesScanDiagnostic(t *testing.T) {
	ctx := context.Background()

	for _, test := range applyRefreshSpecs {
		t.Run(test.name, func(t *testing.T) {
			fake := fakeclient.New()
			if test.setup != nil {
				test.setup(fake)
			}
			fake.FailMethod(test.failMethod, errors.New("switch unreachable"))
			target := test.newResource()
			configureTestResource(t, target, fake)

			response := &resource.CreateResponse{State: crudNullState(t, target)}
			target.Create(ctx, resource.CreateRequest{
				Plan: crudPlan(t, target, test.planValues),
			}, response)

			if !hasErrorWithSummary(response.Diagnostics, test.readErrorSummary) {
				t.Fatalf("Create() diagnostics = %v, want an %q error", response.Diagnostics, test.readErrorSummary)
			}
			if !hasErrorIncluding(response.Diagnostics, "switch unreachable") {
				t.Errorf("Create() diagnostics = %v, want the injected read error in the detail", response.Diagnostics)
			}
			if got := len(fake.Writes()); got != 1 {
				t.Errorf("len(fake.Writes()) = %d, want exactly one successful write before the refresh failure", got)
			}
		})
	}
}

// TestCreateNotFoundAfterApplySurfacesKeyedDiagnostic pins the
// refreshAfterApply not-found branch for the seven keyed resources: with an
// empty canned world the write succeeds, the refresh finds nothing, and the
// diagnostics carry the resource's verbatim notFoundAfterApply texts.
// Singletons (igmp_snooping, qos_mode) always report found, so they have no
// entry here.
func TestCreateNotFoundAfterApplySurfacesKeyedDiagnostic(t *testing.T) {
	ctx := context.Background()

	for _, test := range applyRefreshSpecs {
		if test.notFoundSummary == "" {
			continue
		}
		t.Run(test.name, func(t *testing.T) {
			// The canned world is empty except for whatever the resource's
			// apply requires (writes succeed, the refreshed table misses
			// the written instance).
			fake := fakeclient.New()
			if test.setup != nil {
				test.setup(fake)
			}
			target := test.newResource()
			configureTestResource(t, target, fake)

			response := &resource.CreateResponse{State: crudNullState(t, target)}
			target.Create(ctx, resource.CreateRequest{
				Plan: crudPlan(t, target, test.planValues),
			}, response)

			if !hasErrorWithSummary(response.Diagnostics, test.notFoundSummary) {
				t.Fatalf("Create() diagnostics = %v, want an %q error", response.Diagnostics, test.notFoundSummary)
			}
			if !hasErrorIncluding(response.Diagnostics, test.notFoundDetail) {
				t.Errorf("Create() diagnostics = %v, want the not-found detail %q", response.Diagnostics, test.notFoundDetail)
			}
			if got := len(fake.Writes()); got != 1 {
				t.Errorf("len(fake.Writes()) = %d, want exactly one successful write before the refresh not-found", got)
			}
		})
	}
}
