// Package proc starts helper programs (az, kubectl, checks) without bothering the person at
// the screen.
//
// On Windows k8s-buddy is a GUI app (-H=windowsgui), so it has no console of its own. Every
// console program it starts, and every program those start (kubectl → kubelogin → az.cmd →
// cmd.exe), would otherwise get a new console window that flashes up and steals focus.
// Elsewhere both functions do nothing.
package proc

import "os/exec"

// Background marks cmd as background work: on Windows it runs without a console window.
// Don't use it for something meant to be seen, such as a terminal opened on purpose.
func Background(cmd *exec.Cmd) *exec.Cmd {
	background(cmd)
	return cmd
}

// ShareHiddenConsole gives this process a console that has no window, if it has no console at
// all. Child processes we don't start ourselves (client-go's kubeconfig exec plugins such as
// kubelogin, and whatever they run) inherit it instead of each opening a visible window.
// It reports how the process ended up with a console, for the debug log.
func ShareHiddenConsole() (string, error) {
	return shareHiddenConsole()
}
