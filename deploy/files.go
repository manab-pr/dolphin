// Package deploy holds the files of a hub deployment, so that
// "dolphin hub init" can write them on a server without a copy of the
// repository.
package deploy

import "embed"

// Files are the deployment's files, by their path in the deployment
// directory.
//
//go:embed docker-compose.yml Caddyfile backup.sh restore.sh mem0/init-db.sh
var Files embed.FS
