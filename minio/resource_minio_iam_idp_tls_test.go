package minio

import (
	"context"
	"fmt"
	"sort"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// testAccCheckServerConfigExact restarts the primary test server, so the
// pending config is the one get-config-kv serves, and checks that the
// server reports exactly the keys in want with those values: a key the
// server prints that want does not list fails the check, which is how a
// redacted secret is asserted to stay off the wire. It restarts the shared
// server, so it must only run in a resource.Test.
func testAccCheckServerConfigExact(configKey string, want map[string]string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if err := testAccRestartPrimaryServer(); err != nil {
			return err
		}
		data, err := testAccClient().S3Admin.GetConfigKV(context.Background(), configKey)
		if err != nil {
			return fmt.Errorf("reading %s from the server after the restart: %w", configKey, err)
		}
		stored, found := notifyTargetConfigParams(string(data), configKey)
		if !found {
			return fmt.Errorf("%s is not stored on the server after the restart; response: %s", configKey, string(data))
		}
		keys := make([]string, 0, len(stored)+len(want))
		for key := range stored {
			keys = append(keys, key)
		}
		for key := range want {
			if _, ok := stored[key]; !ok {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		for _, key := range keys {
			got, printed := stored[key]
			expected, expectedPrinted := want[key]
			if printed != expectedPrinted || got != expected {
				return fmt.Errorf("%s stored on the server: key %q is %q (printed=%v), want %q (printed=%v); response: %s",
					configKey, key, got, printed, expected, expectedPrinted, string(data))
			}
		}
		return nil
	}
}

// testAccCleanupIdpTLS resets identity_tls and restarts the primary server
// however the test ends, so skip_verify=on never outlives the test.
func testAccCleanupIdpTLS(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		if _, err := testAccClient().S3Admin.DelConfigKV(context.Background(), idpTLSSubsystem); err != nil && !isSingletonConfigMissing(err) {
			t.Errorf("resetting %s after the test: %v", idpTLSSubsystem, err)
		}
		if err := testAccRestartPrimaryServer(); err != nil {
			t.Errorf("restarting the primary server after the test: %v", err)
		}
	})
}

// identity_tls is a singleton that needs a restart, so these tests run in
// sequence with resource.Test and restart the shared server in their checks.
func TestAccMinioIAMIdpTLS_basic(t *testing.T) {
	resourceName := "minio_iam_idp_tls.test"
	comment := "tfacc " + acctest.RandString(8)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); testAccCleanupIdpTLS(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerConfigExact(idpTLSSubsystem, map[string]string{"skip_verify": "off"}),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioIAMIdpTLSConfig(true, comment),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "id", "identity_tls"),
					resource.TestCheckResourceAttr(resourceName, "skip_verify", "true"),
					resource.TestCheckResourceAttr(resourceName, "comment", comment),
					resource.TestCheckResourceAttr(resourceName, "restart_required", "true"),
					testAccCheckServerConfigExact(idpTLSSubsystem, map[string]string{
						"skip_verify": "on",
						"comment":     comment,
					}),
				),
			},
			{
				ResourceName:            resourceName,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"restart_required"},
			},
		},
	})
}

func TestAccMinioIAMIdpTLS_update(t *testing.T) {
	resourceName := "minio_iam_idp_tls.test"
	comment := "tfacc " + acctest.RandString(8)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t); testAccCleanupIdpTLS(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckServerConfigExact(idpTLSSubsystem, map[string]string{"skip_verify": "off"}),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioIAMIdpTLSConfig(true, comment),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "skip_verify", "true"),
					resource.TestCheckResourceAttr(resourceName, "restart_required", "true"),
					testAccCheckServerConfigExact(idpTLSSubsystem, map[string]string{
						"skip_verify": "on",
						"comment":     comment,
					}),
				),
			},
			{
				// The check above restarted the server, so the refresh sees
				// the new config and clears the flag without a change.
				Config: testAccMinioIAMIdpTLSConfig(true, comment),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "skip_verify", "true"),
					resource.TestCheckResourceAttr(resourceName, "restart_required", "false"),
				),
			},
			{
				// Until the restart the server still reports skip_verify=on
				// and the old comment; the state must keep the new values.
				Config: testAccMinioIAMIdpTLSConfig(false, ""),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "skip_verify", "false"),
					resource.TestCheckResourceAttr(resourceName, "comment", ""),
					resource.TestCheckResourceAttr(resourceName, "restart_required", "true"),
					testAccCheckServerConfigExact(idpTLSSubsystem, map[string]string{
						"skip_verify": "off",
						"comment":     "",
					}),
				),
			},
			{
				Config:   testAccMinioIAMIdpTLSConfig(false, ""),
				PlanOnly: true,
			},
		},
	})
}

func testAccMinioIAMIdpTLSConfig(skipVerify bool, comment string) string {
	commentLine := ""
	if comment != "" {
		commentLine = fmt.Sprintf("  comment     = %q\n", comment)
	}
	return fmt.Sprintf(`
resource "minio_iam_idp_tls" "test" {
  skip_verify = %t
%s}
`, skipVerify, commentLine)
}

func TestBuildIdpTLSCfgData(t *testing.T) {
	cases := []struct {
		config S3MinioIdpTLS
		want   string
	}{
		{S3MinioIdpTLS{SkipVerify: true, Comment: "two words"}, `skip_verify=on comment="two words"`},
		{S3MinioIdpTLS{}, "skip_verify=off comment="},
	}
	for _, tc := range cases {
		if got := buildIdpTLSCfgData(&tc.config); got != tc.want {
			t.Errorf("buildIdpTLSCfgData(%+v) = %q, want %q", tc.config, got, tc.want)
		}
	}
}

func TestSingletonRunningConfigMatchesState(t *testing.T) {
	cases := []struct {
		name     string
		intended map[string]string
		server   map[string]string
		secrets  []string
		want     bool
	}{
		{
			name:     "same values",
			intended: map[string]string{"skip_verify": "on", "comment": "x"},
			server:   map[string]string{"skip_verify": "on", "comment": "x"},
			want:     true,
		},
		{
			name:     "pre-restart value differs",
			intended: map[string]string{"skip_verify": "on", "comment": ""},
			server:   map[string]string{"skip_verify": "off"},
			want:     false,
		},
		{
			name:     "new comment missing from the pre-restart response",
			intended: map[string]string{"skip_verify": "off", "comment": "x"},
			server:   map[string]string{"skip_verify": "off"},
			want:     false,
		},
		{
			name:     "empty comment never printed",
			intended: map[string]string{"skip_verify": "off", "comment": ""},
			server:   map[string]string{"skip_verify": "off"},
			want:     true,
		},
		{
			name:     "set secret is redacted",
			intended: map[string]string{"url": "http://a", "auth_token": "t"},
			server:   map[string]string{"url": "http://a"},
			secrets:  []string{"auth_token"},
			want:     true,
		},
		{
			name:     "cleared secret printed empty",
			intended: map[string]string{"url": "http://a", "auth_token": ""},
			server:   map[string]string{"url": "http://a", "auth_token": ""},
			secrets:  []string{"auth_token"},
			want:     true,
		},
		{
			name:     "cleared secret still redacted before the restart",
			intended: map[string]string{"url": "http://a", "auth_token": ""},
			server:   map[string]string{"url": "http://a"},
			secrets:  []string{"auth_token"},
			want:     false,
		},
		{
			name:     "cleared secret printed with a value",
			intended: map[string]string{"url": "http://a", "auth_token": ""},
			server:   map[string]string{"url": "http://a", "auth_token": "old"},
			secrets:  []string{"auth_token"},
			want:     false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := singletonRunningConfigMatchesState(tc.intended, tc.server, tc.secrets...); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReadIdpTLSFieldsSkipVerify(t *testing.T) {
	cases := []struct {
		name      string
		server    map[string]string
		want      bool
		wantError bool
	}{
		{name: "on", server: map[string]string{"skip_verify": "on"}, want: true},
		{name: "true", server: map[string]string{"skip_verify": "true"}, want: true},
		{name: "1", server: map[string]string{"skip_verify": "1"}, want: true},
		{name: "enabled", server: map[string]string{"skip_verify": "enabled"}, want: true},
		{name: "off", server: map[string]string{"skip_verify": "off"}},
		{name: "false", server: map[string]string{"skip_verify": "false"}},
		{name: "0", server: map[string]string{"skip_verify": "0"}},
		{name: "disabled", server: map[string]string{"skip_verify": "disabled"}},
		{name: "empty", server: map[string]string{"skip_verify": ""}},
		{name: "not printed", server: map[string]string{"comment": "x"}},
		{name: "unknown", server: map[string]string{"skip_verify": "yes"}, wantError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := resourceMinioIAMIdpTLS().TestResourceData()
			if err := d.Set("skip_verify", !tc.want); err != nil {
				t.Fatalf("setting skip_verify: %v", err)
			}
			diags := readIdpTLSFields(tc.server, d)
			if diags.HasError() != tc.wantError {
				t.Fatalf("diagnostics = %v, want error %v", diags, tc.wantError)
			}
			if got := d.Get("skip_verify").(bool); !tc.wantError && got != tc.want {
				t.Errorf("skip_verify = %v, want %v", got, tc.want)
			}
		})
	}
}
