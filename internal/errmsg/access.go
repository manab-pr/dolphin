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
	UserDisabled = "user %s is disabled"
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
