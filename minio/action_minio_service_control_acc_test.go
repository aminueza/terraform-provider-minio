package minio

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestAccMinioServiceFreezeAction_freezesS3(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test requires TF_ACC")
	}
	testAccPreCheck(t)
	testAccRequireTerraform(t, 1, 14)
	ctx := context.Background()
	client := testAccClient()
	if err := client.S3Admin.ServiceUnfreeze(ctx); err != nil {
		t.Fatalf("ensuring the server is unfrozen: %v", err)
	}
	t.Cleanup(func() {
		if err := client.S3Admin.ServiceUnfreeze(context.Background()); err != nil {
			t.Errorf("restoring the server to the unfrozen state: %v", err)
		}
	})

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t); testAccRequireTerraform(t, 1, 14) },
		ProtoV6ProviderFactories: testAccMuxProviderFactories(),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					if err := testAccListBuckets(ctx, client); err != nil {
						t.Fatalf("S3 is not available before the freeze test: %v", err)
					}
				},
				Config: testAccServiceControlActionConfig("freeze", "tfacc-freeze-"+acctest.RandString(6)),
				Check: func(*terraform.State) error {
					if _, err := client.S3Admin.ServerInfo(ctx); err != nil {
						return fmt.Errorf("the admin API is unavailable after freezing: %w", err)
					}
					if err := testAccListBuckets(ctx, client); err == nil {
						return fmt.Errorf("S3 still lists buckets after the freeze action")
					}
					return nil
				},
			},
		},
	})
}

func TestAccMinioServiceUnfreezeAction_resumesS3(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test requires TF_ACC")
	}
	testAccPreCheck(t)
	testAccRequireTerraform(t, 1, 14)
	ctx := context.Background()
	client := testAccClient()
	if err := client.S3Admin.ServiceFreeze(ctx); err != nil {
		t.Fatalf("freezing the server for the unfreeze test: %v", err)
	}
	t.Cleanup(func() {
		if err := client.S3Admin.ServiceUnfreeze(context.Background()); err != nil {
			t.Errorf("restoring the server to the unfrozen state: %v", err)
		}
	})

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t); testAccRequireTerraform(t, 1, 14) },
		ProtoV6ProviderFactories: testAccMuxProviderFactories(),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					if err := testAccListBuckets(ctx, client); err == nil {
						t.Fatal("S3 is still available before the unfreeze test; the test cannot prove the action resumed it")
					}
				},
				Config: testAccServiceControlActionConfig("unfreeze", "tfacc-unfreeze-"+acctest.RandString(6)),
				Check: func(*terraform.State) error {
					if err := testAccListBuckets(ctx, client); err != nil {
						return fmt.Errorf("S3 is still suspended after the unfreeze action: %w", err)
					}
					return nil
				},
			},
		},
	})
}

func TestAccMinioServiceStopAction_stopsServer(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test requires TF_ACC")
	}
	if os.Getenv("SKIP_STOP_ACTION_TEST") != "0" {
		t.Skip("skipping stop action test (it shuts down the shared MinIO server); set SKIP_STOP_ACTION_TEST=0 and restart the test server after the run to enable")
	}
	testAccPreCheck(t)
	testAccRequireTerraform(t, 1, 14)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t); testAccRequireTerraform(t, 1, 14) },
		ProtoV6ProviderFactories: testAccMuxProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: testAccServiceControlActionConfig("stop", "tfacc-stop-"+acctest.RandString(6)),
				Check: func(*terraform.State) error {
					if err := testAccListBuckets(context.Background(), testAccClient()); err == nil {
						return fmt.Errorf("S3 still lists buckets after the stop action")
					}
					return nil
				},
			},
		},
	})
}

func testAccListBuckets(ctx context.Context, client *S3MinioClient) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := client.S3Client.ListBuckets(ctx)
	return err
}

func testAccServiceControlActionConfig(operation, name string) string {
	return fmt.Sprintf(`
action "minio_service_%s" "control" {
  config {
    timeout = "5m"
  }
}

resource "terraform_data" "control" {
  input = %q

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.minio_service_%s.control]
    }
  }
}
`, operation, name, operation)
}
