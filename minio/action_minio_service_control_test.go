package minio

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func withNullActionValues(objectType tftypes.Object, values map[string]tftypes.Value) map[string]tftypes.Value {
	if values == nil {
		values = map[string]tftypes.Value{}
	}
	for name, valueType := range objectType.AttributeTypes {
		if _, ok := values[name]; !ok {
			values[name] = tftypes.NewValue(valueType, nil)
		}
	}
	return values
}

func validateActionConfig(t *testing.T, a action.Action, values map[string]tftypes.Value) string {
	t.Helper()
	v, ok := a.(action.ActionWithValidateConfig)
	if !ok {
		t.Fatalf("%T does not validate its config", a)
	}
	var schemaResp action.SchemaResponse
	a.Schema(context.Background(), action.SchemaRequest{}, &schemaResp)
	objectType := schemaResp.Schema.Type().TerraformType(context.Background()).(tftypes.Object)
	values = withNullActionValues(objectType, values)
	config := tfsdk.Config{
		Schema: schemaResp.Schema,
		Raw:    tftypes.NewValue(objectType, values),
	}
	var resp action.ValidateConfigResponse
	v.ValidateConfig(context.Background(), action.ValidateConfigRequest{Config: config}, &resp)
	var b strings.Builder
	for _, d := range resp.Diagnostics {
		b.WriteString(d.Summary() + ": " + d.Detail() + "\n")
	}
	return b.String()
}

func invokeActionForUnitTest(t *testing.T, a action.Action, handler http.Handler, values map[string]tftypes.Value) (action.InvokeResponse, []string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	configurable, ok := a.(action.ActionWithConfigure)
	if !ok {
		t.Fatalf("%T does not configure", a)
	}
	var configureResp action.ConfigureResponse
	configurable.Configure(context.Background(), action.ConfigureRequest{ProviderData: &S3MinioConfig{
		S3HostPort:     strings.TrimPrefix(srv.URL, "http://"),
		S3UserAccess:   "minioadmin",
		S3UserSecret:   "minioadmin",
		S3APISignature: "v4",
		S3Region:       "us-east-1",
		S3CompatMode:   true,
	}}, &configureResp)
	if configureResp.Diagnostics.HasError() {
		t.Fatalf("configure: %v", configureResp.Diagnostics)
	}

	var schemaResp action.SchemaResponse
	a.Schema(context.Background(), action.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", schemaResp.Diagnostics)
	}
	objectType := schemaResp.Schema.Type().TerraformType(context.Background()).(tftypes.Object)
	values = withNullActionValues(objectType, values)
	config := tfsdk.Config{
		Schema: schemaResp.Schema,
		Raw:    tftypes.NewValue(objectType, values),
	}

	var events []string
	resp := action.InvokeResponse{SendProgress: func(e action.InvokeProgressEvent) { events = append(events, e.Message) }}
	a.Invoke(context.Background(), action.InvokeRequest{Config: config}, &resp)
	return resp, events
}

type serviceControlStub struct {
	mu      sync.Mutex
	calls   map[string]int
	deny    map[string]bool
	nodeErr string
	s3Only  bool
}

func (s *serviceControlStub) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls == nil {
		s.calls = map[string]int{}
	}
	w.Header().Set("Content-Type", "application/json")
	if s.s3Only {
		if strings.HasSuffix(r.URL.Path, "/service") {
			s.calls[r.URL.Query().Get("action")]++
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
	case strings.HasSuffix(r.URL.Path, "/service"):
		operation := r.URL.Query().Get("action")
		s.calls[operation]++
		if s.deny[operation] {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"Code":"AccessDenied","Message":"Access Denied."}`)
			return
		}
		if s.nodeErr != "" {
			_, _ = io.WriteString(w, `{"results":[{"host":"node1","err":"`+s.nodeErr+`"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	default:
		http.NotFound(w, r)
	}
}

func TestServiceControlActionsInvoke(t *testing.T) {
	cases := []struct {
		name        string
		newAction   func() action.Action
		operation   string
		progress    string
		success     string
		nothingDone string
	}{
		{name: "stop", newAction: NewServiceStopAction, operation: "stop", progress: "Stopping the MinIO server", success: "Stop requested; MinIO is shutting down", nothingDone: "Nothing was stopped."},
		{name: "freeze", newAction: NewServiceFreezeAction, operation: "freeze", progress: "Freezing the MinIO server", success: "MinIO cluster frozen; all S3 API calls are suspended", nothingDone: "Nothing was frozen."},
		{name: "unfreeze", newAction: NewServiceUnfreezeAction, operation: "unfreeze", progress: "Unfreezing the MinIO server", success: "MinIO cluster unfrozen; S3 API calls are resumed", nothingDone: "Nothing was unfrozen."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := &serviceControlStub{}
			resp, events := invokeActionForUnitTest(t, tc.newAction(), http.HandlerFunc(stub.handler), nil)
			if resp.Diagnostics.HasError() {
				t.Fatalf("invoke failed: %s", diagsText(resp))
			}
			if stub.calls[tc.operation] != 1 {
				t.Errorf("%s requests = %d, want 1", tc.operation, stub.calls[tc.operation])
			}
			if len(events) != 2 || events[0] != tc.progress || events[1] != tc.success {
				t.Errorf("progress = %q, want %q and %q", events, tc.progress, tc.success)
			}

			s3Stub := &serviceControlStub{s3Only: true}
			s3Resp, s3Events := invokeActionForUnitTest(t, tc.newAction(), http.HandlerFunc(s3Stub.handler), nil)
			text := diagsText(s3Resp)
			if !s3Resp.Diagnostics.HasError() || !strings.Contains(text, "MinIO admin API not available") || !strings.Contains(text, tc.nothingDone) {
				t.Errorf("S3-only diagnostics = %q, want admin API error and %q", text, tc.nothingDone)
			}
			if len(s3Stub.calls) != 0 || len(s3Events) != 0 {
				t.Errorf("S3-only calls = %v, progress = %q; want no mutation or progress", s3Stub.calls, s3Events)
			}
		})
	}
}

func TestServiceControlActionsReportNodeErrors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		newAction func() action.Action
		operation string
	}{
		{name: "stop", newAction: NewServiceStopAction, operation: "stop"},
		{name: "freeze", newAction: NewServiceFreezeAction, operation: "freeze"},
		{name: "unfreeze", newAction: NewServiceUnfreezeAction, operation: "unfreeze"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &serviceControlStub{nodeErr: "boom"}
			resp, events := invokeActionForUnitTest(t, tc.newAction(), http.HandlerFunc(stub.handler), nil)
			if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "node1") || !strings.Contains(diagsText(resp), "boom") || !strings.Contains(diagsText(resp), "other nodes were changed") {
				t.Fatalf("diagnostics = %q, want the node error and changed-node warning", diagsText(resp))
			}
			if stub.calls[tc.operation] != 1 || len(events) != 1 {
				t.Errorf("calls = %v, progress = %q; want one request and only initial progress", stub.calls, events)
			}
		})
	}
}

func TestServiceControlActionsReportDeniedRequests(t *testing.T) {
	for _, tc := range []struct {
		name      string
		newAction func() action.Action
		operation string
	}{
		{name: "stop", newAction: NewServiceStopAction, operation: "stop"},
		{name: "freeze", newAction: NewServiceFreezeAction, operation: "freeze"},
		{name: "unfreeze", newAction: NewServiceUnfreezeAction, operation: "unfreeze"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &serviceControlStub{deny: map[string]bool{tc.operation: true}}
			resp, events := invokeActionForUnitTest(t, tc.newAction(), http.HandlerFunc(stub.handler), nil)
			if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "Access Denied.") {
				t.Fatalf("diagnostics = %q, want Access Denied", diagsText(resp))
			}
			if stub.calls[tc.operation] != 1 || len(events) != 1 {
				t.Errorf("calls = %v, progress = %q; want one request and only the initial progress", stub.calls, events)
			}
		})
	}
}

func TestNewActionsRejectBadTimeoutBeforeAdminCall(t *testing.T) {
	cases := []struct {
		name      string
		newAction func() action.Action
		values    map[string]tftypes.Value
	}{
		{name: "stop", newAction: NewServiceStopAction, values: map[string]tftypes.Value{}},
		{name: "freeze", newAction: NewServiceFreezeAction, values: map[string]tftypes.Value{}},
		{name: "unfreeze", newAction: NewServiceUnfreezeAction, values: map[string]tftypes.Value{}},
		{name: "config restore", newAction: NewConfigRestoreAction, values: map[string]tftypes.Value{
			"restore_id": tftypes.NewValue(tftypes.String, "restore-123"),
		}},
		{name: "bucket metadata import", newAction: NewBucketMetadataImportAction, values: map[string]tftypes.Value{
			"bucket":   tftypes.NewValue(tftypes.String, "test-bucket"),
			"metadata": tftypes.NewValue(tftypes.String, "eA=="),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			values := tc.values
			values["timeout"] = tftypes.NewValue(tftypes.String, "5 min")
			text := validateActionConfig(t, tc.newAction(), values)
			if !strings.Contains(text, "Invalid timeout") {
				t.Fatalf("validate diagnostics = %q, want Invalid timeout", text)
			}

			var requests atomic.Int32
			handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				requests.Add(1)
			})
			resp, _ := invokeActionForUnitTest(t, tc.newAction(), handler, values)
			if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "Invalid timeout") {
				t.Fatalf("invoke diagnostics = %q, want Invalid timeout", diagsText(resp))
			}
			if requests.Load() != 0 {
				t.Errorf("admin requests = %d, want 0", requests.Load())
			}
		})
	}
}
