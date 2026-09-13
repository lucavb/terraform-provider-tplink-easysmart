package parser

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const (
	testdataBaseline = "testdata/config_baseline.bin"
	testdataPort3Off = "testdata/config_port3_disabled.bin"
)

func loadTestConfig(t *testing.T, name string) []byte {
	t.Helper()

	data, err := os.ReadFile(filepath.FromSlash(name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return data
}

func TestParseConfigBackupBaseline(t *testing.T) {
	cfg, err := ParseConfigBackup(loadTestConfig(t, testdataBaseline))
	if err != nil {
		t.Fatalf("ParseConfigBackup: %v", err)
	}

	t.Run("ports", func(t *testing.T) {
		for idx, port := range cfg.Ports {
			if !port.Enabled {
				t.Errorf("port %d: Enabled = false, want true", idx+1)
			}
			wantFC := idx == 1 // flow control only on port 2
			if port.FlowControl != wantFC {
				t.Errorf("port %d: FlowControl = %t, want %t", idx+1, port.FlowControl, wantFC)
			}
		}
	})

	t.Run("vlans", func(t *testing.T) {
		want := []VLANEntry{
			{ID: 1, Name: "Default", MemberMask: 0xFF, TagMask: 0x00},
			{ID: 4094, Name: "Router", MemberMask: 0xD1, TagMask: 0xD1},
			{ID: 1000, Name: "Guest", MemberMask: 0xFF, TagMask: 0xFF},
			{ID: 1001, Name: "IoT", MemberMask: 0xFF, TagMask: 0xFF},
			{ID: 10, Name: "Services", MemberMask: 0xFF, TagMask: 0xFF},
			{ID: 5, Name: "Legacy", MemberMask: 0xFF, TagMask: 0xFF},
		}

		if !reflect.DeepEqual(cfg.VLANs, want) {
			t.Errorf("VLANs =\n%+v\nwant\n%+v", cfg.VLANs, want)
		}
	})

	t.Run("vlan_default_tagged_untagged", func(t *testing.T) {
		vlan := cfg.VLANs[0]
		if got := vlan.Tagged(); len(got) != 0 {
			t.Errorf("VLAN 1 Tagged() = %v, want empty", got)
		}
		if want := []int{1, 2, 3, 4, 5, 6, 7, 8}; !reflect.DeepEqual(vlan.Untagged(), want) {
			t.Errorf("VLAN 1 Untagged() = %v, want %v", vlan.Untagged(), want)
		}
	})

	t.Run("vlan_router_tagged_untagged", func(t *testing.T) {
		vlan := cfg.VLANs[1]
		if want := []int{1, 5, 7, 8}; !reflect.DeepEqual(vlan.Tagged(), want) {
			t.Errorf("VLAN 4094 Tagged() = %v, want %v", vlan.Tagged(), want)
		}
		if got := vlan.Untagged(); len(got) != 0 {
			t.Errorf("VLAN 4094 Untagged() = %v, want empty", got)
		}
	})

	t.Run("pvids", func(t *testing.T) {
		want := [8]int{1, 1, 1, 1, 1, 1, 1, 1}
		if cfg.PVIDs != want {
			t.Errorf("PVIDs = %v, want %v", cfg.PVIDs, want)
		}
	})

	t.Run("port_priorities", func(t *testing.T) {
		// The baseline capture has port 4 at priority 3 (its raw pri byte at
		// 0x7f9 is 0x04); this matches the captured UI pPri=[1,1,1,3,1,1,1,1].
		// All other ports are priority 1 (raw pri bytes 0x00).
		want := [8]int{1, 1, 1, 3, 1, 1, 1, 1}
		if cfg.PortPriorities != want {
			t.Errorf("PortPriorities = %v, want %v", cfg.PortPriorities, want)
		}
	})

	t.Run("bandwidth_rates", func(t *testing.T) {
		// All sal_rate records are the 0x0FFFF8 "Unlimited" sentinel in the
		// baseline capture, which decodes to 0 = no limit.
		want := [8]BandwidthRate{}
		if cfg.BandwidthRates != want {
			t.Errorf("BandwidthRates = %v, want %v", cfg.BandwidthRates, want)
		}
	})

	t.Run("multicast_storm_rates", func(t *testing.T) {
		// Storm control is disabled on every port in the baseline capture.
		want := [8]int{}
		if cfg.MulticastStormRates != want {
			t.Errorf("MulticastStormRates = %v, want %v", cfg.MulticastStormRates, want)
		}
	})

	t.Run("spd_cfg", func(t *testing.T) {
		// All six speed-capability arrays are all-ones in the baseline
		// capture, which decodes to 1 (Auto) for every port.
		want := [8]int{1, 1, 1, 1, 1, 1, 1, 1}
		if cfg.SpdCfg != want {
			t.Errorf("SpdCfg = %v, want %v", cfg.SpdCfg, want)
		}
	})

	t.Run("qos_mode", func(t *testing.T) {
		// The morning fixtures (baseline, port3_disabled, pvid_qos_changed)
		// predate the qosMode flip: byte @0x847 is 06, i.e. Port Based.
		if cfg.QosMode != 0 {
			t.Errorf("QosMode = %d, want 0 (Port Based)", cfg.QosMode)
		}
	})

	t.Run("igmp", func(t *testing.T) {
		if !cfg.IGMPEnabled {
			t.Error("IGMPEnabled = false, want true")
		}
		if cfg.IGMPSuppression {
			t.Error("IGMPSuppression = true, want false")
		}
	})

	t.Run("description", func(t *testing.T) {
		if cfg.Description != "TL-SG108PE" {
			t.Errorf("Description = %q, want %q", cfg.Description, "TL-SG108PE")
		}
	})
}

func TestParseConfigBackupPort3Disabled(t *testing.T) {
	baseline, err := ParseConfigBackup(loadTestConfig(t, testdataBaseline))
	if err != nil {
		t.Fatalf("ParseConfigBackup(baseline): %v", err)
	}

	disabled, err := ParseConfigBackup(loadTestConfig(t, testdataPort3Off))
	if err != nil {
		t.Fatalf("ParseConfigBackup(port3 disabled): %v", err)
	}

	if disabled.Ports[2].Enabled {
		t.Errorf("port 3: Enabled = true, want false")
	}

	for idx := range baseline.Ports {
		if idx == 2 {
			continue
		}
		if baseline.Ports[idx] != disabled.Ports[idx] {
			t.Errorf("port %d: changed from %+v to %+v, want identical", idx+1, baseline.Ports[idx], disabled.Ports[idx])
		}
	}

	if !reflect.DeepEqual(baseline.VLANs, disabled.VLANs) {
		t.Errorf("VLANs changed between baseline and port3-disabled dumps")
	}
	if baseline.PVIDs != disabled.PVIDs {
		t.Errorf("PVIDs changed between baseline and port3-disabled dumps")
	}
}

func TestParseConfigBackupPvidQosChanged(t *testing.T) {
	baseline, err := ParseConfigBackup(loadTestConfig(t, testdataBaseline))
	if err != nil {
		t.Fatalf("ParseConfigBackup(baseline): %v", err)
	}

	changed, err := ParseConfigBackup(loadTestConfig(t, "testdata/config_pvid_qos_changed.bin"))
	if err != nil {
		t.Fatalf("ParseConfigBackup(pvid/qos changed): %v", err)
	}

	t.Run("pvids", func(t *testing.T) {
		want := [8]int{1, 1, 1, 1, 10, 1, 1, 1}
		if changed.PVIDs != want {
			t.Errorf("PVIDs = %v, want %v", changed.PVIDs, want)
		}
	})

	t.Run("port_priorities", func(t *testing.T) {
		want := [8]int{1, 1, 1, 2, 1, 1, 1, 1}
		if changed.PortPriorities != want {
			t.Errorf("PortPriorities = %v, want %v", changed.PortPriorities, want)
		}
	})

	t.Run("ports", func(t *testing.T) {
		for idx, port := range changed.Ports {
			if !port.Enabled {
				t.Errorf("port %d: Enabled = false, want true", idx+1)
			}
			wantFC := idx == 1 // flow control only on port 2
			if port.FlowControl != wantFC {
				t.Errorf("port %d: FlowControl = %t, want %t", idx+1, port.FlowControl, wantFC)
			}
		}
	})

	t.Run("vlans", func(t *testing.T) {
		if !reflect.DeepEqual(changed.VLANs, baseline.VLANs) {
			t.Errorf("VLANs differ from baseline:\ngot  %+v\nwant %+v", changed.VLANs, baseline.VLANs)
		}
	})
}

func TestParseConfigBackupV4(t *testing.T) {
	baseline, err := ParseConfigBackup(loadTestConfig(t, testdataBaseline))
	if err != nil {
		t.Fatalf("ParseConfigBackup(baseline): %v", err)
	}

	cfg, err := ParseConfigBackup(loadTestConfig(t, "testdata/config_v4.bin"))
	if err != nil {
		t.Fatalf("ParseConfigBackup(v4): %v", err)
	}

	t.Run("bandwidth_rates", func(t *testing.T) {
		// Round 4 set port 3 ingress 1024 Kbps and egress 1984 Kbps; every
		// other port is unlimited (sentinel 0x0FFFF8 → 0). This matches the
		// captured UI bcInfo port 3 = [1024, 1984, 0].
		want := [8]BandwidthRate{}
		want[2] = BandwidthRate{IngressKbps: 1024, EgressKbps: 1984}
		if cfg.BandwidthRates != want {
			t.Errorf("BandwidthRates = %v, want %v", cfg.BandwidthRates, want)
		}
	})

	t.Run("multicast_storm_rates", func(t *testing.T) {
		// Round 4 enabled MULTICAST storm control on port 5 (index 4) with
		// rate 3008 Kbps (BE16 0x0BC0 at 0xa0 = 0x98+2×4); every other port
		// is disabled (0). The mirror slot at 0xa8 is not parsed.
		want := [8]int{0, 0, 0, 0, 3008, 0, 0, 0}
		if cfg.MulticastStormRates != want {
			t.Errorf("MulticastStormRates = %v, want %v", cfg.MulticastStormRates, want)
		}
	})

	t.Run("spd_cfg", func(t *testing.T) {
		// Round 4 also forced port 3 to 100MF: only the 100MF capability
		// byte at 0x114 is 01, the other five port-3 cap bytes are 00.
		want := [8]int{1, 1, 1, 1, 1, 1, 1, 1}
		want[2] = 5 // 100MF
		if cfg.SpdCfg != want {
			t.Errorf("SpdCfg = %v, want %v", cfg.SpdCfg, want)
		}
	})

	t.Run("ports", func(t *testing.T) {
		for idx, port := range cfg.Ports {
			if !port.Enabled {
				t.Errorf("port %d: Enabled = false, want true", idx+1)
			}
			wantFC := idx == 1 // flow control only on port 2
			if port.FlowControl != wantFC {
				t.Errorf("port %d: FlowControl = %t, want %t", idx+1, port.FlowControl, wantFC)
			}
		}
	})

	t.Run("pvids", func(t *testing.T) {
		want := [8]int{1, 1, 1, 1, 10, 1, 1, 1}
		if cfg.PVIDs != want {
			t.Errorf("PVIDs = %v, want %v", cfg.PVIDs, want)
		}
	})

	t.Run("port_priorities", func(t *testing.T) {
		want := [8]int{1, 1, 1, 2, 1, 1, 1, 1}
		if cfg.PortPriorities != want {
			t.Errorf("PortPriorities = %v, want %v", cfg.PortPriorities, want)
		}
	})

	t.Run("vlans", func(t *testing.T) {
		if !reflect.DeepEqual(cfg.VLANs, baseline.VLANs) {
			t.Errorf("VLANs differ from baseline:\ngot  %+v\nwant %+v", cfg.VLANs, baseline.VLANs)
		}
	})

	t.Run("qos_mode", func(t *testing.T) {
		// Byte @0x847 is 05 → qosMode = 6−5 = 1 (802.1P), live-poke-proven
		// and corroborated by [0x84b]=06.
		if cfg.QosMode != 1 {
			t.Errorf("QosMode = %d, want 1 (802.1P)", cfg.QosMode)
		}
	})

	t.Run("igmp", func(t *testing.T) {
		if !cfg.IGMPEnabled {
			t.Error("IGMPEnabled = false, want true")
		}
		if cfg.IGMPSuppression {
			t.Error("IGMPSuppression = true, want false")
		}
	})

	t.Run("description", func(t *testing.T) {
		if cfg.Description != "TL-SG108PE" {
			t.Errorf("Description = %q, want %q", cfg.Description, "TL-SG108PE")
		}
	})
}

func TestParseConfigBackupForcedSpeed(t *testing.T) {
	// Each capture is the v4 state with a different speed forced on port 3;
	// byte-verified: each file differs from config_v4.bin only inside the
	// port-3 capability column, and the pri bytes are [0,0,0,2,0,0,0,0]
	// (→ priorities [1,1,1,2,1,1,1,1]) in all four.
	tests := []struct {
		name      string
		fixture   string
		wantPort3 int // UI speed enum expected for port 3
	}{
		{name: "10MH", fixture: "testdata/config_10MH.bin", wantPort3: 2},
		{name: "10MF", fixture: "testdata/config_10MF.bin", wantPort3: 3},
		{name: "100MH", fixture: "testdata/config_100MH.bin", wantPort3: 4},
		{name: "1000MF", fixture: "testdata/config_1000MF.bin", wantPort3: 6},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := ParseConfigBackup(loadTestConfig(t, tt.fixture))
			if err != nil {
				t.Fatalf("ParseConfigBackup(%s): %v", tt.name, err)
			}

			t.Run("spd_cfg", func(t *testing.T) {
				want := [8]int{1, 1, 1, 1, 1, 1, 1, 1}
				want[2] = tt.wantPort3
				if cfg.SpdCfg != want {
					t.Errorf("SpdCfg = %v, want %v", cfg.SpdCfg, want)
				}
			})

			t.Run("pvids", func(t *testing.T) {
				want := [8]int{1, 1, 1, 1, 10, 1, 1, 1}
				if cfg.PVIDs != want {
					t.Errorf("PVIDs = %v, want %v", cfg.PVIDs, want)
				}
			})

			t.Run("port_priorities", func(t *testing.T) {
				want := [8]int{1, 1, 1, 2, 1, 1, 1, 1}
				if cfg.PortPriorities != want {
					t.Errorf("PortPriorities = %v, want %v", cfg.PortPriorities, want)
				}
			})

			t.Run("multicast_storm_rates", func(t *testing.T) {
				want := [8]int{0, 0, 0, 0, 3008, 0, 0, 0}
				if cfg.MulticastStormRates != want {
					t.Errorf("MulticastStormRates = %v, want %v", cfg.MulticastStormRates, want)
				}
			})

			t.Run("bandwidth_rates", func(t *testing.T) {
				want := [8]BandwidthRate{}
				want[2] = BandwidthRate{IngressKbps: 1024, EgressKbps: 1984}
				if cfg.BandwidthRates != want {
					t.Errorf("BandwidthRates = %v, want %v", cfg.BandwidthRates, want)
				}
			})
		})
	}
}

func TestParseConfigBackupMode2(t *testing.T) {
	// config_mode2.bin captured the DSCP/802.1P mode live poke: byte @0x847
	// is 04 → qosMode = 6−4 = 2. Byte-verified, the file differs from
	// config_v4.bin only in the port-3 speed-capability column (back to
	// Auto) and the qosMode slot bytes 0x847/0x84b/0x853 — every other
	// decoded field matches the v4 auto anchor (IGMP on, suppression off,
	// port 5 multicast storm rate 3008, description "TL-SG108PE").
	cfg, err := ParseConfigBackup(loadTestConfig(t, "testdata/config_mode2.bin"))
	if err != nil {
		t.Fatalf("ParseConfigBackup(mode2): %v", err)
	}

	t.Run("qos_mode", func(t *testing.T) {
		if cfg.QosMode != 2 {
			t.Errorf("QosMode = %d, want 2 (DSCP/802.1P)", cfg.QosMode)
		}
	})

	t.Run("spd_cfg", func(t *testing.T) {
		// Port 3 is back on Auto: all six capability bytes are 01.
		want := [8]int{1, 1, 1, 1, 1, 1, 1, 1}
		if cfg.SpdCfg != want {
			t.Errorf("SpdCfg = %v, want %v", cfg.SpdCfg, want)
		}
	})

	t.Run("igmp", func(t *testing.T) {
		if !cfg.IGMPEnabled {
			t.Error("IGMPEnabled = false, want true")
		}
		if cfg.IGMPSuppression {
			t.Error("IGMPSuppression = true, want false")
		}
	})

	t.Run("multicast_storm_rates", func(t *testing.T) {
		want := [8]int{0, 0, 0, 0, 3008, 0, 0, 0}
		if cfg.MulticastStormRates != want {
			t.Errorf("MulticastStormRates = %v, want %v", cfg.MulticastStormRates, want)
		}
	})

	t.Run("description", func(t *testing.T) {
		if cfg.Description != "TL-SG108PE" {
			t.Errorf("Description = %q, want %q", cfg.Description, "TL-SG108PE")
		}
	})
}

func TestParseConfigBackupIGMPOff(t *testing.T) {
	// config_igmp_off.bin captured the IGMP live poke with snooping OFF and
	// report suppression ON: bytes 0x83e = 00, 0x83f = 01. Byte-verified, the
	// file otherwise matches the v4 auto anchor (port 3 Auto, qosMode 1).
	cfg, err := ParseConfigBackup(loadTestConfig(t, "testdata/config_igmp_off.bin"))
	if err != nil {
		t.Fatalf("ParseConfigBackup(igmp_off): %v", err)
	}

	t.Run("igmp", func(t *testing.T) {
		if cfg.IGMPEnabled {
			t.Error("IGMPEnabled = true, want false")
		}
		if !cfg.IGMPSuppression {
			t.Error("IGMPSuppression = false, want true")
		}
	})

	t.Run("qos_mode", func(t *testing.T) {
		if cfg.QosMode != 1 {
			t.Errorf("QosMode = %d, want 1 (802.1P)", cfg.QosMode)
		}
	})

	t.Run("spd_cfg", func(t *testing.T) {
		// Port 3 is back on Auto: all six capability bytes are 01.
		want := [8]int{1, 1, 1, 1, 1, 1, 1, 1}
		if cfg.SpdCfg != want {
			t.Errorf("SpdCfg = %v, want %v", cfg.SpdCfg, want)
		}
	})
}

func TestParseConfigBackupErrors(t *testing.T) {
	baseline := loadTestConfig(t, testdataBaseline)

	tests := []struct {
		name string
		data []byte
	}{
		{name: "empty input", data: nil},
		{name: "truncated input", data: baseline[:0x40f]},
		{
			name: "wrong magic",
			data: func() []byte {
				data := bytes.Clone(baseline)
				data[0] ^= 0xff
				return data
			}(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ParseConfigBackup(tt.data); err == nil {
				t.Fatalf("ParseConfigBackup succeeded, want error")
			}
		})
	}
}
