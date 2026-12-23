package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestApiTokenLifecycle(t *testing.T) {
	tenant := "main"
	for _, tt := range []struct {
		name       string
		resource   *schema.Resource
		ownerField string
		path       string
	}{
		{"user", resourceUserApiToken(), "user_id", "/api/v1/users/owner/api-tokens"},
		{"service_account", resourceServiceAccountApiToken(), "service_account_id", "/api/v1/main/service-accounts/owner/api-tokens"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			config := func() map[string]interface{} {
				return map[string]interface{}{
					tt.ownerField: "owner",
					"name":        "test-token",
					"description": "original",
					"max_age":     "PT1H",
					"extended":    false,
				}
			}
			data := func(t *testing.T) *schema.ResourceData {
				d := schema.TestResourceDataRaw(t, tt.resource.Schema, config())
				d.SetId("token")
				if err := d.Set("full_token", "secret"); err != nil {
					t.Fatal(err)
				}
				return d
			}
			client := func(t *testing.T, method, path string, status int, body string) *Client {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != method || r.URL.Path != path {
						t.Errorf("request = %s %s, want %s %s", r.Method, r.URL.Path, method, path)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					w.WriteHeader(status)
					fmt.Fprint(w, body)
				}))
				t.Cleanup(server.Close)
				return &Client{HTTPClient: server.Client(), Url: server.URL, TenantId: &tenant}
			}

			for field, value := range map[string]interface{}{
				tt.ownerField: "other-owner",
				"name":        "new-token",
				"description": "changed",
				"max_age":     "PT2H",
				"extended":    true,
			} {
				t.Run("replace/"+field, func(t *testing.T) {
					cfg := config()
					cfg[field] = value
					diff, err := tt.resource.Diff(ctx, data(t).State(), terraform.NewResourceConfigRaw(cfg), nil)
					if err != nil {
						t.Fatal(err)
					}
					if diff == nil || !diff.RequiresNew() {
						t.Errorf("changing %s must require replacement", field)
					}
				})
			}

			const tokenList = `{"total":2,"results":[{"id":"other","name":"other-token"},{"id":"token","name":"test-token","description":"server description","extended":true,"expired":false,"iat":"2026-12-21T00:00:00Z","exp":"2026-12-21T02:00:00Z"}]}`
			t.Run("read existing", func(t *testing.T) {
				d := data(t)
				c := client(t, "GET", tt.path, http.StatusOK, tokenList)
				if diags := tt.resource.ReadContext(ctx, d, c); len(diags) != 0 {
					t.Fatal(diags)
				}
				for key, want := range map[string]interface{}{
					"name": "test-token", "description": "server description", "extended": true,
					"max_age": "PT1H", "full_token": "secret",
				} {
					if got := d.Get(key); got != want {
						t.Errorf("%s = %v, want %v", key, got, want)
					}
				}
				if d.Id() != "token" {
					t.Errorf("id = %q, want token", d.Id())
				}
			})

			t.Run("read partial metadata", func(t *testing.T) {
				d := data(t)
				if err := d.Set("extended", true); err != nil {
					t.Fatal(err)
				}
				c := client(t, "GET", tt.path, http.StatusOK, `{"results":[{"id":"token","description":"changed"}]}`)
				if diags := tt.resource.ReadContext(ctx, d, c); diags.HasError() {
					t.Fatal(diags)
				}
				for key, want := range map[string]interface{}{"name": "test-token", "description": "changed", "extended": true} {
					if got := d.Get(key); got != want {
						t.Errorf("%s = %v, want %v", key, got, want)
					}
				}
			})

			t.Run("read expired", func(t *testing.T) {
				cfg := config()
				state := data(t).State()
				c := client(t, "GET", tt.path, http.StatusOK, `{"total":1,"results":[{"id":"token","name":"test-token","description":"original","extended":false,"expired":true}]}`)
				state, diags := tt.resource.RefreshWithoutUpgrade(ctx, state, c)
				if state == nil || state.ID != "token" {
					t.Fatalf("expired token must stay in the state, got %v", state)
				}
				if len(diags) != 1 || diags[0].Severity != diag.Warning || !strings.Contains(diags[0].Detail, "-replace") {
					t.Errorf("diagnostics = %v, want one warning that mentions -replace", diags)
				}
				if diff, err := tt.resource.Diff(ctx, state, terraform.NewResourceConfigRaw(cfg), nil); err != nil || (diff != nil && !diff.Empty()) {
					t.Errorf("plan for expired token = %v, %v, want no changes", diff, err)
				}
			})

			for _, tc := range []struct {
				name    string
				status  int
				body    string
				wantID  string
				wantErr bool
			}{
				{"revoked", http.StatusOK, `{"total":1,"results":[{"id":"other"}]}`, "", false},
				{"empty list", http.StatusOK, `{"total":0,"results":[]}`, "", false},
				{"owner missing", http.StatusNotFound, "", "", false},
				{"forbidden", http.StatusForbidden, "", "token", true},
				{"invalid response", http.StatusOK, `{}`, "token", true},
				{"empty token id", http.StatusOK, `{"results":[{"id":""}]}`, "token", true},
				{"incomplete list", http.StatusOK, `{"total":1,"results":[]}`, "token", true},
			} {
				t.Run("read/"+tc.name, func(t *testing.T) {
					d := data(t)
					c := client(t, "GET", tt.path, tc.status, tc.body)
					if diags := tt.resource.ReadContext(ctx, d, c); diags.HasError() != tc.wantErr {
						t.Errorf("diagnostics = %v, want error %v", diags, tc.wantErr)
					}
					if d.Id() != tc.wantID {
						t.Errorf("id = %q, want %q", d.Id(), tc.wantID)
					}
				})
			}

			t.Run("import", func(t *testing.T) {
				d := tt.resource.TestResourceData()
				d.SetId("owner/token")
				c := client(t, "GET", tt.path, http.StatusOK, tokenList)
				states, err := tt.resource.Importer.StateContext(ctx, d, c)
				if err != nil || len(states) != 1 {
					t.Fatalf("import = %v, %v", states, err)
				}
				if got := states[0].Get(tt.ownerField); got != "owner" || states[0].Id() != "token" {
					t.Fatalf("imported owner = %q, id = %q, want owner/token", got, states[0].Id())
				}
				state, diags := tt.resource.RefreshWithoutUpgrade(ctx, states[0].State(), c)
				if diags.HasError() || state == nil {
					t.Fatalf("refresh imported token = %v, %v", state, diags)
				}
				if got := state.Attributes["description"]; got != "server description" {
					t.Errorf("imported description = %q, want server description", got)
				}
				for _, key := range []string{"max_age", "full_token"} {
					if got := state.Attributes[key]; got != "" {
						t.Errorf("imported %s = %q, want empty", key, got)
					}
				}

				cfg := config()
				cfg["description"] = "server description"
				cfg["extended"] = true
				delete(cfg, "max_age")
				importConfig := terraform.NewResourceConfigRaw(cfg)
				if diags := tt.resource.Validate(importConfig); diags.HasError() {
					t.Errorf("configuration for imported token: %v", diags)
				}
				if diff, err := tt.resource.Diff(ctx, state, importConfig, nil); err != nil || (diff != nil && !diff.Empty()) {
					t.Errorf("plan after import = %v, %v, want no changes", diff, err)
				}
				if _, err := tt.resource.Diff(ctx, nil, importConfig, nil); err == nil {
					t.Error("creation without max_age must fail")
				}
				cfg["description"] = "changed"
				if _, err := tt.resource.Diff(ctx, state, terraform.NewResourceConfigRaw(cfg), nil); err == nil {
					t.Error("replacement without max_age must fail")
				}
				cfg["description"] = "server description"
				cfg["max_age"] = "PT2H"
				if diff, err := tt.resource.Diff(ctx, state, terraform.NewResourceConfigRaw(cfg), nil); err != nil || diff == nil || !diff.RequiresNew() {
					t.Errorf("configuring imported max_age = %v, %v, want replacement", diff, err)
				}

				c = client(t, "GET", tt.path, http.StatusOK, `{"total":0,"results":[]}`)
				if state, diags := tt.resource.RefreshWithoutUpgrade(ctx, states[0].State(), c); state != nil || diags.HasError() {
					t.Errorf("refresh of missing imported token = %v, %v, want no state", state, diags)
				}
			})

			t.Run("legacy import without owner", func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					t.Errorf("unexpected request without owner: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}))
				t.Cleanup(server.Close)
				c := &Client{HTTPClient: server.Client(), Url: server.URL, TenantId: &tenant}
				d := tt.resource.TestResourceData()
				d.SetId("token")
				diags := tt.resource.ReadContext(ctx, d, c)
				if !diags.HasError() || d.Id() != "token" {
					t.Fatalf("read without owner: id = %q, diagnostics = %v", d.Id(), diags)
				}
				// Terraform refuses to import to an address that is still in the state.
				if !strings.Contains(diags[0].Summary, "terraform state rm") {
					t.Errorf("read without owner: %q must mention terraform state rm", diags[0].Summary)
				}
				if diags := tt.resource.DeleteContext(ctx, d, c); !diags.HasError() || d.Id() != "token" {
					t.Errorf("delete without owner: id = %q, diagnostics = %v", d.Id(), diags)
				}
			})

			for _, field := range []string{tt.ownerField, "max_age"} {
				t.Run("blank/"+field, func(t *testing.T) {
					cfg := config()
					cfg[field] = "  "
					if diags := tt.resource.Validate(terraform.NewResourceConfigRaw(cfg)); !diags.HasError() {
						t.Errorf("expected blank %s to be rejected before replacement", field)
					}
				})
			}

			for _, id := range []string{"token", "owner/", "/token", "owner/token/extra", " /token", "owner/ "} {
				t.Run("invalid import/"+id, func(t *testing.T) {
					d := tt.resource.TestResourceData()
					d.SetId(id)
					if _, err := tt.resource.Importer.StateContext(ctx, d, nil); err == nil {
						t.Errorf("import accepted malformed id %q", id)
					}
				})
			}

			for _, status := range []int{http.StatusNoContent, http.StatusNotFound, http.StatusForbidden} {
				t.Run(fmt.Sprintf("delete/%d", status), func(t *testing.T) {
					d := data(t)
					c := client(t, "DELETE", tt.path+"/token", status, "")
					wantErr := status == http.StatusForbidden
					if diags := tt.resource.DeleteContext(ctx, d, c); diags.HasError() != wantErr {
						t.Errorf("diagnostics = %v, want error %v", diags, wantErr)
					}
					wantID := ""
					if wantErr {
						wantID = "token"
					}
					if d.Id() != wantID {
						t.Errorf("id = %q, want %q", d.Id(), wantID)
					}
				})
			}
		})
	}
}

func TestAccApiTokenImport(t *testing.T) {
	for _, tt := range []struct {
		kind, ownerField, path string
	}{
		{"user", "user_id", "/api/v1/users/owner/api-tokens"},
		{"service_account", "service_account_id", "/api/v1/team-b/service-accounts/owner/api-tokens"},
	} {
		for _, method := range []string{"cli", "block"} {
			t.Run(tt.kind+"/"+method, func(t *testing.T) {
				var mu sync.Mutex
				id := "existing-token"
				creates, deletes := 0, 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					defer mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					switch {
					case r.Method == "GET" && r.URL.Path == tt.path:
						if id == "" {
							fmt.Fprint(w, `{"total":0,"results":[]}`)
						} else {
							fmt.Fprintf(w, `{"total":1,"results":[{"id":%q,"name":"test-token","description":"original","extended":true,"iat":"2026-12-21T00:00:00Z","exp":"2026-12-21T12:00:00Z"}]}`, id)
						}
					case r.Method == "DELETE" && r.URL.Path == tt.path+"/"+id:
						deletes++
						id = ""
						w.WriteHeader(http.StatusNoContent)
					case r.Method == "POST" && r.URL.Path == tt.path && id == "":
						var body map[string]interface{}
						if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["maxAge"] != "PT2H" {
							t.Errorf("unexpected creation request: %v, %v", body, err)
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						creates++
						id = "replacement-token"
						fmt.Fprintf(w, `{"id":%q,"name":"test-token","fullToken":"test-secret"}`, id)
					default:
						t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
						w.WriteHeader(http.StatusBadRequest)
					}
				}))
				t.Cleanup(server.Close)

				address := "kestra_" + tt.kind + "_api_token.test"
				config := func(maxAge string) string {
					return fmt.Sprintf(`
provider "kestra" {
  url = %q
  tenant_id = "team-b"
}
resource "kestra_%s_api_token" "test" {
  %s = "owner"
  name = "test-token"
  description = "original"
  extended = true
  %s
}
`, server.URL, tt.kind, tt.ownerField, maxAge)
				}
				checkWrites := func(want int) resource.TestCheckFunc {
					return func(_ *terraform.State) error {
						mu.Lock()
						defer mu.Unlock()
						if creates != want || deletes != want {
							return fmt.Errorf("POST = %d, DELETE = %d, want %d each", creates, deletes, want)
						}
						return nil
					}
				}
				adopt := resource.TestStep{
					Config: config(""),
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(address, "id", "existing-token"),
						resource.TestCheckNoResourceAttr(address, "max_age"),
						resource.TestCheckNoResourceAttr(address, "full_token"),
						checkWrites(0),
					),
				}
				importStep := resource.TestStep{
					Config:             config(""),
					ResourceName:       address,
					ImportState:        true,
					ImportStateId:      "owner/existing-token",
					ImportStatePersist: true,
				}
				if method == "block" {
					importStep = adopt
					importStep.Config += fmt.Sprintf(`
import {
  to = %s
  id = "owner/existing-token"
}
`, address)
				}
				resource.Test(t, resource.TestCase{
					ProviderFactories: providerFactories,
					Steps: []resource.TestStep{
						importStep,
						adopt,
						{
							Config:      strings.Replace(config(""), "original", "changed", 1),
							ExpectError: regexp.MustCompile("max_age must be set when creating or replacing an API token"),
						},
						{
							Config: config(`max_age = "PT2H"`),
							Check: resource.ComposeTestCheckFunc(
								resource.TestCheckResourceAttr(address, "id", "replacement-token"),
								resource.TestCheckResourceAttr(address, "max_age", "PT2H"),
								checkWrites(1),
							),
						},
					},
				})
			})
		}
	}
}
