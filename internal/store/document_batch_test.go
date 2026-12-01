package store_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/store"
)

func TestCompoundDocumentsRollBackOnStaleRevisionAndCancellation(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	batch := []store.DocumentUpdate{{Kind: "native-buffer-v1", ID: "a", Value: "original-a"}, {Kind: "native-buffer-v1", ID: "b", Value: "original-b"}}
	if _, err = s.PutDocuments(ctx, batch); err != nil {
		t.Fatal(err)
	}
	batch[0].ExpectedRevision, batch[0].Value = 1, "changed-a"
	batch[1].ExpectedRevision, batch[1].Value = 0, "changed-b"
	if _, err = s.PutDocuments(ctx, batch); err == nil {
		t.Fatal("stale compound edit accepted")
	} else {
		var coded *command.Error
		if !errors.As(err, &coded) || coded.Code != "conflict" {
			t.Fatal(err)
		}
	}
	docs, err := s.Documents(ctx, "native-buffer-v1")
	if err != nil || len(docs) != 2 || docs[0].Revision != 1 || string(docs[0].Data) != `"original-a"` || docs[1].Revision != 1 {
		t.Fatalf("partial edit committed: %#v %v", docs, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	batch[1].ExpectedRevision = 1
	if _, err = s.PutDocuments(cancelled, batch); err == nil {
		t.Fatal("cancelled edit committed")
	}
	batch[1] = batch[0]
	if _, err = s.PutDocuments(ctx, batch); err == nil {
		t.Fatal("duplicate edit accepted")
	}
	docs, err = s.Documents(ctx, "native-buffer-v1")
	if err != nil || docs[0].Revision != 1 {
		t.Fatal("rejected edit changed revision")
	}
}

func TestLargeCleanupDeleteIsAtomicAndRetryable(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	// Full native history plus maximum retained recipe IDs and workspace docs.
	const count = 4096 + 128 + 3
	deletes := []store.DocumentUpdate{}
	for i := 0; i < count; {
		updates := []store.DocumentUpdate{}
		for len(updates) < 64 && i < count {
			id := fmt.Sprintf("doc-%04d", i)
			updates = append(updates, store.DocumentUpdate{Kind: "cleanup", ID: id, Value: struct{}{}})
			deletes = append(deletes, store.DocumentUpdate{Kind: "cleanup", ID: id, ExpectedRevision: 1})
			i++
		}
		if _, err := s.PutDocuments(ctx, updates); err != nil {
			t.Fatal(err)
		}
	}
	deletes[count-1].ExpectedRevision = 2
	if err := s.DeleteDocuments(ctx, deletes); err == nil {
		t.Fatal("stale cleanup succeeded")
	}
	docs, err := s.Documents(ctx, "cleanup")
	if err != nil || len(docs) != count {
		t.Fatalf("partial cleanup: %d, %v", len(docs), err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err = s.DeleteDocuments(cancelled, deletes); err == nil {
		t.Fatal("cancelled cleanup succeeded")
	}
	deletes[count-1].ExpectedRevision = 1
	if err = s.DeleteDocuments(ctx, deletes); err != nil {
		t.Fatal(err)
	}
	docs, err = s.Documents(ctx, "cleanup")
	if err != nil || len(docs) != 0 {
		t.Fatalf("cleanup retry: %d, %v", len(docs), err)
	}
}
