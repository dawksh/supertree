package terminal

// Metrics contains counters only, never output, argv, environment or tokens.
// Coalescing discards superseded screen notifications/snapshots, never PTY bytes.
type Metrics struct {
	ParsedBytes              uint64 `json:"parsed_bytes"`
	Notifications            uint64 `json:"notifications"`
	Coalesced                uint64 `json:"coalesced_notifications"`
	Snapshots                uint64 `json:"sent_snapshots"`
	CurrentDefinitions       int    `json:"current_definitions"`
	Receipts                 int    `json:"receipts"`
	ReceiptCommits           uint64 `json:"receipt_commits"`
	QueuedNotifications      int    `json:"queued_notifications"`
	NotificationCapacity     int    `json:"notification_capacity"`
	NotificationPeakPerView  uint64 `json:"notification_peak_per_view"`
	ScrollbackRows           int    `json:"scrollback_rows"`
	MaxScrollbackPerTerminal int    `json:"max_scrollback_per_terminal"`
	GridCells                int    `json:"grid_cells"`
}

func (h *host) metrics() (Metrics, error) {
	m := Metrics{CurrentDefinitions: len(h.journal.Receipts)}
	for _, p := range h.processes {
		m.ParsedBytes += p.bytes.Load()
		m.Notifications += p.notices.Load()
		m.Coalesced += p.coalesced.Load()
		m.Snapshots += p.snapshots.Load()
		m.NotificationPeakPerView = max(m.NotificationPeakPerView, p.noticePeak.Load())
		p.mu.Lock()
		for ch := range p.subscribers {
			m.QueuedNotifications += len(ch)
			m.NotificationCapacity += cap(ch)
		}
		rows := p.vt.RetainedScrollbackLen()
		m.ScrollbackRows += rows
		m.MaxScrollbackPerTerminal = max(m.MaxScrollbackPerTerminal, rows)
		m.GridCells += 2 * p.vt.Width() * p.vt.Height()
		p.mu.Unlock()
	}
	var err error
	m.Receipts, err = h.ledger.count()
	if err == nil {
		m.ReceiptCommits, err = h.ledger.commits()
	}
	return m, err
}
