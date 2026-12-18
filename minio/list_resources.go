package minio

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/list"
	listschema "github.com/hashicorp/terraform-plugin-framework/list/schema"
)

// builtinCannedPolicies are the policies MinIO creates itself and returns
// from ListCannedPolicies on every server: policy.DefaultPolicies in
// github.com/minio/pkg/v3/policy/constants.go, merged into the listing by
// setDefaultCannedPolicies in cmd/iam-store.go. They are not anything a
// configuration created, so listing them would offer to import five policies
// the server owns.
var builtinCannedPolicies = map[string]bool{
	"readwrite":    true,
	"readonly":     true,
	"writeonly":    true,
	"diagnostics":  true,
	"consoleAdmin": true,
}

func (p *frameworkProvider) ListResources(_ context.Context) []func() list.ListResource {
	return []func() list.ListResource{
		NewS3BucketListResource,
		NewIAMUserListResource,
		NewIAMGroupListResource,
		NewIAMPolicyListResource,
		NewIAMServiceAccountListResource,
	}
}

func NewS3BucketListResource() list.ListResource {
	return &sdkListResource{
		typeName:          "minio_s3_bucket",
		identityAttribute: "bucket",
		description:       "Lists the buckets the configured credentials can see, through the S3 ListBuckets call, so it also works against S3-compatible services.",
		configAttributes: map[string]listschema.Attribute{
			"prefix": listschema.StringAttribute{
				Optional:    true,
				Description: "Only list buckets whose name starts with this prefix.",
			},
		},
		enumerate: listS3BucketNames,
	}
}

func NewIAMUserListResource() list.ListResource {
	return &sdkListResource{
		typeName:          "minio_iam_user",
		identityAttribute: "name",
		description:       "Lists the IAM users of the MinIO server. Requires MinIO's admin API.",
		enumerate:         listIAMUserNames,
	}
}

func NewIAMGroupListResource() list.ListResource {
	return &sdkListResource{
		typeName:          "minio_iam_group",
		identityAttribute: "name",
		description:       "Lists the IAM groups of the MinIO server. Requires MinIO's admin API.",
		enumerate:         listIAMGroupNames,
	}
}

func NewIAMPolicyListResource() list.ListResource {
	return &sdkListResource{
		typeName:          "minio_iam_policy",
		identityAttribute: "name",
		description:       "Lists the IAM policies of the MinIO server, without MinIO's built-in policies unless `include_builtin` is set. Requires MinIO's admin API.",
		configAttributes: map[string]listschema.Attribute{
			"include_builtin": listschema.BoolAttribute{
				Optional:    true,
				Description: "Also list the policies MinIO creates itself: `readwrite`, `readonly`, `writeonly`, `diagnostics` and `consoleAdmin`. Defaults to `false`.",
			},
		},
		enumerate: listIAMPolicyNames,
	}
}

func NewIAMServiceAccountListResource() list.ListResource {
	return &sdkListResource{
		typeName:          "minio_iam_service_account",
		identityAttribute: "access_key",
		description:       "Lists the service accounts of one IAM user. Requires MinIO's admin API.",
		configAttributes: map[string]listschema.Attribute{
			"user": listschema.StringAttribute{
				Required:    true,
				Description: "Name of the user whose service accounts are listed.",
			},
		},
		enumerate: listIAMServiceAccountAccessKeys,
	}
}

func listS3BucketNames(ctx context.Context, client *S3MinioClient, req list.ListRequest, diags *diag.Diagnostics) []string {
	var model s3BucketListConfigModel
	diags.Append(req.Config.Get(ctx, &model)...)
	if diags.HasError() {
		return nil
	}

	buckets, err := client.S3Client.ListBuckets(ctx)
	if err != nil {
		diags.AddError("Listing buckets", err.Error())
		return nil
	}
	prefix := model.Prefix.ValueString()
	names := make([]string, 0, len(buckets))
	for _, bucket := range buckets {
		if strings.HasPrefix(bucket.Name, prefix) {
			names = append(names, bucket.Name)
		}
	}
	return names
}

func listIAMUserNames(ctx context.Context, client *S3MinioClient, _ list.ListRequest, diags *diag.Diagnostics) []string {
	if !requireMinioAdminAPI(ctx, client.S3Admin, client.S3Endpoint, "The minio_iam_user list resource", "lists IAM users", "No users were listed.", diags) {
		return nil
	}
	users, err := client.S3Admin.ListUsers(ctx)
	if err != nil {
		diags.AddError("Listing IAM users", err.Error())
		return nil
	}
	names := make([]string, 0, len(users))
	for name := range users {
		names = append(names, name)
	}
	return names
}

func listIAMGroupNames(ctx context.Context, client *S3MinioClient, _ list.ListRequest, diags *diag.Diagnostics) []string {
	if !requireMinioAdminAPI(ctx, client.S3Admin, client.S3Endpoint, "The minio_iam_group list resource", "lists IAM groups", "No groups were listed.", diags) {
		return nil
	}
	groups, err := client.S3Admin.ListGroups(ctx)
	if err != nil {
		diags.AddError("Listing IAM groups", err.Error())
		return nil
	}
	return groups
}

func listIAMPolicyNames(ctx context.Context, client *S3MinioClient, req list.ListRequest, diags *diag.Diagnostics) []string {
	var model iamPolicyListConfigModel
	diags.Append(req.Config.Get(ctx, &model)...)
	if diags.HasError() {
		return nil
	}
	if !requireMinioAdminAPI(ctx, client.S3Admin, client.S3Endpoint, "The minio_iam_policy list resource", "lists IAM policies", "No policies were listed.", diags) {
		return nil
	}
	policies, err := client.S3Admin.ListCannedPolicies(ctx)
	if err != nil {
		diags.AddError("Listing IAM policies", err.Error())
		return nil
	}
	includeBuiltin := model.IncludeBuiltin.ValueBool()
	names := make([]string, 0, len(policies))
	for name := range policies {
		if includeBuiltin || !builtinCannedPolicies[name] {
			names = append(names, name)
		}
	}
	return names
}

func listIAMServiceAccountAccessKeys(ctx context.Context, client *S3MinioClient, req list.ListRequest, diags *diag.Diagnostics) []string {
	var model iamServiceAccountListConfigModel
	diags.Append(req.Config.Get(ctx, &model)...)
	if diags.HasError() {
		return nil
	}
	if !requireMinioAdminAPI(ctx, client.S3Admin, client.S3Endpoint, "The minio_iam_service_account list resource", "lists service accounts", "No service accounts were listed.", diags) {
		return nil
	}
	user := model.User.ValueString()
	resp, err := client.S3Admin.ListServiceAccounts(ctx, user)
	if err != nil {
		diags.AddError("Listing the service accounts of "+user, err.Error())
		return nil
	}
	accessKeys := make([]string, 0, len(resp.Accounts))
	for _, account := range resp.Accounts {
		accessKeys = append(accessKeys, account.AccessKey)
	}
	return accessKeys
}
