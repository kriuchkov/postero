package app

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-faster/errors"

	filestore "github.com/kriuchkov/postero/internal/adapters/storage/file"
	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
	"github.com/kriuchkov/postero/internal/services/agent"
	"github.com/kriuchkov/postero/internal/services/triage"
)

const (
	// triageTemplateMode marks an AI template written for triage, so one can
	// be found without naming it in agent.triage_template.
	triageTemplateMode = "triage"
	// triageHTTPTimeout bounds one triage model call. A triage prompt carries
	// up to twenty messages, several times a draft prompt, so it gets longer
	// than the drafting timeout.
	triageHTTPTimeout = 3 * time.Minute
)

// agentLedgerSource is implemented by stores that keep the agent ledger next
// to the mail (the sqlite repository).
type agentLedgerSource interface {
	AgentLedger() (ports.AgentLedger, error)
}

// NewAgentLedger opens where agent proposals and the audit log are kept: in the
// message database for the sqlite backend, under the data directory for the
// file backend. It lives as long as the store does.
func NewAgentLedger(cfg *config.Config, store ports.MessageRepository) (ports.AgentLedger, error) {
	if source, ok := store.(agentLedgerSource); ok {
		ledger, err := source.AgentLedger()
		if err != nil {
			return nil, errors.Wrap(err, "open agent ledger")
		}
		return ledger, nil
	}
	switch backend := config.StorageBackend(cfg); backend {
	case backendFile:
		ledger, err := filestore.NewAgentLedger(dataDir(cfg))
		if err != nil {
			return nil, errors.Wrap(err, "open agent ledger")
		}
		return ledger, nil
	default:
		return nil, errors.Errorf("the %q store cannot keep an agent ledger", backend)
	}
}

// NewAgentService wires the agent boundary: the message service, the ledger
// next to the store, and the policy from the config. It is what an MCP client
// talks to and what a human decides proposals through.
func NewAgentService(cfg *config.Config, messages ports.MessageService, store ports.MessageRepository) (ports.AgentService, error) {
	if messages == nil || store == nil {
		return nil, errors.New("agent service needs a message service and a store")
	}
	ledger, err := NewAgentLedger(cfg, store)
	if err != nil {
		return nil, err
	}
	return agent.NewService(messages, ledger, agentPolicy(cfg)).WithSender(agentSender(cfg)), nil
}

// agentPolicy is AgentPolicy with agent.accounts spelled the way the accounts
// are configured. Mail is stored under the configured name and the store
// matches it exactly, so "Personal" in agent.accounts — or the account's email
// address — would let the agent read that account's mail by id yet find none
// of it in a search.
func agentPolicy(cfg *config.Config) models.AgentPolicy {
	policy := AgentPolicy(cfg)
	for i, name := range policy.Accounts {
		if strings.TrimSpace(name) == "" {
			continue
		}
		if account, ok := ResolveAccount(cfg, strings.TrimSpace(name)); ok {
			policy.Accounts[i] = account.Name
		}
	}
	return policy
}

// agentSender resolves the address an agent's draft or unsubscribe mail leaves
// from: the account's configured email ("" is the default account), as the
// CLI's own compose and unsubscribe commands use.
func agentSender(cfg *config.Config) func(accountID string) string {
	return func(accountID string) string {
		account, ok := ResolveAccount(cfg, accountID)
		if !ok {
			return ""
		}
		return account.Email
	}
}

// TriageOnNewMail reports whether background triage (the menu bar icon, on new
// mail) is switched on: a triage template named explicitly — spending tokens
// unasked is opt-in — and a policy that lets triage read and then do something.
func TriageOnNewMail(cfg *config.Config) bool {
	if cfg == nil || strings.TrimSpace(cfg.Agent.TriageTemplate) == "" {
		return false
	}
	policy := AgentPolicy(cfg)
	return policy.Allows(models.AgentTierRead) &&
		(policy.Allows(models.AgentTierOrganize) || policy.Allows(models.AgentTierDraft))
}

// NewTriage builds the triage pass over its own agent service: the configured
// policy with ApproveOrganize forced on, so whatever the model suggests waits
// for a human, whatever the policy says for MCP clients. It shares the ledger,
// so its proposals and audit entries sit next to everyone else's.
func NewTriage(cfg *config.Config, messages ports.MessageService, store ports.MessageRepository) (ports.Triager, error) {
	if messages == nil || store == nil {
		return nil, errors.New("triage needs a message service and a store")
	}
	provider, settings, err := triageProvider(cfg)
	if err != nil {
		return nil, err
	}
	run, err := buildTriage(cfg, messages, store, provider, settings)
	if err != nil {
		return nil, err
	}
	return run, nil
}

// buildTriage is NewTriage past the provider lookup.
func buildTriage(
	cfg *config.Config,
	messages ports.MessageService,
	store ports.MessageRepository,
	provider ports.PromptCompletionProvider,
	settings triage.Settings,
) (*triage.Runner, error) {
	ledger, err := NewAgentLedger(cfg, store)
	if err != nil {
		return nil, err
	}
	policy := agentPolicy(cfg)
	policy.ApproveOrganize = true
	service := agent.NewService(messages, ledger, policy).WithSender(agentSender(cfg))
	return triage.NewRunner(service, ledger, provider, settings), nil
}

// triageProvider resolves the AI template triage uses into a provider and the
// triage settings. The template's prompt is not used — triage builds its own,
// with the mail fenced as data — but its provider, temperature and system
// prompt (the persona; the security rules are always appended) are.
func triageProvider(cfg *config.Config) (ports.PromptCompletionProvider, triage.Settings, error) {
	template, err := triageTemplate(cfg)
	if err != nil {
		return nil, triage.Settings{}, err
	}
	name := strings.TrimSpace(template.Provider)
	if name == "" {
		return nil, triage.Settings{}, errors.New("the triage template does not name a provider")
	}
	providerCfg, ok := cfg.AI.Providers[name]
	if !ok {
		return nil, triage.Settings{}, errors.Errorf("ai provider %q used for triage is not configured", name)
	}
	provider, err := newAIProvider(name, providerCfg, &http.Client{Timeout: triageHTTPTimeout})
	if err != nil {
		return nil, triage.Settings{}, err
	}
	return provider, triage.Settings{
		Model:        strings.TrimSpace(providerCfg.Model),
		SystemPrompt: template.SystemPrompt,
		Temperature:  template.Temperature,
	}, nil
}

// triageTemplate picks the template: the one agent.triage_template names, else
// the only template with mode "triage", else — with a single provider
// configured — that provider with the built-in persona.
func triageTemplate(cfg *config.Config) (config.AITemplateConfig, error) {
	if cfg == nil {
		return config.AITemplateConfig{}, errors.New("config is required")
	}
	if name := strings.TrimSpace(cfg.Agent.TriageTemplate); name != "" {
		template, ok := cfg.AI.Templates[name]
		if !ok {
			return config.AITemplateConfig{}, errors.Errorf("agent.triage_template %q is not one of ai.templates", name)
		}
		return template, nil
	}

	var names []string
	for name, template := range cfg.AI.Templates {
		if strings.EqualFold(strings.TrimSpace(template.Mode), triageTemplateMode) {
			names = append(names, name)
		}
	}
	switch len(names) {
	case 0:
	case 1:
		return cfg.AI.Templates[names[0]], nil
	default:
		slices.Sort(names)
		return config.AITemplateConfig{}, errors.Errorf(
			"several ai templates have mode triage (%s): name one in agent.triage_template", strings.Join(names, ", "))
	}

	if len(cfg.AI.Providers) == 1 {
		for name := range cfg.AI.Providers {
			return config.AITemplateConfig{Provider: name}, nil
		}
	}
	return config.AITemplateConfig{}, errors.New(
		"no ai template for triage: set agent.triage_template to one of ai.templates (see postero.yaml.example)")
}
