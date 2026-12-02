package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dawksh/supertree/internal/command"
)

type Document struct {
	ID       string
	Revision int64
	Data     json.RawMessage
}

// Document uses the existing (kind,id) primary key; callers need not load
// historical private payloads to inspect one active operation.
func (s *Store) Document(ctx context.Context, kind, id string) (Document, bool, error) {
	var d Document
	var data string
	err := s.documentQuery.QueryRowContext(ctx, kind, id).Scan(&d.ID, &d.Revision, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return d, false, nil
	}
	d.Data = json.RawMessage(data)
	return d, err == nil, err
}

// DocumentsByID reads only the requested documents through their (kind,id)
// primary key. Results follow the requested order, omitting missing IDs. The
// bound covers the largest native host inventory without loading old launches.
func (s *Store) DocumentsByID(ctx context.Context, kind string, ids []string) ([]Document, error) {
	if len(ids) > 128 {
		return nil, &command.Error{Code: "invalid_arguments", Message: "document lookup must contain at most 128 IDs"}
	}
	result := []Document{}
	if len(ids) == 0 {
		return result, nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, kind)
	for _, id := range ids {
		args = append(args, id)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	rows, err := s.db.QueryContext(ctx, "SELECT id,revision,data FROM documents WHERE kind=? AND id IN ("+placeholders+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := make(map[string]Document, len(ids))
	for rows.Next() {
		var d Document
		var data string
		if err := rows.Scan(&d.ID, &d.Revision, &data); err != nil {
			return nil, err
		}
		d.Data = json.RawMessage(data)
		found[d.ID] = d
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if d, ok := found[id]; ok {
			result = append(result, d)
		}
	}
	return result, nil
}

func (s *Store) CountDocuments(ctx context.Context, kind string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM documents WHERE kind=?", kind).Scan(&n)
	return n, err
}

// PendingDocuments uses the phase index without reading completed histories.
func (s *Store) PendingDocuments(ctx context.Context, kind string) ([]Document, error) {
	rows, err := s.pendingDocumentsQuery.QueryContext(ctx, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Document{}
	for rows.Next() {
		var d Document
		var data string
		if err = rows.Scan(&d.ID, &d.Revision, &data); err != nil {
			return nil, err
		}
		d.Data = json.RawMessage(data)
		result = append(result, d)
	}
	return result, rows.Err()
}

func (s *Store) Documents(ctx context.Context, kind string) ([]Document, error) {
	rows, err := s.documentsQuery.QueryContext(ctx, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Document{}
	for rows.Next() {
		var doc Document
		var data string
		if err := rows.Scan(&doc.ID, &doc.Revision, &data); err != nil {
			return nil, err
		}
		doc.Data = json.RawMessage(data)
		result = append(result, doc)
	}
	return result, rows.Err()
}

// PutDocument creates with expected=0, otherwise updates only that revision.
// Callers use the returned revision to reject stale human/agent actions.
func (s *Store) PutDocument(ctx context.Context, kind, id string, value any, expected int64) (int64, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return 0, err
	}
	if expected == 0 {
		result, err := s.db.ExecContext(ctx, "INSERT INTO documents(kind,id,revision,data) VALUES(?,?,1,?) ON CONFLICT(kind,id) DO NOTHING", kind, id, string(data))
		if err != nil {
			return 0, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		if n == 1 {
			return 1, nil
		}
	} else {
		result, err := s.db.ExecContext(ctx, "UPDATE documents SET revision=revision+1,data=? WHERE kind=? AND id=? AND revision=?", string(data), kind, id, expected)
		if err != nil {
			return 0, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		if n == 1 {
			return expected + 1, nil
		}
	}
	return 0, &command.Error{Code: "conflict", Message: fmt.Sprintf("%s %s changed; inspect it before retrying", kind, id)}
}
