package covers

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"testing"
)

// TestMain keeps the tests off the network: a Store without a test
// client (newClient) gets a transport that refuses to dial, so a test, or
// a mutant that skips newClient, can't reach a real cover host. Podcast
// artwork's own transport is cloned from this one but dials for itself;
// its tests use loopback addresses, which it refuses.
func TestMain(m *testing.M) {
	http.DefaultTransport = &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("covers tests don't dial out")
		},
	}
	os.Exit(m.Run())
}
