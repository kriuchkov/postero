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

func TestOneClickPostsAgainToAMovedEndpoint(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		var method, body, cookie string
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/old":
				http.SetCookie(w, &http.Cookie{Name: "track", Value: "1"})
				http.Redirect(w, r, "/new?id=1", status)
			case "/new":
				data, _ := io.ReadAll(r.Body)
				method, body, cookie = r.Method, string(data), r.Header.Get("Cookie")
				w.WriteHeader(http.StatusAccepted)
			}
		}))
		client := newClient(server.Client())
		require.NoErrorf(t, client.OneClick(context.Background(), server.URL+"/old"), "HTTP %d", status)
		assert.Equalf(t, http.MethodPost, method, "HTTP %d: the moved endpoint gets the POST, not a GET", status)
		assert.Equalf(t, "List-Unsubscribe=One-Click", body, "HTTP %d", status)
		assert.Emptyf(t, cookie, "HTTP %d: no cookie follows the redirect", status)
		server.Close()
	}
}

func TestOneClickTakesSeeOtherAsDoneWithoutFetchingThePage(t *testing.T) {
	t.Parallel()
	fetched := false
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/u":
			http.Redirect(w, r, "/thanks", http.StatusSeeOther)
		case "/thanks":
			fetched = true
		}
	}))
	defer server.Close()

	client := newClient(server.Client())
	require.NoError(t, client.OneClick(context.Background(), server.URL+"/u"))
	assert.False(t, fetched, "the result page is never visited")
}

func TestOneClickRefusesBadRedirectsAndReportsFailures(t *testing.T) {
	t.Parallel()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/plain":
			http.Redirect(w, r, "http://list.example/u", http.StatusMovedPermanently)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/nowhere":
			w.WriteHeader(http.StatusMovedPermanently)
		case "/gone":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	client := newClient(server.Client())
	require.ErrorContains(t, client.OneClick(context.Background(), server.URL+"/plain"), "non-https")
	require.ErrorContains(t, client.OneClick(context.Background(), server.URL+"/loop"), "keeps redirecting")
	require.ErrorContains(t, client.OneClick(context.Background(), server.URL+"/nowhere"), "without a usable address")

	err := client.OneClick(context.Background(), server.URL+"/gone")
	var status *StatusError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, http.StatusNotFound, status.Status)
	assert.Contains(t, err.Error(), "answered 404 Not Found")
	assert.ErrorContains(t, client.OneClick(context.Background(), server.URL+"/broken"), "answered 500 Internal Server Error")
}
