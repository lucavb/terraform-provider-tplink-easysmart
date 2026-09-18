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

type qosModeResourceModel struct {
	ID   types.String `tfsdk:"id"`
	Mode types.String `tfsdk:"mode"`
}

func NewQoSModeResource() resource.Resource {
	return &resourceBase[qosModeResourceModel]{spec: qosModeSpec}
}

var qosModeSpec = resourceSpec[qosModeResourceModel]{
	typeNameSuffix: "qos_mode",
	schema: resourceschema.Schema{
		Description: "Manage the switch-wide QoS mode.",
		Attributes: map[string]resourceschema.Attribute{
			"id": resourceschema.StringAttribute{
				Computed:    true,
				Description: "Terraform resource identifier for the singleton QoS mode object.",
			},
			"mode": resourceschema.StringAttribute{
				Required:    true,
				Description: "QoS mode. Supported values are `port_based`, `dot1p_based`, and `dscp_dot1p_based`.",
			},
		},
	},
	apply:  applyQoSMode,
	read:   readQoSModeRow,
	delete: nil,
	importSpec: constantImportSpec(qosModeID,
		"Invalid import identifier",
		fmt.Sprintf("Expected import ID %q for qos_mode, got %%q.", qosModeID)),
	driftFromSnapshot: true,
}

func applyQoSMode(ctx context.Context, cli client.Client, _ qosModeResourceModel, plan qosModeResourceModel, diags *diag.Diagnostics) bool {
	mode, ok := qosModeValue(plan.Mode.ValueString())
	if !ok {
		diags.AddAttributeError(
			path.Root("mode"),
			"Invalid QoS mode",
			fmt.Sprintf("mode must be one of %q, %q, or %q.", "port_based", "dot1p_based", "dscp_dot1p_based"),
		)
		return false
	}

	if err := cli.UpdateQoSMode(ctx, mode); err != nil {
		diags.AddError("Unable to apply QoS mode", err.Error())
		return false
	}

	return true
}

// readQoSModeRow refreshes the QoS mode from a state.Reader: from the
// snapshot on the drift path (Read), and from the live QoS page on the
// post-apply refresh path (apply passes the client itself, which satisfies
// state.Reader via the embedded seam). The mapper consumes only Mode; the
// singleton lookup via qosModeName is identical on both paths (unknown
// values error, no silent fallback). It always reports found=true when ok,
// so the base's RemoveResource never fires (matching the singleton Read).
func readQoSModeRow(ctx context.Context, reader state.Reader, _ qosModeResourceModel, diags *diag.Diagnostics) (qosModeResourceModel, bool) {
	mode, err := reader.GetQoSMode(ctx)
	if err != nil {
		diags.AddError("Unable to read QoS mode", err.Error())
		return qosModeResourceModel{}, false
	}

	modeName, ok := qosModeName(mode.Mode)
	if !ok {
		diags.AddError("Unsupported QoS mode", fmt.Sprintf("Observed unsupported QoS mode value %d.", mode.Mode))
		return qosModeResourceModel{}, false
	}

	return qosModeResourceModel{
		ID:   types.StringValue(qosModeID),
		Mode: types.StringValue(modeName),
	}, true
}
