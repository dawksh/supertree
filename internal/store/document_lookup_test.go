package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/dawksh/supertree/internal/command"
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

func TestDocumentBatchLookupPreservesLiteralIDsOrderAndScope(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	literal := "' OR 1=1 --"
	for _, id := range []string{"first", "last", literal, "historical"} {
		if _, err := s.PutDocument(ctx, "launches", id, map[string]string{"definition": id}, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.PutDocument(ctx, "other-kind", "first", map[string]string{"definition": "other private definition"}, 0); err != nil {
		t.Fatal(err)
	}
	ids := []string{"last", "absent", literal, "first", "last"}
	docs, err := s.DocumentsByID(ctx, "launches", ids)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, d := range docs {
		got = append(got, d.ID)
		if d.Revision != 1 || string(d.Data) != fmt.Sprintf(`{"definition":%q}`, d.ID) {
			t.Fatalf("lookup returned an unrelated definition: %#v", d)
		}
	}
	if !reflect.DeepEqual(got, []string{"last", literal, "first", "last"}) {
		t.Fatalf("lookup changed order or read historical definitions: %v", got)
	}
	if docs, err := s.DocumentsByID(ctx, "launches", []string{"absent"}); err != nil || len(docs) != 0 {
		t.Fatal("missing IDs did not return an empty result", docs, err)
	}
	ids = make([]string, 128)
	for i := range ids {
		ids[i] = fmt.Sprintf("id-%d", i)
	}
	ids[127] = "first"
	if docs, err := s.DocumentsByID(ctx, "launches", ids); err != nil || len(docs) != 1 || docs[0].ID != "first" {
		t.Fatal("128-ID lookup failed", docs, err)
	}
	_, err = s.DocumentsByID(ctx, "launches", append(ids, "excess"))
	var coded *command.Error
	if !errors.As(err, &coded) || coded.Code != "invalid_arguments" {
		t.Fatal("oversized lookup was not rejected", err)
	}
	// An empty batch must not issue a broad query, even if the store cannot be
	// read. It also must not turn into a request for all historical definitions.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if docs, err := s.DocumentsByID(ctx, "launches", nil); err != nil || len(docs) != 0 {
		t.Fatal("empty lookup touched the database", docs, err)
	}
}

func TestPreparedDocumentReadsObserveCommittedChangesAndClose(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	var revision int64
	for _, phase := range []string{"intent", "complete", "intent"} {
		revision, err = s.PutDocument(ctx, "operations", "one", map[string]string{"phase": phase}, revision)
		if err != nil {
			t.Fatal(err)
		}
		doc, ok, err := s.Document(ctx, "operations", "one")
		if err != nil || !ok || doc.Revision != revision || string(doc.Data) != fmt.Sprintf(`{"phase":%q}`, phase) {
			t.Fatal("single lookup retained an earlier result", doc, ok, err)
		}
		docs, err := s.Documents(ctx, "operations")
		if err != nil || len(docs) != 1 || docs[0].Revision != revision {
			t.Fatal("list retained an earlier result", docs, err)
		}
		pending, err := s.PendingDocuments(ctx, "operations")
		if err != nil || (phase == "complete" && len(pending) != 0) || (phase == "intent" && (len(pending) != 1 || pending[0].Revision != revision)) {
			t.Fatal("pending lookup retained an earlier phase", pending, err)
		}
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.Document(ctx, "operations", "one"); err == nil {
		t.Fatal("closed single lookup returned a cached result")
	}
	if _, err = s.Documents(ctx, "operations"); err == nil {
		t.Fatal("closed list returned cached results")
	}
}
