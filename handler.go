// Package lokislog is a slog handler that sends log records to Grafana Loki.
package lokislog

import (
	"bytes"
	"context"
	"log/slog"
	"maps"
	"os"
	"strings"
	"sync"
)

// Handler queues records and sends them in the background, so logging does not wait for Loki.
// A record goes out at once, those that arrive during a request leave together in the next one.
type Handler struct {
	level  slog.Level
	sender *sender

	text   slog.Handler // Formats the line.
	buffer *bytes.Buffer
	lock   *sync.Mutex
}

// New returns a handler whose records have the labels job and host, and those of the config.
// Close it before the application exits, or the queued records are lost.
func New(cfg Config, job string, level slog.Level) (*Handler, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	cfg.URL = strings.TrimSpace(cfg.URL)

	client, err := cfg.client()
	if err != nil {
		return nil, err
	}

	host, err := os.Hostname()
	if err != nil {
		return nil, err
	}

	labels := map[string]string{}
	maps.Copy(labels, cfg.Labels)
	labels["job"], labels["host"] = job, host

	buffer := &bytes.Buffer{}

	return &Handler{
		level:  level,
		sender: startSender(cfg, labels, client),
		text: slog.NewTextHandler(buffer, &slog.HandlerOptions{
			Level:       slog.LevelDebug,
			ReplaceAttr: dropTime, // Loki stores the time itself.
		}),
		buffer: buffer,
		lock:   &sync.Mutex{},
	}, nil
}

func (h *Handler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level
}

// Handle queues the record. It fails only when the record cannot be queued.
func (h *Handler) Handle(ctx context.Context, record slog.Record) error {
	line, err := h.format(ctx, record)
	if err != nil {
		return report(err)
	}

	return report(h.sender.enqueue(entry(record, line)))
}

// Send delivers the record at once, whatever its level, and tells whether Loki took it.
func (h *Handler) Send(ctx context.Context, record slog.Record) error {
	line, err := h.format(ctx, record)
	if err != nil {
		return err
	}

	return h.sender.push(ctx, [][2]string{entry(record, line)})
}

// Close sends the queued records and stops the handler, and all that were made from it.
func (h *Handler) Close() {
	h.sender.close()
}

func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := *h
	next.text = h.text.WithAttrs(attrs)
	return &next
}

func (h *Handler) WithGroup(name string) slog.Handler {
	next := *h
	next.text = h.text.WithGroup(name)
	return &next
}

func (h *Handler) format(ctx context.Context, record slog.Record) (string, error) {
	h.lock.Lock()
	defer h.lock.Unlock()

	h.buffer.Reset()
	if err := h.text.Handle(ctx, record); err != nil {
		return "", err
	}

	return string(bytes.TrimSpace(h.buffer.Bytes())), nil
}

func dropTime(groups []string, attr slog.Attr) slog.Attr {
	if len(groups) == 0 && attr.Key == slog.TimeKey {
		return slog.Attr{}
	}
	return attr
}
