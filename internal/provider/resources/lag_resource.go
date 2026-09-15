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
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/normalize"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/state"
)

type lagResourceModel struct {
	ID      types.String `tfsdk:"id"`
	GroupID types.Int64  `tfsdk:"group_id"`
	Ports   types.Set    `tfsdk:"ports"`
}

func NewLAGResource() resource.Resource {
	return &resourceBase[lagResourceModel]{spec: lagSpec}
}

var lagSpec = resourceSpec[lagResourceModel]{
	typeNameSuffix: "lag",
	schema: resourceschema.Schema{
		Description: "Manage one static LAG group and its member ports.",
		Attributes: map[string]resourceschema.Attribute{
			"id": resourceschema.StringAttribute{
				Computed:    true,
				Description: "Terraform resource identifier derived from group_id.",
			},
			"group_id": resourceschema.Int64Attribute{
				Required:    true,
				Description: "Static LAG group number.",
			},
			"ports": resourceschema.SetAttribute{
				Required:    true,
				ElementType: types.Int64Type,
				Description: "Ports assigned to the LAG group.",
			},
		},
	},
	apply: applyLAG,
	read:  readLAGRow,
	delete: func(ctx context.Context, cli client.Client, current lagResourceModel, diags *diag.Diagnostics) {
		if err := cli.DeleteLAG(ctx, int(current.GroupID.ValueInt64())); err != nil {
			diags.AddError("Unable to delete LAG", err.Error())
		}
	},
	importSpec: resourceImportSpec{
		shape:          importNumeric,
		attr:           "group_id",
		min:            1,
		invalidSummary: "Invalid group ID",
		invalidDetail:  "group_id must be greater than zero.",
	},
	// LAG data does not exist in the binary backup at all, so drift reads
	// are fully live per ADR-0001.
	driftFromSnapshot: false,
}

func applyLAG(ctx context.Context, cli client.Client, _ lagResourceModel, plan lagResourceModel, diags *diag.Diagnostics) (lagResourceModel, bool) {
	groupID := plan.GroupID.ValueInt64()
	if groupID < 1 {
		diags.AddAttributeError(path.Root("group_id"), "Invalid group ID", "group_id must be greater than zero.")
		return lagResourceModel{}, false
	}

	ports, portDiags := intsFromSet(ctx, plan.Ports)
	diags.Append(portDiags...)
	if diags.HasError() {
		return lagResourceModel{}, false
	}
	ports = normalize.NormalizePorts(ports)

	if len(ports) < 2 {
		diags.AddAttributeError(path.Root("ports"), "Invalid LAG ports", "At least two ports must be selected for a LAG.")
		return lagResourceModel{}, false
	}

	if err := cli.UpsertLAG(ctx, int(groupID), ports); err != nil {
		diags.AddError("Unable to apply LAG settings", err.Error())
		return lagResourceModel{}, false
	}

	// Post-apply refresh: live pages by policy (flash-commit timing,
	// ADR-0001); the client satisfies state.Reader via the embedded seam.
	refreshed, found := scanLAG(ctx, cli, groupID, diags)
	if diags.HasError() {
		return lagResourceModel{}, false
	}
	if !found {
		diags.AddError("Unable to refresh LAG", fmt.Sprintf("LAG group %d was not found after apply.", groupID))
		return lagResourceModel{}, false
	}

	return refreshed, true
}

// readLAGRow refreshes one LAG group from a state.Reader. LAG is fully live
// (driftFromSnapshot false): no LAG data exists in the binary backup.
// A group entry whose port list is empty is treated as not found, matching
// the pre-seam readLAG.
func readLAGRow(ctx context.Context, reader state.Reader, current lagResourceModel, diags *diag.Diagnostics) (lagResourceModel, bool) {
	return scanLAG(ctx, reader, current.GroupID.ValueInt64(), diags)
}

func scanLAG(ctx context.Context, reader state.Reader, groupID int64, diags *diag.Diagnostics) (lagResourceModel, bool) {
	state, err := reader.GetLAGs(ctx)
	if err != nil {
		diags.AddError("Unable to read LAG settings", err.Error())
		return lagResourceModel{}, false
	}

	for _, group := range state.Groups {
		if int64(group.GroupID) != groupID {
			continue
		}
		if len(group.Ports) == 0 {
			return lagResourceModel{}, false
		}

		ports, portDiags := int64SetFromInts(ctx, group.Ports)
		diags.Append(portDiags...)
		if diags.HasError() {
			return lagResourceModel{}, false
		}

		return lagResourceModel{
			ID:      stringifyID(groupID),
			GroupID: types.Int64Value(groupID),
			Ports:   ports,
		}, true
	}

	return lagResourceModel{}, false
}
