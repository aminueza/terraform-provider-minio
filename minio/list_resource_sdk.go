package minio

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/list"
	listschema "github.com/hashicorp/terraform-plugin-framework/list/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tfprotov5"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-mux/tf5to6server"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// loadSDKListSchemas takes the managed resource and identity schemas from
// the SDK provider through the same tf5to6server upgrade the mux serves, so
// a list result is built against the schemas Terraform holds for the managed
// resource rather than a second conversion that could drift from them.
var loadSDKListSchemas = sync.OnceValue(func() sdkListSchemas {
	ctx := context.Background()
	server, err := tf5to6server.UpgradeServer(ctx, func() tfprotov5.ProviderServer {
		return schema.NewGRPCProviderServer(Provider())
	})
	if err != nil {
		return sdkListSchemas{err: err}
	}
	schemaResp, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		return sdkListSchemas{err: err}
	}
	identityResp, err := server.GetResourceIdentitySchemas(ctx, &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		return sdkListSchemas{err: err}
	}
	return sdkListSchemas{resources: schemaResp.ResourceSchemas, identities: identityResp.IdentitySchemas}
})

func (r *sdkListResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = r.typeName
}

func (r *sdkListResource) ListResourceConfigSchema(_ context.Context, _ list.ListResourceSchemaRequest, resp *list.ListResourceSchemaResponse) {
	attributes := r.configAttributes
	if attributes == nil {
		attributes = map[string]listschema.Attribute{}
	}
	resp.Schema = listschema.Schema{
		Description: r.description,
		Attributes:  attributes,
	}
}

// RawV6Schemas leaves the response empty when the SDK schemas cannot be
// loaded; the framework then reports the list resource as having no managed
// resource, which names the type, instead of serving results built against a
// guessed schema.
func (r *sdkListResource) RawV6Schemas(_ context.Context, _ list.RawV6SchemaRequest, resp *list.RawV6SchemaResponse) {
	schemas := loadSDKListSchemas()
	if schemas.err != nil {
		return
	}
	resp.ProtoV6Schema = schemas.resources[r.typeName]
	resp.ProtoV6IdentitySchema = schemas.identities[r.typeName]
}

func (r *sdkListResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.config = providerDataConfig(req.ProviderData, &resp.Diagnostics)
}

func (r *sdkListResource) List(ctx context.Context, req list.ListRequest, stream *list.ListResultsStream) {
	var diags diag.Diagnostics
	client := actionClient(ctx, r.config, &diags)
	if client == nil {
		stream.Results = list.ListResultsStreamDiagnostics(diags)
		return
	}

	names := r.enumerate(ctx, client, req, &diags)
	if diags.HasError() {
		stream.Results = list.ListResultsStreamDiagnostics(diags)
		return
	}
	sort.Strings(names)
	if req.Limit > 0 && int64(len(names)) > req.Limit {
		names = names[:req.Limit]
	}

	var server tfprotov6.ProviderServer
	if req.IncludeResource {
		var err error
		server, err = sdkResourceServer(ctx, client)
		if err != nil {
			diags.AddError("Preparing to read "+r.typeName, err.Error())
			stream.Results = list.ListResultsStreamDiagnostics(diags)
			return
		}
	}

	stream.Results = func(push func(list.ListResult) bool) {
		if len(diags) > 0 && !push(list.ListResult{Diagnostics: diags}) {
			return
		}
		for _, name := range names {
			result := req.NewListResult(ctx)
			result.DisplayName = name
			result.Diagnostics.Append(result.Identity.SetAttribute(ctx, path.Root(r.identityAttribute), name)...)
			if server != nil && !result.Diagnostics.HasError() && !r.readResource(ctx, server, &result) {
				continue
			}
			if !push(result) {
				return
			}
		}
	}
}

// sdkResourceServer serves the SDK provider already configured with the
// client built from the framework provider's configuration, so a list result
// carries the state an import of the same object would store.
func sdkResourceServer(ctx context.Context, client *S3MinioClient) (tfprotov6.ProviderServer, error) {
	provider := Provider()
	provider.SetMeta(client)
	return tf5to6server.UpgradeServer(ctx, func() tfprotov5.ProviderServer {
		return schema.NewGRPCProviderServer(provider)
	})
}

// readResource fills result.Resource by importing the object by its
// identity and reading it, the two calls `terraform import` makes. It
// returns false when the object is gone by the time it is read, which drops
// it from the results: it was deleted after the listing, and a result
// without a resource would make -generate-config-out write an empty block.
func (r *sdkListResource) readResource(ctx context.Context, server tfprotov6.ProviderServer, result *list.ListResult) bool {
	identity, err := tfprotov6.NewDynamicValue(result.Identity.Raw.Type(), result.Identity.Raw)
	if err != nil {
		result.Diagnostics.AddError("Encoding the identity of "+result.DisplayName, err.Error())
		return true
	}

	importResp, err := server.ImportResourceState(ctx, &tfprotov6.ImportResourceStateRequest{
		TypeName: r.typeName,
		Identity: &tfprotov6.ResourceIdentityData{IdentityData: &identity},
	})
	if err != nil {
		result.Diagnostics.AddError("Importing "+result.DisplayName, err.Error())
		return true
	}
	appendProtoDiagnostics(&result.Diagnostics, importResp.Diagnostics)
	if result.Diagnostics.HasError() {
		return true
	}
	if len(importResp.ImportedResources) != 1 {
		result.Diagnostics.AddError(
			"Importing "+result.DisplayName,
			fmt.Sprintf("The import returned %d resources, expected 1. This is a bug in the provider.", len(importResp.ImportedResources)),
		)
		return true
	}
	imported := importResp.ImportedResources[0]

	readResp, err := server.ReadResource(ctx, &tfprotov6.ReadResourceRequest{
		TypeName:        r.typeName,
		CurrentState:    imported.State,
		CurrentIdentity: imported.Identity,
		Private:         imported.Private,
	})
	if err != nil {
		result.Diagnostics.AddError("Reading "+result.DisplayName, err.Error())
		return true
	}
	appendProtoDiagnostics(&result.Diagnostics, readResp.Diagnostics)
	if result.Diagnostics.HasError() {
		return true
	}
	if readResp.NewState == nil {
		return false
	}

	state, err := readResp.NewState.Unmarshal(result.Resource.Raw.Type())
	if err != nil {
		result.Diagnostics.AddError("Decoding the state of "+result.DisplayName, err.Error())
		return true
	}
	if state.IsNull() {
		return false
	}
	result.Resource.Raw = state
	return true
}

func appendProtoDiagnostics(diags *diag.Diagnostics, protoDiags []*tfprotov6.Diagnostic) {
	for _, d := range protoDiags {
		if d == nil {
			continue
		}
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			diags.AddError(d.Summary, d.Detail)
		} else {
			diags.AddWarning(d.Summary, d.Detail)
		}
	}
}
