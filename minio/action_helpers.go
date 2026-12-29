package minio

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/minio/madmin-go/v4"
)

const defaultActionTimeout = 5 * time.Minute

// requireMinioAdminAPI checks that the endpoint answers MinIO's admin API
// before an action changes anything or a list resource lists anything. The
// admin API is not part of S3: an S3-compatible service reads /minio/admin/...
// as an object in a bucket called "minio" and answers with its S3 layer (404,
// 403, 405 or 501 depending on the service), so a status code cannot tell
// "unsupported" from a real failure. ServerInfo can: only a server that speaks the admin API
// answers it. As with s3_compat_mode, an unsupported backend is an error,
// never a silent skip.
func requireMinioAdminAPI(ctx context.Context, admin *madmin.AdminClient, endpoint, actionName, what, nothingDone string, diags *diag.Diagnostics) bool {
	if _, err := admin.ServerInfo(ctx); err != nil {
		diags.AddError(
			"MinIO admin API not available",
			fmt.Sprintf("%s %s through MinIO's admin API, and %s did not answer it: %v. "+
				"It works only against MinIO and servers that implement MinIO's admin API, such as RustFS. "+
				"S3-compatible services such as Cloudflare R2, Backblaze B2, DigitalOcean Spaces, Hetzner Object Storage, "+
				"Ceph RADOS Gateway and Garage do not. %s", actionName, what, endpoint, err, nothingDone),
		)
		return false
	}
	return true
}

// actionProviderConfig reads the provider configuration the framework provider
// hands to every action.
func actionProviderConfig(req action.ConfigureRequest, diags *diag.Diagnostics) *S3MinioConfig {
	return providerDataConfig(req.ProviderData, diags)
}

// providerDataConfig reads the provider configuration the framework provider
// hands to its actions and list resources. Terraform configures them before
// the provider in some calls, such as validation, so nil is not an error.
func providerDataConfig(providerData any, diags *diag.Diagnostics) *S3MinioConfig {
	if providerData == nil {
		return nil
	}
	config, ok := providerData.(*S3MinioConfig)
	if !ok {
		diags.AddError(
			"Unexpected provider data",
			fmt.Sprintf("Expected *S3MinioConfig, got %T. This is a bug in the provider.", providerData),
		)
		return nil
	}
	return config
}

func actionClient(ctx context.Context, config *S3MinioConfig, diags *diag.Diagnostics) *S3MinioClient {
	if config == nil {
		diags.AddError("Provider not configured", "The minio provider was not configured before the action or list resource ran. This is a bug in the provider.")
		return nil
	}
	client, err := config.NewClient(ctx)
	if err != nil {
		diags.AddError("Creating the MinIO client", err.Error())
		return nil
	}
	return client.(*S3MinioClient)
}

// validateActionTimeout checks a timeout attribute at validate time, so that
// a bad value fails the plan instead of failing the action after an
// action_trigger has already changed the resource it follows. An unknown
// value is checked again by actionTimeout when the action runs.
func validateActionTimeout(value types.String, diags *diag.Diagnostics) {
	if value.IsNull() || value.IsUnknown() {
		return
	}
	if d, err := time.ParseDuration(value.ValueString()); err != nil || d <= 0 {
		diags.AddAttributeError(path.Root("timeout"), "Invalid timeout", invalidTimeoutDetail(value))
	}
}

func invalidTimeoutDetail(value types.String) string {
	return fmt.Sprintf("timeout must be a positive Go duration such as \"5m\", got %q", value.ValueString())
}

// actionTimeout reads an optional timeout attribute, a positive Go duration.
func actionTimeout(value types.String, fallback time.Duration, diags *diag.Diagnostics) (time.Duration, bool) {
	if value.IsNull() || value.IsUnknown() {
		return fallback, true
	}
	parsed, err := time.ParseDuration(value.ValueString())
	if err != nil || parsed <= 0 {
		diags.AddError("Invalid timeout", invalidTimeoutDetail(value))
		return 0, false
	}
	return parsed, true
}
