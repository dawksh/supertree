package buffer

import (
	"reflect"
	"testing"
)

func TestTransferAndReturnPreserveOwnershipAndSourceIdentity(t *testing.T) {
	source := Document{Version: 1, WorkspaceID: "one", Terminals: []Terminal{{ID: "agent"}}, Tabs: []Tab{{ID: "agent-tab", Name: "Agent", Root: "source", Nodes: []Node{{ID: "source", Kind: "pane", TerminalID: "agent"}}}}}
	dest := Document{Version: 1, WorkspaceID: "two", Tabs: []Tab{{ID: "editor", Name: "Editor"}}}
	original := []Document{source, dest}
	src := Location{"one", "agent-tab", "source"}
	dst := Location{"two", "editor", "borrowed"}
	docs, err := Transfer(original, src, dst, "loan", Change{})
	if err != nil {
		t.Fatal(err)
	}
	if original[0].Tabs[0].Nodes[0].Kind != "pane" || len(docs[1].Terminals) != 0 {
		t.Fatal("mutated source or transferred ownership")
	}
	if _, err = Transfer(docs, dst, Location{"one", "agent-tab", "chain"}, "chain", Change{}); err == nil {
		t.Fatal("chained loan accepted")
	}
	returned, err := Return(docs, "loan")
	if err != nil {
		t.Fatal(err)
	}
	// Empty slices may be normalized while returning; compare the identities and
	// geometry rather than their nil representations.
	if !reflect.DeepEqual(returned[0].Tabs, source.Tabs) || returned[1].Tabs[0].Root != "" || len(returned[0].Loans) != 0 {
		t.Fatal("return did not restore source")
	}
	if err = ValidateSet(returned); err != nil {
		t.Fatal(err)
	}
}
