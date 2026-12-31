package main

import (
	"math"
	"strings"

	"github.com/ebitengine/purego/objc"
)

// The structures of AppKit. An area begins at its lower left corner.
type (
	point struct{ x, y float64 }
	size  struct{ width, height float64 }
	area  struct {
		point
		size
	}
)

// pane is the window. Only the main thread uses it.
type pane struct {
	window   objc.ID
	press    func(p piece, choice int, code string)
	controls [pieces]objc.ID
	texts    [pieces]objc.ID // of an area: what scrolls
	gauge    objc.ID         // measures the text of an area
	content  window          // what the controls show
	placed   bool            // it was on the screen before
}

// openPane makes the window, which is not visible yet.
func openPane(target objc.ID, press func(piece, int, string)) *pane {
	p := &pane{press: press}
	const (
		style    = 1 | 2 | 4 // a title, a button to close it and one to minimize it
		buffered = 2
		follow   = 1 << 1 // to the space on which somebody opens it
	)
	p.window = call(call(class("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:", area{size: size{windowWidth, 100}}, uint(style), uint(buffered), true)
	call(p.window, "setReleasedWhenClosed:", false)
	call(p.window, "setCollectionBehavior:", uint(follow))
	call(p.window, "setTitle:", str(productName))
	call(p.window, "setDelegate:", target)
	content := call(p.window, "contentView")
	for n := range pieces {
		p.controls[n] = p.control(n, target)
		call(content, "addSubview:", p.controls[n])
	}
	p.gauge = p.label(fontNormal)
	return p
}

func newFont(f font) objc.ID {
	fonts := class("NSFont")
	const halfBold, medium = 0.3, 0.23
	switch f {
	case fontLarge:
		return call(fonts, "systemFontOfSize:weight:", 17.0, halfBold)
	case fontCode:
		return call(fonts, "monospacedSystemFontOfSize:weight:", 17.0, medium)
	default:
		return call(fonts, "systemFontOfSize:", 13.0)
	}
}

// label is a text of several lines that nobody can change.
func (p *pane) label(f font) objc.ID {
	l := call(call(class("NSTextField"), "wrappingLabelWithString:", str("")), "retain")
	call(l, "setFont:", newFont(f))
	call(l, "setSelectable:", f == fontCode) // to copy it
	if f == fontFaint {
		call(l, "setTextColor:", call(class("NSColor"), "secondaryLabelColor"))
	}
	return l
}

func (p *pane) control(n piece, target objc.ID) objc.ID {
	made := func(name string) objc.ID { return call(call(class(name), "alloc"), "initWithFrame:", area{}) }
	switch f := forms[n]; f.kind {
	case kindPicture:
		return made("NSImageView")
	case kindLine:
		c := made("NSBox")
		const separator = 2
		call(c, "setBoxType:", uint(separator))
		return c
	case kindButton:
		c := call(call(class("NSButton"), "buttonWithTitle:target:action:", str(""), target, objc.RegisterName("pressed:")), "retain")
		call(c, "setTag:", int(n))
		return c
	case kindChoice:
		return call(call(class("NSPopUpButton"), "alloc"), "initWithFrame:pullsDown:", area{}, false)
	case kindField:
		c := made("NSTextField")
		call(c, "setFont:", newFont(f.font))
		return c
	case kindArea:
		c := call(call(class("NSTextView"), "scrollableTextView"), "retain")
		text := call(c, "documentView")
		p.texts[n] = text
		call(c, "setDrawsBackground:", false)
		call(c, "setAutohidesScrollers:", true)
		call(text, "setDrawsBackground:", false)
		call(text, "setEditable:", false)
		call(call(text, "textContainer"), "setLineFragmentPadding:", 2.0) // that of a label
		call(text, "setFont:", newFont(f.font))
		call(text, "setTextColor:", call(class("NSColor"), "labelColor"))
		return c
	default:
		return p.label(f.font)
	}
}

// renew shows a view. Controls whose text is the same are left alone, so that a mark in a
// text, a choice and the place of the keyboard stay.
func (p *pane) renew(v view) {
	call(p.controls[pieceSign], "setImage:", pictureOf(v.mood, signSize))
	for n, c := range p.controls {
		if text := v.window[n]; text != p.content[n] && text != "" {
			p.say(piece(n), c, text) //nolint:gosec // G115: a few pieces
		}
	}
	p.content = v.window
	// The key Enter is for what the window is there for: to connect, or to use the code.
	for n, needs := range map[piece]piece{pieceConnect: pieceConnect, piecePause: pieceRemoval} {
		key := ""
		if p.content[needs] != "" {
			key = "\r"
		}
		call(p.controls[n], "setKeyEquivalent:", str(key))
	}
	p.place()
}

func (p *pane) say(n piece, control objc.ID, text string) {
	switch forms[n].kind {
	case kindPicture, kindLine: // the text is only a name
	case kindField:
		call(control, "setAccessibilityLabel:", str(text))
	case kindButton:
		call(control, "setTitle:", str(text))
	case kindChoice:
		chosen := p.chosen()
		call(control, "removeAllItems")
		lines := strings.Split(text, "\n")
		for _, l := range lines {
			call(control, "addItemWithTitle:", str(l))
		}
		if chosen < 0 || chosen >= len(lines) {
			chosen = 0
		}
		call(control, "selectItemAtIndex:", chosen)
	case kindArea:
		call(p.texts[n], "setString:", str(text))
	default:
		call(control, "setStringValue:", str(text))
	}
}

// place moves the controls and gives the window its size. The upper left corner stays,
// unless the window would then leave the screen.
func (p *pane) place() {
	outside := objc.Send[area](p.window, objc.RegisterName("frameRectForContentRect:"), area{}).height // the title
	var free area
	most := 1 << 14
	screen := call(p.window, "screen")
	if screen == 0 {
		screen = call(class("NSScreen"), "mainScreen") // it is not on one yet
	}
	if screen != 0 {
		free = objc.Send[area](screen, objc.RegisterName("visibleFrame"))
		most = int(free.height - outside)
	}
	at, width, height := p.content.arrange(p.measure, func(n int) int { return n }, most)
	for n, c := range p.controls {
		show := p.content[n] != ""
		if show {
			a := at[n]
			call(c, "setFrame:", area{point{float64(a.x), float64(height - a.y - a.height)}, size{float64(a.width), float64(a.height)}})
		}
		call(c, "setHidden:", !show)
	}
	if p.content[pieceRemoval] == "" {
		p.forget()
	}
	now := objc.Send[area](p.window, objc.RegisterName("frame"))
	next := area{size: size{float64(width), float64(height) + outside}}
	next.point = point{now.x, now.y + now.height - next.height}
	if screen != 0 {
		next.y = max(next.y, free.y)
	}
	call(p.window, "setFrame:display:", next, true)
}

// measure is for window.arrange.
func (p *pane) measure(n piece, width int) (int, int) {
	c := p.controls[n]
	var s size
	switch forms[n].kind {
	case kindButton, kindChoice:
		call(c, "sizeToFit")
		s = objc.Send[area](c, objc.RegisterName("frame")).size
	case kindField:
		s = objc.Send[size](c, objc.RegisterName("intrinsicContentSize"))
		s.width = float64(width)
	case kindArea:
		call(p.gauge, "setStringValue:", str(p.content[n]))
		s = wrapped(p.gauge, width)
		s.height += 2 // a scroll bar comes for the smallest part of a point
	default:
		s = wrapped(c, width)
	}
	return int(math.Ceil(s.width)), int(math.Ceil(s.height))
}

// wrapped is the size of a label that may be width wide.
func wrapped(label objc.ID, width int) size {
	const noLimit = 100_000
	return objc.Send[size](call(label, "cell"), objc.RegisterName("cellSizeForBounds:"), area{size: size{float64(width), noLimit}})
}

// open shows the window in front of the others.
func (p *pane) open() {
	if !p.placed {
		p.placed = true
		call(p.window, "center")
	}
	call(p.window, "makeKeyAndOrderFront:", objc.ID(0))
}

func (p *pane) chosen() int {
	return objc.Send[int](p.controls[pieceTime], objc.RegisterName("indexOfSelectedItem"))
}

// forget empties the field for the removal code.
func (p *pane) forget() { call(p.controls[pieceRemoval], "setStringValue:", str("")) }

// pressed hands a button on. The code leaves the field with it.
func (p *pane) pressed(n piece) {
	code := ""
	if n == piecePause && p.content[pieceRemoval] != "" {
		code = strings.TrimSpace(objc.Send[string](call(p.controls[pieceRemoval], "stringValue"), objc.RegisterName("UTF8String")))
		p.forget()
	}
	p.press(n, p.chosen(), code)
}
