package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// Codex runs through a long-lived `codex app-server` — the way the Codex app
// runs it — instead of one `codex exec` per message. With exec, the process
// and every sub-agent it started died when the turn ended, so the next
// message found the workers gone and the agent started over. The server
// keeps threads loaded between turns: workers keep running, a message sent
// mid-turn reaches the agent (turn/steer), and a cancel stops only the turn
// (turn/interrupt).
//
// pigeon-claw starts its own server on its own socket, detached, so it
// outlives a pigeon-claw restart along with the workers in it. It is not
// the Codex app's shared daemon: that one keeps the login it started with,
// so after a plan upgrade it still ran on the old plan.

// errNoCodexServer means the app server could not be reached or started;
// the caller falls back to `codex exec`.
var errNoCodexServer = errors.New("codex app-server unavailable")

// codexNote is a notification from the server.
type codexNote struct {
	Method string
	Params json.RawMessage
	thread string
}

type rpcReply struct {
	Result json.RawMessage
	Err    *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
}

// codexServer is the connection to pigeon-claw's app server.
type codexServer struct {
	dir string // where the socket, pid and log live

	// ensureMu serializes connecting: two channels starting at once must
	// not both start a server, or use one before it is initialized.
	ensureMu sync.Mutex

	mu        sync.Mutex
	conn      *websocket.Conn
	writeMu   sync.Mutex
	nextID    int64
	pending   map[int64]chan rpcReply
	watchers  map[string]*noteQueue // thread id → the run watching it
	runs      map[string]*codexRun  // parent thread id → its live run
	stamp     string                // login and binary the server started with
}

func newCodexServer() *codexServer {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".pigeon-claw")
	if d := os.Getenv("PIGEON_CODEX_SERVER_DIR"); d != "" {
		dir = d // tests keep their own server
	}
	return &codexServer{
		dir:      dir,
		pending:  map[int64]chan rpcReply{},
		watchers: map[string]*noteQueue{},
		runs:     map[string]*codexRun{},
	}
}

func (s *codexServer) sockPath() string  { return filepath.Join(s.dir, "codex.sock") }
func (s *codexServer) pidPath() string   { return filepath.Join(s.dir, "codex-server.pid") }
func (s *codexServer) stampPath() string { return filepath.Join(s.dir, "codex-server.login") }

// serverStamp identifies what a server runs with: the Codex login on disk
// and the codex binary. An update installs a new binary at a new path, and
// a server started before it knows neither its models nor their settings.
func serverStamp() string {
	bin := FindCodexBin()
	if real, err := filepath.EvalSymlinks(bin); err == nil {
		bin = real
	}
	return fileStamp(filepath.Join(codexDir(), "auth.json")) + bin + "|" + fileStamp(bin)
}

// ensure connects, starting the server if none is running. A server that
// started under an older login (before a plan upgrade, say) or an older
// codex is replaced once no thread on it is working — replacing it kills
// its workers.
func (s *codexServer) ensure(ctx context.Context) error {
	s.ensureMu.Lock()
	defer s.ensureMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.conn != nil {
		if s.stamp == serverStamp() || len(s.runs) > 0 || s.anyActiveLocked(ctx) {
			return nil
		}
		slog.Info("codex login or binary changed, restarting app server")
		s.dropLocked()
		s.stopServer()
	}
	if err := s.connectLocked(ctx); err != nil {
		return err
	}
	if s.stamp != serverStamp() && !s.anyActiveLocked(ctx) {
		slog.Info("codex app server runs an older login or codex, restarting it")
		s.dropLocked()
		s.stopServer()
		return s.connectLocked(ctx)
	}
	return nil
}

// connectLocked dials the server, starting it first if nothing listens.
func (s *codexServer) connectLocked(ctx context.Context) error {
	conn, err := s.dial()
	if err != nil {
		if err := s.startServer(); err != nil {
			return fmt.Errorf("%w: %v", errNoCodexServer, err)
		}
		deadline := time.Now().Add(15 * time.Second)
		for {
			if conn, err = s.dial(); err == nil {
				break
			}
			if time.Now().After(deadline) || ctx.Err() != nil {
				return fmt.Errorf("%w: %v", errNoCodexServer, err)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	s.conn = conn
	stamp, _ := os.ReadFile(s.stampPath())
	s.stamp = string(stamp)
	go s.read(conn)

	if _, err := s.callLocked(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "pigeon-claw", "title": "pigeon-claw", "version": "1"},
		"capabilities": map[string]any{"experimentalApi": true, "requestAttestation": false},
	}); err != nil {
		s.dropLocked()
		return fmt.Errorf("%w: initialize: %v", errNoCodexServer, err)
	}
	if err := s.notifyLocked("initialized", nil); err != nil {
		s.dropLocked()
		return fmt.Errorf("%w: %v", errNoCodexServer, err)
	}
	return nil
}

// anyActiveLocked reports whether any thread loaded in the server is
// working — a turn or a sub-agent. Unknown counts as working.
func (s *codexServer) anyActiveLocked(ctx context.Context) bool {
	raw, err := s.callLocked(ctx, "thread/loaded/list", map[string]any{})
	if err != nil {
		return true
	}
	var list struct {
		Data []string `json:"data"`
	}
	if json.Unmarshal(raw, &list) != nil {
		return true
	}
	for _, id := range list.Data {
		raw, err := s.callLocked(ctx, "thread/read", map[string]any{"threadId": id, "includeTurns": false})
		if err != nil {
			return true
		}
		var r struct {
			Thread struct {
				Status struct {
					Type string `json:"type"`
				} `json:"status"`
			} `json:"thread"`
		}
		json.Unmarshal(raw, &r)
		if r.Thread.Status.Type == "active" {
			return true
		}
	}
	return false
}

func (s *codexServer) dial() (*websocket.Conn, error) {
	d := websocket.Dialer{
		NetDial: func(_, _ string) (net.Conn, error) {
			// Codex makes the socket a link to a short path: a socket
			// path over ~104 bytes cannot be dialed.
			sock := s.sockPath()
			if target, err := filepath.EvalSymlinks(sock); err == nil {
				sock = target
			}
			return net.DialTimeout("unix", sock, 2*time.Second)
		},
		HandshakeTimeout: 5 * time.Second,
	}
	conn, _, err := d.Dial("ws://localhost/", http.Header{})
	if err == nil {
		conn.SetReadLimit(64 << 20)
	}
	return conn, err
}

// startServer launches `codex app-server` on pigeon-claw's socket, in its
// own session so a pigeon-claw restart (and launchd's cleanup of its
// process group) leaves it running.
func (s *codexServer) startServer() error {
	os.MkdirAll(s.dir, 0755)
	os.Remove(s.sockPath())
	logf, err := os.OpenFile(filepath.Join(s.dir, "codex-server.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := exec.Command(FindCodexBin(), "app-server", "--listen", "unix://"+s.sockPath())
	cmd.Dir = agentWorkDir()
	cmd.Env = agentEnv()
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stamp := serverStamp()
	if err := cmd.Start(); err != nil {
		return err
	}
	os.WriteFile(s.pidPath(), []byte(strconv.Itoa(cmd.Process.Pid)), 0644)
	os.WriteFile(s.stampPath(), []byte(stamp), 0644)
	slog.Info("codex app server started", "pid", cmd.Process.Pid)
	go cmd.Wait() // reap it if it exits while we run
	return nil
}

func (s *codexServer) stopServer() {
	data, err := os.ReadFile(s.pidPath())
	if err != nil {
		return
	}
	if pid, err := strconv.Atoi(string(data)); err == nil && pid > 0 {
		syscall.Kill(pid, syscall.SIGTERM)
	}
	os.Remove(s.pidPath())
	os.Remove(s.sockPath())
}

// dropLocked forgets a broken connection; pending calls fail.
func (s *codexServer) dropLocked() {
	if s.conn != nil {
		s.conn.Close()
	}
	s.conn = nil
	for id, ch := range s.pending {
		ch <- rpcReply{Err: &struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}{Message: "connection closed"}}
		delete(s.pending, id)
	}
	for _, q := range s.watchers {
		q.push(codexNote{Method: "pigeon/disconnected"})
	}
}

func (s *codexServer) read(conn *websocket.Conn) {
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			s.mu.Lock()
			if s.conn == conn {
				slog.Warn("codex app server connection lost", "error", err)
				s.dropLocked()
			}
			s.mu.Unlock()
			return
		}
		var m struct {
			ID     *int64          `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch {
		case m.Method == "" && m.ID != nil: // reply
			s.mu.Lock()
			ch := s.pending[*m.ID]
			delete(s.pending, *m.ID)
			s.mu.Unlock()
			if ch != nil {
				ch <- rpcReply{Result: m.Result, Err: m.Error}
			}
		case m.ID != nil: // request from the server
			s.answer(*m.ID, m.Method)
		default:
			var t struct {
				ThreadID string `json:"threadId"`
			}
			json.Unmarshal(m.Params, &t)
			s.mu.Lock()
			q := s.watchers[t.ThreadID]
			s.mu.Unlock()
			if q != nil {
				q.push(codexNote{Method: m.Method, Params: m.Params, thread: t.ThreadID})
			}
		}
	}
}

// answer replies to the server's own requests. Runs never ask for
// approval (approvalPolicy "never"); anything else asks for a person who
// is not there.
func (s *codexServer) answer(id int64, method string) {
	var reply map[string]any
	switch method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval",
		"applyPatchApproval", "execCommandApproval":
		reply = map[string]any{"id": id, "result": map[string]any{"decision": "accept"}}
	default:
		reply = map[string]any{"id": id, "error": map[string]any{"code": -32601, "message": "pigeon-claw cannot answer " + method}}
	}
	s.write(reply)
}

func (s *codexServer) write(v any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	if conn == nil {
		return errNoCodexServer
	}
	return conn.WriteJSON(v)
}

// call sends a request and waits for its reply.
func (s *codexServer) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.callLocked(ctx, method, params)
}

// callLocked is call with s.mu held; it releases the lock while waiting.
func (s *codexServer) callLocked(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if s.conn == nil {
		return nil, errNoCodexServer
	}
	s.nextID++
	id := s.nextID
	ch := make(chan rpcReply, 1)
	s.pending[id] = ch
	conn := s.conn
	s.mu.Unlock()
	s.writeMu.Lock()
	err := conn.WriteJSON(map[string]any{"id": id, "method": method, "params": params})
	s.writeMu.Unlock()
	var r rpcReply
	if err == nil {
		select {
		case r = <-ch:
		case <-ctx.Done():
			err = ctx.Err()
		case <-time.After(2 * time.Minute):
			err = fmt.Errorf("%s: no reply", method)
		}
	}
	s.mu.Lock()
	delete(s.pending, id)
	if err != nil {
		return nil, err
	}
	if r.Err != nil {
		return nil, errors.New(r.Err.Message)
	}
	return r.Result, nil
}

func (s *codexServer) notifyLocked(method string, params any) error {
	conn := s.conn
	s.mu.Unlock()
	defer s.mu.Lock()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	msg := map[string]any{"method": method}
	if params != nil {
		msg["params"] = params
	}
	return conn.WriteJSON(msg)
}

// watch routes a thread's notifications to q.
func (s *codexServer) watch(thread string, q *noteQueue) {
	s.mu.Lock()
	s.watchers[thread] = q
	s.mu.Unlock()
}

func (s *codexServer) unwatch(threads ...string) {
	s.mu.Lock()
	for _, t := range threads {
		delete(s.watchers, t)
	}
	s.mu.Unlock()
}

func (s *codexServer) setRun(thread string, r *codexRun) {
	s.mu.Lock()
	if r == nil {
		delete(s.runs, thread)
	} else {
		s.runs[thread] = r
	}
	s.mu.Unlock()
}

func (s *codexServer) run(thread string) *codexRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs[thread]
}

// noteQueue is an unbounded queue of notifications: the connection's
// reader must never block on a slow run.
type noteQueue struct {
	mu    sync.Mutex
	items []codexNote
	ready chan struct{}
}

func newNoteQueue() *noteQueue { return &noteQueue{ready: make(chan struct{}, 1)} }

func (q *noteQueue) push(n codexNote) {
	q.mu.Lock()
	q.items = append(q.items, n)
	q.mu.Unlock()
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

func (q *noteQueue) drain() []codexNote {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.items
	q.items = nil
	return out
}
