package parser

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/normalize"
)

// Binary layout constants for the TL-SG108PE config backup (config_back.cgi).
// Offsets are empirical findings from research/config-backup-format.md,
// section "Empirical structure of the 2258-byte .cfg".
const (
	// cfgMinLen is the minimum length we will attempt to parse: it must cover
	// the header, port arrays, PVID table and the first VLAN slots. Shorter
	// inputs are rejected outright; parseVLANTable additionally bounds-checks
	// each slot individually.
	cfgMinLen = 0x410

	// cfgMagicLen is the length of the section magic prefix.
	cfgMagicLen = 4

	// cfgMagic is the section magic prefix at offset 0 (repeats at 0x2e).
	cfgMagic = "\x23\x89\x23\x89"

	// portStateOffset is the sal_port state array: 8 bytes, byte k =
	// enabled flag of UI port k+1 (nonzero = enabled). Verified by a live
	// diff: disabling port 3 changed exactly 0x0e7.
	portStateOffset = 0x0e5

	// flowControlOffset is the fc_cfg array: 8 bytes, byte k = flow control
	// enabled of UI port k+1. Verified by fingerprint: FC only on port 2,
	// byte 0x125 = 01.
	flowControlOffset = 0x124

	// rateTableOffset is the sal_rate bandwidth rate table: 17 records of
	// 4 bytes at 0x137 + 4×k, each [BE24 rate Kbps][pad 00]. Records 0-7
	// are the ingress rates of UI ports 1-8, record 8 is a non-port spare
	// slot (value 0 in all captures; skipped), and records 9-16 are the
	// egress rates of UI ports 1-8. Record 16 @0x177 ends the section at
	// 0x17a; record 17+ is zeros. RESOLVED in round 4 (diff + structure +
	// UI bcInfo): port 3 ingress 1024 → record 2 @0x13f = 0x000400; port 3
	// egress 1984 → record 11 @0x163 = 0x0007C0.
	rateTableOffset = 0x137

	// rateRecordStride is the byte size of one sal_rate record.
	rateRecordStride = 4

	// rateIngressBase is the record index of port 1's ingress rate.
	rateIngressBase = 0

	// rateEgressBase is the record index of port 1's egress rate; the spare
	// record 8 shifts the egress block one slot past the ingress block.
	rateEgressBase = 9

	// rateUnlimited is the BE24 default sentinel the UI renders as
	// "Unlimited" (bcInfo value 0); it decodes to 0 Kbps = no limit.
	rateUnlimited = 0x0FFFF8

	// stormRateTableOffset is the MULTICAST storm-rate table: 8
	// big-endian uint16 values in Kbps, one per UI port in port order
	// (port k+1 at 0x98 + 2×k). 0 = disabled/unlimited. Live-poke-proven
	// MULTICAST-ONLY: port 5 multicast rate 3008 → bytes 0xa0-0xa1 =
	// 0x0BC0; an enabled UL storm did NOT touch this array, so UL and
	// Broadcast storm rates are NOT in the plaintext cfg at all. The
	// bytes at 0xa8-0xa9 are a multicast companion slot that mirrors the
	// configured rate (exact semantics unknown) and are deliberately NOT
	// parsed.
	stormRateTableOffset = 0x98

	// stormRateStride is the byte size of one storm-rate table entry.
	stormRateStride = 2

	// descriptionOffset is the system description (sysName): a 32-byte
	// NUL-terminated ASCII plaintext slot at 0x17-0x36, live-poke-proven
	// (a description rewrite changed exactly this slot). Only bytes up to
	// the first NUL are decoded.
	descriptionOffset = 0x17

	// descriptionSlotLen is the byte size of the sysName slot (0x17-0x36);
	// the description is never read past 0x37.
	descriptionSlotLen = 32

	// Speed-capability arrays (sal_port): six 8-byte per-port arrays whose
	// bases are the spdCap* constants below; port k+1's byte sits at base+k
	// (the arrays are spaced at stride 9 with a 00 gap byte after each).
	// All six bytes are 01 when a port is on Auto; forcing a speed keeps
	// only the matching capability byte = 01. Identities pinned by four
	// forced-speed diffs (round 6): 10MH, 10MF, 100MH, 100MF; 1000MF marks
	// both 1000-capability arrays. The spdCap1000Aux twin is plausibly an
	// auto-neg flag, but behaviorally the pair decodes as 1000MF.
	spdCap1000Offset = 0xee

	// spdCap10MHOffset is the 10M half-duplex capability array.
	spdCap10MHOffset = 0xf7

	// spdCap10MFOffset is the 10M full-duplex capability array.
	spdCap10MFOffset = 0x100

	// spdCap100MHOffset is the 100M half-duplex capability array.
	spdCap100MHOffset = 0x109

	// spdCap100MFOffset is the 100M full-duplex capability array.
	spdCap100MFOffset = 0x112

	// spdCap1000AuxOffset is the second 1000M capability array, twin of
	// spdCap1000Offset (see the speed-capability note above). It is also
	// the highest of the six array bases.
	spdCap1000AuxOffset = 0x11b

	// pvidOffset is the PVID table: 8 big-endian uint16 values, one per port
	// in port order. CONFIRMED by round-3 diff: changing port 5's PVID 1→10
	// changed exactly byte 0x409, the low byte of the port-5 BE16 entry at
	// 0x408 (see research/config-backup-format.md, round-3 status).
	pvidOffset = 0x400

	// qosPortPriOffset is the sal_qos per-port section: 8 records of 7 bytes,
	// record k (0-based) = UI port k+1, at 0x7e4 + 7×k. Each record is
	// [pri][00][04][01][02][04][08]; only the leading pri byte varies. The
	// records span 0x7e4-0x81b, followed by 2 padding bytes (0x81c-0x81d).
	//
	// Phase note: round 1 of research/config-backup-format.md eyeballed the
	// repeating bytes as [04][01][02][04][08][pri][00] from 0x7e6, but the
	// round-3 diff pins the phase: port 4 priority 3→2 changed byte 0x7f9
	// = 0x7e4 + 7×3 (this framing). The 0x7e6/+5 framing would place port
	// 4's pri byte at 0x800 — a byte no diff ever touched — and its baseline
	// pri bytes decode to [1,1,3,1,...] instead of the captured UI
	// pPri=[1,1,1,3,1,1,1,1].
	qosPortPriOffset = 0x7e4

	// qosPortPriStride is the byte size of one sal_qos per-port record.
	qosPortPriStride = 7

	// qosPortPriValueOff is the pri byte's offset within a record.
	qosPortPriValueOff = 0

	// qosPortPriCount is the number of per-port records (one per port).
	qosPortPriCount = 8

	// vlanTableOffset is the sal_vlan 802.1Q table: 32 slots, 26 bytes each.
	vlanTableOffset = 0x4a3

	// vlanSlotCount is maxVids, the number of VLAN table slots.
	vlanSlotCount = 32

	// vlanSlotStride is the byte size of one VLAN table slot:
	// [marker:1][id:BE16][name:18][memberMask:1][pad:3][tagMask:1].
	vlanSlotStride = 26

	// vlanNameLen is the NUL-padded ASCII name length inside a slot.
	vlanNameLen = 18

	// vlanMemberMaskOff is the slot offset of the member mask.
	vlanMemberMaskOff = 21

	// vlanTagMaskOff is the slot offset of the tag mask.
	vlanTagMaskOff = 25

	// qosModeOffset is the QoS mode byte @0x847 within the 32-bit BE slots
	// at 0x844: qosMode = 6 − byte@0x847. Live-poke-proven for all three UI
	// modes, round-trip byte-clean: byte 06 = Port Based (mode 0), 05 =
	// 802.1P (mode 1), 04 = DSCP/802.1P (mode 2). Companion bytes in the
	// same slots corroborate the mode byte: [0x84b] = 00/06/05, [0x853] =
	// 06 iff mode 2, [0x84f] = 07 mode-invariant; only 0x847 is decoded.
	qosModeOffset = 0x847

	// igmpStateOffset is the IGMP Snooping state byte (1 = enabled),
	// live-poke toggle-verified in both directions. Block 0x83c-0x83f is
	// `00 01 <state> <suppression>`; the BE16s at 0x830-0x83b are unrelated
	// untouched constants.
	igmpStateOffset = 0x83e

	// igmpSuppressionOffset is the Report Message Suppression byte
	// (1 = enabled), live-poke toggle-verified in both directions.
	igmpSuppressionOffset = 0x83f
)

// Config is the decoded state from a TL-SG108PE config backup (config_back.cgi).
type Config struct {
	// Description is the system description (sysName) from the NUL-terminated
	// ASCII slot at 0x17. Only bytes up to the first NUL are decoded; the
	// remainder of the slot is uninitialized memory, not structure.
	Description string
	Ports       [8]PortConfig
	VLANs       []VLANEntry
	// PVIDs holds the PVID of UI port k+1 at index k, from the diff-confirmed
	// table at offset 0x400.
	PVIDs [8]int
	// PortPriorities holds the sal_qos port-based priority of UI port k+1 at
	// index k. A value of 0 means unknown/undecodable, not a real priority.
	PortPriorities [8]int
	// BandwidthRates holds the sal_rate bandwidth limits of UI port k+1 at
	// index k. A rate of 0 means unlimited/no limit.
	BandwidthRates [8]BandwidthRate
	// MulticastStormRates holds the MULTICAST storm-control rate of UI port
	// k+1 at index k, in Kbps. The array at 0x98 is live-poke-proven
	// multicast-only; UL/Broadcast storm rates are NOT in the cfg. A rate of
	// 0 means disabled/unlimited.
	MulticastStormRates [8]int
	// SpdCfg holds the sal_port speed configuration of UI port k+1 at
	// index k, using the UI enum: 0=Link Down, 1=Auto, 2=10MH, 3=10MF,
	// 4=100MH, 5=100MF, 6=1000MF.
	SpdCfg [8]int
	// QosMode is the switch-wide QoS mode using the UI enum: 0=Port Based,
	// 1=802.1P, 2=DSCP/802.1P. Live-poke-proven for all three modes.
	QosMode int
	// IGMPEnabled reports whether IGMP Snooping is enabled.
	IGMPEnabled bool
	// IGMPSuppression reports whether Report Message Suppression is enabled.
	IGMPSuppression bool
}

// PortConfig is the per-port state decoded from the sal_port section.
type PortConfig struct {
	Enabled     bool
	FlowControl bool
}

// BandwidthRate is a port's sal_rate bandwidth limit pair in Kbps.
// A rate of 0 means unlimited/no limit.
type BandwidthRate struct {
	IngressKbps int
	EgressKbps  int
}

// VLANEntry is one 802.1Q VLAN entry. Port masks are bitmaps, bit k (0-based) = UI port k+1.
type VLANEntry struct {
	ID         int
	Name       string
	MemberMask uint8
	TagMask    uint8
}

// Tagged returns the 1-based ports with a bit set in TagMask, decoded by the
// normalize package's canonical port-bitmask codec (bit k = port k+1).
func (v VLANEntry) Tagged() []int {
	return normalize.DecodePortBitmask(int(v.TagMask), 8)
}

// Untagged returns the 1-based ports in MemberMask & ^TagMask, decoded by the
// normalize codec. The AND-NOT happens on the byte values before delegation.
func (v VLANEntry) Untagged() []int {
	return normalize.DecodePortBitmask(int(v.MemberMask & ^v.TagMask), 8)
}

// ParseConfigBackup decodes a binary config backup downloaded from
// /config_back.cgi. See research/config-backup-format.md for the layout.
func ParseConfigBackup(data []byte) (Config, error) {
	if len(data) < cfgMinLen {
		return Config{}, fmt.Errorf("config backup too short: %d bytes, want at least %d", len(data), cfgMinLen)
	}

	if !bytes.HasPrefix(data, []byte(cfgMagic)) {
		return Config{}, fmt.Errorf("config backup has invalid magic: got % x, want 23 89 23 89", data[:cfgMagicLen])
	}

	var cfg Config

	cfg.Description = parseDescription(data)

	for idx := range cfg.Ports {
		cfg.Ports[idx] = PortConfig{
			Enabled:     data[portStateOffset+idx] != 0,
			FlowControl: data[flowControlOffset+idx] != 0,
		}
	}

	for idx := range cfg.PVIDs {
		cfg.PVIDs[idx] = int(binary.BigEndian.Uint16(data[pvidOffset+2*idx:]))
	}

	cfg.PortPriorities = parsePortPriorities(data)

	cfg.BandwidthRates = parseBandwidthRates(data)

	cfg.MulticastStormRates = parseMulticastStormRates(data)

	cfg.SpdCfg = parseSpdCfg(data)

	cfg.VLANs = parseVLANTable(data)

	if qosModeOffset < len(data) {
		cfg.QosMode = 6 - int(data[qosModeOffset])
	}

	if igmpStateOffset < len(data) {
		cfg.IGMPEnabled = data[igmpStateOffset] != 0
	}

	if igmpSuppressionOffset < len(data) {
		cfg.IGMPSuppression = data[igmpSuppressionOffset] != 0
	}

	return cfg, nil
}

// parseDescription decodes the NUL-terminated ASCII sysName from the 32-byte
// slot at 0x17, reading up to the first NUL and never past the slot end
// (0x37). The bytes after the NUL are uninitialized memory — rodata residue
// or stack garbage — and are deliberately not parsed.
func parseDescription(data []byte) string {
	limit := descriptionOffset + descriptionSlotLen
	if limit > len(data) {
		limit = len(data)
	}

	end := descriptionOffset
	for end < limit && data[end] != 0 {
		end++
	}

	return string(data[descriptionOffset:end])
}

// parseSpdCfg decodes the six per-port speed-capability arrays into the UI
// speed enum. Ports whose arrays lie past the end of the data are left at 0
// (Link Down class), mirroring parseBandwidthRates.
func parseSpdCfg(data []byte) [8]int {
	var speeds [8]int

	for idx := range speeds {
		// spdCap1000AuxOffset is the highest array base, so this bounds
		// check covers all six reads below.
		if spdCap1000AuxOffset+idx+1 > len(data) {
			break
		}
		speeds[idx] = decodeSpdCfg([6]byte{
			data[spdCap1000Offset+idx],
			data[spdCap10MHOffset+idx],
			data[spdCap10MFOffset+idx],
			data[spdCap100MHOffset+idx],
			data[spdCap100MFOffset+idx],
			data[spdCap1000AuxOffset+idx],
		})
	}

	return speeds
}

// decodeSpdCfg maps a port's six speed-capability bytes (in array order
// 1000a, 10MH, 10MF, 100MH, 100MF, 1000b) to the UI speed enum:
// 0=Link Down, 1=Auto, 2=10MH, 3=10MF, 4=100MH, 5=100MF, 6=1000MF. Any
// byte pattern outside the observed encodings decodes to 0, the unobserved
// Link Down class.
func decodeSpdCfg(caps [6]byte) int {
	switch caps {
	case [6]byte{1, 1, 1, 1, 1, 1}:
		return 1 // Auto
	case [6]byte{0, 1, 0, 0, 0, 0}:
		return 2 // 10MH
	case [6]byte{0, 0, 1, 0, 0, 0}:
		return 3 // 10MF
	case [6]byte{0, 0, 0, 1, 0, 0}:
		return 4 // 100MH
	case [6]byte{0, 0, 0, 0, 1, 0}:
		return 5 // 100MF
	case [6]byte{1, 0, 0, 0, 0, 1}:
		return 6 // 1000MF
	default:
		return 0
	}
}

// parseMulticastStormRates decodes the multicast storm-control per-port rate
// table at 0x98. The array is MULTICAST-ONLY (live-poke-proven): UL and
// Broadcast storm rates are absent from the cfg entirely. Entries past the
// end of the data are left at 0 (disabled), mirroring parseBandwidthRates.
func parseMulticastStormRates(data []byte) [8]int {
	var rates [8]int

	for idx := range rates {
		base := stormRateTableOffset + idx*stormRateStride
		if base+stormRateStride > len(data) {
			break
		}
		rates[idx] = int(binary.BigEndian.Uint16(data[base:]))
	}

	return rates
}

// parseBandwidthRates decodes the sal_rate bandwidth rate table. The spare
// record 8 is skipped; records past the end of the data are left at 0
// (unlimited), mirroring parsePortPriorities.
func parseBandwidthRates(data []byte) [8]BandwidthRate {
	var rates [8]BandwidthRate

	for idx := range rates {
		ingress := rateTableOffset + (rateIngressBase+idx)*rateRecordStride
		egress := rateTableOffset + (rateEgressBase+idx)*rateRecordStride
		if ingress+rateRecordStride > len(data) || egress+rateRecordStride > len(data) {
			break
		}
		rates[idx] = BandwidthRate{
			IngressKbps: decodeRateKbps(data[ingress : ingress+3]),
			EgressKbps:  decodeRateKbps(data[egress : egress+3]),
		}
	}

	return rates
}

// decodeRateKbps decodes a 3-byte big-endian sal_rate record value in Kbps.
// The 0x0FFFF8 sentinel is the switch's default, rendered as "Unlimited" by
// the UI (bcInfo value 0), and decodes to 0 = no limit.
func decodeRateKbps(record []byte) int {
	value := int(record[0])<<16 | int(record[1])<<8 | int(record[2])
	if value == rateUnlimited {
		return 0
	}
	return value
}

// parsePortPriorities decodes the sal_qos per-port priority records. Records
// past the end of the data are left at 0 (unknown), mirroring parseVLANTable.
func parsePortPriorities(data []byte) [8]int {
	var priorities [8]int

	for idx := 0; idx < qosPortPriCount; idx++ {
		base := qosPortPriOffset + idx*qosPortPriStride
		if base+qosPortPriStride > len(data) {
			break
		}
		priorities[idx] = decodePortPriority(data[base+qosPortPriValueOff])
	}

	return priorities
}

// decodePortPriority maps a sal_qos pri byte to the UI port priority. The
// round-3 diff confirmed 1→0x00, 2→0x02, 3→0x04, i.e. byte = 2×(priority-1);
// 4→0x06 is provisional (a priority-4 diff is pending). Byte values outside
// this encoding are undecodable and yield 0, which means "unknown", not a
// real priority.
func decodePortPriority(priByte byte) int {
	if priByte <= 0x06 && priByte%2 == 0 {
		return int(priByte)/2 + 1
	}
	return 0
}

// parseVLANTable decodes the 802.1Q VLAN table slots. A slot is a VLAN entry
// only when its ID is nonzero; unused slots have id 0. The marker byte
// semantics are unknown (entry0 = 0x00, others = 0x01) and are not relied on.
func parseVLANTable(data []byte) []VLANEntry {
	vlans := make([]VLANEntry, 0, vlanSlotCount)

	for slot := 0; slot < vlanSlotCount; slot++ {
		base := vlanTableOffset + slot*vlanSlotStride
		if base+vlanSlotStride > len(data) {
			break
		}

		entry := VLANEntry{
			ID: int(binary.BigEndian.Uint16(data[base+1:])),
		}
		if entry.ID == 0 {
			continue
		}

		entry.Name = strings.TrimRight(string(data[base+3:base+3+vlanNameLen]), "\x00")
		entry.MemberMask = data[base+vlanMemberMaskOff]
		entry.TagMask = data[base+vlanTagMaskOff]

		vlans = append(vlans, entry)
	}

	return vlans
}
