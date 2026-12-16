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

type expectServiceAccountIdentityOnServer struct {
	address    string
	targetUser string
}

func TestAccMinioServiceAccount_identity(t *testing.T) {
	user := "tfacc-sa-ident-" + acctest.RandString(8)
	address := "minio_iam_service_account.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccIdentityTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		CheckDestroy:             testAccCheckServerObjectGone("IAM user", user, testAccIAMUserExists),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioServiceAccountIdentityConfig(user),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"access_key": knownvalue.NotNull(),
					}),
					expectServiceAccountIdentityOnServer{address: address, targetUser: user},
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
				ImportStateVerifyIgnore: []string{"update_secret", "secret_key"},
			},
		},
	})
}

func TestAccMinioServiceAccount_importByIdentity(t *testing.T) {
	user := "tfacc-sa-adopt-" + acctest.RandString(8)
	accessKey := "tfaccsa" + acctest.RandString(8)
	address := "minio_iam_service_account.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccIdentityTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		CheckDestroy:             testAccCheckServerObjectGone("service account", accessKey, testAccServiceAccountExists),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					ctx := context.Background()
					admin := testAccMustClient(t).S3Admin
					if err := admin.AddUser(ctx, user, "tfacc-"+acctest.RandString(16)); err != nil {
						t.Fatalf("creating IAM user %q outside Terraform: %s", user, err)
					}
					t.Cleanup(func() {
						if err := admin.RemoveUser(context.Background(), user); err != nil {
							t.Errorf("removing IAM user %q: %s", user, err)
						}
					})
					_, err := admin.AddServiceAccount(ctx, madmin.AddServiceAccountReq{
						TargetUser: user,
						AccessKey:  accessKey,
						SecretKey:  "tfacc-" + acctest.RandString(24),
					})
					if err != nil {
						t.Fatalf("creating service account %q outside Terraform: %s", accessKey, err)
					}
				},
				Config: fmt.Sprintf(`
import {
  to       = minio_iam_service_account.test
  identity = {
    access_key = %[1]q
  }
}

resource "minio_iam_service_account" "test" {
  target_user = %[2]q
}
`, accessKey, user),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(address, plancheck.ResourceActionNoop),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"access_key": knownvalue.StringExact(accessKey),
					}),
					statecheck.ExpectKnownValue(address, tfjsonpath.New("id"), knownvalue.StringExact(accessKey)),
					statecheck.ExpectKnownValue(address, tfjsonpath.New("access_key"), knownvalue.StringExact(accessKey)),
					statecheck.ExpectKnownValue(address, tfjsonpath.New("target_user"), knownvalue.StringExact(user)),
				},
			},
		},
	})
}

func TestAccMinioServiceAccount_identityAfterUpgrade(t *testing.T) {
	user := "tfacc-sa-upgr-" + acctest.RandString(8)
	address := "minio_iam_service_account.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:               func() { testAccPreCheck(t) },
		TerraformVersionChecks: testAccIdentityTerraformVersionChecks,
		CheckDestroy:           testAccCheckServerObjectGone("IAM user", user, testAccIAMUserExists),
		Steps: []resource.TestStep{
			{
				ProtoV6ProviderFactories: testAccProviderFactoriesWithoutIdentity("minio_iam_service_account"),
				Config:                   testAccMinioServiceAccountIdentityConfig(user),
			},
			{
				ProtoV6ProviderFactories: testAccProviderFactories(),
				Config:                   testAccMinioServiceAccountIdentityConfig(user),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectEmptyPlan(),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"access_key": knownvalue.NotNull(),
					}),
					expectServiceAccountIdentityOnServer{address: address, targetUser: user},
				},
			},
		},
	})
}

// CheckState asserts that the identity names the one service account the
// server lists for the target user. The access key is generated by the
// server, so the server is the only independent source of the expected value.
func (e expectServiceAccountIdentityOnServer) CheckState(ctx context.Context, req statecheck.CheckStateRequest, resp *statecheck.CheckStateResponse) {
	if req.State == nil || req.State.Values == nil || req.State.Values.RootModule == nil {
		resp.Error = fmt.Errorf("%s: state has no root module", e.address)
		return
	}
	var identity map[string]interface{}
	for _, r := range req.State.Values.RootModule.Resources {
		if r.Address == e.address {
			identity = r.IdentityValues
		}
	}
	accessKey, _ := identity["access_key"].(string)
	if accessKey == "" {
		resp.Error = fmt.Errorf("%s: identity has no access_key: %v", e.address, identity)
		return
	}

	client, err := testAccClient()
	if err != nil {
		resp.Error = err
		return
	}
	listed, err := client.S3Admin.ListServiceAccounts(ctx, e.targetUser)
	if err != nil {
		resp.Error = fmt.Errorf("listing service accounts of %q: %w", e.targetUser, err)
		return
	}
	if len(listed.Accounts) != 1 || listed.Accounts[0].AccessKey != accessKey {
		resp.Error = fmt.Errorf("%s: identity access_key is %q, but the server lists %+v for %q", e.address, accessKey, listed.Accounts, e.targetUser)
	}
}

func testAccMinioServiceAccountIdentityConfig(user string) string {
	return fmt.Sprintf(`
resource "minio_iam_user" "owner" {
  name = %q
}

resource "minio_iam_service_account" "test" {
  target_user = minio_iam_user.owner.name
}
`, user)
}

func testAccServiceAccountExists(ctx context.Context, client *minio.S3MinioClient, accessKey string) (bool, error) {
	_, err := client.S3Admin.InfoServiceAccount(ctx, accessKey)
	// The server answers a missing service account with the generic
	// XMinioInvalidIAMCredentials code (ErrAdminServiceAccountNotFound in
	// cmd/api-errors.go), so the message is what tells it apart.
	if isAdminErrorCode(err, "XMinioInvalidIAMCredentials") && strings.Contains(err.Error(), "service account is not found") {
		return false, nil
	}
	return err == nil, err
}
