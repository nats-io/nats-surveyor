[![License][License-Image]][License-Url] [![Build][Build-Status-Image]][Build-Status-Url] [![Coverage][Coverage-Image]][Coverage-Url]

# NATS Surveyor

NATS Monitoring, Simplified.

NATS surveyor polls the NATS server for `Statz` messages to generate data for
Prometheus.  This allows a single exporter to connect to any NATS server and
get an entire picture of a NATS deployment without requiring extra monitoring
components or sidecars.  Surveyor has been used extensively by [Synadia](https://synadia.com).

[System accounts](https://docs.nats.io/nats-server/configuration/sys_accounts)
must be enabled to use surveyor.

### Commercial Options
If you want a "batteries-included" approach to high-cardinality NATS monitoring and observability, try the standalone [Synadia Insights](https://www.synadia.com/insights).

## Usage

```text
Usage:
  nats-surveyor [flags]

Flags:
  -s, --servers string                      NATS Cluster url(s) (NATS_SURVEYOR_SERVERS) (default "nats://127.0.0.1:4222")
  -c, --count int                           Expected number of servers (-1 for undefined). (NATS_SURVEYOR_COUNT) (default 1)
      --timeout duration                    Polling timeout (NATS_SURVEYOR_TIMEOUT) (default 3s)
      --server-discovery-timeout duration   Maximum wait time between responses from servers during server discovery.
                                            Use in conjunction with -count=-1. (NATS_SURVEYOR_SERVER_DISCOVERY_TIMEOUT) (default 500ms)
      --creds string                        Credentials File (NATS_SURVEYOR_CREDS)
      --nkey string                         Nkey Seed File (NATS_SURVEYOR_NKEY)
      --jwt string                          User JWT. Use in conjunction with --seed (NATS_SURVEYOR_JWT)
      --seed string                         Private key (nkey seed). Use in conjunction with --jwt (NATS_SURVEYOR_SEED)
      --user string                         NATS user name or token (NATS_SURVEYOR_USER)
      --password string                     NATS user password (NATS_SURVEYOR_PASSWORD)
      --token-file string                   Path to a file with a bearer token (NATS_SURVEYOR_TOKEN_FILE)
      --tlscert string                      Client certificate file for NATS connections. (NATS_SURVEYOR_TLSCERT)
      --tlskey string                       Client private key for NATS connections. (NATS_SURVEYOR_TLSKEY)
      --tlscacert string                    Client certificate CA on NATS connections. (NATS_SURVEYOR_TLSCACERT)
      --tlsfirst                            Whether to use TLS First connections. (NATS_SURVEYOR_TLSFIRST)
  -p, --port int                            Port to listen on. (NATS_SURVEYOR_PORT) (default 7777)
  -a, --addr string                         Network host to listen on. (NATS_SURVEYOR_ADDR) (default "0.0.0.0")
      --http-tlscert string                 Server certificate file (Enables HTTPS). (NATS_SURVEYOR_HTTP_TLSCERT)
      --http-tlskey string                  Private key for server certificate (used with HTTPS). (NATS_SURVEYOR_HTTP_TLSKEY)
      --http-tlscacert string               Client certificate CA for verification (used with HTTPS). (NATS_SURVEYOR_HTTP_TLSCACERT)
      --http-user string                    Enable basic auth and set user name for HTTP scrapes. (NATS_SURVEYOR_HTTP_USER)
      --http-pass string                    Set the password for HTTP scrapes. NATS bcrypt supported. (NATS_SURVEYOR_HTTP_PASS)
      --prefix string                       Replace the default prefix for all the metrics. (NATS_SURVEYOR_PREFIX)
      --observe string                      Listen for observation statistics based on config files in a directory. (NATS_SURVEYOR_OBSERVE)
      --jetstream string                    Listen for JetStream Advisories based on config files in a directory. (NATS_SURVEYOR_JETSTREAM)
      --accounts                            Export per-account metrics (NATS_SURVEYOR_ACCOUNTS)
      --accounts-detailed                   Export granular per-account bytes and message metrics (NATS_SURVEYOR_ACCOUNTS_DETAILED)
      --gatewayz                            Export gateway metrics (NATS_SURVEYOR_GATEWAYZ)
      --raftz                               Export metalayer Raft group metrics from raftz endpoint (NATS_SURVEYOR_RAFTZ)
      --raftz-groups                        Export per Raft group metrics from raftz endpoint, requires --raftz (high cardinality) (NATS_SURVEYOR_RAFTZ_GROUPS)
      --raftz-groups-active-only            Export per Raft group metrics only for groups that are not idle, requires --raftz-groups (NATS_SURVEYOR_RAFTZ_GROUPS_ACTIVE_ONLY)
      --raftz-account string                Restrict raftz collection to this account, defaults to the system account (NATS_SURVEYOR_RAFTZ_ACCOUNT)
      --jsz string                          Export jsz metrics optionally, one of: all|streams|consumers (NATS_SURVEYOR_JSZ)
      --jsz-limit int                       Limit the number of returned account jsz metrics (NATS_SURVEYOR_JSZ_LIMIT) (default 1024)
      --jsz-leaders-only                    Fetch jsz metrics from stream and consumer leaders only (NATS_SURVEYOR_JSZ_LEADERS_ONLY)
      --jsz-filter jsz-filter               Fetch selected jsz metrics only(comma separated list). Metrics: stream_total_messages,stream_total_bytes,stream_first_seq,stream_last_seq,stream_consumer_count,stream_subject_count,consumer_delivered_consumer_seq,consumer_delivered_stream_seq,consumer_ack_floor_consumer_seq,consumer_ack_floor_stream_seq,consumer_num_ack_pending,consumer_num_pending,consumer_num_redelivered,consumer_num_waiting (NATS_SURVEYOR_JSZ_FILTER) (default [])
      --sys-req-prefix string               Subject prefix for system requests ($SYS.REQ) (NATS_SURVEYOR_SYS_REQ_PREFIX) (default "$SYS.REQ")
      --log-level string                    Log level, one of: trace|debug|info|warn|error|fatal|panic (NATS_SURVEYOR_LOG_LEVEL) (default "info")
      --config string                       config file (default is ./nats-surveyor.yaml)
  -h, --help                                help for nats-surveyor
  -v, --version                             version for nats-surveyor
```

System account credentials can be provided in 4 ways:

- using `--creds` option to supply chained credentials file (containing JWT and NKey seed):

```sh
./nats-surveyor --creds ./test/SYS.creds
2019/10/14 21:35:40 Connected to NATS Deployment: 127.0.0.1:4222
2019/10/14 21:35:40 No certificate file specified; using http.
2019/10/14 21:35:40 Prometheus exporter listening at http://0.0.0.0:7777/metrics
```

- using `--jwt` and `--seed` options to provide user JWT and NKey seed directly:

```sh
./nats-surveyor --jwt $NATS_USER_JWT --seed $NATS_NKEY_SEED
2019/10/14 21:35:40 Connected to NATS Deployment: 127.0.0.1:4222
2019/10/14 21:35:40 No certificate file specified; using http.
2019/10/14 21:35:40 Prometheus exporter listening at http://0.0.0.0:7777/metrics
```

- using `--token-file` flag to point to a file containing the token:

```sh
./nats-surveyor --user sys --token-file /var/run/secrets/tokens/<token>
  2025/08/29 22:14:20 Connected to NATS Deployment: 127.0.0.1:4222
  2025/08/29 22:14:20 Prometheus exporter listening at http://0.0.0.0:7777/metrics
```

- using `--user` and `--password` flags

## Config

### Config Files

Surveyor uses [Viper](https://github.com/spf13/viper) to read configs, so it will support all file types that Viper supports (JSON, TOML, YAML, HCL, envfile, and Java properties)

To use a config file pass the `--config` flag. The defaults are `/etc/nats-surveyor/nats-surveyor[.ext]` and `./nats-surveyor[.ext]` with one of the supported extensions.

The config is simple, just set each flag in the config file. Example `nats-surveyor.yaml`:

```yaml
servers: nats://127.0.0.1:4222
accounts: true
log-level: debug
```

### Environment Variables

Environment variables are also taken into account. Any environment variable that is prefixed with `NATS_SURVEYOR_` will be read.

Each flag has a matching environment variable, flag names should be converted to uppercase and dashes replaced with underscores.  Example:

```
NATS_SURVEYOR_SERVERS=nats://127.0.0.1:4222
NATS_SURVEYOR_ACCOUNTS=true
NATS_SURVEYOR_LOG_LEVEL=debug
NATS_SURVEYOR_USER=myuser
NATS_SURVEYOR_PASSWORD=mypassword
```

## Metrics

Scrape output is the in form of nats_core_NNNN_metric, where NNN is `server`, `route`, or `gateway`.

To aid filtering, each metric has labels.  These include `server_cluster`, `server_name`, and `server_id`.
Routes have the additional label `server_route_name` and gateways have the additional label `server_gateway_name`.

The info metrics has a nats_server_version label with the current version.

Additionally, there is a `nats_up` metric that will normally return 1, but will return 0
and no server metrics when there is no connectivity to the NATS system.  This allows users
to differentiate between a problem with the exporter itself and connectivity with the NATS
system.  The metrics of [service observations](#service-observations) and
[JetStream advisories](#jetstream) remain.

## JSZ Metrics

Since v0.9.1, nats-surveyor supports collecting stream and consumer metrics. By default, surveyor will collect all the metrics
from all the replicas from streams and consumers which depending of the size of your deployment, can result in high cardinality
issues in the Prometheus setup.  To narrow down the list of metrics to be exported there are a few options.

- Using `--jsz=streams` to make sure that only the streams metrics is collected (if consumer metrics are not needed).

- Using `--jsz-leaders-only` to skip data from the stream and consumer replicas.

- Using `--jsz-filter` to decrease number of consumer metrics:

  The following list of metrics for consumers is available to be used as filters:

  ```
  consumer_delivered_consumer_seq
  consumer_delivered_stream_seq
  consumer_ack_floor_consumer_seq
  consumer_ack_floor_stream_seq
  consumer_num_ack_pending
  consumer_num_pending
  consumer_num_redelivered
  consumer_num_waiting
  ```

For example, the following will make surveyor only collect the metrics from the leaders
and picking up `num_pending`, `num_ack_pending` and `num_waiting` from the consumers.
  
```
  nats-surveyor --jsz=all \
                --jsz-leaders-only \
                --jsz-filter=consumer_num_pending,consumer_num_ack_pending,consumer_num_waiting
```

## RAFTZ Metrics

`--raftz` exports the state of the metalayer Raft group (`_meta_`) of every server as
`nats_core_raftz_meta_committed`, `nats_core_raftz_meta_applied` and `nats_core_raftz_meta_pindex`.

The metalayer is the least loaded Raft group in a cluster: it only carries metadata such as
stream and consumer create, update and peer assignment. A node that is falling behind
internally is usually falling behind on the *asset* groups, that is the per stream and per
consumer Raft groups, while the metalayer stays perfectly current. `--raftz-groups` adds a
per group family covering those, using the same `server_cluster`, `server_name` and
`server_id` labels plus `account` and `group`:

```
nats_core_raftz_group_state                 0 follower, 1 leader, 2 candidate, 3 closed, -1 unknown
nats_core_raftz_group_size                  peers in the group
nats_core_raftz_group_quorum_needed         peers needed for quorum
nats_core_raftz_group_committed             highest committed log entry index
nats_core_raftz_group_applied               highest applied log entry index
nats_core_raftz_group_pindex                log entry index at last snapshot
nats_core_raftz_group_term                  current term
nats_core_raftz_group_observer              1 if this node is an observer
nats_core_raftz_group_paused                1 if quorum is paused because this node is too far behind
nats_core_raftz_group_catching_up           1 if this node is catching up
nats_core_raftz_group_overrun               1 if committed is too far ahead of applied
nats_core_raftz_group_overrun_count         counter, times the server decided the group was overrun
nats_core_raftz_group_ipq_proposal_len      outbound proposals queued
nats_core_raftz_group_ipq_entry_len         inbound append entries queued
nats_core_raftz_group_ipq_resp_len          inbound append entry responses queued
nats_core_raftz_group_ipq_apply_len         committed entries queued for the asset layer to apply
nats_core_raftz_group_wal_msgs              entries in the write ahead log
nats_core_raftz_group_wal_bytes             size of the write ahead log
```

`ipq_apply_len` is the one to watch: it grows when Raft has committed entries but the stream
or consumer monitor cannot keep up, which is almost always disk or a blocked monitor
goroutine. `overrun_count` is the server's own verdict that a group got into trouble, and it
is exported as a counter, so any increase is worth an alert. Everything else is a gauge.

Apply lag is not precomputed, since it is a subtraction in PromQL over the raw gauges:

```
nats_core_raftz_group_committed - nats_core_raftz_group_applied
```

### Cardinality

`--raftz-groups` is off by default because it is expensive. Every Raft group of every
account is exported for every server that hosts a replica of it, which means one series set
per stream replica and one per consumer replica, times 18 series. A cluster with 500 streams
at R3 and 5 consumers each is around 9000 groups and roughly 160k series per scrape.

Two options narrow it down:

- `--raftz-account` restricts collection to a single account, which is passed through to the
  server as the raftz account filter. Note that the metalayer group lives in the system
  account, so setting this to any other account also stops the `raftz_meta_*` series.

- `--raftz-groups-active-only` exports a group only when it is not idle, that is when it has
  committed entries waiting to be applied, or the server has flagged it as paused, catching
  up or overrun. This keeps the healthy majority of groups out of the scrape entirely, at the
  cost of series that appear and disappear, which breaks `rate()` and `increase()` across the
  gaps. Use it for capacity reasons, not as the basis for rate based alerting.

## Docker Compose

An easy way to start the NATS Surveyor stack (Grafana, Prometheus, and NATS
Surveyor) is through docker compose.

Follow these links for installation instructions:

- [Docker Installation](https://docs.docker.com/engine/install/)
- [Docker Compose Installation](https://docs.docker.com/compose/install/)

The included `docker-compose` setup supports authentication using either creds file
or username/password:

**Using credential file:**

`NATS_SURVEYOR_CREDS=/path/to/SYS.creds NATS_SURVEYOR_SERVERS=nats://host.docker.internal:4222 docker compose up --pull always`

**Using username/password:**

`NATS_SURVEYOR_USER=system NATS_SURVEYOR_PASSWORD=s3cret NATS_SURVEYOR_SERVERS=nats://host.docker.internal:4222 docker compose up --pull always`

**Using the survey.sh helper script:**

```bash
./survey.sh nats://host.docker.internal:4222 1 ./SYS.creds
```

### Environment Variables

The following environment variables MUST be set, either in your environment or
through the [.env](./docker-compose/.env) file that is automatically read by
docker-compose.  There is a `survey.sh` script that will set them for you as
a convenience.

| Environment Variable | Example | Description |
|--|--|--|
| NATS_SURVEYOR_SERVERS | nats://hostname:4222 | The URLs of any deployed NATS server(s) |
| NATS_SURVEYOR_CREDS   | ./SYS.creds          | NATS 2.0 System Account credentials |
| NATS_SURVEYOR_SERVER_COUNT | 9               | Number of expected NATS servers |
| PROMETHEUS_STORAGE    | ./storage/prometheus | Path to store prometheus data locally |
| SURVEYOR_DOCKER_TAG   | latest               | Surveyor docker tag to pull |
| PROMETHEUS_DOCKER_TAG | latest               | Prometheus docker tag to pull |
| GRAFANA_DOCKER_TAG    | latest               | Grafana docker tag to pull |

Note:  For referencing files and paths, docker always expects volume mounts
to be either a fully qualified directory, or a relative directory beginning
with with `./`.

#### Server URLs

You only need to connect to a single NATS server to monitor your entire NATS
deployment.  In configuring NATS_SURVEYOR_SERVERS, only one server is required,
but it's recommended you provide a list for backup servers to connect to, e.g.
`nats://host1:4222,nats://host2:5222`.  Valid urls are formatted as `hostname`
(defaulting to port 4222), `hostname:port`, or `nats://hostname:port`.

### Starting Up

You can start the Surveyor stack two ways.  The first is through docker
compose.  Ensure the environment varibles are set, that you are working
from the /docker-compose directory and run `docker compose up --pull always`.

```bash
$ docker compose up --pull always
Recreating nats-surveyor ... done
Recreating prometheus    ... done
Recreating grafana       ... done
Attaching to nats-surveyor, prometheus, grafana
...
```

Alternatively, you can pass variables into the `survey.sh` script in the
docker-compose directory.

```bash
$ ./survey.sh
usage: survey.sh <url> <server count> <system credentials>
```

e.g.

`./survey.sh  nats://mydeployment:4222 24 /privatekeys/SYS.creds`

If things aren't working, look in the output for any lines that contain
`exited with code 1` and address the problem. They are usually docker
volume mount problems or connectivity problems.

Next, with your browser, navigate to <http://127.0.0.1:3000>, or if you are
running the Surveyor stack remotely, the hostname of the host running the
NATS surveyor stack, e.g. `http://yourremotehost:3000`.

The first time you connect, you'll need to login:

- User:  *admin*
- Password: *admin*

After logging in, navigate to "Manage dashboards" and you'll see a dashboard
available named [**NATS Surveyor**](http://localhost:3000/dashboards?query=NATS%20Surveyor), where you'll be able to monitor your
entire NATS deployment.

### Stopping (while keeping the containers)

To stop the surveyor stack, but keep the containers run: `docker compose stop`

### Restarting Surveyor

To restart the surveyor stack after being stopped, run: `docker compose up`

### Stopping and removing containers

To cleanup your installation, run: `docker compose down`

### Running Surveyor as a service

For platforms that support `systemd`, [surveyor.service](./docker-compose/surveyor.service)
is provided as a service definition template.  Modify and save this file as
`/etc/systemd/system/surveyor.service`.

`systemctl start surveyor` will launch the service.

### Errors

The logs should normally contain enough information about the cause of
problems or errors.

If you encounter a Prometheus error of:
`panic: Unable to create mmap-ed active query log`, set the UID of the
container to match the UID of your user in the
[docker-compose](./docker-compose/docker-compose.yml) file.

e.g:

```yaml
  prometheus:
    image: prom/prometheus:${PROMETHEUS_DOCKER_TAG}
    user: "1000:1000"
```

If the above doesn't work, using `root` will work but may pose a
security thread to the node it is running on.

```yaml
  prometheus:
    image: prom/prometheus:${PROMETHEUS_DOCKER_TAG}
    user: root
```

More information can be found [here](https://github.com/prometheus/prometheus/issues/5976).

Alternatively, on Linux you may need to manually set write permissions for the
bind-mounted prometheus data directory(`storage`).

## Service Observations

Services can be observed by creating JSON files in the `observations` directory.
The file extension must be `.json`.
Only one authentication method needs to be provided.
Example file format:

```json
{
  "name":       "my service",
  "topic":      "email.subscribe.>",
  "jwt":        "jwt portion of creds, must include seed also",
  "seed":       "seed portion of creds, must include jwt also",
  "credential": "/path/to/file.creds",
  "nkey":       "nkey seed",
  "token":      "token",
  "username":   "username, must include password also",
  "password":   "password, must include user also",
  "tls_ca":     "/path/to/ca.pem, defaults to surveyor's ca if one exists",
  "tls_cert":   "/path/to/cert.pem, defaults to surveyor's cert if one exists",
  "tls_key":    "/path/to/key.pem, defaults to surveyor's key if one exists"
}
```

Files are watched and updated using [fsnotify](https://github.com/fsnotify/fsnotify)

## JetStream

JetStream can be monitored on a per-account basis by creating JSON files in the `jetstream` directory.
The file extension must be `.json`.
Only one authentication method needs to be provided.
Be sure that you give access to the `$JS.EVENT.>` subject to your user.
Example file format:

### Credentials

```json
{
  "name":       "my account",
  "jwt":        "jwt portion of creds, must include seed also",
  "seed":       "seed portion of creds, must include jwt also",
  "credential": "/path/to/file.creds",
  "nkey":       "nkey seed",
  "token":      "token",
  "username":   "username, must include password also",
  "password":   "password, must include user also",
  "tls_ca":     "/path/to/ca.pem, defaults to surveyor's ca if one exists",
  "tls_cert":   "/path/to/cert.pem, defaults to surveyor's cert if one exists",
  "tls_key":    "/path/to/key.pem, defaults to surveyor's key if one exists"
}
```

Files are watched and updated using [fsnotify](https://github.com/fsnotify/fsnotify)

## Listener Health

Every service observation and JetStream config file starts a listener. A listener that is not
working looks like one with nothing to report, so these metrics show whether it can work:

| Metric | Labels | Value |
| --- | --- | --- |
| `nats_jetstream_advisory_listener_connected` | `listener_id`, `account` | 1 if the listener's connection is up, 0 if not |
| `nats_latency_observation_listener_connected` | `listener_id`, `service` | 1 if the listener's connection is up, 0 if not |
| `nats_jetstream_advisory_failed_configs` | | Number of config files and directories that fail to load |
| `nats_latency_observation_failed_configs` | | Number of config files and directories that fail to load |

`listener_id` is the path of the config file. Listeners with the same credentials share a connection.

A listener reads 0 when:

- It cannot reach NATS, or NATS rejects its credentials. Surveyor keeps trying, so the listener
  recovers once the server is back or accepts the credentials. The log has `could not connect`, with
  the credentials used, for the first error of each outage and for the first time a server turns the
  connection down. This also happens to a working listener whose config file is changed to
  credentials that NATS rejects.
- Its connection was closed for good, which logs `connection closing`. Restart surveyor.

A 1 does not mean that messages arrive. A user without permission to subscribe is still connected,
and the log then has a `Permissions Violation` error. A connection that the network drops silently
reads 1 for some minutes, until a ping times out.

A config file that never loaded has no listener, so it is only in the `failed_configs` metrics. If a
change to a file fails to load, its listener keeps running with the previous config. The log names
the file and the reason at error level. Surveyor loads a file again when the file itself changes. It
does not notice other fixes, such as a missing credentials file that appears, changed permissions, a
config directory that was missing or is created again, or an updated Kubernetes ConfigMap. Restart
surveyor after those.

Example Prometheus alerts:

```yaml
groups:
  - name: nats-surveyor-listeners
    rules:
      - alert: NatsSurveyorListenerDisconnected
        # nats_up leaves out an outage of the whole NATS system, which needs an alert of its own
        expr: |
          (nats_jetstream_advisory_listener_connected == 0 or nats_latency_observation_listener_connected == 0)
          and on (job, instance) nats_up == 1
        # longer than a normal reconnect, which also reads 0
        for: 5m
        annotations:
          summary: "Surveyor listener {{ $labels.listener_id }} is not connected"
      - alert: NatsSurveyorConfigFailed
        expr: nats_jetstream_advisory_failed_configs + nats_latency_observation_failed_configs > 0
        for: 1m
        annotations:
          summary: "{{ $value }} listener configs fail to load in surveyor {{ $labels.instance }}"
```

A listener that is connecting can add up to half a second to a scrape.

## Development

The easiest way to test your changes is to build local image:

```
docker build -t natsio/nats-surveyor:latest --debug .
```

You can then use the image against local cluster from docker-compse:

```
NATS_SURVEYOR_USER=system NATS_SURVEYOR_PASSWORD=s3cret NATS_SURVEYOR_SERVERS=nats://host.docker.internal:4222 docker compose up
```

## TODO

- [ ] Windows builds
- [ ] Other events (connections, disconnects, etc)

[License-Url]: https://www.apache.org/licenses/LICENSE-2.0
[License-Image]: https://img.shields.io/badge/License-Apache2-blue.svg
[Build-Status-Image]: https://github.com/nats-io/nats-surveyor/workflows/Testing/badge.svg
[Build-Status-Url]: https://github.com/nats-io/nats-surveyor/workflows/Testing/badge.svg
[Coverage-Url]: https://codecov.io/gh/nats-io/nats-surveyor
[Coverage-image]: https://codecov.io/gh/nats-io/nats-surveyor/branch/main/graph/badge.svg
