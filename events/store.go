package events

import (
	"database/sql"
	"encoding/json"
	"fmt"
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

// LastIncident returns the highest incident number stored, so a restarted agent
// continues the numbering however long ago that incident was.
func (s *Store) LastIncident() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COALESCE(MAX(incident), 0) FROM events`).Scan(&n)
	return n, err
}

// Prune deletes events older than cutoff, keeping every event of an incident
// that was still going then, gives the space back to the disk, and reports how
// many events went.
func (s *Store) Prune(cutoff time.Time) (int64, error) {
	res, err := s.db.Exec(`
DELETE FROM events WHERE time < ?1 AND (incident IS NULL OR incident IN (
	SELECT incident FROM events WHERE incident IS NOT NULL GROUP BY incident
	HAVING MAX(time) < ?1 AND incident < (SELECT MAX(incident) FROM events)))`, // the last one numbers the next
		cutoff.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return n, err
	}
	// Deleted rows only free pages inside the file; VACUUM shrinks it, and the
	// checkpoint empties the write-ahead log it fills.
	if _, err := s.db.Exec(`VACUUM`); err != nil {
		return n, err
	}
	_, err = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return n, err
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
