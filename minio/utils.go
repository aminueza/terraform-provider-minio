package minio

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"hash/crc32"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/dustin/go-humanize"
	awspolicy "github.com/hashicorp/awspolicyequivalence"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/structure"
	"github.com/minio/madmin-go/v4"
	"github.com/minio/minio-go/v7"
)

const (
	minioSecretIDLength = 40

	lifecycleDateFormat = "2006-01-02"

	// Forces Filter.IsNull() to return false so MarshalXML emits an empty
	// <Filter></Filter>. Never leaks to the wire: MarshalXML only emits
	// ObjectSizeGreaterThan when > 0.
	lifecycleEmptyFilterSentinel int64 = -1
)

func tagsSchema() *schema.Schema {
	return &schema.Schema{
		Type:     schema.TypeMap,
		Optional: true,
	}
}

func generateSecretAccessKey() (string, error) {
	rb := make([]byte, minioSecretIDLength)
	if _, e := rand.Read(rb); e != nil {
		return "", errors.New("could not generate Secret Key")
	}

	return string(Encode(rb)), nil
}

func Encode(value []byte) []byte {
	length := len(value)
	encoded := make([]byte, base64.URLEncoding.EncodedLen(length))
	base64.URLEncoding.Encode(encoded, value)
	return encoded
}

func getStringList(listString []interface{}) []string {
	var result []string
	for _, v := range listString {
		if s, ok := v.(string); ok && s != "" {
			result = append(result, s)
		}
	}
	return result
}

func Contains(slice []string, item string) bool {
	set := make(map[string]struct{}, len(slice))
	for _, s := range slice {
		set[s] = struct{}{}
	}

	_, ok := set[item]
	return ok
}

func Filter(slice []string, item string) ([]string, bool) {
	var out []string
	for _, s := range slice {
		if s != item {
			out = append(out, s)
		}
	}
	return out, len(out) != len(slice)
}

// HashcodeString hashes a string to a unique hashcode.
//
// crc32 returns a `uint32`, but for our use we need
// a non-negative integer. Here we cast to an integer
// and invert it if the result is negative.
func HashcodeString(s string) int {
	v := int(crc32.ChecksumIEEE([]byte(s)))
	if v >= 0 {
		return v
	}
	if -v >= 0 {
		return -v
	}
	// v == MinInt
	return 0
}

// Locks the mutex for the given key. Caller is responsible for calling Unlock
// for the same key
func (m *MutexKV) Lock(key string) {
	m.get(key).Lock()
}

// Unlock the mutex for the given key. Caller must have called Lock for the same key first
func (m *MutexKV) Unlock(key string) {
	m.get(key).Unlock()
}

// Returns a mutex for the given key, no guarantee of its lock status
func (m *MutexKV) get(key string) *sync.Mutex {
	m.lock.Lock()
	defer m.lock.Unlock()
	mutex, ok := m.store[key]
	if !ok {
		mutex = &sync.Mutex{}
		m.store[key] = mutex
	}
	return mutex
}

func NewMutexKV() *MutexKV {
	return &MutexKV{
		store: make(map[string]*sync.Mutex),
	}
}

func shortDur(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = s[:len(s)-2]
	}
	if strings.HasSuffix(s, "h0m") {
		s = s[:len(s)-2]
	}
	return s
}

// NormalizeAndCompareJSONPolicies returns the policy to keep, normalized: the
// old one when the two are semantically equivalent (preventing unnecessary
// updates), the new one otherwise.
func NormalizeAndCompareJSONPolicies(oldPolicy, newPolicy string) (string, error) {
	if strings.TrimSpace(newPolicy) == "" {
		return "", nil
	}

	if strings.TrimSpace(newPolicy) == "{}" {
		return "{}", nil
	}

	if strings.TrimSpace(oldPolicy) == "" || strings.TrimSpace(oldPolicy) == "{}" {
		normalizedPolicy, err := structure.NormalizeJsonString(newPolicy)
		if err != nil {
			return "", err
		}
		return normalizedPolicy, nil
	}

	equivalent, err := awspolicy.PoliciesAreEquivalent(oldPolicy, newPolicy)
	if err != nil {
		return "", err
	}

	if equivalent {
		normalizedPolicy, err := structure.NormalizeJsonString(oldPolicy)
		if err != nil {
			return "", err
		}
		return normalizedPolicy, nil
	}

	normalizedPolicy, err := structure.NormalizeJsonString(newPolicy)
	if err != nil {
		return "", err
	}
	return normalizedPolicy, nil
}

func SafeUint64ToInt64(val uint64) (int64, bool) {
	if val > uint64(math.MaxInt64) {
		return math.MaxInt64, false
	}
	return int64(val), true
}

// SafeInt64ToInt64 safely handles int64 values that represent unsigned quantities (like uptime).
// Returns 0 if negative, otherwise returns the value unchanged.
func SafeInt64ToInt64(val int64) int64 {
	if val < 0 {
		return 0
	}
	return val
}

// replicationBandwidthInput selects the configured bandwidth attribute and its
// field name, preferring the legacy "bandwidth_limt" attribute when non-empty.
func replicationBandwidthInput(target map[string]any) (string, string) {
	if legacyLimitValue, ok := target["bandwidth_limt"].(string); ok && legacyLimitValue != "" {
		return legacyLimitValue, "bandwidth_limt"
	}
	if limitValue, ok := target["bandwidth_limit"].(string); ok {
		return limitValue, "bandwidth_limit"
	}
	return "", "bandwidth_limit"
}

// ParseBandwidthLimit extracts and parses the bandwidth limit from a target map.
// It handles both the legacy attribute "bandwidth_limt" and the new attribute "bandwidth_limit".
// Returns the parsed bandwidth value, a boolean indicating success, and any diagnostic errors.
func ParseBandwidthLimit(ctx context.Context, target map[string]any) (uint64, bool, diag.Diagnostics) {
	var errs diag.Diagnostics

	// Prefer the legacy attribute only when it is explicitly set to a non-empty
	// value. Since "bandwidth_limt" is now declared in the schema (to surface a
	// deprecation warning instead of an "Unsupported argument" error), the
	// Terraform SDK materializes it as "" for users who never set it. Treating
	// empty-string as "unset" lets the canonical "bandwidth_limit" field take
	// effect in that common case, while still honouring an explicitly-set
	// legacy value for backward compatibility.
	bandwidthStr, fieldName := replicationBandwidthInput(target)

	if bandwidthStr == "" {
		return 0, false, nil
	}

	bandwidth, err := humanize.ParseBytes(bandwidthStr)
	if err != nil {
		tflog.Warn(ctx, "invalid bandwidth value", map[string]interface{}{"field": fieldName, "value": bandwidthStr, "err": err.Error()})
		errs = append(errs, diag.Errorf("%s is invalid. Make sure to use k, m, g as prefix only", fieldName)...)
		return 0, false, errs
	}

	if bandwidth > uint64(math.MaxInt64) {
		tflog.Warn(ctx, "Configured bandwidth limit exceeds maximum supported value, clamping", map[string]interface{}{"configured": humanize.Bytes(bandwidth), "max": humanize.Bytes(uint64(math.MaxInt64))})
	}

	return bandwidth, true, nil
}

func suppressCaseInsensitiveMapDiff(prefix string) schema.SchemaDiffSuppressFunc {
	return func(k, oldValue, newValue string, d *schema.ResourceData) bool {
		if k == prefix+".%" {
			return oldValue == newValue
		}
		old, _ := d.GetChange(prefix)
		if old == nil {
			return false
		}
		for ok, ov := range old.(map[string]interface{}) {
			if strings.EqualFold(ok, strings.TrimPrefix(k, prefix+".")) {
				return ov.(string) == newValue
			}
		}
		return false
	}
}

func getStringValue(m map[string]interface{}, k string) (string, bool) {
	if v, ok := m[k]; ok {
		if s, ok := v.(string); ok {
			return s, true
		}
	}
	return "", false
}

func getIntValue(m map[string]interface{}, k string) int {
	if v, ok := m[k]; ok {
		if i, ok := v.(int); ok {
			return i
		}
	}
	return 0
}

func convertToStringMap(v interface{}) map[string]string {
	result := make(map[string]string)
	if m, ok := v.(map[string]interface{}); ok {
		for k, v := range m {
			if s, ok := v.(string); ok {
				result[k] = s
			}
		}
	}
	return result
}

// objectVersionID builds the ID shared by the object legal hold and the object
// retention resources. A key that itself contains "#" gets a trailing "#" when
// no version is set: without it the separator splits the key, and the stored ID
// does not parse back to the key it was built from. See issue #1378.
func objectVersionID(bucket, key, versionID string) string {
	id := fmt.Sprintf("%s/%s", bucket, key)
	if versionID != "" {
		return id + "#" + versionID
	}
	if strings.Contains(key, "#") {
		return id + "#"
	}
	return id
}

// parseObjectVersionID is the inverse of objectVersionID. A part after the last
// "#" that is empty means "no version", which is how a key containing "#" keeps
// the separator unambiguous. An ID that yields no bucket or no key is rejected
// here, before any API call is made with an empty object name. See issue #1378.
func parseObjectVersionID(id string) (bucket, key, versionID string, err error) {
	rest := id
	if idx := strings.LastIndex(id, "#"); idx != -1 {
		rest = id[:idx]
		versionID = id[idx+1:]
	}
	bucket, key = parseBucketAndKeyFromID(rest)
	if bucket == "" || key == "" {
		return "", "", "", fmt.Errorf("expected <bucket>/<key>[#<version id>], got %q", id)
	}
	return bucket, key, versionID, nil
}

// objectLockReadGone reports whether a GetObjectLegalHold, GetObjectRetention
// or PutObjectLegalHold error means the object, its version or the bucket is
// gone, or the bucket never had an object lock configuration at all, so the
// resource belongs out of state or the delete has nothing left to do. MinIO
// answers a lock read on a bucket without object locking as InvalidRequest
// "Bucket is missing ObjectLockConfiguration" rather than with a dedicated
// code. See issue #1378 and issue #1413.
func objectLockReadGone(minioErr minio.ErrorResponse) bool {
	switch minioErr.Code {
	case "NoSuchKey", "NoSuchVersion", "NoSuchBucket":
		return true
	case "InvalidRequest":
		return strings.Contains(minioErr.Message, "ObjectLockConfiguration")
	}
	return false
}

// objectVersionImportHint explains the import ID syntax when the server rejects
// a version that was parsed out of that ID. Importing "<bucket>/<key>" for a key
// containing "#" splits the key into a version, and without the hint the
// failure reads as a missing object. See issue #1378.
func objectVersionImportHint(err error, versionFromID bool) error {
	var minioErr minio.ErrorResponse
	if !versionFromID || !errors.As(err, &minioErr) {
		return err
	}
	if minioErr.Code != "InvalidArgument" || !strings.Contains(minioErr.Message, "Invalid version id") {
		return err
	}
	return fmt.Errorf(`%w; a part of the import ID after "#" is read as a version ID, so end the ID with "#" when the object key itself contains "#"`, err)
}

// isLifecycleNotFoundError reports whether a GetBucketLifecycle error means the
// bucket has no lifecycle configuration. AWS and MinIO answer 404
// NoSuchLifecycleConfiguration; Garage answers 204 No Content, which minio-go
// turns into an error because it accepts only 200. See issue #1205.
func isLifecycleNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	code, status := s3CompatErrorResponse(err)
	if code == "NoSuchLifecycleConfiguration" || status == http.StatusNoContent {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "NoSuchLifecycleConfiguration") ||
		strings.Contains(msg, "The lifecycle configuration does not exist")
}

// alreadyExistsError returns the consistent error for Create when the target
// object already exists on the server, directing the user to import it instead.
func alreadyExistsError(resourceType, name, importID string) error {
	return fmt.Errorf(
		"%s %q already exists. To manage it with Terraform, import it: terraform import %s.<name> %s",
		resourceType, name, resourceType, importID,
	)
}

// isMissingGroupError reports whether a madmin group lookup failed because the
// group does not exist.
func isMissingGroupError(err error) bool {
	if err == nil {
		return false
	}
	return isNoSuchGroupError(err) || strings.Contains(strings.ToLower(err.Error()), "group does not exist")
}

// isNotifyTargetMissingError reports whether a get-config-kv lookup failed
// because the notification or audit target does not exist.
func isNotifyTargetMissingError(err error) bool {
	if err == nil {
		return false
	}
	errMsg := strings.ToLower(err.Error())
	return strings.Contains(errMsg, "not found") ||
		strings.Contains(errMsg, "does not exist") ||
		strings.Contains(errMsg, "there is no target")
}

// serverConfigSubsystemParams reads a single-target config subsystem with
// get-config-kv and returns its key=value pairs. The server prints the
// subsystem name first ("ilm transition_workers=100 ..."), followed by every
// key of the subsystem, defaults included; a "# MINIO_...=" comment line may
// come before it when an environment variable is set, so the subsystem line
// is located the way the notify targets read theirs (issue #1537).
func serverConfigSubsystemParams(ctx context.Context, admin *madmin.AdminClient, subsystem string) (map[string]string, error) {
	data, err := admin.GetConfigKV(ctx, subsystem)
	if err != nil {
		return nil, err
	}
	cfgMap, _ := notifyTargetConfigParams(string(data), subsystem)
	return cfgMap, nil
}

// parseMinioBool accepts the spellings MinIO's config.ParseBool accepts, since
// set-config-kv stores a value as written. Unknown text is an error, not false.
func parseMinioBool(v string) (bool, error) {
	switch v {
	case "1", "t", "T", "true", "TRUE", "True", "on", "ON", "On":
		return true, nil
	case "0", "f", "F", "false", "FALSE", "False", "off", "OFF", "Off":
		return false, nil
	}
	if strings.EqualFold(v, "enabled") {
		return true, nil
	}
	if strings.EqualFold(v, "disabled") {
		return false, nil
	}
	return false, fmt.Errorf("unrecognized boolean value %q", v)
}
