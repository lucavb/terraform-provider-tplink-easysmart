package fakeclient

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
)

// Compile-time self-check: the fake itself must satisfy the production seam.
var _ client.Client = (*Client)(nil)

func TestConfigBuilderMapsPortMasksLikeParsedBackup(t *testing.T) {
	cfg := NewConfigBuilder().
		WithVLAN(42, "office", []int{2, 3}, []int{4}).
		WithVLAN(20, "servers", []int{}, []int{1}).
		Build()

	if len(cfg.VLANs) != 2 {
		t.Fatalf("len(cfg.VLANs) = %d, want 2: %+v", len(cfg.VLANs), cfg.VLANs)
	}

	first := cfg.VLANs[0]
	if first.ID != 42 || first.Name != "office" {
		t.Fatalf("first entry = %+v, want VLAN 42 office", first)
	}
	if got, want := first.Tagged(), []int{2, 3}; !equalInts(got, want) {
		t.Errorf("first.Tagged() = %v, want %v", got, want)
	}
	if got, want := first.Untagged(), []int{4}; !equalInts(got, want) {
		t.Errorf("first.Untagged() = %v, want %v", got, want)
	}

	second := cfg.VLANs[1]
	if got, want := second.Tagged(), []int{}; !equalInts(got, want) {
		t.Errorf("second.Tagged() = %v, want %v (non-nil empty)", got, want)
	}
	if got, want := second.Untagged(), []int{1}; !equalInts(got, want) {
		t.Errorf("second.Untagged() = %v, want %v", got, want)
	}
}

func TestRecordsCallsInOrder(t *testing.T) {
	fake := New()
	ctx := context.Background()

	if err := fake.Authenticate(ctx); err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if _, err := fake.GetConfigBackup(ctx); err != nil {
		t.Fatalf("GetConfigBackup() error = %v", err)
	}
	if err := fake.UpsertVLAN(ctx, 10, "ten", []int{2}, []int{3}); err != nil {
		t.Fatalf("UpsertVLAN() error = %v", err)
	}

	calls := fake.Calls()
	if len(calls) != 3 {
		t.Fatalf("len(Calls()) = %d, want 3: %+v", len(calls), calls)
	}
	if calls[0].Method != MethodAuthenticate ||
		calls[1].Method != MethodGetConfigBackup ||
		calls[2].Method != MethodUpsertVLAN {
		t.Fatalf("call order = %s,%s,%s, want %s,%s,%s",
			calls[0].Method, calls[1].Method, calls[2].Method,
			MethodAuthenticate, MethodGetConfigBackup, MethodUpsertVLAN)
	}

	write := calls[2]
	if len(write.Args) != 4 {
		t.Fatalf("UpsertVLAN args = %+v, want 4 recorded args", write.Args)
	}
	if write.Args[0] != 10 || write.Args[1] != "ten" {
		t.Errorf("UpsertVLAN args = %+v, want id 10 name ten", write.Args)
	}
	if got := write.Args[2].([]int); !equalInts(got, []int{2}) {
		t.Errorf("UpsertVLAN tagged = %v, want [2]", got)
	}

	if got := len(fake.Writes()); got != 1 {
		t.Errorf("len(Writes()) = %d, want 1 (only GetConfigBackup is a read)", got)
	}
}

func TestPeakConcurrentWritesUnderParallelWrites(t *testing.T) {
	fake := New()
	fake.SetWriteDelay(50 * time.Millisecond)
	ctx := context.Background()

	const parallel = 4
	var wg sync.WaitGroup
	for range parallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = fake.UpsertVLAN(ctx, 5, "x", nil, nil)
		}()
	}
	wg.Wait()

	if got := fake.PeakConcurrentWrites(); got < 2 {
		t.Errorf("PeakConcurrentWrites() = %d, want >= 2 with parallel unsynchronized writes", got)
	}

	// A fresh, serialized caller must see exactly one write in flight.
	serialized := New()
	serialized.SetWriteDelay(10 * time.Millisecond)
	for range 3 {
		_ = serialized.DeleteVLAN(ctx, 7)
	}
	if got := serialized.PeakConcurrentWrites(); got != 1 {
		t.Errorf("serialized PeakConcurrentWrites() = %d, want 1", got)
	}
}

func TestErrorInjection(t *testing.T) {
	injected := errors.New("boom")
	fake := New()

	fake.FailUpsertVLAN(injected)
	if err := fake.UpsertVLAN(context.Background(), 3, "web", []int{1}, []int{2}); !errors.Is(err, injected) {
		t.Fatalf("UpsertVLAN() error = %v, want %v", err, injected)
	}
	if got := len(fake.Writes()); got != 1 {
		t.Fatalf("len(Writes()) = %d, want 1: the failed write must still be recorded", got)
	}
	if got := fake.Writes()[0].Args[0].(int); got != 3 {
		t.Errorf("recorded vlan id = %d, want 3", got)
	}

	fake.FailDeleteVLAN(injected)
	if err := fake.DeleteVLAN(context.Background(), 3); !errors.Is(err, injected) {
		t.Fatalf("DeleteVLAN() error = %v, want %v", err, injected)
	}
	if got := len(fake.Writes()); got != 2 {
		t.Errorf("len(Writes()) = %d, want 2", got)
	}

	fake.FailGetConfigBackup(injected)
	if _, err := fake.GetConfigBackup(context.Background()); !errors.Is(err, injected) {
		t.Errorf("GetConfigBackup() error = %v, want %v", err, injected)
	}
}

func TestUnsetErrorReadsReturnZeroValues(t *testing.T) {
	fake := New()
	ctx := context.Background()

	table, err := fake.GetVLANs(ctx)
	if err != nil {
		t.Fatalf("GetVLANs() error = %v", err)
	}
	if len(table.VLANs) != 0 {
		t.Errorf("unset GetVLANs = %+v, want zero value", table)
	}

	ports, err := fake.GetPorts(ctx)
	if err != nil {
		t.Fatalf("GetPorts() error = %v", err)
	}
	if ports != nil {
		t.Errorf("unset GetPorts = %+v, want nil", ports)
	}
}

func TestCannedSettersAreServedBack(t *testing.T) {
	fake := New()
	ctx := context.Background()

	backup := NewConfigBuilder().WithVLAN(7, "guest", nil, []int{1}).Build()
	fake.SetConfigBackup(backup)

	fake.SetVLANTable(model.VLANTable{VLANs: []model.VLAN{{ID: 7, Name: "guest"}}})

	gotBackup, err := fake.GetConfigBackup(ctx)
	if err != nil {
		t.Fatalf("GetConfigBackup() error = %v", err)
	}
	if len(gotBackup.VLANs) != 1 || gotBackup.VLANs[0].ID != 7 {
		t.Errorf("GetConfigBackup() = %+v, want canned backup with VLAN 7", gotBackup)
	}

	table, err := fake.GetVLANs(ctx)
	if err != nil {
		t.Fatalf("GetVLANs() error = %v", err)
	}
	if len(table.VLANs) != 1 || table.VLANs[0].ID != 7 {
		t.Errorf("GetVLANs() = %+v, want canned table with VLAN 7", table)
	}
}

func equalInts(got, want []int) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
