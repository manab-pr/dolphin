package errmsg

// The MCP server, as agents see it.
const (
	MCPInternal     = "internal error; the hub's logs have the details"
	TokenNoProjects = "this token has no projects"
	// ProjectRequired: the project slugs to choose from.
	ProjectRequired = "project is required; choose one of: %s"
)
