package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// The identity 0.1.3 stored — {project_id, kind, external_project_id} — is
// carried over empty, and the next read fills in the id. A connection deleted
// in the tracker meanwhile reads as gone, like any other — not as "Missing
// Resource Identity After Read", which would stop every plan of the stack.
func TestAnOldConnectionIdentityIsUpgraded(t *testing.T) {
	t.Run("the connection is there", func(t *testing.T) {
		fake, server := newFakeAPI(t)
		fake.integrations["integration-0001"] = map[string]any{
			"id": "integration-0001", "project_id": "project-0001", "kind": "gitlab",
			"base_url": "https://gitlab.com", "external_project_id": "acme/app", "is_active": true, "account": "",
		}
		identity := readUpgraded(t, server.URL, "integration-0001", false)
		if got := identity.String(); got != `tftypes.Object["id":tftypes.String]<"id":tftypes.String<"integration-0001">>` {
			t.Fatalf("identity after the read: %s", got)
		}
	})
	t.Run("the connection was deleted", func(t *testing.T) {
		_, server := newFakeAPI(t)
		readUpgraded(t, server.URL, "integration-that-was-deleted", true)
	})
}

// readUpgraded upgrades a version 0 identity and reads the connection `id`
// with it, as a plan does after a provider upgrade; it returns the identity
// the read left.
func readUpgraded(t *testing.T, url, id string, gone bool) tftypes.Value {
	t.Helper()
	ctx := context.Background()
	ps, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := ps.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	dynamic := func(typ tftypes.Type, value map[string]tftypes.Value) *tfprotov6.DynamicValue {
		t.Helper()
		v, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, value))
		if err != nil {
			t.Fatal(err)
		}
		return &v
	}
	providerType := schemas.Provider.ValueType()
	configured, err := ps.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{
		Config: dynamic(providerType, map[string]tftypes.Value{
			"url":     tftypes.NewValue(tftypes.String, url),
			"api_key": tftypes.NewValue(tftypes.String, "test-key"),
		}),
	})
	if err != nil || len(configured.Diagnostics) > 0 {
		t.Fatalf("configure: %v %v", err, configured.Diagnostics)
	}

	// The identity 0.1.3 stored, upgraded.
	upgraded, err := ps.UpgradeResourceIdentity(ctx, &tfprotov6.UpgradeResourceIdentityRequest{
		TypeName: "nuclock_integration",
		Version:  0,
		RawIdentity: &tfprotov6.RawState{
			JSON: []byte(`{"project_id":"project-0001","kind":"gitlab","external_project_id":"acme/app"}`),
		},
	})
	if err != nil || len(upgraded.Diagnostics) > 0 {
		t.Fatalf("upgrade: %v %v", err, upgraded.Diagnostics)
	}
	identityType := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"id": tftypes.String}}
	if empty, err := upgraded.UpgradedIdentity.IdentityData.Unmarshal(identityType); err != nil || empty.IsNull() || !empty.IsFullyNull() {
		t.Fatalf("upgraded identity %s (%v), want one with every attribute null", empty, err)
	}

	stateType := schemas.ResourceSchemas["nuclock_integration"].ValueType().(tftypes.Object)
	values := map[string]tftypes.Value{}
	for name, typ := range stateType.AttributeTypes {
		values[name] = tftypes.NewValue(typ, nil)
	}
	values["id"] = tftypes.NewValue(tftypes.String, id)
	read, err := ps.ReadResource(ctx, &tfprotov6.ReadResourceRequest{
		TypeName:        "nuclock_integration",
		CurrentState:    dynamic(stateType, values),
		CurrentIdentity: upgraded.UpgradedIdentity,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range read.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("read: %s: %s", d.Summary, d.Detail)
		}
	}
	state, err := read.NewState.Unmarshal(stateType)
	if err != nil {
		t.Fatal(err)
	}
	if state.IsNull() != gone {
		t.Fatalf("state after the read: %s", state)
	}
	identity, err := read.NewIdentity.IdentityData.Unmarshal(identityType)
	if err != nil {
		t.Fatal(err)
	}
	return identity
}
