package minio

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// Like TestAccMinioPoolRebalance_basic, this needs a MinIO deployment with
// more than one server pool, which the docker-compose instances are not. One
// pool must also be fuller than the deployment average, for example a pool
// filled with data before a second one is added: MinIO moves data only out of
// such pools, and a rebalance of balanced pools completes without any pool
// reaching "Completed", which would prove nothing about the wait.
func TestAccMinioPoolRebalanceStartAction_waitsForCompletion(t *testing.T) {
	if os.Getenv("SKIP_REBALANCE_TEST") != "0" {
		t.Skip("skipping rebalance test (requires multi-pool MinIO); set SKIP_REBALANCE_TEST=0 to enable")
	}

	// Sequential on purpose: only one rebalance can run on a deployment.
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			testAccRequireTerraform(t, 1, 14)
		},
		ProtoV6ProviderFactories: testAccMuxProviderFactories(),
		CheckDestroy: func(*terraform.State) error {
			if err := testAccClient().S3Admin.RebalanceStop(context.Background()); err != nil && !isRebalanceNotFoundError(err) {
				return fmt.Errorf("stopping the rebalance: %w", err)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: `
action "minio_pool_rebalance_start" "rebalance" {
  config {
    wait_for_completion = true
    timeout             = "10m"
  }
}

resource "terraform_data" "rebalance" {
  input = "rebalance"

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.minio_pool_rebalance_start.rebalance]
    }
  }
}
`,
				Check: func(*terraform.State) error {
					status, err := testAccClient().S3Admin.RebalanceStatus(context.Background())
					if err != nil {
						return fmt.Errorf("reading the rebalance status: %w", err)
					}
					if status.ID == "" || len(status.Pools) < 2 {
						return fmt.Errorf("rebalance status = %+v, want a rebalance over at least two pools", status)
					}
					completed := 0
					for _, pool := range status.Pools {
						switch pool.Status {
						case "Completed":
							completed++
						case "None":
						default:
							return fmt.Errorf("pool %d is %q after the action waited for completion", pool.ID, pool.Status)
						}
					}
					if completed == 0 {
						return fmt.Errorf("no pool took part in the rebalance (status %+v); the test needs a pool fuller than the deployment average", status)
					}
					return nil
				},
			},
		},
	})
}
