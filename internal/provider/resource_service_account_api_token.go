package provider

import (
	"context"
	"fmt"
	"net/http"
	"regexp"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

func resourceServiceAccountApiToken() *schema.Resource {
	return &schema.Resource{
		Description: "Manages a Kestra Service Account Api Token." +
			EnterpriseEditionDescription,

		CreateContext: resourceServiceAccountApiTokenCreate,
		ReadContext:   resourceServiceAccountApiTokenRead,
		DeleteContext: resourceServiceAccountApiTokenDelete,
		CustomizeDiff: validateApiTokenMaxAge,
		Schema: map[string]*schema.Schema{
			"service_account_id": {
				Description:  "The ID of the Service Account owning the API Token.",
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validation.StringIsNotWhiteSpace,
			},
			"name": {
				Description: "The API token display name.",
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				ValidateDiagFunc: func(v any, p cty.Path) diag.Diagnostics {
					value := v.(string)
					var diags diag.Diagnostics
					regex := `^[a-z0-9]+(?:-[a-z0-9]+)*$`
					if !regexp.MustCompile(regex).MatchString(value) || len(value) > 63 {
						diag := diag.Diagnostic{
							Severity: diag.Error,
							Summary:  "Invalid value for token name",
							Detail: fmt.Sprintf(
								"The value %q provided for 'name' does not meet the required criteria. "+
									"It either does not match the specified regular expression %q or exceeds the maximum allowed length of 63 characters.",
								value,
								regex,
							),
						}
						diags = append(diags, diag)
					}
					return diags
				},
			},
			"description": {
				Description: "The API token description.",
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
			},
			"max_age": {
				Description:  "The time the token remains valid since creation (ISO 8601 duration format). Required when creating or replacing a token. Omit this argument when adopting an existing token by import because the API does not return its original duration. Setting it on an imported token requires replacement. An expired token stays in the state and shows a warning. To create a new one, run `terraform apply` with `-replace` for the resource.",
				Type:         schema.TypeString,
				Optional:     true,
				ForceNew:     true,
				ValidateFunc: validation.StringIsNotWhiteSpace,
			},
			"extended": {
				Description: "Specify whether the expiry date is automatically moved forward by max age whenever the token is used.",
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     false,
				ForceNew:    true,
			},
			"full_token": {
				Description: "The full API token, only available after creation.",
				Type:        schema.TypeString,
				Computed:    true,
				Sensitive:   true,
			},
		},
		Importer: &schema.ResourceImporter{
			StateContext: resourceServiceAccountApiTokenImport,
		},
	}
}

func resourceServiceAccountApiTokenCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	c := meta.(*Client)
	var diags diag.Diagnostics

	body, err := serviceAccountApiTokenFromSchema(d)
	if err != nil {
		return diag.FromErr(err)
	}

	serviceAccountId := d.Get("service_account_id").(string)
	tenantId := c.TenantId

	r, reqErr := c.request("POST", fmt.Sprintf("%s/service-accounts/%s/api-tokens", apiRoot(tenantId), serviceAccountId), body)
	if reqErr != nil {
		return diag.FromErr(reqErr.Err)
	}

	errs := serviceAccountApiTokenToSchema(r.(map[string]interface{}), d)
	if errs != nil {
		return errs
	}

	return diags
}

func resourceServiceAccountApiTokenRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	c := meta.(*Client)
	ownerId, diags := apiTokenOwner(d, "service_account_id")
	if diags.HasError() {
		return diags
	}
	return readApiToken(c, fmt.Sprintf("%s/service-accounts/%s/api-tokens", apiRoot(c.TenantId), ownerId), d)
}

func resourceServiceAccountApiTokenImport(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	return importApiToken(d, "service_account_id")
}

func resourceServiceAccountApiTokenDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	c := meta.(*Client)
	tokenId := d.Id()
	serviceAccountId, diags := apiTokenOwner(d, "service_account_id")
	if diags.HasError() {
		return diags
	}
	tenantId := c.TenantId

	_, reqErr := c.request("DELETE", fmt.Sprintf("%s/service-accounts/%s/api-tokens/%s", apiRoot(tenantId), serviceAccountId, tokenId), nil)
	if reqErr != nil && reqErr.StatusCode != http.StatusNotFound {
		return diag.FromErr(reqErr.Err)
	}

	d.SetId("")

	return diags
}
