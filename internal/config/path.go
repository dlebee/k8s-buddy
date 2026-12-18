package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// envVar matches $NAME and ${NAME}.
var envVar = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*\}|\$[A-Za-z_][A-Za-z0-9_]*`)

// ExpandPath turns a path as a person types it into the file it names: a leading "~" or "~/" is
// the home directory, and $HOME, ${HOME} or any other set environment variable is replaced by its
// value. A variable that isn't set, or a $ that starts no variable name, is left exactly as
// written, so an error still shows what was typed. The result is cleaned; an empty path stays
// empty (the default kubeconfig).
func ExpandPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = envVar.ReplaceAllStringFunc(p, func(m string) string {
		name := strings.Trim(m, "${}")
		if v, ok := os.LookupEnv(name); ok {
			return v
		}
		if name == "HOME" { // Windows sets USERPROFILE, not HOME
			if home, err := os.UserHomeDir(); err == nil {
				return home
			}
		}
		return m // not set: keep exactly what was typed (C:\$Recycle.Bin is a real folder)
	})
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[1:])
		}
	}
	return filepath.Clean(p)
}
