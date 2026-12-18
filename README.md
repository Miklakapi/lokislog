# lokislog

[![license](https://img.shields.io/badge/license-MIT-blue)](LICENSE)
![language](https://img.shields.io/badge/language-Go_1.27.5-blue)
![version](https://img.shields.io/github/v/tag/Miklakapi/lokislog)

A `slog` handler that sends logs to Grafana Loki, with no dependencies.

Logging does not wait for Loki: records are queued and sent in the background.
A record goes out at once, and those that arrive during a request leave together in the next one.

## Installation

```bash
go get github.com/Miklakapi/lokislog
```

## Usage

```go
loki, err := lokislog.New(lokislog.Config{
	URL: "https://loki.example/loki/api/v1/push",
}, "myapp", slog.LevelWarn)
if err != nil {
	return err
}
defer loki.Close()

slog.SetDefault(slog.New(slog.NewMultiHandler(slog.NewTextHandler(os.Stderr, nil), loki)))
```

`Close` sends what is still queued.
`os.Exit` skips deferred calls, so call `Close` before it.

When a record has to arrive, send it with `Send`, which waits and returns an error:

```go
record := slog.NewRecord(time.Now(), slog.LevelWarn, "backup failed", 0)
err := loki.Send(ctx, record)
```

Records get the labels `job`, the name given to `New`, and `host`, the hostname.

A record is lost when Loki does not take it or when 1000 others already wait.
The reason is printed to stderr and there are no retries.

## Configuration

`Config` has YAML tags, so it can be a part of the application's own configuration file.

| Option                 | Default  | Description                             |
| ---------------------- | -------- | --------------------------------------- |
| `url`                  | required | Push endpoint of Loki                   |
| `timeout`              | `3s`     | Time limit of one request               |
| `basic_auth`           | none     | `username` and `password`               |
| `ca_file`              | none     | Certificate of a local CA               |
| `insecure_skip_verify` | `false`  | Accept any certificate                  |
| `labels`               | none     | Labels added to `job` and `host`        |
