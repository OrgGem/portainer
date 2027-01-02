package imagesyncjobs

import "time"

// SetPoll makes tests follow transfers quickly.
func (s *Service) SetPoll(d time.Duration) { s.poll = d }
