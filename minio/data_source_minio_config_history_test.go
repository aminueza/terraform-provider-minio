package minio

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/minio/madmin-go/v4"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// newConfigHistoryStubClient is an admin client for handler whose transport
// gives up waiting for response headers after headerTimeout, as the provider's
// transport does after request_timeout_seconds.
func newConfigHistoryStubClient(t *testing.T, handler http.HandlerFunc, headerTimeout time.Duration) *madmin.AdminClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	admin, err := madmin.NewWithOptions(strings.TrimPrefix(srv.URL, "http://"), &madmin.Options{
		Creds:     credentials.NewStaticV4("accesskey", "secretkey", ""),
		Secure:    false,
		Transport: &http.Transport{ResponseHeaderTimeout: headerTimeout},
	})
	if err != nil {
		t.Fatalf("creating admin client: %v", err)
	}
	return admin
}

func TestAccDataSourceMinioConfigHistory_basic(t *testing.T) {
	resourceName := "data.minio_config_history.test"
	prefix := "tfacc_history_" + acctest.RandString(6)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccConfigHistoryConfig_basic(prefix),
				Check:  testAccCheckConfigHistoryListsSeeds(resourceName, prefix, 12),
			},
		},
	})
}

// Twelve seeds, so the history holds more than the 10 entries madmin-go asks
// for when the count is 0.
func testAccConfigHistoryConfig_basic(prefix string) string {
	return fmt.Sprintf(`
resource "minio_config" "seed" {
  count = 12
  key   = "logger_webhook:%s_${count.index}"
  value = "enable=off"
}

data "minio_config_history" "test" {
  depends_on = [minio_config.seed]
}
`, prefix)
}

// testAccCheckConfigHistoryListsSeeds checks that the data source lists the
// history entry of every seed of testAccConfigHistoryConfig_basic, with the
// set-config-kv body MinIO stores as its data.
func testAccCheckConfigHistoryListsSeeds(resourceName, prefix string, seeds int) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("not found: %s", resourceName)
		}
		count, err := strconv.Atoi(rs.Primary.Attributes["entries.#"])
		if err != nil {
			return fmt.Errorf("entries.# = %q is not a number", rs.Primary.Attributes["entries.#"])
		}
		listed := make(map[string]bool, count)
		for i := 0; i < count; i++ {
			prefixKey := fmt.Sprintf("entries.%d.", i)
			if rs.Primary.Attributes[prefixKey+"restore_id"] == "" || rs.Primary.Attributes[prefixKey+"create_time"] == "" {
				return fmt.Errorf("entry %d has an empty restore_id or create_time", i)
			}
			listed[rs.Primary.Attributes[prefixKey+"data"]] = true
		}
		for i := 0; i < seeds; i++ {
			want := fmt.Sprintf("logger_webhook:%s_%d enable=off", prefix, i)
			if !listed[want] {
				return fmt.Errorf("no history entry has data %q (%d entries listed)", want, count)
			}
		}
		return nil
	}
}

// writeConfigHistoryEntries answers a list-config-history-kv request the way
// MinIO does, with the entries encrypted with the secret key "secretkey".
func writeConfigHistoryEntries(t *testing.T, w http.ResponseWriter, entriesJSON string) {
	t.Helper()
	payload, err := madmin.EncryptData("secretkey", []byte(entriesJSON))
	if err != nil {
		t.Errorf("encrypting entries: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if _, err := w.Write(payload); err != nil {
		t.Errorf("writing entries: %v", err)
	}
}

// setConfigHistoryRetryMargin shortens the retry margin for one test.
func setConfigHistoryRetryMargin(t *testing.T, margin time.Duration) {
	t.Helper()
	saved := configHistoryRetryMargin
	configHistoryRetryMargin = margin
	t.Cleanup(func() { configHistoryRetryMargin = saved })
}

func TestConfigHistoryTimeout(t *testing.T) {
	for _, tc := range []struct {
		seconds int
		want    time.Duration
	}{
		{0, 40 * time.Second}, // the provider's default request_timeout_seconds (30) plus 10s
		{5, 15 * time.Second},
	} {
		if got := configHistoryTimeout(&S3MinioClient{RequestTimeoutSeconds: tc.seconds}); got != tc.want {
			t.Errorf("request_timeout_seconds %d: timeout = %s, want %s", tc.seconds, got, tc.want)
		}
	}
}

const configHistoryTestEntries = `[{"restoreId":"restore-1","createTime":"2026-01-02T03:04:05.000Z","data":"logger_webhook:1 enable=off"}]`

// MinIO routes list-config-history-kv only for a count matching [0-9]+; any
// other count gets the "admin API is not supported" error. The fake server
// does the same, so the old default of -1 read as an unsupported server.
func TestDataSourceConfigHistory_decimalCountReturnsEntries(t *testing.T) {
	decimalCount := regexp.MustCompile(`^[0-9]+$`)
	var mu sync.Mutex
	var counts []string
	adminClient, _ := newDataSourceAdminStubClient(t, func(w http.ResponseWriter, r *http.Request) {
		count := r.URL.Query().Get("count")
		mu.Lock()
		counts = append(counts, count)
		mu.Unlock()
		if !decimalCount.MatchString(count) {
			w.WriteHeader(http.StatusUpgradeRequired)
			fmt.Fprint(w, `{"Code":"XMinioAdminVersionMismatch","Message":"This 'admin' API is not supported by server in 'mode-server-xl'"}`)
			return
		}
		writeConfigHistoryEntries(t, w, configHistoryTestEntries)
	})

	for _, tc := range []struct {
		name      string
		raw       map[string]interface{}
		wantCount string
	}{
		{"default", map[string]interface{}{}, "1000000"},
		{"limit -1", map[string]interface{}{"limit": -1}, "1000000"},
		// madmin-go turns a count of 0 into 10, as it did before the default changed.
		{"limit 0", map[string]interface{}{"limit": 0}, "10"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mu.Lock()
			counts = nil
			mu.Unlock()
			d := schema.TestResourceDataRaw(t, dataSourceMinioConfigHistory().Schema, tc.raw)
			diags := dataSourceMinioConfigHistoryRead(context.Background(), d, &S3MinioClient{S3Admin: adminClient})
			if len(diags) != 0 {
				t.Fatalf("expected no diagnostics, got %v", diags)
			}
			mu.Lock()
			got := counts[len(counts)-1]
			mu.Unlock()
			if got != tc.wantCount {
				t.Errorf("count of the listing = %q, want %q", got, tc.wantCount)
			}

			entries := d.Get("entries").([]interface{})
			if len(entries) != 1 {
				t.Fatalf("expected 1 entry, got %d", len(entries))
			}
			entry := entries[0].(map[string]interface{})
			if entry["restore_id"] != "restore-1" {
				t.Errorf("restore_id = %v, want restore-1", entry["restore_id"])
			}
			if entry["data"] != "logger_webhook:1 enable=off" {
				t.Errorf("data = %v, want logger_webhook:1 enable=off", entry["data"])
			}
		})
	}
}

func TestDataSourceConfigHistory_limitValidation(t *testing.T) {
	validate := dataSourceMinioConfigHistory().Schema["limit"].ValidateFunc
	if validate == nil {
		t.Fatal("limit has no ValidateFunc")
	}
	for _, limit := range []int{-1, 0, 1, 1000000} {
		if _, errs := validate(limit, "limit"); len(errs) != 0 {
			t.Errorf("limit %d: unexpected errors %v", limit, errs)
		}
	}
	for _, limit := range []int{-2, -100} {
		if _, errs := validate(limit, "limit"); len(errs) == 0 {
			t.Errorf("limit %d: expected a validation error", limit)
		}
	}
}

func TestDataSourceConfigHistory_unexpectedFailureIsReported(t *testing.T) {
	adminClient, _ := newDataSourceAdminStubClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"Code":"InternalError","Message":"history is broken"}`)
	})

	d := schema.TestResourceDataRaw(t, dataSourceMinioConfigHistory().Schema, map[string]interface{}{})
	diags := dataSourceMinioConfigHistoryRead(context.Background(), d, &S3MinioClient{S3Admin: adminClient})
	if !diags.HasError() {
		t.Fatalf("expected an error diagnostic, got %v", diags)
	}
	if !strings.Contains(diags[0].Summary, "listing config history") || !strings.Contains(diags[0].Summary, "history is broken") {
		t.Errorf("diagnostic does not name the operation and the server error: %s", diags[0].Summary)
	}
}

// MinIO answers an admin API it does not serve with HTTP 426, which madmin-go
// does not retry, so the warning comes from that answer and not from a deadline.
func TestDataSourceConfigHistory_unsupportedServerGetsWarning(t *testing.T) {
	adminClient, _ := newDataSourceAdminStubClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUpgradeRequired)
		fmt.Fprint(w, `{"Code":"XMinioAdminVersionMismatch","Message":"This 'admin' API is not supported by server in 'mode-server-xl'"}`)
	})

	d := schema.TestResourceDataRaw(t, dataSourceMinioConfigHistory().Schema, map[string]interface{}{})
	start := time.Now()
	diags := dataSourceMinioConfigHistoryRead(context.Background(), d, &S3MinioClient{S3Admin: adminClient})
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("read took %s, so a deadline answered, not the server", elapsed)
	}
	if len(diags) != 1 || diags[0].Severity != diag.Warning {
		t.Fatalf("expected exactly one warning diagnostic, got %+v", diags)
	}
	if strings.Contains(diags[0].Detail, "Enterprise") {
		t.Errorf("warning claims an Enterprise-only feature: %s", diags[0].Detail)
	}
	if entries := d.Get("entries").([]interface{}); len(entries) != 0 {
		t.Errorf("expected no entries, got %d", len(entries))
	}
	if d.Id() != "config_history" {
		t.Errorf("expected id %q, got %q", "config_history", d.Id())
	}
}

// madmin-go retries 429, 503 and network errors for minutes (#1117), and an
// answer can stall after its headers, so the listing deadline ends the wait
// and the error names it. The client's header timeout stands in for the
// transport's request_timeout_seconds.
func TestDataSourceConfigHistory_unansweredServerIsAnError(t *testing.T) {
	setConfigHistoryRetryMargin(t, 100*time.Millisecond)

	for name, handler := range map[string]http.HandlerFunc{
		"503 not supported": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"Code":"XMinioAdminNotSupported","Message":"This 'admin' API is not supported by server in 'mode-server-xl'"}`)
		},
		"429": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"Code":"SlowDown","Message":"Please reduce your request rate"}`)
		},
		"no answer": func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		},
		"stalled answer": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, "partial")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			adminClient := newConfigHistoryStubClient(t, handler, 200*time.Millisecond)
			d := schema.TestResourceDataRaw(t, dataSourceMinioConfigHistory().Schema, map[string]interface{}{})
			start := time.Now()
			diags := dataSourceMinioConfigHistoryRead(context.Background(), d, &S3MinioClient{S3Admin: adminClient, RequestTimeoutSeconds: 1})
			if elapsed := time.Since(start); elapsed > 3*time.Second {
				t.Errorf("read took %s; the listing deadline is not bounding it", elapsed)
			}
			if len(diags) != 1 || !diags.HasError() {
				t.Fatalf("expected exactly one error diagnostic, got %+v", diags)
			}
			if !strings.Contains(diags[0].Summary, "the config history request did not succeed within 1.1s") {
				t.Errorf("error does not name the deadline: %s", diags[0].Summary)
			}
			if strings.Contains(diags[0].Summary, "not supported") {
				t.Errorf("error claims the API is not supported: %s", diags[0].Summary)
			}
		})
	}
}

// minioConfigHistoryReads is how many entries MinIO reads and decrypts for a
// count on a history of n entries: it lists in pages of 1000, stops at the
// count only inside the page where it reaches it, and reads every entry of
// the later pages (cmd/config.go).
func minioConfigHistoryReads(count, n int) int {
	read := 0
	for first := 0; first < n; first += 1000 {
		for i := first; i < min(first+1000, n); i++ {
			read++
			count--
			if count == 0 {
				break
			}
		}
	}
	return read
}

// MinIO reads and decrypts every entry before it answers, and no count is
// cheap past the first 1000 entries, so the history is listed in one request,
// and a read longer than the retry margin is not cut.
func TestDataSourceConfigHistory_longHistoryIsListedInOneRequest(t *testing.T) {
	// The counts measured on MinIO RELEASE.2025-09-07T16-13-09Z with 1100 entries.
	for count, want := range map[int]int{1: 101, 10: 110, 999: 1099, 1000: 1100, 1000000: 1100} {
		if got := minioConfigHistoryReads(count, 1100); got != want {
			t.Fatalf("minioConfigHistoryReads(%d, 1100) = %d, MinIO returns %d", count, got, want)
		}
	}

	setConfigHistoryRetryMargin(t, 100*time.Millisecond)
	const historySize = 1500
	var mu sync.Mutex
	var counts []string
	read := 0
	adminClient, _ := newDataSourceAdminStubClient(t, func(w http.ResponseWriter, r *http.Request) {
		count, err := strconv.Atoi(r.URL.Query().Get("count"))
		if err != nil {
			t.Errorf("count query: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		n := minioConfigHistoryReads(count, historySize)
		mu.Lock()
		counts = append(counts, r.URL.Query().Get("count"))
		read += n
		mu.Unlock()
		// 200µs per entry, so 1500 entries take 300ms, longer than the retry margin.
		time.Sleep(time.Duration(n) * 200 * time.Microsecond)
		entries := make([]string, n)
		for i := range entries {
			entries[i] = fmt.Sprintf(`{"restoreId":"restore-%d","createTime":"2026-01-02T03:04:05.000Z","data":"logger_webhook:%d enable=off"}`, i, i)
		}
		writeConfigHistoryEntries(t, w, "["+strings.Join(entries, ",")+"]")
	})

	d := schema.TestResourceDataRaw(t, dataSourceMinioConfigHistory().Schema, map[string]interface{}{})
	diags := dataSourceMinioConfigHistoryRead(context.Background(), d, &S3MinioClient{S3Admin: adminClient, RequestTimeoutSeconds: 1})
	if len(diags) != 0 {
		t.Fatalf("expected no diagnostics, got %v", diags)
	}
	if entries := d.Get("entries").([]interface{}); len(entries) != historySize {
		t.Errorf("expected %d entries, got %d", historySize, len(entries))
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(counts, "|") != "1000000" || read != historySize {
		t.Errorf("requests with count %q read %d entries, want one request with count 1000000 that reads %d", counts, read, historySize)
	}
}

// MinIO stores the raw set-config-kv body as history and decrypts it when it
// lists the history, so the data of a restored entry carries secrets such as
// webhook tokens and database connection strings.
func TestConfigHistoryDataIsSensitive(t *testing.T) {
	if !resourceMinioConfigRestore().Schema["data"].Sensitive {
		t.Error("minio_config_restore data is not Sensitive")
	}
	if !dataSourceMinioConfigHistory().Schema["entries"].Sensitive {
		t.Error("minio_config_history entries is not Sensitive")
	}
}
