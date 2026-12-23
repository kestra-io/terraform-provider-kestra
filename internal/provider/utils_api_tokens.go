package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

var errApiTokenMaxAgeRequired = errors.New("max_age must be set when creating or replacing an API token")

func validateApiTokenMaxAge(_ context.Context, d *schema.ResourceDiff, _ interface{}) error {
	// Terraform also plans the creation side of a replacement with no prior ID.
	if d.Id() == "" && d.NewValueKnown("max_age") && d.Get("max_age").(string) == "" {
		return errApiTokenMaxAgeRequired
	}
	return nil
}

func apiTokenOwner(d *schema.ResourceData, field string) (string, diag.Diagnostics) {
	// The old passthrough importer stored only the token ID.
	owner := d.Get(field).(string)
	if strings.TrimSpace(owner) == "" {
		return "", diag.Errorf("missing %s in API token state, run terraform state rm on this resource, then import it using <%s>/<token_id>", field, field)
	}
	return owner, nil
}

func readApiToken(c *Client, url string, d *schema.ResourceData) diag.Diagnostics {
	r, reqErr := c.request("GET", url, nil)
	if reqErr != nil {
		if reqErr.StatusCode == http.StatusNotFound {
			d.SetId("")
			return nil
		}
		return diag.FromErr(reqErr.Err)
	}

	response, _ := r.(map[string]interface{})
	results, ok := response["results"].([]interface{})
	if !ok {
		return diag.Errorf("unexpected response listing API tokens")
	}
	for _, item := range results {
		token, _ := item.(map[string]interface{})
		id, ok := token["id"].(string)
		if !ok || id == "" {
			return diag.Errorf("invalid token in API token list")
		}
		if id != d.Id() {
			continue
		}

		// The list endpoint omits fullToken and maxAge and may omit other metadata.
		for _, field := range []string{"name", "description", "extended"} {
			if token[field] == nil {
				continue
			}
			if err := d.Set(field, token[field]); err != nil {
				return diag.FromErr(err)
			}
		}
		if expired, _ := token["expired"].(bool); expired {
			// A plan must not issue a new secret only because time has passed.
			return diag.Diagnostics{{
				Severity: diag.Warning,
				Summary:  "API token has expired",
				Detail:   fmt.Sprintf("Token %q stays in the state but no longer works. To create a new one, run terraform apply with -replace for this resource.", d.Id()),
			}}
		}
		return nil
	}

	if raw := response["total"]; raw != nil {
		number, _ := raw.(json.Number)
		total, err := number.Int64()
		if err != nil || total != int64(len(results)) {
			return diag.Errorf("cannot determine whether the API token exists from an incomplete list")
		}
	}
	d.SetId("")
	return nil
}

func importApiToken(d *schema.ResourceData, ownerField string) ([]*schema.ResourceData, error) {
	parts := strings.Split(d.Id(), "/")
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return nil, fmt.Errorf(`import id must be "<%s>/<token_id>", got: %q`, ownerField, d.Id())
	}
	if err := d.Set(ownerField, parts[0]); err != nil {
		return nil, err
	}
	d.SetId(parts[1])
	return []*schema.ResourceData{d}, nil
}
