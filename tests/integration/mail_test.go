package integration

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/kriuchkov/postero/internal/adapters/mail/imap"
	"github.com/kriuchkov/postero/internal/adapters/mail/smtp"
	"github.com/kriuchkov/postero/internal/core/models"
)

func setupGreenMail(t *testing.T) (testcontainers.Container, int, int) {
	ctx := context.Background()
	req := testcontainers.ContainerRequest{
		Image:        "greenmail/standalone:2.1.8",
		ExposedPorts: []string{"3025/tcp", "3143/tcp", "8080/tcp"},
		Env: map[string]string{
			"GREENMAIL_OPTS": "-Dgreenmail.setup.test.smtp -Dgreenmail.setup.test.imap -Dgreenmail.hostname=0.0.0.0 -Dgreenmail.users=tester:secret@test.local -Dgreenmail.users.login=email",
		},
		WaitingFor: wait.ForHTTP("/api/service/readiness").WithPort("8080/tcp").WithStartupTimeout(2 * time.Minute),
	}

	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	require.NoError(t, err)

	host, err := container.Host(ctx)
	require.NoError(t, err)
	_ = host

	smtpPortObj, err := container.MappedPort(ctx, "3025")
	require.NoError(t, err)

	imapPortObj, err := container.MappedPort(ctx, "3143")
	require.NoError(t, err)

	smtpPort, _ := strconv.Atoi(smtpPortObj.Port())
	imapPort, _ := strconv.Atoi(imapPortObj.Port())

	return container, smtpPort, imapPort
}

func TestMailIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	container, smtpPort, imapPort := setupGreenMail(t)
	defer func() {
		require.NoError(t, container.Terminate(context.Background()))
	}()

	ctx := context.Background()

	// Test Negative Scenario: Bad Login
	t.Run("InvalidIMAPLogin", func(t *testing.T) {
		imapRepo := imap.NewRepository()
		err := imapRepo.Connect(ctx, "127.0.0.1", imapPort, "tester@test.local", "badpassword", "plain", false)
		require.Error(t, err, "Expected error on connect with bad password")
		assert.Contains(t, err.Error(), "LOGIN failed", "Error should indicate auth failure")
	})

	t.Run("InvalidSMTPSend", func(t *testing.T) {
		smtpRepo := smtp.NewRepository()
		err := smtpRepo.Connect(ctx, "127.0.0.1", smtpPort, "tester@test.local", "badpassword", "plain", false)
		require.NoError(t, err, "Connect may pass without auth in some implementations")

		msg := &models.Message{
			ID:        "bad-auth-msg",
			AccountID: "local",
			Subject:   "Bad Auth",
			From:      "tester@test.local",
			To:        []string{"tester@test.local"},
		}
		err = smtpRepo.Send(ctx, msg)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "smtp auth")
	})

	// Test Negative Scenario: Missing TLS on Greenmail
	t.Run("TLSError", func(t *testing.T) {
		imapRepo := imap.NewRepository()
		// Try to connect with TLS enabled on a non-TLS port
		err := imapRepo.Connect(ctx, "127.0.0.1", imapPort, "tester@test.local", "secret", "plain", true)
		require.Error(t, err)
	})

	// Test Positive Scenario: Send Mail
	t.Run("SendAndSyncMail", func(t *testing.T) {
		smtpRepo := smtp.NewRepository()
		err := smtpRepo.Connect(ctx, "127.0.0.1", smtpPort, "tester@test.local", "secret", "plain", false)
		require.NoError(t, err)

		uid := fmt.Sprintf("test-%d", time.Now().UnixNano())
		msg := &models.Message{
			AccountID: "local",
			ID:        uid,
			Subject:   "Smoke Test",
			From:      "tester@test.local",
			To:        []string{"tester@test.local"},
			Date:      time.Now(),
		}

		err = smtpRepo.Send(ctx, msg)
		require.NoError(t, err)

		err = smtpRepo.Disconnect(ctx)
		require.NoError(t, err)

		// Give greenmail a second to process
		time.Sleep(1 * time.Second)

		// Sync mail
		imapRepo := imap.NewRepository()
		err = imapRepo.Connect(ctx, "127.0.0.1", imapPort, "tester@test.local", "secret", "plain", false)
		require.NoError(t, err)
		defer imapRepo.Disconnect(ctx)

		messages, err := imapRepo.Fetch(ctx, "INBOX", 10)
		require.NoError(t, err)

		assert.NotEmpty(t, messages)

		found := false
		for _, m := range messages {
			if m.Subject == "Smoke Test" {
				found = true
				break
			}
		}
		assert.True(t, found, "Sent message should be found via IMAP")
	})

	// Replies thread on the server side too, and an idling connection wakes
	// up when they arrive.
	t.Run("ReplyThreadsAndIdleWakes", func(t *testing.T) {
		watcher := imap.NewRepository().(*imap.Repository)
		require.NoError(t, watcher.Connect(ctx, "127.0.0.1", imapPort, "tester@test.local", "secret", "plain", false))
		defer watcher.Disconnect(ctx)
		// IDLE, or go-imap's polling fallback when a server lacks it.
		watchCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		woke := make(chan error, 1)
		go func() { woke <- watcher.WaitForMail(watchCtx, "INBOX") }()
		time.Sleep(time.Second)

		smtpRepo := smtp.NewRepository()
		require.NoError(t, smtpRepo.Connect(ctx, "127.0.0.1", smtpPort, "tester@test.local", "secret", "plain", false))
		suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
		original := &models.Message{
			ID: "orig-" + suffix, Subject: "Thread root " + suffix, From: "tester@test.local", To: []string{"tester@test.local"},
			Meta: models.MessageMeta{MessageID: "orig-" + suffix + "@test.local"},
		}
		require.NoError(t, smtpRepo.Send(ctx, original))
		inReplyTo, references := models.ReplyHeaders(original)
		reply := &models.Message{
			ID: "reply-" + suffix, Subject: "Re: Thread root " + suffix, From: "tester@test.local", To: []string{"tester@test.local"},
			Meta: models.MessageMeta{MessageID: "reply-" + suffix + "@test.local", InReplyTo: inReplyTo, References: references},
		}
		require.NoError(t, smtpRepo.Send(ctx, reply))

		require.NoError(t, <-woke, "the idling connection must wake up for new mail")

		reader := imap.NewRepository()
		require.NoError(t, reader.Connect(ctx, "127.0.0.1", imapPort, "tester@test.local", "secret", "plain", false))
		defer reader.Disconnect(ctx)
		time.Sleep(time.Second)
		messages, err := reader.Fetch(ctx, "INBOX", 20)
		require.NoError(t, err)
		var fetched *models.Message
		for _, m := range messages {
			if m.Subject == reply.Subject {
				fetched = m
			}
		}
		require.NotNil(t, fetched, "the reply must arrive")
		assert.Equal(t, "orig-"+suffix+"@test.local", fetched.Meta.InReplyTo)
		assert.Equal(t, "<orig-"+suffix+"@test.local>", fetched.ThreadID, "the reply is filed under the conversation's root")
	})

	// Test Positive Scenario: server-side trash move (delete propagation).
	t.Run("MoveToTrash", func(t *testing.T) {
		imapRepo := imap.NewRepository()
		err := imapRepo.Connect(ctx, "127.0.0.1", imapPort, "tester@test.local", "secret", "plain", false)
		require.NoError(t, err)
		defer imapRepo.Disconnect(ctx)

		inbox, err := imapRepo.Fetch(ctx, "INBOX", 10)
		require.NoError(t, err)
		require.NotEmpty(t, inbox, "the SendAndSyncMail message must still be in INBOX")

		victim := inbox[0]
		require.NotZero(t, victim.UID, "fetched messages must carry their server UID")
		require.Equal(t, "INBOX", victim.Mailbox)

		trash, err := imapRepo.MoveToTrash(ctx, victim.Mailbox, victim.UID)
		require.NoError(t, err)
		require.NotEmpty(t, trash)

		inboxAfter, err := imapRepo.Fetch(ctx, "INBOX", 10)
		require.NoError(t, err)
		for _, m := range inboxAfter {
			assert.NotEqual(t, victim.UID, m.UID, "moved message must leave INBOX on the server")
		}

		trashed, err := imapRepo.Fetch(ctx, trash, 10)
		require.NoError(t, err)
		found := false
		for _, m := range trashed {
			if m.Subject == victim.Subject {
				found = true
				break
			}
		}
		assert.True(t, found, "moved message must appear in the server trash mailbox")
	})
}
