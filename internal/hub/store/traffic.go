package store

import (
	"fmt"
	"strings"
	"time"
)

// TrafficSample is bytes counted in one UTC hour (migration 7). Rows of
// the same hour, kind, user, node and detail add up.
type TrafficSample struct {
	Hour time.Time // the start of the hour (UTC)
	// Kind: grpc (the fleet API), relay (the embedded relay), http (the
	// panel, its API, downloads), p2p (reported by nodes: direct paths)
	Kind string
	// User is the Longarm user the bytes are attributed to, fixed when
	// written: a worker's owner, a client's user, a panel login's tenant
	// ("" = a shared worker, or nobody signed in).
	User     string
	NodeID   string
	Node     string
	Detail   string // grpc: the method; http: the kind of page (traffic.go)
	BytesIn  uint64 // to the hub
	BytesOut uint64 // from the hub: what egress costs
}

// AddTraffic adds samples to their hours' rows.
func (s *Store) AddTraffic(rows []TrafficSample) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range rows {
		if _, err := tx.Exec(`INSERT INTO traffic(hour,kind,user,node_id,node,detail,bytes_in,bytes_out) VALUES(?,?,?,?,?,?,?,?)
			ON CONFLICT(hour,kind,user,node_id,node,detail) DO UPDATE SET bytes_in = bytes_in + excluded.bytes_in, bytes_out = bytes_out + excluded.bytes_out`,
			r.Hour.UTC().Truncate(time.Hour).Unix(), r.Kind, r.User, r.NodeID, r.Node, r.Detail, int64(r.BytesIn), int64(r.BytesOut)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TrafficQuery selects and folds traffic rows.
type TrafficQuery struct {
	Since time.Time
	Until time.Time // zero: now
	// Step folds hours into buckets of this length, counted from the Unix
	// epoch (24h: UTC days); 0: everything in one bucket (Since).
	Step time.Duration
	// By are the columns rows keep apart: kind, user, node (with its ID),
	// detail; the others fold.
	By []string
	// User, if set, keeps only the rows attributed to this user.
	User string
	// AllUsers false and User "": nothing (a caller must say whose).
	AllUsers bool
}

// TrafficBy are the columns TrafficQuery.By may name.
var TrafficBy = []string{"kind", "user", "node", "detail"}

// Traffic returns q's rows, oldest bucket first, largest egress first in
// a bucket. Hour is the bucket's start; folded columns are "".
func (s *Store) Traffic(q TrafficQuery) ([]TrafficSample, error) {
	if q.User == "" && !q.AllUsers {
		return nil, nil
	}
	cols := map[string]bool{}
	for _, b := range q.By {
		switch b {
		case "kind", "user", "detail":
			cols[b] = true
		case "node":
			cols["node_id"], cols["node"] = true, true
		default:
			return nil, fmt.Errorf("traffic: unknown column %q (one of %s)", b, strings.Join(TrafficBy, ", "))
		}
	}
	bucket := "?"
	args := []any{q.Since.Unix()}
	if step := int64(q.Step / time.Second); step >= 3600 {
		bucket = fmt.Sprintf("(hour - hour %% %d)", step)
		args = args[:0]
	}
	sel := []string{bucket + " AS b"}
	group := []string{"b"}
	for _, c := range []string{"kind", "user", "node_id", "node", "detail"} {
		if cols[c] {
			sel = append(sel, c)
			group = append(group, c)
		} else {
			sel = append(sel, "''")
		}
	}
	until := q.Until
	if until.IsZero() {
		until = time.Now()
	}
	where := "hour >= ? AND hour < ?"
	args = append(args, q.Since.UTC().Truncate(time.Hour).Unix(), until.Unix())
	if q.User != "" {
		where += " AND user = ?"
		args = append(args, q.User)
	}
	query := "SELECT " + strings.Join(sel, ",") + ", SUM(bytes_in), SUM(bytes_out) FROM traffic WHERE " + where +
		" GROUP BY " + strings.Join(group, ",") + " ORDER BY b, SUM(bytes_out) DESC, SUM(bytes_in) DESC"
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrafficSample
	for rows.Next() {
		var r TrafficSample
		var b, in, o int64
		if err := rows.Scan(&b, &r.Kind, &r.User, &r.NodeID, &r.Node, &r.Detail, &in, &o); err != nil {
			return nil, err
		}
		r.Hour, r.BytesIn, r.BytesOut = time.Unix(b, 0).UTC(), uint64(in), uint64(o)
		out = append(out, r)
	}
	return out, rows.Err()
}

// PruneTraffic deletes the hours before t.
func (s *Store) PruneTraffic(t time.Time) error {
	_, err := s.db.Exec(`DELETE FROM traffic WHERE hour < ?`, t.Unix())
	return err
}
