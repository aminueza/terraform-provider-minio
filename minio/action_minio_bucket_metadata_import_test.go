package minio

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

type bucketMetadataImportStub struct {
	mu       sync.Mutex
	requests int
	imports  int
	bucket   string
	body     []byte
	result   string
	s3Only   bool
}

func (s *bucketMetadataImportStub) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++
	w.Header().Set("Content-Type", "application/json")
	if s.s3Only {
		if strings.HasSuffix(r.URL.Path, "/import-bucket-metadata") {
			s.imports++
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchBucket</Code><Message>The specified bucket does not exist</Message><BucketName>minio</BucketName></Error>`)
		return
	}
	switch {
	case strings.Contains(r.URL.Path, "/minio/admin/v4/"):
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = io.WriteString(w, `{"Code":"XMinioAdminVersionMismatch","Message":"Unexpected client 'admin' API version found 'v4', expected 'v3'"}`)
	case strings.HasSuffix(r.URL.Path, "/info"):
		_, _ = io.WriteString(w, `{"mode":"online"}`)
	case strings.HasSuffix(r.URL.Path, "/import-bucket-metadata"):
		s.imports++
		s.bucket = r.URL.Query().Get("bucket")
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.body = body
		result := s.result
		if result == "" {
			result = `{"buckets":{"test-bucket":{}}}`
		}
		_, _ = io.WriteString(w, result)
	default:
		http.NotFound(w, r)
	}
}

func testBucketMetadataZip(t *testing.T, names ...string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, name := range names {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatalf("creating zip entry %q: %v", name, err)
		}
		if _, err := entry.Write([]byte("metadata")); err != nil {
			t.Fatalf("writing zip entry %q: %v", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("closing zip: %v", err)
	}
	return buffer.Bytes()
}

func TestBucketMetadataImportActionInvokesImport(t *testing.T) {
	stub := &bucketMetadataImportStub{}
	content := testBucketMetadataZip(t, "test-bucket/tagging.xml")
	resp, events := invokeActionForUnitTest(t, NewBucketMetadataImportAction(), http.HandlerFunc(stub.handler), map[string]tftypes.Value{
		"bucket":   tftypes.NewValue(tftypes.String, "test-bucket"),
		"metadata": tftypes.NewValue(tftypes.String, base64.StdEncoding.EncodeToString(content)),
	})
	if resp.Diagnostics.HasError() {
		t.Fatalf("invoke failed: %s", diagsText(resp))
	}
	if stub.imports != 1 || stub.bucket != "test-bucket" || !bytes.Equal(stub.body, content) {
		t.Errorf("imports = %d, bucket = %q, body matches = %t; want one import of test-bucket with the original zip", stub.imports, stub.bucket, bytes.Equal(stub.body, content))
	}
	want := []string{"Importing bucket metadata into test-bucket", "Imported bucket metadata into test-bucket"}
	if len(events) != len(want) || events[0] != want[0] || events[1] != want[1] {
		t.Errorf("progress = %q, want %q", events, want)
	}
}

func TestBucketMetadataImportActionReportsResultErrors(t *testing.T) {
	stub := &bucketMetadataImportStub{result: `{"buckets":{"test-bucket":{"error":"boom"}}}`}
	resp, events := invokeActionForUnitTest(t, NewBucketMetadataImportAction(), http.HandlerFunc(stub.handler), map[string]tftypes.Value{
		"bucket":   tftypes.NewValue(tftypes.String, "test-bucket"),
		"metadata": tftypes.NewValue(tftypes.String, base64.StdEncoding.EncodeToString(testBucketMetadataZip(t, "test-bucket/tagging.xml"))),
	})
	if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "boom") {
		t.Fatalf("diagnostics = %q, want the import result error", diagsText(resp))
	}
	if len(events) != 1 || events[0] != "Importing bucket metadata into test-bucket" {
		t.Errorf("progress = %q, want only the initial progress", events)
	}
}

func TestBucketMetadataImportActionRejectsInvalidBase64BeforeCalling(t *testing.T) {
	stub := &bucketMetadataImportStub{}
	resp, events := invokeActionForUnitTest(t, NewBucketMetadataImportAction(), http.HandlerFunc(stub.handler), map[string]tftypes.Value{
		"bucket":   tftypes.NewValue(tftypes.String, "test-bucket"),
		"metadata": tftypes.NewValue(tftypes.String, "not-base64!"),
	})
	if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "Decoding bucket metadata") {
		t.Fatalf("diagnostics = %q, want a decoding error", diagsText(resp))
	}
	if stub.requests != 0 || len(events) != 0 {
		t.Errorf("requests = %d, progress = %q; want neither", stub.requests, events)
	}
}

func TestBucketMetadataImportActionRejectsMismatchedBucketBeforeAdminCall(t *testing.T) {
	stub := &bucketMetadataImportStub{}
	content := testBucketMetadataZip(t, "staging/tagging.xml", "prod/policy.json")
	resp, events := invokeActionForUnitTest(t, NewBucketMetadataImportAction(), http.HandlerFunc(stub.handler), map[string]tftypes.Value{
		"bucket":   tftypes.NewValue(tftypes.String, "staging"),
		"metadata": tftypes.NewValue(tftypes.String, base64.StdEncoding.EncodeToString(content)),
	})
	text := diagsText(resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(text, "prod") || !strings.Contains(text, "staging") || !strings.Contains(text, "different bucket") {
		t.Fatalf("diagnostics = %q, want both bucket names and a mismatch error", text)
	}
	if stub.requests != 0 || stub.imports != 0 || len(events) != 0 {
		t.Errorf("requests = %d, imports = %d, progress = %q; want no admin call or progress", stub.requests, stub.imports, events)
	}
}

func TestBucketMetadataImportActionRejectsInvalidZipBeforeAdminCall(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content []byte
		want    string
	}{
		{name: "malformed", content: []byte("not a zip"), want: "invalid metadata zip"},
		{name: "empty", content: testBucketMetadataZip(t), want: "metadata zip is empty"},
		{name: "malformed entry", content: testBucketMetadataZip(t, "missing-slash"), want: "<bucket>/<file>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &bucketMetadataImportStub{}
			resp, events := invokeActionForUnitTest(t, NewBucketMetadataImportAction(), http.HandlerFunc(stub.handler), map[string]tftypes.Value{
				"bucket":   tftypes.NewValue(tftypes.String, "test-bucket"),
				"metadata": tftypes.NewValue(tftypes.String, base64.StdEncoding.EncodeToString(tc.content)),
			})
			if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), tc.want) {
				t.Fatalf("diagnostics = %q, want %q", diagsText(resp), tc.want)
			}
			if stub.requests != 0 || len(events) != 0 {
				t.Errorf("requests = %d, progress = %q; want neither", stub.requests, events)
			}
		})
	}
}

func TestBucketMetadataImportActionRefusesBackendWithoutAdminAPI(t *testing.T) {
	stub := &bucketMetadataImportStub{s3Only: true}
	resp, events := invokeActionForUnitTest(t, NewBucketMetadataImportAction(), http.HandlerFunc(stub.handler), map[string]tftypes.Value{
		"bucket":   tftypes.NewValue(tftypes.String, "test-bucket"),
		"metadata": tftypes.NewValue(tftypes.String, base64.StdEncoding.EncodeToString(testBucketMetadataZip(t, "test-bucket/tagging.xml"))),
	})
	text := diagsText(resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(text, "MinIO admin API not available") || !strings.Contains(text, "No metadata was imported.") {
		t.Fatalf("diagnostics = %q, want admin API error", text)
	}
	if stub.imports != 0 || len(events) != 0 {
		t.Errorf("imports = %d, progress = %q; want neither", stub.imports, events)
	}
}

func TestBucketMetadataImportActionValidatesRequiredValues(t *testing.T) {
	text := validateActionConfig(t, NewBucketMetadataImportAction(), map[string]tftypes.Value{
		"bucket":   tftypes.NewValue(tftypes.String, " "),
		"metadata": tftypes.NewValue(tftypes.String, ""),
	})
	if !strings.Contains(text, "Invalid bucket") || !strings.Contains(text, "Invalid metadata") {
		t.Fatalf("diagnostics = %q, want bucket and metadata errors", text)
	}
}

func TestBucketMetadataImportActionValidatesBucketLength(t *testing.T) {
	for _, bucket := range []string{"ab", strings.Repeat("a", 64)} {
		text := validateActionConfig(t, NewBucketMetadataImportAction(), map[string]tftypes.Value{
			"bucket":   tftypes.NewValue(tftypes.String, bucket),
			"metadata": tftypes.NewValue(tftypes.String, "eA=="),
		})
		if !strings.Contains(text, "Invalid bucket") || !strings.Contains(text, "3 and 63") {
			t.Errorf("bucket length %d: diagnostics = %q, want length error", len(bucket), text)
		}
	}
}

func TestBucketMetadataImportActionChecksTheZipAtValidate(t *testing.T) {
	for _, tc := range []struct {
		name     string
		metadata string
		want     string
	}{
		{name: "other bucket", metadata: base64.StdEncoding.EncodeToString(testBucketMetadataZip(t, "staging/tagging.xml", "prod/policy.json")), want: `belongs to bucket "prod", but the action bucket is "staging"`},
		{name: "not base64", metadata: "%%%", want: "Decoding bucket metadata"},
		{name: "not a zip", metadata: base64.StdEncoding.EncodeToString([]byte("not a zip")), want: "invalid metadata zip"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := validateActionConfig(t, NewBucketMetadataImportAction(), map[string]tftypes.Value{
				"bucket":   tftypes.NewValue(tftypes.String, "staging"),
				"metadata": tftypes.NewValue(tftypes.String, tc.metadata),
				"timeout":  tftypes.NewValue(tftypes.String, nil),
			})
			if !strings.Contains(text, tc.want) {
				t.Fatalf("diagnostics = %q, want %q", text, tc.want)
			}
		})
	}
}

func TestBucketMetadataImportActionAcceptsAMatchingZipAtValidate(t *testing.T) {
	for _, metadata := range []tftypes.Value{
		tftypes.NewValue(tftypes.String, base64.StdEncoding.EncodeToString(testBucketMetadataZip(t, "staging/tagging.xml", "staging/policy.json"))),
		tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
	} {
		text := validateActionConfig(t, NewBucketMetadataImportAction(), map[string]tftypes.Value{
			"bucket":   tftypes.NewValue(tftypes.String, "staging"),
			"metadata": metadata,
			"timeout":  tftypes.NewValue(tftypes.String, nil),
		})
		if text != "" {
			t.Errorf("metadata %s: diagnostics = %q, want none", metadata, text)
		}
	}
}
