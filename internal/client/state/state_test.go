package state

// The backup reader's model mappings are asserted against the REAL fixture
// captures (parser.ParseConfigBackup over parser/testdata/*.bin) using the
// same expected values already documented in parser/cfg_test.go. The two
// per-field hybrid fallbacks are additionally asserted with hand-built
// parser.Config values, since no capture has a 0 speed/priority decode.

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/parser"
)

func loadBackupConfig(t *testing.T, name string) parser.Config {
	t.Helper()

	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}

	cfg, err := parser.ParseConfigBackup(data)
	if err != nil {
		t.Fatalf("ParseConfigBackup(%s): %v", name, err)
	}
	return cfg
}

func newFixtureReader(t *testing.T, name string) Reader {
	t.Helper()
	return NewBackupReader(loadBackupConfig(t, name), nil)
}

func TestBackupReaderMapsBaselineFixture(t *testing.T) {
	ctx := context.Background()
	reader := newFixtureReader(t, "../parser/testdata/config_baseline.bin")

	t.Run("vlans", func(t *testing.T) {
		table, err := reader.GetVLANs(ctx)
		if err != nil {
			t.Fatalf("GetVLANs() error = %v", err)
		}

		// Metadata exists only on the live page: zero-filled by design.
		if table.Enabled || table.PortNum != 0 || table.Count != 0 || table.MaxVLANs != 0 {
			t.Errorf("VLANTable metadata = %+v, want zero-filled", table)
		}

		wantFirst := model.VLAN{
			ID:            1,
			Name:          "Default",
			UntaggedPorts: []int{1, 2, 3, 4, 5, 6, 7, 8},
			TaggedPorts:   []int{},
		}
		if len(table.VLANs) != 6 {
			t.Fatalf("len(VLANs) = %d, want 6 from the baseline capture", len(table.VLANs))
		}
		if !reflect.DeepEqual(table.VLANs[0], wantFirst) {
			t.Errorf("VLAN[0] =\n%+v\nwant\n%+v", table.VLANs[0], wantFirst)
		}

		router := table.VLANs[1]
		if router.ID != 4094 || router.Name != "Router" {
			t.Fatalf("VLAN[1] = %+v, want 4094/Router", router)
		}
		if want := []int{1, 5, 7, 8}; !reflect.DeepEqual(router.TaggedPorts, want) {
			t.Errorf("Router TaggedPorts = %v, want %v", router.TaggedPorts, want)
		}
		if got := router.UntaggedPorts; len(got) != 0 {
			t.Errorf("Router UntaggedPorts = %v, want empty", got)
		}
	})

	t.Run("pvids", func(t *testing.T) {
		pvids, err := reader.GetPVIDs(ctx)
		if err != nil {
			t.Fatalf("GetPVIDs() error = %v", err)
		}
		if len(pvids) != 8 {
			t.Fatalf("len(PVIDs) = %d, want 8", len(pvids))
		}
		for idx, entry := range pvids {
			if entry.PortID != idx+1 {
				t.Errorf("PVIDs[%d].PortID = %d, want %d", idx, entry.PortID, idx+1)
			}
			if entry.PVID != 1 {
				t.Errorf("PVIDs[%d].PVID = %d, want 1 (baseline)", idx, entry.PVID)
			}
		}
	})

	t.Run("ports_partial", func(t *testing.T) {
		ports, err := reader.GetPorts(ctx)
		if err != nil {
			t.Fatalf("GetPorts() error = %v", err)
		}
		if len(ports) != 8 {
			t.Fatalf("len(Ports) = %d, want 8", len(ports))
		}
		for idx, port := range ports {
			if !port.Enabled {
				t.Errorf("port %d: Enabled = false, want true (baseline)", port.ID)
			}
			wantFC := idx == 1 // flow-control config only on port 2
			if (port.FlowControlConfig == 1) != wantFC {
				t.Errorf("port %d: FlowControlConfig = %d, want flag %t", port.ID, port.FlowControlConfig, wantFC)
			}
			if port.SpeedConfig != 1 {
				t.Errorf("port %d: SpeedConfig = %d, want 1 (Auto); no fallback should be consulted", port.ID, port.SpeedConfig)
			}
			if port.SpeedActual != 0 || port.FlowControlActual != 0 || port.TrunkMember {
				t.Errorf("port %d: actual/trunk fields = %+v, want zero-filled partial values", port.ID, port)
			}
		}
	})

	t.Run("igmp", func(t *testing.T) {
		igmp, err := reader.GetIGMPSnooping(ctx)
		if err != nil {
			t.Fatalf("GetIGMPSnooping() error = %v", err)
		}
		if igmp.ID != "igmp_snooping" || !igmp.Enabled || igmp.ReportMessageSuppression {
			t.Errorf("GetIGMPSnooping() = %+v, want enabled-only with the singleton id", igmp)
		}
	})

	t.Run("qos_mode", func(t *testing.T) {
		mode, err := reader.GetQoSMode(ctx)
		if err != nil {
			t.Fatalf("GetQoSMode() error = %v", err)
		}
		if mode.ID != "qos" || mode.Mode != 0 {
			t.Errorf("GetQoSMode() = %+v, want id qos mode 0 (Port Based)", mode)
		}
	})

	t.Run("port_priorities", func(t *testing.T) {
		priorities, err := reader.GetPortQoSPriorities(ctx)
		if err != nil {
			t.Fatalf("GetPortQoSPriorities() error = %v", err)
		}
		// Baseline pPri = [1,1,1,3,1,1,1,1]; no port decodes 0, so the live
		// fallback must not be consulted (live reader is nil here).
		if len(priorities) != 8 {
			t.Fatalf("len(PortQoSPriorities) = %d, want 8", len(priorities))
		}
		for _, entry := range priorities {
			want := 1
			if entry.PortID == 4 {
				want = 3
			}
			if entry.Priority != want {
				t.Errorf("port %d: Priority = %d, want %d", entry.PortID, entry.Priority, want)
			}
			if entry.TrunkGroup != 0 {
				t.Errorf("port %d: TrunkGroup = %d, want zero-filled", entry.PortID, entry.TrunkGroup)
			}
		}
	})
}

func TestBackupReaderMapsChangedFixtures(t *testing.T) {
	ctx := context.Background()

	t.Run("pvid_qos_changed", func(t *testing.T) {
		reader := newFixtureReader(t, "../parser/testdata/config_pvid_qos_changed.bin")

		pvids, err := reader.GetPVIDs(ctx)
		if err != nil {
			t.Fatalf("GetPVIDs() error = %v", err)
		}
		if pvids[4].PVID != 10 {
			t.Errorf("port 5 PVID = %d, want 10 (diff-confirmed poke)", pvids[4].PVID)
		}

		priorities, err := reader.GetPortQoSPriorities(ctx)
		if err != nil {
			t.Fatalf("GetPortQoSPriorities() error = %v", err)
		}
		if priorities[3].Priority != 2 {
			t.Errorf("port 4 Priority = %d, want 2 (poked pri byte)", priorities[3].Priority)
		}
	})

	t.Run("v4_bandwidth_mode1", func(t *testing.T) {
		reader := newFixtureReader(t, "../parser/testdata/config_v4.bin")

		controls, err := reader.GetPortBandwidthControls(ctx)
		if err != nil {
			t.Fatalf("GetPortBandwidthControls() error = %v", err)
		}
		if len(controls) != 8 {
			t.Fatalf("len(PortBandwidthControls) = %d, want 8", len(controls))
		}
		if controls[2].IngressRateKbps != 1024 || controls[2].EgressRateKbps != 1984 {
			t.Errorf("port 3 rates = %+v, want 1024/1984 (round-4 diff)", controls[2])
		}
		for idx, entry := range controls {
			if idx != 2 && (entry.IngressRateKbps != 0 || entry.EgressRateKbps != 0) {
				t.Errorf("port %d rates = %+v, want unlimited 0/0", entry.PortID, entry)
			}
			if entry.TrunkGroup != 0 {
				t.Errorf("port %d TrunkGroup = %d, want zero-filled", entry.PortID, entry.TrunkGroup)
			}
		}

		mode, err := reader.GetQoSMode(ctx)
		if err != nil {
			t.Fatalf("GetQoSMode() error = %v", err)
		}
		if mode.Mode != 1 {
			t.Errorf("QoS mode = %d, want 1 (802.1P, v4 capture)", mode.Mode)
		}
	})

	t.Run("forced_speed", func(t *testing.T) {
		reader := newFixtureReader(t, "../parser/testdata/config_10MF.bin")

		ports, err := reader.GetPorts(ctx)
		if err != nil {
			t.Fatalf("GetPorts() error = %v", err)
		}
		if ports[2].SpeedConfig != 3 {
			t.Errorf("port 3 SpeedConfig = %d, want 3 (10MF forced capture)", ports[2].SpeedConfig)
		}
	})
}

func TestBackupReaderHybridFallsBackToLive(t *testing.T) {
	ctx := context.Background()

	// Hand-built config: port 1 speed decode 0 and port 3 priority decode 0
	// (unobserved/undecodable); everything else decodable, so the fallback
	// is per-field, not table-wide.
	backup := parser.Config{
		SpdCfg:         [8]int{0, 1, 1, 1, 1, 1, 1, 1},
		PortPriorities: [8]int{1, 1, 0, 1, 1, 1, 1, 1},
		Ports:          [8]parser.PortConfig{{Enabled: true}},
	}
	reader := NewBackupReader(backup, liveStub{})

	ports, err := reader.GetPorts(ctx)
	if err != nil {
		t.Fatalf("GetPorts() error = %v", err)
	}
	if ports[0].SpeedConfig != 2 {
		t.Errorf("port 1 SpeedConfig = %d, want 2 from the live fallback", ports[0].SpeedConfig)
	}
	if ports[1].SpeedConfig != 1 {
		t.Errorf("port 2 SpeedConfig = %d, want 1 from the cfg decode (fallback untouched)", ports[1].SpeedConfig)
	}

	priorities, err := reader.GetPortQoSPriorities(ctx)
	if err != nil {
		t.Fatalf("GetPortQoSPriorities() error = %v", err)
	}
	if priorities[2].Priority != 4 {
		t.Errorf("port 3 Priority = %d, want 4 from the live fallback", priorities[2].Priority)
	}
	if priorities[0].Priority != 1 {
		t.Errorf("port 1 Priority = %d, want 1 from the cfg decode (fallback untouched)", priorities[0].Priority)
	}
}

func TestBackupReaderFallbackWithoutLiveReaderErrors(t *testing.T) {
	ctx := context.Background()

	backup := parser.Config{SpdCfg: [8]int{0, 1, 1, 1, 1, 1, 1, 1}}
	reader := NewBackupReader(backup, nil)

	if _, err := reader.GetPorts(ctx); !errors.Is(err, ErrUnsupportedRead) {
		t.Errorf("GetPorts() without live fallback = %v, want an ErrUnsupportedRead wrap", err)
	}

	backupPriorities := parser.Config{PortPriorities: [8]int{0, 1, 1, 1, 1, 1, 1, 1}}
	reader = NewBackupReader(backupPriorities, nil)
	if _, err := reader.GetPortQoSPriorities(ctx); !errors.Is(err, ErrUnsupportedRead) {
		t.Errorf("GetPortQoSPriorities() without live fallback = %v, want an ErrUnsupportedRead wrap", err)
	}
}

func TestBackupReaderFallbackLiveErrorSurfaces(t *testing.T) {
	ctx := context.Background()

	backup := parser.Config{SpdCfg: [8]int{0, 1, 1, 1, 1, 1, 1, 1}}
	reader := NewBackupReader(backup, failingStub{})

	if _, err := reader.GetPorts(ctx); !errors.Is(err, errStubFailure) {
		t.Errorf("GetPorts() with failing live fallback = %v, want the surfaced stub error", err)
	}

	backupPriorities := parser.Config{PortPriorities: [8]int{0, 1, 1, 1, 1, 1, 1, 1}}
	reader = NewBackupReader(backupPriorities, failingStub{})
	if _, err := reader.GetPortQoSPriorities(ctx); !errors.Is(err, errStubFailure) {
		t.Errorf("GetPortQoSPriorities() with failing live fallback = %v, want the surfaced stub error", err)
	}
}

func TestBackupReaderUnsupportedDomains(t *testing.T) {
	ctx := context.Background()
	reader := newFixtureReader(t, "../parser/testdata/config_baseline.bin")

	if _, err := reader.GetSystemInfo(ctx); !errors.Is(err, ErrUnsupportedRead) {
		t.Errorf("GetSystemInfo() = %v, want ErrUnsupportedRead", err)
	}
	if _, err := reader.GetManagementIP(ctx); !errors.Is(err, ErrUnsupportedRead) {
		t.Errorf("GetManagementIP() = %v, want ErrUnsupportedRead", err)
	}
	if _, err := reader.GetLAGs(ctx); !errors.Is(err, ErrUnsupportedRead) {
		t.Errorf("GetLAGs() = %v, want ErrUnsupportedRead", err)
	}
	if _, err := reader.GetPortStormControls(ctx); !errors.Is(err, ErrUnsupportedRead) {
		t.Errorf("GetPortStormControls() = %v, want ErrUnsupportedRead", err)
	}
}

// ---- stub state.Reader implementations for the fallback paths --------------

// stubRegression is the base for stub readers; it implements every Reader
// method with the failure sentinel so non-fallback domains are never
// silently consulted.
type stubRegression struct{}

func (stubRegression) GetSystemInfo(context.Context) (model.SystemInfo, error) {
	return model.SystemInfo{}, errStubFailure
}

func (stubRegression) GetPorts(context.Context) ([]model.Port, error) {
	return nil, errStubFailure
}

func (stubRegression) GetManagementIP(context.Context) (model.ManagementIP, error) {
	return model.ManagementIP{}, errStubFailure
}

func (stubRegression) GetVLANs(context.Context) (model.VLANTable, error) {
	return model.VLANTable{}, errStubFailure
}

func (stubRegression) GetPVIDs(context.Context) ([]model.PortPVID, error) {
	return nil, errStubFailure
}

func (stubRegression) GetIGMPSnooping(context.Context) (model.IGMPSnooping, error) {
	return model.IGMPSnooping{}, errStubFailure
}

func (stubRegression) GetLAGs(context.Context) (model.LAGInfo, error) {
	return model.LAGInfo{}, errStubFailure
}

func (stubRegression) GetQoSMode(context.Context) (model.QoSMode, error) {
	return model.QoSMode{}, errStubFailure
}

func (stubRegression) GetPortQoSPriorities(context.Context) ([]model.PortQoSPriority, error) {
	return nil, errStubFailure
}

func (stubRegression) GetPortBandwidthControls(context.Context) ([]model.PortBandwidthControl, error) {
	return nil, errStubFailure
}

func (stubRegression) GetPortStormControls(context.Context) ([]model.PortStormControl, error) {
	return nil, errStubFailure
}

var errStubFailure = errors.New("stub live failure")

// liveStub serves deterministic fallback data for the two hybrid domains.
type liveStub struct {
	stubRegression
}

func (liveStub) GetPorts(context.Context) ([]model.Port, error) {
	return []model.Port{{ID: 1, SpeedConfig: 2}}, nil
}

func (liveStub) GetPortQoSPriorities(context.Context) ([]model.PortQoSPriority, error) {
	return []model.PortQoSPriority{{PortID: 3, Priority: 4}}, nil
}

// failingStub fails every fallback read, so the adapter must surface the
// error instead of silently zeroing the field.
type failingStub struct {
	stubRegression
}

func (failingStub) GetPorts(context.Context) ([]model.Port, error) {
	return nil, errStubFailure
}

func (failingStub) GetPortQoSPriorities(context.Context) ([]model.PortQoSPriority, error) {
	return nil, errStubFailure
}
