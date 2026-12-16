package domain

// Role is a user's authorization role.
type Role string

const (
	RoleAdmin Role = "admin"
	RoleUser  Role = "user"
)

// Source records which entry point an action came from (for audit).
type Source string

const (
	SourceWeb Source = "web"
	SourceAPI Source = "api"
	SourceCLI Source = "cli"
)

// Actor is the authenticated caller passed to services. Services re-check
// role and account state under the write lock; they never trust it blindly.
type Actor struct {
	UserID int64
	Role   Role
	Source Source
}
