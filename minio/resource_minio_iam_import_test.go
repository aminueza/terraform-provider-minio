package minio

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

func TestResourceMinioIAMImport_schema(t *testing.T) {
	if err := resourceMinioIAMImport().InternalValidate(nil, true); err != nil {
		t.Fatalf("minio_iam_import schema invalid: %v", err)
	}
}

func TestAccResourceMinioIAMImport_roundTrip(t *testing.T) {
	const importName = "minio_iam_import.restore"
	policyName := acctest.RandomWithPrefix("tfacc-iam-import")

	// Sequential on purpose: the import replays a snapshot of the whole
	// server's IAM, so it would roll back users, policy mappings and group
	// members that parallel tests change between the export and the import.
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccIAMImportRoundTripConfig(policyName),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(importName, "id"),
					resource.TestCheckResourceAttrSet(importName, "sha256"),
				),
			},
		},
	})
}

func testAccIAMImportRoundTripConfig(policyName string) string {
	return fmt.Sprintf(`
resource "minio_iam_policy" "seed" {
  name   = %[1]q
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["s3:ListBucket"]
      Resource = ["arn:aws:s3:::*"]
    }]
  })
}

data "minio_iam_export" "snapshot" {
  depends_on = [minio_iam_policy.seed]
}

resource "minio_iam_import" "restore" {
  iam_data = data.minio_iam_export.snapshot.iam_data

  lifecycle {
    ignore_changes = [iam_data]
  }
}
`, policyName)
}

func TestAccResourceMinioIAMImport_update(t *testing.T) {
	const importName = "minio_iam_import.restore"
	policyA := acctest.RandomWithPrefix("tfacc-iam-upd-a")
	policyB := acctest.RandomWithPrefix("tfacc-iam-upd-b")

	// Sequential on purpose: see TestAccResourceMinioIAMImport_roundTrip.
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccIAMImportOnePolicyConfig(policyA),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(importName, "id"),
					resource.TestCheckResourceAttrSet(importName, "sha256"),
				),
			},
			{
				Config: testAccIAMImportTwoPoliciesConfig(policyA, policyB),
				Taint:  []string{importName},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(importName, "id"),
					resource.TestCheckResourceAttrSet(importName, "sha256"),
				),
			},
		},
	})
}

func testAccIAMImportOnePolicyConfig(policyA string) string {
	return fmt.Sprintf(`
resource "minio_iam_policy" "policy_a" {
  name   = %[1]q
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["s3:ListBucket"]
      Resource = ["arn:aws:s3:::*"]
    }]
  })
}

data "minio_iam_export" "snapshot" {
  depends_on = [minio_iam_policy.policy_a]
}

resource "minio_iam_import" "restore" {
  iam_data = data.minio_iam_export.snapshot.iam_data

  lifecycle {
    ignore_changes = [iam_data]
  }
}
`, policyA)
}

func testAccIAMImportTwoPoliciesConfig(policyA, policyB string) string {
	return fmt.Sprintf(`
resource "minio_iam_policy" "policy_a" {
  name   = %[1]q
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["s3:ListBucket"]
      Resource = ["arn:aws:s3:::*"]
    }]
  })
}

resource "minio_iam_policy" "policy_b" {
  name   = %[2]q
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["s3:GetObject"]
      Resource = ["arn:aws:s3:::*"]
    }]
  })
}

data "minio_iam_export" "snapshot" {
  depends_on = [minio_iam_policy.policy_a, minio_iam_policy.policy_b]
}

resource "minio_iam_import" "restore" {
  iam_data = data.minio_iam_export.snapshot.iam_data

  lifecycle {
    ignore_changes = [iam_data]
  }
}
`, policyA, policyB)
}
