package minio

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

type serviceRestartStub struct {
	mu           sync.Mutex
	restarts     int
	infoCalls    int
	denyRestart  bool
	unreadyPolls int
	// s3Only answers like an S3-compatible service with no MinIO admin API:
	// /minio/admin/... is read as an object in a bucket called "minio".
	s3Only bool
}

func (s *serviceRestartStub) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if s.s3Only {
		if strings.HasSuffix(r.URL.Path, "/service") {
			s.restarts++
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchBucket</Code><Message>The specified bucket does not exist</Message><BucketName>minio</BucketName></Error>`)
		return
	}
	switch {
	case strings.Contains(r.URL.Path, "/minio/admin/v4/"):
		// MinIO RELEASE.2025-09-07 answers the v4 admin API this way, and
		// madmin falls back to v3.
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = io.WriteString(w, `{"Code":"XMinioAdminVersionMismatch","Message":"Unexpected client 'admin' API version found 'v4', expected 'v3', please downgrade the client to older releases"}`)
	case strings.HasSuffix(r.URL.Path, "/service") && r.URL.Query().Get("action") == "restart":
		s.restarts++
		if s.denyRestart {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"Code":"AccessDenied","Message":"Access Denied."}`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	case strings.HasSuffix(r.URL.Path, "/info") && s.restarts == 0:
		// NewClient reads the server info before the action restarts
		// anything; only the polls after the restart are counted.
		_, _ = io.WriteString(w, `{"mode":"online"}`)
	case strings.HasSuffix(r.URL.Path, "/info"):
		s.infoCalls++
		if s.unreadyPolls < 0 || s.infoCalls <= s.unreadyPolls {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"Code":"XMinioServerNotInitialized","Message":"Server not initialized, please try again."}`)
			return
		}
		_, _ = io.WriteString(w, `{"mode":"online"}`)
	default:
		http.NotFound(w, r)
	}
}

func invokeServiceRestart(t *testing.T, stub *serviceRestartStub, waitForReady, timeout tftypes.Value) (action.InvokeResponse, []string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(stub.handler))
	t.Cleanup(srv.Close)

	a := &serviceRestartAction{settleDelay: time.Millisecond, pollInterval: time.Millisecond}
	var configureResp action.ConfigureResponse
	a.Configure(context.Background(), action.ConfigureRequest{ProviderData: &S3MinioConfig{
		S3HostPort:     strings.TrimPrefix(srv.URL, "http://"),
		S3UserAccess:   "minioadmin",
		S3UserSecret:   "minioadmin",
		S3APISignature: "v4",
		S3Region:       "us-east-1",
	}}, &configureResp)
	if configureResp.Diagnostics.HasError() {
		t.Fatalf("configure: %v", configureResp.Diagnostics)
	}

	var schemaResp action.SchemaResponse
	a.Schema(context.Background(), action.SchemaRequest{}, &schemaResp)
	config := tfsdk.Config{
		Schema: schemaResp.Schema,
		Raw: tftypes.NewValue(schemaResp.Schema.Type().TerraformType(context.Background()), map[string]tftypes.Value{
			"wait_for_ready": waitForReady,
			"timeout":        timeout,
		}),
	}

	var events []string
	resp := action.InvokeResponse{SendProgress: func(e action.InvokeProgressEvent) { events = append(events, e.Message) }}
	a.Invoke(context.Background(), action.InvokeRequest{Config: config}, &resp)
	return resp, events
}

func diagsText(resp action.InvokeResponse) string {
	var b strings.Builder
	for _, d := range resp.Diagnostics {
		b.WriteString(d.Summary() + ": " + d.Detail() + "\n")
	}
	return b.String()
}

func TestServiceRestartActionWaitsForTheServer(t *testing.T) {
	stub := &serviceRestartStub{unreadyPolls: 2}
	resp, events := invokeServiceRestart(t, stub, tftypes.NewValue(tftypes.Bool, nil), tftypes.NewValue(tftypes.String, nil))
	if resp.Diagnostics.HasError() {
		t.Fatalf("invoke failed: %s", diagsText(resp))
	}
	if stub.restarts != 1 {
		t.Errorf("restart requests = %d, want 1", stub.restarts)
	}
	if stub.infoCalls != 3 {
		t.Errorf("ServerInfo polls = %d, want 3: two while the server is down, one once it is back", stub.infoCalls)
	}
	if len(events) != 3 || events[0] != "Restarting the MinIO server" || events[1] != "Waiting for the MinIO server to come back" || !strings.HasPrefix(events[2], "The MinIO server is back after ") {
		t.Errorf("progress = %q", events)
	}
}

func TestServiceRestartActionReportsADeniedRestart(t *testing.T) {
	stub := &serviceRestartStub{denyRestart: true}
	resp, _ := invokeServiceRestart(t, stub, tftypes.NewValue(tftypes.Bool, nil), tftypes.NewValue(tftypes.String, nil))
	if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "Restarting the MinIO server: Access Denied.") {
		t.Fatalf("diagnostics = %q, want the denied restart", diagsText(resp))
	}
	if stub.infoCalls != 0 {
		t.Errorf("ServerInfo polls after a denied restart = %d, want 0", stub.infoCalls)
	}
}

func TestServiceRestartActionTimesOutWhenTheServerStaysDown(t *testing.T) {
	stub := &serviceRestartStub{unreadyPolls: -1}
	resp, _ := invokeServiceRestart(t, stub, tftypes.NewValue(tftypes.Bool, nil), tftypes.NewValue(tftypes.String, "5s"))
	if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "the server did not come back within 5s") {
		t.Fatalf("diagnostics = %q, want the timeout", diagsText(resp))
	}
	if stub.restarts != 1 || stub.infoCalls == 0 {
		t.Errorf("restarts = %d, ServerInfo polls = %d, want 1 and at least one poll before the timeout", stub.restarts, stub.infoCalls)
	}
}

func TestServiceRestartActionCanSkipTheWait(t *testing.T) {
	stub := &serviceRestartStub{unreadyPolls: -1}
	resp, events := invokeServiceRestart(t, stub, tftypes.NewValue(tftypes.Bool, false), tftypes.NewValue(tftypes.String, nil))
	if resp.Diagnostics.HasError() {
		t.Fatalf("invoke failed: %s", diagsText(resp))
	}
	if stub.restarts != 1 || stub.infoCalls != 0 {
		t.Errorf("restarts = %d, ServerInfo polls = %d, want 1 and 0", stub.restarts, stub.infoCalls)
	}
	if len(events) != 2 || events[1] != "Restart requested; not waiting for the server to come back" {
		t.Errorf("progress = %q", events)
	}
}

func TestServiceRestartActionRejectsABadTimeoutAtValidate(t *testing.T) {
	text := validateActionConfig(t, NewServiceRestartAction(), map[string]tftypes.Value{
		"wait_for_ready": tftypes.NewValue(tftypes.Bool, nil),
		"timeout":        tftypes.NewValue(tftypes.String, "5 min"),
	})
	if !strings.Contains(text, `Invalid timeout: timeout must be a positive Go duration such as "5m", got "5 min"`) {
		t.Fatalf("diagnostics = %q, want the invalid timeout", text)
	}
}

func TestServiceRestartActionAcceptsAGoodOrUnknownTimeout(t *testing.T) {
	for _, timeout := range []tftypes.Value{
		tftypes.NewValue(tftypes.String, "90s"),
		tftypes.NewValue(tftypes.String, nil),
		tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
	} {
		text := validateActionConfig(t, NewServiceRestartAction(), map[string]tftypes.Value{
			"wait_for_ready": tftypes.NewValue(tftypes.Bool, nil),
			"timeout":        timeout,
		})
		if text != "" {
			t.Errorf("timeout %s: diagnostics = %q, want none", timeout, text)
		}
	}
}

func TestServiceRestartActionRejectsABadTimeoutAtInvoke(t *testing.T) {
	stub := &serviceRestartStub{}
	resp, _ := invokeServiceRestart(t, stub, tftypes.NewValue(tftypes.Bool, nil), tftypes.NewValue(tftypes.String, "soon"))
	if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), `got "soon"`) {
		t.Fatalf("diagnostics = %q, want the invalid timeout", diagsText(resp))
	}
	if stub.restarts != 0 {
		t.Errorf("restart requests = %d, want 0: a timeout that was unknown at validate time and bad at invoke must fail before restarting", stub.restarts)
	}
}

// validateActionConfig runs an action's ValidateConfig on the given attribute
// values and returns the diagnostics as text.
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

func TestServiceRestartActionRefusesABackendWithoutTheAdminAPI(t *testing.T) {
	stub := &serviceRestartStub{s3Only: true}
	resp, events := invokeServiceRestart(t, stub, tftypes.NewValue(tftypes.Bool, nil), tftypes.NewValue(tftypes.String, nil))
	text := diagsText(resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(text, "MinIO admin API not available") || !strings.Contains(text, "Nothing was restarted.") {
		t.Fatalf("diagnostics = %q, want the admin API error", text)
	}
	if stub.restarts != 0 {
		t.Errorf("restart requests = %d, want 0 on a backend without the admin API", stub.restarts)
	}
	if len(events) != 0 {
		t.Errorf("progress = %q, want none: nothing was restarted", events)
	}
}
