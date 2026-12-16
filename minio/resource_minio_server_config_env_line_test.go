package minio

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/minio/madmin-go/v4"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// serverConfigEnvReadCase feeds one server config read path a literal
// get-config-kv response and checks the values the read stores. Every case
// runs twice: with the plain subsystem line, and with the "# MINIO_...="
// comment line the server prints before it when a MINIO_<SUBSYSTEM>_*
// environment variable is set (issue #1537).
type serverConfigEnvReadCase struct {
	name       string
	envLine    string
	subsysLine string
	resource   func() *schema.Resource
	read       schema.ReadContextFunc
	state      map[string]interface{}
	seed       func(t *testing.T, d *schema.ResourceData)
	want       map[string]interface{}
}

var serverConfigEnvReadCases = []serverConfigEnvReadCase{
	{
		name:       "api",
		envLine:    "# MINIO_API_REQUESTS_MAX=500",
		subsysLine: "api requests_max=500 cors_allow_origin=* cluster_deadline=20s root_access=on sync_events=off gzip_objects=off odirect=off disable_odirect=off",
		resource:   resourceMinioServerConfigApi,
		read:       minioServerConfigApiRead,
		want: map[string]interface{}{
			"requests_max":     "500",
			"cluster_deadline": "20s",
			"root_access":      true,
			"gzip_objects":     false,
			// O_DIRECT stays on unless disable_odirect is on.
			"odirect": true,
		},
	},
	{
		name:       "browser",
		envLine:    "# MINIO_BROWSER_HSTS_SECONDS=31536000",
		subsysLine: `browser csp_policy="default-src 'self'" hsts_seconds=31536000 hsts_include_subdomains=on hsts_preload=off referrer_policy=strict-origin-when-cross-origin`,
		resource:   resourceMinioServerConfigBrowser,
		read:       minioServerConfigBrowserRead,
		want: map[string]interface{}{
			"csp_policy":              "default-src 'self'",
			"hsts_seconds":            31536000,
			"hsts_include_subdomains": true,
			"hsts_preload":            false,
			"referrer_policy":         "strict-origin-when-cross-origin",
		},
	},
	{
		name:       "compression",
		envLine:    "# MINIO_COMPRESSION_ALLOW_ENCRYPTION=on",
		subsysLine: `compression allow_encryption=on extensions=.txt,.md mime_types=text/plain comment="plain files"`,
		resource:   resourceMinioServerConfigCompression,
		read:       minioServerConfigCompressionRead,
		want: map[string]interface{}{
			// The response carries no enable key, and the server prints
			// enable only when it is off, so compression reads as on.
			"enable":           true,
			"allow_encryption": true,
			"extensions":       []interface{}{".txt", ".md"},
			"mime_types":       []interface{}{"text/plain"},
			"comment":          "plain files",
		},
	},
	{
		name:       "heal",
		envLine:    "# MINIO_HEAL_DRIVE_WORKERS=8",
		subsysLine: "heal bitrotscan=2025-09-07T16:13:09Z max_sleep=30s max_io=10 drive_workers=8",
		resource:   resourceMinioServerConfigHeal,
		read:       minioServerConfigHealRead,
		want: map[string]interface{}{
			"bitrotscan":    "2025-09-07T16:13:09Z",
			"max_sleep":     "30s",
			"max_io":        "10",
			"drive_workers": "8",
		},
	},
	{
		name:       "region",
		envLine:    "# MINIO_REGION_NAME=eu-west-1",
		subsysLine: `region name=us-east-1 comment="main site"`,
		resource:   resourceMinioServerConfigRegion,
		read:       minioServerConfigRegionRead,
		want: map[string]interface{}{
			"name":    "us-east-1",
			"comment": "main site",
		},
	},
	{
		name:       "scanner",
		envLine:    "# MINIO_SCANNER_CYCLE=7d",
		subsysLine: "scanner speed=slowest delay=24h max_wait=15s cycle=14d alert_excess_versions=1000000 alert_excess_folders=100",
		resource:   resourceMinioServerConfigScanner,
		read:       minioServerConfigScannerRead,
		want: map[string]interface{}{
			"speed":           "slowest",
			"delay":           "24h",
			"max_wait":        "15s",
			"cycle":           "14d",
			"excess_versions": "1000000",
			"excess_folders":  "100",
		},
	},
	{
		name:       "site",
		envLine:    "# MINIO_SITE_REGION=us-east-1",
		subsysLine: "site name=dc1 region=us-east-1 comment=",
		resource:   resourceMinioServerConfigSite,
		read:       minioServerConfigSiteRead,
		state:      map[string]interface{}{"name": "dc1", "region": "us-east-1"},
		seed: func(t *testing.T, d *schema.ResourceData) {
			// The read clears the flag only once the response matches the
			// configured values, so it must start pending (issue #1537: an
			// unreadable response left it true forever).
			if err := d.Set("restart_required", true); err != nil {
				t.Fatal(err)
			}
		},
		want: map[string]interface{}{
			"restart_required": false,
			"name":             "dc1",
			"region":           "us-east-1",
			"comment":          "",
		},
	},
	{
		name:       "storage_class",
		envLine:    "# MINIO_STORAGE_CLASS_STANDARD=EC:4",
		subsysLine: `storage_class standard=EC:4 rrs=EC:2 comment="parity layout"`,
		resource:   resourceMinioServerConfigStorageClass,
		read:       minioServerConfigStorageClassRead,
		want: map[string]interface{}{
			"standard": "EC:4",
			"rrs":      "EC:2",
			"comment":  "parity layout",
		},
	},
	{
		name:       "ilm",
		envLine:    "# MINIO_ILM_TRANSITION_WORKERS=25",
		subsysLine: "ilm transition_workers=25 expiration_workers=10",
		resource:   resourceMinioServerConfigILM,
		read:       minioServerConfigILMRead,
		want: map[string]interface{}{
			"transition_workers": 25,
			"expiration_workers": 10,
		},
	},
	{
		name:       "batch",
		envLine:    "# MINIO_BATCH_REPLICATION_WORKERS_WAIT=5m",
		subsysLine: "batch replication_workers_wait=5m keyrotation_workers_wait=10m expiration_workers_wait=0ms",
		resource:   resourceMinioServerConfigBatch,
		read:       minioServerConfigBatchRead,
		want: map[string]interface{}{
			"replication_workers_wait": "5m",
			"keyrotation_workers_wait": "10m",
			"expiration_workers_wait":  "0ms",
		},
	},
	{
		name:       "drive",
		envLine:    "# MINIO_DRIVE_MAX_TIMEOUT=2h",
		subsysLine: "drive max_timeout=2h",
		resource:   resourceMinioServerConfigDrive,
		read:       minioServerConfigDriveRead,
		want: map[string]interface{}{
			"max_timeout": "2h",
		},
	},
	{
		name:       "config",
		envLine:    "# MINIO_API_REQUESTS_MAX=500",
		subsysLine: "api requests_max=500 cors_allow_origin=*",
		resource:   resourceMinioConfig,
		read:       minioReadConfig,
		seed: func(t *testing.T, d *schema.ResourceData) {
			d.SetId("api")
		},
		want: map[string]interface{}{
			"key":   "api",
			"value": "requests_max=500 cors_allow_origin=*",
		},
	},
}

func TestServerConfigReadsFindTheSubsystemLineWithEnvSet(t *testing.T) {
	for _, tc := range serverConfigEnvReadCases {
		for _, withEnv := range []bool{false, true} {
			variant, response := "without_env_line", tc.subsysLine
			if withEnv {
				variant, response = "with_env_line", tc.envLine+"\n"+tc.subsysLine
			}
			t.Run(tc.name+"/"+variant, func(t *testing.T) {
				meta := serverConfigEnvStubClient(t, response)
				d := schema.TestResourceDataRaw(t, tc.resource().Schema, tc.state)
				if tc.seed != nil {
					tc.seed(t, d)
				}
				if diags := tc.read(context.Background(), d, meta); diags.HasError() {
					t.Fatalf("read: %v", diags)
				}
				for attr, want := range tc.want {
					if got := d.Get(attr); !reflect.DeepEqual(got, want) {
						t.Errorf("%s = %#v, want %#v", attr, got, want)
					}
				}
			})
		}
	}
}

// serverConfigEnvStubClient returns a client whose admin API answers
// get-config-kv with the given literal response, encrypted the way the
// server encrypts it.
func serverConfigEnvStubClient(t *testing.T, response string) *S3MinioClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/get-config-kv") {
			http.NotFound(w, r)
			return
		}
		body, err := madmin.EncryptData("secretkey", []byte(response))
		if err != nil {
			t.Errorf("encrypting get-config-kv response: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if _, err := w.Write(body); err != nil {
			t.Errorf("writing get-config-kv response: %v", err)
		}
	}))
	t.Cleanup(srv.Close)

	admin, err := madmin.NewWithOptions(strings.TrimPrefix(srv.URL, "http://"), &madmin.Options{
		Creds:  credentials.NewStaticV4("accesskey", "secretkey", ""),
		Secure: false,
	})
	if err != nil {
		t.Fatalf("creating admin client: %v", err)
	}
	return &S3MinioClient{S3Admin: admin}
}
