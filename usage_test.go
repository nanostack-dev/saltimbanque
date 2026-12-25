package saltimbanque_test

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// shop is a small site for programs of the kind that Playwright's guides show.
func shop(t *testing.T) string {
	page := func(html string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<!doctype html>"+html)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/{$}", page(`<title>Shop</title>
		<button onclick="fetch('/api/cart', { method: 'POST', body: JSON.stringify({ item: 7 }) }).then(r => r.json()).then(c => total.textContent = c.items + ' items')">Add</button>
		<p data-testid=total id=total></p>
		<button onclick="if (confirm('Delete it?')) result.textContent = 'deleted'">Delete</button>
		<button onclick="result.textContent = prompt('New name?', 'old')">Rename</button>
		<p role=status id=result></p>
		<a href=/terms target=_blank>Terms</a>
		<a href=/report>Report</a>
		<button onclick="console.log('saving'); console.error('no space left')">Save</button>
		<iframe class=login name=login src=/login></iframe>`))
	mux.HandleFunc("/terms", page(`<title>Terms</title><script>console.log('terms are open')</script>`))
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: r.FormValue("user"), Path: "/"})
		}
		page(`<form method=post><label>User name <input name=user></label><button>Sign in</button></form>`)(w, r)
	})
	mux.HandleFunc("/api/cart", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"items": 3}`) })
	mux.HandleFunc("/api/me", func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("session")
		if err != nil {
			http.Error(w, "{}", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"name": c.Value, "token": r.Header.Get("Authorization")})
	})
	mux.HandleFunc("/report", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Disposition", "attachment; filename=report.csv")
		_, _ = io.WriteString(w, "a,b")
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s.URL
}

// Each case is a program as a reader of the guides writes it, against the exported API only.
func TestUsage(t *testing.T) {
	testserver.Browser(t)
	browser, err := saltimbanque.Launch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	click := func(on saltimbanque.Finder, role, name string) func(context.Context) error {
		return func(ctx context.Context) error { return on.GetByRole(role, saltimbanque.Name(name)).Click(ctx) }
	}
	want := func(what string, got, want any) error {
		if got != want {
			return fmt.Errorf("%s: got %v, want %v", what, got, want)
		}
		return nil
	}

	for name, program := range map[string]func(ctx context.Context, page *saltimbanque.Page) error{
		"a signed-in state is used again": func(ctx context.Context, page *saltimbanque.Page) error {
			login := page.FrameLocator("iframe.login")
			if err := login.GetByLabel("User name").Fill(ctx, "ada"); err != nil {
				return err
			}
			if _, err := page.WaitForResponse(ctx, "/login", click(login, "button", "Sign in")); err != nil {
				return err
			}
			state, err := page.Context().StorageState(ctx)
			if err != nil {
				return err
			}
			file := filepath.Join(t.TempDir(), "auth", "user.json")
			if err := state.Save(file); err != nil {
				return err
			}
			saved, err := saltimbanque.LoadStorageState(file)
			if err != nil {
				return err
			}
			other, err := browser.NewPage(ctx, saltimbanque.WithStorageState(saved))
			if err != nil {
				return err
			}
			me, err := other.Goto(ctx, page.URL()+"api/me", saltimbanque.KeepBody())
			if err != nil {
				return err
			}
			var user struct{ Name string }
			return errors.Join(me.JSON(ctx, &user), want("user", user.Name, "ada"), other.Close())
		},
		"the body of a request and of its response": func(ctx context.Context, page *saltimbanque.Page) error {
			cart, err := page.WaitForResponse(ctx, "**/api/cart", click(page, "button", "Add"))
			if err != nil {
				return err
			}
			var sent, came map[string]int
			if err := errors.Join(cart.Request().JSON(&sent), cart.JSON(ctx, &came)); err != nil {
				return err
			}
			return errors.Join(want("sent", sent["item"], 7), want("came", came["items"], 3),
				saltimbanque.Expect(page.GetByTestID("total")).ToHaveText(ctx, "3 items"))
		},
		"a request found by a function": func(ctx context.Context, page *saltimbanque.Page) error {
			post, err := page.WaitForRequest(ctx, func(r *saltimbanque.Request) bool { return r.Method() == http.MethodPost }, click(page, "button", "Add"))
			if err != nil {
				return err
			}
			res, err := post.Response(ctx)
			if err != nil {
				return err
			}
			return want("status", res.Status(), http.StatusOK)
		},
		"an iframe by its element, name and address": func(ctx context.Context, page *saltimbanque.Page) error {
			if err := page.FrameLocator(".login").GetByLabel("User name").Fill(ctx, "Ada"); err != nil {
				return err
			}
			byAddress, err := page.FrameByURL(ctx, "/login")
			if err != nil {
				return err
			}
			return errors.Join(want("frame", page.Frame("login"), byAddress),
				saltimbanque.Expect(byAddress.GetByLabel("User name")).ToHaveValue(ctx, "Ada"))
		},
		"a new tab": func(ctx context.Context, page *saltimbanque.Page) error {
			terms, err := page.Popup(ctx, click(page, "link", "Terms"))
			if err != nil {
				return err
			}
			title, err := terms.Title(ctx)
			return errors.Join(err, want("title", title, "Terms"), want("opener", terms.Opener(), page))
		},
		"the first message of a new tab": func(ctx context.Context, page *saltimbanque.Page) error {
			said := make(chan string, 1)
			page.OnPopup(func(tab *saltimbanque.Page) {
				tab.OnConsole(func(m saltimbanque.ConsoleMessage) { said <- m.Text })
			})
			if err := click(page, "link", "Terms")(ctx); err != nil {
				return err
			}
			select {
			case text := <-said:
				return want("message", text, "terms are open")
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		"dialogs": func(ctx context.Context, page *saltimbanque.Page) error {
			page.OnDialog(func(d *saltimbanque.Dialog) error { return d.Accept() })
			result := saltimbanque.Expect(page.GetByRole("status"))
			if err := errors.Join(click(page, "button", "Delete")(ctx), result.ToHaveText(ctx, "deleted")); err != nil {
				return err
			}
			asked, err := page.Dialog(ctx, click(page, "button", "Rename"), func(d *saltimbanque.Dialog) error { return d.Accept("new") })
			if err != nil {
				return err
			}
			return errors.Join(want("question", asked.Message(), "New name?"), result.ToHaveText(ctx, "new"))
		},
		"a download": func(ctx context.Context, page *saltimbanque.Page) error {
			file, err := page.Download(ctx, click(page, "link", "Report"))
			if err != nil {
				return err
			}
			path := filepath.Join(t.TempDir(), "out", "reports", file.SuggestedName())
			if err := file.SaveAs(ctx, path); err != nil {
				return err
			}
			text, err := os.ReadFile(path)
			return errors.Join(err, want("content of "+filepath.Base(path), string(text), "a,b"))
		},
		"the message of an error": func(ctx context.Context, page *saltimbanque.Page) error {
			m, err := saltimbanque.Next(ctx, page.OnConsole, click(page, "button", "Save"), func(m saltimbanque.ConsoleMessage) bool { return m.Type == "error" })
			return errors.Join(err, want("text", m.Text, "no space left"))
		},
		"functions of the program, and a fixed random number": func(ctx context.Context, page *saltimbanque.Page) error {
			_, err := page.Expose(ctx, "sum", func(_ context.Context, call *saltimbanque.Call) (any, error) {
				var a, b int
				if err := errors.Join(call.Arg(0, &a), call.Arg(1, &b)); err != nil {
					return nil, err
				}
				return a + b, nil
			})
			if err != nil {
				return err
			}
			if _, err := page.AddInitScript(ctx, "seed => { Math.random = () => seed }", 0.5); err != nil {
				return err
			}
			if _, err := page.Reload(ctx); err != nil {
				return err
			}
			var got []float64
			err = page.Evaluate(ctx, "async () => [await sum(1, 2), Math.random()]", &got)
			return errors.Join(err, want("values", fmt.Sprint(got), "[3 0.5]"))
		},
		"cookies of the program": func(ctx context.Context, page *saltimbanque.Page) error {
			bc := page.Context()
			if err := bc.AddCookies(ctx, saltimbanque.Cookie{Name: "session", Value: "eve", URL: "/"}, saltimbanque.Cookie{Name: "banner", Value: "seen", URL: "/"}); err != nil {
				return err
			}
			res, err := page.Goto(ctx, "/api/me")
			if err != nil {
				return err
			}
			if err := bc.ClearCookies(ctx, saltimbanque.CookieFilter{Name: "session"}); err != nil {
				return err
			}
			left, err := bc.Cookies(ctx, "/")
			return errors.Join(err, want("status", res.Status(), http.StatusOK), want("cookies", len(left), 1), want("name", left[0].Name, "banner"))
		},
		"a secret stays out of errors": func(ctx context.Context, page *saltimbanque.Page) error {
			page.Context().AddSecrets("tiger-4711")
			err := page.Evaluate(ctx, "() => { throw new Error('bad token tiger-4711') }", nil)
			if err == nil || strings.Contains(err.Error(), "tiger") || !strings.Contains(err.Error(), "bad token ***") {
				return fmt.Errorf("the error is %w", err)
			}
			return nil
		},
		"a trace": func(ctx context.Context, page *saltimbanque.Page) error {
			tracing := page.Context().Tracing()
			if err := tracing.Start(ctx, saltimbanque.TraceTitle("cart")); err != nil {
				return err
			}
			path := filepath.Join(t.TempDir(), "traces", "cart.zip")
			err := errors.Join(click(page, "button", "Add")(ctx), tracing.Stop(ctx, path))
			if err != nil {
				return err
			}
			z, err := zip.OpenReader(path)
			if err != nil {
				return err
			}
			return errors.Join(want("files", len(z.File), 2), z.Close())
		},
		"every request of a page": func(ctx context.Context, page *saltimbanque.Page) error {
			var mu sync.Mutex
			var paths []string
			heard := page.OnRequestFinished(func(r *saltimbanque.Request) {
				mu.Lock()
				defer mu.Unlock()
				paths = append(paths, strings.TrimPrefix(r.URL(), page.URL()))
			})
			if _, err := page.Reload(ctx); err != nil {
				return err
			}
			// The function hears of the end soon after the page.
			if _, err := saltimbanque.Next(ctx, page.OnRequestFinished, click(page, "button", "Add"), nil); err != nil {
				return err
			}
			heard.Stop()
			mu.Lock()
			defer mu.Unlock()
			return want("paths", strings.Join(paths, " "), " login api/cart")
		},
		"what happened before a failure": func(ctx context.Context, page *saltimbanque.Page) error {
			other, err := page.Context().Browser().NewPage(ctx, saltimbanque.History(), saltimbanque.BaseURL(page.URL()))
			if err != nil {
				return err
			}
			if _, err := other.Goto(ctx, "/"); err != nil {
				return err
			}
			if err := errors.Join(click(other, "button", "Save")(ctx), saltimbanque.Expect(other.GetByRole("button", saltimbanque.Name("Save"))).ToBeVisible(ctx)); err != nil {
				return err
			}
			messages, err := other.ConsoleMessages()
			requests, failed := other.Requests()
			return errors.Join(err, failed, want("messages", len(messages), 2), want("requests", len(requests), 2), other.Close())
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			page, err := browser.NewPage(ctx, saltimbanque.BaseURL(shop(t)))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := page.Goto(ctx, "/"); err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(program(ctx, page), page.Close()); err != nil {
				t.Error(err)
			}
		})
	}
}
