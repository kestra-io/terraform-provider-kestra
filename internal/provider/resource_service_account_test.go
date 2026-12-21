package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestServiceAccountRefreshInstanceOwner(t *testing.T) {
	tests := []struct {
		name       string
		priorOwner string
		apiOwner   bool
		configured bool
	}{
		{"import", "", true, true},
		{"promoted", "false", true, false},
		{"demoted", "true", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"id":"sa","name":"sa","instanceOwner":%t,"groups":[]}`, tt.apiOwner)
			}))
			defer server.Close()
			tenant := "main"
			client, err := NewClient(server.URL, 10, nil, nil, nil, nil, nil, &tenant)
			if err != nil {
				t.Fatal(err)
			}

			resource := resourceServiceAccount()
			state := &terraform.InstanceState{ID: "sa"}
			if tt.priorOwner != "" {
				state.Attributes = map[string]string{"name": "sa", "super_admin": tt.priorOwner}
			}
			state, diags := resource.RefreshWithoutUpgrade(context.Background(), state, client)
			if diags.HasError() {
				t.Fatal(diags)
			}
			if got := state.Attributes["super_admin"]; got != strconv.FormatBool(tt.apiOwner) {
				t.Errorf("refreshed super_admin = %q, want %t", got, tt.apiOwner)
			}

			config := terraform.NewResourceConfigRaw(map[string]interface{}{"name": "sa", "super_admin": tt.configured})
			diff, err := resource.Diff(context.Background(), state, config, client)
			if err != nil {
				t.Fatal(err)
			}
			if tt.apiOwner == tt.configured {
				if !diff.Empty() {
					t.Errorf("unexpected diff after import: %v", diff)
				}
			} else if diff.Empty() || diff.Attributes["super_admin"] == nil {
				t.Error("expected super_admin drift in plan")
			} else if change := diff.Attributes["super_admin"]; change.Old != strconv.FormatBool(tt.apiOwner) || change.New != strconv.FormatBool(tt.configured) || diff.RequiresNew() {
				t.Errorf("unexpected super_admin diff: %v", change)
			}
		})
	}
}

func TestServiceAccountWriteInstanceOwner(t *testing.T) {
	tests := []struct {
		name       string
		priorOwner string
		want       bool
	}{
		{"create_owner", "", true},
		{"create_non_owner", "", false},
		{"grant", "false", true},
		{"revoke", "true", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			method, path := "POST", "/api/v1/main/service-accounts"
			state := &terraform.InstanceState{}
			if tt.priorOwner != "" {
				method, path = "PUT", path+"/sa"
				state = &terraform.InstanceState{ID: "sa", Attributes: map[string]string{"name": "sa", "super_admin": tt.priorOwner, "groups.#": "0"}}
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != method || r.URL.Path != path {
					t.Errorf("request = %s %s, want %s %s", r.Method, r.URL.Path, method, path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var body map[string]interface{}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if got := body["instanceOwner"]; got != tt.want {
					t.Errorf("request instanceOwner = %v, want %t", got, tt.want)
				}
				if _, ok := body["superAdmin"]; ok {
					t.Error("request contains obsolete superAdmin field")
				}
				fmt.Fprintf(w, `{"id":"sa","name":"sa","instanceOwner":%t,"groups":[]}`, tt.want)
			}))
			defer server.Close()
			tenant := "main"
			client, err := NewClient(server.URL, 10, nil, nil, nil, nil, nil, &tenant)
			if err != nil {
				t.Fatal(err)
			}

			resource := resourceServiceAccount()
			config := terraform.NewResourceConfigRaw(map[string]interface{}{"name": "sa", "super_admin": tt.want})
			diff, err := resource.Diff(context.Background(), state, config, client)
			if err != nil {
				t.Fatal(err)
			}
			if diff.Empty() {
				t.Fatal("expected a diff")
			}
			state, diags := resource.Apply(context.Background(), state, diff, client)
			if diags.HasError() {
				t.Fatal(diags)
			}
			if got := requests.Load(); got != 1 {
				t.Fatalf("got %d requests, want one %s %s", got, method, path)
			}
			if got := state.Attributes["super_admin"]; got != strconv.FormatBool(tt.want) {
				t.Errorf("applied super_admin = %q, want %t", got, tt.want)
			}
		})
	}
}

func TestAccServiceAccount(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: providerFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccResourceServiceAccount(
					"sa-1",
					"groups { id = kestra_group.group1.id }",
				),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(
						"kestra_service_account.new", "name", "sa-1",
					),
					resource.TestCheckResourceAttr(
						"kestra_service_account.new", "description", "Test description",
					),
					resource.TestMatchResourceAttr(
						"kestra_service_account.new", "groups.0.id", regexp.MustCompile(".*"),
					),
				),
			},
			{
				Config: testAccResourceServiceAccount(
					"sa-2",
					"groups { id = kestra_group.group1.id }",
				),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(
						"kestra_service_account.new", "name", "sa-2",
					),
					resource.TestCheckResourceAttr(
						"kestra_service_account.new", "description", "Test description",
					),
					resource.TestMatchResourceAttr(
						"kestra_service_account.new", "groups.0.id", regexp.MustCompile(".*"),
					),
				),
			},
			{
				ResourceName:      "kestra_service_account.new",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func testAccResourceServiceAccount(name, group string) string {
	return fmt.Sprintf(
		`
        resource "kestra_role" "new" {
            name = "my user role"
			resources {
			    type = "FLOW"
			    actions = ["VIEW", "LIST", "UPDATE"]
			}
        }

        resource "kestra_group" "group1" {
            name = "group 1"
        }

        resource "kestra_service_account" "new" {
            name = "%s"
			description = "Test description"
			%s
        }`,
		name,
		group,
	)
}
