package muxui

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/uitheme"
	"github.com/dawksh/supertree/internal/workflow"
	"github.com/dawksh/supertree/internal/workspace"
)

type paneInput struct {
	focused       *bool
	key           *uv.Key
	wheel         *uv.MouseWheelEvent
	text          string
	paste         bool
	width, height int
	resizeID      uint64
	barrier       chan struct{}
	retire        bool
}
type livePane struct {
	scroll                     *paneScroll // Owned by the UI loop, independent of the attachment.
	focused                    *bool       // client event-loop state, not host authority.
	placement                  buffer.Placement
	binding                    terminal.Binding
	target                     terminal.Target
	ctx                        context.Context
	cancel                     context.CancelFunc
	queue                      chan paneInput
	done                       chan struct{}
	mu                         sync.Mutex
	snapshot                   *terminal.Snapshot
	echoAfter                  uint64
	echoUntil                  time.Time
	geometry                   uint64
	desiredResize, ackedResize uint64
	resizeRetry                atomic.Bool // Notify reconciliation when a blocked resize can enqueue.
	err                        error
	initialSize                paneInput // immutable; applied before queued input.
	initialHost                terminal.Status
}

func (p *livePane) read() (*terminal.Snapshot, uint64, error, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snapshot, p.geometry, p.err, p.ackedResize == p.desiredResize
}

func (p *livePane) readFor(place buffer.Placement) (*terminal.Snapshot, uint64, error, bool) {
	frame, geometry, err, ready := p.read()
	return frame, geometry, err, ready && p.placement.Rect == place.Rect
}
func (p *livePane) run(dir, view string, readOnly bool, notify, retryResize chan<- struct{}) {
	defer close(p.done)
	defer p.cancel()
	signal := func() {
		select {
		case notify <- struct{}{}:
		default:
		}
	}
	fail := func(err error) { p.mu.Lock(); p.err = err; p.mu.Unlock(); signal() }
	var a *terminal.Attachment
	var err error
	// A tab switch may race the previous socket's orderly lease release. Retry
	// only attachment acquisition, never input or mutations with unknown delivery.
	for i := 0; i < 120; i++ {
		if p.initialSize.width != 0 && i == 0 && p.initialHost.Version != 0 {
			a, err = terminal.DialManagedAttachmentKnown(p.ctx, dir, p.target, view, p.binding.Version, terminal.Size{Columns: p.initialSize.width, Rows: p.initialSize.height}, p.initialHost)
		} else if p.initialSize.width != 0 {
			a, err = terminal.DialManagedAttachmentSized(p.ctx, dir, p.target, readOnly, view, p.binding.Version, p.initialSize.width, p.initialSize.height)
		} else {
			a, err = terminal.DialManagedAttachment(p.ctx, dir, p.target, readOnly, view, p.binding.Version)
		}
		if err == nil {
			break
		}
		select {
		case <-p.ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
	if err != nil {
		fail(err)
		return
	}
	framesDone := make(chan struct{})
	go func() {
		defer close(framesDone)
		p.receiveFrames(a, signal)
	}()
	defer func() { a.Close(); <-framesDone }()
	if p.initialSize.width != 0 {
		geometry := a.Attached.Geometry
		if geometry == 0 {
			// Loaded older hosts negotiate the original attach/resize sequence.
			geometry, err = a.Resize(p.ctx, p.initialSize.width, p.initialSize.height)
		}
		if err != nil {
			var coded *command.Error
			if !errors.As(err, &coded) || coded.Code != "terminal_exited" {
				fail(err)
				return
			}
			// The program may exit between inventory and attachment. Its final
			// screen remains usable at the geometry it actually retained.
			geometry = 0
		}
		p.mu.Lock()
		p.geometry, p.ackedResize = geometry, p.initialSize.resizeID
		p.mu.Unlock()
		signal()
	}
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-a.Done():
			if p.ctx.Err() == nil {
				fail(a.Err())
			}
			return
		case in := <-p.queue:
			if p.ctx.Err() != nil {
				return
			}
			if p.resizeRetry.Load() && p.resizeRetry.Swap(false) {
				select {
				case retryResize <- struct{}{}:
				default:
				}
			}
			if in.retire {
				return
			}
			if in.barrier != nil {
				close(in.barrier)
				continue
			}
			if in.width != 0 {
				g, err := a.Resize(p.ctx, in.width, in.height)
				if err != nil {
					var coded *command.Error
					if errors.As(err, &coded) && coded.Code == "terminal_exited" {
						p.mu.Lock()
						p.geometry = 0
						p.ackedResize = in.resizeID
						p.err = nil
						p.mu.Unlock()
						_ = a.Resnapshot()
						signal()
						continue
					}
					fail(err)
					continue
				}
				p.mu.Lock()
				p.geometry = g
				p.ackedResize = in.resizeID
				p.err = nil
				p.mu.Unlock()
				signal()
			} else if in.focused != nil {
				if err = a.SendFocus(p.ctx, *in.focused); err != nil {
					fail(err)
					return
				}
			} else {
				p.mu.Lock()
				exited := p.snapshot != nil && p.snapshot.Info.State == "exited"
				if !exited && in.wheel == nil && !in.paste && p.snapshot != nil {
					p.echoAfter = p.snapshot.Screen.Sequence
					p.echoUntil = time.Now().Add(50 * time.Millisecond)
				}
				p.mu.Unlock()
				if exited {
					continue
				}
				if in.wheel != nil {
					err = a.SendWheel(p.ctx, *in.wheel)
				} else {
					err = a.SendInput(p.ctx, in.key, in.text, in.paste)
				}
				if err != nil {
					var coded *command.Error
					if errors.As(err, &coded) && coded.Code == "terminal_exited" {
						// The program can exit after input was queued, before its
						// final snapshot arrives. Keep that screen attachable.
						_ = a.Resnapshot()
						continue
					}
					fail(err)
					return
				}
			}
		}
	}
}

// takeEcho consumes one urgent paint for new authoritative output. A focus,
// resize, or unrelated pane notification cannot spend the pending echo.
func (p *livePane) takeEcho() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.echoUntil.IsZero() || p.snapshot == nil || p.snapshot.Screen.Sequence <= p.echoAfter {
		return false
	}
	urgent := time.Now().Before(p.echoUntil)
	p.echoUntil = time.Time{}
	return urgent
}

// Input acknowledgments can wait for PTY delivery. Screen delivery must remain
// independent, including the first snapshot while a focus report is pending.
func (p *livePane) receiveFrames(a *terminal.Attachment, signal func()) {
	for {
		select {
		case <-p.ctx.Done():
			return
		case s, ok := <-a.Snapshots():
			if !ok {
				return
			}
			p.mu.Lock()
			p.snapshot = &s
			if s.Info.State == "exited" {
				// Exited programs retain their last geometry, including when a
				// resize was queued as their final output arrived.
				var coded *command.Error
				if p.err == nil || errors.As(p.err, &coded) && (coded.Code == "terminal_exited" || coded.Code == "resize_failed") {
					p.geometry = s.Screen.Geometry
					p.ackedResize = p.desiredResize
					p.err = nil
				}
			}
			p.mu.Unlock()
			signal()
		}
	}
}

func (p *livePane) resize(width, height int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	id := p.desiredResize + 1
	// Register before trying the queue so a concurrent receive cannot free
	// the last queued item without reconciliation seeing its available slot.
	p.resizeRetry.Store(true)
	select {
	case p.queue <- paneInput{width: width, height: height, resizeID: id}:
		p.desiredResize = id
		p.resizeRetry.Store(false)
		return true
	default:
		return false
	}
}
func (p *livePane) retire() {
	select {
	case p.queue <- paneInput{retire: true}:
	default:
		p.cancel()
	}
}
func (p *livePane) quiesce(ctx context.Context) error {
	barrier := make(chan struct{})
	select {
	case p.queue <- paneInput{barrier: barrier}:
	case <-p.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-barrier:
		return nil
	case <-p.done:
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

type menuItem struct {
	mutates    bool
	search     string
	action     actionID
	disabled   string
	label      string
	detail     string
	meta       string
	danger     bool
	run        func()
	resume     func()
	resumeHint string
}
type picker struct {
	filter      pickerFilter
	query       string
	title       string
	items       []menuItem
	selected    int
	step        string
	summary     []string
	notice      string
	empty       string
	shortcut    actionID
	preview     bool
	choicesOnly bool
	// back runs on Escape (wizard steps return with answers kept); Ctrl-G
	// always cancels. free accepts typed text that matches no item.
	back func()
	free func(string)
	// cancel completes an abandoned confirmation, including from its details
	// view. It is separate from back so Ctrl-G/Ctrl-C can cancel a whole wizard.
	cancel func()
	// moved records arrow movement since the query last changed.
	moved         bool
	inspect       bool
	inspectScroll int
}
type workspaceReply struct {
	createOpening   bool
	removalProgress string
	restoreEpoch    uint64
	copy            *copyReply
	picker          *picker
	data            core.NativeSession
	err             error
	mutation        bool
	quiet           bool
	then            func(error)
	focus           string
	workspace, tab  string
	motion          paneMotionKind
}
type viewReply struct {
	epoch uint64
	view  *terminal.View
	err   error
}
type workspaceUI struct {
	press                          panePress
	recents                        *recentWriter
	recording                      *workflow.Definition
	lastWorkflow                   workflow.Definition
	lastRunName                    string
	recordRefs                     map[string]string
	recordInhibit                  bool
	recordStopPending              bool
	workflowDispatch               bool
	workflowRun                    *clientWorkflow
	workflowStep                   *workflowRequest
	workflowRequests               chan *workflowRequest
	workflowUpdates                chan workflow.Outcome
	workflowFinished               chan workflow.Outcome
	workflowWorkers                sync.WaitGroup
	lastOutcome                    workflow.Outcome
	claimCancel                    context.CancelFunc
	theme                          *uitheme.Theme
	styleTheme                     *uitheme.Theme
	styles                         map[string]uv.Style
	layout                         *chromeLayout
	paintedScreen                  *uv.TerminalScreen
	painted                        []paneFrame
	grids                          []buffer.Rect
	keys                           *keymap
	selections                     map[string]*selection
	history                        []string
	sidebarVisible, sidebarFocused bool
	sidebarSelection               string
	prefixPending                  bool
	prefixKey                      uv.Key
	prefixPane                     *livePane
	wantDetach                     bool
	ctx                            context.Context
	outer                          *outer
	socket, hostDir                string
	config                         nativeconfig.Config
	configPath                     string
	data                           core.NativeSession
	workspaces                     map[string]workspace.Workspace
	workspace, tab, focus          string
	readOnly, zoom                 bool
	view                           *terminal.View
	viewEpoch                      uint64
	restoreEpoch                   uint64
	viewReplies                    chan viewReply
	views                          sync.WaitGroup
	panes                          map[string]*livePane
	notify                         chan struct{}
	retryResize                    chan struct{}
	width, height                  int
	geometry                       buffer.Geometry
	motion                         paneMotion
	menu                           *picker
	foregroundEdit                 foregroundEdit
	copy                           *copyView
	outerBlurred                   bool
	message                        string
	worktreeNotice                 string
	worktreeNoticeUntil            time.Time
	placementNotice                string
	requests                       chan func() workspaceReply
	replies                        chan workspaceReply
	pending                        bool
	draft                          *buffer.Tab
	resizeChange                   buffer.Change
	create                         *createAnswers
	longTask                       string
	creating                       *creation
	createRecovery                 *picker
	removalStarted                 time.Time
	checkingRemoval                bool
	removingID, removalStatus      string
	viewError                      bool
	detachAnyway                   bool
}

type WorkspaceOptions struct {
	Tab, ConfigPath        string
	ReadOnly, Takeover     bool
	Restore, LastSelection bool
}

// Workspace composes saved native panes inside the existing terminal.
// Restoration requires a writable view of a previously opened buffer.
func Workspace(ctx context.Context, socket, hostDir, id string, opts WorkspaceOptions, input, output *os.File) error {
	tab, configPath := opts.Tab, opts.ConfigPath
	readOnly, takeover := opts.ReadOnly, opts.Takeover
	if readOnly && takeover {
		return fmt.Errorf("read-only attachment cannot take over a writer")
	}
	statusRaw, err := rpc.Call(ctx, socket, "daemon.status", json.RawMessage(`{}`), rpc.Meta{})
	if err != nil {
		return err
	}
	var status rpc.Status
	if err = json.Unmarshal(statusRaw, &status); err != nil {
		return err
	}
	if err = rpc.CheckNativeClient(status); err != nil {
		return err
	}
	if takeover {
		hello, err := terminal.Call(ctx, hostDir, terminal.Request{Op: "hello"})
		if err != nil {
			return err
		}
		if err = terminal.RequireCapabilities(*hello.Status, "native-view-takeover-v1"); err != nil {
			return err
		}
	}
	config, err := nativeconfig.Load(configPath)
	if err != nil {
		return err
	}
	keys, err := buildKeymap(config)
	if err != nil {
		return err
	}
	data, err := readNativeSession(ctx, socket)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(data.Buffers.Buffers, func(b core.SavedBuffer) bool { return b.Buffer.WorkspaceID == id }) {
		return fmt.Errorf("native buffer is not saved; configure it with buffer.save before workspace attachment")
	}
	o, cleanup, err := openOuter(ctx, input, output)
	if err != nil {
		return err
	}
	defer func() {
		if cleanup != nil {
			cleanup()
		}
	}()
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	u := &workspaceUI{ctx: life, outer: o, socket: socket, hostDir: hostDir, config: config, configPath: configPath, data: data, workspaces: map[string]workspace.Workspace{}, workspace: id, tab: tab, readOnly: readOnly, panes: map[string]*livePane{}, notify: make(chan struct{}, 1), retryResize: make(chan struct{}, 1), requests: make(chan func() workspaceReply, 1), replies: make(chan workspaceReply, 2), viewReplies: make(chan viewReply, 8)}
	for _, w := range data.Workspaces {
		u.workspaces[w.ID] = w
	}
	u.keys = keys
	u.message = u.hostLimitNotice()
	u.initWorkflows()
	theme := uitheme.Named(config.ThemeName())
	u.theme = &theme
	u.sidebarVisible = config.SidebarVisible()
	u.sidebarSelection = id
	u.recents = newRecentWriter(func(ids []string) error { return writeRecent(u.recentPath(), ids) })
	defer u.recents.close()
	u.loadRecent()
	if opts.LastSelection && tab == "" {
		tab = u.lastSelection()
	}
	u.chooseTab(tab)
	u.claimViewWithTakeover(takeover)
	if opts.Restore {
		u.restoreEpoch = u.viewEpoch
	}
	defer func() {
		u.saveSelection()
		cancel()
		u.workflowWorkers.Wait()
		u.closePanes()
		if u.view != nil {
			u.view.Close()
		}
		u.views.Wait()
		for {
			select {
			case v := <-u.viewReplies:
				if v.view != nil {
					v.view.Close()
				}
			default:
				return
			}
		}
	}()
	go func() {
		for {
			select {
			case <-life.Done():
				return
			case task := <-u.requests:
				r := task()
				select {
				case u.replies <- r:
				case <-life.Done():
					return
				}
			}
		}
	}()
	if err = u.resize(); err != nil {
		return err
	}
	poll := time.NewTicker(5 * time.Second)
	defer poll.Stop()
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var paint <-chan time.Time
	var lastPaint, paintAt time.Time
	awaitingFrame := true
	awaitingSince := time.Now()
	schedulePaint := func(delay time.Duration) {
		at := time.Now().Add(delay)
		if paint == nil || at.Before(paintAt) {
			timer.Reset(delay)
			paint, paintAt = timer.C, at
		}
	}
	dirty := func() {
		delay := max(0, time.Until(lastPaint.Add(time.Second/60)))
		// A navigation's first authoritative frame must not wait behind an
		// earlier placeholder/chrome frame. Ongoing output stays coalesced.
		if awaitingFrame {
			if u.framesReady() {
				delay = 0
			} else if !lastPaint.IsZero() && u.menu == nil {
				// Give the current screen a short grace period while its
				// replacement connects. Painting a temporary empty pane competes
				// with the incoming authoritative frame and flashes on each switch.
				// A stalled connection still shows its placeholder after 50 ms.
				delay = max(delay, time.Until(awaitingSince.Add(50*time.Millisecond)))
			}
		}
		schedulePaint(delay)
	}
	dirty()
	for {
		u.advanceWorkflow()
		if edit := u.foregroundEdit; edit != nil {
			u.foregroundEdit = nil
			u.outerBlurred = true
			u.syncFocus()
			var msg string
			o, cleanup, msg, err = edit.run(life, input, output, cleanup)
			if o == nil {
				return err
			}
			u.showMessage(msg)
			u.outer, u.outerBlurred = o, false
			if err = u.resize(); err != nil {
				return err
			}
			schedulePaint(0)
		}
		var viewDone <-chan struct{}
		if u.view != nil {
			viewDone = u.view.Done()
		}
		select {
		case err := <-u.recents.errors:
			u.message = "Could not save recent buffers: " + err.Error()
			dirty()
		case <-viewDone:
			u.motion = paneMotion{}
			u.closePanes()
			u.view = nil
			u.message = "View disconnected; detach and reconnect to reclaim input"
			dirty()
		case req := <-u.workflowRequests:
			if u.workflowStep != nil {
				req.done <- workflowResponse{err: fmt.Errorf("another workflow step is pending")}
			} else {
				u.workflowStep = req
			}
			dirty()
		case status := <-u.workflowUpdates:
			if u.workflowRun != nil && status.RunID == u.workflowRun.id {
				u.workflowRun.status = status
				dirty()
			}
		case result := <-u.workflowFinished:
			if u.workflowRun != nil && result.RunID == u.workflowRun.id {
				u.lastOutcome = result
				u.workflowRun = nil
				u.message = fmt.Sprintf("Workflow completed %d/%d steps", result.Completed, result.Total)
				if result.Error != "" {
					u.message = fmt.Sprintf("Workflow stopped after %d/%d: %s · Macro result has recovery details", result.Completed, result.Total, result.Error)
				}
				dirty()
			}
		case <-life.Done():
			return nil
		case err := <-o.errors:
			return err
		case <-o.winch:
			u.motion = paneMotion{}
			awaitingFrame = true
			awaitingSince = time.Now()
			if err = u.resize(); err != nil {
				return err
			}
			dirty()
		case <-u.notify:
			if p := u.panes[u.focus]; p != nil && p.takeEcho() && !awaitingFrame && p.scroll == nil && u.menu == nil && u.copy == nil {
				schedulePaint(0)
			} else {
				dirty()
			}
		case <-u.retryResize:
			u.reconcile()
			dirty()
		case <-paint:
			paint = nil
			lastPaint = time.Now()
			if !u.worktreeNoticeUntil.IsZero() {
				if u.message != u.worktreeNotice || !lastPaint.Before(u.worktreeNoticeUntil) {
					u.clearWorktreeNotice()
				} else {
					schedulePaint(time.Until(u.worktreeNoticeUntil))
				}
			}
			readyAtStart := u.framesReady()
			u.motion.advance(lastPaint, u.motionFrameReady())
			if err = u.paint(); err != nil {
				return err
			}
			if readyAtStart {
				awaitingFrame = false
			}
			if start := u.progressStart(); !start.IsZero() {
				schedulePaint(time.Until(lastPaint.Add(time.Second - lastPaint.Sub(start)%time.Second)))
			}
			if !u.motion.started.IsZero() {
				schedulePaint(u.motion.untilNextFrame(lastPaint))
			}
		case v := <-u.viewReplies:
			if v.epoch != u.viewEpoch {
				if v.view != nil {
					v.view.Close()
				}
				continue
			}
			u.view = v.view
			if v.epoch == u.restoreEpoch && v.view != nil && v.err == nil {
				u.checkStoppedTabs()
			}
			// Clear only a view error, not a result such as "Opened ..." that
			// arrived while the view was being reclaimed after a switch.
			if v.err != nil {
				u.message, u.viewError = v.err.Error(), true
			} else if u.viewError {
				u.message, u.viewError = "", false
			}
			u.reconcile()
			dirty()
		case r := <-u.replies:
			if r.createOpening {
				u.creating.opening = true
				dirty()
				continue
			}
			if r.removalProgress != "" {
				u.removalStatus = r.removalProgress
				dirty()
				continue
			}
			if r.picker != nil {
				if r.workspace == u.workspace && r.picker == u.menu {
					u.menu = nil
					r.then(r.err)
					dirty()
				}
				continue
			}
			if r.copy != nil {
				if r.copy.scroll != nil {
					u.finishScroll(r.copy)
					dirty()
				} else if u.copy == r.copy.view {
					if r.copy.err != nil {
						u.copy.message = r.copy.err.Error()
					} else {
						u.copy.loaded(r.copy.history)
					}
					dirty()
				}
				continue
			}
			if r.restoreEpoch != 0 && (r.restoreEpoch != u.viewEpoch || u.view == nil || u.pending || r.err != nil) {
				continue
			}
			if r.then == nil && r.restoreEpoch == 0 && !r.mutation && r.err == nil && reflect.DeepEqual(u.data, r.data) {
				continue
			}
			if r.then == nil && !r.mutation && r.err != nil && u.message == r.err.Error() {
				continue
			}
			if r.mutation {
				u.pending = false
				u.longTask, u.detachAnyway = "", false
				u.motion = paneMotion{}
				u.placementNotice = ""
			}
			if r.err != nil {
				u.message = r.err.Error()
			} else {
				u.data = r.data
				for _, w := range r.data.Workspaces {
					u.workspaces[w.ID] = w
				}
				oldGeometry, oldFocus := u.geometry, u.focus
				localChange := r.mutation && r.workspace == u.workspace && r.tab == u.tab
				if r.mutation {
					u.message = "Saved"
					if localChange && r.motion != 0 {
						u.message = ""
						switch r.motion {
						case paneMotionMove:
							u.placementNotice = "Pane moved"
						case paneMotionJoin:
							u.placementNotice = "Pane added"
						case paneMotionReturn:
							u.placementNotice = "Program returned"
						}
					}
					if localChange && r.focus != "" {
						u.focus = r.focus
					}
				}
				if localChange && r.motion == paneMotionReturn {
					u.focus = u.focusAfterReturn(u.currentTab())
				}
				u.reconcile()
				if localChange {
					if r.motion != 0 && !slices.Equal(oldGeometry.Panes, u.geometry.Panes) {
						awaitingFrame, awaitingSince = true, time.Now()
					}
					u.beginPaneMotion(r.motion, oldGeometry, oldFocus)
				}
			}
			if r.restoreEpoch != 0 {
				u.restoreStoppedTabs()
			}
			if r.quiet && r.err == nil {
				u.message = ""
			}
			if r.then != nil {
				before := u.workspace
				r.then(r.err)
				if before != u.workspace {
					awaitingFrame, awaitingSince = true, time.Now()
				}
			}
			if r.mutation {
				u.workflowMutationDone(r.err)
				if u.recordStopPending {
					u.recordStopPending = false
					if u.recording != nil {
						u.stopRecording()
					}
				}
			}
			dirty()
		case <-poll.C:
			if u.view != nil {
				select {
				case <-u.view.Done():
					u.motion = paneMotion{}
					u.closePanes()
					u.view = nil
					u.message = "View disconnected; detach and reconnect to reclaim input"
					dirty()
				default:
				}
			}
			if !u.pending {
				select {
				case u.requests <- func() workspaceReply { d, e := readNativeSession(life, socket); return workspaceReply{data: d, err: e} }:
				default:
				}
			}
		case <-o.selectionTick():
			if o.scrollSelection(u.hostDir) {
				dirty()
			}
		case e := <-o.events:
			if u.creating != nil && u.recording == nil {
				switch e.(type) {
				case uv.KeyPressEvent, uv.PasteEvent, uv.MouseClickEvent, uv.MouseWheelEvent:
					u.creating.stay = true
				}
			}
			if u.followLink(e) {
				dirty()
				continue
			}
			if u.paneClickEvent(e) {
				dirty()
			}
			if repaint, message := o.selectionEvent(e); repaint {
				if message != "" {
					u.showMessage(message)
				}
				dirty()
			}
			switch e := e.(type) {
			case uv.KeyPressEvent:
				motionCleared := u.motion.kind != 0 || u.placementNotice != ""
				u.motion = paneMotion{}
				u.placementNotice = ""
				beforeWorkspace, beforeTab, beforeFocus := u.workspace, u.tab, u.focus
				beforeSidebar, beforeZoom := u.sidebarWidth(), u.zoom
				changed := u.key(e.Key())
				if u.workspace != beforeWorkspace || u.tab != beforeTab || u.focus != beforeFocus || u.sidebarWidth() != beforeSidebar || u.zoom != beforeZoom {
					awaitingFrame = true
					awaitingSince = time.Now()
				}
				if u.wantDetach {
					return nil
				}
				if changed || motionCleared {
					dirty()
				}
			case uv.PasteEvent:
				if u.motion.kind != 0 || u.placementNotice != "" {
					u.motion = paneMotion{}
					u.placementNotice = ""
					dirty()
				}
				if u.copy != nil {
					if u.copy.searching {
						u.copy.searchText(e.Content)
						dirty()
					}
				} else if u.menu != nil {
					u.pickerQuery(e.Content)
					dirty()
				} else if u.workflowRun == nil && u.draft == nil && !u.sidebarFocused && !u.prefixPending {
					before := u.message
					if u.send(paneInput{text: e.Content, paste: true}) || u.message != before {
						dirty()
					}
				}
			case uv.MouseWheelEvent:
				if u.scrollPane(e) {
					dirty()
				}
			case uv.FocusEvent:
				u.outerBlurred = false
				dirty()
			case uv.BlurEvent:
				u.motion = paneMotion{}
				u.outerBlurred = true
				dirty()
			}
		}
	}
}
func readNativeSession(ctx context.Context, socket string) (core.NativeSession, error) {
	var data core.NativeSession
	raw, err := rpc.Call(ctx, socket, "native.session", json.RawMessage(`{}`), rpc.Meta{})
	if err == nil {
		err = json.Unmarshal(raw, &data)
	}
	return data, err
}
func shaRequest(id string) []byte { s := sha256.Sum256([]byte(id)); return s[:16] }
func requestID() string           { var b [16]byte; _, _ = rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func (u *workspaceUI) saved() *core.SavedBuffer {
	for i := range u.data.Buffers.Buffers {
		b := &u.data.Buffers.Buffers[i]
		if b.Buffer.WorkspaceID == u.workspace {
			return b
		}
	}
	return nil
}
func (u *workspaceUI) currentTab() buffer.Tab {
	if u.draft != nil {
		return *u.draft
	}
	if b := u.saved(); b != nil {
		for _, t := range b.Buffer.Tabs {
			if t.ID == u.tab {
				return t
			}
		}
	}
	return buffer.Tab{ID: "empty", Name: "Empty"}
}
func firstLeaf(t buffer.Tab) string {
	if t.Root == "" {
		return ""
	}
	id := t.Root
	for range len(t.Nodes) + 1 {
		for _, n := range t.Nodes {
			if n.ID == id {
				if n.Kind != "split" {
					return id
				}
				id = n.Children[0]
				break
			}
		}
	}
	return ""
}
func (u *workspaceUI) chooseTab(id string) {
	u.sidebarFocused = false
	if u.tab != "" && u.focus != "" {
		u.rememberSelection()
	}
	u.draft = nil
	u.zoom = false
	u.prefixPending = false
	b := u.saved()
	if b == nil {
		return
	}
	if len(b.Buffer.Tabs) == 0 {
		u.tab = ""
		u.focus = ""
		return
	}
	u.tab = b.Buffer.Tabs[0].ID
	for _, t := range b.Buffer.Tabs {
		if t.ID == id {
			u.tab = id
		}
	}
	u.focus = firstLeaf(u.currentTab())
	if state := u.selections[u.workspace]; state != nil {
		focus := state.Focus[u.tab]
		if slices.ContainsFunc(u.currentTab().Nodes, func(n buffer.Node) bool { return n.ID == focus && n.Kind != "split" }) {
			u.focus = focus
		}
	}
}

func (u *workspaceUI) closePanes() {
	for _, p := range u.panes {
		p.retire()
	}
	u.panes = map[string]*livePane{}
}
func (u *workspaceUI) claimView() {
	u.claimViewWithTakeover(false)
}
func (u *workspaceUI) claimViewWithTakeover(takeover bool) {
	oldPanes := []*livePane{}
	for _, p := range u.panes {
		oldPanes = append(oldPanes, p)
	}
	u.closePanes()
	u.viewEpoch++
	epoch := u.viewEpoch
	old := u.view
	oldCancel := u.claimCancel
	if old == nil && oldCancel != nil {
		oldCancel()
	}
	u.view = nil
	claimCtx, claimCancel := context.WithCancel(u.ctx)
	u.claimCancel = claimCancel
	wid, readOnly := u.workspace, u.readOnly
	host := u.data.Host
	host.Terminals = nil
	independent := old != nil && old.Claim.WorkspaceID != wid && !readOnly
	nextTab := u.currentTab()
	for _, pane := range oldPanes {
		for _, node := range nextTab.Nodes {
			if node.TerminalID != "" && node.TerminalID == pane.target.TerminalID {
				independent = false
			}
		}
	}
	u.views.Add(1)
	go func() {
		defer u.views.Done()
		retired := make(chan struct{})
		retire := func() {
			defer close(retired)
			for _, p := range oldPanes {
				select {
				case <-p.done:
				case <-u.ctx.Done():
				}
			}
			if old != nil {
				old.Close()
			}
			if oldCancel != nil {
				oldCancel()
			}
		}
		if old != nil && old.Claim.WorkspaceID != wid && !readOnly {
			// Different buffers have independent view claims. Acquire the next
			// claim while queued input drains; shared-terminal publication still
			// waits for those readers. Same-buffer acquisition waits for release.
			go retire()
		} else {
			retire()
		}
		var v *terminal.View
		var err error
		if !readOnly {
			for attempt := 0; attempt < 20; attempt++ {
				if takeover {
					v, err = terminal.TakeoverView(claimCtx, u.hostDir, wid)
				} else {
					v, err = terminal.OpenViewKnown(claimCtx, u.hostDir, wid, host)
				}
				if err == nil {
					break
				}
				var coded *command.Error
				if !errors.As(err, &coded) || coded.Code != "writer_busy" {
					break
				}
				select {
				case <-claimCtx.Done():
					err = claimCtx.Err()
					attempt = 20
				case <-time.After(50 * time.Millisecond):
				}
			}
		}
		if err != nil {
			claimCancel()
		}
		if !independent {
			<-retired
		}
		select {
		case u.viewReplies <- viewReply{epoch: epoch, view: v, err: err}:
		case <-u.ctx.Done():
			if v != nil {
				v.Close()
			}
		}
		// Independent terminals keep their own ordered input queues. Their
		// retirement need not delay the next buffer's first frame, but remains
		// joined before this worker (or the UI's shutdown) completes.
		<-retired
	}()
}
func (u *workspaceUI) resize() error {
	u.press = panePress{}
	u.paintedScreen = nil
	w, h, err := u.outer.resize()
	if err != nil {
		return err
	}
	u.width, u.height = w, h
	u.reconcile()
	return nil
}
func (u *workspaceUI) reconcile() {
	if (u.removingID != "" && u.workspace == u.removingID) || (u.saved() == nil && u.draft == nil) {
		u.closePanes()
		u.geometry = buffer.Geometry{}
		return
	}
	tab := u.currentTab()
	focus := u.focus
	if !slices.ContainsFunc(tab.Nodes, func(n buffer.Node) bool { return n.ID == focus && n.Kind != "split" }) {
		focus = ""
	}
	geometry, err := buffer.Arrange(tab, u.contentArea(), focus, u.zoom, buffer.Size{Width: minPaneColumns, Height: 6})
	if err != nil {
		u.message = err.Error()
		return
	}
	u.geometry = geometry
	if u.motion.kind != 0 && placementByID(geometry, u.motion.target.PaneID) != u.motion.target {
		u.motion = paneMotion{}
	}
	columns := u.data.Host.ScreenColumnLimit()
	wanted := map[string]bool{}
	for _, place := range geometry.Panes {
		if place.Placeholder {
			continue
		}
		var binding terminal.Binding
		for _, b := range u.data.Bindings {
			if b.TerminalID == place.TerminalID {
				binding = b
			}
		}
		if binding.Location != (buffer.Location{WorkspaceID: u.workspace, TabID: u.tab, PaneID: place.PaneID}) {
			continue
		}
		var info terminal.Info
		for _, i := range u.data.Host.Terminals {
			if i.TerminalID == place.TerminalID {
				info = i
			}
		}
		if info.Generation < 1 || info.HostEpoch != u.data.Host.Epoch || (info.State != "running" && info.State != "exited") {
			continue
		}
		if !u.readOnly && u.view == nil {
			continue
		}
		wanted[place.PaneID] = true
		p := u.panes[place.PaneID]
		if p != nil && (p.binding != binding || p.target.Generation != info.Generation) {
			p.cancel()
			delete(u.panes, place.PaneID)
			p = nil
		}
		if p == nil {
			ctx, cancel := context.WithCancel(u.ctx)
			p = &livePane{ctx: ctx, cancel: cancel, queue: make(chan paneInput, 32), done: make(chan struct{}), placement: place, binding: binding, target: terminal.Target{TerminalID: info.TerminalID, Generation: info.Generation}}
			u.panes[place.PaneID] = p
			view := ""
			if u.view != nil {
				view = u.view.Claim.Token
			}
			if !u.readOnly && info.State == "running" {
				size := paneTerminalSize(place.Rect, columns)
				p.desiredResize = 1
				p.initialSize = paneInput{width: size.Width, height: size.Height, resizeID: 1}
				p.initialHost = u.data.Host
				p.initialHost.Terminals = nil
			}
			go p.run(u.hostDir, view, u.readOnly, u.notify, u.retryResize)
		} else if p.placement.Rect != place.Rect {
			p.scroll = nil
			oldRect := p.placement.Rect
			p.placement = place
			size := paneTerminalSize(place.Rect, columns)
			if !u.readOnly && info.State == "running" && paneTerminalSize(oldRect, columns) != size {
				if !p.resize(size.Width, size.Height) {
					p.placement.Rect = oldRect
					u.message = "Pane input queue is full; resize pending"
				}
			}
		}
	}
	for id, p := range u.panes {
		if !wanted[id] {
			p.retire()
			delete(u.panes, id)
		}
	}
}

// framesReady distinguishes a current screen from an intermediate connecting
// view. It never treats a cached screen from another binding as authoritative.
func (u *workspaceUI) framesReady() bool {
	for _, place := range u.geometry.Panes {
		if place.Placeholder {
			continue
		}
		active := false
		for _, info := range u.data.Host.Terminals {
			if info.TerminalID == place.TerminalID && info.HostEpoch == u.data.Host.Epoch && (info.State == "running" || info.State == "exited") {
				active = true
				break
			}
		}
		if !active {
			continue
		}
		p := u.panes[place.PaneID]
		if p == nil {
			return u.viewError
		}
		s, geometry, err, ready := p.readFor(place)
		if err != nil {
			continue
		}
		if s == nil || !ready || s.Screen.Geometry < geometry {
			return false
		}
	}
	return true
}

// send reports whether accepted input returned the pane to live output.
func (u *workspaceUI) send(in paneInput) bool {
	if u.pending {
		u.message = "Layout change pending; this input was not sent"
		return false
	}
	if u.readOnly {
		return false
	}
	p := u.panes[u.focus]
	if p == nil {
		u.message = "Pane is not ready; this input was not sent"
		return false
	}
	select {
	case <-p.done:
		u.message = "Pane connection closed; reconnect through pane actions"
		return false
	default:
	}
	select {
	case p.queue <- in:
		return p.resumeLive()
	default:
		u.message = "Input queue full; this key was not sent"
	}
	return false
}

func (u *workspaceUI) args() core.PaneArgs {
	a := core.PaneArgs{RequestID: requestID(), WorkspaceID: u.workspace, ExpectedRevisions: map[string]int64{}}
	if u.workflowStep != nil && u.workflowStep.issued {
		a.RequestID = u.workflowStep.call.ID
	}
	if b := u.saved(); b != nil {
		a.ExpectedRevisions[u.workspace] = b.Revision
	}
	if u.view != nil {
		a.View = u.view.Claim.Token
	}
	return a
}
func (u *workspaceUI) submit(method string, args core.PaneArgs, focus string) {
	if _, affected := args.ExpectedRevisions[u.removingID]; u.removingID != "" && (affected || u.workspace == u.removingID) {
		u.message = "Worktree removal in progress"
		return
	}
	if u.readOnly || u.view == nil {
		u.message = "Writable view required"
		return
	}
	if u.pending {
		u.message = "Wait for the pending operation"
		return
	}
	raw, err := json.Marshal(args)
	if err != nil {
		u.message = err.Error()
		return
	}
	wid, tab := u.workspace, u.tab
	motion := motionForMutation(method, args.Change.Operation)
	record := u.recordSubmission(method, args)
	panes := []*livePane{}
	for _, p := range u.panes {
		panes = append(panes, p)
	}
	task := func() workspaceReply {
		for _, p := range panes {
			if err := p.quiesce(u.ctx); err != nil {
				return workspaceReply{err: err, mutation: true}
			}
		}
		_, err := rpc.Call(u.ctx, u.socket, method, raw, rpc.Meta{})
		var d core.NativeSession
		if err == nil {
			d, err = readNativeSession(u.ctx, u.socket)
		}
		return workspaceReply{data: d, err: err, mutation: true, focus: focus, workspace: wid, tab: tab, then: record, motion: motion}
	}
	select {
	case u.requests <- task:
		u.pending = true
		u.message = "Applying…"
	default:
		u.message = "Control request pending; try again"
	}
}

// key reports whether the workbench changed. A forwarded key waits for the
// program's next screen; painting the old screen adds work to the input path.
func (u *workspaceUI) key(k uv.Key) bool {
	if u.keys == nil {
		u.keys, _ = buildKeymap(u.config)
	}
	name := keyName(k)
	if id, ok := u.keys.keys[name]; ok && id == "detach" {
		u.dispatch(id)
		return true
	}
	if u.workflowRun != nil {
		if k.Code == 'g' && k.Mod == uv.ModCtrl || u.keys.keys[name] == "macro.cancel" {
			u.cancelWorkflow()
			return true
		}
		if u.keys.keys[name] == "config.reload" {
			u.reloadConfig()
			return true
		}
		if u.menu != nil {
			u.pickerKey(k)
			return true
		}
		u.message = "Workflow owns workspace keys · C-g cancels queued steps"
		return true
	}
	if u.copy != nil {
		u.copyKey(k)
		return true
	}
	if u.menu != nil {
		u.pickerKey(k)
		return true
	}
	if u.draft != nil {
		u.resizeKey(k)
		return true
	}
	if u.prefixPending {
		u.prefixPending = false
		if k.Code == uv.KeyEscape {
			return true
		}
		if name == u.keys.prefix {
			u.sendPrefixInput(u.prefixKey)
			return true
		}
		candidate := k
		candidate.Mod |= uv.ModAlt
		if id, ok := u.keys.keys[keyName(candidate)]; ok {
			u.dispatch(id)
			return true
		}
		u.sendPrefixInput(u.prefixKey)
		u.sendPrefixInput(k)
		return true
	}
	if u.keys.prefix != "" && name == u.keys.prefix {
		u.prefixPending = true
		u.prefixKey = k
		u.prefixPane = u.panes[u.focus]
		u.message = ""
		return true
	}
	if id, ok := u.keys.keys[name]; ok {
		u.dispatch(id)
		return true
	}
	if u.sidebarFocused {
		u.sidebarKey(k)
		return true
	}
	if k.Code == uv.KeyEscape && k.Mod == 0 {
		resumed := false
		for _, pane := range u.panes {
			if pane.resumeLive() {
				resumed = true
			}
		}
		if resumed {
			return true
		}
	}
	if k.Code == uv.KeyEnter {
		for _, n := range u.currentTab().Nodes {
			if n.ID == u.focus && n.Kind == "placeholder" {
				u.returnPane()
				return true
			}
		}
	}
	key := k
	before := u.message
	return u.send(paneInput{key: &key}) || u.message != before
}
func (u *workspaceUI) sendPrefixInput(k uv.Key) {
	p := u.prefixPane
	if p == nil || p != u.panes[u.focus] || u.pending || u.readOnly || u.sidebarFocused || u.menu != nil || u.draft != nil {
		u.message = "Prefix input cancelled after focus changed"
		return
	}
	select {
	case <-p.done:
		u.message = "Prefix input cancelled; pane connection closed"
		return
	default:
	}
	select {
	case p.queue <- paneInput{key: &k}:
		p.resumeLive()
	default:
		u.message = "Input queue full; prefix input was not sent"
	}
}

func (u *workspaceUI) focusDirection(direction rune, move bool) {
	tab := u.currentTab()
	if !slices.ContainsFunc(tab.Nodes, func(n buffer.Node) bool { return n.ID == u.focus && n.Kind != "split" }) {
		if !move {
			u.focus = firstLeaf(tab)
			u.reconcile()
		} else {
			u.message = "Choose a pane before moving it"
		}
		return
	}
	g, err := buffer.Arrange(tab, buffer.Rect{Width: 10000, Height: 10000}, u.focus, false, buffer.Size{Width: 1, Height: 1})
	if err != nil {
		return
	}
	var from buffer.Placement
	for _, p := range g.Panes {
		if p.PaneID == u.focus {
			from = p
		}
	}
	best := ""
	distance := int64(1 << 62)
	for _, p := range g.Panes {
		if p.PaneID == u.focus {
			continue
		}
		dx := (p.Rect.X*2 + p.Rect.Width) - (from.Rect.X*2 + from.Rect.Width)
		dy := (p.Rect.Y*2 + p.Rect.Height) - (from.Rect.Y*2 + from.Rect.Height)
		if (direction == 'h' && dx >= 0) || (direction == 'l' && dx <= 0) || (direction == 'j' && dy <= 0) || (direction == 'k' && dy >= 0) {
			continue
		}
		d := int64(dx)*int64(dx) + int64(dy)*int64(dy)
		if d < distance {
			best, distance = p.PaneID, d
		}
	}
	if best == "" {
		return
	}
	if !move {
		u.focus = best
		u.reconcile()
		return
	}
	a := u.args()
	axis := "columns"
	if direction == 'j' || direction == 'k' {
		axis = "rows"
	}
	a.Change = buffer.Change{Operation: "move", TabID: u.tab, PaneID: u.focus, TargetPaneID: best, SplitID: "split_" + a.RequestID, Axis: axis, Ratio: 50, Before: direction == 'h' || direction == 'k'}
	u.submit("pane.edit", a, u.focus)
}
func (u *workspaceUI) resizeKey(k uv.Key) {
	if k.Code == uv.KeyEscape {
		u.draft = nil
		u.reconcile()
		u.message = "Resize cancelled"
		return
	}
	if k.Code == uv.KeyEnter {
		change := u.resizeChange
		u.draft = nil
		u.reconcile()
		if change.SplitID != "" {
			a := u.args()
			a.Change = change
			u.submit("pane.edit", a, "")
		}
		return
	}
	axis := ""
	delta := 5
	switch k.Code {
	case uv.KeyLeft:
		axis = "columns"
		delta = -5
	case uv.KeyRight:
		axis = "columns"
	case uv.KeyUp:
		axis = "rows"
		delta = -5
	case uv.KeyDown:
		axis = "rows"
	default:
		return
	}
	// Follow parents from the focused leaf, choosing its nearest matching axis.
	id := u.focus
	for range len(u.draft.Nodes) {
		found := false
		for i, n := range u.draft.Nodes {
			if n.Kind == "split" && slices.Contains(n.Children, id) {
				found = true
				if n.Axis == axis {
					if u.resizeChange.SplitID != "" && u.resizeChange.SplitID != n.ID {
						u.message = "Save this split before resizing another axis"
						return
					}
					u.draft.Nodes[i].Ratio = max(5, min(95, n.Ratio+delta))
					u.resizeChange = buffer.Change{Operation: "resize", TabID: u.tab, SplitID: n.ID, Ratio: u.draft.Nodes[i].Ratio}
					u.reconcile()
					return
				}
				id = n.ID
				break
			}
		}
		if !found {
			return
		}
	}
}
func (u *workspaceUI) bufferPicker() {
	add := menuItem{label: "New worktree…", action: "buffer.new", meta: u.keyHint("buffer.new")}
	if u.creating != nil {
		add.disabled = "A worktree is already being created"
	} else if u.createRecovery != nil {
		add.label = "Review worktree setup…"
	} else if u.readOnly || u.view == nil {
		add.disabled = "Writable view required to create a worktree"
	}
	items := []menuItem{add}
	entries := u.recentEntries()
	canResume := u.config.ResumeAgent() != ""
	repos := map[string]bool{}
	for _, entry := range entries {
		repos[entry.Repo] = true
	}
	for _, entry := range entries {
		entry := entry
		label := entry.Label
		if entry.ID == u.workspace {
			label += " ●"
		}
		state := entry.State
		if state == "available" {
			state = ""
		}
		disabled := ""
		if entry.Unopened {
			state = "unopened"
			if u.readOnly || u.view == nil {
				disabled = "Writable view required to open worktree"
			}
		}
		if len(repos) > 1 {
			repo := filepath.Base(entry.Repo)
			if repo == "." || repo == "" {
				repo = "Repository"
			}
			state = strings.TrimSuffix(repo+" · "+state, " · ")
		}
		item := menuItem{label: label, meta: state, detail: entry.Path, disabled: disabled, search: entry.Path + " " + entry.Repo + " " + entry.ID + " " + entry.Branch, run: func() { u.openWorktree(entry) }}
		if entry.Unopened && disabled == "" && canResume {
			item.resume = func() { u.openWorktreeWithAgent(entry, true) }
			if slices.Contains(u.history, entry.ID) {
				item.resumeHint = "Enter resumes the agent"
			}
		}
		items = append(items, item)
	}
	// Keep Enter as the quick switch. Up reaches creation in one keypress.
	u.menu = &picker{title: "Switch worktree", items: items, selected: min(1, len(entries)), shortcut: add.action}
}

func (u *workspaceUI) returnPane() {
	for _, n := range u.currentTab().Nodes {
		if n.ID == u.focus && n.LoanID != "" {
			a := u.args()
			a.LoanID = n.LoanID
			for _, b := range u.data.Buffers.Buffers {
				for _, l := range b.Buffer.Loans {
					if l.ID == n.LoanID {
						for _, x := range u.data.Buffers.Buffers {
							if x.Buffer.WorkspaceID == l.Source.WorkspaceID || x.Buffer.WorkspaceID == l.Destination.WorkspaceID {
								a.ExpectedRevisions[x.Buffer.WorkspaceID] = x.Revision
							}
						}
					}
				}
			}
			u.submit("terminal.return", a, "")
			return
		}
	}
	u.message = "Focused pane has no active loan"
}
func (u *workspaceUI) placementChange() buffer.Change {
	change := buffer.Change{TabID: u.tab}
	if u.currentTab().Root != "" {
		change.TargetPaneID = u.focus
		change.SplitID = "split_" + requestID()
		change.Axis = "columns"
		change.Ratio = 50
	}
	return change
}

type programPicker uint8

const (
	splitPrograms programPicker = iota
	mergePrograms
	borrowPrograms
)

func (u *workspaceUI) splitRecipe(name string, program nativeconfig.Program, resume bool) {
	w, ok := u.workspaces[u.workspace]
	if !ok {
		u.message = "Workspace directory unavailable"
		return
	}
	definition, err := program.Resolve(u.workspace, w.Path, resume)
	if err != nil {
		u.message = err.Error()
		return
	}
	a := u.args()
	a.Definition = &definition
	a.Recipe = name
	a.Change = u.placementChange()
	u.submit("pane.split", a, "pane_"+fmt.Sprintf("%x", shaRequest(a.RequestID)))
}

func (u *workspaceUI) splitMenu(mode programPicker) {
	items := []menuItem{}
	selected := 0
	if mode == splitPrograms {
		focused := placementByID(u.geometry, u.focus)
		preferred := u.recipeFor(focused.TerminalID)
		addProgram := func(name, label string, program nativeconfig.Program) {
			item := menuItem{label: "Start " + label, detail: program.FreshArgv[0], search: name, run: func() {
				u.splitRecipe(name, program, false)
			}}
			if program.Role == "agent" && len(program.ResumeArgv) > 0 && !u.readOnly && u.view != nil {
				item.resume = func() {
					u.menu = &picker{title: "Resume in a new pane?", choicesOnly: true,
						summary: []string{"Another agent may be using the same conversation."},
						items: []menuItem{
							{label: "Cancel"},
							{label: "Resume " + label, run: func() { u.splitRecipe(name, program, true) }},
						}}
				}
			}
			items = append(items, item)
		}
		for _, name := range u.config.Names() {
			if name == preferred {
				selected = len(items)
			}
			addProgram(name, u.configuredProgramLabel(name), u.config.Programs[name])
		}
		for _, program := range u.config.ExtraSplitAgents() {
			// Only configured programs have a recipe to persist and replay.
			label := programName(program.FreshArgv[0])
			if preferred == "" && label == u.programLabel(focused.TerminalID) {
				selected = len(items)
			}
			addProgram("", label, program)
		}
	}
	var otherWorktrees []menuItem
	for _, saved := range u.data.Buffers.Buffers {
		wid := saved.Buffer.WorkspaceID
		if wid == u.removingID || mode == borrowPrograms && wid == u.workspace {
			continue
		}
		for i, tab := range saved.Buffer.Tabs {
			for _, node := range tab.Nodes {
				if node.Kind != "pane" || node.LoanID != "" || wid == u.workspace && tab.ID == u.tab {
					continue
				}
				source := buffer.Location{WorkspaceID: wid, TabID: tab.ID, PaneID: node.ID}
				revision := saved.Revision
				state := "not started"
				for _, info := range u.data.Host.Terminals {
					if info.TerminalID == node.TerminalID {
						state = info.State
					}
				}
				availability := ""
				if slices.Contains(u.data.Writers, node.TerminalID) {
					availability = "writer active"
				}
				verb := "Borrow "
				if wid == u.workspace {
					verb = "Merge "
				}
				owner := fmt.Sprintf("Tab %d", i+1)
				if wid != u.workspace {
					owner = u.workspaceLabel(wid)
				}
				search := wid + " " + node.TerminalID + " " + tab.Name + " " + u.programLabel(node.TerminalID)
				if w, ok := u.workspaces[wid]; ok {
					search += " " + w.Path + " " + w.RepositoryPath + " " + w.Branch
				}
				name := u.programLabel(node.TerminalID)
				if name == "" {
					name = tab.Name
				}
				if state == "running" {
					state = ""
				}
				meta := owner
				for _, status := range []string{state, availability} {
					if status != "" {
						meta += " · " + status
					}
				}
				label := name
				if mode == splitPrograms {
					label = verb + label
				}
				item := menuItem{label: label, meta: meta, detail: u.locationLabel(source), search: search, run: func() {
					a := u.args()
					a.Source = source
					a.Destination = buffer.Location{WorkspaceID: u.workspace, TabID: u.tab, PaneID: "pane_" + a.RequestID}
					a.ExpectedRevisions[source.WorkspaceID] = revision
					a.Change = u.placementChange()
					method := "terminal.borrow"
					if source.WorkspaceID == u.workspace {
						method = "tab.merge"
					}
					u.submit(method, a, a.Destination.PaneID)
				}}
				if wid == u.workspace {
					items = append(items, item)
				} else {
					otherWorktrees = append(otherWorktrees, item)
				}
			}
		}
	}
	items = append(items, otherWorktrees...)
	title, empty := "Split pane", "No available programs"
	switch mode {
	case borrowPrograms:
		title, empty = "Borrow a program", "No programs available in other worktrees"
	case mergePrograms:
		title, empty = "Merge a program", "No programs available in other tabs or worktrees"
	}
	u.menu = &picker{title: title, items: items, selected: selected, empty: empty, preview: true}
}
func (u *workspaceUI) paneMenu() {
	items := []menuItem{
		{label: "Hide focused pane (keeps program running)", action: "pane.hide"},
		{label: "Merge a program from another tab or worktree", action: "pane.merge", meta: u.keyHint("pane.merge")},
		{label: "Return borrowed / merged pane", action: "pane.return", meta: u.keyHint("pane.return")},
		{label: "Move pane left", action: "pane.move-left"},
		{label: "Move pane right", action: "pane.move-right"},
		{label: "Close focused pane and stop program...", action: "pane.stop"},
		{label: "Close focused pane and force stop program...", action: "pane.force-stop"},
	}
	for _, n := range u.currentTab().Nodes {
		if n.ID != u.focus || n.Kind != "pane" {
			continue
		}
		for _, info := range u.data.Host.Terminals {
			if info.TerminalID == n.TerminalID && info.State != "running" && info.State != "starting" {
				items = append([]menuItem{{label: "Restart this " + info.State + " program...", action: "pane.restart"}}, items...)
			}
		}
	}

	if b := u.saved(); b != nil {
		for _, t := range b.Buffer.Terminals {
			placed := false
			for _, tab := range b.Buffer.Tabs {
				for _, n := range tab.Nodes {
					if n.TerminalID == t.ID {
						placed = true
					}
				}
			}
			if !placed {
				tid := t.ID
				label := u.programLabel(tid)
				if label == "" {
					label = "program"
				}
				items = append(items, menuItem{label: "Restore " + label, detail: tid, search: "restore hidden", mutates: true, run: func() {
					a := u.args()
					a.Change = u.placementChange()
					a.Change.Operation = "place"
					a.Change.TerminalID = tid
					a.Change.PaneID = "pane_" + a.RequestID
					u.submit("pane.edit", a, a.Change.PaneID)
				}})
			}
		}
		for i, t := range b.Buffer.Tabs {
			if t.ID == u.tab {
				if i > 0 {
					position := i - 1
					items = append(items, menuItem{label: "Move this tab left", mutates: true, run: func() { a := u.args(); a.Change.TabID = u.tab; a.Position = position; u.submit("tab.reorder", a, "") }})
				}
				if i+1 < len(b.Buffer.Tabs) {
					position := i + 1
					items = append(items, menuItem{label: "Move this tab right", mutates: true, run: func() { a := u.args(); a.Change.TabID = u.tab; a.Position = position; u.submit("tab.reorder", a, "") }})
				}
			}
		}
	}
	items = append(items, menuItem{label: "Reconnect pane streams (same programs)", action: "view.reconnect"})
	if !u.readOnly {
		items = append(items, menuItem{label: "Take over writable view (confirm)", action: "view.takeover"})
	}
	for i := range items {
		mutates := items[i].mutates
		for _, a := range u.keys.actions {
			if a.ID == items[i].action {
				mutates = a.Mutates
			}
		}
		if mutates && (u.readOnly || u.view == nil) {
			items[i].disabled = "Writable view required"
			items[i].label += " (read only)"
		}
	}
	u.menu = &picker{title: "Pane actions", items: items}
}
func (u *workspaceUI) confirmStop(force bool) {
	p := u.panes[u.focus]
	if p == nil {
		u.message = "No live focused program"
		return
	}
	target := p.target
	wid, tab, pane := u.workspace, u.tab, u.focus
	a := u.args()
	a.Target, a.Force = &target, force
	a.Change = buffer.Change{TabID: tab, PaneID: pane}
	for _, n := range u.currentTab().Nodes {
		if n.ID == pane && n.LoanID != "" {
			for _, saved := range u.data.Buffers.Buffers {
				for _, loan := range saved.Buffer.Loans {
					if loan.ID == n.LoanID {
						a.ExpectedRevisions[saved.Buffer.WorkspaceID] = saved.Revision
					}
				}
			}
		}
	}
	label := "Close pane and stop program"
	if force {
		label = "Close pane and force stop program"
	}
	cancelClose := func() {
		if u.workflowStep != nil {
			u.finishWorkflowStep(fmt.Errorf("close cancelled"))
		}
	}
	recordClose := u.recordSubmission("pane.close", a)
	u.menu = &picker{title: "Close this pane? Unsaved work may be lost", cancel: cancelClose, items: []menuItem{{label: "Cancel", run: cancelClose}, {label: label, danger: true, run: func() {
		if u.readOnly || u.view == nil || u.pending {
			return
		}
		raw, _ := json.Marshal(a)
		select {
		case u.requests <- func() workspaceReply {
			// The host's placement fence drains and revokes the affected writer;
			// a disconnected pane stream must not prevent an explicit close.
			_, err := rpc.Call(u.ctx, u.socket, "pane.close", raw, rpc.Meta{})
			var d core.NativeSession
			if err == nil {
				d, err = readNativeSession(u.ctx, u.socket)
			}
			return workspaceReply{data: d, err: err, mutation: true, then: func(err error) {
				if recordClose != nil {
					recordClose(err)
				}
				if err != nil {
					// An aborted close may already have fenced this stream. Reattach
					// its current generation so a refused stop leaves a usable pane.
					if u.workspace == wid && u.panes[pane] == p {
						p.cancel()
						delete(u.panes, pane)
						u.reconcile()
					}
					return
				}
				if u.workspace != wid || u.tab != tab || u.focus != pane {
					return
				}
				u.zoom = false
				u.focus = firstLeaf(u.currentTab())
				if u.focus == "" {
					if saved := u.saved(); saved != nil {
						for _, other := range saved.Buffer.Tabs {
							if firstLeaf(other) != "" {
								u.chooseTab(other.ID)
								break
							}
						}
					}
				}
				u.reconcile()
			}}
		}:
			u.pending = true
			u.message = "Closing pane…"
		default:
			u.message = "Control request pending"
		}
	}}}}
}
func (u *workspaceUI) help() { u.actionMenu(true) }

// Successful operations briefly replace the idle hints. Errors and partial
// opens stay visible, even when they arrive before an earlier notice expires.
func (u *workspaceUI) showWorktreeNotice(text string) {
	u.message, u.worktreeNotice = text, text
	u.worktreeNoticeUntil = time.Now().Add(4 * time.Second)
}

func (u *workspaceUI) clearWorktreeNotice() {
	if u.message == u.worktreeNotice {
		u.message = ""
	}
	u.worktreeNotice, u.worktreeNoticeUntil = "", time.Time{}
}

// Only schedule elapsed-time updates while progress is visible.
func (u *workspaceUI) progressStart() time.Time {
	if u.detachAnyway || u.copy != nil {
		return time.Time{}
	}
	if u.creating != nil {
		return u.creating.started
	}
	if u.removalStatus != "" {
		return u.removalStarted
	}
	return time.Time{}
}

func (u *workspaceUI) paint() error {
	u.syncFocus()
	screen := u.outer.screen
	clear(u.outer.selectable)
	u.outer.selectable = u.outer.selectable[:0]
	if u.copy != nil {
		u.paintedScreen = nil
		u.paintCopy(screen)
		if v := u.copy; v.history != nil && !v.searching {
			rows := min(u.height-2, len(v.history.Lines)-v.top)
			src := selectionSource{area: uv.Rect(0, 1, u.width, rows), history: v.history, top: v.top, left: v.left, directory: v.directory}
			src.paintLinks(screen)
			u.outer.selectable = append(u.outer.selectable, src)
		}
		return u.outer.render()
	}
	u.layout = &chromeLayout{bar: u.tabBar(), loans: u.loanSources()}
	defer func() { u.layout = nil }()
	u.prepareCanvas(screen)
	u.paintChrome(screen)
	framed := u.framePanes()
	if !framed {
		u.paintPaneDividers(screen)
	}
	cursorDrawn := false
	for i, place := range u.geometry.Panes {
		u.paintPaneHeading(screen, place, framed)
		u.paintPaneMotion(screen, place, framed)
		rect := paneContentRect(place.Rect)
		p := u.panes[place.PaneID]
		label, detail := "Terminal unavailable", ""
		noticeKind := "muted"
		if !u.readOnly && u.view == nil {
			label = "Input unavailable"
		}
		for _, info := range u.data.Host.Terminals {
			if info.TerminalID == place.TerminalID && info.State != "running" && info.State != "exited" {
				label = info.State
				if info.State != "starting" && !u.readOnly {
					detail = u.keyHint("pane.actions") + " restart"
				}
			}
		}
		if place.Placeholder {
			title, detail := u.placeholderText(place.TerminalID)
			u.paintEmptyPane(screen, rect, title, detail)
			continue
		}
		if p != nil {
			f := u.painted[i]
			frame := f.snapshot
			if f.err != nil {
				label = f.err.Error()
				detail = u.keyHint("pane.actions") + " pane actions"
				noticeKind = "error"
			} else if f.ready {
				w, h := min(rect.Width, frame.Screen.Columns), min(rect.Height, frame.Screen.Height)
				scrolled := p.paintScroll(screen, frame.Screen, rect.X, rect.Y, w, h)
				if !scrolled && !f.reuse {
					grid := frame.Screen
					grid.Cells = grid.Cells[f.skipTop*grid.Columns:]
					paintCells(screen, grid, rect.X, rect.Y+f.skipTop, w, h-f.skipTop-f.skipBottom)
				}
				if u.menu == nil && u.draft == nil {
					src := selectionSource{pane: p, area: uv.Rect(rect.X, rect.Y, w, h), frame: &frame.Screen, directory: frame.Directory}
					if scrolled {
						src.history = p.scroll.history
						src.top = len(src.history.Lines) - p.scroll.frame.Height - p.scroll.offset
					}
					if !f.reuse {
						// Selection still spans the full pane, including retained rows.
						changed := src
						changed.area.Min.Y += f.skipTop
						changed.area.Max.Y -= f.skipBottom
						changed.top += f.skipTop
						changed.paintLinks(screen)
					}
					if !u.sidebarFocused {
						u.outer.selectable = append(u.outer.selectable, src)
					}
				}
				if scrolled {
					continue
				}
				if place.PaneID == u.focus && u.menu == nil && u.draft == nil && !u.sidebarFocused && !u.readOnly && !frame.Screen.CursorHidden && frame.Screen.CursorX >= 0 && frame.Screen.CursorY >= 0 && frame.Screen.CursorX < w && frame.Screen.CursorY < h && frame.Info.State == "running" {
					shape, blink := uv.CursorShape(frame.Screen.CursorShape), frame.Screen.CursorBlink
					if shape == uv.CursorBlock && blink && u.isAgentTerminal(place.TerminalID) {
						shape, blink = uv.CursorBar, false
					}
					showCursor(screen, rect.X+frame.Screen.CursorX, rect.Y+frame.Screen.CursorY, shape, blink)
					cursorDrawn = true
				}
				continue
			} else if frame == nil {
				label, detail = "Connecting…", ""
			} else {
				label, detail = "Resizing…", ""
			}
		}
		if rect.Height > 0 {
			u.paintPaneNotice(screen, rect, label, detail, noticeKind)
		}
	}
	if len(u.geometry.Panes) == 0 {
		title, detail := "Empty tab", u.keyHint("pane.split")+" start · "+u.keyHint("pane.actions")+" restore"
		if u.removingID != "" && u.workspace == u.removingID {
			title, detail = "Worktree removal in progress", u.keyHint("buffer.pick")+" switch worktrees"
		} else if u.saved() == nil {
			title, detail = "No open buffer", u.keyHint("buffer.pick")+" switch worktrees"
		} else if u.readOnly {
			title = "No panes in this tab · read only"
			detail = u.keyHint("buffer.pick") + " switch buffers · " + u.keyHint("detach") + " detach"
		}
		u.paintEmptyPane(screen, u.contentArea(), title, detail)
	}
	footer := ""
	if u.zoom {
		footer = "Zoomed"
	}
	if u.geometry.Narrow {
		before, after := "pane.left", "pane.right"
		tab := u.currentTab()
		for _, node := range tab.Nodes {
			if node.ID == tab.Root && node.Axis == "rows" {
				before, after = "pane.up", "pane.down"
				break
			}
		}
		focusHint := u.keyHint(actionID(before)) + " / " + u.keyHint(actionID(after)) + " focus"
		footer = u.footerInstructions("One pane visible · "+focusHint, focusHint)
	}
	if u.sidebarFocused {
		footer = u.footerInstructions("↑/↓ select · Enter open · Esc back", "↑/↓ · Enter · Esc")
		if u.width < 18 {
			footer = "Esc back"
		}
	}
	if u.prefixPending {
		footer = "Prefix active; repeat to pass through; Escape cancels"
	}
	if u.placementNotice != "" && footer == "" {
		footer = u.placementNotice
	}
	if footer == "" && u.panes[u.focus] != nil {
		limit := u.data.Host.ScreenColumnLimit()
		if paneContentRect(placementByID(u.geometry, u.focus).Rect).Width > limit {
			footer = fmt.Sprintf("Host pane width limit · %d columns", limit)
		}
	}
	if u.message != "" {
		footer = u.message
	}
	if u.workflowRun != nil {
		footer = "Workflow " + u.workflowRun.name + " · " + u.workflowRun.status.Current + " · C-g cancel"
	}
	if u.recording != nil {
		footer = fmt.Sprintf("Recording %d steps · %s stop", len(u.recording.Steps), u.keyHint("macro.stop"))
		if u.recordStopPending {
			footer = "Finishing recording after the current action"
		}
	}
	progress := u.progressStart()
	if !progress.IsZero() {
		if u.removalStatus != "" {
			footer = strings.TrimSuffix(u.removalStatus+" · "+footer, " · ")
		}
		if job := u.creating; job != nil {
			status := "Creating " + job.answers.branch + "…"
			if job.opening {
				status = "Opening " + job.answers.branch + "…"
			}
			footer = strings.TrimSuffix(status+" · "+footer, " · ")
		}
	}
	if u.readOnly {
		footer = strings.TrimSuffix("READ ONLY · "+footer, " · ")
	}
	hint := u.keyHint("help") + " Keys "
	switchHint := u.keyHint("buffer.pick") + " Switch"
	if !progress.IsZero() {
		// Leave the whole row for the operation on narrow terminals.
		hint = ""
		if elapsed := int(time.Since(progress).Seconds()); elapsed > 0 {
			hint = fmt.Sprintf("%ds", elapsed)
		}
	} else if u.menu != nil {
		hint = ""
	} else if key := u.keyHint("pane.merge"); key != "palette" && !u.readOnly && u.view != nil {
		lead := footer
		if lead == "" {
			lead = switchHint
		}
		withMerge := key + " Merge  " + hint
		if ansi.StringWidth(u.ownedText(" "+lead+"  "+withMerge)) <= u.width {
			hint = withMerge
		}
	}
	if groups := u.footerActivity(footer); len(groups) > 0 {
		u.paintActivityFooter(screen, groups, switchHint, strings.TrimSpace(hint))
	} else {
		if u.menu == nil && footer == "" {
			footer = switchHint + "  " + strings.TrimSpace(hint)
			hint = ""
		}
		u.chromeRow(screen, buffer.Rect{Y: u.height - 1, Width: u.width}, " "+footer, hint, "surface")
	}
	if !cursorDrawn && u.menu == nil {
		hideCursor(screen)
	}
	// At narrow widths the focused sidebar overlays the child content.
	if u.sidebarFocused && u.workspaceLeft() == 0 {
		u.paintSidebar(screen)
	}
	u.paintPicker(screen)

	return u.outer.render()
}
func putText(screen uv.Screen, x, y, width int, text string) {
	putStyledText(screen, x, y, width, text, uv.Style{})
}

func putStyledText(screen uv.Screen, x, y, width int, text string, style uv.Style) {
	// Labels can contain Unicode paths, but no terminal controls or arbitrary
	// multi-cell strings may cross a pane/overlay edge.
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	var cell uv.Cell
	for col := 0; len(text) > 0 && col < width; {
		cluster, w := ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
		if len(cluster) == 0 {
			break
		}
		text = text[len(cluster):]
		if w < 1 {
			continue
		}
		if len(cluster) > 256 || w > 2 {
			cluster = "?"
			w = 1
		}
		if col+w > width {
			break
		}
		cell = uv.Cell{Content: cluster, Width: w, Style: style}
		screen.SetCell(x+col, y, &cell)
		col += w
	}
}

func exitLabel(info terminal.Info) string {
	if info.ExitCode != nil {
		return fmt.Sprint(*info.ExitCode)
	}
	if info.Signal != 0 {
		return fmt.Sprintf("signal %d", info.Signal)
	}
	return "unknown status"
}
