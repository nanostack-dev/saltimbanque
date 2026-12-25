// Package saltimbanque drives a browser from Go. It waits and checks like Playwright,
// without Node.js: one process, one pipe, no driver to install. Use tells which browsers
// there are.
//
//	browser, err := saltimbanque.Launch(ctx)
//	defer browser.Close()
//	page, err := browser.NewPage(ctx)
//	_, err = page.Goto(ctx, "https://example.com/login")
//	err = page.GetByLabel("Email").Fill(ctx, "ada@example.com")
//	err = page.GetByRole("button", saltimbanque.Name("Sign in")).Click(ctx)
//	err = saltimbanque.Expect(page.GetByRole("heading", saltimbanque.Name("Welcome"))).ToBeVisible(ctx)
//
// Every call that talks to the browser takes a context. Its deadline bounds the
// call; without one, an action gets 30 s and an expectation 5 s.
package saltimbanque
