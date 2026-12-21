package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestBindingImportNamespace(t *testing.T) {
	tests := []struct {
		name      string
		apiField  string
		namespace string
	}{
		{"namespace", `,"namespace":"my.ns"`, "my.ns"},
		{"null", `,"namespace":null`, ""},
		{"omitted", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"id":"binding","type":"USER","user":{"id":"user"},"role":{"id":"role"}%s}`, tt.apiField)
			}))
			defer server.Close()
			tenant := "main"
			client, err := NewClient(server.URL, 10, nil, nil, nil, nil, nil, &tenant)
			if err != nil {
				t.Fatal(err)
			}

			resource := resourceBinding()
			state, diags := resource.RefreshWithoutUpgrade(context.Background(), &terraform.InstanceState{ID: "binding"}, client)
			if diags.HasError() {
				t.Fatal(diags)
			}
			if got := state.Attributes["namespace"]; got != tt.namespace {
				t.Errorf("imported namespace = %q, want %q", got, tt.namespace)
			}

			config := terraform.NewResourceConfigRaw(map[string]interface{}{"type": "USER", "external_id": "user", "role_id": "role", "namespace": tt.namespace})
			diff, err := resource.Diff(context.Background(), state, config, client)
			if err != nil {
				t.Fatal(err)
			}
			if !diff.Empty() {
				t.Errorf("unexpected diff after import (requires replacement: %t): %v", diff.RequiresNew(), diff)
			}
		})
	}
}

func TestAccBinding(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccResourceBinding("GROUP", "admin", "admin_main", "namespace = \"io.kestra.terraform.data\"", "new"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(
						"kestra_binding.new", "type", "GROUP",
					),
					resource.TestCheckResourceAttr(
						"kestra_binding.new", "external_id", "admin",
					),
					resource.TestCheckResourceAttr(
						"kestra_binding.new", "role_id", "admin_main",
					),
					resource.TestCheckResourceAttr(
						"kestra_binding.new", "namespace", "io.kestra.terraform.data",
					),
				),
			},
			{
				Config: testAccResourceBinding("USER", "john", "launcher_main", "", "new"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(
						"kestra_binding.new", "type", "USER",
					),
					resource.TestCheckResourceAttr(
						"kestra_binding.new", "external_id", "john",
					),
					resource.TestCheckResourceAttr(
						"kestra_binding.new", "role_id", "launcher_main",
					),
				),
			},
			{
				ResourceName:            "kestra_binding.new",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"namespace"},
			},
		},
	})
}

func testAccResourceBinding(resourceType, externalId, roleId, namespace, id string) string {
	return fmt.Sprintf(
		`
        resource "kestra_binding" "%s" {
            type = "%s"
            external_id = "%s"
			role_id = "%s"
			%s
        }`,
		id,
		resourceType,
		externalId,
		roleId,
		namespace,
	)

}
