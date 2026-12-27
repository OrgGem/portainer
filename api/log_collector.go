package portainer

import "strconv"

const LogExportBucket = "logExportDrafts"

// LogCollectorHostKey identifies the single environment that owns the
// registered Vector container on a Docker daemon, including its aliases.
func LogCollectorHostKey(host string) []byte { return []byte("collector-host/" + host) }

func LogCollectorKey(id EndpointID) []byte {
	return []byte("collector/" + strconv.Itoa(int(id)))
}
