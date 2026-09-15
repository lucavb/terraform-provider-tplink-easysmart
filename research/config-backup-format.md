# TL-SG108PE V2 config backup (.cfg) format — RE findings

Status: reverse-engineered from firmware `TL-SG108PEv2.0_en_1.0.0_[20211021-rel.56865]_up.bin`
(Realtek RTL8370MB, 8051/Keil C51, banking) using Ghidra 12.1.3 + raw analysis.
Ghidra project: `tplink-ghidra` (fw_main.bin, fw_httpd_bank.bin, fw_httpd_code.bin).

## What the backup endpoint is

`GET /config_back.cgi?btnBackup=Backup+Config` (cookie session auth) streams the switch's
SalFlsh config area verbatim — 2258 bytes on this device. No encryption, no compression,
no checksum wrapper found. (The DES-ECB key `478DA50BF9E3D2CF` + zlib claims found online
apply to TP-Link *routers*, not this switch. The TEA/RC4 + `Ei2HNryt...` key is the *legacy
UDP 29808/29809 utility* protocol — that key is embedded verbatim in this firmware at file
0xff012, but it is not used by the HTTP backup.)

## Firmware memory map (validated)

- File[0x00:0x14] = image header: `50 45` "PE" magic, version `10 81`, BE length `00 10 f3 40`.
- Common code = file[0x14:0x8014] at CODE 0x0000-0x7FFF (vectors at 0x0000: reset LJMP 0x31e3,
  timer0 0x32a8, ext_int1 0x367c; switch-chip init writes via MDIO-ish helper 0x372a page 0x1a).
- Banked code = 48KB segments from file 0x1b000, stride 0xC000: [32KB code][16KB rodata].
  httpd/sal-config bank = file[0x4b000:0x54000] (contains /config_back.cgi dispatch + handlers).
  IGMP restore lives in bank at file[0x1b000:0x23000].
- XDATA 0x2000-0x3FFF = switch ASIC register window (page 0x1a register writes seen at boot;
  per-port flags at 0x2E55, port state at 0x2CA4-0x2D60 etc.).
- XDATA 0x8000+ = rodata window: the 16KB pool file[0x3f000:0x43000] maps at XDATA 0x8000-0xBFFF
  (verified: "/config_back.cgi" file 0x3f700 = XDATA 0x8700, referenced by six `MOV DPTR,#0x8700`
  in the dispatcher at file 0x4E158).

## HTTP route string table (file 0x3f700-0x3fa4e = XDATA 0x8700-0x8a4e)

/config_back.cgi, /help/ConfigBackupHelpRpm.htm, /help/ConfigRestoreHelpRpm.htm,
/SystemRebootRpm.htm, /SystemResetRpm.htm, /fwupgradephase0.htm, /VlanMtuRpm.htm,
/mtuVlanSet.cgi, /help/VlanMTUHelpRpm.htm, /VlanPortBasicRpm.htm, /pvlanSet.cgi,
/help/VlanPortBasedHelpRpm.htm, /pvlan.js, /Vlan8021QRpm.htm, /qvlanSet.cgi,
/help/Vlan8021QHelpRpm.htm, /qvlan.js, /Vlan8021QPvidRpm.htm, /vlanPvidSet.cgi,
/help/Vlan8021QPVIDHelpRpm.htm, /QosBasicRpm.htm, /QosBasicRpm.js, /help/QosBasicHelpRpm.htm,
/QosBandWidthControlRpm.htm, /QosBandWidthControlRpm.js, /help/QosBandWidthControlHelpRpm.htm,
/QosStormControlRpm.htm, /QosStormControlRpm.js, /help/QosStormControlHelpRpm.htm,
/SavingConfigRpm.htm, /conf_restore.cgi, /fupgrade0.cgi, /reboot.cgi, /reset.cgi,
/savingconfig.cgi, /logon.cgi, /qos_mode_set.cgi, /qos_port_priority_set.cgi,
/qos_bandwidth_set.cgi, /qos_storm_set.cgi, ... ("Success" @ file 0x3fa4e)

The /config_back.cgi dispatcher (file 0x4E158, in bank image at offset 0x3158):
URL match vs 0x8700 → permission checks (error codes {0,1} {0,4} {0,7} {0,0x15} {0,0x1C})
→ handler chain: 0x4add (request-state parse), 0x4d77 (backup work), callback slot written
to XDATA 0x8725 via call-through helper 0x289d (also the boot-time entry thunk: reset handler
writes XDATA[0x2c]=0 then LJMP 0x289d).

## Config area module inventory (restore call order)

From assert strings at file 0x41748-0x41843 (XDATA 0xA748-0xA843 under 16KB pool mapping):
SalFlshInit, SalFlshCopyFlshToCache, then:

sal_green_restore, sal_sys_config_restore, sal_mirror_config_restore,
sal_qos_config_restore, sal_vlan_config_restore, sal_trunk_config_restore,
sal_rate_config_restore, sal_port_config_restore, sal_l2_config_restore,
sal_loop_config_restore, sal_eee_restore, sal_igmp_restore

Plus nearby: base64 alphabet (file 0x41896) — likely password obfuscation inside cfg;
"Error in setting pvid: %lx", "unknown mode!", "Set vlan tag mode fail", "Default".

This is the section inventory of the .cfg, in restore order.

## Empirical structure of the 2258-byte .cfg (round-1 decode, 2026-09-12)

Header:
- 0x00: `23 89 23 89` section magic
- 0x04-0x16: fields `00 0a 00 02 01 ff ff 00 00 0a 00 00 01 00 00 00 00 00 00`
  (meaning unknown; proven stable across a description rewrite)
- 0x17-0x36: **SYSTEM DESCRIPTION — 32-byte slot, NUL-terminated ASCII, PLAINTEXT,
  toggle-verified** (live poke: "TL-SG108PE" → "POKETEST1" rewrote exactly this slot;
  sysName UI field, max 32 chars, posts to system_name_set.cgi). The bytes after the
  NUL are UNINITIALIZED memory: in the flash-seeded baseline they were rodata template
  residue ("ret =%lu\n\0\0" + `23 89 23 89` + "0123" — the earlier "magic repeats at
  0x2e" and rodata-copy readings were of this GARBAGE, not structure); after a
  description write they re-roll to deterministic stack garbage (identical across both
  poke writes: `76 1f 35 e3 67 39 c6 dd cc 6c 7b 95 ad 04 12 c8 fa`).
  Parser must read only up to the first NUL.
- 0x37: 00.
- 0x38-0x59: 22 bytes obfuscated (`00 3d 10 07 6d 13 be b0 b2 fb 6b 06 c3 14 95 7e 95 00 65 4c 0b 73`) —
  suspected sal_sys credentials/IP section (base64 alphabet at fw 0x41896). IP address NOT in plaintext.
- 0x60-0x83: zeros.
- 0x84: **UL-STORM state byte** (live poke: 02 while UL storm enabled on p3, back to
  00 on disable; MULTICAST storm does NOT set it; semantics coarse — port index /
  bitmap / limiter-mode unknown; Broadcast untested). NOTE: unrelated to 0x84f (qosMode region).
- 0x98-0xa7: **MULTICAST storm-rate array (MULTICAST-ONLY — live-poke-proven)**: 8×BE16,
  port N = 0x98+2(N-1), value 0 = disabled. VERIFIED: p5 multicast rate 3008 → 0xa0 =
  0x0BC0 ✓. The UL experiment (p3, UL-Frame, rate 500) did NOT touch this array —
  UL storm rates are NOT in the plaintext cfg at all (the applied rate 512 appears
  nowhere; only 0x84 and the ingress clobber moved). Broadcast untested, but the
  provider must not depend on it.
- 0xa8-0xa9: multicast companion slot — mirrors the multicast rate (3008 with only p5
  set); the UL experiment did not touch it. Semantics unknown; not needed for provider reads.
- Storm TYPE: NOT in the plaintext cfg (proven twice: p5 multicast type 0→2, p3 UL
  type 1 — no type bits anywhere). UL/Broadcast storm RATE also NOT in plaintext →
  the provider storm Read must be FULLY .htm-based (scInfo rate+enabled+types);
  the cfg array is multicast-rate knowledge only. (scInfo triplet format:
  [rate, type-bitmask 1=UL-Frame/2=Multicast/4=Broadcast, trunk].)
- FIRMWARE QUIRK (live-poke-proven): enabling UL storm control on a port CLOBBERS that
  port's INGRESS bandwidth limit (p3: 1024 → 0x0FFFF8 Unlimited; bcInfo confirmed 0).
  Disabling storm does NOT restore it (the shared hardware limiter was reprogrammed;
  must restore via QosBandWidthControlRpm). Storm-rate input quantizes UP to 64 Kbps
  multiples (submitted 500 → applied 512; 3008 = 47×64).

Port section (sal_port):
- 0xe0: header `00 03 01 00 00`
- Records of 9 bytes {8 per-port values (port N = index N-1) + trailing 00}:
  - 0xe5: **state (enabled) — VERIFIED by diff**: disabling port 3 changed exactly 0xe7 (01→00)
  - 0xee, 0xf7, 0x100, 0x109, 0x112, 0x11b: SIX all-ones arrays = per-port SPEED
    CAPABILITY bits — FULLY RESOLVED (config_5 10MH + config_3_10MF/100MH/1000MF
    diffs; each moved only the port-3 cap column): forcing a speed keeps ONLY the
    matching cap = 01, Auto advertises all caps (all six = 01). PINNED:
    @0xf7 = 10MH, @0x100 = 10MF, @0x109 = 100MH, @0x112 = 100MF; 1000MF sets BOTH
    @0xee AND @0x11b (one is the 1000MF cap, the other plausibly the auto-neg flag —
    1000BASE-T requires AN; behaviorally identical in all observed states).
    spd_cfg DECODE (port k+1, byte at each array base + k): all six 01 → 1 Auto;
    only @0xf7 → 2 10MH; only @0x100 → 3 10MF; only @0x109 → 4 100MH; only @0x112
    → 5 100MF; @0xee+@0x11b → 6 1000MF; all 00 → 0 (unobserved; Link Down class).
    Disabled ports keep their caps (round-1 diff touched only 0xe7); link state
    does NOT affect caps (unlinked forced port 3 kept @0x112=01 in v4).
   - 0x124: **fc_cfg — toggle-verified** [0,1,0,0,0,0,0,0] = flow control per port; poke
     diff: FC On on port 3 set 0x126 (0x124+2) 00→01, reverted byte-clean → parser reads 0x124 ✓
   - 0x12d: fc twin — lockstep mirror of 0x124 (poke: 0x12f moved with 0x126 in both
     directions; which copy is "primary" unknown, both always agree)
- 0x137-0x17a: sal_rate BANDWIDTH RATE TABLE — RESOLVED (round 4, bcInfo-verified):
  17 records × 4 bytes @ 0x137+4k, record = [BE24 rate Kbps][pad 00],
  default/unlimited = BE24 0x0FFFF8 (`0f ff f8 00`), which the UI renders as
  "Unlimited" (bcInfo value 0). Layout: recs 0-7 = INGRESS ports 1-8 (port N =
  rec N-1); rec 8 = non-port spare slot (value 0 in all captures — semantics unknown);
  recs 9-16 = EGRESS ports 1-8 (port N = rec N+8). Verified: port 3 ingress 1024 →
  rec 2 @0x13f = 0x000400 ✓; port 3 egress 1984 → rec 11 @0x163 = 0x0007C0 ✓
  (bcInfo p3 = [1024,1984,0]). rec 17+ = zeros. Note: rec 16 @0x177 extends 4 bytes
  past the round-1 eyeballed end 0x176 (xxd miscount); the earlier "plain 8+8 block"
  guess was also wrong — the spare rec 8 shifts the egress block by one.
  (Round-1 guess "per-VLAN mask slots" was wrong.)
- 0x19b-0x1be: `00 ff 00 00` × 8 (ff @ 0x19c+4k); 0x1bf-0x1de: `10 40 00 00` × 8 —
  per-port, unidentified (sal_rate-adjacent candidates; offsets corrected from round-1
  xxd misalignment)
- 0x1e0: another [0,1,0,0,0,0,0,0] array — NOT fc (did not react to the FC toggle); identity unknown
- 0x1f0-0x3f3: zeros

QoS area:
- 0x3f4: `01 02 00 01` — NOT the qosMode byte (mode lives @0x844 slots, decoded); identity unknown
- 0x400: PVID table — CONFIRMED by round-3 diff: port 5 PVID 1→10 changed exactly
  byte 0x409 (= 0x400 + 2×(port-1), 8 × BE16 in port order)
- 0x418: 8-bit [1×8] — NOT spd_cfg (unchanged by the round-4 speed forcing); identity unknown
- 0x420: BE16 [0,5,4,2,3,1] — unidentified
- 0x462: BE16 VLAN-ID list [1, 4094, 1000, 1001, 10, 5] (aux list; order differs from qvlan_ds)
- 0x7e4: sal_qos per-port section — CONFIRMED by round-3 diff: 8 records × 7 bytes,
  record k (port k+1) @ 0x7e4+7k = `[priByte][00][04][01][02][04][08]` (records span
  0x7e4-0x81b, then 2 pad bytes 0x81c-0x81d);
   priByte @ record+0 encodes port priority: 1→0x00, 2→0x02, 3→0x04, 4→0x06 —
   2×(pri-1) VERIFIED for the full UI range (round-3 diff: port 4 pri 3→2 changed
   0x7f9 = 0x7e4+7×3, 04→02; live poke: pri 4 → 0x7f9 06 ✓, reverted byte-clean;
   bitmap/0x08 theory dead). Encoding is qosMode-independent (mode-0 fetch identical).
  Phase correction (2026-09-12, vs earlier round-1 eyeball): the repeat was first read as
  `[04][01][02][04][08][pri][00]` @0x7e6 (pri @ record+5), but that framing puts port 4's
  pri byte at 0x800 (0x7e6+7×3+5) — a byte no diff ever touched. The 0x7e4 framing matches
  both the round-3 byte (0x7f9) and the captured UI pPri=[1,1,1,3,1,1,1,1]:
  baseline pri bytes @ 0x7e4+7k = 00 00 00 04 00 00 00 00 → priorities [1,1,1,3,1,1,1,1].
- 0x864: `01×12 03×12 05×12 07×12`; 0x8a4: 32-bit BE [0,0,1,1,2,2,3,3] — cos→queue maps
- qosMode: **POSITIVE — DECODED @ the 0x844 BE32 slots** (live poke 2026-09-12, all three
  modes toggle-verified, round trip byte-clean): byte @0x847 = 6 − qosMode;
  byte @0x84b = 00/06/05; byte @0x853 = 06 iff mode 2; byte @0x84f = 07 constant
  (identity unknown). Table: mode 0 (Port Based) = [06,00,·,00], mode 1 (802.1P) =
  [05,06,·,00], mode 2 (DSCP/802.1P) = [04,05,·,06]. The round-4 "negative" was a
  false result — the mode bytes DID change in the round-4 17-byte diff (0x847, 0x84b)
  but were misattributed to the storm/IGMP theories. Corroborated across every saved
  file: pre-flip downloads (config.cfg, *_disabled, *_pvid_qos) = [06,00]; post-flip
  (v4, v5, config_3_*, all poke files) = [05,06]. Provider CAN rebind qos_mode to
  cfg via qosMode = 6 − byte@0x847 (parser field pending — future fixer round).

VLAN table (sal_vlan) — VERIFIED against live qvlan_ds, all 6 entries exact:
- Base 0x4a3, stride 26 bytes, 32 slots (maxVids=32), region 0x4a3-0x7e5
- Entry: [marker:1][id:BE16][name:18 NUL-padded][memberMask:1][pad:00 00 00][tagMask:1]
- marker: entry0=0x00, others=0x01, unused slots id=0 (semantics unknown; parse on id!=0)
- untagged ports = memberMask & ^tagMask
- Fixture VLANs (anonymized lab names in testdata): (1,"Default",mbrs=FF,tag=00),
  (4094,"Core01",mbrs=D1,tag=D1), (1000,"Lab01",FF,FF), (1001,"Lab",FF,FF),
  (10,"Vlan0010",FF,FF), (5,"OldV05",FF,FF)
- Port bit k (0-based) = UI port k+1; 0xD1 = ports {1,5,7,8}

Other identified/unidentified:
- 0x7e4-0x81d: sal_qos per-port section (see QoS area above) — the earlier "sal_eee
  advertisement candidate @0x7e6" note was the wrong phase of these same bytes; corrected 2026-09-12
- 0x12d + 0x1e0: extra [0,1,0,0,0,0,0,0] arrays — fc-related twins, semantics unknown
- 0x19b: `ff 00 00 00` × 8; 0x1bb: `10 40 00 00` × 8 — per-port, unidentified
- IGMP — DECODED (live poke, toggle-verified in both directions, byte-clean revert):
  **0x83e = IGMP Snooping state (1=Enable), 0x83f = Report Message Suppression (1=Enable)**.
  Block 0x83c-0x83f = `00 01 <state> <suppression>` (0x83c=00, 0x83d=01 constants,
  identity unknown). The BE16s @0x830-0x83b (`00 01|00 01|00 00|00 3c|00 00|00 ff` =
  [1,1,0,60,0,255]) are NOT state/suppression — untouched constants, identity unknown.
  Matches live igmp_ds {state:1, suppressionState:0} at every probe. Provider can
  rebind igmp_snooping state+suppression to cfg.
- 0x844-0x853: 32-bit BE slots — **DECODED as the qosMode encoding** (see QoS area):
  [0x847]=6−mode, [0x84b]=00/06/05, [0x853]=06 iff mode 2, [0x84f]=07 mode-invariant.
  The round-4 IGMP-learned-list theory is FALSIFIED (priority revert left them moved,
  mode revert restored them exactly).
- 0x38-0x59: 22B obfuscated system/credentials; device MAC/IP are NOT in plaintext.
  Committed parser testdata zeroes this block. Live switch runs DHCP (ip_ds.state=0),
  mgmt VLAN 1
- Live firmware reports "1.0.1 Build 20191204 Rel.71847" (SystemInfoRpm) — differs from the
  analyzed .bin (1.0.0 20211021); cfg layout above is derived empirically from the live fw.

Ground truth captured:
- switching-capture-20260912-091203: all_info (state/spd/fc/trunk), igmp_ds
- qos-capture-20260912-091210: qosMode=0, pPri=[1,1,1,3,1,1,1,1], bcInfo/scInfo zero
- config-decode-capture-20260912-091801: info_ds, ip_ds, qvlan_ds, pvid_ds, mtu_ds (off),
  pvlan_ds (off), fresh cfg baseline
- config_v4.cfg (repo root, 09:27): user-confirmed post-change state — port 3 speed forced
  (100MF per 13:45 capture), qosMode → 802.1P, port 3 bandwidth ingress 1024 / egress 1984,
  storm control port 5 rate 3008 type multicast (port 5 PVID 10 carried over from round 3)
- config_5.cfg (repo root, ~15:30): port 3 speed forced 10MH, everything else = v4 state;
  v4→v5 diff = exactly 2 bytes (0xf9 00→01, 0x114 01→00) — adjudicates the speed arrays
- config_3_10MF.cfg / config_3_100MH.cfg / config_3_1000MF.cfg (repo root, ~15:45):
  port 3 forced 10MF / 100MH / 1000MF respectively (everything else = v4/v5 state);
  2/2/3-byte diffs vs config_5.cfg — pin the four remaining speed-cap arrays
- qos-capture-20260912-134005 (13:40, INCOMPLETE — collector died before QosStormControlRpm.htm):
  qosMode=1 (802.1P persisted), pPri=[1,1,1,2,1,1,1,1] ✓, bcInfo: p3=[1024,1984,0],
  all other ports [0,0,0]
- switching-capture-20260912-134532 (13:45): all_info: state=[1×8], trunk_info=[0×10],
  spd_cfg=[1,1,5,1,1,1,1,1,0,0], spd_act=[6,0,0,0,0,6,6,6,0,0] (links p1,6,7,8 @1000MF),
  fc_cfg=[0,1,0,0,0,0,0,0,0,0] ✓ parser-verified; igmp_ds: state=1, suppressionState=0,
  count=0, no groups
- qos-capture-20260912-150027 (15:00, COMPLETE — includes the storm page): scInfo =
  ONLY p5 [3008, 2, 0] (rate 3008 / type 2 = Multicast / trunk 0), all other ports
  [0,0,0] — adjudicates the storm layout (see storm section)

## Differential decode status

Round 1 DONE: port state VERIFIED @0xe5 (port 3 diff), fc_cfg VERIFIED @0x124.
Round 2 DONE: VLAN table VERIFIED (layout above), IGMP probable @0x830,
spd_cfg candidate @0x418, PVID probable @0x400.
Round 3 DONE (config_pvid_qos_changed.cfg, only 2 bytes differ vs baseline):
PVID table CONFIRMED @0x400; QoS port priority section FOUND @0x7e4
(7-byte records, pri byte at record+0, encoding 2×(pri-1), provisional top).
Round 4 PARTIAL (config_v4.cfg vs config_pvid_qos_changed.cfg; 17 bytes differ, python-verified
0-based): 0x0a0, 0x0a1, 0x0a8, 0x0a9 (storm rate 0b c0 ×2); 0x0f0, 0x0f9, 0x102, 0x10b, 0x11d
(port-3 flags 01→00); 0x13f-0x141 + 0x163-0x165 (rate records); 0x847 + 0x84b (0x844 region).
User-confirmed changes: port 3 speed forced, qosMode → 802.1P, port 3 bandwidth in 1024 /
eg 1984, storm port 5 rate 3008 type multicast.
- BANDWIDTH RATE TABLE RESOLVED @0x137 (bcInfo-verified, see sal_rate section): ingress
  p1-8 = recs 0-7, egress p1-8 = recs 9-16, rec 8 = spare; bcInfo (13:40) p3=[1024,1984,0] ✓✓.
- STORM RESOLVED (15:00 scInfo adjudicated): post-change scInfo = ONLY p5 enabled
  [3008, 2, 0]; p1 disabled → per-type-array theory dead. Per-port rate = BE16
  @0x98+2(N-1) (see storm section); 0xa8 = global/companion slot. Storm TYPE not in
  plaintext cfg → .htm read for type. 0x844 [6,0,7]→[5,6,7] = the qosMode flip itself
  (decoded by the live poke — the storm/IGMP attribution for these bytes was wrong).
- SPEED RESOLVED (config_5.cfg + config_3_10MF/100MH/1000MF.cfg): each forced-speed
  diff moved only the port-3 cap column — 10MF: 0xf9 01→00, 0x102 00→01; 100MH:
  0xf9 01→00, 0x10b 00→01; 1000MF: 0xf9 01→00, 0xf0 00→01, 0x11d 00→01 (TWO caps).
  Full decode table in the sal_port section. All other ports' columns = all-01 in
  every file (sanity-checked). spd_cfg decodable for the full UI enum 1-6 from cfg;
  0 (Link Down) unobserved — all-00 fallback.
- qosMode: CORRECTED by live poke — the round-4 "negative" was FALSE: the 17-byte diff
  above DID contain the mode bytes (0x847, 0x84b), misattributed to storm/IGMP.
  Mode decoded @0x844 slots: [0x847]=6−mode, three modes toggle-verified. Provider can
  rebind qos_mode once the parser exposes QosMode (future fixer round).
Parser status: BandwidthRates implemented + tested (fix-1 round 4, orchestrator-verified:
constants rateTableOffset=0x137, rateEgressBase=9, sentinel 0x0FFFF8→0; v4 fixture +
tests anchored on bcInfo values p3 in 1024 / eg 1984). StormRates implemented + tested
(fix-1 round 5, orchestrator-verified: stormRateTableOffset=0x98, stormRateStride=2;
v4 fixture p5=3008, others 0; companion slot 0xa8 deliberately not parsed; storm TYPE
stays on the .htm read). SpdCfg implemented + tested (fix-1 round 6, orchestrator-
verified: six spdCap* constants 0xee/0xf7/0x100/0x109/0x112/0x11b, parseSpdCfg/
decodeSpdCfg, fixtures config_10MH/10MF/100MH/1000MF.bin + table tests p3=2/3/4/6,
baseline all Auto). PROVIDER WIRING COMPLETE (fix-1 round 7, orchestrator-verified:
client.Client.GetConfigBackup interface + webui impl (fetch + parse; errors
propagate, no silent fallback), shared fetchConfigBackup helper in helpers.go;
Read() rebound for vlan_8021q, port_pvid + port_pvids datasource, port_setting
(speed decode-0 → per-field .htm fallback), port_qos_priority (same fallback),
port_bandwidth_control, port_storm_control (rate from cfg; enabled + types from
.htm); apply-refresh paths keep the .htm helpers (no flash-commit timing
assumption); kept on .htm: qos_mode, lag, igmp_snooping, system_info, ip_setting,
vlans + ports datasources (non-verified fields). 10 files +303/−16; build + tests
+ vet clean. Still open for later rounds: LAG (sal_trunk), 0x84f slot identity,
0x84 UL-byte semantics, Broadcast-storm cfg behavior (untested), 0x830-0x83b constants.

Round 5 DONE (live Playwright poke program on the lab switch, authorized on
link-down ports 2-5; every change reverted, final fetch byte-identical to baseline):
- Found the live switch stuck at port 3 = 1000MF (the user's UI revert to Auto had
  never taken; poke baseline = config_3_1000MF byte-identical). Live 1000MF→Auto
  = exactly {0xf9, 0x102, 0x10b, 0x114} 00→01 — REVERSE-direction validation of
  the speed capability decode ✓.
- FC twin RESOLVED: port 3 FC On = {0x126, 0x12f} 00→01 (0x124 + 0x12d move together,
  0x1e0 doesn't) → parser's 0x124 confirmed by toggle-diff.
- Priority-4 RESOLVED: 0x7f9 02→06 → 2×(pri-1) holds for the full range 1-4.
- qosMode DECODED @0x844 slots (see QoS area): three modes toggled, round trip clean.
- New ground truth (repo root): config_poke_baseline.cfg (stuck 1000MF),
  config_poke_auto.cfg (the clean anchor: port 3 Auto, everything else v4-state),
  config_poke_{fc_on,fc_revert,pri4,pri2_mode0,mode2,mode1_restore}.cfg.
- Storm UL experiment (p3 UL-Frame 500 → applied 512): cfg deltas = 0x84 (00→02) +
  ingress rate record 0x13f CLOBBERED to 0x0FFFF8 — UL rate NOT in cfg; 0x98 array
  multicast-only; restored ingress 1024 via QosBandWidthControlRpm; byte-clean revert.
- IGMP decoded: toggled state+suppression → 0x83e/0x83f pinned; byte-clean revert.
- System description decoded: plaintext sysName @0x17, 32-byte slot; the old "magic
  repeats at 0x2e"/rodata-template reading was of uninitialized tail garbage.
- UI mechanics learned: PortSetting needs a real CLICK on #portSel (do_check is a
  click handler); QosBasic/Storm/Bandwidth pages use checkboxes sel_N with do_check
  on click; left-menu category links TOGGLE their submenu (click again = collapse);
  selects use numeric string values; Apply = plain form submit → page reloads.
- Provider follow-ups (fixer round 8): parser QosMode/IGMPState/IGMPSuppression/
  Description fields + StormRates→MulticastStormRates rename; rebind qos_mode +
  igmp_snooping Reads to cfg; REVERT port_storm_control Read to fully .htm (cfg rate
  is multicast-only — the round-7 hybrid is wrong for UL/BC storms); system_info
  datasource description CAN rebind but stays .htm (single-field gain not worth the
  extra fetch per read).

Round 8 DONE (fixer round 8; session terminated pre-report, orchestrator verified the
work complete on disk): parser fields QosMode (= 6 − byte@0x847), IGMPEnabled (0x83e),
IGMPSuppression (0x83f), Description (NUL-terminated @0x17, 32-byte slot, garbage tail
not parsed), StormRates renamed MulticastStormRates (multicast-only documented);
qos_mode + igmp_snooping Reads rebound to cfg (apply-refresh paths keep the .htm
helpers readQoSMode/readIGMPSnooping); port_storm_control Read REVERTED to fully .htm
with the multicast-only rationale in a comment. New fixtures testdata/config_mode2.bin +
config_igmp_off.bin + tests TestParseConfigBackupMode2 / TestParseConfigBackupIGMPOff;
baseline + v4 tests extended with qos_mode/igmp/description assertions. Build + parser
tests (all pass) + vet clean.

## Provider integration plan (from repo explorer)

- `internal/client/webui/client.go`: add `FetchConfigBackup(ctx)` (GET /config_back.cgi, reuse cookie session).
- New `internal/client/parser/cfg.go`: binary decode into existing model structs.
- Rewire `Read()` of resources/datasources to source state from the cfg dump.
