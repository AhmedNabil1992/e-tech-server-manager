package nginx

import (
	"fmt"
	"strings"
	"testing"

	"servergate/internal/docker"
)

func container(mode string, eps map[string]docker.Endpoint) *docker.ContainerJSON {
	c := &docker.ContainerJSON{}
	c.HostConfig.NetworkMode = mode
	c.NetworkSettings.Networks = eps
	return c
}

func TestProxyAddrs(t *testing.T) {
	ng := container("mg-server-gate", map[string]docker.Endpoint{
		"mg-server-gate": {IPAddress: "172.18.0.3", Gateway: "172.18.0.1", IPv6: "fd00::3"},
		"app_default":    {IPAddress: "172.20.0.4", Gateway: "172.20.0.1"},
		"weird":          {IPAddress: "fe80::1%eth0"},
	})
	got := fmt.Sprint(proxyAddrs(ng, nil))
	for _, want := range []string{"172.18.0.3", "172.20.0.4", "fd00::3"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s missing from %s", want, got)
		}
	}
	for _, not := range []string{"172.18.0.1", "172.20.0.1", "fe80"} {
		if strings.Contains(got, not) {
			t.Errorf("%s trusted: %s", not, got)
		}
	}

	// nginx with host networking reaches the gate from its network's gateway.
	host := container("host", map[string]docker.Endpoint{"host": {}})
	self := container("mg-server-gate", map[string]docker.Endpoint{"mg-server-gate": {IPAddress: "172.18.0.2", Gateway: "172.18.0.1"}})
	if got := fmt.Sprint(proxyAddrs(host, self)); got != "[172.18.0.1]" {
		t.Fatalf("host networking: %s", got)
	}
}

