package app

import (
	"strings"

	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/models"
)

// AgentPolicy maps the configured agent bounds into the domain policy.
// Unknown tier names are ignored rather than widening anything.
func AgentPolicy(cfg *config.Config) models.AgentPolicy {
	if cfg == nil {
		return models.AgentPolicy{Tiers: []models.AgentTier{models.AgentTierRead, models.AgentTierDraft}, RedactSecrets: true}
	}
	agent := cfg.Agent
	policy := models.AgentPolicy{
		Accounts:          append([]string(nil), agent.Accounts...),
		ExcludeLabels:     append([]string(nil), agent.ExcludeLabels...),
		ApproveOrganize:   agent.ApproveOrganize,
		AllowedRecipients: append([]string(nil), agent.AllowedRecipients...),
		MaxSendsPerHour:   agent.MaxSendsPerHour,
		RedactSecrets:     agent.RedactSecrets,
		MaxBodyChars:      agent.MaxBodyChars,
	}
	for _, tier := range agent.Tiers {
		switch models.AgentTier(strings.ToLower(strings.TrimSpace(tier))) {
		case models.AgentTierRead:
			policy.Tiers = append(policy.Tiers, models.AgentTierRead)
		case models.AgentTierDraft:
			policy.Tiers = append(policy.Tiers, models.AgentTierDraft)
		case models.AgentTierOrganize:
			policy.Tiers = append(policy.Tiers, models.AgentTierOrganize)
		case models.AgentTierSend:
			policy.Tiers = append(policy.Tiers, models.AgentTierSend)
		}
	}
	return policy
}
