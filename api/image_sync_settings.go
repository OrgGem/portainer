package portainer

// Image sync transfers share this bandwidth, in MB/s (1,000,000 bytes).
const (
	DefaultImageSyncBandwidthMBps = 4
	MaxImageSyncBandwidthMBps     = 10_000
)

// EffectiveImageSyncBandwidthMBps applies the default to an unset value.
func (s *Settings) EffectiveImageSyncBandwidthMBps() int {
	if s.ImageSyncBandwidthMBps <= 0 {
		return DefaultImageSyncBandwidthMBps
	}
	return s.ImageSyncBandwidthMBps
}
