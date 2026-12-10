package minio

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflogtest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

func debugTraceMessages(t *testing.T, buf *bytes.Buffer) string {
	t.Helper()
	entries, err := tflogtest.MultilineJSONDecode(buf)
	if err != nil {
		t.Fatalf("decoding the log output: %v", err)
	}
	var messages []string
	for _, entry := range entries {
		if msg, ok := entry["@message"].(string); ok {
			messages = append(messages, msg)
		}
	}
	return strings.Join(messages, "\n")
}

func TestDebugTraceWriterRedactsSecrets(t *testing.T) {
	var buf bytes.Buffer
	ctx := tflogtest.RootLogger(context.Background(), &buf)
	w := newDebugTraceWriter(ctx, "the-secret-key", "", "the-static-token")

	trace := "GET /my-bucket/file.txt?X-Amz-Signature=abc123&X-Amz-Security-Token=query-token&versionId=7 HTTP/1.1\r\n" +
		"Host: localhost:9000\r\n" +
		"Authorization: AWS4-HMAC-SHA256 Credential=minioadmin/20261210/us-east-1/s3/aws4_request, Signature=**REDACTED**\r\n" +
		"x-amz-security-token: sts-session-token\r\n" +
		"X-Amz-Server-Side-Encryption-Customer-Key: c3NlLWMta2V5\r\n" +
		"X-Amz-Copy-Source-Server-Side-Encryption-Customer-Key: Y29weS1rZXk=\r\n" +
		"X-Amz-Meta-Note: the-secret-key and the-static-token\r\n\r\n"

	n, err := w.Write([]byte(trace))
	if err != nil {
		t.Fatalf("Write returned an error: %v", err)
	}
	if n != len(trace) {
		t.Fatalf("Write reported %d bytes, want %d", n, len(trace))
	}

	got := debugTraceMessages(t, &buf)
	for _, secret := range []string{"abc123", "query-token", "sts-session-token", "c3NlLWMta2V5", "Y29weS1rZXk=", "the-secret-key", "the-static-token"} {
		if strings.Contains(got, secret) {
			t.Errorf("the trace log contains %q:\n%s", secret, got)
		}
	}
	for _, kept := range []string{"GET /my-bucket/file.txt", "versionId=7", "Host: localhost:9000", "Credential=minioadmin/", "x-amz-security-token: **REDACTED**", "X-Amz-Server-Side-Encryption-Customer-Key: **REDACTED**"} {
		if !strings.Contains(got, kept) {
			t.Errorf("the trace log does not contain %q:\n%s", kept, got)
		}
	}
}

func TestDebugTraceWriterSkipsBlankWrites(t *testing.T) {
	var buf bytes.Buffer
	ctx := tflogtest.RootLogger(context.Background(), &buf)
	w := newDebugTraceWriter(ctx)

	if _, err := w.Write([]byte("\r\n")); err != nil {
		t.Fatalf("Write returned an error: %v", err)
	}
	if got := debugTraceMessages(t, &buf); got != "" {
		t.Errorf("a blank write logged %q", got)
	}
}

func newDebugTraceServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchBucket</Code><Message>missing</Message><Resource>%s</Resource></Error>`, r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestNewClient_DebugTracesRequestsWithoutSecrets(t *testing.T) {
	for _, tc := range []struct {
		name      string
		debug     bool
		wantTrace bool
	}{
		{"minio_debug on", true, true},
		{"minio_debug off", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newDebugTraceServer(t)
			var buf bytes.Buffer
			ctx := tflogtest.RootLogger(context.Background(), &buf)

			config := &S3MinioConfig{
				S3HostPort:     strings.TrimPrefix(srv.URL, "http://"),
				S3UserAccess:   "minioadmin",
				S3UserSecret:   "debug-test-secret",
				S3SessionToken: "debug-test-session-token",
				S3APISignature: "v4",
				S3Region:       "us-east-1",
				MaxRetries:     1,
				Debug:          tc.debug,
			}

			client, err := config.NewClient(ctx)
			if err != nil {
				t.Fatalf("NewClient returned an error: %v", err)
			}
			_, _ = client.(*S3MinioClient).S3Client.BucketExists(ctx, "tfacc-debug-bucket")

			got := debugTraceMessages(t, &buf)
			if strings.Contains(got, "START-HTTP") != tc.wantTrace {
				t.Fatalf("trace present = %v, want %v:\n%s", !tc.wantTrace, tc.wantTrace, got)
			}
			if tc.wantTrace && !strings.Contains(got, "/tfacc-debug-bucket") {
				t.Errorf("the trace does not show the S3 request:\n%s", got)
			}
			if tc.wantTrace && !strings.Contains(got, "/minio/admin/") {
				t.Errorf("the trace does not show the admin request:\n%s", got)
			}
			if tc.wantTrace && !strings.Contains(strings.ToLower(got), "x-amz-security-token: **redacted**") {
				t.Errorf("the trace does not show the redacted session token header:\n%s", got)
			}
			for _, secret := range []string{"debug-test-secret", "debug-test-session-token"} {
				if strings.Contains(got, secret) {
					t.Errorf("the log contains %q:\n%s", secret, got)
				}
			}
		})
	}
}

func TestNewConfigReadsMinioDebug(t *testing.T) {
	t.Setenv("MINIO_DEBUG", "")
	if NewConfig(schema.TestResourceDataRaw(t, Provider().Schema, map[string]interface{}{})).Debug {
		t.Errorf("Debug is true without minio_debug")
	}
	if !NewConfig(schema.TestResourceDataRaw(t, Provider().Schema, map[string]interface{}{"minio_debug": true})).Debug {
		t.Errorf("Debug is false with minio_debug = true")
	}

	t.Setenv("MINIO_DEBUG", "true")
	if !NewConfig(schema.TestResourceDataRaw(t, Provider().Schema, map[string]interface{}{})).Debug {
		t.Errorf("Debug is false with MINIO_DEBUG=true")
	}
}

func TestFrameworkConfigReadsMinioDebug(t *testing.T) {
	for _, tc := range []struct {
		name  string
		env   string
		value types.Bool
		want  bool
	}{
		{"unset", "", types.BoolNull(), false},
		{"configuration", "", types.BoolValue(true), true},
		{"environment", "true", types.BoolNull(), true},
		{"configuration wins over environment", "true", types.BoolValue(false), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MINIO_DEBUG", tc.env)
			model := nullFrameworkModel()
			model.MinioDebug = tc.value

			var diags diag.Diagnostics
			config := frameworkConfig(context.Background(), model, &diags)
			if diags.HasError() {
				t.Fatalf("unexpected diagnostics: %v", diags)
			}
			if config.Debug != tc.want {
				t.Errorf("Debug = %v, want %v", config.Debug, tc.want)
			}
		})
	}
}
