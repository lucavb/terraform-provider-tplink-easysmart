# ADR-0001: Drift reads serve from the config backup; apply-refresh reads live pages

Date: 2026-09-15
Status: Accepted

## Context

The switch exposes two sources of state:

- Live Web UI pages (`/…Rpm.htm`), scraped by `parser/js.go` into page models. They
  see UI-level state only and break when page markup changes.
- The binary config backup (`GET /config_back.cgi`, 2258 bytes on TL-SG108PE), decoded
  by `parser/cfg.go`. Its layout is differential-decoded and live-poke-verified on a
  TL-SG108PE (fw 1.0.1, 20191204); see `research/config-backup-format.md`.

A write is not guaranteed to be visible in the flash-backed backup immediately
(flash-commit timing), so reading the backup right after a write can report stale
values.

## Decision

- `Read()` — Terraform's drift read at plan time — serves from the config backup,
  the empirically verified snapshot.
- The post-apply refresh inside Create/Update reads the live `.htm` pages, so
  nothing depends on flash-commit timing.
- Failures surface as diagnostics; callers must not silently fall back to the other
  source.
- Two domains are fully live because the backup cannot represent them: LAGs (no LAG
  data in the backup at all) and storm control (the cfg storm-rate array at 0x98 is
  multicast-only; UL/Broadcast rates and storm-type bits are absent — documented at
  `port_storm_control_resource.go:90-96`).
- Per-field hybrid fallback: `speed_config` and `priority` fall back to the live page
  when the cfg decode yields 0 (unobserved/undecodable, not a real value). The
  fallback lives inside the snapshot reader adapter, in one place.

## Consequences

- Read and refresh legitimately follow different paths. This split is policy, not
  duplication; architecture reviews should not propose collapsing it into a single
  source.
- A stateful fake switch (milestone B) must patch the 2258-byte binary after writes
  to serve resource read-back. Unifying the read seam (`state.Reader` +
  `client.Client.Snapshot`) does not change this — Read stays on the backup.
- Adding a switch domain requires deciding which source serves `Read()`. If the
  backup covers the domain, extend the snapshot reader's mapping rather than adding
  a per-resource `parser.Config` consumer.
- The policy was introduced in commit 30987be ("feat: read switch state from the
  binary config backup") and is documented per-resource in code comments; this ADR
  records it so it is not re-litigated.
