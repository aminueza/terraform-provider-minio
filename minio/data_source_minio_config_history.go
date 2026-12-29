package minio

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/minio/madmin-go/v4"
)

// configHistoryLimit is the count sent for "every entry". MinIO routes
// list-config-history-kv only for a count matching [0-9]+ (cmd/admin-router.go),
// so -1 never reaches the handler and comes back as the "admin API is not
// supported" error, and madmin-go turns 0 into 10.
const configHistoryLimit = 1000000

// configHistoryRetryMargin is the time a listing gets on top of
// request_timeout_seconds for madmin-go's retries. A variable so tests can
// shorten it.
var configHistoryRetryMargin = unsupportedAdminAPITimeout

func dataSourceMinioConfigHistory() *schema.Resource {
	return &schema.Resource{
		ReadContext: dataSourceMinioConfigHistoryRead,
		Description: "Lists MinIO configuration change history. " +
			"Useful for auditing config changes and identifying restore points.",

		Schema: map[string]*schema.Schema{
			"limit": {
				Type:     schema.TypeInt,
				Optional: true,
				Default:  configHistoryLimit,
				Description: "Number of history entries to ask MinIO for. The default (1000000) and -1 return every entry, " +
					"and 0 asks for 10. MinIO picks the entries before it sorts them by time, so a smaller limit returns an " +
					"arbitrary subset, not the newest entries. With more than 1000 entries it can also return more than the limit: " +
					"it stops at the limit only inside the page of 1000 entries where it reaches it, and returns every entry of the later pages.",
				ValidateFunc: validation.IntAtLeast(-1),
			},
			// Sensitive on the whole list: entries is computed-only, which the
			// SDK serves as one list(object) attribute, so a flag on the nested
			// data would be ignored, and data holds the secrets of each change.
			"entries": {
				Type:        schema.TypeList,
				Computed:    true,
				Sensitive:   true,
				Description: "List of configuration history entries. Sensitive as a whole, because each entry's `data` holds the secrets of that config change.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"restore_id": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "Unique identifier for this config restore point.",
						},
						"create_time": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "Timestamp when this config was created.",
						},
						"data": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "Configuration data at this restore point.",
						},
					},
				},
			},
		},
	}
}

func dataSourceMinioConfigHistoryRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	client := meta.(*S3MinioClient)
	limit := d.Get("limit").(int)
	if limit == -1 {
		limit = configHistoryLimit
	}

	tflog.Debug(ctx, fmt.Sprintf("Listing config history with limit: %d", limit))

	history, err := listConfigHistory(ctx, client, limit)
	if err != nil {
		if configHistoryUnsupported(err) {
			tflog.Debug(ctx, "Config history API not available")
			d.SetId("config_history")
			if setErr := d.Set("entries", []interface{}{}); setErr != nil {
				return NewResourceError("setting entries", "config_history", setErr)
			}
			return diag.Diagnostics{{
				Severity: diag.Warning,
				Summary:  "Config history API not available",
				Detail:   "This server does not serve the MinIO config history admin API, so no entries are reported.",
			}}
		}
		return NewResourceError("listing config history", "config_history", err)
	}

	entries := make([]interface{}, 0, len(history))
	for _, entry := range history {
		entries = append(entries, map[string]interface{}{
			"restore_id":  entry.RestoreID,
			"create_time": entry.CreateTime.Format(time.RFC3339),
			"data":        entry.Data,
		})
	}

	if err := d.Set("entries", entries); err != nil {
		return NewResourceError("setting entries", "config_history", err)
	}

	d.SetId("config_history")
	tflog.Debug(ctx, fmt.Sprintf("Listed %d config history entries", len(history)))

	return nil
}

// configHistoryTimeout is the deadline of one listing: request_timeout_seconds,
// which the transport also waits for each answer, plus configHistoryRetryMargin.
func configHistoryTimeout(client *S3MinioClient) time.Duration {
	seconds := client.RequestTimeoutSeconds
	if seconds <= 0 {
		seconds = defaultRequestTimeoutSeconds
	}
	return time.Duration(seconds)*time.Second + configHistoryRetryMargin
}

// listConfigHistory lists config history entries in one call under one
// deadline. madmin-go retries 408, 429, 502, 503 and most network errors for
// minutes (#1117), and an answer that stalls after its headers has no other
// limit. MinIO answers only after it has read every entry (cmd/config.go), so
// a read that works sends its headers within request_timeout_seconds.
func listConfigHistory(ctx context.Context, client *S3MinioClient, count int) ([]madmin.ConfigHistoryEntry, error) {
	timeout := configHistoryTimeout(client)
	listCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	history, err := client.S3Admin.ListConfigHistoryKV(listCtx, count)
	if err != nil && listCtx.Err() != nil && ctx.Err() == nil {
		return nil, fmt.Errorf("the config history request did not succeed within %s (request_timeout_seconds plus %s "+
			"for the admin client's retries of timeouts, network errors and HTTP 408, 429, 502 and 503; MinIO answers "+
			"only after it has read the whole history): %w", timeout, configHistoryRetryMargin, err)
	}
	return history, err
}

// configHistoryUnsupported reports whether err is MinIO's answer for an admin
// API that the server does not serve: "This 'admin' API is not supported by
// server in '<mode>'", sent with HTTP 426 (cmd/handler-utils.go).
func configHistoryUnsupported(err error) bool {
	return strings.Contains(err.Error(), "admin' API is not supported")
}
