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
	if req.ProviderData == nil {
		return
	}
	config, ok := req.ProviderData.(*S3MinioConfig)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected provider data",
			fmt.Sprintf("Expected *S3MinioConfig, got %T. This is a bug in the provider.", req.ProviderData),
		)
		return
	}
	a.config = config
}

func (a *serviceRestartAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var model serviceRestartActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}

	waitForReady := model.WaitForReady.IsNull() || model.WaitForReady.ValueBool()
	timeout := serviceRestartDefaultTimeout
	if !model.Timeout.IsNull() && !model.Timeout.IsUnknown() {
		parsed, err := time.ParseDuration(model.Timeout.ValueString())
		if err != nil || parsed <= 0 {
			resp.Diagnostics.AddError("Invalid timeout", fmt.Sprintf("timeout must be a positive Go duration such as \"5m\", got %q", model.Timeout.ValueString()))
			return
		}
		timeout = parsed
	}

	if a.config == nil {
		resp.Diagnostics.AddError("Provider not configured", "The minio provider was not configured before the action ran. This is a bug in the provider.")
		return
	}
	client, err := a.config.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Creating the MinIO client", err.Error())
		return
	}
	admin := client.(*S3MinioClient).S3Admin

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Restart is part of MinIO's admin API, not of S3. S3-compatible services
	// read /minio/admin/... as an object path and answer with whatever their
	// S3 layer returns (404, 403, 405 or 501 depending on the service), so a
	// status code cannot tell "unsupported" from a real failure. Asking for
	// ServerInfo first does: only a server that speaks the admin API answers
	// it, and the wait below depends on the same call. As with s3_compat_mode,
	// an unsupported backend is an error, never a silent skip.
	if _, err := admin.ServerInfo(ctx); err != nil {
		resp.Diagnostics.AddError(
			"MinIO admin API not available",
			fmt.Sprintf("minio_service_restart restarts the server through MinIO's admin API, and %s did not answer it: %v. "+
				"The action works only against MinIO and servers that implement MinIO's admin API, such as RustFS. "+
				"S3-compatible services such as Cloudflare R2, Backblaze B2, DigitalOcean Spaces, Hetzner Object Storage, "+
				"Ceph RADOS Gateway and Garage do not. Nothing was restarted.", a.config.S3HostPort, err),
		)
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
