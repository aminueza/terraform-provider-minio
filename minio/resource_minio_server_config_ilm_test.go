package minio

import (
	"context"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

// The ilm subsystem is a server-wide singleton: these tests stay sequential
// resource.Test calls, and the server checks restart the primary test server.

// testAccCheckServerILMDefaults asserts the values ilm.DefaultKVS seeds in
// MinIO (internal/config/ilm/ilm.go).
var testAccCheckServerILMDefaults = testAccCheckServerStoredTarget("ilm", "", map[string]string{
	"transition_workers": "100",
	"expiration_workers": "100",
})

func TestAccMinioServerConfigILM_basic(t *testing.T) {
	resourceName := "minio_server_config_ilm.test"

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerILMDefaults,
		Steps: []resource.TestStep{
			{
				Config: `
resource "minio_server_config_ilm" "test" {
  transition_workers = 10
  expiration_workers = 20
}`,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "transition_workers", "10"),
					resource.TestCheckResourceAttr(resourceName, "expiration_workers", "20"),
					resource.TestCheckResourceAttr(resourceName, "restart_required", "false"),
					testAccCheckServerStoredTarget("ilm", "", map[string]string{
						"transition_workers": "10",
						"expiration_workers": "20",
					}),
				),
			},
			{
				ResourceName:            resourceName,
				ImportState:             true,
				ImportStateId:           "ilm",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"restart_required"},
			},
		},
	})
}

func TestAccMinioServerConfigILM_update(t *testing.T) {
	resourceName := "minio_server_config_ilm.test"

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerILMDefaults,
		Steps: []resource.TestStep{
			{
				Config: `
resource "minio_server_config_ilm" "test" {
  transition_workers = 10
  expiration_workers = 20
}`,
				Check: testAccCheckServerStoredTarget("ilm", "", map[string]string{
					"transition_workers": "10",
					"expiration_workers": "20",
				}),
			},
			{
				// Removing expiration_workers puts the MinIO default back.
				Config: `
resource "minio_server_config_ilm" "test" {
  transition_workers = 50
}`,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "transition_workers", "50"),
					resource.TestCheckResourceAttr(resourceName, "expiration_workers", "100"),
					testAccCheckServerStoredTarget("ilm", "", map[string]string{
						"transition_workers": "50",
						"expiration_workers": "100",
					}),
				),
			},
			{
				Config: `
resource "minio_server_config_ilm" "test" {}`,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "transition_workers", "100"),
					resource.TestCheckResourceAttr(resourceName, "expiration_workers", "100"),
					testAccCheckServerILMDefaults,
				),
			},
		},
	})
}

// A count changed outside Terraform shows up in the next plan and the apply
// writes the configured value back.
func TestAccMinioServerConfigILM_drift(t *testing.T) {
	resourceName := "minio_server_config_ilm.test"
	config := `
resource "minio_server_config_ilm" "test" {
  transition_workers = 10
}`

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerILMDefaults,
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig:          func() { testAccSetServerConfigKV(t, "ilm transition_workers=7 expiration_workers=abc") },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "transition_workers", "10"),
					resource.TestCheckResourceAttr(resourceName, "expiration_workers", "100"),
					testAccCheckServerStoredTarget("ilm", "", map[string]string{
						"transition_workers": "10",
						"expiration_workers": "100",
					}),
				),
			},
		},
	})
}

func TestAccMinioServerConfigILM_invalid(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: `
resource "minio_server_config_ilm" "test" {
  transition_workers = 0
}`,
				ExpectError: regexp.MustCompile(`expected transition_workers to be at least \(1\), got 0`),
			},
			{
				Config: `
resource "minio_server_config_ilm" "test" {
  expiration_workers = -5
}`,
				ExpectError: regexp.MustCompile(`expected expiration_workers to be at least \(1\), got -5`),
			},
		},
	})
}

// testAccSetServerConfigKV writes a config subsystem outside Terraform, as an
// operator running mc admin config set would. MinIO stores the value before
// it applies a dynamic subsystem, so an apply error is ignored here: the
// tests use it to store values the server cannot apply.
func testAccSetServerConfigKV(t *testing.T, kv string) {
	t.Helper()
	if _, err := testAccClient().S3Admin.SetConfigKV(context.Background(), kv); err != nil {
		t.Logf("set-config-kv %q returned: %v", kv, err)
	}
}

func TestBuildServerConfigILMCfgData(t *testing.T) {
	got := buildServerConfigILMCfgData(&S3MinioServerConfigILM{TransitionWorkers: 10, ExpirationWorkers: 250})
	want := "transition_workers=10 expiration_workers=250"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestParseServerConfigILMWorkers(t *testing.T) {
	tests := []struct {
		value string
		want  int
	}{
		{"", 100},
		{"25", 25},
		{"-1", -1},
		{"abc", 0},
	}
	for _, tc := range tests {
		if got := parseServerConfigILMWorkers(context.Background(), "transition_workers", tc.value, 100); got != tc.want {
			t.Errorf("parseServerConfigILMWorkers(%q) = %d, want %d", tc.value, got, tc.want)
		}
	}
}
