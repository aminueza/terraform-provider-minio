package minio

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

// The batch subsystem is a server-wide singleton: these tests stay
// sequential resource.Test calls, and the server checks restart the primary
// test server.

// testAccCheckServerBatchDefaults asserts the values batch.DefaultKVS seeds
// in MinIO (internal/config/batch/batch.go).
var testAccCheckServerBatchDefaults = testAccCheckServerStoredTarget("batch", "", map[string]string{
	"replication_workers_wait": "0ms",
	"keyrotation_workers_wait": "0ms",
	"expiration_workers_wait":  "0ms",
})

func TestAccMinioServerConfigBatch_basic(t *testing.T) {
	resourceName := "minio_server_config_batch.test"

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerBatchDefaults,
		Steps: []resource.TestStep{
			{
				Config: `
resource "minio_server_config_batch" "test" {
  replication_workers_wait = "250ms"
  keyrotation_workers_wait = "1s"
  expiration_workers_wait  = "2m"
}`,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "replication_workers_wait", "250ms"),
					resource.TestCheckResourceAttr(resourceName, "keyrotation_workers_wait", "1s"),
					resource.TestCheckResourceAttr(resourceName, "expiration_workers_wait", "2m"),
					resource.TestCheckResourceAttr(resourceName, "restart_required", "false"),
					testAccCheckServerStoredTarget("batch", "", map[string]string{
						"replication_workers_wait": "250ms",
						"keyrotation_workers_wait": "1s",
						"expiration_workers_wait":  "2m",
					}),
				),
			},
			{
				ResourceName:            resourceName,
				ImportState:             true,
				ImportStateId:           "batch",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"restart_required"},
			},
		},
	})
}

func TestAccMinioServerConfigBatch_update(t *testing.T) {
	resourceName := "minio_server_config_batch.test"

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerBatchDefaults,
		Steps: []resource.TestStep{
			{
				Config: `
resource "minio_server_config_batch" "test" {
  replication_workers_wait = "250ms"
  keyrotation_workers_wait = "1s"
  expiration_workers_wait  = "2m"
}`,
			},
			{
				// The removed attributes go back to the MinIO default.
				Config: `
resource "minio_server_config_batch" "test" {
  expiration_workers_wait = "5s"
}`,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "replication_workers_wait", "0ms"),
					resource.TestCheckResourceAttr(resourceName, "keyrotation_workers_wait", "0ms"),
					resource.TestCheckResourceAttr(resourceName, "expiration_workers_wait", "5s"),
					testAccCheckServerStoredTarget("batch", "", map[string]string{
						"replication_workers_wait": "0ms",
						"keyrotation_workers_wait": "0ms",
						"expiration_workers_wait":  "5s",
					}),
				),
			},
			{
				// Another spelling of the stored duration is not a change.
				Config: `
resource "minio_server_config_batch" "test" {
  expiration_workers_wait = "5000ms"
}`,
				PlanOnly: true,
			},
		},
	})
}

// A wait changed outside Terraform shows up in the next plan and the apply
// writes the configured value back.
func TestAccMinioServerConfigBatch_drift(t *testing.T) {
	resourceName := "minio_server_config_batch.test"
	config := `
resource "minio_server_config_batch" "test" {
  replication_workers_wait = "100ms"
}`

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerBatchDefaults,
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig:          func() { testAccSetServerConfigKV(t, "batch keyrotation_workers_wait=3s") },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "keyrotation_workers_wait", "0ms"),
					testAccCheckServerStoredTarget("batch", "", map[string]string{
						"replication_workers_wait": "100ms",
						"keyrotation_workers_wait": "0ms",
					}),
				),
			},
		},
	})
}

func TestAccMinioServerConfigBatch_invalid(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: `
resource "minio_server_config_batch" "test" {
  replication_workers_wait = "-1s"
}`,
				ExpectError: regexp.MustCompile(`replication_workers_wait must not be a negative duration, got: "-1s"`),
			},
			{
				Config: `
resource "minio_server_config_batch" "test" {
  expiration_workers_wait = "10"
}`,
				ExpectError: regexp.MustCompile(`expiration_workers_wait must be a valid duration`),
			},
		},
	})
}

func TestBuildServerConfigBatchCfgData(t *testing.T) {
	got := buildServerConfigBatchCfgData(&S3MinioServerConfigBatch{
		ReplicationWorkersWait: "250ms",
		KeyRotationWorkersWait: "0ms",
		ExpirationWorkersWait:  "1m",
	})
	want := "replication_workers_wait=250ms keyrotation_workers_wait=0ms expiration_workers_wait=1m"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSuppressEquivalentDurationDiff(t *testing.T) {
	tests := []struct {
		oldValue, newValue string
		want               bool
	}{
		{"0ms", "0s", true},
		{"60s", "1m", true},
		{"1s", "2s", false},
		{"0ms", "", false},
		{"abc", "abc", false},
	}
	for _, tc := range tests {
		if got := suppressEquivalentDurationDiff("", tc.oldValue, tc.newValue, nil); got != tc.want {
			t.Errorf("suppressEquivalentDurationDiff(%q, %q) = %v, want %v", tc.oldValue, tc.newValue, got, tc.want)
		}
	}
}
