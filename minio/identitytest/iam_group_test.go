package identitytest

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/aminueza/terraform-provider-minio/v3/minio"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/minio/madmin-go/v4"
)

func TestAccMinioIAMGroup_identity(t *testing.T) {
	name := "tfacc-group-ident-" + acctest.RandString(8)
	address := "minio_iam_group.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccIdentityTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		CheckDestroy:             testAccCheckServerObjectGone("IAM group", name, testAccIAMGroupExists),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioIAMGroupIdentityConfig(name),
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
				ImportStateVerifyIgnore: []string{"force_destroy"},
			},
		},
	})
}

func TestAccMinioIAMGroup_importByIdentity(t *testing.T) {
	name := "tfacc-group-adopt-" + acctest.RandString(8)
	address := "minio_iam_group.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccIdentityTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		CheckDestroy:             testAccCheckServerObjectGone("IAM group", name, testAccIAMGroupExists),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					err := testAccMustClient(t).S3Admin.UpdateGroupMembers(context.Background(), madmin.GroupAddRemove{
						Group:   name,
						Members: []string{},
					})
					if err != nil {
						t.Fatalf("creating IAM group %q outside Terraform: %s", name, err)
					}
				},
				Config: fmt.Sprintf(`
import {
  to       = minio_iam_group.test
  identity = {
    name = %[1]q
  }
}
%[2]s`, name, testAccMinioIAMGroupIdentityConfig(name)),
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
					statecheck.ExpectKnownValue(address, tfjsonpath.New("group_name"), knownvalue.StringExact(name)),
				},
			},
		},
	})
}

func TestAccMinioIAMGroup_identityAfterUpgrade(t *testing.T) {
	name := "tfacc-group-upgr-" + acctest.RandString(8)
	address := "minio_iam_group.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:               func() { testAccPreCheck(t) },
		TerraformVersionChecks: testAccIdentityTerraformVersionChecks,
		CheckDestroy:           testAccCheckServerObjectGone("IAM group", name, testAccIAMGroupExists),
		Steps: []resource.TestStep{
			{
				ProtoV6ProviderFactories: testAccProviderFactoriesWithoutIdentity("minio_iam_group"),
				Config:                   testAccMinioIAMGroupIdentityConfig(name),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(address, tfjsonpath.New("id"), knownvalue.StringExact(name)),
				},
			},
			{
				ProtoV6ProviderFactories: testAccProviderFactories(),
				Config:                   testAccMinioIAMGroupIdentityConfig(name),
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

func testAccMinioIAMGroupIdentityConfig(name string) string {
	return fmt.Sprintf(`
resource "minio_iam_group" "test" {
  name = %q
}
`, name)
}

func testAccIAMGroupExists(ctx context.Context, client *minio.S3MinioClient, name string) (bool, error) {
	_, err := client.S3Admin.GetGroupDescription(ctx, name)
	if isAdminErrorCode(err, "XMinioAdminNoSuchGroup") || (err != nil && strings.Contains(strings.ToLower(err.Error()), "group does not exist")) {
		return false, nil
	}
	return err == nil, err
}
