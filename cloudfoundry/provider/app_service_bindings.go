package provider

import (
	"context"
	"fmt"

	cfv3client "github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func appServiceBindingsByName(ctx context.Context, bindings types.Set) (map[string]ServiceBinding, error) {
	values := []ServiceBinding{}
	if diags := bindings.ElementsAs(ctx, &values, false); diags.HasError() {
		return nil, fmt.Errorf("unable to decode service bindings")
	}
	byName := make(map[string]ServiceBinding, len(values))
	for _, binding := range values {
		if binding.ServiceInstance.IsNull() || binding.ServiceInstance.IsUnknown() {
			return nil, fmt.Errorf("service instance names must be known when applying bindings")
		}
		name := binding.ServiceInstance.ValueString()
		if _, exists := byName[name]; exists {
			return nil, fmt.Errorf("service instance %q is specified more than once", name)
		}
		byName[name] = binding
	}
	return byName, nil
}

func appServiceBindingParamsEqual(ctx context.Context, previous, desired jsontypes.Normalized) (bool, error) {
	if previous.IsUnknown() || desired.IsUnknown() {
		return false, fmt.Errorf("service binding parameters must be known when applying bindings")
	}
	if previous.IsNull() {
		previous = jsontypes.NewNormalizedValue("{}")
	}
	if desired.IsNull() {
		desired = jsontypes.NewNormalizedValue("{}")
	}
	equal, diags := previous.StringSemanticEquals(ctx, desired)
	if diags.HasError() {
		return false, fmt.Errorf("invalid service binding parameters")
	}
	return equal, nil
}

func appServiceBindingChanges(ctx context.Context, previous, desired types.Set) (bool, map[string]bool, error) {
	if desired.IsNull() || desired.IsUnknown() || previous.IsUnknown() {
		return false, nil, nil
	}
	previousBindings, err := appServiceBindingsByName(ctx, previous)
	if err != nil {
		return false, nil, err
	}
	desiredBindings, err := appServiceBindingsByName(ctx, desired)
	if err != nil {
		return false, nil, err
	}
	changed := len(previousBindings) != len(desiredBindings)
	remove := map[string]bool{}
	for name, binding := range previousBindings {
		desiredBinding, exists := desiredBindings[name]
		if !exists {
			changed = true
			remove[name] = true
			continue
		}
		equal, err := appServiceBindingParamsEqual(ctx, binding.Params, desiredBinding.Params)
		if err != nil {
			return false, nil, fmt.Errorf("service instance %q: %w", name, err)
		}
		if !equal {
			changed = true
			remove[name] = true
		}
	}
	for name := range desiredBindings {
		if _, exists := previousBindings[name]; !exists {
			changed = true
		}
	}
	return changed, remove, nil
}

func (r *appResource) prepareServiceBindingsUpdate(ctx context.Context, previous, desired AppType) error {
	changed, remove, err := appServiceBindingChanges(ctx, previous.ServiceBindings, desired.ServiceBindings)
	if err != nil || !changed {
		return err
	}

	strategy := desired.Strategy.ValueString()
	if strategy == "blue-green" || strategy == "rolling" {
		app, err := r.cfClient.Applications.Get(ctx, previous.ID.ValueString())
		if err != nil {
			return fmt.Errorf("unable to read app before updating service bindings: %w", err)
		}
		if app.State == "STARTED" {
			if strategy == "blue-green" && !desired.Stopped.ValueBool() {
				return nil
			}
			if desired.Stopped.ValueBool() {
				if _, err := r.cfClient.Applications.Stop(ctx, app.GUID); err != nil {
					return fmt.Errorf("unable to stop app before updating service bindings: %w", err)
				}
			}
		}
	}

	if len(remove) == 0 {
		return nil
	}
	opts := cfv3client.NewServiceCredentialBindingListOptions()
	opts.AppGUIDs.EqualTo(previous.ID.ValueString())
	bindings, instances, err := r.cfClient.ServiceCredentialBindings.ListIncludeServiceInstancesAll(ctx, opts)
	if err != nil {
		return fmt.Errorf("unable to list app service bindings: %w", err)
	}
	instanceNames := make(map[string]string, len(instances))
	for _, instance := range instances {
		instanceNames[instance.GUID] = instance.Name
	}
	for _, binding := range bindings {
		if binding.Type != "app" {
			continue
		}
		instance := binding.Relationships.ServiceInstance
		if instance == nil || instance.Data == nil {
			return fmt.Errorf("service binding %q has no service instance", binding.GUID)
		}
		name, exists := instanceNames[instance.Data.GUID]
		if !exists {
			return fmt.Errorf("unable to identify the service instance for binding %q", binding.GUID)
		}
		if !remove[name] {
			continue
		}
		jobID, err := r.cfClient.ServiceCredentialBindings.Delete(ctx, binding.GUID)
		if err != nil {
			return fmt.Errorf("unable to delete binding for service instance %q: %w", name, err)
		}
		if jobID != "" {
			if err := pollJob(ctx, *r.cfClient, jobID, defaultTimeout); err != nil {
				return fmt.Errorf("unable to complete binding deletion for service instance %q: %w", name, err)
			}
		}
	}
	return nil
}
