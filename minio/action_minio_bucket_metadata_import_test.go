package minio

import (
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

type bucketMetadataImportStub struct {
	mu      sync.Mutex
	imports int
	bucket  string
	body    []byte
	result  string
	s3Only  bool
}

func (s *bucketMetadataImportStub) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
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

func TestBucketMetadataImportActionInvokesImport(t *testing.T) {
	stub := &bucketMetadataImportStub{}
	content := []byte("zip-content")
	resp, events := invokeActionForUnitTest(t, NewBucketMetadataImportAction(), http.HandlerFunc(stub.handler), map[string]tftypes.Value{
		"bucket":   tftypes.NewValue(tftypes.String, "test-bucket"),
		"metadata": tftypes.NewValue(tftypes.String, base64.StdEncoding.EncodeToString(content)),
	})
	if resp.Diagnostics.HasError() {
		t.Fatalf("invoke failed: %s", diagsText(resp))
	}
	if stub.imports != 1 || stub.bucket != "test-bucket" || string(stub.body) != string(content) {
		t.Errorf("imports = %d, bucket = %q, body = %q; want one import of test-bucket with %q", stub.imports, stub.bucket, stub.body, content)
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
		"metadata": tftypes.NewValue(tftypes.String, base64.StdEncoding.EncodeToString([]byte("zip"))),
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
	if stub.imports != 0 || len(events) != 0 {
		t.Errorf("imports = %d, progress = %q; want neither", stub.imports, events)
	}
}

func TestBucketMetadataImportActionRefusesBackendWithoutAdminAPI(t *testing.T) {
	stub := &bucketMetadataImportStub{s3Only: true}
	resp, events := invokeActionForUnitTest(t, NewBucketMetadataImportAction(), http.HandlerFunc(stub.handler), map[string]tftypes.Value{
		"bucket":   tftypes.NewValue(tftypes.String, "test-bucket"),
		"metadata": tftypes.NewValue(tftypes.String, base64.StdEncoding.EncodeToString([]byte("zip"))),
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
