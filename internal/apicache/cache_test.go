package apicache

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type testStore struct {
	entries map[string]testEntry
}

type testEntry struct {
	body              []byte
	received, expires time.Time
}

func (s testStore) ReadAPIResponse(_ context.Context, key string) ([]byte, time.Time, error) {
	entry, ok := s.entries[key]
	if !ok || !entry.expires.After(time.Now()) {
		return nil, time.Time{}, errors.New("cache miss")
	}
	return entry.body, entry.received, nil
}

func (s testStore) WriteAPIResponse(_ context.Context, key, _ string, body []byte, received, expires time.Time) error {
	s.entries[key] = testEntry{body: body, received: received, expires: expires}
	return nil
}

func TestFetchReusesOnlyMatchingCacheableResponses(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch r.URL.Path {
		case "/failure":
			w.WriteHeader(http.StatusBadGateway)
		case "/private":
			w.Header().Set("Cache-Control", "private, max-age=60")
		default:
			w.Header().Set("Cache-Control", "max-age=60")
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	cache := testStore{entries: map[string]testEntry{}}
	policy := Policy{Provider: "test", Expires: time.Now().Add(time.Hour), MaxBytes: 512}
	fetch := func(path, payload string) Response {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+path, strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		response, err := Fetch(server.Client(), cache, req, []byte(payload), policy)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	first := fetch("/route", `{"from":1}`)
	repeat := fetch("/route", `{"from":1}`)
	if calls != 1 || repeat.Status != first.Status || !repeat.ReceivedAt.Equal(first.ReceivedAt) {
		t.Fatalf("identical request did not reuse the response, calls = %d", calls)
	}
	for key, entry := range cache.entries {
		if entry.expires.Sub(entry.received) != time.Minute {
			t.Fatal("upstream max-age was ignored")
		}
		entry.expires = time.Now().Add(-time.Second)
		cache.entries[key] = entry
	}
	fetch("/route", `{"from":1}`)
	fetch("/route", `{"from":2}`)
	for range 2 {
		fetch("/private", "")
		fetch("/failure", "")
	}
	if calls != 7 {
		t.Fatalf("expired, distinct, private, or failed responses were reused, calls = %d", calls)
	}
}
