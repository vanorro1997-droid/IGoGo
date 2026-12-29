package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vanorro1997-droid/IGoGo/internal/providers/walking"
	"github.com/vanorro1997-droid/IGoGo/internal/reminder"
	"github.com/vanorro1997-droid/IGoGo/internal/trip"
)

func validTripBody() string {
	return fmt.Sprintf(`{"from":{"lat":55.756,"lon":37.618},"to":{"lat":55.802,"lon":37.524},"earliest_departure":"%s","timezone":"Europe/Moscow","transport":"train"}`, time.Now().UTC().Add(time.Hour).Format(time.RFC3339))
}

func TestTripPreview(t *testing.T) {
	deps := testDependencies()
	deps.Walking = walking.NewMock()
	router := NewRouter("", deps)
	body := validTripBody()
	const path = "/trips/plan"
	for _, input := range []string{
		body + "{}", "{}", "null", strings.Replace(body, "55.756", "-91", 1),
		strings.Replace(body, "37.618", "181", 1), strings.Replace(body, `"lon":37.618`, `"lon":null`, 1),
		strings.Replace(body, "Europe/Moscow", "Local", 1), strings.Replace(body, "Europe/Moscow", "No/Zone", 1),
		strings.Replace(body, "train", "metro", 1), strings.Replace(body, `"lat":55.802,"lon":37.524`, `"lat":55.756,"lon":37.618`, 1),
		strings.Replace(body, `"transport"`, `"boarding_buffer_sec":1801,"transport"`, 1),
		strings.Replace(body, `"transport"`, `"user_id":100,"transport"`, 1),
	} {
		if got := requestJSON(t, router, "POST", path, input); got.Code != 400 {
			t.Fatalf("%s: %d", input, got.Code)
		}
	}
	for _, at := range []time.Time{time.Now().Add(-time.Hour), time.Now().Add(31 * 24 * time.Hour)} {
		var payload map[string]any
		if err := json.Unmarshal([]byte(body), &payload); err != nil {
			t.Fatal(err)
		}
		payload["earliest_departure"] = at
		data, _ := json.Marshal(payload)
		if got := requestJSON(t, router, "POST", path, string(data)); got.Code != 400 {
			t.Fatal(got.Body.String())
		}
	}
	for _, test := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/health", "", 200}, {"GET", "/api/ready", "", 200}, {"GET", path, "", 405},
		{"POST", "/trips", "{}", 503}, {"GET", "/trips/1", "", 503}, {"POST", "/trips/1/reminders", "{}", 503},
		{"GET", "/trips/1/reminders", "", 405}, {"POST", path, strings.Replace(body, "train", "bus", 1), 422},
	} {
		if got := requestJSON(t, router, test.method, test.path, test.body); got.Code != test.status {
			t.Fatalf("%s %s: %d", test.method, test.path, got.Code)
		}
	}
	deps.Weather = nil
	got := requestJSON(t, NewRouter("", deps), "POST", path, body)
	var p trip.Plan
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &p) != nil || p.PlanID != 0 || p.ExpiresAt != nil || len(p.Options) != 2 || p.Options[0].Weather != nil || p.Options[0].WaitSec != 300 || !strings.Contains(got.Body.String(), "weather_unavailable") {
		t.Fatal(got.Body.String())
	}
	deps.Timetable = nil
	if got := requestJSON(t, NewRouter("", deps), "POST", path, body); got.Code != 503 {
		t.Fatal(got.Body.String())
	}
}

type testSender struct{ messages []reminder.Reminder }

func (s *testSender) Send(_ context.Context, r reminder.Reminder) error {
	s.messages = append(s.messages, r)
	return nil
}

func TestPostgresTripLifecycle(t *testing.T) {
	store, db := integrationStore(t, false)
	ctx := t.Context()
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	deps := testDependencies()
	deps.Store = store
	deps.Walking = walking.NewMock()
	api := httptest.NewServer(NewRouter("", deps))
	defer api.Close()
	call := func(method, path, token, body string, status int, result any) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, api.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := api.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, resp.StatusCode, status, data)
		}
		if result != nil {
			if err := json.Unmarshal(data, result); err != nil {
				t.Fatal(err)
			}
		}
	}
	register := func(email string) string {
		t.Helper()
		var session struct{ Token string }
		call("POST", "/api/auth/register", "", fmt.Sprintf(`{"email":"%s","password":"test-trip-secret"}`, email), 201, &session)
		return session.Token
	}
	owner, other := register("owner@example.test"), register("other@example.test")
	call("GET", "/ready", "", "", 200, nil)
	call("POST", "/trips/plan", "", validTripBody(), 401, nil)
	var plan trip.Plan
	call("POST", "/api/v1/trips/plan", owner, validTripBody(), 200, &plan)
	if plan.PlanID == 0 || plan.ExpiresAt == nil || !plan.ExpiresAt.After(time.Now()) || len(plan.Options) != 2 || plan.Options[0].Weather == nil {
		t.Fatalf("bad plan: %+v", plan)
	}
	first := plan.Options[0]
	body := fmt.Sprintf(`{"plan_id":%d,"option_id":"%s"}`, plan.PlanID, first.OptionID)
	call("POST", "/trips", other, body, 404, nil)
	call("POST", "/trips", owner, strings.Replace(body, "}", `,"segments":[]}`, 1), 400, nil)
	call("POST", "/trips", owner, strings.Replace(body, `"1"`, `"100"`, 1), 404, nil)
	var saved, again, got trip.Trip
	call("POST", "/trips", owner, body, 201, &saved)
	call("POST", "/api/v1/trips", owner, body, 201, &again)
	path := fmt.Sprintf("/trips/%d", saved.ID)
	call("GET", "/api/v1"+path, owner, "", 200, &got)
	if saved.ID == 0 || saved.ID != again.ID || !reflect.DeepEqual(got, saved) || !reflect.DeepEqual(first, got.Option) {
		t.Fatalf("plan %+v, saved %+v, retrieved %+v", first, saved, got)
	}
	call("GET", path, other, "", 404, nil)
	call("GET", "/trips/0", owner, "", 400, nil)
	settings := path + "/reminders"
	const config = `{"prepare_minutes":7}`
	call("POST", settings, other, config, 404, nil)
	call("DELETE", settings, other, "", 404, nil)
	call("PUT", settings, owner, `{"prepare_minutes":-1}`, 400, nil)
	var result struct{ Reminders []reminder.Reminder }
	call("POST", settings, owner, config, 200, &result)
	events := result.Reminders
	if len(events) != 2 || !events[0].DueAt.Equal(saved.LeaveAt.Add(-7*time.Minute)) || !events[1].DueAt.Equal(saved.LeaveAt) {
		t.Fatalf("events %+v", events)
	}
	firstID := events[0].ID
	call("PUT", "/api/v1"+settings, owner, config, 200, &result)
	if len(result.Reminders) != 2 || result.Reminders[0].ID != firstID {
		t.Fatal("duplicate reminder")
	}
	// Simulate a process crash after claiming a due event, without sleeping.
	due := events[0].DueAt
	job, err := store.ClaimReminder(ctx, due)
	if err != nil || job == nil || job.ID != firstID {
		t.Fatalf("claim: %+v, %v", job, err)
	}
	sender := &testSender{}
	worker := reminder.NewWorker(store, sender)
	run := func(at time.Time) {
		t.Helper()
		worker.Now = func() time.Time { return at }
		if err := worker.ProcessOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	run(due.Add(time.Second))
	if len(sender.messages) != 0 {
		t.Fatal("active lease was ignored")
	}
	run(due.Add(31 * time.Second))
	run(due.Add(32 * time.Second))
	if len(sender.messages) != 1 || sender.messages[0].DedupeKey != job.DedupeKey || sender.messages[0].Kind != "prepare" {
		t.Fatalf("delivery: %+v", sender.messages)
	}
	call("DELETE", settings, owner, "", 204, nil)
	call("DELETE", settings, owner, "", 204, nil)
	run(saved.LeaveAt)
	if len(sender.messages) != 1 {
		t.Fatal("cancelled reminder sent")
	}
	var sent, cancelled int
	if err := db.QueryRow(`SELECT count(*) FILTER(WHERE status='sent'),count(*) FILTER(WHERE status='cancelled') FROM reminders`).Scan(&sent, &cancelled); err != nil || sent != 1 || cancelled != 1 {
		t.Fatalf("status counts %d %d: %v", sent, cancelled, err)
	}
	if _, err := db.Exec("UPDATE trip_plans SET expires_at=now()"); err != nil {
		t.Fatal(err)
	}
	call("POST", "/trips", owner, body, 410, nil)
	call("POST", "/trips/plan", owner, validTripBody(), 200, nil)
	call("GET", path, owner, "", 200, &got)
	if !reflect.DeepEqual(saved, got) {
		t.Fatal("snapshot changed when original plan expired")
	}
	// Deliberately fail the third segment. Neither of the preceding rows may survive.
	bad := trip.Plan{Options: plan.Options, Timezone: plan.Timezone}
	bad.Options[0].Segments[2].Type = "invalid"
	if err := store.SavePlan(ctx, job.UserID, &bad); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveTrip(ctx, job.UserID, bad.PlanID, first.OptionID); err == nil {
		t.Fatal("invalid segment accepted")
	}
	var n, m int
	if err := db.QueryRow("SELECT (SELECT count(*) FROM trips),(SELECT count(*) FROM trip_segments)").Scan(&n, &m); err != nil || n != 1 || m != 3 {
		t.Fatalf("partial save: %d trips %d segments %v", n, m, err)
	}
	// A weather outage must not prevent a selected route from being stored.
	partial := trip.Plan{Timezone: plan.Timezone, Options: []trip.Option{plan.Options[1]}}
	partial.Options[0].Weather = nil
	partial.Options[0].Warnings = []string{"weather_unavailable"}
	if err := store.SavePlan(ctx, job.UserID, &partial); err != nil {
		t.Fatal(err)
	}
	withoutWeather, err := store.SaveTrip(ctx, job.UserID, partial.PlanID, partial.Options[0].OptionID)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := store.Trip(ctx, job.UserID, withoutWeather.ID)
	if err != nil || !reflect.DeepEqual(reloaded.Option, partial.Options[0]) {
		t.Fatalf("missing forecast round trip: %+v, %v", reloaded, err)
	}
}
