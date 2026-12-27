package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

const icon = "../../branding/assets/favicon.ico"

// find walks the tables of a linked program and returns its resources by type and number.
func find(t *testing.T, file string) map[[2]uint32][]byte {
	t.Helper()
	f, err := pe.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	s := f.Section(".rsrc")
	if s == nil {
		t.Fatal("the program has no resources")
	}
	b, err := s.Data()
	if err != nil {
		t.Fatal(err)
	}
	// Windows looks here, not at the name of the section.
	directory := f.OptionalHeader.(*pe.OptionalHeader64).DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_RESOURCE]
	if directory.VirtualAddress != s.VirtualAddress || directory.Size == 0 {
		t.Fatalf("the directory of the program names %+v, the section is at %x", directory, s.VirtualAddress)
	}
	le := binary.LittleEndian
	type entry struct{ id, at uint32 }
	entries := func(at uint32) []entry {
		at &^= 0x80000000
		out := make([]entry, le.Uint16(b[at+14:]))
		for i := range out {
			e := b[at+16+8*uint32(i):] //nolint:gosec // G115: a few
			out[i] = entry{le.Uint32(e), le.Uint32(e[4:])}
		}
		return out
	}
	out := map[[2]uint32][]byte{}
	last := uint32(0)
	for _, kind := range entries(0) {
		if kind.id <= last {
			t.Error("the types are not in order")
		}
		last = kind.id
		for _, id := range entries(kind.at) {
			languages := entries(id.at)
			if len(languages) != 1 || languages[0].id != english {
				t.Errorf("languages of %d/%d: %+v", kind.id, id.id, languages)
			}
			d := b[languages[0].at:]
			at, size := le.Uint32(d)-s.VirtualAddress, le.Uint32(d[4:])
			out[[2]uint32{kind.id, id.id}] = b[at : at+size]
		}
	}
	return out
}

// TestLinked links a small program with the resources and reads them back out of it.
func TestLinked(t *testing.T) {
	ico, err := os.ReadFile(icon)
	if err != nil {
		t.Fatal(err)
	}
	for arch := range machines {
		t.Run(arch, func(t *testing.T) {
			root := t.TempDir()
			for _, p := range programs {
				if err := os.MkdirAll(filepath.Join(root, p.dir), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(root, "icon.ico"), ico, 0o600); err != nil { //nolint:gosec // G703: a folder of the test
				t.Fatal(err)
			}
			if err := run(root, "v1.2.3-rc.1", "icon.ico", arch, false); err != nil {
				t.Fatal(err)
			}
			for _, p := range programs {
				dir := filepath.Join(root, p.dir)
				for name, text := range map[string]string{"go.mod": "module x\n", "main.go": "package main\n\nfunc main() {}\n"} {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				cmd := exec.CommandContext(t.Context(), "go", "build", "-o", p.name, ".") //nolint:gosec // G204: a name of the test
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH="+arch, "CGO_ENABLED=0", "GOFLAGS=-p=2", "GOWORK=off")
				if b, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, b)
				}
				got := find(t, filepath.Join(dir, p.name))
				check(t, got, ico, p.name, p.about)
			}
			if err := run(root, "", "none", "", true); err != nil {
				t.Fatal(err)
			}
			if left, _ := filepath.Glob(filepath.Join(root, "ee/agent/cmd/*/*.syso")); left != nil {
				t.Errorf("left: %q", left)
			}
		})
	}
}

func check(t *testing.T, got map[[2]uint32][]byte, ico []byte, name, about string) {
	t.Helper()
	le := binary.LittleEndian
	n := int(le.Uint16(ico[4:]))
	if len(got) != n+3 {
		t.Errorf("%d resources", len(got))
	}
	group := got[[2]uint32{typeIconGroup, 1}]
	if len(group) != 6+14*n {
		t.Fatalf("the list of icons has %d bytes", len(group))
	}
	for i := range n {
		e, g := ico[6+16*i:], group[6+14*i:]
		id := uint32(le.Uint16(g[12:]))
		at, size := le.Uint32(e[12:]), le.Uint32(e[8:])
		if !bytes.Equal(got[[2]uint32{typeIcon, id}], ico[at:at+size]) || !bytes.Equal(e[:12], g[:12]) {
			t.Errorf("icon %d differs", i)
		}
	}
	d := xml.NewDecoder(bytes.NewReader(got[[2]uint32{typeManifest, 1}]))
	for {
		if _, err := d.Token(); err != nil {
			if err.Error() != "EOF" {
				t.Errorf("manifest: %v", err)
			}
			break
		}
	}
	v := got[[2]uint32{typeVersion, 1}]
	if len(v) == 0 || int(le.Uint16(v)) != len(v) {
		t.Fatalf("the version has %d bytes and says %d", len(v), le.Uint16(v))
	}
	fixed := v[bytes.Index(v, []byte{0xbd, 0x04, 0xef, 0xfe}):]
	if le.Uint32(fixed[8:]) != 1<<16|2 || le.Uint32(fixed[12:]) != 3<<16 {
		t.Errorf("version numbers %x", fixed[8:16])
	}
	u := make([]uint16, len(v)/2)
	for i := range u {
		u[i] = le.Uint16(v[2*i:])
	}
	text := string(utf16.Decode(u))
	for key, value := range map[string]string{
		"CompanyName": "Kudurru Security, LLC", "FileDescription": about, "FileVersion": "1.2.3-rc.1", "OriginalFilename": name, "ProductName": "Kudurru Agent", "ProductVersion": "1.2.3-rc.1",
	} {
		_, after, found := strings.Cut(text, key+"\x00")
		if !found || !strings.HasPrefix(strings.TrimLeft(after, "\x00"), value+"\x00") {
			t.Errorf("%s is not %q", key, value)
		}
	}
}

func TestRefused(t *testing.T) {
	for _, v := range []string{"", "1.2", "1.2.3.4", "1.2.x", "70000.1.1", "1.2.3 ", "1.2.3-\x00"} {
		if _, err := versionInfo(v, "a", "b"); err == nil {
			t.Errorf("version %q was accepted", v)
		}
	}
	good, err := os.ReadFile(icon)
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"nothing": nil, "a picture": []byte("\x89PNG\r\n\x1a\n"), "a short one": good[:20], "one cut off": good[:len(good)-1]} {
		if _, err := icons(b); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if err := run(t.TempDir(), "1.2.3", "none.ico", "", false); err == nil {
		t.Error("a missing icon was accepted")
	}
	if err := run(t.TempDir(), "1.2.3", icon, "386", false); err == nil {
		t.Error("another processor was accepted")
	}
}
