package domain

import "time"

// ConnectionState is how an API instance currently reaches an external
// service.
type ConnectionState string

const (
	// ConnectionPending means the service has not been checked yet.
	ConnectionPending ConnectionState = "pending"
	// ConnectionUp means the service answered its last check, or the live
	// connection to it is open.
	ConnectionUp ConnectionState = "connected"
	// ConnectionDown means the service failed its last check, or the live
	// connection to it is closed.
	ConnectionDown ConnectionState = "disconnected"
)

// Service names of the external services the API connects to.
const (
	ServiceUnits     = "units"
	ServiceTiles     = "tiles"
	ServiceAddresses = "addresses"
	ServicePDF       = "pdf"
)

// ServiceConnection is an API instance's connection to a configured external
// service.
type ServiceConnection struct {
	Service string
	State   ConnectionState
	// Since is when State began, as this instance saw it.
	Since time.Time
	// Error is a short reason while State is ConnectionDown; empty for a
	// live connection, which reconnects by itself. It never holds the
	// underlying error, which may name internal hosts.
	Error string
	// Version is the service's release (or short commit) from its last
	// check; empty when it reports none or could not be read.
	Version string
}
