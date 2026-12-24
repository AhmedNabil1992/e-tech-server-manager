// Package deploy holds the files `gate setup` writes onto a server, so the image
// is all anyone needs to install the gate.
package deploy

import _ "embed"

//go:embed docker-compose.yml
var Compose []byte

//go:embed nginx.conf
var NginxConf []byte

//go:embed env.tmpl
var EnvTemplate string

// The agent's files, written by `mg-server-gate-agent setup`. nginx.conf is shared.

//go:embed agent/docker-compose.yml
var AgentCompose []byte

//go:embed agent/env.tmpl
var AgentEnvTemplate string
