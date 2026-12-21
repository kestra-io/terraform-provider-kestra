package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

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

			const tokenList = `{"total":2,"results":[{"id":"other","name":"other-token"},{"id":"token","name":"test-token","description":"server description","extended":true,"iat":"2026-12-21T00:00:00Z","exp":"2026-12-21T02:00:00Z"}]}`
			t.Run("read existing", func(t *testing.T) {
				d := data(t)
				c := client(t, "GET", tt.path, http.StatusOK, tokenList)
				if diags := tt.resource.ReadContext(ctx, d, c); diags.HasError() {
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
				c = client(t, "GET", tt.path, http.StatusOK, `{"total":0,"results":[]}`)
				if state, diags := tt.resource.RefreshWithoutUpgrade(ctx, states[0].State(), c); state != nil || diags.HasError() {
					t.Errorf("refresh of missing imported token = %v, %v, want no state", state, diags)
				}
			})

			for _, id := range []string{"token", "owner/", "/token", "owner/token/extra"} {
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
