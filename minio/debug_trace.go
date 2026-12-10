package minio

import (
	"context"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

const debugTraceRedacted = "**REDACTED**"

var debugTraceSecretHeader = regexp.MustCompile(`(?im)^((?:X-Amz-Security-Token|X-Amz-Server-Side-Encryption-Customer-Key|X-Amz-Copy-Source-Server-Side-Encryption-Customer-Key)[ \t]*:[ \t]*)[^\r\n]*`)

var debugTraceSecretQuery = regexp.MustCompile(`(?i)((?:X-Amz-Security-Token|X-Amz-Signature)=)[^&\s]+`)

func newDebugTraceWriter(ctx context.Context, secrets ...string) *debugTraceWriter {
	var kept []string
	for _, s := range secrets {
		if s != "" {
			kept = append(kept, s)
		}
	}
	return &debugTraceWriter{ctx: ctx, secrets: kept}
}

func (w *debugTraceWriter) redact(trace string) string {
	trace = debugTraceSecretHeader.ReplaceAllString(trace, "${1}"+debugTraceRedacted)
	trace = debugTraceSecretQuery.ReplaceAllString(trace, "${1}"+debugTraceRedacted)
	for _, s := range w.secrets {
		trace = strings.ReplaceAll(trace, s, debugTraceRedacted)
	}
	return trace
}

func (w *debugTraceWriter) Write(p []byte) (int, error) {
	trace := strings.TrimRight(w.redact(string(p)), "\r\n")
	if strings.TrimSpace(trace) != "" {
		tflog.Debug(w.ctx, trace, map[string]interface{}{"minio_debug": true})
	}
	return len(p), nil
}
