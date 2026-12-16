package minio

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/minio/madmin-go/v4"
)

func notifyConfigKey(subsystem, name string) string {
	return fmt.Sprintf("%s:%s", subsystem, name)
}

// dynamicTargetCreateLock holds the existence check and the write of a
// target created by rejectExistingDynamicTarget's callers together, so two
// resources with the same name in one apply cannot both pass the check.
var dynamicTargetCreateLock = NewMutexKV()

// rejectExistingDynamicTarget fails when the target is already on the server.
// It is only correct for subsystems MinIO applies without a restart: measured
// on RELEASE.2025-09-07T16-13-09Z, get-config-kv serves a logger_webhook,
// audit_webhook or audit_kafka target right after set-config-kv and answers
// "there is no target" right after del-config-kv. A notify_* target is only
// served after a restart and stays served after a delete until the next one,
// so the same check would let duplicates through and reject a target that is
// gone. Any lookup error other than the missing target fails the create.
func rejectExistingDynamicTarget(ctx context.Context, admin *madmin.AdminClient, subsystem, name string) error {
	_, err := admin.GetConfigKV(ctx, notifyConfigKey(subsystem, name))
	if err == nil {
		return alreadyExistsError("minio_"+subsystem, name, name)
	}
	if isNotifyTargetMissingError(err) {
		return nil
	}
	return fmt.Errorf("checking whether %s target %q already exists: %w", subsystem, name, err)
}

// notifyVersionGatedKeys maps each subsystem to the config keys that only
// exist in MinIO releases newer than the oldest server the provider can
// assume, with the first release that has each key. MinIO's set-config-kv
// parser glues a key the server does not know onto the value written before
// it (see the notifyWithQueueSize comment), so sending one of these keys to
// an older server silently corrupts a neighbouring value. The create and
// update paths ask the server which keys it has before sending any of them.
// When adding a key here, add it to the default helpKeys of the stub in
// resource_minio_notify_clear_fields_test.go too, or stub-based tests that
// send the new key will fail the guard. The release is the first one whose
// set-config-kv parser knows the key (the subsystem's default KVS), which can
// be later than the help text: RELEASE.2024-09-13T20-26-02Z lists
// http_timeout in the audit_webhook help but only parses it from
// RELEASE.2024-09-22T00-33-43Z, so on that one release the guard sees the
// key as available and cannot stop the corruption.
var notifyVersionGatedKeys = map[string]map[string]string{
	"notify_amqp": {
		"publisher_confirms": "RELEASE.2021-06-17T00-10-46Z",
	},
	"notify_kafka": {
		"batch_commit_timeout": "RELEASE.2024-09-09T16-59-28Z",
	},
	"logger_webhook": {
		"max_retry":      "RELEASE.2024-09-09T16-59-28Z",
		"retry_interval": "RELEASE.2024-09-09T16-59-28Z",
		"http_timeout":   "RELEASE.2024-09-13T20-26-02Z",
	},
	"audit_webhook": {
		"max_retry":      "RELEASE.2024-09-09T16-59-28Z",
		"retry_interval": "RELEASE.2024-09-09T16-59-28Z",
		"http_timeout":   "RELEASE.2024-09-22T00-33-43Z",
	},
}

// notifyGatedKeyNeutral is the value MinIO seeds for each gated key. Writing
// that default to a server without the key expresses no intent, so the guard
// drops it instead of refusing: the
// builders send it on a removal, and state taken from a newer server before a
// rollback holds the seeded values, which the read cannot clear because the
// older server never returns the keys.
var notifyGatedKeyNeutral = map[string]string{
	"publisher_confirms":   "off",
	"max_retry":            "0",
	"retry_interval":       "3s",
	"http_timeout":         "5s",
	"batch_commit_timeout": "0s",
}

// notifyCheckGatedKeys guards the version-gated keys before they go on the
// wire. It returns the config string to send, which is cfgData unchanged
// except that a gated key the server does not have and that is set to its
// neutral value (notifyGatedKeyNeutral) is dropped. Any other value of a gated
// key the server does not have is refused with the first release that has
// it. Only keys actually present in cfgData are checked, so the help call is
// skipped when the config string carries no gated key.
func notifyCheckGatedKeys(ctx context.Context, admin *madmin.AdminClient, subsystem, cfgData string) (string, error) {
	gated := notifyVersionGatedKeys[subsystem]
	if len(gated) == 0 {
		return cfgData, nil
	}
	sent := parseConfigParams(cfgData)
	var wanted []string
	for key := range gated {
		if _, ok := sent[key]; ok {
			wanted = append(wanted, key)
		}
	}
	if len(wanted) == 0 {
		return cfgData, nil
	}

	help, err := admin.HelpConfigKV(ctx, subsystem, "", false)
	if err != nil {
		return "", fmt.Errorf("asking the server which keys %s supports: %w", subsystem, err)
	}
	available := make(map[string]bool, len(help.KeysHelp))
	for _, kv := range help.KeysHelp {
		available[kv.Key] = true
	}

	sort.Strings(wanted)
	var missing []string
	var stripped []string
	filtered := cfgData
	for _, key := range wanted {
		if available[key] {
			continue
		}
		if neutral, ok := notifyGatedKeyNeutral[key]; ok && sent[key] == neutral {
			filtered = notifyStripParam(filtered, key+"="+neutral)
			stripped = append(stripped, key)
			continue
		}
		missing = append(missing, fmt.Sprintf("%q (first available in MinIO %s)", key, gated[key]))
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("this MinIO server does not support %s for %s; the target was not changed (upgrade MinIO to use it)", strings.Join(missing, ", "), subsystem)
	}
	if len(stripped) > 0 {
		// Fail loud if the strip ever misses: sending the key anyway is the
		// corruption this guard exists to prevent.
		after := parseConfigParams(filtered)
		for _, key := range stripped {
			if _, ok := after[key]; ok {
				return "", fmt.Errorf("this MinIO server does not have %q for %s and the provider failed to drop it from the config string; refusing to send it", key, subsystem)
			}
		}
	}
	return filtered, nil
}

// notifyStripParam removes the field whose text equals token from a config
// string. Fields are located the way parseConfigParams reads them (a quoted
// value starts right after key= and ends at the next '"', any other value
// ends at the next whitespace, and a key is the last word before its '='), but
// only the matched field is spliced out: everything else reaches the server
// byte for byte, so text the tokenizer cannot make sense of survives exactly
// as a server without the strip would receive it.
func notifyStripParam(cfgData, token string) string {
	for pos := 0; ; {
		rel := strings.IndexFunc(cfgData[pos:], func(r rune) bool { return r != ' ' && r != '\t' && r != '\n' })
		if rel < 0 {
			break
		}
		pos += rel
		relEq := strings.IndexByte(cfgData[pos:], '=')
		if relEq < 0 {
			break // trailing text without '=' is not a field: keep it
		}
		eq := pos + relEq
		keyText := cfgData[pos:eq]
		key := keyText[strings.LastIndexAny(keyText, " \t\n")+1:]
		// The splice cuts from the key, not from pos: text the tokenizer could
		// not make sense of sits in front of the key and must survive.
		keyStart := eq - len(key)
		var end int
		if v := cfgData[eq+1:]; strings.HasPrefix(v, `"`) {
			if q := strings.IndexByte(v[1:], '"'); q >= 0 {
				end = eq + 2 + q + 1
			} else {
				end = len(cfgData)
			}
		} else if j := strings.IndexAny(cfgData[eq+1:], " \t\n"); j >= 0 {
			end = eq + 1 + j
		} else {
			end = len(cfgData)
		}
		if key+cfgData[eq:end] == token {
			if end < len(cfgData) {
				skip := end
				for skip < len(cfgData) && (cfgData[skip] == ' ' || cfgData[skip] == '\t' || cfgData[skip] == '\n') {
					skip++
				}
				return cfgData[:keyStart] + cfgData[skip:]
			}
			return strings.TrimRight(cfgData[:keyStart], " \t\n")
		}
		pos = end
	}
	return cfgData
}

func notifyCreate(nrc notifyResourceConfig) schema.CreateContextFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
		admin := meta.(*S3MinioClient).S3Admin
		name := d.Get("name").(string)

		cfgData, err := notifyCheckGatedKeys(ctx, admin, nrc.subsystem, nrc.buildCfg(d, meta))
		if err != nil {
			return NewResourceError(fmt.Sprintf("creating %s target", nrc.subsystem), name, err)
		}

		if nrc.appliesWithoutRestart {
			lockKey := notifyConfigKey(nrc.subsystem, name)
			dynamicTargetCreateLock.Lock(lockKey)
			defer dynamicTargetCreateLock.Unlock(lockKey)
			if err := rejectExistingDynamicTarget(ctx, admin, nrc.subsystem, name); err != nil {
				return NewResourceError(fmt.Sprintf("creating %s target", nrc.subsystem), name, err)
			}
			// The server may save the target and still fail the response (a
			// timeout or a dropped connection). With the id set first, a failed
			// write leaves the resource tainted, so the retry replaces it
			// instead of failing the existence check on its own target.
			d.SetId(name)
		}

		tflog.Debug(ctx, "Creating notification target", map[string]interface{}{"subsystem": nrc.subsystem, "name": name})

		configString := fmt.Sprintf("%s %s", notifyConfigKey(nrc.subsystem, name), cfgData)
		restart, err := admin.SetConfigKV(ctx, configString)
		if err != nil {
			return NewResourceError(fmt.Sprintf("creating %s target", nrc.subsystem), name, err)
		}

		d.SetId(name)
		if diags := setResourceField(d, "restart_required", restart, name); diags != nil {
			return diags
		}

		tflog.Debug(ctx, "Created notification target", map[string]interface{}{"subsystem": nrc.subsystem, "name": name, "restart_required": restart})

		return notifyRead(nrc)(ctx, d, meta)
	}
}

func notifyRead(nrc notifyResourceConfig) schema.ReadContextFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
		admin := meta.(*S3MinioClient).S3Admin
		name := d.Id()

		tflog.Debug(ctx, "Reading notification target", map[string]interface{}{"subsystem": nrc.subsystem, "name": name})

		configKey := notifyConfigKey(nrc.subsystem, name)
		configData, err := admin.GetConfigKV(ctx, configKey)
		if err != nil {
			return handleNotifyReadError(ctx, nrc, err, name, d)
		}

		configStr := strings.TrimSpace(string(configData))
		tflog.Debug(ctx, "Raw notification target config", map[string]interface{}{"subsystem": nrc.subsystem, "name": name, "raw": configStr})

		cfgMap, _ := notifyTargetConfigParams(configStr, configKey)

		if diags := setResourceField(d, "name", name, name); diags != nil {
			return diags
		}

		if len(cfgMap) == 0 {
			// The response carried no keys for this target: env-override
			// comment lines only, or a line the matcher did not find. Nothing
			// can be compared, so keep the state values instead of letting the
			// read store defaults for keys the response never had.
			tflog.Warn(ctx, "Notification target response carried no keys, keeping state values", map[string]interface{}{"subsystem": nrc.subsystem, "name": name})
			return nil
		}

		if d.Get("restart_required").(bool) && nrc.buildCfg != nil {
			if !notifyRunningConfigMatchesState(nrc, cfgMap, d, meta) {
				tflog.Warn(ctx, "Notification target still shows the pre-restart config, keeping configured values in state", map[string]interface{}{"subsystem": nrc.subsystem, "name": name})
				return nil
			}
			if err := d.Set("restart_required", false); err != nil {
				return NewResourceError("clearing restart_required", name, err)
			}
			tflog.Debug(ctx, "Notification target config took effect after restart", map[string]interface{}{"subsystem": nrc.subsystem, "name": name})
		}

		if nrc.readFields != nil {
			if diags := nrc.readFields(cfgMap, d); diags != nil {
				return diags
			}
		}

		return nil
	}
}

// notifyTargetConfigParams extracts the target's own key=value pairs from a
// get-config-kv response. Any single-line response counts as the target's
// own value, as the read always did; among several lines the target's line
// is matched by its "key " prefix, so the "# MINIO_...=" comment lines the
// server prints first when an environment variable is set are skipped (issue
// #1537).
func notifyTargetConfigParams(response, configKey string) (cfgMap map[string]string, ok bool) {
	configStr := strings.TrimSpace(response)
	for _, line := range strings.Split(configStr, "\n") {
		line = strings.TrimSpace(line)
		if value, found := strings.CutPrefix(line, configKey+" "); found {
			return parseConfigParams(strings.TrimSpace(value)), true
		}
	}
	if !strings.Contains(configStr, "\n") {
		return parseConfigParams(configStr), true
	}
	return map[string]string{}, false
}

// notifyRunningConfigMatchesState reports whether the values the server
// reports for the target agree with what the provider would write for the
// current state.
//
// While a restart is pending, get-config-kv serves the pre-restart config:
// changed values are stale and a removed value is still shown with its old
// value. Only keys the provider itself sends are compared: MinIO seeds the
// subsystem defaults into every target (Config.SetKVS), and a default the
// provider never sent, such as sasl_mechanism=plain, is not the provider's to
// converge on. Keys missing from the response are treated as stale only where
// the stored value is always printed: a cleared key listed by
// isClearableNotifyConfigKey must come back empty, and enable=off must come
// back as off, because the server prints enable only when it is off. Key paths
// marked Sensitive (such as client_key and client_tls_key) are returned when
// set and compared normally; secret keys (passwords, tokens) are absent from
// the response and are never compared. See issue #1299.
func notifyRunningConfigMatchesState(nrc notifyResourceConfig, cfgMap map[string]string, d *schema.ResourceData, meta interface{}) bool {
	intended := parseConfigParams(nrc.buildCfg(d, meta))
	for key, serverValue := range cfgMap {
		want, sent := intended[key]
		if !sent {
			if isClearableNotifyConfigKey(key) {
				// A level set to 0 outside Terraform is stored as "0",
				// not empty, and means the same as a cleared one.
				if key == "compression_level" && serverValue == "0" {
					continue
				}
				if serverValue != "" {
					return false
				}
			}
			continue
		}
		if serverValue != want {
			return false
		}
	}
	if intended["enable"] == "off" {
		if got, ok := cfgMap["enable"]; !ok || got != "off" {
			return false
		}
	}
	return true
}

func notifyUpdate(nrc notifyResourceConfig) schema.UpdateContextFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
		admin := meta.(*S3MinioClient).S3Admin
		name := d.Get("name").(string)

		tflog.Debug(ctx, "Updating notification target", map[string]interface{}{"subsystem": nrc.subsystem, "name": name})

		cfgData, err := notifyCheckGatedKeys(ctx, admin, nrc.subsystem, nrc.buildCfg(d, meta))
		if err != nil {
			// Nothing was written. Without Partial the SDK saves the planned
			// values, and an old server never returns the refused key, so the
			// read could not correct it and the next plan would show no change.
			d.Partial(true)
			return NewResourceError(fmt.Sprintf("updating %s target", nrc.subsystem), name, err)
		}
		configString := fmt.Sprintf("%s %s", notifyConfigKey(nrc.subsystem, name), cfgData)
		if restart, err := admin.SetConfigKV(ctx, configString); err != nil {
			return NewResourceError(fmt.Sprintf("updating %s target", nrc.subsystem), name, err)
		} else if diags := setResourceField(d, "restart_required", restart, name); diags != nil {
			return diags
		} else {
			tflog.Debug(ctx, "Updated notification target", map[string]interface{}{"subsystem": nrc.subsystem, "name": name, "restart_required": restart})
		}

		return notifyRead(nrc)(ctx, d, meta)
	}
}

func notifyDelete(nrc notifyResourceConfig) schema.DeleteContextFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
		admin := meta.(*S3MinioClient).S3Admin
		name := d.Id()

		tflog.Debug(ctx, "Deleting notification target", map[string]interface{}{"subsystem": nrc.subsystem, "name": name})

		configKey := notifyConfigKey(nrc.subsystem, name)
		_, err := admin.DelConfigKV(ctx, configKey)
		if err != nil {
			errMsg := strings.ToLower(err.Error())
			if strings.Contains(errMsg, "not found") || strings.Contains(errMsg, "does not exist") ||
				strings.Contains(errMsg, "there is no target") {
				tflog.Warn(ctx, "Notification target already removed", map[string]interface{}{"subsystem": nrc.subsystem, "name": name})
				d.SetId("")
				return nil
			}
			return NewResourceError(fmt.Sprintf("deleting %s target", nrc.subsystem), name, err)
		}

		d.SetId("")
		tflog.Debug(ctx, "Deleted notification target", map[string]interface{}{"subsystem": nrc.subsystem, "name": name})

		return nil
	}
}

func handleNotifyReadError(ctx context.Context, nrc notifyResourceConfig, err error, name string, d *schema.ResourceData) diag.Diagnostics {
	errMsg := strings.ToLower(err.Error())
	if strings.Contains(errMsg, "not found") || strings.Contains(errMsg, "does not exist") {
		tflog.Warn(ctx, "Notification target no longer exists, removing from state", map[string]interface{}{"subsystem": nrc.subsystem, "name": name})
		d.SetId("")
		return nil
	}
	if strings.Contains(errMsg, "there is no target") {
		// The same error is returned for a new target waiting on its restart and
		// for a target that no longer exists. restart_required tells the two
		// apart: once it is false the server has applied this target's config
		// at least once, so the absence means it was removed outside Terraform.
		// Data sources carry no such state (keepStateOnMissingTarget), so for
		// them the absence only ever means the restart is still pending.
		if nrc.keepStateOnMissingTarget || d.Get("restart_required").(bool) {
			tflog.Warn(ctx, "Notification target not yet active (server restart may be required)", map[string]interface{}{"subsystem": nrc.subsystem, "name": name})
			return setResourceField(d, "name", name, name)
		}
		tflog.Warn(ctx, "Notification target no longer exists, removing from state", map[string]interface{}{"subsystem": nrc.subsystem, "name": name})
		d.SetId("")
		return nil
	}
	return NewResourceError(fmt.Sprintf("reading %s target", nrc.subsystem), name, err)
}

// notifyBuildCfgAddParam adds a key=value pair to parts, quoting values with
// whitespace the way buildConfigParam does (no escaping, issue #1300).
func notifyBuildCfgAddParam(parts *[]string, key, val string) {
	if val != "" {
		*parts = append(*parts, buildConfigParam(key, val))
	}
}

// notifyBuildCfgAddBool adds a bool field as on/off.
func notifyBuildCfgAddBool(parts *[]string, key string, val bool) {
	if val {
		*parts = append(*parts, key+"=on")
	} else {
		*parts = append(*parts, key+"=off")
	}
}

// notifyBuildCfgAddInt adds an int field if > 0.
func notifyBuildCfgAddInt(parts *[]string, key string, val int) {
	if val > 0 {
		*parts = append(*parts, fmt.Sprintf("%s=%d", key, val))
	}
}

func notifyCommonSchema() map[string]*schema.Schema {
	return map[string]*schema.Schema{
		"name": {
			Type:        schema.TypeString,
			Required:    true,
			ForceNew:    true,
			Description: "Target name identifier.",
		},
		"enable": {
			Type:        schema.TypeBool,
			Optional:    true,
			Default:     true,
			Description: "Whether this notification target is enabled.",
		},
		"queue_dir": {
			Type:        schema.TypeString,
			Optional:    true,
			Description: "Directory path for persistent event store when the target is offline.",
		},
		"queue_limit": {
			Type:        schema.TypeInt,
			Optional:    true,
			Computed:    true,
			Description: "Maximum number of undelivered messages to queue.",
		},
		"comment": {
			Type:        schema.TypeString,
			Optional:    true,
			Description: "Comment or description for this notification target.",
		},
		"restart_required": {
			Type:        schema.TypeBool,
			Computed:    true,
			Description: "Indicates whether a MinIO server restart is required.",
		},
	}
}

func mergeSchemas(common, specific map[string]*schema.Schema) map[string]*schema.Schema {
	result := make(map[string]*schema.Schema, len(common)+len(specific))
	for k, v := range common {
		result[k] = v
	}
	for k, v := range specific {
		result[k] = v
	}
	// Every string field of a notification target is written as a MinIO
	// config KV value, so each must be representable; this covers all
	// notify-family resources, including the common comment and queue_dir.
	for k, v := range result {
		if v.Type != schema.TypeString || k == "name" || v.ValidateDiagFunc != nil {
			continue
		}
		if v.ValidateFunc != nil {
			v.ValidateFunc = validation.All(v.ValidateFunc, validateConfigValue)
		} else {
			v.ValidateFunc = validateConfigValue
		}
	}
	return result
}

func notifyReadEnable(cfgMap map[string]string, d *schema.ResourceData) diag.Diagnostics {
	// The server prints enable only when it is off (SubsysInfo.WriteTo),
	// so a response without it means the target is on.
	enabled := true
	if v, ok := cfgMap["enable"]; ok {
		parsed, err := parseMinioBool(v)
		if err != nil {
			return NewResourceError("parsing enable", d.Id(), err)
		}
		enabled = parsed
	}
	return setResourceField(d, "enable", enabled, d.Id())
}

func notifyReadCommonFields(cfgMap map[string]string, d *schema.ResourceData) diag.Diagnostics {
	if diags := notifyReadEnable(cfgMap, d); diags != nil {
		return diags
	}
	if diags := notifySetInt(d, cfgMap, "queue_limit", "queue_limit"); diags != nil {
		return diags
	}
	return notifySetPresentStrings(d, cfgMap, "queue_dir", "comment")
}

func notifySetPresentStrings(d *schema.ResourceData, cfgMap map[string]string, keys ...string) diag.Diagnostics {
	for _, key := range keys {
		if v, ok := cfgMap[key]; ok {
			if diags := setResourceField(d, key, v, d.Id()); diags != nil {
				return diags
			}
		}
	}
	return nil
}

func notifySetNonEmptyStrings(d *schema.ResourceData, cfgMap map[string]string, keys ...string) diag.Diagnostics {
	for _, key := range keys {
		if v, ok := cfgMap[key]; ok && v != "" {
			if diags := setResourceField(d, key, v, d.Id()); diags != nil {
				return diags
			}
		}
	}
	return nil
}

func notifySetOnBools(d *schema.ResourceData, cfgMap map[string]string, keys ...string) diag.Diagnostics {
	for _, key := range keys {
		if diags := setResourceField(d, key, cfgMap[key] == "on", d.Id()); diags != nil {
			return diags
		}
	}
	return nil
}

func notifySetPresentOnBools(d *schema.ResourceData, cfgMap map[string]string, keys ...string) diag.Diagnostics {
	for _, key := range keys {
		if v, ok := cfgMap[key]; ok {
			if diags := setResourceField(d, key, v == "on", d.Id()); diags != nil {
				return diags
			}
		}
	}
	return nil
}

func notifySetInt(d *schema.ResourceData, cfgMap map[string]string, cfgKey string, schemaKeys ...string) diag.Diagnostics {
	v, ok := cfgMap[cfgKey]
	if !ok {
		return nil
	}
	n, err := parseInt(v)
	if err != nil {
		return nil
	}
	for _, key := range schemaKeys {
		if diags := setResourceField(d, key, n, d.Id()); diags != nil {
			return diags
		}
	}
	return nil
}

// notifyBuildCfgClearableParam adds key=value like notifyBuildCfgAddParam, and
// sends an empty key= when the value was removed from the configuration.
// MinIO merges set-config-kv into the target's current settings, so a key
// that is left out keeps its old value.
func notifyBuildCfgClearableParam(parts *[]string, d *schema.ResourceData, key string) {
	val := getOptionalField(d, key, "").(string)
	if val == "" && d.HasChange(key) {
		*parts = append(*parts, key+"=")
		return
	}
	notifyBuildCfgAddParam(parts, key, val)
}

// notifyBuildCfgClearablePair adds readableKey and secretKey via
// notifyBuildCfgClearableParam, and also clears secretKey when readableKey was
// removed while secretKey is not in state (for example after import, where a
// leftover secret would fail target pair validation or linger stale on MinIO).
func notifyBuildCfgClearablePair(parts *[]string, d *schema.ResourceData, readableKey, secretKey string) {
	notifyBuildCfgClearableParam(parts, d, readableKey)
	secretVal := getOptionalField(d, secretKey, "").(string)
	if secretVal == "" && (d.HasChange(secretKey) || (d.HasChange(readableKey) && getOptionalField(d, readableKey, "").(string) == "")) {
		*parts = append(*parts, secretKey+"=")
		return
	}
	notifyBuildCfgAddParam(parts, secretKey, secretVal)
}

// notifyConfigRemovedFromConfig reports whether a Computed field was removed
// from the configuration. The diff keeps the old value for such a field, so
// d.HasChange cannot see the removal; the raw config can, because a field the
// configuration does not set is null there. A raw config that is entirely
// null (a unit test, a refresh, or an import) is not a removal.
func notifyConfigRemovedFromConfig(d *schema.ResourceData, key string) bool {
	raw := d.GetRawConfig()
	return !raw.IsNull() && raw.GetAttr(key).IsNull()
}

// notifyBuildCfgClearableIntParam adds an int field like
// notifyBuildCfgAddInt, and writes an empty key= when the value was removed
// from the configuration. notifyBuildCfgAddInt skips values that are not
// above 0, so a removed field could never go back to a default of 0; MinIO
// turns an empty compression_level into 0. Unlike notifyBuildCfgAddInt this
// sends any non-zero value: MinIO passes compression_level straight to the
// sarama producer (internal/event/target/kafka.go), where a negative level
// is meaningful: for gzip only -1 means the library default, and the plan
// check in customizeDiffKafkaCompression keeps gzip levels inside -2..9.
func notifyBuildCfgClearableIntParam(parts *[]string, d *schema.ResourceData, key string) {
	val := getOptionalField(d, key, 0).(int)
	if val == 0 {
		if d.HasChange(key) {
			*parts = append(*parts, key+"=")
		}
		return
	}
	*parts = append(*parts, fmt.Sprintf("%s=%d", key, val))
}

// notifyBuildCfgClearableComputedString writes key=value for a value the
// configuration sets on an Optional and Computed field. When the field was
// removed from the configuration, customizeDiffKafkaCompression has already
// planned the value back to fallback, and the old value in state says there
// is something to clear: the key is then written as fallback, because a key
// left out of set-config-kv keeps its old value on the server. MinIO parses
// an empty duration as an error once the target is enabled, so those keys go
// back to the subsystem's documented default, not to an empty value.
func notifyBuildCfgClearableComputedString(parts *[]string, d *schema.ResourceData, key, fallback string) {
	if notifyConfigRemovedFromConfig(d, key) {
		if old, _ := d.GetChange(key); old.(string) != "" {
			*parts = append(*parts, buildConfigParam(key, fallback))
		}
		return
	}
	notifyBuildCfgAddParam(parts, key, d.Get(key).(string))
}

// isClearableNotifyConfigKey lists the non-secret keys the builders can clear
// with notifyBuildCfgClearableParam. Every such key must be listed here too,
// otherwise a cleared value that has not reached the server yet (pending
// restart) is not recognized as stale by notifyRunningConfigMatchesState.
// batch_commit_timeout is not listed: MinIO seeds its 0s default into every
// stored target, and the builder sends the key whenever the state holds a
// value, so the plain comparison already covers it.
func isClearableNotifyConfigKey(key string) bool {
	switch key {
	case "comment", "queue_dir",
		"client_cert", "client_key", "proxy", "username", "streaming_cluster_id",
		"cert_authority", "sasl_username", "client_tls_cert", "client_tls_key", "version",
		"user", "exchange", "exchange_type", "routing_key",
		"compression_codec", "compression_level":
		return true
	default:
		return false
	}
}

// notifyWithQueueSize replaces queue_limit for logger_webhook and
// audit_kafka. Those subsystems size their queue with queue_size and have no
// queue_limit key, and MinIO glues an unknown key onto the value written
// before it, so a queue_limit sent there corrupted the comment, queue_dir or
// topic.
func notifyWithQueueSize(specific map[string]*schema.Schema) map[string]*schema.Schema {
	for k, v := range map[string]*schema.Schema{
		"queue_size": {
			Type:          schema.TypeInt,
			Optional:      true,
			Computed:      true,
			ConflictsWith: []string{"queue_limit"},
			Description:   "Maximum number of undelivered events to queue.",
		},
		"queue_limit": {
			Type:          schema.TypeInt,
			Optional:      true,
			Computed:      true,
			ConflictsWith: []string{"queue_size"},
			Deprecated:    "Use 'queue_size' instead. This target has no queue_limit setting; the value is sent as queue_size. This attribute will be removed in a future major version.",
			Description:   "Deprecated: use 'queue_size' instead.",
		},
	} {
		specific[k] = v
	}
	return specific
}

// notifyBuildQueueSizeCommonCfg is notifyBuildCommonCfg for the subsystems
// that use queue_size. A queue_limit set without queue_size in the
// configuration is sent as queue_size.
func notifyBuildQueueSizeCommonCfg(parts *[]string, d *schema.ResourceData) {
	notifyBuildCfgClearableParam(parts, d, "queue_dir")
	notifyBuildCfgClearableParam(parts, d, "comment")
	notifyBuildCfgAddInt(parts, "queue_size", notifyQueueSize(d))
	// d.Get, not getOptionalField: GetOk reads false as unset and would send
	// enable=on for a target the configuration disables.
	notifyBuildCfgAddBool(parts, "enable", d.Get("enable").(bool))
}

// notifyReadQueueSize stores the server's queue_size in queue_size and in
// the deprecated queue_limit. Mirroring it into queue_limit makes a target an
// older provider corrupted show up as a diff: that provider glued queue_limit
// onto the value written before it, so the server kept the default
// queue_size, and only a diff on queue_limit triggers the update that writes
// every key again.
func notifyReadQueueSize(cfgMap map[string]string, d *schema.ResourceData) diag.Diagnostics {
	return notifySetInt(d, cfgMap, "queue_size", "queue_size", "queue_limit")
}

func notifyQueueSize(d *schema.ResourceData) int {
	if raw := d.GetRawConfig(); !raw.IsNull() && raw.GetAttr("queue_size").IsNull() {
		if limit, ok := d.GetOk("queue_limit"); ok {
			return limit.(int)
		}
	}
	return d.Get("queue_size").(int)
}

func notifyBuildCommonCfg(parts *[]string, d *schema.ResourceData, meta interface{}) {
	notifyBuildCfgClearableParam(parts, d, "queue_dir")
	notifyBuildCfgClearableParam(parts, d, "comment")
	notifyBuildCfgAddInt(parts, "queue_limit", getOptionalField(d, "queue_limit", 0).(int))
	// d.Get, not getOptionalField: GetOk reads false as unset and would send
	// enable=on for a target the configuration disables.
	notifyBuildCfgAddBool(parts, "enable", d.Get("enable").(bool))
}

func parseInt(s string) (int, error) {
	var n int
	_, err := fmt.Sscanf(s, "%d", &n)
	return n, err
}

func customizeDiffKafkaSasl(_ context.Context, d *schema.ResourceDiff, _ interface{}) error {
	if !d.NewValueKnown("sasl") || d.Get("sasl").(bool) {
		return nil
	}
	for _, k := range []string{"sasl_username", "sasl_password"} {
		// A credential unknown at plan time resolves at apply, when
		// CustomizeDiff does not run again, so treat it as set.
		if !d.NewValueKnown(k) || d.Get(k).(string) != "" {
			return fmt.Errorf("sasl_username and sasl_password are ignored by MinIO when sasl is false; add sasl = true to enable SASL authentication")
		}
	}
	return nil
}

// customizeDiffKafka chains the minio_notify_kafka plan checks.
func customizeDiffKafka(ctx context.Context, d *schema.ResourceDiff, meta interface{}) error {
	if err := customizeDiffKafkaSasl(ctx, d, meta); err != nil {
		return err
	}
	return customizeDiffKafkaCompression(ctx, d, meta)
}

// customizeDiffKafkaCompression covers the one removal the diff cannot see:
// batch_commit_timeout is Optional and Computed (MinIO seeds its 0s default
// into every stored target), so removing it from the configuration keeps the
// old value in the diff and no update would run. The raw config sees the
// removal, and SetNew plans 0s so the update runs and the builder writes the
// default back. compression_codec and compression_level are not Computed:
// their defaults are empty, so their removal is a plain diff.
//
// MinIO only validates batch_commit_timeout on an enabled target, so the
// provider rejects the settings MinIO would silently ignore while the plan
// can still see them, and only for a timeout above 0, which is where MinIO's
// own validation starts. A value unknown at plan time resolves at apply, when
// CustomizeDiff does not run again, so it is skipped. compression_level
// without compression_codec is rejected earlier, by RequiredWith.
func customizeDiffKafkaCompression(_ context.Context, d *schema.ResourceDiff, _ interface{}) error {
	raw := d.GetRawConfig()
	if raw.IsNull() {
		return nil
	}
	// sarama hands compression_level to gzip.NewWriterLevel, which only
	// accepts -2..9, and MinIO surfaces that as an apply failure. Catch it
	// at plan, enabled target or not: a level stored on a disabled target
	// only breaks once it is enabled. The other codecs ignore the level or
	// clamp it, so only gzip is checked. 0 means the field was left out.
	if d.Get("compression_codec").(string) == "gzip" {
		if level := d.Get("compression_level").(int); level != 0 && (level < -2 || level > 9) {
			return fmt.Errorf("compression_level %d is not valid for gzip: gzip accepts -2 to 9, where -1 is the library default and 0 means no level was set", level)
		}
	}
	if raw.GetAttr("batch_commit_timeout").IsNull() && d.Get("batch_commit_timeout").(string) != "" {
		if err := d.SetNew("batch_commit_timeout", "0s"); err != nil {
			return err
		}
	}
	if !raw.GetAttr("batch_commit_timeout").IsNull() {
		// MinIO only checks the timeout when it is above 0, and so do we:
		// a module that passes "0s" by default must not trip over the
		// queue_dir and batch_size requirements.
		if v := d.Get("batch_commit_timeout").(string); v != "" {
			if dur, err := time.ParseDuration(v); err == nil && dur > 0 {
				// A queue_dir from another resource is unknown at plan
				// time and reads as empty here; it resolves at apply,
				// when this check does not run again.
				if d.NewValueKnown("queue_dir") && d.Get("queue_dir").(string) == "" {
					return fmt.Errorf("batch_commit_timeout has no effect without queue_dir: MinIO only commits partly filled batches from the queue directory; set queue_dir, or remove batch_commit_timeout")
				}
				// A create that leaves batch_size out sends nothing and
				// MinIO stores 0: no batching, so the timeout would
				// never fire. The diff cannot see that 0 yet, because
				// the computed field is unknown until the read; the raw
				// config can, and a create has no prior state to keep.
				omittedOnCreate := d.Id() == "" && raw.GetAttr("batch_size").IsNull()
				if omittedOnCreate || (d.NewValueKnown("batch_size") && d.Get("batch_size").(int) <= 1) {
					return fmt.Errorf("batch_commit_timeout has no effect with batch_size of 1 or less: MinIO only waits on a partly filled batch; raise batch_size above 1, or remove batch_commit_timeout")
				}
			}
		}
	}
	return nil
}
