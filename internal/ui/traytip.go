package ui

import (
	"strconv"
	"strings"
	"unicode/utf16"
)

// trayTip is the tray icon's tooltip on Windows, which has no text beside a tray icon: the menu bar
// title's count ("⎈ 3") goes in front of the tooltip. A title that only repeats what the tooltip
// says ("⎈ sign in") adds nothing. Windows cuts tooltips at 127 UTF-16 units.
func trayTip(title, tooltip string) string {
	tip := tooltip
	rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(title), "⎈"))
	if n, err := strconv.Atoi(rest); err == nil && n > 0 {
		tip = strconv.Itoa(n) + " to look at · " + tooltip
	}
	if strings.TrimSpace(tip) == "" {
		tip = "k8s-buddy"
	}
	if u := utf16.Encode([]rune(tip)); len(u) > 127 {
		u = u[:126]
		if c := u[len(u)-1]; c >= 0xD800 && c < 0xDC00 { // half of a pair: drop it
			u = u[:len(u)-1]
		}
		tip = string(utf16.Decode(u)) + "…"
	}
	return tip
}
