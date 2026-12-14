package minio

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/minio/madmin-go/v4"
)

func TestAccMinioPoolDecommission_basic(t *testing.T) {
	if os.Getenv("RUN_POOL_DECOMMISSION_ACC") != "1" {
		t.Skip("skipping pool decommission test; set RUN_POOL_DECOMMISSION_ACC=1 to enable")
	}

	resourceName := "minio_pool_decommission.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
		},
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccMinioPoolDecommissionConfig(0),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(resourceName, "started_at"),
					resource.TestCheckResourceAttrSet(resourceName, "state"),
					resource.TestCheckResourceAttrSet(resourceName, "status"),
					testCheckPoolDecommissionStatusIsValidJSON(resourceName),
				),
			},
		},
	})
}

func testCheckPoolDecommissionStatusIsValidJSON(resourceName string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("resource %s not found in state", resourceName)
		}
		raw := rs.Primary.Attributes["status"]
		if raw == "" {
			return nil
		}
		var info madmin.PoolDecommissionInfo
		if err := json.Unmarshal([]byte(raw), &info); err != nil {
			return fmt.Errorf("status is not a valid PoolDecommissionInfo JSON document: %w (raw: %q)", err, raw)
		}
		return nil
	}
}

func testAccMinioPoolDecommissionConfig(poolIndex int) string {
	return fmt.Sprintf(`
resource "minio_pool_decommission" "test" {
  pool_index = %d
}
`, poolIndex)
}

func TestDecommissionState(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		info *madmin.PoolDecommissionInfo
		want string
	}{
		{name: "nil_means_decommissioning", info: nil, want: poolStateDecommissioning},
		{name: "in_progress", info: &madmin.PoolDecommissionInfo{}, want: poolStateDecommissioning},
		{name: "complete", info: &madmin.PoolDecommissionInfo{Complete: true}, want: poolStateDecommissioned},
		{name: "canceled", info: &madmin.PoolDecommissionInfo{Canceled: true}, want: poolStateCanceled},
		{name: "failed", info: &madmin.PoolDecommissionInfo{Failed: true}, want: poolStateFailed},
		{name: "canceled_wins_over_failed", info: &madmin.PoolDecommissionInfo{Canceled: true, Failed: true}, want: poolStateCanceled},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := decommissionState(tc.info); got != tc.want {
				t.Fatalf("decommissionState(%+v) = %q, want %q", tc.info, got, tc.want)
			}
		})
	}
}

func TestIsDecommissionCancelError(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "unrelated", err: fmt.Errorf("boom"), want: false},
		{name: "not_in_progress", err: fmt.Errorf("decommission is Not In Progress"), want: true},
		{name: "already_complete", err: fmt.Errorf("decommission already complete"), want: true},
		{name: "canceled", err: fmt.Errorf("decommission was canceled"), want: true},
		{name: "cancelled_british", err: fmt.Errorf("already cancelled"), want: true},
		{name: "pool_not_found", err: fmt.Errorf("pool not found"), want: true},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isDecommissionCancelError(tc.err); got != tc.want {
				t.Fatalf("isDecommissionCancelError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestDecommissionInProgress(t *testing.T) {
	t.Parallel()

	started := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		info *madmin.PoolDecommissionInfo
		want bool
	}{
		{name: "no_record", info: nil, want: false},
		{name: "never_started", info: &madmin.PoolDecommissionInfo{}, want: false},
		{name: "running", info: &madmin.PoolDecommissionInfo{StartTime: started}, want: true},
		{name: "complete", info: &madmin.PoolDecommissionInfo{StartTime: started, Complete: true}, want: false},
		{name: "failed", info: &madmin.PoolDecommissionInfo{Failed: true}, want: false},
		{name: "canceled", info: &madmin.PoolDecommissionInfo{Canceled: true}, want: false},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := decommissionInProgress(tc.info); got != tc.want {
				t.Fatalf("decommissionInProgress(%+v) = %v, want %v", tc.info, got, tc.want)
			}
		})
	}
}

// Destroying the resource after the decommission completed must leave the
// pool complete. MinIO accepts a cancel of a completed decommission and
// records the pool as canceled instead. Needs a disposable deployment with at
// least two pools, like TestAccMinioPoolDecommission_basic; it decommissions
// pool 1.
func TestAccMinioPoolDecommission_destroyKeepsCompletedDecommission(t *testing.T) {
	if os.Getenv("RUN_POOL_DECOMMISSION_ACC") != "1" {
		t.Skip("skipping pool decommission test; set RUN_POOL_DECOMMISSION_ACC=1 to enable (needs a disposable MinIO with at least two pools; pool 1 is decommissioned)")
	}

	// Sequential on purpose: a decommission makes the pool read-only for
	// every other test on the deployment.
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckPoolDecommissionComplete(1),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioPoolDecommissionConfig(1),
				Check: resource.ComposeTestCheckFunc(
					testAccWaitForPoolDecommission(1, 5*time.Minute),
					testAccCheckPoolDecommissionComplete(1),
				),
			},
		},
	})
}

func testAccPoolStatusByIndex(poolIndex int) (madmin.PoolStatus, error) {
	admin := testAccClient().S3Admin
	pools, err := admin.ListPoolsStatus(context.Background())
	if err != nil {
		return madmin.PoolStatus{}, fmt.Errorf("listing pools: %w", err)
	}
	endpoint, err := findPoolEndpointByID(pools, poolIndex)
	if err != nil {
		return madmin.PoolStatus{}, err
	}
	return admin.StatusPool(context.Background(), endpoint)
}

func testAccWaitForPoolDecommission(poolIndex int, timeout time.Duration) resource.TestCheckFunc {
	return func(*terraform.State) error {
		deadline := time.Now().Add(timeout)
		for {
			status, err := testAccPoolStatusByIndex(poolIndex)
			if err != nil {
				return err
			}
			if !decommissionInProgress(status.Decommission) {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("pool %d is still decommissioning after %s", poolIndex, timeout)
			}
			time.Sleep(time.Second)
		}
	}
}

func testAccCheckPoolDecommissionComplete(poolIndex int) func(*terraform.State) error {
	return func(*terraform.State) error {
		status, err := testAccPoolStatusByIndex(poolIndex)
		if err != nil {
			return err
		}
		info := status.Decommission
		if info == nil || !info.Complete || info.Canceled || info.Failed {
			return fmt.Errorf("pool %d decommission = %+v, want complete and neither canceled nor failed", poolIndex, info)
		}
		return nil
	}
}
