package har

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"
)

func TestQuery(t *testing.T) {
	got := Query("b=2&a=1%201&b=&flag&bad=%zz&c=x+y")
	want := []Pair{{"b", "2"}, {"a", "1 1"}, {"b", ""}, {"flag", ""}, {"bad", "%zz"}, {"c", "x y"}}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	if text, _ := json.Marshal(Query("")); string(text) != "[]" { // null is no list for a viewer
		t.Errorf("nothing is %s", text)
	}
}

func TestCookies(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	set := Set(http.Header{"Set-Cookie": {
		"a=1; Path=/x; Domain=shop.test; Max-Age=60; HttpOnly; Secure; SameSite=Strict",
		"b=2; Expires=Fri, 02 Jan 2026 04:00:00 GMT; SameSite=Lax", "c=3; SameSite=None",
	}}, now)
	want := []Cookie{
		{"a", "1", "/x", "shop.test", "2026-01-02T03:05:05.000Z", true, true, "Strict"},
		{Name: "b", Value: "2", Expires: "2026-01-02T04:00:00.000Z", SameSite: "Lax"},
		{Name: "c", Value: "3", SameSite: "None"},
	}
	if !slices.Equal(set, want) {
		t.Errorf("set: %+v", set)
	}
	sent := Sent(http.Header{"Cookie": {"a=1; b=x=y"}})
	if !slices.Equal(sent, []Cookie{{Name: "a", Value: "1"}, {Name: "b", Value: "x=y"}}) {
		t.Errorf("sent: %+v", sent)
	}
}

func TestTimings(t *testing.T) {
	ms := time.Millisecond
	got := Timings{DNS: Between(-1, -1), Connect: Between(2*ms, 5*ms), SSL: Between(3*ms, -1), Wait: Between(5*ms, 7500*time.Microsecond), Receive: -1}
	if want := (Timings{-1, 3, -1, 0, 2.5, -1}); got != want || got.Total() != 5.5 {
		t.Errorf("got %+v, in all %v", got, got.Total())
	}
}
