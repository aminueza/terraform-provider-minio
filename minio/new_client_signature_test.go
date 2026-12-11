package minio

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// minio_api_version is documented to accept v2 and v4 (default v4). See
// issue #1511.
func TestValidateAPIVersion(t *testing.T) {
	for _, v := range []string{"v2", "v4"} {
		if _, errs := validateAPIVersion(v, "minio_api_version"); len(errs) != 0 {
			t.Errorf("validateAPIVersion(%q) = %v, want no error", v, errs)
		}
	}
	for _, v := range []string{"", "v3", "V4", "v4 ", "4", "sigv4"} {
		if _, errs := validateAPIVersion(v, "minio_api_version"); len(errs) != 1 {
			t.Errorf("validateAPIVersion(%q) returned %d errors, want 1", v, len(errs))
		}
	}
}

// The signature version decides how S3 requests are signed, so the check
// reads the Authorization header the server receives: Signature Version 2 is
// "AWS <access key>:<signature>", Signature Version 4 starts with
// "AWS4-HMAC-SHA256 Credential=<access key>/". Admin API requests under
// /minio/admin/ are left out: madmin signs them with V4 whatever the setting,
// because MinIO's admin API accepts only V4.
func TestNewClientSignsWithTheConfiguredVersion(t *testing.T) {
	cases := []struct {
		version    string
		wantPrefix string
		notPrefix  string
	}{
		{version: "v2", wantPrefix: "AWS minioadmin:", notPrefix: "AWS4-HMAC-SHA256"},
		{version: "v4", wantPrefix: "AWS4-HMAC-SHA256 Credential=minioadmin/", notPrefix: "AWS minioadmin:"},
	}
	for _, tc := range cases {
		t.Run(tc.version, func(t *testing.T) {
			var (
				mu    sync.Mutex
				auths []string
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasPrefix(r.URL.Path, "/minio/admin/") {
					mu.Lock()
					auths = append(auths, r.Header.Get("Authorization"))
					mu.Unlock()
				}
				w.Header().Set("Content-Type", "application/xml")
				_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><ListAllMyBucketsResult><Owner><ID>id</ID></Owner><Buckets></Buckets></ListAllMyBucketsResult>`)
			}))
			defer srv.Close()

			config := &S3MinioConfig{
				S3HostPort:     strings.TrimPrefix(srv.URL, "http://"),
				S3UserAccess:   "minioadmin",
				S3UserSecret:   "minioadmin",
				S3APISignature: tc.version,
				S3Region:       "us-east-1",
			}
			client, err := config.NewClient(context.Background())
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			if _, err := client.(*S3MinioClient).S3Client.ListBuckets(context.Background()); err != nil {
				t.Fatalf("ListBuckets: %v", err)
			}

			mu.Lock()
			defer mu.Unlock()
			if len(auths) == 0 {
				t.Fatal("the server received no S3 request")
			}
			for _, auth := range auths {
				if !strings.HasPrefix(auth, tc.wantPrefix) || strings.HasPrefix(auth, tc.notPrefix) {
					t.Errorf("Authorization = %q, want it to start with %q", auth, tc.wantPrefix)
				}
			}
		})
	}
}

func TestNewClientRejectsUnsupportedAPIVersion(t *testing.T) {
	config := &S3MinioConfig{
		S3HostPort:     "localhost:9000",
		S3UserAccess:   "minioadmin",
		S3UserSecret:   "minioadmin",
		S3APISignature: "v3",
	}
	if _, err := config.NewClient(context.Background()); err == nil || !strings.Contains(err.Error(), `unsupported S3 API signature version "v3"`) {
		t.Fatalf("NewClient error = %v, want the unsupported version error", err)
	}
}
