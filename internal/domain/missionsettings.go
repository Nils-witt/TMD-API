package domain

import (
	"slices"
	"strings"
)

// MissionField names a mission field that MissionSettings can require, as the
// API's JSON does.
type MissionField string

// The fields an admin can require. OccurredEvent is not among them, as it is
// always required.
const (
	MissionFieldType                   MissionField = "mission_type"
	MissionFieldCallee                 MissionField = "callee"
	MissionFieldCalleePhone            MissionField = "callee_phone"
	MissionFieldAddressObjectName      MissionField = "address_object_name"
	MissionFieldAddressStreet          MissionField = "address_street"
	MissionFieldAddressHouseNumber     MissionField = "address_house_number"
	MissionFieldAddressCity            MissionField = "address_city"
	MissionFieldAddressDistrict        MissionField = "address_district"
	MissionFieldAddressCoordinates     MissionField = "address_coordinates"
	MissionFieldDestinationObjectName  MissionField = "destination_object_name"
	MissionFieldDestinationStreet      MissionField = "destination_street"
	MissionFieldDestinationHouseNumber MissionField = "destination_house_number"
	MissionFieldDestinationCity        MissionField = "destination_city"
	MissionFieldDestinationDistrict    MissionField = "destination_district"
	MissionFieldDestinationCoordinates MissionField = "destination_coordinates"
)

// MissionFields returns every field that can be required, in the order of the
// SPA's form.
func MissionFields() []MissionField {
	return []MissionField{
		MissionFieldType, MissionFieldCallee, MissionFieldCalleePhone,
		MissionFieldAddressObjectName, MissionFieldAddressStreet, MissionFieldAddressHouseNumber,
		MissionFieldAddressCity, MissionFieldAddressDistrict, MissionFieldAddressCoordinates,
		MissionFieldDestinationObjectName, MissionFieldDestinationStreet, MissionFieldDestinationHouseNumber,
		MissionFieldDestinationCity, MissionFieldDestinationDistrict, MissionFieldDestinationCoordinates,
	}
}

// Valid reports whether f can be required.
func (f MissionField) Valid() bool {
	return slices.Contains(MissionFields(), f)
}

// MissionSettings are the admins' settings of the missions.
type MissionSettings struct {
	// RequiredFields must be filled in when a mission is created, besides
	// the occurred event; in the order of MissionFields, without duplicates.
	// Existing missions and later changes are not held to them.
	RequiredFields []MissionField
	Meta
}

// MissingFields returns those of required that m leaves empty, in their
// order. A field this version does not know (stored by a newer one) counts as
// filled in, so it cannot block every new mission.
func (m Mission) MissingFields(required []MissionField) []MissionField {
	filled := m.filledFields()
	missing := []MissionField{}

	for _, f := range required {
		if ok, known := filled[f]; known && !ok {
			missing = append(missing, f)
		}
	}

	return missing
}

// filledFields reports for each of MissionFields whether m has it; blank text
// does not count.
func (m Mission) filledFields() map[MissionField]bool {
	text := func(s string) bool { return strings.TrimSpace(s) != "" }

	return map[MissionField]bool{
		MissionFieldType:                   text(m.TypeID),
		MissionFieldCallee:                 text(m.Callee),
		MissionFieldCalleePhone:            text(m.CalleePhone),
		MissionFieldAddressObjectName:      text(m.Address.ObjectName),
		MissionFieldAddressStreet:          text(m.Address.Street),
		MissionFieldAddressHouseNumber:     text(m.Address.HouseNumber),
		MissionFieldAddressCity:            text(m.Address.City),
		MissionFieldAddressDistrict:        text(m.Address.District),
		MissionFieldAddressCoordinates:     m.Address.Coordinates != nil,
		MissionFieldDestinationObjectName:  text(m.Destination.ObjectName),
		MissionFieldDestinationStreet:      text(m.Destination.Street),
		MissionFieldDestinationHouseNumber: text(m.Destination.HouseNumber),
		MissionFieldDestinationCity:        text(m.Destination.City),
		MissionFieldDestinationDistrict:    text(m.Destination.District),
		MissionFieldDestinationCoordinates: m.Destination.Coordinates != nil,
	}
}
