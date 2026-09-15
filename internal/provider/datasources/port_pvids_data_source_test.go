package datasources

// Unit test for the port PVIDs data source on the fake client seam. Pinned
// bug classes: (1) Read maps the snapshot's PVID table into the pvids list
// with exact port/PVID values, (2) a failed snapshot read surfaces the
// inventory diagnostic and leaves the state unset.

import (
	"context"
	"errors"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/providerdata"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil/fakeclient"
)

// portPVIDsTestModel mirrors portPVIDsDataSourceModel so the test decodes
// through the same tfsdk path production uses.
type portPVIDsTestModel struct {
	PVIDs types.List `tfsdk:"pvids"`
}

// portPVIDEntry mirrors one nested object of the pvids list.
type portPVIDEntry struct {
	PortID types.Int64 `tfsdk:"port_id"`
	PVID   types.Int64 `tfsdk:"pvid"`
}

// portPVIDsNullState builds the data source's schema-derived state with all
// attributes null, so Read has a well-formed State.Set target.
func portPVIDsNullState(t *testing.T, target datasource.DataSource) tfsdk.State {
	t.Helper()

	schemaResponse := datasource.SchemaResponse{}
	target.Schema(context.Background(), datasource.SchemaRequest{}, &schemaResponse)
	if schemaResponse.Diagnostics.HasError() {
		t.Fatalf("Schema() diagnostics: %v", schemaResponse.Diagnostics)
	}

	objectTypes := make(map[string]tftypes.Type, len(schemaResponse.Schema.Attributes))
	for name, attribute := range schemaResponse.Schema.Attributes {
		if _, ok := attribute.(datasourceschema.ListNestedAttribute); !ok {
			t.Fatalf("unsupported attribute type for attribute %s", name)
		}
		objectTypes[name] = tftypes.List{ElementType: tftypes.Object{AttributeTypes: map[string]tftypes.Type{
			"port_id": tftypes.Number,
			"pvid":    tftypes.Number,
		}}}
	}
	objectType := tftypes.Object{AttributeTypes: objectTypes}

	attrs := make(map[string]tftypes.Value, len(objectTypes))
	for name, attrType := range objectTypes {
		attrs[name] = tftypes.NewValue(attrType, nil)
	}

	return tfsdk.State{Schema: schemaResponse.Schema, Raw: tftypes.NewValue(objectType, attrs)}
}

// configureTestDataSource mirrors the production wiring: the provider data
// carries the client and the data source reads it during Configure.
func configureTestDataSource(t *testing.T, target datasource.DataSource, cli client.Client) {
	t.Helper()

	configurable, ok := target.(datasource.DataSourceWithConfigure)
	if !ok {
		t.Fatal("test-only Configure helper requires a DataSourceWithConfigure")
	}
	response := &datasource.ConfigureResponse{}
	configurable.Configure(context.Background(),
		datasource.ConfigureRequest{ProviderData: &providerdata.Data{SwitchClient: cli}}, response)
	if response.Diagnostics.HasError() {
		t.Fatalf("Configure() diagnostics: %v", response.Diagnostics)
	}
}

// hasErrorWithSummary reports whether the diagnostics contain an error with
// the given summary.
func hasErrorWithSummary(diags diag.Diagnostics, summary string) bool {
	for _, d := range diags {
		if d.Severity() == diag.SeverityError && d.Summary() == summary {
			return true
		}
	}
	return false
}

func TestPortPVIDsReadMapsSnapshotPVIDsToState(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.SetPVIDs([]model.PortPVID{
		{PortID: 1, PVID: 101},
		{PortID: 2, PVID: 202},
		{PortID: 3, PVID: 303},
	})

	pvidsDataSource := NewPortPVIDsDataSource()
	configureTestDataSource(t, pvidsDataSource, fake)

	// The source ignores the request state; Read rebinds to the snapshot.
	response := &datasource.ReadResponse{State: portPVIDsNullState(t, pvidsDataSource)}
	pvidsDataSource.Read(ctx, datasource.ReadRequest{}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics: %v", response.Diagnostics)
	}

	var read portPVIDsTestModel
	if diags := response.State.Get(ctx, &read); diags.HasError() {
		t.Fatalf("State.Get() diagnostics: %v", diags)
	}

	var entries []portPVIDEntry
	if diags := read.PVIDs.ElementsAs(ctx, &entries, false); diags.HasError() {
		t.Fatalf("PVIDs.ElementsAs() diagnostics: %v", diags)
	}
	if len(entries) != 3 {
		t.Fatalf("len(pvids) = %d, want 3", len(entries))
	}
	want := []struct{ portID, pvid int64 }{{1, 101}, {2, 202}, {3, 303}}
	for i, entry := range entries {
		if got := entry.PortID.ValueInt64(); got != want[i].portID {
			t.Errorf("pvids[%d].port_id = %d, want %d", i, got, want[i].portID)
		}
		if got := entry.PVID.ValueInt64(); got != want[i].pvid {
			t.Errorf("pvids[%d].pvid = %d, want %d", i, got, want[i].pvid)
		}
	}
}

func TestPortPVIDsReadFailsOnSnapshotError(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.FailSnapshot(errors.New("switch unreachable"))

	pvidsDataSource := NewPortPVIDsDataSource()
	configureTestDataSource(t, pvidsDataSource, fake)

	blank := portPVIDsNullState(t, pvidsDataSource)
	response := &datasource.ReadResponse{State: blank}
	pvidsDataSource.Read(ctx, datasource.ReadRequest{}, response)

	if !hasErrorWithSummary(response.Diagnostics, "Unable to read port PVID inventory") {
		t.Errorf("Read() diagnostics = %v, want an %q error", response.Diagnostics, "Unable to read port PVID inventory")
	}
	if !response.State.Raw.Equal(blank.Raw) {
		t.Errorf("Read() overwrote state on failure: got %v, want unset", response.State.Raw)
	}
}
