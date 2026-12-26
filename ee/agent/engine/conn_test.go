package engine

import (
	"errors"
	"net/http"
	"testing"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

type countingTransport int

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	*c++
	return nil, errors.New("sent")
}

// TestNoQueryWithoutCredential: the machine has just changed its server, and a query meets
// the connection to the old one. Its credential is not there any more, so the name is not
// sent either: the server would see a query of nobody.
func TestNoQueryWithoutCredential(t *testing.T) {
	sent := countingTransport(0)
	c := &conn{
		target: target{Endpoint: deviceproto.Endpoint{DNS: "https://dns.home.example/dns-query"}},
		client: &http.Client{Transport: &sent}, credential: func() string { return "" },
	}
	if _, err := c.Exchange(t.Context(), probeQuery); !errors.Is(err, errGone) || sent != 0 {
		t.Fatalf("%d requests, err = %v", sent, err)
	}
}
