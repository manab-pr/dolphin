package errmsg

// Categories. Every error a caller may see wraps one of these.
const (
	NotFound        = "not found"
	Conflict        = "conflict"
	Invalid         = "invalid"
	Unauthenticated = "unauthenticated"
	Forbidden       = "forbidden"
	Internal        = "internal error"
)

// Validation of values, raised by the domain.
const (
	// InvalidID: the raw value.
	InvalidID = "%q is not a valid id"
	// InvalidSlug: the raw value.
	InvalidSlug = "slug %q must be 1-63 characters of a-z, 0-9 or '-', and must not start with '-'"
	// InvalidEmail: the raw value.
	InvalidEmail = "%q is not a valid email address"
	// FieldEmpty: the field name.
	FieldEmpty = "%s must not be empty"
	// FieldTooLongChars: the field name.
	FieldTooLongChars = "%s must be at most 200 characters"
	// FieldTooLongBytes: the field name, the limit.
	FieldTooLongBytes = "%s must be at most %d bytes"
	// FieldNotUTF8: the field name.
	FieldNotUTF8 = "%s must be valid UTF-8"
	// FieldControlChar: the field name, the character.
	FieldControlChar = "%s must not contain the control character %U; only tabs and line breaks are allowed"
	// NameControlChar: the field name, the character.
	NameControlChar = "%s must be one line without control characters, but contains %U"
	// NameAngleBracket: the field name.
	NameAngleBracket  = "%s must not contain < or >"
	InvalidTokenKind  = "token kind must be agent or human"
	InvalidRole       = "role must be one of reader, contributor, approver, admin"
	InvalidDocType    = "type must be one of architecture, decision, convention, runbook, reference"
	InvalidAction     = "action must be create, update or delete"
	InvalidProposal   = "status must be pending, approved, rejected or withdrawn"
	InvalidNoteStatus = "status must be active, dismissed or promoted"
	// PathLength: the limit.
	PathLength = "path must be 1-%d characters"
	// PathNotMarkdown: the path.
	PathNotMarkdown = "path %q must end in .md"
	// PathTooDeep: the path, the limit.
	PathTooDeep = "path %q is nested more than %d levels"
	// PathBadPart: the path.
	PathBadPart = "path %q is not allowed: each part must be lower-case letters, digits, '.', '_' or '-', and must not start with '.'"
	// InvalidTag: the tag.
	InvalidTag = "tag %q must be 1-63 characters of a-z, 0-9 or '-'"
	// CodePathInvalid: the length limit, the path.
	CodePathInvalid = "a code path is a file, directory or pattern below the root of a repository, of at most %d characters, got %q"
	// TooManyCodePaths: the limit.
	TooManyCodePaths = "at most %d code paths are allowed"
	// TooManyTags: the limit.
	TooManyTags    = "at most %d tags are allowed"
	TitleMultiline = "title must be a single line"
	// SecretFound: what the text is, the kind of secret, the line.
	SecretFound = "the %s looks as if it holds %s on line %d; a secret must not be stored here, where every agent of the project reads it: take it out and send again"
	// SecretsFound: what the text is, the kind of the first, its line, how many more.
	SecretsFound = "the %s looks as if it holds %s on line %d, and %d more of the kind on other lines; secrets must not be stored here, where every agent of the project reads them: take them out and send again"
	// ReviewByInvalid: the raw value.
	ReviewByInvalid = "review by must be a day as YYYY-MM-DD, or \"none\" to remove it, got %q"
	// OwnerInvalid: the limit.
	OwnerInvalid = "owner must be a single line of at most %d characters"
	// LimitNegative is shared by every list and search.
	LimitNegative = "limit must not be negative"
)
