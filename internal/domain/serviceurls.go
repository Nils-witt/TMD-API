package domain

// ServiceURLs are the origins of the services the SPA calls itself, set by
// the admin group: address-serv for address suggestions and the tile server
// for the map overlays, each for OIDC sessions and, behind the mTLS proxy,
// for client certificate sessions. Empty is not configured; an empty mTLS
// URL falls back to the OIDC one in the SPA.
type ServiceURLs struct {
	AddressURL     string
	MTLSAddressURL string
	TilesURL       string
	MTLSTilesURL   string
	Meta
}
