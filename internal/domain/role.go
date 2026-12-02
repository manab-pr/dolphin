package domain

import "github.com/manab-pr/dolphin/internal/errmsg"

// Role is what a user may do within one project. Roles are ordered: each
// role includes everything the roles before it allow.
type Role string

const (
	RoleReader      Role = "reader"      // read approved knowledge and notes
	RoleContributor Role = "contributor" // also add notes and propose changes
	RoleApprover    Role = "approver"    // also approve or reject proposals
	RoleAdmin       Role = "admin"       // also manage the project's members
)

var roleRank = map[Role]int{
	RoleReader:      1,
	RoleContributor: 2,
	RoleApprover:    3,
	RoleAdmin:       4,
}

// ParseRole validates a role name.
func ParseRole(s string) (Role, error) {
	r := Role(s)
	if _, ok := roleRank[r]; !ok {
		return "", Invalidf(errmsg.InvalidRole)
	}
	return r, nil
}

// Allows reports whether a holder of r may do what needs the required role.
func (r Role) Allows(required Role) bool {
	have, ok := roleRank[r]
	need, known := roleRank[required]
	return ok && known && have >= need
}
