package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/store"
	"github.com/dawksh/supertree/internal/workspace"
)

const (
	agentGrantKind      = "native-agent-grant-v1"
	agentTreeKind       = "native-agent-tree-v1"
	agentLaunchKind     = "native-agent-launch-v1"
	agentHandoffKind    = "native-agent-handoff-v1"
	agentJournalLimit   = 1024
	agentScratchpadRead = "scratchpad-read"
)

// Grants are capabilities for tool clients on the owner-only control socket.
// Same-user local clients retain administrative access to the native runtime.
type AgentGrantArgs struct {
	WorkspaceID  string   `json:"workspace_id"`
	Capabilities []string `json:"capabilities"`
	Recipes      []string `json:"recipes,omitempty"`
}

type AgentGrant struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

type agentGrant struct {
	AgentGrantArgs
	ID         string
	Identity   string
	Repository string
	Revoked    bool
}

type agentGrantKey struct{}

type AgentDiscovery struct {
	WorkspaceID  string               `json:"workspace_id"`
	Capabilities []string             `json:"capabilities"`
	Recipes      []string             `json:"recipes"`
	Commands     []command.Definition `json:"commands"`
}

var agentCapabilities = map[string]string{
	"agent.inspect":          "inspect",
	"agent.create":           "create",
	"agent.create_status":    "create",
	"agent.launch":           "launch",
	"agent.status":           "inspect",
	"agent.cancel":           "cancel",
	"agent.output":           "output",
	"agent.handoff.submit":   "handoff",
	"agent.handoff.inspect":  "inspect",
	"agent.scratchpad.list":  agentScratchpadRead,
	"agent.scratchpad.read":  agentScratchpadRead,
	"agent.activity.inspect": "activity",
	"agent.activity.report":  "activity",
}

func agentError(code, message string) error {
	return &command.Error{Code: code, Message: message}
}

func agentKey(parts ...string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\x00"))))
}

func validAgentRef(value string, limit int) bool {
	return len(value) > 0 && len(value) <= limit && strings.IndexFunc(value, func(r rune) bool {
		return r < ' ' || r == 127
	}) < 0
}

func agentDocument[T any](ctx context.Context, s *store.Store, kind, id string) (T, int64, error) {
	var value T
	doc, exists, err := s.Document(ctx, kind, id)
	if err == nil && exists {
		err = json.Unmarshal(doc.Data, &value)
	}
	return value, doc.Revision, err
}

func (c *Core) agentJournalSpace(ctx context.Context, kind string) error {
	count, err := c.store.CountDocuments(ctx, kind)
	if err == nil && count >= agentJournalLimit {
		err = agentError("resource_limit", "native collaboration journal is full; retained IDs prevent accidental replay")
	}
	return err
}

func (c *Core) registerNativeAgents(r *command.Registry) error {
	if err := command.Register(r, command.Definition{Name: "agent.grant", Version: 1, Description: "Authorize an opt-in native tool client for one starting workspace.", Effects: []string{"agent.grant"}}, c.createAgentGrant); err != nil {
		return err
	}
	if err := command.Register(r, command.Definition{Name: "agent.revoke", Version: 1, Description: "Revoke an existing native agent grant.", Effects: []string{"agent.grant"}}, c.revokeAgentGrant); err != nil {
		return err
	}
	if err := command.Register(r, command.Definition{Name: "agent.tools", Version: 1, Description: "Discover the scoped commands and recipes allowed by this native tool grant.", Effects: []string{"read"}, Repeatable: true}, func(ctx context.Context, _ struct{}) (AgentDiscovery, error) {
		grant, ok := ctx.Value(agentGrantKey{}).(agentGrant)
		if !ok {
			return AgentDiscovery{}, agentError("capability_denied", "native agent grant required")
		}
		discovery := AgentDiscovery{WorkspaceID: grant.WorkspaceID, Capabilities: grant.Capabilities, Recipes: grant.Recipes, Commands: []command.Definition{}}
		for _, d := range r.Definitions() {
			if capability, exposed := agentCapabilities[d.Name]; exposed && slices.Contains(grant.Capabilities, capability) {
				discovery.Commands = append(discovery.Commands, d)
			}
		}
		return discovery, nil
	}); err != nil {
		return err
	}
	if err := c.registerAgentWorkflows(r); err != nil {
		return err
	}
	if err := c.registerAgentScratchpads(r); err != nil {
		return err
	}
	return c.registerAgentActivity(r)
}

// AuthorizeNativeAgent derives scope and attribution from the grant, never
// from metadata supplied by an agent. Administrative commands are excluded.
func (c *Core) AuthorizeNativeAgent(ctx context.Context, token, method string) (context.Context, error) {
	if !c.native || len(token) != 64 {
		return ctx, agentError("capability_denied", "invalid native agent grant")
	}
	grant, revision, err := agentDocument[agentGrant](ctx, c.store, agentGrantKind, agentKey(token))
	if err != nil {
		return ctx, err
	}
	capability, exposed := agentCapabilities[method]
	if revision == 0 || grant.Revoked || (method != "agent.tools" && (!exposed || !slices.Contains(grant.Capabilities, capability))) {
		return ctx, agentError("capability_denied", "native grant does not allow this command")
	}
	ctx = command.WithOrigin(ctx, command.Origin{Actor: "agent:" + grant.ID})
	return context.WithValue(ctx, agentGrantKey{}, grant), nil
}

func (c *Core) createAgentGrant(ctx context.Context, args AgentGrantArgs) (AgentGrant, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	if err := c.refreshState(ctx, c.options.Directory, command.Caller(ctx)); err != nil {
		return AgentGrant{}, err
	}
	w, err := c.workspace(args.WorkspaceID)
	if err != nil {
		return AgentGrant{}, err
	}
	if w.State != "available" || w.IdentityKey == "" || w.Kind == "bare" {
		return AgentGrant{}, agentError("workspace_unavailable", "grant requires an available checkout")
	}
	allowed := []string{"inspect", "create", "launch", "cancel", "output", "handoff", "activity", agentScratchpadRead}
	if len(args.Capabilities) == 0 || len(args.Capabilities) > len(allowed) || len(args.Recipes) > 16 {
		return AgentGrant{}, agentError("invalid_arguments", "select one or more capabilities and at most 16 recipes")
	}
	for i, capability := range args.Capabilities {
		if !slices.Contains(allowed, capability) || slices.Contains(args.Capabilities[:i], capability) {
			return AgentGrant{}, agentError("invalid_arguments", "unknown or duplicate native agent capability")
		}
	}
	if slices.Contains(args.Capabilities, "launch") != (len(args.Recipes) > 0) {
		return AgentGrant{}, agentError("invalid_arguments", "launch requires explicitly allowed recipes")
	}
	if len(args.Recipes) > 0 {
		config, err := nativeconfig.Load(c.options.NativeConfig)
		if err != nil {
			return AgentGrant{}, err
		}
		for i, recipe := range args.Recipes {
			if _, exists := config.Programs[recipe]; !exists || slices.Contains(args.Recipes[:i], recipe) {
				return AgentGrant{}, agentError("invalid_arguments", "unknown or duplicate native recipe")
			}
		}
	}
	if args.Recipes == nil {
		args.Recipes = []string{}
	}
	if err := c.checkAgentGrantCapacity(ctx); err != nil {
		return AgentGrant{}, err
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return AgentGrant{}, err
	}
	token := hex.EncodeToString(secret[:])
	id := agentKey(token)
	record := agentGrant{AgentGrantArgs: args, ID: id, Identity: w.IdentityKey, Repository: w.RepositoryKey}
	if _, err := c.store.PutDocument(ctx, agentGrantKind, id, record, 0); err != nil {
		return AgentGrant{}, err
	}
	return AgentGrant{ID: id, Token: token}, nil
}

// Stop counting revoked grants from older clients toward the live-grant
// limit. Other receipts retain their owner ID independently of this record.
func (c *Core) checkAgentGrantCapacity(ctx context.Context) error {
	count, err := c.store.CountDocuments(ctx, agentGrantKind)
	if err != nil || count < agentJournalLimit {
		return err
	}
	docs, err := c.store.Documents(ctx, agentGrantKind)
	if err != nil {
		return err
	}
	var revoked []store.DocumentUpdate
	for _, doc := range docs {
		var grant agentGrant
		if err := json.Unmarshal(doc.Data, &grant); err != nil {
			return err
		}
		if grant.Revoked {
			revoked = append(revoked, store.DocumentUpdate{Kind: agentGrantKind, ID: doc.ID, ExpectedRevision: doc.Revision})
		}
	}
	if len(revoked) == 0 {
		return agentError("resource_limit", "native active grant limit reached; revoke an unused grant")
	}
	return c.store.DeleteDocuments(ctx, revoked)
}

func (c *Core) revokeAgentGrant(ctx context.Context, args struct {
	ID string `json:"id"`
}) (struct{}, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	if !validAgentRef(args.ID, 64) {
		return struct{}{}, agentError("invalid_arguments", "native grant ID is required")
	}
	doc, exists, err := c.store.Document(ctx, agentGrantKind, args.ID)
	if err != nil || !exists {
		return struct{}{}, err
	}
	if err := c.store.DeleteDocuments(ctx, []store.DocumentUpdate{{Kind: agentGrantKind, ID: args.ID, ExpectedRevision: doc.Revision}}); err != nil {
		return struct{}{}, err
	}
	for source := range c.activity {
		if source.grant == args.ID {
			delete(c.activity, source)
		}
	}
	return struct{}{}, nil
}

type agentChild struct {
	Owner    string
	Identity string
}

func (c *Core) agentScope(ctx context.Context, id string) (agentGrant, workspace.Workspace, error) {
	return c.resolveAgentScope(ctx, id, true)
}

// Activity uses the current catalog and matches its checkout identity on both
// report and projection. It needs no Git subprocess on each provider event.
func (c *Core) resolveAgentScope(ctx context.Context, id string, refresh bool) (agentGrant, workspace.Workspace, error) {
	grant, ok := ctx.Value(agentGrantKey{}).(agentGrant)
	if !ok {
		return grant, workspace.Workspace{}, agentError("capability_denied", "native agent grant required")
	}
	current, revision, err := agentDocument[agentGrant](ctx, c.store, agentGrantKind, grant.ID)
	if err != nil {
		return grant, workspace.Workspace{}, err
	}
	if revision == 0 || current.Revoked {
		return grant, workspace.Workspace{}, agentError("capability_denied", "native agent grant was revoked")
	}
	if id == "" {
		id = grant.WorkspaceID
	}
	if refresh {
		if err := c.refreshState(ctx, c.options.Directory, command.Caller(ctx)); err != nil {
			return grant, workspace.Workspace{}, err
		}
	}
	home, err := c.workspace(grant.WorkspaceID)
	if err != nil || home.State != "available" || home.IdentityKey != grant.Identity || home.RepositoryKey != grant.Repository {
		return grant, workspace.Workspace{}, agentError("workspace_unavailable", "grant's initiating checkout is unavailable or replaced")
	}
	if id == home.ID {
		return grant, home, nil
	}
	child, rev, err := agentDocument[agentChild](ctx, c.store, agentChildKind, id)
	if err != nil {
		return grant, workspace.Workspace{}, err
	}
	if rev == 0 || child.Owner != grant.ID {
		return grant, workspace.Workspace{}, agentError("capability_denied", "workspace is outside this grant")
	}
	w, err := c.workspace(id)
	if err != nil || w.State != "available" || w.IdentityKey != child.Identity || w.RepositoryKey != grant.Repository {
		return grant, workspace.Workspace{}, agentError("workspace_unavailable", "delegated checkout is unavailable or replaced")
	}
	return grant, w, nil
}
