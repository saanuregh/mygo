package ui

import (
	"fmt"
	"slices"

	"github.com/egoist/mygo/internal/platform"
)

// drawnMenu is a menu drawn in the window, for a surface whose system
// shows none: the menu built, the submenus opened in it, the item the
// keyboard highlights and the one clicked.
type drawnMenu struct {
	p *shownMenu
	// path are the places of the submenu items opened, outermost first.
	path      []int
	highlight int // -1 for none
	picked    int // the ID of the item clicked
}

// The marks of a drawn menu's items (menuMark).
var (
	markCheck = [3][2]float32{{-0.35, 0}, {-0.1, 0.25}, {0.35, -0.25}}
	markLeft  = [3][2]float32{{0.15, -0.3}, {-0.15, 0}, {0.15, 0.3}}
	markRight = [3][2]float32{{-0.15, -0.3}, {0.15, 0}, {-0.15, 0.3}}
)

// drawnMenuID keys the backdrop of a drawn menu.
type drawnMenuID struct{}

// level returns the menu showing, the innermost submenu opened, and its
// title.
func (d *drawnMenu) level() (m *platform.Menu, title string) {
	m = d.p.menu
	for _, i := range d.path {
		m, title = m.Items[i].Submenu, m.Items[i].Label
	}
	return m, title
}

func (d *drawnMenu) open(i int) { d.path, d.highlight = append(d.path, i), -1 }
func (d *drawnMenu) back()      { d.path, d.highlight = d.path[:len(d.path)-1], -1 }

// buildDrawnMenu builds the menu the window draws, above the view: a panel
// as a Select's popup, over a backdrop that takes the presses outside it.
// The focus stays where it is, for the text a command edits.
func (rt *engine) buildDrawnMenu(c *context) {
	d := rt.menu.drawn
	if d == nil {
		return
	}
	t := c.theme
	menu, title := d.level()
	coreOverlay(c, func() {
		c.keySet, c.nextKey = true, drawnMenuID{}
		back := coreBox(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		back.flags |= flagClickable | flagKeepFocus | flagUnselectable
		if back.Clicked() || back.RightClicked() {
			rt.menu.drawn = nil
		}
		// Each submenu is a panel of its own, scrolled to its start.
		c.keySet, c.nextKey = true, "mygo.menu"+fmt.Sprint(d.path)
		panel := coreColumn(c).Absolute().Role(RoleMenu)
		panel.flags |= flagClickable | flagKeepFocus | flagUnselectable | flagScrollY | flagHover
		stylePanel(c, panel)
		panel.MinWidth(t.Space(45)).MaxWidth(c.w - t.Space(2)).MaxHeight(c.h - t.Space(3))
		above := d.p.y
		if s := rt.states[d.p.id]; d.p.button && s != nil {
			above = s.vy
		}
		keepInWindow(panel, d.p.x, d.p.y, above)
		checks := slices.ContainsFunc(menu.Items, func(it *platform.MenuItem) bool {
			return it.Type == platform.MenuItemCheckbox || it.Type == platform.MenuItemRadio
		})
		row := func(label string, disabled, highlighted bool, content func(color Color)) *node {
			r := coreRow(c).Shrink(0).Gap(t.Space(2)).Padding(t.Space(1.5), t.Space(2.5)).MinHeight(t.Space(8)).Radius(t.Radius).Label(label)
			r.flags |= flagClickable | flagHover | flagUnselectable
			r.Disabled(disabled)
			color := t.Text
			switch {
			case disabled:
				color = t.TextMuted
			case highlighted || r.Hovered():
				color = t.AccentText
				r.Background(t.Accent)
			}
			r.TextColor(color)
			r.Children(func() { content(color) })
			return r
		}
		panel.Children(func() {
			if len(d.path) > 0 {
				r := row("Back", false, false, func(color Color) {
					menuMark(c, color, markLeft)
					coreText(c, title).SingleLine().FontWeight(600)
				})
				r.Role(RoleMenuItem)
				if r.Clicked() {
					d.back()
					rt.consumed = true
				}
			}
			for i, it := range menu.Items {
				if it.Type == platform.MenuItemSeparator {
					coreBox(c).Height(1).Margin(t.Space(1), 0).Shrink(0).Background(t.Border)
					continue
				}
				checkable := it.Type == platform.MenuItemCheckbox || it.Type == platform.MenuItemRadio
				r := row(it.Label, !it.Enabled, d.highlight == i, func(color Color) {
					if checks {
						if checkable && it.Checked {
							menuMark(c, color, markCheck)
						} else {
							coreBox(c).Size(t.Space(3), t.Space(3)).Shrink(0)
						}
					}
					coreText(c, it.Label).SingleLine().Grow(1)
					if it.Type == platform.MenuItemSubmenu {
						menuMark(c, color, markRight)
					}
				})
				switch it.Type {
				case platform.MenuItemCheckbox:
					r.Role(RoleMenuItemCheckBox)
					r.checked = 1 + int8(b2f(it.Checked))
				case platform.MenuItemRadio:
					r.Role(RoleMenuItemRadio)
					r.checked = 1 + int8(b2f(it.Checked))
				default:
					r.Role(RoleMenuItem)
				}
				if r.Clicked() {
					if it.Type == platform.MenuItemSubmenu {
						d.open(i)
					} else {
						d.picked = it.ID
					}
					rt.consumed = true
				}
			}
		})
	})
}

// chooseDrawn takes the item clicked in the drawn menu, and closes it.
func (rt *engine) chooseDrawn() {
	d := rt.menu.drawn
	if d == nil || d.picked == 0 {
		return
	}
	rt.menu.drawn = nil
	rt.menuChosen(d.p, d.picked)
	rt.consumed = true
	// For a choice made in the last pass of a frame.
	rt.host.requestFrame()
}

// drawnMenuKey moves in the drawn menu and chooses from it, as in a menu of
// the system's, and reports whether the menu holds the keyboard.
func (rt *engine) drawnMenuKey(mods Modifiers, key Key) bool {
	d := rt.menu.drawn
	if d == nil {
		return false
	}
	if mods != 0 {
		return true
	}
	menu, _ := d.level()
	var it *platform.MenuItem
	if d.highlight >= 0 {
		it = menu.Items[d.highlight]
	}
	switch key {
	case KeyEscape:
		if len(d.path) > 0 {
			d.back()
		} else {
			rt.menu.drawn = nil
			rt.menu.eatKey = key
		}
	case KeyLeft:
		if len(d.path) > 0 {
			d.back()
		}
	case KeyUp, KeyDown:
		step, i, n := 1, d.highlight, len(menu.Items)
		if key == KeyUp {
			step = -1
			if i < 0 {
				i = n
			}
		}
		for range n {
			i = (i + step + n) % n
			if next := menu.Items[i]; next.Type != platform.MenuItemSeparator && next.Enabled {
				d.highlight = i
				break
			}
		}
	case KeyRight:
		if it != nil && it.Type == platform.MenuItemSubmenu {
			d.open(d.highlight)
		}
	case KeyEnter, KeySpace:
		switch {
		case it == nil:
		case it.Type == platform.MenuItemSubmenu:
			d.open(d.highlight)
		default:
			rt.menu.drawn = nil
			rt.menu.eatKey = key
			rt.menuChosen(d.p, it.ID)
		}
	default:
		// While a menu is open, unhandled keys do not reach the editor or
		// shortcuts behind it.
		return true
	}
	rt.requestFrame()
	return true
}

// menuMark draws a mark of a drawn menu's item, a check mark or an arrow:
// the line through three points around the center of its box, given in
// parts of its size.
func menuMark(c *context, color Color, points [3][2]float32) {
	t := c.theme
	coreBox(c).Size(t.Space(3), t.Space(3)).Shrink(0).Draw(func(p *Painter, r Rect) {
		var path Path
		for i, at := range points {
			x, y := r.X+r.W*(0.5+at[0]), r.Y+r.H*(0.5+at[1])
			if i == 0 {
				path.MoveTo(x, y)
			} else {
				path.LineTo(x, y)
			}
		}
		p.StrokePath(&path, 1.5, color)
	})
}
