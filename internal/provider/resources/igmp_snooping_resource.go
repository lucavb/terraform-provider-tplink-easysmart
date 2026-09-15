package resources

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/state"
)

const igmpSnoopingID = "igmp_snooping"

type igmpSnoopingResourceModel struct {
	ID                       types.String `tfsdk:"id"`
	Enabled                  types.Bool   `tfsdk:"enabled"`
	ReportMessageSuppression types.Bool   `tfsdk:"report_message_suppression"`
}

func NewIGMPSnoopingResource() resource.Resource {
	return &resourceBase[igmpSnoopingResourceModel]{spec: igmpSnoopingSpec}
}

var igmpSnoopingSpec = resourceSpec[igmpSnoopingResourceModel]{
	typeNameSuffix: "igmp_snooping",
	schema: resourceschema.Schema{
		Description: "Manage the switch-wide IGMP snooping settings.",
		Attributes: map[string]resourceschema.Attribute{
			"id": resourceschema.StringAttribute{
				Computed:    true,
				Description: "Terraform resource identifier for the singleton IGMP snooping object.",
			},
			"enabled": resourceschema.BoolAttribute{
				Required:    true,
				Description: "Whether IGMP snooping is enabled on the switch.",
			},
			"report_message_suppression": resourceschema.BoolAttribute{
				Required:    true,
				Description: "Whether IGMP report message suppression is enabled.",
			},
		},
	},
	apply:  applyIGMPSnooping,
	read:   readIGMPSnoopingRow,
	delete: nil,
	importSpec: resourceImportSpec{
		shape:           importConstant,
		constantID:      igmpSnoopingID,
		constantSummary: "Invalid import identifier",
		constantDetail:  fmt.Sprintf("Expected import ID %q for igmp_snooping, got %%q.", igmpSnoopingID),
	},
	driftFromSnapshot: true,
}

func applyIGMPSnooping(ctx context.Context, cli client.Client, _ igmpSnoopingResourceModel, plan igmpSnoopingResourceModel, diags *diag.Diagnostics) (igmpSnoopingResourceModel, bool) {
	if err := cli.UpdateIGMPSnooping(ctx, plan.Enabled.ValueBool(), plan.ReportMessageSuppression.ValueBool()); err != nil {
		diags.AddError("Unable to apply IGMP snooping settings", err.Error())
		return igmpSnoopingResourceModel{}, false
	}

	// Post-apply refresh: live pages by policy (flash-commit timing,
	// ADR-0001); the client satisfies state.Reader via the embedded seam.
	refreshed, ok := readIGMPSnoopingRow(ctx, cli, plan, diags)
	if !ok {
		return igmpSnoopingResourceModel{}, false
	}
	return refreshed, true
}

// readIGMPSnoopingRow refreshes the IGMP snooping settings from a
// state.Reader: from the snapshot on the drift path (Read), and from the
// live IGMP page on the post-apply refresh path (apply passes the client
// itself, which satisfies state.Reader via the embedded seam). The mapper
// consumes only Enabled/ReportMessageSuppression; the Groups payload is not
// served by the snapshot. It always reports found=true when ok, so the
// base's RemoveResource never fires (matching the singleton Read).
func readIGMPSnoopingRow(ctx context.Context, reader state.Reader, _ igmpSnoopingResourceModel, diags *diag.Diagnostics) (igmpSnoopingResourceModel, bool) {
	state, err := reader.GetIGMPSnooping(ctx)
	if err != nil {
		diags.AddError("Unable to read IGMP snooping settings", err.Error())
		return igmpSnoopingResourceModel{}, false
	}

	return igmpSnoopingResourceModel{
		ID:                       types.StringValue(igmpSnoopingID),
		Enabled:                  types.BoolValue(state.Enabled),
		ReportMessageSuppression: types.BoolValue(state.ReportMessageSuppression),
	}, true
}
