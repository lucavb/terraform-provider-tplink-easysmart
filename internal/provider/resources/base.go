package resources

// Generic resource envelope. Every switch resource is described by a
// resourceSpec (schema, hooks, import shape, ADR-0001 read-source policy),
// and resourceBase provides the framework-facing CRUD envelope exactly once:
// Metadata, Schema, Configure, Create, Read, Update, Delete, and ImportState
// are implemented HERE, and the nine resource files keep only their model
// structs, schema values, spec values, domain helpers, and hook bodies.

import (
	"context"
	"fmt"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/state"
)

// Interface coverage for the generic envelope. Every concrete resource
// constructed over resourceBase carries these.
var (
	_ resource.Resource                   = (*resourceBase[struct{}])(nil)
	_ resource.ResourceWithConfigure      = (*resourceBase[struct{}])(nil)
	_ resource.ResourceWithImportState    = (*resourceBase[struct{}])(nil)
	_ resource.ResourceWithValidateConfig = (*resourceBase[struct{}])(nil)
)

// importShape selects the ImportState behavior of a resource.
type importShape uint8

const (
	// importDisabled rejects imports with a diagnostic; used by resources
	// that implement no ImportState today.
	importDisabled importShape = iota
	// importNumeric parses a base-10 integer import ID into one attribute
	// (with an optional inclusive max range check) and sets id + attribute,
	// matching the numeric resources.
	importNumeric
	// importConstant requires the import ID to equal a fixed sentinel and
	// sets only id, matching the singleton resources.
	importConstant
)

// resourceImportSpec describes how a resource's ImportState behaves. The
// diagnostic texts are the per-resource texts ported verbatim.
type resourceImportSpec struct {
	shape importShape

	// importNumeric: attribute the import ID maps to, plus the minimum
	// value and the optional inclusive maximum (max == 0 means unbounded).
	attr           string
	min            int64
	max            int64
	invalidSummary string
	invalidDetail  string

	// importConstant: the expected sentinel ID and the verbatim summary;
	// detail is the printf template consumed with req.ID.
	constantID      string
	constantSummary string
	constantDetail  string
}

// numericImportSpec describes a numeric import ID: base-10 parse into the
// named attribute with an inclusive [min, max] range (max == 0: unbounded)
// and the verbatim invalid-ID diagnostic texts.
func numericImportSpec(attr string, min, max int64, invalidSummary, invalidDetail string) resourceImportSpec {
	return resourceImportSpec{shape: importNumeric, attr: attr, min: min, max: max, invalidSummary: invalidSummary, invalidDetail: invalidDetail}
}

// constantImportSpec describes a singleton import: the ID must equal the
// fixed sentinel; detail is the printf template consumed with req.ID.
func constantImportSpec(constantID, constantSummary, constantDetail string) resourceImportSpec {
	return resourceImportSpec{shape: importConstant, constantID: constantID, constantSummary: constantSummary, constantDetail: constantDetail}
}

// resourceSpec is the per-resource description consumed by resourceBase.
type resourceSpec[T any] struct {
	typeNameSuffix string
	schema         resourceschema.Schema

	// apply validates and writes the planned state to the switch; it must
	// return false with a diagnostic on any failure. prior is the update-time
	// state (zero on Create), enabling diff-aware applies (port settings'
	// nullable-arg diffing). The post-apply refresh is owned by resourceBase
	// (see refreshAfterApply), so hooks do not re-read the switch.
	apply func(ctx context.Context, cli client.Client, prior T, plan T, diags *diag.Diagnostics) bool

	// validate runs config-level validation when the framework calls
	// ValidateConfig. nil means the resource has none and the base's dispatch
	// is a no-op. Hooks are model-typed like the other hooks and must guard
	// null/unknown attributes themselves (config values can be null or
	// unknown during plan).
	validate func(ctx context.Context, config T, diags *diag.Diagnostics)

	// read refreshes one resource instance from the unified read seam. The
	// reader is the snapshot adapter on drift paths and the live client on
	// everything else, per ADR-0001 and spec.driftFromSnapshot. Errors are
	// accumulated into the diags pointer (apply/delete style); found=false
	// has two base-owned interpretations depending on the calling path: the
	// drift path removes the resource silently (RemoveResource), and the
	// apply-refresh path surfaces an error with the notFoundAfterApply
	// texts (or a generic fallback). Hooks stay silent in both.
	read func(ctx context.Context, reader state.Reader, current T, diags *diag.Diagnostics) (T, bool)

	// notFoundAfterApply supplies the diagnostic texts for the apply-refresh
	// path when a successful write is not visible on the switch afterward.
	// Keyed resources set it with their verbatim texts; singletons whose reads
	// always report found set none, and the base then emits a generic fallback.
	// The drift path's not-found stays a silent RemoveResource and never
	// consults this field.
	notFoundAfterApply func(plan T) (summary string, detail string)

	// delete removes switch state for the instance. nil means the resource
	// has no switch-side delete (today's seven empty bodies).
	delete func(ctx context.Context, cli client.Client, current T, diags *diag.Diagnostics)

	importSpec resourceImportSpec

	// driftFromSnapshot is the ADR-0001 policy switch: true serves drift
	// reads from the verified config-backup snapshot; false reads live
	// pages because the backup cannot represent the domain (LAG, storm
	// control).
	driftFromSnapshot bool

	// vlanLock shares the provider-wide VLAN mutation lock so concurrent
	// VLAN-table mutations never race on the switch's single shared table.
	vlanLock bool
}

type resourceBase[T any] struct {
	spec       resourceSpec[T]
	client     client.Client
	mutationMu *sync.Mutex
}

func (r *resourceBase[T]) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.spec.typeNameSuffix
}

func (r *resourceBase[T]) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = r.spec.schema
}

func (r *resourceBase[T]) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	providerData := configureProviderData(req, resp)
	if providerData == nil {
		return
	}

	r.client = providerData.Client()
	if r.spec.vlanLock {
		r.mutationMu = providerData.VLANMutationLock()
	}
}

func (r *resourceBase[T]) lockMutation() {
	if r.mutationMu != nil {
		r.mutationMu.Lock()
	}
}

func (r *resourceBase[T]) unlockMutation() {
	if r.mutationMu != nil {
		r.mutationMu.Unlock()
	}
}

// applyAndRefresh runs a write-only apply hook and then the ADR-0001
// refresh half: after a successful write the resource is re-read from the
// LIVE client (flash-commit timing means the config-backup snapshot may
// not yet reflect the write), which satisfies state.Reader via the
// embedded seam.
func (r *resourceBase[T]) applyAndRefresh(ctx context.Context, prior T, plan T, diags *diag.Diagnostics) (T, bool) {
	if !r.spec.apply(ctx, r.client, prior, plan, diags) {
		var zero T
		return zero, false
	}
	return r.refreshAfterApply(ctx, plan, diags)
}

// refreshAfterApply re-reads one instance from the live client after a
// write. found=false after a successful write is an error (the instance
// must exist on the switch we just wrote to): keyed resources emit their
// notFoundAfterApply texts; a nil closure (singletons) falls back to a
// generic diagnostic. Compare Read above: there found=false silently
// removes the resource from state — the two interpretations are the
// base's to own, not the read hook's.
func (r *resourceBase[T]) refreshAfterApply(ctx context.Context, plan T, diags *diag.Diagnostics) (T, bool) {
	refreshed, found := r.spec.read(ctx, r.client, plan, diags)
	if diags.HasError() {
		var zero T
		return zero, false
	}
	if !found {
		summary, detail := "Unable to refresh resource state", "The resource was not found after apply."
		if r.spec.notFoundAfterApply != nil {
			summary, detail = r.spec.notFoundAfterApply(plan)
		}
		diags.AddError(summary, detail)
		var zero T
		return zero, false
	}
	return refreshed, true
}

func (r *resourceBase[T]) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.lockMutation()
	defer r.unlockMutation()

	var plan T
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured resource client", "The provider client was not configured.")
		return
	}

	var prior T
	state, ok := r.applyAndRefresh(ctx, prior, plan, &resp.Diagnostics)
	if !ok {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *resourceBase[T]) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	r.lockMutation()
	defer r.unlockMutation()

	var current T
	resp.Diagnostics.Append(req.State.Get(ctx, &current)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured resource client", "The provider client was not configured.")
		return
	}

	// ADR-0001 source policy, expressed once: drift reads serve from the
	// verified config-backup snapshot (a write is not guaranteed visible in
	// the flash-backed backup immediately); domains the backup cannot
	// represent read the live pages through the client itself. Failures are
	// surfaced as diagnostics and never silently fall back.
	var reader state.Reader
	if r.spec.driftFromSnapshot {
		snapshot, err := r.client.Snapshot(ctx)
		if err != nil {
			resp.Diagnostics.AddError("Unable to read config backup", err.Error())
			return
		}
		reader = snapshot
	} else {
		reader = r.client
	}

	refreshed, found := r.spec.read(ctx, reader, current, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &refreshed)...)
}

func (r *resourceBase[T]) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.lockMutation()
	defer r.unlockMutation()

	var prior T
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)

	var plan T
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)

	if resp.Diagnostics.HasError() {
		return
	}

	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured resource client", "The provider client was not configured.")
		return
	}

	state, ok := r.applyAndRefresh(ctx, prior, plan, &resp.Diagnostics)
	if !ok {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *resourceBase[T]) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	r.lockMutation()
	defer r.unlockMutation()

	var current T
	resp.Diagnostics.Append(req.State.Get(ctx, &current)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured resource client", "The provider client was not configured.")
		return
	}

	if r.spec.delete == nil {
		return
	}

	r.spec.delete(ctx, r.client, current, &resp.Diagnostics)
}

func (r *resourceBase[T]) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	if r.spec.validate == nil {
		return
	}
	var config T
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.spec.validate(ctx, config, &resp.Diagnostics)
}

func (r *resourceBase[T]) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	switch r.spec.importSpec.shape {
	case importNumeric:
		value, ok := parseImportID(req.ID, r.spec.importSpec.attr, &resp.Diagnostics)
		if !ok {
			return
		}
		if value < r.spec.importSpec.min || (r.spec.importSpec.max > 0 && value > r.spec.importSpec.max) {
			resp.Diagnostics.AddAttributeError(
				path.Root(r.spec.importSpec.attr),
				r.spec.importSpec.invalidSummary,
				r.spec.importSpec.invalidDetail,
			)
			return
		}

		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(r.spec.importSpec.attr), value)...)

	case importConstant:
		if req.ID != r.spec.importSpec.constantID {
			resp.Diagnostics.AddAttributeError(
				path.Root("id"),
				r.spec.importSpec.constantSummary,
				fmt.Sprintf(r.spec.importSpec.constantDetail, req.ID),
			)
			return
		}

		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)

	default:
		resp.Diagnostics.AddError("Import is not supported", "This resource does not support import.")
	}
}
