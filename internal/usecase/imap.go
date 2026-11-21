package usecase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"strings"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// imapTestTimeout bounds testing an account's connection.
const imapTestTimeout = 20 * time.Second

// ImapAccountService manages the IMAP accounts. The router restricts it to
// domain.PermissionImapManage.
type ImapAccountService struct {
	repo   ImapAccountRepository
	box    SecretBox
	dialer ImapDialer
}

// NewImapAccountService creates an ImapAccountService. box is nil without
// SECRET_ENCRYPTION_KEY: passwords can then be neither set nor used.
func NewImapAccountService(repo ImapAccountRepository, box SecretBox, dialer ImapDialer) *ImapAccountService {
	return &ImapAccountService{repo: repo, box: box, dialer: dialer}
}

// ImapAccountPatch is a change of an account.
type ImapAccountPatch struct {
	Name         Field[string]
	Enabled      Field[bool]
	Host         Field[string]
	Port         Field[int]
	TLSMode      Field[domain.ImapTLSMode]
	SkipVerify   Field[bool]
	Username     Field[string]
	Folder       Field[string]
	PollInterval Field[time.Duration]
	ScopeID      Field[string]
}

// ImapTestResult is the outcome of testing an account: Error is empty when
// it connected, logged in and selected its folder.
type ImapTestResult struct {
	OK       bool
	Error    string
	Messages uint32
	CanIdle  bool
}

// List returns every account by name.
func (s *ImapAccountService) List(ctx context.Context) ([]domain.ImapAccount, error) {
	out, err := s.repo.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing IMAP accounts: %w", err)
	}
	if out == nil {
		out = []domain.ImapAccount{}
	}
	return out, nil
}

// Get returns the account id.
func (s *ImapAccountService) Get(ctx context.Context, id string) (domain.ImapAccount, error) {
	if err := requireID(id); err != nil {
		return domain.ImapAccount{}, err
	}
	a, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.ImapAccount{}, fmt.Errorf("loading IMAP account %q: %w", id, err)
	}
	return a, nil
}

// Create adds an account. Only mail arriving after it was created (and,
// while disabled, after it is enabled) is imported.
func (s *ImapAccountService) Create(ctx context.Context, a domain.ImapAccount) (domain.ImapAccount, error) {
	a = normalizeImapAccount(domain.ImapAccount{
		Name: a.Name, Enabled: a.Enabled, Host: a.Host, Port: a.Port, TLSMode: a.TLSMode, SkipVerify: a.SkipVerify,
		Username: a.Username, Folder: a.Folder, PollInterval: a.PollInterval, ScopeID: a.ScopeID,
	})
	if err := validateImapAccount(a); err != nil {
		return domain.ImapAccount{}, err
	}
	out, err := s.repo.Create(ctx, a)
	if err != nil {
		return domain.ImapAccount{}, fmt.Errorf("creating IMAP account: %w", err)
	}
	return out, nil
}

// Update changes the account id. Enabling it again or changing its folder
// starts the import over: only mail arriving after the change is imported.
func (s *ImapAccountService) Update(ctx context.Context, id string, p ImapAccountPatch) (domain.ImapAccount, error) {
	if err := requireID(id); err != nil {
		return domain.ImapAccount{}, err
	}
	out, err := s.repo.Update(ctx, id, func(a *domain.ImapAccount) error {
		p.Name.apply(&a.Name)
		p.Enabled.apply(&a.Enabled)
		p.Host.apply(&a.Host)
		p.Port.apply(&a.Port)
		p.TLSMode.apply(&a.TLSMode)
		p.SkipVerify.apply(&a.SkipVerify)
		p.Username.apply(&a.Username)
		p.Folder.apply(&a.Folder)
		p.PollInterval.apply(&a.PollInterval)
		p.ScopeID.apply(&a.ScopeID)
		*a = normalizeImapAccount(*a)
		return validateImapAccount(*a)
	})
	if err != nil {
		return domain.ImapAccount{}, fmt.Errorf("updating IMAP account %q: %w", id, err)
	}
	return out, nil
}

// Delete soft-deletes the account id and forgets its password. Its mail log
// and messages stay.
func (s *ImapAccountService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}
	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting IMAP account %q: %w", id, err)
	}
	return nil
}

// SetPassword encrypts and stores the password of the account id.
func (s *ImapAccountService) SetPassword(ctx context.Context, id, password string) (domain.ImapAccount, error) {
	if err := requireID(id); err != nil {
		return domain.ImapAccount{}, err
	}
	if s.box == nil {
		return domain.ImapAccount{}, domain.ErrSecretsUnavailable
	}
	if password == "" {
		return domain.ImapAccount{}, fmt.Errorf("%w: password must not be empty", domain.ErrInvalid)
	}
	if err := checkMaxLen("password", password, domain.MaxImapPasswordLength); err != nil {
		return domain.ImapAccount{}, err
	}
	sealed, err := s.box.Seal([]byte(password), id)
	if err != nil {
		return domain.ImapAccount{}, fmt.Errorf("encrypting the password: %w", err)
	}
	out, err := s.repo.SetPassword(ctx, id, sealed)
	if err != nil {
		return domain.ImapAccount{}, fmt.Errorf("setting the password of IMAP account %q: %w", id, err)
	}
	return out, nil
}

// Test connects to the account id, logs in and selects its folder. A
// failure to reach the server is reported in the result, not as an error.
func (s *ImapAccountService) Test(ctx context.Context, id string) (ImapTestResult, error) {
	a, err := s.Get(ctx, id)
	if err != nil {
		return ImapTestResult{}, err
	}
	cfg, err := imapConfig(ctx, s.repo, s.box, a)
	if err != nil {
		if errors.Is(err, errNoPassword) {
			return ImapTestResult{Error: err.Error()}, nil
		}
		return ImapTestResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, imapTestTimeout)
	defer cancel()
	conn, err := s.dialer.Dial(ctx, cfg)
	if err != nil {
		return ImapTestResult{Error: err.Error()}, nil
	}
	defer func() { _ = conn.Close() }()
	mbox, err := conn.Select(ctx, a.Folder)
	if err != nil {
		return ImapTestResult{Error: err.Error()}, nil
	}
	return ImapTestResult{OK: true, Messages: mbox.Messages, CanIdle: conn.CanIdle()}, nil
}

var errNoPassword = errors.New("no password is set")

// imapConfig returns how to log in to a, decrypting its password.
func imapConfig(ctx context.Context, repo ImapAccountRepository, box SecretBox, a domain.ImapAccount) (ImapConfig, error) {
	if box == nil {
		return ImapConfig{}, domain.ErrSecretsUnavailable
	}
	sealed, ok, err := repo.Password(ctx, a.ID)
	if err != nil {
		return ImapConfig{}, fmt.Errorf("loading the password of IMAP account %q: %w", a.ID, err)
	}
	if !ok {
		return ImapConfig{}, errNoPassword
	}
	pw, err := box.Open(sealed, a.ID)
	if err != nil {
		return ImapConfig{}, fmt.Errorf("decrypting the password of IMAP account %q: %w", a.ID, err)
	}
	return ImapConfig{
		Host: a.Host, Port: a.Port, TLSMode: a.TLSMode, SkipVerify: a.SkipVerify,
		Username: a.Username, Password: string(pw),
	}, nil
}

// CheckSecretKey fails if passwords are stored that box cannot open: sealed
// with another key, or stored while no key is configured (box nil).
func CheckSecretKey(ctx context.Context, repo ImapAccountRepository, box SecretBox) error {
	ids, err := repo.PasswordKeyIDs(ctx)
	if err != nil {
		return fmt.Errorf("checking stored secrets: %w", err)
	}
	for _, id := range ids {
		if box == nil {
			return errors.New("IMAP passwords are stored but SECRET_ENCRYPTION_KEY is not set")
		}
		if id != box.KeyID() {
			return errors.New("IMAP passwords are stored encrypted with another SECRET_ENCRYPTION_KEY")
		}
	}
	return nil
}

func normalizeImapAccount(a domain.ImapAccount) domain.ImapAccount {
	a.Name = strings.TrimSpace(a.Name)
	a.Host = strings.ToLower(strings.TrimSpace(a.Host))
	a.Username = strings.TrimSpace(a.Username)
	a.Folder = strings.TrimSpace(a.Folder)
	if a.Folder == "" {
		a.Folder = domain.DefaultImapFolder
	}
	if a.TLSMode == "" {
		a.TLSMode = domain.ImapTLS
	}
	if a.Port == 0 {
		a.Port = 993
		if a.TLSMode != domain.ImapTLS {
			a.Port = 143
		}
	}
	if a.PollInterval == 0 {
		a.PollInterval = domain.DefaultImapPollInterval
	}
	a.ScopeID = strings.ToLower(strings.TrimSpace(a.ScopeID))
	return a
}

func validateImapAccount(a domain.ImapAccount) error {
	for _, f := range []struct {
		name, value string
		maxLen      int
	}{
		{"name", a.Name, domain.MaxImapAccountNameLength},
		{"host", a.Host, domain.MaxImapHostLength},
		{"username", a.Username, domain.MaxImapUsernameLength},
		{"folder", a.Folder, domain.MaxImapFolderLength},
	} {
		if err := checkNotBlank(f.name, f.value); err != nil {
			return err
		}
		if err := checkMaxLen(f.name, f.value, f.maxLen); err != nil {
			return err
		}
	}
	if strings.ContainsAny(a.Host, " /:@?#[]") {
		return fmt.Errorf("%w: host must be a host name or IPv4 address without a scheme or port", domain.ErrInvalid)
	}
	if a.Port < 1 || a.Port > 65535 {
		return fmt.Errorf("%w: port must be between 1 and 65535", domain.ErrInvalid)
	}
	switch a.TLSMode {
	case domain.ImapTLS, domain.ImapStartTLS, domain.ImapNoTLS:
	default:
		return fmt.Errorf("%w: tls_mode must be tls, starttls or none", domain.ErrInvalid)
	}
	if a.PollInterval < domain.MinImapPollInterval || a.PollInterval > domain.MaxImapPollInterval ||
		a.PollInterval%time.Second != 0 {
		return fmt.Errorf("%w: poll_interval must be whole seconds between %d and %d", domain.ErrInvalid,
			int(domain.MinImapPollInterval.Seconds()), int(domain.MaxImapPollInterval.Seconds()))
	}
	return checkRef("scope", a.ScopeID)
}

// FunctionEmailAddressService manages the user functions' email addresses.
// The router restricts it to domain.PermissionImapManage.
type FunctionEmailAddressService struct {
	repo      FunctionEmailAddressRepository
	functions UserFunctionRepository
}

// NewFunctionEmailAddressService creates a FunctionEmailAddressService;
// functions lists the functions an address can be given to.
func NewFunctionEmailAddressService(repo FunctionEmailAddressRepository, functions UserFunctionRepository) *FunctionEmailAddressService {
	return &FunctionEmailAddressService{repo: repo, functions: functions}
}

// Functions lists the user functions by name, for choosing the function of
// an address (the user function list itself is the admin group's).
func (s *FunctionEmailAddressService) Functions(ctx context.Context) ([]domain.UserFunction, error) {
	out, err := s.functions.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing user functions: %w", err)
	}
	if out == nil {
		out = []domain.UserFunction{}
	}
	return out, nil
}

// FunctionEmailAddressPatch is a change of an address.
type FunctionEmailAddressPatch struct {
	FunctionID Field[string]
	Address    Field[string]
}

// List returns every address by address.
func (s *FunctionEmailAddressService) List(ctx context.Context) ([]domain.FunctionEmailAddress, error) {
	out, err := s.repo.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing function email addresses: %w", err)
	}
	if out == nil {
		out = []domain.FunctionEmailAddress{}
	}
	return out, nil
}

// Create adds an address of a function.
func (s *FunctionEmailAddressService) Create(ctx context.Context, a domain.FunctionEmailAddress) (domain.FunctionEmailAddress, error) {
	a, err := normalizeFunctionEmailAddress(domain.FunctionEmailAddress{FunctionID: a.FunctionID, Address: a.Address})
	if err != nil {
		return domain.FunctionEmailAddress{}, err
	}
	out, err := s.repo.Create(ctx, a)
	if err != nil {
		return domain.FunctionEmailAddress{}, fmt.Errorf("creating function email address: %w", err)
	}
	return out, nil
}

// Update changes the address id or moves it to another function.
func (s *FunctionEmailAddressService) Update(ctx context.Context, id string, p FunctionEmailAddressPatch) (domain.FunctionEmailAddress, error) {
	if err := requireID(id); err != nil {
		return domain.FunctionEmailAddress{}, err
	}
	out, err := s.repo.Update(ctx, id, func(a *domain.FunctionEmailAddress) error {
		p.FunctionID.apply(&a.FunctionID)
		p.Address.apply(&a.Address)
		n, err := normalizeFunctionEmailAddress(*a)
		*a = n
		return err
	})
	if err != nil {
		return domain.FunctionEmailAddress{}, fmt.Errorf("updating function email address %q: %w", id, err)
	}
	return out, nil
}

// Delete soft-deletes the address id.
func (s *FunctionEmailAddressService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}
	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting function email address %q: %w", id, err)
	}
	return nil
}

func normalizeFunctionEmailAddress(a domain.FunctionEmailAddress) (domain.FunctionEmailAddress, error) {
	a.FunctionID = strings.ToLower(strings.TrimSpace(a.FunctionID))
	if err := checkRequiredRef("function", a.FunctionID); err != nil {
		return a, err
	}
	addr, err := NormalizeEmailAddress(a.Address)
	if err != nil {
		return a, err
	}
	a.Address = addr
	return a, nil
}

// NormalizeEmailAddress returns raw, a bare address (local@domain), in
// lower case.
func NormalizeEmailAddress(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	parsed, err := mail.ParseAddress(raw)
	if err != nil || parsed.Name != "" || parsed.Address != raw || strings.ContainsAny(raw, " \t<>") {
		return "", fmt.Errorf("%w: address must be a bare email address such as name@example.org", domain.ErrInvalid)
	}
	if len(raw) > domain.MaxEmailAddressLength {
		return "", fmt.Errorf("%w: address is longer than %d characters", domain.ErrInvalid, domain.MaxEmailAddressLength)
	}
	return strings.ToLower(raw), nil
}

// InboundEmailService reads an account's mail log, retries mails and serves
// their .eml. The router restricts it to domain.PermissionImapManage.
type InboundEmailService struct {
	repo     InboundEmailRepository
	accounts ImapAccountRepository
	blobs    BlobStore
	ingest   *EmailIngest
}

// NewInboundEmailService creates an InboundEmailService.
func NewInboundEmailService(repo InboundEmailRepository, accounts ImapAccountRepository, blobs BlobStore,
	ingest *EmailIngest,
) *InboundEmailService {
	return &InboundEmailService{repo: repo, accounts: accounts, blobs: blobs, ingest: ingest}
}

// List returns a page of the mails of the account accountID (deleted
// accounts included, so their log stays readable), newest first.
func (s *InboundEmailService) List(ctx context.Context, f domain.InboundEmailFilter) ([]domain.InboundEmail, string, error) {
	if err := requireID(f.AccountID); err != nil {
		return nil, "", err
	}
	switch f.Status {
	case "", domain.EmailImported, domain.EmailPartial, domain.EmailUnmatched, domain.EmailFailed, domain.EmailTooLarge:
	default:
		return nil, "", fmt.Errorf("%w: status must be imported, partial, unmatched, failed or too_large", ErrInvalidFilter)
	}
	p, want, err := normalizePage(f.Page)
	if err != nil {
		return nil, "", err
	}
	f.Page = p
	list, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, "", fmt.Errorf("listing inbound emails: %w", err)
	}
	list, next := pageOf(list, want, func(e domain.InboundEmail) string { return e.ID })
	return list, next, nil
}

// get returns the mail id of the account accountID.
func (s *InboundEmailService) get(ctx context.Context, accountID, id string) (domain.InboundEmail, error) {
	if err := requireID(accountID); err != nil {
		return domain.InboundEmail{}, err
	}
	if err := requireID(id); err != nil {
		return domain.InboundEmail{}, err
	}
	e, err := s.repo.Get(ctx, id)
	if err == nil && e.AccountID != accountID {
		err = fmt.Errorf("%w: inbound email %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return domain.InboundEmail{}, fmt.Errorf("loading inbound email %q: %w", id, err)
	}
	return e, nil
}

// Retry imports the failed or unmatched mail id of the account again from
// its stored .eml, with the current addresses and functions.
func (s *InboundEmailService) Retry(ctx context.Context, accountID, id string) (domain.InboundEmail, error) {
	e, err := s.get(ctx, accountID, id)
	if err != nil {
		return domain.InboundEmail{}, err
	}
	if !e.Status.Retryable() {
		return domain.InboundEmail{}, fmt.Errorf("%w: only a failed or unmatched mail can be retried", domain.ErrConflict)
	}
	a, err := s.accounts.Get(ctx, accountID)
	if err != nil {
		return domain.InboundEmail{}, fmt.Errorf("loading IMAP account %q: %w", accountID, err)
	}
	return s.ingest.Retry(ctx, a, e)
}

// OpenRaw returns the mail id of the account with its .eml. The caller
// must close it.
func (s *InboundEmailService) OpenRaw(ctx context.Context, accountID, id string) (domain.InboundEmail, io.ReadSeekCloser, error) {
	e, err := s.get(ctx, accountID, id)
	if err != nil {
		return domain.InboundEmail{}, nil, err
	}
	if e.RawDigest == "" {
		return domain.InboundEmail{}, nil, fmt.Errorf("%w: the mail was too large to fetch", domain.ErrNotFound)
	}
	content, err := s.blobs.Open(ctx, e.RawDigest)
	if err != nil {
		return domain.InboundEmail{}, nil, fmt.Errorf("opening the .eml of inbound email %q: %w", id, err)
	}
	return e, content, nil
}
