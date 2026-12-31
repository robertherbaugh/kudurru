package deploy_test

import (
	"net"
	"regexp"
	"slices"
	"strings"
	"testing"

	yamlv3 "go.yaml.in/yaml/v3"

	"github.com/robertherbaugh/kudurru/internal/config"
)

// TestDevicesPort keeps the images and the bridged Compose files on the default port of
// listeners.devices (dev-docs/device-agent.md 7.1). The images name it. The Compose files
// hold the line as a comment: with it, a host where another program has the port could not
// start the container, and an update of the file would end the DNS of a network. The ha
// directories use the host network, which publishes nothing.
func TestDevicesPort(t *testing.T) {
	cfg, err := config.Load("", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(cfg.Listeners.Devices.Address)
	if err != nil {
		t.Fatal(err)
	}
	expose := regexp.MustCompile(`(?m)^EXPOSE (.+)$`)
	for file, stages := range map[string]int{"Dockerfile": 2, "images/hostnetwork/Dockerfile": 1} {
		lines := expose.FindAllStringSubmatch(string(readRepoFile(t, file)), -1)
		if len(lines) != stages {
			t.Errorf("%s has %d EXPOSE lines, want %d", file, len(lines), stages)
		}
		for _, l := range lines {
			for _, want := range []string{port + "/tcp", port + "/udp"} {
				if !slices.Contains(strings.Fields(l[1]), want) {
					t.Errorf("%s: EXPOSE %s lacks %s", file, l[1], want)
				}
			}
		}
	}
	for file, service := range map[string]string{
		"deploy/compose/single/docker-compose.yml":      "kudurru",
		"deploy/compose/single-edge/docker-compose.yml": "dnsdist", // owns the network namespace
	} {
		var doc map[string]any
		if err := yamlv3.Unmarshal(readRepoFile(t, file), &doc); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		published := list(dig(doc, "services", service, "ports"))
		if len(published) == 0 {
			t.Errorf("%s: service %s publishes no port", file, service)
		}
		for _, p := range published {
			if s, _ := p.(string); strings.HasPrefix(s, port+":") {
				t.Errorf("%s: service %s publishes %s for everybody", file, service, s)
			}
		}
		if want := "\n      # - \"" + port + ":" + port + "/tcp\"\n"; !strings.Contains(string(readRepoFile(t, file)), want) {
			t.Errorf("%s lacks the line %q", file, strings.TrimSpace(want))
		}
	}
}
