package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// VCR-based tests — requires live CF recording (TEST_FORCE_REC=true).
// ConfigPlanChecks on step 2 verifies no RequiresReplace regression.
// ---------------------------------------------------------------------------

func TestAppResource_ServiceBindings(t *testing.T) {
	t.Parallel()
	resourceName := "cloudfoundry_app.app"

	t.Run("happy path - add service binding without app replace", func(t *testing.T) {
		cfg := getCFHomeConf()
		rec := cfg.SetupVCR(t, "fixtures/resource_app_service_binding_add")
		defer stopQuietly(rec)
		resource.Test(t, resource.TestCase{
			IsUnitTest:               true,
			ProtoV6ProviderFactories: getProviders(rec.GetDefaultClient()),
			Steps: []resource.TestStep{
				{
					Config: hclProvider(nil) + `
resource "cloudfoundry_app" "app" {
  name       = "tf-test-svc-binding"
  space_name = "tf-space-1"
  org_name   = "PerformanceTeamBLR"
  path       = "../../assets/cf-sample-app-nodejs.zip"
  memory     = "256M"
  instances  = 1
  strategy   = "rolling"
  no_route   = true
  service_bindings = [
    { service_instance = "xsuaa-tf" }
  ]
}
`,
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(resourceName, "name", "tf-test-svc-binding"),
						resource.TestCheckResourceAttrSet(resourceName, "id"),
						resource.TestCheckResourceAttr(resourceName, "service_bindings.#", "1"),
					),
				},
				{
					// Add a second binding — plan must show Update, never DestroyBeforeCreate.
					Config: hclProvider(nil) + `
resource "cloudfoundry_app" "app" {
  name       = "tf-test-svc-binding"
  space_name = "tf-space-1"
  org_name   = "PerformanceTeamBLR"
  path       = "../../assets/cf-sample-app-nodejs.zip"
  memory     = "256M"
  instances  = 1
  strategy   = "rolling"
  no_route   = true
  service_bindings = [
    { service_instance = "xsuaa-tf" },
    { service_instance = "destination-tf" }
  ]
}
`,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(resourceName, plancheck.ResourceActionUpdate),
						},
					},
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(resourceName, "name", "tf-test-svc-binding"),
						resource.TestCheckResourceAttr(resourceName, "service_bindings.#", "2"),
					),
				},
			},
		})
	})

	t.Run("happy path - remove service binding without app replace", func(t *testing.T) {
		cfg := getCFHomeConf()
		rec := cfg.SetupVCR(t, "fixtures/resource_app_service_binding_remove")
		defer stopQuietly(rec)
		resource.Test(t, resource.TestCase{
			IsUnitTest:               true,
			ProtoV6ProviderFactories: getProviders(rec.GetDefaultClient()),
			Steps: []resource.TestStep{
				{
					Config: hclProvider(nil) + `
resource "cloudfoundry_app" "app" {
  name       = "tf-test-svc-binding-rm"
  space_name = "tf-space-1"
  org_name   = "PerformanceTeamBLR"
  path       = "../../assets/cf-sample-app-nodejs.zip"
  memory     = "256M"
  instances  = 1
  strategy   = "rolling"
  no_route   = true
  service_bindings = [
    { service_instance = "xsuaa-tf" },
    { service_instance = "destination-tf" }
  ]
}
`,
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(resourceName, "name", "tf-test-svc-binding-rm"),
						resource.TestCheckResourceAttrSet(resourceName, "id"),
						resource.TestCheckResourceAttr(resourceName, "service_bindings.#", "2"),
					),
				},
				{
					// Remove one binding — plan must show Update, never DestroyBeforeCreate.
					Config: hclProvider(nil) + `
resource "cloudfoundry_app" "app" {
  name       = "tf-test-svc-binding-rm"
  space_name = "tf-space-1"
  org_name   = "PerformanceTeamBLR"
  path       = "../../assets/cf-sample-app-nodejs.zip"
  memory     = "256M"
  instances  = 1
  strategy   = "rolling"
  no_route   = true
  service_bindings = [
    { service_instance = "xsuaa-tf" }
  ]
}
`,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(resourceName, plancheck.ResourceActionUpdate),
						},
					},
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(resourceName, "name", "tf-test-svc-binding-rm"),
						resource.TestCheckResourceAttr(resourceName, "service_bindings.#", "1"),
					),
				},
			},
		})
	})

	t.Run("happy path - change binding params without app replace", func(t *testing.T) {
		cfg := getCFHomeConf()
		rec := cfg.SetupVCR(t, "fixtures/resource_app_service_binding_params")
		defer stopQuietly(rec)
		resource.Test(t, resource.TestCase{
			IsUnitTest:               true,
			ProtoV6ProviderFactories: getProviders(rec.GetDefaultClient()),
			Steps: []resource.TestStep{
				{
					Config: hclProvider(nil) + `
resource "cloudfoundry_app" "app" {
  name       = "tf-test-svc-binding-params"
  space_name = "tf-space-1"
  org_name   = "PerformanceTeamBLR"
  path       = "../../assets/cf-sample-app-nodejs.zip"
  memory     = "256M"
  instances  = 1
  strategy   = "rolling"
  no_route   = true
  service_bindings = [
    { service_instance = "xsuaa-tf", params = jsonencode({}) }
  ]
}
`,
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(resourceName, "name", "tf-test-svc-binding-params"),
						resource.TestCheckResourceAttrSet(resourceName, "id"),
						resource.TestCheckResourceAttr(resourceName, "service_bindings.#", "1"),
					),
				},
				{
					// Change params on the same binding — plan must show Update, never DestroyBeforeCreate.
					Config: hclProvider(nil) + `
resource "cloudfoundry_app" "app" {
  name       = "tf-test-svc-binding-params"
  space_name = "tf-space-1"
  org_name   = "PerformanceTeamBLR"
  path       = "../../assets/cf-sample-app-nodejs.zip"
  memory     = "256M"
  instances  = 1
  strategy   = "rolling"
  no_route   = true
  service_bindings = [
    {
      service_instance = "xsuaa-tf"
      params = jsonencode({ xsappname = "updated-app" })
    }
  ]
}
`,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(resourceName, plancheck.ResourceActionUpdate),
						},
					},
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(resourceName, "name", "tf-test-svc-binding-params"),
						resource.TestCheckResourceAttr(resourceName, "service_bindings.#", "1"),
					),
				},
			},
		})
	})
}

// ---------------------------------------------------------------------------
// Unit tests for onlyServiceBindingsChanged — no VCR needed.
// ---------------------------------------------------------------------------

func TestOnlyServiceBindingsChanged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	makeBindingsSet := func(t *testing.T, pairs ...string) types.Set {
		t.Helper()
		bindings := make([]ServiceBinding, 0, len(pairs)/2)
		for i := 0; i < len(pairs); i += 2 {
			bindings = append(bindings, ServiceBinding{
				ServiceInstance: types.StringValue(pairs[i]),
				Params:          jsontypes.NewNormalizedValue(pairs[i+1]),
			})
		}
		set, diags := types.SetValueFrom(ctx, serviceBindingObjType, bindings)
		require.False(t, diags.HasError())
		return set
	}

	base := AppType{
		Name:        types.StringValue("app"),
		Space:       types.StringValue("space"),
		Org:         types.StringValue("org"),
		Strategy:    types.StringValue("none"),
		Buildpacks:  types.ListNull(types.StringType),
		Routes:      types.SetNull(routeObjType),
		Environment: types.MapNull(types.StringType),
		Labels:      types.MapNull(types.StringType),
		Annotations: types.MapNull(types.StringType),
	}
	withBindings := func(a AppType, set types.Set) AppType { a.ServiceBindings = set; return a }

	t.Run("returns true when only service_bindings differ", func(t *testing.T) {
		prev := withBindings(base, makeBindingsSet(t, "svc-a", "{}"))
		des := withBindings(base, makeBindingsSet(t, "svc-a", "{}", "svc-b", "{}"))
		require.True(t, onlyServiceBindingsChanged(ctx, des, prev))
	})

	t.Run("returns false when service_bindings are equal", func(t *testing.T) {
		set := makeBindingsSet(t, "svc-a", "{}")
		prev := withBindings(base, set)
		des := withBindings(base, set)
		require.False(t, onlyServiceBindingsChanged(ctx, des, prev))
	})

	t.Run("returns false when service_bindings and another field both changed", func(t *testing.T) {
		prev := withBindings(base, makeBindingsSet(t, "svc-a", "{}"))
		des := withBindings(base, makeBindingsSet(t, "svc-a", "{}", "svc-b", "{}"))
		des.Memory = types.StringValue("512M")
		require.False(t, onlyServiceBindingsChanged(ctx, des, prev))
	})

	t.Run("returns false when only a non-binding field changed", func(t *testing.T) {
		set := makeBindingsSet(t, "svc-a", "{}")
		prev := withBindings(base, set)
		des := withBindings(base, set)
		des.Instances = types.Int64Value(3)
		require.False(t, onlyServiceBindingsChanged(ctx, des, prev))
	})
}

// ---------------------------------------------------------------------------
// Unit tests for paramsSemanticEqual — no VCR needed.
// ---------------------------------------------------------------------------

func TestParamsSemanticEqual(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("null equals empty object", func(t *testing.T) {
		equal, diags := paramsSemanticEqual(ctx, jsontypes.NewNormalizedNull(), jsontypes.NewNormalizedValue("{}"))
		require.False(t, diags.HasError())
		require.True(t, equal)
	})

	t.Run("both null are equal", func(t *testing.T) {
		equal, diags := paramsSemanticEqual(ctx, jsontypes.NewNormalizedNull(), jsontypes.NewNormalizedNull())
		require.False(t, diags.HasError())
		require.True(t, equal)
	})

	t.Run("reordered keys are semantically equal", func(t *testing.T) {
		equal, diags := paramsSemanticEqual(ctx,
			jsontypes.NewNormalizedValue(`{"b":2,"a":1}`),
			jsontypes.NewNormalizedValue(`{"a":1,"b":2}`),
		)
		require.False(t, diags.HasError())
		require.True(t, equal)
	})

	t.Run("different values are not equal", func(t *testing.T) {
		equal, diags := paramsSemanticEqual(ctx,
			jsontypes.NewNormalizedValue(`{"instance_min_count":1}`),
			jsontypes.NewNormalizedValue(`{"instance_min_count":3}`),
		)
		require.False(t, diags.HasError())
		require.False(t, equal)
	})

	t.Run("empty object equals empty object", func(t *testing.T) {
		equal, diags := paramsSemanticEqual(ctx, jsontypes.NewNormalizedValue("{}"), jsontypes.NewNormalizedValue("{}"))
		require.False(t, diags.HasError())
		require.True(t, equal)
	})
}
