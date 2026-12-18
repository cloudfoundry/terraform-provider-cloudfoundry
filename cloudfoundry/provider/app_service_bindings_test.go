package provider

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	cfv3client "github.com/cloudfoundry/go-cfclient/v3/client"
	cfconfig "github.com/cloudfoundry/go-cfclient/v3/config"
	cfv3operation "github.com/cloudfoundry/go-cfclient/v3/operation"
	cfv3resource "github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/require"
)

func testAppBindings(t *testing.T, params map[string]string) types.Set {
	t.Helper()
	values := []ServiceBinding{}
	for name, value := range params {
		values = append(values, ServiceBinding{
			ServiceInstance: types.StringValue(name),
			Params:          jsontypes.NewNormalizedValue(value),
		})
	}
	bindings, diags := types.SetValueFrom(t.Context(), serviceBindingObjType, values)
	require.False(t, diags.HasError(), diags)
	return bindings
}

func TestAppServiceBindingChanges(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		previous map[string]string
		desired  map[string]string
		changed  bool
		remove   map[string]bool
	}{
		{name: "unchanged", previous: map[string]string{"first": "{}"}, desired: map[string]string{"first": "{}"}},
		{name: "add", previous: map[string]string{"first": "{}"}, desired: map[string]string{"first": "{}", "second": "{}"}, changed: true},
		{name: "remove", previous: map[string]string{"first": "{}", "second": "{}"}, desired: map[string]string{"first": "{}"}, changed: true, remove: map[string]bool{"second": true}},
		{name: "remove all", previous: map[string]string{"first": "{}"}, desired: map[string]string{}, changed: true, remove: map[string]bool{"first": true}},
		{name: "replace service", previous: map[string]string{"first": "{}"}, desired: map[string]string{"second": "{}"}, changed: true, remove: map[string]bool{"first": true}},
		{name: "change params", previous: map[string]string{"first": "{}"}, desired: map[string]string{"first": "{\"instance_min_count\":3}"}, changed: true, remove: map[string]bool{"first": true}},
		{name: "JSON key order", previous: map[string]string{"first": "{\"a\":1,\"b\":2}"}, desired: map[string]string{"first": "{ \"b\": 2, \"a\": 1 }"}},
		{name: "numeric representation", previous: map[string]string{"first": "{\"a\":1}"}, desired: map[string]string{"first": "{\"a\":1.0}"}, changed: true, remove: map[string]bool{"first": true}},
		{name: "large numbers", previous: map[string]string{"first": "{\"a\":9007199254740992}"}, desired: map[string]string{"first": "{\"a\":9007199254740993}"}, changed: true, remove: map[string]bool{"first": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changed, remove, err := appServiceBindingChanges(t.Context(), testAppBindings(t, tc.previous), testAppBindings(t, tc.desired))
			require.NoError(t, err)
			require.Equal(t, tc.changed, changed)
			if tc.remove == nil {
				require.Empty(t, remove)
			} else {
				require.Equal(t, tc.remove, remove)
			}
		})
	}
}

func TestAppServiceBindingChangesOmittedOrUnknown(t *testing.T) {
	t.Parallel()
	previous := testAppBindings(t, map[string]string{"first": "{}"})
	for _, desired := range []types.Set{types.SetNull(serviceBindingObjType), types.SetUnknown(serviceBindingObjType)} {
		changed, remove, err := appServiceBindingChanges(t.Context(), previous, desired)
		require.NoError(t, err)
		require.False(t, changed)
		require.Empty(t, remove)
	}
	changed, remove, err := appServiceBindingChanges(t.Context(), types.SetNull(serviceBindingObjType), previous)
	require.NoError(t, err)
	require.True(t, changed)
	require.Empty(t, remove)
}

func TestAppServiceBindingParamsNullAndInvalid(t *testing.T) {
	t.Parallel()
	equal, err := appServiceBindingParamsEqual(t.Context(), jsontypes.NewNormalizedNull(), jsontypes.NewNormalizedValue("{}"))
	require.NoError(t, err)
	require.True(t, equal)
	equal, err = appServiceBindingParamsEqual(t.Context(), jsontypes.NewNormalizedValue("{}"), jsontypes.NewNormalizedNull())
	require.NoError(t, err)
	require.True(t, equal)
	for _, params := range []jsontypes.Normalized{jsontypes.NewNormalizedUnknown(), jsontypes.NewNormalizedValue("invalid")} {
		_, err := appServiceBindingParamsEqual(t.Context(), params, jsontypes.NewNormalizedValue("{}"))
		require.Error(t, err)
	}
}

func TestAppServiceBindingsRejectDuplicateNames(t *testing.T) {
	t.Parallel()
	bindings, diags := types.SetValueFrom(t.Context(), serviceBindingObjType, []ServiceBinding{
		{ServiceInstance: types.StringValue("first"), Params: jsontypes.NewNormalizedValue("{}")},
		{ServiceInstance: types.StringValue("first"), Params: jsontypes.NewNormalizedValue("{\"a\":1}")},
	})
	require.False(t, diags.HasError(), diags)
	_, err := appServiceBindingsByName(t.Context(), bindings)
	require.ErrorContains(t, err, "specified more than once")
}

func TestPrepareAppServiceBindingsUpdate(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		strategy  string
		state     string
		stopped   bool
		desired   map[string]string
		mode      string
		expected  []string
		wantError string
	}{
		{name: "unchanged", strategy: "rolling", state: "STARTED", desired: map[string]string{"first": "{}"}},
		{name: "add rolling", strategy: "rolling", state: "STARTED", desired: map[string]string{"first": "{}", "second": "{}"}, expected: []string{"GET /v3/apps/app-guid"}},
		{name: "remove rolling", strategy: "rolling", state: "STARTED", desired: map[string]string{}, expected: []string{"GET /v3/apps/app-guid", "GET /v3/service_credential_bindings", "DELETE /v3/service_credential_bindings/binding-guid"}},
		{name: "change params none", strategy: "none", state: "STARTED", desired: map[string]string{"first": "{\"instance_min_count\":3}"}, expected: []string{"GET /v3/service_credential_bindings", "DELETE /v3/service_credential_bindings/binding-guid"}},
		{name: "remove running blue-green", strategy: "blue-green", state: "STARTED", desired: map[string]string{}, expected: []string{"GET /v3/apps/app-guid"}},
		{name: "change params running blue-green", strategy: "blue-green", state: "STARTED", desired: map[string]string{"first": "{\"instance_min_count\":3}"}, expected: []string{"GET /v3/apps/app-guid"}},
		{name: "remove stopped blue-green", strategy: "blue-green", state: "STOPPED", desired: map[string]string{}, expected: []string{"GET /v3/apps/app-guid", "GET /v3/service_credential_bindings", "DELETE /v3/service_credential_bindings/binding-guid"}},
		{name: "stop and remove rolling", strategy: "rolling", state: "STARTED", stopped: true, desired: map[string]string{}, expected: []string{"GET /v3/apps/app-guid", "POST /v3/apps/app-guid/actions/stop", "GET /v3/service_credential_bindings", "DELETE /v3/service_credential_bindings/binding-guid"}},
		{name: "stop and add blue-green", strategy: "blue-green", state: "STARTED", stopped: true, desired: map[string]string{"first": "{}", "second": "{}"}, expected: []string{"GET /v3/apps/app-guid", "POST /v3/apps/app-guid/actions/stop"}},
		{name: "async delete", strategy: "none", state: "STARTED", desired: map[string]string{}, mode: "async", expected: []string{"GET /v3/service_credential_bindings", "DELETE /v3/service_credential_bindings/binding-guid", "GET /v3/jobs/delete-job"}},
		{name: "app read fails", strategy: "blue-green", state: "STARTED", desired: map[string]string{}, mode: "app-failure", expected: []string{"GET /v3/apps/app-guid"}, wantError: "unable to read app"},
		{name: "requested stop fails", strategy: "rolling", state: "STARTED", stopped: true, desired: map[string]string{}, mode: "stop-failure", expected: []string{"GET /v3/apps/app-guid", "POST /v3/apps/app-guid/actions/stop"}, wantError: "unable to stop app"},
		{name: "listing fails", strategy: "none", state: "STARTED", desired: map[string]string{}, mode: "list-failure", expected: []string{"GET /v3/service_credential_bindings"}, wantError: "unable to list"},
		{name: "deletion fails", strategy: "none", state: "STARTED", desired: map[string]string{}, mode: "delete-failure", expected: []string{"GET /v3/service_credential_bindings", "DELETE /v3/service_credential_bindings/binding-guid"}, wantError: "unable to delete binding"},
		{name: "missing included instance", strategy: "none", state: "STARTED", desired: map[string]string{}, mode: "missing-instance", expected: []string{"GET /v3/service_credential_bindings"}, wantError: "unable to identify"},
		{name: "missing relationship", strategy: "none", state: "STARTED", desired: map[string]string{}, mode: "missing-relationship", expected: []string{"GET /v3/service_credential_bindings"}, wantError: "has no service instance"},
		{name: "async deletion fails", strategy: "none", state: "STARTED", desired: map[string]string{}, mode: "job-failure", expected: []string{"GET /v3/service_credential_bindings", "DELETE /v3/service_credential_bindings/binding-guid", "GET /v3/jobs/delete-job"}, wantError: "unable to complete binding deletion"},
		{name: "service key is not deleted", strategy: "none", state: "STARTED", desired: map[string]string{}, mode: "key", expected: []string{"GET /v3/service_credential_bindings"}},
		{name: "retained binding is not deleted", strategy: "none", state: "STARTED", desired: map[string]string{"second": "{}"}, mode: "two-bindings", expected: []string{"GET /v3/service_credential_bindings", "DELETE /v3/service_credential_bindings/binding-guid"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requests := []string{}
			var mu sync.Mutex
			app := &cfv3resource.App{State: tc.state, Resource: cfv3resource.Resource{GUID: "app-guid"}}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				requests = append(requests, req.Method+" "+req.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				write := func(value any) {
					if err := json.NewEncoder(w).Encode(value); err != nil {
						t.Error(err)
					}
				}
				switch req.Method + " " + req.URL.Path {
				case "GET /v3/apps/app-guid":
					if tc.mode == "app-failure" {
						w.WriteHeader(http.StatusBadRequest)
						write(map[string]any{"errors": []any{map[string]any{"code": 10008, "title": "CF-UnprocessableEntity", "detail": "example failure"}}})
						return
					}
					write(app)
				case "POST /v3/apps/app-guid/actions/stop":
					if tc.mode == "stop-failure" {
						w.WriteHeader(http.StatusBadRequest)
						write(map[string]any{"errors": []any{map[string]any{"code": 10008, "title": "CF-UnprocessableEntity", "detail": "example failure"}}})
						return
					}
					app.State = "STOPPED"
					write(app)
				case "GET /v3/service_credential_bindings":
					require.Equal(t, "app-guid", req.URL.Query().Get("app_guids"))
					require.Equal(t, "service_instance", req.URL.Query().Get("include"))
					if tc.mode == "list-failure" {
						w.WriteHeader(http.StatusBadRequest)
						write(map[string]any{"errors": []any{map[string]any{"code": 10008, "title": "CF-UnprocessableEntity", "detail": "example failure"}}})
						return
					}
					binding := cfv3resource.NewServiceCredentialBindingCreateApp("service-guid", "app-guid")
					if tc.mode == "missing-relationship" {
						binding.Relationships.ServiceInstance = nil
					}
					bindingType := "app"
					if tc.mode == "key" {
						bindingType = "key"
					}
					instances := []*cfv3resource.ServiceInstance{{Name: "first", Resource: cfv3resource.Resource{GUID: "service-guid"}}}
					if tc.mode == "missing-instance" {
						instances = nil
					}
					bindings := []*cfv3resource.ServiceCredentialBinding{{Type: bindingType, Relationships: binding.Relationships, Resource: cfv3resource.Resource{GUID: "binding-guid"}}}
					if tc.mode == "two-bindings" {
						second := cfv3resource.NewServiceCredentialBindingCreateApp("second-service-guid", "app-guid")
						bindings = append(bindings, &cfv3resource.ServiceCredentialBinding{Type: "app", Relationships: second.Relationships, Resource: cfv3resource.Resource{GUID: "second-binding-guid"}})
						instances = append(instances, &cfv3resource.ServiceInstance{Name: "second", Resource: cfv3resource.Resource{GUID: "second-service-guid"}})
					}
					write(map[string]any{
						"pagination": map[string]any{"total_results": len(bindings), "total_pages": 1, "next": nil},
						"resources":  bindings,
						"included":   map[string]any{"service_instances": instances},
					})
				case "DELETE /v3/service_credential_bindings/binding-guid":
					switch tc.mode {
					case "delete-failure":
						w.WriteHeader(http.StatusBadRequest)
						write(map[string]any{"errors": []any{map[string]any{"code": 10008, "title": "CF-UnprocessableEntity", "detail": "example failure"}}})
					case "async", "job-failure":
						w.Header().Set("Location", "/v3/jobs/delete-job")
						w.WriteHeader(http.StatusAccepted)
					default:
						w.WriteHeader(http.StatusNoContent)
					}
				case "GET /v3/jobs/delete-job":
					if tc.mode == "job-failure" {
						write(map[string]any{"guid": "delete-job", "state": "FAILED", "operation": "service_credential_binding.delete", "errors": []any{map[string]any{"code": 10008, "title": "CF-UnprocessableEntity", "detail": "example failure"}}})
						return
					}
					write(map[string]any{"guid": "delete-job", "state": "COMPLETE", "operation": "service_credential_binding.delete"})
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(server.Close)
			token := base64.RawURLEncoding.EncodeToString([]byte("{\"alg\":\"none\"}")) + "." + base64.RawURLEncoding.EncodeToString([]byte("{\"exp\":9999999999}")) + ".example"
			config, err := cfconfig.New(server.URL, cfconfig.Token(token, ""), cfconfig.AuthTokenURL(server.URL+"/login", server.URL+"/uaa"))
			require.NoError(t, err)
			client, err := cfv3client.New(config)
			require.NoError(t, err)
			r := &appResource{cfClient: client}
			previous := AppType{ID: types.StringValue("app-guid"), ServiceBindings: testAppBindings(t, map[string]string{"first": "{}"})}
			desired := AppType{Strategy: types.StringValue(tc.strategy), Stopped: types.BoolValue(tc.stopped), ServiceBindings: testAppBindings(t, tc.desired)}
			err = r.prepareServiceBindingsUpdate(t.Context(), previous, desired)
			if tc.wantError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantError)
			}
			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, tc.expected, nilIfEmpty(requests))
			for _, request := range requests {
				require.False(t, strings.HasPrefix(request, "DELETE /v3/apps/"), "service binding updates must not delete apps")
			}
		})
	}
}

func nilIfEmpty(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	return values
}

func TestMapAppServiceBindingsEmpty(t *testing.T) {
	t.Parallel()
	for _, services := range []*cfv3operation.AppManifestServices{nil, {}} {
		state, diags := mapAppValuesToType(t.Context(), &cfv3operation.AppManifest{Name: "example", Services: services}, &cfv3resource.App{Metadata: &cfv3resource.Metadata{}}, &AppType{ServiceBindings: testAppBindings(t, map[string]string{})}, &cfv3resource.AppFeature{})
		require.False(t, diags.HasError(), fmt.Sprint(diags))
		require.False(t, state.ServiceBindings.IsNull())
		require.Empty(t, state.ServiceBindings.Elements())
	}
}

func TestAppServiceBindingManifestUsesDesiredBindings(t *testing.T) {
	t.Parallel()
	for _, bindings := range []map[string]string{{"autoscaler": "{\"instance_min_count\":3}"}, {}} {
		app := AppType{
			Name:            types.StringValue("example"),
			ServiceBindings: testAppBindings(t, bindings),
			Buildpacks:      types.ListNull(types.StringType),
			Routes:          types.SetNull(routeObjType),
			Environment:     types.MapNull(types.StringType),
			Labels:          types.MapNull(types.StringType),
			Annotations:     types.MapNull(types.StringType),
		}
		manifest, diags := app.mapAppTypeToValues(t.Context())
		require.False(t, diags.HasError(), diags)
		require.NotNil(t, manifest.Services)
		require.Len(t, *manifest.Services, len(bindings))
		if len(bindings) != 0 {
			require.Equal(t, "autoscaler", (*manifest.Services)[0].Name)
			require.Equal(t, float64(3), (*manifest.Services)[0].Parameters["instance_min_count"])
		}
	}
}
