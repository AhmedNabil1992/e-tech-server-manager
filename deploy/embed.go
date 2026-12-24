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
