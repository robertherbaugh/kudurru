package cli

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// A browser with DNS over HTTPS of its own goes past the agent and the system. The service
// does not look into the homes of users, so the command does, with the rights of whoever
// started it. It reads one setting and reports nothing else.

const maxSettings = 16 << 20

// chromium maps a name to its folder of settings, below the home folder.
var chromium = map[string][]struct{ name, path string }{
	"linux": {
		{"Chrome", ".config/google-chrome"}, {"Chromium", ".config/chromium"}, {"Chromium", "snap/chromium/common/chromium"},
		{"Edge", ".config/microsoft-edge"}, {"Brave", ".config/BraveSoftware/Brave-Browser"},
	},
	"windows": {
		{"Chrome", "AppData/Local/Google/Chrome/User Data"}, {"Chromium", "AppData/Local/Chromium/User Data"},
		{"Edge", "AppData/Local/Microsoft/Edge/User Data"}, {"Brave", "AppData/Local/BraveSoftware/Brave-Browser/User Data"},
	},
	"darwin": {
		{"Chrome", "Library/Application Support/Google/Chrome"}, {"Chromium", "Library/Application Support/Chromium"},
		{"Edge", "Library/Application Support/Microsoft Edge"}, {"Brave", "Library/Application Support/BraveSoftware/Brave-Browser"},
	},
}

var firefox = map[string][]string{
	"linux":   {".mozilla/firefox/*/prefs.js", ".config/mozilla/firefox/*/prefs.js", "snap/firefox/common/.mozilla/firefox/*/prefs.js"},
	"windows": {"AppData/Roaming/Mozilla/Firefox/Profiles/*/prefs.js"},
	"darwin":  {"Library/Application Support/Firefox/Profiles/*/prefs.js"},
}

// ownDNS finds modes 2 (first) and 3 (only) of Firefox; the others leave DNS to the system.
var ownDNS = regexp.MustCompile(`(?m)^user_pref\("network\.trr\.mode", [23]\);`)

// Browsers finds the browsers with a DNS server of their own in the home folders of the
// person. The status icon, which also runs with his rights, asks it too.
func Browsers(goos string, homes []string) []platform.Finding {
	var out []platform.Finding
	seen := map[string]bool{}
	add := func(name, fix string) {
		if !seen[name] {
			seen[name] = true
			out = append(out, platform.Finding{
				Code: platform.FindingBrowserDNS, Severity: platform.SeverityWarning, Program: name,
				Message: name + " uses a DNS server of its own, so its names do not go to your server.", Fix: fix,
			})
		}
	}
	for _, home := range homes {
		if home == "" {
			continue
		}
		for _, b := range chromium[goos] {
			var s struct {
				DNS struct {
					Mode string `json:"mode"`
				} `json:"dns_over_https"`
			}
			raw := settings(filepath.Join(home, filepath.FromSlash(b.path), "Local State"))
			if json.Unmarshal(raw, &s, jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true)) == nil && s.DNS.Mode == "secure" {
				add(b.name, "In "+b.name+", open the settings, look for \"Use secure DNS\" and turn it off, or choose the DNS of the system.")
			}
		}
		for _, pattern := range firefox[goos] {
			files, _ := filepath.Glob(filepath.Join(home, filepath.FromSlash(pattern)))
			for _, file := range files {
				if ownDNS.Match(bytes.ReplaceAll(settings(file), []byte("\r\n"), []byte("\n"))) {
					add("Firefox", "In Firefox, open the settings, look for \"DNS over HTTPS\" and choose \"Default Protection\" or \"Off\".")
				}
			}
		}
	}
	return out
}

// settings reads a file of a user, which may be anything. The command may run as root, so
// it opens only regular files.
func settings(path string) []byte {
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() > maxSettings {
		return nil
	}
	f, err := os.Open(path) //nolint:gosec // G304: a fixed name in the home of whoever started the command
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	b, _ := io.ReadAll(io.LimitReader(f, maxSettings))
	return b
}
