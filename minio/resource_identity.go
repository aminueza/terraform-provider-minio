package minio

import (
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// stringResourceIdentity describes a resource whose Terraform ID is the
// single string attribute it is known by on the server, so an import block
// can name it by that attribute instead of the opaque ID (Terraform 1.12+).
func stringResourceIdentity(attribute string, description string) *schema.ResourceIdentity {
	return &schema.ResourceIdentity{
		SchemaFunc: func() map[string]*schema.Schema {
			return map[string]*schema.Schema{
				attribute: {
					Type:              schema.TypeString,
					RequiredForImport: true,
					Description:       description,
				},
			}
		},
	}
}

// setStringResourceIdentity records the identity on every read, not only on
// create and import: a resource that entered the state under a provider
// version without identity support gets it on its next refresh, which the SDK
// accepts because the stored identity is still null.
func setStringResourceIdentity(d *schema.ResourceData, attribute string, value string) diag.Diagnostics {
	identity, err := d.Identity()
	if err != nil {
		return NewResourceError("reading resource identity", value, err)
	}
	if err := identity.Set(attribute, value); err != nil {
		return NewResourceError("setting resource identity "+attribute, value, err)
	}
	return nil
}
