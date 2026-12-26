package minio

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestAccMinioConfigRestoreAction_restoresHistory(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test requires TF_ACC")
	}
	testAccPreCheck(t)
	testAccRequireTerraform(t, 1, 14)
	ctx := context.Background()
	admin := testAccClient().S3Admin
	target := notifyConfigKey("logger_webhook", "tfacc-restore-"+acctest.RandString(6))
	first := target + " endpoint=http://127.0.0.1:1/hook enable=off"
	second := target + " endpoint=http://127.0.0.1:2/hook enable=on"

	if _, err := admin.SetConfigKV(ctx, first); err != nil {
		t.Fatalf("creating the first config history entry: %v", err)
	}
	t.Cleanup(func() {
		if _, err := admin.DelConfigKV(context.Background(), target); err != nil && !isNotifyTargetMissingError(err) {
			t.Errorf("removing the test config target: %v", err)
		}
		if err := testAccRestartPrimaryServer(); err != nil {
			t.Errorf("restarting after config cleanup: %v", err)
		}
	})
	history, err := admin.ListConfigHistoryKV(ctx, 10)
	if err != nil {
		t.Fatalf("listing config history: %v", err)
	}
	if len(history) == 0 || history[len(history)-1].RestoreID == "" {
		t.Fatalf("config history after the first set = %+v, want a restore ID", history)
	}
	restoreID := history[len(history)-1].RestoreID
	if _, err := admin.SetConfigKV(ctx, second); err != nil {
		t.Fatalf("creating the second config history entry: %v", err)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t); testAccRequireTerraform(t, 1, 14) },
		ProtoV6ProviderFactories: testAccMuxProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
action "minio_config_restore" "restore" {
  config {
    restore_id = %q
  }
}

resource "terraform_data" "restore" {
  input = %q

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.minio_config_restore.restore]
    }
  }
}
`, restoreID, target),
				Check: func(*terraform.State) error {
					if err := testAccRestartPrimaryServer(); err != nil {
						return fmt.Errorf("restarting to read the restored config: %w", err)
					}
					data, err := admin.GetConfigKV(context.Background(), target)
					if err != nil {
						return fmt.Errorf("reading the restored config: %w", err)
					}
					params, found := notifyTargetConfigParams(string(data), target)
					if !found || params["enable"] != "off" || params["endpoint"] != "http://127.0.0.1:1/hook" {
						return fmt.Errorf("restored config = %q, want enable=off and endpoint http://127.0.0.1:1/hook", string(data))
					}
					return nil
				},
			},
		},
	})
}
