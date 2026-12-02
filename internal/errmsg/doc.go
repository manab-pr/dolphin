// Package errmsg is the catalogue of every message the hub and its command
// line tools show when something goes wrong.
//
// Messages are grouped by the area that raises them, one file per area. A
// message with verbs is a format string for fmt; its comment names the
// arguments in order. Keeping them here means wording is reviewed in one
// place and stays consistent between the REST API, MCP and the CLI.
//
// Not here: the short context added when an error is passed up, as in
// fmt.Errorf("read document: %w", err). That text describes the code at the
// call site and is kept next to it.
//
// This package imports nothing, so every layer may use it.
package errmsg
