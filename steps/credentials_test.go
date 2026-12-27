package steps

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const withLogin = `http_credentials: {username: "{{user}}", password: "{{password}}", origin: https://login.example}
steps:
  - goto: https://shop.example/a
`

func TestCredentialsKeepEveryKey(t *testing.T) {
	s := mustParse(t, withLogin)
	if want := (&HTTPCredentials{"{{user}}", "{{password}}", "https://login.example"}); !reflect.DeepEqual(s.HTTPCredentials, want) {
		t.Errorf("got %+v", s.HTTPCredentials)
	}
	checkRoundTrip(t, s)
	if err := newSchemaCheck(t).document(t, withLogin); err != nil {
		t.Error(err)
	}
}

func TestMistakesInCredentials(t *testing.T) {
	check := newSchemaCheck(t)
	for source, want := range map[string]string{
		`{username: ada, password: secret}`:                                              `the password stands in the file: write the name of an input, such as "{{password}}"`,
		`{username: ada, password: "a{{b}}"}`:                                            `the password stands in the file`,
		`{username: ada}`:                                                                `the username or the password is missing`,
		`{password: "{{a}}"}`:                                                            `the username or the password is missing`,
		`{username: ada, pass: "{{a}}"}`:                                                 `did you mean password?`,
		`{username: ada, password: "{{a}}", origin: "login"}`:                            `an origin is the scheme and host of a site, such as https://shop.example`,
		`{username: ada, password: "{{a}}", origin: "https://a/b"}`:                      `an origin is the scheme and host`,
		`{username: ada, password: "{{a}}", origin: "https://ada:sword-fish@a.example"}`: `an origin has no name and no password: give them as username and password`,
		`{username: ada, password: "{{a}}", origin: "https://ada@a.example"}`:            `an origin has no name and no password`,
		`{username: ada, password: "{{steps.a}}"}`:                                       `no earlier step saves "a"`,
		`ada`: `want keys and values`,
	} {
		source = "http_credentials: " + source + "\nsteps:\n  - goto: https://a.example\n"
		_, err := Parse([]byte(source))
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "sword-fish") {
			t.Errorf("%s got %v\nwant %s", source, err, want)
		}
		if !strings.Contains(source, "origin") && !strings.Contains(source, "steps.a") && check.document(t, source) == nil {
			t.Errorf("the schema accepts %s", source)
		}
	}
	if _, err := Parse([]byte("http_auth: a\nsteps:\n  - goto: https://a.example\n")); err == nil || !strings.Contains(err.Error(), "did you mean http_credentials?") {
		t.Error(err)
	}
}

func TestCredentialsReachThePage(t *testing.T) {
	resolve := func(name string) (string, bool, error) {
		return map[string]string{"user": "ada", "password": "sword-fish", "host": "https://Two.example:81"}[name], false, nil
	}
	const login = `http_credentials: {username: "{{user}}", password: "{{password}}"}` + "\n"
	for source, want := range map[string]string{
		withLogin: "https://login.example",
		"base_url: https://one.example\n" + login + "steps:\n  - goto: https://two.example\n":     "https://one.example",
		login + "steps:\n  - goto: about:blank\n  - goto: \"{{host}}/a\"\n  - goto: https://b/\n": "https://Two.example:81",
	} {
		p := newFake()
		result, err := run(t.Context(), p, mustParse(t, source), Options{Resolve: resolve})
		if err != nil {
			t.Fatal(err)
		}
		calls := *p.calls
		if calls[0] != "login "+want+" ada sword-fish" || calls[len(calls)-1] != "no login" {
			t.Errorf("got %q", calls)
		}
		if len(p.hidden) != 1 || p.hidden[0] != "sword-fish" {
			t.Errorf("hidden: %q", p.hidden)
		}
		if data, _ := json.Marshal(result); strings.Contains(string(data), "sword-fish") {
			t.Errorf("the result has the password: %s", data)
		}
	}
	// The value of an input can be wrong too.
	p := newFake()
	_, err := run(t.Context(), p, mustParse(t, strings.Replace(withLogin, "https://login.example", `"{{site}}"`, 1)), Options{Resolve: func(name string) (string, bool, error) {
		return map[string]string{"user": "ada", "password": "sword-fish", "site": "https://ada:pass-word@login.example"}[name], false, nil
	}})
	if err == nil || !strings.Contains(err.Error(), "an origin has no name and no password") || strings.Contains(err.Error(), "pass-word") || len(*p.calls) != 0 {
		t.Errorf("got %v after %q", err, *p.calls)
	}
	p = newFake()
	_, err = run(t.Context(), p, mustParse(t, login+"steps:\n  - press: Enter\n"), Options{Resolve: resolve})
	if err == nil || !strings.Contains(err.Error(), "add an origin") || len(*p.calls) != 0 {
		t.Errorf("got %v after %q", err, *p.calls)
	}
}
