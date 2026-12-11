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

// poolRebalanceStub answers the rebalance status with statuses in turn and
// keeps answering the last one.
type poolRebalanceStub struct {
	mu           sync.Mutex
	starts       int
	statusCalls  int
	denyStart    bool
	singlePool   bool
	s3Only       bool
	statusBodies []string
}

func (s *poolRebalanceStub) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if s.s3Only {
		if strings.HasSuffix(r.URL.Path, "/rebalance/start") {
			s.starts++
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchBucket</Code><Message>The specified bucket does not exist</Message><BucketName>minio</BucketName></Error>`)
		return
	}
	switch {
	case strings.Contains(r.URL.Path, "/minio/admin/v4/"):
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = io.WriteString(w, `{"Code":"XMinioAdminVersionMismatch","Message":"Unexpected client 'admin' API version found 'v4', expected 'v3', please downgrade the client to older releases"}`)
	case strings.HasSuffix(r.URL.Path, "/info"):
		_, _ = io.WriteString(w, `{"mode":"online"}`)
	case strings.HasSuffix(r.URL.Path, "/rebalance/start"):
		s.starts++
		if s.singlePool {
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = io.WriteString(w, `{"Code":"NotImplemented","Message":"A header you provided implies functionality that is not implemented"}`)
			return
		}
		if s.denyStart {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"Code":"XMinioAdminRebalanceAlreadyStarted","Message":"Pool rebalance is already started"}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"0b4d5e3c-rebalance"}`)
	case strings.HasSuffix(r.URL.Path, "/rebalance/status"):
		i := min(s.statusCalls, len(s.statusBodies)-1)
		s.statusCalls++
		_, _ = io.WriteString(w, s.statusBodies[i])
	default:
		http.NotFound(w, r)
	}
}

func rebalanceStatusBody(statuses ...string) string {
	pools := make([]string, len(statuses))
	for i, st := range statuses {
		pools[i] = `{"id":` + string(rune('0'+i)) + `,"status":"` + st + `","used":40,"progress":{"objects":12,"versions":12,"bytes":2048}}`
	}
	return `{"ID":"0b4d5e3c-rebalance","pools":[` + strings.Join(pools, ",") + `]}`
}

func invokePoolRebalanceStart(t *testing.T, stub *poolRebalanceStub, waitForCompletion, timeout tftypes.Value) (action.InvokeResponse, []string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(stub.handler))
	t.Cleanup(srv.Close)

	a := &poolRebalanceStartAction{pollInterval: time.Millisecond}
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
			"wait_for_completion": waitForCompletion,
			"timeout":             timeout,
		}),
	}

	var events []string
	resp := action.InvokeResponse{SendProgress: func(e action.InvokeProgressEvent) { events = append(events, e.Message) }}
	a.Invoke(context.Background(), action.InvokeRequest{Config: config}, &resp)
	return resp, events
}

func TestPoolRebalanceStartActionDoesNotWaitByDefault(t *testing.T) {
	stub := &poolRebalanceStub{statusBodies: []string{rebalanceStatusBody("Started", "Started")}}
	resp, events := invokePoolRebalanceStart(t, stub, tftypes.NewValue(tftypes.Bool, nil), tftypes.NewValue(tftypes.String, nil))
	if resp.Diagnostics.HasError() {
		t.Fatalf("invoke failed: %s", diagsText(resp))
	}
	if stub.starts != 1 || stub.statusCalls != 0 {
		t.Errorf("starts = %d, status calls = %d, want 1 and 0", stub.starts, stub.statusCalls)
	}
	if len(events) != 1 || events[0] != "Started pool rebalance 0b4d5e3c-rebalance" {
		t.Errorf("progress = %q", events)
	}
}

func TestPoolRebalanceStartActionWaitsForCompletion(t *testing.T) {
	stub := &poolRebalanceStub{statusBodies: []string{
		rebalanceStatusBody("Started", "Started"),
		rebalanceStatusBody("Completed", "Started"),
		rebalanceStatusBody("Completed", "Completed"),
	}}
	resp, events := invokePoolRebalanceStart(t, stub, tftypes.NewValue(tftypes.Bool, true), tftypes.NewValue(tftypes.String, nil))
	if resp.Diagnostics.HasError() {
		t.Fatalf("invoke failed: %s", diagsText(resp))
	}
	if stub.statusCalls != 3 {
		t.Errorf("status calls = %d, want 3", stub.statusCalls)
	}
	want := []string{
		"Started pool rebalance 0b4d5e3c-rebalance",
		"Rebalancing: pool 0: 12 objects, 2.0 KiB moved; pool 1: 12 objects, 2.0 KiB moved",
		"Rebalancing: pool 1: 12 objects, 2.0 KiB moved",
		"Pool rebalance completed",
	}
	if strings.Join(events, "\n") != strings.Join(want, "\n") {
		t.Errorf("progress = %q, want %q", events, want)
	}
}

func TestPoolRebalanceStartActionReportsAFailedPool(t *testing.T) {
	stub := &poolRebalanceStub{statusBodies: []string{
		rebalanceStatusBody("Started", "Started"),
		rebalanceStatusBody("Completed", "Failed"),
	}}
	resp, _ := invokePoolRebalanceStart(t, stub, tftypes.NewValue(tftypes.Bool, true), tftypes.NewValue(tftypes.String, nil))
	if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "the rebalance did not complete: pool 1 is failed") {
		t.Fatalf("diagnostics = %q, want the failed pool", diagsText(resp))
	}
}

func TestPoolRebalanceStartActionReportsAStoppedRebalance(t *testing.T) {
	stub := &poolRebalanceStub{statusBodies: []string{rebalanceStatusBody("Stopped", "Stopped")}}
	resp, _ := invokePoolRebalanceStart(t, stub, tftypes.NewValue(tftypes.Bool, true), tftypes.NewValue(tftypes.String, nil))
	if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "pool 0 is stopped, pool 1 is stopped") {
		t.Fatalf("diagnostics = %q, want the stopped pools", diagsText(resp))
	}
}

func TestPoolRebalanceStartActionTimesOutWhileRunning(t *testing.T) {
	stub := &poolRebalanceStub{statusBodies: []string{rebalanceStatusBody("Started", "Started")}}
	resp, _ := invokePoolRebalanceStart(t, stub, tftypes.NewValue(tftypes.Bool, true), tftypes.NewValue(tftypes.String, "5s"))
	if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "the rebalance is still running on the server") {
		t.Fatalf("diagnostics = %q, want the timeout", diagsText(resp))
	}
	if stub.statusCalls == 0 {
		t.Error("the rebalance status was never read before the timeout")
	}
}

func TestPoolRebalanceStartActionReportsARefusedStart(t *testing.T) {
	stub := &poolRebalanceStub{denyStart: true, statusBodies: []string{rebalanceStatusBody("Started")}}
	resp, _ := invokePoolRebalanceStart(t, stub, tftypes.NewValue(tftypes.Bool, true), tftypes.NewValue(tftypes.String, nil))
	if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "Starting the pool rebalance: Pool rebalance is already started") {
		t.Fatalf("diagnostics = %q, want the refused start", diagsText(resp))
	}
	if stub.statusCalls != 0 {
		t.Errorf("status calls after a refused start = %d, want 0", stub.statusCalls)
	}
}

func TestPoolRebalanceStartActionRefusesABackendWithoutTheAdminAPI(t *testing.T) {
	stub := &poolRebalanceStub{s3Only: true}
	resp, events := invokePoolRebalanceStart(t, stub, tftypes.NewValue(tftypes.Bool, nil), tftypes.NewValue(tftypes.String, nil))
	text := diagsText(resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(text, "MinIO admin API not available") || !strings.Contains(text, "No rebalance was started.") {
		t.Fatalf("diagnostics = %q, want the admin API error", text)
	}
	if stub.starts != 0 || len(events) != 0 {
		t.Errorf("starts = %d, progress = %q, want neither on a backend without the admin API", stub.starts, events)
	}
}

func TestPoolRebalanceStartActionReportsAStopBeforeThePoolsCatchUp(t *testing.T) {
	stopped := strings.Replace(rebalanceStatusBody("Started", "None"), `"pools"`, `"stoppedAt":"2026-12-11T10:00:00Z","pools"`, 1)
	stub := &poolRebalanceStub{statusBodies: []string{stopped}}
	resp, _ := invokePoolRebalanceStart(t, stub, tftypes.NewValue(tftypes.Bool, true), tftypes.NewValue(tftypes.String, nil))
	if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "the rebalance was stopped at 2026-12-11T10:00:00Z before it completed") {
		t.Fatalf("diagnostics = %q, want the stop", diagsText(resp))
	}
}

func TestPoolRebalanceStartActionCompletesWhenThePoolsAreBalanced(t *testing.T) {
	stub := &poolRebalanceStub{statusBodies: []string{rebalanceStatusBody("None", "None")}}
	resp, events := invokePoolRebalanceStart(t, stub, tftypes.NewValue(tftypes.Bool, true), tftypes.NewValue(tftypes.String, nil))
	if resp.Diagnostics.HasError() {
		t.Fatalf("invoke failed: %s", diagsText(resp))
	}
	if len(events) != 2 || events[1] != "Pool rebalance completed: the pools were already balanced, nothing was moved" {
		t.Errorf("progress = %q", events)
	}
}

func TestPoolRebalanceStartActionExplainsASinglePoolDeployment(t *testing.T) {
	stub := &poolRebalanceStub{singlePool: true}
	resp, _ := invokePoolRebalanceStart(t, stub, tftypes.NewValue(tftypes.Bool, nil), tftypes.NewValue(tftypes.String, nil))
	if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "the deployment has a single server pool; a rebalance needs at least two") {
		t.Fatalf("diagnostics = %q, want the single-pool hint", diagsText(resp))
	}
}

func TestPoolRebalanceStartActionRejectsABadTimeoutAtValidate(t *testing.T) {
	text := validateActionConfig(t, NewPoolRebalanceStartAction(), map[string]tftypes.Value{
		"wait_for_completion": tftypes.NewValue(tftypes.Bool, true),
		"timeout":             tftypes.NewValue(tftypes.String, "-1h"),
	})
	if !strings.Contains(text, `Invalid timeout: timeout must be a positive Go duration such as "5m", got "-1h"`) {
		t.Fatalf("diagnostics = %q, want the invalid timeout", text)
	}
}
