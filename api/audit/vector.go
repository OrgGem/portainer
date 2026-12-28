package audit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"
	"time"
)

type vectorStore interface {
	StoreID() string
	VectorBatch(ctx context.Context, source string, after uint64, limit int) ([]Event, bool, error)
	Tail(source string) uint64
	ReplayStart(ctx context.Context, source string, from int64) (uint64, error)
}

type VectorStatus struct {
	ID                    string     `json:"id"`
	State                 string     `json:"state"`
	LastAck               int64      `json:"lastAck"`
	LastError             string     `json:"lastError"`
	Sent                  uint64     `json:"sent"`
	Gap                   bool       `json:"gap"`
	Paused                bool       `json:"paused"`
	RetryAt               int64      `json:"retryAt"`
	ActivityLag           uint64     `json:"activityLag"`
	AuthenticationPending bool       `json:"authenticationPending"`
	Rejected              uint64     `json:"rejected"`
	Job                   *ReplayJob `json:"job,omitempty"`
}

type ReplayJob struct {
	ID            string `json:"id"`
	DestinationID string `json:"destinationId"`
	State         string `json:"state"`
	From          int64  `json:"from"`
	To            int64  `json:"to"`
	Sent          uint64 `json:"sent"`
	Error         string `json:"error"`
}

type vectorCursor struct {
	Activity       uint64
	Authentication uint64
}

func (c vectorCursor) get(source string) uint64 {
	if source == "activity" {
		return c.Activity
	}
	return c.Authentication
}
func (c *vectorCursor) set(source string, n uint64) {
	if source == "activity" {
		c.Activity = n
	} else {
		c.Authentication = n
	}
}

type vectorCheckpoint struct {
	Scope    string
	Store    string
	Cursor   vectorCursor
	LastAck  int64
	Sent     uint64
	Gap      bool
	Rejected uint64
}

func (d Destination) sources() []string {
	var sources []string
	if len(d.Categories) > 0 {
		sources = append(sources, "activity")
	}
	if d.Authentication {
		sources = append(sources, "authentication")
	}
	return sources
}

// The digest identifies the exact destination and disclosure policy, not a
// settings revision. Pausing, renaming or renewing certs does not replay data.
func (d Destination) scope() string {
	d.Name = ""
	d.Enabled = false
	d.Categories = slices.Clone(d.Categories)
	slices.Sort(d.Categories)
	data, _ := json.Marshal(d)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

type vectorTarget struct {
	d      Destination
	point  vectorCheckpoint
	status VectorStatus
	job    *replayState
	wake   chan struct{}
}

type replayState struct {
	job     ReplayJob
	end     vectorCursor
	cursor  vectorCursor
	source  int
	scanned int
	started bool
	ctx     context.Context
	cancel  context.CancelFunc
}

type Forwarder struct {
	dir, profiles string
	store         vectorStore
	test          chan struct{}

	// Filesystem writes are serialized independently of status/health reads.
	change    sync.Mutex
	persist   sync.Mutex
	mu        sync.Mutex
	collector func(Destination) error
	targets   []*vectorTarget
	ctx       context.Context
	cancel    context.CancelFunc
	workers   sync.WaitGroup
}

func NewForwarder(dataDir string, store vectorStore) *Forwarder {
	return &Forwarder{dir: dataDir, profiles: vectorProfileRoot(), store: store, test: make(chan struct{}, 1)}
}

func (f *Forwarder) SetCollectorCheck(check func(Destination) error) {
	f.mu.Lock()
	f.collector = check
	f.mu.Unlock()
}

func (f *Forwarder) Start(ctx context.Context) {
	f.change.Lock()
	defer f.change.Unlock()
	if f.ctx != nil {
		return
	}
	f.ctx = ctx
	f.launch()
}

// Stop aborts HTTP requests and waits until no worker can read the journal.
func (f *Forwarder) Stop() {
	f.change.Lock()
	defer f.change.Unlock()
	if f.cancel != nil {
		f.cancel()
		f.workers.Wait()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.targets {
		if t.job != nil {
			t.job.cancel()
		}
	}
}

func (f *Forwarder) launch() {
	if f.ctx == nil {
		return
	}
	ctx, cancel := context.WithCancel(f.ctx)
	f.cancel = cancel
	// At most two workers. The main event handler never calls this method.
	for _, target := range f.targets {
		if target.d.Enabled && !target.status.Paused {
			f.workers.Go(func() { f.run(ctx, target) })
		}
	}
}

const vectorCheckpointFile = "vector-state.json"

var errCheckpoint = errors.New("cannot access the audit forwarding checkpoint")

func (f *Forwarder) load() (map[string]vectorCheckpoint, error) {
	root, err := os.OpenRoot(f.dir)
	if err != nil {
		return nil, errCheckpoint
	}
	defer root.Close()
	if _, err = root.Lstat(vectorCheckpointFile); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	data, err := readVectorFile(root, vectorCheckpointFile, 8192, true)
	var state map[string]vectorCheckpoint
	if err != nil || json.Unmarshal(data, &state) != nil || state == nil || len(state) > 2 {
		return nil, errCheckpoint
	}
	return state, nil
}

func (f *Forwarder) save(state map[string]vectorCheckpoint) error {
	data, err := json.Marshal(state)
	if err != nil {
		return errCheckpoint
	}
	root, err := os.OpenRoot(f.dir)
	if err != nil {
		return errCheckpoint
	}
	defer root.Close()
	const tmp = vectorCheckpointFile + ".tmp"
	if err = root.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errCheckpoint
	}
	file, err := root.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return errCheckpoint
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if cerr := file.Close(); err != nil || cerr != nil || root.Rename(tmp, vectorCheckpointFile) != nil {
		_ = root.Remove(tmp)
		return errCheckpoint
	}
	return nil
}

func (f *Forwarder) tail() vectorCursor {
	return vectorCursor{Activity: f.store.Tail("activity"), Authentication: f.store.Tail("authentication")}
}

// Apply revalidates the configuration at startup too. A damaged checkpoint
// must never cause an unbounded replay of historic authentication records.
func (f *Forwarder) Apply(ds []Destination) {
	f.change.Lock()
	defer f.change.Unlock()
	if f.cancel != nil {
		f.cancel()
		f.workers.Wait()
	}
	f.mu.Lock()
	for _, t := range f.targets {
		if t.job != nil {
			t.job.cancel()
		}
	}
	f.targets = nil
	f.mu.Unlock()
	if len(ds) > 2 {
		return
	}
	previous, err := f.load()
	if len(ds) == 0 {
		if len(previous) > 0 {
			_ = f.save(map[string]vectorCheckpoint{})
		}
		return
	}
	tail := f.tail()
	// Failure to enumerate existing files must never create an offset of
	// zero for a newly enabled source and expose old sign-ins on recovery.
	if s, ok := f.store.(*Store); ok && slices.ContainsFunc(ds, func(d Destination) bool { return d.Enabled && d.Authentication }) {
		if s.auth == nil {
			err = errCheckpoint
		} else if files, e := s.auth.Files(); e != nil {
			err = errCheckpoint
		} else if len(files) > 0 {
			last := files[len(files)-1]
			tail.Authentication = last.Start + uint64(last.Size)
		}
	}
	storeID := f.store.StoreID()
	current := map[string]vectorCheckpoint{}
	var next []*vectorTarget
	for _, d := range ds {
		d.Categories = slices.Clone(d.Categories)
		t := &vectorTarget{d: d, status: VectorStatus{ID: d.ID, State: "Config applied"}, wake: make(chan struct{}, 1)}
		if _, duplicate := current[d.ID]; duplicate || d.validate() != nil || storeID == "" {
			err = errCheckpoint
		}
		p := previous[d.ID]
		if p.Scope != d.scope() || p.Store != storeID {
			gap := p.Scope != "" && (p.Store != storeID || p.Cursor.Activity < tail.Activity || p.Cursor.Authentication < tail.Authentication)
			p = vectorCheckpoint{Store: storeID, Cursor: tail, Gap: gap}
			// A destination that was never enabled has no right to old data.
			if d.Enabled {
				p.Scope = d.scope()
			}
		}
		if !d.Enabled {
			t.status.Paused = true
			t.status.State = "Paused"
		}
		t.point = p
		current[d.ID] = p
		next = append(next, t)
	}
	if err == nil {
		err = f.save(current)
	}
	if err != nil {
		for _, t := range next {
			t.status.State = "Paused"
			t.status.Paused = true
			t.status.LastError = errCheckpoint.Error()
			t.point = vectorCheckpoint{Gap: true}
		}
	}
	f.mu.Lock()
	f.targets = next
	f.mu.Unlock()
	f.launch()
}

func (f *Forwarder) commit(t *vectorTarget, p vectorCheckpoint) error {
	f.persist.Lock()
	defer f.persist.Unlock()
	f.mu.Lock()
	state := map[string]vectorCheckpoint{}
	for _, v := range f.targets {
		state[v.d.ID] = v.point
	}
	f.mu.Unlock()
	state[t.d.ID] = p
	if err := f.save(state); err != nil {
		return err
	}
	f.mu.Lock()
	t.point = p
	f.mu.Unlock()
	return nil
}

func (f *Forwarder) Checkpoint(id, source string) uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.targets {
		if t.d.ID == id {
			return t.point.Cursor.get(source)
		}
	}
	return 0
}

func (f *Forwarder) Status() []VectorStatus {
	f.mu.Lock()
	empty := len(f.targets) == 0
	f.mu.Unlock()
	if empty {
		return []VectorStatus{}
	}
	tail := f.tail()
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make([]VectorStatus, 0, len(f.targets))
	for _, t := range f.targets {
		status := t.status
		p := t.point
		status.Gap, status.LastAck, status.Sent, status.Rejected = p.Gap, p.LastAck, p.Sent, p.Rejected
		if len(t.d.Categories) > 0 && p.Cursor.Activity < tail.Activity {
			status.ActivityLag = tail.Activity - p.Cursor.Activity
		}
		status.AuthenticationPending = t.d.Authentication && p.Cursor.Authentication < tail.Authentication
		if t.job != nil {
			v := t.job.job
			status.Job = &v
		}
		result = append(result, status)
	}
	return result
}

var errReplay = errors.New("invalid replay scope, unavailable destination or job already running")

func (f *Forwarder) Replay(id string, from, to int64) (ReplayJob, error) {
	if from <= 0 || to < from || to > time.Now().Unix()+60 || to-from > 31*86400 {
		return ReplayJob{}, errReplay
	}
	end := f.tail()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.targets {
		if t.d.ID != id || t.status.Paused || !t.d.Enabled || t.job != nil && t.job.job.State == "Running" {
			continue
		}
		j := ReplayJob{ID: NewID(), DestinationID: id, State: "Running", From: from, To: to}
		ctx, cancel := context.WithCancel(context.Background())
		t.job = &replayState{job: j, end: end, ctx: ctx, cancel: cancel}
		select {
		case t.wake <- struct{}{}:
		default:
		}
		return j, nil
	}
	return ReplayJob{}, errReplay
}

func (f *Forwarder) Job(id string) (ReplayJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.targets {
		if t.job != nil && t.job.job.ID == id {
			return t.job.job, nil
		}
	}
	return ReplayJob{}, errReplay
}

func (f *Forwarder) Cancel(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.targets {
		if t.job != nil && t.job.job.ID == id && t.job.job.State == "Running" {
			t.job.job.State = "Cancelled"
			t.job.cancel()
			return nil
		}
	}
	return errReplay
}
