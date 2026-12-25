package steps

import "testing"

func TestCheckPattern(t *testing.T) {
	for source, want := range map[string]string{
		`^Order \d+$`:               "",
		`(?:a|b)(?=c)(?<n>d)(?<!e)`: "",
		`[(]\(a\)[\]]{2,3}?`:        "",
		`a+?b*?`:                    "",
		`é…`:                        "",
		`a)`:                        "a ) has no (",
		`(a`:                        "a ( has no )",
		`[a`:                        "a [ has no ]",
		`*a`:                        `there is nothing to repeat before *: for the character itself write \*`,
		`a|+`:                       `there is nothing to repeat before +: for the character itself write \+`,
		`a**`:                       `there is nothing to repeat before *: for the character itself write \*`,
		`\Aa`:                       `JavaScript has no \A: use ^`,
		`a\z`:                       `JavaScript has no \z: use $`,
		`a\`:                        `a \ at the end escapes nothing`,
		`(?P<n>a)`:                  `JavaScript has no group "(?P<"`,
	} {
		got := ""
		if err := checkPattern(source); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("%s\n got %s\nwant %s", source, got, want)
		}
	}
}

func TestCheckCapture(t *testing.T) {
	for source, ok := range map[string]bool{`a(b)`: true, `(?:a)(b)`: true, `ab`: false, `(a)(b)`: false, `(?=a)(b)`: true, `(?<n>a)`: true, `(?<=a)b`: false, `[(]\((a)`: true} {
		if err := checkCapture(source); (err == nil) != ok {
			t.Errorf("%s: %v", source, err)
		}
	}
}

func TestParseTarget(t *testing.T) {
	for source, want := range map[string]string{
		`button`:                `button`,
		`button "Say \"hi\""`:   `button "Say \"hi\""`,
		`button  "A\u00e9"`:     `button "Aé"`,
		``:                      `the target is empty: write button "Sign in" or {text: "Sign in"}`,
		`button ""`:             `the name is empty: write button alone to match any name`,
		`button "a`:             `the name has no closing quote: put the whole value in single quotes: 'button "..."'`,
		`button "a" b"`:         `cannot read the name "a" b": write button "name", with \" for a quote inside the name`,
		`button "a" [disabled]`: `remove [disabled]: a target is a role and a name, button "a"`,
		`button /a/`:            `for a pattern write {role: button, name: {matches: "..."}}`,
		`Button`:                `roles are in lower case: write button, or {text: "Button"} for the text`,
		`#save`:                 `"#save" is not a target: for a CSS selector write {css: "#save"}`,
		`div.menu`:              `"div.menu" is not a target: for a CSS selector write {css: "div.menu"}`,
		`Read more...`:          `"Read more..." is plain text, not a target: write button "Read more..." or {text: "Read more..."}`,
	} {
		var got string
		if target, err := ParseTarget(source); err != nil {
			got = err.Error()
		} else {
			got = target.String()
		}
		if got != want {
			t.Errorf("%s\n got %s\nwant %s", source, got, want)
		}
	}
}
