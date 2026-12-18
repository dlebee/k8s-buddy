package config

import (
	"os"
	"path/filepath"
	"strings"
)

// ExpandPath turns a path as a person types it into the file it names: a leading "~" or "~/" is
// the home directory, and $HOME, ${HOME} or any other set environment variable is replaced by its
// value. A variable that isn't set is left as written, so an error still shows what was typed.
// The result is cleaned; an empty path stays empty (the default kubeconfig).
func ExpandPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = os.Expand(p, func(name string) string {
		if v, ok := os.LookupEnv(name); ok {
			return v
		}
		if name == "HOME" { // Windows sets USERPROFILE, not HOME
			if home, err := os.UserHomeDir(); err == nil {
				return home
			}
		}
		return "${" + name + "}"
	})
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[1:])
		}
	}
	return filepath.Clean(p)
}
