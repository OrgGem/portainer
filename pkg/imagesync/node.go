package imagesync

import (
	"context"
	"crypto/subtle"
	"io"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/portainer/portainer/api/logs"

	"github.com/segmentio/encoding/json"
)

const (
	ticketWait  = 15 * time.Minute
	keepResults = time.Hour
	idleLimit   = 5 * time.Minute
	// maxEntries bounds what an Agent remembers. Older results make room.
	maxEntries = 64
	// A send nobody asks about any more is stopped: the Server that started it
	// restarted or lost the Agent, and would start the next one beside it.
	unpolledLimit = time.Minute
)

var validID = regexp.MustCompile(`^[a-f0-9]{32}$`)

type ticket struct {
	Ticket
	state, err string
	received   Progress
	changed    time.Time
}

type send struct {
	state, err string
	progress   Progress
	cancel     context.CancelFunc
	changed    time.Time
	polled     time.Time
}

// Node is the image sync side of an Agent. Its handlers must be served behind
// the Agent's signature check, except Ping and Receive.
type Node struct {
	engine  *Engine
	mu      sync.Mutex
	tickets map[string]*ticket
	sends   map[string]*send
	// unpolled is unpolledLimit, shorter in tests.
	unpolled time.Duration
}

// NewNode serves the daemon behind engine.
func NewNode(engine *Engine) *Node {
	return &Node{engine: engine, tickets: map[string]*ticket{}, sends: map[string]*send{}, unpolled: unpolledLimit}
}

func reply(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, code int, message string) {
	reply(w, code, Status{State: StateFailed, Error: message})
}

func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(value) != nil {
		fail(w, http.StatusBadRequest, "invalid request")
		return false
	}
	return true
}

// prune drops what nobody is waiting for. The caller holds the lock.
func (n *Node) prune() {
	for id, t := range n.tickets {
		if (t.state == StateWaiting && time.Since(t.changed) > ticketWait) ||
			((t.state == StateDone || t.state == StateFailed) && time.Since(t.changed) > keepResults) {
			delete(n.tickets, id)
		}
	}
	for id, s := range n.sends {
		if s.state != StateRunning && time.Since(s.changed) > keepResults {
			delete(n.sends, id)
		}
	}
}

// makeRoom drops the oldest entry that is not running once the map is full,
// preferring finished ones. It reports whether another entry fits. The caller
// holds the lock.
func makeRoom[T any](entries map[string]T, describe func(T) (string, time.Time)) bool {
	if len(entries) < maxEntries {
		return true
	}
	var oldest string
	var finished bool
	var at time.Time
	for id, entry := range entries {
		state, changed := describe(entry)
		if state == StateRunning {
			continue
		}
		done := state != StateWaiting
		if oldest == "" || (done && !finished) || (done == finished && changed.Before(at)) {
			oldest, finished, at = id, done, changed
		}
	}
	if oldest == "" {
		return false
	}
	delete(entries, oldest)
	return true
}

// Info reports that this Agent can sync images.
func (n *Node) Info(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusOK, map[string]int{"Version": Version})
}

// Ping lets a peer check that it can connect. It says nothing else.
func (n *Node) Ping(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

// Probe checks that a peer can be reached from this host.
func (n *Node) Probe(w http.ResponseWriter, r *http.Request) {
	var request Send
	if !decode(w, r, &request) {
		return
	}
	status := Status{State: StateDone}
	if err := Probe(r.Context(), request.URL, request.CertSHA256); err != nil {
		status = Status{State: StateFailed, Error: err.Error()}
	}
	reply(w, http.StatusOK, status)
}

// totalHeader announces the size of the archive in an exported stream.
const totalHeader = "X-Image-Sync-Total"

// Export streams an image to the Server, which loads it into its own host.
func (n *Node) Export(w http.ResponseWriter, r *http.Request) {
	var spec Spec
	if !decode(w, r, &spec) {
		return
	}
	if len(spec.References) == 0 {
		fail(w, http.StatusBadRequest, "invalid transfer")
		return
	}
	progress := &Progress{}
	body, err := Stream(r.Context(), n.engine, spec, progress)
	if err != nil {
		reply(w, http.StatusInternalServerError, map[string]string{"message": err.Error()})
		return
	}
	defer logs.CloseAndLogErr(body)
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", tarContent)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(totalHeader, strconv.FormatInt(progress.Total.Load(), 10))
	if _, err := io.Copy(w, body); err != nil {
		// Cut the connection, so that a partial stream is not taken as whole.
		panic(http.ErrAbortHandler)
	}
}

// Tickets creates and reports the permits for incoming streams.
func (n *Node) Tickets(w http.ResponseWriter, r *http.Request) {
	id := path.Base(r.URL.Path)
	if !validID.MatchString(id) {
		fail(w, http.StatusBadRequest, "invalid ticket")
		return
	}
	var request Ticket
	if r.Method == http.MethodPut {
		if !decode(w, r, &request) {
			return
		}
		if len(request.TokenSHA256) != 64 || len(request.Tags) == 0 || request.Identity == "" {
			fail(w, http.StatusBadRequest, "invalid ticket")
			return
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.prune()
	t := n.tickets[id]
	if r.Method == http.MethodPut {
		if t != nil || !makeRoom(n.tickets, func(t *ticket) (string, time.Time) { return t.state, t.changed }) {
			fail(w, http.StatusConflict, "ticket not accepted")
			return
		}
		n.tickets[id] = &ticket{Ticket: request, state: StateWaiting, changed: time.Now()}
		reply(w, http.StatusOK, Status{State: StateWaiting})
		return
	}
	if t == nil {
		fail(w, http.StatusGone, "unknown ticket")
		return
	}
	reply(w, http.StatusOK, Status{State: t.state, Error: t.err, Wire: t.received.Wire.Load()})
}

// claim uses up a waiting ticket whose token matches.
func (n *Node) claim(id, token string) *ticket {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.prune()
	t := n.tickets[id]
	if t == nil || t.state != StateWaiting ||
		subtle.ConstantTimeCompare([]byte(TokenDigest(token)), []byte(t.TokenSHA256)) != 1 {
		return nil
	}
	t.state, t.changed = StateRunning, time.Now()
	return t
}

// idle keeps a transfer alive while data arrives, past the timeouts the Agent
// sets for ordinary requests.
type idle struct {
	io.Reader
	control *http.ResponseController
}

func (i idle) Read(p []byte) (int, error) {
	_ = i.control.SetReadDeadline(time.Now().Add(idleLimit))
	return i.Reader.Read(p)
}

// Receive loads the stream of the holder of a ticket's token.
func (n *Node) Receive(w http.ResponseWriter, r *http.Request) {
	token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	id := path.Base(r.URL.Path)
	var t *ticket
	if found && validID.MatchString(id) {
		t = n.claim(id, token)
	}
	if t == nil {
		fail(w, http.StatusUnauthorized, "no such transfer")
		return
	}
	control := http.NewResponseController(w)
	_ = control.SetWriteDeadline(time.Time{})
	err := Receive(r.Context(), n.engine, idle{r.Body, control}, t.Tags, t.Identity, &t.received)
	status := Status{State: StateDone, Wire: t.received.Wire.Load()}
	code := http.StatusOK
	if err != nil {
		status.State, status.Error, code = StateFailed, err.Error(), http.StatusInternalServerError
	}
	n.mu.Lock()
	t.state, t.err, t.changed = status.State, status.Error, time.Now()
	n.mu.Unlock()
	reply(w, code, status)
}

// Sends starts, reports and cancels outgoing streams.
func (n *Node) Sends(w http.ResponseWriter, r *http.Request) {
	id := path.Base(r.URL.Path)
	if !validID.MatchString(id) {
		fail(w, http.StatusBadRequest, "invalid transfer")
		return
	}
	var request Send
	if r.Method == http.MethodPut {
		if !decode(w, r, &request) {
			return
		}
		if len(request.References) == 0 || !strings.HasPrefix(request.URL, "https://") || request.CertSHA256 == "" {
			fail(w, http.StatusBadRequest, "invalid transfer")
			return
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.prune()
	s := n.sends[id]
	if r.Method == http.MethodPut {
		if s != nil || !makeRoom(n.sends, func(s *send) (string, time.Time) { return s.state, s.changed }) {
			fail(w, http.StatusConflict, "transfer not accepted")
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		s = &send{state: StateRunning, cancel: cancel, changed: time.Now(), polled: time.Now()}
		n.sends[id] = s
		go n.run(ctx, s, request)
		reply(w, http.StatusOK, Status{State: StateRunning})
		return
	}
	if s == nil {
		fail(w, http.StatusGone, "unknown transfer")
		return
	}
	s.polled = time.Now()
	if r.Method == http.MethodDelete {
		s.cancel()
	}
	reply(w, http.StatusOK, Status{State: s.state, Error: s.err,
		Sent: s.progress.Sent.Load(), Total: s.progress.Total.Load(), Wire: s.progress.Wire.Load()})
}

func (n *Node) run(ctx context.Context, s *send, request Send) {
	defer s.cancel()
	done := make(chan error, 1)
	go func() { done <- Transfer(ctx, n.engine, request, &s.progress) }()
	abandoned := false
	check := time.NewTicker(n.unpolled / 4)
	defer check.Stop()
	var err error
	for waiting := true; waiting; {
		select {
		case err = <-done:
			waiting = false
		case <-check.C:
			n.mu.Lock()
			if !abandoned && time.Since(s.polled) > n.unpolled {
				abandoned = true
				s.cancel()
			}
			n.mu.Unlock()
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	s.state, s.changed = StateDone, time.Now()
	if err != nil {
		s.state, s.err = StateFailed, err.Error()
		if abandoned {
			s.err = "stopped because the Server no longer asked about it"
		}
	}
}

// Transfer streams an image from a daemon to a peer's ticket.
func Transfer(ctx context.Context, source *Engine, request Send, progress *Progress) error {
	body, err := Stream(ctx, source, request.Spec, progress)
	if err != nil {
		return err
	}
	defer logs.CloseAndLogErr(body)
	return Push(ctx, request.URL, request.Token, request.CertSHA256, body)
}
