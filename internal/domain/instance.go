package domain

import "time"

// InstanceKind tells the two kinds of instances of the stack apart.
type InstanceKind string

// The kinds of instances.
const (
	// InstanceCloud is the writable instance.
	InstanceCloud InstanceKind = "cloud"
	// InstanceCache is a read-only copy of the cloud, e.g. in a vehicle.
	InstanceCache InstanceKind = "cache"
)

// Instance is an instance of the stack the SPA can connect to, set by the
// admin group. The caches replicate the list, so they find each other.
type Instance struct {
	ID   string
	Name string
	Kind InstanceKind
	// ServerID and PublicKey (PEM) identify its API to the others
	// (tmd-kit serverid and serverkey). Both empty: it gets no data.
	ServerID  string
	PublicKey string
	// The origins of its services, each for OIDC sessions and, behind the
	// mTLS proxy, for client certificate sessions, as in ServiceURLs.
	APIURL         string
	MTLSAPIURL     string
	AddressURL     string
	MTLSAddressURL string
	TilesURL       string
	MTLSTilesURL   string
	// UnitsURL is for the other instances only: the SPA gets the units from
	// the API.
	UnitsURL string
	// Enabled instances are offered by the SPA and may fetch the data.
	Enabled bool
	Meta
}

// InstanceStatus is what an instance says about itself, to anyone.
type InstanceStatus struct {
	// Kind is empty for an instance that neither feeds nor is a cache.
	Kind InstanceKind
	// ServerID is empty without a kind.
	ServerID string
	// Epoch and Position say how far the data is: between two instances of
	// the same epoch, the one with the greater position has the newer data.
	Epoch    string
	Position int64
	// SyncedAt is when the data was last complete; zero for a cache that
	// has none yet.
	SyncedAt time.Time
}
