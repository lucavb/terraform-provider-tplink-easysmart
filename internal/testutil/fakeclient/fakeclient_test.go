package fakeclient

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
)

// Compile-time self-check: the fake itself must satisfy the production seam.
var _ client.Client = (*Client)(nil)

func TestRecordsCallsInOrder(t *testing.T) {
	fake := New()
	ctx := context.Background()

	if err := fake.Authenticate(ctx); err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	reader, err := fake.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	if reader == nil {
		t.Fatal("Snapshot() reader = nil, want a reader over the canned values")
	}
	if err := fake.UpsertVLAN(ctx, 10, "ten", []int{2}, []int{3}); err != nil {
		t.Fatalf("UpsertVLAN() error = %v", err)
	}

	calls := fake.Calls()
	if len(calls) != 3 {
		t.Fatalf("len(Calls()) = %d, want 3: %+v", len(calls), calls)
	}
	if calls[0].Method != MethodAuthenticate ||
		calls[1].Method != MethodSnapshot ||
		calls[2].Method != MethodUpsertVLAN {
		t.Fatalf("call order = %s,%s,%s, want %s,%s,%s",
			calls[0].Method, calls[1].Method, calls[2].Method,
			MethodAuthenticate, MethodSnapshot, MethodUpsertVLAN)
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
		t.Errorf("len(Writes()) = %d, want 1: Authenticate and Snapshot are reads", got)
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

	fake.FailSnapshot(injected)
	if _, err := fake.Snapshot(context.Background()); !errors.Is(err, injected) {
		t.Errorf("Snapshot() error = %v, want %v", err, injected)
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

	fake.SetVLANTable(model.VLANTable{VLANs: []model.VLAN{{ID: 7, Name: "guest"}}})

	table, err := fake.GetVLANs(ctx)
	if err != nil {
		t.Fatalf("GetVLANs() error = %v", err)
	}
	if len(table.VLANs) != 1 || table.VLANs[0].ID != 7 {
		t.Errorf("GetVLANs() = %+v, want canned table with VLAN 7", table)
	}

	// The Snapshot reader must serve the SAME canned world.
	reader, err := fake.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	snapshotted, err := reader.GetVLANs(ctx)
	if err != nil {
		t.Fatalf("reader.GetVLANs() error = %v", err)
	}
	if !reflect.DeepEqual(snapshotted, table) {
		t.Errorf("Snapshot reader GetVLANs() = %+v, want the same canned table %+v", snapshotted, table)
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
