package events

import (
	"database/sql"
	"slices"
	"time"
)

type Status string

const (
	StatusOpen      Status = "open"
	StatusRepaired  Status = "repaired"
	StatusEscalated Status = "escalated"
	StatusResolved  Status = "resolved" // cleared without FieldMedic's fix
)

type Incident struct {
	ID        int       `json:"id"`
	Check     string    `json:"check"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Status    Status    `json:"status"`
	Diagnosis string    `json:"diagnosis"`
	Seconds   *float64  `json:"seconds,omitempty"` // time to repair
	Attempts  int       `json:"attempts"`
	Rejected  int       `json:"rejected"` // commands the safety check blocked
	Tokens    int       `json:"tokens"`
	Version   string    `json:"version,omitempty"` // of the agent that handled it
}

// Incidents returns incidents newest first, limit at a time from offset.
func (s *Store) Incidents(limit, offset int) ([]Incident, error) {
	rows, err := s.db.Query(`
SELECT incident, MIN(time), MAX(time),
	COALESCE(MAX(CASE WHEN kind = 'detect' THEN json_extract(data, '$.check') END), ''),
	MAX(kind = 'verify'), MAX(kind = 'escalate'), MAX(kind = 'resolve'),
	MAX(CASE WHEN kind = 'verify' THEN json_extract(data, '$.seconds') END),
	SUM(kind = 'propose'), SUM(kind = 'reject'),
	COALESCE(MAX(CASE WHEN kind = 'detect' THEN json_extract(data, '$.version') END), ''),
	SUM(COALESCE(json_extract(data, '$.input_tokens'), 0) + COALESCE(json_extract(data, '$.output_tokens'), 0)),
	COALESCE((SELECT summary FROM events p WHERE p.incident = e.incident AND p.kind = 'propose' ORDER BY p.id DESC LIMIT 1), '')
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
		var verified, escalated, resolved bool
		var secs sql.NullFloat64
		if err := rows.Scan(&inc.ID, &start, &end, &inc.Check, &verified, &escalated, &resolved, &secs,
			&inc.Attempts, &inc.Rejected, &inc.Version, &inc.Tokens, &inc.Diagnosis); err != nil {
			return nil, err
		}
		if inc.Start, err = time.Parse(time.RFC3339Nano, start); err != nil {
			return nil, err
		}
		if inc.End, err = time.Parse(time.RFC3339Nano, end); err != nil {
			return nil, err
		}
		switch {
		case verified:
			inc.Status = StatusRepaired
		case escalated:
			inc.Status = StatusEscalated
		case resolved:
			inc.Status = StatusResolved
		default:
			inc.Status = StatusOpen
		}
		if secs.Valid {
			inc.Seconds = &secs.Float64
		}
		out = append(out, inc)
	}
	return out, rows.Err()
}

type Stats struct {
	Incidents     int      `json:"incidents"`
	Repaired      int      `json:"repaired"`
	Escalated     int      `json:"escalated"`
	Resolved      int      `json:"resolved"`
	Open          int      `json:"open"`
	Rejected      int      `json:"rejected"`  // commands the safety check blocked
	Decisions     int      `json:"decisions"` // repairs proposed or escalations chosen by the model
	Tokens        int      `json:"tokens"`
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
		case StatusOpen:
			st.Open++
		}
	}
	if len(times) > 0 {
		slices.Sort(times)
		st.MedianSeconds = &times[len(times)/2]
	}
	return st, nil
}
