package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

type Settings struct {
	Kubeconfig        string   `json:"kubeconfig"`
	ExcludedContexts  []string `json:"excludedContexts"`
	IgnoredNamespaces []string `json:"ignoredNamespaces"`
	MutedKeys         []string `json:"mutedKeys"`
	// MutedUntil is when a mute ends by itself, per key in MutedKeys. Without one it is for good.
	MutedUntil map[string]time.Time `json:"mutedUntil,omitempty"`
	// MutedNotes is why an alert was muted, per key in MutedKeys, when the user said so.
	MutedNotes    map[string]string `json:"mutedNotes,omitempty"`
	HistorySize   int               `json:"historySize"`
	SnoozeHours   int               `json:"snoozeHours"`
	NudgeLevel    string            `json:"nudgeLevel"`
	ShowBubble    bool              `json:"showBubble"`
	ShowCharacter bool              `json:"showCharacter"`
	// UsageHistory records node/pod CPU and memory locally (SQLite) for graphs and cost optimization.
	UsageHistory       bool `json:"usageHistory"`
	UsageRetentionDays int  `json:"usageRetentionDays"`
	// ClusterTags are the user's own labels per kubeconfig context ("prod", "eastus"…), used to
	// filter and to group clusters for cost optimization. Kept here, never in the kubeconfig.
	ClusterTags map[string][]string `json:"clusterTags"`
	// usageHistorySet distinguishes "turned off" from "settings file older than the feature".
	UsageHistorySet bool `json:"usageHistorySet,omitempty"`
	// usageRetention14 marks settings past the move of the default retention from 7 to 14 days.
	UsageRetention14 bool `json:"usageRetention14,omitempty"`
	// Beta lists the beta features the user turned on (e.g. "cost"); everything else stays hidden.
	Beta []string `json:"beta"`
	// DoctorEvery is how often the Doctor checks every cluster on its own: "off", "3h", "6h",
	// "12h" or "24h".
	DoctorEvery string `json:"doctorEvery"`
	// MutedOOMs marks workloads whose OOM kills are known and expected, keyed
	// "cluster|namespace|Kind/name", with when they were muted: only kills after that count.
	MutedOOMs map[string]time.Time `json:"mutedOoms,omitempty"`
	// DoctorAcks are Doctor findings the user is leaving as they are on purpose (an unused claim
	// kept so a workload can scale back up fast): ignored for good, or snoozed for some days.
	// Keyed by DoctorAckKey. Changed from the Doctor, not by saving the Settings page.
	DoctorAcks map[string]DoctorAck `json:"doctorAcks,omitempty"`
	// Contexts is what k8s-buddy remembers about each kubeconfig context it has seen: which
	// cluster it leads to and since when it is missing from the kubeconfig. Kept by k8s-buddy
	// itself, not by saving the Settings page. See contexts.go.
	Contexts map[string]ContextRecord `json:"contexts,omitempty"`
	// UpdateCheck is "on" (default) to ask GitHub once an hour whether a newer release is out, or "off".
	UpdateCheck string `json:"updateCheck"`
	// AppSwitcher is where the app shows on macOS: "menubar" (default: the menu bar only),
	// "open" (also in the Dock and Cmd-Tab while the overview window is open) or "always".
	AppSwitcher string `json:"appSwitcher"`
	// BuddySize is how big the floating buddy is: "large" (default), "medium" or "small".
	BuddySize string `json:"buddySize"`
	// DisplaySize zooms the whole app (overview, panel, drawers; not the buddy), in percent: one of
	// DisplaySizes (0 = 100).
	DisplaySize int `json:"displaySize,omitempty"`
	// MCP is the optional local MCP server that lets AI tools read what k8s-buddy knows.
	MCP MCP `json:"mcp"`
	// LogCollection keeps the logs of chosen namespaces on this computer. Off unless turned on.
	LogCollection LogCollection `json:"logCollection"`
}

// LogCollection configures local log collection: k8s-buddy follows the logs of every pod in the
// chosen namespaces and keeps them in a local file for RetentionDays.
type LogCollection struct {
	Enabled       bool `json:"enabled"`
	RetentionDays int  `json:"retentionDays"`
	// Namespaces lists the namespaces to collect, per cluster (kubeconfig context).
	Namespaces map[string][]string `json:"namespaces"`
}

const (
	DefaultLogRetentionDays = 7
	MaxLogRetentionDays     = 90
	MaxLogNamespaces        = 50 // per cluster
)

var nsName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// ValidNamespace reports whether n is a Kubernetes namespace name.
func ValidNamespace(n string) bool { return len(n) <= 63 && nsName.MatchString(n) }

// Validate reports the first problem with log collection settings as a sentence for the user.
func (l LogCollection) Validate() error {
	if l.RetentionDays != 0 && (l.RetentionDays < 1 || l.RetentionDays > MaxLogRetentionDays) {
		return fmt.Errorf("Logs can be kept from 1 to %d days.", MaxLogRetentionDays)
	}
	for cluster, nss := range l.Namespaces {
		if len(nss) > MaxLogNamespaces {
			return fmt.Errorf("Collect logs from at most %d namespaces per cluster (%s has %d).", MaxLogNamespaces, cluster, len(nss))
		}
		for _, n := range nss {
			if !ValidNamespace(n) {
				return fmt.Errorf("%q isn't a namespace name (cluster %s): lowercase letters, digits and dashes.", n, cluster)
			}
		}
	}
	return nil
}

// CollectFrom is the namespaces to collect logs from in a cluster; nil when collection is off.
func (s Settings) CollectFrom(cluster string) []string {
	if !s.LogCollection.Enabled || s.IsExcluded(cluster) {
		return nil
	}
	return s.LogCollection.Namespaces[cluster]
}

// MCP configures the local MCP server. It's off unless turned on in Settings, listens on
// 127.0.0.1 only, and every request must carry Key in its Authorization header.
type MCP struct {
	Enabled bool   `json:"enabled"`
	Port    int    `json:"port"`
	Key     string `json:"key"`
	// Pairs are the apps paired with k8s-buddy (see pairing on the MCP server): each has its own
	// key, accepted like Key. Changing Key leaves them paired; Unpair in Settings removes one.
	Pairs []MCPPair `json:"pairs,omitempty"`
}

// MCPPair is one paired app. Only a hash of its key is kept: the key itself is handed to the app
// once, when it pairs.
type MCPPair struct {
	ID       string    `json:"id"`
	App      string    `json:"app"`
	KeyHash  string    `json:"keyHash"` // hex SHA-256 of the app's key
	PairedAt time.Time `json:"pairedAt"`
	LastUsed time.Time `json:"lastUsed,omitempty"`
}

const (
	DefaultMCPPort = 7411
	MinMCPKey      = 16 // characters
	MaxMCPKey      = 256
)

// ValidMCPKey reports whether k can be the MCP key: long enough to not be guessable, and plain
// visible characters without spaces (it travels as the last word of an HTTP header).
func ValidMCPKey(k string) bool {
	if len(k) < MinMCPKey || len(k) > MaxMCPKey {
		return false
	}
	for _, r := range k {
		if r <= ' ' || r > '~' {
			return false
		}
	}
	return true
}

// NewMCPKey makes a random key.
func NewMCPKey() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // no randomness: nothing safe to do
	}
	return hex.EncodeToString(b[:])
}

// DisplaySizes are the choices for Settings → Appearance → Display size, in percent.
var DisplaySizes = []int{67, 75, 80, 90, 100, 110, 125, 150, 175, 200}

// BuddyScales is the floating buddy's size for each BuddySize, as a share of its full size.
var BuddyScales = map[string]float64{"large": 1, "medium": 0.75, "small": 0.5}

func Defaults() Settings {
	return Settings{
		HistorySize:        1000,
		SnoozeHours:        4,
		NudgeLevel:         "notice",
		ShowBubble:         true,
		ShowCharacter:      true,
		UsageHistory:       true,
		UsageRetentionDays: 14,
		UsageHistorySet:    true,
		UsageRetention14:   true,
		DoctorEvery:        "6h",
		UpdateCheck:        "on",
		BuddySize:          "large",
	}
}

func (s Settings) IsExcluded(context string) bool {
	return slices.Contains(s.ExcludedContexts, context)
}

func (s *Settings) normalize() {
	d := Defaults()
	// "~/.kube/config" or "$HOME/…" as typed: everything that reads the kubeconfig gets the real path.
	s.Kubeconfig = ExpandPath(s.Kubeconfig)
	if s.HistorySize <= 0 {
		s.HistorySize = d.HistorySize
	}
	if s.SnoozeHours <= 0 {
		s.SnoozeHours = d.SnoozeHours
	}
	if !s.UsageHistorySet { // settings saved before usage history existed: on by default
		s.UsageHistory, s.UsageHistorySet = true, true
	}
	if s.UsageRetentionDays <= 0 {
		s.UsageRetentionDays = d.UsageRetentionDays
	}
	if !s.UsageRetention14 { // the default was 7 days: settings still on it move to the new 14
		if s.UsageRetentionDays == 7 {
			s.UsageRetentionDays = d.UsageRetentionDays
		}
		s.UsageRetention14 = true
	}
	s.UsageRetentionDays = min(s.UsageRetentionDays, 365)
	switch s.NudgeLevel {
	case "info", "notice", "warning", "critical":
	default:
		s.NudgeLevel = d.NudgeLevel
	}
	s.ClusterTags = normalizeTags(s.ClusterTags)
	for k := range s.MutedOOMs {
		if len(s.MutedOOMs) <= maxOOMMutes {
			break
		}
		delete(s.MutedOOMs, k)
	}
	s.endMutes(time.Now())
	s.DoctorAcks = normalizeDoctorAcks(s.DoctorAcks, time.Now())
	s.Contexts = normalizeContexts(s.Contexts)
	if s.MCP.Port < 1024 || s.MCP.Port > 65535 {
		s.MCP.Port = DefaultMCPPort
	}
	// Never run without a proper key: one that's missing or weak (a hand-edited file) is replaced.
	if s.MCP.Enabled && !ValidMCPKey(s.MCP.Key) {
		s.MCP.Key = NewMCPKey()
	}
	l := &s.LogCollection
	if l.RetentionDays <= 0 {
		l.RetentionDays = DefaultLogRetentionDays
	}
	l.RetentionDays = min(l.RetentionDays, MaxLogRetentionDays)
	nss := map[string][]string{}
	for cluster, list := range l.Namespaces {
		var clean []string
		for _, n := range list {
			if n = strings.TrimSpace(n); ValidNamespace(n) {
				clean = append(clean, n)
			}
		}
		slices.Sort(clean)
		clean = slices.Compact(clean)
		if cluster != "" && len(clean) > 0 {
			nss[cluster] = clean[:min(len(clean), MaxLogNamespaces)]
		}
	}
	l.Namespaces = nss
	if _, ok := BuddyScales[s.BuddySize]; !ok {
		s.BuddySize = "large"
	}
	if s.DisplaySize == 100 || !slices.Contains(DisplaySizes, s.DisplaySize) {
		s.DisplaySize = 0
	}
	if s.AppSwitcher != "open" && s.AppSwitcher != "always" {
		s.AppSwitcher = "menubar"
	}
	if s.UpdateCheck != "off" {
		s.UpdateCheck = "on"
	}
	if s.DoctorInterval() == 0 && s.DoctorEvery != "off" {
		s.DoctorEvery = d.DoctorEvery
	}
	s.Beta = slices.DeleteFunc(slices.Clone(s.Beta), func(b string) bool { return !slices.Contains(BetaFeatures, b) })
	for _, l := range []*[]string{&s.ExcludedContexts, &s.IgnoredNamespaces, &s.MutedKeys, &s.Beta} {
		if *l == nil {
			*l = []string{}
		}
		slices.Sort(*l)
		*l = slices.Compact(*l)
	}
}

type Store struct {
	dir  string
	mu   sync.RWMutex
	s    Settings
	subs []func(Settings)
}

func Dir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "k8s-buddy"), nil
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// MkdirAll leaves an existing directory's mode alone; history and the API token live here.
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	st := &Store{dir: dir, s: Defaults()}
	b, err := os.ReadFile(st.path())
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		st.s.UsageRetention14 = false // only files saved after the 14-day default carry it
		if err := json.Unmarshal(b, &st.s); err != nil {
			return nil, err
		}
	}
	st.s.normalize()
	return st, nil
}

func (st *Store) Dir() string  { return st.dir }
func (st *Store) path() string { return filepath.Join(st.dir, "settings.json") }

func (st *Store) Get() Settings {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.s.clone()
}

func (s Settings) clone() Settings {
	s.ExcludedContexts = slices.Clone(s.ExcludedContexts)
	s.IgnoredNamespaces = slices.Clone(s.IgnoredNamespaces)
	s.MutedKeys = slices.Clone(s.MutedKeys)
	s.MutedUntil = maps.Clone(s.MutedUntil)
	s.MutedNotes = maps.Clone(s.MutedNotes)
	s.MutedOOMs = maps.Clone(s.MutedOOMs)
	s.DoctorAcks = maps.Clone(s.DoctorAcks)
	s.Contexts = cloneContexts(s.Contexts)
	if s.ClusterTags != nil {
		tags := make(map[string][]string, len(s.ClusterTags))
		for k, v := range s.ClusterTags {
			tags[k] = slices.Clone(v)
		}
		s.ClusterTags = tags
	}
	if s.LogCollection.Namespaces != nil {
		ns := make(map[string][]string, len(s.LogCollection.Namespaces))
		for k, v := range s.LogCollection.Namespaces {
			ns[k] = slices.Clone(v)
		}
		s.LogCollection.Namespaces = ns
	}
	return s
}

func (st *Store) OnChange(fn func(Settings)) {
	st.mu.Lock()
	st.subs = append(st.subs, fn)
	st.mu.Unlock()
}

func (st *Store) Update(fn func(*Settings)) error {
	st.mu.Lock()
	next := st.s.clone()
	fn(&next)
	next.normalize()
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		st.mu.Unlock()
		return err
	}
	tmp := st.path() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		st.mu.Unlock()
		return err
	}
	if err := os.Rename(tmp, st.path()); err != nil {
		st.mu.Unlock()
		return err
	}
	st.s = next
	subs := slices.Clone(st.subs)
	st.mu.Unlock()
	for _, fn := range subs {
		fn(next)
	}
	return nil
}

var tagChars = regexp.MustCompile(`[^a-z0-9._:-]+`)

// normalizeTags lowercases tags, keeps a safe character set, drops empties and duplicates.
func normalizeTags(in map[string][]string) map[string][]string {
	out := map[string][]string{}
	for cluster, tags := range in {
		var clean []string
		for _, t := range tags {
			t = strings.Trim(tagChars.ReplaceAllString(strings.ToLower(strings.TrimSpace(t)), "-"), "-")
			if t != "" && len(t) <= 40 {
				clean = append(clean, t)
			}
		}
		slices.Sort(clean)
		clean = slices.Compact(clean)
		if len(clean) > 0 && cluster != "" {
			out[cluster] = clean[:min(len(clean), 20)]
		}
	}
	return out
}

// OOMMuteKey is the MutedOOMs key of a workload, or false when a part is empty or odd.
func OOMMuteKey(cluster, namespace, kind, workload string) (string, bool) {
	for _, p := range []string{cluster, namespace, kind, workload} {
		if p == "" || len(p) > 253 || strings.ContainsAny(p, "|/\n") {
			return "", false
		}
	}
	return cluster + "|" + namespace + "|" + kind + "/" + workload, true
}

// maxOOMMutes caps how many workloads can have their OOM kills muted.
const maxOOMMutes = 2000

// BetaFeatures are the features that are off until turned on in Settings → Beta features.
var BetaFeatures = []string{"cost"}

func (s Settings) BetaOn(feature string) bool { return slices.Contains(s.Beta, feature) }

// DoctorInterval is how often the Doctor runs on its own; 0 when that's turned off.
func (s Settings) DoctorInterval() time.Duration {
	switch s.DoctorEvery {
	case "3h":
		return 3 * time.Hour
	case "6h":
		return 6 * time.Hour
	case "12h":
		return 12 * time.Hour
	case "24h":
		return 24 * time.Hour
	}
	return 0
}

// MaxMuteNote is the longest reason kept with a mute, in characters.
const MaxMuteNote = 500

// MaxMuteDays is the longest an alert can be muted for, other than for good.
const MaxMuteDays = 365

// Mute mutes an alert until then, or for good when until is zero, with an optional note saying why.
// It replaces an earlier mute.
func (s *Settings) Mute(key string, until time.Time, note string) {
	if !slices.Contains(s.MutedKeys, key) {
		s.MutedKeys = append(s.MutedKeys, key)
	}
	delete(s.MutedUntil, key)
	if !until.IsZero() {
		if s.MutedUntil == nil {
			s.MutedUntil = map[string]time.Time{}
		}
		s.MutedUntil[key] = until
	}
	delete(s.MutedNotes, key)
	if note = clip(strings.TrimSpace(note), MaxMuteNote); note != "" {
		if s.MutedNotes == nil {
			s.MutedNotes = map[string]string{}
		}
		s.MutedNotes[key] = note
	}
}

// Unmute shows an alert again.
func (s *Settings) Unmute(key string) {
	s.MutedKeys = slices.DeleteFunc(s.MutedKeys, func(k string) bool { return k == key })
	delete(s.MutedUntil, key)
	delete(s.MutedNotes, key)
}

// MuteEnded reports whether a mute has run out but is still in the settings.
func (s Settings) MuteEnded(now time.Time) bool {
	for _, t := range s.MutedUntil {
		if !now.Before(t) {
			return true
		}
	}
	return false
}

// endMutes drops the mutes that ran out, and end times and notes of alerts that aren't muted any more.
func (s *Settings) endMutes(now time.Time) {
	s.MutedKeys = slices.DeleteFunc(slices.Clone(s.MutedKeys), func(k string) bool {
		t, ok := s.MutedUntil[k]
		return ok && !now.Before(t)
	})
	maps.DeleteFunc(s.MutedUntil, func(k string, _ time.Time) bool { return !slices.Contains(s.MutedKeys, k) })
	maps.DeleteFunc(s.MutedNotes, func(k, _ string) bool { return !slices.Contains(s.MutedKeys, k) })
}

// DoctorAck is a Doctor finding the user acknowledged. Until is zero when it's ignored for good;
// otherwise the finding is snoozed and comes back at Until.
type DoctorAck struct {
	Cluster   string `json:"cluster"`
	Check     string `json:"check"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	// Message is what the finding said when it was acknowledged, shown while the latest checkup
	// doesn't find it (the object is gone or fixed).
	Message string    `json:"message,omitempty"`
	Note    string    `json:"note,omitempty"`
	By      string    `json:"by,omitempty"` // the computer's user name, when known
	At      time.Time `json:"at"`
	Until   time.Time `json:"until,omitzero"`
}

// Active reports whether the acknowledgement still hides its finding at now.
func (a DoctorAck) Active(now time.Time) bool { return a.Until.IsZero() || now.Before(a.Until) }

// Key is the DoctorAckKey of the finding a was made for.
func (a DoctorAck) Key() string {
	k, _ := DoctorAckKey(a.Cluster, a.Check, a.Kind, a.Namespace, a.Name)
	return k
}

const (
	// MaxDoctorAcks caps how many Doctor findings can be acknowledged at once.
	MaxDoctorAcks = 2000
	// MaxDoctorAckNote is the longest note kept with an acknowledgement, in characters.
	MaxDoctorAckNote = 500
	// MaxDoctorSnoozeDays is the longest a Doctor finding can be snoozed.
	MaxDoctorSnoozeDays = 365
)

// DoctorAckKey is what identifies a Doctor finding across checkups and restarts: the cluster, the
// check and the object. A different check on the same object is a different finding. False when
// a part is empty (only the namespace may be) or odd.
func DoctorAckKey(cluster, check, kind, namespace, name string) (string, bool) {
	for i, p := range []string{cluster, check, kind, namespace, name} {
		if (p == "" && i != 3) || len(p) > 253 || strings.ContainsAny(p, "|\n\r") {
			return "", false
		}
	}
	return strings.Join([]string{cluster, check, kind, namespace, name}, "|"), true
}

// normalizeDoctorAcks drops snoozes that ended, entries with a key that doesn't match their
// finding, trims notes, and keeps the newest MaxDoctorAcks.
func normalizeDoctorAcks(in map[string]DoctorAck, now time.Time) map[string]DoctorAck {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]DoctorAck, len(in))
	for k, a := range in {
		if !a.Active(now) || a.Key() != k {
			continue
		}
		a.Note = clip(strings.TrimSpace(a.Note), MaxDoctorAckNote)
		a.Message = clip(a.Message, 1000)
		a.By = clip(a.By, 100)
		out[k] = a
	}
	if over := len(out) - MaxDoctorAcks; over > 0 {
		keys := slices.SortedFunc(maps.Keys(out), func(x, y string) int { return out[x].At.Compare(out[y].At) })
		for _, k := range keys[:over] {
			delete(out, k)
		}
	}
	return out
}

// clip shortens s to at most n characters.
func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
