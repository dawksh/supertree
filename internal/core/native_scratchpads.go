package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dawksh/supertree/internal/command"
)

const (
	ScratchpadTextLimit  = 64 << 10
	ScratchpadTitleLimit = 128
)

var scratchpadID = regexp.MustCompile(`^pad_[0-9a-f]{32}$`)

type ScratchpadInfo struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Revision int64  `json:"revision"`
}

type Scratchpad struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Revision int64  `json:"revision"`
	Text     string `json:"text"`
}

type ScratchpadArgs struct {
	WorkspaceID string `json:"workspace_id"`
	ID          string `json:"id"`
}

type ScratchpadCreate struct {
	WorkspaceID string `json:"workspace_id"`
	ID          string `json:"id"`
	Title       string `json:"title"`
	Text        string `json:"text,omitempty"`
}

type ScratchpadSave struct {
	WorkspaceID      string `json:"workspace_id"`
	ID               string `json:"id"`
	ExpectedRevision int64  `json:"expected_revision"`
	Text             string `json:"text"`
}

type scratchpadDocument struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

func (c *Core) registerScratchpads(r *command.Registry) error {
	if err := command.Register(r, command.Definition{Name: "scratchpad.list", Version: 1, Description: "List saved scratchpads for the worktree.", Effects: []string{"read"}, Repeatable: true}, c.listScratchpads); err != nil {
		return err
	}
	if err := command.Register(r, command.Definition{Name: "scratchpad.read", Version: 1, Description: "Read the saved text and revision of a scratchpad.", Effects: []string{"read"}, Repeatable: true}, c.readScratchpad); err != nil {
		return err
	}
	if err := command.Register(r, command.Definition{Name: "scratchpad.create", Version: 1, Description: "Create a scratchpad with a stable ID. Reusing the ID and content is safe.", Effects: []string{"scratchpad.save"}, SensitiveArguments: []string{"title", "text"}, Repeatable: true}, c.createScratchpad); err != nil {
		return err
	}
	return command.Register(r, command.Definition{Name: "scratchpad.save", Version: 1, Description: "Save scratchpad text against the revision opened in the editor.", Effects: []string{"scratchpad.save"}, SensitiveArguments: []string{"text"}, Repeatable: true}, c.saveScratchpad)
}

func (c *Core) scratchpadKind(workspaceID string) (string, error) {
	w, err := c.workspace(workspaceID)
	if err != nil {
		return "", err
	}
	if w.State != "available" || w.Kind == "bare" {
		return "", &command.Error{Code: "workspace_unavailable", Message: "Scratchpads require an available worktree"}
	}
	return "native-scratchpad-v1:" + w.ID, nil
}

func (c *Core) listScratchpads(ctx context.Context, args InspectArgs) ([]ScratchpadInfo, error) {
	kind, err := c.scratchpadKind(args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	docs, err := c.store.Documents(ctx, kind)
	if err != nil {
		return nil, err
	}
	notes := make([]ScratchpadInfo, 0, len(docs))
	for _, doc := range docs {
		var info ScratchpadInfo
		if err := json.Unmarshal(doc.Data, &info); err != nil {
			return nil, err
		}
		info.ID, info.Revision = doc.ID, doc.Revision
		notes = append(notes, info)
	}
	slices.SortFunc(notes, func(a, b ScratchpadInfo) int {
		if order := cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)); order != 0 {
			return order
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return notes, nil
}

func (c *Core) readScratchpad(ctx context.Context, args ScratchpadArgs) (Scratchpad, error) {
	kind, err := c.scratchpadKind(args.WorkspaceID)
	if err != nil {
		return Scratchpad{}, err
	}
	return c.loadScratchpad(ctx, kind, args.ID)
}

func (c *Core) loadScratchpad(ctx context.Context, kind, id string) (Scratchpad, error) {
	if !scratchpadID.MatchString(id) {
		return Scratchpad{}, &command.Error{Code: "invalid_arguments", Message: "A valid scratchpad ID is required"}
	}
	doc, exists, err := c.store.Document(ctx, kind, id)
	if err != nil {
		return Scratchpad{}, err
	}
	if !exists {
		return Scratchpad{}, &command.Error{Code: "not_found", Message: "Scratchpad is unavailable in this worktree"}
	}
	var note Scratchpad
	if err := json.Unmarshal(doc.Data, &note); err != nil {
		return Scratchpad{}, err
	}
	note.ID, note.Revision = id, doc.Revision
	return note, nil
}

func (c *Core) createScratchpad(ctx context.Context, args ScratchpadCreate) (Scratchpad, error) {
	kind, err := c.scratchpadKind(args.WorkspaceID)
	if err != nil {
		return Scratchpad{}, err
	}
	title := strings.TrimSpace(args.Title)
	if !scratchpadID.MatchString(args.ID) {
		return Scratchpad{}, &command.Error{Code: "invalid_arguments", Message: "A valid scratchpad ID is required"}
	}
	if title == "" || len(title) > ScratchpadTitleLimit || !utf8.ValidString(title) || strings.IndexFunc(title, unicode.IsControl) >= 0 {
		return Scratchpad{}, &command.Error{Code: "invalid_arguments", Message: "Give the scratchpad a single-line title of up to 128 bytes"}
	}
	if err := validateScratchpadText(args.Text); err != nil {
		return Scratchpad{}, err
	}
	return c.putScratchpad(ctx, kind, args.ID, 0, scratchpadDocument{Title: title, Text: args.Text})
}

func (c *Core) saveScratchpad(ctx context.Context, args ScratchpadSave) (Scratchpad, error) {
	if args.ExpectedRevision < 1 {
		return Scratchpad{}, &command.Error{Code: "invalid_arguments", Message: "Saving requires the revision opened in the editor"}
	}
	if err := validateScratchpadText(args.Text); err != nil {
		return Scratchpad{}, err
	}
	kind, err := c.scratchpadKind(args.WorkspaceID)
	if err != nil {
		return Scratchpad{}, err
	}
	current, err := c.loadScratchpad(ctx, kind, args.ID)
	if err != nil {
		return Scratchpad{}, err
	}
	if current.Revision != args.ExpectedRevision {
		if current.Revision == args.ExpectedRevision+1 && current.Text == args.Text {
			return current, nil
		}
		return Scratchpad{}, scratchpadConflict()
	}
	if current.Text == args.Text {
		return current, nil
	}
	return c.putScratchpad(ctx, kind, args.ID, args.ExpectedRevision, scratchpadDocument{Title: current.Title, Text: args.Text})
}

func (c *Core) putScratchpad(ctx context.Context, kind, id string, expected int64, body scratchpadDocument) (Scratchpad, error) {
	revision, err := c.store.PutDocument(ctx, kind, id, body, expected)
	if err == nil {
		return Scratchpad{ID: id, Title: body.Title, Revision: revision, Text: body.Text}, nil
	}
	var coded *command.Error
	if !errors.As(err, &coded) || coded.Code != "conflict" {
		return Scratchpad{}, err
	}
	current, err := c.loadScratchpad(ctx, kind, id)
	if err != nil {
		return Scratchpad{}, err
	}
	if current.Revision == expected+1 && current.Title == body.Title && current.Text == body.Text {
		return current, nil // The previous save committed before its reply was lost.
	}
	return Scratchpad{}, scratchpadConflict()
}

func scratchpadConflict() error {
	return &command.Error{Code: "conflict", Message: "The scratchpad changed since it was opened"}
}

func validateScratchpadText(text string) error {
	if len(text) > ScratchpadTextLimit || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return &command.Error{Code: "invalid_arguments", Message: "Scratchpads accept up to 64 KiB of UTF-8 text"}
	}
	return nil
}
