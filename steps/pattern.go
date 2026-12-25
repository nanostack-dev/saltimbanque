package steps

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// checkPattern finds the usual mistakes in a JavaScript regular expression. It
// does not know the whole grammar: the browser has the last word.
func checkPattern(source string) error {
	_, err := countCaptures(source)
	return err
}

// checkCapture checks the pattern of a read step.
func checkCapture(source string) error {
	n, err := countCaptures(source)
	if err == nil && n != 1 {
		err = fmt.Errorf("the pattern needs exactly one group ( ) around the text to save, it has %d", n)
	}
	return err
}

func countCaptures(source string) (int, error) {
	c := patternCheck{rest: source}
	for c.rest != "" {
		if err := c.next(); err != nil {
			return 0, err
		}
	}
	if c.depth > 0 {
		return 0, errors.New("a ( has no )")
	}
	return c.captures, nil
}

type patternCheck struct {
	rest       string
	depth      int
	captures   int  // groups whose text the browser returns
	repeatable bool // the previous element can take *, + or ?
}

func (c *patternCheck) take(n int) { c.rest = c.rest[n:] }

func (c *patternCheck) next() error {
	switch first := c.rest[0]; first {
	case '\\':
		return c.escape()
	case '[':
		return c.class()
	case '(':
		return c.group()
	case ')':
		if c.depth == 0 {
			return errors.New("a ) has no (")
		}
		c.depth--
		c.repeatable = true
	case '*', '+', '?':
		if !c.repeatable {
			return fmt.Errorf(`there is nothing to repeat before %c: for the character itself write \%c`, first, first)
		}
		c.repeatable = false
		if len(c.rest) > 1 && c.rest[1] == '?' {
			c.take(1)
		}
	case '|', '^':
		c.repeatable = false
	default:
		c.repeatable = true
	}
	c.take(1)
	return nil
}

func (c *patternCheck) escape() error {
	if len(c.rest) == 1 {
		return errors.New(`a \ at the end escapes nothing`)
	}
	switch c.rest[1] {
	case 'A':
		return errors.New(`JavaScript has no \A: use ^`)
	case 'z', 'Z':
		return fmt.Errorf(`JavaScript has no \%c: use $`, c.rest[1])
	}
	c.repeatable = true
	c.take(2)
	return nil
}

func (c *patternCheck) class() error {
	for i := 1; i < len(c.rest); i++ {
		switch c.rest[i] {
		case '\\':
			i++
		case ']':
			c.take(i + 1)
			c.repeatable = true
			return nil
		}
	}
	return errors.New("a [ has no ]")
}

var groupStart = regexp.MustCompile(`^\(\?(?::|=|!|<=|<!|<[A-Za-z_$][\w$]*>)`)

func (c *patternCheck) group() error {
	c.depth++
	c.repeatable = false
	if !strings.HasPrefix(c.rest, "(?") {
		c.captures++
		c.take(1)
		return nil
	}
	m := groupStart.FindString(c.rest)
	if m == "" {
		return fmt.Errorf("JavaScript has no group %s", quote(c.rest[:min(4, len(c.rest))]))
	}
	if strings.HasSuffix(m, ">") {
		c.captures++
	}
	c.take(len(m))
	return nil
}
