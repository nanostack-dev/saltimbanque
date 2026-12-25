package saltimbanque

import (
	"fmt"
	"slices"
	"strings"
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
	"click":        {"Button", "ClickCount", "Modifiers", "At", "Force", "Trial", "NoWait"},
	"double click": {"Button", "Modifiers", "At", "Force", "Trial", "NoWait"},
	"hover":        {"Modifiers", "At", "Force", "Trial"},
	"check":        {"At", "Force", "Trial", "NoWait"},
	"uncheck":      {"At", "Force", "Trial", "NoWait"},
	"drag":         {"From", "At", "Force", "Trial", "NoWait"},
	"fill":         {"Force", "Trial", "NoWait", "Secret"},
	"clear":        {"Force", "Trial", "NoWait"},
	"type":         {"Trial", "NoWait", "Secret"},
	"press":        {"Trial", "NoWait"},
	"select":       {"Force", "Trial", "NoWait"},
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

// Choice picks an option of a select element: set exactly one field.
type Choice struct {
	Label string
	Value *string
	Index *int
}

func (c Choice) applySelect(cfg *selectConfig) { cfg.choices = append(cfg.choices, c) }

// Label, Value and Index build a Choice.
func Label(s string) Choice { return Choice{Label: s} }
func Value(s string) Choice { return Choice{Value: &s} }
func Index(i int) Choice    { return Choice{Index: &i} }

func newSelectConfig(op string, args []SelectArg) (selectConfig, error) {
	var cfg selectConfig
	for _, a := range args {
		a.applySelect(&cfg)
	}
	return cfg, cfg.check(op)
}
