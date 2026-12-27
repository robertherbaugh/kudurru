package deviceproto_test

import (
	"encoding/base64"
	"reflect"
	"testing"

	proto "github.com/robertherbaugh/kudurru/internal/deviceproto"
)

func b64(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

// FuzzParseBundle: a link that is accepted is written again as a link with the same
// content, whatever the input was.
func FuzzParseBundle(f *testing.F) {
	for _, s := range []string{"", bundleLink, "kdl2_x", "kdl1_" + b64(`{"i":"x"}`), "\ufeff" + bundleLink + "\n"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		b, err := proto.ParseBundle(s)
		if err != nil {
			return
		}
		encoded, err := b.Encode()
		if err != nil {
			t.Fatalf("accepted and cannot be written: %v", err)
		}
		again, err := proto.ParseBundle(proto.Link(encoded))
		if err != nil || !reflect.DeepEqual(again.Resolve(), b.Resolve()) || again.Token != b.Token || again.Credential != b.Credential {
			t.Fatalf("%+v became %+v, %v", b, again, err)
		}
	})
}

// FuzzDecodeStrict: a body that is accepted is valid and has exactly one form.
func FuzzDecodeStrict(f *testing.F) {
	for _, m := range messages {
		f.Add([]byte(m.body))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, m := range messages {
			v := m.empty()
			if proto.DecodeStrict(data, v) != nil {
				continue
			}
			body, err := proto.Encode(v)
			if err != nil {
				t.Fatal(err)
			}
			again := m.empty()
			if err := proto.DecodeStrict(body, again); err != nil || !reflect.DeepEqual(v, again) {
				t.Fatalf("%s: %v", body, err)
			}
		}
	})
}
