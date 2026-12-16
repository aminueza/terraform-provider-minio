package minio

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/minio/madmin-go/v4"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

func TestDeletePoolDecommission(t *testing.T) {
	const pool = "http://minio{5...8}/data{1...4}"
	status := func(decommission string) string {
		return fmt.Sprintf(`{"id":1,"cmdline":%q,"lastUpdate":"2026-12-14T10:00:00Z","decommissionInfo":%s}`, pool, decommission)
	}

	cases := []struct {
		name       string
		statusCode int
		statusBody string
		wantError  bool
		wantCancel bool
	}{
		{
			name:       "running",
			statusCode: http.StatusOK,
			statusBody: status(`{"startTime":"2026-12-14T10:00:00Z"}`),
			wantCancel: true,
		},
		{
			name:       "complete",
			statusCode: http.StatusOK,
			statusBody: status(`{"startTime":"2026-12-14T10:00:00Z","complete":true}`),
		},
		{
			name:       "never started",
			statusCode: http.StatusOK,
			statusBody: status(`{"startTime":"0001-01-01T00:00:00Z"}`),
		},
		{
			name:       "pool removed after the list",
			statusCode: http.StatusBadRequest,
			statusBody: `{"Code":"XMinioInvalidArgument","Message":"specified pool 'http://minio{5...8}/data{1...4}' not found, please specify a valid pool"}`,
		},
		{
			name:       "status denied",
			statusCode: http.StatusForbidden,
			statusBody: `{"Code":"AccessDenied","Message":"Access Denied."}`,
			wantError:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			canceled := false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/pools/list"):
					_, _ = fmt.Fprintf(w, "[%s]", status("null"))
				case strings.HasSuffix(r.URL.Path, "/pools/status"):
					w.WriteHeader(tc.statusCode)
					_, _ = fmt.Fprint(w, tc.statusBody)
				case strings.HasSuffix(r.URL.Path, "/pools/cancel"):
					canceled = true
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)

			admin, err := madmin.NewWithOptions(strings.TrimPrefix(srv.URL, "http://"), &madmin.Options{
				Creds: credentials.NewStaticV4("accesskey", "secretkey", ""),
			})
			if err != nil {
				t.Fatalf("creating admin client: %v", err)
			}

			d := schema.TestResourceDataRaw(t, resourceMinioPoolDecommission().Schema, map[string]interface{}{"pool_index": 1})
			d.SetId("1")
			diags := minioDeletePoolDecommission(context.Background(), d, &S3MinioClient{S3Admin: admin})

			if diags.HasError() != tc.wantError {
				t.Fatalf("diagnostics = %v, want error %v", diags, tc.wantError)
			}
			if canceled != tc.wantCancel {
				t.Errorf("cancel sent = %v, want %v", canceled, tc.wantCancel)
			}
			if inState := d.Id() != ""; inState != tc.wantError {
				t.Errorf("resource in state = %v, want %v", inState, tc.wantError)
			}
		})
	}
}

func TestIsPoolNotFoundError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"pool removed", errors.New("specified pool 'http://minio{5...8}/data{1...4}' not found, please specify a valid pool"), true},
		{"interrupted request", context.Canceled, false},
		{"other resource", errors.New("bucket not found"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isPoolNotFoundError(tc.err); got != tc.want {
				t.Errorf("isPoolNotFoundError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
