// Package fakeclient provides a hand-written test double for the
// client.Client interface behind which the provider's resources talk to the
// switch Web UI. It implements the full interface with three orthogonal
// conveniences:
//
//   - Canned reads: every Get method returns a test-set value; unset reads
//     return zero values. GetConfigBackup serves a test-set parser.Config,
//     which reads can be built declaratively with ConfigBuilder.
//   - Recorded calls: every method call is recorded in order with its
//     method name and arguments (see Call). Recording is concurrency-safe.
//   - Knobs: per-method error injection for the hot spots, plus a write
//     delay and in-flight write tracking PeakConcurrentWrites that let tests
//     witness write serialization.
//
// The fake deliberately does NOT mutate its canned state on writes, does not
// script behavior, and knows no switch semantics: it only canned + recorded
// + knobs. Tests that need state transitions should re-point the fake at new
// canned values.
package fakeclient

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/normalize"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/parser"
)

// Compile-time proof that the fake implements the full production seam.
var _ client.Client = (*Client)(nil)

// Recorded method names. They match the interface method names.
const (
	MethodAuthenticate             = "Authenticate"
	MethodGetConfigBackup          = "GetConfigBackup"
	MethodGetSystemInfo            = "GetSystemInfo"
	MethodGetPorts                 = "GetPorts"
	MethodGetManagementIP          = "GetManagementIP"
	MethodGetVLANs                 = "GetVLANs"
	MethodGetPVIDs                 = "GetPVIDs"
	MethodGetIGMPSnooping          = "GetIGMPSnooping"
	MethodGetLAGs                  = "GetLAGs"
	MethodGetQoSMode               = "GetQoSMode"
	MethodGetPortQoSPriorities     = "GetPortQoSPriorities"
	MethodGetPortBandwidthControls = "GetPortBandwidthControls"
	MethodGetPortStormControls     = "GetPortStormControls"
	MethodUpsertVLAN               = "UpsertVLAN"
	MethodDeleteVLAN               = "DeleteVLAN"
	MethodSetPortPVID              = "SetPortPVID"
	MethodUpdatePortSettings       = "UpdatePortSettings"
	MethodUpdateIGMPSnooping       = "UpdateIGMPSnooping"
	MethodUpsertLAG                = "UpsertLAG"
	MethodDeleteLAG                = "DeleteLAG"
	MethodUpdateQoSMode            = "UpdateQoSMode"
	MethodSetPortQoSPriority       = "SetPortQoSPriority"
	MethodSetPortBandwidthControl  = "SetPortBandwidthControl"
	MethodSetPortStormControl      = "SetPortStormControl"
)

// writeMethods are the interface methods that change switch state. They get
// the write delay and the in-flight write tracking.
var writeMethods = map[string]struct{}{
	MethodUpsertVLAN:              {},
	MethodDeleteVLAN:              {},
	MethodSetPortPVID:             {},
	MethodUpdatePortSettings:      {},
	MethodUpdateIGMPSnooping:      {},
	MethodUpsertLAG:               {},
	MethodDeleteLAG:               {},
	MethodUpdateQoSMode:           {},
	MethodSetPortQoSPriority:      {},
	MethodSetPortBandwidthControl: {},
	MethodSetPortStormControl:     {},
}

// Call is one recorded method invocation. Args holds the method arguments in
// interface signature order. Argument values are recorded as-is, not copied:
// slices are shared with the caller and must be treated as read-only.
type Call struct {
	Method string
	Args   []any
}

// Client is the fake client.Client. The zero value is usable for reads
// (canned values are zero values) but call New to get the error map wired.
type Client struct {
	mu    sync.Mutex
	calls []Call
	errs  map[string]error

	// canned read values, guarded by mu
	configBackup          parser.Config
	systemInfo            model.SystemInfo
	ports                 []model.Port
	managementIP          model.ManagementIP
	vlanTable             model.VLANTable
	pvids                 []model.PortPVID
	igmpSnooping          model.IGMPSnooping
	lags                  model.LAGInfo
	qosMode               model.QoSMode
	portQoSPriorities     []model.PortQoSPriority
	portBandwidthControls []model.PortBandwidthControl
	portStormControls     []model.PortStormControl

	// writeDelayNanos backs SetWriteDelay/writeGate.
	writeDelayNanos atomic.Int64

	// inFlightWrites/peakConcurrentWrites back PeakConcurrentWrites.
	inFlightWrites       atomic.Int32
	peakConcurrentWrites atomic.Int32
}

// New returns a fake client with empty canned reads and no injected errors.
func New() *Client {
	return &Client{errs: make(map[string]error)}
}

// ---- knobs -----------------------------------------------------------------

// FailAuthenticate makes the next (and every following) Authenticate call
// return err. Passing nil clears the injection.
func (c *Client) FailAuthenticate(err error) { c.failMethod(MethodAuthenticate, err) }

// FailGetVLANs makes GetVLANs return err.
func (c *Client) FailGetVLANs(err error) { c.failMethod(MethodGetVLANs, err) }

// FailGetConfigBackup makes GetConfigBackup return err.
func (c *Client) FailGetConfigBackup(err error) { c.failMethod(MethodGetConfigBackup, err) }

// FailUpsertVLAN makes UpsertVLAN return err, after the call is recorded.
func (c *Client) FailUpsertVLAN(err error) { c.failMethod(MethodUpsertVLAN, err) }

// FailDeleteVLAN makes DeleteVLAN return err, after the call is recorded.
func (c *Client) FailDeleteVLAN(err error) { c.failMethod(MethodDeleteVLAN, err) }

// FailMethod injects err for any method name, including the exported Method*
// constants. Use it for methods that have no dedicated FailX wrapper.
func (c *Client) FailMethod(method string, err error) { c.failMethod(method, err) }

func (c *Client) failMethod(method string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.errs[method] = err
}

func (c *Client) injectedError(method string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.errs[method]
}

// SetWriteDelay sets the sleep carried out inside every write method while
// the call is counted as in flight (default 0). Set it before the calls it
// should affect.
func (c *Client) SetWriteDelay(d time.Duration) {
	c.writeDelayNanos.Store(int64(d))
}

// PeakConcurrentWrites reports the maximum number of write-method calls that
// were in flight simultaneously since the fake was created. Writes that
// serialize at the caller level (for example behind resource-level mutation
// locks) produce 1.
func (c *Client) PeakConcurrentWrites() int {
	return int(c.peakConcurrentWrites.Load())
}

// ---- recording ---------------------------------------------------------------

// Calls returns a snapshot of every recorded call, in call order. The
// snapshot is a fresh slice; shared Call.Args values must be read-only.
func (c *Client) Calls() []Call {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Call, len(c.calls))
	copy(out, c.calls)
	return out
}

// Writes returns a snapshot of the recorded calls to write methods only.
func (c *Client) Writes() []Call {
	all := c.Calls()
	writes := make([]Call, 0, len(all))
	for _, call := range all {
		if _, ok := writeMethods[call.Method]; ok {
			writes = append(writes, call)
		}
	}
	return writes
}

func (c *Client) record(method string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, Call{Method: method, Args: args})
}

// writeGate implements the serialization witness: while a write call is in
// flight it counts, and the peak count is tracked atomically. The configured
// delay (default 0) is slept inside this window so tests can make write
// windows wide enough to overlap when the caller does not serialize.
func (c *Client) writeGate() {
	current := c.inFlightWrites.Add(1)
	for {
		peak := c.peakConcurrentWrites.Load()
		if current <= peak || c.peakConcurrentWrites.CompareAndSwap(peak, current) {
			break
		}
	}

	if delay := time.Duration(c.writeDelayNanos.Load()); delay > 0 {
		time.Sleep(delay)
	}
	c.inFlightWrites.Add(-1)
}

// ---- canned-value setters -------------------------------------------------

// SetConfigBackup sets the parser.Config GetConfigBackup serves.
func (c *Client) SetConfigBackup(cfg parser.Config) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.configBackup = cfg
}

// SetSystemInfo sets the canned GetSystemInfo result.
func (c *Client) SetSystemInfo(v model.SystemInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.systemInfo = v
}

// SetPorts sets the canned GetPorts result.
func (c *Client) SetPorts(v []model.Port) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ports = v
}

// SetManagementIP sets the canned GetManagementIP result.
func (c *Client) SetManagementIP(v model.ManagementIP) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.managementIP = v
}

// SetVLANTable sets the canned GetVLANs result: the post-apply refresh path.
func (c *Client) SetVLANTable(v model.VLANTable) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vlanTable = v
}

// SetPVIDs sets the canned GetPVIDs result.
func (c *Client) SetPVIDs(v []model.PortPVID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pvids = v
}

// SetIGMPSnooping sets the canned GetIGMPSnooping result.
func (c *Client) SetIGMPSnooping(v model.IGMPSnooping) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.igmpSnooping = v
}

// SetLAGs sets the canned GetLAGs result.
func (c *Client) SetLAGs(v model.LAGInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lags = v
}

// SetQoSMode sets the canned GetQoSMode result.
func (c *Client) SetQoSMode(v model.QoSMode) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.qosMode = v
}

// SetPortQoSPriorities sets the canned GetPortQoSPriorities result.
func (c *Client) SetPortQoSPriorities(v []model.PortQoSPriority) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.portQoSPriorities = v
}

// SetPortBandwidthControls sets the canned GetPortBandwidthControls result.
func (c *Client) SetPortBandwidthControls(v []model.PortBandwidthControl) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.portBandwidthControls = v
}

// SetPortStormControls sets the canned GetPortStormControls result.
func (c *Client) SetPortStormControls(v []model.PortStormControl) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.portStormControls = v
}

// ---- reads -----------------------------------------------------------------

func (c *Client) GetConfigBackup(_ context.Context) (parser.Config, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, Call{Method: MethodGetConfigBackup})
	if err := c.errs[MethodGetConfigBackup]; err != nil {
		return parser.Config{}, err
	}
	return c.configBackup, nil
}

func (c *Client) Authenticate(ctx context.Context) error {
	c.record(MethodAuthenticate, ctx)
	if err := c.injectedError(MethodAuthenticate); err != nil {
		return err
	}
	return nil
}

func (c *Client) GetSystemInfo(_ context.Context) (model.SystemInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, Call{Method: MethodGetSystemInfo})
	if err := c.errs[MethodGetSystemInfo]; err != nil {
		return model.SystemInfo{}, err
	}
	return c.systemInfo, nil
}

func (c *Client) GetPorts(_ context.Context) ([]model.Port, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, Call{Method: MethodGetPorts})
	if err := c.errs[MethodGetPorts]; err != nil {
		return nil, err
	}
	return c.ports, nil
}

func (c *Client) GetManagementIP(_ context.Context) (model.ManagementIP, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, Call{Method: MethodGetManagementIP})
	if err := c.errs[MethodGetManagementIP]; err != nil {
		return model.ManagementIP{}, err
	}
	return c.managementIP, nil
}

func (c *Client) GetVLANs(_ context.Context) (model.VLANTable, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, Call{Method: MethodGetVLANs})
	if err := c.errs[MethodGetVLANs]; err != nil {
		return model.VLANTable{}, err
	}
	return c.vlanTable, nil
}

func (c *Client) GetPVIDs(_ context.Context) ([]model.PortPVID, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, Call{Method: MethodGetPVIDs})
	if err := c.errs[MethodGetPVIDs]; err != nil {
		return nil, err
	}
	return c.pvids, nil
}

func (c *Client) GetIGMPSnooping(_ context.Context) (model.IGMPSnooping, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, Call{Method: MethodGetIGMPSnooping})
	if err := c.errs[MethodGetIGMPSnooping]; err != nil {
		return model.IGMPSnooping{}, err
	}
	return c.igmpSnooping, nil
}

func (c *Client) GetLAGs(_ context.Context) (model.LAGInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, Call{Method: MethodGetLAGs})
	if err := c.errs[MethodGetLAGs]; err != nil {
		return model.LAGInfo{}, err
	}
	return c.lags, nil
}

func (c *Client) GetQoSMode(_ context.Context) (model.QoSMode, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, Call{Method: MethodGetQoSMode})
	if err := c.errs[MethodGetQoSMode]; err != nil {
		return model.QoSMode{}, err
	}
	return c.qosMode, nil
}

func (c *Client) GetPortQoSPriorities(_ context.Context) ([]model.PortQoSPriority, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, Call{Method: MethodGetPortQoSPriorities})
	if err := c.errs[MethodGetPortQoSPriorities]; err != nil {
		return nil, err
	}
	return c.portQoSPriorities, nil
}

func (c *Client) GetPortBandwidthControls(_ context.Context) ([]model.PortBandwidthControl, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, Call{Method: MethodGetPortBandwidthControls})
	if err := c.errs[MethodGetPortBandwidthControls]; err != nil {
		return nil, err
	}
	return c.portBandwidthControls, nil
}

func (c *Client) GetPortStormControls(_ context.Context) ([]model.PortStormControl, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, Call{Method: MethodGetPortStormControls})
	if err := c.errs[MethodGetPortStormControls]; err != nil {
		return nil, err
	}
	return c.portStormControls, nil
}

// ---- writes ------------------------------------------------------------------
// Every write records the call first, then enters the in-flight window
// (write delay + peak tracking), then returns any injected error: record-
// then-fail, so tests can assert on both the attempted write and the error.

func (c *Client) UpsertVLAN(_ context.Context, vlanID int, name string, tagged []int, untagged []int) error {
	c.record(MethodUpsertVLAN, vlanID, name, tagged, untagged)
	c.writeGate()
	return c.injectedError(MethodUpsertVLAN)
}

func (c *Client) DeleteVLAN(_ context.Context, vlanID int) error {
	c.record(MethodDeleteVLAN, vlanID)
	c.writeGate()
	return c.injectedError(MethodDeleteVLAN)
}

func (c *Client) SetPortPVID(_ context.Context, portID int, pvid int) error {
	c.record(MethodSetPortPVID, portID, pvid)
	c.writeGate()
	return c.injectedError(MethodSetPortPVID)
}

func (c *Client) UpdatePortSettings(_ context.Context, portID int, enabled *bool, speed *int, flowControl *int) error {
	c.record(MethodUpdatePortSettings, portID, enabled, speed, flowControl)
	c.writeGate()
	return c.injectedError(MethodUpdatePortSettings)
}

func (c *Client) UpdateIGMPSnooping(_ context.Context, enabled bool, suppression bool) error {
	c.record(MethodUpdateIGMPSnooping, enabled, suppression)
	c.writeGate()
	return c.injectedError(MethodUpdateIGMPSnooping)
}

func (c *Client) UpsertLAG(_ context.Context, groupID int, ports []int) error {
	c.record(MethodUpsertLAG, groupID, ports)
	c.writeGate()
	return c.injectedError(MethodUpsertLAG)
}

func (c *Client) DeleteLAG(_ context.Context, groupID int) error {
	c.record(MethodDeleteLAG, groupID)
	c.writeGate()
	return c.injectedError(MethodDeleteLAG)
}

func (c *Client) UpdateQoSMode(_ context.Context, mode int) error {
	c.record(MethodUpdateQoSMode, mode)
	c.writeGate()
	return c.injectedError(MethodUpdateQoSMode)
}

func (c *Client) SetPortQoSPriority(_ context.Context, portID int, priority int) error {
	c.record(MethodSetPortQoSPriority, portID, priority)
	c.writeGate()
	return c.injectedError(MethodSetPortQoSPriority)
}

func (c *Client) SetPortBandwidthControl(_ context.Context, portID int, ingressKbps int, egressKbps int) error {
	c.record(MethodSetPortBandwidthControl, portID, ingressKbps, egressKbps)
	c.writeGate()
	return c.injectedError(MethodSetPortBandwidthControl)
}

func (c *Client) SetPortStormControl(_ context.Context, portID int, enabled bool, rateKbps int, stormTypes []int) error {
	c.record(MethodSetPortStormControl, portID, enabled, rateKbps, stormTypes)
	c.writeGate()
	return c.injectedError(MethodSetPortStormControl)
}

// ---- ConfigBuilder -----------------------------------------------------------

// ConfigBuilder declaratively assembles a parser.Config like a real parsed
// config backup. Per parser.VLANEntry, port bitmasks are bitmaps with bit k
// (0-based) = UI port k+1, so only ports 1-8 are supported.
type ConfigBuilder struct {
	cfg parser.Config
}

// NewConfigBuilder returns an empty parser.Config under construction.
func NewConfigBuilder() *ConfigBuilder {
	return &ConfigBuilder{}
}

// WithVLAN appends one 802.1Q VLAN entry: member mask covers tagged and
// untagged ports, tag mask covers only the tagged ports. Port numbers are
// 1-based UI ports.
func (b *ConfigBuilder) WithVLAN(vid int, name string, tagged []int, untagged []int) *ConfigBuilder {
	member := make([]int, 0, len(tagged)+len(untagged))
	member = append(member, tagged...)
	member = append(member, untagged...)

	b.cfg.VLANs = append(b.cfg.VLANs, parser.VLANEntry{
		ID:         vid,
		Name:       name,
		MemberMask: uint8(normalize.EncodePortBitmask(member)),
		TagMask:    uint8(normalize.EncodePortBitmask(tagged)),
	})
	return b
}

// Build returns the assembled parser.Config.
func (b *ConfigBuilder) Build() parser.Config {
	return b.cfg
}

// portIndex validates a 1-based UI port number and returns its 0-based index.
func (b *ConfigBuilder) portIndex(port int) int {
	if port < 1 || port > len(b.cfg.Ports) {
		panic(fmt.Sprintf("ConfigBuilder: port %d out of the 1-%d UI port range", port, len(b.cfg.Ports)))
	}
	return port - 1
}

// WithPort sets a UI port's enabled state and flow-control flag (sal_port).
func (b *ConfigBuilder) WithPort(port int, enabled, flowControl bool) *ConfigBuilder {
	b.cfg.Ports[b.portIndex(port)] = parser.PortConfig{Enabled: enabled, FlowControl: flowControl}
	return b
}

// WithPVID sets UI port's PVID (diff-confirmed PVID table).
func (b *ConfigBuilder) WithPVID(port int, pvid int) *ConfigBuilder {
	b.cfg.PVIDs[b.portIndex(port)] = pvid
	return b
}

// WithSpdCfg sets UI port's speed configuration enum (UI values 0-6).
func (b *ConfigBuilder) WithSpdCfg(port int, speed int) *ConfigBuilder {
	b.cfg.SpdCfg[b.portIndex(port)] = speed
	return b
}

// WithPortPriority sets UI port's sal_qos port-based priority. A zero value
// means unknown/undecodable, exactly like a real parse.
func (b *ConfigBuilder) WithPortPriority(port int, priority int) *ConfigBuilder {
	b.cfg.PortPriorities[b.portIndex(port)] = priority
	return b
}

// WithBandwidthRate sets UI port's sal_rate bandwidth limits in Kbps;
// 0 means unlimited, matching the decoded-domain values.
func (b *ConfigBuilder) WithBandwidthRate(port int, ingressKbps, egressKbps int) *ConfigBuilder {
	b.cfg.BandwidthRates[b.portIndex(port)] = parser.BandwidthRate{IngressKbps: ingressKbps, EgressKbps: egressKbps}
	return b
}

// WithQoSMode sets the switch-wide QoS mode (UI enum 0-2).
func (b *ConfigBuilder) WithQoSMode(mode int) *ConfigBuilder {
	b.cfg.QosMode = mode
	return b
}

// WithIGMP sets the IGMP snooping state and report-message suppression bytes.
func (b *ConfigBuilder) WithIGMP(enabled, suppression bool) *ConfigBuilder {
	b.cfg.IGMPEnabled = enabled
	b.cfg.IGMPSuppression = suppression
	return b
}
