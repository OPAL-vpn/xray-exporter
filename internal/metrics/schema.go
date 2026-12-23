package metrics

import "github.com/prometheus/client_golang/prometheus"

const namespace = "xray"

// Transport values for the transport label.
const (
	TransportDoH = "doh"
	TransportDoT = "dot"
)

// Load values for the UDP load label. The seeding side declares the pairs and
// the sampler writes them, so both must use these constants: SetUDP ignores an
// undeclared (target, load) pair, which would make a divergence a silent no-op.
const (
	LoadIdle   = "idle"
	LoadLoaded = "loaded"
)

// metricDef is one metric family, built once and reused across scrapes.
type metricDef struct {
	name    string
	help    string
	desc    *prometheus.Desc
	counter bool
}

func newMetricDef(name, help string, labels ...string) *metricDef {
	return &metricDef{
		name: name,
		help: help,
		desc: prometheus.NewDesc(namespace+"_"+name, help, labels, nil),
	}
}

// newCounterDef defines a counter family; each snapshot builds its own counter.
func newCounterDef(name, help string) *metricDef {
	return &metricDef{name: name, help: help, counter: true}
}

func (m *metricDef) newCounter() prometheus.Counter {
	return prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      m.name,
		Help:      m.help,
	})
}

var (
	probeUp = newMetricDef("probe_up",
		"Whether the HTTPS probe got a response from the target.",
		"config", "target")
	probeHTTPStatus = newMetricDef("probe_http_status",
		"HTTP status code of the last probe, 0 when no response arrived.",
		"config", "target")
	probeTLSOk = newMetricDef("probe_tls_ok",
		"Whether the target certificate chained to a trusted root and matched the host.",
		"config", "target")
	probeTTFB = newMetricDef("probe_ttfb_seconds",
		"Time to the first response byte of the last probe; absent when it failed.",
		"config", "target")
	probeTotal = newMetricDef("probe_total_seconds",
		"Full request time of the last probe; absent when it failed.",
		"config", "target")
	targetTimestamp = newMetricDef("target_timestamp_seconds",
		"When the target's DNS and HTTPS pair last completed.",
		"config", "target")
	dnsUp = newMetricDef("dns_up",
		"Whether the tunnel DNS lookup got an answer.",
		"config", "target")
	dnsLookup = newMetricDef("dns_lookup_seconds",
		"Round trip of the last tunnel DNS lookup; absent when it failed.",
		"config", "target")
	resolverUp = newMetricDef("resolver_up",
		"Whether the DoH or DoT resolver answered through the tunnel.",
		"config", "resolver", "transport")
	resolverLookup = newMetricDef("resolver_lookup_seconds",
		"Round trip of the last resolver query; absent when it failed.",
		"config", "resolver", "transport")
	resolverTimestamp = newMetricDef("resolver_timestamp_seconds",
		"When the resolver was last attempted.",
		"config", "resolver", "transport")
	configRunning = newMetricDef("config_running",
		"Whether the config's xray instance is up.",
		"config")
	configInfo = newMetricDef("config_info",
		"xray version of the running instance.",
		"config", "xray_version")
	cycleTimestamp = newMetricDef("cycle_timestamp_seconds",
		"When the last measurement cycle finished.",
		"config")
	cycleDuration = newMetricDef("cycle_duration_seconds",
		"Wall time of the last measurement cycle.",
		"config")
	cycleTargets = newMetricDef("cycle_targets_total",
		"Targets attempted by the last measurement cycle.",
		"config")
	reloadTotal = newCounterDef("exporter_config_reload_total",
		"Configuration reloads applied.")
	reloadErrors = newCounterDef("exporter_config_reload_errors_total",
		"Configuration reloads that failed.")
	fetchTotal = newCounterDef("exporter_config_fetch_total",
		"Config source fetch attempts.")
	fetchErrors = newCounterDef("exporter_config_fetch_errors_total",
		"Config source fetches that returned no usable set.")
	fetchTimestamp = newMetricDef("exporter_config_fetch_timestamp_seconds",
		"When the last config source fetch succeeded.")
	sourceInfo = newMetricDef("exporter_config_source_info",
		"The configured config source type.",
		"type")
	buildInfo = newMetricDef("build_info",
		"Build version and Go version of the exporter.",
		"version", "go_version")

	networkInfo = newMetricDef("network_info",
		"The network the host egresses from, as ipinfo.io reports it.",
		"as_name", "country")
	networkTimestamp = newMetricDef("network_timestamp_seconds",
		"When the egress network was last looked up successfully.")
	controlUp = newMetricDef("control_up",
		"Whether a direct control probe succeeded, outside any tunnel.",
		"kind", "name", "class")
	controlSeconds = newMetricDef("control_seconds",
		"Round trip of the last control probe; absent when it failed.",
		"kind", "name", "class")
	entryTCPUp = newMetricDef("entry_tcp_up",
		"Whether a direct TCP connect to the config's entry address succeeded.",
		"config")
	entryTCPSeconds = newMetricDef("entry_tcp_seconds",
		"Connect time of the last direct connect to the entry address; absent when it failed.",
		"config")
	udpUp = newMetricDef("udp_up",
		"Whether any matching reply arrived in the last UDP probe.",
		"config", "target", "load")
	udpLossRatio = newMetricDef("udp_loss_ratio",
		"Share of datagrams lost in the last UDP probe; absent when it failed.",
		"config", "target", "load")
	udpRTT = newMetricDef("udp_rtt_seconds",
		"Median round trip of the replies in the last UDP probe; absent when it failed.",
		"config", "target", "load")
	udpRTTMax = newMetricDef("udp_rtt_max_seconds",
		"Maximum round trip of the replies in the last UDP probe; absent when it failed.",
		"config", "target", "load")
	udpJitter = newMetricDef("udp_jitter_seconds",
		"Mean absolute round-trip change between consecutive replies in the last UDP probe; absent when it failed.",
		"config", "target", "load")
	udpTimestamp = newMetricDef("udp_timestamp_seconds",
		"When the UDP target was last probed.",
		"config", "target", "load")
	tcpUp = newMetricDef("tcp_up",
		"Whether a TCP CONNECT through the tunnel succeeded.",
		"config", "target")
	tcpSeconds = newMetricDef("tcp_seconds",
		"Connect time of the last tunnel TCP connect; absent when it failed.",
		"config", "target")
	udpLoadUp = newMetricDef("udp_load_up",
		"Whether the under-load download moved bytes during the last loaded pass.",
		"config")

	compatOK = newMetricDef("compat_ok",
		"Whether the config works on another core: 0 means only that core fails, absent means xray-core failed too.",
		"config", "core", "check")
	compatTimestamp = newMetricDef("compat_timestamp_seconds",
		"When the config was last checked on another core.",
		"config", "core")
	compatCoreInfo = newMetricDef("compat_core_info",
		"Version of the other core.",
		"core", "version")
)

// allMetrics is every family, in AllNames order.
var allMetrics = []*metricDef{
	probeUp, probeHTTPStatus, probeTLSOk, probeTTFB, probeTotal,
	targetTimestamp, dnsUp, dnsLookup,
	resolverUp, resolverLookup, resolverTimestamp,
	configRunning, configInfo,
	cycleTimestamp, cycleDuration, cycleTargets,
	reloadTotal, reloadErrors,
	fetchTotal, fetchErrors, fetchTimestamp, sourceInfo,
	buildInfo,
	networkInfo, networkTimestamp, controlUp, controlSeconds,
	entryTCPUp, entryTCPSeconds,
	udpUp, udpLossRatio, udpRTT, udpRTTMax, udpJitter, udpTimestamp,
	tcpUp, tcpSeconds,
	udpLoadUp,
	compatOK, compatTimestamp, compatCoreInfo,
}

// AllNames lists every metric name.
func AllNames() []string {
	names := make([]string, len(allMetrics))
	for i, metric := range allMetrics {
		names[i] = namespace + "_" + metric.name
	}
	return names
}
