// Package lokislog is a slog handler that sends log records to Grafana Loki.
package lokislog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
)

// Handler sends every record in its own request and waits for the answer.
// It is meant for applications that log little, so there is no queue and no batching.
type Handler struct {
	cfg    Config
	level  slog.Level
	labels map[string]string
	client *http.Client

	text   slog.Handler // Formats the line.
	buffer *bytes.Buffer
	lock   *sync.Mutex
}

// New returns a handler whose records have the labels job and host.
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

	buffer := &bytes.Buffer{}

	return &Handler{
		cfg:    cfg,
		level:  level,
		labels: map[string]string{"job": job, "host": host},
		client: client,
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

func (h *Handler) Handle(ctx context.Context, record slog.Record) error {
	// A failing sink reports on stderr, because logging it would feed it back into itself.
	// slog ignores the error, it is for callers that must know whether a line arrived.
	err := h.push(ctx, record)
	if err != nil {
		fmt.Fprintln(os.Stderr, "loki:", err)
	}

	return err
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

func (h *Handler) push(ctx context.Context, record slog.Record) error {
	line, err := h.format(ctx, record)
	if err != nil {
		return err
	}

	body, err := json.Marshal(map[string]any{
		"streams": []any{map[string]any{
			"stream": h.labels,
			"values": [][2]string{{strconv.FormatInt(record.Time.UnixNano(), 10), line}},
		}},
	})
	if err != nil {
		return err
	}

	// A record about a canceled request has to arrive too, the client's timeout still applies.
	request, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodPost, h.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	if auth := h.cfg.BasicAuth; auth != nil {
		request.SetBasicAuth(auth.Username, auth.Password)
	}

	response, err := h.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	if response.StatusCode >= 300 {
		return rejection(response)
	}

	return nil
}

// Loki says in the body why it rejected a record.
func rejection(response *http.Response) error {
	reason, _ := io.ReadAll(io.LimitReader(response.Body, 512))

	return fmt.Errorf("unexpected status: %s: %s", response.Status, bytes.TrimSpace(reason))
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
