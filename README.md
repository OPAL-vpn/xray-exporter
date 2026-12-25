# xray-exporter

A Prometheus exporter that measures what a set of Xray client configs actually
do from one machine. Every config is started in-process, as an xray-core
instance linked into this binary, and probed through its tunnel; the last cycle
is served at `/metrics`.

## What it can measure

For every config in the config set (a filename stem, or the panel's label;
see [Config sources](#config-sources)), once per `INTERVAL` (default 5 min):

- **HTTPS through the tunnel**, for every target: status, certificate verdict,
  TTFB and total time. Requests use an injected socks5 inbound, so they take a
  user's path.
- **Tunnel DNS**, for every target: an `A` query through an injected
  `dokodemo-door` inbound forwarded to `dns_upstream`. Up means any DNS response.
- **DoH and DoT through the tunnel**, for each configured resolver transport:
  can this tunnel carry encrypted DNS.
- **Controls**, once per cycle: an `https` GET, a `tcp` connect or a `dns`
  lookup on each named host.
- **Entry connects**, with `entry_tcp`: a direct TCP connect to the first
  outbound address of each running config.
- **Incy compatibility**, with a [`ferrum` block](#incy-compatibility): does the
  config also work on the core inside the Incy app.
- **The egress network**, once an hour: the AS name and country `ipinfo.io`
  reports for this host, aged by its own timestamp.

## Quick start

```sh
cd deploy
mkdir -p xray
cp ../examples/xray-exporter-config.yml .     # then edit: no targets are built in
cp /path/to/*.json xray/                      # one full xray client config per file
docker compose up -d
curl -s localhost:9787/metrics | grep '^xray_'
```

A fresh deployment measures nothing until `xray-exporter-config.yml` exists and
at least one config JSON is in `xray/` — or, with a
[Remnawave source](#config-sources) configured, until the panel returns one.

`docker compose` pulls the released image. Without compose, run the same image
from the directory holding `xray/` and `xray-exporter-config.yml`:

```sh
docker pull ghcr.io/opal-vpn/xray-exporter:latest
docker run --rm \
  -p 9787:9787 \
  -v "$PWD/xray:/config/xray:ro" \
  -v "$PWD/xray-exporter-config.yml:/config/xray-exporter-config.yml:ro" \
  ghcr.io/opal-vpn/xray-exporter:latest
```

See tags on the [releases page](https://github.com/OPAL-vpn/xray-exporter/releases).

### Building from source

To build the image yourself, from the repository root:

```sh
docker build -f deploy/Dockerfile -t xray-exporter:dev .
docker run --rm xray-exporter:dev --version
docker run --rm \
  -p 9787:9787 \
  -v "$PWD/deploy/xray:/config/xray:ro" \
  -v "$PWD/deploy/xray-exporter-config.yml:/config/xray-exporter-config.yml:ro" \
  xray-exporter:dev
```

`xray-exporter --once [--out FILE] [--deadline 5m]` skips the listener and the
timer, runs one cycle, prints a human-readable table and exits non-zero when
no config was found, or when one failed to start or did not finish its cycle.
With a [`ferrum` block](#incy-compatibility) it also runs those checks, and a
config that fails only on Ferrum makes it exit non-zero too.

## Configuration

All configuration is environment variables; the defaults are what the image
sets.

| Env | Default | Purpose |
|---|---|---|
| `LISTEN_ADDR` | `:9787` | metrics listener |
| `XRAY_CONFIG_DIR` | `/config/xray` | default directory for the directory source |
| `EXPORTER_CONFIG_FILE` | `/config/xray-exporter-config.yml` | targets, resolvers and the config source |
| `INTERVAL` | `5m` | cycle period |
| `WORKERS` | `8` | concurrent probes per config |
| `PROBE_TIMEOUT` | `10s` | per HTTP/DNS probe |
| `RESOLVER_TIMEOUT` | `5s` | per DoH/DoT probe |
| `CONTROL_TIMEOUT` | `5s` | per direct [reachability](#reachability) probe, controls and entry connects |
| `XRAY_LOG_LEVEL` | `warning` | xray's own verbosity |
| `XRAY_LOCATION_ASSET` | `/usr/local/share/xray` | geo asset directory |
| `FERRUM_RUNNER` | `/usr/local/bin/ferrum-runner` | helper that runs Incy's core |
| `XRAY_LOG_FILE` | unset | mirror xray's stream into one file |
| `LOG_LEVEL` | `info` | exporter's own log level |

`XRAY_LOCATION_ASSET` points at the image's baked-in `geoip.dat`/`geosite.dat`;
override it only to mount your own.

## Config sources

`xray-exporter-config.yml` names where the configs come from in one optional
block. Without it the exporter reads every `*.json` file in `XRAY_CONFIG_DIR`,
as it always has.

A directory, stated explicitly (the `path` defaults to `XRAY_CONFIG_DIR`):

```yaml
xray_config_source:
  type: directory
  path: /config/xray
```

A Remnawave panel, fetched every `refresh` (default `5m`; `0` fetches at startup
and on `SIGHUP` only):

```yaml
xray_config_source:
  type: remnawave
  url: https://panel.example.com/api/sub/<shortUuid>
  refresh: 5m
```

`url` is the subscription *API* URL: the exporter appends `/json` unless the
path already ends with it, and only the Xray JSON array form is accepted — a
mihomo or plain-text subscription is a fetch failure. `path` and `url` are
mutually exclusive, `refresh` is remnawave-only. The block replaces nothing else: `targets:`,
`dns_resolvers:` and `dns_probe_domain` keep their meaning for both sources.
One request per interval — none on a timer when `refresh: 0` — with
`Accept: application/json`, a 20 s timeout and an 8 MiB body cap. No token and
no cookie are sent.

A panel outage costs freshness, not measurement: the last successfully fetched
set keeps running and is retried at the next interval — or at the next `SIGHUP`
when `refresh: 0`. The climbing `xray_exporter_config_fetch_errors_total` and
the frozen `xray_exporter_config_fetch_timestamp_seconds` are how you see it.

By default the exporter asks for the panel's `/json` endpoint. Set `user_agent`
to fetch the URL as written with that `User-Agent` instead, so the panel answers
with the format and template it gives that app, for example
`user_agent: INCY/4.0.8/android`. The answer must still be a JSON array.

### A failed fetch keeps the previous set

Both sources behave the same way: a failed fetch keeps the last good set
running, counts a fetch error and leaves the fetch timestamp where it was. A
fetch that fails during a `SIGHUP` reload also counts a reload error, so
`xray_exporter_config_reload_errors_total` climbs there too. A readable but
empty set is still authoritative and stops every config.

### The directory source

The directory source is read at startup and on `SIGHUP`, never on a timer. A
startup with an empty or unreadable directory is fatal. Its reload errors keep
their old meaning: a config that fails to start makes the reload an error.

### Slower observatory probes

A config with an `observatory` or a `burstObservatory` probes its own paths (by
default a burst one every minute, a plain one every 10 seconds), and those
connections are made by every copy the exporter runs. `observatory_interval` (a
duration, at least `1m`) slows them:

```yaml
observatory_interval: 10m
```

It never makes probes faster: a config whose own interval is longer keeps it. An
observatory Xray would not accept (no `pingConfig`, or an interval or sampling of
the wrong type) is left as it is. Without the key every config runs exactly as
fetched.

The cost is that the exporter's copy of a balancer notices a dead path later than
a client does, which keeps its own interval. With a `burstObservatory` it takes
one or two intervals: with `10m` a balancer config can read as down for up to 20
minutes while a client has already moved on. A slowed `burstObservatory` also gets
a sampling of 1, so one failed probe marks a healthy path dead until its next
probe, up to two intervals later.

A plain `observatory` without `enableConcurrency` probes one path, sleeps the
whole interval and only then probes the next, so it needs one interval per path.
With `10m` and six paths a full pass takes about an hour, a dead path can go
unnoticed that long, and after a start the sixth path has no result for about 50
minutes: a `leastPing` balancer that selects only late paths uses its fallback
until then.

## UDP under load

`udp_under_load` repeats every `udp_targets` burst while a download runs through
the same tunnel. Loss or RTT that rises only then is congestion.

```yaml
udp_under_load:
  url: https://mirror.example.com/100mb.bin
  interval: 6h          # default: every cycle
  offset: 20m           # default: 0
  max_bytes: 20000000   # default: no cap
```

The URL must be the file itself, because redirects are not followed. If your
configs route by domain, pick a URL that leaves through the same exit as the UDP
targets.

Without `interval` and `max_bytes` the download runs in every cycle, as fast as
the tunnel allows. `interval` gives each config one pass per slot of wall-clock
time (`6h` means 00:00, 06:00, 12:00 and 18:00 UTC), plus one after a start.
`offset` shifts the slots, so several exporters do not load the same servers at
once. `max_bytes` caps one config's downloads in one pass, split evenly between
the UDP targets. A tunnel fast enough to finish early is not loaded for the rest
of the burst.

Between passes the `load="loaded"` series keep their last values.
`xray_udp_timestamp_seconds` shows how old they are.

## Incy compatibility

The Incy app does not run xray-core. Its core is Ferrum, a separate
implementation that reads the same JSON, so a config can work on xray-core and
fail in Incy. For example, Ferrum 26.11.10 drops a connection that passes more
than 16 `loopback` outbounds, and xray-core does not.

```yaml
ferrum:
  library: /ferrum/libxray_ffi.so
  download_url: https://speed.cloudflare.com/__down?bytes=1000000
  stun_addr: stun.cloudflare.com:3478   # optional; without it there is no udp check
  interval: 30m                         # default
```

Every config is checked at startup, when the config set changes and once per
`interval`:

| Check | Passes when |
|---|---|
| `start` | Ferrum accepts the config |
| `tcp` | the download completes |
| `udp` | a STUN server answers |
| `fallback` | the download completes when every balancer must use its fallback |

`fallback` exists because a vantage point with low latency never leaves the first
balancer, while users on slow connections do. It runs a copy of the config whose
observatories cannot succeed. If the chain ends in a blackhole, the copy ends in
the last balancer's first outbound instead. Configs without such a balancer have
no `fallback` series.

A failed check is repeated on xray-core with the same config. `xray_compat_ok` is
0 only when Ferrum fails and xray-core passes. When both fail, the series is
absent, because the fault is not Ferrum's. The log has the reason for every
failure. A missing or broken library is logged as an error and leaves
`xray_compat_timestamp_seconds` frozen, at the time the config appeared if no
check ever ran.

The image does not contain the library. Take it from an Incy desktop release and
mount its directory read-only at `/ferrum`:

```sh
v=3.9.12 arch=x64   # or arm64
curl -fLO "https://github.com/INCY-DEV/incy-platforms/releases/download/desktop-v$v/incy-linux-$arch-portable.zip"
mkdir -p ferrum
unzip -jo "incy-linux-$arch-portable.zip" 'incy/lib/app/resources/bin/libxray_ffi.so' -d ferrum
chmod 755 ferrum && chmod 644 ferrum/libxray_ffi.so
```

It is third-party native code that receives your configs. It runs in its own
process, without the exporter's environment. The mobile apps are released
separately and can carry another Ferrum version.

## Metrics

Namespace `xray_`. Identity of the vantage point comes from Prometheus
(`instance` and any static labels in the scrape config); the exporter adds no
self-labelling.

| Metric | Labels | Meaning |
|---|---|---|
| `xray_probe_up` | config, target | got an HTTP response |
| `xray_probe_http_status` | config, target | status code, 0 if none |
| `xray_probe_tls_ok` | config, target | certificate verified |
| `xray_probe_ttfb_seconds` | config, target | time to first byte; absent when the probe failed |
| `xray_probe_total_seconds` | config, target | full request; absent when the probe failed |
| `xray_target_timestamp_seconds` | config, target | DNS+HTTP pair completed |
| `xray_dns_up` | config, target | tunnel DNS answered |
| `xray_dns_lookup_seconds` | config, target | DNS round trip; absent when the lookup failed |
| `xray_resolver_up` | config, resolver, transport | doh / dot reachable |
| `xray_resolver_lookup_seconds` | config, resolver, transport | resolver round trip; absent when the query failed |
| `xray_resolver_timestamp_seconds` | config, resolver, transport | last attempt |
| `xray_config_running` | config | instance is up |
| `xray_config_info` | config, xray_version | 1 |
| `xray_cycle_timestamp_seconds` | config | last completed cycle |
| `xray_cycle_duration_seconds` | config | cycle wall time |
| `xray_cycle_targets_total` | config | targets attempted |
| `xray_exporter_config_reload_total` | — | counter |
| `xray_exporter_config_reload_errors_total` | — | counter |
| `xray_exporter_config_fetch_total` | — | counter, fetch attempts |
| `xray_exporter_config_fetch_errors_total` | — | counter, fetches with no usable set; climbing means the set is stale or absent |
| `xray_exporter_config_fetch_timestamp_seconds` | — | last successful fetch; absent until then |
| `xray_exporter_config_source_info` | type | 1, the configured source |
| `xray_build_info` | version, go_version | 1 |
| `xray_network_info` | as_name, country | 1, the network the host egresses from (ipinfo.io); [Reachability](#reachability) only |
| `xray_network_timestamp_seconds` | — | last successful egress lookup; absent until then |
| `xray_control_up` | kind, name, class | direct probe succeeded |
| `xray_control_seconds` | kind, name, class | round trip; absent when the control failed |
| `xray_entry_tcp_up` | config | direct connect to the config's entry succeeded |
| `xray_entry_tcp_seconds` | config | connect time; absent when the connect failed |
| `xray_compat_ok` | config, core, check | 0: only this core fails; absent: xray-core fails too, or not checked; [Incy compatibility](#incy-compatibility) only |
| `xray_compat_timestamp_seconds` | config, core | last completed check; the time the config appeared until then |
| `xray_compat_core_info` | core, version | 1 |

Every expected series exists from the first scrape with `up` at 0. Timing and
quality series appear only after a success and are dropped when a probe fails:
a 0 would chart as infinitely fast and poison averages, and carrying the last
value forward would plot a stale measurement as current. A failed probe sets
its `up` gauge to 0, moves the timestamp forward and leaves a gap in the charts.
Status and timestamp series disappear only with their config or target.

## Dashboard

`deploy/grafana/dashboard.json` imports as-is into any Grafana with a Prometheus
datasource: every panel reads a `datasource` variable, so no UID is baked in. It
ships `instance` → `config` → `target` variables, all multi-select with `All` as
the default. See `deploy/grafana/README.md`.

## Licence

xray-exporter is licensed under the MIT Licence — see `LICENSE`.

xray-core is licensed under MPL-2.0 and is linked into this binary as a Go
dependency; the image contains no separate xray executable and no part of Incy.
The injection
approach is derived from `github.com/batonogov/xray-health-exporter` (MIT) —
see `NOTICE`.
