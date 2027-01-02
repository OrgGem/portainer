package imagesyncjobs

import "time"

// SetPoll makes tests follow transfers quickly.
func (s *Service) SetPoll(d time.Duration) { s.poll = d }

// SetLimits makes tests give up on transfers quickly.
func (s *Service) SetLimits(lost, stall time.Duration) { s.lostAfter, s.stallAfter = lost, stall }
