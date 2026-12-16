package domain

// PathStatus is the result of checking a publish path (design §6.2, §10.2).
type PathStatus string

const (
	PathFree          PathStatus = "free"
	PathMine          PathStatus = "mine"
	PathTaken         PathStatus = "taken"
	PathAdminOverride PathStatus = "admin_override"
	PathFolder        PathStatus = "folder"
	PathUnderPage     PathStatus = "under_page"
	PathInvalid       PathStatus = "invalid"
)
