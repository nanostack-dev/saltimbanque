package saltimbanque_test

import (
	"context"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque"
)

func signIn(ctx context.Context) error {
	browser, err := saltimbanque.Launch(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = browser.Close() }()
	page, err := browser.NewPage(ctx)
	if err != nil {
		return err
	}
	if _, err := page.Goto(ctx, "https://example.com/login"); err != nil {
		return err
	}
	if err := page.GetByLabel("Email").Fill(ctx, "ada@example.com"); err != nil {
		return err
	}
	if err := page.GetByRole("button", saltimbanque.Name("Sign in")).Click(ctx); err != nil {
		return err
	}
	return saltimbanque.Expect(page.GetByRole("heading", saltimbanque.Name("Welcome"))).ToBeVisible(ctx)
}

// The package comment shows this program, see TestPackageCommentIsTheExample. It
// has no output line, so `go test` compiles it and does not run it.
func Example() {
	if err := signIn(context.Background()); err != nil {
		log.Fatal(err)
	}
}

// The compiler checks the calls of the example, so the comment must hold the same.
func TestPackageCommentIsTheExample(t *testing.T) {
	read := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(data), ":=", "=")
	}
	calls := map[string]bool{}
	for line := range strings.Lines(read("example_test.go")) {
		line, _, _ = strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "if "), "; err != nil {")
		calls[strings.Replace(line, "return saltimbanque.", "err = saltimbanque.", 1)] = true
	}
	found := 0
	for line := range strings.Lines(read("doc.go")) {
		call, isCode := strings.CutPrefix(line, "//\t")
		if call = strings.TrimSpace(call); !isCode || call == "defer browser.Close()" {
			continue
		}
		found++
		if !calls[call] {
			t.Errorf("doc.go: the example has no such call: %s", call)
		}
	}
	if found == 0 {
		t.Error("doc.go has no example")
	}
}
