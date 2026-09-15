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

type portStormControlResourceModel struct {
	ID         types.String `tfsdk:"id"`
	PortID     types.Int64  `tfsdk:"port_id"`
	Enabled    types.Bool   `tfsdk:"enabled"`
	RateKbps   types.Int64  `tfsdk:"rate_kbps"`
	StormTypes types.Set    `tfsdk:"storm_types"`
}

func NewPortStormControlResource() resource.Resource {
	return &resourceBase[portStormControlResourceModel]{spec: portStormControlSpec}
}

var portStormControlSpec = resourceSpec[portStormControlResourceModel]{
	typeNameSuffix: "port_storm_control",
	schema: resourceschema.Schema{
		Description: "Manage one switch port's storm-control rate and enabled storm types.",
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
				Description: "Whether storm control is enabled for the port.",
			},
			"rate_kbps": resourceschema.Int64Attribute{
				Required:    true,
				Description: "Total rate limit in Kbps. Use `0` when `enabled = false`.",
			},
			"storm_types": resourceschema.SetAttribute{
				Required:    true,
				ElementType: types.StringType,
				Description: "Storm types included in the limit. Supported values are `ul_frame`, `multicast`, and `broadcast`. Use an empty set when `enabled = false`.",
			},
		},
	},
	apply:  applyPortStormControl,
	read:   readPortStormControlRow,
	delete: nil,
	importSpec: resourceImportSpec{
		shape:          importNumeric,
		attr:           "port_id",
		min:            1,
		invalidSummary: "Invalid port ID",
		invalidDetail:  "port_id must be greater than zero.",
	},
	// Deliberately FULLY .htm-based, unlike the other cfg-rebound resources
	// (ADR-0001): the cfg storm-rate array at 0x98 is live-poke-proven
	// MULTICAST-ONLY, and UL/Broadcast storm rates are absent from the cfg
	// entirely. A cfg hybrid would read rate 0 for a UL/Broadcast-only
	// storm while the UI reports a real rate, so rate + enabled + types all
	// come from the storm page (scInfo).
	driftFromSnapshot: false,
}

func applyPortStormControl(ctx context.Context, cli client.Client, _ portStormControlResourceModel, plan portStormControlResourceModel, diags *diag.Diagnostics) (portStormControlResourceModel, bool) {
	portID := plan.PortID.ValueInt64()
	if portID < 1 {
		diags.AddAttributeError(path.Root("port_id"), "Invalid port ID", "port_id must be greater than zero.")
		return portStormControlResourceModel{}, false
	}

	stormTypes, stormTypeDiags := stormTypeValuesFromSet(ctx, plan.StormTypes, "storm_types")
	diags.Append(stormTypeDiags...)
	if diags.HasError() {
		return portStormControlResourceModel{}, false
	}

	enabled := plan.Enabled.ValueBool()
	rate := plan.RateKbps.ValueInt64()
	if enabled {
		if rate < 1 || rate > 1000000 {
			diags.AddAttributeError(path.Root("rate_kbps"), "Invalid storm-control rate", "rate_kbps must be in the range 1-1000000 when enabled is true.")
			return portStormControlResourceModel{}, false
		}
		if len(stormTypes) == 0 {
			diags.AddAttributeError(path.Root("storm_types"), "Missing storm types", "storm_types must contain at least one entry when enabled is true.")
			return portStormControlResourceModel{}, false
		}
	} else {
		if rate != 0 {
			diags.AddAttributeError(path.Root("rate_kbps"), "Invalid disabled storm-control rate", "rate_kbps must be 0 when enabled is false.")
			return portStormControlResourceModel{}, false
		}
		if len(stormTypes) != 0 {
			diags.AddAttributeError(path.Root("storm_types"), "Invalid disabled storm types", "storm_types must be empty when enabled is false.")
			return portStormControlResourceModel{}, false
		}
	}

	if err := cli.SetPortStormControl(ctx, int(portID), enabled, int(rate), stormTypes); err != nil {
		diags.AddError("Unable to apply storm control", err.Error())
		return portStormControlResourceModel{}, false
	}

	// Post-apply refresh: live pages by policy (flash-commit timing,
	// ADR-0001); the client satisfies state.Reader via the embedded seam.
	refreshed, found := scanPortStormControl(ctx, cli, portID, diags)
	if diags.HasError() {
		return portStormControlResourceModel{}, false
	}
	if !found {
		diags.AddError("Unable to refresh storm control", fmt.Sprintf("Port %d was not found after apply.", portID))
		return portStormControlResourceModel{}, false
	}

	return refreshed, true
}

// readPortStormControlRow refreshes one port's storm-control state from a
// state.Reader. Storm control is fully live (driftFromSnapshot false): the
// mapper consumes Enabled/RateKbps and maps the StormTypes value bits back
// to names; TrunkGroup is ignored even on the live path.
func readPortStormControlRow(ctx context.Context, reader state.Reader, current portStormControlResourceModel, diags *diag.Diagnostics) (portStormControlResourceModel, bool) {
	return scanPortStormControl(ctx, reader, current.PortID.ValueInt64(), diags)
}

func scanPortStormControl(ctx context.Context, reader state.Reader, portID int64, diags *diag.Diagnostics) (portStormControlResourceModel, bool) {
	entries, err := reader.GetPortStormControls(ctx)
	if err != nil {
		diags.AddError("Unable to read storm-control settings", err.Error())
		return portStormControlResourceModel{}, false
	}

	for _, entry := range entries {
		if int64(entry.PortID) != portID {
			continue
		}

		stormTypes, stormTypeDiags := stormTypeSetFromValues(ctx, entry.StormTypes)
		diags.Append(stormTypeDiags...)
		if diags.HasError() {
			return portStormControlResourceModel{}, false
		}

		rate := entry.RateKbps
		if !entry.Enabled {
			rate = 0
		}

		return portStormControlResourceModel{
			ID:         stringifyID(portID),
			PortID:     types.Int64Value(portID),
			Enabled:    types.BoolValue(entry.Enabled),
			RateKbps:   types.Int64Value(int64(rate)),
			StormTypes: stormTypes,
		}, true
	}

	return portStormControlResourceModel{}, false
}
