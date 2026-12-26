package mdm_test

import (
	"encoding/json"
	"encoding/xml"
	"io/fs"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/robertherbaugh/kudurru/ee/agent/store"
)

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name) //nolint:gosec // G304: a file of this folder
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// keys are the settings that the agent reads, by the name in JSON, with their Go kind.
func keys() map[string]reflect.Kind {
	out, typ := map[string]reflect.Kind{}, reflect.TypeFor[store.Managed]()
	for i := range typ.NumField() {
		f := typ.Field(i)
		kind := f.Type
		if kind.Kind() == reflect.Pointer {
			kind = kind.Elem()
		}
		out[f.Tag.Get("json")] = kind.Kind()
	}
	return out
}

type policy struct {
	Name         string `xml:"name,attr"`
	Class        string `xml:"class,attr"`
	Display      string `xml:"displayName,attr"`
	Explain      string `xml:"explainText,attr"`
	Presentation string `xml:"presentation,attr"`
	Key          string `xml:"key,attr"`
	Value        string `xml:"valueName,attr"`
	Parent       ref    `xml:"parentCategory"`
	Supported    ref    `xml:"supportedOn"`
	On           *value `xml:"enabledValue"`
	Off          *value `xml:"disabledValue"`
	Elements     struct {
		Text    []element `xml:"text"`
		Decimal []element `xml:"decimal"`
		Enum    []element `xml:"enum"`
	} `xml:"elements"`
}

type ref struct {
	Ref string `xml:"ref,attr"`
}

type value struct {
	Decimal struct {
		Value string `xml:"value,attr"`
	} `xml:"decimal"`
	Text string `xml:"string"`
}

type element struct {
	ID    string `xml:"id,attr"`
	Value string `xml:"valueName,attr"`
	Max   string `xml:"maxValue,attr"`
	Items []struct {
		Display string `xml:"displayName,attr"`
		Value   value  `xml:"value"`
	} `xml:"item"`
}

// TestTemplates: the administrative template offers exactly the settings that the agent
// reads, under the key where it reads them, and every text exists.
func TestTemplates(t *testing.T) {
	var admx struct {
		Definitions []struct {
			Name    string `xml:"name,attr"`
			Display string `xml:"displayName,attr"`
		} `xml:"supportedOn>definitions>definition"`
		Categories []struct {
			Name    string `xml:"name,attr"`
			Display string `xml:"displayName,attr"`
		} `xml:"categories>category"`
		Policies []policy `xml:"policies>policy"`
	}
	var adml struct {
		Strings []struct {
			ID   string `xml:"id,attr"`
			Text string `xml:",chardata"`
		} `xml:"resources>stringTable>string"`
		Presentations []struct {
			ID     string `xml:"id,attr"`
			Fields []struct {
				Ref string `xml:"refId,attr"`
			} `xml:",any"`
		} `xml:"resources>presentationTable>presentation"`
	}
	source := read(t, "windows/KudurruAgent.admx")
	for text, into := range map[string]any{source: &admx, read(t, "windows/en-US/KudurruAgent.adml"): &adml} {
		if err := xml.Unmarshal([]byte(text), into); err != nil {
			t.Fatal(err)
		}
	}
	reader, err := os.ReadFile("../../store/managed_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	key := regexp.MustCompile("policyKey = `(.*)`").FindSubmatch(reader)
	if key == nil {
		t.Fatal("the key of the agent was not found")
	}

	used, have := map[string]bool{}, map[string]bool{}
	for _, s := range adml.Strings {
		if strings.TrimSpace(s.Text) == "" || have["string."+s.ID] {
			t.Errorf("the text %s is empty or there twice", s.ID)
		}
		have["string."+s.ID] = true
	}
	fields := map[string][]string{}
	for _, p := range adml.Presentations {
		have["presentation."+p.ID] = true
		for _, f := range p.Fields {
			fields["$(presentation."+p.ID+")"] = append(fields["$(presentation."+p.ID+")"], f.Ref)
		}
	}
	for _, m := range regexp.MustCompile(`\$\(([^)]*)\)`).FindAllStringSubmatch(source, -1) {
		if used[m[1]] = true; !have[m[1]] {
			t.Errorf("the text %s is missing", m[1])
		}
	}
	for name := range have {
		if !used[name] {
			t.Errorf("the text %s is not used", name)
		}
	}

	want := keys()
	for _, p := range admx.Policies {
		if p.Class != "Machine" || p.Key != string(key[1]) || len(admx.Categories) != 1 || p.Parent.Ref != admx.Categories[0].Name || len(admx.Definitions) != 1 || p.Supported.Ref != admx.Definitions[0].Name || p.Display == "" || p.Explain == "" {
			t.Errorf("%s: %+v", p.Name, p)
		}
		var values, ids []string
		switch want[p.Name] {
		case reflect.Bool:
			if p.On == nil || p.Off == nil || p.On.Decimal.Value != "1" || p.Off.Decimal.Value != "0" {
				t.Errorf("%s has other values than 1 and 0", p.Name)
			}
			values = append(values, p.Value)
		case reflect.Int:
			for _, e := range p.Elements.Decimal {
				if values, ids = append(values, e.Value), append(ids, e.ID); e.Max != "1440" {
					t.Errorf("%s allows %s, the agent a day", p.Name, e.Max)
				}
			}
		case reflect.String:
			for _, e := range slices.Concat(p.Elements.Text, p.Elements.Enum) {
				values, ids = append(values, e.Value), append(ids, e.ID)
				for _, i := range e.Items {
					b, err := json.Marshal(map[string]string{p.Name: i.Value.Text})
					if err != nil {
						t.Fatal(err)
					}
					if _, err := store.ParseManaged(b); err != nil {
						t.Errorf("the agent refuses %s", b)
					}
				}
			}
		default:
			t.Errorf("the agent does not know %s", p.Name)
		}
		if !slices.Equal(values, []string{p.Name}) || !slices.Equal(ids, fields[p.Presentation]) {
			t.Errorf("%s: values %q, elements %q, fields %q", p.Name, values, ids, fields[p.Presentation])
		}
		delete(want, p.Name)
	}
	if len(want) != 0 {
		t.Errorf("without a policy: %v", want)
	}
}

func TestLinuxPolicy(t *testing.T) {
	text := read(t, "linux/managed.json")
	if _, err := store.ParseManaged([]byte(text)); err != nil {
		t.Errorf("the agent refuses the example: %v", err)
	}
	for name := range keys() {
		if !strings.Contains(text, `"`+name+`":`) {
			t.Errorf("the example does not have %s", name)
		}
		if !strings.Contains(read(t, "README.md"), "`"+name+"`") {
			t.Errorf("the description does not have %s", name)
		}
	}
	tasks := read(t, "linux/ansible.yml")
	_, task, _ := strings.Cut(tasks, "dest: /etc/kudurru-agent/managed.json")
	task, _, _ = strings.Cut(task, "- name:")
	for _, want := range []string{"owner: root", `mode: "0600"`, "no_log: true"} {
		if !strings.Contains(task, want) {
			t.Errorf("the task that writes the link does not have %q", want)
		}
	}
}

// TestNoSecret: the examples hold placeholders only.
func TestNoSecret(t *testing.T) {
	token := regexp.MustCompile(`(kdl1_|kde_|kdd_)[A-Za-z0-9_-]*`)
	n := 0
	if err := fs.WalkDir(os.DirFS("."), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(name, ".go") {
			return err
		}
		n++
		for _, s := range token.FindAllString(read(t, name), -1) {
			if s != "kdl1_" && s != "kdl1_REPLACE_ME" {
				t.Errorf("%s has %q", name, s)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n < 5 {
		t.Errorf("%d files", n)
	}
}
