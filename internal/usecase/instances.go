package usecase

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	"nilswitt.dev/tmd-api/internal/domain"
)

// maxPublicKey bounds the PEM-encoded public key of an instance.
const maxPublicKey = 4096

// InstanceService manages the instances of the stack.
type InstanceService struct {
	repo InstanceRepository
}

// NewInstanceService creates an InstanceService.
func NewInstanceService(repo InstanceRepository) *InstanceService {
	return &InstanceService{repo: repo}
}

// InstancePatch is a change of an instance.
type InstancePatch struct {
	Name           Field[string]
	Kind           Field[domain.InstanceKind]
	ServerID       Field[string]
	PublicKey      Field[string]
	APIURL         Field[string]
	MTLSAPIURL     Field[string]
	AddressURL     Field[string]
	MTLSAddressURL Field[string]
	TilesURL       Field[string]
	MTLSTilesURL   Field[string]
	UnitsURL       Field[string]
	Enabled        Field[bool]
}

// List returns every instance, the cloud first, then by name.
func (s *InstanceService) List(ctx context.Context) ([]domain.Instance, error) {
	out, err := s.repo.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing instances: %w", err)
	}

	return out, nil
}

// Get returns the instance with the UUID id.
func (s *InstanceService) Get(ctx context.Context, id string) (domain.Instance, error) {
	if err := requireID(id); err != nil {
		return domain.Instance{}, err
	}

	in, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.Instance{}, fmt.Errorf("loading instance %q: %w", id, err)
	}

	return in, nil
}

// Create adds an instance.
func (s *InstanceService) Create(ctx context.Context, in domain.Instance) (domain.Instance, error) {
	if err := normalizeInstance(&in); err != nil {
		return domain.Instance{}, err
	}

	out, err := s.repo.Create(ctx, in)
	if err != nil {
		return domain.Instance{}, fmt.Errorf("creating instance: %w", err)
	}

	return out, nil
}

// Update changes the instance with the UUID id.
func (s *InstanceService) Update(ctx context.Context, id string, p InstancePatch) (domain.Instance, error) {
	if err := requireID(id); err != nil {
		return domain.Instance{}, err
	}

	out, err := s.repo.Update(ctx, id, func(in *domain.Instance) error {
		p.Name.apply(&in.Name)
		p.Kind.apply(&in.Kind)
		p.ServerID.apply(&in.ServerID)
		p.PublicKey.apply(&in.PublicKey)
		p.APIURL.apply(&in.APIURL)
		p.MTLSAPIURL.apply(&in.MTLSAPIURL)
		p.AddressURL.apply(&in.AddressURL)
		p.MTLSAddressURL.apply(&in.MTLSAddressURL)
		p.TilesURL.apply(&in.TilesURL)
		p.MTLSTilesURL.apply(&in.MTLSTilesURL)
		p.UnitsURL.apply(&in.UnitsURL)
		p.Enabled.apply(&in.Enabled)

		return normalizeInstance(in)
	})
	if err != nil {
		return domain.Instance{}, fmt.Errorf("updating instance %q: %w", id, err)
	}

	return out, nil
}

// Delete soft-deletes the instance with the UUID id; it gets no more data.
func (s *InstanceService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting instance %q: %w", id, err)
	}

	return nil
}

// PublicKey returns the public key (PEM) of the enabled instance with the
// server UUID serverID, empty without one.
func (s *InstanceService) PublicKey(ctx context.Context, serverID string) (string, error) {
	if !validID(serverID) {
		return "", nil
	}

	in, err := s.repo.GetByServerID(ctx, strings.ToLower(serverID))
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("loading the instance with server id %q: %w", serverID, err)
	}

	if !in.Enabled {
		return "", nil
	}

	return in.PublicKey, nil
}

func normalizeInstance(in *domain.Instance) error {
	in.Name = strings.TrimSpace(in.Name)
	if err := checkNotBlank("name", in.Name); err != nil {
		return err
	}

	if in.Kind != domain.InstanceCloud && in.Kind != domain.InstanceCache {
		return fmt.Errorf("%w: kind must be %s or %s", domain.ErrInvalid, domain.InstanceCloud, domain.InstanceCache)
	}

	for _, u := range []struct {
		field string
		url   *string
	}{
		{"api_url", &in.APIURL},
		{"mtls_api_url", &in.MTLSAPIURL},
		{"address_url", &in.AddressURL},
		{"mtls_address_url", &in.MTLSAddressURL},
		{"tiles_url", &in.TilesURL},
		{"mtls_tiles_url", &in.MTLSTilesURL},
		{"units_url", &in.UnitsURL},
	} {
		var err error
		if *u.url, err = normalizeServiceURL(u.field, *u.url); err != nil {
			return err
		}
	}

	if in.APIURL == "" {
		return fmt.Errorf("%w: api_url is required", domain.ErrInvalid)
	}

	return normalizeIdentity(in)
}

// normalizeIdentity checks the server ID and public key, set together or not
// at all.
func normalizeIdentity(in *domain.Instance) error {
	in.ServerID = strings.ToLower(strings.TrimSpace(in.ServerID))

	in.PublicKey = strings.TrimSpace(in.PublicKey)
	if (in.ServerID == "") != (in.PublicKey == "") {
		return fmt.Errorf("%w: server_id and public_key must be set together", domain.ErrInvalid)
	}

	if in.ServerID == "" {
		return nil
	}

	if err := checkRef("server_id", in.ServerID); err != nil {
		return err
	}

	if err := checkMaxLen("public_key", in.PublicKey, maxPublicKey); err != nil {
		return err
	}

	block, rest := pem.Decode([]byte(in.PublicKey))
	if block != nil && len(strings.TrimSpace(string(rest))) == 0 {
		if key, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
			if _, ok := key.(*rsa.PublicKey); ok {
				return nil
			}
		}
	}

	return fmt.Errorf("%w: public_key must be one PEM-encoded RSA public key (server.pub)", domain.ErrInvalid)
}
