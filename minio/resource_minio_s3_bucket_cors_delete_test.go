package minio

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// Deleting the resource must send DeleteBucketCors. Some S3 backends
// answer a CORSConfiguration with no rules with MalformedXML, so writing an
// empty configuration left the old one in place and failed the destroy.
func TestDeleteBucketCorsSendsDelete(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []string
	)
	client := lifecycleStubClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.RawQuery)
		mu.Unlock()

		if _, ok := r.URL.Query()["cors"]; !ok {
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method == http.MethodPut {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>MalformedXML</Code><Message>The XML you provided was not well-formed or did not validate against our published schema.</Message></Error>`)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	d := schema.TestResourceDataRaw(t, resourceMinioS3BucketCors().Schema, map[string]interface{}{
		"bucket": "test-bucket",
		"cors_rule": []interface{}{
			map[string]interface{}{
				"allowed_methods": []interface{}{"GET"},
				"allowed_origins": []interface{}{"https://example.com"},
			},
		},
	})
	d.SetId("test-bucket")

	diags := minioDeleteBucketCors(context.Background(), d, &S3MinioClient{S3Client: client})
	if diags.HasError() {
		t.Fatalf("delete failed: %v", diags)
	}

	mu.Lock()
	defer mu.Unlock()
	sawDelete := false
	for _, req := range requests {
		if req == "PUT cors=" {
			t.Errorf("delete wrote a CORS configuration instead of deleting it; requests: %v", requests)
		}
		if req == "DELETE cors=" {
			sawDelete = true
		}
	}
	if !sawDelete {
		t.Errorf("delete did not send DeleteBucketCors; requests: %v", requests)
	}
}
