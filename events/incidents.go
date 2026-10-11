package events

import (
	"database/sql"
	"slices"
	"time"

	"github.com/shengyuan-lu/fieldmedic/llm"
)

type Status string

const (
	StatusOpen      Status = "open"
	StatusRepaired  Status = "repaired"
	StatusEscalated Status = "escalated"
	StatusResolved  Status = "resolved" // cleared without FieldMedic's fix
	StatusClosed    Status = "closed"   // FieldMedic restarted before it finished
)

type Incident struct {
	ID        int       `json:"id"`
	Check     string    `json:"check"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Status    Status    `json:"status"`
	Diagnosis string    `json:"diagnosis"`
	Command   string    `json:"command,omitempty"` // the last command FieldMedic ran
	Seconds   *float64  `json:"seconds,omitempty"` // time to repair
	Attempts  int       `json:"attempts"`
	Rejected  int       `json:"rejected"` // commands the safety check blocked
	Reviews   int       `json:"reviews"`  // fast-model decisions sent for a second opinion
	Tokens    int       `json:"tokens"`
	Version   string    `json:"version,omitempty"` // of the agent that handled it

	unfinished bool // open, or escalated and not yet back under its limit
}

// Incidents returns incidents newest first, limit at a time from offset.
func (s *Store) Incidents(limit, offset int) ([]Incident, error) {
	rows, err := s.db.Query(`
SELECT incident, MIN(time), MAX(time),
	COALESCE(MAX(CASE WHEN kind = 'detect' THEN json_extract(data, '$.check') END), ''),
	MAX(CASE WHEN kind = 'verify' THEN id END), MAX(CASE WHEN kind = 'escalate' THEN id END),
	MAX(CASE WHEN kind = 'operator' AND json_extract(data, '$.action') = 'retry' THEN id END),
	MAX(CASE WHEN kind = 'resolve' THEN id END),
	MAX(CASE WHEN kind = 'resolve' AND json_extract(data, '$.restart') THEN id END),
	MAX(CASE WHEN kind = 'verify' THEN json_extract(data, '$.seconds') END),
	SUM(kind = 'propose'), SUM(kind = 'reject'), SUM(kind = 'review'),
	COALESCE(MAX(CASE WHEN kind = 'detect' THEN json_extract(data, '$.version') END), ''),
	SUM(COALESCE(json_extract(data, '$.input_tokens'), 0) + COALESCE(json_extract(data, '$.output_tokens'), 0)),
	COALESCE((SELECT summary FROM events p WHERE p.incident = e.incident AND p.kind = 'propose' ORDER BY p.id DESC LIMIT 1), ''),
	COALESCE((SELECT json_extract(data, '$.command') FROM events x WHERE x.incident = e.incident AND x.kind = 'execute' ORDER BY x.id DESC LIMIT 1), '')
FROM events e
WHERE incident IS NOT NULL
GROUP BY incident
ORDER BY incident DESC
LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Incident{}
	for rows.Next() {
		var inc Incident
		var start, end string
		var verified, escalated, retried, resolved, closed sql.NullInt64 // latest event IDs
		var secs sql.NullFloat64
		if err := rows.Scan(&inc.ID, &start, &end, &inc.Check, &verified, &escalated, &retried, &resolved, &closed, &secs,
			&inc.Attempts, &inc.Rejected, &inc.Reviews, &inc.Version, &inc.Tokens, &inc.Diagnosis, &inc.Command); err != nil {
			return nil, err
		}
		if inc.Start, err = time.Parse(time.RFC3339Nano, start); err != nil {
			return nil, err
		}
		if inc.End, err = time.Parse(time.RFC3339Nano, end); err != nil {
			return nil, err
		}
		inc.Status = status(verified.Int64, escalated.Int64, retried.Int64, resolved.Int64, closed.Int64)
		inc.unfinished = inc.Status == StatusOpen || inc.Status == StatusEscalated && resolved.Int64 < escalated.Int64
		if secs.Valid {
			inc.Seconds = &secs.Float64
		}
		out = append(out, inc)
	}
	return out, rows.Err()
}

// Unfinished returns the incidents still open or awaiting a person. Only the agent
// that opened them can finish them, so after a restart nothing else will.
func (s *Store) Unfinished() ([]Incident, error) {
	all, err := s.Incidents(-1, 0)
	return slices.DeleteFunc(all, func(i Incident) bool { return !i.unfinished }), err
}

// status decides as the dashboard does (web/static/incidents.js): the latest of a
// fix, an escalation and an operator's retry wins, and clearing on its own counts
// only after the latest of them, unless a restart closed it. Arguments are event
// IDs, 0 for none.
func status(verified, escalated, retried, resolved, closed int64) Status {
	last := max(verified, escalated, retried)
	switch {
	case last > 0 && last == verified:
		return StatusRepaired
	case last > 0 && last == escalated:
		return StatusEscalated
	case resolved > last && resolved == closed:
		return StatusClosed
	case resolved > last:
		return StatusResolved
	}
	return StatusOpen
}

type Stats struct {
	Incidents     int      `json:"incidents"`
	Repaired      int      `json:"repaired"`
	Escalated     int      `json:"escalated"`
	Resolved      int      `json:"resolved"`
	Closed        int      `json:"closed"` // by a restart
	Open          int      `json:"open"`
	Rejected      int      `json:"rejected"`  // commands the safety check blocked
	Decisions     int      `json:"decisions"` // repairs proposed or escalations chosen by the model
	Reviews       int      `json:"reviews"`
	Tokens        int      `json:"tokens"`
	Cost          *float64 `json:"cost,omitempty"` // dollars at paid-tier prices; nil if a model has none
	MedianSeconds *float64 `json:"median_seconds,omitempty"`
}

// Stats summarizes the incidents in the store: every one, or with version set,
// only those that agent version handled, so a change can be measured on its own.
func (s *Store) Stats(version string) (Stats, error) {
	var st Stats
	all, err := s.Incidents(-1, 0) // SQLite: a negative limit means none
	if err != nil {
		return st, err
	}
	var times []float64
	for _, inc := range all {
		if version != "" && inc.Version != version {
			continue
		}
		st.Incidents++
		st.Rejected += inc.Rejected
		st.Decisions += inc.Attempts
		st.Reviews += inc.Reviews
		st.Tokens += inc.Tokens
		switch inc.Status {
		case StatusRepaired:
			st.Repaired++
			if inc.Seconds != nil {
				times = append(times, *inc.Seconds)
			}
		case StatusEscalated:
			st.Escalated++
		case StatusResolved:
			st.Resolved++
		case StatusClosed:
			st.Closed++
		case StatusOpen:
			st.Open++
		}
	}
	if len(times) > 0 {
		slices.Sort(times)
		st.MedianSeconds = &times[len(times)/2]
	}
	usage, err := s.usage(version)
	if err != nil {
		return st, err
	}
	if c, ok := llm.Cost(usage); ok {
		st.Cost = &c
	}
	return st, nil
}

// usage is the tokens each model spent on incidents, of one agent version if set.
func (s *Store) usage(version string) (map[string]llm.Usage, error) {
	rows, err := s.db.Query(`
SELECT json_extract(data, '$.model'), SUM(COALESCE(json_extract(data, '$.input_tokens'), 0)), SUM(COALESCE(json_extract(data, '$.output_tokens'), 0))
FROM events
WHERE json_extract(data, '$.model') IS NOT NULL AND (?1 = '' OR incident IN (
	SELECT incident FROM events WHERE kind = 'detect' AND json_extract(data, '$.version') = ?1))
GROUP BY 1`, version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]llm.Usage{}
	for rows.Next() {
		var m string
		var u llm.Usage
		if err := rows.Scan(&m, &u.Input, &u.Output); err != nil {
			return nil, err
		}
		out[m] = u
	}
	return out, rows.Err()
}
