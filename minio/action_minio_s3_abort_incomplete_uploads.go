package minio

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
)

func NewAbortIncompleteUploadsAction() action.Action {
	return &abortIncompleteUploadsAction{}
}

func (a *abortIncompleteUploadsAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_s3_abort_incomplete_uploads"
}

func (a *abortIncompleteUploadsAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Aborts the incomplete multipart uploads in a bucket, optionally only those under a key prefix, " +
			"and frees the storage their parts hold.",
		Attributes: map[string]schema.Attribute{
			"bucket": schema.StringAttribute{
				Required:    true,
				Description: "Name of the bucket whose incomplete uploads are aborted.",
			},
			"prefix": schema.StringAttribute{
				Optional:    true,
				Description: "Abort only the uploads whose object key starts with this prefix. Defaults to every upload in the bucket.",
			},
		},
	}
}

func (a *abortIncompleteUploadsAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	a.config = actionProviderConfig(req, &resp.Diagnostics)
}

// Invoke uses the plain S3 multipart API, so unlike the admin actions it
// needs no preflight and runs against any S3-compatible backend.
func (a *abortIncompleteUploadsAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var model abortIncompleteUploadsActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}

	client := actionClient(ctx, a.config, &resp.Diagnostics)
	if client == nil {
		return
	}

	bucket := model.Bucket.ValueString()
	prefix := model.Prefix.ValueString()
	target := fmt.Sprintf("bucket %q", bucket)
	if prefix != "" {
		target = fmt.Sprintf("bucket %q under prefix %q", bucket, prefix)
	}

	resp.SendProgress(action.InvokeProgressEvent{Message: "Aborting the incomplete uploads in " + target})
	err := cleanupIncompleteUploads(ctx, &S3MinioIncompleteUploadCleanup{
		MinioClient: client.S3Client,
		MinioBucket: bucket,
		MinioPrefix: prefix,
	})
	if err != nil {
		resp.Diagnostics.AddError("Aborting incomplete uploads", fmt.Sprintf("%s: %v", target, err))
		return
	}
	resp.SendProgress(action.InvokeProgressEvent{Message: "Aborted the incomplete uploads in " + target})
}
