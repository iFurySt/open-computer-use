package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// Read independently of the serial tool dispatcher: cancellation must not wait
// for the action it cancels. A running action finishes once; it is never replayed.
type mcpPending struct {
	request   map[string]any
	key       string
	malformed bool
}

type mcpRequests struct {
	cond      *sync.Cond
	waiting   []mcpPending
	running   string
	cancelled bool
	ended     bool
	readErr   error
	// cancelRunning is closed when the running request is cancelled, so a wait inside it can stop.
	cancelRunning chan struct{}
	// outgoing holds requests this server sent to the client, by id, until their answer arrives.
	outgoing     map[string]chan map[string]any
	nextOutgoing int
	endedCh      chan struct{}
}

var (
	errClientRequestCancelled = errors.New("the tool call was cancelled")
	errClientRequestTimedOut  = errors.New("no answer in time")
	errClientDisconnected     = errors.New("the client disconnected")
)

func newMCPRequests(stdin io.Reader) *mcpRequests {
	q := &mcpRequests{cond: sync.NewCond(&sync.Mutex{}), outgoing: map[string]chan map[string]any{}, endedCh: make(chan struct{})}
	go func() {
		scanner := bufio.NewScanner(stdin)
		scanner.Buffer(make([]byte, 4096), 16*1024*1024)
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			var request map[string]any
			decoder := json.NewDecoder(bytes.NewReader(line))
			decoder.UseNumber()
			err := decoder.Decode(&request)
			var extra any
			malformed := err != nil || request == nil || decoder.Decode(&extra) != io.EOF
			q.add(mcpPending{request: request, malformed: malformed})
		}
		q.cond.L.Lock()
		q.ended, q.readErr = true, scanner.Err()
		close(q.endedCh)
		q.cond.Broadcast()
		q.cond.L.Unlock()
	}()
	return q
}

func mcpRequestKey(id any) string {
	switch v := id.(type) {
	case string:
		return "s:" + v
	case json.Number:
		return "n:" + string(v)
	default:
		return ""
	}
}

func (q *mcpRequests) add(p mcpPending) {
	q.cond.L.Lock()
	defer q.cond.L.Unlock()
	method, _ := p.request["method"].(string)
	_, hasID := p.request["id"]
	if !p.malformed && method == "" && hasID {
		// The client's answer to a request this server sent; a late or unknown answer is dropped.
		if answer, ok := q.outgoing[mcpRequestKey(p.request["id"])]; ok {
			delete(q.outgoing, mcpRequestKey(p.request["id"]))
			answer <- p.request
		}
		return
	}
	if !p.malformed && method == "notifications/cancelled" && !hasID {
		if p.request["jsonrpc"] != "2.0" {
			return
		}
		params, _ := p.request["params"].(map[string]any)
		key := mcpRequestKey(params["requestId"])
		if key == "" {
			return
		}
		for i, pending := range q.waiting {
			if pending.key == key {
				copy(q.waiting[i:], q.waiting[i+1:])
				q.waiting[len(q.waiting)-1] = mcpPending{}
				q.waiting = q.waiting[:len(q.waiting)-1]
				return
			}
		}
		if key == q.running && !q.cancelled {
			q.cancelled = true
			close(q.cancelRunning)
		}
		return
	}
	if !p.malformed && method != "initialize" {
		p.key = mcpRequestKey(p.request["id"])
	}
	q.waiting = append(q.waiting, p)
	q.cond.Signal()
}

func (q *mcpRequests) next() (mcpPending, bool) {
	q.cond.L.Lock()
	defer q.cond.L.Unlock()
	for len(q.waiting) == 0 && !q.ended {
		q.cond.Wait()
	}
	if len(q.waiting) == 0 {
		return mcpPending{}, false
	}
	p := q.waiting[0]
	q.waiting[0] = mcpPending{}
	q.waiting = q.waiting[1:]
	q.running, q.cancelled = p.key, false
	q.cancelRunning = make(chan struct{})
	return p, true
}

func (q *mcpRequests) finish() bool {
	q.cond.L.Lock()
	defer q.cond.L.Unlock()
	q.running = ""
	return !q.cancelled
}

// request sends a request to the client while a tool call runs and waits for the answer. It gives up when the
// running call is cancelled, the client disconnects or the timeout passes.
func (q *mcpRequests) request(write func(map[string]any) error, method string, params map[string]any, timeout time.Duration) (map[string]any, error) {
	q.cond.L.Lock()
	q.nextOutgoing++
	id := fmt.Sprintf("ocu-%d", q.nextOutgoing)
	key := mcpRequestKey(id)
	answer := make(chan map[string]any, 1)
	q.outgoing[key] = answer
	cancelled := q.cancelRunning
	q.cond.L.Unlock()
	defer func() {
		q.cond.L.Lock()
		delete(q.outgoing, key)
		q.cond.L.Unlock()
	}()
	if err := write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case response := <-answer:
		// The reader handles messages in order, so a cancellation that came first is already visible here.
		select {
		case <-cancelled:
			return nil, errClientRequestCancelled
		default:
		}
		if failure, ok := response["error"].(map[string]any); ok {
			return nil, fmt.Errorf("the client could not answer: %v", failure["message"])
		}
		result, _ := response["result"].(map[string]any)
		return result, nil
	case <-cancelled:
		return nil, errClientRequestCancelled
	case <-q.endedCh:
		return nil, errClientDisconnected
	case <-timer.C:
		return nil, errClientRequestTimedOut
	}
}

// mcpClient lets a request handler send requests back to the client, such as an approval prompt.
type mcpClient struct {
	q     *mcpRequests
	write func(map[string]any) error
}

func (c *mcpClient) request(method string, params map[string]any, timeout time.Duration) (map[string]any, error) {
	return c.q.request(c.write, method, params, timeout)
}

func runMCPTransport(stdin io.Reader, stdout io.Writer, handle func(map[string]any) map[string]any) error {
	return serveMCP(stdin, stdout, func(*mcpClient) func(map[string]any) map[string]any { return handle })
}

func serveMCP(stdin io.Reader, stdout io.Writer, setup func(*mcpClient) func(map[string]any) map[string]any) error {
	q := newMCPRequests(stdin)
	encoder := json.NewEncoder(stdout)
	var writeMu sync.Mutex
	write := func(message map[string]any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return encoder.Encode(message)
	}
	handle := setup(&mcpClient{q: q, write: write})
	for {
		p, ok := q.next()
		if !ok {
			return q.readErr
		}
		var response map[string]any
		if p.malformed {
			response = jsonRPCError(nil, -32700, "Invalid JSON-RPC payload")
		} else {
			response = handle(p.request)
		}
		if q.finish() && response != nil {
			if err := write(response); err != nil {
				return err
			}
		}
	}
}
