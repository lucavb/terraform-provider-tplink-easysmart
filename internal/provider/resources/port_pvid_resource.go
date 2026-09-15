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

type portPVIDResourceModel struct {
	ID     types.String `tfsdk:"id"`
	PortID types.Int64  `tfsdk:"port_id"`
	PVID   types.Int64  `tfsdk:"pvid"`
}

func NewPortPVIDResource() resource.Resource {
	return &resourceBase[portPVIDResourceModel]{spec: portPVIDSpec}
}

var portPVIDSpec = resourceSpec[portPVIDResourceModel]{
	typeNameSuffix: "port_pvid",
	schema: resourceschema.Schema{
		Description: "Manage the 802.1Q PVID for one switch port.",
		Attributes: map[string]resourceschema.Attribute{
			"id": resourceschema.StringAttribute{
				Computed:    true,
				Description: "Terraform resource identifier derived from port_id.",
			},
			"port_id": resourceschema.Int64Attribute{
				Required:    true,
				Description: "Physical switch port number.",
			},
			"pvid": resourceschema.Int64Attribute{
				Required:    true,
				Description: "Existing VLAN ID assigned as the port PVID. The VLAN must already exist on the switch.",
			},
		},
	},
	apply:  applyPortPVID,
	read:   readPortPVIDRow,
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

func applyPortPVID(ctx context.Context, cli client.Client, _ portPVIDResourceModel, plan portPVIDResourceModel, diags *diag.Diagnostics) (portPVIDResourceModel, bool) {
	portID := plan.PortID.ValueInt64()
	if portID < 1 {
		diags.AddAttributeError(path.Root("port_id"), "Invalid port ID", "port_id must be greater than zero.")
		return portPVIDResourceModel{}, false
	}

	pvid := plan.PVID.ValueInt64()
	if pvid < 1 || pvid > 4094 {
		diags.AddAttributeError(path.Root("pvid"), "Invalid PVID", "pvid must be in the range 1-4094.")
		return portPVIDResourceModel{}, false
	}

	table, err := cli.GetVLANs(ctx)
	if err != nil {
		diags.AddError("Unable to validate VLAN table", err.Error())
		return portPVIDResourceModel{}, false
	}

	foundVLAN := false
	for _, vlan := range table.VLANs {
		if int64(vlan.ID) == pvid {
			foundVLAN = true
			break
		}
	}
	if !foundVLAN {
		diags.AddError("Missing VLAN for PVID", fmt.Sprintf("VLAN %d does not exist on the switch.", pvid))
		return portPVIDResourceModel{}, false
	}

	if err := cli.SetPortPVID(ctx, int(portID), int(pvid)); err != nil {
		diags.AddError("Unable to apply port PVID", err.Error())
		return portPVIDResourceModel{}, false
	}

	// Post-apply refresh: live pages by policy (flash-commit timing,
	// ADR-0001); the client satisfies state.Reader via the embedded seam.
	refreshed, found := scanPortPVID(ctx, cli, portID, diags)
	if diags.HasError() {
		return portPVIDResourceModel{}, false
	}
	if !found {
		diags.AddError("Unable to refresh port PVID", fmt.Sprintf("Port %d was not found after apply.", portID))
		return portPVIDResourceModel{}, false
	}

	return refreshed, true
}

// readPortPVIDRow refreshes one port's PVID from a state.Reader: from the
// snapshot on the drift path (Read), and from the live PVID page on the
// post-apply refresh path (apply passes the client itself, which satisfies
// state.Reader via the embedded seam). Found/not-found semantics are
// identical on both paths.
func readPortPVIDRow(ctx context.Context, reader state.Reader, current portPVIDResourceModel, diags *diag.Diagnostics) (portPVIDResourceModel, bool) {
	return scanPortPVID(ctx, reader, current.PortID.ValueInt64(), diags)
}

func scanPortPVID(ctx context.Context, reader state.Reader, portID int64, diags *diag.Diagnostics) (portPVIDResourceModel, bool) {
	pvids, err := reader.GetPVIDs(ctx)
	if err != nil {
		diags.AddError("Unable to read port PVIDs", err.Error())
		return portPVIDResourceModel{}, false
	}

	for _, entry := range pvids {
		if int64(entry.PortID) != portID {
			continue
		}
		return portPVIDResourceModel{
			ID:     stringifyID(portID),
			PortID: types.Int64Value(portID),
			PVID:   types.Int64Value(int64(entry.PVID)),
		}, true
	}

	return portPVIDResourceModel{}, false
}
