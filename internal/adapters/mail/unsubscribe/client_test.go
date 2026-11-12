package unsubscribe

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOneClickPostsTheRFC8058Body(t *testing.T) {
	t.Parallel()
	var method, contentType, body, cookie string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, contentType, cookie = r.Method, r.Header.Get("Content-Type"), r.Header.Get("Cookie")
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		http.SetCookie(w, &http.Cookie{Name: "track", Value: "1"})
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := newClient(server.Client())
	require.NoError(t, client.OneClick(context.Background(), server.URL+"/u?id=1"))
	require.NoError(t, client.OneClick(context.Background(), server.URL+"/u?id=1"))
	assert.Equal(t, http.MethodPost, method)
	assert.Equal(t, "application/x-www-form-urlencoded", contentType)
	assert.Equal(t, "List-Unsubscribe=One-Click", body)
	assert.Empty(t, cookie, "no cookie is stored or sent back")
}

func TestOneClickRefusesAnythingButHTTPS(t *testing.T) {
	t.Parallel()
	client := newClient(&http.Client{})
	for _, target := range []string{"http://list.example/u", "javascript:alert(1)", "https:///nohost", "mailto:a@b"} {
		assert.Errorf(t, client.OneClick(context.Background(), target), "%q must be refused", target)
	}
}

func TestOneClickDoesNotFollowRedirectsAndReportsFailures(t *testing.T) {
	t.Parallel()
	followed := false
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/moved":
			http.Redirect(w, r, "/landing", http.StatusFound)
		case "/landing":
			followed = true
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	client := newClient(server.Client())
	require.Error(t, client.OneClick(context.Background(), server.URL+"/moved"), "a redirect is not a confirmation")
	assert.False(t, followed, "the redirect target is never visited")
	assert.ErrorContains(t, client.OneClick(context.Background(), server.URL+"/broken"), "HTTP 500")
}
