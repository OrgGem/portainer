// Package protocol describes the bounded messages exchanged with the isolated
// gateway helper. It must remain independent of Portainer and the Docker SDK.
package protocol

type Job struct {
	Action, Current, Next, Marker string
	Version                       int
}

type Backend struct {
	Healthy                 int
	Sessions, Total, Errors uint64
}

type Report struct {
	Version         int
	Reload, Problem string
	Health          map[string]Backend
}
