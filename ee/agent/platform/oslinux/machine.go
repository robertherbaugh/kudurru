package oslinux

import (
	"errors"
	"strings"
)

// machineID reads the content of /etc/machine-id: 32 hexadecimal digits.
func machineID(content string) (string, error) {
	id := strings.ToLower(strings.TrimSpace(content))
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" || strings.Trim(id, "0") == "" {
		return "", errors.New("/etc/machine-id has no ID; systemd-machine-id-setup makes one")
	}
	return id, nil
}

const maxVersion = 64

// osVersion makes "debian 13" of an os-release file.
func osVersion(release string) string {
	values := map[string]string{}
	for line := range strings.Lines(release) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok {
			values[key] = strings.Trim(value, `"'`)
		}
	}
	v := strings.TrimSpace(values["ID"] + " " + values["VERSION_ID"])
	v = strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return -1
		}
		return r
	}, v)
	if v = strings.TrimSpace(v[:min(len(v), maxVersion)]); v == "" {
		return "linux"
	}
	return v
}
