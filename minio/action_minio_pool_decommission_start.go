package minio

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/minio/madmin-go/v4"
)

const (
	poolDecommissionDefaultTimeout      = 24 * time.Hour
	poolDecommissionDefaultPollInterval = 10 * time.Second
)

func NewPoolDecommissionStartAction() action.Action {
	return &poolDecommissionStartAction{pollInterval: poolDecommissionDefaultPollInterval}
}

func (a *poolDecommissionStartAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pool_decommission_start"
}

func (a *poolDecommissionStartAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Starts the decommission of a server pool of a MinIO deployment: MinIO moves every object off the pool onto the other pools, " +
			"and once the decommission completes the pool must be removed from the server command line. " +
			"This cannot be undone through Terraform. " +
			"By default the action returns once the decommission has started; the decommission keeps running on the server.",
		Attributes: map[string]schema.Attribute{
			"pool": schema.StringAttribute{
				Required: true,
				Description: "The pool to decommission, written exactly as it appears on the `minio server` command line and in `mc admin decommission status`, " +
					"for example `http://minio{5...8}/data{1...4}`. One pool per action.",
			},
			"wait_for_completion": schema.BoolAttribute{
				Optional: true,
				Description: "Wait until the decommission completes, reporting the objects and bytes moved. " +
					"Defaults to false, since a decommission can take hours.",
			},
			"timeout": schema.StringAttribute{
				Optional: true,
				Description: "How long to wait for the decommission to complete when `wait_for_completion` is true, as a Go duration such as `6h`. " +
					"Defaults to `24h`. The decommission keeps running on the server when the wait times out.",
			},
		},
	}
}

func (a *poolDecommissionStartAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	a.config = actionProviderConfig(req, &resp.Diagnostics)
}

func (a *poolDecommissionStartAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var model poolDecommissionStartActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !model.Pool.IsNull() && !model.Pool.IsUnknown() && strings.TrimSpace(model.Pool.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("pool"), "Invalid pool", "pool must be the pool's argument on the minio server command line, such as \"http://minio{5...8}/data{1...4}\"")
	}
	validateActionTimeout(model.Timeout, &resp.Diagnostics)
}

func (a *poolDecommissionStartAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var model poolDecommissionStartActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}

	pool := model.Pool.ValueString()
	waitForCompletion := !model.WaitForCompletion.IsNull() && model.WaitForCompletion.ValueBool()
	timeout, ok := actionTimeout(model.Timeout, poolDecommissionDefaultTimeout, &resp.Diagnostics)
	if !ok {
		return
	}

	client := actionClient(ctx, a.config, &resp.Diagnostics)
	if client == nil {
		return
	}
	admin := client.S3Admin

	const nothingDone = "No decommission was started."
	if !requireMinioAdminAPI(ctx, admin, a.config.S3HostPort, "minio_pool_decommission_start", "starts a pool decommission", nothingDone, &resp.Diagnostics) {
		return
	}

	pools, err := admin.ListPoolsStatus(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Listing the server pools", explainDecommissionError(err)+". "+nothingDone)
		return
	}
	target, refusal := checkPoolDecommissionable(pools, pool)
	if refusal != "" {
		resp.Diagnostics.AddError("Cannot decommission the pool", refusal+" "+nothingDone)
		return
	}
	if target.Decommission != nil && target.Decommission.Complete {
		resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("Pool %s is already decommissioned: %s", pool, poolDecommissionedNextStep)})
		return
	}

	if err := admin.DecommissionPoolWithOptions(ctx, pool, madmin.DecommissionPoolOptions{}); err != nil {
		resp.Diagnostics.AddError("Starting the pool decommission", explainDecommissionError(err))
		return
	}
	resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("Started decommission of pool %s", pool)})

	if !waitForCompletion {
		return
	}

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := a.waitForDecommission(waitCtx, admin, pool, resp); err != nil {
		resp.Diagnostics.AddError("Waiting for the pool decommission", fmt.Sprintf("pool %s: %v", pool, err))
	}
}

const poolDecommissionedNextStep = "remove it from the command line of every MinIO server and restart them"

// decommissionStarted tells a pool with a decommission record from one
// without: ListPoolsStatus and StatusPool return a record for every pool,
// zero-valued when no decommission ever ran on it. MinIO zeroes StartTime
// again when a decommission fails or is canceled, so the flags count too.
func decommissionStarted(info *madmin.PoolDecommissionInfo) bool {
	return info != nil && (!info.StartTime.IsZero() || info.Complete || info.Failed || info.Canceled)
}

func decommissionRunning(info *madmin.PoolDecommissionInfo) bool {
	return decommissionStarted(info) && !info.Complete && !info.Failed && !info.Canceled
}

// checkPoolDecommissionable finds pool among pools and explains why MinIO
// would refuse it, or accept it only to fail later. MinIO checks neither the
// pool count of the remaining pools nor whether they still take writes: a
// pool with any decommission record, even a failed or canceled one, is
// suspended for writes (poolMeta.IsSuspended in
// cmd/erasure-server-pool-decom.go), so decommissioning the last pool that is
// not suspended is accepted and then fails with "Storage reached its minimum
// free drive threshold" for every object.
func checkPoolDecommissionable(pools []madmin.PoolStatus, pool string) (madmin.PoolStatus, string) {
	var target *madmin.PoolStatus
	names := make([]string, 0, len(pools))
	for i := range pools {
		names = append(names, fmt.Sprintf("%q", pools[i].CmdLine))
		if pools[i].CmdLine == pool {
			target = &pools[i]
		}
	}
	if target == nil {
		return madmin.PoolStatus{}, fmt.Sprintf("The deployment has no pool %q. A pool is named exactly as on the minio server command line; the deployment's pools are %s.", pool, strings.Join(names, ", "))
	}
	if len(pools) == 1 {
		return madmin.PoolStatus{}, "The deployment has a single server pool, and a decommission moves the pool's data onto other pools: add a pool first."
	}
	if decommissionRunning(target.Decommission) {
		return madmin.PoolStatus{}, fmt.Sprintf("Pool %q is already being decommissioned. Follow it with `mc admin decommission status`, or cancel it with `mc admin decommission cancel`.", pool)
	}
	if target.Decommission != nil && target.Decommission.Complete {
		return *target, ""
	}
	writable := 0
	for _, other := range pools {
		if other.CmdLine == pool {
			continue
		}
		if decommissionRunning(other.Decommission) {
			return madmin.PoolStatus{}, fmt.Sprintf("Pool %q is being decommissioned, and MinIO runs one decommission at a time. Wait until it completes, then decommission %q.", other.CmdLine, pool)
		}
		if !decommissionStarted(other.Decommission) {
			writable++
		}
	}
	if writable == 0 {
		return madmin.PoolStatus{}, fmt.Sprintf("Pool %q is the last pool that takes new data: MinIO no longer writes to a pool once a decommission has run on it, even one that failed or was canceled. "+
			"MinIO would accept the decommission and then fail it, since its objects have nowhere to go.", pool)
	}
	return *target, ""
}

// explainDecommissionError adds what MinIO's error leaves out. The codes are
// those of StartDecommission in cmd/admin-handlers-pools.go and
// toAdminAPIErr in cmd/admin-handler-utils.go.
func explainDecommissionError(err error) string {
	detail := strings.TrimSuffix(err.Error(), ".")
	switch madmin.ToErrorResponse(err).Code {
	case "NotImplemented":
		detail += ". MinIO answers this when the deployment has a single server pool, or when its servers were started without the ellipsis syntax ({1...n}) that a decommission needs"
	case "XMinioAdminRebalanceAlreadyStarted":
		detail += ". A decommission cannot start while a pool rebalance runs: wait for it to complete, or stop it with `mc admin rebalance stop`"
	case "XMinioAdminInvalidArgument":
		detail += ". MinIO answers this when no pool has this exact argument on its command line"
	case "XMinioDecommissionNotAllowed":
		// The code also covers a rebalance in progress; only this one
		// message needs the hint.
		if strings.Contains(detail, "already in progress") {
			detail += ". MinIO runs one decommission at a time; follow the running one with `mc admin decommission status`"
		}
	}
	return detail
}

// waitForDecommission polls the pool until its decommission completes. MinIO
// marks a decommission canceled with `mc admin decommission cancel` as failed
// once its worker stops, so both end the wait with an error.
func (a *poolDecommissionStartAction) waitForDecommission(ctx context.Context, admin *madmin.AdminClient, pool string, resp *action.InvokeResponse) error {
	for {
		status, err := admin.StatusPool(ctx, pool)
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("the decommission is still running on the server: %w", ctx.Err())
			}
			return fmt.Errorf("reading the decommission status: %w", err)
		}
		info := status.Decommission
		if info == nil {
			return fmt.Errorf("MinIO reports no decommission for the pool")
		}
		moved := decommissionProgress(info)
		switch {
		case info.Complete:
			resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("Pool decommission completed: %s. Now %s", moved, poolDecommissionedNextStep)})
			return nil
		case info.Canceled:
			return fmt.Errorf("the decommission was canceled after %s", moved)
		case info.Failed:
			return fmt.Errorf("the decommission failed or was canceled after %s; the MinIO server log says why, and invoking the action again starts the decommission over", moved)
		}
		resp.SendProgress(action.InvokeProgressEvent{Message: "Decommissioning: " + moved})

		select {
		case <-ctx.Done():
			return fmt.Errorf("the decommission is still running on the server: %w", ctx.Err())
		case <-time.After(a.pollInterval):
		}
	}
}

func decommissionProgress(info *madmin.PoolDecommissionInfo) string {
	moved := fmt.Sprintf("%d objects, %s moved", info.ObjectsDecommissioned, humanize.IBytes(nonNegativeUint64(info.BytesDone)))
	if info.ObjectsDecommissionFailed > 0 {
		moved += fmt.Sprintf(", %d objects failed", info.ObjectsDecommissionFailed)
	}
	return moved
}

func nonNegativeUint64(v int64) uint64 {
	if v < 0 {
		return 0
	}
	return uint64(v)
}
