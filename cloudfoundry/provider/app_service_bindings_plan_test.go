package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/require"
)

func TestAppServiceBindingsPlanDoesNotReplaceApp(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		previous map[string]string
		desired  map[string]string
	}{
		{name: "add binding", previous: map[string]string{"first": "{}"}, desired: map[string]string{"first": "{}", "second": "{}"}},
		{name: "remove binding", previous: map[string]string{"first": "{}", "second": "{}"}, desired: map[string]string{"first": "{}"}},
		{name: "remove last binding", previous: map[string]string{"first": "{}"}, desired: map[string]string{}},
		{name: "change parameters", previous: map[string]string{"autoscaler": "{}"}, desired: map[string]string{"autoscaler": "{\"instance_min_count\":3}"}},
		{name: "omit bindings", previous: map[string]string{"first": "{}"}, desired: nil},
	}
	for _, strategy := range []string{"none", "rolling", "blue-green"} {
		for _, tc := range cases {
			t.Run(strategy+"/"+tc.name, func(t *testing.T) {
				server := providerserver.NewProtocol6(New("test", nil)())()
				schema, err := server.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
				require.NoError(t, err)
				requireAppBindingProtocolNoErrors(t, schema.Diagnostics)
				valueType := schema.ResourceSchemas["cloudfoundry_app"].ValueType()
				before := testAppBindingProtocolValue(t, valueType, tc.previous, strategy, true)
				config := testAppBindingProtocolValue(t, valueType, tc.desired, strategy, false)
				proposedBindings := tc.desired
				if proposedBindings == nil {
					proposedBindings = tc.previous
				}
				proposed := testAppBindingProtocolValue(t, valueType, proposedBindings, strategy, true)

				validation, err := server.ValidateResourceConfig(t.Context(), &tfprotov6.ValidateResourceConfigRequest{
					TypeName: "cloudfoundry_app", Config: &config,
				})
				require.NoError(t, err)
				requireAppBindingProtocolNoErrors(t, validation.Diagnostics)

				plan, err := server.PlanResourceChange(t.Context(), &tfprotov6.PlanResourceChangeRequest{
					TypeName: "cloudfoundry_app", Config: &config, PriorState: &before, ProposedNewState: &proposed,
				})
				require.NoError(t, err)
				requireAppBindingProtocolNoErrors(t, plan.Diagnostics)
				require.Empty(t, plan.RequiresReplace)
			})
		}
	}
}

func testAppBindingProtocolValue(t *testing.T, valueType tftypes.Type, bindings map[string]string, strategy string, state bool) tfprotov6.DynamicValue {
	t.Helper()
	objectType, ok := valueType.(tftypes.Object)
	require.True(t, ok)
	attributes := map[string]tftypes.Value{}
	for name, attrType := range objectType.AttributeTypes {
		attributes[name] = tftypes.NewValue(attrType, nil)
	}
	for name, value := range map[string]string{"name": "example-app", "space_name": "example-space", "org_name": "example-org", "strategy": strategy, "docker_image": "example/image:1"} {
		attributes[name] = tftypes.NewValue(tftypes.String, value)
	}
	if state {
		attributes["id"] = tftypes.NewValue(tftypes.String, "example-app-guid")
	}
	if bindings != nil {
		setType, ok := objectType.AttributeTypes["service_bindings"].(tftypes.Set)
		require.True(t, ok)
		values := []tftypes.Value{}
		for name, params := range bindings {
			values = append(values, tftypes.NewValue(setType.ElementType, map[string]tftypes.Value{
				"service_instance": tftypes.NewValue(tftypes.String, name),
				"params":           tftypes.NewValue(tftypes.String, params),
			}))
		}
		attributes["service_bindings"] = tftypes.NewValue(setType, values)
	}
	value, err := tfprotov6.NewDynamicValue(valueType, tftypes.NewValue(valueType, attributes))
	require.NoError(t, err)
	return value
}

func requireAppBindingProtocolNoErrors(t *testing.T, diagnostics []*tfprotov6.Diagnostic) {
	t.Helper()
	for _, diagnostic := range diagnostics {
		require.NotEqual(t, tfprotov6.DiagnosticSeverityError, diagnostic.Severity, "%s: %s", diagnostic.Summary, diagnostic.Detail)
	}
}
