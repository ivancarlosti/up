// Package i18n exposes the stable error codes returned by the HTTP API.
//
// Up never translates messages on the server: every error response contains a
// machine readable "code" (plus a developer oriented "detail"), and the Vue
// frontend translates the code with vue-i18n. That keeps a single source of
// truth for every shipped language (en-US, pt-BR, es-MX, fr-FR, zh-CN, hi-IN,
// ar-SA).
package i18n

// Error codes. Every code has a matching key in web/src/locales/*.json under
// the "errors" namespace.
const (
	// Generic
	CodeInternal       = "ERR_INTERNAL"
	CodeValidation     = "ERR_VALIDATION"
	CodeInvalidPayload = "ERR_INVALID_PAYLOAD"
	CodeNotFound       = "ERR_NOT_FOUND"
	CodeAlreadyExists  = "ERR_ALREADY_EXISTS"
	CodeDatabase       = "ERR_DATABASE"
	CodeForbidden      = "ERR_FORBIDDEN"
	CodeRateLimited    = "ERR_RATE_LIMITED"
	CodeNotFoundRoute  = "ERR_ROUTE_NOT_FOUND"

	// Boot and database availability. The process listens and serves the SPA
	// before the database is reachable, so the browser is told what it is
	// waiting for instead of showing a connection error (see internal/boot).
	CodeBootStarting        = "ERR_BOOT_STARTING"
	CodeBootFailed          = "ERR_BOOT_FAILED"
	CodeDatabaseUnreachable = "ERR_DB_UNREACHABLE"
	CodeDatabaseCredentials = "ERR_DB_CREDENTIALS"
	CodeDatabaseMissing     = "ERR_DB_MISSING"
	CodeDatabaseMigration   = "ERR_DB_MIGRATION_FAILED"

	// Authentication
	CodeAuthRequired         = "ERR_AUTH_REQUIRED"
	CodeAuthInvalid          = "ERR_AUTH_INVALID_CREDENTIALS"
	CodeAuthRateLimited      = "ERR_AUTH_RATE_LIMITED"
	CodeAuthDomainNotAllowed = "ERR_AUTH_DOMAIN_NOT_ALLOWED"
	CodeAuthCaptchaFailed    = "ERR_RECAPTCHA_FAILED"
	CodeAuthCaptchaMissing   = "ERR_RECAPTCHA_MISSING"
	CodeAuthStateInvalid     = "ERR_AUTH_STATE_INVALID"
	CodeAuthProviderError    = "ERR_AUTH_PROVIDER_ERROR"
	CodeAuthMethodDisabled   = "ERR_AUTH_METHOD_DISABLED"

	// Monitors
	CodeMonitorNotFound    = "ERR_MONITOR_NOT_FOUND"
	CodeMonitorTypeInvalid = "ERR_MONITOR_TYPE_INVALID"
	CodeMonitorConfig      = "ERR_MONITOR_CONFIG_INVALID"

	// Monitor groups
	CodeMonitorGroupNotFound = "ERR_MONITOR_GROUP_NOT_FOUND"
	CodeMonitorGroupInvalid  = "ERR_MONITOR_GROUP_INVALID"

	// Monitor templates and the bulk importer
	CodeMonitorTemplateNotFound = "ERR_MONITOR_TEMPLATE_NOT_FOUND"
	CodeMonitorTemplateInvalid  = "ERR_MONITOR_TEMPLATE_INVALID"
	CodeMonitorBulkInvalid      = "ERR_MONITOR_BULK_INVALID"

	// TLS certificates
	CodeMonitorCert = "ERR_MONITOR_CERT_INVALID"

	// Domain expiration
	CodeMonitorDomain = "ERR_MONITOR_DOMAIN_INVALID"

	// Lighthouse web performance
	CodeMonitorLighthouse = "ERR_MONITOR_LIGHTHOUSE_INVALID"

	// Notifications
	CodeNotificationNotFound = "ERR_NOTIFICATION_NOT_FOUND"
	CodeNotificationConfig   = "ERR_NOTIFICATION_CONFIG_INVALID"
	CodeNotificationSend     = "ERR_NOTIFICATION_SEND_FAILED"

	// Cluster
	CodeClusterDisabled    = "ERR_CLUSTER_DISABLED"
	CodeClusterKeyInvalid  = "ERR_CLUSTER_KEY_INVALID"
	CodeClusterJoinFailed  = "ERR_CLUSTER_JOIN_FAILED"
	CodeClusterPrimarySelf = "ERR_CLUSTER_PRIMARY_IS_SELF"
	// CodeClusterPrimaryDerived refuses an explicit primary in federated mode, where
	// the leader is derived from each node's own view instead of nodes.is_primary.
	CodeClusterPrimaryDerived = "ERR_CLUSTER_PRIMARY_DERIVED"
	CodeClusterStrategy       = "ERR_CLUSTER_STRATEGY_INVALID"

	// Security
	CodeIPBlocked     = "ERR_IP_BLOCKED"
	CodeIPRuleInvalid = "ERR_IP_RULE_INVALID"
	CodeTokenRequired = "ERR_TOKEN_REQUIRED"
	CodeTokenInvalid  = "ERR_TOKEN_INVALID"
	CodeTokenExpired  = "ERR_TOKEN_EXPIRED"
	CodeTokenScope    = "ERR_TOKEN_SCOPE_INSUFFICIENT"

	// Hardware monitoring (systems and their agents)
	CodeSystemNotFound  = "ERR_SYSTEM_NOT_FOUND"
	CodeSystemNameTaken = "ERR_SYSTEM_NAME_TAKEN"
	CodeSystemAgentAuth = "ERR_SYSTEM_AGENT_AUTH"
	CodeSystemAgentBusy = "ERR_SYSTEM_AGENT_BUSY"

	// Status pages
	CodeStatusPageNotFound = "ERR_STATUS_PAGE_NOT_FOUND"
	CodeStatusPageHidden   = "ERR_STATUS_PAGE_NOT_PUBLIC"
	CodeSlugTaken          = "ERR_STATUS_PAGE_SLUG_TAKEN"
	// Status page e-mail subscriptions
	CodeSubscriptionDisabled   = "ERR_SUBSCRIPTION_DISABLED"
	CodeSubscriptionToken      = "ERR_SUBSCRIPTION_TOKEN_INVALID"
	CodeSubscriptionEmail      = "ERR_SUBSCRIPTION_EMAIL_INVALID"
	CodeSubscriptionSendFailed = "ERR_SUBSCRIPTION_SEND_FAILED"
)

// AllCodes lists every code, which keeps the locale files in sync: the parity
// between this list and the "errors" namespace of web/src/locales/*.json is
// checked by web/scripts/i18n-check.mjs (npm run check:i18n).
func AllCodes() []string {
	return []string{
		CodeInternal, CodeValidation, CodeInvalidPayload, CodeNotFound, CodeAlreadyExists,
		CodeDatabase, CodeForbidden, CodeRateLimited, CodeNotFoundRoute,
		CodeBootStarting, CodeBootFailed, CodeDatabaseUnreachable, CodeDatabaseCredentials,
		CodeDatabaseMissing, CodeDatabaseMigration,
		CodeAuthRequired, CodeAuthInvalid, CodeAuthRateLimited, CodeAuthDomainNotAllowed,
		CodeAuthCaptchaFailed, CodeAuthCaptchaMissing, CodeAuthStateInvalid, CodeAuthProviderError,
		CodeAuthMethodDisabled,
		CodeMonitorNotFound, CodeMonitorTypeInvalid, CodeMonitorConfig,
		CodeMonitorGroupNotFound, CodeMonitorGroupInvalid,
		CodeMonitorTemplateNotFound, CodeMonitorTemplateInvalid, CodeMonitorBulkInvalid,
		CodeMonitorCert, CodeMonitorDomain,
		CodeMonitorLighthouse,
		CodeNotificationNotFound, CodeNotificationConfig, CodeNotificationSend,
		CodeClusterDisabled, CodeClusterKeyInvalid, CodeClusterJoinFailed, CodeClusterPrimarySelf,
		CodeClusterPrimaryDerived, CodeClusterStrategy,
		CodeIPBlocked, CodeIPRuleInvalid, CodeTokenRequired, CodeTokenInvalid, CodeTokenExpired,
		CodeTokenScope,
		CodeSystemNotFound, CodeSystemNameTaken, CodeSystemAgentAuth, CodeSystemAgentBusy,
		CodeStatusPageNotFound, CodeStatusPageHidden, CodeSlugTaken,
		CodeSubscriptionDisabled, CodeSubscriptionToken, CodeSubscriptionEmail,
		CodeSubscriptionSendFailed,
	}
}
