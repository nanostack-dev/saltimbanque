package saltimbanque

var (
	_ Finder = (*Page)(nil)
	_ Finder = (*Frame)(nil)
	_ Finder = (*Locator)(nil)
	_ Finder = (*FrameLocator)(nil)
)

func (p *Page) scope() *Locator { return &Locator{locatorState{page: p}} }

func (f *Frame) scope() *Locator {
	if f.parent == nil {
		return f.page.scope()
	}
	return &Locator{locatorState{page: f.page, root: f, rootName: f.title()}}
}

func (f *FrameLocator) scope() *Locator { return f.owner.enter() }

// Locator finds an element inside this page.
func (p *Page) Locator(selector string, opts ...LocatorOption) *Locator {
	return p.scope().findSelector(selector, opts)
}

// GetByRole finds an element inside this page.
func (p *Page) GetByRole(role string, opts ...LocatorOption) *Locator {
	return p.scope().findRole(role, opts)
}

// GetByLabel finds an element inside this page.
func (p *Page) GetByLabel(text any, opts ...LocatorOption) *Locator {
	return p.scope().findLabel(text, opts)
}

// GetByText finds an element inside this page.
func (p *Page) GetByText(text any, opts ...LocatorOption) *Locator {
	return p.scope().findByText(text, opts)
}

// GetByPlaceholder finds an element inside this page.
func (p *Page) GetByPlaceholder(text any, opts ...LocatorOption) *Locator {
	return p.scope().findAttribute("GetByPlaceholder", "placeholder", text, opts)
}

// GetByAltText finds an element inside this page.
func (p *Page) GetByAltText(text any, opts ...LocatorOption) *Locator {
	return p.scope().findAttribute("GetByAltText", "alt", text, opts)
}

// GetByTitle finds an element inside this page.
func (p *Page) GetByTitle(text any, opts ...LocatorOption) *Locator {
	return p.scope().findAttribute("GetByTitle", "title", text, opts)
}

// GetByTestID finds by the test id attribute.
func (p *Page) GetByTestID(id any) *Locator {
	return p.scope().findTestID(id)
}

// FrameLocator enters an iframe.
func (p *Page) FrameLocator(selector string) *FrameLocator {
	return p.scope().findFrame(selector)
}

// Locator finds an element inside this frame.
func (f *Frame) Locator(selector string, opts ...LocatorOption) *Locator {
	return f.scope().findSelector(selector, opts)
}

// GetByRole finds an element inside this frame.
func (f *Frame) GetByRole(role string, opts ...LocatorOption) *Locator {
	return f.scope().findRole(role, opts)
}

// GetByLabel finds an element inside this frame.
func (f *Frame) GetByLabel(text any, opts ...LocatorOption) *Locator {
	return f.scope().findLabel(text, opts)
}

// GetByText finds an element inside this frame.
func (f *Frame) GetByText(text any, opts ...LocatorOption) *Locator {
	return f.scope().findByText(text, opts)
}

// GetByPlaceholder finds an element inside this frame.
func (f *Frame) GetByPlaceholder(text any, opts ...LocatorOption) *Locator {
	return f.scope().findAttribute("GetByPlaceholder", "placeholder", text, opts)
}

// GetByAltText finds an element inside this frame.
func (f *Frame) GetByAltText(text any, opts ...LocatorOption) *Locator {
	return f.scope().findAttribute("GetByAltText", "alt", text, opts)
}

// GetByTitle finds an element inside this frame.
func (f *Frame) GetByTitle(text any, opts ...LocatorOption) *Locator {
	return f.scope().findAttribute("GetByTitle", "title", text, opts)
}

// GetByTestID finds by the test id attribute.
func (f *Frame) GetByTestID(id any) *Locator {
	return f.scope().findTestID(id)
}

// FrameLocator enters an iframe.
func (f *Frame) FrameLocator(selector string) *FrameLocator {
	return f.scope().findFrame(selector)
}

// Locator finds an element inside this locator.
func (l *Locator) Locator(selector string, opts ...LocatorOption) *Locator {
	return l.findSelector(selector, opts)
}

// GetByRole finds an element inside this locator.
func (l *Locator) GetByRole(role string, opts ...LocatorOption) *Locator {
	return l.findRole(role, opts)
}

// GetByLabel finds an element inside this locator.
func (l *Locator) GetByLabel(text any, opts ...LocatorOption) *Locator {
	return l.findLabel(text, opts)
}

// GetByText finds an element inside this locator.
func (l *Locator) GetByText(text any, opts ...LocatorOption) *Locator {
	return l.findByText(text, opts)
}

// GetByPlaceholder finds an element inside this locator.
func (l *Locator) GetByPlaceholder(text any, opts ...LocatorOption) *Locator {
	return l.findAttribute("GetByPlaceholder", "placeholder", text, opts)
}

// GetByAltText finds an element inside this locator.
func (l *Locator) GetByAltText(text any, opts ...LocatorOption) *Locator {
	return l.findAttribute("GetByAltText", "alt", text, opts)
}

// GetByTitle finds an element inside this locator.
func (l *Locator) GetByTitle(text any, opts ...LocatorOption) *Locator {
	return l.findAttribute("GetByTitle", "title", text, opts)
}

// GetByTestID finds by the test id attribute.
func (l *Locator) GetByTestID(id any) *Locator {
	return l.findTestID(id)
}

// FrameLocator enters an iframe.
func (l *Locator) FrameLocator(selector string) *FrameLocator {
	return l.findFrame(selector)
}

// Locator finds an element inside this frame.
func (f *FrameLocator) Locator(selector string, opts ...LocatorOption) *Locator {
	return f.scope().findSelector(selector, opts)
}

// GetByRole finds an element inside this frame.
func (f *FrameLocator) GetByRole(role string, opts ...LocatorOption) *Locator {
	return f.scope().findRole(role, opts)
}

// GetByLabel finds an element inside this frame.
func (f *FrameLocator) GetByLabel(text any, opts ...LocatorOption) *Locator {
	return f.scope().findLabel(text, opts)
}

// GetByText finds an element inside this frame.
func (f *FrameLocator) GetByText(text any, opts ...LocatorOption) *Locator {
	return f.scope().findByText(text, opts)
}

// GetByPlaceholder finds an element inside this frame.
func (f *FrameLocator) GetByPlaceholder(text any, opts ...LocatorOption) *Locator {
	return f.scope().findAttribute("GetByPlaceholder", "placeholder", text, opts)
}

// GetByAltText finds an element inside this frame.
func (f *FrameLocator) GetByAltText(text any, opts ...LocatorOption) *Locator {
	return f.scope().findAttribute("GetByAltText", "alt", text, opts)
}

// GetByTitle finds an element inside this frame.
func (f *FrameLocator) GetByTitle(text any, opts ...LocatorOption) *Locator {
	return f.scope().findAttribute("GetByTitle", "title", text, opts)
}

// GetByTestID finds by the test id attribute.
func (f *FrameLocator) GetByTestID(id any) *Locator {
	return f.scope().findTestID(id)
}

// FrameLocator enters an iframe.
func (f *FrameLocator) FrameLocator(selector string) *FrameLocator {
	return f.scope().findFrame(selector)
}
