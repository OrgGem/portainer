package deployments

import (
	"strings"
	"sync"

	portainer "github.com/portainer/portainer/api"
)

// GitPush only narrows a trigger. Never use the request's ref or commit as
// checkout input. Empty deliveries and tags keep the legacy trigger behaviour.
type GitPush struct {
	WebhookID, Ref, DeliveryID string
}

func (p GitPush) unrelated(tracked string) bool {
	if p.Ref == "" || tracked == "" || tracked == "HEAD" || strings.HasPrefix(p.Ref, "refs/tags/") {
		return false
	}
	if strings.HasPrefix(p.Ref, "refs/") && !strings.HasPrefix(p.Ref, "refs/heads/") {
		return false
	}
	if strings.HasPrefix(tracked, "refs/") && !strings.HasPrefix(tracked, "refs/heads/") {
		return false
	}
	return strings.TrimPrefix(p.Ref, "refs/heads/") != strings.TrimPrefix(tracked, "refs/heads/")
}

type webhookJob struct {
	delivery string
	run      func()
}
type webhookFlight struct {
	active string
	next   *webhookJob
}
type webhookQueue struct {
	mu      sync.Mutex
	flights map[portainer.StackID]*webhookFlight
}

var webhooks webhookQueue

// A push arriving while Git is being checked may point to a newer branch
// tip. Keep one trailing refresh instead of losing it or queuing every push.
func (q *webhookQueue) submit(id portainer.StackID, job webhookJob) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.flights == nil {
		q.flights = make(map[portainer.StackID]*webhookFlight)
	}
	if f := q.flights[id]; f != nil {
		if job.delivery != "" && (f.active == job.delivery || f.next != nil && f.next.delivery == job.delivery) {
			return
		}
		f.next = &job
		return
	}
	f := &webhookFlight{active: job.delivery}
	q.flights[id] = f
	go func() {
		for {
			job.run()
			q.mu.Lock()
			if f.next == nil {
				delete(q.flights, id)
				q.mu.Unlock()
				return
			}
			job = *f.next
			f.active, f.next = job.delivery, nil
			q.mu.Unlock()
		}
	}()
}
