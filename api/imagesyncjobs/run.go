package imagesyncjobs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/portainer/portainer/api/logs"
	"github.com/portainer/portainer/pkg/imagesync"
)

// Run works through the queue until ctx ends.
func (s *Service) Run(ctx context.Context) {
	for {
		job, jobCtx, cancel := s.next(ctx)
		if job == nil {
			select {
			case <-ctx.Done():
				return
			case <-s.wake:
				continue
			}
		}
		s.run(jobCtx, ctx, job)
		cancel()
	}
}

// next marks the oldest queued job as running.
func (s *Service) next(ctx context.Context) (*Job, context.Context, context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return nil, nil, nil
	}
	for _, job := range s.jobs {
		if job.Status == StatusQueued {
			jobCtx, cancel := context.WithCancel(ctx)
			job.Status, s.cancel = StatusRunning, cancel
			s.save(job)
			return job, jobCtx, cancel
		}
	}
	return nil, nil, nil
}

// update changes an item under the lock and stores the job.
func (s *Service) update(job *Job, i int, change func(*Item)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&job.Items[i])
	s.save(job)
}

func (s *Service) run(ctx, server context.Context, job *Job) {
	failed := false
	for i := range job.Items {
		if ctx.Err() != nil {
			break
		}
		s.update(job, i, func(item *Item) {
			item.Status, item.Detail, item.Started = StatusRunning, "", time.Now().Unix()
		})
		status, detail := StatusDone, ""
		skipped, err := s.copy(ctx, job, i)
		switch {
		case ctx.Err() != nil:
			status, detail = StatusCancelled, "cancelled"
		case err != nil:
			status, detail, failed = StatusFailed, err.Error(), true
		case skipped != "":
			status, detail = StatusSkipped, skipped
		}
		if server.Err() != nil {
			break
		}
		s.update(job, i, func(item *Item) {
			item.Status, item.Detail, item.Finished = status, detail, time.Now().Unix()
		})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancel = nil
	// On shutdown the job stays open, for the next start to report it.
	if server.Err() != nil {
		return
	}
	switch {
	case ctx.Err() != nil:
		interrupt(job, StatusCancelled, "cancelled")
	case failed:
		job.Status, job.Finished = StatusFailed, time.Now().Unix()
	default:
		job.Status, job.Finished = StatusDone, time.Now().Unix()
	}
	s.save(job)
}

// copy brings one image to one destination. It returns why it did nothing, or
// the error that stopped it.
func (s *Service) copy(ctx context.Context, job *Job, i int) (string, error) {
	item := job.Items[i]
	source, err := s.host(job.SourceID)
	if err != nil {
		return "", err
	}
	destination, err := s.host(item.TargetID)
	if err != nil {
		return "", err
	}
	image, err := sourceImage(ctx, source, ImageSelection{ID: item.ImageID, Tags: item.Tags})
	if err != nil {
		return "", err
	}
	// The destination may have changed since the request was made.
	to, err := inspectTarget(ctx, destination)
	if err != nil {
		return "", err
	}
	plan, existing := decide(image, item.Tags, to, job.OverwriteTags)
	s.update(job, i, func(item *Item) {
		item.Action, item.SharedLayers, item.Layers = plan.Action, plan.SharedLayers, plan.Layers
	})
	switch plan.Action {
	case ActionBlocked:
		return plan.Detail, nil
	case ActionPresent:
		return "already on this host", nil
	case ActionTag:
		for _, tag := range item.Tags {
			if err := destination.Engine.Tag(ctx, existing.ID, tag); err != nil {
				return "", err
			}
		}
		return "", imagesync.Verify(ctx, destination.Engine, item.Tags, image.Identity())
	}
	if err := s.checkRoute(ctx, source, destination); err != nil {
		return "", err
	}
	// Read now, so that a changed setting applies to what is still waiting.
	bandwidth := s.bandwidth()
	s.mu.Lock()
	job.BandwidthMBps = bandwidth
	s.mu.Unlock()
	spec := imagesync.Spec{
		References:     item.Tags,
		Layers:         image.RootFS.Layers,
		Shared:         plan.SharedLayers,
		BytesPerSecond: int64(bandwidth) * 1_000_000,
	}
	err = s.transfer(ctx, job, i, source, destination, spec, image.Identity())
	if err != nil && spec.Shared > 0 && ctx.Err() == nil {
		// A layer counted on may have been removed meanwhile.
		spec.Shared = 0
		s.update(job, i, func(item *Item) { item.SharedLayers = 0 })
		err = s.transfer(ctx, job, i, source, destination, spec, image.Identity())
	}
	return "", err
}

// transfer moves the data along the shortest way and records the progress.
func (s *Service) transfer(ctx context.Context, job *Job, i int, source, destination *Host, spec imagesync.Spec, identity string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	progress := &imagesync.Progress{}
	record := func(sent, total, wire int64) {
		s.update(job, i, func(item *Item) { item.Sent, item.Total, item.Wire = sent, total, wire })
	}
	// watch runs do in this process and records its counters.
	watch := func(do func() error) error {
		done := make(chan error, 1)
		go func() { done <- do() }()
		for {
			select {
			case err := <-done:
				record(progress.Sent.Load(), progress.Total.Load(), progress.Wire.Load())
				return err
			case <-time.After(s.poll):
				record(progress.Sent.Load(), progress.Total.Load(), progress.Wire.Load())
			}
		}
	}

	if destination.Agent == "" {
		// The destination is a daemon of the Server's host: the source Agent
		// prepares the stream and the Server loads it.
		return watch(func() error {
			var body io.ReadCloser
			var err error
			if source.Agent == "" {
				body, err = imagesync.Stream(ctx, source.Engine, spec, progress)
			} else {
				var total int64
				body, total, err = source.Engine.Pull(ctx, spec)
				progress.Total.Store(total)
			}
			if err != nil {
				return err
			}
			defer logs.CloseAndLogErr(body)
			received := &imagesync.Progress{}
			if source.Agent != "" {
				received = progress
			}
			return imagesync.Receive(ctx, destination.Engine, body, spec.References, identity, received)
		})
	}

	cert, err := destination.fingerprint(ctx)
	if err != nil {
		return err
	}
	id, token := randomHex(16), randomHex(32)
	err = destination.Engine.PutTicket(ctx, id, imagesync.Ticket{
		TokenSHA256: imagesync.TokenDigest(token), Tags: spec.References, Identity: identity,
	})
	if err != nil {
		return fmt.Errorf("destination: %w", err)
	}
	send := imagesync.Send{Spec: spec, URL: destination.Agent + imagesync.Route + "/receive/" + id, Token: token, CertSHA256: cert}
	if source.Agent == "" {
		return watch(func() error { return imagesync.Transfer(ctx, source.Engine, send, progress) })
	}
	if err := source.Engine.StartSend(ctx, id, send); err != nil {
		return fmt.Errorf("source: %w", err)
	}
	return s.follow(ctx, id, source, destination, record)
}

// follow asks the source Agent how its send is going until it ends.
func (s *Service) follow(ctx context.Context, id string, source, destination *Host, record func(sent, total, wire int64)) error {
	const lost = 15
	misses := 0
	for {
		select {
		case <-ctx.Done():
			stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = source.Engine.CancelSend(stop, id)
			return ctx.Err()
		case <-time.After(s.poll):
		}
		check, cancel := context.WithTimeout(ctx, 20*time.Second)
		status, err := source.Engine.SendStatus(check, id)
		cancel()
		if errors.Is(err, imagesync.ErrForgotten) {
			return fmt.Errorf("source: %w", err)
		}
		if err != nil {
			if misses++; misses >= lost {
				return fmt.Errorf("lost contact with the source Agent: %w", err)
			}
			continue
		}
		misses = 0
		record(status.Sent, status.Total, status.Wire)
		switch status.State {
		case imagesync.StateDone:
			received, err := destination.Engine.TicketStatus(ctx, id)
			if err != nil {
				return fmt.Errorf("destination: %w", err)
			}
			if received.State != imagesync.StateDone {
				return errors.New("the destination did not confirm the image: " + received.Error)
			}
			return nil
		case imagesync.StateFailed:
			return errors.New(status.Error)
		}
	}
}
