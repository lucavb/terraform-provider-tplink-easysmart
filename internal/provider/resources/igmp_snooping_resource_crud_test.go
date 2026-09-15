package resources

// CRUD-level unit tests for the singleton IGMP snooping resource on the fake
// client seam. Pinned bug classes: (1) Read drift mapping from the binary
// config backup (live-poke-proven bytes 0x83e/0x83f) and failed-backup
// behavior, (2) Create happy path with exactly one recorded
// UpdateIGMPSnooping, (3) ImportState: id-locked singleton with a nonnumeric
// sentinel id, (4) no domain validation beyond the nil-client check (the
// two booleans have no invalid domain).

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/testutil/fakeclient"
)

func TestIGMPSnoopingReadMapsConfigBackupToState(t *testing.T) {
	ctx := context.Background()

	// The drift read now serves from the unified read seam: the fake's
	// Snapshot returns a reader over the same canned models, which here
	// mirror exactly what a parsed backup contains for the IGMP toggle
	// bytes (state on, suppression off).
	fake := fakeclient.New()
	fake.SetIGMPSnooping(model.IGMPSnooping{ID: "igmp_snooping", Enabled: true, ReportMessageSuppression: false})

	igmpResource := NewIGMPSnoopingResource()
	configureTestResource(t, igmpResource, fake)

	// Read ignores the prior state entirely and rebinds to the backup.
	response := &resource.ReadResponse{State: crudNullState(t, igmpResource)}
	igmpResource.Read(ctx, resource.ReadRequest{State: crudNullState(t, igmpResource)}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics: %v", response.Diagnostics)
	}

	var refreshed igmpSnoopingResourceModel
	crudDecode(t, ctx, response.State, &refreshed)
	if refreshed.ID.ValueString() != igmpSnoopingID {
		t.Errorf("id = %q, want singleton id %q", refreshed.ID.ValueString(), igmpSnoopingID)
	}
	if !refreshed.Enabled.ValueBool() {
		t.Errorf("enabled = false, want drifted true from cfg.IGMPEnabled")
	}
	if refreshed.ReportMessageSuppression.ValueBool() {
		t.Errorf("report_message_suppression = true, want drifted false from cfg.IGMPSuppression")
	}

	// Failure path: surface the snapshot error, keep state untouched.
	failingResource := NewIGMPSnoopingResource()
	failingFake := fakeclient.New()
	failingFake.FailSnapshot(errors.New("switch unreachable"))
	configureTestResource(t, failingResource, failingFake)

	blank := crudNullState(t, igmpResource)
	failureResponse := &resource.ReadResponse{State: blank}
	failingResource.Read(ctx, resource.ReadRequest{State: blank}, failureResponse)

	if !hasErrorWithSummary(failureResponse.Diagnostics, "Unable to read config backup") {
		t.Fatalf("Read() diagnostics = %v, want an %q error", failureResponse.Diagnostics, "Unable to read config backup")
	}
	if !failureResponse.State.Raw.Equal(blank.Raw) {
		t.Errorf("Read() overwrote state on failure: got %v, want unchanged", failureResponse.State.Raw)
	}
}

func TestIGMPSnoopingCreateRecordsOneUpdateIGMPSnooping(t *testing.T) {
	ctx := context.Background()

	fake := fakeclient.New()
	fake.SetIGMPSnooping(model.IGMPSnooping{ID: "igmp_snooping", Enabled: true, ReportMessageSuppression: false})

	igmpResource := NewIGMPSnoopingResource()
	configureTestResource(t, igmpResource, fake)

	response := &resource.CreateResponse{State: crudNullState(t, igmpResource)}
	igmpResource.Create(ctx, resource.CreateRequest{
		Plan: crudPlan(t, igmpResource, map[string]tftypesValue{
			"enabled":                    attrBool(true),
			"report_message_suppression": attrBool(false),
		}),
	}, response)

	if response.Diagnostics.HasError() {
		t.Fatalf("Create() diagnostics: %v", response.Diagnostics)
	}

	writes := fake.Writes()
	if len(writes) != 1 || writes[0].Method != fakeclient.MethodUpdateIGMPSnooping {
		t.Fatalf("recorded writes = %+v, want exactly one UpdateIGMPSnooping", writes)
	}
	if writes[0].Args[0] != true || writes[0].Args[1] != false {
		t.Errorf("UpdateIGMPSnooping args = %+v, want (true, false)", writes[0].Args)
	}

	var created igmpSnoopingResourceModel
	crudDecode(t, ctx, response.State, &created)
	if created.ID.ValueString() != igmpSnoopingID || !created.Enabled.ValueBool() || created.ReportMessageSuppression.ValueBool() {
		t.Errorf("created state = %+v, want id/enabled/suppression refreshed from GetIGMPSnooping", created)
	}
}

func TestIGMPSnoopingImportState(t *testing.T) {
	ctx := context.Background()

	igmpResource := NewIGMPSnoopingResource().(resource.ResourceWithImportState)
	configureTestResource(t, igmpResource, fakeclient.New())

	tests := []struct {
		name       string
		importID   string
		wantErrors []string
		wantID     *string
	}{
		{name: "valid sentinel id", importID: igmpSnoopingID, wantID: strPtr(igmpSnoopingID)},
		{name: "wrong id rejected", importID: "bogus", wantErrors: []string{"Invalid import identifier", igmpSnoopingID, fmt.Sprintf("got %q", "bogus")}},
		{name: "numeric id rejected", importID: "0", wantErrors: []string{"Invalid import identifier", igmpSnoopingID, fmt.Sprintf("got %q", "0")}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := &resource.ImportStateResponse{State: crudNullState(t, igmpResource)}
			igmpResource.ImportState(ctx, resource.ImportStateRequest{ID: test.importID}, response)

			for _, fragment := range test.wantErrors {
				if !hasErrorIncluding(response.Diagnostics, fragment) {
					t.Errorf("ImportState(%q) diagnostics = %v, want an error containing %q",
						test.importID, response.Diagnostics, fragment)
				}
			}

			var imported igmpSnoopingResourceModel
			crudDecode(t, ctx, response.State, &imported)
			if test.wantID != nil {
				if response.Diagnostics.HasError() {
					t.Fatalf("ImportState(%q) diagnostics: %v", test.importID, response.Diagnostics)
				}
				if got := imported.ID.ValueString(); got != *test.wantID {
					t.Errorf("id = %q, want %q", got, *test.wantID)
				}
				return
			}
			// Rejected imports must set nothing.
			if !imported.ID.IsNull() {
				t.Errorf("id = %q, want null after a rejected import", imported.ID.ValueString())
			}
		})
	}
}
