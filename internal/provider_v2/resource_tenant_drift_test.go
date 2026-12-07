package provider_v2

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// The API omits null fields and echoes back everything that is set, verified
// against a live 2.0 instance. So a key missing from a read means the value is
// genuinely unset, and every optional field has to clear rather than leave the
// prior value in state -- otherwise a setting cleared outside Terraform never
// shows up as drift.
func TestBodyToTenantModelClearsFieldsAbsentFromTheResponse(t *testing.T) {
	populated := func() *tenantModel {
		return &tenantModel{
			Id:                       types.StringValue("t1"),
			TenantId:                 types.StringValue("t1"),
			Name:                     types.StringValue("t1"),
			StorageType:              types.StringValue("s3"),
			StorageConfiguration:     types.MapValueMust(types.StringType, map[string]attr.Value{"k": types.StringValue("v")}),
			SecretType:               types.StringValue("jdbc"),
			SecretReadOnly:           types.BoolValue(true),
			SecretConfiguration:      types.MapValueMust(types.StringType, map[string]attr.Value{"k": types.StringValue("v")}),
			RequireExistingNamespace: types.BoolValue(true),
			OutputsInInternalStorage: types.BoolValue(true),
			Concurrency:              []concurrency{{Limit: types.Int64Value(5), Behavior: types.StringValue("QUEUE")}},
			Quotas:                   []quota{{Duration: types.StringValue("PT1H"), Limit: types.Int64Value(9), Behavior: types.StringValue("FAIL")}},
		}
	}

	m := populated()
	// a response carrying only the identity: everything else was cleared server-side
	bodyToTenantModel(context.Background(), map[string]interface{}{"id": "t1", "name": "t1"}, m)

	if !m.StorageType.IsNull() {
		t.Errorf("storage_type should clear, got %v", m.StorageType)
	}
	if !m.SecretType.IsNull() {
		t.Errorf("secret_type should clear, got %v", m.SecretType)
	}
	if !m.SecretReadOnly.IsNull() {
		t.Errorf("secret_read_only should clear, got %v", m.SecretReadOnly)
	}
	if !m.RequireExistingNamespace.IsNull() {
		t.Errorf("require_existing_namespace should clear, got %v", m.RequireExistingNamespace)
	}
	if !m.OutputsInInternalStorage.IsNull() {
		t.Errorf("outputs_in_internal_storage should clear, got %v", m.OutputsInInternalStorage)
	}
	if len(m.Concurrency) != 0 {
		t.Errorf("concurrency should clear, got %#v", m.Concurrency)
	}
	if len(m.Quotas) != 0 {
		t.Errorf("quotas should clear, got %#v", m.Quotas)
	}
}

// The API stopped returning the credential maps, so a response without them has
// to keep the configured values; clearing them would fail every apply with an
// inconsistent result and show a diff on every plan.
func TestBodyToTenantModelKeepsCredentialMapsAbsentFromTheResponse(t *testing.T) {
	storage := types.MapValueMust(types.StringType, map[string]attr.Value{"accessKey": types.StringValue("a")})
	secret := types.MapValueMust(types.StringType, map[string]attr.Value{"token": types.StringValue("s")})
	m := &tenantModel{StorageConfiguration: storage, SecretConfiguration: secret}

	bodyToTenantModel(context.Background(), map[string]interface{}{"id": "t1", "name": "t1"}, m)

	if !m.StorageConfiguration.Equal(storage) {
		t.Errorf("storage_configuration should keep the configured value, got %v", m.StorageConfiguration)
	}
	if !m.SecretConfiguration.Equal(secret) {
		t.Errorf("secret_configuration should keep the configured value, got %v", m.SecretConfiguration)
	}

	bodyToTenantModel(context.Background(), map[string]interface{}{
		"id":                   "t1",
		"storageConfiguration": map[string]interface{}{"accessKey": "b"},
	}, m)

	if got := m.StorageConfiguration.Elements()["accessKey"]; !got.Equal(types.StringValue("b")) {
		t.Errorf("a returned storage_configuration should still be read, got %v", got)
	}
}

// A concurrency object with neither field set would put nulls into two Required
// attributes and fail the apply with an opaque type error.
func TestConcurrencyFromBodyIgnoresAnEmptyObject(t *testing.T) {
	if got := concurrencyFromBody(map[string]interface{}{"concurrency": map[string]interface{}{}}); got != nil {
		t.Errorf("an empty concurrency object should read as unset, got %#v", got)
	}
}
