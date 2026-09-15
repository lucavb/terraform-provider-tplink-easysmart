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

type portQoSPriorityResourceModel struct {
	ID       types.String `tfsdk:"id"`
	PortID   types.Int64  `tfsdk:"port_id"`
	Priority types.Int64  `tfsdk:"priority"`
}

func NewPortQoSPriorityResource() resource.Resource {
	return &resourceBase[portQoSPriorityResourceModel]{spec: portQoSPrioritySpec}
}

var portQoSPrioritySpec = resourceSpec[portQoSPriorityResourceModel]{
	typeNameSuffix: "port_qos_priority",
	schema: resourceschema.Schema{
		Description: "Manage one switch port's port-based QoS priority queue.",
		Attributes: map[string]resourceschema.Attribute{
			"id": resourceschema.StringAttribute{
				Computed:    true,
				Description: "Terraform resource identifier derived from port_id.",
			},
			"port_id": resourceschema.Int64Attribute{
				Required:    true,
				Description: "Physical switch port number.",
			},
			"priority": resourceschema.Int64Attribute{
				Required:    true,
				Description: "Port-based priority queue in the range 1-4.",
			},
		},
	},
	apply:  applyPortQoSPriority,
	read:   readPortQoSPriorityRow,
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

func applyPortQoSPriority(ctx context.Context, cli client.Client, _ portQoSPriorityResourceModel, plan portQoSPriorityResourceModel, diags *diag.Diagnostics) (portQoSPriorityResourceModel, bool) {
	portID := plan.PortID.ValueInt64()
	if portID < 1 {
		diags.AddAttributeError(path.Root("port_id"), "Invalid port ID", "port_id must be greater than zero.")
		return portQoSPriorityResourceModel{}, false
	}

	priority := plan.Priority.ValueInt64()
	if priority < 1 || priority > 4 {
		diags.AddAttributeError(path.Root("priority"), "Invalid priority", "priority must be in the range 1-4.")
		return portQoSPriorityResourceModel{}, false
	}

	if err := cli.SetPortQoSPriority(ctx, int(portID), int(priority)); err != nil {
		diags.AddError("Unable to apply port QoS priority", err.Error())
		return portQoSPriorityResourceModel{}, false
	}

	// Post-apply refresh: live pages by policy (flash-commit timing,
	// ADR-0001); the client satisfies state.Reader via the embedded seam.
	refreshed, found := scanPortQoSPriority(ctx, cli, portID, diags)
	if diags.HasError() {
		return portQoSPriorityResourceModel{}, false
	}
	if !found {
		diags.AddError("Unable to refresh port QoS priority", fmt.Sprintf("Port %d was not found after apply.", portID))
		return portQoSPriorityResourceModel{}, false
	}

	return refreshed, true
}

// readPortQoSPriorityRow refreshes one port's QoS priority from a
// state.Reader: from the snapshot on the drift path (Read), and from the
// live QoS page on the post-apply refresh path (apply passes the client
// itself, which satisfies state.Reader via the embedded seam). The mapper
// consumes only PortID/Priority; TrunkGroup is not served by the snapshot.
// Found/not-found semantics are identical on both paths.
func readPortQoSPriorityRow(ctx context.Context, reader state.Reader, current portQoSPriorityResourceModel, diags *diag.Diagnostics) (portQoSPriorityResourceModel, bool) {
	return scanPortQoSPriority(ctx, reader, current.PortID.ValueInt64(), diags)
}

func scanPortQoSPriority(ctx context.Context, reader state.Reader, portID int64, diags *diag.Diagnostics) (portQoSPriorityResourceModel, bool) {
	priorities, err := reader.GetPortQoSPriorities(ctx)
	if err != nil {
		diags.AddError("Unable to read port QoS priorities", err.Error())
		return portQoSPriorityResourceModel{}, false
	}

	for _, entry := range priorities {
		if int64(entry.PortID) != portID {
			continue
		}

		return portQoSPriorityResourceModel{
			ID:       stringifyID(portID),
			PortID:   types.Int64Value(portID),
			Priority: types.Int64Value(int64(entry.Priority)),
		}, true
	}

	return portQoSPriorityResourceModel{}, false
}
