// Package state defines the unified read seam introduced by ADR stage 1
// (see docs/adr/0001-drift-reads-from-config-backup.md): every read of
// switch state — drift reads from the verified config snapshot or live
// post-apply refreshes — speaks the same eleven model-typed Read methods of
// state.Reader, regardless of which source serves the bytes.
//
// Source policy recap (ADR-0001, not re-litigated here):
//   - Terraform Read() (drift) serves from the config-backup snapshot via
//     client.Client.Snapshot() → the BackupReader adapter.
//   - The post-apply refresh inside Create/Update reads the live .htm pages
//     (the client itself, whose Get* methods implement this interface).
//   - Failures surface as errors; callers must not silently fall back.
package state

import (
	"context"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
)

// Reader is the unified read seam: the eleven model-typed switch reads,
// shared by the live Web UI client and by snapshot readers over the
// orientation-config backup.
type Reader interface {
	GetSystemInfo(context.Context) (model.SystemInfo, error)
	GetPorts(context.Context) ([]model.Port, error)
	GetManagementIP(context.Context) (model.ManagementIP, error)
	GetVLANs(context.Context) (model.VLANTable, error)
	GetPVIDs(context.Context) ([]model.PortPVID, error)
	GetIGMPSnooping(context.Context) (model.IGMPSnooping, error)
	GetLAGs(context.Context) (model.LAGInfo, error)
	GetQoSMode(context.Context) (model.QoSMode, error)
	GetPortQoSPriorities(context.Context) ([]model.PortQoSPriority, error)
	GetPortBandwidthControls(context.Context) ([]model.PortBandwidthControl, error)
	GetPortStormControls(context.Context) ([]model.PortStormControl, error)
}
