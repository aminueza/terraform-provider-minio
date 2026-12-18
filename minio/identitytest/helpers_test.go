// Package identitytest holds the acceptance tests for resource identity and
// for the list resources built on it.
//
// They live outside package minio because they need terraform-plugin-testing
// (import blocks by identity, identity state checks, query steps), and its helper/resource
// package cannot be linked into the same test binary as the SDK's
// helper/resource that the rest of the suite uses: both register a -sweep
// flag at init and the second registration panics.
package identitytest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/aminueza/terraform-provider-minio/v3/minio"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	sdkterraform "github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
	"github.com/minio/madmin-go/v4"
)

type identityHidingProviderServer struct {
	tfprotov6.ProviderServer
	resourceType string
}

var (
	testAccClientOnce sync.Once
	testAccClientVal  *minio.S3MinioClient
	testAccClientErr  error
)

// testAccIdentityTerraformVersionChecks skips below Terraform 1.12, the first
// release with resource identity and import blocks that take one.
var testAccIdentityTerraformVersionChecks = []tfversion.TerraformVersionCheck{
	tfversion.SkipBelow(tfversion.Version1_12_0),
}

func testAccPreCheck(t *testing.T) {
	t.Helper()
	for _, name := range []string{"MINIO_ENDPOINT", "MINIO_USER", "MINIO_PASSWORD", "MINIO_ENABLE_HTTPS"} {
		if os.Getenv(name) == "" {
			t.Fatalf("%s must be set for acceptance tests", name)
		}
	}
	if _, err := testAccClient(); err != nil {
		t.Fatal(err)
	}
}

func testAccProviderFactories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"minio": func() (tfprotov6.ProviderServer, error) {
			return minio.MuxProviderServer(context.Background())
		},
	}
}

// testAccProviderFactoriesWithoutIdentity serves the provider the way a
// release before resource identity support looked on the wire for one
// resource type: no identity schema, and no identity in any response. State
// written through it is what an upgrade from such a release starts from.
func testAccProviderFactoriesWithoutIdentity(resourceType string) map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"minio": func() (tfprotov6.ProviderServer, error) {
			server, err := minio.MuxProviderServer(context.Background())
			if err != nil {
				return nil, err
			}
			return identityHidingProviderServer{ProviderServer: server, resourceType: resourceType}, nil
		},
	}
}

func (s identityHidingProviderServer) GetResourceIdentitySchemas(ctx context.Context, req *tfprotov6.GetResourceIdentitySchemasRequest) (*tfprotov6.GetResourceIdentitySchemasResponse, error) {
	resp, err := s.ProviderServer.GetResourceIdentitySchemas(ctx, req)
	if resp != nil {
		delete(resp.IdentitySchemas, s.resourceType)
	}
	return resp, err
}

func (s identityHidingProviderServer) ReadResource(ctx context.Context, req *tfprotov6.ReadResourceRequest) (*tfprotov6.ReadResourceResponse, error) {
	resp, err := s.ProviderServer.ReadResource(ctx, req)
	if resp != nil && req.TypeName == s.resourceType {
		resp.NewIdentity = nil
	}
	return resp, err
}

func (s identityHidingProviderServer) PlanResourceChange(ctx context.Context, req *tfprotov6.PlanResourceChangeRequest) (*tfprotov6.PlanResourceChangeResponse, error) {
	resp, err := s.ProviderServer.PlanResourceChange(ctx, req)
	if resp != nil && req.TypeName == s.resourceType {
		resp.PlannedIdentity = nil
	}
	return resp, err
}

func (s identityHidingProviderServer) ApplyResourceChange(ctx context.Context, req *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	resp, err := s.ProviderServer.ApplyResourceChange(ctx, req)
	if resp != nil && req.TypeName == s.resourceType {
		resp.NewIdentity = nil
	}
	return resp, err
}

func (s identityHidingProviderServer) ImportResourceState(ctx context.Context, req *tfprotov6.ImportResourceStateRequest) (*tfprotov6.ImportResourceStateResponse, error) {
	resp, err := s.ProviderServer.ImportResourceState(ctx, req)
	if resp != nil && req.TypeName == s.resourceType {
		for _, imported := range resp.ImportedResources {
			imported.Identity = nil
		}
	}
	return resp, err
}

// testAccClient configures the provider from the MINIO_* environment, as the
// tests in package minio do, so the checks talk to the server with the same
// client setup the resources use.
func testAccClient() (*minio.S3MinioClient, error) {
	testAccClientOnce.Do(func() {
		p := minio.Provider()
		if diags := p.Configure(context.Background(), sdkterraform.NewResourceConfigRaw(nil)); diags.HasError() {
			testAccClientErr = fmt.Errorf("configuring the MINIO_* test client: %v", diags)
			return
		}
		client, ok := p.Meta().(*minio.S3MinioClient)
		if !ok {
			testAccClientErr = fmt.Errorf("configuring the MINIO_* test client: provider meta is %T", p.Meta())
			return
		}
		testAccClientVal = client
	})
	return testAccClientVal, testAccClientErr
}

func testAccMustClient(t *testing.T) *minio.S3MinioClient {
	t.Helper()
	client, err := testAccClient()
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// testAccCheckServerObjectGone returns a destroy check that asks the server
// for the object by its literal name.
func testAccCheckServerObjectGone(kind string, name string, exists func(ctx context.Context, client *minio.S3MinioClient, name string) (bool, error)) func(*terraform.State) error {
	return func(*terraform.State) error {
		client, err := testAccClient()
		if err != nil {
			return err
		}
		found, err := exists(context.Background(), client, name)
		if err != nil {
			return fmt.Errorf("checking whether %s %q still exists: %w", kind, name, err)
		}
		if found {
			return fmt.Errorf("%s %q still exists after destroy", kind, name)
		}
		return nil
	}
}

func isAdminErrorCode(err error, code string) bool {
	var adminErr madmin.ErrorResponse
	return errors.As(err, &adminErr) && adminErr.Code == code
}
