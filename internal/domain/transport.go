package domain

// TransportTag is the tag of every mission created by a transport request,
// next to the requesting UHS's name.
const TransportTag = "transport"

// TransportRequest is an UHS's request to transport a patient: the mission
// created for it at the UHS's address, linked to the patient.
type TransportRequest struct {
	ID        string
	PatientID string
	UHSID     string
	// UHSName names the UHS (also a deleted one).
	UHSName string
	Mission Mission
	// Units are the units on the mission now, in the order they were
	// assigned. Closing the mission releases them.
	Units []TransportUnit
	Meta
}

// TransportUnit is a unit assigned to a transport request's mission, named
// as it was when assigned.
type TransportUnit struct {
	UnitID   string
	Name     string
	CallSign string
}

// Open reports whether the request's mission still needs handling: it is
// neither done nor closed. A patient has at most one open request.
func (r TransportRequest) Open() bool {
	return r.Mission.Status != MissionDone && r.Mission.Status != MissionClosed
}
