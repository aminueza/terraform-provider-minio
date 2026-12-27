package minio

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/minio/madmin-go/v4"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

func TestAccMinioConfigRestore_basic(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test requires TF_ACC")
	}
	testAccPreCheck(t)
	ctx := context.Background()
	admin := testAccClient().S3Admin

	if _, err := listConfigHistory(ctx, testAccClient(), 1); err != nil {
		if configHistoryUnsupported(err) {
			t.Skipf("the server does not serve the config history API: %v", err)
		}
		t.Fatalf("listing config history: %v", err)
	}

	// Twelve entries, so the history holds more than the 10 entries
	// madmin-go asks for when the count is 0. The test restores its own first
	// entry: restoring an entry written by another test would bring back that
	// test's config.
	prefix := "tfacc_restore_" + acctest.RandString(6)
	for i := 0; i < 12; i++ {
		target := fmt.Sprintf("logger_webhook:%s_%d", prefix, i)
		if _, err := admin.SetConfigKV(ctx, target+" enable=off"); err != nil {
			t.Fatalf("seeding config history: %v", err)
		}
		t.Cleanup(func() {
			if _, err := admin.DelConfigKV(context.Background(), target); err != nil && !isNotifyTargetMissingError(err) {
				t.Errorf("removing %s: %v", target, err)
			}
		})
	}
	restoreData := fmt.Sprintf("logger_webhook:%s_0 enable=off", prefix)
	history, err := admin.ListConfigHistoryKV(ctx, configHistoryLimit)
	if err != nil {
		t.Fatalf("listing config history: %v", err)
	}
	restoreID := ""
	for _, entry := range history {
		if entry.Data == restoreData {
			restoreID = entry.RestoreID
		}
	}
	if restoreID == "" {
		t.Fatalf("no config history entry has data %q (%d entries listed)", restoreData, len(history))
	}

	resourceName := "minio_config_restore.test"

	// Sequential on purpose: MinIO validates the whole server config on a
	// restore, so a target that a parallel test is changing can fail it.
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccConfigRestoreConfig_basic(restoreID),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "restore_id", restoreID),
					resource.TestCheckResourceAttr(resourceName, "data", restoreData),
					testAccCheckConfigHistoryEntryDeleted(restoreID),
				),
			},
			{
				ResourceName:            resourceName,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"data"},
			},
		},
	})
}

// testAccCheckConfigHistoryEntryDeleted checks that MinIO deleted the
// restored entry, which is why the resource reads its data before restoring.
func testAccCheckConfigHistoryEntryDeleted(restoreID string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		history, err := testAccClient().S3Admin.ListConfigHistoryKV(context.Background(), configHistoryLimit)
		if err != nil {
			return fmt.Errorf("listing config history: %w", err)
		}
		for _, entry := range history {
			if entry.RestoreID == restoreID {
				return fmt.Errorf("config history entry %s is still listed after the restore", restoreID)
			}
		}
		return nil
	}
}

func testAccConfigRestoreConfig_basic(restoreID string) string {
	return fmt.Sprintf(`
resource "minio_config_restore" "test" {
  restore_id = %q
}
`, restoreID)
}

// configHistoryRestoreServer serves list-config-history-kv and
// restore-config-history-kv like MinIO: a restore deletes the restored entry.
func configHistoryRestoreServer(t *testing.T) (*madmin.AdminClient, func() []string) {
	t.Helper()
	const secretKey = "secretkey"

	var mu sync.Mutex
	var calls []string
	entries := `[{"restoreId":"restore-1","createTime":"2026-01-02T03:04:05.000Z","data":"logger_webhook:1 enable=off"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/list-config-history-kv"):
			calls = append(calls, "list count="+r.URL.Query().Get("count"))
			payload, err := madmin.EncryptData(secretKey, []byte(entries))
			if err != nil {
				t.Errorf("encrypting entries: %v", err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if _, err := w.Write(payload); err != nil {
				t.Errorf("writing entries: %v", err)
			}
		case strings.HasSuffix(r.URL.Path, "/restore-config-history-kv"):
			calls = append(calls, "restore "+r.URL.Query().Get("restoreId"))
			entries = `[]`
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	adminClient, err := madmin.NewWithOptions(strings.TrimPrefix(srv.URL, "http://"), &madmin.Options{
		Creds:  credentials.NewStaticV4("accesskey", secretKey, ""),
		Secure: false,
	})
	if err != nil {
		t.Fatalf("creating admin client: %v", err)
	}
	return adminClient, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), calls...)
	}
}

func TestConfigRestore_dataIsReadBeforeRestore(t *testing.T) {
	adminClient, calls := configHistoryRestoreServer(t)

	d := schema.TestResourceDataRaw(t, resourceMinioConfigRestore().Schema, map[string]interface{}{"restore_id": "restore-1"})
	if diags := minioCreateConfigRestore(context.Background(), d, &S3MinioClient{S3Admin: adminClient}); diags.HasError() {
		t.Fatalf("create failed: %v", diags)
	}
	if d.Id() != "restore-1" {
		t.Errorf("id = %q, want restore-1", d.Id())
	}
	if got := d.Get("data"); got != "logger_webhook:1 enable=off" {
		t.Errorf("data = %q, want logger_webhook:1 enable=off", got)
	}
	want := []string{"list count=1000000", "restore restore-1"}
	if got := calls(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("requests = %q, want %q", got, want)
	}
}

func TestConfigRestore_unknownRestoreIDIsNotRestored(t *testing.T) {
	adminClient, calls := configHistoryRestoreServer(t)

	d := schema.TestResourceDataRaw(t, resourceMinioConfigRestore().Schema, map[string]interface{}{"restore_id": "restore-2"})
	diags := minioCreateConfigRestore(context.Background(), d, &S3MinioClient{S3Admin: adminClient})
	if !diags.HasError() || !strings.Contains(diags[0].Summary, "no config history entry has this restore ID") {
		t.Fatalf("expected the unknown restore ID error, got %v", diags)
	}
	if d.Id() != "" {
		t.Errorf("id = %q, want it unset", d.Id())
	}
	want := []string{"list count=1000000"}
	if got := calls(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("requests = %q, want %q", got, want)
	}
}

// Create lists the history the same way as the data source, so it gets the
// same errors; it fails on all of them, because it cannot restore without it.
func TestConfigRestore_listingErrorIsNotRestored(t *testing.T) {
	setConfigHistoryRetryMargin(t, 100*time.Millisecond)

	for _, tc := range []struct {
		name, body, wantSummary string
		status                  int
	}{
		{"unsupported", `{"Code":"XMinioAdminVersionMismatch","Message":"This 'admin' API is not supported by server in 'mode-server-xl'"}`, "This 'admin' API is not supported", http.StatusUpgradeRequired},
		{"unanswered", `{"Code":"SlowDown","Message":"Please reduce your request rate"}`, "the config history request did not succeed within 1.1s", http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restored := false
			adminClient, _ := newDataSourceAdminStubClient(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/restore-config-history-kv") {
					restored = true
					return
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})

			d := schema.TestResourceDataRaw(t, resourceMinioConfigRestore().Schema, map[string]interface{}{"restore_id": "restore-1"})
			diags := minioCreateConfigRestore(context.Background(), d, &S3MinioClient{S3Admin: adminClient, RequestTimeoutSeconds: 1})
			if !diags.HasError() || !strings.Contains(diags[0].Summary, "listing config history") || !strings.Contains(diags[0].Summary, tc.wantSummary) {
				t.Fatalf("expected a listing error with %q, got %v", tc.wantSummary, diags)
			}
			if restored || d.Id() != "" {
				t.Errorf("restored = %v, id = %q; want no restore", restored, d.Id())
			}
		})
	}
}
