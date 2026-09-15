package state

import (
	"context"
	"errors"
	"fmt"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/normalize"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/parser"
)

// ErrUnsupportedRead reports that the snapshot source cannot serve a read
// domain and only the live client can. Callers surface it as an error, they
// must not silently fall back to the other source (ADR-0001).
var ErrUnsupportedRead = errors.New("snapshot does not cover this read domain; use the live client")

// BackupReader is the snapshot half of the read seam: an ADR-0001 Read-path
// adapter that serves the model-typed reads from a decoded binary config
// backup. It covers the seven domains the backup empirically covers (VLANs,
// PVIDs, ports, IGMP toggles, QoS mode, port priorities, bandwidth rates)
// and returns ErrUnsupportedRead for LAGs, storm controls, system info, and
// the management IP, which the backup cannot represent.
//
// A non-nil live Reader enables the two per-field hybrid fallbacks documented
// in ADR-0001 (speed_config and port priority when the cfg decode yields 0,
// i.e. unobserved/undecodable rather than a real value); with a nil live
// Reader a needed fallback returns an ErrUnsupportedRead-wrapped error.
type BackupReader struct {
	backup parser.Config
	live   Reader
}

// Compile-time proof that the adapter is a Reader.
var _ Reader = (*BackupReader)(nil)

// NewBackupReader wraps a decoded config backup into a Reader. live may be
// nil when no live reader is available, in which case the two hybrid
// fallbacks cannot serve their fields.
func NewBackupReader(backup parser.Config, live Reader) Reader {
	return &BackupReader{backup: backup, live: live}
}

// GetVLANs maps the backup's 802.1Q table through VLANEntry.Tagged() and
// VLANEntry.Untagged() (bit k = port k+1), normalized. The VLANTable
// metadata fields (Enabled/PortNum/Count/MaxVLANs) exist only on the live
// page and are zero-filled here; consumers must not read them from a
// snapshot table.
func (r *BackupReader) GetVLANs(_ context.Context) (model.VLANTable, error) {
	vlans := make([]model.VLAN, 0, len(r.backup.VLANs))
	for _, entry := range r.backup.VLANs {
		vlans = append(vlans, model.VLAN{
			ID:            entry.ID,
			Name:          entry.Name,
			TaggedPorts:   normalize.NormalizePorts(entry.Tagged()),
			UntaggedPorts: normalize.NormalizePorts(entry.Untagged()),
		})
	}
	return model.VLANTable{VLANs: vlans}, nil
}

// GetPVIDs maps the diff-confirmed PVID table (index k = UI port k+1). This
// matches the live GetPVIDs shape, which also numbers ports 1-based.
func (r *BackupReader) GetPVIDs(_ context.Context) ([]model.PortPVID, error) {
	out := make([]model.PortPVID, 0, len(r.backup.PVIDs))
	for idx, pvid := range r.backup.PVIDs {
		out = append(out, model.PortPVID{
			PortID: idx + 1,
			PVID:   pvid,
		})
	}
	return out, nil
}

// GetPorts maps PARTIAL port values: the backup decodes the enabled state,
// the flow-control config flag (0/1), and the speed configuration enum, but
// has no actual speed/flow-control values and no trunk membership, so those
// model fields are zero-filled. SpeedConfig uses the per-field hybrid
// fallback for the undecodable decode value 0 (live SpeedConfig for that
// port) exactly like the migrated resource code did.
func (r *BackupReader) GetPorts(ctx context.Context) ([]model.Port, error) {
	liveSpeeds, err := r.liveSpeedConfigs(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]model.Port, 0, len(r.backup.Ports))
	for idx, port := range r.backup.Ports {
		speed := r.backup.SpdCfg[idx]
		if speed == 0 {
			speed = liveSpeeds[idx] // already fallback-error-checked above
		}

		flowControl := 0
		if port.FlowControl {
			flowControl = 1
		}

		out = append(out, model.Port{
			ID:                idx + 1,
			Enabled:           port.Enabled,
			SpeedConfig:       speed,
			FlowControlConfig: flowControl,
		})
	}
	return out, nil
}

// GetIGMPSnooping maps the live-poke-proven IGMP state/suppression bytes.
// The Groups payload is only on the live page and stays nil. ID matches the
// value the live GetIGMPSnooping produces so consumers see one shape.
func (r *BackupReader) GetIGMPSnooping(_ context.Context) (model.IGMPSnooping, error) {
	return model.IGMPSnooping{
		ID:                       "igmp_snooping",
		Enabled:                  r.backup.IGMPEnabled,
		ReportMessageSuppression: r.backup.IGMPSuppression,
	}, nil
}

// GetQoSMode maps the switch-wide QoS mode enum (0/1/2). ID matches the
// value the live GetQoSMode produces.
func (r *BackupReader) GetQoSMode(_ context.Context) (model.QoSMode, error) {
	return model.QoSMode{
		ID:   "qos",
		Mode: r.backup.QosMode,
	}, nil
}

// GetPortQoSPriorities maps the sal_qos pri table; the 0 value means
// unknown/undecodable and triggers the per-field hybrid fallback (live
// priority for that port). TrunkGroup exists only on the live page and is
// zero-filled.
func (r *BackupReader) GetPortQoSPriorities(ctx context.Context) ([]model.PortQoSPriority, error) {
	livePriorities, err := r.livePriorities(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]model.PortQoSPriority, 0, len(r.backup.PortPriorities))
	for idx, priority := range r.backup.PortPriorities {
		if priority == 0 {
			priority = livePriorities[idx] // fallback errors checked above
		}
		out = append(out, model.PortQoSPriority{
			PortID:   idx + 1,
			Priority: priority,
		})
	}
	return out, nil
}

// GetPortBandwidthControls maps the sal_rate ingress/egress tables (0 =
// unlimited). TrunkGroup exists only on the live page and is zero-filled.
func (r *BackupReader) GetPortBandwidthControls(_ context.Context) ([]model.PortBandwidthControl, error) {
	out := make([]model.PortBandwidthControl, 0, len(r.backup.BandwidthRates))
	for idx, rate := range r.backup.BandwidthRates {
		out = append(out, model.PortBandwidthControl{
			PortID:          idx + 1,
			IngressRateKbps: rate.IngressKbps,
			EgressRateKbps:  rate.EgressKbps,
		})
	}
	return out, nil
}

// GetSystemInfo is not in the binary backup at all.
func (r *BackupReader) GetSystemInfo(_ context.Context) (model.SystemInfo, error) {
	return model.SystemInfo{}, ErrUnsupportedRead
}

// GetManagementIP is not in the binary backup at all.
func (r *BackupReader) GetManagementIP(_ context.Context) (model.ManagementIP, error) {
	return model.ManagementIP{}, ErrUnsupportedRead
}

// GetLAGs is fully live per ADR-0001: no LAG data exists in the backup.
func (r *BackupReader) GetLAGs(_ context.Context) (model.LAGInfo, error) {
	return model.LAGInfo{}, ErrUnsupportedRead
}

// GetPortStormControls is fully live per ADR-0001: the cfg storm-rate array
// is multicast-only; UL/Broadcast rates and storm-type bits are absent.
func (r *BackupReader) GetPortStormControls(_ context.Context) ([]model.PortStormControl, error) {
	return nil, ErrUnsupportedRead
}

// liveSpeedConfigs resolves the speed fallback for all ports in one live
// pass. The trigger is table-wide: if ANY port's cfg decode is 0, the whole
// page table is fetched once, because the table-scoped state.Reader
// interface cannot know which port the caller wants. Ports with a nonzero
// decode never consult the live values; a live-fetch error fails the whole
// read.
func (r *BackupReader) liveSpeedConfigs(ctx context.Context) ([8]int, error) {
	var speeds [8]int

	needsFallback := false
	for _, speed := range r.backup.SpdCfg {
		if speed == 0 {
			needsFallback = true
			break
		}
	}
	if !needsFallback {
		return speeds, nil
	}

	if r.live == nil {
		return speeds, fmt.Errorf("snapshot speed 0 needs the live fallback: %w", ErrUnsupportedRead)
	}

	ports, err := r.live.GetPorts(ctx)
	if err != nil {
		return [8]int{}, fmt.Errorf("reading ports for speed fallback: %w", err)
	}
	for _, port := range ports {
		if port.ID >= 1 && port.ID <= len(speeds) {
			speeds[port.ID-1] = port.SpeedConfig
		}
	}
	return speeds, nil
}

// livePriorities resolves the priority fallback for all ports in one live
// pass. The trigger is table-wide: if ANY port's cfg decode is 0, the whole
// page table is fetched once, because the table-scoped state.Reader
// interface cannot know which port the caller wants. Ports with a nonzero
// decode never consult the live values; a live-fetch error fails the whole
// read.
func (r *BackupReader) livePriorities(ctx context.Context) ([8]int, error) {
	var priorities [8]int

	needsFallback := false
	for _, priority := range r.backup.PortPriorities {
		if priority == 0 {
			needsFallback = true
			break
		}
	}
	if !needsFallback {
		return priorities, nil
	}

	if r.live == nil {
		return priorities, fmt.Errorf("snapshot priority 0 needs the live fallback: %w", ErrUnsupportedRead)
	}

	entries, err := r.live.GetPortQoSPriorities(ctx)
	if err != nil {
		return [8]int{}, fmt.Errorf("reading port QoS priorities for priority fallback: %w", err)
	}
	for _, entry := range entries {
		if entry.PortID >= 1 && entry.PortID <= len(priorities) {
			priorities[entry.PortID-1] = entry.Priority
		}
	}
	return priorities, nil
}
