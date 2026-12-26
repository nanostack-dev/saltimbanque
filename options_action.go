package saltimbanque

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

type actionConfig struct {
	given     []string // names of the options, for check
	button    string
	count     int
	modifiers []string
	from      *point // DragTo only: a point of the dragged element
	position  *point
	force     bool
	trial     bool
	noWait    bool
	secret    bool
	noScroll  bool
	delay     time.Duration
	steps     int // 0: not given
}

// ActionOption configures an action. An action refuses an option that it cannot use,
// such as Secret in a Click, with ErrInvalid.
type ActionOption interface {
	SelectArg
	applyAction(*actionConfig)
}

type actionOption struct {
	name string
	set  func(*actionConfig)
}

func (o actionOption) applyAction(c *actionConfig) {
	c.given = append(c.given, o.name)
	o.set(c)
}

func (o actionOption) applySelect(c *selectConfig) { o.applyAction(&c.actionConfig) }

// optionsOf tells which options an action takes. No option may be ignored in silence, so
// an action refuses all others.
var optionsOf = map[string][]string{
	"click":        {"Button", "ClickCount", "Modifiers", "At", "Delay", "Steps", "Force", "Trial", "NoWait", "NoScroll"},
	"double click": {"Button", "Modifiers", "At", "Delay", "Steps", "Force", "Trial", "NoWait", "NoScroll"},
	"tap":          {"Modifiers", "At", "Force", "Trial", "NoWait", "NoScroll"},
	"hover":        {"Modifiers", "At", "Force", "Trial", "NoScroll"},
	"check":        {"At", "Force", "Trial", "NoWait", "NoScroll"},
	"uncheck":      {"At", "Force", "Trial", "NoWait", "NoScroll"},
	"drag":         {"From", "At", "Steps", "Force", "Trial", "NoWait", "NoScroll"},
	"drag by":      {"From", "Steps", "Force", "Trial", "NoWait", "NoScroll"},
	"fill":         {"Force", "Trial", "NoWait", "Secret"},
	"clear":        {"Force", "Trial", "NoWait"},
	"type":         {"Delay", "Trial", "NoWait", "Secret"},
	"press":        {"Delay", "Trial", "NoWait"},
	"select":       {"Force", "Trial", "NoWait"},
	"select text":  {"Force"},
	"drop":         {"At", "Trial"},

	"keyboard press":     {"Delay"},
	"keyboard type":      {"Delay"},
	"mouse click":        {"Button", "ClickCount", "Delay"},
	"mouse double click": {"Button", "Delay"},
	"mouse down":         {"Button", "ClickCount"},
	"mouse up":           {"Button", "ClickCount"},
	"mouse move":         {"Steps"},
}

func newActionConfig(op string, opts []ActionOption) (actionConfig, error) {
	var cfg actionConfig
	for _, o := range opts {
		o.applyAction(&cfg)
	}
	return cfg, cfg.check(op)
}

// check refuses the options that op cannot use, and values that make no sense.
func (c *actionConfig) check(op string) error {
	allowed := optionsOf[op]
	for _, name := range c.given {
		if !slices.Contains(allowed, name) {
			return fmt.Errorf("%w: %s does not work with %s, which takes %s", ErrInvalid, name, op, strings.Join(allowed, ", "))
		}
	}
	if c.count < 0 {
		return fmt.Errorf("%w: a click count of %d", ErrInvalid, c.count)
	}
	if c.delay < 0 {
		return fmt.Errorf("%w: a delay of %v", ErrInvalid, c.delay)
	}
	if slices.Contains(c.given, "Steps") && c.steps < 1 {
		return fmt.Errorf("%w: a mouse that moves in %d steps", ErrInvalid, c.steps)
	}
	if c.button == "" {
		c.button = "left"
	}
	if _, err := findModifiers(c.modifiers); err != nil {
		return err
	}
	_, err := findButton(c.button)
	return err
}

// Button chooses the mouse button: "left" (default), "right" or "middle".
func Button(name string) ActionOption {
	return actionOption{"Button", func(c *actionConfig) { c.button = name }}
}

// ClickCount clicks several times in a row.
func ClickCount(n int) ActionOption {
	return actionOption{"ClickCount", func(c *actionConfig) { c.count = n }}
}

// Modifiers holds keys down meanwhile: Alt, Control, Meta, Shift or ControlOrMeta.
func Modifiers(keys ...string) ActionOption {
	return actionOption{"Modifiers", func(c *actionConfig) { c.modifiers = keys }}
}

// At uses this point of the element, from the top left corner of its padding box, in
// place of the middle. In DragTo it is a point of the target.
func At(x, y float64) ActionOption {
	return actionOption{"At", func(c *actionConfig) { c.position = &point{x, y} }}
}

// From is the point of the dragged element where DragTo takes hold, see At.
func From(x, y float64) ActionOption {
	return actionOption{"From", func(c *actionConfig) { c.from = &point{x, y} }}
}

// Force skips the checks that the element is ready and uncovered.
func Force() ActionOption {
	return actionOption{"Force", func(c *actionConfig) { c.force = true }}
}

// Trial runs the checks and stops before the action.
func Trial() ActionOption {
	return actionOption{"Trial", func(c *actionConfig) { c.trial = true }}
}

// Delay is the time between the press and the release of a button or a key. In a double
// click and in a text it also passes before the next press. A page that leaves meanwhile has
// got the press, so the click counts.
//
//	err := page.GetByText("Hold me").Click(ctx, saltimbanque.Delay(time.Second))
func Delay(d time.Duration) ActionOption {
	return actionOption{"Delay", func(c *actionConfig) { c.delay = d }}
}

// Steps is the number of mouse moves on the way, for a page that follows the mouse.
func Steps(n int) ActionOption {
	return actionOption{"Steps", func(c *actionConfig) { c.steps = n }}
}

// NoScroll does not scroll to the element: the action fails when it stays out of view.
func NoScroll() ActionOption {
	return actionOption{"NoScroll", func(c *actionConfig) { c.noScroll = true }}
}

// NoWait returns before a navigation that the action started has committed. The
// click itself is still verified, unless a navigation starts before the page can tell.
func NoWait() ActionOption {
	return actionOption{"NoWait", func(c *actionConfig) { c.noWait = true }}
}

// Secret keeps the typed value out of errors and logs. From then on, screenshots of
// every page of the context cover the field and each place that shows the value.
func Secret() ActionOption {
	return actionOption{"Secret", func(c *actionConfig) { c.secret = true }}
}

type selectConfig struct {
	actionConfig
	choices []Choice
}

// SelectArg is an argument of SelectOption: a Choice or an ActionOption.
type SelectArg interface{ applySelect(*selectConfig) }

// Choice picks an option of a select element. All fields that are set must match.
type Choice struct {
	Option string // the value or the visible label
	Label  string
	Value  *string
	Index  *int
}

func (c Choice) applySelect(cfg *selectConfig) { cfg.choices = append(cfg.choices, c) }

// Option picks by the value or by the visible label, whichever fits first.
func Option(valueOrLabel string) Choice { return Choice{Option: valueOrLabel} }

// Label picks by the visible label.
func Label(s string) Choice { return Choice{Label: s} }

// Value picks by the attribute value.
func Value(s string) Choice { return Choice{Value: &s} }

// Index picks by the place in the list, counted from 0.
func Index(i int) Choice { return Choice{Index: &i} }

func newSelectConfig(op string, args []SelectArg) (selectConfig, error) {
	var cfg selectConfig
	for _, a := range args {
		a.applySelect(&cfg)
	}
	return cfg, cfg.check(op)
}
