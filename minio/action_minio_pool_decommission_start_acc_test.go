package minio

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/minio/minio-go/v7"
)

const poolDecommissionAccObjects = 400

// This needs a MinIO deployment with at least two server pools, which the
// docker-compose instances are not, and it decommissions the last of them:
// the deployment must be recreated before the test runs again, since MinIO
// writes no more data to a decommissioned pool.
func TestAccMinioPoolDecommissionStartAction_waitsForCompletion(t *testing.T) {
	if os.Getenv("SKIP_DECOMMISSION_TEST") != "0" {
		t.Skip("skipping decommission test (requires a disposable multi-pool MinIO; it decommissions the last pool); set SKIP_DECOMMISSION_TEST=0 to enable")
	}
	testAccPreCheck(t)

	ctx := context.Background()
	pools, err := testAccClient().S3Admin.ListPoolsStatus(ctx)
	if err != nil {
		t.Fatalf("listing the pools: %v", err)
	}
	if len(pools) < 2 {
		t.Fatalf("the deployment has %d pool(s), the test needs at least two", len(pools))
	}
	for _, p := range pools {
		if decommissionStarted(p.Decommission) {
			t.Fatalf("pool %q already has a decommission record (%+v); recreate the deployment before running the test", p.CmdLine, *p.Decommission)
		}
	}
	pool := pools[len(pools)-1].CmdLine
	bucket := "tfacc-decom-" + acctest.RandString(8)

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccRequireTerraform(t, 1, 14)
		},
		ProtoV6ProviderFactories: testAccMuxProviderFactories(),
		// MinIO turns a completed decommission into a canceled one when it
		// is canceled, so only a running one is.
		CheckDestroy: func(*terraform.State) error {
			status, err := testAccClient().S3Admin.StatusPool(ctx, pool)
			if err != nil {
				return fmt.Errorf("reading the pool status: %w", err)
			}
			if !decommissionRunning(status.Decommission) {
				return nil
			}
			if err := testAccClient().S3Admin.CancelDecommissionPool(ctx, pool); err != nil && !isDecommissionCancelError(err) {
				return fmt.Errorf("canceling the decommission: %w", err)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					if err := testAccSeedDecommissionObjects(ctx, bucket); err != nil {
						t.Fatal(err)
					}
				},
				Config: fmt.Sprintf(`
action "minio_pool_decommission_start" "decommission" {
  config {
    pool                = %q
    wait_for_completion = true
    timeout             = "15m"
  }
}

resource "terraform_data" "decommission" {
  input = "decommission"

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.minio_pool_decommission_start.decommission]
    }
  }
}
`, pool),
				Check: func(*terraform.State) error {
					status, err := testAccClient().S3Admin.StatusPool(ctx, pool)
					if err != nil {
						return fmt.Errorf("reading the pool status: %w", err)
					}
					info := status.Decommission
					if info == nil || !info.Complete || info.Failed || info.Canceled {
						return fmt.Errorf("pool %q decommission = %+v after the action waited for completion, want complete", pool, info)
					}
					if info.ObjectsDecommissioned == 0 {
						return fmt.Errorf("the decommission moved no objects (%+v); the seeded objects never reached pool %q", *info, pool)
					}
					if info.ObjectsDecommissionFailed != 0 {
						return fmt.Errorf("the decommission failed to move %d objects", info.ObjectsDecommissionFailed)
					}
					return testAccCheckDecommissionObjects(ctx, bucket)
				},
			},
		},
	})
}

func testAccDecommissionObject(i int) []byte {
	return bytes.Repeat([]byte(fmt.Sprintf("object %04d;", i)), 64*1024/12)
}

func testAccSeedDecommissionObjects(ctx context.Context, bucket string) error {
	s3 := testAccClient().S3Client
	if err := s3.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
		return fmt.Errorf("creating bucket %s: %w", bucket, err)
	}
	for i := 0; i < poolDecommissionAccObjects; i++ {
		body := testAccDecommissionObject(i)
		if _, err := s3.PutObject(ctx, bucket, fmt.Sprintf("obj-%04d", i), bytes.NewReader(body), int64(len(body)), minio.PutObjectOptions{}); err != nil {
			return fmt.Errorf("seeding object %d: %w", i, err)
		}
	}
	return nil
}

func testAccCheckDecommissionObjects(ctx context.Context, bucket string) error {
	s3 := testAccClient().S3Client
	for i := 0; i < poolDecommissionAccObjects; i++ {
		key := fmt.Sprintf("obj-%04d", i)
		obj, err := s3.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
		if err != nil {
			return fmt.Errorf("reading %s after the decommission: %w", key, err)
		}
		got, err := io.ReadAll(obj)
		_ = obj.Close()
		if err != nil {
			return fmt.Errorf("reading %s after the decommission: %w", key, err)
		}
		if !bytes.Equal(got, testAccDecommissionObject(i)) {
			return fmt.Errorf("%s has %d bytes after the decommission that differ from the %d seeded", key, len(got), len(testAccDecommissionObject(i)))
		}
	}
	return nil
}
