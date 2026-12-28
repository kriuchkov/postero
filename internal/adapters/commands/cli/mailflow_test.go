package cli

import (
	"testing"

	"github.com/go-faster/errors"
	"github.com/stretchr/testify/assert"

	"github.com/kriuchkov/postero/internal/core/models"
)

func TestFailedUnsubscribeNamesTheListsOtherWays(t *testing.T) {
	t.Parallel()
	failure := errors.New("list.example answered 404 Not Found")
	both := &models.Unsubscribe{HTTPS: "https://list.example/u", Mailto: "mailto:leave@list.example", OneClick: true}
	assert.Equal(t,
		"one-click unsubscribe failed (the list also offers --via mail or --via page): list.example answered 404 Not Found",
		withOtherWays(failure, both, models.UnsubscribeOneClick).Error())

	mailOnly := &models.Unsubscribe{Mailto: "mailto:leave@list.example"}
	assert.Equal(t, failure, withOtherWays(failure, mailOnly, models.UnsubscribeMail), "nothing else to offer")
	assert.Equal(t, "one-click, mail, page", unsubscribeWays(both))
}
