package containers

import (
	"sync"

	portainer "github.com/portainer/portainer/api"
)

const (
	// maxLogSearches is how many requests may read more than they return at once.
	maxLogSearches = 4
	// maxUserLogSearches keeps one user who is not an administrator from holding
	// every slot. A search counts until its response is written.
	maxUserLogSearches = 2
)

type logSearches struct {
	slots chan struct{}
	mu    sync.Mutex
	users map[portainer.UserID]int
}

func newLogSearches() *logSearches {
	return &logSearches{slots: make(chan struct{}, maxLogSearches), users: map[portainer.UserID]int{}}
}

// start reserves a search for user. scanned frees the server-wide slot once the
// log has been read, so a slow reader of the response does not hold it. done
// must be called when the response has been written.
func (s *logSearches) start(user portainer.UserID, limited bool) (scanned, done func(), ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limited && s.users[user] >= maxUserLogSearches {
		return nil, nil, false
	}
	select {
	case s.slots <- struct{}{}:
	default:
		return nil, nil, false
	}
	s.users[user]++
	scanned = sync.OnceFunc(func() { <-s.slots })
	done = sync.OnceFunc(func() {
		scanned()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.users[user]--; s.users[user] == 0 {
			delete(s.users, user)
		}
	})
	return scanned, done, true
}
