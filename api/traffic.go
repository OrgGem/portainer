package portainer

import "strconv"

const TrafficBucket = "trafficGateways"

func TrafficKey(id EndpointID) []byte { return []byte(strconv.Itoa(int(id))) }
