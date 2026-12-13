package portainer

import "strconv"

const LogExportBucket = "logExportDrafts"

func LogCollectorKey(id EndpointID) []byte {
	return []byte("collector/" + strconv.Itoa(int(id)))
}
