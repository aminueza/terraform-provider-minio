package minio

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/id"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/retry"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/minio/madmin-go/v4"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/s3utils"
	"github.com/minio/minio-go/v7/pkg/tags"
)

func getRetryConfig(client *S3MinioClient) RetryConfig {
	maxRetries := defaultMaxRetries
	backoffBaseMs := defaultRetryDelayMs
	if client != nil {
		if client.MaxRetries > 0 {
			maxRetries = client.MaxRetries
		}
		if client.RetryDelayMs > 0 {
			backoffBaseMs = client.RetryDelayMs
		}
	}
	return RetryConfig{
		MaxRetries:  maxRetries,
		MaxBackoff:  time.Duration(backoffBaseMs*20) * time.Millisecond,
		BackoffBase: 2.0,
	}
}

func resourceMinioBucket() *schema.Resource {
	return &schema.Resource{
		CreateContext: minioCreateBucket,
		ReadContext:   minioReadBucket,
		UpdateContext: minioUpdateBucket,
		DeleteContext: minioDeleteBucket,
		Importer: &schema.ResourceImporter{
			StateContext: resourceMinioS3BucketImportState,
		},
		Identity: stringResourceIdentity("bucket", "Name of the bucket"),

		SchemaVersion: 0,

		CustomizeDiff: customizeBucketDiff,

		Schema: map[string]*schema.Schema{
			"bucket": {
				Type:          schema.TypeString,
				Description:   "Name of the bucket",
				Optional:      true,
				Computed:      true,
				ForceNew:      true,
				ConflictsWith: []string{"bucket_prefix"},
				ValidateFunc:  validation.StringLenBetween(0, 63),
			},
			"bucket_prefix": {
				Type:          schema.TypeString,
				Description:   "Prefix of the bucket. Only used during bucket creation; ignored for existing resources.",
				Optional:      true,
				Computed:      true,
				ForceNew:      true,
				ConflictsWith: []string{"bucket"},
				ValidateFunc:  validation.StringLenBetween(0, 63-id.UniqueIDSuffixLength),
			},
			"force_destroy": {
				Type:        schema.TypeBool,
				Description: "A boolean that indicates all objects (including locked objects) should be deleted from the bucket so that the bucket can be destroyed without error. These objects are not recoverable.",
				Optional:    true,
				Default:     false,
			},
			"acl": {
				Type:        schema.TypeString,
				Description: "Bucket's Access Control List (default: private)",
				Optional:    true,
				Default:     "private",
				ForceNew:    false,
			},
			"arn": {
				Type:        schema.TypeString,
				Description: "ARN of the bucket",
				Computed:    true,
			},
			"bucket_domain_name": {
				Type:        schema.TypeString,
				Description: "The bucket domain name",
				Computed:    true,
			},
			"quota": {
				Type:        schema.TypeInt,
				Description: "Quota of the bucket",
				Optional:    true,
			},
			"object_locking": {
				Type:        schema.TypeBool,
				Description: "Enable object locking for the bucket at creation time; cannot be enabled or disabled on an existing bucket (default: false)",
				Optional:    true,
				Default:     false,
				ForceNew:    false,
			},
			"tags": {
				Type:        schema.TypeMap,
				Optional:    true,
				Computed:    true,
				Elem:        &schema.Schema{Type: schema.TypeString},
				Description: "A map of tags to assign to the bucket",
			},
		},
	}
}

func customizeBucketDiff(ctx context.Context, d *schema.ResourceDiff, meta interface{}) error {
	if d.Id() == "" {
		return nil
	}

	// A changed bucket or bucket_prefix plans a replacement anyway, and the new
	// bucket is created with the new object_locking. Note that -replace cannot
	// be detected here: CustomizeDiff runs against the prior state for it too.
	if d.HasChange("object_locking") && !d.HasChange("bucket") && !d.HasChange("bucket_prefix") {
		oldLock, newLock := d.GetChange("object_locking")
		oldEnabled, _ := oldLock.(bool)
		newEnabled, _ := newLock.(bool)
		if !oldEnabled && newEnabled {
			return fmt.Errorf("object_locking cannot be enabled on existing bucket %q: object lock is set only when the bucket is created, so the bucket must be recreated with object_locking = true (destroy it and apply again), or set object_locking = false if the bucket does not have Object Lock", d.Id())
		}
		if oldEnabled && !newEnabled {
			return fmt.Errorf("object_locking can't be disabled on existing bucket %q: object locking is permanent for the lifetime of the bucket and requires recreating the bucket", d.Id())
		}
	}

	oldBucket, newBucket := d.GetChange("bucket")
	oldPrefix, newPrefix := d.GetChange("bucket_prefix")

	// Case 1: Switching from bucket to bucket_prefix
	if oldBucket.(string) != "" && newPrefix.(string) != "" && oldPrefix.(string) == "" {
		existingBucket := oldBucket.(string)
		prefix := newPrefix.(string)

		compatible := strings.HasPrefix(existingBucket, prefix) || prefix == existingBucket || prefix == existingBucket+"-"
		if compatible {
			tflog.Debug(ctx, fmt.Sprintf("Bucket [%s] is compatible with prefix [%s], suppressing ForceNew", existingBucket, prefix))
			if err := d.SetNew("bucket", existingBucket); err != nil {
				return err
			}
			if err := d.SetNew("bucket_prefix", oldPrefix.(string)); err != nil {
				return err
			}
			return nil
		}
	}

	// Case 2: Switching from bucket_prefix to bucket (or changing bucket)
	if newBucket.(string) != "" && newBucket.(string) == d.Id() {
		if oldPrefix.(string) != "" && newPrefix.(string) == "" {
			tflog.Debug(ctx, fmt.Sprintf("New bucket [%s] matches existing ID, suppressing ForceNew", newBucket.(string)))
			if err := d.SetNew("bucket_prefix", oldPrefix.(string)); err != nil {
				return err
			}
			return nil
		}
	}

	return nil
}

func minioCreateBucket(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	var bucket string
	var region string

	bucketConfig := BucketConfig(d, meta)

	if name := bucketConfig.MinioBucket; name != "" {
		bucket = name
	} else if prefix := bucketConfig.MinioBucketPrefix; prefix != "" {
		bucket = id.PrefixedUniqueId(prefix)
	} else {
		bucket = id.UniqueId()
	}

	if bucketConfig.MinioRegion == "" {
		region = "us-east-1"
	} else {
		region = bucketConfig.MinioRegion
	}

	tflog.Debug(ctx, fmt.Sprintf("Creating bucket: [%s] in region: [%s]", bucket, region))
	if err := s3utils.CheckValidBucketName(bucket); err != nil {
		return NewResourceError("unable to create bucket", bucket, err)
	}

	err := bucketConfig.MinioClient.MakeBucket(ctx, bucket, minio.MakeBucketOptions{
		Region:        region,
		ObjectLocking: bucketConfig.ObjectLockingEnabled,
	})

	if err != nil {
		errResp := minio.ToErrorResponse(err)
		if errResp.Code == minio.BucketAlreadyExists || errResp.Code == minio.BucketAlreadyOwnedByYou {
			return NewResourceError("unable to create bucket", bucket, alreadyExistsError("minio_s3_bucket", bucket, bucket))
		}
		tflog.Error(ctx, NewResourceErrorStr("unable to create bucket", bucket, err))
		return NewResourceError("unable to create bucket", bucket, err)
	}

	if diags := setResourceField(d, "bucket", bucket, bucket); diags != nil {
		return diags
	}
	d.SetId(bucket)
	if diags := setStringResourceIdentity(d, "bucket", bucket); diags != nil {
		return diags
	}

	timeout := d.Timeout(schema.TimeoutCreate)
	waitTimeout := timeout - 30*time.Second
	if waitTimeout < 30*time.Second {
		waitTimeout = 30 * time.Second
	}

	if err := waitForBucketReady(ctx, bucketConfig.MinioClient, bucket, waitTimeout); err != nil {
		return NewResourceError("error waiting for bucket to be ready after creation", bucket, err)
	}

	bucketConfig = BucketConfig(d, meta)

	if diagErr := applyInitialBucketACL(ctx, bucketConfig, bucket, waitTimeout); diagErr != nil {
		return diagErr
	}

	tflog.Debug(ctx, fmt.Sprintf("Created bucket: [%s] in region: [%s]", bucket, region))

	if diagErr := applyInitialBucketTags(ctx, d, bucketConfig, bucket, waitTimeout); diagErr != nil {
		return diagErr
	}

	return minioUpdateBucket(ctx, d, meta)
}

// applyInitialBucketACL sets the bucket ACL right after creation, retrying while the
// bucket is not yet visible to the backend (eventual consistency).
func applyInitialBucketACL(ctx context.Context, bucketConfig *S3MinioBucket, bucket string, waitTimeout time.Duration) diag.Diagnostics {
	if err := retry.RetryContext(ctx, waitTimeout, func() *retry.RetryError {
		if errACL := minioSetBucketACL(ctx, bucketConfig); errACL != nil {
			for _, d := range errACL {
				if strings.Contains(d.Summary, "NoSuchBucket") || strings.Contains(d.Summary, "does not exist") {
					tflog.Debug(ctx, fmt.Sprintf("Bucket %q not yet available for ACL, retrying...", bucket))
					return retry.RetryableError(fmt.Errorf("%s", d.Summary))
				}
			}
			return retry.NonRetryableError(fmt.Errorf("%s", errACL[0].Summary))
		}
		return nil
	}); err != nil {
		return NewResourceError("[ACL] Unable to create bucket", bucket, err)
	}
	return nil
}

// applyInitialBucketTags sets the configured tags right after creation, retrying
// while the bucket is not yet visible to the backend (eventual consistency). It is
// a no-op when tagging is disabled for the provider or no tags are configured.
func applyInitialBucketTags(ctx context.Context, d *schema.ResourceData, bucketConfig *S3MinioBucket, bucket string, waitTimeout time.Duration) diag.Diagnostics {
	if shouldSkipBucketTagging(bucketConfig) {
		tflog.Info(ctx, fmt.Sprintf("Bucket [%s] tagging is disabled for this provider configuration; skipping tag creation", bucket))
		return nil
	}

	v, ok := d.GetOk("tags")
	if !ok {
		return nil
	}

	tagsMap := v.(map[string]interface{})
	bucketTags, err := tags.NewTags(convertToStringMap(tagsMap), false)
	if err != nil {
		return NewResourceError("error creating bucket tags", bucket, err)
	}

	if err := retry.RetryContext(ctx, waitTimeout, func() *retry.RetryError {
		err := bucketConfig.MinioClient.SetBucketTagging(ctx, bucket, bucketTags)
		if err != nil {
			if IsS3TaggingNotImplemented(err) {
				return nil
			}
			if isNoSuchBucketError(err) {
				tflog.Debug(ctx, fmt.Sprintf("Bucket %q not yet available for tagging, retrying...", bucket))
				return retry.RetryableError(err)
			}
			return retry.NonRetryableError(err)
		}
		return nil
	}); err != nil {
		return NewResourceError("error setting bucket tags", bucket, err)
	}
	return nil
}

func minioReadBucket(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	bucketConfig := BucketConfig(d, meta)

	tflog.Debug(ctx, fmt.Sprintf("Reading bucket [%s] in region [%s]", d.Id(), bucketConfig.MinioRegion))

	retryConfig := getRetryConfig(meta.(*S3MinioClient))
	found, diagErr := waitForBucketExistence(ctx, bucketConfig, d.Id(), retryConfig)
	if diagErr != nil {
		return diagErr
	}

	if !found {
		tflog.Info(ctx, fmt.Sprintf("Bucket [%s] not found after %d attempts, removing from state", d.Id(), retryConfig.MaxRetries))
		d.SetId("")
		return nil
	}

	tflog.Debug(ctx, fmt.Sprintf("Bucket [%s] exists!", d.Id()))

	if diags := setStringResourceIdentity(d, "bucket", d.Id()); diags != nil {
		return diags
	}

	if _, ok := d.GetOk("bucket"); !ok {
		if diags := setResourceField(d, "bucket", d.Id(), d.Id()); diags != nil {
			return diags
		}
	}

	bucketURL := bucketConfig.MinioClient.EndpointURL()

	if diags := setResourceField(d, "arn", bucketArn(d.Id()), d.Id()); diags != nil {
		return diags
	}
	if diags := setResourceField(d, "bucket_domain_name", bucketDomainName(d.Id(), bucketURL), d.Id()); diags != nil {
		return diags
	}

	// Read the bucket policy back and derive acl from it, so a policy removed
	// or changed outside Terraform shows up as an acl diff instead of an empty plan.
	// A bucket whose acl is private leaves the bucket policy to the resources that
	// manage it (minio_s3_bucket_policy, minio_s3_bucket_anonymous_access), so a
	// private bucket's read must not touch acl. That is the cost: a public policy
	// added outside Terraform to such a bucket is not detected, because it cannot
	// be told apart from one another resource manages. Likewise a public acl whose
	// policy matches no canned shape keeps that policy, for the same reason.
	// A non-private acl paired with a resource that writes a different canned
	// shape (for example acl = "public" plus minio_s3_bucket_anonymous_access with
	// access_type = "public-read") now shows a permanent diff, where the old read
	// left it silently in place; the fix is to drop acl from the bucket. An
	// import-state ResourceData reads acl as "" (schema defaults are not applied
	// to the id-only state the SDK builds for import), so the importer's own
	// GetBucketPolicy call — which tolerates backends without bucket policies,
	// issue #1206 — must run before any policy read here.
	if currentACL := d.Get("acl").(string); currentACL != "private" && currentACL != "" {
		policy, unreadable, readDiags := readBucketPolicyText(ctx, meta.(*S3MinioClient), d, d.Id())
		if readDiags.HasError() {
			return readDiags
		}
		if !unreadable {
			derivedACL, err := bucketACLFromPolicy(policy, d.Id(), currentACL)
			if err != nil {
				return NewResourceError("error deriving acl from bucket policy", d.Id(), err)
			}
			if derivedACL != currentACL {
				if err := d.Set("acl", derivedACL); err != nil {
					return NewResourceError("setting acl", d.Id(), err)
				}
			}
		}
	}

	// Only read the quota back when the bucket itself manages one. A bucket
	// whose quota is owned by minio_s3_bucket_quota has no quota in its state
	// or configuration, and reading it here would start showing a diff the
	// bucket cannot manage. See issue #1334.
	if _, ok := d.GetOk("quota"); ok {
		bucketQuota, err := bucketConfig.MinioAdmin.GetBucketQuota(ctx, d.Id())
		if err != nil {
			// An S3 backend that does not serve the admin API answers the read
			// as unsupported: keep the quota as it is and read the rest of the
			// bucket like the tags below.
			if !s3CompatReadUnsupported(ctx, meta.(*S3MinioClient), s3Compat405IsMissingFeature, d, "bucket quota", err) {
				return NewResourceError("reading bucket quota", d.Id(), err)
			}
		} else {
			quotaVal, ok := SafeUint64ToInt64(bucketQuota.Size)
			if !ok {
				return NewResourceError("reading bucket quota", d.Id(), fmt.Errorf("quota value overflows int64: %d", bucketQuota.Size))
			}
			if err := d.Set("quota", int(quotaVal)); err != nil {
				return NewResourceError("setting bucket quota", d.Id(), err)
			}
		}
	}

	if diags := readBucketObjectLocking(ctx, meta.(*S3MinioClient), d); diags.HasError() {
		return diags
	}

	if shouldSkipBucketTagging(bucketConfig) {
		if err := preserveBucketTagsState(d); err != nil {
			return NewResourceError("setting tags", d.Id(), err)
		}
		return nil
	}

	bucketTags, err := bucketConfig.MinioClient.GetBucketTagging(ctx, d.Id())
	if err != nil {
		var minioErr minio.ErrorResponse
		if errors.As(err, &minioErr) && minioErr.Code == "NoSuchTagSet" {
			if diags := setResourceField(d, "tags", map[string]string{}, d.Id()); diags != nil {
				return diags
			}
		} else if IsS3TaggingNotImplemented(err) {
			tflog.Info(ctx, "Bucket tagging is not supported by backend; preserving state")
			if err := preserveBucketTagsState(d); err != nil {
				return NewResourceError("setting tags", d.Id(), err)
			}
		} else {
			return NewResourceError("error reading bucket tags", d.Id(), err)
		}
	} else {
		if diags := setResourceField(d, "tags", bucketTags.ToMap(), d.Id()); diags != nil {
			return diags
		}
	}

	return nil
}

// waitForBucketExistence polls for a bucket's existence, handling eventual
// consistency issues with some MinIO implementations (e.g., Hetzner's MinIO may
// report a bucket as not existing immediately after creation).
//
// It uses truncated exponential backoff with jitter as in AWS SDKs:
// seconds_to_sleep_i = min(b*r^i, MAX_BACKOFF)
// where b = random number between 0 and 1; r = 2; MAX_BACKOFF = 20 seconds for most SDKs
func waitForBucketExistence(ctx context.Context, bucketConfig *S3MinioBucket, bucket string, retryConfig RetryConfig) (bool, diag.Diagnostics) {
	var found bool
	var err error

	for i := 0; i < retryConfig.MaxRetries; i++ {
		if ctx.Err() != nil {
			return false, NewResourceError("context cancelled during bucket existence check", bucket, ctx.Err())
		}

		found, err = bucketConfig.MinioClient.BucketExists(ctx, bucket)
		if err != nil {
			tflog.Error(ctx, fmt.Sprintf("Error checking if bucket exists: %s", err))
			return false, NewResourceError("error checking bucket existence", bucket, err)
		}

		if found {
			break
		}

		if checkFound, diagErr := diagnoseMissingBucket(ctx, bucketConfig, bucket); diagErr != nil {
			return false, diagErr
		} else if checkFound {
			found = true
			break
		}

		if i < retryConfig.MaxRetries-1 {
			var jitter float64
			var randomBytes [8]byte
			if _, err := rand.Read(randomBytes[:]); err != nil {
				tflog.Warn(ctx, fmt.Sprintf("Failed to generate random jitter: %s", err))
				jitter = 0.5
			} else {
				jitter = float64(binary.BigEndian.Uint64(randomBytes[:])) / float64(math.MaxUint64)
			}
			backoffSeconds := jitter * math.Pow(retryConfig.BackoffBase, float64(i))
			sleep := min(time.Duration(backoffSeconds*float64(time.Second)), retryConfig.MaxBackoff)
			tflog.Debug(ctx, fmt.Sprintf("Bucket [%s] not found on attempt %d/%d, retrying in %v...", bucket, i+1, retryConfig.MaxRetries, sleep))
			time.Sleep(sleep)
		}
	}

	return found, nil
}

func minioUpdateBucket(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	bucketConfig := BucketConfig(d, meta)

	if d.HasChange("acl") {
		tflog.Debug(ctx, fmt.Sprintf("Updating bucket. Bucket: [%s], Region: [%s]", bucketConfig.MinioBucket, bucketConfig.MinioRegion))

		if err := minioSetBucketACL(ctx, bucketConfig); err != nil {
			tflog.Error(ctx, NewResourceErrorStr("unable to update bucket", bucketConfig.MinioBucket, err))
			return NewResourceError("[ACL] Unable to update bucket", bucketConfig.MinioBucket, err)
		}

		tflog.Debug(ctx, fmt.Sprintf("Bucket [%s] updated!", bucketConfig.MinioBucket))
		if diags := setResourceField(d, "acl", bucketConfig.MinioACL, bucketConfig.MinioBucket); diags != nil {
			return diags
		}
	}

	if d.HasChange("tags") && !shouldSkipBucketTagging(bucketConfig) {
		if v, ok := d.GetOk("tags"); ok && len(v.(map[string]interface{})) > 0 {
			tagsMap := v.(map[string]interface{})
			bucketTags, err := tags.NewTags(convertToStringMap(tagsMap), false)
			if err != nil {
				return NewResourceError("error creating bucket tags", d.Id(), err)
			}

			err = bucketConfig.MinioClient.SetBucketTagging(ctx, d.Id(), bucketTags)
			if err != nil {
				if !IsS3TaggingNotImplemented(err) {
					return NewResourceError("error updating bucket tags", d.Id(), err)
				}
			}
		} else {
			err := bucketConfig.MinioClient.RemoveBucketTagging(ctx, d.Id())
			if err != nil {
				if !IsS3TaggingNotImplemented(err) {
					return NewResourceError("error removing bucket tags", d.Id(), err)
				}
			}
		}
	}

	if d.HasChange("quota") {
		tflog.Debug(ctx, "Setting bucket quota")
		quotaInt := d.Get("quota").(int)
		if quotaInt < 0 {
			return diag.Errorf("bucket quota must be a non-negative value, got: %d", quotaInt)
		}
		bucketQuota := madmin.BucketQuota{Size: uint64(quotaInt), Type: madmin.HardQuota}

		if err := bucketConfig.MinioAdmin.SetBucketQuota(ctx, bucketConfig.MinioBucket, &bucketQuota); err != nil {
			return NewResourceError("setting bucket quota", bucketConfig.MinioBucket, err)
		}

		tflog.Debug(ctx, fmt.Sprintf("Bucket [%s] updated!", bucketConfig.MinioBucket))
		quotaVal, ok := SafeUint64ToInt64(bucketQuota.Size)
		if !ok {
			return NewResourceError("setting bucket quota", bucketConfig.MinioBucket, fmt.Errorf("quota value overflows int64: %d", bucketQuota.Size))
		}
		if diags := setResourceField(d, "quota", int(quotaVal), bucketConfig.MinioBucket); diags != nil {
			return diags
		}
	}

	return minioReadBucket(ctx, d, meta)
}

func minioDeleteBucket(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	bucketConfig := BucketConfig(d, meta)
	bucketName := d.Id()

	tflog.Debug(ctx, fmt.Sprintf("Deleting bucket [%s] from region [%s]", bucketName, bucketConfig.MinioRegion))

	hasObjects, diagErr := bucketHasObjects(ctx, bucketConfig.MinioClient, bucketName)
	if diagErr != nil {
		return diagErr
	}

	if hasObjects {
		if !bucketConfig.MinioForceDestroy {
			return diag.Errorf(
				"bucket %q is not empty. Set force_destroy = true to delete all objects and the bucket, "+
					"or manually empty the bucket first", bucketName)
		}

		if diagErr := forceDestroyBucketObjects(ctx, bucketConfig.MinioClient, bucketName); diagErr != nil {
			return diagErr
		}
	}

	if err := bucketConfig.MinioClient.RemoveBucket(ctx, bucketName); err != nil {
		if isNoSuchBucketError(err) {
			tflog.Warn(ctx, fmt.Sprintf("Bucket %q already absent — skipping delete", bucketName))
			return nil
		}
		tflog.Error(ctx, NewResourceErrorStr("unable to remove bucket", bucketName, err))
		return NewResourceError("unable to remove bucket", bucketName, err)
	}

	tflog.Debug(ctx, fmt.Sprintf("Deleted bucket: [%s] in region: [%s]", bucketName, bucketConfig.MinioRegion))

	return setResourceField(d, "bucket_domain_name", "", bucketName)
}

// forceDestroyBucketObjects deletes all object versions and delete markers from
// a bucket in two phases (bulkDeleteBucketObjects, removeRemainingObjectVersions).
// Objects under active legal hold are never force-deleted; the function returns
// an actionable error asking the user to remove the hold first.
func forceDestroyBucketObjects(ctx context.Context, client *minio.Client, bucketName string) diag.Diagnostics {
	tflog.Debug(ctx, fmt.Sprintf("Force destroying bucket %s - deleting all objects", bucketName))

	if diagErr := bulkDeleteBucketObjects(ctx, client, bucketName); diagErr != nil {
		return diagErr
	}

	if diagErr := removeRemainingObjectVersions(ctx, client, bucketName); diagErr != nil {
		return diagErr
	}

	tflog.Debug(ctx, fmt.Sprintf("All objects deleted from bucket %s", bucketName))
	return nil
}

// bulkDeleteBucketObjects is phase 1 of force destroy: RemoveObjects with
// GovernanceBypass, in batches of up to 1000.
func bulkDeleteBucketObjects(ctx context.Context, client *minio.Client, bucketName string) diag.Diagnostics {
	objectsCh := make(chan minio.ObjectInfo)
	var listErr error

	// The goroutine writes listErr then closes objectsCh (via defer).
	// RemoveObjects drains objectsCh then closes errorCh. Reading listErr
	// after draining errorCh is therefore safe (happens-before via channel
	// close semantics).
	go func() {
		defer close(objectsCh)
		for object := range client.ListObjects(ctx, bucketName, minio.ListObjectsOptions{
			Recursive:    true,
			WithVersions: true,
		}) {
			if object.Err != nil {
				listErr = object.Err
				tflog.Error(ctx, fmt.Sprintf("Error listing objects for deletion: %s", object.Err))
				return
			}
			objectsCh <- object
		}
	}()

	errorCh := client.RemoveObjects(ctx, bucketName, objectsCh, minio.RemoveObjectsOptions{
		GovernanceBypass: true,
	})

	// Drain the full error channel so that the internal minio-go goroutines
	// can complete. Returning on the first error would leave them blocked on
	// an unconsumed channel, leaking goroutines until the context is cancelled.
	var firstRemoveErr minio.RemoveObjectError
	var hasRemoveErr bool
	for removeErr := range errorCh {
		tflog.Error(ctx, fmt.Sprintf("Error deleting object %s: %s", removeErr.ObjectName, removeErr.Err))
		if !hasRemoveErr {
			firstRemoveErr = removeErr
			hasRemoveErr = true
		}
	}

	if hasRemoveErr {
		return NewResourceError("error deleting object during force destroy", firstRemoveErr.ObjectName, firstRemoveErr.Err)
	}

	if listErr != nil {
		return NewResourceError("error listing objects for deletion", bucketName, listErr)
	}

	return nil
}

// removeRemainingObjectVersions is phase 2 of force destroy: it re-lists the bucket
// and removes per-object any versions the bulk API silently skipped (the minio-go
// bulk delete swallows InvalidArgument and NoSuchVersion per-object errors, which
// leaves locked object versions behind on object-lock-enabled buckets). Objects
// under active compliance retention or legal hold are never force-deleted; an
// actionable error is returned instead.
func removeRemainingObjectVersions(ctx context.Context, client *minio.Client, bucketName string) diag.Diagnostics {
	// Re-list the bucket. For non-lock buckets the list will be empty (bulk
	// delete handled everything). For object-lock-enabled buckets any
	// versions that the bulk API silently skipped will appear here.
	for object := range client.ListObjects(ctx, bucketName, minio.ListObjectsOptions{
		Recursive:    true,
		WithVersions: true,
	}) {
		if object.Err != nil {
			return NewResourceError("error listing remaining objects", bucketName, object.Err)
		}

		// Delete markers don't carry retention or legal hold metadata; skip the API calls.
		if !object.IsDeleteMarker {
			// Check compliance retention — cannot be bypassed by anyone until expiry.
			mode, retainUntilDate, err := client.GetObjectRetention(ctx, bucketName, object.Key, object.VersionID)
			if err == nil && mode != nil && *mode == minio.Compliance && retainUntilDate != nil && retainUntilDate.After(time.Now()) {
				return NewResourceError("error deleting object during force destroy",
					fmt.Sprintf("%s (version %s)", object.Key, object.VersionID),
					fmt.Errorf("object has compliance retention until %s; it cannot be deleted until the retention period expires",
						retainUntilDate.Format(time.RFC3339)))
			}

			// Check legal hold — must be explicitly removed before deletion.
			holdStatus, err := client.GetObjectLegalHold(ctx, bucketName, object.Key, minio.GetObjectLegalHoldOptions{
				VersionID: object.VersionID,
			})
			if err == nil && holdStatus != nil && *holdStatus == minio.LegalHoldEnabled {
				return NewResourceError("error deleting object during force destroy",
					fmt.Sprintf("%s (version %s)", object.Key, object.VersionID),
					fmt.Errorf("object has legal hold enabled; remove the legal hold before destroying the bucket"))
			}

			// GetObjectRetention/GetObjectLegalHold may fail when object locking
			// is not configured on the bucket or for transient reasons.
			// GovernanceBypass does NOT bypass compliance retention or legal hold,
			// so the server will still reject the delete if the object truly is
			// protected — the pre-checks are a UX improvement, not the only guard.
		}

		tflog.Debug(ctx, fmt.Sprintf("Removing remaining version %s (version: %s) from bucket %s", object.Key, object.VersionID, bucketName))
		err := client.RemoveObject(ctx, bucketName, object.Key, minio.RemoveObjectOptions{
			VersionID:        object.VersionID,
			GovernanceBypass: true,
		})
		if err != nil {
			return NewResourceError("error deleting object during force destroy", object.Key, err)
		}
	}

	return nil
}

// readBucketPolicyText returns the bucket policy held on the server. A missing
// policy (NoSuchBucketPolicy or 404) reports an empty string. A backend that
// answers the read with 501 or 405 is handled like every other resource through
// s3CompatReadUnsupported: with s3_compat_mode on the caller keeps the state
// value, without it the error surfaces (see issue #608). Credentials without
// s3:GetBucketPolicy get AccessDenied; refresh worked for them before acl was
// read back, so the caller keeps the state value there too.
func readBucketPolicyText(ctx context.Context, compatClient *S3MinioClient, d *schema.ResourceData, bucket string) (policy string, unreadable bool, diags diag.Diagnostics) {
	rawPolicy, err := compatClient.S3Client.GetBucketPolicy(ctx, bucket)
	if err != nil {
		errResp := minio.ToErrorResponse(err)
		if errResp.Code == "NoSuchBucketPolicy" || errResp.StatusCode == http.StatusNotFound {
			return "", false, nil
		}
		if s3CompatReadUnsupported(ctx, compatClient, s3Compat405IsMissingFeature, d, "bucket policy", err) {
			return "", true, nil
		}
		if errResp.Code == "AccessDenied" || errResp.StatusCode == http.StatusForbidden {
			tflog.Warn(ctx, fmt.Sprintf(
				"access denied reading the policy of bucket %s; keeping acl in state with its last known value, so a policy changed outside Terraform is not detected. Grant s3:GetBucketPolicy to detect it.",
				bucket,
			))
			return "", true, nil
		}
		return "", false, NewResourceError("error reading bucket policy", bucket, err)
	}
	return rawPolicy, false, nil
}

// bucketACLFromPolicy derives the acl attribute from the policy on the server
// for a bucket whose acl is a canned public value. public and public-read-write
// write the same policy shape, so the value already held is kept when it is one
// of them; a missing policy is reported as private so the plan shows the drift
// and the next apply puts the configured ACL back. A policy that matches no
// canned shape is kept as-is: the read cannot tell it from a policy another
// resource manages, and changing acl would make the bucket overwrite that
// policy and the two keep fighting.
func bucketACLFromPolicy(policy, bucket, currentACL string) (string, error) {
	if policy == "" {
		return "private", nil
	}

	accessType, err := getAccessTypeFromPolicy(policy, bucket)
	if err != nil {
		return "", err
	}

	switch accessType {
	case "public-read":
		return "public-read", nil
	case "public-write":
		return "public-write", nil
	case "public":
		if currentACL == "public" || currentACL == "public-read-write" {
			return currentACL, nil
		}
		return "public", nil
	default:
		return currentACL, nil
	}
}

func minioSetBucketACL(ctx context.Context, bucketConfig *S3MinioBucket) diag.Diagnostics {
	if bucketConfig.MinioACL == "private" {
		if err := removeBucketPolicy(ctx, bucketConfig); err != nil {
			return err
		}
		return nil
	}

	defaultPolicies := map[string]string{
		"public-write":      exportPolicyString(ctx, WriteOnlyPolicy(bucketConfig), bucketConfig.MinioBucket),
		"public-read":       exportPolicyString(ctx, ReadOnlyPolicy(bucketConfig), bucketConfig.MinioBucket),
		"public-read-write": exportPolicyString(ctx, ReadWritePolicy(bucketConfig), bucketConfig.MinioBucket),
		"public":            exportPolicyString(ctx, PublicPolicy(bucketConfig), bucketConfig.MinioBucket),
	}

	policyString, policyExists := defaultPolicies[bucketConfig.MinioACL]

	if !policyExists {
		return NewResourceError("unsupported ACL", bucketConfig.MinioACL, errors.New("(valid acl: private, public-write, public-read, public-read-write, public)"))
	}

	// Only some providers support bucket policies, so we skip setting a policy if the bucket policy is empty. See issue #608.
	if policyString != "" {
		if err := bucketConfig.MinioClient.SetBucketPolicy(ctx, bucketConfig.MinioBucket, policyString); err != nil {
			tflog.Error(ctx, NewResourceErrorStr("unable to set bucket policy", bucketConfig.MinioBucket, err))
			return NewResourceError("unable to set bucket policy", bucketConfig.MinioBucket, err)
		}
	}

	return nil
}

// isPolicyDeletedWithSuccessStatus reports whether an error from
// SetBucketPolicy(bucket, "") is in fact a successful delete. minio-go sends
// DELETE ?policy and accepts only 204, so a backend that answers 200 OK with
// an empty body (Ceph RADOS Gateway) comes back as an ErrorResponse whose
// StatusCode is 200 and whose Code is the status line "200 OK". See issue
// #1503.
func isPolicyDeletedWithSuccessStatus(err error) bool {
	statusCode := minio.ToErrorResponse(err).StatusCode
	return statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices
}

func removeBucketPolicy(ctx context.Context, bucketConfig *S3MinioBucket) diag.Diagnostics {
	if err := bucketConfig.MinioClient.SetBucketPolicy(ctx, bucketConfig.MinioBucket, ""); err != nil {
		if isPolicyDeletedWithSuccessStatus(err) {
			return nil
		}

		errResp := minio.ToErrorResponse(err)

		if errResp.Code == "NoSuchBucketPolicy" || errResp.StatusCode == http.StatusNotFound {
			return nil
		}

		if isNoSuchBucketError(err) {
			return nil
		}

		if errResp.Code == "NotImplemented" || errResp.StatusCode == http.StatusNotImplemented {
			tflog.Info(ctx, fmt.Sprintf("Backend does not support removing bucket policies, skipping removal for bucket %q: %v", bucketConfig.MinioBucket, err))
			return nil
		}

		if errResp.Code == "MethodNotAllowed" || errResp.StatusCode == http.StatusMethodNotAllowed {
			tflog.Info(ctx, fmt.Sprintf("Backend rejected policy removal request for bucket %q (method not allowed); assuming private policy", bucketConfig.MinioBucket))
			return nil
		}

		return NewResourceError("unable to remove bucket policy", bucketConfig.MinioBucket, err)
	}

	return nil
}

func exportPolicyString(ctx context.Context, policyStruct BucketPolicy, bucketName string) string {
	policyJSON, err := json.Marshal(policyStruct)
	if err != nil {
		tflog.Error(ctx, NewResourceErrorStr("unable to parse bucket policy", bucketName, err))
		return NewResourceError("unable to parse bucket policy", bucketName, err)[0].Summary
	}
	return string(policyJSON)
}

func bucketArn(bucket string) string {
	return fmt.Sprintf("%s%s", awsResourcePrefix, bucket)
}

func bucketDomainName(bucket string, bucketConfig *url.URL) string {
	return fmt.Sprintf("%s/%s", bucketConfig, bucket)
}

func validateS3BucketName(value string) error {
	if (len(value) < 3) || (len(value) > 63) {
		return fmt.Errorf("%q must contain from 3 to 63 characters", value)
	}
	if !regexp.MustCompile(`^[0-9a-z-.]+$`).MatchString(value) {
		return fmt.Errorf("only lowercase alphanumeric characters and hyphens allowed in %q", value)
	}
	if regexp.MustCompile(`^(?:[0-9]{1,3}\.){3}[0-9]{1,3}$`).MatchString(value) {
		return fmt.Errorf("%q must not be formatted as an IP address", value)
	}
	if strings.HasPrefix(value, `.`) {
		return fmt.Errorf("%q cannot start with a period", value)
	}
	if strings.HasSuffix(value, `.`) {
		return fmt.Errorf("%q cannot end with a period", value)
	}
	if strings.Contains(value, `..`) {
		return fmt.Errorf("%q can be only one period between labels", value)
	}

	return nil
}

func diagnoseMissingBucket(ctx context.Context, bucketConfig *S3MinioBucket, bucket string) (bool, diag.Diagnostics) {
	// GetBucketLocation short-circuits when the client has an explicit region set,
	// returning the configured region without querying the server. This makes it
	// useless as an existence check when minio_region is set. Use StatObject instead:
	// it always hits the server and distinguishes NoSuchBucket (bucket gone) from
	// NoSuchKey (bucket present, probe object just doesn't exist).
	_, err := bucketConfig.MinioClient.StatObject(ctx, bucket, "__bucket_existence_probe__", minio.StatObjectOptions{})
	if err == nil {
		tflog.Debug(ctx, fmt.Sprintf("Bucket [%s] confirmed via StatObject probe", bucket))
		return true, nil
	}

	errResp := minio.ToErrorResponse(err)

	if isCredentialError(errResp) {
		tflog.Error(ctx, NewResourceErrorStr("access denied while verifying bucket", bucket, err))
		return false, NewResourceError("access denied while verifying bucket", bucket, err)
	}

	if errResp.Code == "NoSuchBucket" || errResp.StatusCode == http.StatusNotFound {
		return false, nil
	}

	if errResp.Code == "NoSuchKey" {
		tflog.Debug(ctx, fmt.Sprintf("Bucket [%s] confirmed after existence check failure", bucket))
		return true, nil
	}

	// Unknown error — conservative: treat as absent and let the retry loop decide.
	tflog.Warn(ctx, fmt.Sprintf("Unexpected error probing bucket [%s]: %s", bucket, err))
	return false, nil
}

func isCredentialError(errResp minio.ErrorResponse) bool {
	if errResp.StatusCode == http.StatusForbidden {
		return true
	}

	switch errResp.Code {
	case "AccessDenied", "InvalidAccessKeyId", "SignatureDoesNotMatch", "InvalidSecurity", "ExpiredToken", "InvalidToken", "RequestTimeTooSkewed":
		return true
	default:
		return false
	}
}

func isNoSuchBucketError(err error) bool {
	if err == nil {
		return false
	}

	// madmin errors are values minio.ToErrorResponse cannot classify, and admin
	// API calls report a missing bucket as BucketNotFound (see s3CompatErrorResponse).
	var madminErr madmin.ErrorResponse
	if errors.As(err, &madminErr) && (madminErr.Code == "BucketNotFound" || madminErr.Code == "NoSuchBucket" || madminErr.StatusCode == http.StatusNotFound) {
		return true
	}

	errResp := minio.ToErrorResponse(err)
	if errResp.Code == "NoSuchBucket" || errResp.StatusCode == http.StatusNotFound {
		return true
	}

	// Fallback string check for non-standard error responses
	errStr := err.Error()
	return strings.Contains(errStr, "NoSuchBucket") || strings.Contains(errStr, "does not exist")
}

func waitForBucketReady(ctx context.Context, client *minio.Client, bucket string, timeout time.Duration) error {
	return retry.RetryContext(ctx, timeout, func() *retry.RetryError {
		_, err := client.GetBucketLocation(ctx, bucket)
		if err == nil {
			return nil
		}

		errResp := minio.ToErrorResponse(err)

		if isCredentialError(errResp) {
			return retry.NonRetryableError(fmt.Errorf("access denied while waiting for bucket %q: %w", bucket, err))
		}

		// Retry on NoSuchBucket for eventual consistency
		if isNoSuchBucketError(err) {
			tflog.Debug(ctx, fmt.Sprintf("Bucket %q not yet available, retrying...", bucket))
			return retry.RetryableError(fmt.Errorf("bucket %q not yet available: %w", bucket, err))
		}

		return retry.NonRetryableError(fmt.Errorf("error checking bucket %q availability: %w", bucket, err))
	})
}

// bucketHasObjects checks if a bucket contains at least one object.
// Returns (true, nil) if objects exist, (false, nil) if empty, or (false, error) on failure.
func bucketHasObjects(ctx context.Context, client *minio.Client, bucketName string) (bool, diag.Diagnostics) {
	hasObjects, err := listBucketAnyObject(ctx, client, bucketName, true)
	if err == nil {
		return hasObjects, nil
	}

	errResp := minio.ToErrorResponse(err)
	if errResp.Code == "NotImplemented" || errResp.StatusCode == http.StatusNotImplemented {
		tflog.Info(ctx, fmt.Sprintf("Backend does not support versioned listing for bucket %q; retrying without versions: %v", bucketName, err))
		hasObjects, err = listBucketAnyObject(ctx, client, bucketName, false)
		if err == nil {
			return hasObjects, nil
		}
	}

	return false, NewResourceError("error listing bucket objects", bucketName, err)
}

// listBucketAnyObject reports whether the bucket holds at least one entry,
// reading at most one result so the check stays O(1) on large buckets.
func listBucketAnyObject(ctx context.Context, client *minio.Client, bucketName string, withVersions bool) (bool, error) {
	objectsCh := client.ListObjects(ctx, bucketName, minio.ListObjectsOptions{
		Recursive:    true,
		MaxKeys:      1,
		WithVersions: withVersions,
	})

	obj, ok := <-objectsCh
	if !ok {
		return false, nil
	}
	if obj.Err != nil {
		if isNoSuchBucketError(obj.Err) {
			return false, nil
		}
		return false, obj.Err
	}
	return true, nil
}

// readBucketObjectLocking reads object lock status for the bucket from S3 and
// updates the object_locking attribute. Missing configuration
// (ObjectLockConfigurationNotFoundError) refreshes object_locking to false;
// backends without object lock under s3_compat_mode and AccessDenied responses
// preserve the existing state value.
func readBucketObjectLocking(ctx context.Context, client *S3MinioClient, d *schema.ResourceData) diag.Diagnostics {
	lockStatus, _, _, _, err := client.S3Client.GetObjectLockConfig(ctx, d.Id())
	if err == nil {
		if setErr := d.Set("object_locking", lockStatus == "Enabled"); setErr != nil {
			return NewResourceError("setting bucket object_locking", d.Id(), setErr)
		}
		return nil
	}

	errResp := minio.ToErrorResponse(err)
	if errResp.Code == "ObjectLockConfigurationNotFoundError" {
		if setErr := d.Set("object_locking", false); setErr != nil {
			return NewResourceError("setting bucket object_locking", d.Id(), setErr)
		}
		return nil
	}

	// Unlike the opt-in policy and quota reads, this read runs on every bucket,
	// so a backend answering 501 must not fail every refresh even with
	// s3_compat_mode off. Same tolerance as the tags read
	// (IsS3TaggingNotImplemented); see issue #1206.
	if errResp.Code == "NotImplemented" || errResp.StatusCode == http.StatusNotImplemented {
		tflog.Warn(ctx, fmt.Sprintf("Backend does not implement object lock configuration for bucket %q; retaining existing object_locking state: %v", d.Id(), err))
		return retainBucketObjectLockingState(d)
	}

	if s3CompatReadUnsupported(ctx, client, s3Compat405IsMissingFeature, d, "bucket object lock configuration", err) {
		return retainBucketObjectLockingState(d)
	}

	if errResp.Code == "AccessDenied" || errResp.StatusCode == http.StatusForbidden {
		tflog.Warn(ctx, fmt.Sprintf("Access denied reading object lock configuration for bucket %q; retaining existing object_locking state: %v", d.Id(), err))
		return retainBucketObjectLockingState(d)
	}

	return NewResourceError("reading bucket object lock configuration", d.Id(), err)
}

func retainBucketObjectLockingState(d *schema.ResourceData) diag.Diagnostics {
	v, _ := d.Get("object_locking").(bool)
	if setErr := d.Set("object_locking", v); setErr != nil {
		return NewResourceError("setting bucket object_locking", d.Id(), setErr)
	}
	return nil
}
