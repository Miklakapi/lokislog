package lokislog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
)

// The most records that wait for Loki, newer ones are dropped.
const queueSize = 1000

type sender struct {
	cfg    Config
	labels map[string]string
	client *http.Client

	queue  chan [2]string
	done   chan struct{}
	lock   sync.Mutex // Guards the closing of the queue.
	closed bool
}

func startSender(cfg Config, labels map[string]string, client *http.Client) *sender {
	s := &sender{
		cfg:    cfg,
		labels: labels,
		client: client,
		queue:  make(chan [2]string, queueSize),
		done:   make(chan struct{}),
	}
	go s.run()

	return s
}

func (s *sender) enqueue(value [2]string) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if s.closed {
		return errors.New("handler is closed, record dropped")
	}

	select {
	case s.queue <- value:
		return nil
	default:
		return errors.New("queue is full, record dropped")
	}
}

func (s *sender) close() {
	s.lock.Lock()
	if !s.closed {
		s.closed = true
		close(s.queue)
	}
	s.lock.Unlock()

	<-s.done
}

func (s *sender) run() {
	defer close(s.done)

	for first := range s.queue {
		batch := s.collect(first)
		if err := s.push(context.Background(), batch); err != nil {
			report(fmt.Errorf("%d records lost: %w", len(batch), err))
		}
	}
}

// collect takes what is already waiting, it never waits for more.
func (s *sender) collect(first [2]string) [][2]string {
	batch := [][2]string{first}

	// Only this goroutine receives, so the waiting records stay there.
	for range len(s.queue) {
		batch = append(batch, <-s.queue)
	}

	return batch
}

func (s *sender) push(ctx context.Context, values [][2]string) error {
	body, err := json.Marshal(map[string]any{
		"streams": []any{map[string]any{"stream": s.labels, "values": values}},
	})
	if err != nil {
		return err
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	if auth := s.cfg.BasicAuth; auth != nil {
		request.SetBasicAuth(auth.Username, auth.Password)
	}

	response, err := s.client.Do(request)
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

func entry(record slog.Record, line string) [2]string {
	at := record.Time
	if at.IsZero() {
		at = time.Now() // Loki rejects the whole request for a time it cannot take.
	}

	return [2]string{strconv.FormatInt(at.UnixNano(), 10), line}
}

// A failing sink reports on stderr, because logging it would feed it back into itself.
func report(err error) error {
	if err != nil {
		fmt.Fprintln(os.Stderr, "loki:", err)
	}

	return err
}
