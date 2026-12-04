package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	"github.com/dawksh/supertree/internal/command"
)

type DocumentUpdate struct {
	Kind             string
	ID               string
	Value            any
	ExpectedRevision int64
	Delete           bool // Remove the exact revision in the same transaction.
}

// PutDocuments commits a compound metadata edit or none of it. In particular,
// moving a terminal across buffers cannot persist only its source placeholder.
func (s *Store) PutDocuments(ctx context.Context, updates []DocumentUpdate) ([]Document, error) {
	if len(updates) == 0 || len(updates) > 64 {
		return nil, &command.Error{Code: "invalid_arguments", Message: "document batch must contain 1 through 64 edits"}
	}
	documents := make([]Document, len(updates))
	seen := map[[2]string]bool{}
	for i, update := range updates {
		key := [2]string{update.Kind, update.ID}
		if update.Kind == "" || update.ID == "" || seen[key] || update.ExpectedRevision < 0 || update.ExpectedRevision == math.MaxInt64 ||
			(update.Delete && (update.ExpectedRevision == 0 || update.Value != nil)) {
			return nil, &command.Error{Code: "invalid_arguments", Message: "invalid or duplicate document edit"}
		}
		seen[key] = true
		if update.Delete {
			documents[i] = Document{ID: update.ID}
			continue
		}
		data, err := json.Marshal(update.Value)
		if err != nil {
			return nil, err
		}
		documents[i] = Document{ID: update.ID, Revision: update.ExpectedRevision + 1, Data: data}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for i, update := range updates {
		var changed int64
		if update.Delete {
			result, err := tx.ExecContext(ctx, "DELETE FROM documents WHERE kind=? AND id=? AND revision=?", update.Kind, update.ID, update.ExpectedRevision)
			if err != nil {
				return nil, err
			}
			changed, err = result.RowsAffected()
			if err != nil {
				return nil, err
			}
		} else if update.ExpectedRevision == 0 {
			result, err := tx.ExecContext(ctx, "INSERT INTO documents(kind,id,revision,data) VALUES(?,?,1,?) ON CONFLICT(kind,id) DO NOTHING", update.Kind, update.ID, string(documents[i].Data))
			if err != nil {
				return nil, err
			}
			changed, err = result.RowsAffected()
			if err != nil {
				return nil, err
			}
		} else {
			result, err := tx.ExecContext(ctx, "UPDATE documents SET revision=revision+1,data=? WHERE kind=? AND id=? AND revision=?", string(documents[i].Data), update.Kind, update.ID, update.ExpectedRevision)
			if err != nil {
				return nil, err
			}
			changed, err = result.RowsAffected()
			if err != nil {
				return nil, err
			}
		}
		if changed != 1 {
			return nil, &command.Error{Code: "conflict", Message: fmt.Sprintf("%s %s changed; inspect it before retrying", update.Kind, update.ID)}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return documents, nil
}

// Cleanup can include 4,096 launch outcomes, 128 owned recipes and workspace
// metadata. Keep a bounded transaction large enough for that complete lifecycle.
const maxDocumentDeletes = 8192

// DeleteDocuments removes documents together or not at all. A positive expected
// revision must match; zero deletes the document if it exists.
func (s *Store) DeleteDocuments(ctx context.Context, deletes []DocumentUpdate) error {
	if len(deletes) == 0 || len(deletes) > maxDocumentDeletes {
		return &command.Error{Code: "invalid_arguments", Message: fmt.Sprintf("document delete must contain 1 through %d entries", maxDocumentDeletes)}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, d := range deletes {
		if d.Kind == "" || d.ID == "" || d.ExpectedRevision < 0 {
			return &command.Error{Code: "invalid_arguments", Message: "invalid document delete"}
		}
		if d.ExpectedRevision == 0 {
			if _, err := tx.ExecContext(ctx, "DELETE FROM documents WHERE kind=? AND id=?", d.Kind, d.ID); err != nil {
				return err
			}
			continue
		}
		result, err := tx.ExecContext(ctx, "DELETE FROM documents WHERE kind=? AND id=? AND revision=?", d.Kind, d.ID, d.ExpectedRevision)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return &command.Error{Code: "conflict", Message: fmt.Sprintf("%s %s changed; inspect it before retrying", d.Kind, d.ID)}
		}
	}
	return tx.Commit()
}
