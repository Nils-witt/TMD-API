package usecase

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// maxServiceURL bounds a service URL.
const maxServiceURL = 2048

// ServiceURLsService manages the URLs of the services the SPA calls itself.
type ServiceURLsService struct {
	repo ServiceURLsRepository
}

// NewServiceURLsService creates a ServiceURLsService.
func NewServiceURLsService(repo ServiceURLsRepository) *ServiceURLsService {
	return &ServiceURLsService{repo: repo}
}

// ServiceURLsPatch is a change of the service URLs; a set field replaces
// the URL, empty clears it.
type ServiceURLsPatch struct {
	AddressURL     Field[string]
	MTLSAddressURL Field[string]
	TilesURL       Field[string]
	MTLSTilesURL   Field[string]
}

// Get returns the service URLs, all empty before the first change.
func (s *ServiceURLsService) Get(ctx context.Context) (domain.ServiceURLs, error) {
	u, err := s.repo.Get(ctx)
	if err != nil {
		return domain.ServiceURLs{}, fmt.Errorf("loading service URLs: %w", err)
	}

	return u, nil
}

// Update changes the service URLs. Each is trimmed and loses its trailing
// slashes, as the SPA appends absolute paths.
func (s *ServiceURLsService) Update(ctx context.Context, p ServiceURLsPatch) (domain.ServiceURLs, error) {
	fields := []struct {
		name string
		f    Field[string]
		dst  func(*domain.ServiceURLs) *string
	}{
		{"address_url", p.AddressURL, func(u *domain.ServiceURLs) *string { return &u.AddressURL }},
		{"mtls_address_url", p.MTLSAddressURL, func(u *domain.ServiceURLs) *string { return &u.MTLSAddressURL }},
		{"tiles_url", p.TilesURL, func(u *domain.ServiceURLs) *string { return &u.TilesURL }},
		{"mtls_tiles_url", p.MTLSTilesURL, func(u *domain.ServiceURLs) *string { return &u.MTLSTilesURL }},
	}

	out, err := s.repo.Update(ctx, func(u *domain.ServiceURLs) error {
		for _, fl := range fields {
			if !fl.f.Set {
				continue
			}

			v, err := normalizeServiceURL(fl.name, fl.f.Value)
			if err != nil {
				return err
			}

			*fl.dst(u) = v
		}

		return nil
	})
	if err != nil {
		return domain.ServiceURLs{}, fmt.Errorf("updating service URLs: %w", err)
	}

	return out, nil
}

// normalizeServiceURL accepts an empty URL, or an absolute https URL (http
// for loopback hosts only, for development) without credentials, query or
// fragment, which the SPA could not append its paths to.
func normalizeServiceURL(field, raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", nil
	}

	if err := checkMaxLen(field, raw, maxServiceURL); err != nil {
		return "", err
	}

	u, err := url.Parse(raw)

	ok := err == nil && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && !u.ForceQuery &&
		(u.Scheme == "https" || u.Scheme == "http" && isLoopbackHost(u.Hostname()))
	if !ok {
		return "", fmt.Errorf("%w: %s must be an absolute https URL without credentials, query or fragment (http only for loopback hosts)", domain.ErrInvalid, field)
	}

	return raw, nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}

	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}
