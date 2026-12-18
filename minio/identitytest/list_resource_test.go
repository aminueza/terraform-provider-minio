package identitytest

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/querycheck"
	"github.com/hashicorp/terraform-plugin-testing/querycheck/queryfilter"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
	"github.com/minio/madmin-go/v4"
)

// expectListedNames checks the identities a list block returned against an
// explicit list of names. Other tests share the server, so only the names
// that start with prefix are compared; an empty prefix compares them all.
type expectListedNames struct {
	listAddress string
	attribute   string
	prefix      string
	want        []string
}

// expectNotListed fails when a list block returned any of names.
type expectNotListed struct {
	listAddress string
	attribute   string
	names       []string
}

// testAccListTerraformVersionChecks skips below Terraform 1.14, the first
// release with list blocks and `terraform query`.
var testAccListTerraformVersionChecks = []tfversion.TerraformVersionCheck{
	tfversion.SkipBelow(tfversion.Version1_14_0),
}

// The server keeps objects that other tests in the run create, and Terraform
// caps a list block at 100 results unless told otherwise, so every listing
// here asks for more than a test run can leave behind.
const testAccListLimit = 100000

func TestAccMinioS3Bucket_list(t *testing.T) {
	prefix := "tfacc-list-" + acctest.RandString(8) + "-"
	plain := prefix + "a"
	locked := prefix + "b"
	outside := "tfacc-listx-" + acctest.RandString(8)
	address := "minio_s3_bucket.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccListTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "minio_s3_bucket" "plain" {
  bucket = %[1]q
}

resource "minio_s3_bucket" "locked" {
  bucket         = %[2]q
  object_locking = true
}

resource "minio_s3_bucket" "outside" {
  bucket = %[3]q
}
`, plain, locked, outside),
			},
			{
				Query: true,
				Config: fmt.Sprintf(`
list "minio_s3_bucket" "test" {
  provider = minio
  limit    = %[2]d

  config {
    prefix = %[1]q
  }
}
`, prefix, testAccListLimit),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectLength(address, 2),
					expectListedNames{listAddress: address, attribute: "bucket", want: []string{plain, locked}},
					querycheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"bucket": knownvalue.StringExact(plain),
					}),
					querycheck.ExpectResourceDisplayName(address,
						queryfilter.ByResourceIdentity(map[string]knownvalue.Check{"bucket": knownvalue.StringExact(locked)}),
						knownvalue.StringExact(locked)),
				},
			},
			{
				Query: true,
				Config: fmt.Sprintf(`
list "minio_s3_bucket" "test" {
  provider         = minio
  include_resource = true

  config {
    prefix = %[1]q
  }
}
`, prefix),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectResourceKnownValues(address,
						queryfilter.ByResourceIdentity(map[string]knownvalue.Check{"bucket": knownvalue.StringExact(plain)}),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("bucket"), KnownValue: knownvalue.StringExact(plain)},
							{Path: tfjsonpath.New("id"), KnownValue: knownvalue.StringExact(plain)},
							{Path: tfjsonpath.New("object_locking"), KnownValue: knownvalue.Bool(false)},
						}),
					querycheck.ExpectResourceKnownValues(address,
						queryfilter.ByResourceIdentity(map[string]knownvalue.Check{"bucket": knownvalue.StringExact(locked)}),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("bucket"), KnownValue: knownvalue.StringExact(locked)},
							{Path: tfjsonpath.New("object_locking"), KnownValue: knownvalue.Bool(true)},
						}),
				},
			},
			{
				Query: true,
				Config: fmt.Sprintf(`
list "minio_s3_bucket" "test" {
  provider = minio
  limit    = 1

  config {
    prefix = %[1]q
  }
}
`, prefix),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectLength(address, 1),
					expectListedNames{listAddress: address, attribute: "bucket", want: []string{plain}},
				},
			},
		},
	})
}

func TestAccMinioIAMUser_list(t *testing.T) {
	prefix := "tfacc-ulist-" + acctest.RandString(8) + "-"
	enabled := prefix + "a"
	disabled := prefix + "b"
	address := "minio_iam_user.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccListTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "minio_iam_user" "enabled" {
  name = %[1]q
}

resource "minio_iam_user" "disabled" {
  name         = %[2]q
  disable_user = true
}
`, enabled, disabled),
			},
			{
				Query:  true,
				Config: testAccListConfig("minio_iam_user", false, ""),
				QueryResultChecks: []querycheck.QueryResultCheck{
					expectListedNames{listAddress: address, attribute: "name", prefix: prefix, want: []string{enabled, disabled}},
					querycheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"name": knownvalue.StringExact(enabled),
					}),
					querycheck.ExpectResourceDisplayName(address,
						queryfilter.ByResourceIdentity(map[string]knownvalue.Check{"name": knownvalue.StringExact(disabled)}),
						knownvalue.StringExact(disabled)),
				},
			},
			{
				Query:  true,
				Config: testAccListConfig("minio_iam_user", true, ""),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectResourceKnownValues(address,
						queryfilter.ByResourceIdentity(map[string]knownvalue.Check{"name": knownvalue.StringExact(enabled)}),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("name"), KnownValue: knownvalue.StringExact(enabled)},
							{Path: tfjsonpath.New("disable_user"), KnownValue: knownvalue.Bool(false)},
						}),
					querycheck.ExpectResourceKnownValues(address,
						queryfilter.ByResourceIdentity(map[string]knownvalue.Check{"name": knownvalue.StringExact(disabled)}),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("name"), KnownValue: knownvalue.StringExact(disabled)},
							{Path: tfjsonpath.New("disable_user"), KnownValue: knownvalue.Bool(true)},
						}),
				},
			},
		},
	})
}

func TestAccMinioIAMGroup_list(t *testing.T) {
	prefix := "tfacc-glist-" + acctest.RandString(8) + "-"
	enabled := prefix + "a"
	disabled := prefix + "b"
	address := "minio_iam_group.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccListTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "minio_iam_group" "enabled" {
  name = %[1]q
}

resource "minio_iam_group" "disabled" {
  name          = %[2]q
  disable_group = true
}
`, enabled, disabled),
			},
			{
				Query:  true,
				Config: testAccListConfig("minio_iam_group", false, ""),
				QueryResultChecks: []querycheck.QueryResultCheck{
					expectListedNames{listAddress: address, attribute: "name", prefix: prefix, want: []string{enabled, disabled}},
					querycheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"name": knownvalue.StringExact(disabled),
					}),
					querycheck.ExpectResourceDisplayName(address,
						queryfilter.ByResourceIdentity(map[string]knownvalue.Check{"name": knownvalue.StringExact(enabled)}),
						knownvalue.StringExact(enabled)),
				},
			},
			{
				Query:  true,
				Config: testAccListConfig("minio_iam_group", true, ""),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectResourceKnownValues(address,
						queryfilter.ByResourceIdentity(map[string]knownvalue.Check{"name": knownvalue.StringExact(enabled)}),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("name"), KnownValue: knownvalue.StringExact(enabled)},
							{Path: tfjsonpath.New("disable_group"), KnownValue: knownvalue.Bool(false)},
						}),
					querycheck.ExpectResourceKnownValues(address,
						queryfilter.ByResourceIdentity(map[string]knownvalue.Check{"name": knownvalue.StringExact(disabled)}),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("disable_group"), KnownValue: knownvalue.Bool(true)},
						}),
				},
			},
		},
	})
}

func TestAccMinioIAMPolicy_list(t *testing.T) {
	prefix := "tfacc-plist-" + acctest.RandString(8) + "-"
	first := prefix + "a"
	second := prefix + "b"
	address := "minio_iam_policy.test"
	builtin := []string{"readwrite", "readonly", "writeonly", "diagnostics", "consoleAdmin"}
	bucketARN := "arn:aws:s3:::" + prefix + "bucket/*"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccListTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "minio_iam_policy" "first" {
  name = %[1]q
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["s3:GetObject"]
      Resource = [%[3]q]
    }]
  })
}

resource "minio_iam_policy" "second" {
  name = %[2]q
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Deny"
      Action   = ["s3:PutObject"]
      Resource = [%[3]q]
    }]
  })
}
`, first, second, bucketARN),
			},
			{
				Query:  true,
				Config: testAccListConfig("minio_iam_policy", false, ""),
				QueryResultChecks: []querycheck.QueryResultCheck{
					expectListedNames{listAddress: address, attribute: "name", prefix: prefix, want: []string{first, second}},
					expectNotListed{listAddress: address, attribute: "name", names: builtin},
					querycheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"name": knownvalue.StringExact(first),
					}),
					querycheck.ExpectResourceDisplayName(address,
						queryfilter.ByResourceIdentity(map[string]knownvalue.Check{"name": knownvalue.StringExact(second)}),
						knownvalue.StringExact(second)),
				},
			},
			{
				Query:  true,
				Config: testAccListConfig("minio_iam_policy", false, "include_builtin = true"),
				QueryResultChecks: []querycheck.QueryResultCheck{
					expectListedNames{listAddress: address, attribute: "name", prefix: prefix, want: []string{first, second}},
					querycheck.ExpectIdentity(address, map[string]knownvalue.Check{"name": knownvalue.StringExact("readwrite")}),
					querycheck.ExpectIdentity(address, map[string]knownvalue.Check{"name": knownvalue.StringExact("readonly")}),
					querycheck.ExpectIdentity(address, map[string]knownvalue.Check{"name": knownvalue.StringExact("writeonly")}),
					querycheck.ExpectIdentity(address, map[string]knownvalue.Check{"name": knownvalue.StringExact("diagnostics")}),
					querycheck.ExpectIdentity(address, map[string]knownvalue.Check{"name": knownvalue.StringExact("consoleAdmin")}),
				},
			},
			{
				Query:  true,
				Config: testAccListConfig("minio_iam_policy", true, ""),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectResourceKnownValues(address,
						queryfilter.ByResourceIdentity(map[string]knownvalue.Check{"name": knownvalue.StringExact(first)}),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("name"), KnownValue: knownvalue.StringExact(first)},
							{Path: tfjsonpath.New("policy"), KnownValue: policyDocumentEquals(map[string]any{
								"Version": "2012-10-17",
								"Statement": []any{map[string]any{
									"Effect":   "Allow",
									"Action":   []any{"s3:GetObject"},
									"Resource": []any{bucketARN},
								}},
							})},
						}),
					querycheck.ExpectResourceKnownValues(address,
						queryfilter.ByResourceIdentity(map[string]knownvalue.Check{"name": knownvalue.StringExact(second)}),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("policy"), KnownValue: policyDocumentEquals(map[string]any{
								"Version": "2012-10-17",
								"Statement": []any{map[string]any{
									"Effect":   "Deny",
									"Action":   []any{"s3:PutObject"},
									"Resource": []any{bucketARN},
								}},
							})},
						}),
				},
			},
		},
	})
}

func TestAccMinioServiceAccount_list(t *testing.T) {
	user := "tfacc-salist-" + acctest.RandString(8)
	suffix := strings.ToLower(acctest.RandString(8))
	first := "tfla" + suffix
	second := "tflb" + suffix
	address := "minio_iam_service_account.test"
	userConfig := fmt.Sprintf(`
resource "minio_iam_user" "owner" {
  name = %q
}
`, user)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   testAccListTerraformVersionChecks,
		ProtoV6ProviderFactories: testAccProviderFactories(),
		CheckDestroy:             testAccCheckServerObjectGone("IAM user", user, testAccIAMUserExists),
		Steps: []resource.TestStep{
			{
				Config: userConfig,
			},
			{
				PreConfig: func() {
					admin := testAccMustClient(t).S3Admin
					for _, accessKey := range []string{first, second} {
						// Deleting the user deletes its service accounts, so
						// this only matters when the test fails before the
						// destroy. MinIO reports a missing service account as
						// XMinioInvalidIAMCredentials (cmd/api-errors.go).
						t.Cleanup(func() {
							if err := admin.DeleteServiceAccount(context.Background(), accessKey); err != nil && !isAdminErrorCode(err, "XMinioInvalidIAMCredentials") {
								t.Errorf("deleting service account %q: %s", accessKey, err)
							}
						})
						if _, err := admin.AddServiceAccount(context.Background(), madmin.AddServiceAccountReq{
							TargetUser:  user,
							AccessKey:   accessKey,
							SecretKey:   "tfacc-" + acctest.RandString(16),
							Description: "listed " + accessKey,
						}); err != nil {
							t.Fatalf("creating service account %q for %q: %s", accessKey, user, err)
						}
					}
				},
				Query:  true,
				Config: testAccListConfig("minio_iam_service_account", false, fmt.Sprintf("user = %q", user)),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectLength(address, 2),
					expectListedNames{listAddress: address, attribute: "access_key", want: []string{first, second}},
					querycheck.ExpectIdentity(address, map[string]knownvalue.Check{
						"access_key": knownvalue.StringExact(first),
					}),
					querycheck.ExpectResourceDisplayName(address,
						queryfilter.ByResourceIdentity(map[string]knownvalue.Check{"access_key": knownvalue.StringExact(second)}),
						knownvalue.StringExact(second)),
				},
			},
			{
				Query:  true,
				Config: testAccListConfig("minio_iam_service_account", true, fmt.Sprintf("user = %q", user)),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectResourceKnownValues(address,
						queryfilter.ByResourceIdentity(map[string]knownvalue.Check{"access_key": knownvalue.StringExact(first)}),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("access_key"), KnownValue: knownvalue.StringExact(first)},
							{Path: tfjsonpath.New("target_user"), KnownValue: knownvalue.StringExact(user)},
							{Path: tfjsonpath.New("description"), KnownValue: knownvalue.StringExact("listed " + first)},
						}),
				},
			},
		},
	})
}

func testAccListConfig(resourceType string, includeResource bool, config string) string {
	block := ""
	if config != "" {
		block = fmt.Sprintf("\n  config {\n    %s\n  }\n", config)
	}
	return fmt.Sprintf(`
list %[1]q "test" {
  provider         = minio
  include_resource = %[2]t
  limit            = %[3]d
%[4]s}
`, resourceType, includeResource, testAccListLimit, block)
}

// policyDocumentEquals compares a policy document by its JSON value, so the
// check holds whatever key order or spacing the server returns it with.
func policyDocumentEquals(want map[string]any) knownvalue.Check {
	return knownvalue.StringFunc(func(value string) error {
		var got map[string]any
		if err := json.Unmarshal([]byte(value), &got); err != nil {
			return fmt.Errorf("policy is not JSON: %w: %s", err, value)
		}
		if !reflect.DeepEqual(got, want) {
			return fmt.Errorf("policy = %s, want %v", value, want)
		}
		return nil
	})
}

func (e expectListedNames) CheckQuery(_ context.Context, req querycheck.CheckQueryRequest, resp *querycheck.CheckQueryResponse) {
	got := []string{}
	for _, result := range req.Query {
		if strings.TrimPrefix(result.Address, "list.") != e.listAddress {
			continue
		}
		name, _ := result.Identity[e.attribute].(string)
		if strings.HasPrefix(name, e.prefix) {
			got = append(got, name)
		}
	}
	want := slices.Clone(e.want)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		resp.Error = fmt.Errorf("%s listed %s %q (prefix %q), want %q", e.listAddress, e.attribute, got, e.prefix, want)
	}
}

func (e expectNotListed) CheckQuery(_ context.Context, req querycheck.CheckQueryRequest, resp *querycheck.CheckQueryResponse) {
	for _, result := range req.Query {
		if strings.TrimPrefix(result.Address, "list.") != e.listAddress {
			continue
		}
		name, _ := result.Identity[e.attribute].(string)
		if slices.Contains(e.names, name) {
			resp.Error = fmt.Errorf("%s listed %s %q, which it must leave out", e.listAddress, e.attribute, name)
			return
		}
	}
}
