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
)

const testAccIAMPolicyDocument = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:ListBucket"],"Resource":["arn:aws:s3:::tfacc-identity"]}]}`

func TestAccMinioIAMPolicy_identity(t *testing.T) {
	name := "tfacc-policy-ident-" + acctest.RandString(8)
	prefix := "tfacc-policy-pfx-" + acctest.RandString(6) + "-"
	address := "minio_iam_policy.test"
	prefixedAddress := "minio_iam_policy.prefixed"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccIdentityTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		CheckDestroy:             testAccCheckServerObjectGone("IAM policy", name, testAccIAMPolicyExists),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioIAMPolicyIdentityConfig(name) + fmt.Sprintf(`
resource "minio_iam_policy" "prefixed" {
  name_prefix = %q
  policy      = %q
}
`, prefix, testAccIAMPolicyDocument),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"name": knownvalue.StringExact(name),
					}),
					statecheck.ExpectIdentity(prefixedAddress, map[string]knownvalue.Check{
						"name": knownvalue.StringRegexp(regexp.MustCompile("^" + regexp.QuoteMeta(prefix) + "[0-9a-f]{26}$")),
					}),
					statecheck.ExpectIdentityValueMatchesStateAtPath(prefixedAddress, tfjsonpath.New("name"), tfjsonpath.New("id")),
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
				ResourceName:      address,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccMinioIAMPolicy_importByIdentity(t *testing.T) {
	name := "tfacc-policy-adopt-" + acctest.RandString(8)
	address := "minio_iam_policy.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccIdentityTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		CheckDestroy:             testAccCheckServerObjectGone("IAM policy", name, testAccIAMPolicyExists),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					if err := testAccMustClient(t).S3Admin.AddCannedPolicy(context.Background(), name, []byte(testAccIAMPolicyDocument)); err != nil {
						t.Fatalf("creating IAM policy %q outside Terraform: %s", name, err)
					}
				},
				Config: fmt.Sprintf(`
import {
  to       = minio_iam_policy.test
  identity = {
    name = %[1]q
  }
}
%[2]s`, name, testAccMinioIAMPolicyIdentityConfig(name)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(address, plancheck.ResourceActionNoop),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"name": knownvalue.StringExact(name),
					}),
					statecheck.ExpectKnownValue(address, tfjsonpath.New("id"), knownvalue.StringExact(name)),
					statecheck.ExpectKnownValue(address, tfjsonpath.New("name"), knownvalue.StringExact(name)),
				},
			},
		},
	})
}

func TestAccMinioIAMPolicy_identityAfterUpgrade(t *testing.T) {
	name := "tfacc-policy-upgr-" + acctest.RandString(8)
	address := "minio_iam_policy.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:               func() { testAccPreCheck(t) },
		TerraformVersionChecks: testAccIdentityTerraformVersionChecks,
		CheckDestroy:           testAccCheckServerObjectGone("IAM policy", name, testAccIAMPolicyExists),
		Steps: []resource.TestStep{
			{
				ProtoV6ProviderFactories: testAccProviderFactoriesWithoutIdentity("minio_iam_policy"),
				Config:                   testAccMinioIAMPolicyIdentityConfig(name),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(address, tfjsonpath.New("id"), knownvalue.StringExact(name)),
				},
			},
			{
				ProtoV6ProviderFactories: testAccProviderFactories(),
				Config:                   testAccMinioIAMPolicyIdentityConfig(name),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectEmptyPlan(),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"name": knownvalue.StringExact(name),
					}),
				},
			},
		},
	})
}

func testAccMinioIAMPolicyIdentityConfig(name string) string {
	return fmt.Sprintf(`
resource "minio_iam_policy" "test" {
  name   = %q
  policy = %q
}
`, name, testAccIAMPolicyDocument)
}

func testAccIAMPolicyExists(ctx context.Context, client *minio.S3MinioClient, name string) (bool, error) {
	_, err := client.S3Admin.InfoCannedPolicy(ctx, name)
	if isAdminErrorCode(err, "XMinioAdminNoSuchPolicy") {
		return false, nil
	}
	return err == nil, err
}
