// Package metrics exposes the Prometheus instrumentation for netbouncer-api.
//
// Deliberately minimal per team agreement: per-IP hit counts are NOT exported —
// they are evaluated from access_log in ClickHouse. The exporter carries only
// the overall blocklist size and the kill-switch state (so Grafana can show
// when the switch was engaged). Gauges are refreshed by every reconcile cycle.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// BlockedIPs is the number of IPs currently projected as blocked into the
	// edge read model (Redis blocked_ips set).
	BlockedIPs = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "bouncer_blocked_ips",
		Help: "Number of currently blocked IP addresses in the edge read model.",
	})

	// KillSwitchEnabled is 1 while the automatic-blocking kill switch is
	// engaged, else 0.
	KillSwitchEnabled = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "bouncer_killswitch_enabled",
		Help: "1 while the automatic-blocking kill switch is engaged, else 0.",
	})

	// BlockedRanges is the number of CIDR ranges currently projected as
	// blocked into the edge read model (Redis blocked_ranges set).
	BlockedRanges = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "bouncer_blocked_ranges",
		Help: "Number of currently blocked CIDR ranges in the edge read model.",
	})

	// FeedLastSuccess is the unix time of the last successful feed sync —
	// alert when it stops moving (a stale feed keeps enforcing its last
	// snapshot silently).
	FeedLastSuccess = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "bouncer_feed_last_success_timestamp_seconds",
		Help: "Unix time of the last successful blocklist feed sync.",
	}, []string{"feed"})

	// FeedRecords is the range count of the last successful feed snapshot.
	FeedRecords = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "bouncer_feed_records",
		Help: "Number of ranges in the last successful blocklist feed snapshot.",
	}, []string{"feed"})
)

// SetKillSwitch converts the boolean state to the 0/1 gauge.
func SetKillSwitch(enabled bool) {
	if enabled {
		KillSwitchEnabled.Set(1)
		return
	}
	KillSwitchEnabled.Set(0)
}
