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

const maxVLANNameBytes = 10

type vlan8021qResourceModel struct {
	ID            types.String `tfsdk:"id"`
	VLANID        types.Int64  `tfsdk:"vlan_id"`
	Name          types.String `tfsdk:"name"`
	TaggedPorts   types.Set    `tfsdk:"tagged_ports"`
	UntaggedPorts types.Set    `tfsdk:"untagged_ports"`
}

func NewVLAN8021QResource() resource.Resource {
	return &resourceBase[vlan8021qResourceModel]{spec: vlan8021qSpec}
}

var vlan8021qSpec = resourceSpec[vlan8021qResourceModel]{
	typeNameSuffix: "vlan_8021q",
	schema: resourceschema.Schema{
		Description: "Manage one 802.1Q VLAN entry on the switch.",
		Attributes: map[string]resourceschema.Attribute{
			"id": resourceschema.StringAttribute{
				Computed:    true,
				Description: "Terraform resource identifier derived from vlan_id.",
			},
			"vlan_id": resourceschema.Int64Attribute{
				Required:    true,
				Description: "VLAN ID in the range 1-4094.",
			},
			"name": resourceschema.StringAttribute{
				Required:    true,
				Description: "VLAN display name (1-10 bytes; longer names are truncated by the switch).",
			},
			"tagged_ports": resourceschema.SetAttribute{
				Required:    true,
				ElementType: types.Int64Type,
				Description: "Ports that should be tagged members of the VLAN.",
			},
			"untagged_ports": resourceschema.SetAttribute{
				Required:    true,
				ElementType: types.Int64Type,
				Description: "Ports that should be untagged members of the VLAN.",
			},
		},
	},
	apply: applyVLAN8021Q,
	read:  readVLAN8021Q,
	validate: func(ctx context.Context, config vlan8021qResourceModel, diags *diag.Diagnostics) {
		if config.Name.IsNull() || config.Name.IsUnknown() {
			return
		}
		if err := validateVLANName(config.Name.ValueString()); err != nil {
			diags.AddAttributeError(path.Root("name"), "Invalid VLAN name", err.Error())
		}
	},
	// notFoundAfterApply supplies the apply-refresh texts: the write
	// succeeded but the refreshed table does not show the VLAN yet.
	notFoundAfterApply: func(plan vlan8021qResourceModel) (string, string) {
		vlanID := plan.VLANID.ValueInt64()
		return "Unable to refresh VLAN", fmt.Sprintf("VLAN %d was not found after apply.", vlanID)
	},
	delete: deleteVLAN8021Q,
	importSpec: numericImportSpec("vlan_id", 1, 4094,
		"Invalid VLAN ID",
		"vlan_id must be in the range 1-4094."),
	driftFromSnapshot: true,
	vlanLock:          true,
}

func applyVLAN8021Q(ctx context.Context, cli client.Client, _ vlan8021qResourceModel, plan vlan8021qResourceModel, diags *diag.Diagnostics) bool {
	vlanID := plan.VLANID.ValueInt64()
	if vlanID < 1 || vlanID > 4094 {
		diags.AddAttributeError(path.Root("vlan_id"), "Invalid VLAN ID", "vlan_id must be in the range 1-4094.")
		return false
	}

	if err := validateVLANName(plan.Name.ValueString()); err != nil {
		diags.AddAttributeError(path.Root("name"), "Invalid VLAN name", err.Error())
		return false
	}

	taggedPorts, taggedDiags := intsFromSet(ctx, plan.TaggedPorts)
	diags.Append(taggedDiags...)
	untaggedPorts, untaggedDiags := intsFromSet(ctx, plan.UntaggedPorts)
	diags.Append(untaggedDiags...)
	if diags.HasError() {
		return false
	}

	if hasOverlappingPorts(taggedPorts, untaggedPorts) {
		diags.AddError("Invalid VLAN membership", "tagged_ports and untagged_ports must not overlap.")
		return false
	}

	if err := cli.UpsertVLAN(ctx, int(vlanID), plan.Name.ValueString(), taggedPorts, untaggedPorts); err != nil {
		diags.AddError("Unable to apply VLAN", err.Error())
		return false
	}

	return true
}

func deleteVLAN8021Q(ctx context.Context, cli client.Client, current vlan8021qResourceModel, diags *diag.Diagnostics) {
	if err := cli.DeleteVLAN(ctx, int(current.VLANID.ValueInt64())); err != nil {
		diags.AddError("Unable to delete VLAN", err.Error())
	}
}

// readVLAN8021Q refreshes one VLAN entry from a state.Reader: from the
// snapshot on the drift path (Read), and from the live pages on the
// post-apply refresh path (apply passes the client itself, which satisfies
// state.Reader via the embedded seam). Found/not-found semantics are
// identical on both paths.
func readVLAN8021Q(ctx context.Context, reader state.Reader, current vlan8021qResourceModel, diags *diag.Diagnostics) (vlan8021qResourceModel, bool) {
	return scanVLAN8021Q(ctx, reader, current.VLANID.ValueInt64(), diags)
}

func scanVLAN8021Q(ctx context.Context, reader state.Reader, vlanID int64, diags *diag.Diagnostics) (vlan8021qResourceModel, bool) {
	table, err := reader.GetVLANs(ctx)
	if err != nil {
		diags.AddError("Unable to read VLAN table", err.Error())
		return vlan8021qResourceModel{}, false
	}

	for _, vlan := range table.VLANs {
		if int64(vlan.ID) != vlanID {
			continue
		}

		taggedSet, taggedDiags := int64SetFromInts(ctx, normalize.NormalizePorts(vlan.TaggedPorts))
		diags.Append(taggedDiags...)
		untaggedSet, untaggedDiags := int64SetFromInts(ctx, normalize.NormalizePorts(vlan.UntaggedPorts))
		diags.Append(untaggedDiags...)

		return vlan8021qResourceModel{
			ID:            stringifyID(vlanID),
			VLANID:        types.Int64Value(vlanID),
			Name:          types.StringValue(vlan.Name),
			TaggedPorts:   taggedSet,
			UntaggedPorts: untaggedSet,
		}, true
	}

	return vlan8021qResourceModel{}, false
}

func validateVLANName(name string) error {
	if len(name) == 0 {
		return fmt.Errorf("VLAN name must not be empty")
	}
	if len(name) > maxVLANNameBytes {
		return fmt.Errorf("VLAN name must contain at most %d bytes; the switch truncates longer names and Terraform would report an inconsistent result", maxVLANNameBytes)
	}
	return nil
}

func hasOverlappingPorts(left []int, right []int) bool {
	for _, port := range left {
		for _, candidate := range right {
			if port == candidate {
				return true
			}
		}
	}
	return false
}
