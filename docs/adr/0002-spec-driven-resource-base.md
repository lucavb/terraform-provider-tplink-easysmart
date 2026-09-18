# ADR-0002: One spec-driven generic resource base over per-resource structs

Date: 2026-09-15
Status: Accepted

## Context

All nine resources carried the Terraform envelope copy-pasted per file —
Metadata, Configure, Create/Read/Update/Delete, ImportState, ID parse and
stringify, lock wiring. Measured after the read-seam migration: ~1,419 of
1,996 resource lines were envelope, ~577 were domain logic. Resource #11
would have meant rewriting the envelope from scratch, and the ADR-0001
drift-read policy was spelled out separately in every Read body.

terraform-plugin-framework convention is one concrete struct per resource,
which keeps each file self-contained and is what most providers do.

## Decision

- One generic envelope, `resourceBase[T]` in
  `internal/provider/resources/base.go`, implements the framework-facing
  methods exactly once. Each resource is described by a `resourceSpec[T]`
  value: type-name suffix, schema, apply/read/delete hooks, import shape,
  `driftFromSnapshot`, `vlanLock`.
- All nine resources ride the base. Every deviation is parameterized, not
  forked: the VLAN mutation lock (base Configure wires it from
  providerdata when `vlanLock` is set), `ValidateConfig` (defined on the
  vlan resource's own struct only, so the framework never calls validation
  for the other eight), live-vs-snapshot drift reads per ADR-0001
  (`driftFromSnapshot`), keyed-vs-singleton reads (singleton hooks always
  report found), real-vs-noop deletes (nil hook), and
  numeric-vs-constant-vs-disabled imports.
- Apply hooks take `(prior, plan)`; Create passes a zero-value prior so
  diff-aware applies (port settings' nullable-arg diffing) and plan-only
  applies share one Create/Update pair.
- Hook signatures share one style: diagnostics accumulate through the
  `diags` pointer, hooks return data plus found/ok. Not-found stays silent
  so the base's RemoveResource path emits nothing.
- The envelope passes the deletion test: removing the base would force the
  envelope back into nine copies.

## Consequences

- Resource files shrink to model + schema + spec + hooks (~130 lines on
  average); adding a resource stops at a spec plus domain logic.
- The deviation from framework convention is deliberate and accepted: the
  envelope is identical across resources, and one deep shared
  implementation beats nine shallow copies. Reviews should not flag the
  generic base as "non-idiomatic indirection" without weighing the
  duplication it removes (this ADR exists so that conversation is short).
- A base bug affects all nine resources at once, but the 38 pinned CRUD
  tests exercise the envelope from every resource, so such bugs surface
  anywhere rather than nowhere.
- The base is the provider layer's single expression point of the
  ADR-0001 read policy; changing that policy changes one branch, not nine
  Read bodies.

## Addendum — 2026-09-18: the base owns the apply-refresh; validation parameterized

The 2026-09-18 architecture review found the drift half of the ADR-0001 read
policy centralized in the base's `driftFromSnapshot` branch while the refresh
half was copy-pasted into all nine apply hooks (~11 lines each, comments
included), and the ValidateConfig deviation remained the one unparameterized
fork — a custom struct existing solely to carry it. Both are absorbed into
the envelope:

- Apply hooks are write-only: `apply func(ctx, cli, prior, plan, diags) bool`.
  After a successful write, `resourceBase` runs the apply-refresh itself: it
  calls the resource's `read` hook against the live client (which satisfies
  `state.Reader` via the embedded seam) and emits the not-found diagnostic on
  vanish. The base is therefore the single expression point of BOTH halves of
  the ADR-0001 read policy — the consequence bullet above promised that for
  the drift half only; it now holds for the refresh half too.
- `found=false` from a read hook has two base-owned interpretations: a silent
  `RemoveResource` on the drift path (unchanged), and an error on the
  apply-refresh path. Keyed resources supply their verbatim texts via the
  spec's `notFoundAfterApply(plan) (summary, detail)`; singletons (whose
  reads always report found) set none, and the base falls back to a generic
  diagnostic if that invariant is ever broken. Hooks stay silent on both
  paths.
- Validation is parameterized: `resourceSpec.validate` is a model-typed hook,
  and `resourceBase` implements `ResourceWithValidateConfig` for all nine
  resources. The decision bullet "the framework never calls validation for
  the other eight" is superseded: the framework now calls a no-op dispatch
  for the eight resources whose hook is nil. The VLAN resource's custom
  struct is deleted; all nine resources are bare `resourceBase[T]` values.
- Scope guard: hooks still own domain validation-before-write inside apply;
  the apply-refresh has no per-resource escape hatch — all nine refresh
  identically, so none is needed. Parameterize on the first real deviation,
  per this ADR's pattern.
