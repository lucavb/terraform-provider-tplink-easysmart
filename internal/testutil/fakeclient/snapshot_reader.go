package fakeclient

import (
	"context"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/state"
)

// cannedReader is the Reader returned by Client.Snapshot: it serves the
// fake's SAME canned model values so drift readers see one consistent fake
// world across both read paths. Reads taken through it are not separately
// recorded beyond the Snapshot entry call.
type cannedReader struct {
	client *Client
}

// Compile-time proof that the snapshot view of the fake is a Reader.
var _ state.Reader = (*cannedReader)(nil)

func (r *cannedReader) GetSystemInfo(_ context.Context) (model.SystemInfo, error) {
	r.client.mu.Lock()
	defer r.client.mu.Unlock()
	return r.client.systemInfo, nil
}

func (r *cannedReader) GetPorts(_ context.Context) ([]model.Port, error) {
	r.client.mu.Lock()
	defer r.client.mu.Unlock()
	return r.client.ports, nil
}

func (r *cannedReader) GetManagementIP(_ context.Context) (model.ManagementIP, error) {
	r.client.mu.Lock()
	defer r.client.mu.Unlock()
	return r.client.managementIP, nil
}

func (r *cannedReader) GetVLANs(_ context.Context) (model.VLANTable, error) {
	r.client.mu.Lock()
	defer r.client.mu.Unlock()
	return r.client.vlanTable, nil
}

func (r *cannedReader) GetPVIDs(_ context.Context) ([]model.PortPVID, error) {
	r.client.mu.Lock()
	defer r.client.mu.Unlock()
	return r.client.pvids, nil
}

func (r *cannedReader) GetIGMPSnooping(_ context.Context) (model.IGMPSnooping, error) {
	r.client.mu.Lock()
	defer r.client.mu.Unlock()
	return r.client.igmpSnooping, nil
}

func (r *cannedReader) GetLAGs(_ context.Context) (model.LAGInfo, error) {
	r.client.mu.Lock()
	defer r.client.mu.Unlock()
	return r.client.lags, nil
}

func (r *cannedReader) GetQoSMode(_ context.Context) (model.QoSMode, error) {
	r.client.mu.Lock()
	defer r.client.mu.Unlock()
	return r.client.qosMode, nil
}

func (r *cannedReader) GetPortQoSPriorities(_ context.Context) ([]model.PortQoSPriority, error) {
	r.client.mu.Lock()
	defer r.client.mu.Unlock()
	return r.client.portQoSPriorities, nil
}

func (r *cannedReader) GetPortBandwidthControls(_ context.Context) ([]model.PortBandwidthControl, error) {
	r.client.mu.Lock()
	defer r.client.mu.Unlock()
	return r.client.portBandwidthControls, nil
}

func (r *cannedReader) GetPortStormControls(_ context.Context) ([]model.PortStormControl, error) {
	r.client.mu.Lock()
	defer r.client.mu.Unlock()
	return r.client.portStormControls, nil
}
