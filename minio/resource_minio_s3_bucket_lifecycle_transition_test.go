package minio

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestS3BucketLifecycleTransitionTimingDiff(t *testing.T) {
	cases := []struct {
		name    string
		timing  map[string]cty.Value
		wantErr string
	}{
		{name: "immediately", timing: map[string]cty.Value{"days": cty.NumberIntVal(0)}},
		{name: "after days", timing: map[string]cty.Value{"days": cty.NumberIntVal(30)}},
		{name: "on a date", timing: map[string]cty.Value{"date": cty.StringVal("2030-06-01")}},
		{name: "days known after apply", timing: map[string]cty.Value{"days": cty.UnknownVal(cty.Number)}},
		{name: "date known after apply", timing: map[string]cty.Value{"date": cty.UnknownVal(cty.String)}},
		{name: "neither", wantErr: `rule "tier": transition[0] requires either days or date`},
		{name: "empty date", timing: map[string]cty.Value{"date": cty.StringVal("")}, wantErr: "requires either days or date"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config, resourceConfig := lifecycleTransitionConfig(t, tc.timing)
			_, err := resourceMinioS3BucketLifecycle().Diff(context.Background(),
				&terraform.InstanceState{RawConfig: config}, resourceConfig, nil)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}

// MinIO gets no Days element for 0 days and returns none, so the state has to
// match the configuration without it.
func TestS3BucketLifecycleImmediateTransitionHasNoDrift(t *testing.T) {
	var stored []byte
	s3Client := lifecycleStubClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !r.URL.Query().Has("lifecycle") {
			return
		}
		switch {
		case r.Method == http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read lifecycle: %v", err)
			}
			stored = body
		case stored == nil:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(dataSourceBucketStubXML("NoSuchLifecycleConfiguration", "The lifecycle configuration does not exist")))
		default:
			_, _ = w.Write(stored)
		}
	})

	client := &S3MinioClient{S3Client: s3Client}
	r := resourceMinioS3BucketLifecycle()
	config, resourceConfig := lifecycleTransitionConfig(t, map[string]cty.Value{"days": cty.NumberIntVal(0)})

	diff, err := r.Diff(context.Background(), &terraform.InstanceState{RawConfig: config}, resourceConfig, client)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	state, diags := r.Apply(context.Background(), &terraform.InstanceState{}, diff, client)
	if diags.HasError() {
		t.Fatalf("apply: %v", diags)
	}
	if !strings.Contains(string(stored), "<StorageClass>COLD</StorageClass>") {
		t.Fatalf("stored lifecycle has no transition: %s", stored)
	}

	state.RawConfig = config
	diff, err = r.Diff(context.Background(), state, resourceConfig, client)
	if err != nil {
		t.Fatalf("second plan: %v", err)
	}
	if !diff.Empty() {
		t.Fatalf("second plan is not empty: %v", diff)
	}
}

func lifecycleTransitionConfig(t *testing.T, timing map[string]cty.Value) (cty.Value, *terraform.ResourceConfig) {
	t.Helper()
	transition := map[string]cty.Value{"storage_class": cty.StringVal("COLD")}
	for k, v := range timing {
		transition[k] = v
	}
	block := resourceMinioS3BucketLifecycle().CoreConfigSchema()
	config, err := block.CoerceValue(cty.ObjectVal(map[string]cty.Value{
		"bucket": cty.StringVal("test-bucket"),
		"rule": cty.ListVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{
			"id":         cty.StringVal("tier"),
			"transition": cty.ListVal([]cty.Value{cty.ObjectVal(transition)}),
		})}),
	}))
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	return config, terraform.NewResourceConfigShimmed(config, block)
}
