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

const igmpSnoopingID = "igmp_snooping"

var (
	_ resource.Resource                = (*igmpSnoopingResource)(nil)
	_ resource.ResourceWithConfigure   = (*igmpSnoopingResource)(nil)
	_ resource.ResourceWithImportState = (*igmpSnoopingResource)(nil)
)

type igmpSnoopingResource struct {
	client client.Client
}

type igmpSnoopingResourceModel struct {
	ID                       types.String `tfsdk:"id"`
	Enabled                  types.Bool   `tfsdk:"enabled"`
	ReportMessageSuppression types.Bool   `tfsdk:"report_message_suppression"`
}

func NewIGMPSnoopingResource() resource.Resource {
	return &igmpSnoopingResource{}
}

func (r *igmpSnoopingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_igmp_snooping"
}

func (r *igmpSnoopingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = resourceschema.Schema{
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
	}
}

func (r *igmpSnoopingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req, resp)
}

func (r *igmpSnoopingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan igmpSnoopingResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	state, ok := r.apply(ctx, plan, &resp.Diagnostics)
	if !ok {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *igmpSnoopingResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	// Drift read policy (ADR-0001): the IGMP state (0x83e) and report
	// suppression (0x83f) bytes are live-poke-proven in both directions, so
	// Read serves from the verified config-backup snapshot via the unified
	// read seam (Snapshot → state.Reader). Errors surface as diagnostics;
	// never silently fall back to the live pages.
	reader, err := r.client.Snapshot(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read config backup", err.Error())
		return
	}

	refreshed, ok := r.readIGMPSnooping(ctx, reader, &resp.Diagnostics)
	if !ok {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &refreshed)...)
}

func (r *igmpSnoopingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan igmpSnoopingResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	state, ok := r.apply(ctx, plan, &resp.Diagnostics)
	if !ok {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *igmpSnoopingResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}

func (r *igmpSnoopingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != igmpSnoopingID {
		resp.Diagnostics.AddAttributeError(
			path.Root("id"),
			"Invalid import identifier",
			fmt.Sprintf("Expected import ID %q for igmp_snooping, got %q.", igmpSnoopingID, req.ID),
		)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

func (r *igmpSnoopingResource) apply(ctx context.Context, plan igmpSnoopingResourceModel, diags *diag.Diagnostics) (igmpSnoopingResourceModel, bool) {
	if r.client == nil {
		diags.AddError("Unconfigured resource client", "The provider client was not configured.")
		return igmpSnoopingResourceModel{}, false
	}

	if err := r.client.UpdateIGMPSnooping(ctx, plan.Enabled.ValueBool(), plan.ReportMessageSuppression.ValueBool()); err != nil {
		diags.AddError("Unable to apply IGMP snooping settings", err.Error())
		return igmpSnoopingResourceModel{}, false
	}

	state, ok := r.readIGMPSnooping(ctx, r.client, diags)
	return state, ok
}

// readIGMPSnooping refreshes the IGMP snooping settings from a state.Reader:
// from the snapshot on the drift path (Read), and from the live IGMP page on
// the post-apply refresh path (apply passes the client itself, which
// satisfies state.Reader via the embedded seam). The mapper consumes only
// Enabled/ReportMessageSuppression; the Groups payload is not served by the
// snapshot. NotFound semantics do not apply: the settings are singleton.
func (r *igmpSnoopingResource) readIGMPSnooping(ctx context.Context, reader state.Reader, diags *diag.Diagnostics) (igmpSnoopingResourceModel, bool) {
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
