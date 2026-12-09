package errmsg

// Access: orgs, users, projects, members and tokens.
const (
	// ProjectNotFound: the project slug.
	ProjectNotFound = "project %q"
	// RoleRequired: the role, the project slug.
	RoleRequired = "this needs the %s role in project %q"
	// OrgExists: the org slug.
	OrgExists = "org %q already exists"
	// UserExists: the email.
	UserExists = "a user with email %q already exists"
	// ProjectExists: the project slug.
	ProjectExists = "project %q already exists"
	// NotAMember: the user id, the project slug.
	NotAMember = "user %s is not a member of project %q"
	// UserNotFound: the user id.
	UserNotFound = "user %s"
	// UserDisabled: the user id.
	UserDisabled    = "user %s is disabled"
	UserDisableSelf = "you cannot disable yourself; ask another org admin"
	// TokenNotFound: the token id.
	TokenNotFound         = "token %s"
	TokenForOtherUser     = "only an org admin can issue a token for another user"
	TokenLifetimeNegative = "token lifetime must not be negative"
	TokenProjectScope     = "a project-limited token can only issue tokens limited to the same project"
	OrgAdminOnly          = "this needs an org admin using a human token that is not limited to one project"
	HumanOnly             = "this needs a human token; agent tokens cannot do it"
	// TokenLifetimeDays: the maximum.
	TokenLifetimeDays = "expires_in_days must be between 0 and %d"
)

// Invites and login.
const (
	InviteInvalid = "this invite code is not valid, was already used or has expired; ask an admin for a new one"
	// InviteNameRequired: the email.
	InviteNameRequired = "%s is not a user yet, so the invite needs their name"
	// InviteProjectWithoutRole: the project slug.
	InviteProjectWithoutRole = "give the role the person gets in project %q"
	InviteRoleWithoutProject = "a role needs a project to apply to"
	// InviteCannotPromote: the email.
	InviteCannotPromote = "%s is already a user and not an org admin; an invite cannot make them one"
	// InviteLifetime: the maximum in days.
	InviteLifetime = "an invite must expire within %d days"
	// InviteNotFound: the invite id.
	InviteNotFound = "invite %s"
	// InviteUsed: the invite id.
	InviteUsed = "invite %s was already used"
	// InviteUserDisabled: the email.
	InviteUserDisabled = "%s is disabled"
)

// Sign-in codes.
const (
	SignInAgain       = "this needs a sign-in from the last hour: sign in again, then repeat it"
	SignInCodeInvalid = "this sign-in code is not valid, was already used or has expired; sign in again"
	SignInBusy        = "too many sign-ins are waiting; try again in a few minutes"
	SignInScoped      = "a token limited to one project cannot sign in elsewhere; use your own human token"
	// LoginCodeUnknown: the invite prefix, the sign-in prefix.
	LoginCodeUnknown = "that is neither an invite code (%s...) nor a sign-in code (%s...)"
)

// Single sign-on.
const (
	SSOOff = "this hub has no single sign-on; sign in with an invite code or dolphin web"
	// SSOOrgAmbiguous: the number of orgs.
	SSOOrgAmbiguous = "this hub has %d orgs, so single sign-on needs DOLPHIN_OIDC_ORG to say which one people join"
	// SSOOrgNotFound: the org slug.
	SSOOrgNotFound = "DOLPHIN_OIDC_ORG names org %q, which does not exist"
	SSONoEmail     = "the sign-on provider did not give an email address; ask your admin to include the email scope"
	// SSOEmailUnverified: the email.
	SSOEmailUnverified = "the sign-on provider has not verified %s, so it cannot sign you in"
	// SSONoAccount: the email.
	SSONoAccount = "%s has no account on this hub; ask an admin for an invite"
	SSONoSubject = "the sign-on provider did not say who you are; sign in again"
	// SSOIdentityChanged: the email.
	SSOIdentityChanged = "%s already signs in here as someone else at the sign-on provider; if the address now belongs to you, ask an org admin to run dolphin users unlink"
	// SSOUserDisabled: the email.
	SSOUserDisabled  = "%s is disabled"
	SSOFailed        = "the sign-on provider did not confirm who you are; sign in again"
	SSOStateMismatch = "this sign-in did not start in this browser, or took too long; sign in again"
	SSODeclined      = "the sign-on provider did not sign you in"
)

// The first admin, from DOLPHIN_BOOTSTRAP_* settings.
const (
	// FirstAdminMissing: the email, the org slug.
	FirstAdminMissing = "DOLPHIN_BOOTSTRAP_ADMIN_EMAIL is %s, who is not a user of org %q; fix the setting, or remove the DOLPHIN_BOOTSTRAP_* settings"
	// OrgNotFound: the org slug.
	OrgNotFound = "org %q"
	// OperatorInviteNoUser: the email, the org slug.
	OperatorInviteNoUser = "%s is not a user of org %q"
	// OperatorInviteNotAdmin: the email.
	OperatorInviteNotAdmin = "%s is disabled or not an org admin; invite an org admin instead"
	// FirstAdminUnusable: the email.
	FirstAdminUnusable = "DOLPHIN_BOOTSTRAP_ADMIN_EMAIL is %s, who is disabled or not an org admin; another org admin must invite people"
)
