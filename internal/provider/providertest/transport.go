// Package providertest keeps parallel tests that serve a provider's
// answers (httptest) from breaking each other's requests: import it for
// that alone.
//
// Closing an httptest server also closes every idle connection of
// http.DefaultTransport, which the clients under test share. One whose
// answer has no body (a bare 403) counts as idle a moment before the
// request gets the answer, so another test's server closing right then
// failed it, now and then, on a busy machine.
package providertest

import "net/http"

func init() { http.DefaultTransport = keepIdle{http.DefaultTransport} }

// keepIdle hides the transport's CloseIdleConnections; a server still
// closes its own connections.
type keepIdle struct{ http.RoundTripper }
