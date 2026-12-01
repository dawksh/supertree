package buffer

import (
	"fmt"
	"slices"
)

// Transfer replaces the source with a stable holder and places the same
// terminal in another tab or buffer. Ownership never changes.
func Transfer(original []Document, source, destination Location, loanID string, placement Change) ([]Document, error) {
	if err := ValidateSet(original); err != nil {
		return nil, err
	}
	docs := make([]Document, len(original))
	for i, d := range original {
		docs[i] = cloneDocument(d)
	}
	find := func(loc Location) (*Document, *Tab) {
		for i := range docs {
			if docs[i].WorkspaceID == loc.WorkspaceID {
				for j := range docs[i].Tabs {
					if docs[i].Tabs[j].ID == loc.TabID {
						return &docs[i], &docs[i].Tabs[j]
					}
				}
			}
		}
		return nil, nil
	}
	owner, src := find(source)
	_, dst := find(destination)
	if owner == nil || src == nil || dst == nil || source == destination || !validID(loanID) || !validID(destination.PaneID) {
		return nil, fmt.Errorf("source, destination and loan identity are required")
	}
	pane, err := leaf(*src, source.PaneID)
	if err != nil {
		return nil, err
	}
	if pane.Kind != "pane" || pane.LoanID != "" || !slices.ContainsFunc(owner.Terminals, func(t Terminal) bool { return t.ID == pane.TerminalID }) {
		return nil, fmt.Errorf("return an existing loan before borrowing; source must own the terminal")
	}
	if source.WorkspaceID == destination.WorkspaceID && source.TabID == destination.TabID {
		return nil, fmt.Errorf("use pane move within a tab")
	}
	for i := range src.Nodes {
		if src.Nodes[i].ID == source.PaneID {
			src.Nodes[i].Kind = "placeholder"
			src.Nodes[i].LoanID = loanID
		}
	}
	placed := Node{ID: destination.PaneID, Kind: "pane", TerminalID: pane.TerminalID, LoanID: loanID}
	if err = placePane(dst, placed, placement); err != nil {
		return nil, err
	}
	owner.Loans = append(owner.Loans, Loan{ID: loanID, TerminalID: pane.TerminalID, Source: source, Destination: destination})
	if err = ValidateSet(docs); err != nil {
		return nil, err
	}
	return docs, nil
}

func Return(original []Document, loanID string) ([]Document, error) {
	if err := ValidateSet(original); err != nil {
		return nil, err
	}
	docs := make([]Document, len(original))
	for i, d := range original {
		docs[i] = cloneDocument(d)
	}
	var loan Loan
	owner := -1
	for i, d := range docs {
		for _, l := range d.Loans {
			if l.ID == loanID {
				loan = l
				owner = i
			}
		}
	}
	if owner < 0 {
		return nil, fmt.Errorf("loan not found")
	}
	for i := range docs {
		for j := range docs[i].Tabs {
			tab := &docs[i].Tabs[j]
			if docs[i].WorkspaceID == loan.Destination.WorkspaceID && tab.ID == loan.Destination.TabID {
				removePane(tab, loan.Destination.PaneID)
			}
			if docs[i].WorkspaceID == loan.Source.WorkspaceID && tab.ID == loan.Source.TabID {
				for k := range tab.Nodes {
					if tab.Nodes[k].ID == loan.Source.PaneID {
						tab.Nodes[k].Kind = "pane"
						tab.Nodes[k].LoanID = ""
					}
				}
			}
		}
	}
	docs[owner].Loans = slices.DeleteFunc(docs[owner].Loans, func(l Loan) bool { return l.ID == loanID })
	if err := ValidateSet(docs); err != nil {
		return nil, err
	}
	return docs, nil
}

func Reorder(original Document, tabID string, position int) (Document, error) {
	doc := cloneDocument(original)
	index := slices.IndexFunc(doc.Tabs, func(t Tab) bool { return t.ID == tabID })
	if index < 0 || position < 0 || position >= len(doc.Tabs) {
		return Document{}, fmt.Errorf("invalid tab or position")
	}
	tab := doc.Tabs[index]
	doc.Tabs = slices.Delete(doc.Tabs, index, index+1)
	doc.Tabs = slices.Insert(doc.Tabs, position, tab)
	return doc, Validate(doc)
}
