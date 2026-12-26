package saltimbanque

type locatorConfig struct {
	name, description                                             any // string or Regex
	exact                                                         bool
	checked, disabled, selected, expanded, pressed, includeHidden *bool
	level                                                         int
	hasText, hasNotText                                           any
	has, hasNot                                                   *Locator
	visible                                                       *bool
	err                                                           error
}

// LocatorOption narrows GetByRole, GetByText and the other finders.
type LocatorOption interface{ applyLocator(*locatorConfig) }

type locatorOption func(*locatorConfig)

func (o locatorOption) applyLocator(c *locatorConfig) { o(c) }

// Name matches the accessible name: a string (substring, case-insensitive) or a Regex.
func Name(v any) LocatorOption {
	return locatorOption(func(c *locatorConfig) { c.setText(&c.name, "Name", v) })
}

// Description matches the accessible description.
func Description(v any) LocatorOption {
	return locatorOption(func(c *locatorConfig) { c.setText(&c.description, "Description", v) })
}

// Exact makes a string match the whole text, with case.
func Exact() LocatorOption { return locatorOption(func(c *locatorConfig) { c.exact = true }) }

// Checked matches a checkbox, a radio button or a switch that is on, or off with false. It is for
// GetByRole, as Disabled, Selected, Expanded and Pressed are.
func Checked(v bool) LocatorOption { return locatorOption(func(c *locatorConfig) { c.checked = &v }) }

// Disabled matches a control that is disabled, or enabled with false.
func Disabled(v bool) LocatorOption { return locatorOption(func(c *locatorConfig) { c.disabled = &v }) }

// Selected matches an option, a tab, a row or a cell that is chosen, or not chosen with false.
func Selected(v bool) LocatorOption { return locatorOption(func(c *locatorConfig) { c.selected = &v }) }

// Expanded matches a control whose menu or section is open, or closed with false.
func Expanded(v bool) LocatorOption { return locatorOption(func(c *locatorConfig) { c.expanded = &v }) }

// Pressed matches a toggle button that is pressed, or released with false.
func Pressed(v bool) LocatorOption { return locatorOption(func(c *locatorConfig) { c.pressed = &v }) }

// Level matches a heading level.
func Level(n int) LocatorOption { return locatorOption(func(c *locatorConfig) { c.level = n }) }

// IncludeHidden also matches elements hidden from assistive technology.
func IncludeHidden() LocatorOption {
	return locatorOption(func(c *locatorConfig) { v := true; c.includeHidden = &v })
}

// HasText keeps the elements that contain this text, in themselves or in an element inside: a
// string in any case, or a Regex. It is for Filter and Locator, as HasNotText, Has, HasNot and
// Visible are.
func HasText(v any) LocatorOption {
	return locatorOption(func(c *locatorConfig) { c.setText(&c.hasText, "HasText", v) })
}

// HasNotText keeps the elements that do not contain this text.
func HasNotText(v any) LocatorOption {
	return locatorOption(func(c *locatorConfig) { c.setText(&c.hasNotText, "HasNotText", v) })
}

// Has keeps the elements that have an element of l inside. l starts at the element.
func Has(l *Locator) LocatorOption {
	return locatorOption(func(c *locatorConfig) { c.setLocator(&c.has, "Has", l) })
}

// HasNot keeps the elements that have no element of l inside.
func HasNot(l *Locator) LocatorOption {
	return locatorOption(func(c *locatorConfig) { c.setLocator(&c.hasNot, "HasNot", l) })
}

// Visible keeps the elements that are visible, or those that are not with false.
func Visible(v bool) LocatorOption { return locatorOption(func(c *locatorConfig) { c.visible = &v }) }
