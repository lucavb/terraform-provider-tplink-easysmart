package resources

// Guard-level unit tests for the generic resource envelope's nil-client and
// import-disabled branches in base.go. These run resources that were never
// Configure()d, so every mutating/refreshing method must short-circuit with
// the "Unconfigured resource client" diagnostic, and the importDisabled
// import shape must reject ImportState without setting any attribute.

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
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
