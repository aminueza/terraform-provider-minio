package minio

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// A notify_webhook target only reaches the running config after a restart:
// get-config-kv answers "there is no target" until then. The test stores one
// outside Terraform, runs the action from an action_trigger, and reads the
// target back, which only works if the server really restarted. The action is
// served by the framework provider through the mux, next to the SDKv2
// resources. See issue #1523.
func TestAccMinioServiceRestartAction_appliesPendingConfig(t *testing.T) {
	name := "tfacc-restart-" + acctest.RandString(6)
	target := notifyConfigKey("notify_webhook", name)

	// Sequential on purpose: the restart takes the shared server down.
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			testAccRequireTerraform(t, 1, 14)
		},
		ProtoV6ProviderFactories: testAccMuxProviderFactories(),
		CheckDestroy: func(*terraform.State) error {
			if _, err := testAccClient().S3Admin.DelConfigKV(context.Background(), target); err != nil && !isNotifyTargetMissingError(err) {
				return fmt.Errorf("removing %s: %w", target, err)
			}
			return testAccRestartPrimaryServer()
		},
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					admin := testAccClient().S3Admin
					if _, err := admin.SetConfigKV(context.Background(), target+" endpoint=http://127.0.0.1:1/hook enable=off"); err != nil {
						t.Fatalf("storing %s: %v", target, err)
					}
					if _, err := admin.GetConfigKV(context.Background(), target); err == nil || !isNotifyTargetMissingError(err) {
						t.Fatalf("%s is already served before any restart (err=%v); the test cannot tell whether the action restarted the server", target, err)
					}
				},
				Config: fmt.Sprintf(`
action "minio_service_restart" "apply" {
  config {
    timeout = "3m"
  }
}

resource "terraform_data" "restart" {
  input = %q

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.minio_service_restart.apply]
    }
  }
}
`, name),
				Check: func(*terraform.State) error {
					data, err := testAccClient().S3Admin.GetConfigKV(context.Background(), target)
					if err != nil {
						return fmt.Errorf("%s is not served after the action ran, so the server did not restart: %w", target, err)
					}
					params, found := notifyTargetConfigParams(string(data), target)
					if !found || params["endpoint"] != "http://127.0.0.1:1/hook" {
						return fmt.Errorf("%s after the restart = %q, want endpoint http://127.0.0.1:1/hook", target, string(data))
					}
					return nil
				},
			},
		},
	})
}

// A bad timeout must fail the plan: with an after_create trigger, failing only
// when the action runs would leave the resource created and the restart it
// needed undone.
func TestAccMinioServiceRestartAction_rejectsABadTimeoutAtPlan(t *testing.T) {
	name := "tfacc-restart-" + acctest.RandString(6)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			testAccRequireTerraform(t, 1, 14)
		},
		ProtoV6ProviderFactories: testAccMuxProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
action "minio_service_restart" "apply" {
  config {
    timeout = "5 min"
  }
}

resource "terraform_data" "restart" {
  input = %q

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.minio_service_restart.apply]
    }
  }
}
`, name),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid timeout`),
			},
		},
	})
}
