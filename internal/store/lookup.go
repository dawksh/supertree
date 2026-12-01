package store

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"

	"github.com/dawksh/supertree/internal/workspace"
)

// WorkspaceIDsAt reads existing identity mappings without starting the core,
// migrating its store or refreshing state. The Git anchor also finds a moved
// checkout when the daemon has not observed its new path yet.
func WorkspaceIDsAt(ctx context.Context, stateDir, path string) ([]string, error) {
	database := filepath.Join(stateDir, "next", "state.db")
	if _, err := os.Lstat(database); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	dsn := (&url.URL{Scheme: "file", Path: database, RawQuery: "mode=ro&_pragma=busy_timeout(1000)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	path = workspace.CanonicalPath(path)
	anchor := workspace.IdentityForPath(path)
	rows, err := db.QueryContext(ctx, "SELECT id FROM identities WHERE kind='ws' AND (path=? OR (anchor<>'' AND anchor=?)) ORDER BY id", path, anchor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
