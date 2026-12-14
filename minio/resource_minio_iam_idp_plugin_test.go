package minio

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// testAccConfigEndpointStub serves an endpoint MinIO checks when it
// validates a config that points at it: identity_plugin POSTs an empty body
// to its URL on set-config-kv and at startup (internal/config/identity/plugin
// Args.Validate), and lambda_webhook sends a HEAD to every enabled target's
// endpoint (internal/config/lambda/target WebhookTarget.isActive). Any HTTP
// answer passes both checks. The returned function lists the Authorization
// headers seen for a method, so a test can check that the secret the server
// redacts on read did reach it. The stub closes when the test ends; register
// it before any cleanup that restarts the server, since t.Cleanup runs in
// reverse order and the restart contacts the endpoint again.
func testAccConfigEndpointStub(t *testing.T) (string, func(method string) []string) {
	t.Helper()

	if os.Getenv("TF_ACC") == "" {
		return "", func(string) []string { return nil }
	}

	var mu sync.Mutex
	seen := map[string][]string{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.Method] = append(seen[r.Method], r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", testAccPolicyPluginStubAddress(t))
	if err != nil {
		srv.Close()
		t.Fatalf("listening for the config endpoint stub: %v", err)
	}
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)

	return srv.URL, func(method string) []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen[method]...)
	}
}

func testAccCheckStubSawAuthorization(seen func(string) []string, method, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got := seen(method)
		for _, header := range got {
			if header == want {
				return nil
			}
		}
		return fmt.Errorf("the stub got no %s request with Authorization %q; headers seen: %q", method, want, got)
	}
}

// testAccCleanupIdpPlugin resets identity_plugin and restarts the primary
// server however the test ends: a server that starts with the plugin
// configured retries the plugin until it answers before it finishes loading
// IAM (cmd/iam.go, IAMSys.Init), so a configuration left behind would point
// at a stub that is gone.
func testAccCleanupIdpPlugin(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		if _, err := testAccClient().S3Admin.DelConfigKV(context.Background(), idpPluginSubsystem); err != nil && !isSingletonConfigMissing(err) {
			t.Errorf("resetting %s after the test: %v", idpPluginSubsystem, err)
		}
		if err := testAccRestartPrimaryServer(); err != nil {
			t.Errorf("restarting the primary server after the test: %v", err)
		}
	})
}

var testAccIdpPluginDefaults = map[string]string{
	"url":         "",
	"auth_token":  "",
	"role_policy": "",
	"role_id":     "",
}

// identity_plugin is a singleton that needs a restart, so these tests run in
// sequence with resource.Test and restart the shared server in their checks.
func TestAccMinioIAMIdpPlugin_basic(t *testing.T) {
	resourceName := "minio_iam_idp_plugin.test"
	stubURL, seen := testAccConfigEndpointStub(t)
	pluginURL := stubURL + "/authenticate"
	token := "Bearer tfacc-" + acctest.RandString(16)
	roleID := "tfacc-" + acctest.RandString(8)
	comment := "tfacc " + acctest.RandString(8)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); testAccCleanupIdpPlugin(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerConfigExact(idpPluginSubsystem, testAccIdpPluginDefaults),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioIAMIdpPluginConfig(pluginURL, token, "readonly", roleID, comment),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "id", "identity_plugin"),
					resource.TestCheckResourceAttr(resourceName, "url", pluginURL),
					resource.TestCheckResourceAttr(resourceName, "auth_token", token),
					resource.TestCheckResourceAttr(resourceName, "role_policy", "readonly"),
					resource.TestCheckResourceAttr(resourceName, "role_id", roleID),
					resource.TestCheckResourceAttr(resourceName, "comment", comment),
					resource.TestCheckResourceAttr(resourceName, "restart_required", "true"),
					// MinIO validated the config by calling the plugin with
					// the token as the Authorization header.
					testAccCheckStubSawAuthorization(seen, http.MethodPost, token),
					// auth_token is redacted, so the server prints no
					// auth_token key at all while it holds one.
					testAccCheckServerConfigExact(idpPluginSubsystem, map[string]string{
						"url":         pluginURL,
						"role_policy": "readonly",
						"role_id":     roleID,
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

func TestAccMinioIAMIdpPlugin_update(t *testing.T) {
	resourceName := "minio_iam_idp_plugin.test"
	stubURL, _ := testAccConfigEndpointStub(t)
	pluginURL := stubURL + "/authenticate"
	token := "tfacc-" + acctest.RandString(16)
	roleID := "tfacc-" + acctest.RandString(8)
	comment := "tfacc " + acctest.RandString(8)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); testAccCleanupIdpPlugin(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerConfigExact(idpPluginSubsystem, testAccIdpPluginDefaults),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioIAMIdpPluginConfig(pluginURL, token, "readonly", roleID, comment),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "restart_required", "true"),
					testAccCheckServerConfigExact(idpPluginSubsystem, map[string]string{
						"url":         pluginURL,
						"role_policy": "readonly",
						"role_id":     roleID,
						"comment":     comment,
					}),
				),
			},
			{
				// The check above restarted the server, so the refresh sees
				// the new config and clears the flag without a change.
				Config: testAccMinioIAMIdpPluginConfig(pluginURL, token, "readonly", roleID, comment),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "role_policy", "readonly"),
					resource.TestCheckResourceAttr(resourceName, "restart_required", "false"),
				),
			},
			{
				// Removing auth_token, role_id and comment must clear them on
				// the server; until the restart it still reports the old
				// values and the state must keep the new ones.
				Config: testAccMinioIAMIdpPluginConfig(pluginURL, "", "readonly,readwrite", "", ""),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "role_policy", "readonly,readwrite"),
					resource.TestCheckResourceAttr(resourceName, "auth_token", ""),
					resource.TestCheckResourceAttr(resourceName, "role_id", ""),
					resource.TestCheckResourceAttr(resourceName, "comment", ""),
					resource.TestCheckResourceAttr(resourceName, "restart_required", "true"),
					testAccCheckServerConfigExact(idpPluginSubsystem, map[string]string{
						"url":         pluginURL,
						"auth_token":  "",
						"role_policy": "readonly,readwrite",
						"role_id":     "",
						"comment":     "",
					}),
				),
			},
			{
				Config:   testAccMinioIAMIdpPluginConfig(pluginURL, "", "readonly,readwrite", "", ""),
				PlanOnly: true,
			},
		},
	})
}

func testAccMinioIAMIdpPluginConfig(url, token, rolePolicy, roleID, comment string) string {
	optional := ""
	for _, kv := range [][2]string{{"auth_token", token}, {"role_id", roleID}, {"comment", comment}} {
		if kv[1] != "" {
			optional += fmt.Sprintf("  %s = %q\n", kv[0], kv[1])
		}
	}
	return fmt.Sprintf(`
resource "minio_iam_idp_plugin" "test" {
  url         = %q
  role_policy = %q
%s}
`, url, rolePolicy, optional)
}

func TestBuildIdpPluginCfgData(t *testing.T) {
	cases := []struct {
		config S3MinioIdpPlugin
		want   string
	}{
		{
			S3MinioIdpPlugin{URL: "http://p:8080/auth", AuthToken: "Bearer t", RolePolicy: "readonly", RoleID: "r1", Comment: "c"},
			`url=http://p:8080/auth auth_token="Bearer t" role_policy=readonly role_id=r1 comment=c`,
		},
		{
			S3MinioIdpPlugin{URL: "http://p:8080/auth", RolePolicy: "readonly"},
			"url=http://p:8080/auth auth_token= role_policy=readonly role_id= comment=",
		},
	}
	for _, tc := range cases {
		if got := buildIdpPluginCfgData(&tc.config); got != tc.want {
			t.Errorf("buildIdpPluginCfgData(%+v) = %q, want %q", tc.config, got, tc.want)
		}
	}
}
