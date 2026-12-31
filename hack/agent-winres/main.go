// Command agent-winres writes the resources of the Windows programs of the Kudurru Agent:
// the icon, the version that the explorer and the diagnosis of other programs show, and
// the manifest. The Go linker takes them from files named rsrc_windows_<arch>.syso beside
// the source. They are made by a release and never committed:

//	go run ./hack/agent-winres -version 1.2.3
//	go run ./hack/agent-winres -clean

// The files are written from the public description of the formats COFF and "Resource
// Directory Table" of Microsoft, with the standard library only.
package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"unicode/utf16"
)

const (
	publisher = "Kudurru Security, LLC"
	product   = "Kudurru Agent"
)

// programs are the folders of the main packages below the repository.
var programs = []struct{ dir, name, about string }{
	{"ee/agent/cmd/kudurru-agent", "kudurru-agent.exe", "Kudurru Agent"},
	{"ee/agent/cmd/kudurru-agent-tray", "kudurru-agent-tray.exe", "Kudurru Agent icon and window"},
}

// machine is a processor in COFF, with the kind of relocation for an address in the image.
type machine struct {
	id, relocation uint16
}

var machines = map[string]machine{"amd64": {0x8664, 3}, "arm64": {0xaa64, 2}}

func main() {
	root := flag.String("root", ".", "the repository")
	version := flag.String("version", "", "the version, such as 1.2.3")
	icon := flag.String("icon", "branding/assets/favicon.ico", "the icon, below the repository")
	arch := flag.String("arch", "", "only for this processor, amd64 or arm64")
	clean := flag.Bool("clean", false, "remove the files again")
	flag.Parse()
	if err := run(*root, *version, *icon, *arch, *clean); err != nil {
		fmt.Fprintln(os.Stderr, "agent-winres:", err)
		os.Exit(1)
	}
}

func run(root, version, icon, only string, clean bool) error {
	if _, known := machines[only]; only != "" && !known {
		return fmt.Errorf("the processor %q is not known", only)
	}
	var ico []byte
	if !clean {
		b, err := os.ReadFile(filepath.Join(root, icon)) //nolint:gosec // G304: a file of the repository
		if err != nil {
			return err
		}
		ico = b
	}
	for _, p := range programs {
		for arch, m := range machines {
			if only != "" && only != arch {
				continue
			}
			file := filepath.Join(root, p.dir, "rsrc_windows_"+arch+".syso")
			if clean {
				if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
				continue
			}
			list, err := resources(ico, version, p.name, p.about)
			if err != nil {
				return err
			}
			if err := os.WriteFile(file, object(m, list), 0o644); err != nil { //nolint:gosec // G306: a file of the build
				return err
			}
			fmt.Println(file)
		}
	}
	return nil
}

// The types of resources.
const (
	typeIcon      = 3
	typeIconGroup = 14
	typeVersion   = 16
	typeManifest  = 24
)

// english is the language of all resources: English, United States.
const english = 0x409

// resource is one of them. Windows finds it by type and number.
type resource struct {
	kind, id uint32
	data     []byte
}

func resources(ico []byte, version, name, about string) ([]resource, error) {
	out, err := icons(ico)
	if err != nil {
		return nil, err
	}
	v, err := versionInfo(version, name, about)
	if err != nil {
		return nil, err
	}
	return append(out, resource{typeVersion, 1, v}, resource{typeManifest, 1, []byte(manifest)}), nil
}

// icons takes an .ico file apart: each picture is a resource and one more lists them.
func icons(ico []byte) ([]resource, error) {
	bad := errors.New("the icon is no .ico file")
	le := binary.LittleEndian
	if len(ico) < 6 || le.Uint16(ico) != 0 || le.Uint16(ico[2:]) != 1 {
		return nil, bad
	}
	n := int(le.Uint16(ico[4:]))
	if n == 0 || len(ico) < 6+16*n {
		return nil, bad
	}
	group := slices.Clone(ico[:6])
	var out []resource
	for i := range n {
		e := ico[6+16*i:][:16]
		size, at := uint64(le.Uint32(e[8:])), uint64(le.Uint32(e[12:]))
		if size == 0 || at+size > uint64(len(ico)) {
			return nil, bad
		}
		id := uint32(i + 1) //nolint:gosec // G115: at most 65535
		out = append(out, resource{typeIcon, id, ico[at : at+size]})
		group = le.AppendUint16(append(group, e[:12]...), uint16(id)) //nolint:gosec // G115: at most 65535
	}
	return append(out, resource{typeIconGroup, 1, group}), nil
}

var versionPattern = regexp.MustCompile(`^v?(\d{1,5})\.(\d{1,5})\.(\d{1,5})(?:[-+][0-9A-Za-z.+-]{1,64})?$`)

// versionInfo makes the structure VS_VERSIONINFO.
func versionInfo(version, name, about string) ([]byte, error) {
	m := versionPattern.FindStringSubmatch(version)
	if m == nil {
		return nil, fmt.Errorf("%q is no version such as 1.2.3", version)
	}
	var parts [3]uint32
	for i := range parts {
		n, err := strconv.ParseUint(m[i+1], 10, 16)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", version, err)
		}
		parts[i] = uint32(n)
	}
	if version[0] == 'v' {
		version = version[1:]
	}
	high, low := parts[0]<<16|parts[1], parts[2]<<16
	fixed := binaryOf([]uint32{0xfeef04bd, 0x10000, high, low, high, low, 0x3f, 0, 0x40004, 1, 0, 0, 0})
	var texts []byte
	for _, s := range [][2]string{
		{"CompanyName", publisher}, {"FileDescription", about}, {"FileVersion", version}, {"InternalName", name},
		{"OriginalFilename", name}, {"ProductName", product}, {"ProductVersion", version},
	} {
		value := wide(s[1])
		texts = append(pad(texts), block(s[0], true, len(value)/2, value, nil)...)
	}
	const languageAndCodePage = "040904b0"
	table := block(languageAndCodePage, true, 0, nil, texts)
	children := block("StringFileInfo", true, 0, nil, table)
	children = append(pad(children), block("VarFileInfo", true, 0, nil, block("Translation", false, 4, binaryOf([]uint16{english, 0x4b0}), nil))...)
	return block("VS_VERSION_INFO", false, len(fixed), fixed, children), nil
}

// block is the form of every part of VS_VERSIONINFO: length, length of the value, whether
// it is text, the name, the value and more blocks.
func block(name string, text bool, valueLength int, value, children []byte) []byte {
	kind := uint16(0)
	if text {
		kind = 1
	}
	out := binaryOf([]uint16{0, uint16(valueLength), kind}) //nolint:gosec // G115: short texts
	out = append(pad(append(out, wide(name)...)), value...)
	if children != nil {
		out = append(pad(out), children...)
	}
	binary.LittleEndian.PutUint16(out, uint16(len(out))) //nolint:gosec // G115: short texts
	return out
}

func binaryOf(v any) []byte {
	b, err := binary.Append(nil, binary.LittleEndian, v)
	if err != nil {
		panic(err) // only for types without a fixed size
	}
	return b
}

func pad(b []byte) []byte {
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

func wide(s string) []byte { return binaryOf(append(utf16.Encode([]rune(s)), 0)) }

// manifest: no other rights than those of whoever starts the program, sharp on every
// screen, and message boxes in the present style.
const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security><requestedPrivileges><requestedExecutionLevel level="asInvoker" uiAccess="false"/></requestedPrivileges></security>
  </trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application><supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/></application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2</dpiAwareness>
      <longPathAware xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">true</longPathAware>
    </windowsSettings>
  </application>
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
</assembly>
`

// object makes a COFF object file with the section .rsrc: a tree of tables by type, number
// and language, then a description of each resource, then the resources. The linker adds
// the address of the section to the descriptions, which the relocations point out.
func object(m machine, list []resource) []byte {
	le := binary.LittleEndian
	list = slices.Clone(list)
	slices.SortFunc(list, func(a, b resource) int { return int(a.kind<<16|a.id) - int(b.kind<<16|b.id) })
	var kinds []uint32
	for _, r := range list {
		if !slices.Contains(kinds, r.kind) {
			kinds = append(kinds, r.kind)
		}
	}
	const tableSize, entrySize, describeSize, isTable = 16, 8, 16, 0x80000000
	table := func(entries int) []byte {
		return le.AppendUint16(make([]byte, tableSize-2), uint16(entries)) //nolint:gosec // G115: a few
	}
	second := tableSize + entrySize*len(kinds)
	third := second + tableSize*len(kinds) + entrySize*len(list)
	describe := third + (tableSize+entrySize)*len(list)
	data := describe + describeSize*len(list)

	first := table(len(kinds))
	var seconds, thirds, descriptions, contents []byte
	var relocations []uint32
	n := 0
	for _, k := range kinds {
		first = le.AppendUint32(le.AppendUint32(first, k), isTable|uint32(second+len(seconds))) //nolint:gosec // G115: a small file
		same := slices.DeleteFunc(slices.Clone(list), func(r resource) bool { return r.kind != k })
		seconds = append(seconds, table(len(same))...)
		for _, r := range same {
			seconds = le.AppendUint32(le.AppendUint32(seconds, r.id), isTable|uint32(third+len(thirds))) //nolint:gosec // G115: a small file
			thirds = append(thirds, table(1)...)
			thirds = le.AppendUint32(le.AppendUint32(thirds, english), uint32(describe+n*describeSize))                         //nolint:gosec // G115: a small file
			relocations = append(relocations, uint32(describe+n*describeSize))                                                  //nolint:gosec // G115: a small file
			descriptions = append(descriptions, binaryOf([]uint32{uint32(data + len(contents)), uint32(len(r.data)), 0, 0})...) //nolint:gosec // G115: a small file
			contents = append(contents, r.data...)
			for len(contents)%8 != 0 {
				contents = append(contents, 0)
			}
			n++
		}
	}
	section := slices.Concat(first, seconds, thirds, descriptions, contents)

	const headerSize, sectionHeaderSize = 20, 40
	at := headerSize + sectionHeaderSize
	var out bytes.Buffer
	put := func(v ...any) {
		for _, x := range v {
			out.Write(binaryOf(x))
		}
	}
	name := [8]byte{'.', 'r', 's', 'r', 'c'}
	const readableData = 0x40000040
	symbols := at + len(section) + 10*len(relocations)
	put(m.id, uint16(1), uint32(0), uint32(symbols), uint32(1), uint16(0), uint16(0))                                                                                //nolint:gosec // G115: a small file
	put(name, uint32(0), uint32(0), uint32(len(section)), uint32(at), uint32(at+len(section)), uint32(0), uint16(len(relocations)), uint16(0), uint32(readableData)) //nolint:gosec // G115: a small file
	put(section)
	for _, r := range relocations {
		put(r, uint32(0), m.relocation)
	}
	const local = 3
	put(name, uint32(0), uint16(1), uint16(0), uint8(local), uint8(0)) // the symbol that they are relative to
	put(uint32(4))                                                     // no longer names
	return out.Bytes()
}
