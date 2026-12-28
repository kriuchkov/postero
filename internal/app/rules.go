package app

import (
	"github.com/kriuchkov/postero/internal/core/ports"
	"github.com/kriuchkov/postero/internal/services/rules"
)

// NewRuleApplier runs filing rules over the mail already in store.
func NewRuleApplier(store ports.MessageRepository) ports.RuleApplier {
	return rules.NewService(store)
}
