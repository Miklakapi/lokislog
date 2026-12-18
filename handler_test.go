package lokislog

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	log := slog.New(newHandler(t, cfg)).With("command", "scan")

	log.Info("ignored")
	if requests != 0 {
		t.Fatal("a record below the level was sent")
	}

	log.Error("save failed", "error", "no database")
	if requests != 1 {
		t.Fatalf("requests = %d, want 1", requests)
	}

	if user != "app" || password != "secret" {
		t.Errorf("basic auth = %q:%q", user, password)
	}

	host, _ := os.Hostname()
	stream := body.Streams[0]
	if stream.Stream["job"] != "app" || stream.Stream["host"] != host {
		t.Errorf("labels = %v", stream.Stream)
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

	if err := newHandler(t, cfg).Handle(t.Context(), record); err == nil {
		t.Error("a lost record looks delivered")
	}
}

func TestSendsAfterContextIsCanceled(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	slog.New(newHandler(t, Config{URL: server.URL})).ErrorContext(ctx, "request aborted")

	if requests != 1 {
		t.Fatalf("requests = %d, want 1", requests)
	}
}

func TestRejectionHasReason(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "entry too far behind", http.StatusBadRequest)
	}))
	defer server.Close()

	record := slog.NewRecord(time.Now(), slog.LevelError, "old news", 0)
	err := newHandler(t, Config{URL: server.URL}).Handle(t.Context(), record)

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

	if err := newHandler(t, Config{URL: server.URL}).Handle(t.Context(), record); err == nil {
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

	slog.New(newHandler(t, Config{URL: server.URL, CAFile: caFile})).Error("over TLS")

	if requests != 1 {
		t.Fatalf("requests = %d, want 1", requests)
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
	return handler
}
