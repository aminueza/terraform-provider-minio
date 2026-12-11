package minio

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/minio/madmin-go/v4"
)

const (
	poolRebalanceDefaultTimeout      = 24 * time.Hour
	poolRebalanceDefaultPollInterval = 10 * time.Second
)

func NewPoolRebalanceStartAction() action.Action {
	return &poolRebalanceStartAction{pollInterval: poolRebalanceDefaultPollInterval}
}

func (a *poolRebalanceStartAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pool_rebalance_start"
}

func (a *poolRebalanceStartAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Starts a rebalance of the server pools of a MinIO deployment, typically after a new pool is added. " +
			"By default the action returns once the rebalance has started; the rebalance keeps running on the server.",
		Attributes: map[string]schema.Attribute{
			"wait_for_completion": schema.BoolAttribute{
				Optional: true,
				Description: "Wait until the rebalance completes, reporting the progress of each pool. " +
					"Defaults to false, since a rebalance can take hours.",
			},
			"timeout": schema.StringAttribute{
				Optional: true,
				Description: "How long to wait for the rebalance to complete when `wait_for_completion` is true, as a Go duration such as `6h`. " +
					"Defaults to `24h`. The rebalance keeps running on the server when the wait times out.",
			},
		},
	}
}

func (a *poolRebalanceStartAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	a.config = actionProviderConfig(req, &resp.Diagnostics)
}

func (a *poolRebalanceStartAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var model poolRebalanceStartActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateActionTimeout(model.Timeout, &resp.Diagnostics)
}

func (a *poolRebalanceStartAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var model poolRebalanceStartActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}

	waitForCompletion := !model.WaitForCompletion.IsNull() && model.WaitForCompletion.ValueBool()
	timeout, ok := actionTimeout(model.Timeout, poolRebalanceDefaultTimeout, &resp.Diagnostics)
	if !ok {
		return
	}

	client := actionClient(ctx, a.config, &resp.Diagnostics)
	if client == nil {
		return
	}
	admin := client.S3Admin

	if !requireMinioAdminAPI(ctx, admin, a.config.S3HostPort, "minio_pool_rebalance_start", "starts a pool rebalance", "No rebalance was started.", &resp.Diagnostics) {
		return
	}

	id, err := admin.RebalanceStart(ctx)
	if err != nil {
		detail := err.Error()
		// MinIO refuses a rebalance of a single-pool deployment with this
		// generic S3 error, which does not say why.
		if madmin.ToErrorResponse(err).Code == "NotImplemented" {
			detail += ". MinIO answers this when the deployment has a single server pool; a rebalance needs at least two"
		}
		resp.Diagnostics.AddError("Starting the pool rebalance", detail)
		return
	}
	resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("Started pool rebalance %s", id)})

	if !waitForCompletion {
		return
	}

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := a.waitForRebalance(waitCtx, admin, resp); err != nil {
		resp.Diagnostics.AddError("Waiting for the pool rebalance", fmt.Sprintf("rebalance %s: %v", id, err))
	}
}

// waitForRebalance polls the rebalance status until no pool is still moving
// data. A pool that takes part ends as Completed, or as Stopped or Failed when
// the rebalance was stopped (for example with `mc admin rebalance stop`) or
// hit an error; only Completed counts as success.
func (a *poolRebalanceStartAction) waitForRebalance(ctx context.Context, admin *madmin.AdminClient, resp *action.InvokeResponse) error {
	for {
		status, err := admin.RebalanceStatus(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("the rebalance is still running on the server: %w", ctx.Err())
			}
			return fmt.Errorf("reading the rebalance status: %w", err)
		}

		var running, failed []string
		completed := 0
		for _, pool := range status.Pools {
			switch pool.Status {
			case "Started":
				running = append(running, fmt.Sprintf("pool %d: %d objects, %s moved", pool.ID, pool.Progress.NumObjects, humanize.IBytes(pool.Progress.Bytes)))
			case "Completed":
				completed++
			case "Stopped", "Failed":
				failed = append(failed, fmt.Sprintf("pool %d is %s", pool.ID, strings.ToLower(pool.Status)))
			}
		}
		if len(failed) > 0 {
			return fmt.Errorf("the rebalance did not complete: %s", strings.Join(failed, ", "))
		}
		// A stop is recorded in StoppedAt before the pools leave Started.
		if len(running) > 0 && !status.StoppedAt.IsZero() {
			return fmt.Errorf("the rebalance was stopped at %s before it completed", status.StoppedAt.UTC().Format(time.RFC3339))
		}
		if len(running) == 0 {
			// Only pools fuller than the deployment average take part; the
			// others stay "None", and with none taking part there is nothing
			// to move.
			if completed == 0 {
				resp.SendProgress(action.InvokeProgressEvent{Message: "Pool rebalance completed: the pools were already balanced, nothing was moved"})
			} else {
				resp.SendProgress(action.InvokeProgressEvent{Message: "Pool rebalance completed"})
			}
			return nil
		}
		resp.SendProgress(action.InvokeProgressEvent{Message: "Rebalancing: " + strings.Join(running, "; ")})

		select {
		case <-ctx.Done():
			return fmt.Errorf("the rebalance is still running on the server: %w", ctx.Err())
		case <-time.After(a.pollInterval):
		}
	}
}
