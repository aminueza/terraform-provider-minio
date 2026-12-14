package minio

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

// The drive subsystem is a server-wide singleton: these tests stay
// sequential resource.Test calls, and the server checks restart the primary
// test server.

// testAccCheckServerDriveDefaults asserts the value drive.DefaultKVS seeds
// in MinIO (internal/config/drive/drive.go).
var testAccCheckServerDriveDefaults = testAccCheckServerStoredTarget("drive", "", map[string]string{
	"max_timeout": "30s",
})

func TestAccMinioServerConfigDrive_basic(t *testing.T) {
	resourceName := "minio_server_config_drive.test"

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerDriveDefaults,
		Steps: []resource.TestStep{
			{
				Config: `
resource "minio_server_config_drive" "test" {
  max_timeout = "45s"
}`,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "max_timeout", "45s"),
					resource.TestCheckResourceAttr(resourceName, "restart_required", "false"),
					testAccCheckServerStoredTarget("drive", "", map[string]string{
						"max_timeout": "45s",
					}),
				),
			},
			{
				ResourceName:            resourceName,
				ImportState:             true,
				ImportStateId:           "drive",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"restart_required"},
			},
		},
	})
}

func TestAccMinioServerConfigDrive_update(t *testing.T) {
	resourceName := "minio_server_config_drive.test"

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerDriveDefaults,
		Steps: []resource.TestStep{
			{
				Config: `
resource "minio_server_config_drive" "test" {
  max_timeout = "45s"
}`,
			},
			{
				Config: `
resource "minio_server_config_drive" "test" {
  max_timeout = "2m"
}`,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "max_timeout", "2m"),
					testAccCheckServerStoredTarget("drive", "", map[string]string{
						"max_timeout": "2m",
					}),
				),
			},
			{
				// Another spelling of the stored duration is not a change.
				Config: `
resource "minio_server_config_drive" "test" {
  max_timeout = "120s"
}`,
				PlanOnly: true,
			},
			{
				// Removing max_timeout puts the MinIO default back.
				Config: `
resource "minio_server_config_drive" "test" {}`,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "max_timeout", "30s"),
					testAccCheckServerDriveDefaults,
				),
			},
		},
	})
}

// A timeout changed outside Terraform shows up in the next plan and the
// apply writes the configured value back. The 500ms written here is one
// MinIO stores without an error and then ignores.
func TestAccMinioServerConfigDrive_drift(t *testing.T) {
	resourceName := "minio_server_config_drive.test"
	config := `
resource "minio_server_config_drive" "test" {
  max_timeout = "45s"
}`

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerDriveDefaults,
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig:          func() { testAccSetServerConfigKV(t, "drive max_timeout=500ms") },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "max_timeout", "45s"),
					testAccCheckServerStoredTarget("drive", "", map[string]string{
						"max_timeout": "45s",
					}),
				),
			},
		},
	})
}

func TestAccMinioServerConfigDrive_invalid(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: `
resource "minio_server_config_drive" "test" {
  max_timeout = "1s"
}`,
				ExpectError: regexp.MustCompile(`max_timeout must be longer than 1s, got: "1s"`),
			},
			{
				Config: `
resource "minio_server_config_drive" "test" {
  max_timeout = "30"
}`,
				ExpectError: regexp.MustCompile(`max_timeout must be a valid duration`),
			},
		},
	})
}

func TestValidateServerConfigDriveMaxTimeout(t *testing.T) {
	for _, value := range []string{"1001ms", "2s", "30s", "5m"} {
		if diags := validateServerConfigDriveMaxTimeout(value, nil); diags.HasError() {
			t.Errorf("%q: unexpected error %v", value, diags)
		}
	}
	for _, value := range []string{"", "abc", "30", "-5s", "0s", "500ms", "1s"} {
		if diags := validateServerConfigDriveMaxTimeout(value, nil); !diags.HasError() {
			t.Errorf("%q: expected an error", value)
		}
	}
}
