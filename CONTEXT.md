# CONTEXT.md — domain glossary

Terms the codebase, architecture reviews, and future ADRs should use consistently.
Sources: `research/config-backup-format.md`, `research/collect-switching-evidence.sh`, and the provider source itself.

## Switch domain

- **Easy Smart Web UI** — the embedded HTTP interface of TP-Link Easy Smart switches. The provider drives the switch exclusively through it: pages under `/…Rpm.htm`, form writes to `…Set.cgi` endpoints, login via POST `/logon.cgi`.
- **Session cookie** — cookie issued by `/logon.cgi`; every later request must carry it. A page that renders the login form mid-session means the session expired (`client.ErrPageReturnedLogin`).
- **Config backup** — binary flash dump from `/config_back.cgi` (2258 bytes on TL-SG108PE, magic prefix `0x23892389`), parsed by `internal/client/parser/cfg.go`. Read paths prefer it as an empirically verified state snapshot.
- **Snapshot reader** — the drift-read view over the config backup: a `state.Reader` (the eleven model-typed read methods forming the read half of the `client.Client` interface), produced by `client.Client.Snapshot(ctx)` from a freshly fetched backup, with live-page fallback for fields the backup cannot decode (speed, priority). One of two adapters behind the read seam — `webui.Client`'s page scrapes are the other — and `parser.Config` never crosses it. It encodes the source policy: Read paths serve drift from the snapshot; apply-refresh reads live pages (flash-commit timing).
- **802.1Q VLAN** — switch table of VID → tagged/untagged port memberships.
- **PVID** — Port VLAN ID: the VLAN assigned to untagged frames on a port (per-port attribute).
- **Port bitmask** — port-set encoding; bit k = port k+1 (1-based UI ports). Codec lives in `internal/client/normalize`.
- **LAG (Link Aggregation Group)** — port trunking: two or more physical ports bonded into one logical link.
- **IGMP snooping** — multicast listener management; forwards multicast only to ports with subscribers.
- **QoS mode** — switch-wide classification: 0 = Port Based, 1 = 802.1P, 2 = DSCP/802.1P.
- **Port QoS priority / bandwidth control / storm control** — per-port traffic class (1-4), ingress/egress rate limiting (Kbps), and flood-traffic rate limiting respectively.

## Test adapters

- **Fake client** — hand-written test adapter behind the `client.Client` seam (`internal/testutil/fakeclient`): reads return canned values (the snapshot serves the same canned model values), writes are recorded, errors injectable per method. Makes resource CRUD unit-testable without hardware. Production adapter: `webui.Client`. Two adapters behind one seam make the seam real.
- **Fake switch** — reserved milestone-B test adapter at the transport seam: a stateful `httptest.Server` speaking the Web UI protocol from the fixtures in `internal/testing/fixtures/`, so the acceptance suite runs in CI. Still gated on the binary: resource Read paths use the snapshot over the config backup, so a stateful fake must patch the 2258-byte binary after every write. The unified read seam does not lift that gate — the source policy keeps Read on the backup.
