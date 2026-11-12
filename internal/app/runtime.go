package app

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/adapters/ai/aiutil"
	"github.com/kriuchkov/postero/internal/adapters/ai/anthropic"
	"github.com/kriuchkov/postero/internal/adapters/ai/command"
	"github.com/kriuchkov/postero/internal/adapters/ai/gemini"
	"github.com/kriuchkov/postero/internal/adapters/ai/openai"
	"github.com/kriuchkov/postero/internal/adapters/crypto/gpg"
	"github.com/kriuchkov/postero/internal/adapters/mail/imap"
	"github.com/kriuchkov/postero/internal/adapters/mail/smtp"
	"github.com/kriuchkov/postero/internal/adapters/mail/unsubscribe"
	filestore "github.com/kriuchkov/postero/internal/adapters/storage/file"
	"github.com/kriuchkov/postero/internal/adapters/storage/sqlite"
	"github.com/kriuchkov/postero/internal/config"
	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
	"github.com/kriuchkov/postero/internal/services/assistant"
	"github.com/kriuchkov/postero/internal/services/message"
)

// Storage backends, as storage.backend names them.
const (
	backendSQLite = "sqlite"
	backendFile   = "file"
)

func LoadConfig() (*config.Config, error) {
	return config.LoadConfig()
}

func NewMessageRepository() (ports.MessageRepository, *config.Config, error) {
	cfg, err := config.LoadConfig()
	if err != nil {
		return nil, nil, errors.Wrap(err, "load config")
	}

	dataPath := dataDir(cfg)
	if err := os.MkdirAll(dataPath, 0o700); err != nil {
		return nil, nil, errors.Wrap(err, "create data directory")
	}

	var repo ports.MessageRepository
	backend := config.StorageBackend(cfg)
	switch backend {
	case backendSQLite:
		repo, err = sqlite.NewRepository(filepath.Join(dataPath, "postero.db"))
		if err != nil {
			return nil, nil, errors.Wrap(err, "create sqlite repository")
		}
	case backendFile:
		repo, err = filestore.NewRepository(filepath.Join(dataPath, "messages"))
		if err != nil {
			return nil, nil, errors.Wrap(err, "create file repository")
		}
	default:
		return nil, nil, errors.Errorf("unsupported storage backend %q", backend)
	}

	trackStore(repo)
	return repo, cfg, nil
}

// dataDir is where the local store (and the file-backed agent ledger) lives.
func dataDir(cfg *config.Config) string {
	if cfg != nil && cfg.DataPath != "" {
		return cfg.DataPath
	}
	return filepath.Join(".", ".postero")
}

func NewMessageService() (ports.MessageService, *config.Config, error) {
	service, _, cfg, err := NewMessageServiceWithStore()
	return service, cfg, err
}

// NewMessageServiceWithStore also exposes the backing repository so callers
// (e.g. the TUI sync flow) can persist messages through the same store.
func NewMessageServiceWithStore() (ports.MessageService, ports.MessageRepository, *config.Config, error) {
	repo, cfg, err := NewMessageRepository()
	if err != nil {
		return nil, nil, nil, err
	}

	service := message.NewServiceWithTransports(repo, smtpFactory(cfg), imapFactory(cfg)).
		WithUnsubscribeClient(unsubscribe.NewClient()).
		WithCrypto(gpg.New())
	return service, repo, cfg, nil
}

func NewDraftAssistant() (ports.DraftAssistant, *config.Config, error) {
	cfg, err := config.LoadConfig()
	if err != nil {
		return nil, nil, errors.Wrap(err, "load config")
	}
	service, err := NewDraftAssistantWithConfig(cfg)
	if err != nil {
		return nil, nil, err
	}
	return service, cfg, nil
}

func NewDraftAssistantWithConfig(cfg *config.Config) (ports.DraftAssistant, error) {
	if cfg == nil {
		return nil, errors.New("config is required")
	}
	if len(cfg.AI.Providers) == 0 || len(cfg.AI.Templates) == 0 {
		return nil, errors.New("ai providers and templates must be configured")
	}

	httpClient := &http.Client{Timeout: 60 * time.Second}
	providers := make(map[string]ports.PromptCompletionProvider, len(cfg.AI.Providers))
	for name, providerCfg := range cfg.AI.Providers {
		provider, err := newAIProvider(name, providerCfg, httpClient)
		if err != nil {
			return nil, err
		}
		providers[name] = provider
	}

	return assistant.NewService(aiSettingsFromConfig(cfg.AI), providers), nil
}

// newAIProvider builds the completion provider for one configured AI provider.
// Every AI capability (drafting, digests, triage) goes through here, so a new
// provider type is registered once.
func newAIProvider(name string, providerCfg config.AIProviderConfig, httpClient *http.Client) (ports.PromptCompletionProvider, error) {
	opts := aiProviderOptions(providerCfg)
	switch strings.ToLower(strings.TrimSpace(providerCfg.Type)) {
	case "openai":
		return openai.NewProvider(opts, httpClient), nil
	case "gemini":
		return gemini.NewProvider(opts, httpClient), nil
	case "anthropic", "claude":
		return anthropic.NewProvider(opts, httpClient), nil
	case "command", "openclaw":
		return command.NewProvider(opts), nil
	default:
		return nil, errors.Errorf("unsupported ai provider type %q for provider %q", providerCfg.Type, name)
	}
}

// aiProviderOptions maps the infrastructure provider config into the adapter-owned
// transport options, keeping the provider adapters free of the config package.
func aiProviderOptions(cfg config.AIProviderConfig) aiutil.Options {
	return aiutil.Options{BaseURL: cfg.BaseURL, APIKey: cfg.APIKey(), Command: cfg.Command}
}

// aiSettingsFromConfig maps the infrastructure AI config into the provider-neutral
// domain settings the assistant service consumes, keeping the service free of any
// dependency on the config package.
func aiSettingsFromConfig(cfg config.AIConfig) models.AISettings {
	settings := models.AISettings{
		DefaultComposeTemplate: cfg.DefaultComposeTemplate,
		DefaultReplyTemplate:   cfg.DefaultReplyTemplate,
		DefaultDigestTemplate:  cfg.DefaultDigestTemplate,
		Providers:              make(map[string]models.AIProviderSettings, len(cfg.Providers)),
		Templates:              make(map[string]models.AITemplate, len(cfg.Templates)),
	}
	for name, provider := range cfg.Providers {
		settings.Providers[name] = models.AIProviderSettings{Model: provider.Model}
	}
	for name, template := range cfg.Templates {
		settings.Templates[name] = models.AITemplate{
			Mode:         template.Mode,
			Provider:     template.Provider,
			SystemPrompt: template.SystemPrompt,
			Prompt:       template.Prompt,
			Temperature:  template.Temperature,
		}
	}
	return settings
}

// NewInboxSummarizer wires the digest capability. It is the same assistant
// service as the draft assistant — one AI configuration, two capabilities —
// exposed through its own port so callers ask for exactly what they need.
func NewInboxSummarizer() (ports.InboxSummarizer, *config.Config, error) {
	cfg, err := config.LoadConfig()
	if err != nil {
		return nil, nil, errors.Wrap(err, "load config")
	}
	service, err := NewDraftAssistantWithConfig(cfg)
	if err != nil {
		return nil, nil, err
	}
	summarizer, ok := service.(ports.InboxSummarizer)
	if !ok {
		return nil, nil, errors.New("the configured assistant cannot summarize mail")
	}
	return summarizer, cfg, nil
}

func DefaultSender(cfg *config.Config) (string, string) {
	account, ok := ResolveAccount(cfg, "")
	if !ok {
		return "", ""
	}
	return account.Name, account.Email
}

func ResolveAccount(cfg *config.Config, selector string) (config.AccountConfig, bool) {
	if cfg == nil || len(cfg.Accounts) == 0 {
		return config.AccountConfig{}, false
	}
	if strings.TrimSpace(selector) == "" {
		return cfg.Accounts[0], true
	}
	for _, account := range cfg.Accounts {
		if strings.EqualFold(account.Name, selector) || strings.EqualFold(account.Email, selector) {
			return account, true
		}
	}
	return config.AccountConfig{}, false
}

// imapFactory resolves an account into a connected IMAP repository so the
// message service can push local actions (trash moves) back to the server.
// Unknown accounts (e.g. demo mail) resolve to (nil, nil): the action stays
// local-only.
func imapFactory(cfg *config.Config) func(accountID string) (ports.IMAPRepository, error) {
	return func(accountID string) (ports.IMAPRepository, error) {
		account, ok := ResolveAccount(cfg, accountID)
		if !ok {
			return nil, nil
		}

		repo := imap.NewRepository()
		username, password := account.IMAPCredentials()
		if password == "" {
			return nil, coreerrors.PasswordNotConfigured(account.Name)
		}
		if err := repo.Connect(
			context.TODO(),
			account.IMAP.Host,
			account.IMAP.Port,
			username,
			password,
			account.IMAP.AuthType,
			account.IMAP.TLS,
		); err != nil {
			return nil, err
		}
		return repo, nil
	}
}

func smtpFactory(cfg *config.Config) func(accountID string) (ports.SMTPRepository, error) {
	return func(accountID string) (ports.SMTPRepository, error) {
		account, ok := ResolveAccount(cfg, accountID)
		if !ok {
			return nil, nil
		}

		repo := smtp.NewRepository()
		if policy, protect := protectionPolicy(account); protect {
			if smtpRepo, isSMTP := repo.(*smtp.Repository); isSMTP {
				repo = smtpRepo.WithProtection(gpg.New(), policy)
			}
		}
		username, password := account.SMTPCredentials()
		if password == "" {
			return nil, coreerrors.PasswordNotConfigured(account.Name)
		}
		if err := repo.Connect(
			context.TODO(),
			account.SMTP.Host,
			account.SMTP.Port,
			username,
			password,
			account.SMTP.AuthType,
			account.SMTP.TLS,
		); err != nil {
			return nil, err
		}
		return repo, nil
	}
}

// protectionPolicy is how an account protects what it sends: OpenPGP when
// configured, else S/MIME when configured.
func protectionPolicy(account config.AccountConfig) (models.ProtectionPolicy, bool) {
	kind, settings := models.CryptoPGP, account.PGP
	if !settings.Sign && !settings.Encrypt {
		kind, settings = models.CryptoSMIME, account.SMIME
	}
	if !settings.Sign && !settings.Encrypt {
		return models.ProtectionPolicy{}, false
	}
	key := settings.Key
	if key == "" {
		key = account.Email
	}
	return models.ProtectionPolicy{Kind: kind, Key: key, Sign: settings.Sign, Encrypt: settings.Encrypt}, true
}
