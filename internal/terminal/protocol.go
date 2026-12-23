package terminal

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/dawksh/supertree/internal/command"
)

// Only the temporary framing bytes are pooled. Decoded values and snapshots
// belong to their recipients, including after a subsequent read on this socket.
var frameBuffers = sync.Pool{New: func() any { return new(bytes.Buffer) }}

func releaseFrame(b *bytes.Buffer) {
	if b.Cap() <= 512<<10 {
		b.Reset()
		frameBuffers.Put(b)
	}
}

func writeFrame(w io.Writer, v any) error {
	b := frameBuffers.Get().(*bytes.Buffer)
	defer releaseFrame(b)
	b.Write([]byte{0, 0, 0, 0})
	if err := json.NewEncoder(b).Encode(v); err != nil {
		return err
	}
	// Encode terminates with a newline. Keep the exact Marshal framing used
	// by older hosts, with the length prefix and payload in a single write.
	b.Truncate(b.Len() - 1)
	n := b.Len() - 4
	if n > MaxMessage {
		return failure("resource_limit", "terminal frame exceeds bound")
	}
	binary.BigEndian.PutUint32(b.Bytes(), uint32(n))
	_, err := b.WriteTo(w)
	return err
}

func readFrame(r io.Reader, v any, limit uint32) error {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > limit {
		return failure("invalid_frame", "terminal frame length is invalid")
	}
	b := frameBuffers.Get().(*bytes.Buffer)
	defer releaseFrame(b)
	b.Grow(int(n))
	payload := b.AvailableBuffer()[:n]
	if _, err := io.ReadFull(r, payload); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return failure("invalid_frame", "terminal frame schema is invalid")
	}
	if dec.Decode(new(any)) != io.EOF {
		return failure("invalid_frame", "expected one terminal frame object")
	}
	return nil
}
func responseError(err error) Response {
	var coded *command.Error
	if !errors.As(err, &coded) {
		coded = &command.Error{Code: "host_error", Message: "terminal host operation failed"}
	}
	return Response{Error: coded}
}

// ServeReady owns only the terminal namespace. Canceling a control daemon's
// context is unrelated to this process. Explicit shutdown/context cancellation
// stops this host's own terminal sessions before releasing its namespace lock.
func ServeReady(ctx context.Context, dir string, ready func()) error {
	return ServeReadyWithLimit(ctx, dir, 0, ready)
}

// ServeReadyWithLimit accepts an optional per-epoch terminal limit.
func ServeReadyWithLimit(ctx context.Context, dir string, limit int, ready func()) error {
	dir, err := privateDir(dir, true)
	if err != nil {
		return err
	}
	if err = testScope(dir); err != nil {
		return err
	}
	endpoint, err := listen(dir)
	if err != nil {
		return err
	}
	defer endpoint.Close()
	h, err := loadHostWithLimit(dir, limit)
	if err != nil {
		return err
	}
	defer h.close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var clients sync.WaitGroup
	// Limit active connections even when a peer stops before sending hello.
	// Allow a pane and a view per terminal. Keep separate headroom for
	// control calls even when every stream slot is occupied.
	streams := make(chan struct{}, max(32, 2*h.capacity.Terminals))
	slots := make(chan struct{}, cap(streams)+8)
	go func() { <-ctx.Done(); _ = endpoint.Listener.Close() }()
	defer func() { cancel(); clients.Wait() }()
	if ready != nil {
		ready()
	}
	for {
		conn, err := endpoint.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			conn.Close()
			continue
		}
		clients.Add(1)
		go func() {
			defer clients.Done()
			defer func() { <-slots }()
			defer conn.Close()
			stop := context.AfterFunc(ctx, func() { conn.Close() })
			defer stop()
			hello := false
			for {
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				var req Request
				if readFrame(conn, &req, MaxRequest) != nil {
					return
				}
				streamHello := req.Epoch != "" && (req.Op == "attach" || req.Op == "view")
				if req.Version != ProtocolVersion || req.Namespace != namespace(dir) || (!hello && req.Op != "hello" && req.Op != "hello.compact" && !streamHello) {
					_ = writeFrame(conn, responseError(failure("protocol_mismatch", "terminal host version, namespace or handshake differs; preserve its programs and use its matching client binary")))
					return
				}
				hello = true
				if req.Op == "view" || req.Op == "attach" {
					select {
					case streams <- struct{}{}:
						defer func() { <-streams }()
					default:
						_ = writeFrame(conn, responseError(failure("resource_limit", "too many open terminal connections; detach another client and retry")))
						return
					}
				}
				if req.Op == "view" {
					h.serveView(ctx, conn, req)
					return
				}
				if req.Op == "placement" || req.Op == "placement.prepare" || req.Op == "placement.finish" || req.Op == "placement.abort" {
					result := h.placement(ctx, req)
					if writeFrame(conn, result) != nil {
						return
					}
					continue
				}
				if req.Op == "attach" {
					h.serveAttachment(ctx, conn, req)
					return
				}
				result, shutdown := h.handle(ctx, req)
				err := writeFrame(conn, result)
				if shutdown {
					cancel()
					return
				}
				if err != nil {
					return
				}
			}
		}()
	}
}

// Call opens a fresh authenticated-by-filesystem connection. A lost mutation
// reply is returned to the caller; Call never retries an operation itself.
func Call(ctx context.Context, dir string, req Request) (Response, error) {
	dial := dialHostMetadata
	if req.Op == "hello" {
		dial = dialHost
	}
	conn, hello, err := dial(ctx, dir)
	if err != nil {
		return Response{}, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if req.Op == "hello" {
		return Response{Status: hello}, nil
	}
	if capability := operationCapability(req.Op); capability != "" {
		if err = RequireCapabilities(*hello, capability); err != nil {
			return Response{}, err
		}
	}
	if req.StyledCells && RequireCapabilities(*hello, styledCellsCapability) != nil {
		req.StyledCells = false
	}
	if req.Hyperlinks && RequireCapabilities(*hello, hyperlinkCapability) != nil {
		req.Hyperlinks = false
	}
	req.Version, req.Namespace = ProtocolVersion, hello.Namespace
	if err = writeFrame(conn, req); err != nil {
		return Response{}, failure("delivery_uncertain", "host request delivery is uncertain; reconcile inventory")
	}
	var result Response
	if err = readFrame(conn, &result, MaxMessage); err != nil {
		return result, failure("delivery_uncertain", "host reply was lost; reconcile inventory")
	}
	if result.Error != nil {
		return result, result.Error
	}
	if h := result.History; h != nil && len(h.Links) > 0 && (!req.Hyperlinks || !validLinks(h.Links, MaxColumns, len(h.Lines))) {
		return Response{}, failure("protocol_mismatch", "invalid or unnegotiated history links")
	}
	if f := result.Screen; f != nil && len(f.Links) > 0 && (!req.Hyperlinks || !validLinks(f.Links, f.Columns, f.Height)) {
		return Response{}, failure("protocol_mismatch", "invalid or unnegotiated screen links")
	}
	return result, nil
}

func dialHost(ctx context.Context, dir string) (net.Conn, *Status, error) {
	return dialHostHandshake(ctx, dir, "hello")
}

// Setup needs identity and capabilities, not every retained terminal's status.
// Learn support through the unchanged hello before using the compact handshake.
var compactHosts = struct {
	sync.Mutex
	known map[string]bool
}{known: make(map[string]bool)}

func rememberCompactHost(dir string, supported bool) {
	compactHosts.Lock()
	defer compactHosts.Unlock()
	if !supported {
		delete(compactHosts.known, dir)
		return
	}
	if len(compactHosts.known) >= 64 {
		for key := range compactHosts.known {
			delete(compactHosts.known, key)
			break
		}
	}
	compactHosts.known[dir] = true
}

func dialHostMetadata(ctx context.Context, dir string) (net.Conn, *Status, error) {
	compactHosts.Lock()
	known := compactHosts.known[dir]
	compactHosts.Unlock()
	if !known {
		return dialHost(ctx, dir)
	}
	conn, status, err := dialHostHandshake(ctx, dir, "hello.compact")
	var coded *command.Error
	if errors.As(err, &coded) && coded.Code == "protocol_mismatch" {
		// The loaded host may have changed. This handshake has no effects;
		// renegotiate before dispatching any operation or terminal input.
		rememberCompactHost(dir, false)
		return dialHost(ctx, dir)
	}
	return conn, status, err
}

func dialHostHandshake(ctx context.Context, dir, operation string) (net.Conn, *Status, error) {
	cacheKey := dir
	conn, dir, err := connectHostSocket(ctx, dir)
	if err != nil {
		return nil, nil, err
	}
	ok := false
	defer func() {
		if !ok {
			conn.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	ns := namespace(dir)
	if err = writeFrame(conn, Request{Version: ProtocolVersion, Namespace: ns, Op: operation}); err != nil {
		return nil, nil, err
	}
	var hello Response
	if err = readFrame(conn, &hello, MaxMessage); err != nil {
		return nil, nil, err
	}
	if hello.Error != nil {
		return nil, nil, hello.Error
	}
	if hello.Status == nil || hello.Status.Version != ProtocolVersion || hello.Status.Namespace != ns || !identifier(hello.Status.Epoch) {
		return nil, nil, failure("protocol_mismatch", "terminal host handshake differs; preserve its programs and use the client binary matching the loaded host")
	}
	if operation == "hello" {
		rememberCompactHost(cacheKey, slices.Contains(hello.Status.Capabilities, "compact-hello-v1"))
	}
	ok = true
	return conn, hello.Status, nil
}

func connectHostSocket(ctx context.Context, dir string) (net.Conn, string, error) {
	dir, err := privateDir(dir, false)
	if err != nil {
		return nil, "", err
	}
	if err = testScope(dir); err != nil {
		return nil, "", err
	}
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", socketPath(dir))
	if err != nil {
		return nil, "", failure("host_unavailable", "native terminal host is unavailable; start or inspect it explicitly")
	}
	deadline := time.Now().Add(5 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	return conn, dir, nil
}

// A stream can use an already-observed host epoch when explicitly advertised.
// The host checks that exact epoch and all view/binding/writer fences before
// granting the stream. No launch, stop, input or placement skips its handshake.
func dialStreamHost(ctx context.Context, dir string, known *Status) (net.Conn, *Status, bool, error) {
	if known == nil || RequireCapabilities(*known, "stream-hello-v1") != nil {
		conn, status, err := dialHostMetadata(ctx, dir)
		return conn, status, false, err
	}
	conn, canonical, err := connectHostSocket(ctx, dir)
	if err != nil {
		return nil, nil, false, err
	}
	if known.Namespace != namespace(canonical) || !identifier(known.Epoch) {
		conn.Close()
		return nil, nil, false, failure("protocol_mismatch", "known stream host identity differs")
	}
	return conn, known, true, nil
}

// Capabilities extend a frozen wire version. Check before sending an operation
// so an older loaded host remains usable without a forced stop or replacement.
func RequireCapabilities(status Status, capabilities ...string) error {
	if status.Version != ProtocolVersion {
		return failure("protocol_mismatch", "native protocol differs; keep the loaded host and use its matching client binary")
	}
	for _, capability := range capabilities {
		if !slices.Contains(status.Capabilities, capability) {
			return failure("protocol_mismatch", "loaded host lacks "+capability+"; preserve its programs and use its matching client binary, or explicitly stop jobs before upgrading the host")
		}
	}
	return nil
}

func operationCapability(op string) string {
	if op == "capacity" {
		return "host-capacity-v1"
	}
	if op == "metrics" {
		return "terminal-metrics-v1"
	}
	switch op {
	case "history":
		return "history-snapshot-v1"
	case "stop.unattended":
		return "unattended-stop-v2"
	case "ensure", "restart":
		return "launch-receipts-v1"
	case "screen":
		return "screen-inspect-v1"
	case "placement", "placement.prepare", "placement.finish", "placement.abort":
		return "native-placement-v1"
	case "view.check":
		return "native-view-v1"
	case "retire":
		return "terminal-retire-v1"
	case "activity":
		return "session-activity-v1"
	case "diagnostics":
		return "host-diagnostics-v1"
	case "drain", "resume":
		return "host-drain-v1"
	}
	return ""
}
