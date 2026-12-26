package configstoreclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/visdomtech/orcacommon/utils"
)

func newSSEServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSubscribeEventsParsesSSEFrames(t *testing.T) {
	stream := ": heartbeat comment\n\n" +
		"event: other\ndata: {\"op\":\"set\",\"key\":\"ignored\"}\n\n" +
		"event: config\n\n" +
		"event: config\ndata: {\"op\":\"hset\",\ndata: \"key\":\"k1\",\"fields\":[\"f1\"]}\n\n" +
		"event: config\ndata: {\"op\":\"del\",\"key\":\"k2\"}\n\n"
	srv := newSSEServer(t, stream)
	c, err := New(srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stopErr := errors.New("stop")
	var got []Event
	err = c.SubscribeEvents(ctx, TenantRef{Type: TenantType("app"), ID: "t1"}, []string{"k1", "k2"}, func(ev Event) error {
		got = append(got, ev)
		if len(got) == 2 {
			return stopErr
		}
		return nil
	})
	if !errors.Is(err, stopErr) {
		t.Fatalf("expected stopErr from handler, got %v", err)
	}
	if len(got) != 2 || got[0].Key != "k1" || got[0].Op != "hset" || len(got[0].Fields) != 1 || got[1].Key != "k2" {
		t.Fatalf("unexpected parsed events: %+v", got)
	}
}

func TestSubscribeEventsRejectsMalformedJSON(t *testing.T) {
	srv := newSSEServer(t, "event: config\ndata: {bad-json\n\n")
	c, _ := New(srv.URL, nil)
	err := c.SubscribeEvents(context.Background(), TenantRef{Type: TenantType("app"), ID: "t1"}, nil, func(ev Event) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "decode event") {
		t.Fatalf("expected decode event error, got %v", err)
	}
}

func TestSubscribeEventsBoundsEventBytes(t *testing.T) {
	chunk := strings.Repeat("a", 3*1024*1024) // 3 MiB per line (< 4 MiB line limit)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "event: config\n")
		for i := 0; i < 7; i++ { // 21 MiB cumulative data > 16 MiB event cap
			_, _ = fmt.Fprintf(w, "data: %s\n", chunk)
			if fl != nil {
				fl.Flush()
			}
		}
		_, _ = fmt.Fprint(w, "\n")
	}))
	defer srv.Close()

	c, _ := New(srv.URL, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := c.SubscribeEvents(ctx, TenantRef{Type: TenantType("app"), ID: "t1"}, nil, func(ev Event) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "event data exceeds") {
		t.Fatalf("expected event byte cap error, got %v", err)
	}
}

func TestClientPostBoundsAndDecodesEnvelope(t *testing.T) {
	var oversized atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if oversized.Load() {
			_, _ = fmt.Fprint(w, `{"success":true,"data":{"values":{"k":"`)
			_, _ = fmt.Fprint(w, strings.Repeat("v", 17<<20))
			_, _ = fmt.Fprint(w, `"}}}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"success":true,"data":{"values":{"k1":"v1"}}}`)
	}))
	defer srv.Close()

	c, _ := New(srv.URL, nil)
	tenant := TenantRef{Type: TenantType("app"), ID: "t1"}
	vals, err := c.GetStrings(context.Background(), tenant, "k1")
	if err != nil || vals["k1"] != "v1" {
		t.Fatalf("expected normal envelope round-trip, got vals=%v err=%v", vals, err)
	}

	oversized.Store(true)
	_, err = c.GetStrings(context.Background(), tenant, "k1")
	if !errors.Is(err, utils.ErrResponseTooLarge) {
		t.Fatalf("expected ErrResponseTooLarge on >16 MiB envelope, got %v", err)
	}
}
