// Package types defines the shared domain types for the Maia agent system.
//
// All cross-package contracts live here.  Internal packages may define their
// own specialised types but any type that crosses a package boundary must be
// defined in or re-exported from this package to avoid circular imports.
package types

// Role enumerates the author of a message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)
