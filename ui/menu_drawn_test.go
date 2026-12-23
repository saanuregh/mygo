package ui

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/internal/platform"
)

func TestDrawnFallbackMenu(t *testing.T) {
	var (
		chosen []string
		pinned bool
		locked = true
		name   = "hello"
	)
	view := func(c *context) {
		coreColumn(c).Fill().Padding(20).Gap(10).Children(func() {
			coreMenuButton(c, "Sort", func(m *Menu) {
				for _, by := range []string{"Name", "Date"} {
					if m.Item(by).Chosen() {
						chosen = append(chosen, by)
					}
				}
			})
			row := coreBox(c).Size(200, 40).Label("file")
			row.ContextMenu(func(m *Menu) {
				if m.Item("Open").Chosen() {
					chosen = append(chosen, "Open")
				}
				if m.Item("Pinned").Checked(pinned).Chosen() {
					pinned = !pinned
				}
				m.Separator()
				m.Submenu("Move to", func(m *Menu) {
					if m.Item("Documents").Chosen() {
						chosen = append(chosen, "Documents")
					}
				})
				if m.Item("Delete").Disabled(locked).Chosen() {
					chosen = append(chosen, "Delete")
				}
			})
			coreTextInput(c, &name).Width(200).Label("input")
		})
	}
	tt := coreNewTester(view, 400, 600)
	tt.SetNoNativeMenus(true)

	shows := func(s string) bool { _, ok := tt.Find(s); return ok }
	tap := func(s string) {
		t.Helper()
		if err := tt.Tap(s); err != nil {
			t.Fatalf("%v; shows %q", err, tt.Texts())
		}
	}

	// A menu button's menu, drawn in the window.
	tap("Sort")
	if !shows("Name") || !shows("Date") {
		t.Fatalf("no drawn menu: %q", tt.Texts())
	}
	if tt.Menu() != nil {
		t.Errorf("a native menu too: %q", tt.Menu())
	}
	tap("Date")
	if shows("Name") || !slices.Equal(chosen, []string{"Date"}) {
		t.Fatalf("chose %q, menu open %v", chosen, shows("Name"))
	}

	// Also with the mouse.
	tt.Click("Sort")
	tt.Click("Name")
	if shows("Name") || !slices.Equal(chosen, []string{"Date", "Name"}) {
		t.Fatalf("chose %q by the mouse", chosen)
	}
	chosen = nil

	// A context menu, on a long press.
	if err := tt.LongPress("file"); err != nil {
		t.Fatal(err)
	}
	if !shows("Open") || !shows("Pinned") || !shows("Move to") || !shows("Delete") {
		t.Fatalf("no context menu: %q", tt.Texts())
	}
	// A disabled item does nothing, and the menu stays.
	tap("Delete")
	if len(chosen) != 0 || !shows("Delete") {
		t.Fatalf("a disabled item: chose %q, shows it %v", chosen, shows("Delete"))
	}
	tap("Pinned")
	if !pinned || shows("Open") {
		t.Fatalf("pinned %v, menu open %v", pinned, shows("Open"))
	}

	// Submenus open in place, with a way back.
	tt.RightClick("file")
	if n := tt.rt.states; n == nil || !shows("Pinned") {
		t.Fatalf("no menu on the secondary button: %q", tt.Texts())
	}
	tap("Move to")
	if shows("Open") || !shows("Documents") || !shows("Back") {
		t.Fatalf("the submenu: %q", tt.Texts())
	}
	tap("Back")
	if !shows("Open") || shows("Documents") {
		t.Fatalf("back: %q", tt.Texts())
	}
	tap("Move to")
	tap("Documents")
	if !slices.Equal(chosen, []string{"Documents"}) || shows("Back") {
		t.Fatalf("chose %q", chosen)
	}

	// Outside and Escape close it, without a choice.
	tt.RightClick("file")
	tt.TapAt(390, 590)
	if shows("Open") {
		t.Fatal("a press outside leaves the menu")
	}
	tt.RightClick("file")
	tt.Key(0, KeyEscape)
	if shows("Open") {
		t.Fatal("Escape leaves the menu")
	}
	// The keyboard chooses.
	tt.RightClick("file")
	tt.Key(0, KeyDown)
	tt.Key(0, KeyEnter)
	if shows("Open") || !slices.Equal(chosen, []string{"Documents", "Open"}) {
		t.Fatalf("chose %q by the keyboard", chosen)
	}

	// The editing menu of a text input, whose focus stays.
	tt.SetClipboard("pasted")
	tt.Click("input")
	tt.Key(Cmd, KeyA)
	if err := tt.LongPress("input"); err != nil {
		t.Fatal(err)
	}
	tap("Paste")
	if name != "pasted" {
		t.Errorf("Paste left %q", name)
	}
	if !tt.Focused("input") {
		t.Error("the input lost the focus to the menu")
	}

	// Unhandled keys (Delete, Backspace, Ctrl+V) must not leak into the
	// focused editor while a drawn menu is open, and choosing an item with
	// Space must return taken=true so no space is typed into the input.
	tt.Key(Cmd, KeyA)
	tt.Key(0, KeyContextMenu)
	if !tt.rt.event(platform.SurfaceEvent{Kind: platform.KeyPressed, Key: platform.KeyDelete}) {
		t.Error("Delete while drawn menu open was not taken")
	}
	if !tt.rt.event(platform.SurfaceEvent{Kind: platform.KeyPressed, Key: platform.KeyV, Mods: platform.ModCtrl}) {
		t.Error("Ctrl+V while drawn menu open was not taken")
	}
	if name != "pasted" {
		t.Errorf("keys leaked to input while drawn menu open: %q", name)
	}
	// Highlight "Copy" (second item after "Cut") and choose with Space.
	tt.rt.event(platform.SurfaceEvent{Kind: platform.KeyPressed, Key: platform.KeyDown})
	tt.rt.event(platform.SurfaceEvent{Kind: platform.KeyPressed, Key: platform.KeyDown})
	if !tt.rt.event(platform.SurfaceEvent{Kind: platform.KeyPressed, Key: platform.KeySpace}) {
		t.Error("Space choosing drawn menu item was not taken")
	}
	// Held repeat of Space after closing the menu is also eaten until release.
	if !tt.rt.event(platform.SurfaceEvent{Kind: platform.KeyPressed, Key: platform.KeySpace, Repeat: true}) {
		t.Error("Space repeat after closing drawn menu was not eaten")
	}
	tt.rt.event(platform.SurfaceEvent{Kind: platform.KeyReleased, Key: platform.KeySpace})
	tt.Frame()
	if name != "pasted" {
		t.Errorf("Space on drawn menu altered input to %q", name)
	}
}
