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

const (
	stubPool1 = "http://minio{1...4}/data{1...4}"
	stubPool2 = "http://minio{5...8}/data{1...4}"
)

// poolDecommissionStub answers the pool status with statusBodies in turn and
// keeps answering the last one.
type poolDecommissionStub struct {
	mu           sync.Mutex
	starts       int
	startedPool  string
	statusCalls  int
	s3Only       bool
	listBody     string
	startCode    int
	startBody    string
	statusBodies []string
}

func (s *poolDecommissionStub) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if s.s3Only {
		if strings.HasSuffix(r.URL.Path, "/pools/decommission") {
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
	case strings.HasSuffix(r.URL.Path, "/pools/list"):
		body := s.listBody
		if body == "" {
			body = `[` + poolStatusJSON(0, stubPool1, idleDecommission) + `,` + poolStatusJSON(1, stubPool2, idleDecommission) + `]`
		}
		_, _ = io.WriteString(w, body)
	case strings.HasSuffix(r.URL.Path, "/pools/decommission"):
		s.starts++
		s.startedPool = r.URL.Query().Get("pool")
		if s.startCode != 0 {
			w.WriteHeader(s.startCode)
			_, _ = io.WriteString(w, s.startBody)
		}
	case strings.HasSuffix(r.URL.Path, "/pools/status"):
		i := min(s.statusCalls, len(s.statusBodies)-1)
		s.statusCalls++
		_, _ = io.WriteString(w, poolStatusJSON(1, r.URL.Query().Get("pool"), s.statusBodies[i]))
	default:
		http.NotFound(w, r)
	}
}

// The decommission records as MinIO 2025-09 serializes them: a pool that was
// never decommissioned still has one, with a zero startTime; a failed or
// canceled one gets its startTime zeroed again.
const (
	idleDecommission     = `{"startTime":"0001-01-01T00:00:00Z","totalSize":1000,"currentSize":800}`
	runningDecommission  = `{"startTime":"2026-12-14T10:00:00Z","objectsDecommissioned":12,"bytesDecommissioned":2048}`
	running2Decommission = `{"startTime":"2026-12-14T10:00:00Z","objectsDecommissioned":98,"bytesDecommissioned":6357750,"objectsDecommissionedFailed":2}`
	completeDecommission = `{"startTime":"2026-12-14T10:00:00Z","complete":true,"objectsDecommissioned":100,"bytesDecommissioned":6291456}`
	failedDecommission   = `{"startTime":"0001-01-01T00:00:00Z","failed":true,"objectsDecommissioned":20,"bytesDecommissioned":1048576}`
	canceledDecommission = `{"startTime":"0001-01-01T00:00:00Z","canceled":true,"objectsDecommissioned":20,"bytesDecommissioned":1048576}`
)

func poolStatusJSON(id int, cmdline, decommission string) string {
	return `{"id":` + string(rune('0'+id)) + `,"cmdline":"` + cmdline + `","lastUpdate":"2026-12-14T10:00:00Z","decommissionInfo":` + decommission + `}`
}

func invokePoolDecommissionStart(t *testing.T, stub *poolDecommissionStub, pool string, waitForCompletion, timeout tftypes.Value) (action.InvokeResponse, []string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(stub.handler))
	t.Cleanup(srv.Close)

	a := &poolDecommissionStartAction{pollInterval: time.Millisecond}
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
			"pool":                tftypes.NewValue(tftypes.String, pool),
			"wait_for_completion": waitForCompletion,
			"timeout":             timeout,
		}),
	}

	var events []string
	resp := action.InvokeResponse{SendProgress: func(e action.InvokeProgressEvent) { events = append(events, e.Message) }}
	a.Invoke(context.Background(), action.InvokeRequest{Config: config}, &resp)
	return resp, events
}

var (
	decomNoWait      = tftypes.NewValue(tftypes.Bool, nil)
	decomWait        = tftypes.NewValue(tftypes.Bool, true)
	decomNoTimeout   = tftypes.NewValue(tftypes.String, nil)
	decomNothingDone = "No decommission was started."
)

func TestPoolDecommissionStartActionDoesNotWaitByDefault(t *testing.T) {
	stub := &poolDecommissionStub{statusBodies: []string{runningDecommission}}
	resp, events := invokePoolDecommissionStart(t, stub, stubPool2, decomNoWait, decomNoTimeout)
	if resp.Diagnostics.HasError() {
		t.Fatalf("invoke failed: %s", diagsText(resp))
	}
	if stub.starts != 1 || stub.startedPool != stubPool2 || stub.statusCalls != 0 {
		t.Errorf("starts = %d of pool %q, status calls = %d; want 1 of %q and 0", stub.starts, stub.startedPool, stub.statusCalls, stubPool2)
	}
	if len(events) != 1 || events[0] != "Started decommission of pool http://minio{5...8}/data{1...4}" {
		t.Errorf("progress = %q", events)
	}
}

func TestPoolDecommissionStartActionWaitsForCompletion(t *testing.T) {
	stub := &poolDecommissionStub{statusBodies: []string{runningDecommission, running2Decommission, completeDecommission}}
	resp, events := invokePoolDecommissionStart(t, stub, stubPool2, decomWait, decomNoTimeout)
	if resp.Diagnostics.HasError() {
		t.Fatalf("invoke failed: %s", diagsText(resp))
	}
	if stub.statusCalls != 3 {
		t.Errorf("status calls = %d, want 3", stub.statusCalls)
	}
	want := []string{
		"Started decommission of pool http://minio{5...8}/data{1...4}",
		"Decommissioning: 12 objects, 2.0 KiB moved",
		"Decommissioning: 98 objects, 6.1 MiB moved, 2 objects failed",
		"Pool decommission completed: 100 objects, 6.0 MiB moved. Now remove it from the command line of every MinIO server and restart them",
	}
	if strings.Join(events, "\n") != strings.Join(want, "\n") {
		t.Errorf("progress = %q, want %q", events, want)
	}
}

func TestPoolDecommissionStartActionReportsAFailedDecommission(t *testing.T) {
	stub := &poolDecommissionStub{statusBodies: []string{runningDecommission, failedDecommission}}
	resp, _ := invokePoolDecommissionStart(t, stub, stubPool2, decomWait, decomNoTimeout)
	want := "Waiting for the pool decommission: pool http://minio{5...8}/data{1...4}: the decommission failed or was canceled after 20 objects, 1.0 MiB moved; " +
		"the MinIO server log says why, and invoking the action again starts the decommission over"
	if !resp.Diagnostics.HasError() || strings.TrimSpace(diagsText(resp)) != want {
		t.Fatalf("diagnostics = %q, want %q", diagsText(resp), want)
	}
}

func TestPoolDecommissionStartActionReportsACanceledDecommission(t *testing.T) {
	stub := &poolDecommissionStub{statusBodies: []string{canceledDecommission}}
	resp, _ := invokePoolDecommissionStart(t, stub, stubPool2, decomWait, decomNoTimeout)
	if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "the decommission was canceled after 20 objects, 1.0 MiB moved") {
		t.Fatalf("diagnostics = %q, want the cancel", diagsText(resp))
	}
}

func TestPoolDecommissionStartActionTimesOutWhileRunning(t *testing.T) {
	stub := &poolDecommissionStub{statusBodies: []string{runningDecommission}}
	resp, _ := invokePoolDecommissionStart(t, stub, stubPool2, decomWait, tftypes.NewValue(tftypes.String, "2s"))
	if !resp.Diagnostics.HasError() || !strings.Contains(diagsText(resp), "the decommission is still running on the server: context deadline exceeded") {
		t.Fatalf("diagnostics = %q, want the timeout", diagsText(resp))
	}
	if stub.statusCalls < 2 {
		t.Errorf("status calls = %d, want the wait to poll until the timeout", stub.statusCalls)
	}
}

func TestPoolDecommissionStartActionExplainsARefusedStart(t *testing.T) {
	cases := map[string]struct {
		code int
		body string
		want string
	}{
		"another decommission": {
			code: http.StatusBadRequest,
			body: `{"Code":"XMinioDecommissionNotAllowed","Message":"decommission is already in progress"}`,
			want: "Starting the pool decommission: decommission is already in progress. MinIO runs one decommission at a time; follow the running one with `mc admin decommission status`",
		},
		"rebalance running": {
			code: http.StatusConflict,
			body: `{"Code":"XMinioAdminRebalanceAlreadyStarted","Message":"Pool rebalance is already started"}`,
			want: "Starting the pool decommission: Pool rebalance is already started. A decommission cannot start while a pool rebalance runs: wait for it to complete, or stop it with `mc admin rebalance stop`",
		},
		"single pool": {
			code: http.StatusNotImplemented,
			body: `{"Code":"NotImplemented","Message":"A header you provided implies functionality that is not implemented"}`,
			want: "Starting the pool decommission: A header you provided implies functionality that is not implemented. MinIO answers this when the deployment has a single server pool, or when its servers were started without the ellipsis syntax ({1...n}) that a decommission needs",
		},
		"unknown pool": {
			code: http.StatusBadRequest,
			body: `{"Code":"XMinioAdminInvalidArgument","Message":"Invalid arguments specified."}`,
			want: "Starting the pool decommission: Invalid arguments specified. MinIO answers this when no pool has this exact argument on its command line",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			stub := &poolDecommissionStub{startCode: tc.code, startBody: tc.body, statusBodies: []string{runningDecommission}}
			resp, events := invokePoolDecommissionStart(t, stub, stubPool2, decomWait, decomNoTimeout)
			if got := strings.TrimSpace(diagsText(resp)); got != tc.want {
				t.Errorf("diagnostics = %q, want %q", got, tc.want)
			}
			if stub.statusCalls != 0 || len(events) != 0 {
				t.Errorf("status calls = %d, progress = %q after a refused start, want neither", stub.statusCalls, events)
			}
		})
	}
}

func TestPoolDecommissionStartActionRefusesBeforeStarting(t *testing.T) {
	cases := map[string]struct {
		pool     string
		listBody string
		want     string
	}{
		"unknown pool": {
			pool: "http://minio{9...12}/data{1...4}",
			want: `The deployment has no pool "http://minio{9...12}/data{1...4}". A pool is named exactly as on the minio server command line; ` +
				`the deployment's pools are "http://minio{1...4}/data{1...4}", "http://minio{5...8}/data{1...4}".`,
		},
		"single pool": {
			pool:     stubPool1,
			listBody: `[` + poolStatusJSON(0, stubPool1, idleDecommission) + `]`,
			want:     "The deployment has a single server pool, and a decommission moves the pool's data onto other pools: add a pool first.",
		},
		"pool already decommissioning": {
			pool:     stubPool2,
			listBody: `[` + poolStatusJSON(0, stubPool1, idleDecommission) + `,` + poolStatusJSON(1, stubPool2, runningDecommission) + `]`,
			want:     `Pool "http://minio{5...8}/data{1...4}" is already being decommissioned. Follow it with ` + "`mc admin decommission status`, or cancel it with `mc admin decommission cancel`.",
		},
		"another pool decommissioning": {
			pool:     stubPool1,
			listBody: `[` + poolStatusJSON(0, stubPool1, idleDecommission) + `,` + poolStatusJSON(1, stubPool2, runningDecommission) + `]`,
			want:     `Pool "http://minio{5...8}/data{1...4}" is being decommissioned, and MinIO runs one decommission at a time. Wait until it completes, then decommission "http://minio{1...4}/data{1...4}".`,
		},
		"last remaining pool": {
			pool:     stubPool1,
			listBody: `[` + poolStatusJSON(0, stubPool1, idleDecommission) + `,` + poolStatusJSON(1, stubPool2, completeDecommission) + `]`,
			want: `Pool "http://minio{1...4}/data{1...4}" is the last pool that takes new data: MinIO no longer writes to a pool once a decommission has run on it, even one that failed or was canceled. ` +
				"MinIO would accept the decommission and then fail it, since its objects have nowhere to go.",
		},
		"last pool after a failed decommission of the other": {
			pool:     stubPool1,
			listBody: `[` + poolStatusJSON(0, stubPool1, idleDecommission) + `,` + poolStatusJSON(1, stubPool2, failedDecommission) + `]`,
			want:     `Pool "http://minio{1...4}/data{1...4}" is the last pool that takes new data`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			stub := &poolDecommissionStub{listBody: tc.listBody}
			resp, events := invokePoolDecommissionStart(t, stub, tc.pool, decomWait, decomNoTimeout)
			text := diagsText(resp)
			if !strings.HasPrefix(text, "Cannot decommission the pool: "+tc.want) || !strings.Contains(text, decomNothingDone) {
				t.Errorf("diagnostics = %q, want %q", text, tc.want)
			}
			if stub.starts != 0 || len(events) != 0 {
				t.Errorf("starts = %d, progress = %q, want neither", stub.starts, events)
			}
		})
	}
}

func TestPoolDecommissionStartActionRestartsAFailedDecommission(t *testing.T) {
	list := `[` + poolStatusJSON(0, stubPool1, idleDecommission) + `,` + poolStatusJSON(1, stubPool2, failedDecommission) + `]`
	stub := &poolDecommissionStub{listBody: list, statusBodies: []string{completeDecommission}}
	resp, _ := invokePoolDecommissionStart(t, stub, stubPool2, decomWait, decomNoTimeout)
	if resp.Diagnostics.HasError() {
		t.Fatalf("invoke failed: %s", diagsText(resp))
	}
	if stub.starts != 1 {
		t.Errorf("starts = %d, want 1", stub.starts)
	}
}

func TestPoolDecommissionStartActionSkipsADecommissionedPool(t *testing.T) {
	list := `[` + poolStatusJSON(0, stubPool1, idleDecommission) + `,` + poolStatusJSON(1, stubPool2, completeDecommission) + `]`
	stub := &poolDecommissionStub{listBody: list}
	resp, events := invokePoolDecommissionStart(t, stub, stubPool2, decomWait, decomNoTimeout)
	if resp.Diagnostics.HasError() {
		t.Fatalf("invoke failed: %s", diagsText(resp))
	}
	if stub.starts != 0 {
		t.Errorf("starts = %d, want 0 for a pool already decommissioned", stub.starts)
	}
	want := "Pool http://minio{5...8}/data{1...4} is already decommissioned: remove it from the command line of every MinIO server and restart them"
	if len(events) != 1 || events[0] != want {
		t.Errorf("progress = %q, want %q", events, want)
	}
}

func TestPoolDecommissionStartActionRefusesABackendWithoutTheAdminAPI(t *testing.T) {
	stub := &poolDecommissionStub{s3Only: true}
	resp, events := invokePoolDecommissionStart(t, stub, stubPool2, decomNoWait, decomNoTimeout)
	text := diagsText(resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(text, "MinIO admin API not available") || !strings.Contains(text, decomNothingDone) {
		t.Fatalf("diagnostics = %q, want the admin API error", text)
	}
	if stub.starts != 0 || len(events) != 0 {
		t.Errorf("starts = %d, progress = %q, want neither on a backend without the admin API", stub.starts, events)
	}
}

func TestPoolDecommissionStartActionValidatesItsConfig(t *testing.T) {
	cases := map[string]struct {
		pool, timeout string
		want          string
	}{
		"bad timeout": {pool: stubPool2, timeout: "-1h", want: `Invalid timeout: timeout must be a positive Go duration such as "5m", got "-1h"`},
		"blank pool":  {pool: " ", timeout: "1h", want: `Invalid pool: pool must be the pool's argument on the minio server command line, such as "http://minio{5...8}/data{1...4}"`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			text := validateActionConfig(t, NewPoolDecommissionStartAction(), map[string]tftypes.Value{
				"pool":                tftypes.NewValue(tftypes.String, tc.pool),
				"wait_for_completion": tftypes.NewValue(tftypes.Bool, true),
				"timeout":             tftypes.NewValue(tftypes.String, tc.timeout),
			})
			if strings.TrimSpace(text) != tc.want {
				t.Fatalf("diagnostics = %q, want %q", text, tc.want)
			}
		})
	}
}
