// Package conformance holds tests that saltimbanque and Playwright must both pass.
//
// The cases live in testdata/cases as small scripts, one command per line.
// TestConformance runs them against the public saltimbanque API, and
// playwright/verify.mjs runs the same files on Playwright, so a wrong
// expectation shows up there first. A line that starts with "saltimbanque" or
// "playwright" runs in one of the two only; coverage/ explains each such
// difference and lists what is not ported.
//
// "go test ./conformance -browser NAME" runs them in another browser, as the variable
// SALTIMBANQUE_TEST_BROWSER does. What that browser cannot do is in gaps/NAME.json, by case
// and with the reason. Such a case still runs, and must fail.
//
// The cases are for the headless shell of Chromium. With SALTIMBANQUE_CHROMIUM set to the full
// one, EMU-08, EMU-11, LOG-03, LOG-06, NET-32, PRM-18 and PRX-07 fail, in Playwright too: that
// browser gives another answer. So does CDC-04, where it has service workers of its own.
//
// Most cases are ports of Playwright 1.66.1 tests (Apache License 2.0,
// Copyright (c) Microsoft Corporation) and of Cypress tests (MIT License,
// Copyright (c) 2023 Cypress.io). The comment under each case names the file
// it comes from. EXT cases have no upstream test.
//
// # Script format
//
//	=== ACT-05 P0 Title
//	# comment
//	goto /input/button.html
//	start click button timeout=2s
//	pending
//	want "Clicked" result
//
// Words are separated by spaces; quotes and brackets keep a word together. A
// line that ends with << takes the lines up to >> as its last argument; an
// inner block uses <<< and >>>. {PREFIX}, {CROSS}, {HTTPS}, {SOCKS} and {CLOSED} stand
// for the two sites, the HTTPS site, a socks5 proxy and a port where nothing listens. The
// first one is an http proxy too, {HOST} is its host with the port, and {PORT} the port.
//
// An element is a selector string, or a chain such as
// frameLocator("iframe").getByRole("button", {name: "Save"}).
//
// Commands that take another command:
//
//	start CMD              run it in the background
//	pending                no command in the background has ended yet
//	finish [LIMIT]         wait for them; they must pass
//	fails KIND[,KIND] [text=A|B] CMD
//	                       it must fail with every kind and name A or B
//	maybe KIND[,KIND] CMD  it may fail, but only like this
//	soon-fails KIND CMD    it fails after some repeats
//	repeat N <<            and  repeat name=a,b/c <<  with {name}, {name.0}
//	popup CMD, download CMD, wait-request PATTERN CMD, wait-response PATTERN CMD
//	saltimbanque CMD, playwright CMD
//
// A|B in place of a kind accepts either, and "any" is every kind. The other commands are in the
// maps that the files of the areas give to register, see areas_test.go.
package conformance
