package server

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sync"
)

// ListView is how the user set up one resource list. The pages can't keep it themselves: the UI
// gets a new port at every start, and a web view's own storage belongs to one address.
type ListView struct {
	// Hidden are the ids of the columns left out; nil means the list's defaults.
	Hidden *[]string `json:"hidden,omitempty"`
	// Order is the columns' ids from left to right, including ones not showing right now.
	Order   []string       `json:"order,omitempty"`
	Widths  map[string]int `json:"widths,omitempty"` // column id → pixels
	Sort    string         `json:"sort,omitempty"`   // column id
	Reverse bool           `json:"reverse,omitempty"`
	// HideStatus are the statuses left out; nil means the list's defaults.
	HideStatus *[]string `json:"hideStatus,omitempty"`
}

func (v ListView) empty() bool {
	return v.Hidden == nil && len(v.Order) == 0 && len(v.Widths) == 0 && v.Sort == "" && v.HideStatus == nil
}

// listViews keeps them per kind in lists.json. It isn't part of settings.json because every change
// there makes the monitor look at its clusters again, which sorting a list has no use for.
type listViews struct {
	path string
	mu   sync.Mutex
	m    map[string]ListView // nil until read
}

const maxListViews = 500 // custom resource kinds count too

var (
	errTooManyLists = errors.New("too many lists have their own layout")
	errBadList      = errors.New("not a list layout")
)

// load reads the file once. One that can't be parsed is started over: it only holds layouts.
func (l *listViews) load() error {
	if l.m != nil {
		return nil
	}
	b, err := os.ReadFile(l.path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	m := map[string]ListView{}
	if err == nil && json.Unmarshal(b, &m) != nil || m == nil {
		m = map[string]ListView{}
	}
	l.m = m
	return nil
}

// change applies a patch to one list's layout: a null puts that part back to its default.
func (l *listViews) change(kind string, patch map[string]json.RawMessage) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.load(); err != nil {
		return err
	}
	old, had := l.m[kind]
	v, err := old.patched(patch)
	if err != nil {
		return err
	}
	if v.empty() {
		delete(l.m, kind)
	} else if !had && len(l.m) >= maxListViews {
		return errTooManyLists
	} else {
		l.m[kind] = v
	}
	err = l.save()
	if err != nil { // what's in memory stays what's on disk
		if had {
			l.m[kind] = old
		} else {
			delete(l.m, kind)
		}
	}
	return err
}

// patched is v with the parts in patch replaced, or cleared where patch has null.
func (v ListView) patched(patch map[string]json.RawMessage) (ListView, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return v, err
	}
	parts := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &parts); err != nil {
		return v, err
	}
	for k, p := range patch {
		parts[k] = p
	}
	if b, err = json.Marshal(parts); err != nil {
		return v, err
	}
	var out ListView
	if err := json.Unmarshal(b, &out); err != nil {
		return v, errBadList
	}
	return out, nil
}

func (l *listViews) save() error {
	b, err := json.MarshalIndent(l.m, "", "  ")
	if err != nil {
		return err
	}
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, l.path)
}

func (l *listViews) handleGet(w http.ResponseWriter, _ *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.load(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, l.m)
}

// handlePut changes parts of one list's layout, and leaves the rest as another window may have set it.
func (l *listViews) handlePut(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind  string                     `json:"kind"`
		Patch map[string]json.RawMessage `json:"patch"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if in.Kind == "" || len(in.Kind) > 400 {
		http.Error(w, "kind is missing or too long", http.StatusBadRequest)
		return
	}
	if err := l.change(in.Kind, in.Patch); err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, errTooManyLists) {
			code = http.StatusConflict
		} else if errors.Is(err, errBadList) {
			code = http.StatusBadRequest
		}
		http.Error(w, err.Error(), code)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func newListViews(dir string) *listViews { return &listViews{path: filepath.Join(dir, "lists.json")} }
