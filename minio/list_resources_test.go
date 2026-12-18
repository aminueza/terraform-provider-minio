package minio

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

var listResourceTypes = []string{
	"minio_s3_bucket",
	"minio_iam_user",
	"minio_iam_group",
	"minio_iam_policy",
	"minio_iam_service_account",
}

// s3OnlyListHandler answers like an S3-compatible service with no MinIO admin
// API. ListBuckets (GET /) returns buckets; every other path, the admin API
// included, is read as an object in a bucket that does not exist.
func s3OnlyListHandler(buckets ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		if r.Method == http.MethodGet && r.URL.Path == "/" {
			var b strings.Builder
			b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListAllMyBucketsResult><Owner><ID>o</ID></Owner><Buckets>`)
			for _, bucket := range buckets {
				b.WriteString(`<Bucket><Name>` + bucket + `</Name><CreationDate>2025-01-01T00:00:00.000Z</CreationDate></Bucket>`)
			}
			b.WriteString(`</Buckets></ListAllMyBucketsResult>`)
			_, _ = io.WriteString(w, b.String())
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchBucket</Code><Message>The specified bucket does not exist</Message><BucketName>minio</BucketName></Error>`)
	}
}

// runListResource calls a list resource the way the framework does, against
// an endpoint served by handler, and returns every result it streams.
func runListResource(t *testing.T, newListResource func() list.ListResource, handler http.Handler, identityAttribute string, config map[string]tftypes.Value, limit int64) []list.ListResult {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	ctx := context.Background()

	lr := newListResource()
	var configureResp resource.ConfigureResponse
	lr.(list.ListResourceWithConfigure).Configure(ctx, resource.ConfigureRequest{ProviderData: &S3MinioConfig{
		S3HostPort:     strings.TrimPrefix(srv.URL, "http://"),
		S3UserAccess:   "minioadmin",
		S3UserSecret:   "minioadmin",
		S3APISignature: "v4",
		S3Region:       "us-east-1",
	}}, &configureResp)
	if configureResp.Diagnostics.HasError() {
		t.Fatalf("configure: %v", configureResp.Diagnostics)
	}

	var schemaResp list.ListResourceSchemaResponse
	lr.ListResourceConfigSchema(ctx, list.ListResourceSchemaRequest{}, &schemaResp)
	if config == nil {
		config = map[string]tftypes.Value{}
	}
	stream := &list.ListResultsStream{}
	lr.List(ctx, list.ListRequest{
		Config: tfsdk.Config{
			Schema: schemaResp.Schema,
			Raw:    tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), config),
		},
		Limit:          limit,
		ResourceSchema: resourceschema.Schema{},
		ResourceIdentitySchema: identityschema.Schema{Attributes: map[string]identityschema.Attribute{
			identityAttribute: identityschema.StringAttribute{RequiredForImport: true},
		}},
	}, stream)

	var results []list.ListResult
	for result := range stream.Results {
		results = append(results, result)
	}
	return results
}

func listedIdentities(t *testing.T, results []list.ListResult, attribute string) []string {
	t.Helper()
	var names []string
	for _, result := range results {
		if result.Diagnostics.HasError() {
			t.Fatalf("result diagnostics: %v", result.Diagnostics)
		}
		var name string
		if diags := result.Identity.GetAttribute(context.Background(), path.Root(attribute), &name); diags.HasError() {
			t.Fatalf("reading identity %s: %v", attribute, diags)
		}
		if result.DisplayName != name {
			t.Errorf("display name = %q, want the identity %q", result.DisplayName, name)
		}
		names = append(names, name)
	}
	return names
}

func TestS3BucketListResourceFiltersByPrefix(t *testing.T) {
	results := runListResource(t, NewS3BucketListResource, s3OnlyListHandler("team-b", "other", "team-a"), "bucket",
		map[string]tftypes.Value{"prefix": tftypes.NewValue(tftypes.String, "team-")}, 0)
	got := listedIdentities(t, results, "bucket")
	if want := []string{"team-a", "team-b"}; !slices.Equal(got, want) {
		t.Fatalf("listed %q, want %q", got, want)
	}
}

func TestS3BucketListResourceListsEveryBucketWithoutAPrefix(t *testing.T) {
	results := runListResource(t, NewS3BucketListResource, s3OnlyListHandler("team-b", "other", "team-a"), "bucket",
		map[string]tftypes.Value{"prefix": tftypes.NewValue(tftypes.String, nil)}, 0)
	got := listedIdentities(t, results, "bucket")
	if want := []string{"other", "team-a", "team-b"}; !slices.Equal(got, want) {
		t.Fatalf("listed %q, want %q", got, want)
	}
}

// Terraform drops results past the limit itself, so this is what keeps the
// provider from importing and reading objects nobody asked for.
func TestS3BucketListResourceStopsAtTheLimit(t *testing.T) {
	results := runListResource(t, NewS3BucketListResource, s3OnlyListHandler("c", "a", "b"), "bucket",
		map[string]tftypes.Value{"prefix": tftypes.NewValue(tftypes.String, nil)}, 2)
	got := listedIdentities(t, results, "bucket")
	if want := []string{"a", "b"}; !slices.Equal(got, want) {
		t.Fatalf("listed %q, want %q", got, want)
	}
}

func TestAdminListResourcesRefuseABackendWithoutTheAdminAPI(t *testing.T) {
	cases := []struct {
		newListResource func() list.ListResource
		attribute       string
		config          map[string]tftypes.Value
		nothingDone     string
	}{
		{NewIAMUserListResource, "name", nil, "No users were listed."},
		{NewIAMGroupListResource, "name", nil, "No groups were listed."},
		{NewIAMPolicyListResource, "name", map[string]tftypes.Value{"include_builtin": tftypes.NewValue(tftypes.Bool, nil)}, "No policies were listed."},
		{NewIAMServiceAccountListResource, "access_key", map[string]tftypes.Value{"user": tftypes.NewValue(tftypes.String, "someone")}, "No service accounts were listed."},
	}
	for _, tc := range cases {
		t.Run(tc.nothingDone, func(t *testing.T) {
			results := runListResource(t, tc.newListResource, s3OnlyListHandler("bucket"), tc.attribute, tc.config, 0)
			if len(results) != 1 {
				t.Fatalf("results = %d, want a single result carrying the error", len(results))
			}
			var text strings.Builder
			for _, d := range results[0].Diagnostics {
				text.WriteString(d.Summary() + ": " + d.Detail() + "\n")
			}
			if !results[0].Diagnostics.HasError() || !strings.Contains(text.String(), "MinIO admin API not available") || !strings.Contains(text.String(), tc.nothingDone) {
				t.Fatalf("diagnostics = %q, want the admin API error", text.String())
			}
		})
	}
}

func TestMuxServerServesListResources(t *testing.T) {
	ctx := context.Background()
	server, err := MuxProviderServer(ctx)
	if err != nil {
		t.Fatalf("building the mux server: %s", err)
	}

	schemaResp, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("reading the provider schema: %s", err)
	}
	for _, d := range schemaResp.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("provider schema: %s: %s", d.Summary, d.Detail)
		}
	}
	metadataResp, err := server.GetMetadata(ctx, &tfprotov6.GetMetadataRequest{})
	if err != nil {
		t.Fatalf("reading the provider metadata: %s", err)
	}
	var advertised []string
	for _, lr := range metadataResp.ListResources {
		advertised = append(advertised, lr.TypeName)
	}

	for _, typeName := range listResourceTypes {
		if _, ok := schemaResp.ListResourceSchemas[typeName]; !ok {
			t.Errorf("no list resource schema for %s", typeName)
		}
		if !slices.Contains(advertised, typeName) {
			t.Errorf("GetMetadata does not advertise the %s list resource", typeName)
		}
	}
	if len(schemaResp.ListResourceSchemas) != len(listResourceTypes) {
		t.Errorf("list resource schemas = %d, want %d", len(schemaResp.ListResourceSchemas), len(listResourceTypes))
	}
}

// The framework builds list results against the schemas RawV6Schemas returns,
// so they have to be the managed resource's, as the mux serves it.
func TestListResourcesBorrowTheManagedResourceSchemas(t *testing.T) {
	ctx := context.Background()
	server, err := MuxProviderServer(ctx)
	if err != nil {
		t.Fatalf("building the mux server: %s", err)
	}
	schemaResp, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("reading the provider schema: %s", err)
	}
	identityResp, err := server.GetResourceIdentitySchemas(ctx, &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		t.Fatalf("reading the identity schemas: %s", err)
	}

	identityAttributes := map[string]string{
		"minio_s3_bucket":           "bucket",
		"minio_iam_user":            "name",
		"minio_iam_group":           "name",
		"minio_iam_policy":          "name",
		"minio_iam_service_account": "access_key",
	}
	for _, newListResource := range NewFrameworkProvider().(*frameworkProvider).ListResources(ctx) {
		lr := newListResource()
		var metadata resource.MetadataResponse
		lr.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "minio"}, &metadata)

		var raw list.RawV6SchemaResponse
		lr.(list.ListResourceWithRawV6Schemas).RawV6Schemas(ctx, list.RawV6SchemaRequest{}, &raw)
		if raw.ProtoV6Schema == nil || raw.ProtoV6IdentitySchema == nil {
			t.Fatalf("%s: RawV6Schemas returned no schema", metadata.TypeName)
		}
		served := schemaResp.ResourceSchemas[metadata.TypeName]
		if served == nil || !raw.ProtoV6Schema.ValueType().Equal(served.ValueType()) {
			t.Errorf("%s: list resource schema differs from the managed resource schema", metadata.TypeName)
		}
		if got := raw.ProtoV6IdentitySchema.IdentityAttributes; len(got) != 1 || got[0].Name != identityAttributes[metadata.TypeName] {
			t.Errorf("%s: identity attributes = %v, want only %q", metadata.TypeName, got, identityAttributes[metadata.TypeName])
		}
		if servedIdentity := identityResp.IdentitySchemas[metadata.TypeName]; servedIdentity == nil || len(servedIdentity.IdentityAttributes) != 1 {
			t.Errorf("%s: the mux serves no matching identity schema", metadata.TypeName)
		}
	}
}
