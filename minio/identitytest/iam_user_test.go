package identitytest

import (
	"context"
	"fmt"
	"testing"

	"github.com/aminueza/terraform-provider-minio/v3/minio"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func TestAccMinioIAMUser_identity(t *testing.T) {
	name := "tfacc-user-ident-" + acctest.RandString(8)
	address := "minio_iam_user.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccIdentityTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		CheckDestroy:             testAccCheckServerObjectGone("IAM user", name, testAccIAMUserExists),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioIAMUserIdentityConfig(name),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"name": knownvalue.StringExact(name),
					}),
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
				ImportStateVerifyIgnore: []string{"secret", "update_secret", "force_destroy"},
			},
		},
	})
}

func TestAccMinioIAMUser_importByIdentity(t *testing.T) {
	name := "tfacc-user-adopt-" + acctest.RandString(8)
	address := "minio_iam_user.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccIdentityTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		CheckDestroy:             testAccCheckServerObjectGone("IAM user", name, testAccIAMUserExists),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					if err := testAccMustClient(t).S3Admin.AddUser(context.Background(), name, "tfacc-"+acctest.RandString(16)); err != nil {
						t.Fatalf("creating IAM user %q outside Terraform: %s", name, err)
					}
				},
				Config: fmt.Sprintf(`
import {
  to       = minio_iam_user.test
  identity = {
    name = %[1]q
  }
}
%[2]s`, name, testAccMinioIAMUserIdentityConfig(name)),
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
					statecheck.ExpectKnownValue(address, tfjsonpath.New("status"), knownvalue.StringExact("enabled")),
				},
			},
		},
	})
}

func TestAccMinioIAMUser_identityAfterUpgrade(t *testing.T) {
	name := "tfacc-user-upgr-" + acctest.RandString(8)
	address := "minio_iam_user.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:               func() { testAccPreCheck(t) },
		TerraformVersionChecks: testAccIdentityTerraformVersionChecks,
		CheckDestroy:           testAccCheckServerObjectGone("IAM user", name, testAccIAMUserExists),
		Steps: []resource.TestStep{
			{
				ProtoV6ProviderFactories: testAccProviderFactoriesWithoutIdentity("minio_iam_user"),
				Config:                   testAccMinioIAMUserIdentityConfig(name),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(address, tfjsonpath.New("id"), knownvalue.StringExact(name)),
				},
			},
			{
				ProtoV6ProviderFactories: testAccProviderFactories(),
				Config:                   testAccMinioIAMUserIdentityConfig(name),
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

func testAccMinioIAMUserIdentityConfig(name string) string {
	return fmt.Sprintf(`
resource "minio_iam_user" "test" {
  name = %q
}
`, name)
}

func testAccIAMUserExists(ctx context.Context, client *minio.S3MinioClient, name string) (bool, error) {
	_, err := client.S3Admin.GetUserInfo(ctx, name)
	if isAdminErrorCode(err, "XMinioAdminNoSuchUser") {
		return false, nil
	}
	return err == nil, err
}
