# lokislog

[![license](https://img.shields.io/badge/license-MIT-blue)](LICENSE)
![language](https://img.shields.io/badge/language-Go_1.27.5-blue)
![version](https://img.shields.io/github/v/tag/Miklakapi/lokislog)

A `slog` handler that sends logs to Grafana Loki, with no dependencies.

Every record is sent in its own request, and the log call waits for it, up to the timeout.
This suits applications that log a few lines now and then, not busy ones.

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

slog.SetDefault(slog.New(slog.NewMultiHandler(slog.NewTextHandler(os.Stderr, nil), loki)))
```

Records get the labels `job`, the name given to `New`, and `host`, the hostname.
A record that cannot be sent is lost, and the reason is printed to stderr.

## Configuration

`Config` has YAML tags, so it can be a part of the application's own configuration file.

| Option                 | Default  | Description                             |
| ---------------------- | -------- | --------------------------------------- |
| `url`                  | required | Push endpoint of Loki                   |
| `timeout`              | `3s`     | Time limit of one request               |
| `basic_auth`           | none     | `username` and `password`               |
| `ca_file`              | none     | Certificate of a local CA               |
| `insecure_skip_verify` | `false`  | Accept any certificate                  |
