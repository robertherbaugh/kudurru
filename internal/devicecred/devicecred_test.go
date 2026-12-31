package devicecred

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"
)

// The vectors of dev-docs/device-agent.md 5.2.
const (
	agentWire   = "kdd_k7q2mfa5xw3c_ICEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj8"
	rotatedWire = "kdd_r5dy7gsu4mqe_YGFiY2RlZmdoaWprbG1ub3BxcnN0dXZ3eHl6e3x9fn8"
	tokenWire   = "kde_t4m6zqp2hd7n_QEFCQ0RFRkdISUpLTE1OT1BRUlNUVVZXWFlaW1xdXl8" //nolint:gosec // G101: a published vector
	pathWire    = "kdd-p3xw6rbn2kfa-qcayfa4eqwdipcejrkfyzdmor6ijdeut"
)

func TestVectors(t *testing.T) {
	for wire, want := range map[string]string{ //nolint:gosec // G101: published vectors
		agentWire:   "9936b74d5c2b6f749ffd53a45b20672238398f3262a83fca350b7189ac17f8ad",
		rotatedWire: "2cbb2592a34297b2ae78426363aea82a93eb772404b317f3ac846272874281eb",
		tokenWire:   "b0a468669bc1d7d9529c5e951cccc50cfecf405696cf976cdcfc842fc8e0a6df",
		pathWire:    "b512566a83509f759e6a4989d37b15d13ab9d350e8da83ed45c7f612c4bd12e3",
	} {
		if got := Hash(wire); got != want {
			t.Errorf("Hash(%s) = %s, want %s", wire[:prefixLen+IDLen], got, want)
		}
		digest, ok := ParseDigest(want)
		if !ok || hex.EncodeToString(digest[:]) != want {
			t.Errorf("ParseDigest(%s) failed", want)
		}
	}
	if len(agentWire) != HeaderLen || len(tokenWire) != TokenLen || len(pathWire) != PathLen {
		t.Fatal("a vector has another length than its constant")
	}
}

func TestFromAuthorization(t *testing.T) {
	digest := Hash(agentWire)
	for name, tc := range map[string]struct {
		values      []string
		present, ok bool
	}{
		"none":                           {nil, false, false},
		"empty":                          {[]string{""}, false, false},
		"agent credential":               {[]string{"Bearer " + agentWire}, true, true},
		"lower-case scheme":              {[]string{"bearer " + agentWire}, true, true},
		"upper-case scheme":              {[]string{"BEARER " + agentWire}, true, true},
		"several spaces":                 {[]string{"Bearer   " + agentWire}, true, true},
		"another scheme":                 {[]string{"Basic a2RkXzpr"}, false, false},
		"another scheme with ours":       {[]string{"Basic " + agentWire}, false, false},
		"scheme only":                    {[]string{"Bearer"}, false, false},
		"scheme and space":               {[]string{"Bearer "}, false, false},
		"no separator":                   {[]string{"Bearer" + agentWire}, false, false},
		"another bearer token":           {[]string{"Bearer eyJhbGciOiJub25lIn0"}, false, false},
		"token on the DNS side":          {[]string{"Bearer " + tokenWire}, true, false},
		"short":                          {[]string{"Bearer " + agentWire[:HeaderLen-1]}, true, false},
		"prefix only":                    {[]string{"Bearer kdd_"}, true, false},
		"long":                           {[]string{"Bearer " + agentWire + "A"}, true, false},
		"bad ID character":               {[]string{"Bearer kdd_K7q2mfa5xw3c" + agentWire[16:]}, true, false},
		"bad secret character":           {[]string{"Bearer " + agentWire[:HeaderLen-1] + "+"}, true, false},
		"bad separator":                  {[]string{"Bearer " + agentWire[:16] + "-" + agentWire[17:]}, true, false},
		"two headers":                    {[]string{"Bearer " + agentWire, "Bearer " + agentWire}, true, false},
		"two headers, one of a proxy":    {[]string{"Basic a2RkXzpr", "Bearer " + agentWire}, true, false},
		"list in one header":             {[]string{"Bearer " + agentWire + ", Basic a2RkXzpr"}, true, false},
		"path credential as a header":    {[]string{"Bearer " + pathWire}, false, false},
		"upper-case prefix is a foreign": {[]string{"Bearer KDD_" + agentWire[4:]}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			p, present, ok := FromAuthorization(tc.values)
			if present != tc.present || ok != tc.ok {
				t.Fatalf("present %v ok %v, want %v %v", present, ok, tc.present, tc.ok)
			}
			if !ok {
				if p != (Presented{}) {
					t.Fatalf("a refused credential returned %+v", p)
				}
				return
			}
			if p.ID != "k7q2mfa5xw3c" || p.Form != FormHeader || hex.EncodeToString(p.Sum[:]) != digest {
				t.Fatalf("presented %+v", p)
			}
		})
	}
}

func TestTokenFromAuthorization(t *testing.T) {
	id, digest, present, ok := TokenFromAuthorization([]string{"Bearer " + tokenWire})
	if !present || !ok || id != "t4m6zqp2hd7n" || hex.EncodeToString(digest[:]) != Hash(tokenWire) {
		t.Fatalf("token: %q %v %v", id, present, ok)
	}
	for name, tc := range map[string]struct {
		values  []string
		present bool
	}{
		"none":              {nil, false},
		"a proxy's login":   {[]string{"Basic a2RkXzpr"}, false},
		"device credential": {[]string{"Bearer " + agentWire}, true},
		"short token":       {[]string{"Bearer " + tokenWire[:59]}, true},
		"two headers":       {[]string{"Bearer " + tokenWire, "Bearer " + tokenWire}, true},
	} {
		t.Run(name, func(t *testing.T) {
			id, _, present, ok := TokenFromAuthorization(tc.values)
			if id != "" || ok || present != tc.present {
				t.Fatalf("%q %v %v", id, present, ok)
			}
		})
	}
}

func TestFromLabel(t *testing.T) {
	for name, tc := range map[string]struct {
		label      string
		shaped, ok bool
	}{
		"profile credential": {pathWire, true, true},
		"any case":           {strings.ToUpper(pathWire), true, true},
		"short secret":       {pathWire[:PathLen-1], true, false},
		"no secret":          {pathWire[:secretAt], true, false},
		"long secret":        {pathWire + "a", true, false},
		"bad secret":         {pathWire[:PathLen-1] + "1", true, false},
		"client ID":          {"danas-laptop", false, false},
		"client ID with kdd": {"kdd-laptop", false, false},
		"bad ID":             {"kdd-p3xw6rbn2kf1" + pathWire[16:], false, false},
		"no second hyphen":   {"kdd-p3xw6rbn2kfaa" + pathWire[17:], false, false},
		"agent credential":   {agentWire, false, false},
		"empty":              {"", false, false},
		// The Kelvin sign has three bytes and its lower case, k, has one: lowering
		// it would shorten the label below the length that was checked.
		"shrinks when lowered":  {"kdd-" + strings.Repeat("\u212a", 4) + "a", false, false},
		"Kelvin sign in ID":     {strings.Replace(pathWire, "2kfa", "2\u212afa", 1), false, false},
		"Kelvin sign in secret": {strings.Replace(pathWire, "ejrk", "ejr\u212a", 1), true, false},
		"invalid UTF-8":         {"kdd-" + strings.Repeat("\xff", 40), false, false},
	} {
		t.Run(name, func(t *testing.T) {
			p, shaped, ok := FromLabel(tc.label)
			if shaped != tc.shaped || ok != tc.ok {
				t.Fatalf("shaped %v ok %v, want %v %v", shaped, ok, tc.shaped, tc.ok)
			}
			if ok && (p.ID != "p3xw6rbn2kfa" || p.Form != FormPath || hex.EncodeToString(p.Sum[:]) != Hash(pathWire)) {
				t.Fatalf("presented %+v", p)
			}
			if !ok && p != (Presented{}) {
				t.Fatalf("a refused label returned %+v", p)
			}
		})
	}
}

func TestParseToken(t *testing.T) {
	id, digest, ok := ParseToken(tokenWire)
	if !ok || id != "t4m6zqp2hd7n" || hex.EncodeToString(digest[:]) != Hash(tokenWire) {
		t.Fatalf("%q %v", id, ok)
	}
	for _, s := range []string{"", "kde_", agentWire, pathWire, tokenWire[:59], tokenWire + "a", " " + tokenWire, strings.ToUpper(tokenWire)} {
		if _, _, ok := ParseToken(s); ok {
			t.Errorf("ParseToken accepted a value of %d characters", len(s))
		}
	}
}

func TestGenerate(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		wire, id := Generate(FormHeader)
		p, present, ok := FromAuthorization([]string{"Bearer " + wire})
		if !present || !ok || p.ID != id || hex.EncodeToString(p.Sum[:]) != Hash(wire) {
			t.Fatal("a generated agent credential does not read back")
		}
		path, pathID := Generate(FormPath)
		if p, shaped, ok := FromLabel(path); !shaped || !ok || p.ID != pathID || strings.ToLower(path) != path {
			t.Fatal("a generated profile credential does not read back")
		}
		token, tokenID := NewToken()
		if got, _, ok := ParseToken(token); !ok || got != tokenID {
			t.Fatal("a generated token does not read back")
		}
		for _, s := range []string{wire, path, token, id, pathID, tokenID} {
			if seen[s] {
				t.Fatal("a value repeated")
			}
			seen[s] = true
		}
	}
	defer func() {
		if recover() == nil {
			t.Fatal("an unknown form did not panic")
		}
	}()
	Generate(0)
}

func TestForms(t *testing.T) {
	for _, f := range []Form{FormHeader, FormPath} {
		if got, ok := ParseForm(f.String()); !ok || got != f {
			t.Errorf("form %d does not read back", f)
		}
	}
	if _, ok := ParseForm(""); ok || Form(0).String() != "" {
		t.Error("the zero form has a spelling")
	}
}

func TestConn(t *testing.T) {
	MarkConn(context.Background()) // no connection: nothing happens
	ctx, c := NewConn(context.Background())
	if c.Marked() {
		t.Fatal("a new connection is marked")
	}
	other, d := NewConn(context.Background())
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	MarkConn(child)
	if !c.Marked() || d.Marked() {
		t.Fatal("the mark is on the wrong connection")
	}
	MarkConn(other)
	if !d.Marked() || (*Conn)(nil).Marked() {
		t.Fatal("second connection")
	}
}

func TestReadingAllocatesOnlyTheID(t *testing.T) {
	values := []string{"Bearer " + agentWire}
	if n := testing.AllocsPerRun(100, func() {
		if _, _, ok := FromAuthorization(values); !ok {
			t.Fatal("refused")
		}
	}); n > 1 {
		t.Fatalf("%v allocations, want at most the ID", n)
	}
}

// FuzzFromAuthorization holds the rule that matters for invariant 2 of
// dev-docs/device-agent.md 3.1: whatever starts like a credential of ours is
// never reported as absent, and a value that is accepted reads back.
func FuzzFromAuthorization(f *testing.F) {
	for _, s := range []string{"", "Bearer " + agentWire, "bearer  " + tokenWire, "Basic x", "Bearer kdd_", "Bearer\tkdd_" + agentWire[4:],
		pathWire, strings.ToUpper(pathWire), "kdd-" + strings.Repeat("\u212a", 4) + "a", "kdd-\xff\xff\xff\xff\xff\xff\xff\xff\xff\xff\xff\xff\xff"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		p, present, ok := FromAuthorization([]string{s})
		if ok && !present {
			t.Fatal("ok without present")
		}
		if ok && (!ValidID(p.ID) || p.Form != FormHeader || !strings.Contains(s, p.ID)) {
			t.Fatalf("accepted %q as %+v", s, p)
		}
		if len(s) > 7 && strings.EqualFold(s[:7], "bearer ") && strings.HasPrefix(s[7:], "kdd_") && !present {
			t.Fatalf("%q reported as absent", s)
		}
		if _, shaped, ok := FromLabel(s); ok && !shaped {
			t.Fatal("ok without shaped")
		}
		if id, _, ok := ParseToken(s); ok && !ValidID(id) {
			t.Fatalf("token ID %q", id)
		}
	})
}
