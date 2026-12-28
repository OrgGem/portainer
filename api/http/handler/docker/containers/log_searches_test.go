package containers

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/http/middlewares"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/internal/testhelpers"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"
)

func TestLogSearchLimits(t *testing.T) {
	t.Parallel()
	searches := newLogSearches()
	start := func(user portainer.UserID, limited bool) (func(), func()) {
		t.Helper()
		scanned, done, ok := searches.start(user, limited)
		require.True(t, ok)
		return scanned, done
	}
	refused := func(user portainer.UserID, limited bool) {
		t.Helper()
		_, _, ok := searches.start(user, limited)
		require.False(t, ok)
	}

	// Two responses of one user are still being written.
	scanned1, done1 := start(2, true)
	scanned2, done2 := start(2, true)
	scanned1()
	scanned2()
	refused(2, true)

	// They hold no slot, so everyone else can still search.
	var others []func()
	for user := portainer.UserID(3); user < 3+maxLogSearches; user++ {
		_, done := start(user, true)
		others = append(others, done)
	}
	refused(9, true)
	refused(1, false)
	for _, done := range others {
		done()
	}

	done1()
	done1() // calling twice frees nothing more
	_, done3 := start(2, true)
	refused(2, true)
	done2()
	done3()
	require.Empty(t, searches.users)

	// Administrators share the slots without a limit of their own.
	var admin []func()
	for range maxLogSearches {
		_, done := start(1, false)
		admin = append(admin, done)
	}
	refused(1, false)
	for _, done := range admin {
		done()
	}
	require.Empty(t, searches.users)
}

// stalledWriter is a client that has not taken the response yet.
type stalledWriter struct {
	*httptest.ResponseRecorder
	writing chan struct{}
	read    chan struct{}
}

func (w stalledWriter) Write(b []byte) (int, error) {
	w.writing <- struct{}{}
	<-w.read
	return w.ResponseRecorder.Write(b)
}

// A search gives its server-wide slot back before the response is sent.
func TestUnreadLogResponsesDoNotBlockSearches(t *testing.T) {
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("Api-Version", "1.45")
		case strings.HasSuffix(r.URL.Path, "/json"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"Id":"app","Config":{"Tty":true},"HostConfig":{"LogConfig":{"Type":"json-file"}}}`)
		case strings.HasSuffix(r.URL.Path, "/logs"):
			_, _ = io.WriteString(w, "2026-12-28T00:00:00.000000000Z hello\n")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer daemon.Close()

	_, store := datastore.MustNewTestStore(t, true, false)
	require.NoError(t, store.Endpoint().Create(&portainer.Endpoint{ID: 1, Type: portainer.DockerEnvironment, URL: "tcp://" + strings.TrimPrefix(daemon.URL, "http://")}))
	handler := NewHandler("/docker/{id}/containers", testhelpers.NewTestRequestBouncer(), store, dockerclient.NewClientFactory(nil, nil), nil)
	router := mux.NewRouter()
	router.Use(middlewares.WithEndpoint(store.Endpoint(), "id"))
	router.PathPrefix("/docker/{id}/containers").Handler(handler)

	search := func(w http.ResponseWriter) {
		r := httptest.NewRequest(http.MethodGet, "/docker/1/containers/app/logs?keyword=hello", nil)
		r = r.WithContext(security.StoreTokenData(r, &portainer.TokenData{ID: 1, Role: portainer.AdministratorRole}))
		r = r.WithContext(security.StoreRestrictedRequestContext(r, &security.RestrictedRequestContext{UserID: 1, IsAdmin: true, User: &portainer.User{ID: 1, Role: portainer.AdministratorRole}}))
		router.ServeHTTP(w, r)
	}

	writing, read := make(chan struct{}), make(chan struct{})
	var stalled sync.WaitGroup
	for range maxLogSearches {
		stalled.Go(func() { search(stalledWriter{httptest.NewRecorder(), writing, read}) })
	}
	for range maxLogSearches {
		select {
		case <-writing:
		case <-time.After(10 * time.Second):
			t.Fatal("a search did not reach its response")
		}
	}

	w := httptest.NewRecorder()
	search(w)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "hello")

	close(read)
	stalled.Wait()
}
