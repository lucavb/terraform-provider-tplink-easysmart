package resources

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/state"
)

type portSettingResourceModel struct {
	ID                types.String `tfsdk:"id"`
	PortID            types.Int64  `tfsdk:"port_id"`
	Enabled           types.Bool   `tfsdk:"enabled"`
	SpeedConfig       types.Int64  `tfsdk:"speed_config"`
	FlowControlConfig types.Int64  `tfsdk:"flow_control_config"`
}

func NewPortSettingResource() resource.Resource {
	return &resourceBase[portSettingResourceModel]{spec: portSettingSpec}
}

var portSettingSpec = resourceSpec[portSettingResourceModel]{
	typeNameSuffix: "port_setting",
	schema: resourceschema.Schema{
		Description: "Manage one switch port's configurable status, speed, and flow control values.",
		Attributes: map[string]resourceschema.Attribute{
			"id": resourceschema.StringAttribute{
				Computed:    true,
				Description: "Terraform resource identifier derived from port_id.",
			},
			"port_id": resourceschema.Int64Attribute{
				Required:    true,
				Description: "Physical switch port number.",
			},
			"enabled": resourceschema.BoolAttribute{
				Required:    true,
				Description: "Administrative enable state for the port.",
			},
			"speed_config": resourceschema.Int64Attribute{
				Required:    true,
				Description: "Configured speed and duplex enum from the device page model. Valid observed values are 1 through 6.",
			},
			"flow_control_config": resourceschema.Int64Attribute{
				Required:    true,
				Description: "Configured flow-control enum from the device page model. Valid values are 0 or 1.",
			},
		},
	},
	apply:             applyPortSetting,
	read:              readPortSettingRow,
	delete:            nil,
	importSpec:        resourceImportSpec{shape: importDisabled},
	driftFromSnapshot: true,
}

func applyPortSetting(ctx context.Context, cli client.Client, prior portSettingResourceModel, plan portSettingResourceModel, diags *diag.Diagnostics) (portSettingResourceModel, bool) {
	portID := plan.PortID.ValueInt64()
	if portID < 1 {
		diags.AddAttributeError(path.Root("port_id"), "Invalid port ID", "port_id must be greater than zero.")
		return portSettingResourceModel{}, false
	}

	speed := int(plan.SpeedConfig.ValueInt64())
	if speed < 1 || speed > 6 {
		diags.AddAttributeError(path.Root("speed_config"), "Invalid speed_config", "speed_config must be one of the observed device enum values 1-6.")
		return portSettingResourceModel{}, false
	}

	flow := int(plan.FlowControlConfig.ValueInt64())
	if flow < 0 || flow > 1 {
		diags.AddAttributeError(path.Root("flow_control_config"), "Invalid flow_control_config", "flow_control_config must be 0 or 1.")
		return portSettingResourceModel{}, false
	}

	var enabledArg *bool
	var speedArg *int
	var flowArg *int

	enabled := plan.Enabled.ValueBool()
	if prior.ID.IsNull() || prior.Enabled.IsNull() || prior.Enabled.ValueBool() != enabled {
		enabledArg = &enabled
	}
	if prior.ID.IsNull() || prior.SpeedConfig.IsNull() || prior.SpeedConfig.ValueInt64() != plan.SpeedConfig.ValueInt64() {
		speedArg = &speed
	}
	if prior.ID.IsNull() || prior.FlowControlConfig.IsNull() || prior.FlowControlConfig.ValueInt64() != plan.FlowControlConfig.ValueInt64() {
		flowArg = &flow
	}

	if err := cli.UpdatePortSettings(ctx, int(portID), enabledArg, speedArg, flowArg); err != nil {
		diags.AddError("Unable to apply port settings", err.Error())
		return portSettingResourceModel{}, false
	}

	// Post-apply refresh: live pages by policy (flash-commit timing,
	// ADR-0001); the client satisfies state.Reader via the embedded seam.
	refreshed, found := scanPortSetting(ctx, cli, portID, diags)
	if diags.HasError() {
		return portSettingResourceModel{}, false
	}
	if !found {
		diags.AddError("Unable to refresh port settings", fmt.Sprintf("Port %d was not found after apply.", portID))
		return portSettingResourceModel{}, false
	}

	return refreshed, true
}

// readPortSettingRow refreshes one port from a state.Reader, which the seam
// serves PARTIALLY: Enabled, SpeedConfig (with the snapshot adapter's
// speed-0 fallback when reading the backup), and FlowControlConfig. The
// live path (post-apply refresh) carries SpeedActual/FlowControlActual/
// TrunkMember, but the mapper must not read fields the snapshot does not
// serve, so those are deliberately not consumed here. Found/not-found
// semantics are identical on both paths.
func readPortSettingRow(ctx context.Context, reader state.Reader, current portSettingResourceModel, diags *diag.Diagnostics) (portSettingResourceModel, bool) {
	return scanPortSetting(ctx, reader, current.PortID.ValueInt64(), diags)
}

func scanPortSetting(ctx context.Context, reader state.Reader, portID int64, diags *diag.Diagnostics) (portSettingResourceModel, bool) {
	ports, err := reader.GetPorts(ctx)
	if err != nil {
		diags.AddError("Unable to read ports", err.Error())
		return portSettingResourceModel{}, false
	}

	for _, port := range ports {
		if int64(port.ID) != portID {
			continue
		}
		return portSettingResourceModel{
			ID:                stringifyID(portID),
			PortID:            types.Int64Value(portID),
			Enabled:           types.BoolValue(port.Enabled),
			SpeedConfig:       types.Int64Value(int64(port.SpeedConfig)),
			FlowControlConfig: types.Int64Value(int64(port.FlowControlConfig)),
		}, true
	}

	return portSettingResourceModel{}, false
}
