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

type portBandwidthControlResourceModel struct {
	ID              types.String `tfsdk:"id"`
	PortID          types.Int64  `tfsdk:"port_id"`
	IngressRateKbps types.Int64  `tfsdk:"ingress_rate_kbps"`
	EgressRateKbps  types.Int64  `tfsdk:"egress_rate_kbps"`
}

func NewPortBandwidthControlResource() resource.Resource {
	return &resourceBase[portBandwidthControlResourceModel]{spec: portBandwidthControlSpec}
}

var portBandwidthControlSpec = resourceSpec[portBandwidthControlResourceModel]{
	typeNameSuffix: "port_bandwidth_control",
	schema: resourceschema.Schema{
		Description: "Manage one switch port's ingress and egress bandwidth-control rates.",
		Attributes: map[string]resourceschema.Attribute{
			"id": resourceschema.StringAttribute{
				Computed:    true,
				Description: "Terraform resource identifier derived from port_id.",
			},
			"port_id": resourceschema.Int64Attribute{
				Required:    true,
				Description: "Physical switch port number.",
			},
			"ingress_rate_kbps": resourceschema.Int64Attribute{
				Required:    true,
				Description: "Ingress rate limit in Kbps. Set to `0` for unlimited.",
			},
			"egress_rate_kbps": resourceschema.Int64Attribute{
				Required:    true,
				Description: "Egress rate limit in Kbps. Set to `0` for unlimited.",
			},
		},
	},
	apply:  applyPortBandwidthControl,
	read:   readPortBandwidthControlRow,
	delete: nil,
	importSpec: resourceImportSpec{
		shape:          importNumeric,
		attr:           "port_id",
		min:            1,
		invalidSummary: "Invalid port ID",
		invalidDetail:  "port_id must be greater than zero.",
	},
	driftFromSnapshot: true,
}

func applyPortBandwidthControl(ctx context.Context, cli client.Client, _ portBandwidthControlResourceModel, plan portBandwidthControlResourceModel, diags *diag.Diagnostics) (portBandwidthControlResourceModel, bool) {
	portID := plan.PortID.ValueInt64()
	if portID < 1 {
		diags.AddAttributeError(path.Root("port_id"), "Invalid port ID", "port_id must be greater than zero.")
		return portBandwidthControlResourceModel{}, false
	}

	ingress := plan.IngressRateKbps.ValueInt64()
	if ingress < 0 || ingress > 1000000 {
		diags.AddAttributeError(path.Root("ingress_rate_kbps"), "Invalid ingress rate", "ingress_rate_kbps must be in the range 0-1000000.")
		return portBandwidthControlResourceModel{}, false
	}

	egress := plan.EgressRateKbps.ValueInt64()
	if egress < 0 || egress > 1000000 {
		diags.AddAttributeError(path.Root("egress_rate_kbps"), "Invalid egress rate", "egress_rate_kbps must be in the range 0-1000000.")
		return portBandwidthControlResourceModel{}, false
	}

	if err := cli.SetPortBandwidthControl(ctx, int(portID), int(ingress), int(egress)); err != nil {
		diags.AddError("Unable to apply bandwidth control", err.Error())
		return portBandwidthControlResourceModel{}, false
	}

	// Post-apply refresh: live pages by policy (flash-commit timing,
	// ADR-0001); the client satisfies state.Reader via the embedded seam.
	refreshed, found := scanPortBandwidthControl(ctx, cli, portID, diags)
	if diags.HasError() {
		return portBandwidthControlResourceModel{}, false
	}
	if !found {
		diags.AddError("Unable to refresh bandwidth control", fmt.Sprintf("Port %d was not found after apply.", portID))
		return portBandwidthControlResourceModel{}, false
	}

	return refreshed, true
}

// readPortBandwidthControlRow refreshes one port's rates from a
// state.Reader: from the snapshot on the drift path (Read), and from the
// live QosBandWidthControlRpm page on the post-apply refresh path (apply
// passes the client itself, which satisfies state.Reader via the embedded
// seam). The mapper consumes only PortID/IngressRateKbps/EgressRateKbps;
// TrunkGroup is not served by the snapshot. Found/not-found semantics are
// identical on both paths.
func readPortBandwidthControlRow(ctx context.Context, reader state.Reader, current portBandwidthControlResourceModel, diags *diag.Diagnostics) (portBandwidthControlResourceModel, bool) {
	return scanPortBandwidthControl(ctx, reader, current.PortID.ValueInt64(), diags)
}

func scanPortBandwidthControl(ctx context.Context, reader state.Reader, portID int64, diags *diag.Diagnostics) (portBandwidthControlResourceModel, bool) {
	entries, err := reader.GetPortBandwidthControls(ctx)
	if err != nil {
		diags.AddError("Unable to read bandwidth control settings", err.Error())
		return portBandwidthControlResourceModel{}, false
	}

	for _, entry := range entries {
		if int64(entry.PortID) != portID {
			continue
		}

		return portBandwidthControlResourceModel{
			ID:              stringifyID(portID),
			PortID:          types.Int64Value(portID),
			IngressRateKbps: types.Int64Value(int64(entry.IngressRateKbps)),
			EgressRateKbps:  types.Int64Value(int64(entry.EgressRateKbps)),
		}, true
	}

	return portBandwidthControlResourceModel{}, false
}
