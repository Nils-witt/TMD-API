package domain

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// UnitNotificationKind is what a notification tells a unit, as the units
// server names it.
type UnitNotificationKind string

// The notification kinds.
const (
	// UnitNotificationAlarm sends the unit to a mission.
	UnitNotificationAlarm UnitNotificationKind = "alarm"
	// UnitNotificationMissionUpdate tells how the unit's mission is now, and
	// what of it changed.
	UnitNotificationMissionUpdate UnitNotificationKind = "mission_update"
	// UnitNotificationMissionAbort calls the unit off its mission.
	UnitNotificationMissionAbort UnitNotificationKind = "mission_abort"
)

// UnitNotificationField is a part of a mission that an update changed.
type UnitNotificationField string

// The fields an update can name.
const (
	UnitNotificationFieldType     UnitNotificationField = "type"
	UnitNotificationFieldAddress  UnitNotificationField = "address"
	UnitNotificationFieldPosition UnitNotificationField = "position"
	UnitNotificationFieldDetails  UnitNotificationField = "details"
)

var unitNotificationFields = []UnitNotificationField{
	UnitNotificationFieldType, UnitNotificationFieldAddress, UnitNotificationFieldPosition, UnitNotificationFieldDetails,
}

// MaxUnitNotificationDetails is the most characters the units server takes
// as details.
const MaxUnitNotificationDetails = 10000

// UnitNotification is a message about a mission sent to a unit at the units
// server. Title, Address, Details and ReferenceID are empty when not given.
// The units server keeps one alarm and one abort per unit and ReferenceID,
// so sending it again updates it; every update of a mission is kept.
type UnitNotification struct {
	// ID is the units server's ID of the notification, set once it is sent.
	ID     string
	Kind   UnitNotificationKind
	UnitID string
	// Coordinates are where the mission is; an alarm needs them.
	Coordinates *Coordinates
	Title       string
	Address     string
	Details     string
	ReferenceID string
	// Changed is what a UnitNotificationMissionUpdate changed.
	Changed []UnitNotificationField
	// At is when the alarm was raised or the mission changed; zero is when
	// the units server takes it.
	At time.Time
}

// MissionNotice is news of its mission for an assigned unit.
type MissionNotice struct {
	// Kind is UnitNotificationMissionUpdate or UnitNotificationMissionAbort.
	Kind UnitNotificationKind
	// Changed names what an update changed, at least one field.
	Changed []UnitNotificationField
	// Reason tells why the mission is aborted; optional.
	Reason string
}

// Normalize validates n: it trims the reason and sorts Changed, without
// duplicates. Its errors wrap ErrInvalid.
func (n *MissionNotice) Normalize() error {
	n.Reason = strings.TrimSpace(n.Reason)

	switch n.Kind {
	case UnitNotificationMissionUpdate:
		if n.Reason != "" {
			return fmt.Errorf("%w: only an abort has a reason", ErrInvalid)
		}

		changed, err := normalizeUnitNotificationFields(n.Changed)
		if err != nil {
			return fmt.Errorf("%w: changed: %w", ErrInvalid, err)
		}

		n.Changed = changed
	case UnitNotificationMissionAbort:
		if len(n.Changed) > 0 {
			return fmt.Errorf("%w: only an update has changed fields", ErrInvalid)
		}

		if utf8.RuneCountInString(n.Reason) > MaxUnitNotificationDetails {
			return fmt.Errorf("%w: reason must have at most %d characters", ErrInvalid, MaxUnitNotificationDetails)
		}
	case UnitNotificationAlarm:
		fallthrough
	default:
		return fmt.Errorf("%w: %w", ErrInvalid, errMissionNoticeKind)
	}

	return nil
}

var errMissionNoticeKind = fmt.Errorf("kind must be %s or %s", UnitNotificationMissionUpdate, UnitNotificationMissionAbort)

func normalizeUnitNotificationFields(fields []UnitNotificationField) ([]UnitNotificationField, error) {
	if len(fields) == 0 {
		return nil, errors.New("an update must name what changed")
	}

	for _, f := range fields {
		if !slices.Contains(unitNotificationFields, f) {
			return nil, fmt.Errorf("unknown field %q", f)
		}
	}

	fields = slices.Clone(fields)
	slices.Sort(fields)

	return slices.Compact(fields), nil
}
