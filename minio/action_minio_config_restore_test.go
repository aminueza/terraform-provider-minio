package minio

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

type configRestoreStub struct {
	mu        sync.Mutex
	restores  int
	restoreID string
	s3Only    bool
	deny      bool
}

func (s *configRestoreStub) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if s.s3Only {
		if strings.HasSuffix(r.URL.Path, "/restore-config-history-kv") {
			s.restores++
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
	case strings.HasSuffix(r.URL.Path, "/restore-config-history-kv"):
		s.restores++
		s.restoreID = r.URL.Query().Get("restoreId")
		if s.deny {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"Code":"AccessDenied","Message":"Access Denied."}`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	default:
		http.NotFound(w, r)
	}
}

func TestConfigRestoreActionInvokesRestore(t *testing.T) {
	stub := &configRestoreStub{}
	resp, events := invokeActionForUnitTest(t, NewConfigRestoreAction(), http.HandlerFunc(stub.handler), map[string]tftypes.Value{
		"restore_id": tftypes.NewValue(tftypes.String, "restore-123"),
	})
	if resp.Diagnostics.HasError() {
		t.Fatalf("invoke failed: %s", diagsText(resp))
	}
	if stub.restores != 1 || stub.restoreID != "restore-123" {
		t.Errorf("restores = %d for %q, want 1 for restore-123", stub.restores, stub.restoreID)
	}
	want := []string{"Restoring MinIO configuration from restore-123", "Restored MinIO configuration from restore-123"}
	if len(events) != len(want) || events[0] != want[0] || events[1] != want[1] {
		t.Errorf("progress = %q, want %q", events, want)
	}
}

func TestConfigRestoreActionReportsDeniedRestore(t *testing.T) {
	stub := &configRestoreStub{deny: true}
	resp, events := invokeActionForUnitTest(t, NewConfigRestoreAction(), http.HandlerFunc(stub.handler), map[string]tftypes.Value{
		"restore_id": tftypes.NewValue(tftypes.String, "restore-123"),
	})
	if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "Access Denied.") {
		t.Fatalf("diagnostics = %q, want Access Denied", diagsText(resp))
	}
	if stub.restores != 1 || len(events) != 1 {
		t.Errorf("restores = %d, progress = %q; want one request and only initial progress", stub.restores, events)
	}
}

func TestConfigRestoreActionRefusesBackendWithoutAdminAPI(t *testing.T) {
	stub := &configRestoreStub{s3Only: true}
	resp, events := invokeActionForUnitTest(t, NewConfigRestoreAction(), http.HandlerFunc(stub.handler), map[string]tftypes.Value{
		"restore_id": tftypes.NewValue(tftypes.String, "restore-123"),
	})
	text := diagsText(resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(text, "MinIO admin API not available") || !strings.Contains(text, "No configuration was restored.") {
		t.Fatalf("diagnostics = %q, want admin API error", text)
	}
	if stub.restores != 0 || len(events) != 0 {
		t.Errorf("restores = %d, progress = %q; want neither", stub.restores, events)
	}
}

func TestConfigRestoreActionValidatesRestoreID(t *testing.T) {
	for _, value := range []tftypes.Value{
		tftypes.NewValue(tftypes.String, " "),
		tftypes.NewValue(tftypes.String, ""),
	} {
		text := validateActionConfig(t, NewConfigRestoreAction(), map[string]tftypes.Value{"restore_id": value})
		if !strings.Contains(text, "Invalid restore ID") || !strings.Contains(text, "must not be blank") {
			t.Errorf("value %s: diagnostics = %q, want blank restore ID error", value, text)
		}
	}
}
