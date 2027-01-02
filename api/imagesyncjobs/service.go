package imagesyncjobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"

	"github.com/rs/zerolog/log"
)

// Bucket stores the jobs.
const Bucket = "imageSyncJobs"

const (
	keepJobs   = 50
	maxTargets = 20
	maxImages  = 50
	maxQueued  = 20
)

// Service keeps the jobs and runs one transfer at a time, which makes the
// bandwidth setting a limit for all of them together.
type Service struct {
	store   dataservices.DataStore
	connect Connector
	// poll is how often a running transfer is asked for its progress.
	poll time.Duration
	// lostAfter gives up on a source Agent that stops answering. It is longer
	// than the Agent waits before stopping a send nobody asks about, so that
	// the send has ended by then. stallAfter gives up on a transfer that does
	// not move, long enough for a destination to load a large image.
	lostAfter, stallAfter time.Duration

	mu     sync.Mutex
	jobs   []*Job // oldest first
	cancel context.CancelFunc
	wake   chan struct{}
}

// NewService loads the history. Jobs a restart cut off are reported as failed.
func NewService(store dataservices.DataStore, connect Connector) (*Service, error) {
	s := &Service{
		store: store, connect: connect, wake: make(chan struct{}, 1),
		poll: 2 * time.Second, lostAfter: 90 * time.Second, stallAfter: 15 * time.Minute,
	}
	var jobs []*Job
	err := store.Connection().ViewTx(func(tx portainer.Transaction) error {
		return tx.GetAll(Bucket, &Job{}, func(o any) (any, error) {
			job, ok := o.(*Job)
			if !ok {
				return nil, errors.New("invalid image sync job")
			}
			copied := job.clone()
			jobs = append(jobs, &copied)
			return &Job{}, nil
		})
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(jobs, func(a, b *Job) int { return int(a.Created - b.Created) })
	s.jobs = jobs
	for _, job := range s.jobs {
		if job.active() {
			interrupt(job, StatusFailed, "interrupted by a Portainer restart")
			s.save(job)
		}
	}
	return s, nil
}

// interrupt closes a job and every item that has not finished.
func interrupt(job *Job, status, detail string) {
	now := time.Now().Unix()
	for i := range job.Items {
		if item := &job.Items[i]; item.Status == StatusQueued || item.Status == StatusRunning {
			item.Status, item.Detail, item.Finished = status, detail, now
		}
	}
	job.Status, job.Finished = status, now
}

// save stores the job. The history is a convenience: failing to write it must
// not stop a transfer. The caller holds the lock or owns the job.
func (s *Service) save(job *Job) {
	err := s.store.Connection().UpdateTx(func(tx portainer.Transaction) error {
		return tx.UpdateObject(Bucket, []byte(job.ID), job)
	})
	if err != nil {
		log.Warn().Err(err).Str("job", job.ID).Msg("unable to store the image sync job")
	}
}

func (s *Service) prune() {
	for i := 0; len(s.jobs) > keepJobs && i < len(s.jobs); {
		if s.jobs[i].active() {
			i++
			continue
		}
		id := s.jobs[i].ID
		if err := s.store.Connection().UpdateTx(func(tx portainer.Transaction) error {
			return tx.DeleteObject(Bucket, []byte(id))
		}); err != nil {
			log.Warn().Err(err).Str("job", id).Msg("unable to delete an old image sync job")
		}
		s.jobs = slices.Delete(s.jobs, i, i+1)
	}
}

// List returns the jobs, newest first.
func (s *Service) List() []Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	jobs := make([]Job, 0, len(s.jobs))
	for _, job := range slices.Backward(s.jobs) {
		jobs = append(jobs, job.clone())
	}
	return jobs
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func validate(request Request) error {
	if len(request.TargetEndpointIDs) == 0 || len(request.TargetEndpointIDs) > maxTargets {
		return fmt.Errorf("select between 1 and %d destinations", maxTargets)
	}
	if len(request.Images) == 0 || len(request.Images) > maxImages {
		return fmt.Errorf("select between 1 and %d images", maxImages)
	}
	seen := map[portainer.EndpointID]bool{}
	for _, id := range request.TargetEndpointIDs {
		if id == request.SourceEndpointID || seen[id] {
			return errors.New("each destination must appear once and differ from the source")
		}
		seen[id] = true
	}
	return nil
}

// bandwidth is the limit the administrator set, in MB/s.
func (s *Service) bandwidth() int {
	settings, err := s.store.Settings().Settings()
	if err != nil {
		return portainer.DefaultImageSyncBandwidthMBps
	}
	return settings.EffectiveImageSyncBandwidthMBps()
}

func (s *Service) host(id portainer.EndpointID) (*Host, error) {
	ep, err := s.store.Endpoint().Endpoint(id)
	if err != nil {
		return nil, fmt.Errorf("environment %d is not available", id)
	}
	return s.connect(ep)
}

// Plan reports, without changing anything, what a request would do.
func (s *Service) Plan(ctx context.Context, request Request) ([]Item, error) {
	if err := validate(request); err != nil {
		return nil, err
	}
	source, err := s.host(request.SourceEndpointID)
	if err != nil {
		return nil, err
	}
	if source.Agent != "" {
		info, err := source.Engine.Info(ctx)
		if err != nil {
			return nil, fmt.Errorf("cannot reach the source: %w", err)
		}
		if info.Swarm.LocalNodeState == "active" {
			return nil, errSwarm
		}
	}
	var items []Item
	for _, id := range request.TargetEndpointIDs {
		destination, err := s.host(id)
		if err != nil {
			return nil, err
		}
		to, reachErr := inspectTarget(ctx, destination)
		if reachErr == nil {
			reachErr = s.checkRoute(ctx, source, destination)
		}
		for _, selection := range request.Images {
			image, err := sourceImage(ctx, source, selection)
			if err != nil {
				return nil, err
			}
			var item Item
			if reachErr != nil {
				item = Item{Action: ActionBlocked, Detail: reachErr.Error(), Layers: len(image.RootFS.Layers), Size: image.Size}
			} else {
				item, _ = decide(image, selection.Tags, to, request.OverwriteTags)
			}
			item.ImageID, item.Tags, item.TargetID, item.TargetName = selection.ID, selection.Tags, id, destination.Name
			items = append(items, item)
		}
	}
	return items, nil
}

// checkRoute fails early when the Agents cannot do the transfer.
func (s *Service) checkRoute(ctx context.Context, source, destination *Host) error {
	if destination.Agent == "" {
		if source.Agent == "" {
			return nil
		}
		if err := source.Engine.CheckAgent(ctx); err != nil {
			return fmt.Errorf("source: %w", err)
		}
		return nil
	}
	if err := destination.Engine.CheckAgent(ctx); err != nil {
		return fmt.Errorf("destination: %w", err)
	}
	if source.Agent == "" {
		return nil
	}
	if err := source.Engine.CheckAgent(ctx); err != nil {
		return fmt.Errorf("source: %w", err)
	}
	cert, err := destination.fingerprint(ctx)
	if err != nil {
		return err
	}
	if err := source.Engine.ProbeFrom(ctx, destination.Agent, cert); err != nil {
		return fmt.Errorf("the source host cannot reach %s: %w", destination.Agent, err)
	}
	return nil
}

// Submit queues a job.
func (s *Service) Submit(ctx context.Context, request Request, user string) (Job, error) {
	items, err := s.Plan(ctx, request)
	if err != nil {
		return Job{}, err
	}
	source, err := s.host(request.SourceEndpointID)
	if err != nil {
		return Job{}, err
	}
	for i := range items {
		items[i].Status = StatusQueued
	}
	job := &Job{
		ID: randomHex(16), Created: time.Now().Unix(), CreatedBy: user,
		SourceID: request.SourceEndpointID, SourceName: source.Name, Status: StatusQueued,
		BandwidthMBps: s.bandwidth(), OverwriteTags: request.OverwriteTags, Items: items,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	queued := 0
	for _, other := range s.jobs {
		if other.active() {
			queued++
		}
	}
	if queued >= maxQueued {
		return Job{}, errors.New("too many image sync jobs are waiting")
	}
	s.jobs = append(s.jobs, job)
	s.save(job)
	s.prune()
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return job.clone(), nil
}

// ErrNotActive says that there is nothing to cancel.
var ErrNotActive = errors.New("the job is not running or queued")

// Cancel stops a queued or running job.
func (s *Service) Cancel(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, job := range s.jobs {
		if job.ID != id || !job.active() {
			continue
		}
		if job.Status == StatusRunning && s.cancel != nil {
			s.cancel() // The worker records the outcome.
			return nil
		}
		interrupt(job, StatusCancelled, "cancelled")
		s.save(job)
		return nil
	}
	return ErrNotActive
}
