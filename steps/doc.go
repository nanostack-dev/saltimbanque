// Package steps runs browser scripts written as a list of steps, in YAML or as
// Go values, on top of package saltimbanque.
//
//	script, err := steps.Parse(data)     // every mistake, with line and column
//	browser, err := saltimbanque.Launch(ctx, script.LaunchOptions()...)
//	page, err := browser.NewPage(ctx, script.ContextOptions()...)
//	result, err := steps.Run(ctx, page, script, steps.Options{Resolve: resolve})
//
// A step has one verb that holds the target; every other key is an option:
//
//	steps:
//	  - goto: https://shop.example/login
//	  - fill: textbox "Email"
//	    value: "{{email}}"
//	  - click: button "Sign in"
//	  - expect: heading "Welcome"
//
// Parse reads JSON too, with the same keys and values.
// See docs/steps.md for the guide and schema/steps.schema.json for editors.
package steps
