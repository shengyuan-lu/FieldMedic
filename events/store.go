package events

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	_ "modernc.org/sqlite" // pure Go, so the binary stays static
)

const schema = `
CREATE TABLE IF NOT EXISTS events (
	id       INTEGER PRIMARY KEY,
	time     TEXT NOT NULL,
	kind     TEXT NOT NULL,
	summary  TEXT NOT NULL,
	data     TEXT NOT NULL DEFAULT '{}',
	incident INTEGER
);
CREATE INDEX IF NOT EXISTS events_incident ON events (incident);
CREATE INDEX IF NOT EXISTS events_time ON events (time);
`

// Store keeps every decision in SQLite, so history survives restarts.
type Store struct {
	db *sql.DB
}

func OpenStore(path string) (*Store, error) {
	// WAL lets the dashboard read while the agent writes; busy_timeout rides out
	// the brief locks that remain.
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite allows one writer; one connection avoids lock errors
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Append(e Event) error {
	data, err := json.Marshal(e.Data)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO events (id, time, kind, summary, data, incident) VALUES (?, ?, ?, ?, ?, ?)`,
		e.ID, e.Time.UTC().Format(time.RFC3339Nano), e.Kind, e.Summary, data, incidentOf(e))
	return err
}

// Recent returns the newest n events, oldest first.
func (s *Store) Recent(n int) ([]Event, error) {
	return s.query(`SELECT * FROM (SELECT id, time, kind, summary, data FROM events ORDER BY id DESC LIMIT ?) ORDER BY id`, n)
}

// Incident returns every event of one incident, oldest first.
func (s *Store) Incident(id int) ([]Event, error) {
	return s.query(`SELECT id, time, kind, summary, data FROM events WHERE incident = ? ORDER BY id`, id)
}

// Prune deletes events older than cutoff and reports how many went.
func (s *Store) Prune(cutoff time.Time) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM events WHERE time < ?`, cutoff.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Import copies events from a JSONL audit log (the format before this store)
// into an empty store, renumbering them. It reports how many it copied.
func (s *Store) Import(r io.Reader) (int, error) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&n); err != nil {
		return 0, err
	}
	if n > 0 {
		return 0, errors.New("store: import needs an empty store")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	dec := json.NewDecoder(r)
	for {
		var e Event
		if err := dec.Decode(&e); err == io.EOF {
			break
		} else if err != nil {
			return 0, fmt.Errorf("store: import line %d: %w", n+1, err)
		}
		if e.Kind == Observe { // older logs kept readings
			continue
		}
		n++
		data, _ := json.Marshal(e.Data)
		if _, err := tx.Exec(`INSERT INTO events (id, time, kind, summary, data, incident) VALUES (?, ?, ?, ?, ?, ?)`,
			n, e.Time.UTC().Format(time.RFC3339Nano), e.Kind, e.Summary, data, incidentOf(e)); err != nil {
			return 0, err
		}
	}
	return n, tx.Commit()
}

func (s *Store) query(q string, args ...any) ([]Event, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		var ts, data string
		if err := rows.Scan(&e.ID, &ts, &e.Kind, &e.Summary, &data); err != nil {
			return nil, err
		}
		if e.Time, err = time.Parse(time.RFC3339Nano, ts); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(data), &e.Data); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func incidentOf(e Event) any {
	switch id := e.Data[KeyIncident].(type) {
	case int:
		return id
	case float64:
		return int(id)
	}
	return nil
}
