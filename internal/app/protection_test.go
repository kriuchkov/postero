package app

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/models"
)

func TestProtectionPolicyPrefersPGPThenSMIME(t *testing.T) {
	t.Parallel()
	_, ok := protectionPolicy(config.AccountConfig{Email: "a@x.example"})
	assert.False(t, ok, "nothing configured: mail goes out as is")

	policy, ok := protectionPolicy(config.AccountConfig{Email: "a@x.example", SMIME: config.PGPConfig{Sign: true}})
	assert.True(t, ok)
	assert.Equal(t, models.ProtectionPolicy{Kind: models.CryptoSMIME, Key: "a@x.example", Sign: true}, policy)

	policy, ok = protectionPolicy(config.AccountConfig{
		Email: "a@x.example",
		PGP:   config.PGPConfig{Encrypt: true, Key: "ABCD1234"},
		SMIME: config.PGPConfig{Sign: true},
	})
	assert.True(t, ok)
	assert.Equal(t, models.ProtectionPolicy{Kind: models.CryptoPGP, Key: "ABCD1234", Encrypt: true}, policy, "PGP wins when both are set")
}
