package minio

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// testAccCleanupLambdaWebhook deletes the target however the test ends. MinIO
// checks the endpoint of every enabled lambda target whenever any lambda
// target is written (lambda.TestSubSysLambdaTargets), so a target left
// pointing at a closed stub would fail every later lambda test.
func testAccCleanupLambdaWebhook(t *testing.T, name string) {
	t.Helper()
	t.Cleanup(func() {
		_, err := testAccClient().S3Admin.DelConfigKV(context.Background(), notifyConfigKey("lambda_webhook", name))
		if err != nil && !strings.Contains(strings.ToLower(err.Error()), "does not exist") {
			t.Errorf("deleting lambda_webhook:%s after the test: %v", name, err)
		}
	})
}

// lambda_webhook needs a restart, so these tests run in sequence with
// resource.Test and restart the shared server in their checks.
func TestAccMinioLambdaWebhook_basic(t *testing.T) {
	resourceName := "minio_lambda_webhook.test"
	stubURL, seen := testAccConfigEndpointStub(t)
	endpoint := stubURL + "/lambda"
	name := "tfacc-lambda-" + acctest.RandString(8)
	token := "tfacc-" + acctest.RandString(16)
	comment := "tfacc " + acctest.RandString(8)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); testAccCleanupLambdaWebhook(t, name) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerRemovedTarget("lambda_webhook", name),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioLambdaWebhookConfig(name, endpoint, true, token, "", "", comment),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "id", name),
					resource.TestCheckResourceAttr(resourceName, "name", name),
					resource.TestCheckResourceAttr(resourceName, "endpoint", endpoint),
					resource.TestCheckResourceAttr(resourceName, "auth_token", token),
					resource.TestCheckResourceAttr(resourceName, "enable", "true"),
					resource.TestCheckResourceAttr(resourceName, "comment", comment),
					resource.TestCheckResourceAttr(resourceName, "restart_required", "true"),
					// MinIO checked the endpoint with the token while it
					// validated the target.
					testAccCheckStubSawAuthorization(seen, http.MethodHead, "Bearer "+token),
					// auth_token is redacted and enable=on is not printed.
					testAccCheckServerConfigExact(notifyConfigKey("lambda_webhook", name), map[string]string{
						"endpoint":    endpoint,
						"client_cert": "",
						"client_key":  "",
						"comment":     comment,
					}),
				),
			},
			{
				ResourceName:            resourceName,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"auth_token", "restart_required"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("expected 1 imported state, got %d", len(states))
					}
					if v := states[0].Attributes["auth_token"]; v != "" {
						return fmt.Errorf("imported auth_token is %q, want it empty: the server must not return the token", v)
					}
					return nil
				},
			},
		},
	})
}

func TestAccMinioLambdaWebhook_update(t *testing.T) {
	resourceName := "minio_lambda_webhook.test"
	stubURL, _ := testAccConfigEndpointStub(t)
	endpoint := stubURL + "/lambda"
	name := "tfacc-lambda-" + acctest.RandString(8)
	token := "tfacc-" + acctest.RandString(16)
	certDir := "/tmp/tfacc-" + acctest.RandString(8)
	comment := "tfacc " + acctest.RandString(8)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); testAccCleanupLambdaWebhook(t, name) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerRemovedTarget("lambda_webhook", name),
		Steps: []resource.TestStep{
			{
				// MinIO only loads the certificate pair of an enabled
				// target, so a disabled one can name files that the test
				// cannot create inside the server's container.
				Config: testAccMinioLambdaWebhookConfig(name, endpoint, false, token, certDir+"/client.crt", certDir+"/client.key", ""),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "enable", "false"),
					resource.TestCheckResourceAttr(resourceName, "restart_required", "true"),
					testAccCheckServerConfigExact(notifyConfigKey("lambda_webhook", name), map[string]string{
						"enable":      "off",
						"endpoint":    endpoint,
						"client_cert": certDir + "/client.crt",
						"client_key":  certDir + "/client.key",
					}),
				),
			},
			{
				// The check above restarted the server, so the refresh sees
				// the target and clears the flag without a change.
				Config: testAccMinioLambdaWebhookConfig(name, endpoint, false, token, certDir+"/client.crt", certDir+"/client.key", ""),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "client_cert", certDir+"/client.crt"),
					resource.TestCheckResourceAttr(resourceName, "client_key", certDir+"/client.key"),
					resource.TestCheckResourceAttr(resourceName, "restart_required", "false"),
				),
			},
			{
				// Enabling the target and removing the token and the
				// certificate pair must clear them on the server; until the
				// restart it reports the old values and the state must keep
				// the new ones.
				Config: testAccMinioLambdaWebhookConfig(name, endpoint, true, "", "", "", comment),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "enable", "true"),
					resource.TestCheckResourceAttr(resourceName, "auth_token", ""),
					resource.TestCheckResourceAttr(resourceName, "client_cert", ""),
					resource.TestCheckResourceAttr(resourceName, "client_key", ""),
					resource.TestCheckResourceAttr(resourceName, "comment", comment),
					resource.TestCheckResourceAttr(resourceName, "restart_required", "true"),
					testAccCheckServerConfigExact(notifyConfigKey("lambda_webhook", name), map[string]string{
						"endpoint":    endpoint,
						"auth_token":  "",
						"client_cert": "",
						"client_key":  "",
						"comment":     comment,
					}),
				),
			},
			{
				Config:   testAccMinioLambdaWebhookConfig(name, endpoint, true, "", "", "", comment),
				PlanOnly: true,
			},
		},
	})
}

func testAccMinioLambdaWebhookConfig(name, endpoint string, enable bool, token, clientCert, clientKey, comment string) string {
	optional := ""
	for _, kv := range [][2]string{{"auth_token", token}, {"client_cert", clientCert}, {"client_key", clientKey}, {"comment", comment}} {
		if kv[1] != "" {
			optional += fmt.Sprintf("  %s = %q\n", kv[0], kv[1])
		}
	}
	return fmt.Sprintf(`
resource "minio_lambda_webhook" "test" {
  name     = %q
  endpoint = %q
  enable   = %t
%s}
`, name, endpoint, enable, optional)
}

func TestBuildLambdaWebhookCfg(t *testing.T) {
	d := resourceMinioLambdaWebhook().TestResourceData()
	for key, value := range map[string]interface{}{
		"name":        "primary",
		"endpoint":    "http://lambda:8080/fn",
		"auth_token":  "Basic dXNlcjpwYXNz",
		"client_cert": "/certs/client.crt",
		"client_key":  "/certs/client.key",
		"comment":     "two words",
		"enable":      false,
	} {
		if err := d.Set(key, value); err != nil {
			t.Fatalf("setting %s: %v", key, err)
		}
	}
	want := `endpoint=http://lambda:8080/fn auth_token="Basic dXNlcjpwYXNz" client_cert=/certs/client.crt client_key=/certs/client.key comment="two words" enable=off`
	if got := buildLambdaWebhookCfg(d, nil); got != want {
		t.Errorf("buildLambdaWebhookCfg() = %q, want %q", got, want)
	}
}
