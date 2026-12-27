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

const vlan8021QModeID = "vlan_8021q_mode"

type vlan8021QModeResourceModel struct {
	ID      types.String `tfsdk:"id"`
	Enabled types.Bool   `tfsdk:"enabled"`
}

func NewVLAN8021QModeResource() resource.Resource {
	return &resourceBase[vlan8021QModeResourceModel]{spec: vlan8021QModeSpec}
}

var vlan8021QModeSpec = resourceSpec[vlan8021QModeResourceModel]{
	typeNameSuffix: "vlan_8021q_mode",
	schema: resourceschema.Schema{
		Description: "Manage the switch-wide 802.1Q VLAN mode. Disabling the mode makes VLAN and PVID configuration inactive; do not manage vlan_8021q or port_pvid resources in the same configuration while it is disabled. Deleting this singleton resource stops managing the setting and leaves the switch in its last applied mode.",
		Attributes: map[string]resourceschema.Attribute{
			"id": resourceschema.StringAttribute{
				Computed:    true,
				Description: "Terraform resource identifier for the singleton 802.1Q VLAN mode object.",
			},
			"enabled": resourceschema.BoolAttribute{
				Required:    true,
				Description: "Whether 802.1Q VLAN mode is enabled on the switch.",
			},
		},
	},
	apply:  applyVLAN8021QMode,
	read:   readVLAN8021QMode,
	delete: nil,
	importSpec: constantImportSpec(vlan8021QModeID,
		"Invalid import identifier",
		fmt.Sprintf("Expected import ID %q for vlan_8021q_mode, got %%q.", vlan8021QModeID)),
	// BackupReader.GetVLANs zero-fills VLANTable.Enabled because the config
	// backup parser does not decode the 802.1Q enable flag, so drift reads
	// stay on the live page per ADR-0001.
	driftFromSnapshot: false,
	// SetVLAN8021QEnabled posts to /qvlanSet.cgi, shared with vlan_8021q.
	vlanLock: true,
}

func applyVLAN8021QMode(ctx context.Context, cli client.Client, _ vlan8021QModeResourceModel, plan vlan8021QModeResourceModel, diags *diag.Diagnostics) bool {
	if err := cli.SetVLAN8021QEnabled(ctx, plan.Enabled.ValueBool()); err != nil {
		diags.AddError("Unable to apply 802.1Q VLAN mode", err.Error())
		return false
	}

	return true
}

func readVLAN8021QMode(ctx context.Context, reader state.Reader, _ vlan8021QModeResourceModel, diags *diag.Diagnostics) (vlan8021QModeResourceModel, bool) {
	table, err := reader.GetVLANs(ctx)
	if err != nil {
		diags.AddError("Unable to read 802.1Q VLAN mode", err.Error())
		return vlan8021QModeResourceModel{}, false
	}

	return vlan8021QModeResourceModel{
		ID:      types.StringValue(vlan8021QModeID),
		Enabled: types.BoolValue(table.Enabled),
	}, true
}
