package resources

// Schema-driven scaffolding for the fakeclient-driven CRUD unit tests. It
// derives tftypes object types, plan/state raw values, null objects, and
// response-state decodes from each resource's real Schema(), so per-resource
// test files only supply attribute value maps. It also hosts the generic
// diagnostic/id helper pair shared by all *_crud_test.go files in this
// package.

import (
	"context"
	"math/big"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/providerdata"
)

// tftypesValue aliases the raw attribute value type used in the
// crudPlan/crudState attribute maps below.
type tftypesValue = tftypes.Value

// ---- attribute value constructors --------------------------------------------

func attrString(value string) tftypes.Value { return tftypes.NewValue(tftypes.String, value) }
func attrNumber(value int64) tftypes.Value {
	return tftypes.NewValue(tftypes.Number, big.NewFloat(float64(value)))
}
func attrBool(value bool) tftypes.Value { return tftypes.NewValue(tftypes.Bool, value) }

func attrInt64Set(values ...int64) tftypes.Value {
	setType := tftypes.Set{ElementType: tftypes.Number}
	elements := make([]tftypes.Value, 0, len(values))
	for _, value := range values {
		elements = append(elements, tftypes.NewValue(tftypes.Number, big.NewFloat(float64(value))))
	}
	return tftypes.NewValue(setType, elements)
}

func attrStringSet(values ...string) tftypes.Value {
	setType := tftypes.Set{ElementType: tftypes.String}
	elements := make([]tftypes.Value, 0, len(values))
	for _, value := range values {
		elements = append(elements, tftypes.NewValue(tftypes.String, value))
	}
	return tftypes.NewValue(setType, elements)
}

// ---- schema-derived raw values -------------------------------------------------

func crudSchema(t *testing.T, target resource.Resource) resourceschema.Schema {
	t.Helper()

	schemaResponse := resource.SchemaResponse{}
	target.Schema(context.Background(), resource.SchemaRequest{}, &schemaResponse)
	return schemaResponse.Schema
}

func crudObjectTypes(schema resourceschema.Schema) tftypes.Object {
	attributeTypes := make(map[string]tftypes.Type, len(schema.Attributes))
	for name, attribute := range schema.Attributes {
		attributeTypes[name] = crudTypeOf(name, attribute)
	}
	return tftypes.Object{AttributeTypes: attributeTypes}
}

func crudTypeOf(name string, attribute resourceschema.Attribute) tftypes.Type {
	switch typed := attribute.(type) {
	case resourceschema.Int64Attribute:
		return tftypes.Number
	case resourceschema.StringAttribute:
		return tftypes.String
	case resourceschema.BoolAttribute:
		return tftypes.Bool
	case resourceschema.SetAttribute:
		switch {
		case types.Int64Type.Equal(typed.ElementType):
			return tftypes.Set{ElementType: tftypes.Number}
		case types.StringType.Equal(typed.ElementType):
			return tftypes.Set{ElementType: tftypes.String}
		default:
			panic("crud scaffolding: unsupported set element type for attribute " + name)
		}
	default:
		panic("crud scaffolding: unsupported attribute type for attribute " + name)
	}
}

// crudRaw builds the resource's full-object raw value from per-attribute
// values; attributes absent from the map become null. The object type is
// derived from the resource's real schema.
func crudRaw(schema resourceschema.Schema, values map[string]tftypes.Value) tftypes.Value {
	objectTypes := crudObjectTypes(schema)
	attrs := make(map[string]tftypes.Value, len(objectTypes.AttributeTypes))
	for name, attrType := range objectTypes.AttributeTypes {
		if value, ok := values[name]; ok {
			attrs[name] = value
			continue
		}
		attrs[name] = tftypes.NewValue(attrType, nil)
	}
	return tftypes.NewValue(objectTypes, attrs)
}

func crudPlan(t *testing.T, target resource.Resource, values map[string]tftypes.Value) tfsdk.Plan {
	t.Helper()
	schema := crudSchema(t, target)
	return tfsdk.Plan{Schema: schema, Raw: crudRaw(schema, values)}
}

func crudNullState(t *testing.T, target resource.Resource) tfsdk.State {
	t.Helper()
	schema := crudSchema(t, target)
	return tfsdk.State{Schema: schema, Raw: crudRaw(schema, nil)}
}

func crudState(t *testing.T, target resource.Resource, values map[string]tftypes.Value) tfsdk.State {
	t.Helper()
	schema := crudSchema(t, target)
	return tfsdk.State{Schema: schema, Raw: crudRaw(schema, values)}
}

// crudDecode decodes a built state into a resource model pointer, so tests
// assert through the same decode path production uses.
func crudDecode(t *testing.T, ctx context.Context, state tfsdk.State, target any) {
	t.Helper()
	if diags := state.Get(ctx, target); diags.HasError() {
		t.Fatalf("State.Get() diagnostics: %v", diags)
	}
}

// configureTestResource mirrors the production wiring: the provider data
// carries the client and each resource reads it during Configure.
func configureTestResource(t *testing.T, target resource.Resource, cli client.Client) {
	t.Helper()

	configurable, ok := target.(resource.ResourceWithConfigure)
	if !ok {
		t.Fatal("test-only Configure helper requires a ResourceWithConfigure")
	}
	response := &resource.ConfigureResponse{}
	configurable.Configure(context.Background(),
		resource.ConfigureRequest{ProviderData: &providerdata.Data{SwitchClient: cli}}, response)
	if response.Diagnostics.HasError() {
		t.Fatalf("Configure() diagnostics: %v", response.Diagnostics)
	}
}

// ---- shared diagnostic/id helpers ----------------------------------------------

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

// hasErrorIncluding reports whether the diagnostics contain an error whose
// summary or detail includes the given fragment.
func hasErrorIncluding(diags diag.Diagnostics, fragment string) bool {
	for _, d := range diags {
		if d.Severity() == diag.SeverityError &&
			(strings.Contains(d.Summary(), fragment) || strings.Contains(d.Detail(), fragment)) {
			return true
		}
	}
	return false
}

func strPtr(value string) *string { return &value }
func int64Ptr(value int64) *int64 { return &value }
