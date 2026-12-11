package minio

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/minio/madmin-go/v4"
)

const (
	serviceRestartDefaultTimeout      = 5 * time.Minute
	serviceRestartDefaultSettleDelay  = 3 * time.Second
	serviceRestartDefaultPollInterval = 3 * time.Second
)

func NewServiceRestartAction() action.Action {
	return &serviceRestartAction{
		settleDelay:  serviceRestartDefaultSettleDelay,
		pollInterval: serviceRestartDefaultPollInterval,
	}
}

func (a *serviceRestartAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service_restart"
}

func (a *serviceRestartAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Restarts the MinIO server and, by default, waits until it answers again. " +
			"Use it to apply configuration that only takes effect after a restart, such as a new notification target.",
		Attributes: map[string]schema.Attribute{
			"wait_for_ready": schema.BoolAttribute{
				Optional:    true,
				Description: "Wait until the server answers the admin API again before the action completes. Defaults to true.",
			},
			"timeout": schema.StringAttribute{
				Optional:    true,
				Description: "How long to wait for the restart and for the server to come back, as a Go duration such as `5m`. Defaults to `5m`.",
			},
		},
	}
}

func (a *serviceRestartAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	a.config = actionProviderConfig(req, &resp.Diagnostics)
}

func (a *serviceRestartAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var model serviceRestartActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateActionTimeout(model.Timeout, &resp.Diagnostics)
}

func (a *serviceRestartAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var model serviceRestartActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}

	waitForReady := model.WaitForReady.IsNull() || model.WaitForReady.ValueBool()
	timeout, ok := actionTimeout(model.Timeout, serviceRestartDefaultTimeout, &resp.Diagnostics)
	if !ok {
		return
	}

	client := actionClient(ctx, a.config, &resp.Diagnostics)
	if client == nil {
		return
	}
	admin := client.S3Admin

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if !requireMinioAdminAPI(ctx, admin, a.config.S3HostPort, "minio_service_restart", "restarts the server", "Nothing was restarted.", &resp.Diagnostics) {
		return
	}

	resp.SendProgress(action.InvokeProgressEvent{Message: "Restarting the MinIO server"})
	if err := admin.ServiceRestart(ctx); err != nil {
		resp.Diagnostics.AddError("Restarting the MinIO server", err.Error())
		return
	}

	if !waitForReady {
		resp.SendProgress(action.InvokeProgressEvent{Message: "Restart requested; not waiting for the server to come back"})
		return
	}

	resp.SendProgress(action.InvokeProgressEvent{Message: "Waiting for the MinIO server to come back"})
	start := time.Now()
	if err := waitForMinioAdmin(ctx, admin, a.settleDelay, a.pollInterval); err != nil {
		resp.Diagnostics.AddError("Waiting for the MinIO server", fmt.Sprintf("the server did not come back within %s: %v", timeout, err))
		return
	}
	resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("The MinIO server is back after %s", time.Since(start).Round(time.Second))})
}

// waitForMinioAdmin waits until the admin API answers ServerInfo. The server
// keeps answering for a short while after it accepts the restart, so the
// first poll comes after settleDelay; otherwise the old process could be
// mistaken for the restarted one.
func waitForMinioAdmin(ctx context.Context, admin *madmin.AdminClient, settleDelay, pollInterval time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(settleDelay):
	}
	var lastErr error
	for {
		if _, err := admin.ServerInfo(ctx); err == nil {
			return nil
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w (last error: %v)", ctx.Err(), lastErr)
		case <-time.After(pollInterval):
		}
	}
}
