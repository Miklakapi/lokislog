package lokislog

import (
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

type push struct {
	Streams []struct {
		Stream map[string]string `json:"stream"`
		Values [][2]string       `json:"values"`
	} `json:"streams"`
}

func TestSendsRecordAboveLevel(t *testing.T) {
	var body push
	var user, password string
	requests := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		user, password, _ = r.BasicAuth()
		data, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(data, &body); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	cfg := Config{URL: server.URL, BasicAuth: &BasicAuth{Username: "app", Password: "secret"}}
	cfg.Labels = map[string]string{"device_id": "panel", "job": "ignored"}
	handler := newHandler(t, cfg)
	log := slog.New(handler).With("command", "scan")

	log.Info("ignored")
	log.Error("save failed", "error", "no database")
	handler.Close()
	if requests != 1 {
		t.Fatalf("requests = %d, want 1", requests)
	}

	if user != "app" || password != "secret" {
		t.Errorf("basic auth = %q:%q", user, password)
	}

	host, _ := os.Hostname()
	stream := body.Streams[0]
	if stream.Stream["job"] != "app" || stream.Stream["host"] != host || stream.Stream["device_id"] != "panel" {
		t.Errorf("labels = %v", stream.Stream)
	}

	if len(stream.Values) != 1 {
		t.Fatalf("values = %v, a record below the level was sent", stream.Values)
	}

	line := stream.Values[0][1]
	for _, want := range []string{"level=ERROR", `msg="save failed"`, "command=scan", `error="no database"`} {
		if !strings.Contains(line, want) {
			t.Errorf("line %q lacks %q", line, want)
		}
	}
	if strings.Contains(line, "time=") {
		t.Errorf("line %q has a time, Loki stores it", line)
	}
}

func TestUnreachableLokiIsReported(t *testing.T) {
	cfg := Config{URL: "http://127.0.0.1:1", Timeout: 100 * time.Millisecond}
	record := slog.NewRecord(time.Now(), slog.LevelError, "nobody listens", 0)

	if err := newHandler(t, cfg).Send(t.Context(), record); err == nil {
		t.Error("a lost record looks delivered")
	}
}

func TestRecordsOfABusyMomentLeaveTogether(t *testing.T) {
	var sizes []int
	arrived, release := make(chan struct{}, 2), make(chan struct{})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body push
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		sizes = append(sizes, len(body.Streams[0].Values))
		arrived <- struct{}{}
		<-release
	}))
	defer server.Close()

	handler := newHandler(t, Config{URL: server.URL})
	log := slog.New(handler)

	log.Error("first")
	<-arrived
	log.Error("second")
	log.Error("third")
	close(release)
	handler.Close()

	if !slices.Equal(sizes, []int{1, 2}) {
		t.Errorf("records in requests = %v, want [1 2]", sizes)
	}
}

func TestFullQueueDoesNotBlock(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer server.Close()

	handler := newHandler(t, Config{URL: server.URL})
	record := slog.NewRecord(time.Now(), slog.LevelError, "flood", 0)

	var err error
	for range 2*queueSize + 1 {
		if err = handler.Handle(t.Context(), record); err != nil {
			break
		}
	}
	close(release)

	if err == nil {
		t.Error("the queue has no limit")
	}
}

func TestClosedHandlerDropsRecords(t *testing.T) {
	handler := newHandler(t, Config{URL: "http://127.0.0.1:1"})
	handler.Close()
	handler.Close()

	if err := handler.Handle(t.Context(), slog.NewRecord(time.Now(), slog.LevelError, "late", 0)); err == nil {
		t.Error("a record was queued after Close")
	}
}

func TestRejectionHasReason(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "entry too far behind", http.StatusBadRequest)
	}))
	defer server.Close()

	record := slog.NewRecord(time.Now(), slog.LevelError, "old news", 0)
	err := newHandler(t, Config{URL: server.URL}).Send(t.Context(), record)

	if err == nil || !strings.Contains(err.Error(), "entry too far behind") {
		t.Errorf("error = %v", err)
	}
}

func TestRedirectIsNotADelivery(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/login" {
			http.Redirect(w, r, "/login", http.StatusFound)
		}
	}))
	defer server.Close()

	record := slog.NewRecord(time.Now(), slog.LevelError, "moved", 0)

	if err := newHandler(t, Config{URL: server.URL}).Send(t.Context(), record); err == nil {
		t.Error("a redirected record looks delivered")
	}
}

func TestTrustsOwnCA(t *testing.T) {
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	caFile := filepath.Join(t.TempDir(), "root.crt")
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(caFile, certificate, 0o600); err != nil {
		t.Fatal(err)
	}

	handler := newHandler(t, Config{URL: server.URL, CAFile: caFile})
	slog.New(handler).Error("over TLS")
	handler.Close()

	if requests != 1 {
		t.Fatalf("requests = %d, want 1", requests)
	}
}

func TestRecordWithoutTimeIsSentAsNew(t *testing.T) {
	before := time.Now()

	sent := entry(slog.Record{}, "line")

	if at, err := strconv.ParseInt(sent[0], 10, 64); err != nil || at < before.UnixNano() {
		t.Errorf("time = %q", sent[0])
	}
}

func TestValidation(t *testing.T) {
	tests := []struct {
		cfg   Config
		valid bool
	}{
		{Config{URL: "https://loki.example/loki/api/v1/push"}, true},
		{Config{URL: "loki.example"}, false},
		{Config{}, false},
		{Config{URL: "https://loki.example", Timeout: -time.Second}, false},
		{Config{URL: "https://loki.example", BasicAuth: &BasicAuth{Password: "x"}}, false},
	}

	for _, test := range tests {
		if err := test.cfg.Validate(); (err == nil) != test.valid {
			t.Errorf("%+v: valid = %v, error: %v", test.cfg, test.valid, err)
		}
	}
}

func newHandler(t *testing.T, cfg Config) *Handler {
	t.Helper()
	handler, err := New(cfg, "app", slog.LevelWarn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(handler.Close)

	return handler
}
