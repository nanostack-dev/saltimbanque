package steps_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/steps"
)

func runFile(ctx context.Context, data []byte) error {
	resolve := func(name string) (value string, secret bool, err error) {
		value, found := os.LookupEnv(name)
		if !found {
			return "", false, errors.New("not in the environment")
		}
		return value, true, nil
	}
	script, err := steps.Parse(data)
	if err != nil {
		return err
	}
	browser, err := saltimbanque.Launch(ctx, script.LaunchOptions()...)
	if err != nil {
		return err
	}
	defer func() { _ = browser.Close() }()
	page, err := browser.NewPage(ctx, script.ContextOptions()...)
	if err != nil {
		return err
	}
	defer func() { _ = page.Close() }()
	result, err := steps.Run(ctx, page, script, steps.Options{Resolve: resolve})
	fmt.Println(result.Status, "after", result.DurationMS, "ms")
	return err
}

// The guide and the package comment show this program, see TestGoExamplesCompile.
func Example() {
	ctx := context.Background()
	data, err := os.ReadFile("login.yaml")
	if err == nil {
		err = runFile(ctx, data)
	}
	if err != nil {
		log.Print(err)
	}
}
