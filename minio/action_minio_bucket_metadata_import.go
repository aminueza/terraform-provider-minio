package minio

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	sdkdiag "github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/minio/madmin-go/v4"
)

func NewBucketMetadataImportAction() action.Action {
	return &bucketMetadataImportAction{}
}

func (a *bucketMetadataImportAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_bucket_metadata_import"
}

func (a *bucketMetadataImportAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Imports a base64-encoded zip stream of bucket metadata produced by minio_bucket_metadata_export. The imported metadata remains on the bucket when the action is invoked again or its configuration is destroyed.",
		Attributes: map[string]schema.Attribute{
			"bucket": schema.StringAttribute{
				Required:    true,
				Description: "Name of the bucket to import metadata into.",
			},
			"metadata": schema.StringAttribute{
				Required:    true,
				Description: "Base64-encoded zip stream of bucket metadata, from minio_bucket_metadata_export. The export can contain sensitive configuration; protect Terraform logs, plans, and state.",
			},
		},
	}
}

func (a *bucketMetadataImportAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	a.config = actionProviderConfig(req, &resp.Diagnostics)
}

func (a *bucketMetadataImportAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var model bucketMetadataImportActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !model.Bucket.IsNull() && !model.Bucket.IsUnknown() && strings.TrimSpace(model.Bucket.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("bucket"), "Invalid bucket", "bucket must not be blank")
	}
	if !model.Metadata.IsNull() && !model.Metadata.IsUnknown() && model.Metadata.ValueString() == "" {
		resp.Diagnostics.AddAttributeError(path.Root("metadata"), "Invalid metadata", "metadata must not be empty")
	}
}

func (a *bucketMetadataImportAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var model bucketMetadataImportActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tflog.Debug(ctx, "Bucket metadata import action invoked", map[string]interface{}{
		"bucket":           model.Bucket.ValueString(),
		"metadata_null":    model.Metadata.IsNull(),
		"metadata_unknown": model.Metadata.IsUnknown(),
	})
	if model.Bucket.IsNull() || model.Bucket.IsUnknown() || strings.TrimSpace(model.Bucket.ValueString()) == "" {
		resp.Diagnostics.AddError("Invalid bucket", "bucket must be a known, non-blank string")
		return
	}
	if model.Metadata.IsNull() || model.Metadata.IsUnknown() || model.Metadata.ValueString() == "" {
		resp.Diagnostics.AddError("Invalid metadata", "metadata must be a known, non-empty string")
		return
	}
	bucket := model.Bucket.ValueString()

	decoded, err := base64.StdEncoding.DecodeString(model.Metadata.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Decoding bucket metadata", err.Error())
		return
	}

	client := actionClient(ctx, a.config, &resp.Diagnostics)
	if client == nil {
		return
	}
	admin := client.S3Admin

	if !requireMinioAdminAPI(ctx, admin, a.config.S3HostPort, "minio_bucket_metadata_import", fmt.Sprintf("imports metadata into bucket %q", bucket), "No metadata was imported.", &resp.Diagnostics) {
		return
	}

	tflog.Debug(ctx, "Importing bucket metadata", map[string]interface{}{"bucket": bucket})
	resp.SendProgress(action.InvokeProgressEvent{Message: "Importing bucket metadata into " + bucket})
	result, err := admin.ImportBucketMetadata(ctx, bucket, io.NopCloser(bytes.NewReader(decoded)))
	if err != nil {
		resp.Diagnostics.AddError("Importing bucket metadata", err.Error())
		return
	}
	if appendBucketMetadataImportResult(resp, bucket, result) {
		return
	}
	tflog.Debug(ctx, "Imported bucket metadata", map[string]interface{}{"bucket": bucket})
	resp.SendProgress(action.InvokeProgressEvent{Message: "Imported bucket metadata into " + bucket})
}

func appendBucketMetadataImportResult(resp *action.InvokeResponse, bucket string, result madmin.BucketMetaImportErrs) bool {
	hasError := false
	for _, d := range checkBucketMetaImportErrs(bucket, result) {
		if d.Severity == sdkdiag.Error {
			hasError = true
			resp.Diagnostics.AddError(d.Summary, d.Detail)
		} else {
			resp.Diagnostics.AddWarning(d.Summary, d.Detail)
		}
	}
	return hasError
}
