package oauth

import "net/http"

// HandleServerMetadata serves RFC 8414 authorization server metadata at
// /.well-known/oauth-authorization-server. Only DCR is offered for
// registration: advertising Client ID Metadata Documents would have the
// server fetch URLs a client names.
func (s *Server) HandleServerMetadata(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         s.issuer,
		"authorization_endpoint":                         s.appURL + "/oauth/authorize",
		"token_endpoint":                                 s.issuer + "/oauth/token",
		"registration_endpoint":                          s.issuer + "/oauth/register",
		"revocation_endpoint":                            s.issuer + "/oauth/revoke",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"revocation_endpoint_auth_methods_supported":     []string{"none"},
		"scopes_supported":                               []string{s.app.ScopeRead(), s.app.ScopeWrite(), "offline_access"},
		"authorization_response_iss_parameter_supported": true,
	})
}

// HandleResourceMetadata serves RFC 9728 protected resource metadata for
// the MCP endpoint.
func (s *Server) HandleResourceMetadata(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 s.resource,
		"authorization_servers":    []string{s.issuer},
		"scopes_supported":         []string{s.app.ScopeRead(), s.app.ScopeWrite()},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            s.app.Name,
	})
}
