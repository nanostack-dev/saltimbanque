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

// Checked, Disabled, Selected, Expanded and Pressed match ARIA states.
func Checked(v bool) LocatorOption  { return locatorOption(func(c *locatorConfig) { c.checked = &v }) }
func Disabled(v bool) LocatorOption { return locatorOption(func(c *locatorConfig) { c.disabled = &v }) }
func Selected(v bool) LocatorOption { return locatorOption(func(c *locatorConfig) { c.selected = &v }) }
func Expanded(v bool) LocatorOption { return locatorOption(func(c *locatorConfig) { c.expanded = &v }) }
func Pressed(v bool) LocatorOption  { return locatorOption(func(c *locatorConfig) { c.pressed = &v }) }

// Level matches a heading level.
func Level(n int) LocatorOption { return locatorOption(func(c *locatorConfig) { c.level = n }) }

// IncludeHidden also matches elements hidden from assistive technology.
func IncludeHidden() LocatorOption {
	return locatorOption(func(c *locatorConfig) { v := true; c.includeHidden = &v })
}

// HasText, HasNotText, Has, HasNot and Visible are for Filter and Locator.
func HasText(v any) LocatorOption {
	return locatorOption(func(c *locatorConfig) { c.setText(&c.hasText, "HasText", v) })
}
func HasNotText(v any) LocatorOption {
	return locatorOption(func(c *locatorConfig) { c.setText(&c.hasNotText, "HasNotText", v) })
}
func Has(l *Locator) LocatorOption {
	return locatorOption(func(c *locatorConfig) { c.setLocator(&c.has, "Has", l) })
}
func HasNot(l *Locator) LocatorOption {
	return locatorOption(func(c *locatorConfig) { c.setLocator(&c.hasNot, "HasNot", l) })
}
func Visible(v bool) LocatorOption { return locatorOption(func(c *locatorConfig) { c.visible = &v }) }
