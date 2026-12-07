package domain

import "time"

// ProviderLogout is a sign-out at the OpenID provider, announced by an OpenID
// Connect back-channel logout token sent to this or another service. It
// revokes the access tokens and sessions of the provider session SID, or of
// every session of Subject when SID is empty.
type ProviderLogout struct {
	// ID identifies the logout across services, so receiving it twice
	// changes nothing.
	ID string
	// Issuer issued the logout token. Subjects are matched across issuers:
	// the provider gives a user the same sub in every application.
	Issuer  string
	Subject string
	SID     string
	// IssuedAt is the logout token's iat, on the provider's clock.
	IssuedAt time.Time
	// Origin is the service that received the logout token.
	Origin string
}

// logoutClockSkew tolerates a provider clock running behind this one when
// comparing local session start times with a logout's IssuedAt.
const logoutClockSkew = 2 * time.Minute

// RevokesToken reports whether l revokes an access token of subject in the
// provider session sid, issued at issuedAt (both on the provider's clock). A
// token without iat (zero issuedAt) counts as issued before. A token without
// sid is revoked by a logout of its subject, even when that logout names a
// single session: which session it belongs to is unknown.
func (l ProviderLogout) RevokesToken(subject, sid string, issuedAt time.Time) bool {
	if issuedAt.After(l.IssuedAt) {
		return false
	}

	return l.matches(subject, sid)
}

// RevokesSessionsBefore is the time sessions started on this server's clock
// must not be after for l to end them: the logout's iat plus a clock skew,
// but never later than now, so neither a late nor a replayed logout ends a
// session started after it.
func (l ProviderLogout) RevokesSessionsBefore(now time.Time) time.Time {
	if before := l.IssuedAt.Add(logoutClockSkew); before.Before(now) {
		return before
	}

	return now
}

// RevokesSession reports whether l ends a session of subject in the provider
// session sid started at startedAt (on this server's clock) when applied at
// now.
func (l ProviderLogout) RevokesSession(subject, sid string, startedAt, now time.Time) bool {
	if startedAt.After(l.RevokesSessionsBefore(now)) {
		return false
	}

	return l.matches(subject, sid)
}

func (l ProviderLogout) matches(subject, sid string) bool {
	if l.SID != "" && sid != "" {
		return l.SID == sid && (l.Subject == "" || l.Subject == subject)
	}

	return l.Subject != "" && l.Subject == subject
}
