// Package logstore keeps collected container logs in a local SQLite file. Nothing leaves the
// machine: the file is readable by the user only, and lines are deleted once older than the
// retention the user picked (or all at once with PruneAll).
//
// One row per line, indexed by time and by container, so a search is a time-bounded scan with a
// plain case-insensitive substring match. That is slower than a real log index on huge volumes
// but needs no extra process, and pruning is a range delete.
package logstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite, as for usage history
)

// MaxBytes caps the file: past it, the oldest lines go first, whatever the retention.
const MaxBytes = 2 << 30

// Line is one log line of one container.
type Line struct {
	Cluster   string    `json:"cluster"`
	Namespace string    `json:"namespace"`
	Pod       string    `json:"pod"`
	Container string    `json:"container"`
	Time      time.Time `json:"time"`
	Text      string    `json:"text"`
}

// Query selects lines. Empty fields match everything. Pod is a pod's name, or the start of pod
// names when it ends with "-" or "*" ("web-" for every pod of a workload web).
type Query struct {
	Cluster, Namespace, Pod, Container string
	Text                               string // case-insensitive substring (ASCII letters)
	Since, Until                       time.Time
	Limit                              int
}

// Stream is one container whose lines are stored.
type Stream struct {
	Cluster   string    `json:"cluster"`
	Namespace string    `json:"namespace"`
	Pod       string    `json:"pod"`
	Container string    `json:"container"`
	First     time.Time `json:"first"`
	Last      time.Time `json:"last"`
}

type Store struct {
	db   *sql.DB // the one writer
	rdb  *sql.DB // searches
	path string
	mu   sync.Mutex
	ids  map[streamKey]int64
	// cleared is when PruneAll last ran (unix nanos): older lines still on their way aren't stored.
	cleared atomic.Int64
}

type streamKey struct{ cluster, ns, pod, container string }

const (
	defaultLimit = 200
	maxLimit     = 5000
	deleteChunk  = 20000 // rows per delete, so searches aren't held up long
)

func Open(path string) (*Store, error) {
	// Created readable by the user only before SQLite opens it; logs can hold secrets.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=journal_size_limit(4194304)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var tables int
	_ = db.QueryRow(`SELECT COUNT(*) FROM sqlite_schema`).Scan(&tables)
	if tables == 0 {
		// Incremental vacuum gives pruned space back to the file system; it must be set before
		// the first table, outside WAL.
		for _, q := range []string{`PRAGMA journal_mode = DELETE`, `PRAGMA auto_vacuum = INCREMENTAL`, `VACUUM`, `PRAGMA journal_mode = WAL`} {
			if _, err := db.Exec(q); err != nil {
				db.Close()
				return nil, fmt.Errorf("collected logs: %s: %w", q, err)
			}
		}
	}
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS streams (
			id INTEGER PRIMARY KEY,
			cluster TEXT NOT NULL, ns TEXT NOT NULL, pod TEXT NOT NULL, container TEXT NOT NULL,
			UNIQUE (cluster, ns, pod, container));
		CREATE TABLE IF NOT EXISTS lines (stream INTEGER NOT NULL, ts INTEGER NOT NULL, text TEXT NOT NULL);
		CREATE INDEX IF NOT EXISTS lines_ts ON lines (ts);
		CREATE INDEX IF NOT EXISTS lines_stream ON lines (stream, ts);
		CREATE TABLE IF NOT EXISTS meta (k TEXT PRIMARY KEY, v INTEGER NOT NULL);`); err != nil {
		db.Close()
		return nil, fmt.Errorf("collected logs: %w", err)
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		_ = os.Chmod(p, 0o600)
	}
	// Searches read through connections of their own: in WAL mode they don't hold up writes.
	rdb, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		db.Close()
		return nil, err
	}
	rdb.SetMaxOpenConns(2)
	st := &Store{db: db, rdb: rdb, path: path, ids: map[streamKey]int64{}}
	var cleared int64
	_ = db.QueryRow(`SELECT v FROM meta WHERE k = 'cleared'`).Scan(&cleared)
	st.cleared.Store(cleared)
	return st, nil
}

func (s *Store) Close() error { return errors.Join(s.rdb.Close(), s.db.Close()) }

// Add stores lines in one transaction.
func (s *Store) Add(lines []Line) error {
	if len(lines) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // committed below on success
	ins, err := tx.Prepare(`INSERT INTO lines (stream, ts, text) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer ins.Close()
	added := map[streamKey]int64{}
	for _, l := range lines {
		if l.Time.UnixNano() < s.cleared.Load() {
			continue
		}
		k := streamKey{l.Cluster, l.Namespace, l.Pod, l.Container}
		id, ok := s.ids[k]
		if !ok {
			if err := tx.QueryRow(`INSERT INTO streams (cluster, ns, pod, container) VALUES (?, ?, ?, ?)
				ON CONFLICT (cluster, ns, pod, container) DO UPDATE SET pod = excluded.pod RETURNING id`,
				k.cluster, k.ns, k.pod, k.container).Scan(&id); err != nil {
				return err
			}
			added[k] = id
			s.ids[k] = id
		}
		if _, err := ins.Exec(id, l.Time.UnixNano(), l.Text); err != nil {
			for k := range added {
				delete(s.ids, k)
			}
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		for k := range added {
			delete(s.ids, k)
		}
		return err
	}
	return nil
}

// Last is the time of the newest stored line of a container; zero when there's none.
func (s *Store) Last(cluster, ns, pod, container string) (time.Time, error) {
	var ts sql.NullInt64
	err := s.db.QueryRow(`SELECT MAX(l.ts) FROM lines l JOIN streams s ON s.id = l.stream
		WHERE s.cluster = ? AND s.ns = ? AND s.pod = ? AND s.container = ?`, cluster, ns, pod, container).Scan(&ts)
	if err != nil || !ts.Valid {
		return time.Time{}, err
	}
	return time.Unix(0, ts.Int64), nil
}

// likeEscape makes s match literally inside a LIKE pattern with ESCAPE '\'.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// streamFilter is the WHERE clause (on streams aliased s) and its arguments for q.
func streamFilter(q Query) (string, []any) {
	where, args := []string{"1"}, []any{}
	for _, f := range []struct{ col, v string }{{"s.cluster", q.Cluster}, {"s.ns", q.Namespace}, {"s.container", q.Container}} {
		if f.v != "" {
			where = append(where, f.col+" = ?")
			args = append(args, f.v)
		}
	}
	switch prefix, star := strings.CutSuffix(q.Pod, "*"); {
	case star || strings.HasSuffix(q.Pod, "-"):
		where = append(where, `s.pod LIKE ? ESCAPE '\'`)
		args = append(args, likeEscape(prefix)+"%")
	case q.Pod != "":
		where = append(where, "s.pod = ?")
		args = append(args, q.Pod)
	}
	return strings.Join(where, " AND "), args
}

// Search returns the newest lines matching q, newest first, and whether older ones matched too.
func (s *Store) Search(ctx context.Context, q Query) ([]Line, bool, error) {
	if q.Limit <= 0 {
		q.Limit = defaultLimit
	}
	q.Limit = min(q.Limit, maxLimit)
	where, args := streamFilter(q)
	sqlq := `SELECT s.cluster, s.ns, s.pod, s.container, l.ts, l.text FROM lines l JOIN streams s ON s.id = l.stream WHERE ` + where
	if !q.Since.IsZero() {
		sqlq += ` AND l.ts >= ?`
		args = append(args, q.Since.UnixNano())
	}
	if !q.Until.IsZero() {
		sqlq += ` AND l.ts < ?`
		args = append(args, q.Until.UnixNano())
	}
	if q.Text != "" {
		sqlq += ` AND l.text LIKE ? ESCAPE '\'`
		args = append(args, "%"+likeEscape(q.Text)+"%")
	}
	sqlq += ` ORDER BY l.ts DESC LIMIT ?`
	args = append(args, q.Limit+1)
	rows, err := s.rdb.QueryContext(ctx, sqlq, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []Line{}
	for rows.Next() {
		var l Line
		var ts int64
		if err := rows.Scan(&l.Cluster, &l.Namespace, &l.Pod, &l.Container, &ts, &l.Text); err != nil {
			return nil, false, err
		}
		l.Time = time.Unix(0, ts)
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > q.Limit
	return out[:min(len(out), q.Limit)], more, nil
}

// Streams lists the containers with stored lines matching q's cluster, namespace, pod and
// container, most recently logging first.
func (s *Store) Streams(ctx context.Context, q Query) ([]Stream, error) {
	where, args := streamFilter(q)
	rows, err := s.rdb.QueryContext(ctx, `SELECT * FROM (SELECT s.cluster, s.ns, s.pod, s.container,
		(SELECT MIN(ts) FROM lines WHERE stream = s.id) AS first, (SELECT MAX(ts) FROM lines WHERE stream = s.id) AS last
		FROM streams s WHERE `+where+`) WHERE last IS NOT NULL ORDER BY last DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Stream{}
	for rows.Next() {
		var st Stream
		var first, last int64
		if err := rows.Scan(&st.Cluster, &st.Namespace, &st.Pod, &st.Container, &first, &last); err != nil {
			return nil, err
		}
		st.First, st.Last = time.Unix(0, first), time.Unix(0, last)
		out = append(out, st)
	}
	return out, rows.Err()
}

// Prune deletes lines older than the retention, then the oldest ones while the file is over
// MaxBytes, and gives the space back.
func (s *Store) Prune(now time.Time, retention time.Duration) error {
	return s.prune(now.Add(-retention).UnixNano(), MaxBytes)
}

func (s *Store) prune(cutoff int64, maxBytes int64) error {
	if err := s.deleteBefore(cutoff); err != nil {
		return err
	}
	for s.used() > maxBytes {
		// Drop the oldest tenth of what's left (by time span), then check again.
		var lo, hi sql.NullInt64
		if err := s.db.QueryRow(`SELECT MIN(ts), MAX(ts) FROM lines`).Scan(&lo, &hi); err != nil || !lo.Valid {
			break
		}
		if err := s.deleteBefore(lo.Int64 + max(1, (hi.Int64-lo.Int64)/10)); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`DELETE FROM streams WHERE NOT EXISTS (SELECT 1 FROM lines WHERE stream = streams.id)`); err != nil {
		return err
	}
	clear(s.ids)
	_, err := s.db.Exec(`PRAGMA incremental_vacuum`)
	return err
}

func (s *Store) deleteBefore(cutoff int64) error {
	for {
		s.mu.Lock()
		r, err := s.db.Exec(`DELETE FROM lines WHERE rowid IN (SELECT rowid FROM lines WHERE ts < ? LIMIT ?)`, cutoff, deleteChunk)
		s.mu.Unlock()
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n < deleteChunk {
			return nil
		}
	}
}

// PruneAll deletes every collected line and rewrites the file, so nothing is left in free pages.
func (s *Store) PruneAll() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.ids)
	now := time.Now().UnixNano()
	if _, err := s.db.Exec(`INSERT INTO meta (k, v) VALUES ('cleared', ?) ON CONFLICT (k) DO UPDATE SET v = excluded.v`, now); err != nil {
		return err
	}
	s.cleared.Store(now)
	for _, q := range []string{`DELETE FROM lines`, `DELETE FROM streams`, `VACUUM`, `PRAGMA wal_checkpoint(TRUNCATE)`} {
		if _, err := s.db.Exec(q); err != nil {
			return errors.Join(fmt.Errorf("collected logs: %s", q), err)
		}
	}
	return nil
}

// ClearedAt is when PruneAll last ran (zero if never): lines from before it aren't collected again.
func (s *Store) ClearedAt() time.Time {
	if v := s.cleared.Load(); v > 0 {
		return time.Unix(0, v)
	}
	return time.Time{}
}

// used is the bytes the data takes (the file less its free pages).
func (s *Store) used() int64 {
	var pages, free, size int64
	_ = s.db.QueryRow(`SELECT page_count, freelist_count, page_size FROM pragma_page_count(), pragma_freelist_count(), pragma_page_size()`).Scan(&pages, &free, &size)
	return (pages - free) * size
}

// Stats is what Settings shows: the file's size and the oldest line's time (zero when empty).
func (s *Store) Stats() (bytes int64, oldest time.Time, err error) {
	var pages, size int64
	var o sql.NullInt64
	err = s.db.QueryRow(`SELECT page_count, page_size, (SELECT MIN(ts) FROM lines) FROM pragma_page_count(), pragma_page_size()`).Scan(&pages, &size, &o)
	if o.Valid {
		oldest = time.Unix(0, o.Int64)
	}
	return pages * size, oldest, err
}

// RenameCluster moves the collected logs of cluster from to cluster to: the same cluster, now
// under another kubeconfig context name. A stream to already has keeps its own lines, and from's
// copy is left to age out.
func (s *Store) RenameCluster(from, to string) error {
	if from == to {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`UPDATE OR IGNORE streams SET cluster = ? WHERE cluster = ?`, to, from); err != nil {
		return err
	}
	for k := range s.ids {
		if k.cluster == from {
			delete(s.ids, k)
		}
	}
	return nil
}
