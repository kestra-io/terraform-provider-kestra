package provider

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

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
		if !ok {
			return diag.Errorf("invalid token in API token list")
		}
		if id != d.Id() {
			continue
		}

		// The list endpoint does not return fullToken or maxAge.
		if err := d.Set("name", token["name"]); err != nil {
			return diag.FromErr(err)
		}
		if err := d.Set("description", token["description"]); err != nil {
			return diag.FromErr(err)
		}
		if err := d.Set("extended", token["extended"]); err != nil {
			return diag.FromErr(err)
		}
		return nil
	}

	d.SetId("")
	return nil
}

func importApiToken(d *schema.ResourceData, ownerField string) ([]*schema.ResourceData, error) {
	parts := strings.Split(d.Id(), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, fmt.Errorf(`import id must be "<%s>/<token_id>", got: %q`, ownerField, d.Id())
	}
	if err := d.Set(ownerField, parts[0]); err != nil {
		return nil, err
	}
	d.SetId(parts[1])
	return []*schema.ResourceData{d}, nil
}
