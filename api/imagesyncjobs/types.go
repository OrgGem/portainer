// Package imagesyncjobs plans and runs the image copies an administrator asks
// for. The image data goes from host to host: the Server only passes it on when
// it is itself the source or the destination host.
package imagesyncjobs

import portainer "github.com/portainer/portainer/api"

const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusDone      = "done"
	StatusSkipped   = "skipped"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
)

const (
	// ActionCopy sends the image, ActionTag only names one the host has,
	// ActionPresent has nothing to do and ActionBlocked must not run.
	ActionCopy    = "copy"
	ActionTag     = "tag"
	ActionPresent = "present"
	ActionBlocked = "blocked"
)

// ImageSelection is one source image and the tags to give it elsewhere.
type ImageSelection struct {
	ID   string
	Tags []string
}

// Request asks for images of one environment to be copied to others.
type Request struct {
	SourceEndpointID  portainer.EndpointID
	TargetEndpointIDs []portainer.EndpointID
	Images            []ImageSelection
	// OverwriteTags allows moving a tag that names another image on a target.
	OverwriteTags bool
}

// Item is one image on one destination.
type Item struct {
	ImageID    string
	Tags       []string
	TargetID   portainer.EndpointID
	TargetName string
	Status     string `json:",omitempty"`
	Action     string
	Detail     string `json:",omitempty"`
	// SharedLayers of Layers are already on the destination and are not sent.
	SharedLayers int
	Layers       int
	Size         int64
	// Sent of Total bytes of the archive are processed, Wire bytes of it went
	// over the network. Total is zero when it is not known.
	Sent     int64
	Total    int64
	Wire     int64
	Started  int64 `json:",omitempty"`
	Finished int64 `json:",omitempty"`
}

// Job is one submitted request and how far it got.
type Job struct {
	ID            string
	Created       int64
	Finished      int64 `json:",omitempty"`
	CreatedBy     string
	SourceID      portainer.EndpointID
	SourceName    string
	Status        string
	BandwidthMBps int
	OverwriteTags bool
	Items         []Item
}

func (j Job) active() bool { return j.Status == StatusQueued || j.Status == StatusRunning }

func (j Job) clone() Job {
	j.Items = append([]Item(nil), j.Items...)
	return j
}
