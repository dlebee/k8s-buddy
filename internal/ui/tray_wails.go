//go:build windows || (linux && purego)

package ui

import "github.com/wailsapp/wails/v3/pkg/application"

// The tray icon and the buddy's right-click menu, which offer the same. (On macOS both are native,
// see wails_darwin.go.)

func (d *wailsDriver) makeMenu() *application.Menu {
	do := func(f func()) func(*application.Context) {
		return func(*application.Context) { d.post(f) }
	}
	m := application.NewMenu()
	m.Add("Alerts…").OnClick(do(d.togglePanel))
	m.Add("Multi-cluster Overview").OnClick(do(func() { d.showOverview("") }))
	m.AddSeparator()
	toggle := m.Add("Show Buddy").OnClick(do(func() {
		d.setCharacterVisible(!d.charShown, true)
		d.stayReachable()
	}))
	m.Add("Settings…").OnClick(do(func() { d.showOverview("settings") }))
	m.AddSeparator()
	m.Add("Quit k8s-buddy").OnClick(func(*application.Context) { d.Quit() })
	d.toggles = append(d.toggles, toggle)
	return m
}

func (d *wailsDriver) makeTray() {
	d.tray = d.app.SystemTray.New()
	d.tray.SetTooltip("k8s-buddy")
	d.tray.SetMenu(d.makeMenu())
	d.dressTray()
	d.app.ContextMenu.Add(charName, &application.ContextMenu{Menu: d.makeMenu()})
}
