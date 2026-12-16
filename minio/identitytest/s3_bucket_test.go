package identitytest

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/aminueza/terraform-provider-minio/v3/minio"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	miniogo "github.com/minio/minio-go/v7"
)

func TestAccMinioS3Bucket_identity(t *testing.T) {
	name := "tfacc-bucket-ident-" + acctest.RandString(8)
	prefix := "tfacc-bkt-pfx-" + acctest.RandString(6) + "-"
	address := "minio_s3_bucket.test"
	prefixedAddress := "minio_s3_bucket.prefixed"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccIdentityTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		CheckDestroy:             testAccCheckServerObjectGone("bucket", name, testAccS3BucketExists),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioS3BucketIdentityConfig(name) + fmt.Sprintf(`
resource "minio_s3_bucket" "prefixed" {
  bucket_prefix = %q
}
`, prefix),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"bucket": knownvalue.StringExact(name),
					}),
					statecheck.ExpectIdentity(prefixedAddress, map[string]knownvalue.Check{
						"bucket": knownvalue.StringRegexp(regexp.MustCompile("^" + regexp.QuoteMeta(prefix) + "[0-9a-f]{26}$")),
					}),
					statecheck.ExpectIdentityValueMatchesStateAtPath(prefixedAddress, tfjsonpath.New("bucket"), tfjsonpath.New("id")),
				},
			},
			{
				ResourceName:    address,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				ResourceName:    address,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
			},
			{
				ResourceName:            address,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"force_destroy"},
			},
		},
	})
}

func TestAccMinioS3Bucket_importByIdentity(t *testing.T) {
	name := "tfacc-bucket-adopt-" + acctest.RandString(8)
	address := "minio_s3_bucket.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccIdentityTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		CheckDestroy:             testAccCheckServerObjectGone("bucket", name, testAccS3BucketExists),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					if err := testAccMustClient(t).S3Client.MakeBucket(context.Background(), name, miniogo.MakeBucketOptions{}); err != nil {
						t.Fatalf("creating bucket %q outside Terraform: %s", name, err)
					}
				},
				Config: fmt.Sprintf(`
import {
  to       = minio_s3_bucket.test
  identity = {
    bucket = %[1]q
  }
}
%[2]s`, name, testAccMinioS3BucketIdentityConfig(name)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(address, plancheck.ResourceActionNoop),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"bucket": knownvalue.StringExact(name),
					}),
					statecheck.ExpectKnownValue(address, tfjsonpath.New("id"), knownvalue.StringExact(name)),
					statecheck.ExpectKnownValue(address, tfjsonpath.New("bucket"), knownvalue.StringExact(name)),
				},
			},
		},
	})
}

func TestAccMinioS3Bucket_identityAfterUpgrade(t *testing.T) {
	name := "tfacc-bucket-upgr-" + acctest.RandString(8)
	address := "minio_s3_bucket.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:               func() { testAccPreCheck(t) },
		TerraformVersionChecks: testAccIdentityTerraformVersionChecks,
		CheckDestroy:           testAccCheckServerObjectGone("bucket", name, testAccS3BucketExists),
		Steps: []resource.TestStep{
			{
				ProtoV6ProviderFactories: testAccProviderFactoriesWithoutIdentity("minio_s3_bucket"),
				Config:                   testAccMinioS3BucketIdentityConfig(name),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(address, tfjsonpath.New("id"), knownvalue.StringExact(name)),
				},
			},
			{
				ProtoV6ProviderFactories: testAccProviderFactories(),
				Config:                   testAccMinioS3BucketIdentityConfig(name),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectEmptyPlan(),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"bucket": knownvalue.StringExact(name),
					}),
				},
			},
		},
	})
}

func testAccMinioS3BucketIdentityConfig(name string) string {
	return fmt.Sprintf(`
resource "minio_s3_bucket" "test" {
  bucket = %q
}
`, name)
}

func testAccS3BucketExists(ctx context.Context, client *minio.S3MinioClient, name string) (bool, error) {
	return client.S3Client.BucketExists(ctx, name)
}
