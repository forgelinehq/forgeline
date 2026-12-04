package server

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"sync"
)

// The connector catalog (design note 060): a reviewed list of well-known MCP servers that prefills the add form. It
// grants nothing: an entry is only an address and how to sign in. The administrator still adds the server, and every
// tool still starts off.

//go:embed connectors/catalog.json
var connectorCatalogJSON []byte

// Connector is one catalog entry.
type Connector struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Summary      string `json:"summary"`
	Kind         string `json:"kind"`
	Builtin      string `json:"builtin,omitempty"` // for kind builtin: which service Forgeline talks to itself
	URL          string `json:"url"`
	Auth         string `json:"auth"` // none, token, or oauth
	AuthHeader   string `json:"auth_header,omitempty"`
	AuthScheme   string `json:"auth_scheme,omitempty"`
	AllowPrivate bool   `json:"allow_private,omitempty"`
	TokenHelp    string `json:"token_help,omitempty"`
	Docs         string `json:"docs"`
	Checked      string `json:"checked"`             // the date the address and sign-in were checked against the vendor's documentation; empty if not
	Untested     bool   `json:"untested,omitempty"`  // offered although nobody has completed it yet; the card says so
	Scopes       string `json:"scopes,omitempty"` // read-only scopes asked for instead of everything the server advertises
	NeedsApp     bool   `json:"needs_app,omitempty"` // the vendor has no automatic registration: an administrator gives a client id and a secret
	Available    bool   `json:"available"`
}

var connectorCatalog = sync.OnceValue(func() []Connector {
	var list []Connector
	if err := json.Unmarshal(connectorCatalogJSON, &list); err != nil {
		panic("connectors/catalog.json: " + err.Error())
	}
	for i := range list {
		list[i].Available = list[i].Checked != "" || list[i].Untested // an entry nobody checked against the vendor's documentation is listed, not offered, unless the maintainer marks it for trial
	}
	return list
})

func (s *Server) handleMCPCatalog(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"connectors": connectorCatalog()})
}
