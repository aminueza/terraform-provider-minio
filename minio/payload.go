package minio

import (
	"context"
	"net/http"
	"sync"
	"time"

	fwdiag "github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/list"
	listschema "github.com/hashicorp/terraform-plugin-framework/list/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/minio/madmin-go/v4"
	minio "github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/notification"
	"github.com/minio/minio-go/v7/pkg/policy"
	"github.com/minio/minio-go/v7/pkg/set"
	"github.com/minio/minio-go/v7/pkg/sse"
)

type debugTraceWriter struct {
	ctx     context.Context
	secrets []string
}

type S3MinioConfig struct {
	S3HostPort        string
	S3UserAccess      string
	S3UserSecret      string
	S3Region          string
	S3SessionToken    string
	S3APISignature    string
	S3SSL             bool
	S3SSLCACertFile   string
	S3SSLCertFile     string
	S3SSLKeyFile      string
	S3SSLSkipVerify   bool
	SkipBucketTagging bool
	S3CompatMode      bool
	Edition           string
	Debug             bool

	AssumeRoleARN         string
	AssumeRoleSessionName string
	AssumeRoleDuration    int
	AssumeRolePolicy      string
	AssumeRoleExternalID  string

	WebIdentityToken     string
	WebIdentityTokenFile string
	WebIdentityDuration  int

	RequestTimeoutSeconds int
	MaxRetries            int
	RetryDelayMs          int
}

// accountInfoTagsTransport wraps the admin client's transport to repair the
// accountinfo response before madmin decodes it. See issue #1460.
type accountInfoTagsTransport struct {
	base http.RoundTripper
}

type S3MinioClient struct {
	S3UserAccess      string
	S3Region          string
	S3Client          *minio.Client
	S3Admin           *madmin.AdminClient
	S3Endpoint        string
	S3UserSecret      string
	S3SSL             bool
	SkipBucketTagging bool
	S3CompatMode      bool
	Edition           string

	RequestTimeoutSeconds int
	MaxRetries            int
	RetryDelayMs          int
}

type S3MinioBucket struct {
	MinioClient          *minio.Client
	MinioAdmin           *madmin.AdminClient
	MinioRegion          string
	MinioBucket          string
	MinioBucketPrefix    string
	MinioACL             string
	MinioAccess          string
	MinioForceDestroy    bool
	ObjectLockingEnabled bool
	SkipBucketTagging    bool
	S3CompatMode         bool
}

type S3MinioBucketPolicy struct {
	MinioClient       *minio.Client
	MinioBucket       string
	MinioBucketPolicy string
}

type S3MinioBucketVersioningConfiguration struct {
	Status           string
	ExcludedPrefixes []string
	ExcludeFolders   bool
}

type S3PathStyle int8

const (
	S3PathStyleAuto S3PathStyle = iota
	S3PathStyleOn
	S3PathStyleOff
)

func (p S3PathStyle) String() string {
	switch p {
	case S3PathStyleOn:
		return "on"
	case S3PathStyleOff:
		return "off"
	default:
		return "auto"
	}
}

type S3MinioBucketReplicationRule struct {
	Id       string
	Arn      string
	Enabled  bool
	Priority int

	Prefix string
	Tags   map[string]string

	DeleteReplication         bool
	DeleteMarkerReplication   bool
	ExistingObjectReplication bool
	MetadataSync              bool

	Target S3MinioBucketReplicationRuleTarget
}

type S3MinioBucketReplicationRuleTarget struct {
	Bucket            string
	StorageClass      string
	Host              string
	Secure            bool
	Path              string
	PathStyle         S3PathStyle
	Synchronous       bool
	DisableProxy      bool
	HealthCheckPeriod time.Duration
	BandwidthLimit    int64
	Region            string
	AccessKey         string
	SecretKey         string
}

type S3MinioBucketVersioning struct {
	MinioClient             *minio.Client
	MinioBucket             string
	VersioningConfiguration *S3MinioBucketVersioningConfiguration
}

type S3MinioBucketReplication struct {
	MinioAdmin       *madmin.AdminClient
	MinioClient      *minio.Client
	MinioBucket      string
	ReplicationRules []S3MinioBucketReplicationRule
}

type S3MinioBucketNotification struct {
	MinioClient   *minio.Client
	MinioBucket   string
	Configuration *notification.Configuration
}

type S3MinioBucketServerSideEncryption struct {
	MinioClient   *minio.Client
	MinioBucket   string
	Configuration *sse.Configuration
}

type S3MinioBucketCors struct {
	MinioClient *minio.Client
	MinioBucket string
}

type S3MinioBucketObjectLockConfiguration struct {
	MinioClient       *minio.Client
	MinioBucket       string
	ObjectLockEnabled string
	Mode              *minio.RetentionMode
	Validity          *uint
	Unit              *minio.ValidityUnit
}

type S3MinioServiceAccountConfig struct {
	MinioAdmin        *madmin.AdminClient
	MinioTargetUser   string
	MinioAccessKey    string
	MinioSecretKey    string
	MinioSAPolicy     string
	MinioDisableUser  bool
	MinioForceDestroy bool
	MinioUpdateKey    bool
	MinioIAMTags      map[string]string
	MinioDescription  string
	MinioName         string
	MinioExpiration   string
}

type S3MinioIAMUserConfig struct {
	MinioAdmin        *madmin.AdminClient
	MinioIAMName      string
	MinioSecret       string
	MinioDisableUser  bool
	MinioForceDestroy bool
	MinioUpdateKey    bool
	MinioIAMTags      map[string]string
}

type S3MinioIAMGroupConfig struct {
	MinioAdmin        *madmin.AdminClient
	MinioIAMName      string
	MinioDisableGroup bool
	MinioForceDestroy bool
}

type S3MinioIAMGroupAttachmentConfig struct {
	MinioAdmin    *madmin.AdminClient
	MinioIAMUser  string
	MinioIAMGroup string
}

type S3MinioIAMGroupMembershipConfig struct {
	MinioAdmin    *madmin.AdminClient
	MinioIAMName  string
	MinioIAMUsers []string
	MinioIAMGroup string
}

type S3MinioIAMPolicyConfig struct {
	MinioAdmin         *madmin.AdminClient
	MinioIAMName       string
	MinioIAMNamePrefix string
	MinioIAMPolicy     string
}

type S3MinioIAMGroupPolicyConfig struct {
	MinioAdmin         *madmin.AdminClient
	MinioIAMName       string
	MinioIAMNamePrefix string
	MinioIAMPolicy     string
	MinioIAMGroup      string
}

type S3MinioKMSKeyConfig struct {
	MinioAdmin    *madmin.AdminClient
	MinioKMSKeyID string
}

type S3MinioObjectTags struct {
	MinioClient    *minio.Client
	MinioBucket    string
	MinioObjectKey string
}

type S3MinioObjectLegalHold struct {
	MinioClient    *minio.Client
	MinioBucket    string
	MinioObjectKey string
	MinioVersionID string
	MinioStatus    string
}

type Princ struct {
	AWS           set.StringSet `json:"AWS,omitempty"`
	CanonicalUser set.StringSet `json:"CanonicalUser,omitempty"`
}

type BucketPolicy struct {
	Version    string             `json:",omitempty"`
	ID         string             `json:",omitempty"`
	Statements []policy.Statement `json:"Statement"`
}

type IAMPolicyDoc struct {
	Version    string                `json:"Version,omitempty"`
	ID         string                `json:"Id,omitempty"`
	Statements []*IAMPolicyStatement `json:"Statement"`
}

type IAMPolicyStatement struct {
	Sid          string
	Effect       string      `json:",omitempty"`
	Actions      interface{} `json:"Action,omitempty"`
	Resources    interface{} `json:"Resource,omitempty"`
	NotResources interface{} `json:"NotResource,omitempty"`
	Principal    string      `json:"Principal,omitempty"`
	NotPrincipal string      `json:"NotPrincipal,omitempty"`
	Conditions   interface{} `json:"Condition,omitempty"`
}

type IAMPolicyStatementCondition struct {
	Test     string `json:"-"`
	Variable string `json:"-"`
	Values   interface{}
}

type IAMPolicyStatementConditionSet []IAMPolicyStatementCondition

type ServiceAccountStatus struct {
	AccessKey     string `json:"accessKey,omitempty"`
	SecretKey     string `json:"secretKey,omitempty"`
	AccountStatus string `json:"status,omitempty"`
}

type UserStatus struct {
	AccessKey string               `json:"accessKey,omitempty"`
	SecretKey string               `json:"secretKey,omitempty"`
	Status    madmin.AccountStatus `json:"status,omitempty"`
}

type ResponseError struct {
	Code       string `json:"Code,omitempty"`
	Message    string `json:"Message,omitempty"`
	BucketName string `json:"BucketName,omitempty"`
	Region     string `json:"Region,omitempty"`
}

const awsResourcePrefix = "arn:aws:s3:::"

// Bucket actions granted by the `public` access type. Deliberately limited to discovery:
// anonymous callers must not be able to administer the bucket (create/delete it, or read and
// rewrite its policy and notification configuration).
var publicBucketActions = set.CreateStringSet("s3:GetBucketLocation", "s3:ListBucket", "s3:ListBucketMultipartUploads")

// Bucket actions granted by the `public-read` access type, matching what `mc anonymous set
// download` writes. s3:GetBucketLocation is what makes minio-go's policy.GetPolicy recognise
// the shape at all; without it every client reports the bucket as `custom`.
var downloadBucketActions = set.CreateStringSet("s3:GetBucketLocation", "s3:ListBucket")

// Bucket actions granted by the `public-write` access type, matching what `mc anonymous set
// upload` writes.
var uploadBucketActions = set.CreateStringSet("s3:GetBucketLocation", "s3:ListBucketMultipartUploads")

var readOnlyObjectActions = set.CreateStringSet("s3:GetObject")

var writeOnlyObjectActions = set.CreateStringSet("s3:AbortMultipartUpload", "s3:DeleteObject", "s3:ListMultipartUploadParts", "s3:PutObject")

var publicObjectActions = readOnlyObjectActions.Union(writeOnlyObjectActions)

type S3MinioPrometheusBearerToken struct {
	MinioAdmin     *madmin.AdminClient
	MinioAccessKey string
	MinioSecretKey string
	MetricType     string
	ExpiresIn      string
	Limit          int
}

type S3MinioPrometheusScrapeConfig struct {
	MinioEndpoint  string
	MinioAccessKey string
	MinioSecretKey string
	UseSSL         bool
	MetricType     string
	Alias          string
	MetricsVersion string
	BearerToken    string
}

type S3MinioIdpLdap struct {
	MinioAdmin         *madmin.AdminClient
	ServerAddr         string
	LookupBindDN       string
	LookupBindPassword string
	UserDNSearchBaseDN string
	UserDNSearchFilter string
	GroupSearchBaseDN  string
	GroupSearchFilter  string
	TLSSkipVerify      bool
	ServerInsecure     bool
	StartTLS           bool
	Enable             bool
}

type S3MinioIdpTLS struct {
	MinioAdmin *madmin.AdminClient
	SkipVerify bool
	Comment    string
}

type S3MinioIdpPlugin struct {
	MinioAdmin *madmin.AdminClient
	URL        string
	AuthToken  string
	RolePolicy string
	RoleID     string
	Comment    string
}

type S3MinioIdpOpenId struct {
	MinioAdmin   *madmin.AdminClient
	Name         string
	ConfigURL    string
	ClientID     string
	ClientSecret string
	ClaimName    string
	ClaimPrefix  string
	Scopes       string
	RedirectURI  string
	DisplayName  string
	Comment      string
	RolePolicy   string
	Enable       bool
}

type S3MinioIncompleteUploadCleanup struct {
	MinioClient *minio.Client
	MinioBucket string
	MinioPrefix string
}

type S3MinioAuditWebhook struct {
	MinioAdmin    *madmin.AdminClient
	Name          string
	Endpoint      string
	AuthToken     string
	Enable        bool
	QueueSize     int
	BatchSize     int
	QueueDir      string
	MaxRetry      int
	RetryInterval string
	HTTPTimeout   string
	ClientCert    string
	ClientKey     string
}

type S3MinioServerConfigCompression struct {
	MinioAdmin      *madmin.AdminClient
	Enable          bool
	Extensions      []string
	MimeTypes       []string
	AllowEncryption bool
	Comment         string
}

type S3MinioIAMImport struct {
	MinioAdmin *madmin.AdminClient
	IAMData    string
}

type S3MinioBatchJob struct {
	MinioAdmin *madmin.AdminClient
	JobType    string
	JobYAML    string
}

type frameworkProviderModel struct {
	MinioServer           types.String `tfsdk:"minio_server"`
	MinioRegion           types.String `tfsdk:"minio_region"`
	MinioUser             types.String `tfsdk:"minio_user"`
	MinioPassword         types.String `tfsdk:"minio_password"`
	MinioAccessKey        types.String `tfsdk:"minio_access_key"`
	MinioSecretKey        types.String `tfsdk:"minio_secret_key"`
	MinioSessionToken     types.String `tfsdk:"minio_session_token"`
	MinioAPIVersion       types.String `tfsdk:"minio_api_version"`
	MinioSSL              types.Bool   `tfsdk:"minio_ssl"`
	MinioInsecure         types.Bool   `tfsdk:"minio_insecure"`
	MinioCACertFile       types.String `tfsdk:"minio_cacert_file"`
	MinioCertFile         types.String `tfsdk:"minio_cert_file"`
	MinioKeyFile          types.String `tfsdk:"minio_key_file"`
	MinioDebug            types.Bool   `tfsdk:"minio_debug"`
	SkipBucketTagging     types.Bool   `tfsdk:"skip_bucket_tagging"`
	S3CompatMode          types.Bool   `tfsdk:"s3_compat_mode"`
	MinioEdition          types.String `tfsdk:"minio_edition"`
	RequestTimeoutSeconds types.Int64  `tfsdk:"request_timeout_seconds"`
	MaxRetries            types.Int64  `tfsdk:"max_retries"`
	RetryDelayMs          types.Int64  `tfsdk:"retry_delay_ms"`
	AssumeRole            types.List   `tfsdk:"assume_role"`
	AssumeRoleWebIdentity types.List   `tfsdk:"assume_role_with_web_identity"`
}

type frameworkAssumeRoleModel struct {
	RoleARN         types.String `tfsdk:"role_arn"`
	SessionName     types.String `tfsdk:"session_name"`
	DurationSeconds types.Int64  `tfsdk:"duration_seconds"`
	Policy          types.String `tfsdk:"policy"`
	ExternalID      types.String `tfsdk:"external_id"`
}

type frameworkWebIdentityModel struct {
	WebIdentityToken     types.String `tfsdk:"web_identity_token"`
	WebIdentityTokenFile types.String `tfsdk:"web_identity_token_file"`
	DurationSeconds      types.Int64  `tfsdk:"duration_seconds"`
}

type stsCredentialsModel struct {
	RoleARN         types.String `tfsdk:"role_arn"`
	SessionName     types.String `tfsdk:"session_name"`
	DurationSeconds types.Int64  `tfsdk:"duration_seconds"`
	Policy          types.String `tfsdk:"policy"`
	ExternalID      types.String `tfsdk:"external_id"`
	AccessKey       types.String `tfsdk:"access_key"`
	SecretKey       types.String `tfsdk:"secret_key"`
	SessionToken    types.String `tfsdk:"session_token"`
	Expiration      types.String `tfsdk:"expiration"`
}

type stsRequest struct {
	RoleARN         string
	SessionName     string
	DurationSeconds int
	Policy          string
	ExternalID      string
}

type frameworkProvider struct{}

// serviceRestartAction is the minio_service_restart action. settleDelay and
// pollInterval are fields so the unit tests can run the wait without
// sleeping. See issue #1523.
type serviceRestartAction struct {
	config       *S3MinioConfig
	settleDelay  time.Duration
	pollInterval time.Duration
}

type serviceRestartActionModel struct {
	WaitForReady types.Bool   `tfsdk:"wait_for_ready"`
	Timeout      types.String `tfsdk:"timeout"`
}

type serviceControlAction struct {
	config    *S3MinioConfig
	operation string
}

type serviceControlActionModel struct {
	Timeout types.String `tfsdk:"timeout"`
}

type configRestoreAction struct {
	config *S3MinioConfig
}

type configRestoreActionModel struct {
	RestoreID types.String `tfsdk:"restore_id"`
	Timeout   types.String `tfsdk:"timeout"`
}

type bucketMetadataImportAction struct {
	config *S3MinioConfig
}

type bucketMetadataImportActionModel struct {
	Bucket   types.String `tfsdk:"bucket"`
	Metadata types.String `tfsdk:"metadata"`
	Timeout  types.String `tfsdk:"timeout"`
}

type abortIncompleteUploadsAction struct {
	config *S3MinioConfig
}

type abortIncompleteUploadsActionModel struct {
	Bucket types.String `tfsdk:"bucket"`
	Prefix types.String `tfsdk:"prefix"`
}

// poolRebalanceStartAction is the minio_pool_rebalance_start action.
// pollInterval is a field so the unit tests can follow a rebalance without
// sleeping. See issue #1523.
type poolRebalanceStartAction struct {
	config       *S3MinioConfig
	pollInterval time.Duration
}

type poolRebalanceStartActionModel struct {
	WaitForCompletion types.Bool   `tfsdk:"wait_for_completion"`
	Timeout           types.String `tfsdk:"timeout"`
}

// poolDecommissionStartAction is the minio_pool_decommission_start action.
// pollInterval is a field so the unit tests can follow a decommission
// without sleeping. See issue #1523.
type poolDecommissionStartAction struct {
	config       *S3MinioConfig
	pollInterval time.Duration
}

type poolDecommissionStartActionModel struct {
	Pool              types.String `tfsdk:"pool"`
	WaitForCompletion types.Bool   `tfsdk:"wait_for_completion"`
	Timeout           types.String `tfsdk:"timeout"`
}

// sdkListResource is a list resource for a managed resource implemented with
// the SDK. The framework serves it, so it borrows the resource's schemas and,
// for include_resource, its import and read. See issue #1523.
type sdkListResource struct {
	config            *S3MinioConfig
	typeName          string
	identityAttribute string
	description       string
	configAttributes  map[string]listschema.Attribute
	enumerate         sdkListEnumerator
}

// sdkListEnumerator returns the names of the objects a list block finds,
// which are the values of the resource's identity attribute.
type sdkListEnumerator func(ctx context.Context, client *S3MinioClient, req list.ListRequest, diags *fwdiag.Diagnostics) []string

type sdkListSchemas struct {
	resources  map[string]*tfprotov6.Schema
	identities map[string]*tfprotov6.ResourceIdentitySchema
	err        error
}

type s3BucketListConfigModel struct {
	Prefix types.String `tfsdk:"prefix"`
}

type iamPolicyListConfigModel struct {
	IncludeBuiltin types.Bool `tfsdk:"include_builtin"`
}

type iamServiceAccountListConfigModel struct {
	User types.String `tfsdk:"user"`
}

type stsCredentialsEphemeralResource struct {
	config *S3MinioConfig
}

type ConfigError struct {
	Field   string
	Message string
}

type ResourceError struct {
	Message  string
	Resource string
	Err      error
}

type ConditionKeyMap map[string]set.StringSet

type ConditionMap map[string]ConditionKeyMap

type IAMUserGroupMembershipConfig struct {
	MinioAdmin *madmin.AdminClient
	UserName   string
	Groups     []string
}

// notifyResourceConfig holds the type-specific configuration for a notification resource.
type notifyResourceConfig struct {
	subsystem  string // e.g., "notify_amqp", "notify_kafka"
	buildCfg   func(*schema.ResourceData, interface{}) string
	readFields func(map[string]string, *schema.ResourceData) diag.Diagnostics
	// keepStateOnMissingTarget keeps the resource in state when get-config-kv
	// answers "there is no target". Data sources set it: they have no prior
	// state, so a missing target means "restart not applied yet", never
	// "removed outside Terraform".
	keepStateOnMissingTarget bool
	// appliesWithoutRestart marks the subsystems MinIO applies at once
	// (logger_webhook, audit_kafka; audit_webhook has its own create). Only
	// for those does get-config-kv show a target right after set-config-kv
	// and drop it right after del-config-kv, so only for those can Create
	// reject a target that already exists. See issue #1438.
	appliesWithoutRestart bool
}

type jwtClaim struct {
	Subject   string `json:"sub"`
	Issuer    string `json:"iss"`
	ExpiresAt int64  `json:"exp,omitempty"`
}

type RetryConfig struct {
	MaxRetries  int
	MaxBackoff  time.Duration
	BackoffBase float64
}

type siteDiff struct {
	toAdd    []madmin.PeerSite
	toRemove []string
}

// MutexKV is a simple key/value store for arbitrary mutexes, used to serialize
// changes across collaborators that share knowledge of the keys they must
// serialize on.
type MutexKV struct {
	lock  sync.Mutex
	store map[string]*sync.Mutex
}

type S3MinioServerConfigBrowser struct {
	MinioAdmin            *madmin.AdminClient
	CspPolicy             string
	HstsSeconds           int
	HstsIncludeSubdomains bool
	HstsPreload           bool
	ReferrerPolicy        string
}

type S3MinioServerConfigILM struct {
	MinioAdmin        *madmin.AdminClient
	TransitionWorkers int
	ExpirationWorkers int
}

type S3MinioServerConfigBatch struct {
	MinioAdmin             *madmin.AdminClient
	ReplicationWorkersWait string
	KeyRotationWorkersWait string
	ExpirationWorkersWait  string
}

type S3MinioServerConfigDrive struct {
	MinioAdmin *madmin.AdminClient
	MaxTimeout string
}

type S3MinioServerConfigSite struct {
	MinioAdmin *madmin.AdminClient
	Name       string
	Region     string
	Comment    string
}

type S3MinioServerConfigPolicyPlugin struct {
	MinioAdmin  *madmin.AdminClient
	URL         string
	AuthToken   string
	EnableHTTP2 bool
	Comment     string
}
