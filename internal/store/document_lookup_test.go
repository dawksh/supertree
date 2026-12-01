package store

import (
	"context"
	"testing"
)

func TestIndexedDocumentLookupAndPendingExcludeCompletedPayloads(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	for id, phase := range map[string]string{"finished": "complete", "pending": "intent", "other": "committed"} {
		if _, err = s.PutDocument(ctx, "ops", id, map[string]string{"phase": phase, "private": "payload"}, 0); err != nil {
			t.Fatal(err)
		}
	}
	d, ok, err := s.Document(ctx, "ops", "pending")
	if err != nil || !ok || d.Revision != 1 || d.ID != "pending" {
		t.Fatal(d, ok, err)
	}
	if _, ok, err = s.Document(ctx, "ops", "' OR 1=1 --"); err != nil || ok {
		t.Fatal("lookup did not preserve literal ID", err)
	}
	rows, err := s.PendingDocuments(ctx, "ops")
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		if row.ID == "finished" {
			t.Fatal("pending query loaded completed payload")
		}
	}
	if count, err := s.CountDocuments(ctx, "ops"); err != nil || count != 3 {
		t.Fatal(count, err)
	}
	if _, err = s.PutDocument(ctx, "ops", "malformed", map[string]string{"unknown": "phase"}, 0); err != nil {
		t.Fatal(err)
	}
	rows, err = s.PendingDocuments(ctx, "ops")
	if err != nil || len(rows) != 3 {
		t.Fatal("missing phase escaped validation", rows, err)
	}
}
